package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"

	"github.com/kdsmith18542/GoEdgeInfer/internal/schema"
)

const (
	mcpDefaultProtocolVersion = "2025-11-25"
	mcpMaxBodyBytes           = 1 << 20
)

// Legacy MCP handshake versions supported by this stateless server. The
// modern (2026-07-28+) per-request _meta/server/discover era is not yet
// implemented.
var mcpSupportedVersions = map[string]bool{
	"2024-11-05": true,
	"2025-03-26": true,
	"2025-06-18": true,
	"2025-11-25": true,
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func rpcErr(code int, msg string) *rpcError {
	return &rpcError{Code: code, Message: msg}
}

func nullID() json.RawMessage { return json.RawMessage("null") }

func (g *Gateway) handleMCP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, "POST required for MCP endpoint")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, mcpMaxBodyBytes+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "failed to read body")
		return
	}
	if len(body) > mcpMaxBodyBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "MCP request too large")
		return
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		writeRPCError(w, http.StatusBadRequest, nullID(), rpcErr(-32700, "parse error"))
		return
	}
	if !json.Valid(trimmed) {
		writeRPCError(w, http.StatusBadRequest, nullID(), rpcErr(-32700, "parse error"))
		return
	}
	if trimmed[0] == '[' {
		var rawItems []json.RawMessage
		if err := json.Unmarshal(trimmed, &rawItems); err != nil {
			writeRPCError(w, http.StatusBadRequest, nullID(), rpcErr(-32700, "parse error"))
			return
		}
		if len(rawItems) == 0 {
			writeRPCError(w, http.StatusOK, nullID(), rpcErr(-32600, "invalid request"))
			return
		}
		responses := make([]rpcResponse, 0, len(rawItems))
		for _, raw := range rawItems {
			if resp, hasResponse := g.handleMCPMessage(r.Context(), raw); hasResponse {
				responses = append(responses, resp)
			}
		}
		if len(responses) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(responses)
		return
	}
	resp, hasResponse := g.handleMCPMessage(r.Context(), trimmed)
	if !hasResponse {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func writeRPCError(w http.ResponseWriter, status int, id json.RawMessage, err *rpcError) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(rpcResponse{JSONRPC: "2.0", ID: id, Error: err})
}

func (g *Gateway) handleMCPMessage(ctx context.Context, raw []byte) (rpcResponse, bool) {
	var req rpcRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return rpcResponse{JSONRPC: "2.0", ID: nullID(), Error: rpcErr(-32600, "invalid request")}, true
	}
	var probe map[string]json.RawMessage
	_ = json.Unmarshal(raw, &probe)
	_, hasID := probe["id"]
	if req.ID == nil {
		req.ID = nullID()
	}
	if req.JSONRPC != "2.0" || strings.TrimSpace(req.Method) == "" {
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: rpcErr(-32600, "invalid request")}, true
	}
	if !hasID {
		// JSON-RPC notifications never receive a response.
		return rpcResponse{}, false
	}
	result, rpcError := g.dispatchMCP(ctx, &req)
	if rpcError != nil {
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: rpcError}, true
	}
	return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: result}, true
}

func (g *Gateway) dispatchMCP(ctx context.Context, req *rpcRequest) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &params); err != nil {
				return nil, rpcErr(-32602, "invalid params")
			}
		}
		version := strings.TrimSpace(params.ProtocolVersion)
		if version == "" || !mcpSupportedVersions[version] {
			version = mcpDefaultProtocolVersion
		}
		return map[string]any{
			"protocolVersion": version,
			"capabilities": map[string]any{
				"tools": map[string]any{"listChanged": false},
			},
			"serverInfo": map[string]any{"name": "goedgeinfer", "version": "0.1.0"},
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "notifications/initialized", "notifications/cancelled":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": g.mcpToolList()}, nil
	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if len(req.Params) == 0 {
			return nil, rpcErr(-32602, "invalid params: name is required")
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return nil, rpcErr(-32602, "invalid params")
		}
		if strings.TrimSpace(params.Name) == "" {
			return nil, rpcErr(-32602, "invalid params: name is required")
		}
		if params.Arguments == nil {
			params.Arguments = map[string]any{}
		}
		return g.mcpCallTool(ctx, params.Name, params.Arguments)
	default:
		return nil, rpcErr(-32601, "method not found")
	}
}

func (g *Gateway) mcpToolList() []map[string]any {
	g.handlersMu.RLock()
	specs := make([]ToolSpec, 0, len(g.toolSpecs))
	for _, spec := range g.toolSpecs {
		specs = append(specs, spec)
	}
	g.handlersMu.RUnlock()
	sort.Slice(specs, func(i, j int) bool { return specs[i].Name < specs[j].Name })
	out := make([]map[string]any, 0, len(specs))
	for _, spec := range specs {
		item := map[string]any{
			"name":        spec.Name,
			"inputSchema": cloneMap(spec.Parameters),
		}
		if spec.Description != "" {
			item["description"] = spec.Description
		}
		out = append(out, item)
	}
	return out
}

func (g *Gateway) mcpCallTool(ctx context.Context, name string, args map[string]any) (any, *rpcError) {
	g.handlersMu.RLock()
	handler, ok := g.handlers[name]
	spec, hasSpec := g.toolSpecs[name]
	approval := g.approvals[name]
	g.handlersMu.RUnlock()
	if !ok || handler == nil {
		return nil, rpcErr(-32602, fmt.Sprintf("unknown tool %q", name))
	}
	if approval {
		return mcpToolErrorResult("tool requires human approval"), nil
	}
	if hasSpec && len(spec.Parameters) > 0 {
		if err := schema.ValidateArguments(args, schema.Schema(spec.Parameters)); err != nil {
			return nil, rpcErr(-32602, "invalid arguments: "+err.Error())
		}
	}
	val, err := handler(ctx, args)
	if err != nil {
		return mcpToolErrorResult(err.Error()), nil
	}
	if dr, ok := asDirectResponse(val); ok {
		return mcpToolTextResult(dr.Content, false), nil
	}
	b, err := json.Marshal(val)
	if err != nil {
		return mcpToolErrorResult("failed to encode tool result: " + err.Error()), nil
	}
	return mcpToolTextResult(string(b), false), nil
}

func mcpToolTextResult(text string, isError bool) map[string]any {
	res := map[string]any{
		"content": []map[string]any{{"type": "text", "text": text}},
	}
	if isError {
		res["isError"] = true
	}
	return res
}

func mcpToolErrorResult(text string) map[string]any {
	return mcpToolTextResult(text, true)
}
