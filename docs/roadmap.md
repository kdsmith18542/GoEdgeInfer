# Roadmap: FOSS edge schema/tool gateway

> 2026-12-31 pivot: billing/payments/metering/signed receipts and the platform
> ecosystem plan are removed. GoEdgeInfer is a free MIT project focused on
> reliable structured output/tool calling for tiny models on edge CPUs.

## Done (pre-pivot core + pivot start)

- Existing Go server: ONNX Runtime/TFLite engines, session pool, quantized
  dtypes, multi-input, HTTP/gRPC, worker pool, API-key/JWT/RBAC middleware,
  Prometheus/OTel, CLI, CI/security/CodeQL/branch protection.
- Pivot start (2026-12-31):
  - `internal/schema`: OpenAI/MCP tool parsing, compact schema adaptation with
    reversible arg mapping, compact prompt rendering, tolerant tool-call
    parser, JSON Schema-subset validation, restore/validate.
  - `cmd/schemaeval`: raw vs adapted JSONL eval harness against llama-server.
  - `scripts/schema_eval_cases.jsonl`: 8 starter cases.
  - 22-case eval + constrained/repair modes (`raw`, `native-repair`,
    `native-adapted`, `native-adapted-repair`, `adapted`, `constrained`,
    `repair`, `constrained-repair`).
  - Results: Qwen3.5-0.8B raw native 21/22 vs adapted text 14/22 vs
    constrained JSON 13/22 vs native-adapted 20/22; LFM3-1.7B raw native
    22/22 vs adapted 9/22; SmolLM2-135M constrained JSON 6/22 (p95 547ms) vs
    adapted 4/22. 25-tool catalog Qwen raw/native-adapted 5/5, adapted 3/5,
    constrained 2/5. Peak Tctl 74 °C under 78 °C guard.
  - RSS measured: Qwen 0.8B ~1.0→1.18 GiB, Smol 135M ~0.46→0.53 GiB, LFM3
    ~1.86→1.97 GiB (llama-server, ctx 2048/4096, cache 64MiB).
  - Added `cmd/edgegateway` + `internal/gateway` model-aware proxy (native vs
    constrained JSON, schema validation, repair; SSE streaming added later)
    + allowlisted
    tool loop (built-ins echo/get_time, unregistered calls returned to client);
    real Qwen smoke completed echo/get_time loops in 1 round.
  - Added `DirectResponse` verbatim value-copy, `RequireApproval` /
    `--approval-tools` escalation, `docs/gateway.md`, and 5-case multi-turn
    follow-up eval (Qwen native 4/5; missed a tool-supplied 60s TTL fact).
  - Added `schema.SelectTools` + gateway `--max-tools` lexical retrieval;
    104-tool Qwen catalog smoke 5/5 correct at top-8 selection.
  - Low-RSS Qwen check (ctx1024/cache0): 21/22, RSS 0.96→1.13 GiB; honest
    footprint ~1.1–1.2 GiB for Qwen 0.8B, Smol ~0.5 GiB.
  - 30-case eval Qwen raw 28/30 (p95 2.74s); native-repair with tool hints
    28/30 (p95 4.44s, no gain). Dockerfile codegen/plugins fixed; RSA-PSS model
    verification wired before register (floor 3072, dead ECDSA removed).
  - Go 1.27.5 + hybrid PQ TLS handshake test; ONNX Runtime 1.32.0 in CI/
    scripts/Dockerfile; vulnerable deps upgraded; full race tests pass.
  - Footprint targets locked: Qwen3.5-0.8B + SmolLM2-135M default (≤1 GB),
    LFM3-1.7B compact (~2 GB).
  - Gateway opt-in grounding verification (`--verify-grounding`): checks
    final answers for salient tool-result facts (numbers/short strings/
    acronyms/identifiers; numeric equivalence; excludes user-supplied facts),
    bounded correction turns, 422 fail-closed, `X-GoEdgeInfer-Grounding`
    header. Unit tests + real Qwen smoke (weather verified; docs fact-drop
    failed closed 422 listing `60, LRU, TTL` after retry, peak 65 °C).
  - Gateway SSE streaming: no-tools live proxy passthrough; tool-mode validated
    OpenAI `chat.completion.chunk` SSE ending `[DONE]` (buffered, not
    token-incremental); tests for live relay, content/tool-call chunks, and
    JSON errors before streaming.
  - Eval expanded to 50 cases (20 harder nested-array/object, enum, precision,
    multi-tool restraint, extraction cases): Qwen3.5-0.8B raw native 47/50
    (94.0%, p95 3.12s, RSS peak 1.20 GiB, 69 °C); LFM3-1.7B raw native 50/50
    (100%, p95 9.09s, RSS peak 1.98 GiB, 73 °C); SmolLM2-135M constrained 12/50
    (24%, p95 1.33s, RSS peak 570 MiB, 58 °C). 104-tool catalog through
    gateway `--max-tools 8`: 5/5 (p95 2.64s, RSS peak 1.12 GiB, 68 °C).
  - Docs/API accuracy: `/api/v1/models` now engine-backed (no placeholder
    list); versioned model unload honors `:version`; CLI `reload` targets the
    wired `POST /reload`; API/management/security/architecture/CLI docs synced
    with role checks, cache-dir rules, and audit coverage.
  - Signed model-directory manifests: `manifest.json` (version 1, relative
    paths + SHA-256) + `manifest.json.sig` (RSA-PSS SHA-256) verified before
    registration; rejects tampering/unlisted files/traversal/duplicates/
    unknown fields; `require_manifest` option disables legacy `<path>.sig`
    fallback.
  - `GOVERNANCE.md`: scope/non-goals, solo maintainer + PR/branch-protection
    decisions, contribution rules, release/versioning, security/dependency
    policy (govulncheck/CodeQL/gitleaks/Dependabot), model-license policy.
  - Gateway `tool_choice` enforcement: `auto`/`required`/`none`/named function
    validated across native, constrained, adapted strategies with repair,
    422 fail-closed, named tool preserved under `--max-tools`, cleared after
    server-side tool execution; real Qwen smoke fixed the previously missed
    `update_order_items` call with `tool_choice: "required"`.
  - Tool retrieval hardening: camelCase-aware tokens, `[]string` enum tokens,
    word-boundary full-name matching (short names no longer match substrings);
    adversarial unit tests; 104-tool catalog smoke re-run 5/5 (61 °C).
  - Broader catalog evidence: 304-tool catalog through gateway
    `--max-tools 8` passed 5/5 (p95 2.63s, RSS peak 1124.7 MiB, 64 °C).
  - Near-name adversarial retrieval: specificity penalty for unmatched tool
    name tokens so `lookup_invoice` outranks `lookup_invoice_archive`/draft
    distractors; unit test covers 8 distractors ordered before target.
  - OpenAI SDK compatibility: `GET /v1/models` passthrough to upstream
    (relays status/body; GET required); real OpenAI Python SDK smoke passed
    models.list, tool-required call, and streaming (no-tools + tool-mode).
  - Persistent queue lifecycle fixed: unique task IDs, ack/delete on
    completion (success or error), recovery lists pending tasks without
    deleting, preserves model version, no re-enqueue drain loop, enqueue
    errors fail closed.
  - Batch inference handler fixed: submits raw per-item inputs to the worker
    pool (previously passed a `*worker.Task` wrapper as model input); test
    captures raw arrays at the engine.
  - System metrics wired: `metrics.RegisterSysMetrics()` called from server
    startup, exposing CPU/memory/disk Prometheus gauges; tests verify
    registration.
  - CLI JWT support: `--token` / `GOEDGEINFER_TOKEN` sends `Authorization:
    Bearer` alongside `X-API-Key` (tested end-to-end against httptest).
  - JWT RS256/JWKS hardened: static PEM/file and JWKS config wired (RSA
    ≥2048 bits, 5m key cache, kid selection/refresh with 10s floor), algorithm
    pinned via WithValidMethods, audience string/array + exact role/scope
    parsing, weak/missing key fail-closed; tests cover static/JWKS/rotation/
    algorithm-confusion/scope prefix leaks.
  - Cleanup: removed stale `.github/chatmodes/` prompt files; default
    `configs/config.yaml` uses `pipeline: []` (shared pre/post list previously
    errored on ordinary models); docs/pipeline updated.
  - A5.6 model worker isolation: opt-in
    `execution_provider.isolation: subprocess` spawns same binary with
    `--model-worker`, multiplexed gob RPC over pipe fds 3/4, concurrent
    predict + context cancellation, Linux PR_SET_NO_NEW_PRIVS, Pdeathsig and
    process-group kill, crash containment/respawn; tests + real ONNX subprocess
    smoke. Limitation: same OS user/filesystem; kernel sandbox
    (namespaces/seccomp/Landlock) remains future.
  - B5 queue modes implemented: default `queue.mode: realtime` in-memory
    dispatch (no BadgerDB); opt-in `durable` persists/acknowledges pending
    tasks with version-preserving recovery; invalid mode rejected; config/
    server tests + persistence/architecture/API/metrics docs updated.
  - MCP-friendly endpoint: stateless legacy Streamable-HTTP JSON-RPC at
    `POST /mcp` (initialize versions through 2025-11-25, ping, tools/list,
    tools/call) exposing registered tool specs with schema validation,
    approval refusal, DirectResponse verbatim text, batch/notification
    handling; tests added. Modern 2026-07-28 `_meta`/`server/discover` era,
    SSE streams, resources/prompts remain future.
  - Audit + reload + CLI contract: API `/mgmt/system/reload` signals real
    reload channel (200/429/503), legacy `/reload` shares channel, both
    audited; model load/unload/error audited; router-backed CLI contract test
    covers list/load/unload models, reload, remote list/upload/delete/cleanup,
    batch infer, JWT generate/validate.

