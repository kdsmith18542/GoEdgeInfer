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
)

func TestMissingGroundingFacts(t *testing.T) {
	results := []string{`{"temperature_c":18,"condition":"cloudy"}`}
	missing := missingGroundingFacts("It is cloudy today.", results, "What is the weather in Boston?")
	if len(missing) != 1 || missing[0] != "18" {
		t.Fatalf("missing = %v, want [18]", missing)
	}
	missing = missingGroundingFacts("It is 18 degrees and cloudy.", results, "What is the weather in Boston?")
	if len(missing) != 0 {
		t.Fatalf("expected no missing facts, got %v", missing)
	}
}

func TestMissingGroundingFactsNumericEquivalent(t *testing.T) {
	results := []string{`{"balance":"12.50","currency":"USD"}`}
	missing := missingGroundingFacts("Your balance is 12.5 USD.", results, "What is my balance?")
	if len(missing) != 0 {
		t.Fatalf("expected numeric equivalence to satisfy 12.50, got %v", missing)
	}
	missing = missingGroundingFacts("Your balance is 12.5.", results, "What is my balance?")
	if len(missing) != 1 || missing[0] != "USD" {
		t.Fatalf("missing = %v, want [USD]", missing)
	}
}

func TestMissingGroundingFactsExcludesUserSupplied(t *testing.T) {
	results := []string{`{"customer_id":"C-42","balance":"12.50"}`}
	missing := missingGroundingFacts("Balance: 12.5", results, "What is the balance for customer C-42?")
	if len(missing) != 0 {
		t.Fatalf("facts already in user message should be excluded, got %v", missing)
	}
}

func TestMissingGroundingFactsFromSentence(t *testing.T) {
	results := []string{`{"results":["The cache eviction policy is LRU with a 60 second TTL."]}`}
	missing := missingGroundingFacts("It uses LRU with a 60s TTL.", results, "How does cache eviction work?")
	if len(missing) != 0 {
		t.Fatalf("expected sentence facts to be grounded, got %v", missing)
	}
	missing = missingGroundingFacts("It evicts old entries.", results, "How does cache eviction work?")
	if len(missing) != 3 {
		t.Fatalf("missing = %v, want 3 facts (60, LRU, TTL)", missing)
	}
}

const weatherTools = `[{"type":"function","function":{"name":"get_weather","description":"Get current weather","parameters":{"type":"object","properties":{"city":{"type":"string"}},"required":["city"],"additionalProperties":false}}}]`

func weatherToolCall() map[string]any {
	return map[string]any{
		"id":   "call_weather",
		"type": "function",
		"function": map[string]any{
			"name":      "get_weather",
			"arguments": `{"city":"Boston"}`,
		},
	}
}

func newWeatherGateway(t *testing.T, upURL string, verify bool) *Gateway {
	t.Helper()
	gw, err := NewGateway(upURL, "", "native", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := gw.RegisterTool("get_weather", func(_ context.Context, _ map[string]any) (any, error) {
		return map[string]any{"temperature_c": 18, "condition": "cloudy"}, nil
	}); err != nil {
		t.Fatal(err)
	}
	gw.ExecuteTools = true
	gw.MaxToolRounds = 2
	gw.VerifyGrounding = verify
	return gw
}

func TestGroundingVerifiesAnswer(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[int]any{
			1: testUpstreamResp("", weatherToolCall()),
			2: testUpstreamResp("It is 18 degrees and cloudy."),
		}[n])
	}))
	defer up.Close()
	gw := newWeatherGateway(t, up.URL, true)
	body := `{"model":"qwen3.5-0.8b","messages":[{"role":"user","content":"What is the weather in Boston?"}],"tools":` + weatherTools + `}`
	rr := postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if got := rr.Header().Get("X-GoEdgeInfer-Grounding"); got != "verified" {
		t.Fatalf("grounding header = %q, want verified", got)
	}
	if calls != 2 {
		t.Fatalf("expected 2 upstream calls, got %d", calls)
	}
}

