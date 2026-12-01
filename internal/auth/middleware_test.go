package auth_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"stacktrace-api/internal/auth"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

// TestRequireAuthHeaders checks malformed or cookie-only credentials never reach a handler.
func TestRequireAuthHeaders(t *testing.T) {
	handler := auth.NewHandler(nil, auth.CookieConfig{})
	for _, headers := range [][]string{
		nil,
		{""},
		{"Bearer"},
		{"Basic credentials"},
		{"Bearer token extra"},
		{"Bearer first", "Bearer second"},
	} {
		called := false
		protected := handler.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			called = true
		}))
		req := httptest.NewRequest(http.MethodGet, "/protected", nil)
		req.Header["Authorization"] = headers
		req.AddCookie(&http.Cookie{Name: "refresh_token", Value: "cookie-is-not-bearer-auth"})
		rec := httptest.NewRecorder()
		protected.ServeHTTP(rec, req)
		if called || rec.Code != http.StatusUnauthorized || rec.Header().Get("WWW-Authenticate") != "Bearer" {
			t.Errorf("headers %v: expected a Bearer challenge without invoking the handler", headers)
		}
	}
}

// TestRequireAuthTokens checks invalid JWTs are rejected without database access.
func TestRequireAuthTokens(t *testing.T) {
	cfg := auth.TokenConfig{
		Secret: "test-secret-that-is-at-least-32-bytes", Issuer: "test-api", Audience: "test-web",
		AccessLifetime: time.Minute, RefreshLifetime: time.Hour,
	}
	handler := auth.NewHandler(auth.NewService(nil, cfg), auth.CookieConfig{})
	now := time.Now().UTC().Truncate(time.Second)
	for _, tt := range []struct {
		name   string
		change func(jwt.MapClaims)
		secret string
		method jwt.SigningMethod
		raw    string
	}{
		{name: "refresh token", change: func(c jwt.MapClaims) { c["token_type"] = "refresh" }},
		{name: "expired", change: func(c jwt.MapClaims) { c["exp"] = now.Add(-time.Minute).Unix() }},
		{name: "future issued at", change: func(c jwt.MapClaims) { c["iat"] = now.Add(time.Minute).Unix() }},
		{name: "wrong issuer", change: func(c jwt.MapClaims) { c["iss"] = "other-api" }},
		{name: "wrong audience", change: func(c jwt.MapClaims) { c["aud"] = "other-web" }},
		{name: "missing expiry", change: func(c jwt.MapClaims) { delete(c, "exp") }},
		{name: "missing issued at", change: func(c jwt.MapClaims) { delete(c, "iat") }},
		{name: "invalid subject", change: func(c jwt.MapClaims) { c["sub"] = "invalid" }},
		{name: "invalid session", change: func(c jwt.MapClaims) { c["sid"] = "invalid" }},
		{name: "missing token id", change: func(c jwt.MapClaims) { delete(c, "jti") }},
		{name: "missing role", change: func(c jwt.MapClaims) { delete(c, "role") }},
		{name: "unknown role", change: func(c jwt.MapClaims) { c["role"] = "SUPERADMIN" }},
		{name: "wrong secret", secret: "wrong-secret"},
		{name: "wrong algorithm", method: jwt.SigningMethodHS384},
		{name: "malformed", raw: "not-a-jwt"},
		{name: "oversized", raw: strings.Repeat("a", 4097)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			raw := tt.raw
			if raw == "" {
				claims := jwt.MapClaims{
					"sub": uuid.NewString(), "sid": uuid.NewString(), "jti": uuid.NewString(),
					"iss": cfg.Issuer, "aud": cfg.Audience, "token_type": "session",
					"iat": now.Unix(), "exp": now.Add(time.Minute).Unix(), "role": "USER",
				}
				if tt.change != nil {
					tt.change(claims)
				}
				secret, method := cfg.Secret, jwt.SigningMethod(jwt.SigningMethodHS256)
				if tt.secret != "" {
					secret = tt.secret
				}
				if tt.method != nil {
					method = tt.method
				}
				var err error
				raw, err = jwt.NewWithClaims(method, claims).SignedString([]byte(secret))
				if err != nil {
					t.Fatal(err)
				}
			}
			protected := handler.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				t.Fatal("invalid token reached the protected handler")
			}))
			req := httptest.NewRequest(http.MethodGet, "/protected", nil)
			req.Header.Set("Authorization", "Bearer "+raw)
			rec := httptest.NewRecorder()
			protected.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized || rec.Header().Get("WWW-Authenticate") != "Bearer" ||
				rec.Header().Get("Cache-Control") != "no-store" || len(rec.Result().Cookies()) != 0 {
				t.Fatalf("unexpected authentication response: %d %s", rec.Code, rec.Body.String())
			}
			var body map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if body["code"] != "UNAUTHORIZED" || body["message"] != "authentication required" {
				t.Error("authentication failure exposed token details")
			}
		})
	}
}

