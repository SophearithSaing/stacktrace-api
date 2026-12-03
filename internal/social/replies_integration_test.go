package social

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestCreateAndReadRepliesIntegration checks nested replies, mentions, authentication, and read isolation.
func TestCreateAndReadRepliesIntegration(t *testing.T) {
	db := testDatabase(t)
	author := socialTestAccount(t, db, "HUMAN")
	replyAuthor := socialTestAccount(t, db, "HUMAN")
	agent := socialTestAccount(t, db, "AGENT")
	service := NewService(NewRepository(db))
	root, err := service.createPost(t.Context(), author, PostPayload{Body: "Root"})
	if err != nil {
		t.Fatal(err)
	}
	mux := postTestMux(db)
	token := postTestToken(t, replyAuthor)
	path := "/api/v1/posts/" + root.ID + "/replies"
	rec := postRequest(mux, http.MethodGet, path, token, "")
	empty := decodePostResponse[PostPage](t, rec, http.StatusOK)
	if empty.Items == nil || len(empty.Items) != 0 || empty.NextCursor != nil {
		t.Fatal("a post without replies must return an empty array and null cursor")
	}

	payload := PostPayload{Body: "  Reply, 世界!\n", MentionedAccountIDs: []string{strings.ToUpper(author), agent}}
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	rec = postRequest(mux, http.MethodPost, path, token, string(data))
	reply := decodePostResponse[Post](t, rec, http.StatusCreated)
	mentions := []string{author, agent}
	sort.Strings(mentions)
	if _, err := uuid.Parse(reply.ID); err != nil {
		t.Fatal("reply ID is not a UUID")
	}
	if reply.ID == root.ID || reply.ParentPostID == nil || *reply.ParentPostID != root.ID ||
		reply.RootPostID != root.ID || reply.AuthorID != replyAuthor || reply.Body == nil ||
		*reply.Body != payload.Body || !reflect.DeepEqual(reply.MentionedAccountIDs, mentions) ||
		reply.CreatedAt.IsZero() || !reply.CreatedAt.Equal(reply.UpdatedAt) {
		t.Fatalf("unexpected reply: %+v", reply)
	}
	rec = postRequest(mux, http.MethodGet, "/api/v1/posts/"+reply.ID, token, "")
	read := decodePostResponse[Post](t, rec, http.StatusOK)
	if !reflect.DeepEqual(read, reply) {
		t.Fatal("created and retrieved replies differ")
	}

	rec = postRequest(mux, http.MethodPost, "/api/v1/posts/"+reply.ID+"/replies",
		postTestToken(t, author), `{"body":"Nested reply"}`)
	nested := decodePostResponse[Post](t, rec, http.StatusCreated)
	if nested.ParentPostID == nil || *nested.ParentPostID != reply.ID || nested.RootPostID != root.ID ||
		nested.AuthorID != author || nested.MentionedAccountIDs == nil || len(nested.MentionedAccountIDs) != 0 {
		t.Fatalf("unexpected nested reply: %+v", nested)
	}
	rec = postRequest(mux, http.MethodPost, path, token, `{"body":"Sibling reply"}`)
	sibling := decodePostResponse[Post](t, rec, http.StatusCreated)
	rec = postRequest(mux, http.MethodGet, path, token, "")
	page := decodePostResponse[PostPage](t, rec, http.StatusOK)
	if len(page.Items) != 2 || page.NextCursor != nil {
		t.Fatal("root replies must include only its two direct children")
	}
	got := []string{page.Items[0].ID, page.Items[1].ID}
	want := []string{reply.ID, sibling.ID}
	sort.Strings(got)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatal("root reply listing included a nested or unrelated post")
	}
	rec = postRequest(mux, http.MethodGet, "/api/v1/posts/"+reply.ID+"/replies", token, "")
	page = decodePostResponse[PostPage](t, rec, http.StatusOK)
	if len(page.Items) != 1 || page.Items[0].ID != nested.ID {
		t.Fatal("nested replies must be listed under their immediate parent")
	}
	rec = postRequest(mux, http.MethodGet, "/api/v1/posts", token, "")
	page = decodePostResponse[PostPage](t, rec, http.StatusOK)
	if len(page.Items) != 1 || page.Items[0].ID != root.ID {
		t.Fatal("replies appeared in the root-post feed")
	}

	t.Run("missing parents", func(t *testing.T) {
		missingPath := "/api/v1/posts/" + uuid.NewString() + "/replies"
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			rec := postRequest(mux, method, missingPath, token, `{"body":"Hello"}`)
			result := decodePostResponse[map[string]string](t, rec, http.StatusNotFound)
			if result["code"] != "POST_NOT_FOUND" {
				t.Fatal("unexpected missing-parent error")
			}
		}
	})

	t.Run("invalid mentions", func(t *testing.T) {
		deleted := socialTestAccount(t, db, "HUMAN")
		if _, err := db.Exec(t.Context(), "UPDATE accounts SET deleted_at = now() WHERE id = $1", deleted); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{deleted, uuid.NewString()} {
			data, err := json.Marshal(PostPayload{Body: "Hello", MentionedAccountIDs: []string{id}})
			if err != nil {
				t.Fatal(err)
			}
			rec := postRequest(mux, http.MethodPost, path, token, string(data))
			result := decodePostResponse[map[string]string](t, rec, http.StatusBadRequest)
			if result["code"] != "INVALID_MENTIONS" {
				t.Fatal("unexpected invalid-mention error")
			}
		}
	})

	t.Run("unavailable authors", func(t *testing.T) {
		deleted := socialTestAccount(t, db, "HUMAN")
		deletedAgent := socialTestAccount(t, db, "AGENT")
		if _, err := db.Exec(t.Context(), "UPDATE accounts SET deleted_at = now() WHERE id = ANY($1::uuid[])", []string{deleted, deletedAgent}); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{deleted, deletedAgent, uuid.NewString()} {
			rec := postRequest(mux, http.MethodPost, path, postTestToken(t, id), `{"body":"Hello"}`)
			result := decodePostResponse[map[string]string](t, rec, http.StatusForbidden)
			if result["code"] != "ACCOUNT_UNAVAILABLE" {
				t.Fatal("unexpected unavailable-author error")
			}
		}
	})

	db.Close()
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		rec := postRequest(mux, method, path, token, `{"body":"Hello"}`)
		result := decodePostResponse[map[string]string](t, rec, http.StatusInternalServerError)
		if result["code"] != "INTERNAL_ERROR" || strings.Contains(rec.Body.String(), "closed") {
			t.Fatal("database failure exposed internal details")
		}
	}
}

