package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrUsernameTaken indicates an active account already uses the username.
var ErrUsernameTaken = errors.New("username is already taken")

// ErrAccountNotFound indicates the account is missing or soft-deleted.
var ErrAccountNotFound = errors.New("account not found")

// Repository stores authentication data in PostgreSQL.
type Repository struct {
	db *pgxpool.Pool
}

// NewRepository creates a repository using the supplied connection pool.
func NewRepository(db *pgxpool.Pool) *Repository {
	return &Repository{db: db}
}

// findLoginAccount returns credentials only for an active account.
func (r *Repository) findLoginAccount(ctx context.Context, username string) (Account, error) {
	const query = `
		SELECT id, password_hash, role FROM accounts
		WHERE lower(username) = lower($1) AND deleted_at IS NULL`
	var account Account
	err := r.db.QueryRow(ctx, query, username).Scan(&account.ID, &account.PasswordHash, &account.Role)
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

// createAccount inserts a regular user account.
func (r *Repository) createAccount(ctx context.Context, username, displayName, passwordHash string) (Account, error) {
	return r.insertAccount(ctx, username, displayName, passwordHash, RoleUser)
}

// createAdmin inserts an admin account.
func (r *Repository) createAdmin(ctx context.Context, username, displayName, passwordHash string) (Account, error) {
	return r.insertAccount(ctx, username, displayName, passwordHash, RoleAdmin)
}

// insertAccount writes an account with the role selected by the repository method.
func (r *Repository) insertAccount(ctx context.Context, username, displayName, passwordHash string, role Role) (Account, error) {
	const query = `
		INSERT INTO accounts (username, display_name, password_hash, role)
		VALUES ($1, $2, $3, $4)
		RETURNING id, username, display_name, role,
		          created_at, updated_at, deleted_at`

	var account Account
	row := r.db.QueryRow(ctx, query, username, displayName, passwordHash, role)
	err := row.Scan(
		&account.ID,
		&account.Username,
		&account.DisplayName,
		&account.Role,
		&account.CreatedAt,
		&account.UpdatedAt,
		&account.DeletedAt,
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

// findAccountByID returns an active account without reading its password hash.
func (r *Repository) findAccountByID(ctx context.Context, accountID string) (Account, error) {
	const query = `
		SELECT id, username, display_name, role, created_at, updated_at, deleted_at
		FROM accounts WHERE id = $1 AND deleted_at IS NULL`
	var account Account
	err := r.db.QueryRow(ctx, query, accountID).Scan(
		&account.ID, &account.Username, &account.DisplayName, &account.Role,
		&account.CreatedAt, &account.UpdatedAt, &account.DeletedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Account{}, ErrAccountNotFound
	}
	if err != nil {
		return Account{}, fmt.Errorf("find account: %w", err)
	}
	return account, nil
}

// hasAccounts reports whether the database has any account records.
func (r *Repository) hasAccounts(ctx context.Context) (bool, error) {
	row := r.db.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM accounts)")
	var exists bool
	if err := row.Scan(&exists); err != nil {
		return false, fmt.Errorf("check for existing accounts: %w", err)
	}
	return exists, nil
}

// findRefreshSession returns an active session and the account's current role.
func (r *Repository) findRefreshSession(ctx context.Context, sessionID, accountID string) (Session, Role, error) {
	const query = `
		SELECT s.id, s.account_id, s.expires_at, a.role
		FROM auth_sessions s JOIN accounts a ON a.id = s.account_id
		WHERE s.id = $1 AND a.id = $2
		  AND a.deleted_at IS NULL AND s.revoked_at IS NULL AND s.expires_at > now()`
	var session Session
	var role Role
	err := r.db.QueryRow(ctx, query, sessionID, accountID).Scan(&session.ID, &session.AccountID, &session.ExpiresAt, &role)
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, "", ErrInvalidRefresh
	}
	if err != nil {
		return Session{}, "", fmt.Errorf("find refresh session: %w", err)
	}
	return session, role, nil
}

// rotateRefreshToken serializes session rotations and commits revocation on reuse.
func (r *Repository) rotateRefreshToken(ctx context.Context, accountID, tokenID, tokenHash string, next RefreshToken) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin refresh rotation: %w", err)
	}
	defer tx.Rollback(ctx)

	const sessionQuery = `
		SELECT s.revoked_at, s.expires_at
		FROM auth_sessions s JOIN accounts a ON a.id = s.account_id
		WHERE s.id = $1 AND a.id = $2 AND a.deleted_at IS NULL
		FOR UPDATE OF s`
	var consumedAt, tokenRevokedAt, sessionRevokedAt *time.Time
	var tokenExpiry, sessionExpiry time.Time
	err = tx.QueryRow(ctx, sessionQuery, next.SessionID, accountID).Scan(&sessionRevokedAt, &sessionExpiry)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrInvalidRefresh
	}
	if err != nil {
		return fmt.Errorf("lock refresh session: %w", err)
	}
	if sessionRevokedAt != nil || !sessionExpiry.After(time.Now()) {
		return ErrInvalidRefresh
	}
	const tokenQuery = `
		SELECT consumed_at, revoked_at, expires_at FROM refresh_tokens
		WHERE id = $1 AND session_id = $2 AND token_hash = $3 FOR UPDATE`
	err = tx.QueryRow(ctx, tokenQuery, tokenID, next.SessionID, tokenHash).Scan(
		&consumedAt, &tokenRevokedAt, &tokenExpiry)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrInvalidRefresh
	}
	if err != nil {
		return fmt.Errorf("lock refresh token: %w", err)
	}
	now := time.Now().UTC()
	if tokenRevokedAt != nil || !sessionExpiry.After(now) || !tokenExpiry.After(now) {
		return ErrInvalidRefresh
	}
	if consumedAt != nil {
		if _, err := tx.Exec(ctx, "UPDATE auth_sessions SET revoked_at = $2 WHERE id = $1", next.SessionID, now); err != nil {
			return fmt.Errorf("revoke reused session: %w", err)
		}
		if _, err := tx.Exec(ctx, "UPDATE refresh_tokens SET revoked_at = COALESCE(revoked_at, $2) WHERE session_id = $1", next.SessionID, now); err != nil {
			return fmt.Errorf("revoke session refresh tokens: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("commit refresh reuse revocation: %w", err)
		}
		return ErrInvalidRefresh
	}
	if !next.ExpiresAt.After(now) || next.ExpiresAt.After(sessionExpiry) {
		return ErrInvalidRefresh
	}
	if _, err := tx.Exec(ctx, "UPDATE refresh_tokens SET consumed_at = $2 WHERE id = $1", tokenID, now); err != nil {
		return fmt.Errorf("consume refresh token: %w", err)
	}
	const insert = `
		INSERT INTO refresh_tokens (id, session_id, token_hash, parent_token_id, issued_at, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6)`
	if _, err := tx.Exec(ctx, insert, next.ID, next.SessionID, next.TokenHash, next.ParentTokenID, next.IssuedAt, next.ExpiresAt); err != nil {
		return fmt.Errorf("insert rotated refresh token: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit refresh rotation: %w", err)
	}
	return nil
}

