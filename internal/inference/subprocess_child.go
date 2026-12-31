package inference

import (
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"

	"github.com/kdsmith18542/GoEdgeInfer/internal/config"
	"github.com/kdsmith18542/GoEdgeInfer/internal/model"
	"github.com/kdsmith18542/GoEdgeInfer/pkg/logging"
)

type workerState struct {
	mu        sync.Mutex
	newEngine func() (Engine, error)
	engine    Engine
}

func (s *workerState) get(create bool) (Engine, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.engine == nil && create {
		eng, err := s.newEngine()
		if err != nil {
			return nil, err
		}
		s.engine = eng
	}
	return s.engine, nil
}

func (s *workerState) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.engine == nil {
		return
	}
	if closer, ok := s.engine.(interface{ Close() error }); ok {
		_ = closer.Close()
	}
	s.engine = nil
}

// RunSubprocessWorker serves engine requests over the provided streams. It is
// intended to be run in a dedicated child process (via main --model-worker).
func RunSubprocessWorker(in io.Reader, out io.Writer) error {
	return RunSubprocessWorkerWithEngine(in, out, func() (Engine, error) {
		return NewONNXRuntimeEngine()
	})
}

// RunSubprocessWorkerWithEngine is RunSubprocessWorker with an injectable
// engine factory (used by tests).
func RunSubprocessWorkerWithEngine(in io.Reader, out io.Writer, newEngine func() (Engine, error)) error {
	if logging.Logger != nil {
		logging.Logger.SetOutput(os.Stderr)
	}
	if err := hardenChildProcess(); err != nil {
		return fmt.Errorf("harden model worker: %w", err)
	}
	if newEngine == nil {
		return errors.New("model worker engine factory is required")
	}
	state := &workerState{newEngine: newEngine}
	defer state.close()

	dec := gob.NewDecoder(in)
	enc := gob.NewEncoder(out)
	var writeMu sync.Mutex
	var wg sync.WaitGroup
	for {
		var req workerRequest
		if err := dec.Decode(&req); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			wg.Wait()
			return fmt.Errorf("decode model worker request: %w", err)
		}
		wg.Add(1)
		go func(req workerRequest) {
			defer wg.Done()
			resp := handleWorkerRequest(state, &req)
			writeMu.Lock()
			_ = enc.Encode(resp)
			writeMu.Unlock()
		}(req)
	}
	wg.Wait()
	return nil
}

func handleWorkerRequest(state *workerState, req *workerRequest) (resp workerResponse) {
	resp.ID = req.ID
	defer func() {
		if r := recover(); r != nil {
			resp = workerResponse{ID: req.ID, Err: fmt.Sprintf("model worker panic: %v", r)}
		}
	}()
	setErr := func(err error) {
		if err != nil {
			resp.Err, resp.ErrCode = encodeWorkerError(err)
		}
	}
	switch req.Method {
	case "ping":
		return resp
	case "load_model":
		if req.Load == nil {
			setErr(errors.New("load_model requires load payload"))
			return resp
		}
		eng, err := state.get(true)
		if err != nil {
			setErr(err)
			return resp
		}
		m := &model.Model{
			ID:          req.Load.ID,
			Version:     req.Load.Version,
			Path:        req.Load.Path,
			InputShape:  append([]int(nil), req.Load.InputShape...),
			OutputShape: append([]int(nil), req.Load.OutputShape...),
			Metadata:    map[string]interface{}{},
		}
		if req.Load.VerifySignature && req.Load.Signature != nil {
			cfg := &config.Config{}
			cfg.SignatureVerification.Enabled = req.Load.Signature.Enabled
			cfg.SignatureVerification.RequireManifest = req.Load.Signature.RequireManifest
			cfg.SignatureVerification.PublicKeyPem = req.Load.Signature.PublicKeyPem
			m.Metadata["config"] = cfg
		}
		if req.Load.VerifySignature {
			setErr(eng.LoadModelWithTracing(m, nil))
		} else {
			setErr(eng.LoadModel(m))
		}
	case "unload_model":
		eng, err := state.get(false)
		if err != nil {
			setErr(err)
			return resp
		}
		if eng == nil {
			setErr(model.ErrModelNotFound)
			return resp
		}
		if req.VerifySignature {
			setErr(eng.UnloadModelWithTracing(req.ModelID, req.Version, nil))
		} else {
			setErr(eng.UnloadModel(req.ModelID, req.Version))
		}
	case "get_model":
		eng, err := state.get(false)
		if err != nil {
			setErr(err)
			return resp
		}
		if eng == nil {
			setErr(model.ErrModelNotFound)
			return resp
		}
		m, err := eng.GetModel(req.ModelID, req.Version)
		if err != nil {
			setErr(err)
			return resp
		}
		resp.Model = modelToWorkerInfo(m)
	case "get_model_info":
		eng, err := state.get(false)
		if err != nil {
			setErr(err)
			return resp
		}
		if eng == nil {
			setErr(model.ErrModelNotFound)
			return resp
		}
		m, err := eng.GetModelInfo(req.ModelID, req.Version)
		if err != nil {
			setErr(err)
			return resp
		}
		resp.Model = modelToWorkerInfo(m)
	case "list_models":
		eng, err := state.get(false)
		if err != nil {
			setErr(err)
			return resp
		}
		if eng != nil {
			resp.Models = eng.ListModels()
		}
		if resp.Models == nil {
			resp.Models = []string{}
		}
	case "predict":
		eng, err := state.get(false)
		if err != nil {
			setErr(err)
			return resp
		}
		if eng == nil {
			setErr(model.ErrModelNotFound)
			return resp
		}
		p, err := eng.Predict(context.Background(), req.ModelID, req.Version, req.Input)
		if err != nil {
			setErr(err)
			return resp
		}
		resp.Prediction = p
	case "batch_predict":
		eng, err := state.get(false)
		if err != nil {
			setErr(err)
			return resp
		}
		if eng == nil {
			setErr(model.ErrModelNotFound)
			return resp
		}
		preds, err := eng.BatchPredict(context.Background(), req.ModelID, req.Version, req.Inputs)
		if err != nil {
			setErr(err)
			return resp
		}
		resp.Predictions = preds
	default:
		setErr(fmt.Errorf("unknown model worker method %q", req.Method))
	}
	return resp
}
