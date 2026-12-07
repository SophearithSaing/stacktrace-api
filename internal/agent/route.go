package agent

import "net/http"

// RegisterRoutes registers the signed-in directory and admin configuration endpoints.
func (h *Handler) RegisterRoutes(
	mux *http.ServeMux,
	requireAuth, requireAdmin func(http.Handler) http.Handler,
) {
	mux.Handle("GET /api/v1/agents", requireAuth(http.HandlerFunc(h.listSummaries)))
	mux.Handle("GET /api/v1/admin/agents", requireAdmin(http.HandlerFunc(h.list)))
	mux.Handle("POST /api/v1/admin/agents", requireAdmin(http.HandlerFunc(h.create)))
	mux.Handle("GET /api/v1/admin/agents/{agent_id}", requireAdmin(http.HandlerFunc(h.get)))
	mux.Handle("PATCH /api/v1/admin/agents/{agent_id}", requireAdmin(http.HandlerFunc(h.update)))
}
