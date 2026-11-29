package auth

import (
	"context"
	"errors"
	"fmt"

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

// CreateAccount inserts a human USER account and returns its public fields.
func (r *Repository) CreateAccount(ctx context.Context, username, displayName, passwordHash string) (Account, error) {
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
