# GoEdgeInfer — FOSS Edge Schema/Tool Gateway Plan

Status: 2026-12-31 pivot. Billing, payments, metering, signed receipts, and the
verifiable-agent platform/ecosystem plan are **removed**. GoEdgeInfer is now a
free MIT project focused on one thing: making tiny edge models usable for
structured output and tool calling on cheap CPUs.

## North star

A small, footprint-first Go gateway that takes MCP/OpenAI/JSON-Schema tool
definitions and makes sub-2B models on cheap edge CPUs return valid,
trustworthy tool calls — offline, CPU-native, no billing, no cloud dependency.

Footprint envelope:

- **Default ultra-light (~0.5–1.2 GiB RSS measured):** Qwen3.5-0.8B Q4_K_M
  (~508 MiB weights, ~1.0–1.2 GiB llama-server RSS), SmolLM2-135M (~135–145
  MiB weights, ~0.5 GiB RSS).
- **Compact (~2 GB RSS):** LFM3-1.7B Q4_K_M (~1.0 GB weights; LFM license
  $10M-revenue threshold).
- **Experimental:** Ternary-Bonsai-2 low-bit Qwen3.5 quants.
- Gemma 4 E2B / Granite 4.2 3B / SmolLM3 3B are **not** default edge targets
  (~3–4 GB RAM); optional presets only.

Non-goals: billing/payments/metering/quotas-as-billing, signed usage receipts,
verifiable-agent platform/attestation/ecosystem, P2P/consumer desktop, model
kernels/llama.cpp bindings/ternary engine, proof/replay systems, GPU cluster
orchestration, training foundation models.

## Why this wedge

- Generic CPU LLM servers already exist (Ollama, llama.cpp, LocalAI, Reame,
  Skippy/QuiltMesh); generic auth/quota gateways are crowded.
- Sub-2B CPU tool calling is still unreliable raw: published CPU benchmark
  showed only 5/1000 raw responses directly parseable as JSON and low tool
  success for small models; schema adaptation (PA-Tool style) gave +17% tool
  accuracy / 80% fewer schema errors without retraining.
- Local cross-project evidence: Qwen3.5-0.8B Q4_K_M = 532 MB, tested in Skippy
  (nightly AgentX, native tool template); QuiltMesh/llama.cpp Qwen3-0.6B
  ~28 tok/s CPU; DotProof SmolLM2-135M int8 96.7% top-token agreement with
  float and ~50–140 tok/s CPU.
- Skippy already implements generic tool-call emulation (SmolLM2-135M) and
  serving/caching; do not duplicate that. Differentiate on **schema adaptation
  + constrained decoding + validation/repair + edge footprint**.

## Current implementation (started)

- `internal/schema`:
  - parse OpenAI `function` and MCP `inputSchema` tool arrays
  - adapt tool names/top-level arg names (camelCase -> snake_case, collision
    handling), compact descriptions, required/type/enum prompt rendering
  - tolerant tool-call parser (`TOOL_CALL {json}`, `<tool_call>` tags, fenced
    or bare JSON, JSON-string arguments)
  - JSON Schema-subset validator (object properties, required, additional
    properties, enum, arrays/items, numbers/integers, anyOf/oneOf)
  - restore adapted calls to original names and validate against original
    schemas
- `cmd/schemaeval`: JSONL eval CLI against local llama-server with
  raw/native-adapted/native-repair/adapted/constrained/repair modes, p95
  latency, server RSS sampling, JSON output
