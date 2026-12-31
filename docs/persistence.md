# Persistent Queue (BadgerDB)

> Updated 2026-12-31: pending task lifecycle/acknowledgement and recovery
> version preservation fixed. Original 2026-10 pivot to make durability opt-in
> (`queue.mode`: realtime default / durable opt-in) is **planned in plan.md
> B5 but not implemented in code yet.** The sections below separate current
> behavior from the intended mode design.

## Current behavior (verified at HEAD)

- `internal/app.NewServerWithConfig` always opens
  `persistence.NewPersistentQueue(queuePath)` where `queuePath` comes from
  `GOEDGEINFER_QUEUE_PATH` (default `./data/queue`) and passes it to
  `worker.NewWorkerPool`.
- `WorkerPool.Submit` persists each task under a unique task ID (`EnqueueTask`,
  storing model ID, model version, and input) before dispatching to the
  in-memory channel. If the enqueue fails, the error is logged and returned
  immediately on the task's error channel without dispatching/executing the
  task. There is no `queue.mode` field in `internal/config` and no flag to
  disable disk writes on the hot path.
- When a worker finishes a task (success, pipeline error, or inference error),
  it acknowledges the task with `DeleteTask`, so the persistent queue holds only
  pending/unfinished work (no unbounded growth of completed tasks).
- Startup calls `RecoverFromPersistentQueue`, which lists pending task records
  without deleting them and dispatches each with its original ID, model ID, and
  **preserved model version**. Recovered tasks remain persisted until a worker
  acknowledges them; there is no re-enqueue-while-draining loop.
- `queueDepth` metric: `goedgeinfer_queue_depth` gauge is set from
  `PersistentQueue.Len()` on submit and acknowledgement.

## Intended modes (plan.md B5, not yet implemented)

| Mode | Behavior | Use for |
|---|---|---|
| `realtime` (planned default) | in-memory channel dispatch; failures return to caller immediately | live serving, edge inference |
| `durable` (planned opt-in) | requests written to BadgerDB before dispatch; unprocessed tasks recovered on startup | offline batch jobs, store-and-forward on flaky networks |

## Implementation

- `internal/persistence/queue.go` — `NewPersistentQueue(path)`,
  pending task APIs `EnqueueTask` / `ListTasks` / `DeleteTask`, plus generic
  `Enqueue` / `Dequeue` / `Len` / `Close`; items stored as JSON blobs.
- `internal/worker/pool.go` — consumes the queue whenever a queue is passed.
- Queue directory must be on persistent storage.

## Test

```bash
go test ./internal/persistence/... ./internal/worker/...
```
