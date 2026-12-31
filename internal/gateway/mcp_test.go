package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func postMCP(t *testing.T, h http.Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func decodeRPC(t *testing.T, rr *httptest.ResponseRecorder) rpcResponse {
	t.Helper()
	var resp rpcResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode RPC response %q: %v", rr.Body.String(), err)
	}
	return resp
}

func TestMCPInitializeNotificationsAndPing(t *testing.T) {
	gw, err := NewGateway("http://127.0.0.1:1", "", "native", 0)
	if err != nil {
		t.Fatal(err)
	}
	h := gw.Handler()

	rr := postMCP(t, h, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("initialize status=%d body=%s", rr.Code, rr.Body.String())
	}
	resp := decodeRPC(t, rr)
	result, ok := resp.Result.(map[string]any)
	if !ok {
		t.Fatalf("initialize result missing: %s", rr.Body.String())
	}
	if result["protocolVersion"] != "2025-03-26" {
		t.Fatalf("protocolVersion = %v", result["protocolVersion"])
	}
	caps, _ := result["capabilities"].(map[string]any)
	if _, ok := caps["tools"]; !ok {
		t.Fatalf("tools capability missing: %v", result)
	}
	info, _ := result["serverInfo"].(map[string]any)
	if info["name"] != "goedgeinfer" {
		t.Fatalf("serverInfo = %v", info)
	}

	// Unknown requested version falls back to a supported default.
	rr = postMCP(t, h, `{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`)
	resp = decodeRPC(t, rr)
	if resp.Result.(map[string]any)["protocolVersion"] != mcpDefaultProtocolVersion {
		t.Fatalf("unexpected fallback version: %v", resp.Result)
	}

	// Current legacy handshake version is echoed when requested.
	rr = postMCP(t, h, `{"jsonrpc":"2.0","id":21,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`)
	resp = decodeRPC(t, rr)
	if resp.Result.(map[string]any)["protocolVersion"] != "2025-11-25" {
		t.Fatalf("2025-11-25 not honored: %v", resp.Result)
	}

	// Notification gets 202 with empty body.
	rr = postMCP(t, h, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if rr.Code != http.StatusAccepted || rr.Body.Len() != 0 {
		t.Fatalf("notification status=%d body=%q", rr.Code, rr.Body.String())
	}

	rr = postMCP(t, h, `{"jsonrpc":"2.0","id":"p1","method":"ping"}`)
	resp = decodeRPC(t, rr)
	if rr.Code != http.StatusOK || resp.Error != nil {
		t.Fatalf("ping failed: %d %s", rr.Code, rr.Body.String())
	}
	if _, ok := resp.Result.(map[string]any); !ok {
		t.Fatalf("ping result = %T", resp.Result)
	}
}

func TestMCPToolsListAndCall(t *testing.T) {
	gw, err := NewGateway("http://127.0.0.1:1", "", "native", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := gw.RegisterBuiltinTools("echo", "get_time"); err != nil {
		t.Fatal(err)
	}
	lookupCalls := 0
	if err := gw.RegisterToolSpec("lookup", "Look up a record.", map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id": map[string]any{"type": "string"},
		},
		"required":             []any{"id"},
		"additionalProperties": false,
	}, func(_ context.Context, args map[string]any) (any, error) {
		lookupCalls++
		return DirectResponse{Content: "record:" + fmt.Sprint(args["id"])}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := gw.RegisterToolSpec("boom", "Always fails.", map[string]any{"type": "object"}, func(_ context.Context, _ map[string]any) (any, error) {
		return nil, errors.New("boom")
	}); err != nil {
		t.Fatal(err)
	}
	if err := gw.RegisterTool("plain", func(_ context.Context, _ map[string]any) (any, error) {
		return map[string]any{"ok": true}, nil
	}); err != nil {
		t.Fatal(err)
	}
	h := gw.Handler()

	rr := postMCP(t, h, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	resp := decodeRPC(t, rr)
	result := resp.Result.(map[string]any)
	tools := result["tools"].([]any)
	if len(tools) != 5 {
		t.Fatalf("expected 4 tools, got %d: %s", len(tools), rr.Body.String())
	}
	var names []string
	for _, raw := range tools {
		tool := raw.(map[string]any)
		names = append(names, tool["name"].(string))
		if _, ok := tool["inputSchema"].(map[string]any); !ok {
			t.Fatalf("tool missing inputSchema: %v", tool)
		}
	}
	if strings.Join(names, ",") != "boom,echo,get_time,lookup,plain" {
		t.Fatalf("tool order/names = %v", names)
	}
	for _, raw := range tools {
		tool := raw.(map[string]any)
		if tool["name"] == "lookup" && tool["description"] != "Look up a record." {
			t.Fatalf("lookup description = %v", tool["description"])
		}
	}

	// Successful builtin call returns JSON text content.
	rr = postMCP(t, h, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"echo","arguments":{"text":"hi"}}}`)
	resp = decodeRPC(t, rr)
	if resp.Error != nil {
		t.Fatalf("echo call error: %+v", resp.Error)
	}
	content := resp.Result.(map[string]any)["content"].([]any)
	text := content[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, `"hi"`) {
		t.Fatalf("echo content = %q", text)
	}

	// DirectResponse content is copied verbatim.
	rr = postMCP(t, h, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"lookup","arguments":{"id":"A-1"}}}`)
	resp = decodeRPC(t, rr)
	if resp.Error != nil {
		t.Fatalf("lookup error: %+v", resp.Error)
	}
	content = resp.Result.(map[string]any)["content"].([]any)
	if content[0].(map[string]any)["text"] != "record:A-1" {
		t.Fatalf("lookup content = %v", content)
	}
	if lookupCalls != 1 {
		t.Fatalf("lookup handler calls = %d", lookupCalls)
	}

	// Argument validation and unknown tool are protocol errors.
	rr = postMCP(t, h, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"echo","arguments":{}}}`)
	resp = decodeRPC(t, rr)
	if resp.Error == nil || resp.Error.Code != -32602 {
		t.Fatalf("missing arg error = %+v", resp.Error)
	}
	rr = postMCP(t, h, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"lookup","arguments":{"id":"A-1","extra":1}}}`)
	resp = decodeRPC(t, rr)
	if resp.Error == nil || resp.Error.Code != -32602 {
		t.Fatalf("additional property error = %+v", resp.Error)
	}
	rr = postMCP(t, h, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"missing","arguments":{}}}`)
	resp = decodeRPC(t, rr)
	if resp.Error == nil || resp.Error.Code != -32602 {
		t.Fatalf("unknown tool error = %+v", resp.Error)
	}

	// Handler failure returns MCP tool error result (not JSON-RPC error).
	rr = postMCP(t, h, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"boom","arguments":{}}}`)
	resp = decodeRPC(t, rr)
	if resp.Error != nil {
		t.Fatalf("boom should be tool result error: %+v", resp.Error)
	}
	tr := resp.Result.(map[string]any)
	if tr["isError"] != true {
		t.Fatalf("boom result = %v", tr)
	}

	// Approval-required tool is never executed.
	gw.RequireApproval("lookup")
	rr = postMCP(t, h, `{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"lookup","arguments":{"id":"B-2"}}}`)
	resp = decodeRPC(t, rr)
	tr = resp.Result.(map[string]any)
	if resp.Error != nil || tr["isError"] != true || lookupCalls != 1 {
		t.Fatalf("approval result=%v err=%+v calls=%d", tr, resp.Error, lookupCalls)
	}
}

