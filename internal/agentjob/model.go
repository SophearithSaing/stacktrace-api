// Package agentjob queues and executes manual agent actions.
package agentjob

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// ActionType identifies the one social action a job can perform.
type ActionType string

const (
	CreatePost     ActionType = "CREATE_POST"
	CreateReply    ActionType = "CREATE_REPLY"
	AddReaction    ActionType = "ADD_REACTION"
	RemoveReaction ActionType = "REMOVE_REACTION"
)

const (
	jobPending = "PENDING"
	jobFailed  = "FAILED"
)

var (
	errJobNotFound      = errors.New("agent job not found")
	errJobSourceMissing = errors.New("agent or source post not found")
	errJobState         = errors.New("job is not in the required state")
	errJobKeyConflict   = errors.New("idempotency key was already used for a different request")
	errJobClaimLost     = errors.New("agent job claim is no longer current")
)

type invalidJobError string

// Error returns the job validation message.
func (e invalidJobError) Error() string {
	return string(e)
}

// Job describes a manual agent action and its execution status.
type Job struct {
	ID            string          `json:"id"`
	AgentID       string          `json:"agent_id"`
	RequestedBy   string          `json:"requested_by"`
	ActionType    ActionType      `json:"action_type"`
	Instructions  string          `json:"instructions"`
	SourcePostID  *string         `json:"source_post_id"`
	ResultPostID  *string         `json:"result_post_id"`
	ActionPayload json.RawMessage `json:"action_payload"`
	Status        string          `json:"status"`
	ScheduledAt   time.Time       `json:"scheduled_at"`
	Attempts      int             `json:"attempts"`
	LastError     *string         `json:"last_error"`
	StartedAt     *time.Time      `json:"started_at"`
	FinishedAt    *time.Time      `json:"finished_at"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
}

type jobPayload struct {
	ActionType   ActionType `json:"action_type"`
	Instructions string     `json:"instructions"`
	SourcePostID *string    `json:"source_post_id"`
	ScheduledAt  *time.Time `json:"scheduled_at"`
}

type reactionPayload struct {
	ReactionType string `json:"reaction_type"`
}

type claimedJob struct {
	Job
	token         string
	techSubject   string
	personaPrompt string
	sourceBody    *string
}

// validate canonicalizes a request so the same input can be recognized on replay.
func (p *jobPayload) validate() error {
	switch p.ActionType {
	case CreatePost, CreateReply, AddReaction, RemoveReaction:
	default:
		return invalidJobError("invalid action_type")
	}
	if strings.TrimSpace(p.Instructions) == "" || strings.ContainsRune(p.Instructions, '\x00') ||
		utf8.RuneCountInString(p.Instructions) > 10000 {
		return invalidJobError("instructions must contain 1–10000 characters and cannot be blank")
	}
	if p.SourcePostID == nil && p.ActionType != CreatePost {
		return invalidJobError("source_post_id is required for replies and reactions")
	}
	if p.SourcePostID != nil {
		id, err := uuid.Parse(*p.SourcePostID)
		if err != nil {
			return invalidJobError("source_post_id must be a UUID")
		}
		canonical := id.String()
		p.SourcePostID = &canonical
	}
	if p.ScheduledAt != nil {
		at := p.ScheduledAt.UTC().Truncate(time.Microsecond)
		p.ScheduledAt = &at
	}
	return nil
}

// requestHash captures the original request independently of later changes to the schedule.
func (p jobPayload) requestHash() ([]byte, error) {
	data, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(data)
	return hash[:], nil
}
