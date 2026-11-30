package auth

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// TestRegisterInvalid checks invalid fields never reach the repository.
func TestRegisterInvalid(t *testing.T) {
	valid := RegisterPayload{Username: "alice", DisplayName: "Alice", Password: "a-long-password"}
	tests := []RegisterPayload{
		{Username: "ab", DisplayName: valid.DisplayName, Password: valid.Password},
		{Username: "not valid", DisplayName: valid.DisplayName, Password: valid.Password},
		{Username: strings.Repeat("a", 33), DisplayName: valid.DisplayName, Password: valid.Password},
		{Username: valid.Username, DisplayName: " \t ", Password: valid.Password},
		{Username: valid.Username, DisplayName: strings.Repeat("a", 51), Password: valid.Password},
		{Username: valid.Username, DisplayName: valid.DisplayName, Password: strings.Repeat("a", 7)},
		{Username: valid.Username, DisplayName: valid.DisplayName, Password: strings.Repeat("a", 25)},
	}
	service := NewService(nil, TokenConfig{})
	for i, payload := range tests {
		_, err := service.register(context.Background(), payload)
		if !errors.Is(err, ErrInvalidRegistration) {
			t.Errorf("case %d: expected validation error, got %v", i, err)
		}
	}
}

// TestLoginInvalid checks malformed credentials are rejected before database access.
func TestLoginInvalid(t *testing.T) {
	service := NewService(nil, TokenConfig{})
	for _, payload := range []LoginPayload{
		{},
		{Username: "alice"},
		{Username: "bad username", Password: "a-long-password"},
		{Username: "alice", Password: strings.Repeat("a", 7)},
		{Username: "alice", Password: strings.Repeat("a", 25)},
	} {
		_, err := service.login(t.Context(), payload, "", "")
		if !errors.Is(err, ErrInvalidLogin) {
			t.Errorf("expected invalid login, got %v", err)
		}
	}
}