- `cmd/edgegateway` + `internal/gateway`: model-aware OpenAI-compatible
  proxy with SSE streaming; native tools for native models, constrained JSON
  for non-native; validation + repair; optional allowlisted server-side tool loop
  (`ExecuteTools`, `RegisterTool`, built-ins `echo`/`get_time`,
  `MaxToolRounds`); unregistered calls returned to client; `DirectResponse`
  verbatim value-copy; `RequireApproval` escalation header; docs in
  `docs/gateway.md`; no arbitrary shell. Real smoke with Qwen3.5-0.8B:
  echo/get_time loops completed in 1 round. Opt-in `VerifyGrounding` /
  `--verify-grounding` extracts salient tool-result facts (numbers/short
  strings/acronyms/identifiers, numeric equivalence, excludes facts already in
  the user message), performs bounded corrective turns (`GroundingRetries`),
  returns 422 if still ungrounded, and reports
  `X-GoEdgeInfer-Grounding: verified|repaired`. Real Qwen smoke: weather answer
  verified (`18`/`cloudy`); docs fact-drop returned 422 listing `60, LRU, TTL`
  after one correction pass (peak 65 °C). SSE streaming: no-tools requests are
  live-proxied when upstream returns `text/event-stream`; tool requests with
  `stream:true` get validated/buffered OpenAI `chat.completion.chunk` SSE ending
  in `[DONE]` (not token-incremental); tests cover live passthrough, content and
  tool-call chunks, and JSON errors before streaming. `tool_choice`
  enforcement: `auto`, `required`, `none`, and named function validated across
  native/constrained/adapted strategies with tool-choice-aware repair and 422
  fail-closed; unknown function rejected 400; named tool preserved under
  `--max-tools`; cleared after server-side tool execution. Real Qwen smoke:
  previously missed `update_order_items` returned valid `updateOrder` call
  with `tool_choice:"required"`. Tool retrieval hardening: camelCase-aware
  tokenization (plus acronym/snake separation), enum tokenization for
  `[]string`, and word-boundary full-name matching (prevents short tool names
  like `ls` matching inside "tools"); adversarial unit tests added; 104-tool
  catalog gateway smoke re-run 5/5 (p95 2731ms, RSS peak 1124 MiB, 61 °C);
  304-tool catalog (`--extra-tools 280`) via gateway `--max-tools 8`: 5/5
  (p95 2631ms, RSS peak 1124.7 MiB, 64 °C). Near-name adversarial selection:
  penalize unmatched name tokens so lookup_invoice outranks
  lookup_invoice_archive/draft/etc; unit test with 8 distractors ahead of
  target asserts target ranks first.
  OpenAI SDK compatibility: `GET /v1/models` passthrough to upstream; real
  OpenAI Python SDK smoke validated models.list, tool-required call, and
  both live no-tools and buffered tool-mode SSE streaming (peak 62 °C).
  Worker pool now fails closed (logs + returns error via errCh) when the
  persistent queue enqueue fails instead of silently ignoring it; pending task
  lifecycle fixed (`EnqueueTask`/`ListTasks`/`DeleteTask`, ack on completion,
  recovery preserves model version without re-enqueue drain loop); tests added.
  BatchPredict now submits raw per-item inputs to the worker pool instead of
  wrapping them in an unused `*worker.Task`; regression test asserts engine
  receives raw arrays. `metrics.RegisterSysMetrics()` now called from
  `NewServerWithConfig`, exposing CPU/memory/disk gauges (tested). CLI
  `--token` / `GOEDGEINFER_TOKEN` sends `Authorization: Bearer` for management
  endpoints when JWT is enabled (tested). Cleanup: removed stale
  `.github/chatmodes` files; default `configs/config.yaml` ships empty pipeline
  (shared pre/post list previously errored on ordinary models). JWT RS256/JWKS
  wired: `jwt.public_key_pem` (inline PEM or file, RSA ≥2048) and
  `jwt.jwks_url` (5m cache, kid lookup, 10s min refresh, ≥2048 RSA);
  `jwt.WithValidMethods` pins algorithm; audience string/array, exact
  role/scope claim parsing fixed; tests for static/JWKS/rotation/weak keys/
  scope leak. Queue B5 implemented: `queue.mode` `realtime` default (no
  BadgerDB/disk hot path) vs `durable` opt-in (pending task persistence/ack/
  version-preserving recovery); invalid mode fails startup; tests + docs
  aligned. MCP endpoint: `POST /mcp` stateless legacy Streamable-HTTP
  JSON-RPC (`initialize` 2024-11-05..2025-11-25, `ping`, notifications,
  `tools/list`, `tools/call`) with `RegisterToolSpec` schemas, built-in specs,
  argument validation, `DirectResponse`/error results, approval refusal,
  JSON/batch/notification transport handling; modern 2026-07-28
  `server/discover`/`_meta` era and SSE responses remain future. Reload/audit:
  `/api/v1/mgmt/system/reload` signals reload channel (200/429/503), legacy
  `/reload` shares channel; both audited; model load/unload/error audited.
  Router-backed CLI contract test covers all commands against real API router.
  Benchmarks report: `docs/benchmarks.md` consolidates 22/30/50-case results,
  catalog retrieval, RSS/thermal conditions, model hashes/licenses,
  reproduction commands, and limitations.
  Grounding
  field-level policy: `GroundedResult{Value, RequiredFacts}` lets handlers
  specify exact facts (numeric/token/phrase) replacing heuristic extraction;
  explicit facts enforced even if in user prompt; empty list disables
  requirements; DirectResponse still bypasses. Tests + docs updated. Model worker
  isolation: opt-in `execution_provider.isolation: subprocess` runs ONNX work
  in a separate `--model-worker` process over private pipe fds 3/4 (multiplexed
  gob, concurrent Predict, context cancel), child sets Linux no_new_privs,
  parent uses Pdeathsig + process-group kill, failures contained with respawn;
  unit tests cover roundtrip/errors/concurrency/crash/respawn/close and real
  ONNX subprocess smoke passed. Process isolation only (same OS user/filesystem;
  namespaces/seccomp/Landlock future).
