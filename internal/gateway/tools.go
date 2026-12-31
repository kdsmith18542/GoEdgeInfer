package gateway

import (
	"context"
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

// DirectResponse is a handler result that bypasses model rewriting and becomes
// the final assistant content verbatim. Only honored for single-call rounds.
type DirectResponse struct {
	Content string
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
// tool loop. Names are case-sensitive and must match the tool name.
func (g *Gateway) RegisterTool(name string, handler ToolHandler) error {
	name = strings.TrimSpace(name)
	if name == "" || handler == nil {
		return fmt.Errorf("tool name and handler are required")
	}
	g.handlersMu.Lock()
	defer g.handlersMu.Unlock()
	if g.handlers == nil {
		g.handlers = make(map[string]ToolHandler)
	}
	g.handlers[name] = handler
	return nil
}

// RegisterBuiltinTools registers safe built-in handlers by name.
// Supported: "echo" ({"text":...} -> {"text":...}) and "get_time" (UTC RFC3339).
func (g *Gateway) RegisterBuiltinTools(names ...string) error {
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		h, ok := builtinHandler(name)
		if !ok {
			return fmt.Errorf("unknown builtin tool %q", name)
		}
		if err := g.RegisterTool(name, h); err != nil {
			return err
		}
	}
	return nil
}

func builtinHandler(name string) (ToolHandler, bool) {
	switch name {
	case "echo":
		return func(_ context.Context, args map[string]any) (any, error) {
			return map[string]any{"text": args["text"]}, nil
		}, true
	case "get_time":
		return func(_ context.Context, _ map[string]any) (any, error) {
			now := time.Now().UTC()
			return map[string]any{
				"utc":   now.Format(time.RFC3339),
				"unix":  now.Unix(),
				"human": now.Format("2006-01-02 15:04:05 UTC"),
			}, nil
		}, true
	default:
		return nil, false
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
