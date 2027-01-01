package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/kdsmith18542/GoEdgeInfer/internal/schema"
)

const (
	missedCallHeader   = "X-GoEdgeInfer-Missed-Call-Check"
	missedCallMSHeader = "X-GoEdgeInfer-Missed-Call-Ms"
	convertArgs        = `{"amount":5,"fromCurrency":"USD","toCurrency":"EUR"}`
)

// scriptedUpstream returns responses in order and records each request. A nil
// response is sent as HTTP 500.
type scriptedUpstream struct {
	*httptest.Server
	mu   sync.Mutex
	reqs []ChatRequest
}

func newScriptedUpstream(t *testing.T, responses ...map[string]any) *scriptedUpstream {
	t.Helper()
	up := &scriptedUpstream{}
	up.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req ChatRequest
		_ = json.Unmarshal(body, &req)
		up.mu.Lock()
		n := len(up.reqs)
		up.reqs = append(up.reqs, req)
		up.mu.Unlock()
		if n >= len(responses) || responses[n] == nil {
			http.Error(w, "no response", http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(responses[n])
	}))
	t.Cleanup(up.Close)
	return up
}

func (u *scriptedUpstream) requests() []ChatRequest {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]ChatRequest(nil), u.reqs...)
}

func recoveryGateway(t *testing.T, upstream string) *Gateway {
	t.Helper()
	gw, err := NewGateway(upstream, "", "native", 1)
	if err != nil {
		t.Fatal(err)
	}
	gw.RecoverMissedCalls = true
	return gw
}

func selection(tool string) map[string]any {
	b, _ := json.Marshal(map[string]string{"tool": tool})
	return testUpstreamResp(string(b))
}

func echoCall() map[string]any {
	return map[string]any{
		"id": "call_echo", "type": "function",
		"function": map[string]any{"name": "echo", "arguments": `{"text":"hi"}`},
	}
}

func userRequest(tools, extra string) string {
	return `{"model":"qwen3.5","messages":[{"role":"user","content":"Convert 5 USD to EUR"}],"tools":` + tools + extra + `}`
}

func decodeChat(t *testing.T, rr *httptest.ResponseRecorder) ResponseMessage {
	t.Helper()
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	var resp ChatResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil || len(resp.Choices) != 1 {
		t.Fatalf("invalid response (%v): %s", err, rr.Body.String())
	}
	return resp.Choices[0].Message
}

func TestRecoverMissedCall(t *testing.T) {
	up := newScriptedUpstream(t,
		testUpstreamResp("I will convert that."),
		selection("convertCurrency"),
		testUpstreamResp("", nativeCall(convertArgs)),
	)
	rr := postChat(t, recoveryGateway(t, up.URL).Handler(), userRequest(twoTestTools(), ""))
	msg := decodeChat(t, rr)
	if len(msg.ToolCalls) != 1 || msg.ToolCalls[0].Function.Name != "convertCurrency" {
		t.Fatalf("expected recovered call, got %+v", msg)
	}
	if got := rr.Header().Get(missedCallHeader); got != missedCallRecovered {
		t.Fatalf("outcome=%q", got)
	}
	if rr.Header().Get(missedCallMSHeader) == "" {
		t.Fatal("missing duration header")
	}
	reqs := up.requests()
	if len(reqs) != 3 {
		t.Fatalf("expected 3 upstream requests, got %d", len(reqs))
	}

	check := reqs[1]
	if len(check.Tools) != 0 || check.ToolChoice != nil {
		t.Fatalf("check must not combine tools with response_format: %s", check.Tools)
	}
	format, _ := json.Marshal(check.ResponseFormat)
	if !strings.Contains(string(format), `"enum":["none","convertCurrency","echo"]`) {
		t.Fatalf("unexpected selection schema: %s", format)
	}
	if check.MaxTokens != missedCallCheckMaxTokens || check.Temperature == nil || *check.Temperature != 0 {
		t.Fatalf("check must be bounded and deterministic: %+v", check)
	}

	retry := reqs[2]
	if retry.ToolChoice != "required" {
		t.Fatalf("retry tool_choice=%v", retry.ToolChoice)
	}
	if s := string(retry.Tools); !strings.Contains(s, "convertCurrency") || strings.Contains(s, "echo") {
		t.Fatalf("retry must offer only the selected tool: %s", s)
	}
	if retry.MaxTokens != missedCallRetryMaxTokens {
		t.Fatalf("retry must be bounded, max_tokens=%d", retry.MaxTokens)
	}
}

