package middleware

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
)

func generateHS256Token(secret, aud, iss, role, scope string) string {
	claims := jwt.MapClaims{
		"aud":   aud,
		"iss":   iss,
		"role":  role,
		"scope": scope,
		"exp":   time.Now().Add(time.Hour).Unix(),
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	t, _ := token.SignedString([]byte(secret))
	return t
}

func TestJWTMiddleware_Basic(t *testing.T) {
	gin.SetMode(gin.TestMode)
	// Add JWT middleware test logic here
}

func TestJWTMiddleware_ValidToken(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	cfg := JWTConfig{Secret: "mysecret", Algorithm: "HS256", Audience: "aud1", Issuer: "iss1", RequireRole: "admin", RequireScope: "read"}
	r.Use(JWTMiddleware(cfg))
	r.GET("/test", func(c *gin.Context) { c.String(200, "ok") })

	token := generateHS256Token("mysecret", "aud1", "iss1", "admin", "read write")
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/test", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	r.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Errorf("expected 200, got %d", w.Code)
	}
}

func TestJWTMiddleware_MissingHeader(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(JWTMiddleware(JWTConfig{Secret: "mysecret", Algorithm: "HS256"}))
	r.GET("/test", func(c *gin.Context) { c.String(200, "ok") })
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/test", nil)
	r.ServeHTTP(w, req)
	if w.Code != 401 {
		t.Errorf("expected 401, got %d", w.Code)
	}
}

func TestJWTMiddleware_InvalidToken(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(JWTMiddleware(JWTConfig{Secret: "mysecret", Algorithm: "HS256"}))
	r.GET("/test", func(c *gin.Context) { c.String(200, "ok") })
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/test", nil)
	req.Header.Set("Authorization", "Bearer invalidtoken")
	r.ServeHTTP(w, req)
	if w.Code != 401 {
		t.Errorf("expected 401, got %d", w.Code)
	}
}

func TestJWTMiddleware_WrongAudience(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	cfg := JWTConfig{Secret: "mysecret", Algorithm: "HS256", Audience: "aud2"}
	r.Use(JWTMiddleware(cfg))
	r.GET("/test", func(c *gin.Context) { c.String(200, "ok") })

	token := generateHS256Token("mysecret", "aud1", "iss1", "admin", "read")
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/test", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	r.ServeHTTP(w, req)
	if w.Code != 401 {
		t.Errorf("expected 401 for wrong audience, got %d", w.Code)
	}
}

func TestJWTMiddleware_WrongIssuer(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	cfg := JWTConfig{Secret: "mysecret", Algorithm: "HS256", Issuer: "iss2"}
	r.Use(JWTMiddleware(cfg))
	r.GET("/test", func(c *gin.Context) { c.String(200, "ok") })

	token := generateHS256Token("mysecret", "aud1", "iss1", "admin", "read")
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/test", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	r.ServeHTTP(w, req)
	if w.Code != 401 {
		t.Errorf("expected 401 for wrong issuer, got %d", w.Code)
	}
}

func TestJWTMiddleware_WrongRole(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	cfg := JWTConfig{Secret: "mysecret", Algorithm: "HS256", RequireRole: "user"}
	r.Use(JWTMiddleware(cfg))
	r.GET("/test", func(c *gin.Context) { c.String(200, "ok") })

	token := generateHS256Token("mysecret", "aud1", "iss1", "admin", "read")
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/test", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	r.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Errorf("expected 403 for wrong role, got %d", w.Code)
	}
}

func TestJWTMiddleware_WrongScope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	cfg := JWTConfig{Secret: "mysecret", Algorithm: "HS256", RequireScope: "admin"}
	r.Use(JWTMiddleware(cfg))
	r.GET("/test", func(c *gin.Context) { c.String(200, "ok") })

	token := generateHS256Token("mysecret", "aud1", "iss1", "admin", "read")
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/test", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	r.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Errorf("expected 403 for wrong scope, got %d", w.Code)
	}
}

func TestJWTMiddleware_UnsupportedAlgorithm(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	cfg := JWTConfig{Secret: "mysecret", Algorithm: "none"}
	r.Use(JWTMiddleware(cfg))
	r.GET("/test", func(c *gin.Context) { c.String(200, "ok") })
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/test", nil)
	req.Header.Set("Authorization", "Bearer sometoken")
	r.ServeHTTP(w, req)
	if w.Code != 401 {
		t.Errorf("expected 401 for unsupported algorithm, got %d", w.Code)
	}
}

func generateTestRSAKey(t *testing.T, bits int) (*rsa.PrivateKey, string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, bits)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	return key, string(pemBytes)
}

