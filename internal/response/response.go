// Package response writes HTTP responses with consistent JSON encoding and errors.
package response

import (
	"encoding/json"
	"log/slog"
	"net/http"
)

type errorResponse struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// JSON encodes a payload before sending its status and body.
func JSON(w http.ResponseWriter, status int, payload any) {
	body, err := json.Marshal(payload)
	if err != nil {
		slog.Error("encode response", "error", err)
		status = http.StatusInternalServerError
		body = []byte(`{"code":"INTERNAL_ERROR","message":"could not encode response"}`)
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if _, err := w.Write(body); err != nil {
		slog.Error("write response", "error", err)
	}
}

// Error sends a JSON error with a machine-readable code and message.
func Error(w http.ResponseWriter, status int, code, message string) {
	JSON(w, status, errorResponse{Code: code, Message: message})
}

// NoContent sends a 204 response without a body.
func NoContent(w http.ResponseWriter) {
	w.WriteHeader(http.StatusNoContent)
}
