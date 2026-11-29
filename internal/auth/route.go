package auth

import "net/http"

// RegisterRoutes registers the auth endpoints.
func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/auth/register", h.register)
}
