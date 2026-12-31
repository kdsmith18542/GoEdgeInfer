package security

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func signManifest(t *testing.T, priv *rsa.PrivateKey, data []byte) string {
	t.Helper()
	digest := sha256.Sum256(data)
	sig, err := rsa.SignPSS(rand.Reader, priv, crypto.SHA256, digest[:], &rsa.PSSOptions{
		SaltLength: rsa.PSSSaltLengthAuto,
		Hash:       crypto.SHA256,
	})
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(sig)
}

func writeManifestFixture(t *testing.T, manifestData []byte, priv *rsa.PrivateKey, files map[string]string) (dir, modelPath string) {
	t.Helper()
	dir = t.TempDir()
	for name, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, ManifestFilename), manifestData, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ManifestFilename+ManifestSignatureSuffix), []byte(signManifest(t, priv, manifestData)), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, filepath.Join(dir, "model.onnx")
}

func validManifestBytes(t *testing.T, content string) []byte {
	t.Helper()
	sum := sha256.Sum256([]byte(content))
	b, err := json.Marshal(ModelManifest{
		Version: 1,
		Files:   []ManifestFile{{Path: "model.onnx", SHA256: strings.ToUpper(hex.EncodeToString(sum[:]))}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParseModelManifest_Valid(t *testing.T) {
	raw := validManifestBytes(t, "payload")
	m, err := parseModelManifest(raw)
	if err != nil {
		t.Fatalf("parse valid manifest: %v", err)
	}
	if m.Version != 1 || len(m.Files) != 1 || m.Files[0].Path != "model.onnx" || len(m.Files[0].SHA256) != 64 {
		t.Fatalf("unexpected manifest: %+v", m)
	}
	if m.Files[0].SHA256 != strings.ToLower(m.Files[0].SHA256) {
		t.Fatalf("hash was not normalized lowercase: %q", m.Files[0].SHA256)
	}
}

func TestParseModelManifest_RejectsInvalid(t *testing.T) {
	validSum := strings.Repeat("a", 64)
	cases := map[string]string{
		"bad json":       `{`,
		"unknown field":  `{"version":1,"files":[{"path":"model.onnx","sha256":"` + validSum + `"}],"extra":true}`,
		"trailing data":  `{"version":1,"files":[{"path":"model.onnx","sha256":"` + validSum + `"}]} {}`,
		"bad version":    `{"version":2,"files":[{"path":"model.onnx","sha256":"` + validSum + `"}]}`,
		"no files":       `{"version":1,"files":[]}`,
		"traversal path": `{"version":1,"files":[{"path":"../evil.onnx","sha256":"` + validSum + `"}]}`,
		"absolute path":  `{"version":1,"files":[{"path":"/etc/passwd","sha256":"` + validSum + `"}]}`,
		"backslash path": `{"version":1,"files":[{"path":"sub\\model.onnx","sha256":"` + validSum + `"}]}`,
		"non canonical":  `{"version":1,"files":[{"path":"./model.onnx","sha256":"` + validSum + `"}]}`,
		"duplicate path": `{"version":1,"files":[{"path":"model.onnx","sha256":"` + validSum + `"},{"path":"model.onnx","sha256":"` + validSum + `"}]}`,
		"short hash":     `{"version":1,"files":[{"path":"model.onnx","sha256":"abcd"}]}`,
		"non-hex hash":   `{"version":1,"files":[{"path":"model.onnx","sha256":"` + strings.Repeat("z", 64) + `"}]}`,
	}
	for name, raw := range cases {
		if _, err := parseModelManifest([]byte(raw)); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestVerifyModelManifest_ChecksFileAndSignature(t *testing.T) {
	priv, pemPath := generateTestKeyPair(t)
	content := "model bytes"
	dir, modelPath := writeManifestFixture(t, validManifestBytes(t, content), priv, map[string]string{"model.onnx": content})
	v, err := NewModelVerifier(true, pemPath)
	if err != nil {
		t.Fatal(err)
	}
	m, err := v.VerifyModelManifest(dir, modelPath)
	if err != nil {
		t.Fatalf("valid manifest rejected: %v", err)
	}
	if m == nil || len(m.Files) != 1 {
		t.Fatalf("unexpected manifest: %+v", m)
	}

	// Tampering the model file must fail.
	if err := os.WriteFile(filepath.Join(dir, "model.onnx"), []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := v.VerifyModelManifest(dir, modelPath); err == nil {
		t.Fatal("expected checksum mismatch")
	}

	// Path outside the manifest directory must fail.
	outside := filepath.Join(filepath.Dir(dir), "outside.onnx")
	if _, err := v.VerifyModelManifest(dir, outside); err == nil {
		t.Fatal("expected outside path rejection")
	}
}

func TestVerifyModelManifest_TampersSignatureAndParse(t *testing.T) {
	priv, pemPath := generateTestKeyPair(t)
	content := "model bytes"
	dir, modelPath := writeManifestFixture(t, validManifestBytes(t, content), priv, map[string]string{"model.onnx": content})
	v, err := NewModelVerifier(true, pemPath)
	if err != nil {
		t.Fatal(err)
	}
	// Tamper manifest without re-signing.
	manifestPath := filepath.Join(dir, ManifestFilename)
	if err := os.WriteFile(manifestPath, append(validManifestBytes(t, content), '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := v.VerifyModelManifest(dir, modelPath); err == nil {
		t.Fatal("expected manifest signature failure after tampering")
	}

	// Signed but malformed manifest must fail parse.
	bad := []byte(`{"version":1,"files":[{"path":"../evil","sha256":"` + strings.Repeat("a", 64) + `"}]}`)
	dir2, modelPath2 := writeManifestFixture(t, bad, priv, map[string]string{"model.onnx": content})
	if _, err := v.VerifyModelManifest(dir2, modelPath2); err == nil {
		t.Fatal("expected signed malformed manifest rejection")
	}
}

func TestVerifyModelManifest_Disabled(t *testing.T) {
	v := &ModelVerifier{enabled: false}
	m, err := v.VerifyModelManifest("/nonexistent", "/nonexistent/model.onnx")
	if err != nil || m != nil {
		t.Fatalf("disabled manifest verify = (%v, %v), want (nil, nil)", m, err)
	}
}
