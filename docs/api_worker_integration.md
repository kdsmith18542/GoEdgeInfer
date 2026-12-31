# API and Worker Pool Integration

> Updated 2026-12-30. This file previously documented pre-pivot
> `/predict/:model_id` routes and claimed every task was always durably
> queued. Current behavior is described below.

## Flow

1. **API layer** (`internal/api`)
   - Receives HTTP inference requests at `POST /api/v1/infer/:model_id`
     (optional `/versions/:version`) or `POST /api/v1/infer/batch/:model_id`.
   - Requires `X-API-Key` and passes through the process-wide rate limiter and
     request-ID middleware (see `docs/API.md`).
   - Parses/validates the request and converts flat JSON numeric arrays to
     `[]float32`; named map inputs are passed through for multi-input models.
   - Submits a task to the worker pool and waits for the result channel or an
     error channel (HTTP handlers use a 30s timeout on `Predict`; batch waits
     on each input sequentially).

2. **Worker pool** (`internal/worker/pool.go`)
   - Fixed pool of goroutines reading from an in-memory buffered channel
     (capacity 100).
   - If a `persistentQueue` is configured (`queue.mode: durable`), `Submit`
     first persists the task with `EnqueueTask`, updates the
     `goedgeinfer_queue_depth` gauge, and workers acknowledge with
     `DeleteTask` on completion. Default `queue.mode: realtime` passes no
     queue (`Submit` dispatches in-memory only).
   - Runs the configured pipeline before and after inference (see
     `docs/pipeline.md`).
   - Calls `engine.Predict(ctx, modelID, version, input)` and writes the
     result/error back over buffered channels.

3. **Persistent queue** (`internal/persistence/queue.go`)
   - BadgerDB-backed FIFO (JSON-encoded items) at `GOEDGEINFER_QUEUE_PATH`
     (default `./data/queue`).
   - `RecoverFromPersistentQueue` runs at startup in durable mode and
     dispatches pending tasks without deleting them, preserving model versions
     until acknowledged. See `docs/persistence.md`.

## gRPC

`internal/grpcapi.Server` submits to the same worker pool for unary `Infer`
and bidirectional `StreamInfer`. It forwards only `input_floats` and enforces
`x-api-key` metadata auth when `api_key` is configured (reflection not
registered); see `docs/API.md`.

## Key files

- HTTP handlers/router: `internal/api/handlers.go`, `internal/api/router.go`
- Server wiring: `internal/app/server.go`
- Worker pool: `internal/worker/pool.go`
- Persistent queue: `internal/persistence/queue.go`
- API tests: `internal/api/handlers_test.go`
