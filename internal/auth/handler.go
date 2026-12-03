package auth

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/netip"

	"stacktrace-api/internal/response"
)

// Handler serves authentication HTTP endpoints.
type Handler struct {
	service      *Service
	cookieConfig CookieConfig
}

// NewHandler creates an authentication handler using the supplied service.
func NewHandler(service *Service, cookieConfig CookieConfig) *Handler {
	return &Handler{service: service, cookieConfig: cookieConfig}
}

// login sets the refresh cookie and returns session credentials.
func (h *Handler) login(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()

	var payload LoginPayload
	if err := decoder.Decode(&payload); err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "invalid login request")
		return
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		response.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "request must contain one JSON object")
		return
	}

	var ipAddress string
	if address, err := netip.ParseAddrPort(r.RemoteAddr); err == nil {
		ipAddress = address.Addr().String()
	}
	tokens, err := h.service.login(r.Context(), payload, r.UserAgent(), ipAddress)
	switch {
	case errors.Is(err, ErrInvalidLogin):
		response.Error(w, http.StatusBadRequest, "INVALID_LOGIN", err.Error())
	case errors.Is(err, ErrInvalidCredentials):
		response.Error(w, http.StatusUnauthorized, "INVALID_CREDENTIALS", ErrInvalidCredentials.Error())
	case err != nil:
		slog.ErrorContext(r.Context(), "login failed", "error", err)
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "could not log in")
	default:
		h.setRefreshCookie(w, tokens)
		response.JSON(w, http.StatusOK, tokens)
	}
}

// refresh rotates cookie credentials and returns a new in-memory session token.
func (h *Handler) refresh(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	cookie, err := r.Cookie("refresh_token")
	if err != nil || cookie.Value == "" {
		h.clearRefreshCookie(w)
		response.Error(w, http.StatusUnauthorized, "INVALID_REFRESH_TOKEN", ErrInvalidRefresh.Error())
		return
	}
	tokens, err := h.service.refresh(r.Context(), cookie.Value)
	switch {
	case errors.Is(err, ErrInvalidRefresh):
		h.clearRefreshCookie(w)
		response.Error(w, http.StatusUnauthorized, "INVALID_REFRESH_TOKEN", ErrInvalidRefresh.Error())
	case err != nil:
		slog.ErrorContext(r.Context(), "refresh failed", "error", err)
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "could not refresh session")
	default:
		h.setRefreshCookie(w, tokens)
		response.JSON(w, http.StatusOK, tokens)
	}
}

// logout revokes cookie credentials and clears them without requiring a session JWT.
func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	cookie, err := r.Cookie("refresh_token")
	if err == nil && cookie.Value != "" {
		if err := h.service.logout(r.Context(), cookie.Value); err != nil {
			slog.ErrorContext(r.Context(), "logout failed", "error", err)
			response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "could not log out")
			return
		}
	}
	h.clearRefreshCookie(w)
	response.NoContent(w)
}

// me returns the profile identified by the authenticated request context.
func (h *Handler) me(w http.ResponseWriter, r *http.Request) {
	principal, ok := PrincipalFromContext(r.Context())
	if !ok {
		writeUnauthorized(w)
		return
	}
	account, err := h.service.me(r.Context(), principal.AccountID)
	switch {
	case errors.Is(err, ErrAccountNotFound):
		response.Error(w, http.StatusNotFound, "ACCOUNT_NOT_FOUND", ErrAccountNotFound.Error())
	case err != nil:
		slog.ErrorContext(r.Context(), "get current account failed", "error", err)
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "could not get account")
	default:
		response.JSON(w, http.StatusOK, account)
	}
}

// register accepts a JSON registration request and returns the created account.
func (h *Handler) register(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()

	var payload RegisterPayload
	if err := decoder.Decode(&payload); err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "invalid registration request")
		return
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		response.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "request must contain one JSON object")
		return
	}

	account, err := h.service.register(r.Context(), payload)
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
