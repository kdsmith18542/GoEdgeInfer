package main

import "github.com/kdsmith18542/GoEdgeInfer/internal/schema"

func parseToolsForTest(raw string) ([]schema.Tool, error) {
	return schema.ParseTools([]byte(raw))
}

func adaptToolsForTest(tools []schema.Tool) *schema.Adaptation {
	return schema.AdaptTools(tools, schema.AdaptOptions{})
}
