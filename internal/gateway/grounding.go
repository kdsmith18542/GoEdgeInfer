package gateway

import (
	"encoding/json"
	"math/big"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var (
	// factNumberOnly matches a standalone decimal number, optionally grouped
	// with commas (for example "12.50" or "1,234.5").
	factNumberOnly = regexp.MustCompile(`^-?\d[\d,]*(?:\.\d+)?$`)
	// factNumberInText finds decimal numbers inside free text.
	factNumberInText = regexp.MustCompile(`-?\d[\d,]*(?:\.\d+)?`)
	// factCodeInText finds acronyms such as LRU/TTL and identifiers containing
	// digits such as C-42 or INV-2048 inside free text.
	factCodeInText = regexp.MustCompile(`\b(?:[A-Z]{2,}[A-Z0-9_-]*|[A-Za-z][A-Za-z0-9_-]*\d[A-Za-z0-9_-]*)\b`)
)

type groundingFact struct {
	display string
	key     string
	num     *big.Rat
}

// parseFactNumber parses a plain decimal number (commas allowed) into an exact
// rational so "12.50" and "12.5" compare equal.
func parseFactNumber(raw string) (*big.Rat, bool) {
	s := strings.TrimSpace(raw)
	if !factNumberOnly.MatchString(s) {
		return nil, false
	}
	s = strings.ReplaceAll(s, ",", "")
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return nil, false
	}
	return r, true
}

func addGroundingFact(facts map[string]groundingFact, raw string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return
	}
	if num, ok := parseFactNumber(raw); ok {
		key := "num:" + num.RatString()
		if _, exists := facts[key]; !exists {
			facts[key] = groundingFact{display: raw, key: key, num: num}
		}
		return
	}
	if len(raw) < 2 {
		return
	}
	key := "str:" + strings.ToLower(raw)
	if _, exists := facts[key]; !exists {
		facts[key] = groundingFact{display: raw, key: key}
	}
}

func hasAlnum(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			return true
		}
	}
	return false
}

func collectFreeTextFacts(text string, facts map[string]groundingFact) {
	for _, m := range factNumberInText.FindAllString(text, -1) {
		addGroundingFact(facts, m)
	}
	for _, m := range factCodeInText.FindAllString(text, -1) {
		addGroundingFact(facts, m)
	}
}

func collectStringFacts(s string, facts map[string]groundingFact) {
	s = strings.TrimSpace(s)
	if s == "" {
		return
	}
	if !strings.ContainsAny(s, " \t\r\n") {
		if _, ok := parseFactNumber(s); ok {
			addGroundingFact(facts, s)
			return
		}
		token := strings.Trim(s, ".,;:!?()[]{}\"'")
		if len(token) >= 2 && len(token) <= 64 && hasAlnum(token) {
			addGroundingFact(facts, token)
			return
		}
	}
	collectFreeTextFacts(s, facts)
}

func collectValueFacts(v any, facts map[string]groundingFact) {
	switch x := v.(type) {
	case map[string]any:
		for _, child := range x {
			collectValueFacts(child, facts)
		}
	case []any:
		for _, child := range x {
			collectValueFacts(child, facts)
		}
	case json.Number:
		addGroundingFact(facts, x.String())
	case float64:
		addGroundingFact(facts, strconv.FormatFloat(x, 'f', -1, 64))
	case string:
		collectStringFacts(x, facts)
	}
}

// collectToolFacts extracts salient fact tokens (numbers, short string values,
// acronyms, identifiers) from JSON tool result payloads.
func collectToolFacts(results []string) map[string]groundingFact {
	facts := make(map[string]groundingFact)
	for _, raw := range results {
		dec := json.NewDecoder(strings.NewReader(raw))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err != nil {
			collectFreeTextFacts(raw, facts)
			continue
		}
		collectValueFacts(v, facts)
	}
	return facts
}

func isWordByte(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

// factMatches reports whether text contains the fact. Numeric facts are
// compared numerically; string facts are matched case-insensitively on token
// boundaries.
func factMatches(text string, f groundingFact) bool {
	if f.num != nil {
		for _, m := range factNumberInText.FindAllString(text, -1) {
			n, ok := parseFactNumber(m)
			if ok && n.Cmp(f.num) == 0 {
				return true
			}
		}
		return false
	}
	lowerText := strings.ToLower(text)
	token := strings.ToLower(strings.TrimPrefix(f.key, "str:"))
	if token == "" {
		return true
	}
	start := 0
	for start <= len(lowerText) {
		idx := strings.Index(lowerText[start:], token)
		if idx < 0 {
			return false
		}
		abs := start + idx
		beforeOK := abs == 0 || !isWordByte(token[0]) || !isWordByte(lowerText[abs-1])
		after := abs + len(token)
		afterOK := after >= len(lowerText) || !isWordByte(token[len(token)-1]) || !isWordByte(lowerText[after])
		if beforeOK && afterOK {
			return true
		}
		start = abs + 1
	}
	return false
}

// missingGroundingFacts returns tool-result facts absent from content and not
// already supplied in the user's own messages.
func missingGroundingFacts(content string, toolResults []string, userText string) []string {
	facts := collectToolFacts(toolResults)
	missing := make([]string, 0, len(facts))
	for _, f := range facts {
		if factMatches(userText, f) {
			continue
		}
		if factMatches(content, f) {
			continue
		}
		missing = append(missing, f.display)
	}
	sort.Strings(missing)
	return missing
}

func formatMissingFacts(missing []string) string {
	const maxShown = 12
	if len(missing) <= maxShown {
		return strings.Join(missing, ", ")
	}
	return strings.Join(missing[:maxShown], ", ") + " (+" + strconv.Itoa(len(missing)-maxShown) + " more)"
}

func groundingRepairText(missing []string) string {
	return "Your previous answer omitted required facts from the tool results: " +
		formatMissingFacts(missing) +
		". Rewrite the final answer grounded in the tool results and include these exact values. Do not call another tool."
}

func allUserText(messages []Message) string {
	var b strings.Builder
	for _, m := range messages {
		if !strings.EqualFold(m.Role, "user") {
			continue
		}
		if s, ok := m.Content.(string); ok {
			b.WriteString(s)
		} else if m.Content != nil {
			if raw, err := json.Marshal(m.Content); err == nil {
				b.Write(raw)
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}
