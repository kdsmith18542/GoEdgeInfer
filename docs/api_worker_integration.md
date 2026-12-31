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
   - If a `persistentQueue` is configured (the app currently always configures
     one at startup), `Submit` first calls `Enqueue` on the BadgerDB queue and
     updates the `goedgeinfer_queue_depth` gauge. The current app wiring does
     this unconditionally; the `queue.mode` realtime/durable pivot is planned
     in plan.md B5.
   - Runs the configured pipeline before and after inference (see
     `docs/pipeline.md`).
   - Calls `engine.Predict(ctx, modelID, version, input)` and writes the
     result/error back over buffered channels.

3. **Persistent queue** (`internal/persistence/queue.go`)
   - BadgerDB-backed FIFO (JSON-encoded items) at `GOEDGEINFER_QUEUE_PATH`
     (default `./data/queue`).
   - `RecoverFromPersistentQueue` runs at startup and re-submits recovered
     items (currently with an empty version). See `docs/persistence.md`.

## gRPC

`internal/grpcapi.Server` submits to the same worker pool for unary `Infer`
and bidirectional `StreamInfer`. It currently forwards only `input_floats`
and has no authentication middleware; see `docs/API.md`.

## Key files

- HTTP handlers/router: `internal/api/handlers.go`, `internal/api/router.go`
- Server wiring: `internal/app/server.go`
- Worker pool: `internal/worker/pool.go`
- Persistent queue: `internal/persistence/queue.go`
- API tests: `internal/api/handlers_test.go`
