package inference

import (
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kdsmith18542/GoEdgeInfer/internal/config"
	"github.com/kdsmith18542/GoEdgeInfer/internal/model"
	"go.opentelemetry.io/otel/trace"
)

const (
	workerFDPathIn  = 3
	workerFDPathOut = 4
)

// SubprocessEngine runs all model loading and inference in a separate model
// worker process and talks to it over private pipes using gob framing. The
// worker is spawned with --model-worker (or a configured command) and receives
// protocol pipes on file descriptors 3/4. A worker crash fails only the
// in-flight requests; the next call starts a fresh worker process. The engine
// is Unix-only: on Windows starting a worker returns an unsupported error.
type SubprocessEngine struct {
	command string
	args    []string
	env     []string

	mu     sync.Mutex
	closed bool
	worker *workerConn
}

// NewSubprocessEngine creates an engine that re-executes the current binary
// with --model-worker as the isolated model worker.
func NewSubprocessEngine() (*SubprocessEngine, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("resolve executable for model worker: %w", err)
	}
	return NewSubprocessEngineWithCommand(exe, "--model-worker")
}

// NewSubprocessEngineWithCommand creates a subprocess engine using a specific
// worker executable/arguments (the worker protocol is passed on fds 3/4).
func NewSubprocessEngineWithCommand(command string, args ...string) (*SubprocessEngine, error) {
	if strings.TrimSpace(command) == "" {
		return nil, errors.New("model worker command is required")
	}
	return &SubprocessEngine{
		command: command,
		args:    append([]string(nil), args...),
	}, nil
}

func (e *SubprocessEngine) loadModel(m *model.Model, verifySignature bool) error {
	if m == nil {
		return errors.New("model is nil")
	}
	load := &workerLoadRequest{
		ID:              m.ID,
		Version:         m.Version,
		Path:            m.Path,
		InputShape:      append([]int(nil), m.InputShape...),
		OutputShape:     append([]int(nil), m.OutputShape...),
		VerifySignature: verifySignature,
	}
	if verifySignature {
		cfg := config.AppConfig
		if m.Metadata != nil {
			if c, ok := m.Metadata["config"].(*config.Config); ok && c != nil {
				cfg = c
			}
		}
		if cfg != nil {
			load.Signature = &workerSignatureConfig{
				Enabled:         cfg.SignatureVerification.Enabled,
				RequireManifest: cfg.SignatureVerification.RequireManifest,
				PublicKeyPem:    cfg.SignatureVerification.PublicKeyPem,
			}
		}
	}
	_, err := e.do(context.Background(), &workerRequest{Method: "load_model", Load: load})
	return err
}

// LoadModel loads a model in the isolated worker.
func (e *SubprocessEngine) LoadModel(m *model.Model) error {
	return e.loadModel(m, false)
}

// LoadModelWithTracing loads and verifies a model in the isolated worker.
func (e *SubprocessEngine) LoadModelWithTracing(m *model.Model, _ trace.Tracer) error {
	return e.loadModel(m, true)
}

// UnloadModel unloads a model in the isolated worker.
func (e *SubprocessEngine) UnloadModel(modelID, version string) error {
	_, err := e.do(context.Background(), &workerRequest{
		Method: "unload_model", ModelID: modelID, Version: version,
	})
	return err
}

// UnloadModelWithTracing unloads a verified model in the isolated worker.
func (e *SubprocessEngine) UnloadModelWithTracing(modelID, version string, _ trace.Tracer) error {
	_, err := e.do(context.Background(), &workerRequest{
		Method: "unload_model", ModelID: modelID, Version: version, VerifySignature: true,
	})
	return err
}

// GetModel retrieves model metadata from the isolated worker.
func (e *SubprocessEngine) GetModel(modelID, version string) (*model.Model, error) {
	resp, err := e.do(context.Background(), &workerRequest{
		Method: "get_model", ModelID: modelID, Version: version,
	})
	if err != nil {
		return nil, err
	}
	if resp.Model == nil {
		return nil, model.ErrModelNotFound
	}
	return resp.Model.toModel(), nil
}

