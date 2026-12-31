// Package schema compiles tool/JSON schemas into small-model-friendly forms,
// parses tool calls, restores original names, and validates arguments.
package schema

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode"
)

// Schema is a JSON Schema object represented as a generic map.
type Schema map[string]any

// Tool is a normalized tool definition (OpenAI or MCP style input).
type Tool struct {
	Name        string
	Description string
	Parameters  Schema
}

// ToolCall is a normalized call emitted by a model.
type ToolCall struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments"`
}

// AdaptOptions controls schema compaction/renaming.
type AdaptOptions struct {
	MaxDescriptionChars int
	MaxNameLen          int
}

// AdaptedTool holds the compact model-facing tool and mapping to the original.
type AdaptedTool struct {
	OriginalName       string
	Name               string
	Description        string
	Parameters         Schema
	OriginalParameters Schema
	ArgMap             map[string]string // adapted top-level key -> original key
	Required           []string          // adapted required keys
}

// Adaptation is the set of compact tools plus lookup maps.
type Adaptation struct {
	Tools   []AdaptedTool
	ToolMap map[string]string // adapted tool name -> original tool name
}

// ParseTools parses an array of OpenAI-style or MCP-style tool definitions.
func ParseTools(raw []byte) ([]Tool, error) {
	var items []map[string]any
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("parse tools: %w", err)
	}
	out := make([]Tool, 0, len(items))
	for i, item := range items {
		src := item
		if fn, ok := item["function"].(map[string]any); ok {
			src = fn
		}
		name, _ := src["name"].(string)
		if strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("tool %d: missing name", i)
		}
		desc, _ := src["description"].(string)
		var params Schema
		for _, key := range []string{"parameters", "inputSchema", "input_schema"} {
			if m, ok := src[key].(map[string]any); ok {
				params = Schema(m)
				break
			}
		}
		if params == nil {
			params = Schema{"type": "object", "properties": map[string]any{}}
		}
		out = append(out, Tool{Name: name, Description: desc, Parameters: params})
	}
	return out, nil
}

// AdaptTools compacts tool names/descriptions/argument names for small models.
func AdaptTools(tools []Tool, opts AdaptOptions) *Adaptation {
	if opts.MaxDescriptionChars <= 0 {
		opts.MaxDescriptionChars = 120
	}
	if opts.MaxNameLen <= 0 {
		opts.MaxNameLen = 32
	}
	a := &Adaptation{ToolMap: make(map[string]string, len(tools))}
	usedTools := map[string]int{}
	for _, t := range tools {
		originalName := strings.TrimSpace(t.Name)
		compactName := simpleName(originalName, opts.MaxNameLen)
		if n := usedTools[compactName]; n > 0 {
			usedTools[compactName] = n + 1
			compactName = fmt.Sprintf("%s_%d", compactName, n+1)
		} else {
			usedTools[compactName] = 1
		}
		origParams := Schema(cloneValue(map[string]any(t.Parameters)).(map[string]any))
		adapted, argMap, required := adaptSchema(origParams, opts)
		at := AdaptedTool{
			OriginalName:       originalName,
			Name:               compactName,
			Description:        compactDescription(t.Description, opts.MaxDescriptionChars),
			Parameters:         adapted,
			OriginalParameters: origParams,
			ArgMap:             argMap,
			Required:           required,
		}
		a.Tools = append(a.Tools, at)
		a.ToolMap[compactName] = originalName
	}
	return a
}

func adaptSchema(orig Schema, opts AdaptOptions) (Schema, map[string]string, []string) {
	adapted := Schema(cloneValue(map[string]any(orig)).(map[string]any))
	compactSchemaDescriptions(adapted, opts.MaxDescriptionChars)
	argMap := map[string]string{}
	var adaptedRequired []string

	if props, ok := adapted["properties"].(map[string]any); ok {
		origProps, _ := orig["properties"].(map[string]any)
		origKeys := make([]string, 0, len(props))
		for k := range props {
			origKeys = append(origKeys, k)
		}
		sort.Strings(origKeys)
		used := map[string]int{}
		newProps := make(map[string]any, len(props))
		for _, origKey := range origKeys {
			val := props[origKey]
			newKey := simpleName(origKey, opts.MaxNameLen)
			if n := used[newKey]; n > 0 {
				used[newKey] = n + 1
				newKey = fmt.Sprintf("%s_%d", newKey, n+1)
			} else {
				used[newKey] = 1
			}
			argMap[newKey] = origKey
			newProps[newKey] = val
			_ = origProps
		}
		adapted["properties"] = newProps
	}
	if req, ok := orig["required"].([]any); ok {
		for _, r := range req {
			s, ok := r.(string)
			if !ok {
				continue
			}
			for adaptedKey, origKey := range argMap {
				if origKey == s {
					adaptedRequired = append(adaptedRequired, adaptedKey)
					break
				}
			}
		}
		sort.Strings(adaptedRequired)
		adapted["required"] = stringSliceToAny(adaptedRequired)
	}
	if _, ok := adapted["type"]; !ok {
		if _, hasProps := adapted["properties"]; hasProps {
			adapted["type"] = "object"
		}
	}
	return adapted, argMap, adaptedRequired
}

