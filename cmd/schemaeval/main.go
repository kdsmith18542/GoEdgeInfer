// Command schemaeval runs a small JSONL tool-calling benchmark against an
// OpenAI-compatible local server (e.g. llama-server), comparing raw tool
// definitions, compact schema adaptation, constrained decoding, and repair.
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
	"strconv"
	"strings"
	"time"

	"github.com/kdsmith18542/GoEdgeInfer/internal/schema"
)

type evalCase struct {
	ID        string          `json:"id"`
	Prompt    string          `json:"prompt,omitempty"`
	Messages  []chatMessage   `json:"messages,omitempty"`
	Tools     json.RawMessage `json:"tools"`
	Expect    expectation     `json:"expect"`
	MaxTokens int             `json:"max_tokens,omitempty"`
}

type expectation struct {
	Tool          string         `json:"tool,omitempty"`
	Arguments     map[string]any `json:"arguments,omitempty"`
	NoCall        bool           `json:"no_call,omitempty"`
	FinalContains []string       `json:"final_contains,omitempty"`
}

type chatToolCall struct {
	ID       string `json:"id,omitempty"`
	Type     string `json:"type,omitempty"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type chatMessage struct {
	Role       string         `json:"role"`
	Content    string         `json:"content"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
	Name       string         `json:"name,omitempty"`
	ToolCalls  []chatToolCall `json:"tool_calls,omitempty"`
}

type chatRequest struct {
	Model          string           `json:"model"`
	Messages       []chatMessage    `json:"messages"`
	Temperature    float64          `json:"temperature"`
	MaxTokens      int              `json:"max_tokens,omitempty"`
	Tools          []map[string]any `json:"tools,omitempty"`
	ToolChoice     any              `json:"tool_choice,omitempty"`
	ResponseFormat any              `json:"response_format,omitempty"`
}

