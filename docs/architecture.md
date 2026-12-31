# Architecture

> Status review 2026-12-30; updated 2026-12-31 for the FOSS pivot. This file
> describes the existing pre-pivot server code (still in the tree). The current
> product direction is the schema-native edge structured/tool-calling gateway
> (`internal/schema`, `cmd/schemaeval`); see `README.md` and `plan.md`. The old
> billing/payment/metering direction is removed.

## Component map (as built)

```
cmd/                        server entrypoint; goedgeinferctl CLI
internal/
  app/          server wiring + lifecycle (builds router, pool, engines, queue)
  api/          gin handlers + router — the HTTP contract (source of truth)
  grpcapi/      GoEdgeInferService server (x-api-key interceptors; no reflection)
  inference/    Engine interface; onnxruntime, tflite cgo/mock engines
  model/        ModelManager: registry, versioning, SHA256, S3 download
  worker/       goroutine pool, dispatch, pipeline execution
  persistence/  BadgerDB persistent queue (currently always wired in app)
  processing/   config-defined pre/post pipeline steps
  middleware/   X-API-Key → (mgmt) JWT/RBAC → rate limit → request id
  security/     RSA-PSS model verifier (wired in ModelManager when enabled)
  config/       viper: config.yaml + limited env overrides
pkg/logging     zap/logrus structured logging
pkg/metrics     Prometheus collectors
proto/          infer.proto (pb.go files are generated in CI, not committed)
```

## Request path

```
HTTP/gRPC → middleware → validation/conversion → worker pool
                                                   │
                                                   ├─▶ (always) enqueue to BadgerDB
                                                   ├─▶ pipeline pre-processing
                                                   ├─▶ engine session pool
                                                   │   (one session+tensor set
                                                   │    checked out per request)
                                                   └─▶ pipeline post-processing
                                                        │ → response
                                                        │ → Prometheus/OTel recording
```

Notes:

- `SetupRoutes` applies the API-key middleware globally except `/health` and
  `/metrics`; `/api/v1/public/health` therefore requires an API key too.
- Rate limiting is a process-wide token bucket (10 rps / burst 20), not
  per-key. Per-key limits are not implemented (and are not a billing feature).
- The app currently wires `persistence.NewPersistentQueue` and passes it to
  the worker pool unconditionally on every request. The `queue.mode`
  realtime/durable pivot is documented and planned (plan.md B5) but **not
  implemented yet**.
- The worker pool runs the configured processing pipeline before and after
  inference. The API handler also converts flat inputs to `[]float32`.

## Concurrency rule

Engines own a **pool of session+tensor sets per loaded model** (size =
`onnxruntime.session_pool_size`, default = `worker_pool_size`, fallback 4).
`Predict` checks one out exclusively and returns it. No tensor is ever written
by two goroutines. Rationale: the 2026-05 code shared one tensor set per model
and released the lock before inference — a data race that silently corrupted
concurrent results (plan.md A1). Regression test: 32 goroutines × 200
requests, `-race`, output correctness asserted.

## Engines

`internal/inference.Engine` — LoadModel / GetModel / UnloadModel / Predict /
BatchPredict / GetModelInfo / ListModels, all version-aware. `BaseEngine`
provides registry/bookkeeping and a `ModelManager`; concrete engines implement
execution.

| Engine | File | Status |
|---|---|---|
| `ONNXRuntimeEngine` | `onnx_runtime.go` | production; CPU + optional CUDA EP; lib path via `ORT_LIB_PATH`/config; uses `ort.NewAdvancedSession` and per-model session pool |
| `SubprocessEngine` | `subprocess_engine.go` | opt-in process-isolated ONNX worker (`execution_provider.isolation: subprocess`); same binary `--model-worker`, multiplexed gob over private pipes, child `PR_SET_NO_NEW_PRIVS` + Pdeathsig + process-group kill, crash containment/respawn; JSON-safe typed inputs via gob |
| `TFLiteEngine` (cgo) | `tflite_engine_cgo.go` | build tag `tflite`; needs TF Lite C lib at build |
| `TFLiteMockEngine` | `tflite_engine_mock.go` | tests only — never in serving path |
| `GGUFEngine` (llama.cpp) | — | planned (plan.md B1); the LLM-at-edge path |

