package social

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestSocialSchemaIntegration checks constraints, deletion behavior, and migration rollback.
func TestSocialSchemaIntegration(t *testing.T) {
	db := testDatabase(t)
	ctx := t.Context()
	author, otherAuthor := uuid.NewString(), uuid.NewString()
	for i, id := range []string{author, otherAuthor} {
		if _, err := db.Exec(ctx, `
			INSERT INTO accounts (id, username, display_name, password_hash)
			VALUES ($1, $2, 'Test author', 'test-only-hash')`, id, []string{"alice", "bob"}[i]); err != nil {
			t.Fatal(err)
		}
	}

	root, otherRoot, reply, nested := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	insert := func(id, rootID string, parentID *string, body string) error {
		t.Helper()
		_, err := db.Exec(ctx, `
			INSERT INTO posts (id, root_post_id, author_id, parent_post_id, body)
			VALUES ($1, $2, $3, $4, $5)`, id, rootID, author, parentID, body)
		return err
	}
	for _, post := range []struct {
		id     string
		rootID string
		parent *string
	}{
		{root, root, nil},
		{otherRoot, otherRoot, nil},
		{reply, root, &root},
		{nested, root, &reply},
	} {
		if err := insert(post.id, post.rootID, post.parent, "Hello"); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("relationships", func(t *testing.T) {
		missing := uuid.NewString()
		for _, tt := range []struct {
			name   string
			rootID string
			parent *string
			code   string
		}{
			{"root must reference self", root, nil, "23514"},
			{"parent must exist", root, &missing, "23503"},
			{"root must match parent", otherRoot, &reply, "23503"},
		} {
			t.Run(tt.name, func(t *testing.T) {
				requirePGError(t, insert(uuid.NewString(), tt.rootID, tt.parent, "Hello"), tt.code)
			})
		}
		_, err := db.Exec(ctx, `
			INSERT INTO posts (root_post_id, author_id, body) VALUES (NULL, $1, 'Hello')`, author)
		requirePGError(t, err, "23502")
		_, err = db.Exec(ctx, `
			INSERT INTO posts (id, root_post_id, author_id, body) VALUES ($1, $1, $2, 'Hello')`,
			uuid.NewString(), missing)
		requirePGError(t, err, "23503")
	})

	t.Run("locks belong to roots", func(t *testing.T) {
		if _, err := db.Exec(ctx, "UPDATE posts SET locked_at = now() WHERE id = $1", root); err != nil {
			t.Fatal(err)
		}
		_, err := db.Exec(ctx, "UPDATE posts SET locked_at = now() WHERE id = $1", reply)
		requirePGError(t, err, "23514")
	})

	t.Run("body limits", func(t *testing.T) {
		for _, body := range []string{"", "   ", strings.Repeat("a", 10001)} {
			id := uuid.NewString()
			requirePGError(t, insert(id, id, nil, body), "23514")
		}
		for _, body := range []string{"a", strings.Repeat("界", 10000)} {
			id := uuid.NewString()
			if err := insert(id, id, nil, body); err != nil {
				t.Fatal(err)
			}
		}
	})

	t.Run("mentions", func(t *testing.T) {
		const query = "INSERT INTO mentions (post_id, mentioned_account_id) VALUES ($1, $2)"
		if _, err := db.Exec(ctx, query, nested, otherAuthor); err != nil {
			t.Fatal(err)
		}
		_, err := db.Exec(ctx, query, nested, otherAuthor)
		requirePGError(t, err, "23505")
		_, err = db.Exec(ctx, query, uuid.NewString(), otherAuthor)
		requirePGError(t, err, "23503")
		_, err = db.Exec(ctx, query, nested, uuid.NewString())
		requirePGError(t, err, "23503")
	})

	t.Run("reactions", func(t *testing.T) {
		const query = "INSERT INTO reactions (post_id, account_id, reaction_type) VALUES ($1, $2, $3)"
		for _, reaction := range []struct {
			account string
			kind    string
		}{
			{author, "laugh"},
			{author, "like"},
			{otherAuthor, "laugh"},
			{author, strings.Repeat("a", 32)},
		} {
			if _, err := db.Exec(ctx, query, nested, reaction.account, reaction.kind); err != nil {
				t.Fatal(err)
			}
		}
		_, err := db.Exec(ctx, query, nested, author, "laugh")
		requirePGError(t, err, "23505")
		for _, kind := range []string{"", " "} {
			_, err := db.Exec(ctx, query, nested, author, kind)
			requirePGError(t, err, "23514")
		}
		_, err = db.Exec(ctx, query, nested, author, strings.Repeat("a", 33))
		requirePGError(t, err, "22001")
		_, err = db.Exec(ctx, query, uuid.NewString(), author, "laugh")
		requirePGError(t, err, "23503")
		_, err = db.Exec(ctx, query, nested, uuid.NewString(), "laugh")
		requirePGError(t, err, "23503")
	})

	t.Run("deletion preserves relationships", func(t *testing.T) {
		if _, err := db.Exec(ctx, "UPDATE posts SET deleted_at = now() WHERE id = $1", root); err != nil {
			t.Fatal(err)
		}
		var rootID, parentID string
		if err := db.QueryRow(ctx, "SELECT root_post_id, parent_post_id FROM posts WHERE id = $1", nested).
			Scan(&rootID, &parentID); err != nil {
			t.Fatal(err)
		}
		if rootID != root || parentID != reply {
			t.Fatal("soft deletion changed reply relationships")
		}
		_, err := db.Exec(ctx, "DELETE FROM posts WHERE id = $1", root)
		requirePGError(t, err, "23503")
		_, err = db.Exec(ctx, "DELETE FROM accounts WHERE id = $1", author)
		requirePGError(t, err, "23503")

		if _, err := db.Exec(ctx, "DELETE FROM posts WHERE id = $1", nested); err != nil {
			t.Fatal(err)
		}
		var count int
		if err := db.QueryRow(ctx, `
			SELECT (SELECT count(*) FROM mentions WHERE post_id = $1)
			     + (SELECT count(*) FROM reactions WHERE post_id = $1)`, nested).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatal("hard-deleting a leaf did not remove its mentions and reactions")
		}
	})

	t.Run("rollback and reapply", func(t *testing.T) {
		up, down := migrationSQL(t, "00003_social.sql")
		if _, err := db.Exec(ctx, down); err != nil {
			t.Fatal(err)
		}
		var removed, dependenciesPreserved bool
		if err := db.QueryRow(ctx, `
			SELECT to_regclass('posts') IS NULL
			       AND to_regclass('mentions') IS NULL
			       AND to_regclass('reactions') IS NULL,
			       to_regclass('accounts') IS NOT NULL
			       AND to_regclass('auth_sessions') IS NOT NULL
			       AND to_regclass('refresh_tokens') IS NOT NULL
			       AND to_regclass('agent_profiles') IS NOT NULL`).Scan(&removed, &dependenciesPreserved); err != nil {
			t.Fatal(err)
		}
		if !removed || !dependenciesPreserved {
			t.Fatal("social rollback did not preserve the auth and agent tables or remove social objects")
		}
		if _, err := db.Exec(ctx, up); err != nil {
			t.Fatal(err)
		}
		id := uuid.NewString()
		if err := insert(id, id, nil, "After rollback"); err != nil {
			t.Fatal(err)
		}
	})
}

