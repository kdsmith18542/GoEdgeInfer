# GoEdgeInfer Edge Gateway

`cmd/edgegateway` is a small model-aware OpenAI-compatible proxy for edge CPU
tool calling. It sits in front of a local `llama-server` and keeps the
protocol safe: validated tool calls, bounded repair, allowlisted tool
execution, deterministic value-copy, and approval escalation.

## Strategy selection

`internal/gateway` picks a protocol automatically by model (or set with
`--strategy`):

| Model family | Strategy | Behavior |
|---|---|---|
| Qwen3.5/Qwen3/Qwen2.5, LFM3/LFM2.5, Gemma 4/3, Granite 4.x, Llama 3.x, unknown | `native` | Uses server native `tools=` API; validates returned tool calls and retries on invalid ones. Best for models with native tool templates. |
| SmolLM | `constrained_json` | Adds compact tool prompt and `response_format` JSON schema union (`tool` or `{"answer":...}`); parses/restores/validates. Best for non-native tiny models. |
| manual `--strategy adapted_text` | `adapted_text` | Compact `TOOL_CALL {json}` prompt + tolerant parser. |

Evidence (local 2-thread llama-server, 22-case eval):
- Qwen3.5-0.8B native 21/22; forced adapted text 14/22; constrained JSON 13/22.
- LFM3-1.7B native 22/22; adapted text 9/22.
- SmolLM2-135M native/adapted 4/22; constrained JSON 6/22 (valid JSON fast, but
  still too weak for general tool calling).

## HTTP API

`POST /v1/chat/completions` (non-streaming; `stream:true` returns 400). With no
tools, the request is proxied raw to upstream. With tools, the gateway returns
a normalized OpenAI `chat.completion` with validated `tool_calls` or content.

Response headers:
- `X-GoEdgeInfer-Strategy`: `native`, `constrained_json`, or `adapted_text`
- `X-GoEdgeInfer-Validation`: `valid` (or error response status 422)
- `X-GoEdgeInfer-Tool-Rounds`: server-side executed tool rounds count (when > 0)
- `X-GoEdgeInfer-Approval-Required`: comma-separated tool names requiring
  human approval (tool calls are returned untouched for approval).

`GET /healthz` returns `{"status":"ok"}`.

## Allowlisted server-side tool loop

Off by default. Enable with `--execute-tools`:

```bash
go run ./cmd/edgegateway \
  --listen :8090 --upstream http://127.0.0.1:8080 --model qwen3.5-0.8b \
  --execute-tools --builtin-tools echo,get_time --max-tool-rounds 3 \
  --approval-tools send_email
```

- Only handlers explicitly registered via `RegisterTool` /
  `RegisterBuiltinTools` can execute. Any unregistered tool call is returned to
  the client untouched (never treated as a failure or executed).
- Built-ins: `echo` (text passthrough), `get_time` (UTC RFC3339/unix/human).
- The loop runs up to `--max-tool-rounds` (default 3). Handler errors are
  returned to the model as `{"error": ...}` within the bound.
- `--approval-tools` / `Gateway.RequireApproval`: named tools are never
  auto-executed; the tool call is returned to the caller with
  `X-GoEdgeInfer-Approval-Required` for human confirmation.
- `--max-tools N` / `Gateway.MaxTools`: for large catalogs, deterministically
  rank tools lexically (name/description/argument/enum match to last user
  message) and send at most N tools upstream. Response header
  `X-GoEdgeInfer-Tools-Selected: N/M` reports filtering. 104-tool Qwen smoke
  with `--max-tools 8` passed all 5 catalog cases.

### Deterministic value-copy (`DirectResponse`)

A handler can return `gateway.DirectResponse{Content: "..."}` for a single-call
round. The gateway copies `Content` verbatim as the final assistant message and
skips another model pass — useful for facts/balances/timestamps/verbatim local
records where model rewriting could hallucinate.

## Embedding custom handlers

```go
gw, _ := gateway.NewGateway("http://127.0.0.1:8080", "qwen3.5-0.8b", "auto", 1)
gw.ExecuteTools = true
gw.MaxToolRounds = 3
gw.RequireApproval("send_email")

_ = gw.RegisterTool("lookup_balance", func(ctx context.Context, args map[string]any) (any, error) {
    id, _ := args["customer_id"].(string)
    // Call only your own trusted local/API source here and bound timeouts.
    balance := lookupLocalBalance(id)
    return gateway.DirectResponse{Content: fmt.Sprintf("Balance: %s USD", balance)}, nil
})

http.ListenAndServe(":8090", gw.Handler())
```

Handler responsibility: validate business rules, use timeouts/least privilege,
and never expose arbitrary shell/network execution from model arguments. The
gateway validates arguments against the request's JSON Schema before calling a
handler.

## Limitations / next work

- Non-streaming only.
- No arbitrary tool execution by design; handlers are Go code registered by the
  operator (CLI ships only safe built-ins).
- Schema validation supports a JSON Schema subset (objects, arrays, required,
  additionalProperties, enum, types, anyOf/oneOf); richer JSON Schema keywords
  are not enforced.
- Multi-turn follow-up eval and larger tool-catalog retrieval remain active
  work; see `plan.md`.
