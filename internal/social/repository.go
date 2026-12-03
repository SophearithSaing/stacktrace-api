package social

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrPostNotFound indicates that the requested post does not exist.
var ErrPostNotFound = errors.New("post not found")

// ErrInvalidMentions indicates that a mentioned account is missing or deleted.
var ErrInvalidMentions = errors.New("mentioned accounts must exist and be active")

// ErrAccountUnavailable indicates that a write requires an active account.
var ErrAccountUnavailable = errors.New("an active account is required")

// ErrPostDeleted indicates that a deleted post cannot receive new reactions.
var ErrPostDeleted = errors.New("deleted posts cannot receive reactions")

// Repository stores social data in PostgreSQL.
type Repository struct {
	db *pgxpool.Pool
}

// NewRepository creates a repository using the supplied connection pool.
func NewRepository(db *pgxpool.Pool) *Repository {
	return &Repository{db: db}
}

// createRootPost inserts the post and its validated mention set in one transaction.
func (r *Repository) createRootPost(ctx context.Context, authorID, body string, mentions []string) (Post, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return Post{}, fmt.Errorf("begin post creation: %w", err)
	}
	defer tx.Rollback(ctx)

	id := uuid.NewString()
	post, err := insertPost(ctx, tx, Post{
		ID: id, RootPostID: id, AuthorID: authorID, Body: &body, MentionedAccountIDs: mentions,
	})
	if err != nil {
		return Post{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Post{}, fmt.Errorf("commit post creation: %w", err)
	}
	return post, nil
}

// createReply inherits the existing parent's root and atomically stores the reply and mentions.
func (r *Repository) createReply(ctx context.Context, authorID, parentID, body string, mentions []string) (Post, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return Post{}, fmt.Errorf("begin reply creation: %w", err)
	}
	defer tx.Rollback(ctx)

	var rootID string
	err = tx.QueryRow(ctx, "SELECT root_post_id FROM posts WHERE id = $1 FOR SHARE", parentID).Scan(&rootID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Post{}, ErrPostNotFound
	}
	if err != nil {
		return Post{}, fmt.Errorf("find reply parent: %w", err)
	}
	post, err := insertPost(ctx, tx, Post{
		ID: uuid.NewString(), RootPostID: rootID, AuthorID: authorID, ParentPostID: &parentID,
		Body: &body, MentionedAccountIDs: mentions,
	})
	if err != nil {
		return Post{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Post{}, fmt.Errorf("commit reply creation: %w", err)
	}
	return post, nil
}

// insertPost validates participants and stores a server-defined post within the supplied transaction.
func insertPost(ctx context.Context, tx pgx.Tx, post Post) (Post, error) {
	if err := requireActiveAccount(ctx, tx, post.AuthorID); err != nil {
		return Post{}, err
	}
	if len(post.MentionedAccountIDs) > 0 {
		rows, err := tx.Query(ctx, `
			SELECT id FROM accounts
			WHERE id = ANY($1::uuid[]) AND deleted_at IS NULL
			ORDER BY id FOR SHARE`, post.MentionedAccountIDs)
		if err != nil {
			return Post{}, fmt.Errorf("validate post mentions: %w", err)
		}
		count := 0
		for rows.Next() {
			count++
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return Post{}, fmt.Errorf("read mentioned accounts: %w", err)
		}
		if count != len(post.MentionedAccountIDs) {
			return Post{}, ErrInvalidMentions
		}
	}

	row := tx.QueryRow(ctx, `
		INSERT INTO posts (id, root_post_id, author_id, parent_post_id, body)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id, root_post_id, author_id, parent_post_id, body,
			ARRAY[]::text[], created_at, updated_at, deleted_at, locked_at, '[]'::jsonb`,
		post.ID, post.RootPostID, post.AuthorID, post.ParentPostID, post.Body)
	created, err := scanPost(row)
	if err != nil {
		return Post{}, fmt.Errorf("create post: %w", err)
	}
	for _, accountID := range post.MentionedAccountIDs {
		if _, err := tx.Exec(ctx, `
			INSERT INTO mentions (post_id, mentioned_account_id) VALUES ($1, $2)`,
			post.ID, accountID); err != nil {
			return Post{}, fmt.Errorf("create post mention: %w", err)
		}
	}
	created.MentionedAccountIDs = append([]string{}, post.MentionedAccountIDs...)
	return created, nil
}

const selectPost = `
	SELECT p.id, p.root_post_id, p.author_id, p.parent_post_id,
	       CASE WHEN p.deleted_at IS NULL THEN p.body ELSE NULL END,
	       ARRAY(
	           SELECT m.mentioned_account_id::text FROM mentions m
	           WHERE m.post_id = p.id AND p.deleted_at IS NULL
	           ORDER BY m.mentioned_account_id
	       ),
	       p.created_at, p.updated_at, p.deleted_at, p.locked_at,
	       COALESCE((
	           SELECT jsonb_agg(jsonb_build_object(
	               'reaction_type', summary.reaction_type,
	               'count', summary.count,
	               'reacted', summary.reacted
	           ) ORDER BY summary.reaction_type)
	           FROM (
	               SELECT r.reaction_type, count(*) AS count,
	                      bool_or(r.account_id = $1::uuid) AS reacted
	               FROM reactions r
	               WHERE r.post_id = p.id AND p.deleted_at IS NULL
	               GROUP BY r.reaction_type
	           ) summary
	       ), '[]'::jsonb)
	FROM posts p `

