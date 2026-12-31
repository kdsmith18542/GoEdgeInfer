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
