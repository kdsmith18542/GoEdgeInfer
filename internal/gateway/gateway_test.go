package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const testTools = `[{"type":"function","function":{"name":"convertCurrency","description":"Convert money","parameters":{"type":"object","properties":{"amount":{"type":"number"},"fromCurrency":{"type":"string"},"toCurrency":{"type":"string"}},"required":["amount","fromCurrency","toCurrency"],"additionalProperties":false}}}]`

func testUpstreamResp(content string, toolCalls ...map[string]any) map[string]any {
	msg := map[string]any{"role": "assistant", "content": content}
	if len(toolCalls) > 0 {
		msg["tool_calls"] = toolCalls
	}
	return map[string]any{
		"id":    "chatcmpl-up",
		"model": "up-model",
		"choices": []map[string]any{{
			"index":         0,
			"message":       msg,
			"finish_reason": map[bool]string{true: "tool_calls", false: "stop"}[len(toolCalls) > 0],
		}},
	}
}

func nativeCall(args string) map[string]any {
	return map[string]any{
		"id":   "call_1",
		"type": "function",
		"function": map[string]any{
			"name":      "convertCurrency",
			"arguments": args,
		},
	}
}

func postChat(t *testing.T, h http.Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestSelectStrategy(t *testing.T) {
	cases := map[string]Strategy{
		"Qwen3.5-0.8B":          StrategyNative,
		"LFM3-1.7B":             StrategyNative,
		"gemma-4-E2B-it":        StrategyNative,
		"granite-4.2-3b":        StrategyNative,
		"SmolLM2-135M-Instruct": StrategyConstrainedJSON,
		"unknown-local-model":   StrategyNative,
		"":                      StrategyNative,
	}
	for model, want := range cases {
		if got := SelectStrategy(model); got != want {
			t.Errorf("SelectStrategy(%q)=%q want %q", model, got, want)
		}
	}
}

func TestNewGatewayInvalidStrategy(t *testing.T) {
	if _, err := NewGateway("http://127.0.0.1:1", "", "bogus", 0); err == nil {
		t.Fatal("expected invalid strategy error")
	}
}

func TestNativeValidToolCall(t *testing.T) {
	var gotReq ChatRequest
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &gotReq)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(testUpstreamResp("", nativeCall(`{"amount":5,"fromCurrency":"USD","toCurrency":"EUR"}`)))
	}))
	defer up.Close()
	gw, err := NewGateway(up.URL, "", "native", 0)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"model":"qwen3.5-0.8b","messages":[{"role":"user","content":"Convert 5 USD to EUR"}],"tools":` + testTools + `}`
	rr := postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if rr.Header().Get("X-GoEdgeInfer-Strategy") != "native" {
		t.Fatalf("missing strategy header")
	}
	if len(gotReq.Tools) == 0 {
		t.Fatalf("upstream did not receive tools")
	}
	var resp ChatResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Choices) != 1 || len(resp.Choices[0].Message.ToolCalls) != 1 {
		t.Fatalf("unexpected response: %s", rr.Body.String())
	}
	tc := resp.Choices[0].Message.ToolCalls[0]
	if tc.Function.Name != "convertCurrency" || resp.Choices[0].FinishReason != "tool_calls" {
		t.Fatalf("unexpected tool call: %+v finish=%s", tc, resp.Choices[0].FinishReason)
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil || args["toCurrency"] != "EUR" {
		t.Fatalf("bad arguments: %s err=%v", tc.Function.Arguments, err)
	}
}

func TestNativeRepairsInvalidCall(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	var seen []ChatRequest
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req ChatRequest
		_ = json.Unmarshal(body, &req)
		mu.Lock()
		calls++
		seen = append(seen, req)
		n := calls
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			// missing required toCurrency
			_ = json.NewEncoder(w).Encode(testUpstreamResp("", nativeCall(`{"amount":5,"fromCurrency":"USD"}`)))
			return
		}
		_ = json.NewEncoder(w).Encode(testUpstreamResp("", nativeCall(`{"amount":5,"fromCurrency":"USD","toCurrency":"EUR"}`)))
	}))
	defer up.Close()
	gw, err := NewGateway(up.URL, "", "auto", 1)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"model":"qwen3.5-0.8b","messages":[{"role":"user","content":"Convert 5 USD to EUR"}],"tools":` + testTools + `}`
	rr := postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if calls != 2 {
		t.Fatalf("expected 2 upstream calls, got %d", calls)
	}
	if len(seen[1].Messages) < 3 || !strings.Contains(seen[1].Messages[len(seen[1].Messages)-1].Content.(string), "missing required") {
		t.Fatalf("repair prompt missing validation error: %+v", seen[1].Messages)
	}
}

