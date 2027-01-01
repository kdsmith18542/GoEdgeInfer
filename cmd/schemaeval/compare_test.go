package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestCompareSummaries(t *testing.T) {
	before := evalSummary{Mode: "raw", Model: "m", P95: 30, Results: []caseResult{
		{ID: "fixed", Expectation: "sendEmail", ValidateErr: "no tool call found in response", LatencyMS: 10},
		{ID: "still_missed", Expectation: "sendEmail", ValidateErr: "no tool call found in response", LatencyMS: 10},
		{ID: "wrong_args", Expectation: "sendEmail", ValidateErr: "no tool call found in response", LatencyMS: 10},
		{ID: "broken", Expectation: "no_call", Passed: true, LatencyMS: 20},
		{ID: "broken_final", Expectation: "final:42", Passed: true, LatencyMS: 20},
		{ID: "same", Expectation: "sendEmail", Tool: "sendEmail", Passed: true, LatencyMS: 30},
		{ID: "failed_request", Expectation: "sendEmail", ParseError: "HTTP 500", LatencyMS: 40},
	}}
	after := evalSummary{Mode: "raw", Model: "m", P95: 90, Results: []caseResult{
		{ID: "fixed", Expectation: "sendEmail", Tool: "sendEmail", Passed: true, LatencyMS: 40, MissedCallCheck: "recovered", MissedCallMS: 30},
		{ID: "still_missed", Expectation: "sendEmail", ValidateErr: "no tool call found in response", LatencyMS: 20, MissedCallCheck: "not_needed", MissedCallMS: 10},
		{ID: "wrong_args", Expectation: "sendEmail", Tool: "sendEmail", ValidateErr: "argument", LatencyMS: 40, MissedCallCheck: "recovered", MissedCallMS: 30},
		{ID: "broken", Expectation: "no_call", Tool: "sendEmail", ValidateErr: "called a tool", LatencyMS: 70, MissedCallCheck: "recovered", MissedCallMS: 50},
		{ID: "broken_final", Expectation: "final:42", Tool: "sendEmail", ValidateErr: "called a tool", LatencyMS: 40, MissedCallCheck: "recovered", MissedCallMS: 30},
		{ID: "same", Expectation: "sendEmail", Tool: "sendEmail", Passed: true, LatencyMS: 30},
		{ID: "failed_request", Expectation: "sendEmail", ParseError: "HTTP 500", LatencyMS: 40},
	}}
	got, err := compareSummaries(before, after)
	if err != nil {
		t.Fatal(err)
	}
	want := comparison{
		Cases: 7, BeforePassed: 3, AfterPassed: 2,
		Fixed: []string{"fixed"}, Broken: []string{"broken", "broken_final"},
		MissedBefore: []string{"fixed", "still_missed", "wrong_args"}, MissedAfter: []string{"still_missed"},
		WrongExtraCalls: []string{"wrong_args", "broken", "broken_final"},
		BeforeMeanMS:    20, AfterMeanMS: 40, BeforeP95MS: 30, AfterP95MS: 90,
		Checks: map[string]int{"recovered": 4, "not_needed": 1}, CheckMeanMS: 30, CheckMaxMS: 50,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
	var out bytes.Buffer
	got.print(&out)
	for _, line := range []string{"passed               3 -> 2", "wrong extra calls    3  wrong_args, broken, broken_final", "recovered 4, not needed 1"} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("output is missing %q:\n%s", line, out.String())
		}
	}
}

func TestCompareSummariesRejectsDifferentRuns(t *testing.T) {
	base := evalSummary{Mode: "raw", Model: "m", Results: []caseResult{{ID: "a", Expectation: "x"}}}
	for name, other := range map[string]evalSummary{
		"mode":  {Mode: "constrained", Model: "m", Results: base.Results},
		"model": {Mode: "raw", Model: "n", Results: base.Results},
		"count": {Mode: "raw", Model: "m", Results: append([]caseResult{{ID: "b"}}, base.Results...)},
		"case":  {Mode: "raw", Model: "m", Results: []caseResult{{ID: "b", Expectation: "x"}}},
	} {
		if _, err := compareSummaries(base, other); err == nil {
			t.Errorf("%s mismatch accepted", name)
		}
	}
}

func TestLoadSummary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.json")
	for content, ok := range map[string]bool{
		`{"mode":"raw","results":[{"id":"a"}]}`: true,
		`{"mode":"raw"}`:                        false,
		`not json`:                              false,
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadSummary(path); (err == nil) != ok {
			t.Errorf("loadSummary(%q) err=%v", content, err)
		}
	}
}

func TestRunCaseRecordsMissedCallCheck(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-GoEdgeInfer-Missed-Call-Check", "not_needed")
		w.Header().Set("X-GoEdgeInfer-Missed-Call-Ms", "12")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"Hello."}}]}`))
	}))
	defer srv.Close()
	cases, err := loadCases("../../scripts/schema_eval_cases_restraint.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	mi, _ := parseMode("raw")
	res, err := runCase(&http.Client{Timeout: 5 * time.Second}, srv.URL, "m", "raw", mi, 50, 1, cases[0])
	if err != nil || !res.Passed || res.MissedCallCheck != "not_needed" || res.MissedCallMS != 12 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestRestraintCases(t *testing.T) {
	cases, err := loadCases("../../scripts/schema_eval_cases_restraint.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, c := range cases {
		if seen[c.ID] || !c.Expect.NoCall {
			t.Errorf("case %q is duplicated or does not expect no_call", c.ID)
		}
		seen[c.ID] = true
		if _, err := parseToolsForTest(string(c.Tools)); err != nil {
			t.Errorf("case %q tools: %v", c.ID, err)
		}
	}
	if len(cases) != 18 {
		t.Errorf("expected 18 restraint cases, got %d", len(cases))
	}
}
