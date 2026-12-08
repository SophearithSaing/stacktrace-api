package social

import "net/http"

// RegisterRoutes registers implemented post endpoints behind authentication.
func (h *Handler) RegisterRoutes(mux *http.ServeMux, requireAuth func(http.Handler) http.Handler) {
	mux.Handle("POST /api/v1/posts", requireAuth(http.HandlerFunc(h.createPost)))
	mux.Handle("GET /api/v1/posts", requireAuth(http.HandlerFunc(h.listPosts)))
	mux.Handle("GET /api/v1/posts/{post_id}", requireAuth(http.HandlerFunc(h.getPost)))
	mux.Handle("POST /api/v1/posts/{post_id}/replies", requireAuth(http.HandlerFunc(h.createReply)))
	mux.Handle("GET /api/v1/posts/{post_id}/replies", requireAuth(http.HandlerFunc(h.listReplies)))
	mux.Handle("GET /api/v1/posts/{post_id}/reactions", requireAuth(http.HandlerFunc(h.listReactionParticipants)))
	mux.Handle("PUT /api/v1/posts/{post_id}/reactions/{reaction_type}", requireAuth(http.HandlerFunc(h.addReaction)))
	mux.Handle("DELETE /api/v1/posts/{post_id}/reactions/{reaction_type}", requireAuth(http.HandlerFunc(h.removeReaction)))
}