// findPost returns tombstones without exposing deleted content or mentions.
func (r *Repository) findPost(ctx context.Context, viewerID, id string) (Post, error) {
	row := r.db.QueryRow(ctx, selectPost+"WHERE p.id = $2", viewerID, id)
	post, err := scanPost(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Post{}, ErrPostNotFound
	}
	if err != nil {
		return Post{}, fmt.Errorf("find post: %w", err)
	}
	return post, nil
}

// listRootPosts reads active root posts in descending timestamp and ID order.
func (r *Repository) listRootPosts(ctx context.Context, viewerID string, limit int, cursor *postCursor) ([]Post, error) {
	query := selectPost + "WHERE p.parent_post_id IS NULL AND p.deleted_at IS NULL "
	args := []any{viewerID, limit}
	if cursor != nil {
		query += "AND (p.created_at, p.id) < ($3, $4) "
		args = append(args, cursor.CreatedAt, cursor.ID)
	}
	query += "ORDER BY p.created_at DESC, p.id DESC LIMIT $2"
	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list root posts: %w", err)
	}
	defer rows.Close()

	posts := make([]Post, 0)
	for rows.Next() {
		post, err := scanPost(rows)
		if err != nil {
			return nil, fmt.Errorf("read root post: %w", err)
		}
		posts = append(posts, post)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read root posts: %w", err)
	}
	return posts, nil
}

// listReplies reads direct replies to an existing parent in ascending timestamp and ID order.
func (r *Repository) listReplies(ctx context.Context, viewerID, parentID string, limit int, cursor *postCursor) ([]Post, error) {
	var id string
	err := r.db.QueryRow(ctx, "SELECT id FROM posts WHERE id = $1", parentID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrPostNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find reply parent: %w", err)
	}

	query := selectPost + "WHERE p.parent_post_id = $2 "
	args := []any{viewerID, parentID, limit}
	if cursor != nil {
		query += "AND (p.created_at, p.id) > ($4, $5) "
		args = append(args, cursor.CreatedAt, cursor.ID)
	}
	query += "ORDER BY p.created_at ASC, p.id ASC LIMIT $3"
	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list replies: %w", err)
	}
	defer rows.Close()

	posts := make([]Post, 0)
	for rows.Next() {
		post, err := scanPost(rows)
		if err != nil {
			return nil, fmt.Errorf("read reply: %w", err)
		}
		posts = append(posts, post)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read replies: %w", err)
	}
	return posts, nil
}

// requireActiveAccount holds an active human or agent account against deletion during a write.
func requireActiveAccount(ctx context.Context, tx pgx.Tx, accountID string) error {
	var id string
	err := tx.QueryRow(ctx, `
		SELECT id FROM accounts
		WHERE id = $1 AND deleted_at IS NULL
		FOR SHARE`, accountID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrAccountUnavailable
	}
	if err != nil {
		return fmt.Errorf("find active account: %w", err)
	}
	return nil
}

// addReaction atomically ensures that the account's reaction exists on an active post.
func (r *Repository) addReaction(ctx context.Context, accountID, postID, reactionType string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin reaction addition: %w", err)
	}
	defer tx.Rollback(ctx)
	if err := requireActiveAccount(ctx, tx, accountID); err != nil {
		return err
	}
	var deletedAt *time.Time
	err = tx.QueryRow(ctx, "SELECT deleted_at FROM posts WHERE id = $1 FOR SHARE", postID).Scan(&deletedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrPostNotFound
	}
	if err != nil {
		return fmt.Errorf("find reaction post: %w", err)
	}
	if deletedAt != nil {
		return ErrPostDeleted
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO reactions (post_id, account_id, reaction_type) VALUES ($1, $2, $3)
		ON CONFLICT (post_id, account_id, reaction_type) DO NOTHING`, postID, accountID, reactionType); err != nil {
		return fmt.Errorf("add reaction: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit reaction addition: %w", err)
	}
	return nil
}

// removeReaction deletes only the current account's matching reaction, if present.
func (r *Repository) removeReaction(ctx context.Context, accountID, postID, reactionType string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin reaction removal: %w", err)
	}
	defer tx.Rollback(ctx)
	if err := requireActiveAccount(ctx, tx, accountID); err != nil {
		return err
	}
	var id string
	err = tx.QueryRow(ctx, "SELECT id FROM posts WHERE id = $1 FOR SHARE", postID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrPostNotFound
	}
	if err != nil {
		return fmt.Errorf("find reaction post: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM reactions WHERE post_id = $1 AND account_id = $2 AND reaction_type = $3`,
		postID, accountID, reactionType); err != nil {
		return fmt.Errorf("remove reaction: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit reaction removal: %w", err)
	}
	return nil
}

// scanPost reads a query row into a Post.
func scanPost(row pgx.Row) (Post, error) {
	var post Post
	err := row.Scan(
		&post.ID, &post.RootPostID, &post.AuthorID, &post.ParentPostID, &post.Body,
		&post.MentionedAccountIDs, &post.CreatedAt, &post.UpdatedAt, &post.DeletedAt, &post.LockedAt,
		&post.Reactions,
	)
	return post, err
}
