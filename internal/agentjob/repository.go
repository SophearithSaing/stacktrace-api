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

// Repository stores agent jobs in PostgreSQL.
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
			SELECT j.id, a.tech_subject, a.persona_prompt, p.body AS source_body
			FROM agent_jobs j
			JOIN agent_profiles a ON a.id = j.agent_id AND a.enabled AND a.deleted_at IS NULL
			LEFT JOIN posts p ON p.id = j.source_post_id AND p.deleted_at IS NULL
			WHERE (j.status = 'PENDING' AND j.scheduled_at <= now())
				OR (j.status = 'RUNNING' AND j.lease_expires_at <= now())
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
		RETURNING `+jobColumns+`, c.tech_subject, c.persona_prompt, c.source_body`,
		claim.token,
	)
	job, err := scanJob(row, &claim.techSubject, &claim.personaPrompt, &claim.sourceBody)
	claim.Job = job
	return claim, err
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
