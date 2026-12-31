package schema

import (
	"fmt"
	"testing"
)

func largeTestTools(n int) []Tool {
	tools := make([]Tool, 0, n+1)
	for i := 0; i < n; i++ {
		tools = append(tools, Tool{
			Name:        fmt.Sprintf("utility_tool_%03d", i),
			Description: "Miscellaneous helper operation for general purpose tasks.",
			Parameters: Schema{
				"type": "object",
				"properties": map[string]any{
					"input": map[string]any{"type": "string"},
				},
			},
		})
	}
	tools = append(tools, Tool{
		Name:        "lookup_invoice",
		Description: "Look up an invoice by invoice ID.",
		Parameters: Schema{
			"type": "object",
			"properties": map[string]any{
				"invoice_id": map[string]any{"type": "string"},
			},
			"required": []any{"invoice_id"},
		},
	})
	return tools
}

func TestSelectToolsFindsRelevantInLargeCatalog(t *testing.T) {
	tools := largeTestTools(100)
	selected := SelectTools(tools, "Look up invoice INV-2048 for customer", 5)
	if len(selected) != 5 {
		t.Fatalf("expected 5 selected, got %d", len(selected))
	}
	found := false
	for _, tool := range selected {
		if tool.Name == "lookup_invoice" {
			found = true
		}
	}
	if !found {
		t.Fatalf("relevant tool not selected: %+v", selected)
	}
}

func TestSelectToolsBounds(t *testing.T) {
	tools := largeTestTools(10)
	if got := SelectTools(tools, "anything", 0); len(got) != len(tools) {
		t.Fatalf("max=0 should return all, got %d", len(got))
	}
	if got := SelectTools(tools, "anything", 99); len(got) != len(tools) {
		t.Fatalf("max>len should return all, got %d", len(got))
	}
	if got := SelectTools(tools, "!!!", 3); len(got) != 3 {
		t.Fatalf("empty-token query should return first max, got %d", len(got))
	}
}

func TestSelectToolsShortNameWordBoundary(t *testing.T) {
	tools := []Tool{
		{
			Name:        "ls",
			Description: "List files",
			Parameters:  Schema{"type": "object", "properties": map[string]any{}},
		},
		{
			Name:        "get_weather",
			Description: "Get weather for a city.",
			Parameters: Schema{
				"type": "object",
				"properties": map[string]any{
					"city": map[string]any{"type": "string"},
				},
			},
		},
	}
	selected := SelectTools(tools, "What tools are available for weather?", 1)
	if len(selected) != 1 || selected[0].Name != "get_weather" {
		t.Fatalf("expected get_weather (not substring-matched ls), got %+v", selected)
	}
	// An exact standalone mention still gets the full-name boost.
	if got := SelectTools(tools, "Use ls to inspect the directory", 1); len(got) != 1 || got[0].Name != "ls" {
		t.Fatalf("expected exact ls mention to select ls, got %+v", got)
	}
}

func TestSelectToolsCamelCaseTokens(t *testing.T) {
	tools := make([]Tool, 0, 60)
	for i := 0; i < 59; i++ {
		tools = append(tools, Tool{
			Name:        fmt.Sprintf("catalog_helper_%03d", i),
			Description: "General miscellaneous helper operation for unrelated everyday tasks.",
			Parameters: Schema{
				"type": "object",
				"properties": map[string]any{
					"value": map[string]any{"type": "string"},
				},
			},
		})
	}
	tools = append(tools, Tool{
		Name:        "fetchInvoiceDetails",
		Description: "Retrieve a stored billing record.",
		Parameters: Schema{
			"type": "object",
			"properties": map[string]any{
				"documentId": map[string]any{"type": "string"},
			},
		},
	})
	selected := SelectTools(tools, "Show invoice details for document 42", 2)
	found := false
	for _, tool := range selected {
		if tool.Name == "fetchInvoiceDetails" {
			found = true
		}
	}
	if !found {
		t.Fatalf("camelCase tool name not matched: %+v", selected)
	}
}

func TestSelectToolsNearNameDistractors(t *testing.T) {
	target := Tool{
		Name:        "lookup_invoice",
		Description: "Look up an invoice by invoice ID.",
		Parameters: Schema{
			"type": "object",
			"properties": map[string]any{
				"invoice_id": map[string]any{"type": "string"},
			},
			"required": []any{"invoice_id"},
		},
	}
	distractorSuffixes := []string{"draft", "archive", "history", "preview", "template", "export", "notes", "batch"}
	tools := make([]Tool, 0, len(distractorSuffixes)+1)
	for _, suffix := range distractorSuffixes {
		tools = append(tools, Tool{
			Name:        "lookup_invoice_" + suffix,
			Description: "Look up an archived invoice by invoice ID.",
			Parameters: Schema{
				"type": "object",
				"properties": map[string]any{
					"invoice_id": map[string]any{"type": "string"},
				},
				"required": []any{"invoice_id"},
			},
		})
	}
	// Put distractors first to verify specificity beats stable-order ties.
	tools = append(tools, target)
	selected := SelectTools(tools, "Look up invoice INV-2048.", 3)
	if len(selected) == 0 || selected[0].Name != "lookup_invoice" {
		t.Fatalf("near-name distractor outranked target: %+v", selected)
	}
}
