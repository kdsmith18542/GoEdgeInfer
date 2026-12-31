package model

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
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

func makeManifestFixture(t *testing.T, content []byte, manifestJSON []byte) (modelPath, dir, pubPath string) {
	t.Helper()
	dir = t.TempDir()
	priv, err := rsa.GenerateKey(rand.Reader, security.MinRSABits)
	if err != nil {
		t.Fatal(err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	pubPath = filepath.Join(dir, "public.pem")
	if err := os.WriteFile(pubPath, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	modelPath = filepath.Join(dir, "model.onnx")
	if err := os.WriteFile(modelPath, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if manifestJSON == nil {
		sum := sha256.Sum256(content)
		m := security.ModelManifest{
			Version: 1,
			Files:   []security.ManifestFile{{Path: "model.onnx", SHA256: hex.EncodeToString(sum[:])}},
		}
		manifestJSON, err = json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
	}
	manifestPath := filepath.Join(dir, security.ManifestFilename)
	if err := os.WriteFile(manifestPath, manifestJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(manifestJSON)
	sig, err := rsa.SignPSS(rand.Reader, priv, crypto.SHA256, sum[:], &rsa.PSSOptions{
		SaltLength: rsa.PSSSaltLengthAuto,
		Hash:       crypto.SHA256,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath+security.ManifestSignatureSuffix, []byte(base64.StdEncoding.EncodeToString(sig)), 0o600); err != nil {
		t.Fatal(err)
	}
	return modelPath, dir, pubPath
}

func manifestTestConfig(pubPath string) *config.Config {
	cfg := &config.Config{}
	cfg.SignatureVerification.Enabled = true
	cfg.SignatureVerification.PublicKeyPem = pubPath
	return cfg
}

func TestModelManager_ManifestVerificationSuccess(t *testing.T) {
	path, _, pubPath := makeManifestFixture(t, []byte("manifest model bytes"), nil)
	mgr := NewModelManager()
	meta := map[string]interface{}{"config": manifestTestConfig(pubPath)}
	if _, err := mgr.LoadModel("manifest-ok", "v1", path, nil, nil, meta, nil); err != nil {
		t.Fatalf("expected manifest-verified model to load: %v", err)
	}
	if _, ok := mgr.GetModel("manifest-ok", "v1"); !ok {
		t.Fatal("manifest-verified model not registered")
	}
}

func TestModelManager_ManifestTamperedModelRejected(t *testing.T) {
	path, _, pubPath := makeManifestFixture(t, []byte("manifest model bytes"), nil)
	if err := os.WriteFile(path, []byte("tampered model bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	mgr := NewModelManager()
	meta := map[string]interface{}{"config": manifestTestConfig(pubPath)}
	if _, err := mgr.LoadModel("manifest-tampered", "v1", path, nil, nil, meta, nil); err == nil {
		t.Fatal("expected tampered model file to fail")
	}
	if _, ok := mgr.GetModel("manifest-tampered", "v1"); ok {
		t.Fatal("tampered model must not register")
	}
}

func TestModelManager_ManifestTamperedManifestRejected(t *testing.T) {
	path, dir, pubPath := makeManifestFixture(t, []byte("manifest model bytes"), nil)
	manifestPath := filepath.Join(dir, security.ManifestFilename)
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, append(data, ' '), 0o600); err != nil {
		t.Fatal(err)
	}
	mgr := NewModelManager()
	meta := map[string]interface{}{"config": manifestTestConfig(pubPath)}
	if _, err := mgr.LoadModel("manifest-tamper", "v1", path, nil, nil, meta, nil); err == nil {
		t.Fatal("expected tampered manifest to fail")
	}
}

func TestModelManager_ManifestMissingModelEntryRejected(t *testing.T) {
	content := []byte("manifest model bytes")
	manifest := []byte(`{"version":1,"files":[{"path":"other.onnx","sha256":"` + strings.Repeat("a", 64) + `"}]}`)
	path, _, pubPath := makeManifestFixture(t, content, manifest)
	mgr := NewModelManager()
	meta := map[string]interface{}{"config": manifestTestConfig(pubPath)}
	if _, err := mgr.LoadModel("manifest-missing", "v1", path, nil, nil, meta, nil); err == nil {
		t.Fatal("expected unlisted model file to fail")
	}
}

func TestModelManager_RequireManifestRejectsLegacySig(t *testing.T) {
	path, _, cfg := makeSignedFixture(t, []byte("signed model bytes"))
	cfg.SignatureVerification.RequireManifest = true
	mgr := NewModelManager()
	meta := map[string]interface{}{"config": cfg}
	if _, err := mgr.LoadModel("require-manifest", "v1", path, nil, nil, meta, nil); err == nil {
		t.Fatal("expected missing required manifest to fail")
	}
	if _, ok := mgr.GetModel("require-manifest", "v1"); ok {
		t.Fatal("model without required manifest must not register")
	}
}
