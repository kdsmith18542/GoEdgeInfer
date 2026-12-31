package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kdsmith18542/GoEdgeInfer/internal/config"
	"github.com/kdsmith18542/GoEdgeInfer/internal/inference"
	"github.com/kdsmith18542/GoEdgeInfer/internal/model"
	"github.com/kdsmith18542/GoEdgeInfer/internal/persistence"
	"github.com/kdsmith18542/GoEdgeInfer/internal/processing"
	"github.com/kdsmith18542/GoEdgeInfer/internal/worker"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
	"go.uber.org/zap"
)

type dummyEngine struct{}

func (d *dummyEngine) Predict(ctx context.Context, modelID, version string, input interface{}) (*inference.Prediction, error) {
	return &inference.Prediction{ModelID: modelID, Output: input, Latency: 1}, nil
}
func (d *dummyEngine) LoadModel(m *model.Model) error                                 { return nil }
func (d *dummyEngine) LoadModelWithTracing(m *model.Model, tracer trace.Tracer) error { return nil }
func (d *dummyEngine) GetModel(modelID, version string) (*model.Model, error)         { return nil, nil }
func (d *dummyEngine) UnloadModel(modelID, version string) error                      { return nil }
func (d *dummyEngine) UnloadModelWithTracing(modelID, version string, tracer trace.Tracer) error {
	return nil
}
func (d *dummyEngine) BatchPredict(ctx context.Context, modelID, version string, inputs []interface{}) ([]*inference.Prediction, error) {
	preds := make([]*inference.Prediction, len(inputs))
	for i, input := range inputs {
		preds[i] = &inference.Prediction{ModelID: modelID, Output: input, Latency: 1}
	}
	return preds, nil
}
func (d *dummyEngine) GetModelInfo(modelID, version string) (*model.Model, error) { return nil, nil }
func (d *dummyEngine) ListModels() []string                                       { return []string{"test_model"} }

type mockModelManager struct {
	ListModelsFunc   func() []string
	GetModelInfoFunc func(modelID, version string) (interface{}, error)
	LoadModelFunc    func(ctx context.Context, modelID, version, path string) error
	UnloadModelFunc  func(ctx context.Context, modelID, version string) error
}

func (m *mockModelManager) ListModels() []string {
	if m.ListModelsFunc != nil {
		return m.ListModelsFunc()
	}
	return []string{"test_model"}
}
func (m *mockModelManager) GetModelInfo(modelID, version string) (interface{}, error) {
	if m.GetModelInfoFunc != nil {
		return m.GetModelInfoFunc(modelID, version)
	}
	return nil, nil
}
func (m *mockModelManager) LoadModel(ctx context.Context, modelID, version, path string) error {
	if m.LoadModelFunc != nil {
		return m.LoadModelFunc(ctx, modelID, version, path)
	}
	return nil
}
func (m *mockModelManager) UnloadModel(ctx context.Context, modelID, version string) error {
	if m.UnloadModelFunc != nil {
		return m.UnloadModelFunc(ctx, modelID, version)
	}
	return nil
}

func newTestAPI(engine inference.Engine, workerPool *worker.WorkerPool, pipeline *processing.Pipeline) *API {
	mockMgr := &mockModelManager{}
	apiInstance := NewAPI(engine, workerPool, mockMgr, noop.NewTracerProvider().Tracer("test"), zap.NewNop())
	apiInstance.pipeline = pipeline
	return apiInstance
}

func newReloadTestAPI(engine inference.Engine, workerPool *worker.WorkerPool, pipeline *processing.Pipeline) (*API, chan struct{}) {
	apiInstance := newTestAPI(engine, workerPool, pipeline)
	ch := make(chan struct{}, 1)
	apiInstance.SetReloadCh(ch)
	return apiInstance, ch
}

