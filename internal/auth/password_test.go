package auth

import (
	"encoding/base64"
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

// TestHashPasswordSalt checks repeated passwords receive distinct random salts.
func TestHashPasswordSalt(t *testing.T) {
	first := hashPassword("a-long-password")
	second := hashPassword("a-long-password")
	if first == second {
		t.Error("identical passwords received identical hashes")
	}
}

// TestVerifyPassword checks correct and incorrect passwords against a stored hash.
func TestVerifyPassword(t *testing.T) {
	hash := hashPassword("a-long-password")
	for _, tt := range []struct {
		password string
		want     bool
	}{
		{"a-long-password", true},
		{"wrong-password", false},
	} {
		matches, err := verifyPassword(tt.password, hash)
		if err != nil {
			t.Fatal(err)
		}
		if matches != tt.want {
			t.Errorf("password match = %v, want %v", matches, tt.want)
		}
	}
}

// TestVerifyPasswordInvalidHash checks malformed or unsupported hashes fail safely.
func TestVerifyPasswordInvalidHash(t *testing.T) {
	hash := hashPassword("a-long-password")
	for _, encoded := range []string{
		"",
		"not-a-hash",
		strings.Replace(hash, "v=19", "v=18", 1),
		strings.Replace(hash, "m=65536", "m=4294967295", 1),
		strings.Replace(hash, "$argon2id$", "$argon2i$", 1),
		"$argon2id$v=19$m=65536,t=3,p=2$invalid$invalid",
		strings.Join(strings.Split(hash, "$")[:5], "$") + "$invalid",
	} {
		matches, err := verifyPassword("a-long-password", encoded)
		if err == nil || matches {
			t.Error("expected malformed hash rejection")
		}
	}
}
