package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

// TokenConfig holds JWT signing settings and token lifetimes.
type TokenConfig struct {
	Secret          string
	Issuer          string
	Audience        string
	AccessLifetime  time.Duration
	RefreshLifetime time.Duration
}

// validate checks that signing settings and token lifetimes are usable.
func (c TokenConfig) validate() error {
	if c.Secret == "" || c.Issuer == "" || c.Audience == "" ||
		c.AccessLifetime < time.Second || c.RefreshLifetime < time.Second {
		return errors.New("invalid JWT configuration")
	}
	return nil
}

type tokenClaims struct {
	SessionID string `json:"sid"`
	TokenType string `json:"token_type"`
	Role      Role   `json:"role,omitempty"`
	jwt.RegisteredClaims
}

var errInvalidToken = errors.New("invalid token")

// signToken creates an HS256 JWT scoped to a session and token type.
func (s *Service) signToken(principal Principal, tokenID, tokenType string, issuedAt, expiresAt time.Time) (string, error) {
	claims := tokenClaims{
		SessionID: principal.SessionID,
		TokenType: tokenType,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    s.tokenConfig.Issuer,
			Subject:   principal.AccountID,
			Audience:  jwt.ClaimStrings{s.tokenConfig.Audience},
			ID:        tokenID,
			IssuedAt:  jwt.NewNumericDate(issuedAt),
			ExpiresAt: jwt.NewNumericDate(expiresAt),
		},
	}
	if tokenType == "session" {
		claims.Role = principal.Role
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(s.tokenConfig.Secret))
}

// issueTokens signs new credentials without extending the session's absolute expiry.
func (s *Service) issueTokens(principal Principal, refreshID string, now, sessionExpiry time.Time) (TokenResponse, RefreshToken, error) {
	if err := s.tokenConfig.validate(); err != nil {
		return TokenResponse{}, RefreshToken{}, err
	}
	refreshExpiry := now.Add(s.tokenConfig.RefreshLifetime).Truncate(time.Second)
	if refreshExpiry.After(sessionExpiry) {
		refreshExpiry = sessionExpiry
	}
	accessExpiry := now.Add(s.tokenConfig.AccessLifetime).Truncate(time.Second)
	if accessExpiry.After(refreshExpiry) {
		accessExpiry = refreshExpiry
	}
	if !accessExpiry.After(now) || !refreshExpiry.After(now) {
		return TokenResponse{}, RefreshToken{}, ErrInvalidRefresh
	}
	sessionToken, err := s.signToken(principal, uuid.NewString(), "session", now, accessExpiry)
	if err != nil {
		return TokenResponse{}, RefreshToken{}, fmt.Errorf("sign session token: %w", err)
	}
	refreshToken, err := s.signToken(principal, refreshID, "refresh", now, refreshExpiry)
	if err != nil {
		return TokenResponse{}, RefreshToken{}, fmt.Errorf("sign refresh token: %w", err)
	}
	response := TokenResponse{
		SessionToken:     sessionToken,
		RefreshToken:     refreshToken,
		TokenType:        "Bearer",
		ExpiresIn:        int64(accessExpiry.Sub(now).Seconds()),
		RefreshExpiresIn: int64(refreshExpiry.Sub(now).Seconds()),
	}
	refresh := RefreshToken{
		ID:        refreshID,
		SessionID: principal.SessionID,
		TokenHash: hashToken(refreshToken),
		IssuedAt:  now,
		ExpiresAt: refreshExpiry,
	}
	return response, refresh, nil
}

// parseToken validates a JWT's signature, purpose, scope, identifiers, and lifetime.
func (s *Service) parseToken(raw, tokenType string) (*tokenClaims, error) {
	if err := s.tokenConfig.validate(); err != nil {
		return nil, err
	}
	if raw == "" || len(raw) > 4096 {
		return nil, errInvalidToken
	}
	claims := &tokenClaims{}
	token, err := jwt.ParseWithClaims(raw, claims, func(token *jwt.Token) (any, error) {
		return []byte(s.tokenConfig.Secret), nil
	}, jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer(s.tokenConfig.Issuer),
		jwt.WithAudience(s.tokenConfig.Audience), jwt.WithExpirationRequired(), jwt.WithIssuedAt())
	if err != nil || !token.Valid || claims.TokenType != tokenType || claims.IssuedAt == nil ||
		!claims.ExpiresAt.After(claims.IssuedAt.Time) {
		return nil, errInvalidToken
	}
	for _, id := range []string{claims.Subject, claims.SessionID, claims.ID} {
		if _, err := uuid.Parse(id); err != nil {
			return nil, errInvalidToken
		}
	}
	if tokenType == "session" && claims.Role != RoleUser && claims.Role != RoleAdmin {
		return nil, errInvalidToken
	}
	return claims, nil
}

// parseRefreshToken accepts refresh JWTs and maps invalid claims to a refresh error.
func (s *Service) parseRefreshToken(raw string) (*tokenClaims, error) {
	claims, err := s.parseToken(raw, "refresh")
	if errors.Is(err, errInvalidToken) {
		return nil, ErrInvalidRefresh
	}
	return claims, err
}

// hashToken computes the hash stored in place of a raw refresh JWT.
func hashToken(raw string) string {
	hash := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(hash[:])
}
