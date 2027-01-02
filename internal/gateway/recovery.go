package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/kdsmith18542/GoEdgeInfer/internal/schema"
)

// Outcomes reported in the X-GoEdgeInfer-Missed-Call-Check header.
const (
	missedCallNotNeeded   = "not_needed"  // the check selected no tool
	missedCallRecovered   = "recovered"   // the retry produced a valid tool call
	missedCallUnrecovered = "unrecovered" // a tool was selected but the retry produced no valid call
	missedCallError       = "error"       // the check request failed or was unreadable
)

const (
	missedCallCheckMaxTokens = 96
	// missedCallRetryMaxTokens applies when the client sets no limit: a required
	// tool call may be preceded by free text of any length on some upstreams.
	missedCallRetryMaxTokens = 1024
	missedCallContextTurns   = 4    // earlier user/assistant messages shown to the check
	missedCallSystemRunes    = 2000 // client system prompt
	missedCallTurnRunes      = 500  // each earlier message and the draft reply
)

// recoverMissedCall gives the model a second chance to call a tool when
// tool_choice is auto and the first reply contains no call. A constrained
// request selects one offered tool or none; if a tool is selected, the original
// request is retried with only that tool and tool_choice "required".
//
// It sends at most two upstream requests. Every other outcome, including an
// upstream error, leaves the original reply in place. The returned outcome is
// empty when the check does not apply.
func (g *Gateway) recoverMissedCall(ctx context.Context, req ChatRequest, tools []schema.Tool, strategy Strategy, resp *ChatResponse) (*ChatResponse, string) {
	if !g.RecoverMissedCalls || strategy != StrategyNative || len(tools) == 0 || !isMissedCallCandidate(req, resp) {
		return resp, ""
	}
	checkReq, none := missedCallCheckRequest(req, tools, resp.Choices[0].Message.Content)
	out, err := g.callUpstreamContext(ctx, checkReq)
	if err != nil {
		return resp, missedCallError
	}
	var picked struct {
		Tool string `json:"tool"`
	}
	if err := json.Unmarshal([]byte(out.Choices[0].Message.Content), &picked); err != nil {
		return resp, missedCallError
	}
	if picked.Tool == none {
		return resp, missedCallNotNeeded
	}
	var selected []schema.Tool
	for _, tool := range tools {
		if tool.Name == picked.Tool {
			selected = []schema.Tool{tool}
			break
		}
	}
	if selected == nil {
		return resp, missedCallError
	}
	retry := req
	// Offering a single tool with "required" is equivalent to naming it, and
	// also works on upstreams that ignore the named tool_choice form.
	retry.ToolChoice = "required"
	if retry.Tools, err = openAIToolsJSON(selected); err != nil {
		return resp, missedCallError
	}
	if retry.MaxTokens <= 0 {
		retry.MaxTokens = missedCallRetryMaxTokens
	}
	recovered, _, err := g.nativeAttempts(ctx, retry, selected, 0)
	if err != nil {
		return resp, missedCallUnrecovered
	}
	return recovered, missedCallRecovered
}

// isMissedCallCandidate reports whether a reply without tool calls answers a
// user message under tool_choice auto. Replies that follow a tool result are
// final answers and are not checked.
func isMissedCallCandidate(req ChatRequest, resp *ChatResponse) bool {
	tc, err := parseToolChoice(req.ToolChoice)
	if err != nil || tc.mode != "auto" {
		return false
	}
	if resp == nil || len(resp.Choices) == 0 || len(resp.Choices[0].Message.ToolCalls) > 0 {
		return false
	}
	if len(req.Messages) == 0 {
		return false
	}
	last := req.Messages[len(req.Messages)-1]
	return strings.EqualFold(last.Role, "user") && strings.TrimSpace(messageText(last.Content)) != ""
}

