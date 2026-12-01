package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestRegisterRoutes checks auth routing and HTTP method restrictions.
func TestRegisterRoutes(t *testing.T) {
	mux := http.NewServeMux()
	NewHandler(NewService(nil, TokenConfig{}), CookieConfig{}).RegisterRoutes(mux)

	for _, tt := range []struct {
		method string
		path   string
		status int
	}{
		{http.MethodPost, "/api/v1/auth/register", http.StatusBadRequest},
		{http.MethodGet, "/api/v1/auth/register", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/v1/auth/login", http.StatusBadRequest},
		{http.MethodGet, "/api/v1/auth/login", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/v1/auth/refresh", http.StatusUnauthorized},
		{http.MethodGet, "/api/v1/auth/refresh", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/v1/auth/logout", http.StatusNoContent},
		{http.MethodGet, "/api/v1/auth/logout", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/v1/accounts/me", http.StatusUnauthorized},
		{http.MethodPost, "/api/v1/accounts/me", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/v1/auth/unknown", http.StatusNotFound},
	} {
		req := httptest.NewRequest(tt.method, tt.path, strings.NewReader("{}"))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != tt.status {
			t.Errorf("%s %s returned %d, want %d", tt.method, tt.path, rec.Code, tt.status)
		}
	}
}
