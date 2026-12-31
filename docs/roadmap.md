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
    constrained JSON 13/22 vs native-adapted 20/22; SmolLM2-135M constrained
    JSON 6/22 (p95 547ms) vs adapted 4/22. Peak Tctl 73 °C under 78 °C guard.
  - Footprint targets locked: Qwen3.5-0.8B + SmolLM2-135M default (≤1 GB),
    LFM3-1.7B compact (~2 GB).

## Now — prove the schema/constraint layer

- Build model-aware protocol selection: native tools for Qwen/LFM3/Gemma/
  Granite; constrained JSON for non-native models; selective schema
  compaction only when measured helpful (large tool catalogs/non-native).
- Expand eval to 30–100 cases incl. tool catalog scale/retrieval (20–100 tools),
  multi-turn tool-result follow-up, harder nested arrays, no-call restraint.
- Improve repair strategy (constrained retry/stronger feedback); current
  repair loop did not materially help.
- Measure peak RSS/latency across Qwen3.5-0.8B, SmolLM2-135M, LFM3-1.7B on
  cheap CPU with capped context and ≤80 °C local thermal guard.
- Test LFM3-1.7B compact tier (~2 GB, LFM license) as next model.
- Simplify/retire old metered/SaaS language and verify docs match code.

## Next — usable FOSS edge tool gateway

- OpenAI-compatible + MCP-friendly edge endpoint with schema-constrained tool
  calls; llama-server sidecar adapter; single Go binary/CLI.
- Safe tool dispatch helpers: allowlist, deterministic value copying,
  validation errors, human escalation for consequential actions.
- Reproducible benchmark report + model/license notes; optional ONNX/TFLite
  small-model structured-output path.
- Fix pre-pivot hygiene if paths kept: dead signature verifier, ORT floor,
  Dockerfile proto codegen.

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
