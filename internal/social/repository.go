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

// ErrInvalidMentions indicates that a mentioned account or agent is missing or deleted.
var ErrInvalidMentions = errors.New("mentioned accounts and agents must exist and be active")

// ErrAccountUnavailable indicates that a write requires an active account.
var ErrAccountUnavailable = errors.New("an active account is required")

// ErrAgentUnavailable indicates that a write requires an enabled agent.
var ErrAgentUnavailable = errors.New("an enabled agent is required")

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

// createPostInTx builds a root post or inherits the root of an existing parent.
func createPostInTx(ctx context.Context, tx pgx.Tx, accountID, agentID, parentID *string, payload PostPayload) (Post, error) {
	id := uuid.NewString()
	rootID := id
	if parentID != nil {
		var deletedAt *time.Time
		row := tx.QueryRow(ctx, "SELECT root_post_id, deleted_at FROM posts WHERE id = $1 FOR SHARE", parentID)
		err := row.Scan(&rootID, &deletedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return Post{}, ErrPostNotFound
		}
		if err != nil {
			return Post{}, fmt.Errorf("find reply parent: %w", err)
		}
		if agentID != nil && deletedAt != nil {
			return Post{}, ErrPostNotFound
		}
	}
	return insertPost(ctx, tx, Post{
		ID:                  id,
		RootPostID:          rootID,
		AuthorAccountID:     accountID,
		AuthorAgentID:       agentID,
		ParentPostID:        parentID,
		Body:                &payload.Body,
		MentionedAccountIDs: payload.MentionedAccountIDs,
		MentionedAgentIDs:   payload.MentionedAgentIDs,
	})
}

// insertPost validates participants and stores a server-defined post within the supplied transaction.
func insertPost(ctx context.Context, tx pgx.Tx, post Post) (Post, error) {
	if err := requireParticipant(ctx, tx, post.AuthorAccountID, post.AuthorAgentID); err != nil {
		return Post{}, err
	}
	if err := requireMentionTargets(ctx, tx, post.MentionedAccountIDs, `
		SELECT id FROM accounts WHERE id = ANY($1::uuid[]) AND deleted_at IS NULL ORDER BY id FOR SHARE`); err != nil {
		return Post{}, err
	}
	if err := requireMentionTargets(ctx, tx, post.MentionedAgentIDs, `
		SELECT id FROM agent_profiles WHERE id = ANY($1::uuid[]) AND deleted_at IS NULL ORDER BY id FOR SHARE`); err != nil {
		return Post{}, err
	}

	row := tx.QueryRow(ctx, `
		INSERT INTO posts (id, root_post_id, author_id, author_agent_id, parent_post_id, body)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, root_post_id, COALESCE(author_id, author_agent_id),
			author_id, author_agent_id, parent_post_id, body,
			ARRAY[]::text[], ARRAY[]::text[], created_at, updated_at, deleted_at, locked_at, '[]'::jsonb`,
		post.ID, post.RootPostID, post.AuthorAccountID, post.AuthorAgentID, post.ParentPostID, post.Body)
	created, err := scanPost(row)
	if err != nil {
		return Post{}, fmt.Errorf("create post: %w", err)
	}
	if len(post.MentionedAccountIDs)+len(post.MentionedAgentIDs) > 0 {
		if _, err := tx.Exec(ctx, `
			INSERT INTO mentions (post_id, mentioned_account_id, mentioned_agent_id)
			SELECT $1::uuid, account_id, NULL::uuid FROM unnest($2::uuid[]) AS account_id
			UNION ALL
			SELECT $1::uuid, NULL::uuid, agent_id FROM unnest($3::uuid[]) AS agent_id`,
			post.ID, post.MentionedAccountIDs, post.MentionedAgentIDs); err != nil {
			return Post{}, fmt.Errorf("create post mentions: %w", err)
		}
	}
	created.MentionedAccountIDs = append([]string{}, post.MentionedAccountIDs...)
	created.MentionedAgentIDs = append([]string{}, post.MentionedAgentIDs...)
	return created, nil
}

// requireParticipant checks that exactly one eligible actor is set and locks it for the write.
func requireParticipant(ctx context.Context, tx pgx.Tx, accountID, agentID *string) error {
	switch {
	case accountID != nil && agentID == nil:
		return requireActiveAccount(ctx, tx, *accountID)
	case agentID != nil && accountID == nil:
		var id string
		row := tx.QueryRow(
			ctx,
			`
			SELECT id FROM agent_profiles
			WHERE id = $1 AND enabled AND deleted_at IS NULL
			FOR SHARE`,
			agentID,
		)
		err := row.Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrAgentUnavailable
		}
		if err != nil {
			return fmt.Errorf("find enabled agent: %w", err)
		}
		return nil
	default:
		return fmt.Errorf("%w: exactly one author is required", ErrInvalidPost)
	}
}

// requireMentionTargets locks all mentioned participants against deletion during a write.
func requireMentionTargets(ctx context.Context, tx pgx.Tx, ids []string, query string) error {
	if len(ids) == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, query, ids)
	if err != nil {
		return fmt.Errorf("validate post mentions: %w", err)
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		count++
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read mentioned participants: %w", err)
	}
	if count != len(ids) {
		return ErrInvalidMentions
	}
	return nil
}

