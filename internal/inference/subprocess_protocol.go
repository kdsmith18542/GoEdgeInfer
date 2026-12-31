package inference

import (
	"encoding/gob"
	"errors"
	"fmt"

	"github.com/kdsmith18542/GoEdgeInfer/internal/model"
)

func init() {
	for _, v := range []any{
		[]float32{}, []float64{}, []int8{}, []uint8{}, []int16{}, []uint16{},
		[]int32{}, []uint32{}, []int64{}, []uint64{}, []bool{},
		[][]float32{}, [][]float64{}, [][]int64{}, []int{}, [][]int{},
		[]interface{}{}, map[string]interface{}{},
	} {
		gob.Register(v)
	}
}

const (
	workerErrNotFound      = "not_found"
	workerErrAlreadyExists = "already_exists"
)

type workerLoadRequest struct {
	ID              string
	Version         string
	Path            string
	InputShape      []int
	OutputShape     []int
	VerifySignature bool
	Signature       *workerSignatureConfig
}

type workerSignatureConfig struct {
	Enabled         bool
	RequireManifest bool
	PublicKeyPem    string
}

type workerRequest struct {
	ID              uint64
	Method          string
	Load            *workerLoadRequest
	ModelID         string
	Version         string
	Input           any
	Inputs          []any
	VerifySignature bool
}

type workerModelInfo struct {
	ID          string
	Version     string
	Path        string
	InputShape  []int
	OutputShape []int
	SHA256      string
}

type workerResponse struct {
	ID          uint64
	Err         string
	ErrCode     string
	Model       *workerModelInfo
	Models      []string
	Prediction  *Prediction
	Predictions []*Prediction
}

func modelToWorkerInfo(m *model.Model) *workerModelInfo {
	if m == nil {
		return nil
	}
	info := &workerModelInfo{
		ID:          m.ID,
		Version:     m.Version,
		Path:        m.Path,
		InputShape:  append([]int(nil), m.InputShape...),
		OutputShape: append([]int(nil), m.OutputShape...),
	}
	if sha, ok := m.Metadata["sha256"].(string); ok {
		info.SHA256 = sha
	}
	return info
}

func (info *workerModelInfo) toModel() *model.Model {
	if info == nil {
		return nil
	}
	md := map[string]interface{}{}
	if info.SHA256 != "" {
		md["sha256"] = info.SHA256
	}
	return &model.Model{
		ID:          info.ID,
		Version:     info.Version,
		Path:        info.Path,
		InputShape:  append([]int(nil), info.InputShape...),
		OutputShape: append([]int(nil), info.OutputShape...),
		Metadata:    md,
	}
}

func encodeWorkerError(err error) (string, string) {
	if err == nil {
		return "", ""
	}
	switch {
	case errors.Is(err, model.ErrModelNotFound):
		return err.Error(), workerErrNotFound
	case errors.Is(err, model.ErrModelAlreadyExists):
		return err.Error(), workerErrAlreadyExists
	default:
		return err.Error(), ""
	}
}

func decodeWorkerError(resp *workerResponse) error {
	if resp == nil || resp.Err == "" {
		return nil
	}
	switch resp.ErrCode {
	case workerErrNotFound:
		return model.ErrModelNotFound
	case workerErrAlreadyExists:
		return model.ErrModelAlreadyExists
	default:
		return fmt.Errorf("%s", resp.Err)
	}
}
