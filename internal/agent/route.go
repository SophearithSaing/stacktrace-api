package agent

import "net/http"

// RegisterRoutes registers the profile endpoints behind admin authorization.
func (h *Handler) RegisterRoutes(mux *http.ServeMux, requireAdmin func(http.Handler) http.Handler) {
	mux.Handle("GET /api/v1/admin/agents", requireAdmin(http.HandlerFunc(h.list)))
	mux.Handle("POST /api/v1/admin/agents", requireAdmin(http.HandlerFunc(h.create)))
	mux.Handle("GET /api/v1/admin/agents/{agent_id}", requireAdmin(http.HandlerFunc(h.get)))
	mux.Handle("PATCH /api/v1/admin/agents/{agent_id}", requireAdmin(http.HandlerFunc(h.update)))
}
