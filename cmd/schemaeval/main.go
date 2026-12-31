// Command schemaeval runs a small JSONL tool-calling benchmark against an
// OpenAI-compatible local server (e.g. llama-server), comparing raw tool
// definitions with GoEdgeInfer's compact schema adaptation.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/kdsmith18542/GoEdgeInfer/internal/schema"
)

type evalCase struct {
	ID        string          `json:"id"`
	Prompt    string          `json:"prompt"`
	Tools     json.RawMessage `json:"tools"`
	Expect    expectation     `json:"expect"`
	MaxTokens int             `json:"max_tokens,omitempty"`
}

type expectation struct {
	Tool      string         `json:"tool,omitempty"`
	Arguments map[string]any `json:"arguments,omitempty"`
	NoCall    bool           `json:"no_call,omitempty"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatRequest struct {
	Model       string           `json:"model"`
	Messages    []chatMessage    `json:"messages"`
	Temperature float64          `json:"temperature"`
	MaxTokens   int              `json:"max_tokens,omitempty"`
	Tools       []map[string]any `json:"tools,omitempty"`
	ToolChoice  any              `json:"tool_choice,omitempty"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content   string `json:"content"`
			ToolCalls []struct {
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage map[string]any `json:"usage,omitempty"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type caseResult struct {
	ID           string `json:"id"`
	Passed       bool   `json:"passed"`
	Tool         string `json:"tool,omitempty"`
	Arguments    any    `json:"arguments,omitempty"`
	ParseError   string `json:"parse_error,omitempty"`
	ValidateErr  string `json:"validate_error,omitempty"`
	Expectation  string `json:"expectation,omitempty"`
	LatencyMS    int64  `json:"latency_ms"`
	ResponseText string `json:"response_text,omitempty"`
	FinishReason string `json:"finish_reason,omitempty"`
}

func main() {
	server := flag.String("server", "http://127.0.0.1:8080", "llama-server base URL")
	model := flag.String("model", "local", "model name sent to the server")
	casesPath := flag.String("cases", "scripts/schema_eval_cases.jsonl", "JSONL cases file")
	mode := flag.String("mode", "adapted", "raw or adapted")
	maxTokens := flag.Int("max-tokens", 160, "max response tokens")
	timeout := flag.Duration("timeout", 120*time.Second, "per-request timeout")
	limit := flag.Int("limit", 0, "max cases (0 = all)")
	jsonOut := flag.String("json-out", "", "write summary JSON to this path")
	verbose := flag.Bool("verbose", false, "include response text in results")
	flag.Parse()

	if *mode != "raw" && *mode != "adapted" {
		fmt.Fprintln(os.Stderr, "mode must be raw or adapted")
		os.Exit(2)
	}
	cases, err := loadCases(*casesPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if *limit > 0 && *limit < len(cases) {
		cases = cases[:*limit]
	}
	client := &http.Client{Timeout: *timeout}
	results := make([]caseResult, 0, len(cases))
	for _, c := range cases {
		res, err := runCase(client, *server, *model, *mode, *maxTokens, c)
		if err != nil {
			res.Passed = false
			if res.ParseError == "" {
				res.ParseError = err.Error()
			}
		}
		if !*verbose {
			res.ResponseText = ""
		}
		results = append(results, res)
		fmt.Printf("%-28s pass=%-5v tool=%-20s %4dms %s\n", res.ID, res.Passed, res.Tool, res.LatencyMS, firstNonEmpty(res.ValidateErr, res.ParseError))
	}
	passed := 0
	parseErrors := 0
	validateErrors := 0
	latencies := make([]int64, 0, len(results))
	for _, r := range results {
		if r.Passed {
			passed++
		}
		if r.ParseError != "" {
			parseErrors++
		}
		if r.ValidateErr != "" {
			validateErrors++
		}
		latencies = append(latencies, r.LatencyMS)
	}
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	var p95 int64
	if len(latencies) > 0 {
		p95 = latencies[(len(latencies)*95)/100]
		if p95 == 0 {
			p95 = latencies[len(latencies)-1]
		}
	}
	summary := map[string]any{
		"mode":            *mode,
		"model":           *model,
		"server":          *server,
		"cases":           len(results),
		"passed":          passed,
		"pass_rate":       float64(passed) / float64(max(1, len(results))),
		"parse_errors":    parseErrors,
		"validate_errors": validateErrors,
		"p95_latency_ms":  p95,
		"results":         results,
	}
	fmt.Printf("\n%s result: %d/%d passed (%.1f%%), parse_errors=%d validate_errors=%d p95=%dms\n",
		*mode, passed, len(results), 100*float64(passed)/float64(max(1, len(results))), parseErrors, validateErrors, p95)
	b, _ := json.MarshalIndent(summary, "", "  ")
	if *jsonOut != "" {
		if err := os.WriteFile(*jsonOut, append(b, '\n'), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	if passed != len(results) {
		os.Exit(1)
	}
}

func loadCases(path string) ([]evalCase, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []evalCase
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		var c evalCase
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			return nil, fmt.Errorf("%s:%d: %w", path, lineNo, err)
		}
		if c.ID == "" || c.Prompt == "" || len(c.Tools) == 0 {
			return nil, fmt.Errorf("%s:%d: missing id/prompt/tools", path, lineNo)
		}
		out = append(out, c)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func runCase(client *http.Client, server, model, mode string, maxTokens int, c evalCase) (caseResult, error) {
	res := caseResult{ID: c.ID}
	if c.Expect.NoCall {
		res.Expectation = "no_call"
	} else {
		res.Expectation = c.Expect.Tool
	}
	tools, err := schema.ParseTools(c.Tools)
	if err != nil {
		return res, err
	}
	var ad *schema.Adaptation
	req := chatRequest{
		Model:       model,
		Temperature: 0,
		MaxTokens:   maxTokens,
	}
	if c.MaxTokens > 0 {
		req.MaxTokens = c.MaxTokens
	}
	if mode == "adapted" {
		ad = schema.AdaptTools(tools, schema.AdaptOptions{MaxDescriptionChars: 110, MaxNameLen: 24})
		req.Messages = []chatMessage{
			{Role: "system", Content: ad.SystemPrompt()},
			{Role: "user", Content: c.Prompt},
		}
	} else {
		req.Messages = []chatMessage{
			{Role: "system", Content: "You are a helpful assistant. Call a tool only when it is needed. If no tool is needed, answer normally."},
			{Role: "user", Content: c.Prompt},
		}
		req.Tools = toOpenAITools(tools)
		req.ToolChoice = "auto"
	}
	start := time.Now()
	var resp chatResponse
	if err := postJSON(client, strings.TrimRight(server, "/")+"/v1/chat/completions", req, &resp); err != nil {
		res.LatencyMS = time.Since(start).Milliseconds()
		return res, err
	}
	res.LatencyMS = time.Since(start).Milliseconds()
	if resp.Error != nil && resp.Error.Message != "" {
		return res, fmt.Errorf("server error: %s", resp.Error.Message)
	}
	if len(resp.Choices) == 0 {
		return res, fmt.Errorf("server returned no choices")
	}
	choice := resp.Choices[0]
	res.FinishReason = choice.FinishReason
	res.ResponseText = choice.Message.Content
	var calls []schema.ToolCall
	for _, tc := range choice.Message.ToolCalls {
		args := map[string]any{}
		if strings.TrimSpace(tc.Function.Arguments) != "" {
			if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
				res.ParseError = "native tool call arguments: " + err.Error()
				continue
			}
		}
		calls = append(calls, schema.ToolCall{Name: tc.Function.Name, Arguments: args})
	}
	if len(calls) == 0 {
		var parseErr error
		calls, parseErr = schema.ParseToolCalls(choice.Message.Content)
		if parseErr != nil {
			res.ParseError = parseErr.Error()
		}
	}
	if c.Expect.NoCall {
		if len(calls) == 0 && res.ParseError == "" {
			res.Passed = true
		} else if len(calls) > 0 {
			res.ValidateErr = "called a tool when no_call expected"
			res.Tool = calls[0].Name
		}
		return res, nil
	}
	if len(calls) == 0 {
		if res.ParseError == "" {
			res.ValidateErr = "no tool call found in response"
		}
		return res, nil
	}
	call := calls[0]
	if mode == "adapted" {
		restored, err := ad.Resolve(call)
		if err != nil {
			res.Tool = call.Name
			res.ValidateErr = err.Error()
			return res, nil
		}
		call = restored
	} else if err := schema.ValidateCallAgainstTools(tools, call); err != nil {
		res.Tool = call.Name
		res.ValidateErr = err.Error()
		return res, nil
	}
	res.Tool = call.Name
	res.Arguments = call.Arguments
	if call.Name != c.Expect.Tool {
		res.ValidateErr = fmt.Sprintf("wrong tool: got %q want %q", call.Name, c.Expect.Tool)
		return res, nil
	}
	for k, want := range c.Expect.Arguments {
		got, ok := call.Arguments[k]
		if !ok {
			res.ValidateErr = fmt.Sprintf("missing expected argument %q", k)
			return res, nil
		}
		if !valuesEqual(got, want) {
			res.ValidateErr = fmt.Sprintf("argument %q: got %v want %v", k, got, want)
			return res, nil
		}
	}
	res.Passed = true
	return res, nil
}

func toOpenAITools(tools []schema.Tool) []map[string]any {
	out := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		fn := map[string]any{"name": t.Name, "parameters": map[string]any(t.Parameters)}
		if t.Description != "" {
			fn["description"] = t.Description
		}
		out = append(out, map[string]any{"type": "function", "function": fn})
	}
	return out
}

func postJSON(client *http.Client, url string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return json.Unmarshal(raw, out)
}

func valuesEqual(a, b any) bool {
	return reflect.DeepEqual(normalizeValue(a), normalizeValue(b))
}

func normalizeValue(v any) any {
	switch x := v.(type) {
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return float64(i)
		}
		f, _ := x.Float64()
		return f
	case float32:
		return float64(x)
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case map[string]any:
		m := make(map[string]any, len(x))
		for k, val := range x {
			m[k] = normalizeValue(val)
		}
		return m
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = normalizeValue(val)
		}
		return out
	default:
		return v
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
