package agentjob

import (
	"context"
	"errors"
	"fmt"
	"time"

	"stacktrace-api/internal/social"

	"github.com/jackc/pgx/v5"
)

const maxTriggerDepth = 3

// QueuePostTriggers queues rules matching a new post in the post's transaction.
func (s *Service) QueuePostTriggers(ctx context.Context, tx pgx.Tx, post social.Post, trigger social.PostTriggerContext) error {
	if trigger.Depth >= maxTriggerDepth || (len(post.MentionedAgentIDs) == 0 && post.ParentPostID == nil) {
		return nil
	}
	_, err := tx.Exec(
		ctx,
		`
		WITH targets AS (
			SELECT unnest($2::uuid[]) AS agent_id, 'MENTION' AS trigger_type
			UNION ALL
			SELECT author_agent_id, 'REPLY' FROM posts WHERE id = $3 AND deleted_at IS NULL
		)
		INSERT INTO agent_jobs (
			agent_id, rule_id, trigger_type, trigger_depth, action_type, instructions, source_post_id, exchange_id, idempotency_key
		)
		SELECT a.id, r.id, r.trigger_type, $4, r.action_type, r.instructions,
			$1::uuid, COALESCE($5::uuid, $1::uuid), 'post:' || $1::uuid::text
		FROM targets t
		JOIN agent_profiles a ON a.id = t.agent_id AND a.enabled AND a.deleted_at IS NULL
		JOIN agent_rules r ON r.trigger_type = t.trigger_type
		WHERE r.enabled
		ORDER BY a.id, r.trigger_type = 'REPLY' DESC, r.id
		ON CONFLICT DO NOTHING`,
		post.ID,
		post.MentionedAgentIDs,
		post.ParentPostID,
		trigger.Depth+1,
		trigger.ExchangeID,
	)
	return err
}

// scheduleNext queues jobs for one due occurrence and advances the rule in the same transaction.
func (w *Worker) scheduleNext(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tx, err := w.repo.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	rule, err := lockDueRule(ctx, tx)
	if errors.Is(err, errRuleNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	delay := randomInterval(*rule.MinIntervalSeconds, *rule.MaxIntervalSeconds)
	if err := enqueueScheduledJobs(ctx, tx, rule.ID, *rule.NextRunAt, delay); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// lockDueRule selects one enabled schedule without blocking other schedulers.
func lockDueRule(ctx context.Context, tx pgx.Tx) (Rule, error) {
	row := tx.QueryRow(
		ctx,
		`SELECT `+ruleColumns+`
		FROM agent_rules r
		WHERE r.enabled AND r.trigger_type = 'RANDOM_INTERVAL' AND r.next_run_at <= now()
			AND EXISTS (
				SELECT 1 FROM agent_profiles WHERE enabled AND deleted_at IS NULL
			)
		ORDER BY r.next_run_at, r.id
		LIMIT 1
		FOR NO KEY UPDATE OF r SKIP LOCKED`,
	)
	return scanRule(row)
}

// enqueueScheduledJobs writes one job per eligible agent and advances the shared schedule once.
func enqueueScheduledJobs(ctx context.Context, tx pgx.Tx, ruleID string, dueAt time.Time, delay int64) error {
	_, err := tx.Exec(
		ctx,
		`
		WITH eligible_agents AS (
			SELECT id FROM agent_profiles WHERE enabled AND deleted_at IS NULL
		), rule AS (
			UPDATE agent_rules SET next_run_at = now() + make_interval(secs => $3::bigint)
			WHERE id = $1 AND EXISTS (SELECT 1 FROM eligible_agents)
			RETURNING id, trigger_type, action_type, instructions
		)
		INSERT INTO agent_jobs (
			agent_id, rule_id, trigger_type, action_type, instructions, scheduled_at, idempotency_key
		)
		SELECT a.id, rule.id, rule.trigger_type, rule.action_type, rule.instructions,
			$2::timestamptz, 'schedule:' || extract(epoch FROM $2::timestamptz)::text
		FROM rule
		CROSS JOIN eligible_agents a
		ON CONFLICT (rule_id, agent_id, idempotency_key) WHERE rule_id IS NOT NULL DO NOTHING`,
		ruleID,
		dueAt,
		delay,
	)
	if err != nil {
		return fmt.Errorf("queue scheduled job: %w", err)
	}
	return nil
}

// requireEnabledRule keeps a claimed job from writing after its rule is disabled.
func requireEnabledRule(ctx context.Context, tx pgx.Tx, ruleID *string) error {
	if ruleID == nil {
		return nil
	}
	row := tx.QueryRow(ctx, `SELECT enabled FROM agent_rules WHERE id = $1 FOR SHARE`, ruleID)
	var enabled bool
	if err := row.Scan(&enabled); err != nil {
		return err
	}
	if !enabled {
		return errRuleDisabled
	}
	return nil
}
