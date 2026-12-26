package agentjob

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"time"

	"stacktrace-api/internal/social"

	"github.com/jackc/pgx/v5"
)

// GenerationRequest contains the context needed to produce content for a fixed action.
type GenerationRequest struct {
	Action         ActionType
	Trigger        TriggerType
	TechSubject    string
	PersonaPrompt  string
	Instructions   string
	SourceBody     *string
	SourceUsername string
	ThreadContext  []ThreadPost
}

// Generator produces an action payload without executing it.
type Generator interface {
	Generate(context.Context, GenerationRequest) (json.RawMessage, error)
}

// Worker claims and executes persisted agent jobs.
type Worker struct {
	repo      *Repository
	social    *social.Service
	generator Generator
}

// NewWorker creates a worker for manual and automatic jobs.
func NewWorker(repo *Repository, socialService *social.Service, generator Generator) *Worker {
	return &Worker{repo: repo, social: socialService, generator: generator}
}

// Run processes available jobs until the context is canceled.
func (w *Worker) Run(ctx context.Context) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if err := w.scheduleNext(ctx); err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, "agent scheduler failed", "error", err)
		}
		worked, err := w.processNext(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			slog.ErrorContext(ctx, "agent worker failed", "error", err)
		}
		if worked && err == nil {
			timer.Reset(0)
		} else {
			timer.Reset(time.Second)
		}
	}
}

// processNext claims one job and records the outcome if the lease is still current.
func (w *Worker) processNext(ctx context.Context) (bool, error) {
	attemptCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	claim, err := w.repo.claimJob(attemptCtx)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("claim agent job: %w", err)
	}
	message, err := w.executeJob(attemptCtx, claim)
	if err == nil || errors.Is(err, errJobClaimLost) || ctx.Err() != nil {
		return true, nil
	}

	status := jobFailed
	lastError := &message
	if errors.Is(err, social.ErrAgentUnavailable) || errors.Is(err, errRuleDisabled) {
		status = jobPending
		lastError = nil
	} else {
		logger := slog.With(
			slog.String("job_id", claim.ID),
			slog.String("agent_id", claim.AgentID),
			slog.String("action_type", string(claim.ActionType)),
			slog.String("trigger_type", string(claim.TriggerType)),
			slog.Int("attempt", claim.Attempts),
		)
		if claim.SourcePostID != nil {
			logger = logger.With("source_post_id", *claim.SourcePostID)
		}
		logger.ErrorContext(ctx, "agent job attempt failed", "summary", message, "error", err)
	}
	finishCtx, finishCancel := context.WithTimeout(ctx, 5*time.Second)
	defer finishCancel()
	if err := w.repo.endJobAttempt(finishCtx, claim, status, lastError); err != nil && !errors.Is(err, errJobClaimLost) {
		return true, fmt.Errorf("record outcome for agent job %s: %w", claim.ID, err)
	}
	return true, nil
}

// executeJob generates and stores content before opening the social write transaction.
func (w *Worker) executeJob(ctx context.Context, claim claimedJob) (string, error) {
	if claim.sourceBody == nil && (claim.ActionType == CreateReply || claim.ActionType == AddReaction) {
		return "target post is missing or deleted", social.ErrPostNotFound
	}
	payload := claim.ActionPayload
	// Regenerate older saved reactions that are outside the current allowlist.
	if payload != nil && (claim.ActionType == AddReaction || claim.ActionType == RemoveReaction) {
		if _, err := validateActionPayload(claim.ActionType, payload); err != nil {
			payload = nil
		}
	}
	if payload == nil {
		input := GenerationRequest{
			Action:         claim.ActionType,
			Trigger:        claim.TriggerType,
			TechSubject:    claim.techSubject,
			PersonaPrompt:  claim.personaPrompt,
			Instructions:   claim.Instructions,
			SourceBody:     claim.sourceBody,
			SourceUsername: claim.sourceUsername,
		}
		if claim.ActionType == CreateReply && claim.SourcePostID != nil {
			ancestors, err := w.repo.replyAncestors(ctx, *claim.SourcePostID)
			if err != nil {
				return "could not load reply context", err
			}
			input.ThreadContext = ancestors
		}
		raw, err := w.generator.Generate(ctx, input)
		if err != nil {
			return generationErrorMessage(err), err
		}
		payload, err = validateActionPayload(claim.ActionType, raw)
		if err != nil {
			return "Together generated invalid action content", err
		}
		if err := w.repo.saveJobPayload(ctx, claim, payload); err != nil {
			return "could not save action content", err
		}
	}
	err := w.applyJob(ctx, claim, payload)
	switch {
	case err == nil:
		return "", nil
	case errors.Is(err, social.ErrPostNotFound), errors.Is(err, social.ErrPostDeleted),
		errors.Is(err, social.ErrInvalidMentions):
		return err.Error(), err
	default:
		return "could not apply the action", err
	}
}

