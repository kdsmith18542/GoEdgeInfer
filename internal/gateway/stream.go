package gateway

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

type streamChunk struct {
	ID      string         `json:"id"`
	Object  string         `json:"object"`
	Created int64          `json:"created"`
	Model   string         `json:"model"`
	Choices []streamChoice `json:"choices"`
}

type streamChoice struct {
	Index        int         `json:"index"`
	Delta        streamDelta `json:"delta"`
	FinishReason any         `json:"finish_reason"`
}

type streamDelta struct {
	Role      string           `json:"role,omitempty"`
	Content   string           `json:"content,omitempty"`
	ToolCalls []streamToolCall `json:"tool_calls,omitempty"`
}

type streamToolCall struct {
	Index    int          `json:"index"`
	ID       string       `json:"id,omitempty"`
	Type     string       `json:"type,omitempty"`
	Function FunctionCall `json:"function"`
}

// writeChatStream emits an already-validated ChatResponse as OpenAI-compatible
// Server-Sent Events. Tool-mode streaming is buffered until validation/repair/
// grounding complete; requests without tools are live-proxied instead.
func writeChatStream(w http.ResponseWriter, resp *ChatResponse) {
	if resp == nil {
		resp = &ChatResponse{}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	writeChunk := func(chunk streamChunk) bool {
		b, err := json.Marshal(chunk)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
			return false
		}
		if flusher != nil {
			flusher.Flush()
		}
		return true
	}
	id := firstNonEmpty(resp.ID, "chatcmpl-gateway")
	created := resp.Created
	if created == 0 {
		created = time.Now().Unix()
	}
	base := streamChunk{ID: id, Object: "chat.completion.chunk", Created: created, Model: resp.Model}
	for _, choice := range resp.Choices {
		role := firstNonEmpty(choice.Message.Role, "assistant")
		chunk := base
		chunk.Choices = []streamChoice{{Index: choice.Index, Delta: streamDelta{Role: role}}}
		if !writeChunk(chunk) {
			return
		}
		if choice.Message.Content != "" {
			chunk = base
			chunk.Choices = []streamChoice{{Index: choice.Index, Delta: streamDelta{Content: choice.Message.Content}}}
			if !writeChunk(chunk) {
				return
			}
		}
		for i, tc := range choice.Message.ToolCalls {
			chunk = base
			chunk.Choices = []streamChoice{{
				Index: choice.Index,
				Delta: streamDelta{ToolCalls: []streamToolCall{{
					Index:    i,
					ID:       tc.ID,
					Type:     firstNonEmpty(tc.Type, "function"),
					Function: tc.Function,
				}}},
			}}
			if !writeChunk(chunk) {
				return
			}
		}
		chunk = base
		chunk.Choices = []streamChoice{{
			Index:        choice.Index,
			Delta:        streamDelta{},
			FinishReason: firstNonEmpty(choice.FinishReason, "stop"),
		}}
		if !writeChunk(chunk) {
			return
		}
	}
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
	if flusher != nil {
		flusher.Flush()
	}
}
