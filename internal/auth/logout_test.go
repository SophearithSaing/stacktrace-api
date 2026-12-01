package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestLogoutWithoutCookie checks idempotent logout does not require a Bearer token.
func TestLogoutWithoutCookie(t *testing.T) {
	handler := NewHandler(nil, CookieConfig{SameSite: http.SameSiteLaxMode})
	for _, emptyCookie := range []bool{false, true} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout",
			strings.NewReader(`{"refresh_token":"body-credentials-are-ignored"}`))
		req.Header.Set("Authorization", "Bearer expired-session-token")
		if emptyCookie {
			req.AddCookie(&http.Cookie{Name: "refresh_token", Value: ""})
		}
		rec := httptest.NewRecorder()
		handler.logout(rec, req)
		if rec.Code != http.StatusNoContent || rec.Body.Len() != 0 ||
			rec.Header().Get("Cache-Control") != "no-store" {
			t.Error("expected an empty non-cacheable 204 response")
		}
		cookies := rec.Result().Cookies()
		if len(cookies) != 1 || cookies[0].Name != "refresh_token" || cookies[0].MaxAge != -1 ||
			cookies[0].Path != "/api/v1/auth" || !cookies[0].HttpOnly {
			t.Error("refresh cookie was not cleared")
		}
	}
}

// TestLogoutInvalidCookie checks invalid or expired credentials are cleared without a database.
func TestLogoutInvalidCookie(t *testing.T) {
	cfg := TokenConfig{
		Secret:          "test-secret-that-is-at-least-32-bytes",
		Issuer:          "test-api",
		Audience:        "test-web",
		AccessLifetime:  time.Minute,
		RefreshLifetime: time.Hour,
	}
	service := NewService(nil, cfg)
	handler := NewHandler(service, CookieConfig{Secure: true, SameSite: http.SameSiteNoneMode})
	now := time.Now().UTC().Truncate(time.Second)
	principal := Principal{
		AccountID: uuid.NewString(),
		SessionID: uuid.NewString(),
		Role:      RoleUser,
	}
	sessionToken, err := service.signToken(principal, uuid.NewString(), "session", now, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	expired, err := service.signToken(principal, uuid.NewString(), "refresh", now.Add(-time.Hour), now.Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"invalid-token", sessionToken, expired} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", nil)
		req.AddCookie(&http.Cookie{Name: "refresh_token", Value: raw})
		rec := httptest.NewRecorder()
		handler.logout(rec, req)
		if rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
			t.Error("invalid logout credentials should still return 204")
		}
		cookies := rec.Result().Cookies()
		if len(cookies) != 1 || cookies[0].MaxAge != -1 || !cookies[0].Secure || !cookies[0].HttpOnly ||
			cookies[0].SameSite != http.SameSiteNoneMode {
			t.Error("invalid production cookie was not cleared with its transport flags")
		}
	}
}
