package auth

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

// TestSignToken checks signatures and the claims that distinguish token types.
func TestSignToken(t *testing.T) {
	cfg := TokenConfig{
		Secret:   "test-secret-that-is-at-least-32-bytes",
		Issuer:   "test-api",
		Audience: "test-web",
	}
	service := NewService(nil, cfg)
	now := time.Now().UTC().Truncate(time.Second)
	for _, tokenType := range []string{"session", "refresh"} {
		t.Run(tokenType, func(t *testing.T) {
			principal := Principal{AccountID: "account-id", SessionID: "session-id", Role: RoleUser}
			raw, err := service.signToken(principal, "token-id", tokenType, now, now.Add(time.Minute))
			if err != nil {
				t.Fatal(err)
			}
			claims := &tokenClaims{}
			token, err := jwt.ParseWithClaims(raw, claims, func(token *jwt.Token) (any, error) {
				return []byte(cfg.Secret), nil
			}, jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer(cfg.Issuer),
				jwt.WithAudience(cfg.Audience), jwt.WithExpirationRequired())
			if err != nil || !token.Valid {
				t.Fatalf("token validation failed: %v", err)
			}
			if claims.Subject != "account-id" || claims.SessionID != "session-id" ||
				claims.ID != "token-id" || claims.TokenType != tokenType ||
				!claims.IssuedAt.Time.Equal(now) || !claims.ExpiresAt.Time.Equal(now.Add(time.Minute)) {
				t.Error("unexpected token claims")
			}
			if tokenType == "session" && claims.Role != RoleUser {
				t.Error("session token did not include the signed role")
			}
			if tokenType == "refresh" && claims.Role != "" {
				t.Error("refresh token should not contain a stale role")
			}
			if _, err := jwt.Parse(raw, func(token *jwt.Token) (any, error) {
				return []byte("wrong-secret"), nil
			}, jwt.WithValidMethods([]string{"HS256"})); err == nil {
				t.Error("token accepted with the wrong signing secret")
			}
		})
	}
}

// TestParseRefreshToken checks signature, purpose, scope, expiry, and required claims.
func TestParseRefreshToken(t *testing.T) {
	cfg := TokenConfig{
		Secret: "test-secret-that-is-at-least-32-bytes", Issuer: "test-api", Audience: "test-web",
		AccessLifetime: time.Minute, RefreshLifetime: time.Hour,
	}
	service := NewService(nil, cfg)
	now := time.Now().UTC().Truncate(time.Second)
	base := tokenClaims{
		SessionID: uuid.NewString(), TokenType: "refresh",
		RegisteredClaims: jwt.RegisteredClaims{
			Subject: uuid.NewString(), ID: uuid.NewString(), Issuer: cfg.Issuer,
			Audience: jwt.ClaimStrings{cfg.Audience},
			IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(now.Add(time.Hour)),
		},
	}
	for _, tt := range []struct {
		name   string
		change func(*tokenClaims)
		secret string
		method jwt.SigningMethod
		valid  bool
	}{
		{name: "valid", valid: true},
		{name: "session token", change: func(c *tokenClaims) { c.TokenType = "session" }},
		{name: "wrong issuer", change: func(c *tokenClaims) { c.Issuer = "other" }},
		{name: "wrong audience", change: func(c *tokenClaims) { c.Audience = jwt.ClaimStrings{"other"} }},
		{name: "missing expiry", change: func(c *tokenClaims) { c.ExpiresAt = nil }},
		{name: "missing issued at", change: func(c *tokenClaims) { c.IssuedAt = nil }},
		{name: "expired", change: func(c *tokenClaims) { c.ExpiresAt = jwt.NewNumericDate(now.Add(-time.Hour)) }},
		{name: "future issued at", change: func(c *tokenClaims) { c.IssuedAt = jwt.NewNumericDate(now.Add(time.Minute)) }},
		{name: "invalid subject", change: func(c *tokenClaims) { c.Subject = "not-a-uuid" }},
		{name: "invalid session", change: func(c *tokenClaims) { c.SessionID = "" }},
		{name: "missing token id", change: func(c *tokenClaims) { c.ID = "" }},
		{name: "wrong signature", secret: "wrong-secret"},
		{name: "wrong algorithm", method: jwt.SigningMethodHS384},
	} {
		t.Run(tt.name, func(t *testing.T) {
			claims := base
			if tt.change != nil {
				tt.change(&claims)
			}
			secret, method := cfg.Secret, jwt.SigningMethod(jwt.SigningMethodHS256)
			if tt.secret != "" {
				secret = tt.secret
			}
			if tt.method != nil {
				method = tt.method
			}
			raw, err := jwt.NewWithClaims(method, claims).SignedString([]byte(secret))
			if err != nil {
				t.Fatal(err)
			}
			got, err := service.parseRefreshToken(raw)
			if tt.valid {
				if err != nil || got.ID != base.ID {
					t.Fatalf("valid refresh rejected: %v", err)
				}
			} else if !errors.Is(err, ErrInvalidRefresh) {
				t.Errorf("expected invalid refresh, got %v", err)
			}
		})
	}
	for _, raw := range []string{"", "invalid.jwt", strings.Repeat("a", 4097)} {
		if _, err := service.parseRefreshToken(raw); !errors.Is(err, ErrInvalidRefresh) {
			t.Errorf("expected malformed token rejection, got %v", err)
		}
	}
}
