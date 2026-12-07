// Package agent manages standalone agent profiles.
package agent

import "time"

// Profile is the private configuration of a standalone agent.
type Profile struct {
	ID            string    `json:"id"`
	Username      string    `json:"username"`
	DisplayName   string    `json:"display_name"`
	ManagedBy     string    `json:"managed_by"`
	TechSubject   string    `json:"tech_subject"`
	PersonaPrompt string    `json:"persona_prompt"`
	Enabled       bool      `json:"enabled"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// ProfileSummary is the agent identity shown to signed-in users.
type ProfileSummary struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	TechSubject string `json:"tech_subject"`
	Enabled     bool   `json:"enabled"`
}

type createPayload struct {
	Username      string  `json:"username"`
	DisplayName   *string `json:"display_name"`
	TechSubject   *string `json:"tech_subject"`
	PersonaPrompt *string `json:"persona_prompt"`
}

type updatePayload struct {
	DisplayName   *string `json:"display_name"`
	TechSubject   *string `json:"tech_subject"`
	PersonaPrompt *string `json:"persona_prompt"`
	Enabled       *bool   `json:"enabled"`
}
