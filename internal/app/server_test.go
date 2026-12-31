package app

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/kdsmith18542/GoEdgeInfer/internal/config"
	"github.com/kdsmith18542/GoEdgeInfer/internal/inference"
	"github.com/kdsmith18542/GoEdgeInfer/internal/model"
	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/otel/trace"
)

func TestNewServerWithConfig_BadPipeline(t *testing.T) {
	badCfg := &config.Config{
		Pipeline:       []map[string]interface{}{{"invalid": true}},
		ServerPort:     "0",
		WorkerPoolSize: 1,
		ModelPath:      "testdata/test_model.onnx",
	}
	// Use a temp dir for queue
	tmpDir, err := os.MkdirTemp("", "badger-test")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	_ = os.Setenv("GOEDGEINFER_QUEUE_PATH", tmpDir)
	defer func() { _ = os.Unsetenv("GOEDGEINFER_QUEUE_PATH") }()

	_, err = NewServerWithConfig(badCfg)
	if err == nil {
		t.Error("expected error for bad pipeline config, got nil")
	}
}

func TestNewServer_Ok(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "badger-test")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	_ = os.Setenv("GOEDGEINFER_QUEUE_PATH", tmpDir)
	defer func() { _ = os.Unsetenv("GOEDGEINFER_QUEUE_PATH") }()

	cfg := &config.Config{
		Pipeline:       []map[string]interface{}{},
		ServerPort:     "0",
		WorkerPoolSize: 1,
		ModelPath:      "testdata/test_model.onnx",
	}
	srv, err := NewServerWithConfig(cfg)
	if err != nil {
		t.Errorf("expected no error, got %v", err)
	}
	if srv != nil {
		t.Cleanup(func() {
			if srv.ShutdownFunc != nil {
				srv.ShutdownFunc()
			}
		})
	}
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatalf("gather metrics: %v", err)
	}
	want := map[string]bool{
		"goedgeinfer_cpu_usage_percent": false,
		"goedgeinfer_mem_usage_bytes":   false,
		"goedgeinfer_disk_usage_bytes":  false,
	}
	for _, family := range families {
		if _, ok := want[family.GetName()]; ok {
			want[family.GetName()] = true
		}
	}
	for name, found := range want {
		if !found {
			t.Errorf("expected system metric %s to be registered", name)
		}
	}
}

func randomPort() string {
	return fmt.Sprintf(":%d", 20000+rand.Intn(10000))
}

func TestNewServerWithConfig_TLSConfigError(t *testing.T) {
	cfg := &config.Config{
		Pipeline:       []map[string]interface{}{},
		ServerPort:     "0",
		WorkerPoolSize: 1,
		ModelPath:      "testdata/test_model.onnx",
		TLS: config.TLSConfig{
			Enabled:           true,
			CertFile:          "nonexistent.crt",
			KeyFile:           "nonexistent.key",
			RequireClientCert: true,
			ClientCA:          "nonexistent_ca.pem",
		},
	}
	tmpDir, err := os.MkdirTemp("", "badger-test")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	_ = os.Setenv("GOEDGEINFER_QUEUE_PATH", tmpDir)
	defer func() { _ = os.Unsetenv("GOEDGEINFER_QUEUE_PATH") }()
	_ = os.Setenv("GOEDGEINFER_GRPC_ADDR", randomPort())
	defer func() { _ = os.Unsetenv("GOEDGEINFER_GRPC_ADDR") }()

	_, err = NewServerWithConfig(cfg)
	if err == nil {
		t.Error("expected error for bad TLS config, got nil")
	}
}

func TestNewServerWithConfig_GRPCError(t *testing.T) {
	cfg := &config.Config{
		Pipeline:       []map[string]interface{}{},
		ServerPort:     "0",
		WorkerPoolSize: 1,
		ModelPath:      "testdata/test_model.onnx",
	}
	_ = os.Setenv("GOEDGEINFER_GRPC_ADDR", "invalid:port")
	defer func() { _ = os.Unsetenv("GOEDGEINFER_GRPC_ADDR") }()
	tmpDir, err := os.MkdirTemp("", "badger-test")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	_ = os.Setenv("GOEDGEINFER_QUEUE_PATH", tmpDir)
	defer func() { _ = os.Unsetenv("GOEDGEINFER_QUEUE_PATH") }()

	_, _ = NewServerWithConfig(cfg)
}

