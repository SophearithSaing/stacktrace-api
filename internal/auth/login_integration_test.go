package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

// TestLoginIntegration verifies credentials, JWTs, persistence, and failure handling.
func TestLoginIntegration(t *testing.T) {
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
	password := "a-long-password"
	hash := hashPassword(password)
	account, err := repo.createAccount(t.Context(), "alice", "Alice", hash)
	if err != nil {
		t.Fatal(err)
	}
	deleted, err := repo.createAccount(t.Context(), "deleted", "Deleted", hash)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), "UPDATE accounts SET deleted_at = now() WHERE id = $1", deleted.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), `
		INSERT INTO accounts (username, display_name, account_type)
		VALUES ('agent', 'Agent', 'AGENT')`); err != nil {
		t.Fatal(err)
	}

	login := func(username, password string) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(LoginPayload{Username: username, Password: password})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(string(body)))
		req.RemoteAddr = "192.0.2.1:12345"
		req.Header.Set("User-Agent", "test-client")
		req.Header.Set("X-Forwarded-For", "198.51.100.1")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	parseToken := func(raw string) *tokenClaims {
		t.Helper()
		claims := &tokenClaims{}
		token, err := jwt.ParseWithClaims(raw, claims, func(token *jwt.Token) (any, error) {
			return []byte(cfg.Secret), nil
		}, jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer(cfg.Issuer),
			jwt.WithAudience(cfg.Audience), jwt.WithExpirationRequired())
		if err != nil || !token.Valid {
			t.Fatalf("invalid login JWT: %v", err)
		}
		return claims
	}

	rec := login("ALICE", password)
	if rec.Code != http.StatusOK {
		t.Fatalf("login status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("Content-Type") != "application/json" {
		t.Error("expected a non-cacheable JSON response")
	}
	var pair TokenResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &pair); err != nil {
		t.Fatal(err)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != "refresh_token" || !cookies[0].HttpOnly ||
		cookies[0].Secure || cookies[0].SameSite != http.SameSiteLaxMode ||
		cookies[0].Path != "/api/v1/auth" || cookies[0].MaxAge != 604800 {
		t.Fatal("unexpected refresh cookie")
	}
	if pair.RefreshToken != "" || strings.Contains(rec.Body.String(), "refresh_token") {
		t.Fatal("refresh token leaked into the response body")
	}
	pair.RefreshToken = cookies[0].Value
	if pair.TokenType != "Bearer" || pair.ExpiresIn != 900 || pair.RefreshExpiresIn != 604800 ||
		pair.SessionToken == "" || pair.RefreshToken == "" || pair.SessionToken == pair.RefreshToken {
		t.Fatal("unexpected token pair")
	}
	sessionClaims, refreshClaims := parseToken(pair.SessionToken), parseToken(pair.RefreshToken)
	if sessionClaims.Subject != account.ID || refreshClaims.Subject != account.ID ||
		sessionClaims.SessionID != refreshClaims.SessionID ||
		sessionClaims.TokenType != "session" || refreshClaims.TokenType != "refresh" {
		t.Fatal("tokens do not belong to the expected account, session, and token types")
	}

	var storedHash, userAgent, ipAddress string
	var sessionExpiry, refreshExpiry time.Time
	if err := db.QueryRow(t.Context(), `
		SELECT r.token_hash, s.user_agent, host(s.ip_address), s.expires_at, r.expires_at
		FROM refresh_tokens r JOIN auth_sessions s ON s.id = r.session_id
		WHERE r.id = $1 AND s.id = $2 AND s.account_id = $3`,
		refreshClaims.ID, sessionClaims.SessionID, account.ID,
	).Scan(&storedHash, &userAgent, &ipAddress, &sessionExpiry, &refreshExpiry); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(pair.RefreshToken))
	if storedHash != hex.EncodeToString(sum[:]) || storedHash == pair.RefreshToken {
		t.Error("refresh token was not stored as a SHA-256 hash")
	}
	if userAgent != "test-client" || ipAddress != "192.0.2.1" {
		t.Error("session metadata did not use the direct client address")
	}
	if !sessionExpiry.Equal(refreshClaims.ExpiresAt.Time) || !refreshExpiry.Equal(sessionExpiry) ||
		!sessionClaims.ExpiresAt.Time.Equal(sessionClaims.IssuedAt.Add(15*time.Minute)) {
		t.Error("JWT and database expirations differ")
	}

	var unauthorizedBody string
	for _, credentials := range []LoginPayload{
		{Username: "alice", Password: "wrong-password"},
		{Username: "unknown", Password: password},
		{Username: "deleted", Password: password},
		{Username: "agent", Password: password},
	} {
		rec = login(credentials.Username, credentials.Password)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected generic 401 for %s, got %d", credentials.Username, rec.Code)
		}
		if unauthorizedBody == "" {
			unauthorizedBody = rec.Body.String()
		}
		if rec.Body.String() != unauthorizedBody || strings.Contains(rec.Body.String(), "token") {
			t.Error("credential failures returned different details or token data")
		}
		if len(rec.Result().Cookies()) != 0 {
			t.Error("failed login set a refresh cookie")
		}
	}
	var sessionCount, tokenCount int
	if err := db.QueryRow(t.Context(), `
		SELECT (SELECT count(*) FROM auth_sessions), (SELECT count(*) FROM refresh_tokens)`,
	).Scan(&sessionCount, &tokenCount); err != nil {
		t.Fatal(err)
	}
	if sessionCount != 1 || tokenCount != 1 {
		t.Error("failed logins persisted authentication records")
	}

	now := time.Now().UTC()
	session := Session{ID: uuid.NewString(), AccountID: account.ID, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
	refresh := RefreshToken{
		ID: uuid.NewString(), SessionID: session.ID, TokenHash: storedHash,
		IssuedAt: now, ExpiresAt: session.ExpiresAt,
	}
	if err := repo.createSession(t.Context(), session, refresh); err == nil {
		t.Fatal("expected duplicate refresh hash rejection")
	}
	var orphan bool
	if err := db.QueryRow(t.Context(), "SELECT EXISTS (SELECT 1 FROM auth_sessions WHERE id = $1)", session.ID).Scan(&orphan); err != nil {
		t.Fatal(err)
	}
	if orphan {
		t.Error("refresh insert failure left an orphaned session")
	}

	service.tokenConfig.AccessLifetime = 2 * cfg.RefreshLifetime
	rec = login("alice", password)
	if err := json.Unmarshal(rec.Body.Bytes(), &pair); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || pair.ExpiresIn != pair.RefreshExpiresIn {
		t.Error("session JWT lifetime was not capped at session expiry")
	}
	newClaims := parseToken(pair.SessionToken)
	if newClaims.SessionID == sessionClaims.SessionID {
		t.Error("a second login reused the first session")
	}

	db.Close()
	rec = login("alice", password)
	var failure map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &failure); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusInternalServerError || failure["code"] != "INTERNAL_ERROR" ||
		failure["message"] != "could not log in" {
		t.Error("database failure was not handled as a generic server error")
	}
}