Dtypes: float32/float64, int8–int64, uint8–uint64, bool (plan.md A4).
Inputs: bare slice for single-input models, or a map keyed by input name
for multi-input models (plan.md A6). BatchPredict/PredictSequential execute
sequentially on the ONNX path (plan.md A5); real dynamic batching is B3.

## Queue modes (intended vs current)

- **Current code:** `internal/app.NewServerWithConfig` always opens BadgerDB
  at `GOEDGEINFER_QUEUE_PATH` (default `./data/queue`) and passes it to the
  worker pool; `Submit` persists each task with a unique ID and workers
  acknowledge/delete it on completion (success or error). Startup runs
  `RecoverFromPersistentQueue`, which lists pending tasks without deleting and
  preserves model versions until acknowledged.
- **Documented/planned pivot:** `realtime` default (in-memory dispatch) vs
  opt-in `durable` BadgerDB mode (`queue.mode`). Planned as plan.md B5; no
  `queue.mode` config field exists today.

## Model worker isolation

With `execution_provider.isolation: subprocess`, `SubprocessEngine` runs all
ONNX session/model work in a child process started from the same binary with
`--model-worker`. Protocol frames travel on file descriptors 3/4 (not
stdout/stderr, so logs never corrupt the stream). Requests are multiplexed by
ID; `Predict` supports concurrent in-flight calls and context cancellation
(returns early while the child may finish in the background). A worker crash
fails in-flight requests without crashing the server; the next call respawns a
worker with no loaded models. Linux hardening: child sets `PR_SET_NO_NEW_PRIVS`,
parent sets `Pdeathsig=SIGKILL` and `Setpgid`, and shutdown/discard kills the
child process group. Limitation: the child still runs as the same OS user with
normal filesystem/network access; namespaces/seccomp/Landlock remain future
hardening.

## Model registry and verification

`ModelManager` (`internal/model`): `id:version` keys, local path or
`s3://bucket/key` download, SHA256 recorded at load. When
`signature_verification.enabled` is true, `LoadModel` verifies either a signed
model-directory manifest (`manifest.json` + `manifest.json.sig`, RSA-PSS
SHA-256 over raw manifest bytes, listing relative paths + SHA-256) when
present, or legacy `<path>.sig` (unless `require_manifest: true`) with an RSA
public key (≥3072 bits) **before** registering the model; failures leave the
model absent. Manifest parsing rejects traversal/absolute/duplicate paths,
unknown fields, and unlisted model files. Dead ECDSA helper was removed (A5.2,
2026-12-31). Hugging Face pulls planned (B4).

The default server wiring's `api.ModelManager` (`internal/app`) delegates
`ListModels` to the engine; model load/unload/info handlers call the engine
directly (see `docs/API.md`).

## Auth model

- `/health`, `/metrics`: unauthenticated.
- Everything else HTTP: `X-API-Key` (header or query).
- `/api/v1/mgmt/*`: above plus JWT when `jwt.enabled` (algorithm pinned;
  HS256 secret or RS256 static PEM/JWKS with cached `kid` refresh; issuer,
  audience string/array, exact role/scope enforced by middleware);
  `/mgmt/system/config` additionally admin-only and `/mgmt/remote/models`
  checks role admin/ops.
- gRPC: `x-api-key` metadata auth (unary + stream interceptors) when
  `api_key` is configured; server reflection not registered; plaintext listener.
- Secrets come from env/vault. Never the repo (see `SECURITY.md`).
- Audit logging is structured application logging (zap), not a durable audit
  store; coverage includes inference/batch events, model info, and remote
  list/upload/delete/cleanup (model load/unload and system reload are not yet
  audited).
