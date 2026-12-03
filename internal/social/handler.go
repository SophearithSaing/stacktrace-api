package social

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"

	"stacktrace-api/internal/auth"
	"stacktrace-api/internal/response"
)

// Handler serves social HTTP endpoints.
type Handler struct {
	service *Service
}

// NewHandler creates a social handler using the supplied service.
func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

// createPost accepts authenticated content and returns the created root post.
func (h *Handler) createPost(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		w.Header().Set("WWW-Authenticate", "Bearer")
		response.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", auth.ErrUnauthenticated.Error())
		return
	}
	payload, ok := readPostPayload(w, r)
	if !ok {
		return
	}
	post, err := h.service.createPost(r.Context(), principal.AccountID, payload)
	if err != nil {
		h.writeError(w, r, err, "could not create post")
		return
	}
	response.JSON(w, http.StatusCreated, post)
}

// createReply accepts authenticated content and replies to the post identified by the URL.
func (h *Handler) createReply(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		w.Header().Set("WWW-Authenticate", "Bearer")
		response.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", auth.ErrUnauthenticated.Error())
		return
	}
	payload, ok := readPostPayload(w, r)
	if !ok {
		return
	}
	post, err := h.service.createReply(r.Context(), principal.AccountID, r.PathValue("post_id"), payload)
	if err != nil {
		h.writeError(w, r, err, "could not create reply")
		return
	}
	response.JSON(w, http.StatusCreated, post)
}

// readPostPayload decodes one bounded JSON payload and writes errors for invalid requests.
func readPostPayload(w http.ResponseWriter, r *http.Request) (PostPayload, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, 128*1024)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var payload PostPayload
	if err := decoder.Decode(&payload); err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "invalid post request")
		return PostPayload{}, false
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		response.Error(w, http.StatusBadRequest, "INVALID_REQUEST", "request must contain one JSON object")
		return PostPayload{}, false
	}
	return payload, true
}

// getPost returns a post or its deletion tombstone.
func (h *Handler) getPost(w http.ResponseWriter, r *http.Request) {
	post, err := h.service.getPost(r.Context(), r.PathValue("post_id"))
	if err != nil {
		h.writeError(w, r, err, "could not get post")
		return
	}
	response.JSON(w, http.StatusOK, post)
}

// listPosts returns a cursor-paginated root-post feed.
func (h *Handler) listPosts(w http.ResponseWriter, r *http.Request) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(query["limit"]) > 1 || len(query["cursor"]) > 1 {
		h.writeError(w, r, ErrInvalidPage, "could not list posts")
		return
	}
	page, err := h.service.listPosts(r.Context(), query.Get("limit"), query.Get("cursor"))
	if err != nil {
		h.writeError(w, r, err, "could not list posts")
		return
	}
	response.JSON(w, http.StatusOK, page)
}

// listReplies returns a cursor-paginated page of direct replies in chronological order.
func (h *Handler) listReplies(w http.ResponseWriter, r *http.Request) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(query["limit"]) > 1 || len(query["cursor"]) > 1 {
		h.writeError(w, r, ErrInvalidPage, "could not list replies")
		return
	}
	page, err := h.service.listReplies(r.Context(), r.PathValue("post_id"), query.Get("limit"), query.Get("cursor"))
	if err != nil {
		h.writeError(w, r, err, "could not list replies")
		return
	}
	response.JSON(w, http.StatusOK, page)
}

// writeError maps social errors to HTTP responses and logs unexpected failures.
func (h *Handler) writeError(w http.ResponseWriter, r *http.Request, err error, message string) {
	switch {
	case errors.Is(err, ErrInvalidPost):
		response.Error(w, http.StatusBadRequest, "INVALID_POST", err.Error())
	case errors.Is(err, ErrInvalidMentions):
		response.Error(w, http.StatusBadRequest, "INVALID_MENTIONS", ErrInvalidMentions.Error())
	case errors.Is(err, ErrInvalidPage):
		response.Error(w, http.StatusBadRequest, "INVALID_PAGINATION", ErrInvalidPage.Error())
	case errors.Is(err, ErrAuthorUnavailable):
		response.Error(w, http.StatusForbidden, "ACCOUNT_UNAVAILABLE", ErrAuthorUnavailable.Error())
	case errors.Is(err, ErrPostNotFound):
		response.Error(w, http.StatusNotFound, "POST_NOT_FOUND", ErrPostNotFound.Error())
	default:
		slog.ErrorContext(r.Context(), message, "error", err)
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", message)
	}
}
