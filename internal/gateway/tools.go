package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// ToolHandler executes one allowlisted tool call. Arguments have already been
// validated against the request's JSON Schema by the gateway.
//
// Returning DirectResponse (for a single tool call) copies Content verbatim to
// the final assistant message without another model pass — deterministic
// value-copy for facts/records.
type ToolHandler func(ctx context.Context, args map[string]any) (any, error)

// ToolSpec describes a registered tool for MCP tools/list and argument
// validation. Parameters is a JSON Schema object.
type ToolSpec struct {
	Name        string
	Description string
	Parameters  map[string]any
}

// DirectResponse is a handler result that bypasses model rewriting and becomes
// the final assistant content verbatim. Only honored for single-call rounds.
type DirectResponse struct {
	Content string
}

// GroundedResult wraps a tool handler result with an explicit list of required
// facts for grounding verification. When returned, RequiredFacts replaces
// heuristic fact extraction from Value and explicit facts are enforced even if
// they also appear in the user prompt. An empty RequiredFacts means no facts
// are required from this tool result.
type GroundedResult struct {
	Value         any
	RequiredFacts []string
}

// RequireApproval marks tool names as requiring human approval. If the model
// calls one of these tools, the gateway does not execute it and returns the
// tool call to the caller with X-GoEdgeInfer-Approval-Required set.
func (g *Gateway) RequireApproval(names ...string) {
	g.handlersMu.Lock()
	defer g.handlersMu.Unlock()
	if g.approvals == nil {
		g.approvals = make(map[string]bool)
	}
	for _, name := range names {
		if name = strings.TrimSpace(name); name != "" {
			g.approvals[name] = true
		}
	}
}

func (g *Gateway) requiredApprovals(calls []ToolCall) []string {
	g.handlersMu.RLock()
	defer g.handlersMu.RUnlock()
	if len(g.approvals) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, tc := range calls {
		if g.approvals[tc.Function.Name] && !seen[tc.Function.Name] {
			seen[tc.Function.Name] = true
			out = append(out, tc.Function.Name)
		}
	}
	return out
}

func asDirectResponse(v any) (DirectResponse, bool) {
	switch x := v.(type) {
	case DirectResponse:
		return x, true
	case *DirectResponse:
		if x != nil {
			return *x, true
		}
	}
	return DirectResponse{}, false
}

func asGroundedResult(v any) (GroundedResult, bool) {
	switch x := v.(type) {
	case GroundedResult:
		return x, true
	case *GroundedResult:
		if x != nil {
			return *x, true
		}
	}
	return GroundedResult{}, false
}

func directChatResponse(prev *ChatResponse, content string) *ChatResponse {
	id := "chatcmpl-gateway"
	model := ""
	if prev != nil {
		id = prev.ID
		model = prev.Model
	}
	return &ChatResponse{
		ID:      id,
		Object:  "chat.completion",
		Created: time.Now().Unix(),
		Model:   model,
		Choices: []ResponseChoice{{Index: 0, Message: ResponseMessage{Role: "assistant", Content: content}, FinishReason: "stop"}},
	}
}

// RegisterTool registers a tool handler allowed to run in the server-side
// tool loop. Names are case-sensitive and must match the tool name. Existing
// tool specs registered via RegisterToolSpec are preserved.
func (g *Gateway) RegisterTool(name string, handler ToolHandler) error {
	name = strings.TrimSpace(name)
	if name == "" || handler == nil {
		return fmt.Errorf("tool name and handler are required")
	}
	g.handlersMu.Lock()
	defer g.handlersMu.Unlock()
	g.ensureMapsLocked()
	g.handlers[name] = handler
	if _, exists := g.toolSpecs[name]; !exists {
		g.toolSpecs[name] = ToolSpec{
			Name:        name,
			Description: "",
			Parameters:  map[string]any{"type": "object", "additionalProperties": true},
		}
	}
	return nil
}

// RegisterToolSpec registers a handler plus its MCP/JSON-Schema metadata.
func (g *Gateway) RegisterToolSpec(name, description string, parameters map[string]any, handler ToolHandler) error {
	name = strings.TrimSpace(name)
	if name == "" || handler == nil {
		return fmt.Errorf("tool name and handler are required")
	}
	schemaParams := map[string]any{"type": "object"}
	if parameters != nil {
		schemaParams = cloneMap(parameters)
	}
	if _, ok := schemaParams["type"]; !ok {
		schemaParams["type"] = "object"
	}
	g.handlersMu.Lock()
	defer g.handlersMu.Unlock()
	g.ensureMapsLocked()
	g.handlers[name] = handler
	g.toolSpecs[name] = ToolSpec{Name: name, Description: description, Parameters: schemaParams}
	return nil
}

func (g *Gateway) ensureMapsLocked() {
	if g.handlers == nil {
		g.handlers = make(map[string]ToolHandler)
	}
	if g.toolSpecs == nil {
		g.toolSpecs = make(map[string]ToolSpec)
	}
}

func cloneMap(in map[string]any) map[string]any {
	b, err := json.Marshal(in)
	if err != nil {
		return map[string]any{"type": "object"}
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil || out == nil {
		return map[string]any{"type": "object"}
	}
	return out
}

// RegisterBuiltinTools registers safe built-in handlers by name.
// Supported: "echo" ({"text":...} -> {"text":...}) and "get_time" (UTC RFC3339).
func (g *Gateway) RegisterBuiltinTools(names ...string) error {
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		h, desc, params, ok := builtinTool(name)
		if !ok {
			return fmt.Errorf("unknown builtin tool %q", name)
		}
		if err := g.RegisterToolSpec(name, desc, params, h); err != nil {
			return err
		}
	}
	return nil
}

func builtinTool(name string) (ToolHandler, string, map[string]any, bool) {
	switch name {
	case "echo":
		return func(_ context.Context, args map[string]any) (any, error) {
			return map[string]any{"text": args["text"]}, nil
		}, "Echo text back.", map[string]any{
			"type": "object",
			"properties": map[string]any{
				"text": map[string]any{"type": "string"},
			},
			"required":             []any{"text"},
			"additionalProperties": false,
		}, true
	case "get_time":
		return func(_ context.Context, _ map[string]any) (any, error) {
			now := time.Now().UTC()
			return map[string]any{
				"utc":   now.Format(time.RFC3339),
				"unix":  now.Unix(),
				"human": now.Format("2006-01-02 15:04:05 UTC"),
			}, nil
		}, "Get current UTC time.", map[string]any{
			"type":                 "object",
			"properties":           map[string]any{},
			"additionalProperties": false,
		}, true
	default:
		return nil, "", nil, false
	}
}

func (g *Gateway) hasHandlers(calls []ToolCall) bool {
	g.handlersMu.RLock()
	defer g.handlersMu.RUnlock()
	for _, tc := range calls {
		if _, ok := g.handlers[tc.Function.Name]; !ok {
			return false
		}
	}
	return len(calls) > 0
}

func (g *Gateway) executeTool(ctx context.Context, name string, args map[string]any) (any, error) {
	g.handlersMu.RLock()
	h, ok := g.handlers[name]
	g.handlersMu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("tool %q is not allowed", name)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return h(ctx, args)
}
