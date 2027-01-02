package inference

import (
	"context"
	"errors"
	"os"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kdsmith18542/GoEdgeInfer/internal/model"
	"go.opentelemetry.io/otel/trace"
)

type fakeWorkerEngine struct {
	mu     sync.Mutex
	models map[string]*model.Model
}

func newFakeWorkerEngine() *fakeWorkerEngine {
	return &fakeWorkerEngine{models: make(map[string]*model.Model)}
}

func fakeKey(id, version string) string {
	if version == "" {
		return id
	}
	return id + ":" + version
}

func (e *fakeWorkerEngine) LoadModel(m *model.Model) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	key := fakeKey(m.ID, m.Version)
	if _, ok := e.models[key]; ok {
		return model.ErrModelAlreadyExists
	}
	cp := *m
	e.models[key] = &cp
	return nil
}

func (e *fakeWorkerEngine) LoadModelWithTracing(m *model.Model, _ trace.Tracer) error {
	return e.LoadModel(m)
}

func (e *fakeWorkerEngine) GetModel(modelID, version string) (*model.Model, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	m, ok := e.models[fakeKey(modelID, version)]
	if !ok {
		return nil, model.ErrModelNotFound
	}
	cp := *m
	return &cp, nil
}

func (e *fakeWorkerEngine) UnloadModel(modelID, version string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	key := fakeKey(modelID, version)
	if _, ok := e.models[key]; !ok {
		return model.ErrModelNotFound
	}
	delete(e.models, key)
	return nil
}

func (e *fakeWorkerEngine) UnloadModelWithTracing(modelID, version string, _ trace.Tracer) error {
	return e.UnloadModel(modelID, version)
}

func (e *fakeWorkerEngine) Predict(_ context.Context, modelID, version string, input interface{}) (*Prediction, error) {
	if _, err := e.GetModel(modelID, version); err != nil {
		return nil, err
	}
	if s, ok := input.(string); ok {
		switch s {
		case "crash":
			os.Exit(23)
		case "sleep":
			time.Sleep(400 * time.Millisecond)
		case "fail":
			return nil, errors.New("boom")
		}
	}
	return &Prediction{
		ModelID: modelID,
		Output:  input,
		Metadata: map[string]interface{}{
			"engine": "fake-worker",
		},
		Latency: 7,
	}, nil
}