func TestNativeInvalidNoRepairReturns422(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(testUpstreamResp("", nativeCall(`{"amount":5}`)))
	}))
	defer up.Close()
	gw, _ := NewGateway(up.URL, "", "native", 0)
	body := `{"model":"qwen3.5-0.8b","messages":[{"role":"user","content":"Convert"}],"tools":` + testTools + `}`
	rr := postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422, got %d body=%s", rr.Code, rr.Body.String())
	}
}

func TestConstrainedJSONToolAndAnswer(t *testing.T) {
	var gotReq ChatRequest
	mode := "tool"
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &gotReq)
		w.Header().Set("Content-Type", "application/json")
		if mode == "tool" {
			_ = json.NewEncoder(w).Encode(testUpstreamResp(`{"name":"convert_currency","arguments":{"amount":5,"from_currency":"USD","to_currency":"EUR"}}`))
		} else {
			_ = json.NewEncoder(w).Encode(testUpstreamResp(`{"answer":"No tool needed."}`))
		}
	}))
	defer up.Close()
	gw, _ := NewGateway(up.URL, "", "auto", 0)
	body := `{"model":"SmolLM2-135M-Instruct","messages":[{"role":"user","content":"Convert 5 USD to EUR"}],"tools":` + testTools + `}`
	rr := postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if rr.Header().Get("X-GoEdgeInfer-Strategy") != "constrained_json" {
		t.Fatalf("wrong strategy header")
	}
	if gotReq.ResponseFormat == nil || len(gotReq.Tools) != 0 {
		t.Fatalf("constrained request should set response_format and omit tools: %+v", gotReq)
	}
	var resp ChatResponse
	_ = json.Unmarshal(rr.Body.Bytes(), &resp)
	if len(resp.Choices[0].Message.ToolCalls) != 1 {
		t.Fatalf("expected tool call: %s", rr.Body.String())
	}
	tc := resp.Choices[0].Message.ToolCalls[0]
	if tc.Function.Name != "convertCurrency" || !strings.Contains(tc.Function.Arguments, `"toCurrency":"EUR"`) {
		t.Fatalf("adapted names not restored: %+v %s", tc, tc.Function.Arguments)
	}

	mode = "answer"
	rr = postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusOK {
		t.Fatalf("answer status=%d body=%s", rr.Code, rr.Body.String())
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &resp)
	if resp.Choices[0].Message.Content != "No tool needed." || resp.Choices[0].FinishReason != "stop" {
		t.Fatalf("unexpected answer response: %s", rr.Body.String())
	}
}

func TestAdaptedTextTool(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(testUpstreamResp(`TOOL_CALL {"name":"convert_currency","arguments":{"amount":5,"from_currency":"USD","to_currency":"EUR"}}`))
	}))
	defer up.Close()
	gw, _ := NewGateway(up.URL, "", "adapted_text", 0)
	body := `{"model":"local","messages":[{"role":"user","content":"Convert 5 USD to EUR"}],"tools":` + testTools + `}`
	rr := postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	var resp ChatResponse
	_ = json.Unmarshal(rr.Body.Bytes(), &resp)
	if len(resp.Choices[0].Message.ToolCalls) != 1 || resp.Choices[0].Message.ToolCalls[0].Function.Name != "convertCurrency" {
		t.Fatalf("unexpected response: %s", rr.Body.String())
	}
}

func TestStreamingRejected(t *testing.T) {
	gw, _ := NewGateway("http://127.0.0.1:1", "", "native", 0)
	body := `{"model":"qwen3.5","messages":[{"role":"user","content":"hi"}],"tools":` + testTools + `,"stream":true}`
	rr := postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d %s", rr.Code, rr.Body.String())
	}
}

func TestNoToolsRawProxy(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"up","choices":[]}`))
	}))
	defer up.Close()
	gw, _ := NewGateway(up.URL, "", "native", 0)
	rr := postChat(t, gw.Handler(), `{"model":"qwen3.5","messages":[{"role":"user","content":"hi"}]}`)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"id":"up"`) {
		t.Fatalf("raw proxy failed: %d %s", rr.Code, rr.Body.String())
	}
}