func TestGroundingRepairsMissingFact(t *testing.T) {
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
		if n == 3 {
			repairReq = req
		}
		mu.Unlock()
		switch n {
		case 1:
			_ = json.NewEncoder(w).Encode(testUpstreamResp("", weatherToolCall()))
		case 2:
			_ = json.NewEncoder(w).Encode(testUpstreamResp("It is warm."))
		default:
			_ = json.NewEncoder(w).Encode(testUpstreamResp("It is 18°C and cloudy."))
		}
	}))
	defer up.Close()
	gw := newWeatherGateway(t, up.URL, true)
	body := `{"model":"qwen3.5-0.8b","messages":[{"role":"user","content":"What is the weather in Boston?"}],"tools":` + weatherTools + `}`
	rr := postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if got := rr.Header().Get("X-GoEdgeInfer-Grounding"); got != "repaired" {
		t.Fatalf("grounding header = %q, want repaired", got)
	}
	if calls != 3 {
		t.Fatalf("expected 3 upstream calls, got %d", calls)
	}
	var sawCorrection bool
	for _, m := range repairReq.Messages {
		if s, ok := m.Content.(string); ok && strings.Contains(s, "omitted required facts") && strings.Contains(s, "18") && strings.Contains(s, "cloudy") {
			sawCorrection = true
		}
	}
	if !sawCorrection {
		t.Fatalf("grounding correction prompt missing from repair request: %+v", repairReq.Messages)
	}
	var resp ChatResponse
	_ = json.Unmarshal(rr.Body.Bytes(), &resp)
	if resp.Choices[0].Message.Content != "It is 18°C and cloudy." {
		t.Fatalf("unexpected repaired content: %q", resp.Choices[0].Message.Content)
	}
}

func TestGroundingFailureReturns422(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		if n == 1 {
			_ = json.NewEncoder(w).Encode(testUpstreamResp("", weatherToolCall()))
			return
		}
		_ = json.NewEncoder(w).Encode(testUpstreamResp("I cannot help with that."))
	}))
	defer up.Close()
	gw := newWeatherGateway(t, up.URL, true)
	body := `{"model":"qwen3.5-0.8b","messages":[{"role":"user","content":"What is the weather in Boston?"}],"tools":` + weatherTools + `}`
	rr := postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "not grounded") || !strings.Contains(rr.Body.String(), "18") || !strings.Contains(rr.Body.String(), "cloudy") {
		t.Fatalf("error should name missing facts: %s", rr.Body.String())
	}
	if calls != 3 {
		t.Fatalf("expected 3 upstream calls (tool + answer + 1 repair), got %d", calls)
	}
}

func TestGroundingZeroRetriesFailsImmediately(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		if n == 1 {
			_ = json.NewEncoder(w).Encode(testUpstreamResp("", weatherToolCall()))
			return
		}
		_ = json.NewEncoder(w).Encode(testUpstreamResp("It is warm."))
	}))
	defer up.Close()
	gw := newWeatherGateway(t, up.URL, true)
	gw.GroundingRetries = 0
	body := `{"model":"qwen3.5-0.8b","messages":[{"role":"user","content":"What is the weather in Boston?"}],"tools":` + weatherTools + `}`
	rr := postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if calls != 2 {
		t.Fatalf("expected 2 upstream calls, got %d", calls)
	}
}

func TestGroundingConstrainedStrategy(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		switch n {
		case 1:
			_ = json.NewEncoder(w).Encode(testUpstreamResp(`{"name":"get_weather","arguments":{"city":"Boston"}}`))
		case 2:
			_ = json.NewEncoder(w).Encode(testUpstreamResp(`{"answer":"It is warm."}`))
		default:
			_ = json.NewEncoder(w).Encode(testUpstreamResp(`{"answer":"It is 18 and cloudy."}`))
		}
	}))
	defer up.Close()
	gw, err := NewGateway(up.URL, "", "auto", 0)
	if err != nil {
		t.Fatal(err)
	}
	_ = gw.RegisterTool("get_weather", func(_ context.Context, _ map[string]any) (any, error) {
		return map[string]any{"temperature_c": 18, "condition": "cloudy"}, nil
	})
	gw.ExecuteTools = true
	gw.MaxToolRounds = 2
	gw.VerifyGrounding = true
	body := `{"model":"SmolLM2-135M-Instruct","messages":[{"role":"user","content":"What is the weather in Boston?"}],"tools":` + weatherTools + `}`
	rr := postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if rr.Header().Get("X-GoEdgeInfer-Strategy") != "constrained_json" {
		t.Fatalf("wrong strategy: %s", rr.Header().Get("X-GoEdgeInfer-Strategy"))
	}
	if rr.Header().Get("X-GoEdgeInfer-Grounding") != "repaired" {
		t.Fatalf("grounding header = %q, want repaired", rr.Header().Get("X-GoEdgeInfer-Grounding"))
	}
	var resp ChatResponse
	_ = json.Unmarshal(rr.Body.Bytes(), &resp)
	if resp.Choices[0].Message.Content != "It is 18 and cloudy." {
		t.Fatalf("unexpected content: %q", resp.Choices[0].Message.Content)
	}
}

