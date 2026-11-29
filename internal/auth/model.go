// Package auth handles accounts and authentication sessions.
package auth

import "time"

// RegisterPayload contains the credentials and profile needed to create an account.
type RegisterPayload struct {
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Password    string `json:"password"`
}

// AccountType identifies a human or agent account.
type AccountType string

const (
	AccountTypeHuman AccountType = "HUMAN"
	AccountTypeAgent AccountType = "AGENT"
)

// Role defines an account's authorization level.
type Role string

const (
	RoleUser  Role = "USER"
	RoleAdmin Role = "ADMIN"
)

// Account represents a human or agent account.
type Account struct {
	ID           string      `json:"id"`
	Username     string      `json:"username"`
	DisplayName  string      `json:"display_name"`
	PasswordHash *string     `json:"-"`
	AccountType  AccountType `json:"account_type"`
	Role         Role        `json:"role"`
	CreatedAt    time.Time   `json:"created_at"`
	UpdatedAt    time.Time   `json:"updated_at"`
	DeletedAt    *time.Time  `json:"deleted_at"`
}

// Session represents a login session belonging to a human account.
type Session struct {
	ID        string     `json:"id"`
	AccountID string     `json:"account_id"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	RevokedAt *time.Time `json:"revoked_at"`
	UserAgent *string    `json:"user_agent"`
	IPAddress *string    `json:"ip_address"`
}

// RefreshToken represents a stored token hash and its rotation history.
type RefreshToken struct {
	ID            string     `json:"id"`
	SessionID     string     `json:"session_id"`
	TokenHash     string     `json:"-"`
	ParentTokenID *string    `json:"parent_token_id"`
	IssuedAt      time.Time  `json:"issued_at"`
	ExpiresAt     time.Time  `json:"expires_at"`
	ConsumedAt    *time.Time `json:"consumed_at"`
	RevokedAt     *time.Time `json:"revoked_at"`
}
