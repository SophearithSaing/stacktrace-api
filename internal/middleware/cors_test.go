package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"stacktrace-api/internal/middleware"
)

// TestCORS checks exact origins and credentialed preflight responses.
func TestCORS(t *testing.T) {
	const client = "http://localhost:4200"
	for _, tt := range []struct {
		origin    string
		preflight bool
		status    int
		called    bool
	}{
		{client, false, http.StatusOK, true},
		{"https://evil.example", false, http.StatusOK, true},
		{"", false, http.StatusOK, true},
		{client, true, http.StatusNoContent, false},
		{"https://evil.example", true, http.StatusForbidden, false},
	} {
		called := false
		handler := middleware.CORS(client, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			called = true
			w.WriteHeader(http.StatusOK)
		}))
		method := http.MethodPost
		if tt.preflight {
			method = http.MethodOptions
		}
		req := httptest.NewRequest(method, "/api/v1/auth/refresh", nil)
		req.Header.Set("Origin", tt.origin)
		if tt.preflight {
			req.Header.Set("Access-Control-Request-Method", "POST")
			req.Header.Set("Access-Control-Request-Headers", "Content-Type")
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tt.status || called != tt.called {
			t.Errorf("origin %q preflight %v: status=%d called=%v", tt.origin, tt.preflight, rec.Code, called)
		}
		if tt.origin == client {
			if rec.Header().Get("Access-Control-Allow-Origin") != client ||
				rec.Header().Get("Access-Control-Allow-Credentials") != "true" {
				t.Error("missing credentialed CORS headers")
			}
		} else if rec.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Error("untrusted origin received CORS permission")
		}
	}
}

// TestCORSWithCSRF checks browser cookie requests cannot bypass origin protection.
func TestCORSWithCSRF(t *testing.T) {
	const client = "http://localhost:4200"
	csrf := http.NewCrossOriginProtection()
	if err := csrf.AddTrustedOrigin(client); err != nil {
		t.Fatal(err)
	}
	handler := middleware.CORS(client, csrf.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})))
	for _, tt := range []struct {
		origin string
		site   string
		status int
	}{
		{client, "cross-site", http.StatusNoContent},
		{"https://evil.example", "cross-site", http.StatusForbidden},
		{"https://evil.example", "", http.StatusForbidden},
		{"", "cross-site", http.StatusForbidden},
		{"", "", http.StatusNoContent},
	} {
		req := httptest.NewRequest(http.MethodPost, "http://localhost:3000/api/v1/auth/refresh", nil)
		req.Header.Set("Origin", tt.origin)
		req.Header.Set("Sec-Fetch-Site", tt.site)
		req.AddCookie(&http.Cookie{Name: "refresh_token", Value: "private-token"})
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tt.status {
			t.Errorf("origin %q site %q: status=%d, want %d", tt.origin, tt.site, rec.Code, tt.status)
		}
	}
}
