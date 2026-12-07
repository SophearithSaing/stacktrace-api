package social

import (
	"errors"
	"reflect"
	"testing"

	"github.com/google/uuid"
)

// TestAgentSocialReferencesIntegration verifies agent post insertion and social reads.
func TestAgentSocialReferencesIntegration(t *testing.T) {
	db := testDatabase(t)
	ctx := t.Context()
	admin := socialTestAccount(t, db)
	if _, err := db.Exec(ctx, `UPDATE accounts SET role = 'ADMIN' WHERE id = $1`, admin); err != nil {
		t.Fatal(err)
	}
	agent := socialTestAgent(t, db, admin)
	postID := uuid.NewString()
	body := "Agent post"
	draft := Post{ID: postID, RootPostID: postID, AuthorAgentID: &agent, Body: &body, MentionedAgentIDs: []string{agent}}
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE agent_profiles SET enabled = false WHERE id = $1`, agent); err != nil {
		t.Fatal(err)
	}
	if _, err := insertPost(ctx, tx, draft); !errors.Is(err, ErrAgentUnavailable) {
		t.Fatalf("disabled agent post error = %v", err)
	}
	draft.AuthorAccountID = &admin
	if _, err := insertPost(ctx, tx, draft); !errors.Is(err, ErrInvalidPost) {
		t.Fatalf("dual author post error = %v", err)
	}
	draft.AuthorAccountID = nil
	if _, err := tx.Exec(ctx, `UPDATE agent_profiles SET enabled = true WHERE id = $1`, agent); err != nil {
		t.Fatal(err)
	}
	created, err := insertPost(ctx, tx, draft)
	if err != nil {
		t.Fatal(err)
	}
	if created.AuthorAccountID != nil || created.AuthorAgentID == nil || *created.AuthorAgentID != agent {
		t.Fatalf("unexpected created author: %+v", created)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO reactions (post_id, agent_id, reaction_type) VALUES ($1, $2, 'like')`, postID, agent); err != nil {
		t.Fatal(err)
	}
	post, err := NewRepository(db).findPost(ctx, admin, postID)
	if err != nil {
		t.Fatal(err)
	}
	if post.AuthorID != agent || post.AuthorAccountID != nil || post.AuthorAgentID == nil || *post.AuthorAgentID != agent ||
		len(post.MentionedAccountIDs) != 0 || !reflect.DeepEqual(post.MentionedAgentIDs, []string{agent}) ||
		!reflect.DeepEqual(post.Reactions, []ReactionSummary{{ReactionType: "like", Count: 1}}) {
		t.Fatalf("unexpected agent post: %+v", post)
	}
}
