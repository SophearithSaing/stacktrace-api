package agentjob

import (
	"context"
	"strings"
)

// Service manages manual agent jobs.
type Service struct {
	repo *Repository
}

// NewService creates a service for the agent job queue.
func NewService(repo *Repository) *Service {
	return &Service{repo: repo}
}

// enqueueJob validates one manual action and its idempotency key.
func (s *Service) enqueueJob(ctx context.Context, agentID, adminID, key string, payload jobPayload) (Job, bool, error) {
	if len(key) == 0 || len(key) > 128 || strings.ContainsFunc(key, func(r rune) bool {
		return r < '!' || r > '~'
	}) {
		return Job{}, false, invalidJobError("Idempotency-Key must contain 1–128 visible ASCII characters")
	}
	if err := payload.validate(); err != nil {
		return Job{}, false, err
	}
	return s.repo.enqueueJob(ctx, agentID, adminID, key, payload)
}

// getJob returns the state of a job belonging to the supplied agent.
func (s *Service) getJob(ctx context.Context, agentID, jobID string) (Job, error) {
	return s.repo.findJob(ctx, agentID, jobID)
}

// scheduleJobNow makes a pending or failed job eligible to run now.
func (s *Service) scheduleJobNow(ctx context.Context, agentID, jobID, fromStatus string) (Job, error) {
	return s.repo.scheduleJobNow(ctx, agentID, jobID, fromStatus)
}

// listRules returns the configured rules for an agent.
func (s *Service) listRules(ctx context.Context, agentID string) ([]Rule, error) {
	return s.repo.listRules(ctx, agentID)
}

// createRule validates an agent rule before storing it.
func (s *Service) createRule(ctx context.Context, agentID string, payload rulePayload) (Rule, error) {
	if err := payload.validate(); err != nil {
		return Rule{}, err
	}
	return s.repo.createRule(ctx, agentID, payload, payload.initialDelay())
}

// replaceRule validates the replacement configuration and resets the schedule.
func (s *Service) replaceRule(ctx context.Context, agentID, ruleID string, payload rulePayload) (Rule, error) {
	if err := payload.validate(); err != nil {
		return Rule{}, err
	}
	return s.repo.replaceRule(ctx, agentID, ruleID, payload, payload.initialDelay())
}
