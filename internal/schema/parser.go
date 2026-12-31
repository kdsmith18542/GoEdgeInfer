package schema

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

var (
	toolTagRe = regexp.MustCompile(`(?is)<tool_call>\s*(.*?)\s*</tool_call>`)
	fenceRe   = regexp.MustCompile("(?s)```(?:json)?\\s*(.*?)\\s*```")
)

// ParseToolCalls extracts tool calls from model text. Supported forms:
//   - TOOL_CALL {"name":"...","arguments":{...}} (with surrounding prose)
//   - <tool_call>{"name":"...","arguments":{...}}</tool_call>
//   - fenced JSON / a bare JSON call object
//
// It returns nil, nil when the text contains no tool call.
func ParseToolCalls(text string) ([]ToolCall, error) {
	var calls []ToolCall
	seen := map[string]bool{}
	var parseErrs []string

	add := func(tc ToolCall) {
		keyBytes, _ := json.Marshal(tc)
		key := string(keyBytes)
		if !seen[key] {
			seen[key] = true
			calls = append(calls, tc)
		}
	}

	// 1. <tool_call>...</tool_call>
	for _, m := range toolTagRe.FindAllStringSubmatch(text, -1) {
		inner := strings.TrimSpace(m[1])
		if tc, ok := parseCallJSON([]byte(inner)); ok {
			add(tc)
		} else {
			parseErrs = append(parseErrs, "invalid JSON in <tool_call>")
		}
	}

	// 2. TOOL_CALL <json>
	searchFrom := 0
	for {
		idx := strings.Index(strings.ToUpper(text[searchFrom:]), "TOOL_CALL")
		if idx < 0 {
			break
		}
		start := searchFrom + idx + len("TOOL_CALL")
		for start < len(text) && (text[start] == ' ' || text[start] == '\t' || text[start] == '\r' || text[start] == '\n' || text[start] == ':') {
			start++
		}
		raw, end, err := extractJSONObject(text[start:])
		if err != nil {
			parseErrs = append(parseErrs, "TOOL_CALL: "+err.Error())
			searchFrom = start
			continue
		}
		if tc, ok := parseCallJSON(raw); ok {
			add(tc)
		} else {
			parseErrs = append(parseErrs, "TOOL_CALL object missing name/arguments")
		}
		searchFrom = start + end
	}

	// 3. fenced JSON blocks
	for _, m := range fenceRe.FindAllStringSubmatch(text, -1) {
		inner := strings.TrimSpace(m[1])
		if tc, ok := parseCallJSON([]byte(inner)); ok {
			add(tc)
		}
	}

	// 4. bare JSON object
	if len(calls) == 0 {
		if tc, ok := parseCallJSON([]byte(strings.TrimSpace(text))); ok {
			add(tc)
		} else if _, _, err := extractJSONObject(strings.TrimSpace(text)); err == nil {
			// There is JSON but it was not a tool call; leave calls empty.
		}
	}

	if len(calls) == 0 && len(parseErrs) > 0 {
		return nil, fmt.Errorf("%s", strings.Join(parseErrs, "; "))
	}
	return calls, nil
}

func extractJSONObject(s string) ([]byte, int, error) {
	if len(s) == 0 || s[0] != '{' {
		return nil, 0, fmt.Errorf("expected JSON object")
	}
	depth := 0
	inStr := false
	esc := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr {
			if esc {
				esc = false
				continue
			}
			if c == '\\' {
				esc = true
				continue
			}
			if c == '"' {
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return []byte(s[:i+1]), i + 1, nil
			}
		}
	}
	return nil, 0, fmt.Errorf("unterminated JSON object")
}

func parseCallJSON(raw []byte) (ToolCall, bool) {
	var v any
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return ToolCall{}, false
	}
	m, ok := v.(map[string]any)
	if !ok {
		return ToolCall{}, false
	}
	name, _ := m["name"].(string)
	if strings.TrimSpace(name) == "" {
		return ToolCall{}, false
	}
	var args map[string]any
	switch av := m["arguments"].(type) {
	case map[string]any:
		args = av
	case string:
		if strings.TrimSpace(av) == "" {
			args = map[string]any{}
		} else {
			var parsed map[string]any
			if err := json.Unmarshal([]byte(av), &parsed); err != nil {
				return ToolCall{}, false
			}
			args = parsed
		}
	case nil:
		// Also accept "parameters" alias if "arguments" is absent.
		if pv, ok := m["parameters"]; ok {
			switch p := pv.(type) {
			case map[string]any:
				args = p
			case string:
				var parsed map[string]any
				if err := json.Unmarshal([]byte(p), &parsed); err == nil {
					args = parsed
				}
			}
		}
		if args == nil {
			args = map[string]any{}
		}
	default:
		return ToolCall{}, false
	}
	if args == nil {
		args = map[string]any{}
	}
	return ToolCall{Name: name, Arguments: args}, true
}
