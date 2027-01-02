package worker

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/kdsmith18542/GoEdgeInfer/internal/inference"
	"github.com/kdsmith18542/GoEdgeInfer/internal/model"
	"github.com/kdsmith18542/GoEdgeInfer/internal/persistence"
	"github.com/kdsmith18542/GoEdgeInfer/internal/processing"
	"go.opentelemetry.io/otel/trace"
)

// --- Mocks for WorkerPool tests ---
type mockEngine struct{}

func (m *mockEngine) Predict(ctx context.Context, modelID, version string, input interface{}) (*inference.Prediction, error) {
	return &inference.Prediction{ModelID: modelID, Output: "ok"}, nil
}
func (m *mockEngine) LoadModel(_ *model.Model) error { return nil }
func (m *mockEngine) GetModel(_, _ string) (*model.Model, error) {
	return nil, nil
}
func (m *mockEngine) UnloadModel(_, _ string) error { return nil }
func (m *mockEngine) BatchPredict(_ context.Context, _, _ string, _ []interface{}) ([]*inference.Prediction, error) {
	return nil, nil
}
func (m *mockEngine) GetModelInfo(_, _ string) (*model.Model, error) {
	return nil, nil
}
func (m *mockEngine) ListModels() []string { return nil }
func (m *mockEngine) LoadModelWithTracing(_ *model.Model, _ trace.Tracer) error {
	return nil
}
func (m *mockEngine) UnloadModelWithTracing(_, _ string, _ trace.Tracer) error {
	return nil
}

type errorEngine struct{}

func (m *errorEngine) Predict(ctx context.Context, modelID, version string, input interface{}) (*inference.Prediction, error) {
	return nil, inference.NewInferenceError("fail")
}
func (m *errorEngine) LoadModel(_ *model.Model) error { return nil }
func (m *errorEngine) GetModel(_, _ string) (*model.Model, error) {
	return nil, nil
}
func (m *errorEngine) UnloadModel(_, _ string) error { return nil }
func (m *errorEngine) BatchPredict(_ context.Context, _, _ string, _ []interface{}) ([]*inference.Prediction, error) {
	return nil, nil
}
func (m *errorEngine) GetModelInfo(_, _ string) (*model.Model, error) {
	return nil, nil
}
func (m *errorEngine) ListModels() []string { return nil }
func (m *errorEngine) LoadModelWithTracing(_ *model.Model, _ trace.Tracer) error {
	return nil
}
func (m *errorEngine) UnloadModelWithTracing(_, _ string, _ trace.Tracer) error {
	return nil
}

type errorPipeline struct{}

func (e *errorPipeline) Run(input interface{}) (interface{}, error) {
	return nil, inference.NewInferenceError("pipeline fail")
}

// ctxBlockingEngine blocks each Predict call until the worker context is
// cancelled, mimicking an engine that respects shutdown cancellation.
type ctxBlockingEngine struct {
	mockEngine
	started chan struct{}
}

