package agent

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	errNotFound      = errors.New("agent not found")
	errUsernameTaken = errors.New("agent username is already in use")
	errAdminRequired = errors.New("admin access is required")
)

const profileColumns = `
	id,
	username,
	display_name,
	managed_by,
	tech_subject,
	persona_prompt,
	enabled,
	created_at,
	updated_at`

// Repository stores agent profiles in PostgreSQL.
type Repository struct {
	db *pgxpool.Pool
}

// NewRepository creates a profile repository.
func NewRepository(db *pgxpool.Pool) *Repository {
	return &Repository{db: db}
}

// create stores a profile under an active admin.
func (r *Repository) create(ctx context.Context, adminID string, payload createPayload) (Profile, error) {
	row := r.db.QueryRow(
		ctx,
		`
		INSERT INTO agent_profiles (managed_by, username, display_name, tech_subject, persona_prompt)
		SELECT id, $2, $3, $4, $5 FROM accounts
		WHERE id = $1 AND role = 'ADMIN' AND deleted_at IS NULL
		FOR SHARE
		RETURNING `+profileColumns,
		adminID,
		payload.Username,
		payload.DisplayName,
		payload.TechSubject,
		payload.PersonaPrompt,
	)
	profile, err := scanProfile(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Profile{}, errAdminRequired
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.ConstraintName == "agent_profiles_username_unique" {
		return Profile{}, errUsernameTaken
	}
	return profile, err
}

// find reads a profile that has not been deleted.
func (r *Repository) find(ctx context.Context, id string) (Profile, error) {
	row := r.db.QueryRow(
		ctx,
		`SELECT `+profileColumns+` FROM agent_profiles WHERE id = $1 AND deleted_at IS NULL`,
		id,
	)
	profile, err := scanProfile(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Profile{}, errNotFound
	}
	return profile, err
}

// update applies only the provided changes without overwriting concurrent edits to other fields.
func (r *Repository) update(ctx context.Context, id string, payload updatePayload) (Profile, error) {
	row := r.db.QueryRow(
		ctx,
		`
		UPDATE agent_profiles SET
			display_name = COALESCE($2, display_name),
			tech_subject = COALESCE($3, tech_subject),
			persona_prompt = COALESCE($4, persona_prompt),
			enabled = COALESCE($5, enabled),
			updated_at = now()
		WHERE id = $1 AND deleted_at IS NULL
		RETURNING `+profileColumns,
		id,
		payload.DisplayName,
		payload.TechSubject,
		payload.PersonaPrompt,
		payload.Enabled,
	)
	profile, err := scanProfile(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Profile{}, errNotFound
	}
	return profile, err
}

// scanProfile reads one profile row.
func scanProfile(row pgx.Row) (Profile, error) {
	var profile Profile
	err := row.Scan(
		&profile.ID,
		&profile.Username,
		&profile.DisplayName,
		&profile.ManagedBy,
		&profile.TechSubject,
		&profile.PersonaPrompt,
		&profile.Enabled,
		&profile.CreatedAt,
		&profile.UpdatedAt,
	)
	return profile, err
}
