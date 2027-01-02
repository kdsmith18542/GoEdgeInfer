# GoEdgeInfer

[![CI](https://github.com/kdsmith18542/GoEdgeInfer/actions/workflows/ci.yml/badge.svg?branch=master)](https://github.com/kdsmith18542/GoEdgeInfer/actions/workflows/ci.yml)
[![Security](https://github.com/kdsmith18542/GoEdgeInfer/actions/workflows/security.yml/badge.svg?branch=master)](https://github.com/kdsmith18542/GoEdgeInfer/actions/workflows/security.yml)
[![CodeQL](https://github.com/kdsmith18542/GoEdgeInfer/actions/workflows/codeql.yml/badge.svg?branch=master)](https://github.com/kdsmith18542/GoEdgeInfer/actions/workflows/codeql.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
[![Go](https://img.shields.io/github/go-mod/go-version/kdsmith18542/GoEdgeInfer)](go.mod)
[![Security Policy](https://img.shields.io/badge/security-policy-blue.svg)](SECURITY.md)

A free, MIT-licensed, footprint-first inference gateway for small quantized
models on edge CPUs, focused on reliable structured output and tool calling.
No billing, metering, cloud dependency or telemetry.

**Status:** pre-1.0 development, no tagged releases yet. The project pivoted
on 2026-12-31 away from the old metered SaaS/billing plan toward
schema-adaptive structured/tool calling for tiny edge models. The pre-pivot
ONNX/TFLite server and HTTP/gRPC API remain in the tree but are not part of
the release archives and have known gaps documented in
[docs/API.md](docs/API.md) and [plan.md](plan.md).

## What works today

- **Schema adaptation and tool-call validation** (`internal/schema`): parses
  OpenAI/MCP tool and JSON schemas, compacts them for small models with reverse
  argument-name mapping, tolerantly parses tool calls from native tool calls,
  `TOOL_CALL {json}` lines, `<tool_call>` tags and fenced/bare JSON, and
  validates arguments against the original schema.
- **Model-aware edge gateway** (`cmd/edgegateway`, `internal/gateway`):
  OpenAI-compatible `/v1/chat/completions` and `/v1/models` passthrough in
  front of `llama-server`. Selects native tools for Qwen/LFM3/Gemma/Granite
  and constrained JSON for SmolLM/other non-native models, validates tool
  calls and retries once with repair feedback. Supports SSE streaming,
  `tool_choice` enforcement, an opt-in allowlisted server-side tool loop
  (`--execute-tools --builtin-tools echo,get_time`), approval-required tools,
  lexical `--max-tools` selection and opt-in grounding verification
  (`--verify-grounding`, fail-closed 422). A stateless MCP JSON-RPC endpoint
  (`POST /mcp`) is served over registered tools.
- **Edge eval harness** (`cmd/schemaeval`): JSONL benchmark against a local
  OpenAI-compatible server with raw, native-adapted, adapted, constrained and
  repair modes; reports pass/fail, parse/validation errors, p95 latency and
  optional `/proc` server RSS sampling. Sample, catalog and follow-up cases
  live in `scripts/`.
- **Pre-pivot core (still present):** ONNX Runtime engine with session pool,
  quantized dtypes and multi-input support; opt-in subprocess-isolated model
  worker (`execution_provider.isolation: subprocess`; Unix only); TFLite cgo/mock
  engines; HTTP `/api/v1` and gRPC; API-key/JWT/RBAC middleware; Prometheus
  metrics; `goedgeinferctl`. Some older paths are incomplete; see
  [docs/API.md](docs/API.md) and [plan.md](plan.md).

## Footprint targets and local eval results

These numbers come from local CPU runs recorded in
[docs/benchmarks.md](docs/benchmarks.md); CI does not run real models.

| Tier | Model | Footprint | Notes |
|---|---|---|---|
| Ultra-light | Qwen3.5-0.8B Q4_K_M | ~1.0–1.2 GiB RSS observed | Native tools strong; 50-case eval 47/50 raw native, p95 3.12 s |
| Ultra-light | SmolLM2-135M Q8/int8 | ~0.5 GiB llama-server RSS | Fast constrained JSON, too weak for general tool calling (12/50 constrained on the 50-case set) |
| Compact | LFM3-1.7B Q4_K_M | ~2.0 GiB RSS at ctx 2048 | Native tools 50/50 on the 50-case set, p95 9.09 s, 2 CPU threads; LFM Open License v1.0 |

GGUF/llama.cpp is used as a sidecar, not rebuilt. Ternary-Bonsai variants are
experimental only.

## Status and limitations

| Capability | Status |
|---|---|
| Schema adaptation, tool-call parsing and JSON Schema-subset validation | Available |
| `schemaeval` harness and sample/catalog/follow-up cases | Available |
| `edgegateway` native/constrained strategies, repair, SSE, `tool_choice` | Available |
| Allowlisted server-side tool loop, approval gates, MCP JSON-RPC, `--verify-grounding` | Available |
| `goedgeinferctl` CLI, HTTP/gRPC API, middleware, metrics | Available, pre-pivot core with known gaps |
| ONNX Runtime server tests with generated test model and shared library | Run in CI on Linux x64, Linux ARM64 and Windows x64, and nightly on Apple silicon |
| TFLite cgo engine (`-tags tflite`) | Requires the TensorFlow Lite C library; not built in CI |
| CUDA Docker image (`Dockerfile`) | Requires a Docker host and CUDA base image; not built in CI |
| Real-model llama-server evaluation and GPU runs | Local only; not run in CI |
| Tagged releases and in-tree version source | Not yet; release archives are named by commit SHA |
| Strong kernel-level sandbox for untrusted models | Not implemented (process isolation only) |
| Billing, metering, signed receipts, P2P/desktop, proof systems, GPU orchestration | Explicit non-goals |

Grounding verification is heuristic (salient token presence, not semantic
entailment) and opt-in. The pre-pivot TFLite/ONNX and API code should not be
treated as hardened multi-tenant serving. `configs/config.yaml` contains
development placeholders only; never commit real secrets.

## Quick start

Requires Go 1.27.5 or newer. The pivot tools are pure Go:

```sh
# schema, gateway, eval harness and client tests (no ONNX Runtime needed)
go test ./internal/schema ./internal/gateway ./cmd/schemaeval ./cmd/edgegateway ./cmd/goedgeinferctl

# schema eval against a local llama-server (example)
llama-server -m models/Qwen3.5-0.8B-Q4_K_M.gguf --port 8080 -c 2048 -t 2 -ngl 0 --reasoning off
go run ./cmd/schemaeval --server http://127.0.0.1:8080 --mode raw

# model-aware edge gateway in front of llama-server
go run ./cmd/edgegateway --listen :8090 --upstream http://127.0.0.1:8080 --model qwen3.5-0.8b
```

Modes: `raw`, `native-repair`, `native-adapted`, `native-adapted-repair`,
`adapted`, `constrained`, `repair`, `constrained-repair`. See
[docs/gateway.md](docs/gateway.md) for gateway flags, server-side tools and
custom handlers, and [docs/benchmarks.md](docs/benchmarks.md) for eval
conditions and model licences.

The full server tests additionally need the protobuf code generated
(`protoc`, `protoc-gen-go@v1.36.6`, `protoc-gen-go-grpc@v1.5.1`,
`go generate ./proto/`), a C compiler (cgo), ONNX Runtime (pinned in
`scripts/ort-version.txt`) and `testdata/test_model.onnx` from
`scripts/create_test_model.py`. See [docs/development.md](docs/development.md).

## Documentation

| Page | Contents |
|---|---|
| [Development](docs/development.md) | Layout, tests, conformance gate, CI jobs, packaging, releases and limitations |
| [Edge gateway](docs/gateway.md) | Gateway API, strategies, tool loop, approval, grounding and MCP |
| [Roadmap](docs/roadmap.md) | Done, current focus and next steps |
| [Benchmarks](docs/benchmarks.md) | Eval data, footprint/thermal conditions and model licences |
| [API reference](docs/API.md) | Pre-pivot HTTP API reference and known gaps |
| [Architecture](docs/architecture.md) | Component map of the pre-pivot server and pivot layer |
| [Plan](plan.md) | FOSS pivot plan, experiments and kill criteria |
| [GoEdgeInfer design notes](GoEdgeInfer.md) | Earlier architecture and design notes |
| [Examples](examples/README.md) | Runnable gateway tool-calling example |
| [Governance](GOVERNANCE.md) | Scope, maintainership, contributions and release policy |
| [Security policy](SECURITY.md) | Vulnerability reporting and secret policy |
| [Changelog](CHANGELOG.md) | Current unreleased state and limitations |

## Development

```sh
gofmt -l .
go vet ./...
go test -race ./...
```

CI runs native tests on Linux x64, Linux ARM64, macOS Intel and Windows
(full ONNX Runtime package tests on Linux and Windows; the pure-Go pivot
packages on macOS Intel; the full suite nightly on Apple silicon), a
real-binary conformance gate on Linux x64, Linux ARM64, macOS Intel and
Windows, checksummed cross-platform archives for the three pure-Go tools,
and a cross-verify job that replays the conformance gate with the packaged
binaries on every platform. See [Development](docs/development.md).

## Security

Report suspected vulnerabilities privately through GitHub private
vulnerability reporting as described in [SECURITY.md](SECURITY.md). Never
include secrets, private keys or sensitive deployment data in issues or logs.

## License

MIT. See [LICENSE](LICENSE).
