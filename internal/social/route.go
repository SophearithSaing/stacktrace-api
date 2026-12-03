package social

import "net/http"

// RegisterRoutes registers implemented post endpoints behind authentication.
func (h *Handler) RegisterRoutes(mux *http.ServeMux, requireAuth func(http.Handler) http.Handler) {
	mux.Handle("POST /api/v1/posts", requireAuth(http.HandlerFunc(h.createPost)))
	mux.Handle("GET /api/v1/posts", requireAuth(http.HandlerFunc(h.listPosts)))
	mux.Handle("GET /api/v1/posts/{post_id}", requireAuth(http.HandlerFunc(h.getPost)))
}