func compactSchemaDescriptions(v any, max int) {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if k == "description" {
				if s, ok := val.(string); ok {
					x[k] = compactDescription(s, max)
					continue
				}
			}
			compactSchemaDescriptions(val, max)
		}
	case []any:
		for _, val := range x {
			compactSchemaDescriptions(val, max)
		}
	}
}

func compactDescription(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if max > 0 && len(s) > max {
		if max > 3 {
			s = strings.TrimSpace(s[:max-3]) + "..."
		} else {
			s = s[:max]
		}
	}
	return s
}

// SystemPrompt renders a compact, plain-text tool protocol for small models.
func (a *Adaptation) SystemPrompt() string {
	var b strings.Builder
	b.WriteString("You can call one tool. To call it, output a single line:\n")
	b.WriteString("TOOL_CALL {\"name\":\"<tool>\",\"arguments\":{...}}\n")
	b.WriteString("Do not use Markdown or add prose around TOOL_CALL. If no tool is needed, answer normally.\n\n")
	b.WriteString(a.toolListText())
	return b.String()
}

// SystemPromptJSON is the constrained-decoding variant: the model must return
// one JSON object, either a tool call or a direct answer.
func (a *Adaptation) SystemPromptJSON() string {
	var b strings.Builder
	b.WriteString("You can call one tool. Return only one JSON object, with no Markdown or extra text.\n")
	b.WriteString("To call a tool: {\"name\":\"<tool>\",\"arguments\":{...}}\n")
	b.WriteString("You MUST call a tool when the request asks for live, file, stored, or computed data a tool can provide; never invent tool results. Only use {\"answer\":\"<brief answer>\"} for general chat when no tool applies.\n\n")
	b.WriteString(a.toolListText())
	return b.String()
}

func (a *Adaptation) toolListText() string {
	var b strings.Builder
	b.WriteString("Tools:\n")
	for _, t := range a.Tools {
		b.WriteString("- ")
		b.WriteString(t.Name)
		if t.Description != "" {
			b.WriteString(": ")
			b.WriteString(t.Description)
		}
		b.WriteString("\n  args: ")
		b.WriteString(renderArgsCompact(t.Parameters, t.Required))
		b.WriteString("\n")
	}
	return b.String()
}

