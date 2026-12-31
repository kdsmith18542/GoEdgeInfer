# Persistent Queue (BadgerDB)

> Updated 2026-12-30: the 2026-10 pivot to make durability opt-in
> (`queue.mode`: realtime default / durable opt-in) is **planned in plan.md
> B5 but not implemented in code yet.** The sections below separate current
> behavior from the intended mode design.

## Current behavior (verified at HEAD)

- `internal/app.NewServerWithConfig` always opens
  `persistence.NewPersistentQueue(queuePath)` where `queuePath` comes from
  `GOEDGEINFER_QUEUE_PATH` (default `./data/queue`) and passes it to
  `worker.NewWorkerPool`.
- `WorkerPool.Submit` enqueues every task to BadgerDB before dispatching to
  the in-memory channel. If the enqueue fails, the error is logged and returned
  immediately on the task's error channel without dispatching/executing the
  task. There is no `queue.mode` field in `internal/config` and no flag to
  disable disk writes on the hot path.
- Startup calls `RecoverFromPersistentQueue`, which dequeues items and
  re-submits them (currently dropping the stored version).
- `queueDepth` metric: `goedgeinfer_queue_depth` gauge is set from
  `PersistentQueue.Len()` on submit.

## Intended modes (plan.md B5, not yet implemented)

| Mode | Behavior | Use for |
|---|---|---|
| `realtime` (planned default) | in-memory channel dispatch; failures return to caller immediately | live serving, edge inference |
| `durable` (planned opt-in) | requests written to BadgerDB before dispatch; unprocessed tasks recovered on startup | offline batch jobs, store-and-forward on flaky networks |

## Implementation

- `internal/persistence/queue.go` — `NewPersistentQueue(path)`,
  `Enqueue` / `Dequeue` / `Len` / `Close`; items stored as JSON blobs.
- `internal/worker/pool.go` — consumes the queue whenever a queue is passed.
- Queue directory must be on persistent storage.

## Test

```bash
go test ./internal/persistence/... ./internal/worker/...
```
