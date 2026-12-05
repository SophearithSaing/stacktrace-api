package auth

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestRegisterIntegration exercises the concrete handler, service, and repository.
func TestRegisterIntegration(t *testing.T) {
	db := testDatabase(t)
	handler := NewHandler(NewService(NewRepository(db), TokenConfig{}), CookieConfig{})
	mux := http.NewServeMux()
	handler.RegisterRoutes(mux)
	body := `{"username":"Alice","display_name":" Alice ","password":"a-long-password"}`

	register := func() *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", strings.NewReader(body))
		mux.ServeHTTP(rec, req)
		return rec
	}

	rec := register()
	if rec.Code != http.StatusCreated {
		t.Fatalf("registration status = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	var account Account
	if err := json.Unmarshal(rec.Body.Bytes(), &account); err != nil {
		t.Fatal(err)
	}
	if account.ID == "" || account.Username != "alice" || account.DisplayName != "Alice" ||
		account.Role != RoleUser {
		t.Fatal("unexpected created account")
	}
	if strings.Contains(rec.Body.String(), "password") {
		t.Error("response contains password data")
	}
	if strings.Contains(rec.Body.String(), `"account_type"`) {
		t.Error("response contains account_type")
	}
	var hash string
	if err := db.QueryRow(t.Context(), "SELECT password_hash FROM accounts WHERE id = $1", account.ID).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "$argon2id$") {
		t.Error("password was not stored as Argon2id")
	}

	rec = register()
	var response struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusConflict || response.Code != "USERNAME_TAKEN" {
		t.Fatalf("expected username conflict, got %d: %s", rec.Code, rec.Body.String())
	}

	if _, err := db.Exec(t.Context(), "UPDATE accounts SET deleted_at = now() WHERE id = $1", account.ID); err != nil {
		t.Fatal(err)
	}
	if rec = register(); rec.Code != http.StatusCreated {
		t.Fatalf("deleted username reuse status = %d, want 201", rec.Code)
	}
	var sessionCount int
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM auth_sessions").Scan(&sessionCount); err != nil {
		t.Fatal(err)
	}
	if sessionCount != 0 {
		t.Error("registration unexpectedly created a login session")
	}

	for _, boundary := range []struct {
		username       string
		displayLength  int
		passwordLength int
	}{
		{"minimum", 1, 8},
		{"maximum", 50, 24},
	} {
		payload, err := json.Marshal(RegisterPayload{
			Username:    boundary.username,
			DisplayName: strings.Repeat("a", boundary.displayLength),
			Password:    strings.Repeat("a", boundary.passwordLength),
		})
		if err != nil {
			t.Fatal(err)
		}
		body = string(payload)
		if rec = register(); rec.Code != http.StatusCreated {
			t.Fatalf("%s boundary returned %d: %s", boundary.username, rec.Code, rec.Body.String())
		}
	}

	db.Close()
	rec = register()
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusInternalServerError || response.Code != "INTERNAL_ERROR" ||
		response.Message != "could not create account" {
		t.Fatalf("unexpected database failure response: %d %s", rec.Code, rec.Body.String())
	}
}

// testDatabase applies auth tables in a temporary schema when TEST_DB_URL is set.
func testDatabase(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("TEST_DB_URL")
	if url == "" {
		t.Skip("set TEST_DB_URL to run PostgreSQL integration tests")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	admin, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal("invalid TEST_DB_URL")
	}
	t.Cleanup(admin.Close)
	schema := "auth_test_" + strings.ToLower(rand.Text())
	identifier := pgx.Identifier{schema}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+identifier); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := admin.Exec(ctx, "DROP SCHEMA "+identifier+" CASCADE"); err != nil {
			t.Errorf("clean up test schema: %v", err)
		}
	})

	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal("invalid TEST_DB_URL")
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	migration, err := os.ReadFile("../../migrations/00001_auth.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(migration), "-- +goose Down")
	if _, err := db.Exec(ctx, up); err != nil {
		t.Fatal(err)
	}
	return db
}
