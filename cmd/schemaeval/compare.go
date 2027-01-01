package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

// evalSummary is the part of a --json-out file needed for a comparison.
type evalSummary struct {
	Mode    string       `json:"mode"`
	Model   string       `json:"model"`
	P95     int64        `json:"p95_latency_ms"`
	Results []caseResult `json:"results"`
}

// comparison describes how a run differs from a baseline over the same cases.
type comparison struct {
	Cases        int `json:"cases"`
	BeforePassed int `json:"before_passed"`
	AfterPassed  int `json:"after_passed"`
	// Fixed and Broken list cases whose pass state changed.
	Fixed  []string `json:"fixed"`
	Broken []string `json:"broken"`
	// MissedBefore and MissedAfter list tool-expected cases without a call.
	MissedBefore []string `json:"missed_before"`
	MissedAfter  []string `json:"missed_after"`
	// WrongExtraCalls lists failed cases that gained a tool call: a call where
	// none was expected, or one with the wrong tool or arguments.
	WrongExtraCalls []string `json:"wrong_extra_calls"`
	BeforeMeanMS    int64    `json:"before_mean_ms"`
	AfterMeanMS     int64    `json:"after_mean_ms"`
	BeforeP95MS     int64    `json:"before_p95_ms"`
	AfterP95MS      int64    `json:"after_p95_ms"`
	// Checks counts missed-call check outcomes reported by edgegateway, and
	// CheckMeanMS and CheckMaxMS the time the gateway spent on them.
	Checks      map[string]int `json:"missed_call_checks"`
	CheckMeanMS int64          `json:"missed_call_check_mean_ms"`
	CheckMaxMS  int64          `json:"missed_call_check_max_ms"`
}

func loadSummary(path string) (evalSummary, error) {
	var s evalSummary
	raw, err := os.ReadFile(path)
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return s, fmt.Errorf("%s: %w", path, err)
	}
	if len(s.Results) == 0 {
		return s, fmt.Errorf("%s: no results", path)
	}
	return s, nil
}

func compareSummaries(before, after evalSummary) (comparison, error) {
	c := comparison{
		Cases: len(after.Results), BeforeP95MS: before.P95, AfterP95MS: after.P95,
		Fixed: []string{}, Broken: []string{}, MissedBefore: []string{}, MissedAfter: []string{},
		WrongExtraCalls: []string{}, Checks: map[string]int{},
	}
	if before.Mode != after.Mode || before.Model != after.Model {
		return c, fmt.Errorf("baseline used mode %q and model %q, this run used mode %q and model %q", before.Mode, before.Model, after.Mode, after.Model)
	}
	if len(before.Results) != len(after.Results) {
		return c, fmt.Errorf("baseline has %d cases, this run has %d", len(before.Results), len(after.Results))
	}
	var beforeMS, afterMS, checkMS, checks int64
	for i, a := range after.Results {
		b := before.Results[i]
		if a.ID != b.ID || a.Expectation != b.Expectation {
			return c, fmt.Errorf("case %d differs from the baseline: %q and %q", i+1, b.ID, a.ID)
		}
		beforeMS += b.LatencyMS
		afterMS += a.LatencyMS
		if b.Passed {
			c.BeforePassed++
		}
		if a.Passed {
			c.AfterPassed++
		}
		switch {
		case a.Passed && !b.Passed:
			c.Fixed = append(c.Fixed, a.ID)
		case b.Passed && !a.Passed:
			c.Broken = append(c.Broken, a.ID)
		}
		if b.missedCall() {
			c.MissedBefore = append(c.MissedBefore, a.ID)
		}
		if a.missedCall() {
			c.MissedAfter = append(c.MissedAfter, a.ID)
		}
		if !a.Passed && a.Tool != "" && b.Tool == "" {
			c.WrongExtraCalls = append(c.WrongExtraCalls, a.ID)
		}
		if a.MissedCallCheck != "" {
			checks++
			c.Checks[a.MissedCallCheck]++
			checkMS += a.MissedCallMS
			if a.MissedCallMS > c.CheckMaxMS {
				c.CheckMaxMS = a.MissedCallMS
			}
		}
	}
	n := int64(len(after.Results))
	c.BeforeMeanMS, c.AfterMeanMS = beforeMS/n, afterMS/n
	if checks > 0 {
		c.CheckMeanMS = checkMS / checks
	}
	return c, nil
}

// missedCall reports whether a tool was expected and the model returned no
// call. Requests that failed or returned unreadable output are not counted.
func (r caseResult) missedCall() bool {
	expectsTool := r.Expectation != "no_call" && !strings.HasPrefix(r.Expectation, "final:")
	return expectsTool && !r.Passed && r.Tool == "" && r.ParseError == ""
}

func (c comparison) print(w io.Writer) {
	list := func(label string, ids []string) {
		line := fmt.Sprintf("  %-20s %d", label, len(ids))
		if len(ids) > 0 {
			line += "  " + strings.Join(ids, ", ")
		}
		_, _ = fmt.Fprintln(w, line)
	}
	_, _ = fmt.Fprintf(w, "\ncomparison with baseline (%d cases)\n", c.Cases)
	_, _ = fmt.Fprintf(w, "  %-20s %d -> %d\n", "passed", c.BeforePassed, c.AfterPassed)
	list("missed calls before", c.MissedBefore)
	list("missed calls after", c.MissedAfter)
	list("fixed", c.Fixed)
	list("broken", c.Broken)
	list("wrong extra calls", c.WrongExtraCalls)
	_, _ = fmt.Fprintf(w, "  %-20s mean %d -> %d ms, p95 %d -> %d ms\n", "latency", c.BeforeMeanMS, c.AfterMeanMS, c.BeforeP95MS, c.AfterP95MS)
	checks := 0
	for _, n := range c.Checks {
		checks += n
	}
	_, _ = fmt.Fprintf(w, "  %-20s %d (recovered %d, not needed %d, unrecovered %d, error %d)\n", "missed-call checks", checks,
		c.Checks["recovered"], c.Checks["not_needed"], c.Checks["unrecovered"], c.Checks["error"])
	if checks > 0 {
		_, _ = fmt.Fprintf(w, "  %-20s mean %d ms, max %d ms per checked case\n", "added by checks", c.CheckMeanMS, c.CheckMaxMS)
	}
}