func renderArgsCompact(s Schema, required []string) string {
	props, _ := s["properties"].(map[string]any)
	if len(props) == 0 {
		return "{}"
	}
	reqSet := map[string]bool{}
	for _, r := range required {
		reqSet[r] = true
	}
	keys := make([]string, 0, len(props))
	for k := range props {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		ps, _ := props[k].(map[string]any)
		typ := "value"
		if t, ok := ps["type"].(string); ok && t != "" {
			typ = t
		}
		if en, ok := ps["enum"].([]any); ok && len(en) > 0 {
			vals := make([]string, 0, len(en))
			for _, e := range en {
				vals = append(vals, fmt.Sprint(e))
			}
			typ += " enum[" + strings.Join(vals, ",") + "]"
		}
		if typ == "array" {
			if items, ok := ps["items"].(map[string]any); ok {
				if it, ok := items["type"].(string); ok && it != "" {
					typ = "array<" + it + ">"
				}
			}
		}
		suffix := ""
		if reqSet[k] {
			suffix = " required"
		}
		parts = append(parts, fmt.Sprintf("%q: %s%s", k, typ, suffix))
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

// Restore maps an adapted tool call back to the original tool/argument names
// and validates it against the original schema.
func (a *Adaptation) Restore(call ToolCall) (ToolCall, error) {
	var target *AdaptedTool
	for i := range a.Tools {
		if a.Tools[i].Name == call.Name {
			target = &a.Tools[i]
			break
		}
	}
	if target == nil {
		return ToolCall{}, fmt.Errorf("unknown adapted tool %q", call.Name)
	}
	args := make(map[string]any, len(call.Arguments))
	for k, v := range call.Arguments {
		orig, ok := target.ArgMap[k]
		if !ok {
			// Allow original names through for compatibility, but map adapted ones.
			orig = k
		}
		args[orig] = v
	}
	restored := ToolCall{Name: target.OriginalName, Arguments: args}
	if err := ValidateArguments(restored.Arguments, target.OriginalParameters); err != nil {
		return ToolCall{}, err
	}
	return restored, nil
}

// Resolve restores and validates a call against the original tool schema.
func (a *Adaptation) Resolve(call ToolCall) (ToolCall, error) { return a.Restore(call) }

// ValidateCallAgainstTools validates a raw (unadapted) tool call.
func ValidateCallAgainstTools(tools []Tool, call ToolCall) error {
	for _, t := range tools {
		if t.Name == call.Name {
			return ValidateArguments(call.Arguments, t.Parameters)
		}
	}
	return fmt.Errorf("unknown tool %q", call.Name)
}

func simpleName(s string, max int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "arg"
	}
	var b strings.Builder
	var prevLower bool
	for _, r := range s {
		switch {
		case unicode.IsUpper(r):
			if prevLower {
				b.WriteByte('_')
			}
			b.WriteRune(unicode.ToLower(r))
			prevLower = false
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(unicode.ToLower(r))
			prevLower = unicode.IsLetter(r) || unicode.IsDigit(r)
		default:
			b.WriteByte('_')
			prevLower = false
		}
	}
	out := strings.Trim(strings.Join(strings.FieldsFunc(b.String(), func(r rune) bool { return r == '_' }), "_"), "_")
	if out == "" {
		out = "arg"
	}
	if out[0] >= '0' && out[0] <= '9' {
		out = "t_" + out
	}
	if max > 0 && len(out) > max {
		out = strings.TrimRight(out[:max], "_")
	}
	return out
}

func stringSliceToAny(in []string) []any {
	out := make([]any, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
}

// ToolHints renders a compact one-line summary of original tool names/args for
// repair feedback prompts.
func ToolHints(tools []Tool) string {
	parts := make([]string, 0, len(tools))
	for _, t := range tools {
		req, _ := schemaStrings(t.Parameters["required"])
		parts = append(parts, fmt.Sprintf("%s(%s)", t.Name, renderArgsCompact(t.Parameters, req)))
	}
	return strings.Join(parts, "; ")
}

// ToolHints renders a compact summary of the adapted tool names/args.
func (a *Adaptation) ToolHints() string {
	parts := make([]string, 0, len(a.Tools))
	for _, t := range a.Tools {
		parts = append(parts, fmt.Sprintf("%s(%s)", t.Name, renderArgsCompact(t.Parameters, t.Required)))
	}
	return strings.Join(parts, "; ")
}

// StructuredResponseFormat builds an OpenAI response_format json_schema union:
// either an adapted tool call {"name":...,"arguments":...} or {"answer":...}.
func StructuredResponseFormat(a *Adaptation) map[string]any {
	branches := make([]any, 0, len(a.Tools)+1)
	for _, t := range a.Tools {
		branches = append(branches, map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name":      map[string]any{"type": "string", "enum": []any{t.Name}},
				"arguments": map[string]any(t.Parameters),
			},
			"required":             []any{"name", "arguments"},
			"additionalProperties": false,
		})
	}
	branches = append(branches, map[string]any{
		"type": "object",
		"properties": map[string]any{
			"answer": map[string]any{"type": "string"},
		},
		"required":             []any{"answer"},
		"additionalProperties": false,
	})
	return map[string]any{
		"type": "json_schema",
		"json_schema": map[string]any{
			"name":   "goedgeinfer_tool_or_answer",
			"strict": true,
			"schema": map[string]any{"anyOf": branches},
		},
	}
}

// ParseJSONAnswer extracts the answer string from a constrained {"answer":...}
// response. It returns false if the text is not such an object.
func ParseJSONAnswer(text string) (string, bool) {
	raw := []byte(strings.TrimSpace(text))
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return "", false
	}
	a, ok := obj["answer"]
	if !ok {
		return "", false
	}
	var s string
	if err := json.Unmarshal(a, &s); err != nil {
		return "", false
	}
	return s, true
}

func cloneValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(x))
		for k, val := range x {
			m[k] = cloneValue(val)
		}
		return m
	case Schema:
		return cloneValue(map[string]any(x))
	case []any:
		s := make([]any, len(x))
		for i, val := range x {
			s[i] = cloneValue(val)
		}
		return s
	default:
		return x
	}
}
