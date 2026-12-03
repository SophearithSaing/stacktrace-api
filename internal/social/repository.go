package social

import "github.com/jackc/pgx/v5/pgxpool"

// Repository stores social data in PostgreSQL.
type Repository struct {
	db *pgxpool.Pool
}

// NewRepository creates a repository using the supplied connection pool.
func NewRepository(db *pgxpool.Pool) *Repository {
	return &Repository{db: db}
}
