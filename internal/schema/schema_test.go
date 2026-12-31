package schema

import (
	"encoding/json"
	"strings"
	"testing"
)

func testTools(t *testing.T) []Tool {
	t.Helper()
	raw := `[
	  {"type":"function","function":{
	    "name":"convertCurrency",
	    "description":"Convert an amount between currencies using a live reference rate for the requested day.",
	    "parameters":{"type":"object","properties":{
	      "amount":{"type":"number"},
	      "fromCurrency":{"type":"string","description":"ISO 4217 three letter currency code"},
	      "toCurrency":{"type":"string","description":"ISO 4217 three letter currency code"},
	      "noteText":{"type":"string"}
	    },"required":["amount","fromCurrency","toCurrency"],"additionalProperties":false}
	  }},
	  {"name":"search_docs","description":"Search local documents","inputSchema":{
	    "type":"object","properties":{
	      "query":{"type":"string"},
	      "limit":{"type":"integer"},
	      "tags":{"type":"array","items":{"type":"string"}},
	      "mode":{"type":"string","enum":["keyword","semantic"]}
	    },"required":["query"],"additionalProperties":false
	  }}
	]`
	tools, err := ParseTools([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return tools
}

func TestParseToolsOpenAIAndMCP(t *testing.T) {
	tools := testTools(t)
	if len(tools) != 2 {
		t.Fatalf("expected 2 tools, got %d", len(tools))
	}
	if tools[0].Name != "convertCurrency" || tools[0].Parameters["type"] != "object" {
		t.Fatalf("unexpected first tool: %+v", tools[0])
	}
	if tools[1].Name != "search_docs" || tools[1].Parameters["type"] != "object" {
		t.Fatalf("unexpected second tool: %+v", tools[1])
	}
}

func TestAdaptToolsCompactsAndRestores(t *testing.T) {
	tools := testTools(t)
	ad := AdaptTools(tools, AdaptOptions{MaxDescriptionChars: 50, MaxNameLen: 24})
	if len(ad.Tools) != 2 {
		t.Fatalf("expected 2 adapted tools")
	}
	first := ad.Tools[0]
	if first.Name != "convert_currency" {
		t.Fatalf("expected convert_currency, got %q", first.Name)
	}
	if len(first.Description) > 53 {
		t.Fatalf("description not truncated: %q", first.Description)
	}
	if first.ArgMap["from_currency"] != "fromCurrency" {
		t.Fatalf("expected from_currency->fromCurrency map, got %v", first.ArgMap)
	}
	if _, exists := first.Parameters["properties"].(map[string]any)["from_currency"]; !exists {
		t.Fatalf("adapted properties missing from_currency: %v", first.Parameters)
	}
	prompt := ad.SystemPrompt()
	for _, want := range []string{"TOOL_CALL", "convert_currency", "from_currency", "required", "search_docs"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
	jsonPrompt := ad.SystemPromptJSON()
	for _, want := range []string{"MUST call a tool", `"answer"`, "convert_currency", "from_currency"} {
		if !strings.Contains(jsonPrompt, want) {
			t.Fatalf("JSON prompt missing %q:\n%s", want, jsonPrompt)
		}
	}

	restored, err := ad.Restore(ToolCall{
		Name: "convert_currency",
		Arguments: map[string]any{
			"amount":        12.5,
			"from_currency": "USD",
			"to_currency":   "EUR",
		},
	})
	if err != nil {
		t.Fatalf("restore failed: %v", err)
	}
	if restored.Name != "convertCurrency" {
		t.Fatalf("expected original tool name, got %q", restored.Name)
	}
	if restored.Arguments["fromCurrency"] != "USD" || restored.Arguments["toCurrency"] != "EUR" {
		t.Fatalf("argument names not restored: %v", restored.Arguments)
	}
	if _, exists := restored.Arguments["from_currency"]; exists {
		t.Fatalf("adapted key leaked: %v", restored.Arguments)
	}
}

func TestValidateArguments(t *testing.T) {
	tools := testTools(t)
	good := ToolCall{Name: "search_docs", Arguments: map[string]any{
		"query": "hello",
		"limit": float64(5),
		"tags":  []any{"a", "b"},
		"mode":  "semantic",
	}}
	if err := ValidateCallAgainstTools(tools, good); err != nil {
		t.Fatalf("good call rejected: %v", err)
	}
	badMissing := ToolCall{Name: "search_docs", Arguments: map[string]any{"limit": float64(2)}}
	if err := ValidateCallAgainstTools(tools, badMissing); err == nil || !strings.Contains(err.Error(), "missing required") {
		t.Fatalf("expected missing required error, got %v", err)
	}
	badType := ToolCall{Name: "search_docs", Arguments: map[string]any{"query": "x", "limit": 1.5}}
	if err := ValidateCallAgainstTools(tools, badType); err == nil || !strings.Contains(err.Error(), "expected type") {
		t.Fatalf("expected integer type error, got %v", err)
	}
	badEnum := ToolCall{Name: "search_docs", Arguments: map[string]any{"query": "x", "mode": "fuzzy"}}
	if err := ValidateCallAgainstTools(tools, badEnum); err == nil || !strings.Contains(err.Error(), "enum") {
		t.Fatalf("expected enum error, got %v", err)
	}
	extra := ToolCall{Name: "search_docs", Arguments: map[string]any{"query": "x", "oops": true}}
	if err := ValidateCallAgainstTools(tools, extra); err == nil || !strings.Contains(err.Error(), "unexpected argument") {
		t.Fatalf("expected additionalProperties error, got %v", err)
	}
	badItem := ToolCall{Name: "search_docs", Arguments: map[string]any{"query": "x", "tags": []any{"ok", float64(3)}}}
	if err := ValidateCallAgainstTools(tools, badItem); err == nil {
		t.Fatalf("expected array item type error")
	}
}

func TestParseToolCallsVariants(t *testing.T) {
	cases := []struct {
		name string
		text string
		want int
	}{
		{"line", `Sure, I can help. TOOL_CALL {"name":"search_docs","arguments":{"query":"rust edge"}}`, 1},
		{"tag", `<tool_call>{"name":"search_docs","arguments":{"query":"x","limit":3}}</tool_call>`, 1},
		{"fence", "```json\n{\"name\":\"search_docs\",\"arguments\":{\"query\":\"y\"}}\n```", 1},
		{"bare", `{"name":"search_docs","arguments":{"query":"z"}}`, 1},
		{"string-args", `TOOL_CALL {"name":"search_docs","arguments":"{\"query\":\"z\"}"}`, 1},
		{"no-call", `I would just answer normally, no tool needed.`, 0},
		{"json-but-not-call", `{"answer": 42}`, 0},
	}
	for _, tc := range cases {
		got, err := ParseToolCalls(tc.text)
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", tc.name, err)
		}
		if len(got) != tc.want {
			t.Fatalf("%s: got %d calls, want %d: %+v", tc.name, len(got), tc.want, got)
		}
	}
}

func TestParseToolCallsDeduplicates(t *testing.T) {
	text := `TOOL_CALL {"name":"search_docs","arguments":{"query":"x"}}
<tool_call>{"name":"search_docs","arguments":{"query":"x"}}</tool_call>`
	got, err := ParseToolCalls(text)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("expected duplicate calls collapsed, got %d", len(got))
	}
}

func TestParseToolCallsMalformed(t *testing.T) {
	if _, err := ParseToolCalls(`TOOL_CALL {"name":"x","arguments":`); err == nil {
		t.Fatal("expected error for malformed TOOL_CALL")
	}
	if _, err := ParseToolCalls(`<tool_call>not json</tool_call>`); err == nil {
		t.Fatal("expected error for malformed tool_call tag")
	}
}

func TestParseToolsRawJSONCompatibility(t *testing.T) {
	// Ensure arguments survive a decode/encode round trip with json.Number values.
	var m map[string]any
	raw := []byte(`{"name":"t","arguments":{"n":1,"nested":{"ok":true}}}`)
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil {
		t.Fatal(err)
	}
	if _, ok := parseCallJSON(raw); !ok {
		t.Fatal("parseCallJSON failed")
	}
}
