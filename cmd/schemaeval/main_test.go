package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestValuesEqualNormalizesNumbers(t *testing.T) {
	cases := []struct {
		a, b any
		want bool
	}{
		{json.Number("5"), float64(5), true},
		{json.Number("5"), float64(6), false},
		{"USD", "USD", true},
		{map[string]any{"x": json.Number("1")}, map[string]any{"x": float64(1)}, true},
	}
	for _, tc := range cases {
		if got := valuesEqual(tc.a, tc.b); got != tc.want {
			t.Fatalf("valuesEqual(%v,%v)=%v want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestLoadCasesSample(t *testing.T) {
	cases, err := loadCases("../../scripts/schema_eval_cases.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) < 30 {
		t.Fatalf("expected expanded sample cases, got %d", len(cases))
	}
}

func TestAllEvalCasesUniqueAndValid(t *testing.T) {
	cases, err := loadCases("../../scripts/schema_eval_cases.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != 50 {
		t.Fatalf("expected 50 eval cases, got %d", len(cases))
	}
	seen := make(map[string]bool, len(cases))
	for _, c := range cases {
		if seen[c.ID] {
			t.Fatalf("duplicate case id %q", c.ID)
		}
		seen[c.ID] = true
		tools, err := parseToolsForTest(string(c.Tools))
		if err != nil {
			t.Fatalf("case %s tools: %v", c.ID, err)
		}
		if c.Expect.Tool != "" {
			found := false
			for _, tool := range tools {
				if tool.Name == c.Expect.Tool {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("case %s expects unknown tool %q", c.ID, c.Expect.Tool)
			}
		}
	}
}

func TestParseMode(t *testing.T) {
	for _, m := range []string{"raw", "native-repair", "native-adapted", "native-adapted-repair", "adapted", "constrained", "repair", "constrained-repair"} {
		if _, err := parseMode(m); err != nil {
			t.Fatalf("mode %q rejected: %v", m, err)
		}
	}
	if _, err := parseMode("bogus"); err == nil {
		t.Fatal("expected invalid mode error")
	}
}

func TestParseProcStatusMemory(t *testing.T) {
	status := "Name:\tllama-server\nVmHWM:\t  764000 kB\nVmRSS:\t  610000 kB\n"
	rss, hwm, err := parseProcStatusMemory(status)
	if err != nil {
		t.Fatal(err)
	}
	if rss < 590 || rss > 600 || hwm < 740 || hwm > 750 {
		t.Fatalf("unexpected memory parse rss=%.1f hwm=%.1f", rss, hwm)
	}
}

func TestStructuredResponseFormat(t *testing.T) {
	raw := `[{"type":"function","function":{"name":"convertCurrency","description":"convert",
		"parameters":{"type":"object","properties":{"amount":{"type":"number"},"fromCurrency":{"type":"string"}},
		"required":["amount","fromCurrency"],"additionalProperties":false}}}]`
	tools, err := parseToolsForTest(raw)
	if err != nil {
		t.Fatal(err)
	}
	ad := adaptToolsForTest(tools)
	rf := structuredResponseFormat(ad)
	b, err := json.Marshal(rf)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{`"anyOf"`, `"convert_currency"`, `"arguments"`, `"answer"`} {
		if !strings.Contains(s, want) {
			t.Fatalf("response format missing %s: %s", want, s)
		}
	}
}

func TestLoadFollowupCases(t *testing.T) {
	cases, err := loadCases("../../scripts/schema_eval_cases_followup.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != 5 {
		t.Fatalf("expected 5 followup cases, got %d", len(cases))
	}
}

func TestScoreChoiceFinalContains(t *testing.T) {
	choice := responseChoice{}
	choice.Message.Content = "The balance is 12.50 USD."
	passed, _, _, parseErr, valErr := scoreChoice(modeInfo{}, nil, nil, expectation{FinalContains: []string{"12.50", "usd"}}, choice)
	if !passed || parseErr != "" || valErr != "" {
		t.Fatalf("expected pass, got passed=%v parse=%q val=%q", passed, parseErr, valErr)
	}
	passed, _, _, _, valErr = scoreChoice(modeInfo{}, nil, nil, expectation{FinalContains: []string{"99.99"}}, choice)
	if passed || valErr == "" {
		t.Fatalf("expected final_contains failure, got passed=%v valErr=%q", passed, valErr)
	}
}
