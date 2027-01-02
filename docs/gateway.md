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

Evidence (local 2-thread llama-server):
- 22-case eval: Qwen3.5-0.8B native 21/22, forced adapted 14/22, constrained
  JSON 13/22; LFM3-1.7B native 22/22, adapted 9/22; SmolLM2-135M
  native/adapted 4/22, constrained 6/22.
- 50-case eval (harder nested arrays/objects, enums, restraint, extraction):
  Qwen3.5-0.8B native 47/50 (94%), LFM3-1.7B native 50/50 (100%), SmolLM2-135M
  constrained 12/50 (24%, fast but still too weak for general tool calling).

## HTTP API

`GET /v1/models` is passed through to upstream `/v1/models` (for OpenAI SDK
client compatibility; errors/status are relayed unchanged). `POST
/v1/chat/completions` supports non-streaming or SSE streaming.

Validated with the OpenAI Python SDK (`openai`): `client.models.list()`,
`client.chat.completions.create(..., tool_choice="required")` returning a
parsed `updateOrder` tool call, no-tools live streaming, and tool-mode SSE
streaming all worked end-to-end against Qwen3.5-0.8B (peak 62 °C).

- With no tools (or `tools: null`), the request is proxied raw to upstream.
  If upstream responds with `Content-Type: text/event-stream`, chunks are
  relayed live as they arrive (flushed per read; including `stream: true`).
- With tools, the gateway runs validation/repair (and optional allowlisted
  tool loop/grounding) and returns a normalized OpenAI `chat.completion` with
  validated `tool_calls` or content.
- With tools and `stream: true`, the gateway emits OpenAI-compatible
  `chat.completion.chunk` SSE after the response is validated (role delta,
  content or tool-call deltas, finish delta, then `data: [DONE]`). This is
  **buffered SSE compatibility** for streaming clients, not token-incremental
  output; validation/upstream failures before streaming return normal JSON
  error responses (4xx/5xx).
- Tool-mode streaming still sends the same `X-GoEdgeInfer-*` headers before
  the SSE body starts; no-tools raw passthrough leaves headers to upstream.

### MCP endpoint (`/mcp`)

`POST /mcp` is a stateless MCP Streamable-HTTP (legacy initialize handshake)
endpoint exposing registered gateway tool handlers:

- Methods: `initialize` (legacy protocol versions `2024-11-05`, `2025-03-26`,
  `2025-06-18`, `2025-11-25`; unknown versions fall back to `2025-11-25`),
  `ping`, `notifications/initialized`, `notifications/cancelled`,
  `tools/list`, and `tools/call`.
- JSON-RPC 2.0 responses are returned as `application/json` (single object or
  batch array); notifications return `202 Accepted` with an empty body.
  Malformed JSON returns HTTP 400 with `-32700`; malformed/non-object requests
  return `-32600`; unknown methods `-32601`; invalid params/arguments/unknown
  tools `-32602`.
- Registered tools use `RegisterToolSpec(name, description, parameters,
  handler)` (or built-ins `echo`/`get_time` with built-in schemas);
  `RegisterTool` registers a handler with a permissive object schema.
  `tools/list` returns `inputSchema` from the registered spec; `tools/call`
  validates arguments against that schema before execution.
- Tool execution errors return an MCP tool result with `isError: true` and the
  error text (not a protocol error). `DirectResponse` content is copied
  verbatim; other results are JSON-encoded text content. Tools marked with
  `RequireApproval` are never executed via `/mcp` and return `isError: true`
  ("tool requires human approval").
- Current limits: legacy initialize-handshake versions only (the modern
  2026-07-28+ `server/discover`/`_meta` era is not implemented); no SSE
  response stream (JSON responses only), no sessions, resources, prompts, or
  sampling. `GET`/`DELETE /mcp` return `405`.

### Tool choice enforcement

The gateway honors OpenAI `tool_choice` values:

- omitted / `"auto"`: existing behavior (model may call a tool or answer).
- `"required"`: the response must contain at least one tool call.
- `"none"`: the response must not contain tool calls.
- `{"type":"function","function":{"name":"..."}}`: every returned tool call
  must be that named tool; unknown names or malformed values return `400`
  before calling upstream.

Enforcement applies to native tools, constrained JSON, and adapted-text
strategies: violations trigger bounded repair attempts using tool-choice-aware
prompts, and a response still violating `tool_choice` returns `422`. An
explicitly named tool is preserved even if `--max-tools` filtering would
otherwise drop it. After server-side tool execution, `tool_choice` is cleared
for the follow-up call so the model can produce the final answer.

Real smoke: the `update_order_items` case missed the tool call in raw eval;
with `tool_choice: "required"` llama-server called `updateOrder` with exact
line-item arguments and the gateway validated it (repair-attempts 0 and 1).

### Missed-call recovery (opt-in)

With `tool_choice` omitted or `"auto"`, a reply without a tool call is normally
returned as is. `--recover-missed-calls` / `Gateway.RecoverMissedCalls` checks
such replies before returning them:

1. A second request asks the model to select one of the offered tools or
   `none`. Its output is constrained to those values with a JSON schema, and
   the tools are described in the prompt because llama-server rejects `tools`
   combined with `response_format`.
2. If a tool is selected, the original request is sent once more with only that
   tool and `tool_choice: "required"`. A call that passes schema validation
   replaces the first reply.

In every other case, including upstream errors and invalid arguments, the
client receives the first reply unchanged.

- **When it runs:** `native` strategy, `tool_choice` auto, and a last message
  from the user that contains text. Replies that follow a tool result are not
  checked, whether the tool ran in the client or in the gateway.
- **Cost:** one extra upstream request for each reply without a call, and two
  when a tool is selected. Ordinary answers pay for the first request, so
  workloads that mix chat and tools become slower.
- **Risk:** a wrong selection replaces a good answer with an unwanted tool
  call. With `--execute-tools` that call is executed like any other, so list
  tools with side effects in `--approval-tools`.
- **Interaction with other options:** the check considers the tools left by
  `--max-tools`; approval and streaming behave as for any other call. The retry
  uses the client's `max_tokens`, or 1024 when none is set.
- **Reasoning models:** disable reasoning in llama-server (`-rea off`).
  The check allows 96 output tokens, and reasoning can use them up.

The effect on real models has not been measured. `docs/benchmarks.md` describes
how to compare runs with and without the option.

Response headers:
- `X-GoEdgeInfer-Strategy`: `native`, `constrained_json`, or `adapted_text`
- `X-GoEdgeInfer-Validation`: `valid` (or error response status 422)
- `X-GoEdgeInfer-Tool-Rounds`: server-side executed tool rounds count (when > 0)
- `X-GoEdgeInfer-Approval-Required`: comma-separated tool names requiring
  human approval (tool calls are returned untouched for approval).
- `X-GoEdgeInfer-Missed-Call-Check`: `not_needed`, `recovered`, `unrecovered`
  (a tool was selected but the retry gave no valid call) or `error` (the check
  failed). Absent when no check ran.
- `X-GoEdgeInfer-Missed-Call-Ms`: time spent on the check and retry.
- `X-GoEdgeInfer-Grounding`: `verified` or `repaired` when
  `--verify-grounding` checked the final answer (absent when disabled or when
  no server-side tool result fed the answer).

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
  message, camelCase-aware tokens, word-boundary full-name matching so short
  names like `ls` do not boost on substrings of ordinary words, and a small
  specificity penalty for unmatched name tokens so `lookup_invoice` outranks
  near-match distractors like `lookup_invoice_archive`) and send at most N
  tools upstream. Response header `X-GoEdgeInfer-Tools-Selected: N/M`
  reports filtering. 104-tool and 304-tool Qwen smokes with `--max-tools 8`
  each passed all 5 catalog cases (304-tool: p95 2.63s, RSS peak 1125 MiB,
  64 °C).

### Grounding verification (opt-in)

`--verify-grounding` / `Gateway.VerifyGrounding` checks that the final
assistant answer mentions salient facts from executed tool results: numbers
(compared numerically, so `12.5` matches `12.50`), short string values,
acronyms and identifiers in longer text. Facts already present in the user's
own message are not required. On a miss, the gateway sends up to
`--grounding-retries` (default 1, `Gateway.GroundingRetries`) corrective turns
naming the missing facts; if the answer is still ungrounded it returns HTTP
422 with the missing facts rather than a potentially wrong answer. Successful
checks report `X-GoEdgeInfer-Grounding: verified|repaired`.

This is a heuristic and opt-in: handlers that return large/noisy records
should set explicit required facts with `GroundedResult` or use
`DirectResponse` (which bypasses model rewriting entirely). Grounding
correction does not execute additional tool calls; a correction that returns
tool calls fails with 422.

#### Explicit field-level policy (`GroundedResult`)

A handler can return `gateway.GroundedResult{Value: ..., RequiredFacts:
[]string{...}}`. For that tool result, `RequiredFacts` replaces heuristic fact
extraction from `Value`; explicit facts are always required even if they also
appear in the user prompt. Facts use the same matcher (numeric equivalence,
case-insensitive word-boundary substring for strings/phrases). An empty
`RequiredFacts` list means no facts are required for that result.
`DirectResponse` still bypasses model rewriting and grounding.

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

- Tool-mode streaming is buffered for validation/tool-loop integrity, not
  token-incremental; no-tools requests stream live from upstream.
- No arbitrary tool execution by design; handlers are Go code registered by the
  operator (CLI ships only safe built-ins).
- Schema validation supports a JSON Schema subset (objects, arrays, required,
  additionalProperties, enum, types, anyOf/oneOf); richer JSON Schema keywords
  are not enforced.
- Grounding verification is heuristic (numeric/short-string/acronym/
  identifier tokens), not semantic entailment.
- Multi-turn follow-up eval and larger tool-catalog retrieval remain active
  work; see `plan.md`.
