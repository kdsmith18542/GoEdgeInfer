# GoEdgeInfer API Reference

Base URL: `http://localhost:8080`.

> Verified against `internal/api/router.go`, `internal/api/handlers.go`, and
> `internal/app/server.go`; refreshed 2026-12-31. Known defects are called out
> at the bottom instead of being documented as working behavior.

## Authentication, rate limiting, request IDs

- `GET /health` and `GET /metrics`: no API key, no rate limit.
- All other HTTP routes, **including `/api/v1/public/health`**, pass through
  `APIKeyAuthMiddleware`: send `X-API-Key: <key>` (or `?api_key=<key>`).
  Missing/wrong key returns `401 {"error":"invalid or missing API key"}`.
- All routes under `/api/v1/*` use a process-wide token-bucket rate limiter
  (10 requests/sec, burst 20) — not per-key. Exceeding it returns `429`.
- Every `/api/v1/*` response carries an `X-Request-ID` header (echoed from the
  request or generated).
- Management routes under `/api/v1/mgmt/*` also require an
  `Authorization: Bearer <JWT>` when `jwt.enabled` is true. Supported
  algorithms (pinned to the configured algorithm via
  `jwt.WithValidMethods`): `HS256` using `jwt.secret`; `RS256` using
  `jwt.public_key_pem` (inline PEM or path to a PEM file, RSA key ≥2048 bits)
  or `jwt.jwks_url` (JWKS endpoint; RSA keys ≥2048 bits, cached 5 minutes,
  selected by `kid`, refetched on unknown `kid` with a 10s minimum refresh
  interval; `use` must be absent/`sig` and `alg` absent/`RS256`). The middleware
  checks `jwt.issuer`, `jwt.audience` (string or array claim),
  `jwt.require_role`, and `jwt.require_scope` (exact space-delimited or array
  scope match). A missing/invalid token returns `401`; a missing required
  claim/role returns `403`.

## System

| Method | Path | Auth | Notes |
|---|---|---|---|
| GET | `/health` | none | liveness probe (`{"status":"ok"}`) |
| GET | `/metrics` | none | Prometheus scrape |
| GET | `/api/v1/public/health` | API key | same health check (still under global API-key middleware) |
| POST | `/reload` | API key | legacy route on the server engine: signals config/pipeline reload (`{"status":"reload_triggered"}`; `429` if a reload is already pending). Not under `/api/v1`, not JWT-protected |

## Models

All paths are under `/api/v1` and require the API key.

| Method | Path | Body | Notes |
|---|---|---|---|
| GET | `/models` | — | `{"models":[...]}` from the engine's loaded model registry |
| POST | `/models` | `{"model_id":"id","model_path":"/path","version":"optional"}` | loads via the engine; `model_path` may be `s3://bucket/key` (download support is in `ModelManager`, but the default ONNX load path calls `LoadModelWithTracing` directly). SHA256 recorded; when `signature_verification.enabled`, if the model directory contains signed `manifest.json` (+ `manifest.json.sig`) that manifest signature and the model file's SHA-256 are verified; otherwise `<path>.sig` (base64 RSA-PSS) is required unless `signature_verification.require_manifest` is true. RSA key ≥3072 bits, verified before registration. Returns `200 {"model_id","version","status":"model_loaded"}`, `409` if already loaded, `500` on load/verification error |
| GET | `/models/:model_id` | — | model info; `404` if not found |
| DELETE | `/models/:model_id` | — | unload; `200 {"status":"success","message":"model <id> unloaded successfully"}`, `404` if not found |
| GET | `/models/:model_id/versions/:version` | — | version-specific model info |
| DELETE | `/models/:model_id/versions/:version` | — | version-specific unload (`:version` passed to the engine) |

Model IDs and versions must not contain `:` (enforced by the ONNX engine's
`modelKey`; empty IDs rejected).

## Inference

All paths are under `/api/v1` and require the API key.

| Method | Path | Body |
|---|---|---|
| POST | `/infer/:model_id` | `{"input": [...], "version":"optional", "model_id":"optional"}` |
| POST | `/infer/:model_id/versions/:version` | same; path version is used |
| POST | `/infer/batch/:model_id` | `{"inputs":[...]}` (`?version=` query supported) |
| POST | `/infer/batch/:model_id/versions/:version` | same; path version is used |