func TestAPI_Infer_PersistentQueue(t *testing.T) {
	_ = os.RemoveAll("./testdata/api_queue")
	queue, err := persistence.NewPersistentQueue("./testdata/api_queue")
	if err != nil {
		t.Fatalf("failed to create queue: %v", err)
	}
	defer func() { _ = queue.Close() }()

	engine := &dummyEngine{}
	pipeline := &processing.Pipeline{}
	workerPool := worker.NewWorkerPool(engine, 1, queue, pipeline, nil)
	apiInstance := newTestAPI(engine, workerPool, pipeline)

	r := gin.Default()
	SetupRoutes(r, apiInstance, "testkey", config.JWTConfig{}, zap.NewNop())

	// Prepare request
	input := []float32{1, 2, 3}
	reqBody := InferenceRequest{
		Input: input,
	}
	body, _ := json.Marshal(reqBody)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/infer/test_model", bytes.NewReader(body))
	req.Header.Set("X-API-Key", "testkey")
	w := httptest.NewRecorder()

	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", w.Code)
	}

	// Completed tasks are acknowledged and removed from the pending queue.
	deadline := time.Now().Add(2 * time.Second)
	for {
		recs, listErr := queue.ListTasks()
		if listErr != nil {
			t.Fatalf("list persistent tasks: %v", listErr)
		}
		if len(recs) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected completed task to be acknowledged, still pending: %d", len(recs))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAPI_ListModels(t *testing.T) {
	r := gin.Default()
	engine := &dummyEngine{}
	pipeline := &processing.Pipeline{}
	workerPool := worker.NewWorkerPool(engine, 1, nil, pipeline, nil)
	apiInstance := newTestAPI(engine, workerPool, pipeline)
	SetupRoutes(r, apiInstance, "testkey", config.JWTConfig{}, zap.NewNop())

	req := httptest.NewRequest(http.MethodGet, "/api/v1/models", nil)
	req.Header.Set("X-API-Key", "testkey")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", w.Code)
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if _, ok := resp["models"]; !ok {
		t.Fatalf("expected models key in response")
	}
}

func TestAPI_HealthCheck(t *testing.T) {
	r := gin.Default()
	engine := &dummyEngine{}
	pipeline := &processing.Pipeline{}
	workerPool := worker.NewWorkerPool(engine, 1, nil, pipeline, nil)
	apiInstance := newTestAPI(engine, workerPool, pipeline)
	SetupRoutes(r, apiInstance, "testkey", config.JWTConfig{}, zap.NewNop())

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", w.Code)
	}
}

func TestAPI_Predict_MissingAPIKey(t *testing.T) {
	r := gin.Default()
	engine := &dummyEngine{}
	pipeline := &processing.Pipeline{}
	workerPool := worker.NewWorkerPool(engine, 1, nil, pipeline, nil)
	apiInstance := newTestAPI(engine, workerPool, pipeline)
	SetupRoutes(r, apiInstance, "testkey", config.JWTConfig{}, zap.NewNop())

	input := []float32{1, 2, 3}
	reqBody := InferenceRequest{
		Input: input,
	}
	body, _ := json.Marshal(reqBody)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/infer/test_model", bytes.NewReader(body))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code == http.StatusOK {
		t.Fatalf("expected non-200 for missing API key, got %d", w.Code)
	}
}

func TestAPI_ReloadEndpoint(t *testing.T) {
	r := gin.Default()
	engine := &dummyEngine{}
	pipeline := &processing.Pipeline{}
	workerPool := worker.NewWorkerPool(engine, 1, nil, pipeline, nil)
	apiInstance, reloadCh := newReloadTestAPI(engine, workerPool, pipeline)
	SetupRoutes(r, apiInstance, "testkey", config.JWTConfig{}, zap.NewNop())

	req := httptest.NewRequest(http.MethodPost, "/api/v1/mgmt/system/reload", nil)
	req.Header.Set("X-API-Key", "testkey")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", w.Code)
	}
	select {
	case <-reloadCh:
	default:
		t.Fatal("reload signal was not sent")
	}
	_ = reloadCh
}

func TestAPI_UnloadModelEndpoint(t *testing.T) {
	r := gin.Default()
	engine := &dummyEngine{}
	pipeline := &processing.Pipeline{}
	workerPool := worker.NewWorkerPool(engine, 1, nil, pipeline, nil)
	apiInstance := newTestAPI(engine, workerPool, pipeline)
	SetupRoutes(r, apiInstance, "testkey", config.JWTConfig{}, zap.NewNop())

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/models/test_model", nil)
	req.Header.Set("X-API-Key", "testkey")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK && w.Code != http.StatusNotFound {
		t.Fatalf("expected 200 OK or 404 Not Found, got %d", w.Code)
	}
}