type nativeToolCall struct {
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type responseMessage struct {
	Content   string           `json:"content"`
	ToolCalls []nativeToolCall `json:"tool_calls"`
}

type responseChoice struct {
	Message      responseMessage `json:"message"`
	FinishReason string          `json:"finish_reason"`
}

type chatResponse struct {
	Choices []responseChoice `json:"choices"`
	Usage   map[string]any   `json:"usage,omitempty"`
	Error   *struct {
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
	Attempts     int    `json:"attempts,omitempty"`
	ResponseText string `json:"response_text,omitempty"`
	FinishReason string `json:"finish_reason,omitempty"`
	// MissedCallCheck and MissedCallMS are the edgegateway missed-call check
	// outcome and duration, when the server reports them.
	MissedCallCheck string `json:"missed_call_check,omitempty"`
	MissedCallMS    int64  `json:"missed_call_ms,omitempty"`
}

type modeInfo struct {
	native      bool // use the native tools= API
	raw         bool // native tools are original (not adapted) names/schemas
	constrained bool // use response_format JSON schema
	repair      bool // retry with validation feedback
}

func parseMode(mode string) (modeInfo, error) {
	switch mode {
	case "raw":
		return modeInfo{native: true, raw: true}, nil
	case "native-repair":
		return modeInfo{native: true, raw: true, repair: true}, nil
	case "native-adapted":
		return modeInfo{native: true}, nil
	case "native-adapted-repair":
		return modeInfo{native: true, repair: true}, nil
	case "adapted":
		return modeInfo{}, nil
	case "constrained":
		return modeInfo{constrained: true}, nil
	case "repair":
		return modeInfo{repair: true}, nil
	case "constrained-repair":
		return modeInfo{constrained: true, repair: true}, nil
	default:
		return modeInfo{}, fmt.Errorf("mode must be raw, native-repair, native-adapted, native-adapted-repair, adapted, constrained, repair, or constrained-repair")
	}
}

func main() {
	server := flag.String("server", "http://127.0.0.1:8080", "llama-server base URL")
	model := flag.String("model", "local", "model name sent to the server")
	casesPath := flag.String("cases", "scripts/schema_eval_cases.jsonl", "JSONL cases file")
	mode := flag.String("mode", "adapted", "raw, native-repair, native-adapted, native-adapted-repair, adapted, constrained, repair, or constrained-repair")
	maxTokens := flag.Int("max-tokens", 200, "max response tokens")
	repairAttempts := flag.Int("repair-attempts", 2, "total attempts for repair modes")
	timeout := flag.Duration("timeout", 120*time.Second, "per-request timeout")
	limit := flag.Int("limit", 0, "max cases (0 = all)")
	serverPID := flag.Int("server-pid", 0, "llama-server PID for /proc memory sampling (0 = off)")
	jsonOut := flag.String("json-out", "", "write summary JSON to this path")
	baselinePath := flag.String("baseline", "", "compare with an earlier --json-out file from the same cases, mode, and model")
	verbose := flag.Bool("verbose", false, "include response text in results")
	flag.Parse()

	mi, err := parseMode(*mode)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if *repairAttempts < 1 {
		*repairAttempts = 1
	}
	cases, err := loadCases(*casesPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if *limit > 0 && *limit < len(cases) {
		cases = cases[:*limit]
	}
	var baseline evalSummary
	if *baselinePath != "" {
		if baseline, err = loadSummary(*baselinePath); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}
	client := &http.Client{Timeout: *timeout}
	startRSS, startHWM, _ := readProcMemoryMB(*serverPID)
	results := make([]caseResult, 0, len(cases))
	for _, c := range cases {
		res, err := runCase(client, *server, *model, *mode, mi, *maxTokens, *repairAttempts, c)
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
		fmt.Printf("%-32s pass=%-5v tool=%-22s att=%d %5dms %s\n", res.ID, res.Passed, res.Tool, res.Attempts, res.LatencyMS, firstNonEmpty(res.ValidateErr, res.ParseError))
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
	if *serverPID > 0 {
		endRSS, endHWM, err := readProcMemoryMB(*serverPID)
		if err == nil {
			summary["server_rss_start_mb"] = startRSS
			summary["server_rss_end_mb"] = endRSS
			summary["server_peak_rss_mb"] = endHWM
			if startHWM > endHWM {
				summary["server_peak_rss_mb"] = startHWM
			}
			fmt.Printf("server RSS: start=%.1fMiB end=%.1fMiB peak=%.1fMiB\n", startRSS, endRSS, summary["server_peak_rss_mb"])
		}
	}
	fmt.Printf("\n%s result: %d/%d passed (%.1f%%), parse_errors=%d validate_errors=%d p95=%dms\n",
		*mode, passed, len(results), 100*float64(passed)/float64(max(1, len(results))), parseErrors, validateErrors, p95)
	if *baselinePath != "" {
		cmp, err := compareSummaries(baseline, evalSummary{Mode: *mode, Model: *model, P95: p95, Results: results})
		if err != nil {
			fmt.Fprintln(os.Stderr, "cannot compare with baseline:", err)
			os.Exit(2)
		}
		cmp.print(os.Stdout)
		summary["comparison"] = cmp
	}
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
	defer func() { _ = f.Close() }()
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
		if c.ID == "" || (c.Prompt == "" && len(c.Messages) == 0) || len(c.Tools) == 0 {
			return nil, fmt.Errorf("%s:%d: missing id/prompt-or-messages/tools", path, lineNo)
		}
		out = append(out, c)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func runCase(client *http.Client, server, model, mode string, mi modeInfo, maxTokens, repairAttempts int, c evalCase) (caseResult, error) {
	res := caseResult{ID: c.ID, Expectation: expectLabel(c.Expect)}
	tools, err := schema.ParseTools(c.Tools)
	if err != nil {
		return res, err
	}
	ad := schema.AdaptTools(tools, schema.AdaptOptions{MaxDescriptionChars: 110, MaxNameLen: 24})

	base := chatRequest{Model: model, Temperature: 0, MaxTokens: maxTokens}
	if c.MaxTokens > 0 {
		base.MaxTokens = c.MaxTokens
	}
	baseMessages := c.Messages
	if len(baseMessages) == 0 {
		baseMessages = []chatMessage{{Role: "user", Content: c.Prompt}}
	}
	var messages []chatMessage
	switch {
	case mi.native:
		messages = prependSystem(baseMessages, "You are a helpful assistant. Call a tool only when it is needed. If no tool is needed, answer normally.")
		if mi.raw {
			base.Tools = toOpenAITools(tools)
		} else {
			base.Tools = toAdaptedOpenAITools(ad)
		}
		base.ToolChoice = "auto"
	case mi.constrained:
		messages = prependSystem(baseMessages, ad.SystemPromptJSON())
		base.ResponseFormat = structuredResponseFormat(ad)
	default:
		messages = prependSystem(baseMessages, ad.SystemPrompt())
	}

	attempts := 1
	if mi.repair {
		attempts = repairAttempts
	}
	var totalMS int64
	var lastParseErr, lastValidateErr, lastTool, lastFinish, lastText string
	var lastArgs map[string]any

	for attempt := 1; attempt <= attempts; attempt++ {
		req := base
		req.Messages = append([]chatMessage(nil), messages...)
		start := time.Now()
		var resp chatResponse
		header, err := postJSON(client, strings.TrimRight(server, "/")+"/v1/chat/completions", req, &resp)
		elapsed := time.Since(start).Milliseconds()
		totalMS += elapsed
		res.Attempts = attempt
		if outcome := header.Get("X-GoEdgeInfer-Missed-Call-Check"); outcome != "" {
			ms, _ := strconv.ParseInt(header.Get("X-GoEdgeInfer-Missed-Call-Ms"), 10, 64)
			res.MissedCallCheck = outcome
			res.MissedCallMS += ms
		}
		if err != nil {
			res.LatencyMS = totalMS
			return res, err
		}
		if resp.Error != nil && resp.Error.Message != "" {
			res.LatencyMS = totalMS
			return res, fmt.Errorf("server error: %s", resp.Error.Message)
		}
		if len(resp.Choices) == 0 {
			res.LatencyMS = totalMS
			return res, fmt.Errorf("server returned no choices")
		}
		choice := resp.Choices[0]
		lastFinish = choice.FinishReason
		lastText = choice.Message.Content

		passed, tool, args, parseErr, validateErr := scoreChoice(mi, ad, tools, c.Expect, choice)
		lastTool, lastArgs, lastParseErr, lastValidateErr = tool, args, parseErr, validateErr
		if passed {
			res.Passed = true
			res.Tool = tool
			res.Arguments = args
			res.LatencyMS = totalMS
			res.ResponseText = lastText
			res.FinishReason = lastFinish
			return res, nil
		}
		if attempt == attempts {
			break
		}
		reason := firstNonEmpty(validateErr, parseErr, "response was not accepted")
		hints := ad.ToolHints()
		if mi.raw {
			hints = schema.ToolHints(tools)
		}
		assistantText := choice.Message.Content
		if assistantText == "" && len(choice.Message.ToolCalls) > 0 {
			b, _ := json.Marshal(choice.Message.ToolCalls)
			assistantText = string(b)
		}
		messages = append(messages,
			chatMessage{Role: "assistant", Content: assistantText},
			chatMessage{Role: "user", Content: repairPrompt(mi, reason, hints)},
		)
	}
	res.LatencyMS = totalMS
	res.Tool = lastTool
	res.Arguments = lastArgs
	res.ParseError = lastParseErr
	res.ValidateErr = lastValidateErr
	res.ResponseText = lastText
	res.FinishReason = lastFinish
	return res, nil
}

func scoreChoice(mi modeInfo, ad *schema.Adaptation, tools []schema.Tool, expect expectation, choice responseChoice) (bool, string, map[string]any, string, string) {
	var calls []schema.ToolCall
	var parseErr string
	if mi.native {
		for _, tc := range choice.Message.ToolCalls {
			args := map[string]any{}
			if strings.TrimSpace(tc.Function.Arguments) != "" {
				if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
					parseErr = "native tool call arguments: " + err.Error()
					continue
				}
			}
			calls = append(calls, schema.ToolCall{Name: tc.Function.Name, Arguments: args})
		}
	}
	if len(calls) == 0 {
		var err error
		calls, err = schema.ParseToolCalls(choice.Message.Content)
		if err != nil {
			parseErr = err.Error()
		}
	}
	if len(expect.FinalContains) > 0 {
		if parseErr != "" {
			return false, "", nil, parseErr, ""
		}
		if len(calls) > 0 {
			return false, calls[0].Name, calls[0].Arguments, "", "expected final answer but model called a tool"
		}
		content := choice.Message.Content
		if ans, ok := schema.ParseJSONAnswer(content); ok {
			content = ans
		}
		lower := strings.ToLower(content)
		for _, want := range expect.FinalContains {
			if !strings.Contains(lower, strings.ToLower(want)) {
				return false, "", nil, "", fmt.Sprintf("final answer missing %q: %s", want, content)
			}
		}
		return true, "", nil, "", ""
	}
	if expect.NoCall {
		if len(calls) == 0 && parseErr == "" {
			return true, "", nil, "", ""
		}
		if len(calls) > 0 {
			return false, calls[0].Name, calls[0].Arguments, "", "called a tool when no_call expected"
		}
		return false, "", nil, parseErr, ""
	}
	if len(calls) == 0 {
		if parseErr == "" {
			return false, "", nil, "", "no tool call found in response"
		}
		return false, "", nil, parseErr, ""
	}
	call := calls[0]
	tool := call.Name
	args := call.Arguments
	if !mi.raw {
		restored, err := ad.Resolve(call)
		if err != nil {
			return false, call.Name, call.Arguments, "", err.Error()
		}
		call = restored
		tool = call.Name
		args = call.Arguments
	} else if err := schema.ValidateCallAgainstTools(tools, call); err != nil {
		return false, call.Name, call.Arguments, "", err.Error()
	}
	if call.Name != expect.Tool {
		return false, tool, args, "", fmt.Sprintf("wrong tool: got %q want %q", call.Name, expect.Tool)
	}
	for k, want := range expect.Arguments {
		got, ok := call.Arguments[k]
		if !ok {
			return false, tool, args, "", fmt.Sprintf("missing expected argument %q", k)
		}
		if !valuesEqual(got, want) {
			return false, tool, args, "", fmt.Sprintf("argument %q: got %v want %v", k, got, want)
		}
	}
	return true, tool, args, "", ""
}

func repairPrompt(mi modeInfo, reason, hints string) string {
	format := "Return one corrected call on a single TOOL_CALL line using only the provided tool and argument names, or answer normally with no tool call if none is needed."
	if mi.constrained {
		format = "Return only one corrected JSON object: a tool call {\"name\":\"...\",\"arguments\":{...}} or {\"answer\":\"...\"} if no tool is needed."
	} else if mi.native {
		format = "Use the provided native tool interface to call one valid tool, or answer directly without a tool call if none is needed."
	}
	msg := "Your previous response was not accepted: " + reason + ". Re-read the tools and the user request. " + format
	if hints != "" {
		msg += " Allowed tools: " + hints + "."
	}
	return msg
}

func toAdaptedOpenAITools(ad *schema.Adaptation) []map[string]any {
	out := make([]map[string]any, 0, len(ad.Tools))
	for _, t := range ad.Tools {
		fn := map[string]any{"name": t.Name, "parameters": map[string]any(t.Parameters)}
		if t.Description != "" {
			fn["description"] = t.Description
		}
		out = append(out, map[string]any{"type": "function", "function": fn})
	}
	return out
}

func structuredResponseFormat(ad *schema.Adaptation) map[string]any {
	return schema.StructuredResponseFormat(ad)
}

func expectLabel(e expectation) string {
	if len(e.FinalContains) > 0 {
		return "final:" + strings.Join(e.FinalContains, ",")
	}
	if e.NoCall {
		return "no_call"
	}
	return e.Tool
}

func prependSystem(messages []chatMessage, protocol string) []chatMessage {
	var existing []string
	rest := make([]chatMessage, 0, len(messages))
	for _, m := range messages {
		if strings.EqualFold(m.Role, "system") {
			if strings.TrimSpace(m.Content) != "" {
				existing = append(existing, m.Content)
			}
			continue
		}
		rest = append(rest, m)
	}
	combined := protocol
	if len(existing) > 0 {
		combined = strings.Join(existing, "\n\n") + "\n\n" + protocol
	}
	out := make([]chatMessage, 0, len(rest)+1)
	out = append(out, chatMessage{Role: "system", Content: combined})
	out = append(out, rest...)
	return out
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

func postJSON(client *http.Client, url string, in, out any) (http.Header, error) {
	body, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return resp.Header, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return resp.Header, json.Unmarshal(raw, out)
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

// readProcMemoryMB reads VmRSS and VmHWM (MiB) from /proc/<pid>/status.
func readProcMemoryMB(pid int) (rssMB, hwmMB float64, err error) {
	if pid <= 0 {
		return 0, 0, fmt.Errorf("invalid pid")
	}
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return 0, 0, err
	}
	return parseProcStatusMemory(string(raw))
}

func parseProcStatusMemory(status string) (rssMB, hwmMB float64, err error) {
	for _, line := range strings.Split(status, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "VmRSS:":
			if v, err := strconv.ParseFloat(fields[1], 64); err == nil {
				rssMB = v
			}
		case "VmHWM:":
			if v, err := strconv.ParseFloat(fields[1], 64); err == nil {
				hwmMB = v
			}
		}
	}
	if rssMB == 0 && hwmMB == 0 {
		return 0, 0, fmt.Errorf("VmRSS/VmHWM not found")
	}
	return rssMB / 1024, hwmMB / 1024, nil
}