func (e *fakeWorkerEngine) BatchPredict(ctx context.Context, modelID, version string, inputs []interface{}) ([]*Prediction, error) {
	out := make([]*Prediction, 0, len(inputs))
	for _, input := range inputs {
		p, err := e.Predict(ctx, modelID, version, input)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func (e *fakeWorkerEngine) GetModelInfo(modelID, version string) (*model.Model, error) {
	return e.GetModel(modelID, version)
}

func (e *fakeWorkerEngine) ListModels() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	keys := make([]string, 0, len(e.models))
	for key := range e.models {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func TestSubprocessWorkerHelper(t *testing.T) {
	if os.Getenv("GOEDGEINFER_TEST_MODEL_WORKER") != "1" {
		return
	}
	in := os.NewFile(workerFDPathIn, "test-worker-in")
	out := os.NewFile(workerFDPathOut, "test-worker-out")
	if err := RunSubprocessWorkerWithEngine(in, out, func() (Engine, error) {
		return newFakeWorkerEngine(), nil
	}); err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}

func newTestSubprocessEngine(t *testing.T) *SubprocessEngine {
	t.Helper()
	if !subprocessIsolationSupported {
		t.Skipf("subprocess model worker isolation is not supported on %s", runtime.GOOS)
	}
	e, err := NewSubprocessEngineWithCommand(os.Args[0], "-test.run=^TestSubprocessWorkerHelper$")
	if err != nil {
		t.Fatal(err)
	}
	e.env = []string{"GOEDGEINFER_TEST_MODEL_WORKER=1"}
	t.Cleanup(func() { _ = e.Close() })
	return e
}

func TestSubprocessEngine_RoundTrip(t *testing.T) {
	e := newTestSubprocessEngine(t)
	ctx := context.Background()
	m := &model.Model{ID: "m1", Version: "v1", Path: "fake.onnx", InputShape: []int{3}, OutputShape: []int{1}}
	if err := e.LoadModel(m); err != nil {
		t.Fatalf("LoadModel: %v", err)
	}
	if err := e.LoadModel(m); !errors.Is(err, model.ErrModelAlreadyExists) {
		t.Fatalf("duplicate LoadModel error = %v, want ErrModelAlreadyExists", err)
	}
	got, err := e.GetModel("m1", "v1")
	if err != nil {
		t.Fatalf("GetModel: %v", err)
	}
	if got.ID != "m1" || got.Version != "v1" || got.Path != "fake.onnx" {
		t.Fatalf("unexpected model: %+v", got)
	}
	list := e.ListModels()
	if len(list) != 1 || !strings.Contains(list[0], "m1") {
		t.Fatalf("ListModels = %v", list)
	}
	info, err := e.GetModelInfo("m1", "v1")
	if err != nil || info.ID != "m1" {
		t.Fatalf("GetModelInfo = (%v, %v)", info, err)
	}

	pred, err := e.Predict(ctx, "m1", "v1", []float32{1, 2, 3})
	if err != nil {
		t.Fatalf("Predict: %v", err)
	}
	out, ok := pred.Output.([]float32)
	if !ok || !reflect.DeepEqual(out, []float32{1, 2, 3}) {
		t.Fatalf("unexpected typed output %T %v", pred.Output, pred.Output)
	}
	named := map[string]interface{}{"x": []float64{1.5, 2.5}}
	pred2, err := e.Predict(ctx, "m1", "v1", named)
	if err != nil {
		t.Fatalf("Predict named: %v", err)
	}
	if !reflect.DeepEqual(pred2.Output, named) {
		t.Fatalf("unexpected named output %#v", pred2.Output)
	}

	batch, err := e.BatchPredict(ctx, "m1", "v1", []interface{}{"a", "b"})
	if err != nil || len(batch) != 2 || batch[1].Output != "b" {
		t.Fatalf("BatchPredict = (%v, %v)", batch, err)
	}

	if err := e.UnloadModel("m1", "v1"); err != nil {
		t.Fatalf("UnloadModel: %v", err)
	}
	if _, err := e.GetModel("m1", "v1"); !errors.Is(err, model.ErrModelNotFound) {
		t.Fatalf("GetModel after unload = %v, want ErrModelNotFound", err)
	}
	if _, err := e.Predict(ctx, "m1", "v1", "x"); !errors.Is(err, model.ErrModelNotFound) {
		t.Fatalf("Predict after unload = %v, want ErrModelNotFound", err)
	}
}

func TestSubprocessEngine_CrashIsolationAndRespawn(t *testing.T) {
	e := newTestSubprocessEngine(t)
	ctx := context.Background()
	m := &model.Model{ID: "m1", Path: "fake.onnx"}
	if err := e.LoadModel(m); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Predict(ctx, "m1", "", "crash"); err == nil {
		t.Fatal("expected error when worker crashes")
	}
	// Parent remains healthy; next call respawns a fresh worker (no models).
	if models := e.ListModels(); len(models) != 0 {
		t.Fatalf("fresh worker should have no models, got %v", models)
	}
	if err := e.LoadModel(m); err != nil {
		t.Fatalf("reload after crash: %v", err)
	}
	pred, err := e.Predict(ctx, "m1", "", "ok")
	if err != nil || pred.Output != "ok" {
		t.Fatalf("predict after respawn = (%v, %v)", pred, err)
	}
}

func TestSubprocessEngine_ApplicationErrors(t *testing.T) {
	e := newTestSubprocessEngine(t)
	if err := e.LoadModel(&model.Model{ID: "m1", Path: "fake.onnx"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Predict(context.Background(), "m1", "", "fail"); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("Predict error = %v, want boom", err)
	}
	if _, err := e.GetModel("missing", ""); !errors.Is(err, model.ErrModelNotFound) {
		t.Fatalf("GetModel missing = %v, want ErrModelNotFound", err)
	}
}

func TestSubprocessEngine_ContextCancelKeepsWorker(t *testing.T) {
	e := newTestSubprocessEngine(t)
	if err := e.LoadModel(&model.Model{ID: "m1", Path: "fake.onnx"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	if _, err := e.Predict(ctx, "m1", "", "sleep"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Predict timeout error = %v", err)
	}
	pred, err := e.Predict(context.Background(), "m1", "", "ok")
	if err != nil || pred.Output != "ok" {
		t.Fatalf("worker unusable after timeout: (%v, %v)", pred, err)
	}
}

func TestSubprocessEngine_ConcurrentRequests(t *testing.T) {
	e := newTestSubprocessEngine(t)
	if err := e.LoadModel(&model.Model{ID: "m1", Path: "fake.onnx"}); err != nil {
		t.Fatal(err)
	}
	const n = 8
	var wg sync.WaitGroup
	errCh := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			want := "value-" + string(rune('a'+i))
			pred, err := e.Predict(context.Background(), "m1", "", want)
			if err != nil {
				errCh <- err
				return
			}
			if pred.Output != want {
				errCh <- errors.New("response mismatch for " + want)
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
}

func TestSubprocessEngine_Close(t *testing.T) {
	e := newTestSubprocessEngine(t)
	if err := e.LoadModel(&model.Model{ID: "m1", Path: "fake.onnx"}); err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := e.Predict(context.Background(), "m1", "", "x"); err == nil {
		t.Fatal("expected error after Close")
	}
}

func TestSubprocessEngine_UnsupportedPlatform(t *testing.T) {
	if subprocessIsolationSupported {
		t.Skipf("subprocess model worker isolation is supported on %s", runtime.GOOS)
	}
	e, err := NewSubprocessEngineWithCommand(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	err = e.LoadModel(&model.Model{ID: "m1", Path: "fake.onnx"})
	if err == nil || !strings.Contains(err.Error(), "not supported") {
		t.Fatalf("LoadModel error = %v, want unsupported-platform error", err)
	}
}

func TestSubprocessEngine_StartFailure(t *testing.T) {
	e, err := NewSubprocessEngineWithCommand("/nonexistent/model-worker")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	if err := e.LoadModel(&model.Model{ID: "m1", Path: "fake.onnx"}); err == nil {
		t.Fatal("expected worker start error")
	}
}
