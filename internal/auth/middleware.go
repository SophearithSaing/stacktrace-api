package auth

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"stacktrace-api/internal/response"
)

type principalContextKey struct{}

// RequireAuth verifies Bearer session JWTs without database access.
func (h *Handler) RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		headers := r.Header.Values("Authorization")
		if len(headers) != 1 {
			writeUnauthorized(w)
			return
		}
		fields := strings.Fields(headers[0])
		if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") {
			writeUnauthorized(w)
			return
		}
		principal, err := h.service.authenticate(fields[1])
		switch {
		case errors.Is(err, ErrUnauthenticated):
			writeUnauthorized(w)
		case err != nil:
			slog.ErrorContext(r.Context(), "authentication failed", "error", err)
			response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "could not authenticate request")
		default:
			ctx := context.WithValue(r.Context(), principalContextKey{}, principal)
			next.ServeHTTP(w, r.WithContext(ctx))
		}
	})
}

// RequireAdmin verifies authentication and checks the account's current admin role.
func (h *Handler) RequireAdmin(next http.Handler) http.Handler {
	return h.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		principal, _ := PrincipalFromContext(r.Context())
		if principal.Role != RoleAdmin {
			response.Error(w, http.StatusForbidden, "FORBIDDEN", "admin access is required")
			return
		}
		account, err := h.service.me(r.Context(), principal.AccountID)
		switch {
		case errors.Is(err, ErrAccountNotFound), err == nil && account.Role != RoleAdmin:
			response.Error(w, http.StatusForbidden, "FORBIDDEN", "admin access is required")
		case err != nil:
			slog.ErrorContext(r.Context(), "admin authorization failed", "error", err)
			response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "could not authorize request")
		default:
			next.ServeHTTP(w, r)
		}
	}))
}

// PrincipalFromContext returns the identity established by RequireAuth.
func PrincipalFromContext(ctx context.Context) (Principal, bool) {
	principal, ok := ctx.Value(principalContextKey{}).(Principal)
	return principal, ok
}

// writeUnauthorized sends a generic Bearer challenge without exposing token details.
func writeUnauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	response.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", ErrUnauthenticated.Error())
}
