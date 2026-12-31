package gateway

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func parseSSEData(t *testing.T, body string) []map[string]any {
	t.Helper()
	var chunks []map[string]any
	done := false
	for _, line := range strings.Split(body, "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		payload := strings.TrimPrefix(line, "data: ")
		if payload == "[DONE]" {
			done = true
			continue
		}
		var chunk map[string]any
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			t.Fatalf("invalid SSE JSON %q: %v", payload, err)
		}
		chunks = append(chunks, chunk)
	}
	if !done {
		t.Fatalf("SSE stream missing [DONE]: %s", body)
	}
	return chunks
}

func TestStreamingToolModeContent(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(testUpstreamResp("Hello stream"))
	}))
	defer up.Close()
	gw, err := NewGateway(up.URL, "", "native", 0)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"model":"qwen3.5","messages":[{"role":"user","content":"hi"}],"tools":` + testTools + `,"stream":true}`
	rr := postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if ct := rr.Header().Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content-type=%q, want text/event-stream", ct)
	}
	if rr.Header().Get("X-GoEdgeInfer-Strategy") != "native" || rr.Header().Get("X-GoEdgeInfer-Validation") != "valid" {
		t.Fatalf("missing gateway headers: %v", rr.Header())
	}
	chunks := parseSSEData(t, rr.Body.String())
	if len(chunks) < 3 {
		t.Fatalf("expected at least 3 chunks, got %d", len(chunks))
	}
	if chunks[0]["object"] != "chat.completion.chunk" {
		t.Fatalf("unexpected object: %v", chunks[0]["object"])
	}
	choices := chunks[0]["choices"].([]any)
	delta := choices[0].(map[string]any)["delta"].(map[string]any)
	if delta["role"] != "assistant" {
		t.Fatalf("first chunk role=%v", delta["role"])
	}
	var sawContent bool
	var finishReason any
	for _, chunk := range chunks {
		cs := chunk["choices"].([]any)
		c := cs[0].(map[string]any)
		d, _ := c["delta"].(map[string]any)
		if d != nil && d["content"] == "Hello stream" {
			sawContent = true
		}
		if fr := c["finish_reason"]; fr != nil {
			finishReason = fr
		}
	}
	if !sawContent {
		t.Fatalf("content chunk missing: %s", rr.Body.String())
	}
	if finishReason != "stop" {
		t.Fatalf("finish_reason=%v, want stop", finishReason)
	}
}

func TestStreamingToolModeToolCalls(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(testUpstreamResp("", nativeCall(`{"amount":5,"fromCurrency":"USD","toCurrency":"EUR"}`)))
	}))
	defer up.Close()
	gw, err := NewGateway(up.URL, "", "native", 0)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"model":"qwen3.5","messages":[{"role":"user","content":"Convert"}],"tools":` + testTools + `,"stream":true}`
	rr := postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	chunks := parseSSEData(t, rr.Body.String())
	var sawTool bool
	var finishReason any
	for _, chunk := range chunks {
		cs := chunk["choices"].([]any)
		c := cs[0].(map[string]any)
		if fr := c["finish_reason"]; fr != nil {
			finishReason = fr
		}
		d, _ := c["delta"].(map[string]any)
		if d == nil {
			continue
		}
		if tcs, ok := d["tool_calls"].([]any); ok && len(tcs) == 1 {
			tc := tcs[0].(map[string]any)
			fn := tc["function"].(map[string]any)
			if fn["name"] == "convertCurrency" && strings.Contains(fn["arguments"].(string), `"toCurrency":"EUR"`) {
				sawTool = true
			}
		}
	}
	if !sawTool {
		t.Fatalf("tool_calls delta missing: %s", rr.Body.String())
	}
	if finishReason != "tool_calls" {
		t.Fatalf("finish_reason=%v, want tool_calls", finishReason)
	}
}

func TestStreamingToolModeValidationErrorIsJSON(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(testUpstreamResp("", nativeCall(`{"amount":5}`)))
	}))
	defer up.Close()
	gw, err := NewGateway(up.URL, "", "native", 0)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"model":"qwen3.5","messages":[{"role":"user","content":"Convert"}],"tools":` + testTools + `,"stream":true}`
	rr := postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if ct := rr.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("error content-type=%q, want application/json", ct)
	}
	if !strings.Contains(rr.Body.String(), "error") {
		t.Fatalf("error body missing: %s", rr.Body.String())
	}
}

func TestStreamingNoToolsLiveProxy(t *testing.T) {
	release := make(chan struct{})
	var once sync.Once
	releaseUpstream := func() { once.Do(func() { close(release) }) }
	defer releaseUpstream()

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req ChatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !req.Stream {
			http.Error(w, "expected stream=true", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		flusher := w.(http.Flusher)
		_, _ = io.WriteString(w, "data: first\n\n")
		flusher.Flush()
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
		flusher.Flush()
	}))
	defer up.Close()
	gw, err := NewGateway(up.URL, "", "native", 0)
	if err != nil {
		t.Fatal(err)
	}
	gwServer := httptest.NewServer(gw.Handler())
	defer gwServer.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	reqBody := `{"model":"qwen3.5","messages":[{"role":"user","content":"hi"}],"stream":true}`
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, gwServer.URL+"/v1/chat/completions", strings.NewReader(reqBody))
	if err != nil {
		t.Fatal(err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		t.Fatalf("stream request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content-type=%q", ct)
	}
	reader := bufio.NewReader(resp.Body)
	lineCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		line, err := reader.ReadString('\n')
		if err != nil {
			errCh <- err
			return
		}
		lineCh <- line
	}()
	select {
	case err := <-errCh:
		t.Fatalf("read first chunk: %v", err)
	case line := <-lineCh:
		if line != "data: first\n" {
			t.Fatalf("first SSE line=%q, want data: first", line)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("gateway buffered streaming response; expected live passthrough")
	}
	releaseUpstream()
	rest, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read rest: %v", err)
	}
	if !strings.Contains(string(rest), "data: [DONE]") {
		t.Fatalf("missing [DONE]: %q", string(rest))
	}
}
