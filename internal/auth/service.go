package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// ErrInvalidRegistration indicates invalid account registration fields.
var ErrInvalidRegistration = errors.New("invalid registration")

// ErrInvalidLogin indicates malformed login credentials.
var ErrInvalidLogin = errors.New("invalid login")

// ErrInvalidCredentials deliberately does not distinguish unknown users from wrong passwords.
var ErrInvalidCredentials = errors.New("invalid username or password")

var usernamePattern = regexp.MustCompile(`^[a-zA-Z0-9_]{3,32}$`)

// Service manages registration, credentials, and login sessions.
type Service struct {
	repo        *Repository
	tokenConfig TokenConfig
}

// NewService creates an authentication service with its repository and token settings.
func NewService(repo *Repository, tokenConfig TokenConfig) *Service {
	return &Service{repo: repo, tokenConfig: tokenConfig}
}

// register creates a human account without starting a login session.
func (s *Service) register(ctx context.Context, payload RegisterPayload) (Account, error) {
	if !usernamePattern.MatchString(payload.Username) {
		return Account{}, fmt.Errorf("%w: username must contain 3–32 letters, digits, or underscores", ErrInvalidRegistration)
	}
	displayName := strings.TrimSpace(payload.DisplayName)
	if length := utf8.RuneCountInString(displayName); length < 1 || length > 50 {
		return Account{}, fmt.Errorf("%w: display_name must contain 1–50 characters", ErrInvalidRegistration)
	}
	if length := utf8.RuneCountInString(payload.Password); length < 8 || length > 24 {
		return Account{}, fmt.Errorf("%w: password must contain 8–24 characters", ErrInvalidRegistration)
	}

	hash := hashPassword(payload.Password)
	return s.repo.createAccount(ctx, strings.ToLower(payload.Username), displayName, hash)
}

// login verifies human credentials and persists a session before returning tokens.
func (s *Service) login(ctx context.Context, payload LoginPayload, userAgent, ipAddress string) (TokenResponse, error) {
	if !usernamePattern.MatchString(payload.Username) {
		return TokenResponse{}, fmt.Errorf("%w: username must contain 3–32 letters, digits, or underscores", ErrInvalidLogin)
	}
	if length := utf8.RuneCountInString(payload.Password); length < 8 || length > 24 {
		return TokenResponse{}, fmt.Errorf("%w: password must contain 8–24 characters", ErrInvalidLogin)
	}

	account, err := s.repo.findLoginAccount(ctx, strings.ToLower(payload.Username))
	if errors.Is(err, ErrInvalidCredentials) {
		// Keep a missing account's password work comparable to a wrong password.
		hashPassword(payload.Password)
		return TokenResponse{}, ErrInvalidCredentials
	}
	if err != nil {
		return TokenResponse{}, err
	}
	if account.PasswordHash == nil {
		return TokenResponse{}, ErrInvalidCredentials
	}
	matches, err := verifyPassword(payload.Password, *account.PasswordHash)
	if err != nil {
		return TokenResponse{}, fmt.Errorf("verify password: %w", err)
	}
	if !matches {
		return TokenResponse{}, ErrInvalidCredentials
	}
	if s.tokenConfig.Secret == "" || s.tokenConfig.Issuer == "" || s.tokenConfig.Audience == "" ||
		s.tokenConfig.AccessLifetime < time.Second || s.tokenConfig.RefreshLifetime < time.Second {
		return TokenResponse{}, errors.New("invalid JWT configuration")
	}

	now := time.Now().UTC().Truncate(time.Second)
	session := Session{
		ID:        uuid.NewString(),
		AccountID: account.ID,
		CreatedAt: now,
		ExpiresAt: now.Add(s.tokenConfig.RefreshLifetime).Truncate(time.Second),
	}
	if userAgent != "" {
		session.UserAgent = &userAgent
	}
	if ipAddress != "" {
		session.IPAddress = &ipAddress
	}
	refresh := RefreshToken{
		ID:        uuid.NewString(),
		SessionID: session.ID,
		IssuedAt:  now,
		ExpiresAt: session.ExpiresAt,
	}
	accessExpiry := now.Add(s.tokenConfig.AccessLifetime).Truncate(time.Second)
	if accessExpiry.After(session.ExpiresAt) {
		accessExpiry = session.ExpiresAt
	}
	sessionToken, err := s.signToken(account.ID, session.ID, uuid.NewString(), "session", now, accessExpiry)
	if err != nil {
		return TokenResponse{}, fmt.Errorf("sign session token: %w", err)
	}
	refreshToken, err := s.signToken(account.ID, session.ID, refresh.ID, "refresh", now, refresh.ExpiresAt)
	if err != nil {
		return TokenResponse{}, fmt.Errorf("sign refresh token: %w", err)
	}
	hash := sha256.Sum256([]byte(refreshToken))
	refresh.TokenHash = hex.EncodeToString(hash[:])
	if err := s.repo.createSession(ctx, session, refresh); err != nil {
		return TokenResponse{}, err
	}

	return TokenResponse{
		SessionToken:     sessionToken,
		RefreshToken:     refreshToken,
		TokenType:        "Bearer",
		ExpiresIn:        int64(accessExpiry.Sub(now).Seconds()),
		RefreshExpiresIn: int64(refresh.ExpiresAt.Sub(now).Seconds()),
	}, nil
}