// validateActionPayload decodes only the fields allowed for the job's fixed action.
func validateActionPayload(action ActionType, raw json.RawMessage) (json.RawMessage, error) {
	switch action {
	case CreatePost, CreateReply:
		var payload social.PostPayload
		if err := decodeActionPayload(raw, &payload); err != nil {
			return nil, err
		}
		validated, err := social.ValidatePostPayload(payload)
		if err != nil && (len(payload.MentionedAccountIDs) > 0 || len(payload.MentionedAgentIDs) > 0) {
			validated, err = social.ValidatePostPayload(social.PostPayload{Body: payload.Body})
		}
		if err != nil {
			return nil, err
		}
		return json.Marshal(validated)
	case AddReaction, RemoveReaction:
		var payload reactionPayload
		if err := decodeActionPayload(raw, &payload); err != nil {
			return nil, err
		}
		if !slices.Contains(agentReactionTypes, payload.ReactionType) {
			return nil, invalidJobError("unsupported agent reaction_type")
		}
		return json.Marshal(payload)
	default:
		return nil, invalidJobError("invalid action_type")
	}
}

// decodeActionPayload rejects unexpected keys and trailing data.
func decodeActionPayload(raw json.RawMessage, dst any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		return errors.New("expected one action payload")
	}
	return nil
}

// applyJob commits the social write and its job result together.
func (w *Worker) applyJob(ctx context.Context, claim claimedJob, payload json.RawMessage) error {
	tx, err := w.repo.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := lockJobClaim(ctx, tx, claim); err != nil {
		return err
	}
	if err := requireEnabledRule(ctx, tx, claim.RuleID); err != nil {
		return err
	}
	result, err := w.applyAction(ctx, tx, claim, payload)
	if err != nil {
		return err
	}
	if err := completeJob(ctx, tx, claim, result); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// applyAction uses the social service to write exactly the action recorded on the job.
func (w *Worker) applyAction(ctx context.Context, tx pgx.Tx, claim claimedJob, raw json.RawMessage) (*string, error) {
	switch claim.ActionType {
	case CreatePost, CreateReply:
		var payload social.PostPayload
		if err := json.Unmarshal(raw, &payload); err != nil {
			return nil, err
		}
		var parentID *string
		if claim.ActionType == CreateReply {
			parentID = claim.SourcePostID
			if parentID == nil {
				return nil, invalidJobError("reply target is missing")
			}
		}
		trigger := social.PostTriggerContext{
			ExchangeID: claim.exchangeID,
			Depth:      claim.triggerDepth,
		}
		post, err := w.social.CreateAgentPost(ctx, tx, claim.AgentID, parentID, payload, trigger)
		if err == social.ErrInvalidMentions {
			// Only retry the unwrapped recipient error raised before the insert.
			post, err = w.social.CreateAgentPost(
				ctx,
				tx,
				claim.AgentID,
				parentID,
				social.PostPayload{Body: payload.Body},
				trigger,
			)
		}
		if err != nil {
			return nil, err
		}
		return &post.ID, nil
	case AddReaction, RemoveReaction:
		var payload reactionPayload
		if err := json.Unmarshal(raw, &payload); err != nil {
			return nil, err
		}
		if claim.SourcePostID == nil {
			return nil, invalidJobError("reaction target is missing")
		}
		return nil, w.social.SetAgentReaction(
			ctx,
			tx,
			claim.AgentID,
			*claim.SourcePostID,
			payload.ReactionType,
			claim.ActionType == AddReaction,
		)
	default:
		return nil, invalidJobError("invalid action_type")
	}
}
