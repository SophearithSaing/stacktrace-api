package agentjob

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Repository stores agent jobs and rules in PostgreSQL.
type Repository struct {
	db *pgxpool.Pool
}

// NewRepository creates an agent job repository.
func NewRepository(db *pgxpool.Pool) *Repository {
	return &Repository{db: db}
}

const jobColumns = `
	j.id,
	j.agent_id,
	j.rule_id,
	j.trigger_type,
	j.requested_by,
	j.action_type,
	j.instructions,
	j.source_post_id,
	j.result_post_id,
	j.action_payload,
	j.status,
	j.scheduled_at,
	j.attempts,
	j.last_error,
	j.started_at,
	j.finished_at,
	j.created_at,
	j.updated_at`

const ruleColumns = `
	r.id,
	r.trigger_type,
	r.action_type,
	r.instructions,
	r.min_interval_seconds,
	r.max_interval_seconds,
	r.next_run_at,
	r.enabled`

const insertRule = `
	INSERT INTO agent_rules AS r (
		id, trigger_type, action_type, instructions,
		min_interval_seconds, max_interval_seconds, next_run_at, enabled
	)
	VALUES ($1, $2, $3, $4, $5, $6, now() + make_interval(secs => $7::bigint), $8)`

// enqueueJob inserts a manual job or returns the existing job for an identical request.
func (r *Repository) enqueueJob(ctx context.Context, agentID, adminID, key string, payload jobPayload) (Job, bool, error) {
	hash, err := payload.requestHash()
	if err != nil {
		return Job{}, false, err
	}
	row := r.db.QueryRow(
		ctx,
		`
		INSERT INTO agent_jobs AS j (
			agent_id, requested_by, action_type, instructions, source_post_id,
			scheduled_at, idempotency_key, request_hash
		)
		SELECT a.id, u.id, $3, $4, $5, COALESCE($6, now()), $7, $8
		FROM agent_profiles a
		JOIN accounts u ON u.id = $2 AND u.role = 'ADMIN' AND u.deleted_at IS NULL
		WHERE a.id = $1 AND a.deleted_at IS NULL
			AND ($5::uuid IS NULL OR EXISTS (SELECT 1 FROM posts WHERE id = $5))
		FOR SHARE OF a, u
		ON CONFLICT (agent_id, requested_by, idempotency_key) DO NOTHING
		RETURNING `+jobColumns,
		agentID,
		adminID,
		payload.ActionType,
		payload.Instructions,
		payload.SourcePostID,
		payload.ScheduledAt,
		key,
		hash,
	)
	job, err := scanJob(row)
	if !errors.Is(err, pgx.ErrNoRows) {
		return job, err == nil, err
	}

	// Use a new statement so a concurrent insert is visible after ON CONFLICT waits.
	row = r.db.QueryRow(
		ctx,
		`SELECT `+jobColumns+`, j.request_hash FROM agent_jobs j
		WHERE j.agent_id = $1 AND j.requested_by = $2 AND j.idempotency_key = $3`,
		agentID,
		adminID,
		key,
	)
	var existingHash []byte
	job, err = scanJob(row, &existingHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return Job{}, false, errJobSourceMissing
	}
	if err != nil {
		return Job{}, false, err
	}
	if !bytes.Equal(hash, existingHash) {
		return Job{}, false, errJobKeyConflict
	}
	return job, false, nil
}

// findJob reads a job belonging to the agent in the route.
func (r *Repository) findJob(ctx context.Context, agentID, jobID string) (Job, error) {
	row := r.db.QueryRow(
		ctx,
		`SELECT `+jobColumns+` FROM agent_jobs j WHERE j.agent_id = $1 AND j.id = $2`,
		agentID,
		jobID,
	)
	job, err := scanJob(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Job{}, errJobNotFound
	}
	return job, err
}

// scheduleJobNow makes a pending job eligible now or requeues a failed job.
func (r *Repository) scheduleJobNow(ctx context.Context, agentID, jobID, fromStatus string) (Job, error) {
	row := r.db.QueryRow(
		ctx,
		`
		UPDATE agent_jobs j SET
			status = 'PENDING',
			scheduled_at = LEAST(j.scheduled_at, now()),
			started_at = NULL,
			finished_at = NULL,
			last_error = NULL,
			updated_at = now()
		WHERE j.agent_id = $1 AND j.id = $2 AND j.status = $3
		RETURNING `+jobColumns,
		agentID,
		jobID,
		fromStatus,
	)
	job, err := scanJob(row)
	if !errors.Is(err, pgx.ErrNoRows) {
		return job, err
	}
	if _, err := r.findJob(ctx, agentID, jobID); err != nil {
		return Job{}, err
	}
	return Job{}, errJobState
}