// revokeSession atomically revokes a matching session and all its refresh tokens.
func (r *Repository) revokeSession(ctx context.Context, accountID, sessionID, tokenID, tokenHash string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin logout: %w", err)
	}
	defer tx.Rollback(ctx)

	const query = `
		SELECT s.id FROM auth_sessions s
		WHERE s.id = $1 AND s.account_id = $2
		  AND EXISTS (
		      SELECT 1 FROM refresh_tokens r
		      WHERE r.id = $3 AND r.session_id = s.id AND r.token_hash = $4
		  )
		FOR UPDATE OF s`
	var id string
	err = tx.QueryRow(ctx, query, sessionID, accountID, tokenID, tokenHash).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("lock logout session: %w", err)
	}
	now := time.Now().UTC()
	if _, err := tx.Exec(ctx, "UPDATE auth_sessions SET revoked_at = COALESCE(revoked_at, $2) WHERE id = $1", id, now); err != nil {
		return fmt.Errorf("revoke logout session: %w", err)
	}
	if _, err := tx.Exec(ctx, "UPDATE refresh_tokens SET revoked_at = COALESCE(revoked_at, $2) WHERE session_id = $1", id, now); err != nil {
		return fmt.Errorf("revoke logout refresh tokens: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit logout: %w", err)
	}
	return nil
}
