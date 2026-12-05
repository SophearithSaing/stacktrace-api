package social

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"stacktrace-api/internal/auth"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

var postTokenConfig = auth.TokenConfig{
	Secret: "social-test-secret-at-least-32-bytes", Issuer: "test-api", Audience: "test-web",
	AccessLifetime: time.Minute, RefreshLifetime: time.Hour,
}

// postTestMux registers post routes with real authentication middleware.
func postTestMux(db *pgxpool.Pool) *http.ServeMux {
	mux := http.NewServeMux()
	authHandler := auth.NewHandler(auth.NewService(nil, postTokenConfig), auth.CookieConfig{})
	NewHandler(NewService(NewRepository(db))).RegisterRoutes(mux, authHandler.RequireAuth)
	return mux
}

// postTestToken signs a session JWT for the supplied test account.
func postTestToken(t *testing.T, accountID string) string {
	t.Helper()
	return testTokenWithRole(t, accountID, auth.RoleUser)
}

// testTokenWithRole signs a session JWT with the supplied role.
func testTokenWithRole(t *testing.T, accountID string, role auth.Role) string {
	t.Helper()
	now := time.Now()
	raw, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": accountID, "sid": uuid.NewString(), "jti": uuid.NewString(),
		"iss": postTokenConfig.Issuer, "aud": postTokenConfig.Audience,
		"token_type": "session", "role": role,
		"iat": now.Unix(), "exp": now.Add(time.Minute).Unix(),
	}).SignedString([]byte(postTokenConfig.Secret))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// postRequest serves a JSON request with optional Bearer credentials.
func postRequest(mux *http.ServeMux, method, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// TestPostRoutes checks authentication, method restrictions, and unknown routes.
func TestPostRoutes(t *testing.T) {
	mux := postTestMux(nil)
	for _, tt := range []struct {
		method string
		path   string
		status int
	}{
		{http.MethodPost, "/api/v1/posts", http.StatusUnauthorized},
		{http.MethodGet, "/api/v1/posts", http.StatusUnauthorized},
		{http.MethodGet, "/api/v1/posts/" + uuid.NewString(), http.StatusUnauthorized},
		{http.MethodPut, "/api/v1/posts", http.StatusMethodNotAllowed},
		{http.MethodPatch, "/api/v1/posts/" + uuid.NewString(), http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/v1/posts/" + uuid.NewString() + "/replies", http.StatusUnauthorized},
		{http.MethodPost, "/api/v1/posts/" + uuid.NewString() + "/replies", http.StatusUnauthorized},
		{http.MethodPut, "/api/v1/posts/" + uuid.NewString() + "/replies", http.StatusMethodNotAllowed},
		{http.MethodPut, "/api/v1/posts/" + uuid.NewString() + "/reactions/laugh", http.StatusUnauthorized},
		{http.MethodDelete, "/api/v1/posts/" + uuid.NewString() + "/reactions/laugh", http.StatusUnauthorized},
		{http.MethodGet, "/api/v1/posts/" + uuid.NewString() + "/reactions/laugh", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/v1/unknown", http.StatusNotFound},
	} {
		rec := postRequest(mux, tt.method, tt.path, "", "")
		if rec.Code != tt.status {
			t.Errorf("%s %s = %d, want %d", tt.method, tt.path, rec.Code, tt.status)
		}
		if rec.Code == http.StatusUnauthorized && rec.Header().Get("WWW-Authenticate") != "Bearer" {
			t.Error("missing Bearer challenge")
		}
	}
}

// TestReactionHandlerInvalidRequests checks invalid post IDs and reaction names on both routes.
func TestReactionHandlerInvalidRequests(t *testing.T) {
	mux := postTestMux(nil)
	token := postTestToken(t, uuid.NewString())
	invalidPaths := []string{"/api/v1/posts/invalid/reactions/like"}
	for _, reactionType := range []string{"  ", strings.Repeat("a", 33), "\x00", string([]byte{0xff})} {
		invalidPaths = append(invalidPaths, "/api/v1/posts/"+uuid.NewString()+"/reactions/"+url.PathEscape(reactionType))
	}
	for _, path := range invalidPaths {
		for _, method := range []string{http.MethodPut, http.MethodDelete} {
			rec := postRequest(mux, method, path, token, "")
			if rec.Code != http.StatusBadRequest {
				t.Errorf("%s %s = %d, want 400", method, path, rec.Code)
			}
		}
	}
}

// TestPostHandlerInvalidRequests checks malformed content, IDs, and pagination.
func TestPostHandlerInvalidRequests(t *testing.T) {
	mux := postTestMux(nil)
	token := postTestToken(t, uuid.NewString())
	for _, body := range []string{
		``, `{`, `[]`, `null`, `{}`, `{"body":42}`, `{"body":"Hello"} {}`,
		`{"body":"Hello","author_id":"forged"}`,
		`{"body":"Hello","parent_post_id":"forged"}`,
		`{"body":"Hello","root_post_id":"forged"}`,
		`{"body":"Hello","mentioned_account_ids":["bad"]}`,
		`{"body":"` + strings.Repeat("a", 128*1024) + `"}`,
		strings.Repeat(" ", 128*1024) + `{"body":"Hello"}`,
	} {
		for _, path := range []string{"/api/v1/posts", "/api/v1/posts/" + uuid.NewString() + "/replies"} {
			rec := postRequest(mux, http.MethodPost, path, token, body)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("invalid body for %s returned %d, want 400", path, rec.Code)
			}
		}
	}
	for _, path := range []string{
		"/api/v1/posts/invalid",
		"/api/v1/posts?limit=0",
		"/api/v1/posts?cursor=bad",
		"/api/v1/posts?limit=1&limit=2",
		"/api/v1/posts?cursor=a&cursor=b",
		"/api/v1/posts?limit=1;invalid",
		"/api/v1/posts/invalid/replies",
		"/api/v1/posts/" + uuid.NewString() + "/replies?limit=0",
		"/api/v1/posts/" + uuid.NewString() + "/replies?cursor=bad",
		"/api/v1/posts/" + uuid.NewString() + "/replies?limit=1&limit=2",
		"/api/v1/posts/" + uuid.NewString() + "/replies?cursor=a&cursor=b",
		"/api/v1/posts/" + uuid.NewString() + "/replies?limit=1;invalid",
	} {
		rec := postRequest(mux, http.MethodGet, path, token, "")
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s returned %d, want 400", path, rec.Code)
		}
	}
	rec := postRequest(mux, http.MethodPost, "/api/v1/posts/invalid/replies", token, `{"body":"Hello"}`)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("invalid reply parent returned %d, want 400", rec.Code)
	}
}

// decodePostResponse validates the status and headers before decoding JSON.
func decodePostResponse[T any](t *testing.T, rec *httptest.ResponseRecorder, status int) T {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d: %s", rec.Code, status, rec.Body.String())
	}
	if rec.Header().Get("Content-Type") != "application/json" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("missing JSON or no-store response headers")
	}
	var result T
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}
