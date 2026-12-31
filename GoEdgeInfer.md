# GoEdgeInfer — Architecture & Design Notes (FOSS pivot, 2026-12-31)

GoEdgeInfer is a free MIT, footprint-first gateway for reliable structured
output and tool calling with small quantized models on edge CPUs. The old
metered SaaS / billing / multi-tenant / signed-receipts / platform-ecosystem
direction is removed. See `README.md` and `plan.md`.

## Product thesis

Tiny models (≤1–2B, ≤1–2 GB RSS) on cheap CPUs are good enough for narrow
repetitive work, but raw tool calling/JSON reliability is weak. GoEdgeInfer
adapts schemas to the model, constrains/validates/repairs output, and exposes
a clean MCP/OpenAI-friendly edge interface — offline, no billing, no cloud.

Non-goals: payments/metering/billing, signed usage receipts/verifiable-agent
platform/attestation, P2P/consumer desktop, model kernels/llama.cpp bindings,
proof/replay systems, GPU clusters.

## Footprint targets

| Tier | Model | Why |
|---|---|---|
| Default ≤1 GB RSS | Qwen3.5-0.8B Q4_K_M (~508 MiB weights) | Apache-2.0, native tool template, multimodal/OCR, strongest ultra-light general model in tests |
| Ultra-light | SmolLM2-135M (~135–145 MiB weights) | Apache-2.0, very fast CPU; no native tools; router/draft/classifier/constrained tiny output |
| Compact ~2 GB | LFM3-1.7B Q4_K_M (~1.0 GB weights) | best 1–2B tool-call claims; LFM license $10M revenue threshold |
| Experimental | Ternary-Bonsai-2-2B/4B | low-bit Qwen3.5; test later |

Gemma 4 E2B (~3.2–3.9 GB RAM), Granite 4.2 3B (~3 GB), SmolLM3 3B (~2.3 GB)
are optional ≥4 GB presets, not default edge targets.

## Pivot architecture

```
client / MCP / OpenAI-compatible request
        │  tools / JSON schema + prompt
        ▼
internal/schema
  ParseTools (OpenAI function / MCP inputSchema)
        │
        ▼
  AdaptTools (compact names/descriptions, reversible arg map)
  SystemPrompt (compact tool protocol + TOOL_CALL convention)
        │
        ▼
edge runtime adapter
  ├── llama-server sidecar (GGUF, CPU threads, context cap, grammar/JSON schema)
  ├── future ONNX/TFLite mask/validate path for small task models
        ▼
schema.ParseToolCalls + Restore + ValidateArguments
        │
        ├── valid call → safe tool dispatch / deterministic data copy
        └── invalid/no-call → bounded repair/retry or normal answer
```

Current code:
- `internal/schema/toolschema.go` — tool parsing, adaptation, prompt render,
  restore, constrained response_format schema, JSON answer parser.
- `internal/schema/parser.go` — tolerant `TOOL_CALL` / `<tool_call>` / fenced
  JSON parser.
- `internal/schema/validator.go` — JSON Schema-subset validation.
- `internal/gateway` + `cmd/edgegateway` — model-aware OpenAI-compatible
  proxy with SSE streaming: native tools for native models (Qwen/LFM3/Gemma/
  Granite), constrained JSON for non-native (SmolLM), validation + repair,
  optional allowlisted tool loop (RegisterTool/builtins echo/get_time;
  unregistered calls returned to client, no arbitrary execution),
  `DirectResponse` verbatim value-copy, `RequireApproval` escalation,
  `MaxTools` lexical tool retrieval for large catalogs, `tool_choice`
  enforcement (`required`/`none`/named function), and opt-in `VerifyGrounding`
  fact verification with bounded correction and fail-closed 422 (heuristic
  extraction or explicit handler `GroundedResult.RequiredFacts`), plus SSE
  streaming (live no-tools passthrough, buffered validated tool-mode chunks);
  stateless MCP Streamable-HTTP legacy endpoint (`POST /mcp`: initialize,
  ping, tools/list, tools/call) exposing registered tools with schema
  validation and approval protection; see `docs/gateway.md`.
- `cmd/schemaeval` — 50-case + catalog eval harness (25-tool default, 100+
  tool via `--extra-tools`) with raw/native-adapted/adapted/constrained/repair
  modes and RSS sampling.
- `scripts/schema_eval_cases.jsonl`, `scripts/gen_catalog_eval.py`,
  `scripts/schema_eval_cases_catalog.jsonl`.

Measured footprint: Qwen3.5-0.8B ~1.0→1.2 GiB llama-server RSS (ctx 2–4K);
SmolLM2-135M ~0.46→0.57 GiB; LFM3-1.7B ~1.86→1.98 GiB. Native tools:
Qwen 22-case 21/22 and 50-case 47/50; LFM3 22-case 22/22 and 50-case 50/50.
Smol constrained 22-case 6/22 and 50-case 12/50. 104-tool catalog through
gateway `--max-tools 8`: 5/5.

## Existing pre-pivot core (still in tree, to simplify around pivot)

- `internal/inference`: ONNX Runtime (session pool, dtypes, multi-input),
  opt-in subprocess-isolated model worker (`execution_provider.isolation:
  subprocess`; gob RPC over private pipes, no_new_privs/Pdeathsig/process-group
  kill, crash containment/respawn), TFLite cgo/mock.
- `internal/model`: version registry/SHA256/S3 download; RSA-PSS SHA-256 model
  signature verification wired before registration when enabled (public key
  ≥3072 bits; signed directory `manifest.json` + `.sig` or legacy `<path>.sig`,
  optional `require_manifest`).
- `internal/api`, `internal/grpcapi`, `internal/worker`:
  HTTP `/api/v1` + gRPC server, worker pool, configurable queue mode
  (`realtime` default in-memory; opt-in `durable` BadgerDB persistence).
- `internal/middleware`: API key, optional JWT/role checks, process-wide rate
  limit, request ID.
- `pkg/metrics`, `pkg/logging`, `proto/infer.proto`, `cmd/goedgeinferctl`.

No billing/payment/metering code was ever implemented; old billing design docs
are removed.

## Security and honesty notes

- No secrets in repo (see `SECURITY.md`); historical dummy TLS fixtures were
  synthetic placeholders, never usable.
- Model signature verification is wired (RSA-PSS ≥3072-bit key, verify before
  register, failed models not retrievable; dead ECDSA removed; signed
  model-directory manifests with traversal/duplicate rejection and optional
  `require_manifest`).
- Go bumped to 1.27.5 and ONNX Runtime to 1.32.0 (≥1.27 floor) in CI/scripts/
  Dockerfile; TLS defaults negotiate X25519MLKEM768 (tested). Dependencies
  upgraded for Dependabot advisories. Dockerfile installs pinned protoc Go
  plugins, runs `go generate ./proto/`, and builds `edgegateway`; no local
  Docker daemon was available to execute an image build.
- Tool calls must be validated before dispatch; no arbitrary shell/tool
  execution by default; consequential actions require allowlist/escalation.

## Evidence/experiments

Initial smoke (2026-12-31, 2 threads, thermal guard 78 °C, peak 67 °C):
Qwen3.5-0.8B raw native tools 8/8 (p95 3.0s), adapted 7/8 (p95 1.9s),
SmolLM2-135M adapted 2/8 (no-call only). Next: harder cases + constrained
decoding/repair; see `plan.md` Phase 1 and private eval notes.