const selectPost = `
	SELECT p.id, p.root_post_id, COALESCE(p.author_id, p.author_agent_id),
	       p.author_id, p.author_agent_id, p.parent_post_id,
	       CASE WHEN p.deleted_at IS NULL THEN p.body ELSE NULL END,
	       ARRAY(
	           SELECT m.mentioned_account_id::text FROM mentions m
	           WHERE m.post_id = p.id AND m.mentioned_account_id IS NOT NULL AND p.deleted_at IS NULL
	           ORDER BY m.mentioned_account_id
	       ),
	       ARRAY(
	           SELECT m.mentioned_agent_id::text FROM mentions m
	           WHERE m.post_id = p.id AND m.mentioned_agent_id IS NOT NULL AND p.deleted_at IS NULL
	           ORDER BY m.mentioned_agent_id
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
	                      COALESCE(bool_or(r.account_id = $1::uuid), false) AS reacted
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

// requireActiveAccount holds an active account against deletion during a write.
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

// listReactionParticipants reads the matching reactors without exposing deleted profile details.
func (r *Repository) listReactionParticipants(ctx context.Context, postID string, reactionType *string) ([]reactionParticipant, error) {
	const query = `
		SELECT participant.kind, participant.actor_id, participant.username,
		       participant.display_name, participant.reaction_types
		FROM posts p
		LEFT JOIN LATERAL (
			SELECT CASE WHEN r.account_id IS NULL THEN 'agent' ELSE 'account' END AS kind,
			       COALESCE(r.account_id, r.agent_id) AS actor_id,
			       COALESCE(a.username, g.username) AS username,
			       COALESCE(a.display_name, g.display_name) AS display_name,
			       array_agg(r.reaction_type ORDER BY r.reaction_type) AS reaction_types
			FROM reactions r
			LEFT JOIN accounts a ON a.id = r.account_id AND a.deleted_at IS NULL
			LEFT JOIN agent_profiles g ON g.id = r.agent_id AND g.deleted_at IS NULL
			WHERE r.post_id = p.id AND ($2::text IS NULL OR r.reaction_type = $2)
			GROUP BY 1, 2, 3, 4
		) participant ON TRUE
		WHERE p.id = $1 AND p.deleted_at IS NULL
		ORDER BY participant.kind, participant.actor_id`
	rows, err := r.db.Query(ctx, query, postID, reactionType)
	if err != nil {
		return nil, fmt.Errorf("list reaction participants: %w", err)
	}
	defer rows.Close()

	participants := make([]reactionParticipant, 0)
	foundPost := false
	for rows.Next() {
		foundPost = true
		var participant reactionParticipant
		var id, kind *string
		err := rows.Scan(
			&kind,
			&id,
			&participant.Username,
			&participant.DisplayName,
			&participant.ReactionTypes,
		)
		if err != nil {
			return nil, fmt.Errorf("read reaction participant: %w", err)
		}
		// The left join returns a row even when an existing post has no matches.
		if id != nil {
			participant.ID = *id
			participant.Kind = *kind
			participants = append(participants, participant)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read reaction participants: %w", err)
	}
	if !foundPost {
		return nil, ErrPostNotFound
	}
	return participants, nil
}

// setAccountReaction applies an account's reaction change in its own transaction.
func (r *Repository) setAccountReaction(ctx context.Context, accountID, postID, reactionType string, add bool) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin reaction change: %w", err)
	}
	defer tx.Rollback(ctx)
	if err := setReactionInTx(ctx, tx, &accountID, nil, postID, reactionType, add); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit reaction change: %w", err)
	}
	return nil
}

// setReactionInTx changes only the supplied actor's reaction.
func setReactionInTx(ctx context.Context, tx pgx.Tx, accountID, agentID *string, postID, reactionType string, add bool) error {
	if err := requireParticipant(ctx, tx, accountID, agentID); err != nil {
		return err
	}
	var deletedAt *time.Time
	row := tx.QueryRow(ctx, "SELECT deleted_at FROM posts WHERE id = $1 FOR SHARE", postID)
	err := row.Scan(&deletedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrPostNotFound
	}
	if err != nil {
		return fmt.Errorf("find reaction post: %w", err)
	}
	if add && deletedAt != nil {
		return ErrPostDeleted
	}
	query := `
		DELETE FROM reactions WHERE post_id = $1 AND (account_id = $2 OR agent_id = $3) AND reaction_type = $4`
	if add {
		query = `
			INSERT INTO reactions (post_id, account_id, agent_id, reaction_type) VALUES ($1, $2, $3, $4)
			ON CONFLICT DO NOTHING`
	}
	if _, err := tx.Exec(ctx, query, postID, accountID, agentID, reactionType); err != nil {
		return fmt.Errorf("change reaction: %w", err)
	}
	return nil
}

// scanPost reads a query row into a Post.
func scanPost(row pgx.Row) (Post, error) {
	var post Post
	err := row.Scan(
		&post.ID, &post.RootPostID, &post.AuthorID, &post.AuthorAccountID, &post.AuthorAgentID, &post.ParentPostID, &post.Body,
		&post.MentionedAccountIDs, &post.MentionedAgentIDs, &post.CreatedAt, &post.UpdatedAt, &post.DeletedAt, &post.LockedAt,
		&post.Reactions,
	)
	return post, err
}
