package auth

import (
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// TokenConfig holds JWT signing settings and token lifetimes.
type TokenConfig struct {
	Secret          string
	Issuer          string
	Audience        string
	AccessLifetime  time.Duration
	RefreshLifetime time.Duration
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
