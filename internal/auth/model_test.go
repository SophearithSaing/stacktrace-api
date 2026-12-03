package auth

import (
	"encoding/json"
	"testing"
)

// TestModelJSONExcludesHashes checks stored credentials cannot leak through JSON.
func TestModelJSONExcludesHashes(t *testing.T) {
	hash := "private-hash"
	tests := []struct {
		name  string
		model any
		key   string
	}{
		{
			name:  "account",
			model: Account{ID: "account-id", PasswordHash: &hash},
			key:   "password_hash",
		},
		{
			name:  "refresh token",
			model: RefreshToken{ID: "token-id", TokenHash: hash},
			key:   "token_hash",
		},
		{
			name:  "token response",
			model: TokenResponse{SessionToken: "session", RefreshToken: hash},
			key:   "refresh_token",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data, err := json.Marshal(tt.model)
			if err != nil {
				t.Fatal(err)
			}

			var fields map[string]json.RawMessage
			if err := json.Unmarshal(data, &fields); err != nil {
				t.Fatal(err)
			}
			if _, exists := fields[tt.key]; exists {
				t.Errorf("JSON contains %s", tt.key)
			}
			for key, value := range fields {
				var text string
				if err := json.Unmarshal(value, &text); err == nil && text == hash {
					t.Errorf("JSON contains a credential hash in %s", key)
				}
			}
		})
	}
}
