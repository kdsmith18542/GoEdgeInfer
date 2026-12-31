package model

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"github.com/kdsmith18542/GoEdgeInfer/internal/config"
	"github.com/kdsmith18542/GoEdgeInfer/internal/security"
)

func makeSignedFixture(t *testing.T, content []byte) (modelPath, sigPath string, cfg *config.Config) {
	t.Helper()
	dir := t.TempDir()
	priv, err := rsa.GenerateKey(rand.Reader, security.MinRSABits)
	if err != nil {
		t.Fatal(err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	pubPath := filepath.Join(dir, "public.pem")
	if err := os.WriteFile(pubPath, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	modelPath = filepath.Join(dir, "model.onnx")
	if err := os.WriteFile(modelPath, content, 0o600); err != nil {
		t.Fatal(err)
	}
	sigPath = modelPath + ".sig"
	signAndWrite := func(sum [32]byte, path string) {
		sig, err := rsa.SignPSS(rand.Reader, priv, crypto.SHA256, sum[:], &rsa.PSSOptions{
			SaltLength: rsa.PSSSaltLengthAuto,
			Hash:       crypto.SHA256,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(base64.StdEncoding.EncodeToString(sig)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	signAndWrite(sha256.Sum256(content), sigPath)
	cfg = &config.Config{}
	cfg.SignatureVerification.Enabled = true
	cfg.SignatureVerification.PublicKeyPem = pubPath
	return modelPath, sigPath, cfg
}

func TestModelManager_RSAVerificationSuccess(t *testing.T) {
	path, _, cfg := makeSignedFixture(t, []byte("signed model bytes"))
	mgr := NewModelManager()
	meta := map[string]interface{}{"config": cfg}
	m, err := mgr.LoadModel("signed", "v1", path, nil, nil, meta, nil)
	if err != nil {
		t.Fatalf("expected signed model to load: %v", err)
	}
	if m == nil {
		t.Fatal("nil model")
	}
	if _, ok := mgr.GetModel("signed", "v1"); !ok {
		t.Fatal("signed model not registered")
	}
}

func TestModelManager_BadSignatureDoesNotRegister(t *testing.T) {
	path, sigPath, cfg := makeSignedFixture(t, []byte("signed model bytes"))
	if err := os.WriteFile(sigPath, []byte("%%%%bad-signature%%%%"), 0o600); err != nil {
		t.Fatal(err)
	}
	mgr := NewModelManager()
	meta := map[string]interface{}{"config": cfg}
	if _, err := mgr.LoadModel("bad", "v1", path, nil, nil, meta, nil); err == nil {
		t.Fatal("expected bad signature to fail")
	}
	if _, ok := mgr.GetModel("bad", "v1"); ok {
		t.Fatal("failed-signature model must not be registered")
	}
}

func TestModelManager_RejectsPathTraversal(t *testing.T) {
	mgr := NewModelManager()
	if _, err := mgr.LoadModel("traverse", "v1", "../outside/model.onnx", nil, nil, nil, nil); err == nil {
		t.Fatal("expected traversal path to be rejected")
	}
	if _, ok := mgr.GetModel("traverse", "v1"); ok {
		t.Fatal("rejected path model must not be registered")
	}
}

func TestModelManager_MissingSignatureRejected(t *testing.T) {
	path, sigPath, cfg := makeSignedFixture(t, []byte("signed model bytes"))
	if err := os.Remove(sigPath); err != nil {
		t.Fatal(err)
	}
	mgr := NewModelManager()
	meta := map[string]interface{}{"config": cfg}
	if _, err := mgr.LoadModel("missing-sig", "v1", path, nil, nil, meta, nil); err == nil {
		t.Fatal("expected missing signature to fail")
	}
	if _, ok := mgr.GetModel("missing-sig", "v1"); ok {
		t.Fatal("model without signature must not be registered")
	}
}
