package gateway

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// ToolHandler executes one allowlisted tool call. Arguments have already been
// validated against the request's JSON Schema by the gateway.
type ToolHandler func(ctx context.Context, args map[string]any) (any, error)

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
