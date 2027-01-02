package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/kdsmith18542/GoEdgeInfer/internal/schema"
)

// Message is an OpenAI-style chat message.
type Message struct {
	Role       string     `json:"role"`
	Content    any        `json:"content,omitempty"`
	Name       string     `json:"name,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
}

// ToolCall is an OpenAI-style tool call.
type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

// FunctionCall is the function name and JSON-encoded arguments.
type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ChatRequest is the OpenAI-compatible request subset the gateway handles.
type ChatRequest struct {
	Model          string          `json:"model,omitempty"`
	Messages       []Message       `json:"messages"`
	Temperature    *float64        `json:"temperature,omitempty"`
	MaxTokens      int             `json:"max_tokens,omitempty"`
	Tools          json.RawMessage `json:"tools,omitempty"`
	ToolChoice     any             `json:"tool_choice,omitempty"`
	ResponseFormat any             `json:"response_format,omitempty"`
	Stream         bool            `json:"stream,omitempty"`
}

// ChatResponse is the normalized OpenAI-compatible response.
type ChatResponse struct {
	ID      string           `json:"id"`
	Object  string           `json:"object"`
	Created int64            `json:"created"`
	Model   string           `json:"model"`
	Choices []ResponseChoice `json:"choices"`
	Usage   any              `json:"usage,omitempty"`
}

// ResponseChoice is one completion choice.
type ResponseChoice struct {
	Index        int             `json:"index"`
	Message      ResponseMessage `json:"message"`
	FinishReason string          `json:"finish_reason"`
}

// ResponseMessage is the assistant message.
type ResponseMessage struct {
	Role      string     `json:"role"`
	Content   string     `json:"content"`
	ToolCalls []ToolCall `json:"tool_calls,omitempty"`
}

type upstreamChoice struct {
	Index   int `json:"index"`
	Message struct {
		Role      string     `json:"role"`
		Content   string     `json:"content"`
		ToolCalls []ToolCall `json:"tool_calls"`
	} `json:"message"`
	FinishReason string `json:"finish_reason"`
}

type upstreamResponse struct {
	ID      string           `json:"id"`
	Model   string           `json:"model"`
	Choices []upstreamChoice `json:"choices"`
	Usage   any              `json:"usage,omitempty"`
	Error   *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

// Gateway is a model-aware edge tool-calling proxy.
type Gateway struct {
	Upstream       string
	DefaultModel   string
	Strategy       Strategy // empty = auto-select by model
	RepairAttempts int      // retries after first invalid/missing call
	Client         *http.Client

	// ExecuteTools enables the allowlisted server-side tool loop. Only tools
	// explicitly registered via RegisterTool/RegisterBuiltinTools are executed;
	// any unregistered call is returned to the client untouched.
	ExecuteTools  bool
	MaxToolRounds int
	// MaxTools > 0 selects at most that many tools lexically relevant to the
	// last user message before calling upstream (for large tool catalogs).
	MaxTools int
	// RecoverMissedCalls checks native replies that contain no tool call while
	// tool_choice is auto, and retries with a required tool when the check
	// selects one. It adds one or two upstream requests per checked reply.
	RecoverMissedCalls bool
	// VerifyGrounding checks that final answers contain salient facts from
	// executed tool results. Missing facts trigger up to GroundingRetries
	// correction passes; if still missing, the request fails with 422.
	VerifyGrounding bool
	// GroundingRetries bounds corrective passes after an ungrounded answer.
	GroundingRetries int

	handlersMu sync.RWMutex
	handlers   map[string]ToolHandler
	toolSpecs  map[string]ToolSpec
	approvals  map[string]bool
}

// NewGateway validates flags and constructs a Gateway.
func NewGateway(upstream, defaultModel, strategy string, repairAttempts int) (*Gateway, error) {
	if strings.TrimSpace(upstream) == "" {
		return nil, fmt.Errorf("upstream URL is required")
	}
	st, auto, err := ParseStrategy(strategy)
	if err != nil {
		return nil, err
	}
	if repairAttempts < 0 {
		repairAttempts = 0
	}
	g := &Gateway{
		Upstream:         strings.TrimRight(upstream, "/"),
		DefaultModel:     defaultModel,
		RepairAttempts:   repairAttempts,
		Client:           &http.Client{Timeout: 120 * time.Second},
		MaxToolRounds:    3,
		GroundingRetries: 1,
		handlers:         make(map[string]ToolHandler),
		toolSpecs:        make(map[string]ToolSpec),
		approvals:        make(map[string]bool),
	}
	if !auto {
		g.Strategy = st
	}
	return g, nil
}

// Handler returns the HTTP routes.
func (g *Gateway) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.HandleFunc("/v1/chat/completions", g.handleChat)
	mux.HandleFunc("/v1/models", g.handleModels)
	mux.HandleFunc("/mcp", g.handleMCP)
	return mux
}

func (g *Gateway) handleModels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "GET required")
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, g.Upstream+"/v1/models", nil)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	resp, err := g.Client.Do(req)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "application/json"
	}
	w.Header().Set("Content-Type", ct)
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(raw)
}

func (g *Gateway) handleChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "failed to read body")
		return
	}
	var req ChatRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request")
		return
	}
	if len(bytes.TrimSpace(req.Tools)) == 0 || string(bytes.TrimSpace(req.Tools)) == "null" {
		g.proxyRaw(w, r, body)
		return
	}
	tools, err := schema.ParseTools(req.Tools)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(tools) == 0 {
		g.proxyRaw(w, r, body)
		return
	}
	tc, err := parseToolChoice(req.ToolChoice)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if tc.mode == "function" && !hasToolNamed(tools, tc.name) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("tool_choice references unknown tool %q", tc.name))
		return
	}
	allTools := tools
	totalTools := len(tools)
	if g.MaxTools > 0 && len(tools) > g.MaxTools {
		tools = schema.SelectTools(tools, lastUserText(req.Messages), g.MaxTools)
		if tc.mode == "function" && !hasToolNamed(tools, tc.name) {
			for _, tool := range allTools {
				if tool.Name == tc.name {
					tools = append(tools, tool)
					break
				}
			}
		}
		selectedJSON, err := openAIToolsJSON(tools)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		req.Tools = selectedJSON
	}
	strategy := g.Strategy
	if strategy == "" {
		model := req.Model
		if (model == "" || strings.EqualFold(model, "local")) && g.DefaultModel != "" {
			model = g.DefaultModel
		}
		strategy = SelectStrategy(model)
	}
	ad := schema.AdaptTools(tools, schema.AdaptOptions{MaxDescriptionChars: 110, MaxNameLen: 32})
	resp, callMeta, err := g.callStrategy(req, tools, ad, strategy)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	recoveryStart := time.Now()
	resp, missedCall := g.recoverMissedCall(r.Context(), req, tools, strategy, resp)
	recoveryMS := elapsedMS(recoveryStart)
	rounds, approvals, grounding, err := g.runToolLoop(r.Context(), &req, tools, ad, strategy, &resp)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if !req.Stream {
		w.Header().Set("Content-Type", "application/json")
	}
	w.Header().Set("X-GoEdgeInfer-Strategy", string(strategy))
	if callMeta != "" {
		w.Header().Set("X-GoEdgeInfer-Validation", callMeta)
	}
	if missedCall != "" {
		w.Header().Set("X-GoEdgeInfer-Missed-Call-Check", missedCall)
		w.Header().Set("X-GoEdgeInfer-Missed-Call-Ms", recoveryMS)
	}
	if rounds > 0 {
		w.Header().Set("X-GoEdgeInfer-Tool-Rounds", fmt.Sprintf("%d", rounds))
	}
	if len(approvals) > 0 {
		w.Header().Set("X-GoEdgeInfer-Approval-Required", strings.Join(approvals, ","))
	}
	if grounding != "" {
		w.Header().Set("X-GoEdgeInfer-Grounding", grounding)
	}
	if len(tools) < totalTools {
		w.Header().Set("X-GoEdgeInfer-Tools-Selected", fmt.Sprintf("%d/%d", len(tools), totalTools))
	}
	if req.Stream {
		writeChatStream(w, resp)
		return
	}
	_ = json.NewEncoder(w).Encode(resp)
}

func openAIToolsJSON(tools []schema.Tool) (json.RawMessage, error) {
	out := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		fn := map[string]any{"name": t.Name, "parameters": map[string]any(t.Parameters)}
		if t.Description != "" {
			fn["description"] = t.Description
		}
		out = append(out, map[string]any{"type": "function", "function": fn})
	}
	b, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	return b, nil
}

func lastUserText(messages []Message) string {
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		if !strings.EqualFold(m.Role, "user") {
			continue
		}
		if s, ok := m.Content.(string); ok {
			return s
		}
		b, _ := json.Marshal(m.Content)
		return string(b)
	}
	return ""
}

// runToolLoop executes allowlisted tools and asks the model again, up to
// MaxToolRounds times. If any returned call has no registered handler, nothing
// is executed and the original response is returned for the client to handle.
// Tools marked approval-required are never auto-executed; their names are
// returned so the caller can route them to human approval.
func (g *Gateway) runToolLoop(ctx context.Context, req *ChatRequest, tools []schema.Tool, ad *schema.Adaptation, strategy Strategy, resp **ChatResponse) (int, []string, string, error) {
	if *resp == nil || len((*resp).Choices) == 0 {
		return 0, nil, "", nil
	}
	userText := allUserText(req.Messages)
	if calls := (*resp).Choices[0].Message.ToolCalls; len(calls) > 0 {
		if required := g.requiredApprovals(calls); len(required) > 0 {
			return 0, required, "", nil
		}
	}
	if !g.ExecuteTools || g.MaxToolRounds <= 0 {
		return 0, nil, "", nil
	}
	var toolResults []groundingSource
	rounds := 0
	for rounds < g.MaxToolRounds {
		calls := (*resp).Choices[0].Message.ToolCalls
		if len(calls) == 0 {
			break
		}
		if required := g.requiredApprovals(calls); len(required) > 0 {
			return rounds, required, "", nil
		}
		if !g.hasHandlers(calls) {
			break
		}
		results := make([]string, len(calls))
		directContent := ""
		direct := false
		for i, tc := range calls {
			args := map[string]any{}
			if strings.TrimSpace(tc.Function.Arguments) != "" {
				if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
					return rounds, nil, "", fmt.Errorf("invalid tool arguments for %s: %w", tc.Function.Name, err)
				}
			}
			val, err := g.executeTool(ctx, tc.Function.Name, args)
			explicitFacts := []string(nil)
			explicitGrounding := false
			if err != nil {
				val = map[string]any{"error": err.Error()}
			} else {
				if gr, ok := asGroundedResult(val); ok {
					val = gr.Value
					explicitFacts = gr.RequiredFacts
					explicitGrounding = true
				}
				if len(calls) == 1 {
					if dr, ok := asDirectResponse(val); ok {
						direct = true
						directContent = dr.Content
					}
				}
			}
			if direct {
				continue
			}
			b, _ := json.Marshal(val)
			results[i] = string(b)
			if err == nil {
				toolResults = append(toolResults, groundingSource{
					raw:      results[i],
					explicit: explicitGrounding,
					required: explicitFacts,
				})
			}
		}
		if direct {
			*resp = directChatResponse(*resp, directContent)
			rounds++
			return rounds, nil, "", nil
		}
		next := *req
		next.Messages = append([]Message(nil), req.Messages...)
		// The forced tool choice applies to the initial call; after executing
		// tools the follow-up may produce the final answer.
		next.ToolChoice = nil
		if strategy == StrategyNative {
			next.Messages = append(next.Messages, Message{Role: "assistant", Content: (*resp).Choices[0].Message.Content, ToolCalls: calls})
			for i, tc := range calls {
				next.Messages = append(next.Messages, Message{Role: "tool", ToolCallID: tc.ID, Name: tc.Function.Name, Content: results[i]})
			}
		} else {
			for i, tc := range calls {
				next.Messages = append(next.Messages,
					Message{Role: "assistant", Content: fmt.Sprintf("TOOL_CALL {\"name\":%q,\"arguments\":%s}", tc.Function.Name, tc.Function.Arguments)},
					Message{Role: "user", Content: fmt.Sprintf("Tool result for %s: %s. Use this result to answer the user's request.", tc.Function.Name, results[i])},
				)
			}
		}
		*req = next
		nextResp, _, err := g.callStrategy(next, tools, ad, strategy)
		if err != nil {
			return rounds, nil, "", err
		}
		*resp = nextResp
		rounds++
	}
	if g.VerifyGrounding && len(toolResults) > 0 && len((*resp).Choices) > 0 && len((*resp).Choices[0].Message.ToolCalls) == 0 {
		grounding, err := g.verifyGrounding(req, tools, ad, strategy, resp, toolResults, userText)
		if err != nil {
			return rounds, nil, "", err
		}
		return rounds, nil, grounding, nil
	}
	return rounds, nil, "", nil
}

func (g *Gateway) callStrategy(req ChatRequest, tools []schema.Tool, ad *schema.Adaptation, strategy Strategy) (*ChatResponse, string, error) {
	switch strategy {
	case StrategyNative:
		return g.nativeStrategy(req, tools)
	case StrategyConstrainedJSON:
		return g.constrainedStrategy(req, ad)
	case StrategyAdaptedText:
		return g.adaptedTextStrategy(req, ad)
	default:
		return nil, "", fmt.Errorf("unknown strategy")
	}
}

// verifyGrounding checks that the final answer includes salient facts from
// executed tool results, giving the model bounded correction attempts.
func (g *Gateway) verifyGrounding(req *ChatRequest, tools []schema.Tool, ad *schema.Adaptation, strategy Strategy, resp **ChatResponse, toolResults []groundingSource, userText string) (string, error) {
	content := (*resp).Choices[0].Message.Content
	missing := missingGroundingFactsForSources(content, toolResults, userText)
	if len(missing) == 0 {
		return "verified", nil
	}
	messages := append([]Message(nil), req.Messages...)
	messages = append(messages,
		Message{Role: "assistant", Content: content},
		Message{Role: "user", Content: groundingRepairText(missing)},
	)
	attempts := g.GroundingRetries
	if attempts < 0 {
		attempts = 0
	}
	for attempt := 0; attempt < attempts; attempt++ {
		next := *req
		next.Messages = messages
		newResp, _, err := g.callStrategy(next, tools, ad, strategy)
		if err != nil {
			return "", err
		}
		if newResp == nil || len(newResp.Choices) == 0 {
			return "", fmt.Errorf("grounding correction returned no choices")
		}
		if len(newResp.Choices[0].Message.ToolCalls) > 0 {
			return "", fmt.Errorf("grounding correction returned tool calls instead of a final answer")
		}
		content = newResp.Choices[0].Message.Content
		missing = missingGroundingFactsForSources(content, toolResults, userText)
		if len(missing) == 0 {
			*resp = newResp
			return "repaired", nil
		}
		messages = append(messages,
			Message{Role: "assistant", Content: content},
			Message{Role: "user", Content: groundingRepairText(missing)},
		)
	}
	return "", fmt.Errorf("final answer is not grounded in tool results; missing facts: %s", formatMissingFacts(missing))
}

func (g *Gateway) proxyRaw(w http.ResponseWriter, r *http.Request, body []byte) {
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, g.Upstream+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := g.Client.Do(req)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	defer func() { _ = resp.Body.Close() }()
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "application/json"
	}
	w.Header().Set("Content-Type", ct)
	if cc := resp.Header.Get("Cache-Control"); cc != "" {
		w.Header().Set("Cache-Control", cc)
	}
	w.WriteHeader(resp.StatusCode)
	if strings.Contains(strings.ToLower(ct), "text/event-stream") {
		flusher, _ := w.(http.Flusher)
		buf := make([]byte, 32*1024)
		for {
			n, readErr := resp.Body.Read(buf)
			if n > 0 {
				if _, writeErr := w.Write(buf[:n]); writeErr != nil {
					return
				}
				if flusher != nil {
					flusher.Flush()
				}
			}
			if readErr != nil {
				return
			}
		}
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	_, _ = w.Write(raw)
}

func (g *Gateway) callUpstream(req ChatRequest) (*upstreamResponse, error) {
	return g.callUpstreamContext(context.Background(), req)
}

func (g *Gateway) callUpstreamContext(ctx context.Context, req ChatRequest) (*upstreamResponse, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, g.Upstream+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := g.Client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("upstream HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var out upstreamResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("upstream invalid JSON: %w", err)
	}
	if out.Error != nil && out.Error.Message != "" {
		return nil, fmt.Errorf("upstream error: %s", out.Error.Message)
	}
	if len(out.Choices) == 0 {
		return nil, fmt.Errorf("upstream returned no choices")
	}
	return &out, nil
}

func (g *Gateway) nativeStrategy(req ChatRequest, tools []schema.Tool) (*ChatResponse, string, error) {
	return g.nativeAttempts(context.Background(), req, tools, g.RepairAttempts)
}

// nativeAttempts calls the native tools API and validates the result, retrying
// up to repairAttempts times with feedback.
func (g *Gateway) nativeAttempts(ctx context.Context, req ChatRequest, tools []schema.Tool, repairAttempts int) (*ChatResponse, string, error) {
	tc, err := parseToolChoice(req.ToolChoice)
	if err != nil {
		return nil, "", err
	}
	messages := append([]Message(nil), req.Messages...)
	var lastErr string
	for attempt := 0; attempt <= repairAttempts; attempt++ {
		upReq := req
		upReq.Messages = messages
		upReq.Stream = false
		out, err := g.callUpstreamContext(ctx, upReq)
		if err != nil {
			return nil, "", err
		}
		choice := out.Choices[0]
		calls := make([]schema.ToolCall, 0, len(choice.Message.ToolCalls))
		var parseErr string
		for _, tc := range choice.Message.ToolCalls {
			args := map[string]any{}
			if strings.TrimSpace(tc.Function.Arguments) != "" {
				if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
					parseErr = "invalid native tool arguments: " + err.Error()
					break
				}
			}
			calls = append(calls, schema.ToolCall{Name: tc.Function.Name, Arguments: args})
		}
		if parseErr == "" {
			for _, call := range calls {
				if err := schema.ValidateCallAgainstTools(tools, call); err != nil {
					parseErr = err.Error()
					break
				}
			}
		}
		if parseErr == "" {
			if err := validateToolChoice(tc, toolCallNames(calls)); err != nil {
				parseErr = err.Error()
			}
		}
		if parseErr == "" {
			return normalizeNativeResponse(out, choice), "valid", nil
		}
		lastErr = parseErr
		if attempt == repairAttempts {
			break
		}
		messages = append(messages,
			Message{Role: "assistant", Content: choice.Message.Content, ToolCalls: choice.Message.ToolCalls},
			Message{Role: "user", Content: repairText(StrategyNative, lastErr, schema.ToolHints(tools), tc)},
		)
	}
	return nil, "", fmt.Errorf("tool call failed validation after repair: %s", lastErr)
}

func (g *Gateway) constrainedStrategy(req ChatRequest, ad *schema.Adaptation) (*ChatResponse, string, error) {
	tc, err := parseToolChoice(req.ToolChoice)
	if err != nil {
		return nil, "", err
	}
	messages := withSystemPrompt(req.Messages, ad.SystemPromptJSON())
	var lastErr string
	for attempt := 0; attempt <= g.RepairAttempts; attempt++ {
		upReq := req
		upReq.Messages = messages
		upReq.Stream = false
		upReq.Tools = nil
		upReq.ToolChoice = nil
		upReq.ResponseFormat = schema.StructuredResponseFormat(ad)
		out, err := g.callUpstream(upReq)
		if err != nil {
			return nil, "", err
		}
		choice := out.Choices[0]
		resp, err := responseFromConstrained(choice, ad, out)
		if err == nil {
			err = validateToolChoiceResponse(tc, resp)
		}
		if err == nil {
			return resp, "valid", nil
		}
		lastErr = err.Error()
		if attempt == g.RepairAttempts {
			break
		}
		messages = append(messages,
			Message{Role: "assistant", Content: choice.Message.Content},
			Message{Role: "user", Content: repairText(StrategyConstrainedJSON, lastErr, ad.ToolHints(), tc)},
		)
	}
	return nil, "", fmt.Errorf("constrained output failed validation after repair: %s", lastErr)
}

func (g *Gateway) adaptedTextStrategy(req ChatRequest, ad *schema.Adaptation) (*ChatResponse, string, error) {
	tc, err := parseToolChoice(req.ToolChoice)
	if err != nil {
		return nil, "", err
	}
	messages := withSystemPrompt(req.Messages, ad.SystemPrompt())
	var lastErr string
	for attempt := 0; attempt <= g.RepairAttempts; attempt++ {
		upReq := req
		upReq.Messages = messages
		upReq.Stream = false
		upReq.Tools = nil
		upReq.ToolChoice = nil
		upReq.ResponseFormat = nil
		out, err := g.callUpstream(upReq)
		if err != nil {
			return nil, "", err
		}
		choice := out.Choices[0]
		calls, parseErr := schema.ParseToolCalls(choice.Message.Content)
		if parseErr != nil {
			lastErr = parseErr.Error()
		} else if len(calls) == 0 {
			if tcErr := validateToolChoice(tc, nil); tcErr != nil {
				lastErr = tcErr.Error()
			} else {
				return &ChatResponse{
					ID: firstNonEmpty(out.ID, "chatcmpl-gateway"), Object: "chat.completion", Created: time.Now().Unix(), Model: firstNonEmpty(out.Model, req.Model),
					Choices: []ResponseChoice{{Index: 0, Message: ResponseMessage{Role: "assistant", Content: choice.Message.Content}, FinishReason: "stop"}},
					Usage:   out.Usage,
				}, "no_call", nil
			}
		} else {
			restored, err := ad.Resolve(calls[0])
			if err == nil {
				if tcErr := validateToolChoice(tc, []string{restored.Name}); tcErr != nil {
					lastErr = tcErr.Error()
				} else {
					return &ChatResponse{
						ID: firstNonEmpty(out.ID, "chatcmpl-gateway"), Object: "chat.completion", Created: time.Now().Unix(), Model: firstNonEmpty(out.Model, req.Model),
						Choices: []ResponseChoice{{Index: 0, Message: ResponseMessage{Role: "assistant", ToolCalls: []ToolCall{toOpenAIToolCall("call_1", restored)}}, FinishReason: "tool_calls"}},
						Usage:   out.Usage,
					}, "valid", nil
				}
			} else {
				lastErr = err.Error()
			}
		}
		if attempt == g.RepairAttempts {
			break
		}
		messages = append(messages,
			Message{Role: "assistant", Content: choice.Message.Content},
			Message{Role: "user", Content: repairText(StrategyAdaptedText, lastErr, ad.ToolHints(), tc)},
		)
	}
	return nil, "", fmt.Errorf("adapted output failed validation after repair: %s", lastErr)
}

func responseFromConstrained(choice upstreamChoice, ad *schema.Adaptation, out *upstreamResponse) (*ChatResponse, error) {
	calls, parseErr := schema.ParseToolCalls(choice.Message.Content)
	if parseErr != nil {
		return nil, fmt.Errorf("parse constrained output: %w", parseErr)
	}
	if len(calls) > 0 {
		restored, err := ad.Resolve(calls[0])
		if err != nil {
			return nil, err
		}
		return &ChatResponse{
			ID: firstNonEmpty(out.ID, "chatcmpl-gateway"), Object: "chat.completion", Created: time.Now().Unix(), Model: firstNonEmpty(out.Model, ""),
			Choices: []ResponseChoice{{Index: 0, Message: ResponseMessage{Role: "assistant", ToolCalls: []ToolCall{toOpenAIToolCall("call_1", restored)}}, FinishReason: "tool_calls"}},
			Usage:   out.Usage,
		}, nil
	}
	if answer, ok := schema.ParseJSONAnswer(choice.Message.Content); ok {
		return &ChatResponse{
			ID: firstNonEmpty(out.ID, "chatcmpl-gateway"), Object: "chat.completion", Created: time.Now().Unix(), Model: firstNonEmpty(out.Model, ""),
			Choices: []ResponseChoice{{Index: 0, Message: ResponseMessage{Role: "assistant", Content: answer}, FinishReason: "stop"}},
			Usage:   out.Usage,
		}, nil
	}
	return nil, fmt.Errorf("constrained output is neither a valid tool call nor an answer object")
}

func normalizeNativeResponse(out *upstreamResponse, choice upstreamChoice) *ChatResponse {
	msg := ResponseMessage{Role: "assistant", Content: choice.Message.Content}
	for i, tc := range choice.Message.ToolCalls {
		tc.ID = firstNonEmpty(tc.ID, fmt.Sprintf("call_%d", i+1))
		tc.Type = firstNonEmpty(tc.Type, "function")
		msg.ToolCalls = append(msg.ToolCalls, tc)
	}
	finish := choice.FinishReason
	if finish == "" && len(msg.ToolCalls) > 0 {
		finish = "tool_calls"
	}
	if finish == "" {
		finish = "stop"
	}
	return &ChatResponse{
		ID:      firstNonEmpty(out.ID, "chatcmpl-gateway"),
		Object:  "chat.completion",
		Created: time.Now().Unix(),
		Model:   out.Model,
		Choices: []ResponseChoice{{Index: 0, Message: msg, FinishReason: finish}},
		Usage:   out.Usage,
	}
}

func toOpenAIToolCall(id string, call schema.ToolCall) ToolCall {
	b, _ := json.Marshal(call.Arguments)
	return ToolCall{ID: id, Type: "function", Function: FunctionCall{Name: call.Name, Arguments: string(b)}}
}

func withSystemPrompt(messages []Message, protocol string) []Message {
	var existing string
	rest := make([]Message, 0, len(messages)+1)
	for _, m := range messages {
		if strings.EqualFold(m.Role, "system") {
			if s, ok := m.Content.(string); ok && s != "" {
				if existing != "" {
					existing += "\n\n"
				}
				existing += s
			}
			continue
		}
		rest = append(rest, m)
	}
	combined := protocol
	if existing != "" {
		combined = existing + "\n\n" + protocol
	}
	out := make([]Message, 0, len(rest)+1)
	out = append(out, Message{Role: "system", Content: combined})
	out = append(out, rest...)
	return out
}

func repairText(strategy Strategy, reason, hints string, tc toolChoice) string {
	format := "Return one corrected TOOL_CALL JSON line using only the provided tools and arguments, or answer normally if no tool is needed."
	switch strategy {
	case StrategyConstrainedJSON:
		format = "Return only one corrected JSON object: {\"name\":\"...\",\"arguments\":{...}} or {\"answer\":\"...\"}."
	case StrategyNative:
		format = "Use the provided native tool interface to call one valid tool, or answer directly if no tool is needed."
	}
	switch tc.mode {
	case "required":
		switch strategy {
		case StrategyConstrainedJSON:
			format = "Return only one corrected JSON tool call object {\"name\":\"...\",\"arguments\":{...}}; a tool call is required."
		default:
			format = "You must call one valid tool using only the provided tools and arguments; do not answer directly."
		}
	case "function":
		switch strategy {
		case StrategyConstrainedJSON:
			format = fmt.Sprintf("Return only one corrected JSON tool call object {\"name\":%q,\"arguments\":{...}}; a tool call is required.", tc.name)
		default:
			format = fmt.Sprintf("You must call the provided tool %q using valid arguments; do not answer directly.", tc.name)
		}
	case "none":
		switch strategy {
		case StrategyConstrainedJSON:
			format = "Return only a JSON answer object {\"answer\":\"...\"}; do not call any tool."
		default:
			format = "Answer directly without calling any tool."
		}
	}
	msg := "Your previous response was not accepted: " + reason + ". Fix it. " + format
	if hints != "" {
		msg += " Allowed tools: " + hints + "."
	}
	return msg
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func writeError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
