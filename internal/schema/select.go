package schema

import (
	"encoding/json"
	"sort"
	"strings"
	"unicode"
)

var selectStopwords = map[string]bool{
	"a": true, "an": true, "and": true, "are": true, "as": true, "at": true,
	"be": true, "by": true, "can": true, "do": true, "for": true, "from": true,
	"how": true, "i": true, "in": true, "is": true, "it": true, "me": true,
	"my": true, "of": true, "on": true, "or": true, "please": true, "the": true,
	"this": true, "to": true, "what": true, "when": true, "where": true,
	"which": true, "who": true, "why": true, "with": true, "you": true,
}

// SelectTools ranks tools by lexical relevance to query and returns at most max
// tools. It is a deterministic, dependency-free retriever for keeping tool
// catalogs within edge context/memory budgets. max <= 0 or max >= len(tools)
// returns tools unchanged.
func SelectTools(tools []Tool, query string, max int) []Tool {
	if max <= 0 || len(tools) <= max {
		return tools
	}
	qTokens := tokenSet(query)
	if len(qTokens) == 0 {
		return append([]Tool(nil), tools[:max]...)
	}
	type scored struct {
		idx   int
		score float64
	}
	scores := make([]scored, 0, len(tools))
	qLower := strings.ToLower(query)
	for i, t := range tools {
		score := 0.0
		nameLower := strings.ToLower(t.Name)
		if nameLower != "" && strings.Contains(qLower, nameLower) {
			score += 12
		}
		nameTokens := tokenSet(t.Name)
		descTokens := tokenSet(t.Description)
		argTokens := schemaTokens(t.Parameters)
		for qt := range qTokens {
			if nameTokens[qt] {
				score += 6
			}
			if descTokens[qt] {
				score += 1.5
			}
			if argTokens[qt] {
				score += 2.5
			}
			for nt := range nameTokens {
				if strings.HasPrefix(nt, qt) || strings.HasPrefix(qt, nt) {
					score += 1.5
					break
				}
			}
		}
		scores = append(scores, scored{idx: i, score: score})
	}
	sort.SliceStable(scores, func(i, j int) bool {
		if scores[i].score != scores[j].score {
			return scores[i].score > scores[j].score
		}
		return scores[i].idx < scores[j].idx
	})
	out := make([]Tool, 0, max)
	for i := 0; i < max && i < len(scores); i++ {
		out = append(out, tools[scores[i].idx])
	}
	return out
}

func tokenSet(s string) map[string]bool {
	out := map[string]bool{}
	var b strings.Builder
	flush := func() {
		if b.Len() == 0 {
			return
		}
		w := b.String()
		b.Reset()
		if len(w) > 1 && !selectStopwords[w] {
			out[w] = true
		}
	}
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

func schemaTokens(params Schema) map[string]bool {
	out := map[string]bool{}
	if len(params) == 0 {
		return out
	}
	walkSchemaTokens(params, out)
	return out
}

func walkSchemaTokens(v any, out map[string]bool) {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if k == "properties" {
				if props, ok := val.(map[string]any); ok {
					for pname := range props {
						for tok := range tokenSet(pname) {
							out[tok] = true
						}
					}
				}
			}
			if k == "enum" {
				if arr, ok := val.([]any); ok {
					for _, e := range arr {
						if s, ok := e.(string); ok {
							for tok := range tokenSet(s) {
								out[tok] = true
							}
						}
					}
				}
			}
			walkSchemaTokens(val, out)
		}
	case []any:
		for _, val := range x {
			walkSchemaTokens(val, out)
		}
	}
}

// ToolCatalogJSON is an optional helper for tests/debugging.
func ToolCatalogJSON(tools []Tool) ([]byte, error) {
	return json.Marshal(tools)
}