func TestMissingGroundingFactsExplicitPolicy(t *testing.T) {
	src := groundingSource{
		raw:      `{"balance":"12.50","internal":"secret-metadata"}`,
		explicit: true,
		required: []string{"12.50"},
	}
	if missing := missingGroundingFactsForSources("Balance is 12.5.", []groundingSource{src}, ""); len(missing) != 0 {
		t.Fatalf("explicit numeric fact should match numerically, got %v", missing)
	}
	// Only explicit facts are required; heuristic fields in Value are ignored.
	if missing := missingGroundingFactsForSources("Balance is 12.5.", []groundingSource{src}, ""); len(missing) != 0 {
		t.Fatalf("heuristic secret-metadata should not be required, got %v", missing)
	}
	// Explicit facts are required even when the user message also contains them.
	if missing := missingGroundingFactsForSources("Done.", []groundingSource{src}, "My balance is 12.50"); len(missing) != 1 || missing[0] != "12.50" {
		t.Fatalf("explicit fact should remain required despite user text, got %v", missing)
	}
	// Explicit empty list disables fact requirements for that result.
	empty := groundingSource{raw: `{"status":"ok"}`, explicit: true}
	for _, content := range []string{"", "Done."} {
		if missing := missingGroundingFactsForSources(content, []groundingSource{empty}, ""); len(missing) != 0 {
			t.Fatalf("explicit empty facts should require nothing, got %v", missing)
		}
	}
}

func TestGroundedResultHTTPExplicitPolicy(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		if n == 1 {
			_ = json.NewEncoder(w).Encode(testUpstreamResp("", weatherToolCall()))
			return
		}
		_ = json.NewEncoder(w).Encode(testUpstreamResp("Balance is 12.5."))
	}))
	defer up.Close()
	gw, err := NewGateway(up.URL, "", "native", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := gw.RegisterTool("get_weather", func(_ context.Context, _ map[string]any) (any, error) {
		return GroundedResult{
			Value:         map[string]any{"balance": "12.50", "internal": "ignore-me"},
			RequiredFacts: []string{"12.50"},
		}, nil
	}); err != nil {
		t.Fatal(err)
	}
	gw.ExecuteTools = true
	gw.MaxToolRounds = 2
	gw.VerifyGrounding = true
	body := `{"model":"qwen3.5-0.8b","messages":[{"role":"user","content":"What is the balance?"}],"tools":` + weatherTools + `}`
	rr := postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if rr.Header().Get("X-GoEdgeInfer-Grounding") != "verified" {
		t.Fatalf("grounding header = %q", rr.Header().Get("X-GoEdgeInfer-Grounding"))
	}
}

func TestGroundedResultEmptyFactsRequiresNothing(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		if n == 1 {
			_ = json.NewEncoder(w).Encode(testUpstreamResp("", weatherToolCall()))
			return
		}
		_ = json.NewEncoder(w).Encode(testUpstreamResp("All done, no specific values."))
	}))
	defer up.Close()
	gw, err := NewGateway(up.URL, "", "native", 0)
	if err != nil {
		t.Fatal(err)
	}
	_ = gw.RegisterTool("get_weather", func(_ context.Context, _ map[string]any) (any, error) {
		return GroundedResult{Value: map[string]any{"status": "ok"}, RequiredFacts: []string{}}, nil
	})
	gw.ExecuteTools = true
	gw.MaxToolRounds = 2
	gw.VerifyGrounding = true
	body := `{"model":"qwen3.5-0.8b","messages":[{"role":"user","content":"Do it"}],"tools":` + weatherTools + `}`
	rr := postChat(t, gw.Handler(), body)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if rr.Header().Get("X-GoEdgeInfer-Grounding") != "verified" {
		t.Fatalf("grounding header = %q", rr.Header().Get("X-GoEdgeInfer-Grounding"))
	}
}
