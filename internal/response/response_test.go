package response_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"stacktrace-api/internal/response"
)

// TestJSON checks successful responses retain their status and JSON payload.
func TestJSON(t *testing.T) {
	rec := httptest.NewRecorder()
	response.JSON(rec, http.StatusCreated, map[string]string{"id": "account-id"})

	if rec.Code != http.StatusCreated {
		t.Errorf("status = %d, want 201", rec.Code)
	}
	if rec.Header().Get("Content-Type") != "application/json" {
		t.Error("expected application/json")
	}
	if got := rec.Body.String(); got != "{\"id\":\"account-id\"}" {
		t.Errorf("unexpected body: %s", got)
	}
}

// TestJSONEncodingFailure checks encoding failures return JSON with status 500.
func TestJSONEncodingFailure(t *testing.T) {
	rec := httptest.NewRecorder()
	response.JSON(rec, http.StatusCreated, make(chan int))

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
	if rec.Header().Get("Content-Type") != "application/json" {
		t.Error("expected application/json")
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["code"] != "INTERNAL_ERROR" || body["message"] != "could not encode response" {
		t.Errorf("unexpected error body: %v", body)
	}
}

// TestError checks the shared error response shape.
func TestError(t *testing.T) {
	rec := httptest.NewRecorder()
	response.Error(rec, http.StatusConflict, "USERNAME_TAKEN", "username is already taken")

	if rec.Code != http.StatusConflict {
		t.Errorf("status = %d, want 409", rec.Code)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body) != 2 || body["code"] != "USERNAME_TAKEN" || body["message"] != "username is already taken" {
		t.Errorf("unexpected error body: %v", body)
	}
}

// TestNoContent checks 204 responses have no body or JSON content type.
func TestNoContent(t *testing.T) {
	rec := httptest.NewRecorder()
	response.NoContent(rec)

	if rec.Code != http.StatusNoContent {
		t.Errorf("status = %d, want 204", rec.Code)
	}
	if rec.Body.Len() != 0 || rec.Header().Get("Content-Type") != "" {
		t.Error("expected an empty response without a content type")
	}
}
