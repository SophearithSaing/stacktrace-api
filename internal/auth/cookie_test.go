package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestRefreshCookie checks transport flags, lifetime, and deletion scope.
func TestRefreshCookie(t *testing.T) {
	for _, cfg := range []CookieConfig{
		{SameSite: http.SameSiteLaxMode},
		{Secure: true, SameSite: http.SameSiteNoneMode},
	} {
		handler := NewHandler(nil, cfg)
		rec := httptest.NewRecorder()
		handler.setRefreshCookie(rec, TokenResponse{RefreshToken: "private-token", RefreshExpiresIn: 3600})
		cookies := rec.Result().Cookies()
		if len(cookies) != 1 {
			t.Fatal("expected one refresh cookie")
		}
		cookie := cookies[0]
		if cookie.Name != "refresh_token" || cookie.Value != "private-token" ||
			!cookie.HttpOnly || cookie.Secure != cfg.Secure || cookie.SameSite != cfg.SameSite ||
			cookie.Path != "/api/v1/auth" || cookie.Domain != "" || cookie.MaxAge != 3600 ||
			!cookie.Expires.After(time.Now()) {
			t.Error("unexpected refresh cookie attributes")
		}
		rec = httptest.NewRecorder()
		handler.clearRefreshCookie(rec)
		deleted := rec.Result().Cookies()[0]
		if deleted.Name != cookie.Name || deleted.Path != cookie.Path || deleted.Domain != cookie.Domain ||
			deleted.Secure != cookie.Secure || deleted.SameSite != cookie.SameSite || !deleted.HttpOnly ||
			deleted.MaxAge != -1 || deleted.Value != "" || !deleted.Expires.Before(time.Now()) {
			t.Error("refresh cookie was not cleared with its original scope")
		}
	}
}

// TestRefreshMissingCookie checks the endpoint does not accept body credentials.
func TestRefreshMissingCookie(t *testing.T) {
	handler := NewHandler(nil, CookieConfig{SameSite: http.SameSiteLaxMode})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh",
		strings.NewReader(`{"refresh_token":"body-credentials-are-not-accepted"}`))
	handler.refresh(rec, req)
	if rec.Code != http.StatusUnauthorized || rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("expected a non-cacheable unauthorized response")
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || cookies[0].MaxAge != -1 {
		t.Error("expected the invalid cookie to be cleared")
	}
}
