package auth

import (
	"testing"
	"time"

	"stacktrace-api/internal/config"

	"github.com/golang-jwt/jwt/v5"
)

// TestSignToken checks signatures and the claims that distinguish token types.
func TestSignToken(t *testing.T) {
	cfg := config.Config{
		JWTSecret:   "test-secret-that-is-at-least-32-bytes",
		JWTIssuer:   "test-api",
		JWTAudience: "test-web",
	}
	service := NewService(nil, cfg)
	now := time.Now().UTC().Truncate(time.Second)
	for _, tokenType := range []string{"session", "refresh"} {
		t.Run(tokenType, func(t *testing.T) {
			raw, err := service.signToken("account-id", "session-id", "token-id", tokenType, now, now.Add(time.Minute))
			if err != nil {
				t.Fatal(err)
			}
			claims := &tokenClaims{}
			token, err := jwt.ParseWithClaims(raw, claims, func(token *jwt.Token) (any, error) {
				return []byte(cfg.JWTSecret), nil
			}, jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer(cfg.JWTIssuer),
				jwt.WithAudience(cfg.JWTAudience), jwt.WithExpirationRequired())
			if err != nil || !token.Valid {
				t.Fatalf("token validation failed: %v", err)
			}
			if claims.Subject != "account-id" || claims.SessionID != "session-id" ||
				claims.ID != "token-id" || claims.TokenType != tokenType ||
				!claims.IssuedAt.Time.Equal(now) || !claims.ExpiresAt.Time.Equal(now.Add(time.Minute)) {
				t.Error("unexpected token claims")
			}
			if _, err := jwt.Parse(raw, func(token *jwt.Token) (any, error) {
				return []byte("wrong-secret"), nil
			}, jwt.WithValidMethods([]string{"HS256"})); err == nil {
				t.Error("token accepted with the wrong signing secret")
			}
		})
	}
}