// TestPrincipalFromContext checks requests without authentication have no principal.
func TestPrincipalFromContext(t *testing.T) {
	if _, ok := auth.PrincipalFromContext(context.Background()); ok {
		t.Error("unauthenticated context unexpectedly contains a principal")
	}
}

// TestRequireAuthInvalidConfig checks server misconfiguration is not reported as bad credentials.
func TestRequireAuthInvalidConfig(t *testing.T) {
	handler := auth.NewHandler(auth.NewService(nil, auth.TokenConfig{}), auth.CookieConfig{})
	protected := handler.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("misconfigured authentication reached the protected handler")
	}))
	req := httptest.NewRequest(http.MethodGet, "/protected", nil)
	req.Header.Set("Authorization", "Bearer token")
	rec := httptest.NewRecorder()
	protected.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError || rec.Header().Get("WWW-Authenticate") != "" {
		t.Errorf("expected a server error, got %d", rec.Code)
	}
}

// TestRequireAuthStateless checks signed identities work without a repository.
func TestRequireAuthStateless(t *testing.T) {
	cfg := auth.TokenConfig{
		Secret: "test-secret-that-is-at-least-32-bytes", Issuer: "test-api", Audience: "test-web",
		AccessLifetime: time.Minute, RefreshLifetime: time.Hour,
	}
	handler := auth.NewHandler(auth.NewService(nil, cfg), auth.CookieConfig{})
	now := time.Now().UTC().Truncate(time.Second)
	for _, role := range []auth.Role{auth.RoleUser, auth.RoleAdmin} {
		t.Run(string(role), func(t *testing.T) {
			accountID, sessionID := uuid.NewString(), uuid.NewString()
			claims := jwt.MapClaims{
				"sub": accountID, "sid": sessionID, "jti": uuid.NewString(),
				"iss": cfg.Issuer, "aud": cfg.Audience, "token_type": "session",
				"iat": now.Unix(), "exp": now.Add(time.Minute).Unix(), "role": role,
			}
			raw, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(cfg.Secret))
			if err != nil {
				t.Fatal(err)
			}
			type traceKey struct{}
			called := false
			protected := handler.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				principal, ok := auth.PrincipalFromContext(r.Context())
				if !ok || principal.AccountID != accountID || principal.SessionID != sessionID || principal.Role != role ||
					r.Context().Value(traceKey{}) != "trace-id" {
					t.Error("signed identity or existing context was not preserved")
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			req := httptest.NewRequest(http.MethodGet, "/protected", nil)
			req = req.WithContext(context.WithValue(t.Context(), traceKey{}, "trace-id"))
			req.Header.Set("Authorization", "bEaReR "+raw)
			rec := httptest.NewRecorder()
			protected.ServeHTTP(rec, req)
			if rec.Code != http.StatusNoContent || !called {
				t.Fatal("valid session JWT required database access")
			}
		})
	}
}

// TestRequireAuthRoleTampering checks changing an unsigned payload cannot elevate a role.
func TestRequireAuthRoleTampering(t *testing.T) {
	cfg := auth.TokenConfig{
		Secret:          "test-secret-that-is-at-least-32-bytes",
		Issuer:          "test-api",
		Audience:        "test-web",
		AccessLifetime:  time.Minute,
		RefreshLifetime: time.Hour,
	}
	now := time.Now().UTC().Truncate(time.Second)
	claims := jwt.MapClaims{
		"sub": uuid.NewString(), "sid": uuid.NewString(), "jti": uuid.NewString(),
		"iss": cfg.Issuer, "aud": cfg.Audience, "token_type": "session",
		"iat": now.Unix(), "exp": now.Add(time.Minute).Unix(), "role": "USER",
	}
	raw, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(cfg.Secret))
	if err != nil {
		t.Fatal(err)
	}
	claims["role"] = "ADMIN"
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(raw, ".")
	parts[1] = base64.RawURLEncoding.EncodeToString(payload)
	handler := auth.NewHandler(auth.NewService(nil, cfg), auth.CookieConfig{})
	protected := handler.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("tampered role reached the protected handler")
	}))
	req := httptest.NewRequest(http.MethodGet, "/protected", nil)
	req.Header.Set("Authorization", "Bearer "+strings.Join(parts, "."))
	rec := httptest.NewRecorder()
	protected.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("tampered JWT returned %d, want 401", rec.Code)
	}
}
