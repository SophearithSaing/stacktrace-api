package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestRegisterHandlerInvalidFields checks validation through the real service.
func TestRegisterHandlerInvalidFields(t *testing.T) {
	handler := NewHandler(NewService(nil, TokenConfig{}), CookieConfig{})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register",
		strings.NewReader(`{"username":"alice","display_name":"Alice","password":"short"}`))
	handler.register(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if rec.Header().Get("Content-Type") != "application/json" {
		t.Error("expected JSON content type")
	}
	var response struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Code != "INVALID_REGISTRATION" {
		t.Errorf("error code = %s, want INVALID_REGISTRATION", response.Code)
	}
}

// TestRegisterHandlerInvalidJSON checks malformed or overlarge bodies never reach the service.
func TestRegisterHandlerInvalidJSON(t *testing.T) {
	handler := NewHandler(nil, CookieConfig{})
	for _, body := range []string{
		"",
		"{",
		"[]",
		`{"username":42}`,
		`{"role":"ADMIN"}`,
		`{"account_type":"AGENT"}`,
		`{} {}`,
		`{} trailing`,
		`{"password":"` + strings.Repeat("a", 16*1024) + `"}`,
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", strings.NewReader(body))
		handler.register(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("invalid body returned %d, want 400", rec.Code)
		}
	}
}

// TestLoginHandlerInvalidJSON checks malformed or oversized login bodies are rejected.
func TestLoginHandlerInvalidJSON(t *testing.T) {
	handler := NewHandler(nil, CookieConfig{})
	for _, body := range []string{
		"", "{", "[]", `{"username":42}`, `{"role":"ADMIN"}`, `{} {}`, `{} trailing`,
		`{"password":"` + strings.Repeat("a", 16*1024) + `"}`,
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(body))
		handler.login(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("invalid body returned %d, want 400", rec.Code)
		}
	}
}

// TestLoginHandlerInvalidFields checks missing credentials return a validation error.
func TestLoginHandlerInvalidFields(t *testing.T) {
	handler := NewHandler(NewService(nil, TokenConfig{}), CookieConfig{})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader("{}"))
	handler.login(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["code"] != "INVALID_LOGIN" {
		t.Errorf("error code = %s, want INVALID_LOGIN", body["code"])
	}
}
