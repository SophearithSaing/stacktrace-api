package auth

import (
	"context"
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

// ErrInvalidRefresh covers invalid, expired, revoked, or reused refresh credentials.
var ErrInvalidRefresh = errors.New("invalid refresh token")

// ErrUnauthenticated indicates missing or invalid session JWT credentials.
var ErrUnauthenticated = errors.New("authentication required")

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
	if !validPasswordLength(payload.Password) {
		return Account{}, fmt.Errorf("%w: password must contain 8–24 characters", ErrInvalidRegistration)
	}

	hash := hashPassword(payload.Password)
	return s.repo.createAccount(ctx, strings.ToLower(payload.Username), displayName, hash)
}

// BootstrapAdmin creates the first admin if the accounts table is empty.
func (s *Service) BootstrapAdmin(ctx context.Context, password string) error {
	hasAccounts, err := s.repo.hasAccounts(ctx)
	if err != nil || hasAccounts {
		return err
	}
	if strings.TrimSpace(password) == "" {
		return errors.New("ADMIN_PASSWORD is required when the accounts table is empty")
	}
	if !validPasswordLength(password) {
		return errors.New("ADMIN_PASSWORD must contain 8–24 characters")
	}
	_, err = s.repo.createAdmin(ctx, "admin", "Admin", hashPassword(password))
	if errors.Is(err, ErrUsernameTaken) {
		return nil
	}
	return err
}

// validPasswordLength checks the password length used by registration and login.
func validPasswordLength(password string) bool {
	length := utf8.RuneCountInString(password)
	return length >= 8 && length <= 24
}

// login verifies human credentials and persists a session before returning tokens.
func (s *Service) login(ctx context.Context, payload LoginPayload, userAgent, ipAddress string) (TokenResponse, error) {
	if !usernamePattern.MatchString(payload.Username) {
		return TokenResponse{}, fmt.Errorf("%w: username must contain 3–32 letters, digits, or underscores", ErrInvalidLogin)
	}
	if !validPasswordLength(payload.Password) {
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
	matches, err := verifyPassword(payload.Password, account.PasswordHash)
	if err != nil {
		return TokenResponse{}, fmt.Errorf("verify password: %w", err)
	}
	if !matches {
		return TokenResponse{}, ErrInvalidCredentials
	}
	if err := s.tokenConfig.validate(); err != nil {
		return TokenResponse{}, err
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
	principal := Principal{
		AccountID: account.ID,
		SessionID: session.ID,
		Role:      account.Role,
	}
	tokens, refresh, err := s.issueTokens(principal, uuid.NewString(), now, session.ExpiresAt)
	if err != nil {
		return TokenResponse{}, err
	}
	if err := s.repo.createSession(ctx, session, refresh); err != nil {
		return TokenResponse{}, err
	}
	return tokens, nil
}

// refresh rotates a valid refresh token within its original login session.
func (s *Service) refresh(ctx context.Context, raw string) (TokenResponse, error) {
	claims, err := s.parseRefreshToken(raw)
	if err != nil {
		return TokenResponse{}, err
	}
	session, role, err := s.repo.findRefreshSession(ctx, claims.SessionID, claims.Subject)
	if err != nil {
		return TokenResponse{}, err
	}
	now := time.Now().UTC().Truncate(time.Second)
	principal := Principal{
		AccountID: claims.Subject,
		SessionID: session.ID,
		Role:      role,
	}
	tokens, next, err := s.issueTokens(principal, uuid.NewString(), now, session.ExpiresAt)
	if err != nil {
		return TokenResponse{}, err
	}
	next.ParentTokenID = &claims.ID
	if err := s.repo.rotateRefreshToken(ctx, claims.Subject, claims.ID, hashToken(raw), next); err != nil {
		return TokenResponse{}, err
	}
	return tokens, nil
}

// logout revokes the session identified by a valid stored refresh token.
func (s *Service) logout(ctx context.Context, raw string) error {
	claims, err := s.parseRefreshToken(raw)
	if errors.Is(err, ErrInvalidRefresh) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.repo.revokeSession(ctx, claims.Subject, claims.SessionID, claims.ID, hashToken(raw))
}

// me returns the authenticated account's current profile.
func (s *Service) me(ctx context.Context, accountID string) (Account, error) {
	return s.repo.findAccountByID(ctx, accountID)
}

// authenticate establishes identity from signed claims without database access.
func (s *Service) authenticate(raw string) (Principal, error) {
	claims, err := s.parseToken(raw, "session")
	if errors.Is(err, errInvalidToken) {
		return Principal{}, ErrUnauthenticated
	}
	if err != nil {
		return Principal{}, err
	}
	return Principal{
		AccountID: claims.Subject,
		SessionID: claims.SessionID,
		Role:      claims.Role,
	}, nil
}