func generateRS256Token(t *testing.T, key *rsa.PrivateKey, kid string, claims jwt.MapClaims) string {
	t.Helper()
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	if kid != "" {
		token.Header["kid"] = kid
	}
	signed, err := token.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func jwtRequest(t *testing.T, r *gin.Engine, token string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/test", nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	r.ServeHTTP(w, req)
	return w
}

func TestJWTMiddleware_RS256StaticPEMAndFile(t *testing.T) {
	gin.SetMode(gin.TestMode)
	key, pemText := generateTestRSAKey(t, MinJWTKeyBits)
	otherKey, _ := generateTestRSAKey(t, MinJWTKeyBits)
	claims := jwt.MapClaims{
		"aud": "aud1", "iss": "iss1", "role": "admin", "scope": "read write",
		"exp": time.Now().Add(time.Hour).Unix(),
	}
	validToken := generateRS256Token(t, key, "k1", claims)

	for name, keyConfig := range map[string]string{
		"inline": pemText,
	} {
		r := gin.New()
		r.Use(JWTMiddleware(JWTConfig{
			Algorithm: "RS256", PublicKeyPem: keyConfig,
			Audience: "aud1", Issuer: "iss1", RequireRole: "admin", RequireScope: "read",
		}))
		r.GET("/test", func(c *gin.Context) { c.String(200, "ok") })
		if w := jwtRequest(t, r, validToken); w.Code != 200 {
			t.Fatalf("%s: expected 200, got %d %s", name, w.Code, w.Body.String())
		}
		if w := jwtRequest(t, r, generateRS256Token(t, otherKey, "k1", claims)); w.Code != 401 {
			t.Fatalf("%s: wrong key token expected 401, got %d", name, w.Code)
		}
		if w := jwtRequest(t, r, generateHS256Token("mysecret", "aud1", "iss1", "admin", "read")); w.Code != 401 {
			t.Fatalf("%s: HS256 token expected 401, got %d", name, w.Code)
		}
	}

	keyPath := filepath.Join(t.TempDir(), "jwt.pem")
	if err := os.WriteFile(keyPath, []byte(pemText), 0o600); err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.Use(JWTMiddleware(JWTConfig{Algorithm: "RS256", PublicKeyPem: keyPath, Audience: "aud1", Issuer: "iss1"}))
	r.GET("/test", func(c *gin.Context) { c.String(200, "ok") })
	if w := jwtRequest(t, r, validToken); w.Code != 200 {
		t.Fatalf("file key expected 200, got %d", w.Code)
	}
}

func TestJWTMiddleware_RS256RejectsWeakOrMissingKey(t *testing.T) {
	gin.SetMode(gin.TestMode)
	weak, weakPEM := generateTestRSAKey(t, 1024)
	claims := jwt.MapClaims{"exp": time.Now().Add(time.Hour).Unix()}
	token := generateRS256Token(t, weak, "", claims)
	for name, cfg := range map[string]JWTConfig{
		"weak-key": {Algorithm: "RS256", PublicKeyPem: weakPEM},
		"no-key":   {Algorithm: "RS256"},
		"bad-pem":  {Algorithm: "RS256", PublicKeyPem: "not a pem"},
	} {
		r := gin.New()
		r.Use(JWTMiddleware(cfg))
		r.GET("/test", func(c *gin.Context) { c.String(200, "ok") })
		if w := jwtRequest(t, r, token); w.Code != 401 {
			t.Fatalf("%s: expected 401, got %d", name, w.Code)
		}
	}
	if _, err := parseRSAPublicKeyPEM([]byte(weakPEM)); err == nil {
		t.Fatal("expected weak RSA key rejection")
	}
}

func TestJWTMiddleware_ScopeExactAndAudienceArray(t *testing.T) {
	gin.SetMode(gin.TestMode)
	makeRouter := func(scope string) *gin.Engine {
		r := gin.New()
		r.Use(JWTMiddleware(JWTConfig{Secret: "s", Algorithm: "HS256", Audience: "aud1", RequireScope: scope}))
		r.GET("/test", func(c *gin.Context) { c.String(200, "ok") })
		return r
	}
	r := makeRouter("read")
	base := func(scope any) jwt.MapClaims {
		return jwt.MapClaims{
			"aud": []string{"other", "aud1"}, "exp": time.Now().Add(time.Hour).Unix(), "scope": scope,
		}
	}
	sign := func(claims jwt.MapClaims) string {
		tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
		s, err := tok.SignedString([]byte("s"))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if w := jwtRequest(t, makeRouter("read"), sign(base("write read"))); w.Code != 200 {
		t.Fatalf("space-delimited scope expected 200, got %d", w.Code)
	}
	if w := jwtRequest(t, r, sign(base("bread"))); w.Code != 403 {
		t.Fatalf("substring scope leak: expected 403, got %d", w.Code)
	}
	if w := jwtRequest(t, r, sign(base([]string{"write", "read"}))); w.Code != 200 {
		t.Fatalf("array scope expected 200, got %d", w.Code)
	}
	if w := jwtRequest(t, r, sign(base(123))); w.Code != 403 {
		t.Fatalf("non-string scope expected 403, got %d", w.Code)
	}
}

func jwksJSON(t *testing.T, entries map[string]*rsa.PublicKey) []byte {
	t.Helper()
	type entry struct {
		Kty string `json:"kty"`
		Kid string `json:"kid"`
		Use string `json:"use"`
		Alg string `json:"alg"`
		N   string `json:"n"`
		E   string `json:"e"`
	}
	var doc struct {
		Keys []entry `json:"keys"`
	}
	for kid, pub := range entries {
		doc.Keys = append(doc.Keys, entry{
			Kty: "RSA", Kid: kid, Use: "sig", Alg: "RS256",
			N: base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
			E: base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
		})
	}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestJWKSProvider_CacheAndRotation(t *testing.T) {
	key1, _ := generateTestRSAKey(t, MinJWTKeyBits)
	key2, _ := generateTestRSAKey(t, MinJWTKeyBits)
	var mu sync.Mutex
	body := jwksJSON(t, map[string]*rsa.PublicKey{"k1": &key1.PublicKey})
	fetches := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		fetches++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	p := newJWKSProvider(srv.URL)
	p.minRefresh = 0
	got, err := p.Key("k1")
	if err != nil || got.N.Cmp(key1.N) != 0 {
		t.Fatalf("Key(k1) = (%v, %v)", got, err)
	}
	if _, err := p.Key("k1"); err != nil {
		t.Fatalf("cached Key(k1): %v", err)
	}
	mu.Lock()
	if fetches != 1 {
		mu.Unlock()
		t.Fatalf("expected 1 cached fetch, got %d", fetches)
	}
	body = jwksJSON(t, map[string]*rsa.PublicKey{"k2": &key2.PublicKey})
	mu.Unlock()
	got2, err := p.Key("k2")
	if err != nil || got2.N.Cmp(key2.N) != 0 {
		t.Fatalf("rotated Key(k2) = (%v, %v)", got2, err)
	}
	if _, err := p.Key("unknown"); err == nil {
		t.Fatal("expected unknown kid error")
	}
}

func TestJWTMiddleware_RS256JWKS(t *testing.T) {
	gin.SetMode(gin.TestMode)
	key, _ := generateTestRSAKey(t, MinJWTKeyBits)
	other, _ := generateTestRSAKey(t, MinJWTKeyBits)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(jwksJSON(t, map[string]*rsa.PublicKey{"k1": &key.PublicKey}))
	}))
	defer srv.Close()
	r := gin.New()
	r.Use(JWTMiddleware(JWTConfig{Algorithm: "RS256", JWKSURL: srv.URL, Audience: "aud", Issuer: "iss"}))
	r.GET("/test", func(c *gin.Context) { c.String(200, "ok") })
	claims := jwt.MapClaims{"aud": "aud", "iss": "iss", "exp": time.Now().Add(time.Hour).Unix()}
	if w := jwtRequest(t, r, generateRS256Token(t, key, "k1", claims)); w.Code != 200 {
		t.Fatalf("valid JWKS token expected 200, got %d %s", w.Code, w.Body.String())
	}
	if w := jwtRequest(t, r, generateRS256Token(t, other, "k1", claims)); w.Code != 401 {
		t.Fatalf("wrong key JWKS token expected 401, got %d", w.Code)
	}
	if w := jwtRequest(t, r, generateRS256Token(t, key, "missing", claims)); w.Code != 401 {
		t.Fatalf("unknown kid expected 401, got %d", w.Code)
	}
}

func TestParseJWKS_RejectsUnusableSets(t *testing.T) {
	for name, body := range map[string]string{
		"bad json":    `{`,
		"empty":       `{"keys":[]}`,
		"ec key":      `{"keys":[{"kty":"EC","kid":"a"}]}`,
		"enc use":     `{"keys":[{"kty":"RSA","kid":"a","use":"enc"}]}`,
		"rs512 alg":   `{"keys":[{"kty":"RSA","kid":"a","alg":"RS512","n":"AQAB","e":"AQAB"}]}`,
		"bad base64":  `{"keys":[{"kty":"RSA","kid":"a","n":"***","e":"AQAB"}]}`,
		"too small n": `{"keys":[{"kty":"RSA","kid":"a","n":"AQAB","e":"AQAB"}]}`,
	} {
		if _, err := parseJWKS([]byte(body)); err == nil {
			t.Errorf("%s: expected rejection", name)
		}
	}
}