func TestHealthz(t *testing.T) {
	gw, _ := NewGateway("http://127.0.0.1:1", "", "native", 0)
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rr := httptest.NewRecorder()
	gw.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "ok") {
		t.Fatalf("healthz failed: %d %s", rr.Code, rr.Body.String())
	}
}

const echoTools = `[{"type":"function","function":{"name":"echo","description":"Echo text","parameters":{"type":"object","properties":{"text":{"type":"string"}},"required":["text"],"additionalProperties":false}}}]`

func TestNativeToolLoopExecutesAllowlistedBuiltin(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	var secondReq ChatRequest
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req ChatRequest
		_ = json.Unmarshal(body, &req)
		mu.Lock()
		calls++
		n := calls
		if n == 2 {
			secondReq = req
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			_ = json.NewEncoder(w).Encode(testUpstreamResp("", map[string]any{
				"id":       "call_echo",
				"type":     "function",
				"function": map[string]any{"name": "echo", "arguments": `{"text":"hello"}`},
			}))
			return
		}
		_ = json.NewEncoder(w).Encode(testUpstreamResp("Echoed: hello"))
	}))
	defer up.Close()
	gw, _ := NewGateway(up.URL, "", "native", 0)
	if err := gw.RegisterBuiltinTools("echo"); err != nil {
		t.Fatal(err)
	}
	gw.ExecuteTools = true
	gw.MaxToolRounds = 2
	body := `{"model":"qwen3.5-0.8b","messages":[{"role":"user","content":"Echo hello"}],"tools":` + echoTools + `}`
	rr := postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if rr.Header().Get("X-GoEdgeInfer-Tool-Rounds") != "1" {
		t.Fatalf("expected 1 tool round, got %q", rr.Header().Get("X-GoEdgeInfer-Tool-Rounds"))
	}
	var resp ChatResponse
	_ = json.Unmarshal(rr.Body.Bytes(), &resp)
	if resp.Choices[0].Message.Content != "Echoed: hello" {
		t.Fatalf("unexpected final response: %s", rr.Body.String())
	}
	if calls != 2 {
		t.Fatalf("expected 2 upstream calls, got %d", calls)
	}
	// second upstream request must contain assistant tool_calls + tool result
	var sawToolMsg bool
	for _, m := range secondReq.Messages {
		if m.Role == "tool" && m.ToolCallID == "call_echo" && strings.Contains(m.Content.(string), `"text":"hello"`) {
			sawToolMsg = true
		}
	}
	if !sawToolMsg {
		t.Fatalf("tool result message missing from follow-up: %+v", secondReq.Messages)
	}
}

func TestToolLoopSkipsUnregisteredTools(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(testUpstreamResp("", map[string]any{
			"id":       "call_echo",
			"type":     "function",
			"function": map[string]any{"name": "echo", "arguments": `{"text":"hello"}`},
		}))
	}))
	defer up.Close()
	gw, _ := NewGateway(up.URL, "", "native", 0)
	gw.ExecuteTools = true // no handlers registered
	body := `{"model":"qwen3.5-0.8b","messages":[{"role":"user","content":"Echo hello"}],"tools":` + echoTools + `}`
	rr := postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if calls != 1 {
		t.Fatalf("unregistered tool must not loop; calls=%d", calls)
	}
	var resp ChatResponse
	_ = json.Unmarshal(rr.Body.Bytes(), &resp)
	if len(resp.Choices[0].Message.ToolCalls) != 1 {
		t.Fatalf("expected tool call returned to client: %s", rr.Body.String())
	}
}

func TestToolLoopHandlerErrorReturnedToModel(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	var secondReq ChatRequest
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &secondReq)
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		if n == 1 {
			_ = json.NewEncoder(w).Encode(testUpstreamResp("", map[string]any{
				"id":       "call_1",
				"type":     "function",
				"function": map[string]any{"name": "echo", "arguments": `{"text":"x"}`},
			}))
			return
		}
		_ = json.NewEncoder(w).Encode(testUpstreamResp("Tool failed; sorry."))
	}))
	defer up.Close()
	gw, _ := NewGateway(up.URL, "", "native", 0)
	_ = gw.RegisterTool("echo", func(_ context.Context, _ map[string]any) (any, error) {
		return nil, fmt.Errorf("boom")
	})
	gw.ExecuteTools = true
	gw.MaxToolRounds = 1
	body := `{"model":"qwen3.5-0.8b","messages":[{"role":"user","content":"Echo x"}],"tools":` + echoTools + `}`
	rr := postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "Tool failed; sorry.") {
		t.Fatalf("unexpected response: %d %s", rr.Code, rr.Body.String())
	}
	foundErr := false
	for _, m := range secondReq.Messages {
		if m.Role == "tool" {
			if s, ok := m.Content.(string); ok && strings.Contains(s, "boom") {
				foundErr = true
			}
		}
	}
	if !foundErr {
		t.Fatalf("handler error was not returned to model: %+v", secondReq.Messages)
	}
}

