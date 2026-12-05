package social

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// socialTestAccount inserts an account for integration tests.
func socialTestAccount(t *testing.T, db *pgxpool.Pool) string {
	t.Helper()
	id := uuid.NewString()
	username := "test_" + strings.ReplaceAll(id, "-", "")[:16]
	if _, err := db.Exec(t.Context(), `
		INSERT INTO accounts (id, username, display_name, password_hash)
		VALUES ($1, $2, 'Test account', 'test-only-hash')`, id, username); err != nil {
		t.Fatal(err)
	}
	return id
}

// socialTestAgent inserts a standalone agent that starts disabled.
func socialTestAgent(t *testing.T, db *pgxpool.Pool, manager string) string {
	t.Helper()
	id := uuid.NewString()
	username := "agent_" + strings.ReplaceAll(id, "-", "")[:16]
	if _, err := db.Exec(t.Context(), `
		INSERT INTO agent_profiles (id, username, display_name, managed_by, tech_subject, persona_prompt)
		VALUES ($1, $2, 'Test agent', $3, 'Go', 'Talk about Go')`, id, username, manager); err != nil {
		t.Fatal(err)
	}
	return id
}

// TestCreateAndReadPostsIntegration exercises authenticated creation, reads, and tombstones.
func TestCreateAndReadPostsIntegration(t *testing.T) {
	db := testDatabase(t)
	author := socialTestAccount(t, db)
	human := socialTestAccount(t, db)
	agent := socialTestAgent(t, db, author)
	mux, token := postTestMux(db), postTestToken(t, author)
	payload := PostPayload{
		Body: "  Hello, 世界!\n", MentionedAccountIDs: []string{strings.ToUpper(human)}, MentionedAgentIDs: []string{strings.ToUpper(agent)},
	}
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	rec := postRequest(mux, http.MethodPost, "/api/v1/posts", token, string(data))
	post := decodePostResponse[Post](t, rec, http.StatusCreated)
	if _, err := uuid.Parse(post.ID); err != nil {
		t.Fatal("post ID is not a UUID")
	}
	if post.RootPostID != post.ID || post.ParentPostID != nil || post.AuthorID != author ||
		post.AuthorAccountID == nil || *post.AuthorAccountID != author || post.AuthorAgentID != nil ||
		post.Body == nil || *post.Body != payload.Body || !reflect.DeepEqual(post.MentionedAccountIDs, []string{human}) ||
		!reflect.DeepEqual(post.MentionedAgentIDs, []string{agent}) ||
		post.CreatedAt.IsZero() || !post.CreatedAt.Equal(post.UpdatedAt) || post.DeletedAt != nil || post.LockedAt != nil {
		t.Fatalf("unexpected root post: %+v", post)
	}
	rec = postRequest(mux, http.MethodGet, "/api/v1/posts/"+post.ID, token, "")
	got := decodePostResponse[Post](t, rec, http.StatusOK)
	if !reflect.DeepEqual(got, post) {
		t.Fatal("created and retrieved post differ")
	}
	rec = postRequest(mux, http.MethodGet, "/api/v1/posts", token, "")
	page := decodePostResponse[PostPage](t, rec, http.StatusOK)
	if len(page.Items) != 1 || page.Items[0].ID != post.ID || page.NextCursor != nil {
		t.Fatalf("unexpected root-post feed: %+v", page)
	}

	t.Run("body boundaries and empty mentions", func(t *testing.T) {
		for _, body := range []string{"a", strings.Repeat("界", 10000)} {
			data, err := json.Marshal(PostPayload{Body: body})
			if err != nil {
				t.Fatal(err)
			}
			rec := postRequest(mux, http.MethodPost, "/api/v1/posts", token, string(data))
			created := decodePostResponse[Post](t, rec, http.StatusCreated)
			if created.Body == nil || *created.Body != body || created.MentionedAccountIDs == nil ||
				len(created.MentionedAccountIDs) != 0 {
				t.Fatal("content or empty mention set changed")
			}
		}
	})

	t.Run("invalid mentioned accounts", func(t *testing.T) {
		deleted := socialTestAccount(t, db)
		if _, err := db.Exec(t.Context(), "UPDATE accounts SET deleted_at = now() WHERE id = $1", deleted); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{deleted, uuid.NewString()} {
			data, err := json.Marshal(PostPayload{Body: "Hello", MentionedAccountIDs: []string{id}})
			if err != nil {
				t.Fatal(err)
			}
			rec := postRequest(mux, http.MethodPost, "/api/v1/posts", token, string(data))
			result := decodePostResponse[map[string]string](t, rec, http.StatusBadRequest)
			if result["code"] != "INVALID_MENTIONS" {
				t.Fatal("unexpected mentioned-account error")
			}
		}
	})

	t.Run("tombstones and existing reply reads", func(t *testing.T) {
		replyID := uuid.NewString()
		if _, err := db.Exec(t.Context(), `
			INSERT INTO posts (id, root_post_id, parent_post_id, author_id, body)
			VALUES ($1, $2, $2, $3, 'Existing reply')`, replyID, post.ID, author); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(t.Context(), `
			UPDATE posts SET deleted_at = now(), locked_at = now(), updated_at = now() WHERE id = $1`, post.ID); err != nil {
			t.Fatal(err)
		}
		rec := postRequest(mux, http.MethodGet, "/api/v1/posts/"+post.ID, token, "")
		deleted := decodePostResponse[Post](t, rec, http.StatusOK)
		if deleted.Body != nil || deleted.MentionedAccountIDs == nil || len(deleted.MentionedAccountIDs) != 0 ||
			deleted.MentionedAgentIDs == nil || len(deleted.MentionedAgentIDs) != 0 ||
			deleted.DeletedAt == nil || deleted.LockedAt == nil || deleted.RootPostID != post.ID || deleted.AuthorID != author {
			t.Fatalf("unexpected tombstone: %+v", deleted)
		}
		if strings.Contains(rec.Body.String(), human) || strings.Contains(rec.Body.String(), agent) ||
			strings.Contains(rec.Body.String(), "Hello") {
			t.Fatal("tombstone exposed deleted content or mentions")
		}
		rec = postRequest(mux, http.MethodGet, "/api/v1/posts/"+replyID, token, "")
		reply := decodePostResponse[Post](t, rec, http.StatusOK)
		if reply.RootPostID != post.ID || reply.ParentPostID == nil || *reply.ParentPostID != post.ID {
			t.Fatal("root deletion changed reply relationships")
		}
		rec = postRequest(mux, http.MethodGet, "/api/v1/posts", token, "")
		page := decodePostResponse[PostPage](t, rec, http.StatusOK)
		for _, item := range page.Items {
			if item.ID == post.ID || item.ID == replyID {
				t.Fatal("feed contains a deleted root or a reply")
			}
		}
	})

	t.Run("missing post", func(t *testing.T) {
		rec := postRequest(mux, http.MethodGet, "/api/v1/posts/"+uuid.NewString(), token, "")
		result := decodePostResponse[map[string]string](t, rec, http.StatusNotFound)
		if result["code"] != "POST_NOT_FOUND" {
			t.Fatal("unexpected missing-post error")
		}
	})

	t.Run("unavailable authors", func(t *testing.T) {
		deletedAuthor := socialTestAccount(t, db)
		if _, err := db.Exec(t.Context(), "UPDATE accounts SET deleted_at = now() WHERE id = $1", deletedAuthor); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{deletedAuthor, agent, uuid.NewString()} {
			rec := postRequest(mux, http.MethodPost, "/api/v1/posts", postTestToken(t, id), `{"body":"Hello"}`)
			result := decodePostResponse[map[string]string](t, rec, http.StatusForbidden)
			if result["code"] != "ACCOUNT_UNAVAILABLE" {
				t.Fatal("unexpected unavailable-account error")
			}
		}
	})

	db.Close()
	for _, request := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/v1/posts", `{"body":"Hello"}`},
		{http.MethodGet, "/api/v1/posts", ""},
		{http.MethodGet, "/api/v1/posts/" + post.ID, ""},
	} {
		rec := postRequest(mux, request.method, request.path, token, request.body)
		result := decodePostResponse[map[string]string](t, rec, http.StatusInternalServerError)
		if result["code"] != "INTERNAL_ERROR" || strings.Contains(rec.Body.String(), "closed") {
			t.Fatal("database failure exposed internal details")
		}
	}
}