- `scripts/schema_eval_cases.jsonl` (50 cases: 30 base + 20 harder nested
  objects/arrays, enums, precision, multi-tool restraint, extraction),
  `scripts/gen_catalog_eval.py` + `scripts/schema_eval_cases_catalog.jsonl`
  (25-tool catalog; `--extra-tools N` for 100+),
  `scripts/schema_eval_cases_followup.jsonl` (5 multi-turn tool-result cases)
- 50-case eval raw native Qwen3.5-0.8B: 47/50 (94.0%), p95 3.12s, RSS peak
  1204 MiB, peak Tctl 69 °C; failures were 3 no-tool-call cases
  (`required_arg_inference`, `bool_and_int_inventory`, `update_order_items`).
  104-tool catalog through `edgegateway --max-tools 8` (Qwen native): 5/5,
  p95 2.64s, RSS peak 1124 MiB, 68 °C. Same 50 cases: LFM3-1.7B raw native
  50/50 (100%, p95 9089ms, RSS peak 1975.8 MiB, 73 °C); SmolLM2-135M
  constrained JSON 12/50 (24.0%, p95 1327ms, RSS peak 570.4 MiB, 58 °C). Test
  enforces 50 unique cases parse.
- Gateway policy: `DirectResponse` verbatim value-copy, `RequireApproval` /
  `--approval-tools` escalation header, `MaxTools`/`--max-tools` lexical tool
  retrieval for large catalogs (104-tool Qwen smoke 5/5 at top-8), custom
  handler docs in `docs/gateway.md`
- Follow-up eval raw native Qwen3.5-0.8B: 4/5; docs fact "60 second TTL" was
  dropped in favor of generic knowledge -> motivated `DirectResponse`
  value-copy and opt-in grounding verification (heuristic token check; not
  semantic entailment).
- 30-case eval raw native Qwen3.5-0.8B: 28/30 (p95 2.74s, RSS ~1.18 GiB);
  native-repair with tool hints: 28/30 (p95 4.44s) — repair hints did not help
  the two no-call misses. Peak Tctl 72 °C.
- Hygiene fixed 2026-12-31: Dockerfile installs pinned protoc plugins + runs
  `go generate ./proto/` + builds edgegateway/expands ports (not image-tested:
  no local Docker daemon); RSA-PSS model signature verification wired before
  registration (dead ECDSA removed, RSA key floor 3072 bits) with tests;
  Go bumped 1.27.5 with X25519MLKEM768 handshake test; ONNX Runtime bumped to
  1.32.0 (≥1.27 floor) in CI/scripts/Dockerfile; vulnerable deps upgraded
  (grpc 1.86.0, x/crypto 0.62.0, x/net 0.65.0, x/text 0.45.0, otel 1.48.0,
  mapstructure 2.6.0, compress 1.21.0). Full `go test -race ./...` passes on
  Go 1.27.5 + ORT 1.32.0 locally (peak 66 °C).