// claimJob starts a due job or reclaims an expired lease without blocking other workers.
func (r *Repository) claimJob(ctx context.Context) (claimedJob, error) {
	var claim claimedJob
	claim.token = uuid.NewString()
	row := r.db.QueryRow(
		ctx,
		`
		WITH candidate AS (
			SELECT j.id, a.tech_subject, a.persona_prompt, p.body AS source_body,
				COALESCE(source_account.username, source_agent.username, '') AS source_username
			FROM agent_jobs j
			JOIN agent_profiles a ON a.id = j.agent_id AND a.enabled AND a.deleted_at IS NULL
			LEFT JOIN agent_rules r ON r.id = j.rule_id
			LEFT JOIN posts p ON p.id = j.source_post_id AND p.deleted_at IS NULL
			LEFT JOIN accounts source_account ON source_account.id = p.author_id AND source_account.deleted_at IS NULL
			LEFT JOIN agent_profiles source_agent ON source_agent.id = p.author_agent_id AND source_agent.deleted_at IS NULL
			WHERE (j.rule_id IS NULL OR r.enabled)
				AND ((j.status = 'PENDING' AND j.scheduled_at <= now())
					OR (j.status = 'RUNNING' AND j.lease_expires_at <= now()))
			ORDER BY j.scheduled_at, j.id
			FOR UPDATE OF j SKIP LOCKED
			LIMIT 1
		)
		UPDATE agent_jobs j SET
			status = 'RUNNING',
			claim_token = $1,
			lease_expires_at = clock_timestamp() + interval '2 minutes',
			started_at = clock_timestamp(),
			attempts = j.attempts + 1,
			updated_at = clock_timestamp()
		FROM candidate c WHERE j.id = c.id
		RETURNING `+jobColumns+`, c.tech_subject, c.persona_prompt, c.source_body, c.source_username,
			j.exchange_id, j.trigger_depth`,
		claim.token,
	)
	job, err := scanJob(
		row,
		&claim.techSubject,
		&claim.personaPrompt,
		&claim.sourceBody,
		&claim.sourceUsername,
		&claim.exchangeID,
		&claim.triggerDepth,
	)
	claim.Job = job
	return claim, err
}

// replyAncestors reads the root and recent ancestors of the reply target, oldest first.
func (r *Repository) replyAncestors(ctx context.Context, sourcePostID string) ([]ThreadPost, error) {
	const recentAncestors = 4
	const maxAncestorChars = 1000

	rows, err := r.db.Query(
		ctx,
		`
		WITH RECURSIVE ancestors AS (
			SELECT parent.id, parent.parent_post_id, 1 AS distance
			FROM posts source
			JOIN posts parent ON parent.id = source.parent_post_id
			WHERE source.id = $1
			UNION ALL
			SELECT parent.id, parent.parent_post_id, ancestors.distance + 1
			FROM ancestors
			JOIN posts parent ON parent.id = ancestors.parent_post_id
			WHERE ancestors.distance < $2
		), thread_posts AS (
			SELECT id, distance FROM ancestors WHERE parent_post_id IS NOT NULL
			UNION ALL
			SELECT root_post_id, $2 + 1 FROM posts WHERE id = $1 AND parent_post_id IS NOT NULL
		)
		SELECT COALESCE(account.username, agent.username, ''),
			CASE WHEN char_length(p.body) > $3 THEN left(p.body, $3) || '…' ELSE p.body END
		FROM thread_posts t
		JOIN posts p ON p.id = t.id AND p.deleted_at IS NULL
		LEFT JOIN accounts account ON account.id = p.author_id AND account.deleted_at IS NULL
		LEFT JOIN agent_profiles agent ON agent.id = p.author_agent_id AND agent.deleted_at IS NULL
		ORDER BY t.distance DESC`,
		sourcePostID,
		recentAncestors,
		maxAncestorChars,
	)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[ThreadPost])
}

// saveJobPayload persists validated content while this worker still owns the lease.
func (r *Repository) saveJobPayload(ctx context.Context, claim claimedJob, payload json.RawMessage) error {
	tag, err := r.db.Exec(
		ctx,
		`
		UPDATE agent_jobs SET action_payload = $3, updated_at = now()
		WHERE id = $1 AND claim_token = $2 AND lease_expires_at > clock_timestamp()`,
		claim.ID,
		claim.token,
		payload,
	)
	return checkJobClaim(tag, err)
}

// lockJobClaim checks the lease and holds the job row through the social write.
func lockJobClaim(ctx context.Context, tx pgx.Tx, claim claimedJob) error {
	row := tx.QueryRow(
		ctx,
		`
		SELECT id FROM agent_jobs
		WHERE id = $1 AND claim_token = $2 AND lease_expires_at > clock_timestamp()
		FOR UPDATE`,
		claim.ID,
		claim.token,
	)
	var id string
	err := row.Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return errJobClaimLost
	}
	return err
}

// completeJob marks the job done in the same transaction as its social write.
func completeJob(ctx context.Context, tx pgx.Tx, claim claimedJob, resultPostID *string) error {
	tag, err := tx.Exec(
		ctx,
		`
		UPDATE agent_jobs SET
			status = 'SUCCEEDED',
			result_post_id = $3,
			finished_at = now(),
			claim_token = NULL,
			lease_expires_at = NULL,
			updated_at = now()
		WHERE id = $1 AND claim_token = $2 AND lease_expires_at > clock_timestamp()`,
		claim.ID,
		claim.token,
		resultPostID,
	)
	return checkJobClaim(tag, err)
}