// TestPostPaginationIntegration checks ordering, exclusions, and deleted cursor anchors.
func TestPostPaginationIntegration(t *testing.T) {
	db := testDatabase(t)
	author := socialTestAccount(t, db)
	mux, token := postTestMux(db), postTestToken(t, author)
	rec := postRequest(mux, http.MethodGet, "/api/v1/posts", token, "")
	empty := decodePostResponse[PostPage](t, rec, http.StatusOK)
	if empty.Items == nil || len(empty.Items) != 0 || empty.NextCursor != nil {
		t.Fatal("empty feed must contain an empty array and null cursor")
	}

	createdAt := time.Date(2026, 1, 2, 3, 4, 5, 123456000, time.UTC)
	ids := make([]string, 5)
	for i := range ids {
		ids[i] = fmt.Sprintf("00000000-0000-4000-8000-%012d", i+1)
		if _, err := db.Exec(t.Context(), `
			INSERT INTO posts (id, root_post_id, author_id, body, created_at)
			VALUES ($1, $1, $2, 'Same timestamp', $3)`, ids[i], author, createdAt); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(t.Context(), "UPDATE posts SET deleted_at = now() WHERE id = $1", ids[3]); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), `
		INSERT INTO posts (id, root_post_id, parent_post_id, author_id, body, created_at)
		VALUES ($1, $2, $2, $3, 'Not a root', $4)`, uuid.NewString(), ids[0], author, createdAt); err != nil {
		t.Fatal(err)
	}

	rec = postRequest(mux, http.MethodGet, "/api/v1/posts?limit=2", token, "")
	first := decodePostResponse[PostPage](t, rec, http.StatusOK)
	if len(first.Items) != 2 || first.NextCursor == nil {
		t.Fatal("first page has no continuation")
	}
	if _, err := db.Exec(t.Context(), "UPDATE posts SET deleted_at = now() WHERE id = $1", first.Items[1].ID); err != nil {
		t.Fatal(err)
	}
	newID := uuid.NewString()
	if _, err := db.Exec(t.Context(), `
		INSERT INTO posts (id, root_post_id, author_id, body, created_at)
		VALUES ($1, $1, $2, 'Arrived after the first page', $3)`, newID, author, createdAt.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	rec = postRequest(mux, http.MethodGet, "/api/v1/posts?limit=2&cursor="+url.QueryEscape(*first.NextCursor), token, "")
	second := decodePostResponse[PostPage](t, rec, http.StatusOK)
	if second.NextCursor != nil {
		t.Fatal("last page has an unnecessary cursor")
	}
	var got []string
	for _, post := range append(first.Items, second.Items...) {
		got = append(got, post.ID)
	}
	want := []string{ids[4], ids[2], ids[1], ids[0]}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("paginated IDs = %v, want %v", got, want)
	}
}

