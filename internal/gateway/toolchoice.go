package gateway

import (
	"fmt"
	"strings"

	"github.com/kdsmith18542/GoEdgeInfer/internal/schema"
)

type toolChoice struct {
	mode string // auto, required, none, function
	name string
}

func parseToolChoice(raw any) (toolChoice, error) {
	if raw == nil {
		return toolChoice{mode: "auto"}, nil
	}
	switch v := raw.(type) {
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "", "auto":
			return toolChoice{mode: "auto"}, nil
		case "required":
			return toolChoice{mode: "required"}, nil
		case "none":
			return toolChoice{mode: "none"}, nil
		default:
			return toolChoice{}, fmt.Errorf("invalid tool_choice %q", v)
		}
	case map[string]any:
		typ, _ := v["type"].(string)
		fn, ok := v["function"].(map[string]any)
		if !ok || !strings.EqualFold(typ, "function") {
			return toolChoice{}, fmt.Errorf("invalid tool_choice: expected {\"type\":\"function\",\"function\":{\"name\":\"...\"}}")
		}
		name, _ := fn["name"].(string)
		name = strings.TrimSpace(name)
		if name == "" {
			return toolChoice{}, fmt.Errorf("invalid tool_choice: function name is required")
		}
		return toolChoice{mode: "function", name: name}, nil
	default:
		return toolChoice{}, fmt.Errorf("invalid tool_choice type %T", raw)
	}
}

func hasToolNamed(tools []schema.Tool, name string) bool {
	for _, tool := range tools {
		if tool.Name == name {
			return true
		}
	}
	return false
}

func validateToolChoice(tc toolChoice, names []string) error {
	switch tc.mode {
	case "", "auto":
		return nil
	case "required":
		if len(names) == 0 {
			return fmt.Errorf("tool_choice requires a tool call")
		}
		return nil
	case "none":
		if len(names) > 0 {
			return fmt.Errorf("tool_choice is none but the response called tool %q", names[0])
		}
		return nil
	case "function":
		if len(names) == 0 {
			return fmt.Errorf("tool_choice requires tool %q but no tool call was returned", tc.name)
		}
		for _, name := range names {
			if name != tc.name {
				return fmt.Errorf("tool_choice requires tool %q, got %q", tc.name, name)
			}
		}
		return nil
	default:
		return fmt.Errorf("invalid tool_choice mode %q", tc.mode)
	}
}

func toolCallNames(calls []schema.ToolCall) []string {
	names := make([]string, 0, len(calls))
	for _, call := range calls {
		names = append(names, call.Name)
	}
	return names
}

func validateToolChoiceResponse(tc toolChoice, resp *ChatResponse) error {
	var names []string
	if resp != nil && len(resp.Choices) > 0 {
		for _, call := range resp.Choices[0].Message.ToolCalls {
			names = append(names, call.Function.Name)
		}
	}
	return validateToolChoice(tc, names)
}