func (e *ctxBlockingEngine) Predict(ctx context.Context, _ string, _ string, _ interface{}) (*inference.Prediction, error) {
	select {
	case e.started <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

// gateEngine blocks in Predict until release is closed and ignores ctx.
type gateEngine struct {
	mockEngine
	started chan struct{}
	release chan struct{}
}

func (e *gateEngine) Predict(_ context.Context, modelID, _ string, _ interface{}) (*inference.Prediction, error) {
	close(e.started)
	<-e.release
	return &inference.Prediction{ModelID: modelID, Output: "ok"}, nil
}

// --- Tests ---
func TestWorkerPool_QueueRecovery(t *testing.T) {
	queue, _ := persistence.NewPersistentQueue("./testdata/worker_queue")
	defer func() { _ = queue.Close() }()
	engine := &inference.MockEngine{}
	pipeline := &processing.Pipeline{}
	pool := NewWorkerPool(engine, 2, queue, pipeline, nil)
	pool.RecoverFromPersistentQueue()
}

func TestWorkerPool_SubmitAndProcess_Success(t *testing.T) {
	pool := NewWorkerPool(&mockEngine{}, 1, nil, nil, nil)
	resultCh, errCh := pool.Submit("model1", "", "input")
	select {
	case res := <-resultCh:
		if res.Output != "ok" {
			t.Errorf("expected output 'ok', got %v", res.Output)
		}
	case err := <-errCh:
		t.Fatalf("unexpected error: %v", err)
	}
	pool.Shutdown()
}

func TestWorkerPool_SubmitAndProcess_Error(t *testing.T) {
	pool := NewWorkerPool(&errorEngine{}, 1, nil, nil, nil)
	_, errCh := pool.Submit("model1", "", "input")
	if err := <-errCh; err == nil || err.Error() != "fail" {
		t.Errorf("expected error 'fail', got %v", err)
	}
	pool.Shutdown()
}

func TestWorkerPool_PipelineError(t *testing.T) {
	pool := NewWorkerPool(&mockEngine{}, 1, nil, &errorPipeline{}, nil)
	_, errCh := pool.Submit("model1", "", "input")
	if err := <-errCh; err == nil || err.Error() != "pipeline fail" {
		t.Errorf("expected pipeline error, got %v", err)
	}
	pool.Shutdown()
}

func TestWorkerPool_StatsAndUpdatePipeline(t *testing.T) {
	pool := NewWorkerPool(nil, 1, nil, nil, nil)
	_, cap := pool.Stats()
	if cap != 100 {
		t.Errorf("expected cap 100, got %d", cap)
	}
	pool.UpdatePipeline(nil) // just ensure it doesn't panic
	pool.Shutdown()
}

func TestWorkerPool_PersistentQueueEnqueueError(t *testing.T) {
	queue, err := persistence.NewPersistentQueue(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := queue.Close(); err != nil {
		t.Fatal(err)
	}
	pool := NewWorkerPool(&mockEngine{}, 1, queue, nil, nil)
	defer pool.Shutdown()
	resultCh, errCh := pool.Submit("model1", "", "input")
	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("expected persistent queue error")
		}
	default:
		t.Fatal("expected immediate error on failed enqueue")
	}
	if _, ok := <-resultCh; ok {
		t.Fatal("result channel should be closed with no result on enqueue failure")
	}
}

type recordingEngine struct {
	started chan struct{}
	release chan struct{}
	got     chan struct {
		version string
		input   interface{}
	}
}

func (e *recordingEngine) Predict(ctx context.Context, modelID, version string, input interface{}) (*inference.Prediction, error) {
	if e.started != nil {
		e.started <- struct{}{}
	}
	if e.release != nil {
		<-e.release
	}
	if e.got != nil {
		e.got <- struct {
			version string
			input   interface{}
		}{version: version, input: input}
	}
	return &inference.Prediction{ModelID: modelID, Output: "ok"}, nil
}
func (e *recordingEngine) LoadModel(_ *model.Model) error             { return nil }
func (e *recordingEngine) GetModel(_, _ string) (*model.Model, error) { return nil, nil }
func (e *recordingEngine) UnloadModel(_, _ string) error              { return nil }
func (e *recordingEngine) BatchPredict(_ context.Context, _, _ string, _ []interface{}) ([]*inference.Prediction, error) {
	return nil, nil
}
func (e *recordingEngine) GetModelInfo(_, _ string) (*model.Model, error) { return nil, nil }
func (e *recordingEngine) ListModels() []string                           { return nil }
func (e *recordingEngine) LoadModelWithTracing(_ *model.Model, _ trace.Tracer) error {
	return nil
}
func (e *recordingEngine) UnloadModelWithTracing(_, _ string, _ trace.Tracer) error { return nil }

func TestWorkerPool_ShutdownIsIdempotentAndRejectsSubmit(t *testing.T) {
	pool := NewWorkerPool(&mockEngine{}, 1, nil, nil, nil)
	pool.Shutdown()
	pool.Shutdown()

	resultCh, errCh := pool.Submit("model1", "", "input")
	select {
	case err, ok := <-errCh:
		if !ok || !errors.Is(err, context.Canceled) {
			t.Fatalf("Submit after Shutdown error = (%v, %v), want context.Canceled", err, ok)
		}
	default:
		t.Fatal("expected immediate error for Submit after Shutdown")
	}
	if _, ok := <-resultCh; ok {
		t.Fatal("result channel should be closed with no result after Shutdown")
	}
}

func TestWorkerPool_ShutdownWaitsForInFlightWorker(t *testing.T) {
	eng := &gateEngine{started: make(chan struct{}), release: make(chan struct{})}
	pool := NewWorkerPool(eng, 1, nil, nil, nil)
	resultCh, errCh := pool.Submit("model1", "", "input")
	select {
	case <-eng.started:
	case <-time.After(3 * time.Second):
		t.Fatal("task did not start")
	}

	done := make(chan struct{})
	go func() {
		pool.Shutdown()
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("Shutdown returned before the in-flight worker finished")
	case <-time.After(50 * time.Millisecond):
	}

	close(eng.release)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Shutdown did not finish after the worker was released")
	}
	select {
	case res := <-resultCh:
		if res == nil || res.Output != "ok" {
			t.Fatalf("in-flight result = %+v, want ok", res)
		}
	case err := <-errCh:
		t.Fatalf("unexpected error for in-flight task: %v", err)
	}
}