func TestServer_ReloadAndShutdown(t *testing.T) {
	cfg := &config.Config{
		Pipeline:       []map[string]interface{}{},
		ServerPort:     "0",
		WorkerPoolSize: 1,
		ModelPath:      "testdata/test_model.onnx",
	}
	tmpDir, err := os.MkdirTemp("", "badger-test")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	_ = os.Setenv("GOEDGEINFER_QUEUE_PATH", tmpDir)
	defer func() { _ = os.Unsetenv("GOEDGEINFER_QUEUE_PATH") }()
	_ = os.Setenv("GOEDGEINFER_GRPC_ADDR", randomPort())
	defer func() { _ = os.Unsetenv("GOEDGEINFER_GRPC_ADDR") }()

	srv, err := NewServerWithConfig(cfg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Simulate reload
	go func() {
		time.Sleep(100 * time.Millisecond)
		srv.ReloadCh <- struct{}{}
		time.Sleep(100 * time.Millisecond)
		srv.ShutdownCh <- syscall.SIGTERM
	}()
	srv.Start()
}

type listModelsFakeEngine struct {
	models []string
}

func (e *listModelsFakeEngine) LoadModel(m *model.Model) error { return nil }
func (e *listModelsFakeEngine) LoadModelWithTracing(m *model.Model, tracer trace.Tracer) error {
	return nil
}
func (e *listModelsFakeEngine) GetModel(modelID, version string) (*model.Model, error) {
	return nil, model.ErrModelNotFound
}
func (e *listModelsFakeEngine) UnloadModel(modelID, version string) error { return nil }
func (e *listModelsFakeEngine) UnloadModelWithTracing(modelID, version string, tracer trace.Tracer) error {
	return nil
}
func (e *listModelsFakeEngine) Predict(ctx context.Context, modelID, version string, input interface{}) (*inference.Prediction, error) {
	return nil, nil
}
func (e *listModelsFakeEngine) BatchPredict(ctx context.Context, modelID, version string, inputs []interface{}) ([]*inference.Prediction, error) {
	return nil, nil
}
func (e *listModelsFakeEngine) GetModelInfo(modelID, version string) (*model.Model, error) {
	return nil, model.ErrModelNotFound
}
func (e *listModelsFakeEngine) ListModels() []string { return e.models }

func TestDefaultModelManagerListModelsUsesEngine(t *testing.T) {
	eng := &listModelsFakeEngine{models: []string{"alpha:1", "beta"}}
	mgr := NewDefaultModelManager(eng)
	got := mgr.ListModels()
	if len(got) != 2 || got[0] != "alpha:1" || got[1] != "beta" {
		t.Fatalf("ListModels() = %v, want engine models", got)
	}
	empty := NewDefaultModelManager(nil)
	if got := empty.ListModels(); len(got) != 0 {
		t.Fatalf("ListModels() with nil engine = %v, want empty", got)
	}
}

func TestNewServerWithConfig_UnsupportedIsolation(t *testing.T) {
	cfg := &config.Config{
		Pipeline:       []map[string]interface{}{},
		ServerPort:     "0",
		WorkerPoolSize: 1,
		ModelPath:      "testdata/test_model.onnx",
	}
	cfg.ExecutionProvider.Isolation = "bogus"
	if _, err := NewServerWithConfig(cfg); err == nil {
		t.Fatal("expected unsupported execution_provider.isolation error")
	}
}

func TestNewServerWithConfig_UnsupportedQueueMode(t *testing.T) {
	cfg := &config.Config{
		Pipeline:       []map[string]interface{}{},
		ServerPort:     "0",
		WorkerPoolSize: 1,
		ModelPath:      "testdata/test_model.onnx",
	}
	cfg.Queue.Mode = "bogus"
	if _, err := NewServerWithConfig(cfg); err == nil {
		t.Fatal("expected unsupported queue.mode error")
	}
}

func TestNewServerWithConfig_DurableQueue(t *testing.T) {
	tmpDir := t.TempDir()
	_ = os.Setenv("GOEDGEINFER_QUEUE_PATH", tmpDir)
	defer func() { _ = os.Unsetenv("GOEDGEINFER_QUEUE_PATH") }()
	_ = os.Setenv("GOEDGEINFER_GRPC_ADDR", randomPort())
	defer func() { _ = os.Unsetenv("GOEDGEINFER_GRPC_ADDR") }()
	cfg := &config.Config{
		Pipeline:       []map[string]interface{}{},
		ServerPort:     "0",
		WorkerPoolSize: 1,
		ModelPath:      "testdata/test_model.onnx",
	}
	cfg.Queue.Mode = "durable"
	srv, err := NewServerWithConfig(cfg)
	if err != nil {
		t.Fatalf("durable queue server: %v", err)
	}
	defer srv.ShutdownFunc()
	entries, err := os.ReadDir(tmpDir)
	if err != nil || len(entries) == 0 {
		t.Fatalf("expected BadgerDB queue files in %s: entries=%d err=%v", tmpDir, len(entries), err)
	}
}
