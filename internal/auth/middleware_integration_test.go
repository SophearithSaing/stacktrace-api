package auth

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestRequireAuthIntegration checks role snapshots and delayed session revocation.
func TestRequireAuthIntegration(t *testing.T) {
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
	handler := NewHandler(service, CookieConfig{})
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
	var got Principal
	protected := handler.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var ok bool
		got, ok = PrincipalFromContext(r.Context())
		if !ok {
			t.Error("missing authenticated principal")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	request := func(raw string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/protected", nil)
		req.Header.Set("Authorization", "Bearer "+raw)
		rec := httptest.NewRecorder()
		protected.ServeHTTP(rec, req)
		return rec
	}

	initial := login()
	if rec := request(initial.SessionToken); rec.Code != http.StatusNoContent ||
		got.AccountID != account.ID || got.Role != RoleUser {
		t.Fatal("login did not issue a valid signed principal")
	}
	if _, err := db.Exec(t.Context(), "UPDATE accounts SET role = 'ADMIN' WHERE id = $1", account.ID); err != nil {
		t.Fatal(err)
	}
	if rec := request(initial.SessionToken); rec.Code != http.StatusNoContent || got.Role != RoleUser {
		t.Error("existing JWT did not retain its original role")
	}
	next, err := service.refresh(t.Context(), initial.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	if rec := request(next.SessionToken); rec.Code != http.StatusNoContent || got.Role != RoleAdmin {
		t.Error("refresh did not issue the account's current role")
	}
	if _, err := db.Exec(t.Context(), "UPDATE accounts SET role = 'USER' WHERE id = $1", account.ID); err != nil {
		t.Fatal(err)
	}
	if rec := request(next.SessionToken); rec.Code != http.StatusNoContent || got.Role != RoleAdmin {
		t.Error("issued JWT did not retain its signed role after demotion")
	}
	demoted, err := service.refresh(t.Context(), next.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	if rec := request(demoted.SessionToken); rec.Code != http.StatusNoContent || got.Role != RoleUser {
		t.Error("refresh did not apply the role demotion")
	}
	if _, err := service.refresh(t.Context(), initial.RefreshToken); !errors.Is(err, ErrInvalidRefresh) {
		t.Fatal("expected replay to revoke refresh access")
	}
	if _, err := service.refresh(t.Context(), demoted.RefreshToken); !errors.Is(err, ErrInvalidRefresh) {
		t.Fatal("revoked session could still refresh")
	}
	for _, raw := range []string{initial.SessionToken, next.SessionToken, demoted.SessionToken} {
		if rec := request(raw); rec.Code != http.StatusNoContent {
			t.Error("session revocation invalidated an unexpired stateless JWT")
		}
	}

	active := login()
	if _, err := db.Exec(t.Context(), "UPDATE accounts SET deleted_at = now() WHERE id = $1", account.ID); err != nil {
		t.Fatal(err)
	}
	if rec := request(active.SessionToken); rec.Code != http.StatusNoContent {
		t.Error("account deletion invalidated an already-issued JWT")
	}
	if _, err := service.refresh(t.Context(), active.RefreshToken); !errors.Is(err, ErrInvalidRefresh) {
		t.Error("deleted account could refresh")
	}
	if _, err := db.Exec(t.Context(), "UPDATE accounts SET deleted_at = NULL WHERE id = $1", account.ID); err != nil {
		t.Fatal(err)
	}

	latest := login()
	db.Close()
	if rec := request(latest.SessionToken); rec.Code != http.StatusNoContent {
		t.Error("JWT authentication depended on database availability")
	}
	now := time.Now().UTC().Truncate(time.Second)
	principal := Principal{
		AccountID: account.ID,
		SessionID: uuid.NewString(),
		Role:      RoleUser,
	}
	expired, err := service.signToken(principal, uuid.NewString(), "session", now.Add(-time.Hour), now.Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if rec := request(expired); rec.Code != http.StatusUnauthorized {
		t.Error("expired JWT was accepted")
	}
}