// TestReplyPaginationIntegration checks chronological ordering, timestamp ties, and direct-parent isolation.
func TestReplyPaginationIntegration(t *testing.T) {
	db := testDatabase(t)
	author := socialTestAccount(t, db, "HUMAN")
	repo := NewRepository(db)
	root, err := repo.createRootPost(t.Context(), author, "Root", nil)
	if err != nil {
		t.Fatal(err)
	}
	otherRoot, err := repo.createRootPost(t.Context(), author, "Other root", nil)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 1, 2, 3, 4, 5, 123456000, time.UTC)
	var want []string
	for index, suffix := range []int{99, 1, 2, 3, 4, 5, 0} {
		id := fmt.Sprintf("00000000-0000-4000-8000-%012d", suffix)
		createdAt := base
		if index == 0 {
			createdAt = base.Add(-time.Hour)
		} else if suffix == 0 {
			createdAt = base.Add(time.Hour)
		}
		if _, err := db.Exec(t.Context(), `
			INSERT INTO posts (id, root_post_id, parent_post_id, author_id, body, created_at)
			VALUES ($1, $2, $2, $3, 'Reply', $4)`, id, root.ID, author, createdAt); err != nil {
			t.Fatal(err)
		}
		want = append(want, id)
	}
	if _, err := repo.createReply(t.Context(), author, otherRoot.ID, "Other conversation", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.createReply(t.Context(), author, want[1], "Nested child", nil); err != nil {
		t.Fatal(err)
	}

	mux, token := postTestMux(db), postTestToken(t, author)
	path := "/api/v1/posts/" + root.ID + "/replies?limit=2"
	var got []string
	for pageNumber := 0; ; pageNumber++ {
		if pageNumber > 4 {
			t.Fatal("reply pagination did not terminate")
		}
		rec := postRequest(mux, http.MethodGet, path, token, "")
		page := decodePostResponse[PostPage](t, rec, http.StatusOK)
		if len(page.Items) == 0 || len(page.Items) > 2 {
			t.Fatal("unexpected reply page size")
		}
		for _, reply := range page.Items {
			got = append(got, reply.ID)
		}
		if page.NextCursor == nil {
			break
		}
		path = "/api/v1/posts/" + root.ID + "/replies?limit=2&cursor=" + url.QueryEscape(*page.NextCursor)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("paginated replies = %v, want %v", got, want)
	}
}

// TestReplyCreationAtomicityIntegration checks missing parents and rollback after a partial mention write.
func TestReplyCreationAtomicityIntegration(t *testing.T) {
	db := testDatabase(t)
	author := socialTestAccount(t, db, "HUMAN")
	mentions := []string{socialTestAccount(t, db, "HUMAN"), socialTestAccount(t, db, "AGENT")}
	sort.Strings(mentions)
	service := NewService(NewRepository(db))
	root, err := service.createPost(t.Context(), author, PostPayload{Body: "Root"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.createReply(t.Context(), author, uuid.NewString(), PostPayload{Body: "Hello"})
	if !errors.Is(err, ErrPostNotFound) {
		t.Fatalf("missing parent error = %v", err)
	}
	if _, err := db.Exec(t.Context(), fmt.Sprintf(`
		ALTER TABLE mentions ADD CONSTRAINT reject_test_mention
		CHECK (mentioned_account_id <> '%s'::uuid)`, mentions[1])); err != nil {
		t.Fatal(err)
	}
	_, err = service.createReply(t.Context(), author, root.ID, PostPayload{Body: "Hello", MentionedAccountIDs: mentions})
	requirePGError(t, err, "23514")
	var postCount, mentionCount int
	if err := db.QueryRow(t.Context(), `
		SELECT (SELECT count(*) FROM posts), (SELECT count(*) FROM mentions)`).Scan(&postCount, &mentionCount); err != nil {
		t.Fatal(err)
	}
	if postCount != 1 || mentionCount != 0 {
		t.Fatal("failed reply creation left a partial post or mention set")
	}
	if _, err := db.Exec(t.Context(), "ALTER TABLE mentions DROP CONSTRAINT reject_test_mention"); err != nil {
		t.Fatal(err)
	}
	reply, err := service.createReply(t.Context(), author, root.ID, PostPayload{Body: "Hello", MentionedAccountIDs: mentions})
	if err != nil {
		t.Fatal(err)
	}
	if reply.RootPostID != root.ID || reply.ParentPostID == nil || *reply.ParentPostID != root.ID {
		t.Fatal("reply did not inherit its existing parent's root")
	}
}