func TestRecoverMissedCallKeepsOriginalReply(t *testing.T) {
	const original = "Original answer."
	cases := []struct {
		name      string
		responses []map[string]any
		outcome   string
		requests  int
	}{
		{"no tool needed", []map[string]any{selection("none")}, missedCallNotNeeded, 2},
		{"check fails", []map[string]any{nil}, missedCallError, 2},
		{"check is not JSON", []map[string]any{testUpstreamResp("convertCurrency")}, missedCallError, 2},
		{"check is empty", []map[string]any{testUpstreamResp("")}, missedCallError, 2},
		{"unknown tool", []map[string]any{selection("deleteEverything")}, missedCallError, 2},
		{"retry fails", []map[string]any{selection("convertCurrency"), nil}, missedCallUnrecovered, 3},
		{"retry has no call", []map[string]any{selection("convertCurrency"), testUpstreamResp("Still no call.")}, missedCallUnrecovered, 3},
		{"retry has invalid arguments", []map[string]any{selection("convertCurrency"), testUpstreamResp("", nativeCall(`{"amount":"five"}`))}, missedCallUnrecovered, 3},
		{"retry calls another tool", []map[string]any{selection("convertCurrency"), testUpstreamResp("", echoCall())}, missedCallUnrecovered, 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			up := newScriptedUpstream(t, append([]map[string]any{testUpstreamResp(original)}, tc.responses...)...)
			rr := postChat(t, recoveryGateway(t, up.URL).Handler(), userRequest(twoTestTools(), ""))
			msg := decodeChat(t, rr)
			if msg.Content != original || len(msg.ToolCalls) != 0 {
				t.Fatalf("original reply changed: %+v", msg)
			}
			if got := rr.Header().Get(missedCallHeader); got != tc.outcome {
				t.Fatalf("outcome=%q want %q", got, tc.outcome)
			}
			if got := len(up.requests()); got != tc.requests {
				t.Fatalf("requests=%d want %d", got, tc.requests)
			}
		})
	}
}

func TestRecoverMissedCallSkipped(t *testing.T) {
	afterTool := `{"model":"qwen3.5","messages":[{"role":"user","content":"Convert 5 USD to EUR"},` +
		`{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"convertCurrency","arguments":"{}"}}]},` +
		`{"role":"tool","tool_call_id":"c1","content":"4.60"}],"tools":` + testTools + `}`
	image := `{"model":"qwen3.5","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,AAAA"}}]}],"tools":` + testTools + `}`
	cases := []struct {
		name     string
		body     string
		strategy Strategy
		enabled  bool
		reply    map[string]any
	}{
		{"disabled", userRequest(testTools, ""), StrategyNative, false, testUpstreamResp("4")},
		{"reply has a call", userRequest(testTools, ""), StrategyNative, true, testUpstreamResp("", nativeCall(convertArgs))},
		{"tool_choice none", userRequest(testTools, `,"tool_choice":"none"`), StrategyNative, true, testUpstreamResp("4")},
		{"after a client tool result", afterTool, StrategyNative, true, testUpstreamResp("4.60 EUR")},
		{"no text in user message", image, StrategyNative, true, testUpstreamResp("A cat.")},
		{"constrained strategy", userRequest(testTools, ""), StrategyConstrainedJSON, true, testUpstreamResp(`{"answer":"4"}`)},
		{"adapted text strategy", userRequest(testTools, ""), StrategyAdaptedText, true, testUpstreamResp("4")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			up := newScriptedUpstream(t, tc.reply)
			gw := recoveryGateway(t, up.URL)
			gw.Strategy = tc.strategy
			gw.RecoverMissedCalls = tc.enabled
			rr := postChat(t, gw.Handler(), tc.body)
			decodeChat(t, rr)
			if got := len(up.requests()); got != 1 {
				t.Fatalf("requests=%d want 1", got)
			}
			if got := rr.Header().Get(missedCallHeader); got != "" {
				t.Fatalf("unexpected outcome %q", got)
			}
		})
	}
}

func TestRecoverMissedCallWithToolLoop(t *testing.T) {
	up := newScriptedUpstream(t,
		testUpstreamResp("I will echo that."),
		selection("echo"),
		testUpstreamResp("", echoCall()),
		testUpstreamResp("The tool said hi."),
	)
	gw := recoveryGateway(t, up.URL)
	gw.ExecuteTools = true
	if err := gw.RegisterBuiltinTools("echo"); err != nil {
		t.Fatal(err)
	}
	rr := postChat(t, gw.Handler(), userRequest(twoTestTools(), ""))
	if msg := decodeChat(t, rr); msg.Content != "The tool said hi." {
		t.Fatalf("unexpected final answer: %+v", msg)
	}
	if rr.Header().Get("X-GoEdgeInfer-Tool-Rounds") != "1" || rr.Header().Get(missedCallHeader) != missedCallRecovered {
		t.Fatalf("headers=%v", rr.Header())
	}
	// The final answer after the executed tool is not checked again, and the
	// follow-up offers the full tool set without a forced choice.
	reqs := up.requests()
	if len(reqs) != 4 {
		t.Fatalf("requests=%d want 4", len(reqs))
	}
	if s := string(reqs[3].Tools); reqs[3].ToolChoice != nil || !strings.Contains(s, "convertCurrency") {
		t.Fatalf("follow-up choice=%v tools=%s", reqs[3].ToolChoice, s)
	}
}

