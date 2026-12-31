package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func twoTestTools() string {
	return "[" + strings.TrimSuffix(strings.TrimPrefix(testTools, "["), "]") + "," +
		strings.TrimSuffix(strings.TrimPrefix(echoTools, "["), "]") + "]"
}

func TestToolChoiceRequiredRepairsNoCall(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	var repairReq ChatRequest
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req ChatRequest
		_ = json.Unmarshal(body, &req)
		mu.Lock()
		calls++
		n := calls
		if n == 2 {
			repairReq = req
		}
		mu.Unlock()
		if n == 1 {
			_ = json.NewEncoder(w).Encode(testUpstreamResp("The answer is 4."))
			return
		}
		_ = json.NewEncoder(w).Encode(testUpstreamResp("", nativeCall(`{"amount":5,"fromCurrency":"USD","toCurrency":"EUR"}`)))
	}))
	defer up.Close()
	gw, err := NewGateway(up.URL, "", "native", 1)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"model":"qwen3.5","messages":[{"role":"user","content":"Convert 5 USD to EUR"}],"tools":` + testTools + `,"tool_choice":"required"}`
	rr := postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if calls != 2 {
		t.Fatalf("expected 2 upstream calls, got %d", calls)
	}
	var sawRepair bool
	for _, m := range repairReq.Messages {
		if s, ok := m.Content.(string); ok && strings.Contains(s, "tool_choice requires a tool call") && strings.Contains(s, "must call") {
			sawRepair = true
		}
	}
	if !sawRepair {
		t.Fatalf("repair prompt missing required-tool instruction: %+v", repairReq.Messages)
	}
	var resp ChatResponse
	_ = json.Unmarshal(rr.Body.Bytes(), &resp)
	if len(resp.Choices[0].Message.ToolCalls) != 1 || resp.Choices[0].Message.ToolCalls[0].Function.Name != "convertCurrency" {
		t.Fatalf("expected repaired tool call, got %s", rr.Body.String())
	}
}

func TestToolChoiceRequiredFailsWithoutRepair(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(testUpstreamResp("No tool here."))
	}))
	defer up.Close()
	gw, err := NewGateway(up.URL, "", "native", 0)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"model":"qwen3.5","messages":[{"role":"user","content":"Convert"}],"tools":` + testTools + `,"tool_choice":"required"}`
	rr := postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusUnprocessableEntity || !strings.Contains(rr.Body.String(), "tool_choice requires a tool call") {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
}

func TestToolChoiceUnknownFunctionRejected(t *testing.T) {
	called := false
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		_ = json.NewEncoder(w).Encode(testUpstreamResp(""))
	}))
	defer up.Close()
	gw, err := NewGateway(up.URL, "", "native", 0)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"model":"qwen3.5","messages":[{"role":"user","content":"hi"}],"tools":` + testTools + `,"tool_choice":{"type":"function","function":{"name":"missingTool"}}}`
	rr := postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "unknown tool") {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if called {
		t.Fatal("upstream must not be called for unknown tool_choice")
	}
}

func TestToolChoiceNamedFunctionRepairsWrongTool(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		if n == 1 {
			_ = json.NewEncoder(w).Encode(testUpstreamResp("", map[string]any{
				"id":       "call_echo",
				"type":     "function",
				"function": map[string]any{"name": "echo", "arguments": `{"text":"hi"}`},
			}))
			return
		}
		_ = json.NewEncoder(w).Encode(testUpstreamResp("", nativeCall(`{"amount":5,"fromCurrency":"USD","toCurrency":"EUR"}`)))
	}))
	defer up.Close()
	gw, err := NewGateway(up.URL, "", "native", 1)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"model":"qwen3.5","messages":[{"role":"user","content":"Convert"}],"tools":` + twoTestTools() + `,"tool_choice":{"type":"function","function":{"name":"convertCurrency"}}}`
	rr := postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if calls != 2 {
		t.Fatalf("expected 2 upstream calls, got %d", calls)
	}
	var resp ChatResponse
	_ = json.Unmarshal(rr.Body.Bytes(), &resp)
	if resp.Choices[0].Message.ToolCalls[0].Function.Name != "convertCurrency" {
		t.Fatalf("unexpected tool call: %s", rr.Body.String())
	}
}

func TestToolChoiceNoneAllowsDirectAnswer(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(testUpstreamResp("Direct answer."))
	}))
	defer up.Close()
	gw, err := NewGateway(up.URL, "", "native", 0)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"model":"qwen3.5","messages":[{"role":"user","content":"hi"}],"tools":` + testTools + `,"tool_choice":"none"}`
	rr := postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "Direct answer.") {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
}

func TestToolChoiceNoneRejectsToolCall(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(testUpstreamResp("", nativeCall(`{"amount":5,"fromCurrency":"USD","toCurrency":"EUR"}`)))
	}))
	defer up.Close()
	gw, err := NewGateway(up.URL, "", "native", 0)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"model":"qwen3.5","messages":[{"role":"user","content":"Convert"}],"tools":` + testTools + `,"tool_choice":"none"}`
	rr := postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusUnprocessableEntity || !strings.Contains(rr.Body.String(), "tool_choice is none") {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
}

func TestToolChoiceRequiredClearedAfterToolExecution(t *testing.T) {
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
			_ = json.NewEncoder(w).Encode(testUpstreamResp("", map[string]any{
				"id":       "call_echo",
				"type":     "function",
				"function": map[string]any{"name": "echo", "arguments": `{"text":"hello"}`},
			}))
			return
		}
		_ = json.NewEncoder(w).Encode(testUpstreamResp("Echoed hello"))
	}))
	defer up.Close()
	gw, err := NewGateway(up.URL, "", "native", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := gw.RegisterBuiltinTools("echo"); err != nil {
		t.Fatal(err)
	}
	gw.ExecuteTools = true
	gw.MaxToolRounds = 2
	body := `{"model":"qwen3.5","messages":[{"role":"user","content":"Echo hello"}],"tools":` + echoTools + `,"tool_choice":"required"}`
	rr := postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if secondReq.ToolChoice != nil {
		t.Fatalf("follow-up after tool execution must clear tool_choice, got %v", secondReq.ToolChoice)
	}
}

func TestConstrainedToolChoiceRequiredRepairsAnswer(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		if n == 1 {
			_ = json.NewEncoder(w).Encode(testUpstreamResp(`{"answer":"I cannot call a tool."}`))
			return
		}
		_ = json.NewEncoder(w).Encode(testUpstreamResp(`{"name":"echo","arguments":{"text":"hi"}}`))
	}))
	defer up.Close()
	gw, err := NewGateway(up.URL, "", "auto", 1)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"model":"SmolLM2-135M-Instruct","messages":[{"role":"user","content":"Echo hi"}],"tools":` + echoTools + `,"tool_choice":"required"}`
	rr := postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if calls != 2 {
		t.Fatalf("expected 2 upstream calls, got %d", calls)
	}
	var resp ChatResponse
	_ = json.Unmarshal(rr.Body.Bytes(), &resp)
	if len(resp.Choices[0].Message.ToolCalls) != 1 || resp.Choices[0].Message.ToolCalls[0].Function.Name != "echo" {
		t.Fatalf("unexpected response: %s", rr.Body.String())
	}
}
