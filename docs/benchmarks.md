# Benchmarks and Evaluation Evidence

> Updated 2026-12-31. All numbers below are local, single-machine measurements
> with the llama-server sidecar on CPU only (`-ngl 0`). They are evidence for
> the footprint-first pivot, not a marketing benchmark suite.

## Conditions

- **Host CPU:** AMD Ryzen 5 3600 (6 cores / 12 threads), 22 GiB RAM, Linux
  7.0.0-56-generic, no GPU used.
- **CPU policy:** runs pinned to 2 CPU threads (`taskset -c 0,1`), `nice -n 10`,
  llama-server `-t 2 -tb 2 -ngl 0`, thermal guard ceiling 78 °C (highest
  observed peak across listed runs: **73 °C**).
- **llama-server:** b80ec40 for Qwen/SmolLM2; build 13559 for LFM3.
- **Context/cache:** ctx 2048, `--cache-ram 64` MiB, reasoning off (`-rea off`)
  unless noted; Qwen low-RSS check used ctx 1024 + `--cache-ram 0`.
- **Gateway:** `cmd/edgegateway` in front of llama-server, non-streaming
  `schemaeval` raw/native modes; `--max-tools 8` for the 104-tool catalog.
- **Host load/ambient conditions were not controlled beyond the CPU pinning and
  thermal guard;** treat differences of a few percent as noise.

### Model files used (not committed; hashes for reproducibility)

| Model | Quant/file | Size | SHA-256 |
|---|---|---:|---|
| Qwen3.5-0.8B | Q4_K_M GGUF | 532,517,120 B (508 MiB) | `bd258782e35f7f458f8aced1adc053e6e92e89bc735ba3be89d38a06121dc517` |
| SmolLM2-135M-Instruct | Q8_0 GGUF | 144,811,360 B (138 MiB) | `5a1395716f7913741cc51d98581b9b1228d80987a9f7d3664106742eb06bba83` |
| LFM3-1.7B | Q4_K_M GGUF | 1,099,627,808 B (1.02 GiB) | `3793e1e6e2266919d6e015287221b41100175a98eddaba92e111aed3b05c93c4` |

License notes: Qwen3.5-0.8B and SmolLM2-135M are Apache-2.0; LFM3-1.7B uses
the LFM Open License v1.0 (revenue threshold; verify current upstream terms
before redistribution). Weights are not stored in the repository.

## 22-case tool-calling eval

Set: `scripts/schema_eval_cases.jsonl` (original 22 cases). End-to-end per-case
latency from `cmd/schemaeval` against llama-server; p95 across cases.

| Model | Mode | Pass | p95 | Notes |
|---|---|---:|---:|---|
| Qwen3.5-0.8B | raw native tools | **21/22** | 2.67 s | strong native tool API |
| Qwen3.5-0.8B | native-repair | 21/22 | 2.83 s | repair did not add accuracy here |
| Qwen3.5-0.8B | native-adapted | 20/22 | 3.93 s | adaptation slightly worse |
| Qwen3.5-0.8B | adapted text prompt | 14/22 | 1.77 s | forcing text protocol hurts |
| Qwen3.5-0.8B | constrained JSON (`response_format`) | 13/22 | 6.12 s | slower + worse |
| LFM3-1.7B | raw native tools | **22/22** | 6.4 s | ~1.86→1.97 GiB RSS, 73 °C |
| SmolLM2-135M | constrained JSON | 6/22 | 0.55 s | valid JSON fast, weak accuracy |
| SmolLM2-135M | adapted text prompt | 4/22 | 1.64 s | draft/router/tiny-output only |

Footprint measurements: Qwen3.5-0.8B ~0.96→1.13 GiB RSS at ctx 1024/cache0 and
~0.97→1.18 GiB at ctx 2–4K; SmolLM2-135M ~0.46→0.53 GiB; LFM3-1.7B
~1.86→1.97 GiB. Qwen's true llama-server RSS is ~1.1–1.2 GiB even with the
low-RSS settings (the ≤1 GB tier is optimistic with llama-server overhead).