func TestAPI_Predict_InvalidInput(t *testing.T) {
	r := gin.Default()
	engine := &dummyEngine{}
	pipeline := &processing.Pipeline{}
	workerPool := worker.NewWorkerPool(engine, 1, nil, pipeline, nil)
	apiInstance := newTestAPI(engine, workerPool, pipeline)
	SetupRoutes(r, apiInstance, "testkey", config.JWTConfig{}, zap.NewNop())

	req := httptest.NewRequest(http.MethodPost, "/api/v1/infer/test_model", bytes.NewReader([]byte("notjson")))
	req.Header.Set("X-API-Key", "testkey")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code == http.StatusOK {
		t.Fatalf("expected error for invalid input, got %d", w.Code)
	}
}

func TestAPI_DoubleReloadReturns429WhilePending(t *testing.T) {
	r := gin.Default()
	engine := &dummyEngine{}
	pipeline := &processing.Pipeline{}
	workerPool := worker.NewWorkerPool(engine, 1, nil, pipeline, nil)
	apiInstance, _ := newReloadTestAPI(engine, workerPool, pipeline)
	SetupRoutes(r, apiInstance, "testkey", config.JWTConfig{}, zap.NewNop())

	req := httptest.NewRequest(http.MethodPost, "/api/v1/mgmt/system/reload", nil)
	req.Header.Set("X-API-Key", "testkey")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", w.Code)
	}
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req)
	if w2.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 while reload pending, got %d", w2.Code)
	}
}

func TestAPI_ReloadUnwired503(t *testing.T) {
	r := gin.Default()
	engine := &dummyEngine{}
	workerPool := worker.NewWorkerPool(engine, 1, nil, nil, nil)
	apiInstance := newTestAPI(engine, workerPool, nil)
	SetupRoutes(r, apiInstance, "testkey", config.JWTConfig{}, zap.NewNop())
	req := httptest.NewRequest(http.MethodPost, "/api/v1/mgmt/system/reload", nil)
	req.Header.Set("X-API-Key", "testkey")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when reload not wired, got %d", w.Code)
	}
}

func TestAPI_UnloadNonExistentModel(t *testing.T) {
	r := gin.Default()
	engine := &dummyEngine{}
	pipeline := &processing.Pipeline{}
	workerPool := worker.NewWorkerPool(engine, 1, nil, pipeline, nil)
	apiInstance := newTestAPI(engine, workerPool, pipeline)
	SetupRoutes(r, apiInstance, "testkey", config.JWTConfig{}, zap.NewNop())

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/models/doesnotexist", nil)
	req.Header.Set("X-API-Key", "testkey")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound && w.Code != http.StatusOK {
		t.Fatalf("expected 404 Not Found or 200 OK, got %d", w.Code)
	}
}

func TestAPI_Reload_MissingAPIKey(t *testing.T) {
	r := gin.Default()
	engine := &dummyEngine{}
	pipeline := &processing.Pipeline{}
	workerPool := worker.NewWorkerPool(engine, 1, nil, pipeline, nil)
	apiInstance, _ := newReloadTestAPI(engine, workerPool, pipeline)
	SetupRoutes(r, apiInstance, "testkey", config.JWTConfig{}, zap.NewNop())

	req := httptest.NewRequest(http.MethodPost, "/api/v1/mgmt/system/reload", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code == http.StatusOK {
		t.Fatalf("expected non-200 for missing API key, got %d", w.Code)
	}
}

func TestAPI_UnloadModel_MissingAPIKey(t *testing.T) {
	r := gin.Default()
	engine := &dummyEngine{}
	pipeline := &processing.Pipeline{}
	workerPool := worker.NewWorkerPool(engine, 1, nil, pipeline, nil)
	apiInstance := newTestAPI(engine, workerPool, pipeline)
	SetupRoutes(r, apiInstance, "testkey", config.JWTConfig{}, zap.NewNop())

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/models/test_model", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code == http.StatusOK {
		t.Fatalf("expected non-200 for missing API key, got %d", w.Code)
	}
}