func TestWorkerPool_ShutdownFailsQueuedTasks(t *testing.T) {
	eng := &ctxBlockingEngine{started: make(chan struct{}, 1)}
	pool := NewWorkerPool(eng, 1, nil, nil, nil)

	_, firstErr := pool.Submit("model1", "", "first")
	select {
	case <-eng.started:
	case <-time.After(3 * time.Second):
		t.Fatal("first task did not start")
	}
	_, secondErr := pool.Submit("model1", "", "second")

	done := make(chan struct{})
	go func() {
		pool.Shutdown()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Shutdown did not return promptly")
	}

	for name, errCh := range map[string]<-chan error{"first": firstErr, "second": secondErr} {
		select {
		case err, ok := <-errCh:
			if !ok || !errors.Is(err, context.Canceled) {
				t.Fatalf("%s task error = (%v, %v), want context.Canceled", name, err, ok)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s task caller was not notified during shutdown", name)
		}
	}
}

func TestWorkerPool_RecoveryPreservesVersionAndAcks(t *testing.T) {
	queue, err := persistence.NewPersistentQueue(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Close Badger before TempDir cleanup so Windows can delete its open files.
	t.Cleanup(func() { _ = queue.Close() })
	if err := queue.EnqueueTask("recover-1", persistentTask{ModelID: "model1", ModelVersion: "v2", Input: "recovered"}); err != nil {
		t.Fatal(err)
	}
	eng := &recordingEngine{got: make(chan struct {
		version string
		input   interface{}
	}, 1)}
	pool := NewWorkerPool(eng, 1, queue, nil, nil)
	defer pool.Shutdown()
	done := make(chan struct{})
	go func() {
		pool.RecoverFromPersistentQueue()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("RecoverFromPersistentQueue did not return (possible drain loop)")
	}
	select {
	case got := <-eng.got:
		if got.version != "v2" || got.input != "recovered" {
			t.Fatalf("recovered task = (%q,%v), want (v2,recovered)", got.version, got.input)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("recovered task was not processed")
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		recs, err := queue.ListTasks()
		if err != nil {
			t.Fatal(err)
		}
		if len(recs) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("completed recovered task still persisted: %+v", recs)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestWorkerPool_SubmitPersistsAndAcks(t *testing.T) {
	queue, err := persistence.NewPersistentQueue(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Close Badger before TempDir cleanup so Windows can delete its open files.
	t.Cleanup(func() { _ = queue.Close() })
	eng := &recordingEngine{
		started: make(chan struct{}, 1),
		release: make(chan struct{}),
	}
	pool := NewWorkerPool(eng, 1, queue, nil, nil)
	defer pool.Shutdown()
	resultCh, errCh := pool.Submit("model1", "v7", "input")
	select {
	case <-eng.started:
	case <-time.After(3 * time.Second):
		t.Fatal("task did not start")
	}
	recs, err := queue.ListTasks()
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 {
		t.Fatalf("expected 1 pending persisted task while running, got %d", len(recs))
	}
	var pt persistentTask
	if err := json.Unmarshal(recs[0].Data, &pt); err != nil {
		t.Fatal(err)
	}
	if pt.ModelVersion != "v7" || pt.ModelID != "model1" {
		t.Fatalf("persisted task = %+v", pt)
	}
	close(eng.release)
	select {
	case res := <-resultCh:
		if res == nil || res.Output != "ok" {
			t.Fatalf("unexpected result: %+v", res)
		}
	case err := <-errCh:
		t.Fatalf("unexpected error: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for result")
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		recs, err := queue.ListTasks()
		if err != nil {
			t.Fatal(err)
		}
		if len(recs) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("completed task not acknowledged: %+v", recs)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