// endJobAttempt records a failure or releases a paused job to the pending queue.
func (r *Repository) endJobAttempt(ctx context.Context, claim claimedJob, status string, message *string) error {
	tag, err := r.db.Exec(
		ctx,
		`
		UPDATE agent_jobs SET
			status = $3,
			last_error = $4,
			finished_at = CASE WHEN $3 = 'FAILED' THEN now() END,
			started_at = CASE WHEN $3 = 'FAILED' THEN started_at END,
			claim_token = NULL,
			lease_expires_at = NULL,
			updated_at = now()
		WHERE id = $1 AND claim_token = $2 AND lease_expires_at > clock_timestamp()`,
		claim.ID,
		claim.token,
		status,
		message,
	)
	return checkJobClaim(tag, err)
}

// checkJobClaim reports whether a lease-guarded write changed the job.
func checkJobClaim(tag pgconn.CommandTag, err error) error {
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errJobClaimLost
	}
	return nil
}

// scanJob scans the job columns and any extra fields supplied by the query.
func scanJob(row pgx.Row, extra ...any) (Job, error) {
	var job Job
	fields := []any{
		&job.ID,
		&job.AgentID,
		&job.RuleID,
		&job.TriggerType,
		&job.RequestedBy,
		&job.ActionType,
		&job.Instructions,
		&job.SourcePostID,
		&job.ResultPostID,
		&job.ActionPayload,
		&job.Status,
		&job.ScheduledAt,
		&job.Attempts,
		&job.LastError,
		&job.StartedAt,
		&job.FinishedAt,
		&job.CreatedAt,
		&job.UpdatedAt,
	}
	if err := row.Scan(append(fields, extra...)...); err != nil {
		return Job{}, fmt.Errorf("read agent job: %w", err)
	}
	return job, nil
}

// listRules returns the shared rules.
func (r *Repository) listRules(ctx context.Context) ([]Rule, error) {
	rows, err := r.db.Query(
		ctx,
		`SELECT `+ruleColumns+` FROM agent_rules r ORDER BY r.id`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	rules := make([]Rule, 0)
	for rows.Next() {
		rule, err := scanRule(rows)
		if err != nil {
			return nil, err
		}
		rules = append(rules, rule)
	}
	return rules, rows.Err()
}

// createRules inserts a batch atomically, preserving existing rules with the same IDs.
func (r *Repository) createRules(ctx context.Context, rules []Rule) error {
	batch := &pgx.Batch{}
	for _, rule := range rules {
		batch.Queue(
			insertRule+` ON CONFLICT (id) DO NOTHING`,
			rule.ID,
			rule.TriggerType,
			rule.ActionType,
			rule.Instructions,
			rule.MinIntervalSeconds,
			rule.MaxIntervalSeconds,
			initialDelay(rule.MinIntervalSeconds, rule.MaxIntervalSeconds),
			rule.Enabled,
		)
	}
	return r.db.SendBatch(ctx, batch).Close()
}

// createRule stores a shared rule and its initial schedule.
func (r *Repository) createRule(ctx context.Context, payload rulePayload) (Rule, error) {
	row := r.db.QueryRow(
		ctx,
		insertRule+` RETURNING `+ruleColumns,
		uuid.NewString(),
		payload.TriggerType,
		payload.ActionType,
		payload.Instructions,
		payload.MinIntervalSeconds,
		payload.MaxIntervalSeconds,
		initialDelay(payload.MinIntervalSeconds, payload.MaxIntervalSeconds),
		payload.Enabled,
	)
	return scanRule(row)
}

// replaceRule updates a shared rule without changing existing jobs.
func (r *Repository) replaceRule(ctx context.Context, ruleID string, payload rulePayload) (Rule, error) {
	row := r.db.QueryRow(
		ctx,
		`
		UPDATE agent_rules r SET
			trigger_type = $2,
			action_type = $3,
			instructions = $4,
			min_interval_seconds = $5,
			max_interval_seconds = $6,
			next_run_at = now() + make_interval(secs => $7::bigint),
			enabled = $8
		WHERE r.id = $1
		RETURNING `+ruleColumns,
		ruleID,
		payload.TriggerType,
		payload.ActionType,
		payload.Instructions,
		payload.MinIntervalSeconds,
		payload.MaxIntervalSeconds,
		initialDelay(payload.MinIntervalSeconds, payload.MaxIntervalSeconds),
		payload.Enabled,
	)
	return scanRule(row)
}

// scanRule reads a rule and maps a missing row to a not-found error.
func scanRule(row pgx.Row) (Rule, error) {
	var rule Rule
	err := row.Scan(
		&rule.ID,
		&rule.TriggerType,
		&rule.ActionType,
		&rule.Instructions,
		&rule.MinIntervalSeconds,
		&rule.MaxIntervalSeconds,
		&rule.NextRunAt,
		&rule.Enabled,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Rule{}, errRuleNotFound
	}
	return rule, err
}