func TestAPI_ListModels_MissingAPIKey(t *testing.T) {
	r := gin.Default()
	engine := &dummyEngine{}
	pipeline := &processing.Pipeline{}
	workerPool := worker.NewWorkerPool(engine, 1, nil, pipeline, nil)
	apiInstance := newTestAPI(engine, workerPool, pipeline)
	SetupRoutes(r, apiInstance, "testkey", config.JWTConfig{}, zap.NewNop())

	req := httptest.NewRequest(http.MethodGet, "/api/v1/models", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code == http.StatusOK {
		t.Fatalf("expected non-200 for missing API key, got %d", w.Code)
	}
}

type mockRemoteModelManager struct {
	ListRemoteModelsFunc       func(ctx context.Context, cfg *config.Config) ([]string, error)
	CleanupLocalModelCacheFunc func(cacheDir string, keepPaths map[string]struct{}) error
	DeleteModelFromS3Func      func(ctx context.Context, cfg *config.Config, objectKey string) error
	UploadModelToS3Func        func(ctx context.Context, cfg *config.Config, localPath, objectKey string) error
}

func (m *mockRemoteModelManager) ListRemoteModels(ctx context.Context, cfg *config.Config) ([]string, error) {
	return m.ListRemoteModelsFunc(ctx, cfg)
}
func (m *mockRemoteModelManager) CleanupLocalModelCache(cacheDir string, keepPaths map[string]struct{}) error {
	return m.CleanupLocalModelCacheFunc(cacheDir, keepPaths)
}
func (m *mockRemoteModelManager) DeleteModelFromS3(ctx context.Context, cfg *config.Config, objectKey string) error {
	return m.DeleteModelFromS3Func(ctx, cfg, objectKey)
}
func (m *mockRemoteModelManager) UploadModelToS3(ctx context.Context, cfg *config.Config, localPath, objectKey string) error {
	return m.UploadModelToS3Func(ctx, cfg, localPath, objectKey)
}

func TestAPI_ListRemoteModels_Error(t *testing.T) {
	r := gin.Default()
	engine := &dummyEngine{}
	pipeline := &processing.Pipeline{}
	workerPool := worker.NewWorkerPool(engine, 1, nil, pipeline, nil)
	mockMgr := &mockRemoteModelManager{
		ListRemoteModelsFunc: func(ctx context.Context, cfg *config.Config) ([]string, error) {
			return nil, errors.New("fail")
		},
	}
	apiInstance := newTestAPI(engine, workerPool, pipeline)
	apiInstance.remoteManager = mockMgr
	SetupRoutes(r, apiInstance, "testkey", config.JWTConfig{}, zap.NewNop())
	req := httptest.NewRequest(http.MethodGet, "/api/v1/mgmt/remote/models", nil)
	req.Header.Set("X-API-Key", "testkey")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusInternalServerError {
		t.Errorf("expected 500, got %d", w.Code)
	}
}

func TestAPI_CleanupModelCache_Success(t *testing.T) {
	r := gin.Default()
	engine := &dummyEngine{}
	pipeline := &processing.Pipeline{}
	workerPool := worker.NewWorkerPool(engine, 1, nil, pipeline, nil)
	mockMgr := &mockRemoteModelManager{
		CleanupLocalModelCacheFunc: func(cacheDir string, keepPaths map[string]struct{}) error { return nil },
	}
	apiInstance := newTestAPI(engine, workerPool, pipeline)
	apiInstance.remoteManager = mockMgr
	SetupRoutes(r, apiInstance, "testkey", config.JWTConfig{}, zap.NewNop())
	body := []byte(`{"cache_dir":"/tmp","keep":[]}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/mgmt/remote/cleanup", bytes.NewReader(body))
	req.Header.Set("X-API-Key", "testkey")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", w.Code)
	}
}

func TestAPI_DeleteRemoteModel_Error(t *testing.T) {
	r := gin.Default()
	engine := &dummyEngine{}
	pipeline := &processing.Pipeline{}
	workerPool := worker.NewWorkerPool(engine, 1, nil, pipeline, nil)
	mockMgr := &mockRemoteModelManager{
		DeleteModelFromS3Func: func(ctx context.Context, cfg *config.Config, objectKey string) error { return errors.New("fail") },
	}
	apiInstance := newTestAPI(engine, workerPool, pipeline)
	apiInstance.remoteManager = mockMgr
	SetupRoutes(r, apiInstance, "testkey", config.JWTConfig{}, zap.NewNop())
	body := []byte(`{"object_key":"foo"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/mgmt/remote/delete", bytes.NewReader(body))
	req.Header.Set("X-API-Key", "testkey")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusInternalServerError {
		t.Errorf("expected 500, got %d", w.Code)
	}
}

func TestAPI_UploadRemoteModel_Error(t *testing.T) {
	r := gin.Default()
	engine := &dummyEngine{}
	pipeline := &processing.Pipeline{}
	workerPool := worker.NewWorkerPool(engine, 1, nil, pipeline, nil)
	mockMgr := &mockRemoteModelManager{
		UploadModelToS3Func: func(ctx context.Context, cfg *config.Config, localPath, objectKey string) error {
			return errors.New("fail")
		},
	}
	apiInstance := newTestAPI(engine, workerPool, pipeline)
	apiInstance.remoteManager = mockMgr
	SetupRoutes(r, apiInstance, "testkey", config.JWTConfig{}, zap.NewNop())
	body := []byte(`{"local_path":"foo","object_key":"bar"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/mgmt/remote/upload", bytes.NewReader(body))
	req.Header.Set("X-API-Key", "testkey")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusInternalServerError {
		t.Errorf("expected 500, got %d", w.Code)
	}
}

// Add more management/edge case tests as needed for full coverage

type versionCaptureEngine struct {
	dummyEngine
	gotModelID string
	gotVersion string
}

func (e *versionCaptureEngine) UnloadModelWithTracing(modelID, version string, _ trace.Tracer) error {
	e.gotModelID = modelID
	e.gotVersion = version
	return nil
}

func TestAPI_UnloadModelVersionedUsesVersionParam(t *testing.T) {
	r := gin.Default()
	engine := &versionCaptureEngine{}
	pipeline := &processing.Pipeline{}
	workerPool := worker.NewWorkerPool(engine, 1, nil, pipeline, nil)
	apiInstance := newTestAPI(engine, workerPool, pipeline)
	SetupRoutes(r, apiInstance, "testkey", config.JWTConfig{}, zap.NewNop())

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/models/test_model/versions/v2", nil)
	req.Header.Set("X-API-Key", "testkey")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d %s", w.Code, w.Body.String())
	}
	if engine.gotModelID != "test_model" || engine.gotVersion != "v2" {
		t.Fatalf("UnloadModelWithTracing got (%q,%q), want (test_model,v2)", engine.gotModelID, engine.gotVersion)
	}
}

type batchInputCaptureEngine struct {
	dummyEngine
	got chan interface{}
}

func (e *batchInputCaptureEngine) Predict(ctx context.Context, modelID, version string, input interface{}) (*inference.Prediction, error) {
	e.got <- input
	return &inference.Prediction{ModelID: modelID, Output: input, Latency: 1}, nil
}

func TestAPI_BatchPredictPassesRawInputs(t *testing.T) {
	r := gin.Default()
	engine := &batchInputCaptureEngine{got: make(chan interface{}, 2)}
	workerPool := worker.NewWorkerPool(engine, 1, nil, nil, nil)
	apiInstance := newTestAPI(engine, workerPool, nil)
	SetupRoutes(r, apiInstance, "testkey", config.JWTConfig{}, zap.NewNop())

	body := `{"inputs":[[1,2],[3,4]]}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/infer/batch/test_model", bytes.NewReader([]byte(body)))
	req.Header.Set("X-API-Key", "testkey")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d %s", w.Code, w.Body.String())
	}
	for i := 0; i < 2; i++ {
		select {
		case input := <-engine.got:
			if _, isTask := input.(*worker.Task); isTask {
				t.Fatalf("engine received *worker.Task instead of raw input")
			}
			arr, ok := input.([]interface{})
			if !ok || len(arr) != 2 {
				t.Fatalf("unexpected batch input %T %v", input, input)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for batch input %d", i)
		}
	}
}
