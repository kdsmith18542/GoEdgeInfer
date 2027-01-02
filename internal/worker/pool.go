package worker

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kdsmith18542/GoEdgeInfer/internal/inference"
	"github.com/kdsmith18542/GoEdgeInfer/internal/persistence"
	"github.com/kdsmith18542/GoEdgeInfer/pkg/logging"
	"github.com/kdsmith18542/GoEdgeInfer/pkg/metrics"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

// Task represents an inference task
type Task struct {
	ModelID      string
	ModelVersion string // Empty string means latest version
	Input        interface{}
	Result       chan<- *inference.Prediction
	Error        chan<- error

	persistID string
}

type persistentTask struct {
	ModelID      string
	ModelVersion string
	Input        interface{}
}

var taskIDSeq uint64

func newTaskID() string {
	var b [16]byte
	if _, err := cryptorand.Read(b[:]); err == nil {
		return hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("%d-%d", time.Now().UnixNano(), atomic.AddUint64(&taskIDSeq, 1))
}

// PipelineRunner allows injection of custom pipeline logic for testability
// (You can generate a mock if you use mockgen)
//
//go:generate mockgen -destination=../../mocks/mock_processing.go -package=mocks github.com/kdsmith18542/GoEdgeInfer/internal/worker PipelineRunner
type PipelineRunner interface {
	Run(input interface{}) (interface{}, error)
}

// workerShutdownTimeout bounds how long Shutdown waits for in-flight workers.
const workerShutdownTimeout = 5 * time.Second

// WorkerPool manages a pool of worker goroutines for processing inference tasks
// If persistentQueue is non-nil, tasks are persisted to disk.
type WorkerPool struct {
	tasks           chan Task
	ctx             context.Context
	cancel          context.CancelFunc
	engine          inference.Engine
	workerWg        sync.WaitGroup
	persistentQueue *persistence.PersistentQueue
	pipeline        PipelineRunner
	tracer          trace.Tracer

	submitMu     sync.RWMutex
	shutdownOnce sync.Once
	closed       bool
}

// NewWorkerPool creates a new WorkerPool with the specified number of workers and optional persistent queue
func NewWorkerPool(engine inference.Engine, numWorkers int, queue *persistence.PersistentQueue, pipeline PipelineRunner, tracer trace.Tracer) *WorkerPool {
	ctx, cancel := context.WithCancel(context.Background())

	if tracer == nil {
		tracer = noop.NewTracerProvider().Tracer("")
	}
	pool := &WorkerPool{
		tasks:           make(chan Task, 100), // Buffer up to 100 tasks
		engine:          engine,
		ctx:             ctx,
		cancel:          cancel,
		persistentQueue: queue,
		pipeline:        pipeline,
		tracer:          tracer,
	}

	// Start worker goroutines
	for i := 0; i < numWorkers; i++ {
		pool.workerWg.Add(1)
		go pool.worker(i)
	}

	logging.Info("Worker pool started", "workers", numWorkers)
	return pool
}

// worker processes tasks from the queue
func (p *WorkerPool) worker(id int) {
	defer p.workerWg.Done()
	ctx, span := p.tracer.Start(p.ctx, "WorkerPool.worker")
	defer span.End()

	for {
		select {
		case task := <-p.tasks:
			// Pre-processing pipeline (if needed)
			input := task.Input
			if p.pipeline != nil {
				var pipeErr error
				input, pipeErr = p.pipeline.Run(task.Input)
				if pipeErr != nil {
					span.RecordError(pipeErr)
					p.ackTask(task)
					task.Error <- pipeErr
					close(task.Error)
					continue
				}
			}

			// Process the task (inference)
			result, err := p.engine.Predict(ctx, task.ModelID, task.ModelVersion, input)
			if err != nil {
				span.RecordError(err)
				p.ackTask(task)
				task.Error <- err
				close(task.Error)
				continue
			}

			// Post-processing pipeline (if needed)
			output := result.Output
			if p.pipeline != nil {
				var pipeErr error
				output, pipeErr = p.pipeline.Run(result.Output)
				if pipeErr != nil {
					span.RecordError(pipeErr)
					p.ackTask(task)
					task.Error <- pipeErr
					close(task.Error)
					continue
				}
			}
			result.Output = output
			span.SetAttributes(attribute.String("model_id", task.ModelID))
			p.ackTask(task)
			task.Result <- result
			close(task.Result)

		case <-p.ctx.Done():
			// Fail queued tasks that never started so their callers do not
			// wait forever. Durable copies stay in the queue for recovery.
			for {
				select {
				case task := <-p.tasks:
					p.failTask(task, p.ctx.Err())
				default:
					return
				}
			}
		}
	}
}

// failTask reports an error to a task that was never processed. It mirrors the
// worker error path and leaves any durable copy in the persistent queue.
func (p *WorkerPool) failTask(task Task, err error) {
	if task.Error == nil {
		return
	}
	task.Error <- err
	close(task.Error)
}

// ackTask removes a completed (or failed) task from the persistent queue and
// refreshes the queue-depth metric.
func (p *WorkerPool) ackTask(task Task) {
	if p.persistentQueue == nil || task.persistID == "" {
		return
	}
	if err := p.persistentQueue.DeleteTask(task.persistID); err != nil {
		logging.Error("Failed to delete completed persistent task", "error", err, "task_id", task.persistID)
	}
	if depth, err := p.persistentQueue.Len(); err == nil && depth >= 0 {
		metrics.QueueDepthGauge.Set(float64(depth))
	}
}

// Submit submits a new task to the worker pool (and persistent queue if enabled)
// If modelVersion is an empty string, the latest version will be used
func (p *WorkerPool) Submit(modelID, modelVersion string, input interface{}) (<-chan *inference.Prediction, <-chan error) {
	resultCh := make(chan *inference.Prediction, 1)
	errCh := make(chan error, 1)

	p.submitMu.RLock()
	defer p.submitMu.RUnlock()
	if p.closed {
		errCh <- p.ctx.Err()
		close(errCh)
		close(resultCh)
		return resultCh, errCh
	}

	task := Task{
		ModelID:      modelID,
		ModelVersion: modelVersion,
		Input:        input,
		Result:       resultCh,
		Error:        errCh,
	}

	if p.persistentQueue != nil {
		// Persist the task (only input/model/version, not channels).
		taskID := newTaskID()
		taskCopy := persistentTask{
			ModelID:      modelID,
			ModelVersion: modelVersion,
			Input:        input,
		}
		if err := p.persistentQueue.EnqueueTask(taskID, taskCopy); err != nil {
			logging.Error("Failed to enqueue task to persistent queue", "error", err, "model_id", modelID)
			errCh <- fmt.Errorf("persist task: %w", err)
			close(errCh)
			close(resultCh)
			return resultCh, errCh
		}
		task.persistID = taskID

		// Update queue depth metric
		if depth, _ := p.persistentQueue.Len(); depth >= 0 {
			metrics.QueueDepthGauge.Set(float64(depth))
		}
	}

	select {
	case p.tasks <- task:
		// Task submitted successfully
	case <-p.ctx.Done():
		errCh <- p.ctx.Err()
		close(errCh)
		close(resultCh)
	}

	return resultCh, errCh
}

// RecoverFromPersistentQueue dispatches pending tasks from the persistent
// queue without re-enqueuing them and preserves their model version. Each task
// stays persisted until a worker completes it and acknowledges it.
func (p *WorkerPool) RecoverFromPersistentQueue() {
	if p.persistentQueue == nil {
		return
	}
	records, err := p.persistentQueue.ListTasks()
	if err != nil {
		logging.Error("Failed to list persistent tasks", "error", err)
		return
	}
	for _, rec := range records {
		var pt persistentTask
		if err := json.Unmarshal(rec.Data, &pt); err != nil {
			logging.Error("Failed to decode persistent task", "error", err, "task_id", rec.ID)
			continue
		}
		resultCh := make(chan *inference.Prediction, 1)
		errCh := make(chan error, 1)
		task := Task{
			ModelID:      pt.ModelID,
			ModelVersion: pt.ModelVersion,
			Input:        pt.Input,
			Result:       resultCh,
			Error:        errCh,
			persistID:    rec.ID,
		}
		select {
		case p.tasks <- task:
		case <-p.ctx.Done():
			return
		}
	}
}

// Shutdown gracefully shuts down the worker pool. It is safe to call more than
// once, waits for in-flight workers up to workerShutdownTimeout and fails any
// queued tasks that were never started.
func (p *WorkerPool) Shutdown() {
	p.shutdownOnce.Do(func() {
		logging.Info("Shutting down worker pool...")
		p.cancel() // Signal workers to stop and unblock waiting submitters.

		// Wait for in-flight Submit calls, then reject new ones. The tasks
		// channel is never closed, so a concurrent Submit cannot panic.
		p.submitMu.Lock()
		p.closed = true
		p.submitMu.Unlock()

		// Wait for all workers to finish.
		done := make(chan struct{})
		go func() {
			p.workerWg.Wait()
			close(done)
		}()

		select {
		case <-done:
			logging.Info("Worker pool shut down gracefully")
		case <-time.After(workerShutdownTimeout):
			logging.Warn("Worker pool shutdown timed out")
		}

		// Fail any tasks still buffered (for example, handed off while the
		// pool was shutting down) so their callers are not left waiting.
		for {
			select {
			case task := <-p.tasks:
				p.failTask(task, p.ctx.Err())
			default:
				return
			}
		}
	})
}

// Stats returns statistics about the worker pool
func (p *WorkerPool) Stats() (int, int) {
	return len(p.tasks), cap(p.tasks)
}

// UpdatePipeline allows live update of the processing pipeline
func (p *WorkerPool) UpdatePipeline(newPipeline PipelineRunner) {
	p.pipeline = newPipeline
}