## Now — prove the schema/constraint layer

- **Grounding beyond token presence:** opt-in verification supports explicit
  field-level policies via handler `GroundedResult.RequiredFacts`
  (numeric/token/phrase matching) in addition to heuristic extraction;
  semantic entailment and broader reliability evidence for corrected answers
  remain future work.
- Broaden eval evidence further (semantic grounding checks); 50-case runs for
  Qwen/LFM3/Smol, 104/304-tool catalog smokes (all 5/5 via gateway
  `--max-tools 8`), and near-name adversarial selection tests now exist.
- Measure missed-call recovery on real models. `--recover-missed-calls` adds an
  opt-in check and retry for replies without a tool call when the caller leaves
  tool_choice=auto; the earlier validate/repair loop did not help these misses.
  Keep it only if it fixes misses without adding unwanted calls, at an
  acceptable latency (comparison commands in `docs/benchmarks.md`).
- True token-incremental streaming for tool-mode final answers (current
  tool-mode SSE is buffered after validation for repair/tool-loop integrity).
- Schema compaction/retrieval only if proven on larger catalogs or non-native
  models; current 25-tool catalog showed no gain.
- Simplify/retire old metered/SaaS language and verify docs match code.

## Next — usable FOSS edge tool gateway

- OpenAI-compatible + MCP-friendly edge endpoint with schema-constrained tool
  calls (OpenAI chat/models and legacy MCP tools done; modern MCP 2026-07-28
  era/SSE/resources future); llama-server sidecar adapter; single Go
  binary/CLI.