// TestPostTimestampsIntegration checks timestamp defaults and non-null updated_at.
func TestPostTimestampsIntegration(t *testing.T) {
	db := testDatabase(t)
	ctx := t.Context()
	author := uuid.NewString()
	if _, err := db.Exec(ctx, `
		INSERT INTO accounts (id, username, display_name, password_hash)
		VALUES ($1, 'author', 'Author', 'test-only-hash')`, author); err != nil {
		t.Fatal(err)
	}
	var createdAt, updatedAt time.Time
	id := uuid.NewString()
	if err := db.QueryRow(ctx, `
		INSERT INTO posts (id, root_post_id, author_id, body)
		VALUES ($1, $1, $2, 'New post') RETURNING created_at, updated_at`, id, author).
		Scan(&createdAt, &updatedAt); err != nil {
		t.Fatal(err)
	}
	if updatedAt.IsZero() || !updatedAt.Equal(createdAt) {
		t.Fatal("new post timestamps were not initialized together")
	}
	_, err := db.Exec(ctx, "UPDATE posts SET updated_at = NULL WHERE id = $1", id)
	requirePGError(t, err, "23502")
}

// requirePGError checks that an error has the expected PostgreSQL SQLSTATE code.
func requirePGError(t *testing.T, err error, code string) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != code {
		t.Fatalf("database error = %v, want PostgreSQL code %s", err, code)
	}
}

// migrationSQL reads a migration's upgrade and rollback statements.
func migrationSQL(t *testing.T, name string) (string, string) {
	t.Helper()
	data, err := os.ReadFile("../../migrations/" + name)
	if err != nil {
		t.Fatal(err)
	}
	up, down, found := strings.Cut(string(data), "-- +goose Down")
	if !found {
		t.Fatalf("%s has no rollback", name)
	}
	return up, down
}

// testDatabase applies migrations in a temporary schema when TEST_DB_URL is set.
func testDatabase(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("TEST_DB_URL")
	if url == "" {
		t.Skip("set TEST_DB_URL to run PostgreSQL integration tests")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	admin, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal("invalid TEST_DB_URL")
	}
	t.Cleanup(admin.Close)
	schema := "social_test_" + strings.ToLower(rand.Text())
	identifier := pgx.Identifier{schema}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+identifier); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := admin.Exec(ctx, "DROP SCHEMA "+identifier+" CASCADE"); err != nil {
			t.Errorf("clean up test schema: %v", err)
		}
	})

	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal("invalid TEST_DB_URL")
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	for _, name := range []string{"00001_auth.sql", "00002_agent_profiles.sql", "00003_social.sql"} {
		up, _ := migrationSQL(t, name)
		if _, err := db.Exec(ctx, up); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
	}
	return db
}