// GetModelInfo retrieves model metadata from the isolated worker.
func (e *SubprocessEngine) GetModelInfo(modelID, version string) (*model.Model, error) {
	resp, err := e.do(context.Background(), &workerRequest{
		Method: "get_model_info", ModelID: modelID, Version: version,
	})
	if err != nil {
		return nil, err
	}
	if resp.Model == nil {
		return nil, model.ErrModelNotFound
	}
	return resp.Model.toModel(), nil
}

// Predict runs inference in the isolated worker.
func (e *SubprocessEngine) Predict(ctx context.Context, modelID, version string, input interface{}) (*Prediction, error) {
	resp, err := e.do(ctx, &workerRequest{
		Method: "predict", ModelID: modelID, Version: version, Input: input,
	})
	if err != nil {
		return nil, err
	}
	if resp.Prediction == nil {
		return nil, errors.New("model worker returned an empty prediction")
	}
	return resp.Prediction, nil
}

// BatchPredict runs sequential batch inference in the isolated worker.
func (e *SubprocessEngine) BatchPredict(ctx context.Context, modelID, version string, inputs []interface{}) ([]*Prediction, error) {
	resp, err := e.do(ctx, &workerRequest{
		Method: "batch_predict", ModelID: modelID, Version: version, Inputs: inputs,
	})
	if err != nil {
		return nil, err
	}
	return resp.Predictions, nil
}

// ListModels returns loaded model keys from the isolated worker.
func (e *SubprocessEngine) ListModels() []string {
	resp, err := e.do(context.Background(), &workerRequest{Method: "list_models"})
	if err != nil {
		return []string{}
	}
	if resp.Models == nil {
		return []string{}
	}
	return resp.Models
}

// Close stops the model worker process and waits briefly for it to exit.
func (e *SubprocessEngine) Close() error {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil
	}
	e.closed = true
	w := e.worker
	e.worker = nil
	e.mu.Unlock()
	if w != nil {
		w.stop()
	}
	return nil
}

func (e *SubprocessEngine) do(ctx context.Context, req *workerRequest) (*workerResponse, error) {
	w, err := e.getWorker()
	if err != nil {
		return nil, err
	}
	resp, err := w.call(ctx, req)
	if err != nil {
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			e.discardWorker(w)
		}
		return nil, err
	}
	if werr := decodeWorkerError(resp); werr != nil {
		return nil, werr
	}
	return resp, nil
}

func (e *SubprocessEngine) getWorker() (*workerConn, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, errors.New("subprocess engine is closed")
	}
	if e.worker != nil && e.worker.alive() {
		return e.worker, nil
	}
	if e.worker != nil {
		old := e.worker
		e.worker = nil
		old.stop()
	}
	w, err := e.startWorker()
	if err != nil {
		return nil, err
	}
	e.worker = w
	return w, nil
}

func (e *SubprocessEngine) discardWorker(w *workerConn) {
	e.mu.Lock()
	if e.worker == w {
		e.worker = nil
	}
	e.mu.Unlock()
	w.stop()
}

func (e *SubprocessEngine) startWorker() (*workerConn, error) {
	if !subprocessIsolationSupported {
		return nil, fmt.Errorf("subprocess model worker isolation is not supported on %s", runtime.GOOS)
	}
	parentToChildR, parentToChildW, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("create worker request pipe: %w", err)
	}
	childToParentR, childToParentW, err := os.Pipe()
	if err != nil {
		_ = parentToChildR.Close()
		_ = parentToChildW.Close()
		return nil, fmt.Errorf("create worker response pipe: %w", err)
	}
	cmd := exec.Command(e.command, e.args...)
	cmd.Env = append(os.Environ(), e.env...)
	cmd.ExtraFiles = []*os.File{parentToChildR, childToParentW}
	cmd.Stdin = nil
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	configureChildProcess(cmd)
	if err := cmd.Start(); err != nil {
		_ = parentToChildR.Close()
		_ = parentToChildW.Close()
		_ = childToParentR.Close()
		_ = childToParentW.Close()
		return nil, fmt.Errorf("start model worker: %w", err)
	}
	_ = parentToChildR.Close()
	_ = childToParentW.Close()
	w := &workerConn{
		cmd:     cmd,
		write:   parentToChildW,
		read:    childToParentR,
		enc:     gob.NewEncoder(parentToChildW),
		dec:     gob.NewDecoder(childToParentR),
		pending: make(map[uint64]chan workerResponse),
		done:    make(chan struct{}),
	}
	go w.readLoop()
	pingCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := w.call(pingCtx, &workerRequest{Method: "ping"})
	if err == nil {
		err = decodeWorkerError(resp)
	}
	if err != nil {
		w.stop()
		return nil, fmt.Errorf("model worker handshake failed: %w", err)
	}
	return w, nil
}