For `Predict`, if `model_id` is supplied in the body it must match the path.
The HTTP handler converts a flat JSON number array to `[]float32` before
submitting to the worker pool; a named input map is passed through untouched
for multi-input models (`{"input":{"x":[...],"mask":[...]}}`). Quantized
int8/uint8 and other tensor dtypes are supported by the ONNX engine
(plan.md A4); the HTTP JSON conversion path above always produces float32 for
bare arrays.

Single prediction response:

```json
{
  "model_id": "mnist",
  "version": "",
  "output": { "data": [0.01, 0.97, 0.02], "shape": [3], "model_id": "mnist" },
  "metadata": { "engine": "onnxruntime", "latency_ms": 4 },
  "latency_ms": 4
}
```

Batch response (`/infer/batch/...`):

```json
{
  "model_id": "mnist",
  "version": "",
  "outputs": [ { "model_id": "mnist", "output": { }, "latency_ms": 2 } ],
  "latency_ms": 5,
  "batch_size": 1
}
```

**Batching note:** batch inference runs inputs **sequentially**, one worker
task/session run each; it is not a fused batch and gains no throughput over
concurrent single predicts. Real dynamic batching is plan.md B3.

## Management (`/api/v1/mgmt`, API key + JWT when `jwt.enabled`)

| Method | Path | Body | Notes |
|---|---|---|---|
| GET | `/mgmt/remote/models` | — | `{"remote_models":[...]}`; JWT roles `admin`/`ops` when JWT enabled |
| POST | `/mgmt/remote/upload` | `{"local_path":"...","object_key":"..."}` | `{"status":"remote_model_uploaded"}`; JWT roles `admin`/`ops`; audited |
| POST | `/mgmt/remote/delete` | `{"object_key":"..."}` | irreversible; `{"status":"remote_model_deleted"}`; JWT roles `admin`/`ops`; audited |
| POST | `/mgmt/remote/cleanup` | `{"cache_dir":"/abs/path","keep":["/abs/path/file"]}` | `{"status":"cache_cleaned"}`; `cache_dir` must be absolute, normalized from filesystem root, subdirectories skipped; JWT roles `admin`/`ops`; audited |
| POST | `/mgmt/system/reload` | — | currently returns `{"status":"reloaded"}` without performing a reload (use server `POST /reload` for the wired reload signal) |
| GET | `/mgmt/system/config` | — | admin only when JWT enabled; returns JWT config + version info |

When JWT is disabled, `/api/v1/mgmt/*` is protected only by the API key.
Remote model operations read S3 settings via `config.Load()` at request time.

## gRPC

`proto/infer.proto` — `GoEdgeInferService` on `:50051` (override with
`GOEDGEINFER_GRPC_ADDR`):

- `Infer(InferRequest) → InferResponse` (unary)
- `StreamInfer(stream InferRequest) → stream InferResponse` (bidirectional)

When `api_key` is configured, both RPCs require gRPC metadata
`x-api-key: <key>` (constant-time checked; missing/invalid returns
`Unauthenticated`). When `api_key` is empty, gRPC runs in the same
unauthenticated mode as the HTTP API. Server reflection is intentionally **not**
registered (calls return `Unimplemented`). The listener is plaintext unless
terminated by a TLS proxy; bind to loopback or front with TLS + auth for
exposure. Requests use `input_floats` only.

## OpenAI-compatible edge gateway (separate binary)

`cmd/edgegateway` (`internal/gateway`) is a separate OpenAI-compatible
tool-calling proxy (default `:8090`) with `POST /v1/chat/completions`
non-streaming and SSE streaming; see `docs/gateway.md`. The main server above
does **not** mount `/v1/*`; `/v1/embeddings` and `/v1/models` on the main
server remain planned.

## Errors

`400` malformed input · `401` missing/invalid API key or JWT · `403` JWT
role/scope insufficient · `404` model not found · `409` model already loaded ·
`429` rate limited · `500` inference/load failure · `504` request timeout.
Application errors are JSON `{"error":"..."}`; health/metrics are plain.

## Known gaps (updated 2026-12-31)

- `POST /api/v1/mgmt/system/reload` is a stub; use `POST /reload` (the CLI
  `reload` command now targets `/reload`).
- The persistent queue is always on (see `docs/persistence.md`); the
  documented `queue.mode` flag does not exist in code yet.
- Model load/unload handlers call the engine directly rather than going
  through `ModelManager`; the default model manager is used for `ListModels`.