// missedCallCheckRequest builds the constrained selection request and returns
// the value that stands for "no tool". Tools are described in the prompt and
// not sent as tools, because llama-server rejects tools combined with
// response_format.
func missedCallCheckRequest(req ChatRequest, tools []schema.Tool, reply string) (ChatRequest, string) {
	none := "none"
	for hasToolNamed(tools, none) {
		none = "_" + none
	}
	names := []any{none}
	var sys strings.Builder
	sys.WriteString("An assistant replied to a user without calling a tool. Decide whether the latest user message needs one of these tools.\n\nTools:\n")
	for _, tool := range tools {
		names = append(names, tool.Name)
		fmt.Fprintf(&sys, "- %s", schema.ToolHints([]schema.Tool{tool}))
		if desc := strings.Join(strings.Fields(tool.Description), " "); desc != "" {
			fmt.Fprintf(&sys, ": %s", truncateRunes(desc, 160))
		}
		sys.WriteByte('\n')
	}
	fmt.Fprintf(&sys, `
Choose a tool only if the user asks for an action or information that the tool provides and the conversation contains its required arguments. A reply that only describes or claims an action has not performed it.
Choose %q if the user asks for a direct answer, says not to use a tool, asks about a tool, only makes conversation, or leaves out required information.
Return only JSON: {"tool":"<tool name or %s>"}.`, none, none)

	checkReq := ChatRequest{
		Model: req.Model,
		Messages: []Message{
			{Role: "system", Content: sys.String()},
			{Role: "user", Content: missedCallTranscript(req.Messages, reply)},
		},
		Temperature: new(float64),
		MaxTokens:   missedCallCheckMaxTokens,
		ResponseFormat: map[string]any{
			"type": "json_schema",
			"json_schema": map[string]any{
				"name":   "goedgeinfer_tool_selection",
				"strict": true,
				"schema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"tool": map[string]any{"type": "string", "enum": names},
					},
					"required":             []any{"tool"},
					"additionalProperties": false,
				},
			},
		},
	}
	return checkReq, none
}

// missedCallTranscript renders the client instructions, recent turns, the
// latest user message in full and the assistant reply. The last message must be
// the user's.
func missedCallTranscript(messages []Message, reply string) string {
	last := len(messages) - 1
	var system, turns []string
	for _, m := range messages[:last] {
		text := strings.TrimSpace(messageText(m.Content))
		if text == "" {
			continue
		}
		switch role := strings.ToLower(m.Role); role {
		case "system", "developer":
			system = append(system, text)
		case "user", "assistant":
			turns = append(turns, role+": "+truncateRunes(text, missedCallTurnRunes))
		}
	}
	if len(turns) > missedCallContextTurns {
		turns = turns[len(turns)-missedCallContextTurns:]
	}
	var b strings.Builder
	if len(system) > 0 {
		fmt.Fprintf(&b, "Assistant instructions:\n%s\n\n", truncateRunes(strings.Join(system, "\n\n"), missedCallSystemRunes))
	}
	if len(turns) > 0 {
		fmt.Fprintf(&b, "Earlier conversation:\n%s\n\n", strings.Join(turns, "\n"))
	}
	fmt.Fprintf(&b, "Latest user message:\n%s\n\n", strings.TrimSpace(messageText(messages[last].Content)))
	if reply = strings.TrimSpace(reply); reply == "" {
		reply = "(empty)"
	}
	fmt.Fprintf(&b, "Assistant reply:\n%s", truncateRunes(reply, missedCallTurnRunes))
	return b.String()
}

// messageText returns the text of a string or content-part message, ignoring
// images and other non-text parts.
func messageText(content any) string {
	switch v := content.(type) {
	case string:
		return v
	case []any:
		var parts []string
		for _, item := range v {
			part, _ := item.(map[string]any)
			if text, ok := part["text"].(string); ok {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "\n")
	default:
		return ""
	}
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "..."
}

func elapsedMS(start time.Time) string {
	return fmt.Sprintf("%d", time.Since(start).Milliseconds())
}