## 30-case and 50-case expanded evals

The 30-case set added harder multi-tool/restraint/extraction cases; 20 more
nested object/array, enum, precision, datetime, multi-tool restraint, and
final-answer cases brought it to 50 (`scripts/schema_eval_cases.jsonl`).

| Set | Model | Mode | Pass | p95 | RSS peak | Peak Tctl |
|---|---|---|---:|---:|---:|---:|
| 30-case | Qwen3.5-0.8B | raw native | 28/30 (93.3%) | 2.74 s | 1178 MiB | 70 °C |
| 30-case | Qwen3.5-0.8B | native-repair | 28/30 (93.3%) | 4.44 s | 1195 MiB | 72 °C |
| **50-case** | **Qwen3.5-0.8B** | raw native | **47/50 (94.0%)** | 3.12 s | 1204 MiB | 69 °C |
| **50-case** | **LFM3-1.7B** | raw native | **50/50 (100%)** | 9.09 s | 1976 MiB | 73 °C |
| **50-case** | **SmolLM2-135M** | constrained JSON | 12/50 (24.0%) | 1.33 s | 570 MiB | 58 °C |

The three Qwen 50-case misses (`required_arg_inference`,
`bool_and_int_inventory`, `update_order_items`) were no-tool-call responses;
all were tool-expected cases. Sending `tool_choice: "required"` in a real
gateway smoke fixed `update_order_items` (valid `updateOrder` call, peak
58 °C). Native-repair with tool hints did not improve those misses and was
slower.

## Large-tool-catalog retrieval

- 25-tool catalog (`scripts/schema_eval_cases_catalog.jsonl`): Qwen raw/native-
  adapted 5/5, adapted 3/5, constrained 2/5 — schema adaptation did not help
  this size.
- 104-tool catalog via gateway `--max-tools 8` (generated with
  `scripts/gen_catalog_eval.py --extra-tools 80`, Qwen raw native): **5/5**,
  p95 2.73 s, RSS peak 1124 MiB, 68→61 °C across runs. Retrieval hardening
  later fixed word-boundary full-name matching and camelCase tokens; re-run
  remained 5/5.
- 304-tool catalog (`--extra-tools 280`, 304 tools in target cases / 303 in
  no-call case) via the same gateway `--max-tools 8`: **5/5**, p95 2.63 s,
  RSS peak 1125 MiB, 64 °C. Selection/args validation errors 0.

## Gateway feature validation (not latency benchmarks)

- Grounding smoke (Qwen): weather answer with `18`/`cloudy` verified; docs
  fact-drop case failed closed with 422 listing `60, LRU, TTL` after one
  correction pass (peak 65 °C).
- OpenAI Python SDK (`openai` via uv, base_url pointing at edgegateway):
  `models.list()`, `chat.completions.create(tool_choice="required")` returning
  `updateOrder`, no-tools streaming, and tool-mode buffered SSE streaming all
  parsed end-to-end (peak 62 °C).
- Subprocess-isolated ONNX engine (`execution_provider.isolation: subprocess`):
  real ONNX test model loaded, predicted, listed, unloaded through the child
  worker; `[]float32` outputs preserved via gob; peak 59 °C. Crash/respawn and
  concurrency are covered by unit tests.
- MCP endpoint (`POST /mcp`), grounding field policy, replay of reload/audit
  paths, and the CLI router contract are covered by unit/integration tests
  rather than model latency runs.

## Reproduction