- Safe tool dispatch helpers: allowlist, deterministic value copying,
  validation errors, human escalation for consequential actions.
- Reproducible benchmark report + model/license notes (`docs/benchmarks.md`,
  2026-12-31) — done; optional ONNX/TFLite small-model structured-output path
  remains future.
- Fix remaining pre-pivot hygiene if paths kept: Docker image build
  verification on a host with Docker daemon; stronger kernel-level sandboxing
  (namespaces/seccomp/Landlock) beyond opt-in process-isolated model worker
  (gRPC API-key auth + reflection-disabled tests, pinned govulncheck in CI,
  signed model-directory manifests, governance docs, and process-isolated
  model worker are done).

## Later — only if evidence shows a gap

- Schema-native tiny model / LoRA/grammar-aware fine-tune on one narrow task;
  release open weights.
- Ternary-Bonsai-2 experimental preset.
- Optional GPU/Vulkan backend only via existing sidecar/runtime (test-only
  lavapipe/VROOOM harnesses; not core).

## Kill criteria

- No meaningful gain over Qwen3.5-0.8B native tool calling → ship schema
  library + eval harness as small useful tool, not a bigger product.
- Correctness needs >1 GB RSS → test LFM3-1.7B at ~2 GB, don't drift to 4 GB.
- SmolLM2-135M only reliable for no-call/routing → keep as router/draft.

## Explicitly not on roadmap

Billing/payments/metering, signed receipts, verifiable-agent platform,
P2P/consumer desktop, model kernels/llama.cpp bindings, proof/replay systems,
GPU clusters, foundation-model training.