- Tests pass for `internal/schema`, `internal/gateway`, `internal/model`,
  `internal/security`, `cmd/schemaeval`, `cmd/edgegateway`.

### 22-case eval results (2026-12-31; 2 CPU threads, ctx 2048, reasoning off)

Harder set now covers multi-tool selection, nested objects/arrays, optional
args, enums, booleans/integers, long tool names, no-call restraint, required
argument inference, and invoice extraction. All local runs under 78 °C thermal
guard (peak Tctl 73 °C).

| Model | Mode | Pass | Parse err | Validation err | p95 |
|---|---|---:|---:|---:|---:|
| Qwen3.5-0.8B | raw native tools | **21/22** | 0 | 1 | 2670 ms |
| Qwen3.5-0.8B | native-repair | 21/22 | 0 | 1 | 2828 ms |
| Qwen3.5-0.8B | native-adapted tools | 20/22 | 0 | 2 | 3925 ms |
| Qwen3.5-0.8B | adapted text prompt | 14/22 | 3 | 5 | 1773 ms |
| Qwen3.5-0.8B | constrained JSON | 13/22 | 0 | 9 | 6123 ms |
| Qwen3.5-0.8B | constrained-repair | 14/22 | 0 | 8 | 6207 ms |
| SmolLM2-135M | raw native | 4/22 | 0 | 18 | 1515 ms |
| SmolLM2-135M | adapted prompt | 4/22 | 1 | 17 | 1642 ms |
| SmolLM2-135M | constrained JSON | **6/22** | 0 | 16 | 547 ms |
| SmolLM2-135M | constrained-repair | 5/22 | 0 | 17 | 1542 ms |
| LFM3-1.7B | raw native tools | **22/22** | 0 | 0 | 6401 ms |
| LFM3-1.7B | adapted text prompt | 9/22 | 13 | 0 | 5578 ms |

Large 25-tool catalog (Qwen3.5-0.8B, ctx 4096): raw native 5/5, native-adapted
5/5, adapted text 3/5, constrained JSON 2/5 — compaction not yet shown to help.
Server RSS (ctx 2048, cache-ram 64MiB): Qwen 0.8B ~1.0→1.18 GiB; Smol 135M
~0.46→0.53 GiB; LFM3 1.7B ~1.86→1.97 GiB. Lower-RSS attempt Qwen ctx1024 +
cache0 still 0.96→1.13 GiB peak (21/22, p95 2761ms) — ~1.1–1.2 GiB is the
honest llama-server footprint for Qwen 0.8B. Peak Tctl across all runs 74 °C.

**Interpretation (important):**
- Qwen3.5-0.8B's native tool API is strong (21/22). Forcing the text
  `TOOL_CALL` protocol hurts (14/22); constrained JSON answer/tool union also
  underperforms (13/22) because Qwen too often picks the answer branch and
  hallucinates. Native-adapted compaction slightly hurt (20/22) and repair did
  not improve the single miss; blind renaming is not harmless.
- SmolLM2-135M constrained JSON emits valid JSON reliably/fast (p95 0.55s) but
  still only 6/22; too weak for general tool calling. Keep as draft/router/
  classifier/constrained-tiny-output.
- Product must be **model-aware**: preserve native tool calling for native
  models; use constrained JSON for non-native models; apply schema compaction
  only when measured helpful (large catalogs/non-native); validate + repair
  only when it improves results. Next: RSS measurement, LFM3-1.7B compact tier,
  tool-catalog scale/retrieval, multi-turn tool-result follow-up, constrained
  repair with stronger feedback.

## Phase 1 — prove the schema/constraint layer