```bash
# 1. Build and start llama-server (example: Qwen 0.8B, 2 CPU threads, CPU only)
go build -o /tmp/edgegateway ./cmd/edgegateway
taskset -c 0,1 nice -n 10 llama-server \
  -m /path/to/Qwen3.5-0.8B-Q4_K_M.gguf \
  --host 127.0.0.1 --port 18082 -t 2 -tb 2 -ngl 0 -c 2048 --cache-ram 64 -rea off &
# Monitor CPU temperature yourself and abort if ≥80 °C (our local runs used a
# 78 °C wrapper).  Wait for GET /health first.

# 2. Run the 50-case eval (requires Go 1.27.5 toolchain)
go run ./cmd/schemaeval \
  --server http://127.0.0.1:18082 --model qwen3.5-0.8b \
  --cases scripts/schema_eval_cases.jsonl --mode raw --max-tokens 200 \
  --server-pid <llama-server PID> --json-out qwen50.json

# 3. 104-tool catalog through the gateway with lexical retrieval
python3 scripts/gen_catalog_eval.py --extra-tools 80 > catalog_104.jsonl
/tmp/edgegateway --listen 127.0.0.1:18091 --upstream http://127.0.0.1:18082 \
  --model qwen3.5-0.8b --max-tools 8 &
go run ./cmd/schemaeval \
  --server http://127.0.0.1:18091 --model qwen3.5-0.8b \
  --cases catalog_104.jsonl --mode raw --max-tokens 120 \
  --server-pid <llama-server PID> --json-out catalog104.json
```

### Missed-call recovery comparison

`edgegateway --recover-missed-calls` (see `docs/gateway.md`) has no real-model
results yet. With llama-server running as in step 1, this compares it with the
default behavior:

```bash
go build -o /tmp/edgegateway ./cmd/edgegateway
go build -o /tmp/schemaeval ./cmd/schemaeval
/tmp/edgegateway --listen 127.0.0.1:18091 --upstream http://127.0.0.1:18082 --model qwen3.5-0.8b &
/tmp/edgegateway --listen 127.0.0.1:18092 --upstream http://127.0.0.1:18082 --model qwen3.5-0.8b --recover-missed-calls &

for set in schema_eval_cases schema_eval_cases_restraint schema_eval_cases_followup; do
  /tmp/schemaeval --server http://127.0.0.1:18091 --model qwen3.5-0.8b --mode raw \
    --cases scripts/$set.jsonl --json-out /tmp/$set.before.json
  /tmp/schemaeval --server http://127.0.0.1:18092 --model qwen3.5-0.8b --mode raw \
    --cases scripts/$set.jsonl --baseline /tmp/$set.before.json --json-out /tmp/$set.after.json
done
```

Each second run ends with a comparison: cases fixed and broken, missed calls
before and after, wrong extra calls, and latency. `added by checks` is measured
inside the gateway and is the better latency figure, because the second run can
benefit from prompts cached by the first.

`scripts/schema_eval_cases_restraint.jsonl` has 18 cases in which no tool should
be called: finished or postponed actions, negated requests, missing required
information, drafts, and general questions. Most no-call cases in the 50-case
set tell the model not to use a tool, so they say little about unwanted calls.

## Limitations

- Single host, 2 CPU threads, uncontrolled ambient/background load; p95 values
  are simple across-case percentiles from 22–50 samples, not statistically
  robust latency distributions.
- Latency includes HTTP/JSON overhead and llama-server; no isolated gateway
  CPU/latency microbenchmark is reported. No TTFT or token/sec measurement is
  included in the 50-case tables.
- Qwen 0.8B's main failure mode is tool restraint/no-call (3 of 50 cases);
  `tool_choice: "required"` is client-signaled. Opt-in recovery without that
  signal (`--recover-missed-calls`) is implemented but not yet measured on a
  real model.
- Grounding checks are token/numeric/phrase grounding (plus opt-in explicit
  `GroundedResult` facts), not semantic entailment; no large semantic-grounding
  eval exists yet.
- The model weights are not distributed here; hashes/quantization must match
  for comparable numbers. Thermal/CPU performance varies across machines.
- Docker image build is unverified (no local Docker daemon), and the optional
  ONNX/TFLite small-model structured-output path is not benchmarked here.