func TestConstrainedToolLoop(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	var secondReq ChatRequest
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req ChatRequest
		_ = json.Unmarshal(body, &req)
		mu.Lock()
		calls++
		n := calls
		if n == 2 {
			secondReq = req
		}
		mu.Unlock()
		if n == 1 {
			_ = json.NewEncoder(w).Encode(testUpstreamResp(`{"name":"echo","arguments":{"text":"hey"}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(testUpstreamResp(`{"answer":"Echoed hey"}`))
	}))
	defer up.Close()
	gw, _ := NewGateway(up.URL, "", "auto", 0)
	_ = gw.RegisterBuiltinTools("echo")
	gw.ExecuteTools = true
	gw.MaxToolRounds = 2
	body := `{"model":"SmolLM2-135M-Instruct","messages":[{"role":"user","content":"Echo hey"}],"tools":` + echoTools + `}`
	rr := postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if rr.Header().Get("X-GoEdgeInfer-Strategy") != "constrained_json" {
		t.Fatalf("wrong strategy: %s", rr.Header().Get("X-GoEdgeInfer-Strategy"))
	}
	var resp ChatResponse
	_ = json.Unmarshal(rr.Body.Bytes(), &resp)
	if resp.Choices[0].Message.Content != "Echoed hey" {
		t.Fatalf("unexpected response: %s", rr.Body.String())
	}
	if secondReq.ResponseFormat == nil || len(secondReq.Tools) != 0 {
		t.Fatalf("second constrained request missing response_format: %+v", secondReq)
	}
	sawResult := false
	for _, m := range secondReq.Messages {
		if s, ok := m.Content.(string); ok && strings.Contains(s, "Tool result for echo") && strings.Contains(s, `"text":"hey"`) {
			sawResult = true
		}
	}
	if !sawResult {
		t.Fatalf("tool result not passed to constrained follow-up: %+v", secondReq.Messages)
	}
}

func TestToolSelectionBoundsUpstreamCatalog(t *testing.T) {
	var rawTools []map[string]any
	for i := 0; i < 100; i++ {
		name := fmt.Sprintf("utility_tool_%03d", i)
		rawTools = append(rawTools, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        name,
				"description": "Miscellaneous helper operation for general tasks.",
				"parameters": map[string]any{
					"type":       "object",
					"properties": map[string]any{"input": map[string]any{"type": "string"}},
				},
			},
		})
	}
	rawTools = append(rawTools, map[string]any{
		"type": "function",
		"function": map[string]any{
			"name":        "lookup_invoice",
			"description": "Look up an invoice by invoice ID.",
			"parameters": map[string]any{
				"type":       "object",
				"properties": map[string]any{"invoice_id": map[string]any{"type": "string"}},
				"required":   []string{"invoice_id"},
			},
		},
	})
	toolsJSON, _ := json.Marshal(rawTools)
	var upstreamReq ChatRequest
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &upstreamReq)
		_ = json.NewEncoder(w).Encode(testUpstreamResp("", map[string]any{
			"id":       "call_inv",
			"type":     "function",
			"function": map[string]any{"name": "lookup_invoice", "arguments": `{"invoice_id":"INV-2048"}`},
		}))
	}))
	defer up.Close()
	gw, _ := NewGateway(up.URL, "", "native", 0)
	gw.MaxTools = 5
	body := `{"model":"qwen3.5-0.8b","messages":[{"role":"user","content":"Look up invoice INV-2048."}],"tools":` + string(toolsJSON) + `}`
	rr := postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if rr.Header().Get("X-GoEdgeInfer-Tools-Selected") != "5/101" {
		t.Fatalf("tools-selected header=%q", rr.Header().Get("X-GoEdgeInfer-Tools-Selected"))
	}
	var gotTools []map[string]any
	if err := json.Unmarshal(upstreamReq.Tools, &gotTools); err != nil {
		t.Fatalf("parse upstream tools: %v", err)
	}
	if len(gotTools) != 5 {
		t.Fatalf("upstream got %d tools, want 5", len(gotTools))
	}
	found := false
	for _, raw := range gotTools {
		b, _ := json.Marshal(raw)
		if strings.Contains(string(b), "lookup_invoice") {
			found = true
		}
	}
	if !found {
		t.Fatalf("lookup_invoice not among selected tools: %+v", gotTools)
	}
}

func TestRegisterBuiltinUnknown(t *testing.T) {
	gw, _ := NewGateway("http://127.0.0.1:1", "", "native", 0)
	if err := gw.RegisterBuiltinTools("definitely_not_a_tool"); err == nil {
		t.Fatal("expected unknown builtin error")
	}
	if err := gw.RegisterTool("", nil); err == nil {
		t.Fatal("expected register validation error")
	}
}

const lookupTools = `[{"type":"function","function":{"name":"lookup","description":"Look up value","parameters":{"type":"object","properties":{"id":{"type":"string"}},"required":["id"],"additionalProperties":false}}}]`

func TestDirectResponseBypassesModelRewrite(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	handlerCalls := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(testUpstreamResp("", map[string]any{
			"id":       "call_lookup",
			"type":     "function",
			"function": map[string]any{"name": "lookup", "arguments": `{"id":"42"}`},
		}))
	}))
	defer up.Close()
	gw, _ := NewGateway(up.URL, "", "native", 0)
	if err := gw.RegisterTool("lookup", func(_ context.Context, args map[string]any) (any, error) {
		handlerCalls++
		if args["id"] != "42" {
			t.Fatalf("unexpected args: %v", args)
		}
		return DirectResponse{Content: "Verbatim value 42"}, nil
	}); err != nil {
		t.Fatal(err)
	}
	gw.ExecuteTools = true
	gw.MaxToolRounds = 2
	body := `{"model":"qwen3.5-0.8b","messages":[{"role":"user","content":"Look up 42"}],"tools":` + lookupTools + `}`
	rr := postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if calls != 1 {
		t.Fatalf("DirectResponse should skip second model call, upstream calls=%d", calls)
	}
	if handlerCalls != 1 {
		t.Fatalf("handler calls=%d", handlerCalls)
	}
	if rr.Header().Get("X-GoEdgeInfer-Tool-Rounds") != "1" {
		t.Fatalf("expected 1 tool round, got %q", rr.Header().Get("X-GoEdgeInfer-Tool-Rounds"))
	}
	var resp ChatResponse
	_ = json.Unmarshal(rr.Body.Bytes(), &resp)
	if resp.Choices[0].Message.Content != "Verbatim value 42" || len(resp.Choices[0].Message.ToolCalls) != 0 {
		t.Fatalf("unexpected direct response: %s", rr.Body.String())
	}
}

func TestApprovalRequiredSkipsExecution(t *testing.T) {
	var mu sync.Mutex
	upstreamCalls := 0
	handlerCalls := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		upstreamCalls++
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(testUpstreamResp("", map[string]any{
			"id":       "call_echo",
			"type":     "function",
			"function": map[string]any{"name": "echo", "arguments": `{"text":"approve me"}`},
		}))
	}))
	defer up.Close()
	gw, _ := NewGateway(up.URL, "", "native", 0)
	if err := gw.RegisterTool("echo", func(_ context.Context, _ map[string]any) (any, error) {
		handlerCalls++
		return map[string]any{"text": "should not run"}, nil
	}); err != nil {
		t.Fatal(err)
	}
	gw.RequireApproval("echo")
	gw.ExecuteTools = true
	body := `{"model":"qwen3.5-0.8b","messages":[{"role":"user","content":"Echo approve me"}],"tools":` + echoTools + `}`
	rr := postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if upstreamCalls != 1 || handlerCalls != 0 {
		t.Fatalf("approval tool executed or looped: upstream=%d handler=%d", upstreamCalls, handlerCalls)
	}
	if got := rr.Header().Get("X-GoEdgeInfer-Approval-Required"); got != "echo" {
		t.Fatalf("approval header=%q", got)
	}
	if rr.Header().Get("X-GoEdgeInfer-Tool-Rounds") != "" {
		t.Fatalf("approval call should not count as executed round")
	}
	var resp ChatResponse
	_ = json.Unmarshal(rr.Body.Bytes(), &resp)
	if len(resp.Choices[0].Message.ToolCalls) != 1 {
		t.Fatalf("tool call should be returned to client: %s", rr.Body.String())
	}
}