1. **Harder eval set** (30–100 cases): multi-tool selection, nested objects,
   arrays, required/optional mix, enums, no-call/restraint, validation traps,
   multi-turn tool result follow-up, JSON extraction; deterministic scoring.
2. **Constrained decoding**:
   - llama-server grammar/JSON-schema (`response_format` / GBNF) mode in eval
     harness; compare raw native, adapted prompt, grammar-constrained,
     adapted+constrained, validation+repair.
   - For ONNX/TFLite small models later: output-label/trie/schema masking where
     feasible; otherwise validate + bounded retry.
3. **Schema adaptation v2**:
   - do not blindly rename when model already knows names; measure per-model
     effect; keep mapping reversible.
   - tool retrieval/splitting for large tool sets; compact schema prompt;
     enum/argument hints; one-shot examples only when they help.
   - deterministic repair loop with bounded retries and no-call restraint.
4. **Footprint/latency measurements**: peak RSS (include llama-server prompt
   cache; cap context 2–4K), p50/p95, tokens/s on Qwen3.5-0.8B and SmolLM2-135M,
   then LFM3-1.7B if 2 GB envelope allowed. Test max 2–4 threads; keep CPU
   under 80 °C in local experiments.

## Phase 2 — usable FOSS edge tool gateway

- OpenAI-compatible + MCP-friendly endpoint for schema-constrained tool calls
  and structured JSON; single binary/Go CLI; llama-server sidecar adapter.
- Safe tool runtime helpers: allowlist, no arbitrary execution, deterministic
  data copy/concierge fallback, human escalation for consequential actions,
  validation errors returned cleanly.
- Keep existing ONNX/TFLite small-model server for non-LLM edge tasks
  (classifiers/OCR/embeddings) where relevant; simplify pre-pivot SaaS/multi-
  tenant/billing code paths and docs as touched.
- Publish reproducible benchmark results and model/license notes.

## Phase 3 — only if Phase 1 shows remaining gap

- Schema-native tiny model / LoRA/grammar-aware fine-tune on one narrow schema
  family (0.3–1.2B or tiny encoder), open weights; only after adapter/
  constrained decoding proves insufficient.
- LFM3-1.7B compact preset; Ternary-Bonsai-2 experimental preset.
- Per-device/site config helpers if useful; no billing/metering.

## Kill criteria (honest)

- If Qwen3.5-0.8B native tool calling already clears the target workload and
  our adapter/constraints add no meaningful correctness/latency/RSS gain, ship
  the eval harness + schema library as a small useful tool, not a big product.
- If >1 GB RSS cannot meet correctness even with constrained decoding/repair,
  test LFM3-1.7B at ~2 GB; do not silently raise footprint to 4 GB.
- If SmolLM2-135M cannot do more than no-call/routing under constraints, keep
  it explicitly as draft/router/classifier only.

## Existing pre-pivot hygiene items (keep/retire pragmatically)

Keep CI green and security honest: Dockerfile proto codegen/plugins fixed
(2026-12-31; image not built locally — no Docker daemon), RSA-PSS signature
verify-before-register wired with 3072-bit floor and dead ECDSA removed
(2026-12-31); Go 1.27.5 + PQ TLS test, ORT 1.32.0 floor, dependency upgrades
done 2026-12-31; gRPC API-key metadata auth (unary/stream interceptors) with
bufconn tests, reflection explicitly not registered (tested); pinned
`govulncheck v1.11.0` in CI (locally: no vulnerabilities); `/api/v1/models`
delegates to engine, versioned unload honors `:version`, CLI `reload` hits
`/reload`, docs synced; signed model-directory manifests (`manifest.json` +
`.sig`, traversal/duplicate/unknown-field rejection, `require_manifest`
option, legacy `.sig` fallback) verified before registration with tests;
`GOVERNANCE.md` documents scope, maintainership, contribution/security/release
and model-license policies; opt-in process-isolated model worker
(`execution_provider.isolation: subprocess`) implemented with child hardening
and crash containment. Still open from A5.6: Docker image build verification on
a Docker host and stronger kernel-level sandboxing beyond process isolation;
docs must match code.
