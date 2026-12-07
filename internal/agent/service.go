package agent

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

var usernamePattern = regexp.MustCompile(`^[a-zA-Z0-9_]{3,32}$`)

type invalidProfileError string

// Error returns the profile validation message.
func (e invalidProfileError) Error() string {
	return string(e)
}

// Service validates and manages agent profiles.
type Service struct {
	repo *Repository
}

// NewService creates an agent profile service.
func NewService(repo *Repository) *Service {
	return &Service{repo: repo}
}

// listSummaries returns agent identities available for tagging.
func (s *Service) listSummaries(ctx context.Context) ([]ProfileSummary, error) {
	return s.repo.listSummaries(ctx)
}

// list returns all non-deleted agent profiles.
func (s *Service) list(ctx context.Context) ([]Profile, error) {
	return s.repo.list(ctx)
}

// create validates a new profile and stores it under the current admin.
func (s *Service) create(ctx context.Context, adminID string, payload createPayload) (Profile, error) {
	if !usernamePattern.MatchString(payload.Username) {
		return Profile{}, invalidProfileError("username must contain 3–32 letters, digits, or underscores")
	}
	if err := validateProfileDetails(
		payload.DisplayName,
		payload.TechSubject,
		payload.PersonaPrompt,
		true,
	); err != nil {
		return Profile{}, err
	}
	payload.Username = strings.ToLower(payload.Username)
	return s.repo.create(ctx, adminID, payload)
}

// get returns the requested agent profile.
func (s *Service) get(ctx context.Context, id string) (Profile, error) {
	return s.repo.find(ctx, id)
}

// update validates and applies the supplied profile changes.
func (s *Service) update(ctx context.Context, id string, payload updatePayload) (Profile, error) {
	if payload.DisplayName == nil && payload.TechSubject == nil &&
		payload.PersonaPrompt == nil && payload.Enabled == nil {
		return Profile{}, invalidProfileError("at least one field is required")
	}
	if err := validateProfileDetails(
		payload.DisplayName,
		payload.TechSubject,
		payload.PersonaPrompt,
		false,
	); err != nil {
		return Profile{}, err
	}
	return s.repo.update(ctx, id, payload)
}

// validateProfileDetails checks supplied details and requires all fields on creation.
func validateProfileDetails(displayName, techSubject, personaPrompt *string, required bool) error {
	for _, field := range []struct {
		name  string
		value *string
		max   int
	}{
		{"display_name", displayName, 50},
		{"tech_subject", techSubject, 100},
		{"persona_prompt", personaPrompt, 10000},
	} {
		if field.value == nil {
			if required {
				return invalidProfileError(field.name + " is required")
			}
			continue
		}
		value := *field.value
		if strings.TrimSpace(value) == "" || strings.ContainsRune(value, '\x00') ||
			utf8.RuneCountInString(value) > field.max {
			message := fmt.Sprintf(
				"%s must contain 1–%d characters and cannot be blank",
				field.name,
				field.max,
			)
			return invalidProfileError(message)
		}
	}
	return nil
}
