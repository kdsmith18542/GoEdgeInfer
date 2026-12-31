# Roadmap: done / now / next

> Verified against the repository on 2026-12-30. Execution detail and kill
> gates live in `plan.md`.

## Done

- ONNX Runtime engine: session pool (A1), configurable library path (A2),
  quantized dtypes (A4), multi-input (A6), sequential batch with honest name
  (A5)
- TFLite engines (cgo behind `tflite` build tag + mock for tests)
- Versioned model manager: SHA256 checksum, S3/MinIO download support
  (signature verification not wired — see Now)
- HTTP API under `/api/v1` + gRPC (`Infer`, `StreamInfer`)
- Worker pool + BadgerDB persistent queue (currently always-on; see Next B5)
- API-key / JWT / RBAC middleware, process-wide rate limiting, request IDs
- Prometheus metrics, OpenTelemetry stdout tracing, structured logging
- `goedgeinferctl` CLI, CUDA/Pascal Dockerfile, config system
- CI: protobuf generation, ONNX test model, `gofmt`, `go vet`,
  `go test -race`, golangci-lint, no-private-key check; gitleaks security
  workflow added 2026-12-30

Phase A (2026-10-14) shipped the A1–A9 fixes above. The A9 "live CLI/server
contract test" acceptance is **not** actually present in the tree (only unit
tests in `cmd/goedgeinferctl/main_test.go`); see plan.md A5 notes.

## Now (plan.md Phase A.5 — December 2026 hardening)

Phase A.5 was inserted 2026-12-07 because verification found Phase A claims
that did not hold. Status at 2026-12-30:

- **A5.1 CI repair — partial.** CI now generates protobuf code and creates
  the ONNX test model and is green. The Dockerfile still does not install
  protoc plugins/run codegen (fresh-clone Docker build still fails), and it
  pins Go 1.23.11 / ONNX Runtime 1.22.0.
- **A5.2 Security consolidation — not started.** Dead ECDSA verifier still in
  `internal/model/model.go`; RSA-PSS verifier in `internal/security` not wired;
  `ModelManager.LoadModel` registers before verification and does not clean up
  on failure; docs now describe this honestly.
- **A5.3 Post-quantum TLS readiness — not started.** `go.mod` is still
  `go 1.23.0` / `toolchain go1.23.11`; no `X25519MLKEM768` handshake test.
- **A5.4 SECURITY.md correction — done 2026-12-30.** Corrected record of the
  synthetic placeholder fixtures (2025-07 initial commit, never usable, no
  rotation needed) and expanded the policy.
- **A5.5 Lint gating decision — decided.** Keep golangci-lint blocking on the
  full repo (baseline cleared in Dec 2026 commits); new findings must be fixed
  in the PR rather than tracked.
- **A5.6 Vulnerability-research guardrails — not started.** ORT pinned at
  1.22.0 in CI/Dockerfile (floor is ≥1.27.0); no model worker isolation,
  content-addressed registry manifests, gRPC reflection/auth fix, govulncheck,
  or tenant-state isolation yet.

Phase A.5 must complete before Phase B starts.

## Next (plan.md Phase B — market relevance)

- B1 GGUF / llama.cpp backend (3-day binding spike first; sidecar fallback)
- B2 OpenAI-compatible API (`/v1/chat/completions`, `/v1/embeddings`,
  `/v1/models`)
- B3 Real dynamic batching for ONNX (gated on a dynamic-axis model in use)
- B4 Model registry UX (Hugging Face pulls, unified `list-remote`)
- B5 Persistent queue → opt-in `realtime`/`durable` mode flag
- B6 Published benchmarks (`docs/benchmarks.md`)

**B-gate (kill criteria):**

1. Quantized 1–3B GGUF serves ≥10 tok/s on a $6–12/mo CPU VPS; if not, the
   cost thesis fails.
2. OpenAI-compatible API works against 3+ real clients (SDK, Open WebUI, one
   IDE plugin).
3. Cost gate: $/Mtok on reference hardware is visibly better than GPU-cloud
   reference for the same model class; publish comparison in B6 either way.
4. External-user gate: ≥3 external users running B1+B2 self-hosted before
   Phase C metering work begins.

If any gate fails, do not proceed to Phase C; fix, narrow scope, or shelve.

## Later (plan.md Phase C — revenue)

Per-key metering with signed hash-chained usage receipts → plan quotas →
Stripe + BTCPay billing → multi-tenancy hardening → hosted beta → positioning
page.

**C-gate:** ≥5 paying/committed users 8 weeks after beta opens, or
distribution (not code) is the problem.

## Platform position (added 2026-12-07)

GoEdgeInfer is strongest as the **inference data plane** in a verifiable-agent
platform (agent gateway/sandbox + signed audit log in front, node-readiness
attestation, metered inference behind). This does not change Phase B order; it
changes B2/C1 design (signed receipts, control/data plane split, node
onboarding hook). See `plan.md` "Platform position".

## Explicitly not on the roadmap

Training · GPU-cluster orchestration · K8s operators · XAI / RL agents /
digital twins / federated learning (cut from the old blueprint) · rebuilding
inference kernels · frameworks beyond ONNX/TFLite/GGUF.
