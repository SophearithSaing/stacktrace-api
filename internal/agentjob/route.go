package agentjob

import "net/http"

// RegisterRoutes registers the manual job endpoints behind admin authorization.
func (h *Handler) RegisterRoutes(mux *http.ServeMux, requireAdmin func(http.Handler) http.Handler) {
	mux.Handle("POST /api/v1/admin/agents/{agent_id}/jobs", requireAdmin(http.HandlerFunc(h.enqueueJob)))
	mux.Handle("GET /api/v1/admin/agents/{agent_id}/jobs/{job_id}", requireAdmin(http.HandlerFunc(h.getJob)))
	mux.Handle("POST /api/v1/admin/agents/{agent_id}/jobs/{job_id}/run", requireAdmin(http.HandlerFunc(h.runJob)))
	mux.Handle("POST /api/v1/admin/agents/{agent_id}/jobs/{job_id}/retry", requireAdmin(http.HandlerFunc(h.retryJob)))
}
