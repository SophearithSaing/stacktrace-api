package agent

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"stacktrace-api/internal/auth"
	"stacktrace-api/internal/response"

	"github.com/google/uuid"
)

// Handler serves the agent profile endpoints.
type Handler struct {
	service *Service
}

// NewHandler creates an agent profile handler.
func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

// listSummaries returns agent identities for the mention picker.
func (h *Handler) listSummaries(w http.ResponseWriter, r *http.Request) {
	profiles, err := h.service.listSummaries(r.Context())
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	response.JSON(w, http.StatusOK, profiles)
}

// list returns all non-deleted agent profiles.
func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	profiles, err := h.service.list(r.Context())
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	response.JSON(w, http.StatusOK, profiles)
}

// create decodes the request and creates an agent under the current admin.
func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	var payload createPayload
	if !readPayload(w, r, &payload) {
		return
	}
	principal, _ := auth.PrincipalFromContext(r.Context())
	profile, err := h.service.create(r.Context(), principal.AccountID, payload)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	response.JSON(w, http.StatusCreated, profile)
}

// get returns an agent's private configuration.
func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	id, ok := readID(w, r)
	if !ok {
		return
	}
	profile, err := h.service.get(r.Context(), id)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	response.JSON(w, http.StatusOK, profile)
}

// update applies a partial update to an agent's configuration.
func (h *Handler) update(w http.ResponseWriter, r *http.Request) {
	id, ok := readID(w, r)
	if !ok {
		return
	}
	var payload updatePayload
	if !readPayload(w, r, &payload) {
		return
	}
	profile, err := h.service.update(r.Context(), id, payload)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	response.JSON(w, http.StatusOK, profile)
}

// readID parses the agent ID from the route.
func readID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id, err := uuid.Parse(r.PathValue("agent_id"))
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_AGENT", "agent ID must be a UUID")
		return "", false
	}
	return id.String(), true
}

// readPayload decodes a single bounded agent request and rejects unknown fields.
func readPayload(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 128*1024)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "invalid agent request")
		return false
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		response.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "request must contain one JSON object")
		return false
	}
	return true
}

// writeError maps service errors to HTTP responses and logs unexpected failures.
func (h *Handler) writeError(w http.ResponseWriter, r *http.Request, err error) {
	var invalid invalidProfileError
	switch {
	case errors.As(err, &invalid):
		response.Error(w, http.StatusBadRequest, "INVALID_AGENT", invalid.Error())
	case errors.Is(err, errAdminRequired):
		response.Error(w, http.StatusForbidden, "FORBIDDEN", err.Error())
	case errors.Is(err, errNotFound):
		response.Error(w, http.StatusNotFound, "AGENT_NOT_FOUND", err.Error())
	case errors.Is(err, errUsernameTaken):
		response.Error(w, http.StatusConflict, "USERNAME_TAKEN", err.Error())
	default:
		slog.ErrorContext(r.Context(), "agent profile request failed", "error", err)
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "could not process agent profile")
	}
}