func TestMCPTransportAndErrors(t *testing.T) {
	gw, err := NewGateway("http://127.0.0.1:1", "", "native", 0)
	if err != nil {
		t.Fatal(err)
	}
	h := gw.Handler()

	req := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusMethodNotAllowed || rr.Header().Get("Allow") != http.MethodPost {
		t.Fatalf("GET /mcp status=%d allow=%q", rr.Code, rr.Header().Get("Allow"))
	}

	rr = postMCP(t, h, `{`)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("malformed JSON status=%d", rr.Code)
	}
	if resp := decodeRPC(t, rr); resp.Error == nil || resp.Error.Code != -32700 {
		t.Fatalf("parse error = %+v", resp.Error)
	}

	rr = postMCP(t, h, `123`)
	if resp := decodeRPC(t, rr); resp.Error == nil || resp.Error.Code != -32600 {
		t.Fatalf("non-object JSON-RPC = %+v", resp.Error)
	}
	rr = postMCP(t, h, `{"jsonrpc":"1.0","id":1,"method":"ping"}`)
	if resp := decodeRPC(t, rr); resp.Error == nil || resp.Error.Code != -32600 {
		t.Fatalf("invalid request = %+v", resp.Error)
	}
	rr = postMCP(t, h, `{"jsonrpc":"2.0","id":2,"method":"unknown/method"}`)
	if resp := decodeRPC(t, rr); resp.Error == nil || resp.Error.Code != -32601 {
		t.Fatalf("method not found = %+v", resp.Error)
	}
	rr = postMCP(t, h, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{}}`)
	if resp := decodeRPC(t, rr); resp.Error == nil || resp.Error.Code != -32602 {
		t.Fatalf("missing tool name = %+v", resp.Error)
	}

	// Batch with one request and one notification returns only the request response.
	rr = postMCP(t, h, `[{"jsonrpc":"2.0","id":4,"method":"ping"},{"jsonrpc":"2.0","method":"notifications/initialized"}]`)
	if rr.Code != http.StatusOK {
		t.Fatalf("batch status=%d body=%s", rr.Code, rr.Body.String())
	}
	var batch []rpcResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &batch); err != nil || len(batch) != 1 || batch[0].Error != nil {
		t.Fatalf("batch response = %s err=%v", rr.Body.String(), err)
	}
	// Notification-only batch gets 202 with no body.
	rr = postMCP(t, h, `[{"jsonrpc":"2.0","method":"notifications/initialized"}]`)
	if rr.Code != http.StatusAccepted || rr.Body.Len() != 0 {
		t.Fatalf("notification batch status=%d body=%q", rr.Code, rr.Body.String())
	}
	rr = postMCP(t, h, `[]`)
	if resp := decodeRPC(t, rr); resp.Error == nil || resp.Error.Code != -32600 {
		t.Fatalf("empty batch = %+v", resp.Error)
	}
}