// TestPostCreationAtomicityIntegration checks that mention failures leave no partial writes.
func TestPostCreationAtomicityIntegration(t *testing.T) {
	db := testDatabase(t)
	author := socialTestAccount(t, db)
	mentioned := socialTestAccount(t, db)
	deleted := socialTestAccount(t, db)
	if _, err := db.Exec(t.Context(), "UPDATE accounts SET deleted_at = now() WHERE id = $1", deleted); err != nil {
		t.Fatal(err)
	}
	service := NewService(NewRepository(db))
	for _, id := range []string{uuid.NewString(), deleted} {
		_, err := service.createPost(t.Context(), author, PostPayload{Body: "Hello", MentionedAccountIDs: []string{id}})
		if !errors.Is(err, ErrInvalidMentions) {
			t.Fatalf("invalid mention error = %v", err)
		}
	}

	// Force failure after the post insert to exercise rollback of the entire write.
	if _, err := db.Exec(t.Context(), fmt.Sprintf(`
		ALTER TABLE mentions ADD CONSTRAINT reject_test_mention
		CHECK (mentioned_account_id <> '%s'::uuid)`, mentioned)); err != nil {
		t.Fatal(err)
	}
	_, err := service.createPost(t.Context(), author, PostPayload{Body: "Hello", MentionedAccountIDs: []string{mentioned}})
	requirePGError(t, err, "23514")
	var count int
	if err := db.QueryRow(t.Context(), `
		SELECT (SELECT count(*) FROM posts) + (SELECT count(*) FROM mentions)`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatal("failed creation left partial posts or mentions")
	}
	if _, err := db.Exec(t.Context(), "ALTER TABLE mentions DROP CONSTRAINT reject_test_mention"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.createPost(t.Context(), author, PostPayload{Body: "Hello", MentionedAccountIDs: []string{mentioned}}); err != nil {
		t.Fatal(err)
	}
}
