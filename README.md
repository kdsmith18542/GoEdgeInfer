# GoEdgeInfer

[![CI](https://github.com/kdsmith18542/GoEdgeInfer/actions/workflows/ci.yml/badge.svg?branch=master)](https://github.com/kdsmith18542/GoEdgeInfer/actions/workflows/ci.yml)
[![Security](https://github.com/kdsmith18542/GoEdgeInfer/actions/workflows/security.yml/badge.svg?branch=master)](https://github.com/kdsmith18542/GoEdgeInfer/actions/workflows/security.yml)
[![CodeQL](https://github.com/kdsmith18542/GoEdgeInfer/actions/workflows/codeql.yml/badge.svg?branch=master)](https://github.com/kdsmith18542/GoEdgeInfer/actions/workflows/codeql.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

A **FOSS, footprint-first inference gateway for small quantized models on edge
CPUs** — focused on reliable structured output and tool calling. No billing,
no metering, no cloud dependency, no telemetry.

> **2026-12-31 pivot:** the old metered SaaS / payment / multi-tenant billing
> plan is removed. GoEdgeInfer is now a free MIT project targeting
> schema-adaptive structured/tool calling for tiny edge models
> (≤1 GB RSS default: Qwen3.5-0.8B, SmolLM2-135M; compact 2 GB tier:
> LFM3-1.7B). See `plan.md` and `docs/roadmap.md`.

## Current focus

1. **Schema adaptation** (`internal/schema`): compile MCP/OpenAI tool and JSON
   schemas into compact small-model-friendly forms (short names, trimmed
   descriptions, required/type/enum summaries) with reverse mapping and JSON
   Schema validation.
2. **Tool-call parsing + validation** (`internal/schema`): tolerant parsing of
   `TOOL_CALL {json}`, `<tool_call>` tags, fenced/bare JSON; strict validation
   of arguments against the original schema; no-call restraint testing.
3. **Edge eval harness** (`cmd/schemaeval`): JSONL benchmark against local
   `llama-server` with raw/native-adapted/adapted/constrained/repair modes,
   per-case pass/fail, parse/validation errors, p95 latency, server RSS sampling
   (`--server-pid`), and JSON output.
4. **Model-aware gateway proxy** (`cmd/edgegateway`, `internal/gateway`):
   OpenAI-compatible `/v1/chat/completions` (+ `/v1/models` passthrough) in
   front of llama-server; auto
   selects native tools for Qwen/LFM3/Gemma/Granite and constrained JSON for
   SmolLM/other non-native models; validates tool calls and retries once with
   repair feedback; supports SSE streaming (live no-tools passthrough and
   buffered validated tool-mode chunks). Optional allowlisted server-side tool loop
   (`--execute-tools --builtin-tools echo,get_time --max-tool-rounds 3`) with
   explicit handler registration; unregistered tools are never executed and
   are returned to the client as validated tool calls. Large catalogs can be
   filtered with `--max-tools N` (lexical tool retrieval; 104-tool smoke 5/5
   at top-8). Optional `--verify-grounding` checks that final answers contain
   salient facts from executed tool results (numbers, short values, acronyms),
   runs bounded corrective turns naming missing facts, and fails closed with
   422 if still ungrounded; handlers can declare explicit required facts via
   `GroundedResult` for field-level policy. Supports SSE streaming: live passthrough when no
   tools are sent, and validated/buffered OpenAI `chat.completion.chunk` SSE
   for tool-mode responses. Enforces OpenAI `tool_choice` (`auto`, `required`,
   `none`, named function) with repair across all strategies. OpenAI Python
   SDK smoke validated models list, tool call, and streaming. Stateless MCP
   JSON-RPC endpoint (`POST /mcp`; initialize/ping/tools/list/tools/call) over
   registered tools with schema validation and approval protection.

22-case eval results (2 CPU threads, Qwen3.5-0.8B Q4_K_M / SmolLM2-135M,
thermal guard 78 °C, peak 73 °C):

| Model | Mode | Pass | p95 |
|---|---|---:|---:|
| Qwen3.5-0.8B | raw native tools | **21/22** | 2.67 s |
| Qwen3.5-0.8B | native-repair | 21/22 | 2.83 s |
| Qwen3.5-0.8B | native-adapted tools | 20/22 | 3.93 s |
| Qwen3.5-0.8B | adapted text prompt | 14/22 | 1.77 s |
| Qwen3.5-0.8B | constrained JSON (`response_format`) | 13/22 | 6.12 s |
| SmolLM2-135M | constrained JSON | 6/22 | 0.55 s |
| SmolLM2-135M | adapted text prompt | 4/22 | 1.64 s |

Key finding: Qwen3.5-0.8B's **native tool API is strong** (21/22); forcing a
text `TOOL_CALL` protocol or JSON answer/tool union hurts it. LFM3-1.7B native
tools scored **22/22** (p95 6.4 s, ~1.97 GiB RSS); large 25-tool catalog Qwen
raw 5/5 (adapted text 3/5, constrained 2/5). SmolLM2-135M can emit constrained
JSON fast (p95 0.55 s) but is too weak for general tool calling (6/22). So the
gateway is **model-aware** — preserve native tool calling where available, use
constrained JSON only for non-native models, and apply schema adaptation
selectively.

Expanded 50-case eval (adds nested objects/arrays, enums, precision, multi-tool
restraint, and extraction cases): Qwen3.5-0.8B raw native **47/50 (94.0%)**,
p95 3.12 s, RSS peak 1.20 GiB, peak 69 °C; all 3 misses were no-tool-call
restraint/inference cases. On the same 50 cases, LFM3-1.7B raw native scored
**50/50 (100%)** (p95 9.09 s, RSS peak 1.98 GiB, 73 °C) and SmolLM2-135M
constrained JSON scored **12/50 (24%)** (p95 1.33 s, RSS peak 570 MiB, 58 °C).
The 104-tool catalog run through `edgegateway --max-tools 8` scored **5/5**
(p95 2.64 s, RSS peak 1.12 GiB, 68 °C).

Multi-turn tool-result follow-up eval (5 cases): Qwen3.5-0.8B native **4/5**;
the miss ignored a tool-provided "60 second TTL" fact and answered from general
knowledge — hence the gateway's `DirectResponse` verbatim value-copy option,
approval-required policy, and opt-in `--verify-grounding` (`docs/gateway.md`).
In a real Qwen smoke, a weather answer was verified (`18`/`cloudy`), while the
docs fact-drop case failed closed with 422 after a correction pass listing
`60, LRU, TTL`. The check is heuristic (token presence, not semantic
entailment); see `plan.md` Phase 1.

## Footprint-first model targets

| Tier | Model | Footprint | Notes |
|---|---|---|---|
| **Ultra-light (~1.1–1.2 GB RSS observed)** | **Qwen3.5-0.8B** Q4_K_M | ~508 MiB weights; ~0.96→1.13 GiB RSS at ctx 1K/cache0; ~0.97→1.18 GiB at ctx 2–4K | Apache-2.0; multimodal/OCR; native tool template; native tools 21/22 on our 22-case eval |
| **Ultra-light** | **SmolLM2-135M** Q8/int8 | ~135–145 MiB weights; ~0.53 GiB llama-server RSS | Apache-2.0; very fast CPU; no native tools; constrained JSON emits valid JSON but only 6/22 general tool accuracy — draft/router/classifier/constrained-tiny-output only |
| **Compact (~2 GB RSS)** | **LFM3-1.7B** Q4_K_M | ~1.1 GB weights; ~1.97 GiB llama-server RSS at ctx 2048 | Native XML tools 22/22 on our eval (p95 6.4 s/2 threads); LFM Open License v1.0 ($10M revenue threshold) |
| Experimental | Ternary-Bonsai-2-2B/4B | low-bit Qwen3.5 quants | Apache-2.0; test after baseline |

Older ONNX/TFLite small-model serving code and the HTTP/gRPC API remain in
the tree (see `docs/API.md`, `docs/architecture.md`) and will be simplified
around the schema/tool layer. GGUF/llama.cpp is used as a **sidecar**, not
rebuilt.

## Quickstart

```bash
# schema package + eval harness + gateway tests (stdlib only)
go test ./internal/schema ./internal/gateway ./cmd/schemaeval ./cmd/edgegateway

# run the schema eval against a local llama-server (example: Qwen3.5-0.8B)
llama-server -m models/Qwen3.5-0.8B-Q4_K_M.gguf --port 8080 -c 2048 -t 2 -ngl 0 --reasoning off
go run ./cmd/schemaeval --server http://127.0.0.1:8080 --mode raw
go run ./cmd/schemaeval --server http://127.0.0.1:8080 --mode native-adapted
go run ./cmd/schemaeval --server http://127.0.0.1:8080 --mode adapted
go run ./cmd/schemaeval --server http://127.0.0.1:8080 --mode constrained
```

Modes: `raw`, `native-repair`, `native-adapted`, `native-adapted-repair`,
`adapted`, `constrained`, `repair`, `constrained-repair`. The harness reads
`scripts/schema_eval_cases.jsonl` (50 cases) by default and supports
`--json-out`, `--limit`, `--max-tokens`, `--repair-attempts`, `--server-pid`,
and `--timeout`. A 25-tool catalog set is generated by
`scripts/gen_catalog_eval.py` into `scripts/schema_eval_cases_catalog.jsonl`;
`--extra-tools N` generates larger catalogs (105 tools with `--extra-tools 80`,
run through the gateway with `--max-tools 8`).

```bash
# model-aware edge gateway in front of llama-server
go run ./cmd/edgegateway --listen :8090 --upstream http://127.0.0.1:8080 --model qwen3.5-0.8b

# optional allowlisted server-side tool loop (built-ins echo, get_time)
go run ./cmd/edgegateway --listen :8090 --upstream http://127.0.0.1:8080 \
  --model qwen3.5-0.8b --execute-tools --builtin-tools echo,get_time --max-tool-rounds 3 \
  --approval-tools send_email
```

Custom tool handlers can be embedded via `gateway.RegisterTool` and return
`gateway.DirectResponse` for verbatim value-copy; see `docs/gateway.md`.

## What works today

- **Structured tool layer (new):** schema parsing/adaptation, prompt renderer,
  tolerant parser, JSON Schema-subset validation, argument-name restore,
  `schemaeval` CLI and sample/catalog cases.
- **Model-aware gateway (new):** `cmd/edgegateway` / `internal/gateway` OpenAI
  compatible proxy (SSE streaming + non-stream) in front of llama-server; auto-selects native
  tools for native models, constrained JSON for non-native models, validates
  tool calls, retries with repair feedback, and supports an opt-in allowlisted
  tool loop, deterministic `DirectResponse` value-copy, approval-required
  escalation, opt-in grounding verification with fail-closed 422, SSE
  streaming, and `tool_choice` enforcement (`docs/gateway.md`).
- **Existing core (pre-pivot, still present):** ONNX Runtime engine with
  session pool/quantized dtypes/multi-input, plus opt-in subprocess-isolated
  model worker (`execution_provider.isolation: subprocess`); TFLite cgo/mock
  engines; HTTP `/api/v1` + gRPC; API-key/JWT/RBAC middleware; Prometheus
  metrics; `goedgeinferctl`. Some pre-pivot code has known gaps documented in
  `docs/API.md` and `plan.md`.

## Explicit non-goals

Billing, payments, metering, quotas-as-billing, signed usage receipts,
verifiable-agent platform/attestation, P2P/consumer desktop, model kernels or
llama.cpp bindings, proof/replay systems, GPU cluster orchestration.

## Repository layout

```
cmd/schemaeval/       structured/tool-call eval harness (new pivot)
cmd/edgegateway/      model-aware OpenAI-compatible edge proxy
internal/schema/      schema adaptation, tool-call parser, JSON Schema validation
internal/gateway/     model-aware proxy + validation/repair
internal/             existing inference/API/worker/model/middleware packages
pkg/logging pkg/metrics
proto/infer.proto
configs/              config.yaml (placeholders only — see SECURITY.md)
docs/                 current API/architecture notes + pivot design
scripts/              eval cases and test helpers
SECURITY.md           security policy (no secrets; report privately)
GOVERNANCE.md         scope, maintainership, contribution/release policies
LICENSE               MIT
```

## Development

```bash
gofmt -l .
go vet ./...
go test -race ./...
```

CI runs protobuf generation, ONNX test-model creation, `gofmt`, `go vet`,
`go test -race`, golangci-lint, no-private-key checks, gitleaks, and CodeQL.
Branch protection on `master` requires `checks`, `secret-scan`, and
`Analyze Go`. Local ops/internal planning notes live in gitignored
`internal-docs/`.

## Docs

- `plan.md` — FOSS pivot plan, experiments, and kill criteria
- `docs/roadmap.md` — done / now / next
- `docs/gateway.md` — edge gateway API, strategies, allowlisted tool loop,
  DirectResponse, approval escalation, grounding verification, custom handler
  embedding
- `GoEdgeInfer.md` — architecture and design notes
- `GOVERNANCE.md` — scope, maintainership, contribution, security/release policy
- `docs/API.md` — existing HTTP API reference + known gaps
- `docs/architecture.md` — current component map
- `docs/benchmarks.md` — reproducible eval data, footprint/thermal conditions,
  model hashes/license notes, and limitations
- `SECURITY.md` — vulnerability reporting and secret policy

## License

MIT. See `LICENSE`.
