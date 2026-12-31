# GoEdgeInfer

[![CI](https://github.com/kdsmith18542/GoEdgeInfer/actions/workflows/ci.yml/badge.svg?branch=master)](https://github.com/kdsmith18542/GoEdgeInfer/actions/workflows/ci.yml)
[![Security](https://github.com/kdsmith18542/GoEdgeInfer/actions/workflows/security.yml/badge.svg?branch=master)](https://github.com/kdsmith18542/GoEdgeInfer/actions/workflows/security.yml)
[![CodeQL](https://github.com/kdsmith18542/GoEdgeInfer/actions/workflows/codeql.yml/badge.svg?branch=master)](https://github.com/kdsmith18542/GoEdgeInfer/actions/workflows/codeql.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
[![Go Version](https://img.shields.io/github/go-mod/go-version/kdsmith18542/GoEdgeInfer)](go.mod)

A metered, multi-tenant inference server for quantized small models on
CPU-only edge hardware. Single Go binary: load a model, serve predictions over
HTTP or gRPC, pay per use.

> **Positioning (2026-10 pivot):** this is not another general inference
> server. The product is the SaaS-ification — metering, tenancy, billing, and
> an OpenAI-compatible API — over small/quantized models where a $6 VPS beats
> a GPU box. See `plan.md` and `docs/roadmap.md`.

## What works today

- **Engines:** ONNX Runtime (real inference, CPU + optional CUDA; float and
  quantized int8/uint8 dtypes; single- and multi-input models; per-model
  session pool for concurrent requests), TensorFlow Lite (cgo behind the
  `tflite` build tag + mock for tests). GGUF/llama.cpp backend is planned
  (see `plan.md` B1).
- **Model management:** versioned load/unload, SHA256 integrity check,
  S3/MinIO registry. Signature verification code exists but is **not wired
  into production loading yet** (plan.md A5.2). Hugging Face pulls planned.
- **Serving:** HTTP REST (`/api/v1`), gRPC (`GoEdgeInferService`), worker pool
  with BadgerDB persistent queue (currently always-on; opt-in `queue.mode` is
  plan.md B5), dynamic batching planned (B3).
- **Ops:** API-key auth, optional JWT + role/scope checks on management
  routes, a process-wide rate limiter (10 rps / burst 20; per-key quotas
  planned C3), Prometheus metrics, OpenTelemetry stdout tracing,
  `goedgeinferctl` CLI, CUDA/Pascal Dockerfile.

Phase A.5 (December 2026 hardening) is in progress; `plan.md` and
`docs/roadmap.md` track what is actually done. Trust the code and those status
notes over any older doc claims.

## Quickstart

```bash
# 1. ONNX Runtime library — set ORT_LIB_PATH, or onnxruntime.lib_path in
#    configs/config.yaml, or install to a well-known path (see plan.md A2)
export ORT_LIB_PATH=/usr/local/lib/libonnxruntime.so

# 2. Review configs/config.yaml: the tracked dev config sets
#    execution_provider.type: cuda and placeholder secrets. For CPU-only use,
#    set execution_provider: {type: cpu} and override api_key/s3 secrets.
go run ./cmd --config configs/config.yaml
# Docker: the checked-in Dockerfile builds a CUDA/Pascal (sm_60/61) image;
# see plan.md A5.1/A5.6 before relying on a fresh-clone Docker build.
# docker build -t goedgeinfer . && docker run --gpus all -p 8080:8080 goedgeinfer

# 3. Load a model (KEY must match api_key in config; dev default shown)
export KEY=changeme-supersecret-key
curl -X POST localhost:8080/api/v1/models \
  -H "X-API-Key: $KEY" -H 'Content-Type: application/json' \
  -d '{"model_id":"mnist","model_path":"/models/mnist.onnx"}'

# 4. Predict
curl -X POST localhost:8080/api/v1/infer/mnist \
  -H "X-API-Key: $KEY" -H 'Content-Type: application/json' \
  -d '{"input":[0.1,0.2,0.3]}'
```

Full route table and known gaps: `docs/API.md`. CLI usage: `docs/cli.md`.

## API surface (current router)

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/health`, `/metrics` | none | liveness, Prometheus |
| GET | `/api/v1/public/health` | API key | health check (still under API-key middleware) |
| GET/POST | `/api/v1/models…` | API key | list / load / info / unload (versioned) |
| POST | `/api/v1/infer/:model_id[/versions/:v]` | API key | predict |
| POST | `/api/v1/infer/batch/:model_id[/versions/:v]` | API key | sequential batch predict |
| * | `/api/v1/mgmt/…` | API key + JWT when enabled | remote registry, cache, reload, config |
| gRPC `:50051` | `GoEdgeInferService.Infer`, `StreamInfer` | none currently | unary + streaming |

Planned (Phase B): `POST /v1/chat/completions` (SSE + non-stream),
`POST /v1/embeddings`, `GET /v1/models` — OpenAI-compatible.

## Configuration

`configs/config.yaml` (read from `./configs`; selected env vars supported —
see `internal/config`). Key settings:

- `server_port`, `worker_pool_size`, `api_key`
- `onnxruntime.lib_path` (or `ORT_LIB_PATH`) — no hardcoded working default;
  falls back to well-known paths and a clear error
- `onnxruntime.session_pool_size` — per-model session pool (0 = worker pool size)
- `execution_provider.type` — `cpu` in loader default, but the tracked dev
  `configs/config.yaml` sets `cuda` (CUDA/Pascal Docker image)
- `signature_verification.enabled`, `signature_verification.public_key_pem`
  — not wired into production load path yet (A5.2)
- `jwt.*`, `tls.*`, `s3.*`, `pipeline`
- Queue path: `GOEDGEINFER_QUEUE_PATH` (default `./data/queue`); `queue.mode`
  is not implemented yet (B5)

## Repository layout

```
cmd/                  server entrypoint, goedgeinferctl CLI
internal/
  api/                HTTP handlers + router (gin)
  grpcapi/            gRPC server
  inference/          Engine interface; onnxruntime, tflite, mock engines
  model/              ModelManager: versioning, SHA256, S3 download
  worker/             goroutine pool
  persistence/        BadgerDB queue (currently always-on)
  processing/         pre/post-processing pipeline
  middleware/         api key, JWT, rate limit, request id
  security/           RSA-PSS model verifier (not wired yet)
  config/             viper config
  app/                server wiring/lifecycle
pkg/logging pkg/metrics
proto/infer.proto     generated pb.go files are built in CI, not committed
configs/              config.yaml (placeholders only — see SECURITY.md)
docs/                 specs (see docs/roadmap.md for what's current)
scripts/              test helpers
test_models/          fixture models
```

## Development

```bash
go build ./...
go test -race ./...        # -race is mandatory; see plan.md A1
gofmt -l .
```

CI runs protobuf generation, ONNX test-model creation, `gofmt`, `go vet`,
`go test -race`, golangci-lint, and a no-private-keys check. A separate
Security workflow runs gitleaks over the working tree and git history, and
CodeQL analyzes the Go code on push/PR and weekly. Branch protection on
`master` requires the `checks` and `secret-scan` status checks. Local ops and
internal planning notes live in the gitignored `internal-docs/` directory
(never committed).

## Docs

- `plan.md` — phased build plan with kill gates and A.5 status (start here)
- `GoEdgeInfer.md` — architecture blueprint (revised 2026-10; review 2026-12)
- `docs/roadmap.md` — done / now / next (verified 2026-12-30)
- `docs/API.md` — full route reference + known gaps
- `docs/architecture.md` — components, concurrency model, backends
- `docs/billing.md` — metering + signed receipts + Stripe/BTCPay design (planned)
- `docs/security_and_rbac.md` — auth, RBAC, audit behavior
- `SECURITY.md` — vulnerability reporting, secret policy, current security model

## License

MIT. See `LICENSE`.
