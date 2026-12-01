package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestLogoutIntegration checks scoped revocation, concurrency, and transaction rollback.
func TestLogoutIntegration(t *testing.T) {
	db := testDatabase(t)
	cfg := TokenConfig{
		Secret:          "test-secret-that-is-at-least-32-bytes",
		Issuer:          "test-api",
		Audience:        "test-web",
		AccessLifetime:  15 * time.Minute,
		RefreshLifetime: 168 * time.Hour,
	}
	repo := NewRepository(db)
	service := NewService(repo, cfg)
	handler := NewHandler(service, CookieConfig{SameSite: http.SameSiteLaxMode})
	mux := http.NewServeMux()
	handler.RegisterRoutes(mux)
	if _, err := repo.createAccount(t.Context(), "alice", "Alice", hashPassword("a-long-password")); err != nil {
		t.Fatal(err)
	}
	login := func() TokenResponse {
		t.Helper()
		tokens, err := service.login(t.Context(), LoginPayload{Username: "alice", Password: "a-long-password"}, "", "")
		if err != nil {
			t.Fatal(err)
		}
		return tokens
	}
	request := func(path, raw string) *httptest.ResponseRecorder {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		req := httptest.NewRequest(http.MethodPost, path, nil).WithContext(ctx)
		req.AddCookie(&http.Cookie{Name: "refresh_token", Value: raw})
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	assertRevoked := func(raw string) {
		t.Helper()
		claims, err := service.parseRefreshToken(raw)
		if err != nil {
			t.Fatal(err)
		}
		var sessionRevoked, tokensRevoked bool
		if err := db.QueryRow(t.Context(), `
			SELECT s.revoked_at IS NOT NULL,
			       NOT EXISTS (SELECT 1 FROM refresh_tokens WHERE session_id = s.id AND revoked_at IS NULL)
			FROM auth_sessions s WHERE s.id = $1`, claims.SessionID).Scan(&sessionRevoked, &tokensRevoked); err != nil {
			t.Fatal(err)
		}
		if !sessionRevoked || !tokensRevoked {
			t.Fatal("logout did not revoke the session and its full refresh chain")
		}
	}
	assertLoggedOut := func(rec *httptest.ResponseRecorder) {
		t.Helper()
		cookies := rec.Result().Cookies()
		if rec.Code != http.StatusNoContent || rec.Body.Len() != 0 || len(cookies) != 1 ||
			cookies[0].MaxAge != -1 || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unexpected logout response: %d %s", rec.Code, rec.Body.String())
		}
	}

	t.Run("current session only and idempotence", func(t *testing.T) {
		first, other := login(), login()
		assertLoggedOut(request("/api/v1/auth/logout", first.RefreshToken))
		assertRevoked(first.RefreshToken)
		assertLoggedOut(request("/api/v1/auth/logout", first.RefreshToken))
		if _, err := service.refresh(t.Context(), first.RefreshToken); !errors.Is(err, ErrInvalidRefresh) {
			t.Error("logged-out session could refresh")
		}
		if _, err := service.refresh(t.Context(), other.RefreshToken); err != nil {
			t.Error("logout affected another login session")
		}
		if _, err := service.authenticate(first.SessionToken); err != nil {
			t.Error("logout unexpectedly invalidated an unexpired stateless session JWT")
		}
	})

	t.Run("rotated cookie revokes the full chain", func(t *testing.T) {
		initial := login()
		next, err := service.refresh(t.Context(), initial.RefreshToken)
		if err != nil {
			t.Fatal(err)
		}
		assertLoggedOut(request("/api/v1/auth/logout", initial.RefreshToken))
		assertRevoked(initial.RefreshToken)
		if _, err := service.refresh(t.Context(), next.RefreshToken); !errors.Is(err, ErrInvalidRefresh) {
			t.Error("successor token survived logout with a consumed ancestor")
		}
	})

	t.Run("signed but unregistered cookie does not revoke a session", func(t *testing.T) {
		initial := login()
		claims, err := service.parseRefreshToken(initial.RefreshToken)
		if err != nil {
			t.Fatal(err)
		}
		principal := Principal{
			AccountID: claims.Subject,
			SessionID: claims.SessionID,
		}
		now := time.Now().UTC().Truncate(time.Second)
		unregistered, err := service.signToken(principal, uuid.NewString(), "refresh", now, now.Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		assertLoggedOut(request("/api/v1/auth/logout", unregistered))
		if _, err := service.refresh(t.Context(), initial.RefreshToken); err != nil {
			t.Error("unregistered cookie revoked a legitimate session")
		}
	})

	t.Run("concurrent logout and refresh", func(t *testing.T) {
		initial := login()
		start := make(chan struct{})
		logoutResult, refreshResult := make(chan int, 1), make(chan int, 1)
		go func() {
			<-start
			logoutResult <- request("/api/v1/auth/logout", initial.RefreshToken).Code
		}()
		go func() {
			<-start
			refreshResult <- request("/api/v1/auth/refresh", initial.RefreshToken).Code
		}()
		close(start)
		logoutStatus, refreshStatus := <-logoutResult, <-refreshResult
		if logoutStatus != http.StatusNoContent ||
			(refreshStatus != http.StatusOK && refreshStatus != http.StatusUnauthorized) {
			t.Fatalf("unexpected concurrent results: logout=%d refresh=%d", logoutStatus, refreshStatus)
		}
		assertRevoked(initial.RefreshToken)
	})

	t.Run("revocation failure rolls back", func(t *testing.T) {
		initial := login()
		claims, err := service.parseRefreshToken(initial.RefreshToken)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(t.Context(), `
			ALTER TABLE refresh_tokens ADD CONSTRAINT test_reject_logout
			CHECK (revoked_at IS NULL) NOT VALID`); err != nil {
			t.Fatal(err)
		}
		rec := request("/api/v1/auth/logout", initial.RefreshToken)
		if _, err := db.Exec(t.Context(), "ALTER TABLE refresh_tokens DROP CONSTRAINT test_reject_logout"); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusInternalServerError || len(rec.Result().Cookies()) != 0 {
			t.Error("failed revocation cleared the cookie or reported success")
		}
		var revoked bool
		if err := db.QueryRow(t.Context(), "SELECT revoked_at IS NOT NULL FROM auth_sessions WHERE id = $1", claims.SessionID).Scan(&revoked); err != nil {
			t.Fatal(err)
		}
		if revoked {
			t.Fatal("session revocation did not roll back")
		}
		assertLoggedOut(request("/api/v1/auth/logout", initial.RefreshToken))
		assertRevoked(initial.RefreshToken)
	})

	initial := login()
	db.Close()
	rec := request("/api/v1/auth/logout", initial.RefreshToken)
	var failure map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &failure); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusInternalServerError || failure["message"] != "could not log out" ||
		len(rec.Result().Cookies()) != 0 {
		t.Error("database failure did not preserve the cookie and return a generic error")
	}
}
