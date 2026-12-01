package auth

import (
	"net/http"
	"time"
)

// CookieConfig controls refresh-cookie transport and cross-site behavior.
type CookieConfig struct {
	Secure   bool
	SameSite http.SameSite
}

// setRefreshCookie stores a refresh JWT without exposing it to JavaScript.
func (h *Handler) setRefreshCookie(w http.ResponseWriter, tokens TokenResponse) {
	http.SetCookie(w, &http.Cookie{
		Name:     "refresh_token",
		Value:    tokens.RefreshToken,
		Path:     "/api/v1/auth",
		HttpOnly: true,
		Secure:   h.cookieConfig.Secure,
		SameSite: h.cookieConfig.SameSite,
		MaxAge:   int(tokens.RefreshExpiresIn),
		Expires:  time.Now().UTC().Add(time.Duration(tokens.RefreshExpiresIn) * time.Second),
	})
}

// clearRefreshCookie removes a refresh cookie using its original scope.
func (h *Handler) clearRefreshCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     "refresh_token",
		Value:    "",
		Path:     "/api/v1/auth",
		HttpOnly: true,
		Secure:   h.cookieConfig.Secure,
		SameSite: h.cookieConfig.SameSite,
		MaxAge:   -1,
		Expires:  time.Unix(1, 0).UTC(),
	})
}