func TestRecoverMissedCallRespectsApproval(t *testing.T) {
	up := newScriptedUpstream(t, testUpstreamResp("Done."), selection("echo"), testUpstreamResp("", echoCall()))
	gw := recoveryGateway(t, up.URL)
	gw.ExecuteTools = true
	executed := false
	if err := gw.RegisterTool("echo", func(context.Context, map[string]any) (any, error) {
		executed = true
		return "x", nil
	}); err != nil {
		t.Fatal(err)
	}
	gw.RequireApproval("echo")
	rr := postChat(t, gw.Handler(), userRequest(twoTestTools(), ""))
	if msg := decodeChat(t, rr); len(msg.ToolCalls) != 1 {
		t.Fatalf("expected the call to be returned for approval: %+v", msg)
	}
	if executed || rr.Header().Get("X-GoEdgeInfer-Approval-Required") != "echo" {
		t.Fatalf("executed=%v headers=%v", executed, rr.Header())
	}
}

func TestRecoverMissedCallStreaming(t *testing.T) {
	up := newScriptedUpstream(t, testUpstreamResp("I will convert that."), selection("convertCurrency"), testUpstreamResp("", nativeCall(convertArgs)))
	rr := postChat(t, recoveryGateway(t, up.URL).Handler(), userRequest(testTools, `,"stream":true`))
	body := rr.Body.String()
	if !strings.Contains(body, `"name":"convertCurrency"`) || strings.Contains(body, "I will convert") || !strings.Contains(body, "data: [DONE]") {
		t.Fatalf("unexpected stream: %s", body)
	}
	if rr.Header().Get(missedCallHeader) != missedCallRecovered {
		t.Fatalf("headers=%v", rr.Header())
	}
	for i, req := range up.requests() {
		if req.Stream {
			t.Fatalf("upstream request %d must not stream", i)
		}
	}
}

func TestRecoverMissedCallUsesSelectedTools(t *testing.T) {
	up := newScriptedUpstream(t, testUpstreamResp("5 USD is some EUR."), selection("none"))
	gw := recoveryGateway(t, up.URL)
	gw.MaxTools = 1
	decodeChat(t, postChat(t, gw.Handler(), userRequest(twoTestTools(), "")))
	format, _ := json.Marshal(up.requests()[1].ResponseFormat)
	if !strings.Contains(string(format), `"enum":["none","convertCurrency"]`) {
		t.Fatalf("check must only offer the selected tools: %s", format)
	}
}

func TestMissedCallCheckRequestContent(t *testing.T) {
	long := strings.Repeat("é", missedCallTurnRunes+50)
	latest := strings.Repeat("z", missedCallTurnRunes+50)
	req := ChatRequest{Messages: []Message{
		{Role: "system", Content: "Never send email."},
		{Role: "user", Content: "turn one"},
		{Role: "assistant", Content: "turn two"},
		{Role: "user", Content: "turn three"},
		{Role: "tool", Content: "raw tool output"},
		{Role: "assistant", Content: long},
		{Role: "user", Content: "turn five"},
		{Role: "user", Content: []any{
			map[string]any{"type": "text", "text": latest},
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64,SECRET"}},
		}},
	}}
	tools, err := schema.ParseTools(json.RawMessage(`[{"type":"function","function":{"name":"none","description":"Odd name","parameters":{"type":"object"}}}]`))
	if err != nil {
		t.Fatal(err)
	}
	check, none := missedCallCheckRequest(req, tools, "")
	if none != "_none" {
		t.Fatalf("sentinel collides with a tool name: %q", none)
	}
	text := check.Messages[1].Content.(string)
	for _, want := range []string{"Never send email.", "turn two", "turn five", latest, "(empty)", strings.Repeat("é", missedCallTurnRunes) + "..."} {
		if !strings.Contains(text, want) {
			t.Errorf("transcript is missing %.40q", want)
		}
	}
	for _, reject := range []string{"turn one", "raw tool output", "SECRET", long} {
		if strings.Contains(text, reject) {
			t.Errorf("transcript must not contain %.40q", reject)
		}
	}
}
