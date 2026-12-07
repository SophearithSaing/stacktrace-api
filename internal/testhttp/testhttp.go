// Package testhttp prepares authenticated requests for integration tests.
package testhttp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"stacktrace-api/internal/auth"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

var tokenConfig = auth.TokenConfig{
	Secret:          "agent-test-signing-key-at-least-32-bytes",
	Issuer:          "test-api",
	Audience:        "test-web",
	AccessLifetime:  time.Minute,
	RefreshLifetime: time.Hour,
}

// NewMux registers authentication routes and returns the handler for its middleware.
func NewMux(db *pgxpool.Pool) (*http.ServeMux, *auth.Handler) {
	mux := http.NewServeMux()
	handler := auth.NewHandler(auth.NewService(auth.NewRepository(db), tokenConfig), auth.CookieConfig{})
	handler.RegisterRoutes(mux)
	return mux, handler
}

// Account inserts an account for authenticated requests.
func Account(t *testing.T, db *pgxpool.Pool, role auth.Role) string {
	t.Helper()
	id := uuid.NewString()
	username := "account_" + id[:8]
	if _, err := db.Exec(
		t.Context(),
		`INSERT INTO accounts (id, username, display_name, password_hash, role) VALUES ($1, $2, 'Tester', 'test-hash', $3)`,
		id,
		username,
		role,
	); err != nil {
		t.Fatal(err)
	}
	return id
}

// SessionToken signs a session token with the supplied account ID and role.
func SessionToken(t *testing.T, accountID string, role auth.Role) string {
	t.Helper()
	now := time.Now()
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub":        accountID,
		"sid":        uuid.NewString(),
		"jti":        uuid.NewString(),
		"iss":        tokenConfig.Issuer,
		"aud":        tokenConfig.Audience,
		"token_type": "session",
		"role":       role,
		"iat":        now.Unix(),
		"exp":        now.Add(time.Minute).Unix(),
	}).SignedString([]byte(tokenConfig.Secret))
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// Request serves a JSON request with optional credentials and an idempotency key.
func Request(mux *http.ServeMux, method, path, token, key, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// Decode checks a test response status and decodes its body.
func Decode[T any](t *testing.T, rec *httptest.ResponseRecorder, status int) T {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d: %s", rec.Code, status, rec.Body)
	}
	var value T
	if err := json.Unmarshal(rec.Body.Bytes(), &value); err != nil {
		t.Fatal(err)
	}
	return value
}
