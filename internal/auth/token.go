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
	jwt.RegisteredClaims
}

// signToken creates an HS256 JWT scoped to a session and token type.
func (s *Service) signToken(accountID, sessionID, tokenID, tokenType string, issuedAt, expiresAt time.Time) (string, error) {
	claims := tokenClaims{
		SessionID: sessionID,
		TokenType: tokenType,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    s.tokenConfig.Issuer,
			Subject:   accountID,
			Audience:  jwt.ClaimStrings{s.tokenConfig.Audience},
			ID:        tokenID,
			IssuedAt:  jwt.NewNumericDate(issuedAt),
			ExpiresAt: jwt.NewNumericDate(expiresAt),
		},
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(s.tokenConfig.Secret))
}

// issueTokens signs new credentials without extending the session's absolute expiry.
func (s *Service) issueTokens(accountID, sessionID, refreshID string, now, sessionExpiry time.Time) (TokenResponse, RefreshToken, error) {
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
	sessionToken, err := s.signToken(accountID, sessionID, uuid.NewString(), "session", now, accessExpiry)
	if err != nil {
		return TokenResponse{}, RefreshToken{}, fmt.Errorf("sign session token: %w", err)
	}
	refreshToken, err := s.signToken(accountID, sessionID, refreshID, "refresh", now, refreshExpiry)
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
		SessionID: sessionID,
		TokenHash: hashToken(refreshToken),
		IssuedAt:  now,
		ExpiresAt: refreshExpiry,
	}
	return response, refresh, nil
}

// parseRefreshToken validates the signature, scope, identifiers, and lifetime of a refresh JWT.
func (s *Service) parseRefreshToken(raw string) (*tokenClaims, error) {
	if err := s.tokenConfig.validate(); err != nil {
		return nil, err
	}
	if raw == "" || len(raw) > 4096 {
		return nil, ErrInvalidRefresh
	}
	claims := &tokenClaims{}
	token, err := jwt.ParseWithClaims(raw, claims, func(token *jwt.Token) (any, error) {
		return []byte(s.tokenConfig.Secret), nil
	}, jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer(s.tokenConfig.Issuer),
		jwt.WithAudience(s.tokenConfig.Audience), jwt.WithExpirationRequired(), jwt.WithIssuedAt())
	if err != nil || !token.Valid || claims.TokenType != "refresh" || claims.IssuedAt == nil ||
		!claims.ExpiresAt.After(claims.IssuedAt.Time) {
		return nil, ErrInvalidRefresh
	}
	for _, id := range []string{claims.Subject, claims.SessionID, claims.ID} {
		if _, err := uuid.Parse(id); err != nil {
			return nil, ErrInvalidRefresh
		}
	}
	return claims, nil
}

// hashToken computes the hash stored in place of a raw refresh JWT.
func hashToken(raw string) string {
	hash := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(hash[:])
}