type workerConn struct {
	cmd   *exec.Cmd
	write io.WriteCloser
	read  io.ReadCloser
	enc   *gob.Encoder
	dec   *gob.Decoder

	writeMu   sync.Mutex
	pendingMu sync.Mutex
	pending   map[uint64]chan workerResponse
	nextID    atomic.Uint64

	done     chan struct{}
	stopOnce sync.Once
	exitErr  error
}

func (w *workerConn) alive() bool {
	select {
	case <-w.done:
		return false
	default:
		return true
	}
}

func (w *workerConn) err() error {
	if w.exitErr != nil {
		return w.exitErr
	}
	return errors.New("model worker stopped")
}

func (w *workerConn) removePending(id uint64) {
	w.pendingMu.Lock()
	delete(w.pending, id)
	w.pendingMu.Unlock()
}

func (w *workerConn) readLoop() {
	var readErr error
	for {
		var resp workerResponse
		if err := w.dec.Decode(&resp); err != nil {
			readErr = err
			break
		}
		w.pendingMu.Lock()
		ch := w.pending[resp.ID]
		delete(w.pending, resp.ID)
		w.pendingMu.Unlock()
		if ch != nil {
			ch <- resp
		}
	}
	if w.cmd != nil {
		_ = w.cmd.Wait()
	}
	_ = w.write.Close()
	_ = w.read.Close()
	if errors.Is(readErr, io.EOF) {
		readErr = errors.New("model worker exited")
	}
	w.exitErr = fmt.Errorf("model worker unavailable: %w", readErr)
	w.pendingMu.Lock()
	for id, ch := range w.pending {
		delete(w.pending, id)
		ch <- workerResponse{ID: id, Err: "model worker process exited"}
	}
	w.pendingMu.Unlock()
	close(w.done)
}

func (w *workerConn) call(ctx context.Context, req *workerRequest) (*workerResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-w.done:
		return nil, w.err()
	default:
	}
	id := w.nextID.Add(1)
	reqCopy := *req
	reqCopy.ID = id
	ch := make(chan workerResponse, 1)
	w.pendingMu.Lock()
	select {
	case <-w.done:
		w.pendingMu.Unlock()
		return nil, w.err()
	default:
	}
	w.pending[id] = ch
	w.pendingMu.Unlock()

	w.writeMu.Lock()
	err := w.enc.Encode(&reqCopy)
	w.writeMu.Unlock()
	if err != nil {
		w.removePending(id)
		return nil, fmt.Errorf("write model worker request: %w", err)
	}
	select {
	case resp := <-ch:
		return &resp, nil
	case <-ctx.Done():
		w.removePending(id)
		return nil, ctx.Err()
	case <-w.done:
		select {
		case resp := <-ch:
			return &resp, nil
		default:
		}
		return nil, w.err()
	}
}

func (w *workerConn) stop() {
	w.stopOnce.Do(func() {
		_ = w.write.Close()
		terminateChild(w.cmd)
		select {
		case <-w.done:
		case <-time.After(3 * time.Second):
			_ = w.read.Close()
		}
	})
}

var _ Engine = (*SubprocessEngine)(nil)
