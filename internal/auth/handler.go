package auth

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"stacktrace-api/internal/response"
)

// Handler serves authentication HTTP endpoints.
type Handler struct {
	service *Service
}

// NewHandler creates an authentication handler using the supplied service.
func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

// Register accepts a JSON registration request and returns the created account.
func (h *Handler) Register(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()

	var payload RegisterPayload
	if err := decoder.Decode(&payload); err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "invalid registration request")
		return
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		response.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "request must contain one JSON object")
		return
	}

	account, err := h.service.Register(r.Context(), payload)
	switch {
	case errors.Is(err, ErrInvalidRegistration):
		response.Error(w, http.StatusBadRequest, "INVALID_REGISTRATION", err.Error())
	case errors.Is(err, ErrUsernameTaken):
		response.Error(w, http.StatusConflict, "USERNAME_TAKEN", ErrUsernameTaken.Error())
	case err != nil:
		slog.ErrorContext(r.Context(), "registration failed", "error", err)
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "could not create account")
	default:
		response.JSON(w, http.StatusCreated, account)
	}
}
