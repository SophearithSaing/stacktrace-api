package auth

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"golang.org/x/crypto/argon2"
)

// TestHashPassword checks the encoded Argon2id parameters, salt, and hash.
func TestHashPassword(t *testing.T) {
	password := "a-long-password"
	parts := strings.Split(hashPassword(password), "$")
	if len(parts) != 6 || parts[1] != "argon2id" || parts[2] != "v=19" || parts[3] != "m=65536,t=3,p=2" {
		t.Fatal("unexpected password hash format")
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) != 16 {
		t.Fatal("invalid password salt")
	}
	want := argon2.IDKey([]byte(password), salt, 3, 64*1024, 2, 32)
	if parts[5] != base64.RawStdEncoding.EncodeToString(want) {
		t.Error("stored hash does not match the password")
	}
}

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
	service := NewService(nil)
	for i, payload := range tests {
		_, err := service.Register(context.Background(), payload)
		if !errors.Is(err, ErrInvalidRegistration) {
			t.Errorf("case %d: expected validation error, got %v", i, err)
		}
	}
}

// TestHashPasswordSalt checks repeated passwords receive distinct random salts.
func TestHashPasswordSalt(t *testing.T) {
	first := hashPassword("a-long-password")
	second := hashPassword("a-long-password")
	if first == second {
		t.Error("identical passwords received identical hashes")
	}
}
