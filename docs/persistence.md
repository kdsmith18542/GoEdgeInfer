# Persistent Queue (BadgerDB)

> Updated 2026-12-31: opt-in `queue.mode` implemented (B5), pending task
> lifecycle/acknowledgement and recovery version preservation fixed.

## Modes (`queue.mode`)

| Mode | Behavior | Use for |
|---|---|---|
| `realtime` (default) | in-memory channel dispatch only; no BadgerDB opened, no disk writes on the hot path; failures return to caller immediately | live serving, edge inference |
| `durable` (opt-in) | requests written to BadgerDB before dispatch; workers acknowledge on completion; unprocessed tasks recovered on startup | offline batch jobs, store-and-forward on flaky networks |

`configs/config.yaml` ships `queue.mode: "realtime"`. Invalid modes fail server
startup. In durable mode the BadgerDB path comes from `GOEDGEINFER_QUEUE_PATH`
(default `./data/queue`).

## Durable mode behavior (verified at HEAD)

- `WorkerPool.Submit` persists each task under a unique task ID (`EnqueueTask`,
  storing model ID, model version, and input) before dispatching to the
  in-memory channel. If the enqueue fails, the error is logged and returned
  immediately on the task's error channel without dispatching/executing the
  task.
- When a worker finishes a task (success, pipeline error, or inference error),
  it acknowledges the task with `DeleteTask`, so the persistent queue holds only
  pending/unfinished work (no unbounded growth of completed tasks).
- Startup calls `RecoverFromPersistentQueue`, which lists pending task records
  without deleting them and dispatches each with its original ID, model ID, and
  **preserved model version**. Recovered tasks remain persisted until a worker
  acknowledges them; there is no re-enqueue-while-draining loop.
- `queueDepth` metric: `goedgeinfer_queue_depth` gauge is set from
  `PersistentQueue.Len()` on submit and acknowledgement (durable mode only).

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
