package security

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	// ManifestFilename is the signed model-directory manifest file name.
	ManifestFilename = "manifest.json"
	// ManifestSignatureSuffix is appended to ManifestFilename for the
	// base64-encoded RSA-PSS signature over the raw manifest bytes.
	ManifestSignatureSuffix = ".sig"

	maxManifestBytes          = 1 << 20
	maxManifestSignatureBytes = 64 << 10
)

// ModelManifest describes a signed model directory. All paths are canonical
// relative slash-separated paths under the manifest directory.
type ModelManifest struct {
	Version int            `json:"version"`
	Files   []ManifestFile `json:"files"`
}

// ManifestFile pairs a relative file path with its lowercase hex SHA-256.
type ManifestFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// VerifyModelManifest verifies dir/manifest.json and dir/manifest.json.sig
// with the verifier's RSA public key, then verifies that modelPath is listed
// in the manifest and its SHA-256 matches. It fails closed on malformed,
// unlisted, or tampered manifests.
func (v *ModelVerifier) VerifyModelManifest(dir, modelPath string) (*ModelManifest, error) {
	if !v.enabled {
		return nil, nil
	}
	if v.publicKey == nil {
		return nil, errors.New("no public key loaded for signature verification")
	}
	if strings.Contains(dir, "..") || strings.ContainsRune(dir, 0) {
		return nil, errors.New("invalid manifest directory")
	}
	dir = filepath.Clean(dir)
	info, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("stat manifest directory: %w", err)
	}
	if !info.IsDir() {
		return nil, errors.New("manifest path is not a directory")
	}
	if strings.Contains(modelPath, "..") || strings.ContainsRune(modelPath, 0) {
		return nil, errors.New("invalid model path for manifest verification")
	}
	modelPath = filepath.Clean(modelPath)

	manifestPath := filepath.Join(dir, ManifestFilename)
	manifestBytes, err := readLimitedFile(manifestPath, maxManifestBytes)
	if err != nil {
		return nil, fmt.Errorf("read manifest: %w", err)
	}
	sigBytes, err := readLimitedFile(manifestPath+ManifestSignatureSuffix, maxManifestSignatureBytes)
	if err != nil {
		return nil, fmt.Errorf("read manifest signature: %w", err)
	}
	if err := v.VerifyBytes(manifestBytes, string(sigBytes)); err != nil {
		return nil, fmt.Errorf("manifest signature verification failed: %w", err)
	}
	manifest, err := parseModelManifest(manifestBytes)
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(dir, modelPath)
	if err != nil || rel == "." || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return nil, errors.New("model path is outside manifest directory")
	}
	relSlash := filepath.ToSlash(rel)
	expected := ""
	for _, f := range manifest.Files {
		if f.Path == relSlash {
			expected = f.SHA256
			break
		}
	}
	if expected == "" {
		return nil, fmt.Errorf("model file %q is not listed in manifest", relSlash)
	}
	if err := v.VerifyChecksum(modelPath, expected); err != nil {
		return nil, fmt.Errorf("manifest checksum verification failed: %w", err)
	}
	return manifest, nil
}

func readLimitedFile(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("file exceeds %d bytes", limit)
	}
	return data, nil
}

func parseModelManifest(data []byte) (*ModelManifest, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var m ModelManifest
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("parse manifest: %w", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, errors.New("parse manifest: trailing data")
	}
	if m.Version != 1 {
		return nil, fmt.Errorf("unsupported manifest version: %d", m.Version)
	}
	if len(m.Files) == 0 {
		return nil, errors.New("manifest lists no files")
	}
	seen := make(map[string]struct{}, len(m.Files))
	for i := range m.Files {
		p := m.Files[i].Path
		platformPath := filepath.FromSlash(p)
		clean := filepath.ToSlash(filepath.Clean(platformPath))
		if p == "" || clean == "." || clean != p || strings.ContainsRune(p, 0) ||
			strings.Contains(p, `\`) || filepath.IsAbs(platformPath) || !filepath.IsLocal(platformPath) {
			return nil, fmt.Errorf("manifest entry %d has invalid path %q", i, p)
		}
		if _, dup := seen[p]; dup {
			return nil, fmt.Errorf("manifest has duplicate path %q", p)
		}
		seen[p] = struct{}{}
		sum := strings.ToLower(strings.TrimSpace(m.Files[i].SHA256))
		if len(sum) != 64 {
			return nil, fmt.Errorf("manifest entry %q has invalid sha256", p)
		}
		if _, err := hex.DecodeString(sum); err != nil {
			return nil, fmt.Errorf("manifest entry %q has invalid sha256", p)
		}
		m.Files[i].SHA256 = sum
	}
	return &m, nil
}
