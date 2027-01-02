# Changelog

## Unreleased (initial public state)

GoEdgeInfer is pre-1.0. There is no in-tree version source and no tagged
release yet; CI archives of the pure-Go tools are named by the 12-character
commit SHA.

### Added

- Schema adaptation, tool-call parsing and JSON Schema-subset validation (`internal/schema`).
- `schemaeval` JSONL eval harness with raw, native-adapted, adapted, constrained and repair modes, p95 latency and optional `/proc` server RSS sampling.
- Model-aware `edgegateway` OpenAI-compatible proxy with native/constrained strategies, validation and repair, SSE streaming, `tool_choice` enforcement, allowlisted built-in tool loop, approval-gated tools, `--max-tools` lexical selection, opt-in grounding verification and MCP JSON-RPC endpoint.
- Opt-in `edgegateway --recover-missed-calls`: checks native replies without a tool call when `tool_choice` is auto and retries once with the selected tool. Its effect on real models has not been measured.
- `schemaeval --baseline` comparison of two runs, and 18 restraint cases in which no tool should be called.
- Cross-platform CI on Linux x64, Linux ARM64, macOS Intel and Windows, a real-binary conformance gate on Linux x64/ARM64, macOS and Windows, checksummed pure-Go tool archives for six targets, a nightly Apple silicon workflow running the full race test suite with ONNX Runtime, and a manual release workflow.
- CI coverage extensions: the conformance gate runs on Windows x64 under Git Bash with POSIX path normalization, packaged binaries are replayed against the Linux x64 baseline on all four platforms, and the nightly Apple silicon job runs the full `go test -race ./...` suite with ONNX Runtime osx-arm64.
- Pre-pivot HTTP/gRPC server, ONNX Runtime/TFLite engines, middleware, metrics, worker isolation and `goedgeinferctl` remain in the tree.

### Fixed

- Legacy Windows compatibility: `CleanupLocalModelCache` now cleans absolute cache paths without producing `\C:\...`; the persistent-queue worker tests close Badger before temp-dir cleanup; subprocess model-worker isolation reports an explicit unsupported error on Windows; CI runs the full race test suite with ONNX Runtime on Windows x64 as well as Linux x64/ARM64.
- Worker pool shutdown: workers now decrement the wait group (so `Shutdown` actually waits for in-flight tasks up to 5s instead of always logging a spurious timeout), `Shutdown` is idempotent and safe alongside `Submit`, queued tasks that never start receive `context.Canceled` instead of leaving callers blocked, and `Submit` after shutdown fails immediately.

### Limitations in this state

- Pivot tools are pure Go; the full ONNX Runtime server tests require cgo, generated protobuf code, ONNX Runtime and a generated test model, and run in CI on Linux x64/ARM64 and Windows x64, and nightly on Apple silicon. Subprocess model-worker isolation is Unix-only.
- Real-model llama-server evaluation numbers in `docs/benchmarks.md` come from local CPU runs, not CI. CI uses mock upstreams and fixtures.
- The release archives include `edgegateway`, `schemaeval` and `goedgeinferctl` only; the ONNX server binary, TFLite cgo engine and CUDA Dockerfile are not packaged or verified in CI.
- Grounding verification is heuristic and opt-in. Process isolation for model workers is not a full kernel sandbox. Eval accuracy does not guarantee model correctness.
- Billing, metering, signed usage receipts, attestation, P2P/desktop, model kernels/llama.cpp bindings and GPU orchestration are explicit non-goals.
