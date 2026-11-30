package auth

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrUsernameTaken indicates an active account already uses the username.
var ErrUsernameTaken = errors.New("username is already taken")

// Repository stores authentication data in PostgreSQL.
type Repository struct {
	db *pgxpool.Pool
}

// NewRepository creates a repository using the supplied connection pool.
func NewRepository(db *pgxpool.Pool) *Repository {
	return &Repository{db: db}
}

// findLoginAccount returns credentials only for an active human account.
func (r *Repository) findLoginAccount(ctx context.Context, username string) (Account, error) {
	const query = `
		SELECT id, password_hash FROM accounts
		WHERE lower(username) = lower($1) AND deleted_at IS NULL AND account_type = 'HUMAN'`
	var account Account
	err := r.db.QueryRow(ctx, query, username).Scan(&account.ID, &account.PasswordHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return Account{}, ErrInvalidCredentials
	}
	if err != nil {
		return Account{}, fmt.Errorf("find login account: %w", err)
	}
	return account, nil
}

// createSession atomically inserts a session and its initial refresh-token hash.
func (r *Repository) createSession(ctx context.Context, session Session, refresh RefreshToken) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin login session: %w", err)
	}
	defer tx.Rollback(ctx)

	const sessionQuery = `
		INSERT INTO auth_sessions (id, account_id, created_at, expires_at, user_agent, ip_address)
		VALUES ($1, $2, $3, $4, $5, $6)`
	if _, err := tx.Exec(ctx, sessionQuery, session.ID, session.AccountID, session.CreatedAt,
		session.ExpiresAt, session.UserAgent, session.IPAddress); err != nil {
		return fmt.Errorf("create login session: %w", err)
	}
	const tokenQuery = `
		INSERT INTO refresh_tokens (id, session_id, token_hash, issued_at, expires_at)
		VALUES ($1, $2, $3, $4, $5)`
	if _, err := tx.Exec(ctx, tokenQuery, refresh.ID, refresh.SessionID, refresh.TokenHash,
		refresh.IssuedAt, refresh.ExpiresAt); err != nil {
		return fmt.Errorf("create refresh token: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit login session: %w", err)
	}
	return nil
}

// createAccount inserts a human USER account and returns its public fields.
func (r *Repository) createAccount(ctx context.Context, username, displayName, passwordHash string) (Account, error) {
	const query = `
		INSERT INTO accounts (username, display_name, password_hash, account_type, role)
		VALUES ($1, $2, $3, 'HUMAN', 'USER')
		RETURNING id, username, display_name, account_type, role,
		          created_at, updated_at, deleted_at`

	var account Account
	err := r.db.QueryRow(ctx, query, username, displayName, passwordHash).Scan(
		&account.ID, &account.Username, &account.DisplayName,
		&account.AccountType, &account.Role,
		&account.CreatedAt, &account.UpdatedAt, &account.DeletedAt,
	)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "accounts_username_unique" {
			return Account{}, ErrUsernameTaken
		}
		return Account{}, fmt.Errorf("create account: %w", err)
	}
	return account, nil
}
