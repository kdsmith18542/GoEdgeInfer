package main

import (
	"encoding/json"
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
	if len(cases) < 5 {
		t.Fatalf("expected sample cases, got %d", len(cases))
	}
}
