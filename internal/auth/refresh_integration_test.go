package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestRefreshIntegration checks rotation, reuse detection, expiry, and transaction safety.
func TestRefreshIntegration(t *testing.T) {
	db := testDatabase(t)
	cfg := TokenConfig{
		Secret: "test-secret-that-is-at-least-32-bytes", Issuer: "test-api", Audience: "test-web",
		AccessLifetime: 15 * time.Minute, RefreshLifetime: 168 * time.Hour,
	}
	repo := NewRepository(db)
	service := NewService(repo, cfg)
	handler := NewHandler(service, CookieConfig{SameSite: http.SameSiteLaxMode})
	mux := http.NewServeMux()
	handler.RegisterRoutes(mux)
	account, err := repo.createAccount(t.Context(), "alice", "Alice", hashPassword("a-long-password"))
	if err != nil {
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
	refresh := func(raw string) *httptest.ResponseRecorder {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh", nil)
		req = req.WithContext(ctx)
		req.AddCookie(&http.Cookie{Name: "refresh_token", Value: raw})
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	claimsFor := func(raw string) *tokenClaims {
		t.Helper()
		claims, err := service.parseRefreshToken(raw)
		if err != nil {
			t.Fatal(err)
		}
		return claims
	}
	assertUnauthorized := func(rec *httptest.ResponseRecorder) {
		t.Helper()
		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusUnauthorized || body["code"] != "INVALID_REFRESH_TOKEN" ||
			rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unexpected refresh failure: %d %s", rec.Code, rec.Body.String())
		}
		cookies := rec.Result().Cookies()
		if len(cookies) != 1 || cookies[0].MaxAge != -1 {
			t.Fatal("invalid refresh cookie was not cleared")
		}
	}

	t.Run("rotation and replay", func(t *testing.T) {
		initial := login()
		old := claimsFor(initial.RefreshToken)
		rec := refresh(initial.RefreshToken)
		if rec.Code != http.StatusOK {
			t.Fatalf("refresh status = %d: %s", rec.Code, rec.Body.String())
		}
		var body TokenResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		cookies := rec.Result().Cookies()
		if len(cookies) != 1 || cookies[0].Value == initial.RefreshToken || !cookies[0].HttpOnly {
			t.Fatal("refresh cookie was not rotated")
		}
		if body.SessionToken == "" || body.SessionToken == initial.SessionToken || body.RefreshToken != "" ||
			strings.Contains(rec.Body.String(), "refresh_token") {
			t.Fatal("invalid session response or refresh token exposed to JavaScript")
		}
		next := claimsFor(cookies[0].Value)
		if next.SessionID != old.SessionID || next.ID == old.ID || next.Subject != account.ID ||
			next.ExpiresAt.After(old.ExpiresAt.Time) || body.RefreshExpiresIn > initial.RefreshExpiresIn {
			t.Fatal("rotation changed the session or extended its expiry")
		}
		var parent, storedHash string
		var consumed bool
		if err := db.QueryRow(t.Context(), `
			SELECT n.parent_token_id, n.token_hash, p.consumed_at IS NOT NULL
			FROM refresh_tokens n JOIN refresh_tokens p ON p.id = n.parent_token_id
			WHERE n.id = $1`, next.ID).Scan(&parent, &storedHash, &consumed); err != nil {
			t.Fatal(err)
		}
		if parent != old.ID || storedHash != hashToken(cookies[0].Value) || !consumed {
			t.Error("rotation records were not persisted correctly")
		}
		assertUnauthorized(refresh(initial.RefreshToken))
		var revoked, allRevoked bool
		if err := db.QueryRow(t.Context(), `
			SELECT s.revoked_at IS NOT NULL,
			       NOT EXISTS (SELECT 1 FROM refresh_tokens WHERE session_id = s.id AND revoked_at IS NULL)
			FROM auth_sessions s WHERE s.id = $1`, old.SessionID).Scan(&revoked, &allRevoked); err != nil {
			t.Fatal(err)
		}
		if !revoked || !allRevoked {
			t.Fatal("replay revocation was not committed")
		}
		assertUnauthorized(refresh(cookies[0].Value))
	})

	t.Run("concurrent reuse", func(t *testing.T) {
		initial := login()
		claims := claimsFor(initial.RefreshToken)
		start := make(chan struct{})
		results := make(chan int, 2)
		for range 2 {
			go func() {
				<-start
				results <- refresh(initial.RefreshToken).Code
			}()
		}
		close(start)
		first, second := <-results, <-results
		if !((first == http.StatusOK && second == http.StatusUnauthorized) ||
			(second == http.StatusOK && first == http.StatusUnauthorized)) {
			t.Fatalf("expected one rotation and one replay rejection, got %d and %d", first, second)
		}
		var revoked bool
		if err := db.QueryRow(t.Context(), "SELECT revoked_at IS NOT NULL FROM auth_sessions WHERE id = $1", claims.SessionID).Scan(&revoked); err != nil {
			t.Fatal(err)
		}
		if !revoked {
			t.Error("concurrent replay did not revoke the session")
		}
	})

	t.Run("replay racing with successor rotation", func(t *testing.T) {
		initial := login()
		claims := claimsFor(initial.RefreshToken)
		rec := refresh(initial.RefreshToken)
		if rec.Code != http.StatusOK {
			t.Fatalf("initial rotation failed: %s", rec.Body.String())
		}
		current := rec.Result().Cookies()[0].Value
		start := make(chan struct{})
		replayResult, currentResult := make(chan int, 1), make(chan int, 1)
		go func() {
			<-start
			replayResult <- refresh(initial.RefreshToken).Code
		}()
		go func() {
			<-start
			currentResult <- refresh(current).Code
		}()
		close(start)
		replayStatus, currentStatus := <-replayResult, <-currentResult
		if replayStatus != http.StatusUnauthorized ||
			(currentStatus != http.StatusOK && currentStatus != http.StatusUnauthorized) {
			t.Fatalf("unexpected concurrent results: replay=%d current=%d", replayStatus, currentStatus)
		}
		var revoked bool
		if err := db.QueryRow(t.Context(), "SELECT revoked_at IS NOT NULL FROM auth_sessions WHERE id = $1", claims.SessionID).Scan(&revoked); err != nil {
			t.Fatal(err)
		}
		if !revoked {
			t.Error("concurrent replay did not revoke the session")
		}
	})

	for _, tt := range []struct {
		name      string
		sql       string
		sessionID bool
	}{
		{"revoked session", "UPDATE auth_sessions SET revoked_at = now() WHERE id = $1", true},
		{"expired session", "UPDATE auth_sessions SET created_at = now() - interval '2 hours', expires_at = now() - interval '1 hour' WHERE id = $1", true},
		{"revoked refresh", "UPDATE refresh_tokens SET revoked_at = now() WHERE id = $1", false},
		{"expired refresh", "UPDATE refresh_tokens SET issued_at = now() - interval '2 hours', expires_at = now() - interval '1 hour' WHERE id = $1", false},
		{"hash mismatch", "UPDATE refresh_tokens SET token_hash = 'mismatch' WHERE id = $1", false},
		{"missing refresh", "DELETE FROM refresh_tokens WHERE id = $1", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			initial := login()
			claims := claimsFor(initial.RefreshToken)
			id := claims.ID
			if tt.sessionID {
				id = claims.SessionID
			}
			if _, err := db.Exec(t.Context(), tt.sql, id); err != nil {
				t.Fatal(err)
			}
			assertUnauthorized(refresh(initial.RefreshToken))
		})
	}

	t.Run("session JWT is not a refresh token", func(t *testing.T) {
		initial := login()
		assertUnauthorized(refresh(initial.SessionToken))
	})

	t.Run("session expiry cap", func(t *testing.T) {
		initial := login()
		claims := claimsFor(initial.RefreshToken)
		deadline := time.Now().UTC().Add(5 * time.Minute).Truncate(time.Second)
		if _, err := db.Exec(t.Context(), "UPDATE auth_sessions SET expires_at = $2 WHERE id = $1", claims.SessionID, deadline); err != nil {
			t.Fatal(err)
		}
		rec := refresh(initial.RefreshToken)
		if rec.Code != http.StatusOK {
			t.Fatalf("refresh failed: %s", rec.Body.String())
		}
		next := claimsFor(rec.Result().Cookies()[0].Value)
		if !next.ExpiresAt.Equal(deadline) {
			t.Error("rotation exceeded the absolute session expiry")
		}
	})

	t.Run("insert failure rolls back consumption", func(t *testing.T) {
		initial := login()
		claims := claimsFor(initial.RefreshToken)
		if _, err := db.Exec(t.Context(), `
			ALTER TABLE refresh_tokens ADD CONSTRAINT test_reject_rotation
			CHECK (parent_token_id IS NULL) NOT VALID`); err != nil {
			t.Fatal(err)
		}
		rec := refresh(initial.RefreshToken)
		_, dropErr := db.Exec(t.Context(), "ALTER TABLE refresh_tokens DROP CONSTRAINT test_reject_rotation")
		if dropErr != nil {
			t.Fatal(dropErr)
		}
		if rec.Code != http.StatusInternalServerError || len(rec.Result().Cookies()) != 0 {
			t.Fatal("transient rotation failure cleared or replaced the cookie")
		}
		var consumed bool
		if err := db.QueryRow(t.Context(), "SELECT consumed_at IS NOT NULL FROM refresh_tokens WHERE id = $1", claims.ID).Scan(&consumed); err != nil {
			t.Fatal(err)
		}
		if consumed {
			t.Fatal("failed rotation consumed the old refresh token")
		}
		if rec := refresh(initial.RefreshToken); rec.Code != http.StatusOK {
			t.Fatal("old refresh token could not be retried after rollback")
		}
	})

	t.Run("deleted account", func(t *testing.T) {
		initial := login()
		if _, err := db.Exec(t.Context(), "UPDATE accounts SET deleted_at = now() WHERE id = $1", account.ID); err != nil {
			t.Fatal(err)
		}
		rec := refresh(initial.RefreshToken)
		if _, err := db.Exec(t.Context(), "UPDATE accounts SET deleted_at = NULL WHERE id = $1", account.ID); err != nil {
			t.Fatal(err)
		}
		assertUnauthorized(rec)
	})

	initial := login()
	db.Close()
	rec := refresh(initial.RefreshToken)
	if rec.Code != http.StatusInternalServerError || len(rec.Result().Cookies()) != 0 {
		t.Error("database failure did not preserve the refresh cookie for retry")
	}
}
