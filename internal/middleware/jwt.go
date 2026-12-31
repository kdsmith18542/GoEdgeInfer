package middleware

import (
	"crypto/rsa"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
)

// JWTConfig holds the config for JWT validation.
type JWTConfig struct {
	Secret       string
	PublicKeyPem string // inline PEM or path to PEM file, for RS256
	JWKSURL      string // JWKS endpoint for RS256
	Algorithm    string // "HS256" or "RS256"
	Audience     string
	Issuer       string
	RequireRole  string // Optional: required role claim
	RequireScope string // Optional: required scope claim
}

// JWTMiddleware returns a Gin middleware that validates JWT tokens and claims.
func JWTMiddleware(cfg JWTConfig) gin.HandlerFunc {
	alg := strings.TrimSpace(cfg.Algorithm)
	var keyFunc jwt.Keyfunc
	var keyErr error
	switch alg {
	case "HS256":
		if cfg.Secret == "" {
			keyErr = fmt.Errorf("JWT HS256 requires a secret")
		} else {
			secret := []byte(cfg.Secret)
			keyFunc = func(token *jwt.Token) (interface{}, error) {
				if token.Method.Alg() != jwt.SigningMethodHS256.Alg() {
					return nil, fmt.Errorf("unexpected signing method %q", token.Method.Alg())
				}
				return secret, nil
			}
		}
	case "RS256":
		var staticKey *rsa.PublicKey
		var jwks *jwksProvider
		if strings.TrimSpace(cfg.JWKSURL) != "" {
			jwks = newJWKSProvider(cfg.JWKSURL)
		}
		if strings.TrimSpace(cfg.PublicKeyPem) != "" {
			key, err := loadRSAPublicKey(cfg.PublicKeyPem)
			if err != nil {
				keyErr = err
			} else {
				staticKey = key
			}
		}
		if keyErr == nil && staticKey == nil && jwks == nil {
			keyErr = fmt.Errorf("JWT RS256 requires public_key_pem or jwks_url")
		}
		if keyErr == nil {
			keyFunc = func(token *jwt.Token) (interface{}, error) {
				if token.Method.Alg() != jwt.SigningMethodRS256.Alg() {
					return nil, fmt.Errorf("unexpected signing method %q", token.Method.Alg())
				}
				if jwks != nil {
					kid, _ := token.Header["kid"].(string)
					return jwks.Key(kid)
				}
				return staticKey, nil
			}
		}
	default:
		keyErr = fmt.Errorf("unsupported JWT algorithm %q", cfg.Algorithm)
	}

	return func(c *gin.Context) {
		header := c.GetHeader("Authorization")
		if header == "" || !strings.HasPrefix(header, "Bearer ") {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "Missing or invalid Authorization header"})
			return
		}
		tokenString := strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
		if keyErr != nil || keyFunc == nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "JWT authentication unavailable"})
			return
		}
		token, err := jwt.Parse(tokenString, keyFunc, jwt.WithValidMethods([]string{alg}))
		if err != nil || !token.Valid {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "Invalid token"})
			return
		}
		claims, ok := token.Claims.(jwt.MapClaims)
		if !ok {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "Invalid token claims"})
			return
		}
		if cfg.Audience != "" {
			auds, err := claims.GetAudience()
			if err != nil || !containsString(auds, cfg.Audience) {
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "Invalid audience"})
				return
			}
		}
		if cfg.Issuer != "" {
			iss, err := claims.GetIssuer()
			if err != nil || iss != cfg.Issuer {
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "Invalid issuer"})
				return
			}
		}
		if cfg.RequireRole != "" && !claimContainsString(claims["role"], cfg.RequireRole) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "Missing or invalid role claim"})
			return
		}
		if cfg.RequireScope != "" && !claimHasScope(claims["scope"], cfg.RequireScope) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "Missing or invalid scope claim"})
			return
		}
		c.Set("jwt_claims", claims)
		c.Next()
	}
}

func containsString(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}

func claimContainsString(raw interface{}, want string) bool {
	switch v := raw.(type) {
	case string:
		return v == want
	case []interface{}:
		for _, item := range v {
			if s, ok := item.(string); ok && s == want {
				return true
			}
		}
	case []string:
		return containsString(v, want)
	}
	return false
}

func claimHasScope(raw interface{}, want string) bool {
	switch v := raw.(type) {
	case string:
		for _, scope := range strings.Fields(v) {
			if scope == want {
				return true
			}
		}
	case []interface{}:
		for _, item := range v {
			if s, ok := item.(string); ok && s == want {
				return true
			}
		}
	case []string:
		return containsString(v, want)
	}
	return false
}
