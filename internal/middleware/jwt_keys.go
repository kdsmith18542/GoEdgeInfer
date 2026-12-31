package middleware

import (
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// MinJWTKeyBits is the minimum accepted RSA key size for RS256 JWT signing.
const MinJWTKeyBits = 2048

const (
	defaultJWKSTTL        = 5 * time.Minute
	defaultJWKSMinRefresh = 10 * time.Second
	maxJWKSBodyBytes      = 1 << 20
)

func parseRSAPublicKeyPEM(data []byte) (*rsa.PublicKey, error) {
	pub, err := jwt.ParseRSAPublicKeyFromPEM(data)
	if err != nil {
		return nil, err
	}
	if pub == nil || pub.N == nil || pub.N.BitLen() < MinJWTKeyBits {
		bits := 0
		if pub != nil && pub.N != nil {
			bits = pub.N.BitLen()
		}
		return nil, fmt.Errorf("RSA public key too small: %d bits (minimum %d)", bits, MinJWTKeyBits)
	}
	return pub, nil
}

// loadRSAPublicKey accepts either inline PEM or a path to a PEM file.
func loadRSAPublicKey(value string) (*rsa.PublicKey, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, errors.New("empty RSA public key")
	}
	data := []byte(value)
	if !strings.Contains(value, "-----BEGIN ") {
		fileData, err := os.ReadFile(value)
		if err != nil {
			return nil, fmt.Errorf("read JWT public key: %w", err)
		}
		data = fileData
	}
	return parseRSAPublicKeyPEM(data)
}

type jwksProvider struct {
	url        string
	client     *http.Client
	ttl        time.Duration
	minRefresh time.Duration
	now        func() time.Time

	refreshMu sync.Mutex
	mu        sync.RWMutex
	keys      map[string]*rsa.PublicKey
	fetched   time.Time
	hasKeys   bool
}

func newJWKSProvider(url string) *jwksProvider {
	return &jwksProvider{
		url:        strings.TrimSpace(url),
		client:     &http.Client{Timeout: 5 * time.Second},
		ttl:        defaultJWKSTTL,
		minRefresh: defaultJWKSMinRefresh,
		now:        time.Now,
	}
}

func (p *jwksProvider) keysFreshLocked() bool {
	return p.hasKeys && p.now().Sub(p.fetched) < p.ttl
}

func (p *jwksProvider) selectKeyLocked(kid string) *rsa.PublicKey {
	if kid != "" {
		return p.keys[kid]
	}
	if len(p.keys) == 1 {
		for _, key := range p.keys {
			return key
		}
	}
	return nil
}

func (p *jwksProvider) Key(kid string) (*rsa.PublicKey, error) {
	if p == nil || p.url == "" {
		return nil, errors.New("JWT JWKS URL is not configured")
	}
	p.mu.RLock()
	fresh := p.keysFreshLocked()
	fetched := p.fetched
	key := p.selectKeyLocked(kid)
	p.mu.RUnlock()
	if fresh && key != nil {
		return key, nil
	}
	if fresh && p.minRefresh > 0 && p.now().Sub(fetched) < p.minRefresh {
		return nil, errors.New("JWT signing key not found")
	}
	if err := p.refresh(); err != nil {
		return nil, err
	}
	p.mu.RLock()
	key = p.selectKeyLocked(kid)
	p.mu.RUnlock()
	if key == nil {
		return nil, errors.New("JWT signing key not found")
	}
	return key, nil
}

func (p *jwksProvider) refresh() error {
	p.refreshMu.Lock()
	defer p.refreshMu.Unlock()
	req, err := http.NewRequest(http.MethodGet, p.url, nil)
	if err != nil {
		return fmt.Errorf("build JWKS request: %w", err)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("fetch JWKS: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetch JWKS: unexpected HTTP status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxJWKSBodyBytes+1))
	if err != nil {
		return fmt.Errorf("read JWKS: %w", err)
	}
	if len(body) > maxJWKSBodyBytes {
		return fmt.Errorf("JWKS response exceeds %d bytes", maxJWKSBodyBytes)
	}
	keys, err := parseJWKS(body)
	if err != nil {
		return err
	}
	p.mu.Lock()
	p.keys = keys
	p.fetched = p.now()
	p.hasKeys = true
	p.mu.Unlock()
	return nil
}

type jwksDocument struct {
	Keys []jwkEntry `json:"keys"`
}

type jwkEntry struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
}

func parseJWKS(data []byte) (map[string]*rsa.PublicKey, error) {
	var doc jwksDocument
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse JWKS: %w", err)
	}
	if len(doc.Keys) == 0 {
		return nil, errors.New("JWKS contains no keys")
	}
	keys := make(map[string]*rsa.PublicKey)
	for i, entry := range doc.Keys {
		if entry.Kty != "RSA" {
			continue
		}
		if entry.Use != "" && entry.Use != "sig" {
			continue
		}
		if entry.Alg != "" && !strings.EqualFold(entry.Alg, "RS256") {
			continue
		}
		nBytes, err := base64.RawURLEncoding.DecodeString(entry.N)
		if err != nil || len(nBytes) == 0 {
			continue
		}
		eBytes, err := base64.RawURLEncoding.DecodeString(entry.E)
		if err != nil || len(eBytes) == 0 {
			continue
		}
		n := new(big.Int).SetBytes(nBytes)
		e := new(big.Int).SetBytes(eBytes)
		if n.BitLen() < MinJWTKeyBits || !e.IsInt64() || e.Int64() <= 0 || e.Int64() > int64(^uint(0)>>1) {
			continue
		}
		kid := entry.Kid
		if kid == "" {
			kid = fmt.Sprintf("#%d", i)
		}
		if _, dup := keys[kid]; dup {
			continue
		}
		keys[kid] = &rsa.PublicKey{N: n, E: int(e.Int64())}
	}
	if len(keys) == 0 {
		return nil, errors.New("JWKS contains no usable RS256 RSA keys")
	}
	return keys, nil
}
