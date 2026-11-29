package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// ErrInvalidRegistration indicates invalid account registration fields.
var ErrInvalidRegistration = errors.New("invalid registration")

var usernamePattern = regexp.MustCompile(`^[a-zA-Z0-9_]{3,32}$`)

// Service validates registration and manages password hashing.
type Service struct {
	repo *Repository
}

// NewService creates an authentication service using the supplied repository.
func NewService(repo *Repository) *Service {
	return &Service{repo: repo}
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

// hashPassword encodes a salted Argon2id hash with its verification parameters.
func hashPassword(password string) string {
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	hash := argon2.IDKey([]byte(password), salt, 3, 64*1024, 2, 32)
	return fmt.Sprintf("$argon2id$v=%d$m=65536,t=3,p=2$%s$%s",
		argon2.Version,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(hash),
	)
}
