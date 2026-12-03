package social

import (
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestReactionsIntegration checks idempotency, ownership, and viewer-aware summaries on posts and replies.
func TestReactionsIntegration(t *testing.T) {
	db := testDatabase(t)
	author := socialTestAccount(t, db, "HUMAN")
	other := socialTestAccount(t, db, "HUMAN")
	viewer := socialTestAccount(t, db, "HUMAN")
	service := NewService(NewRepository(db))
	root, err := service.createPost(t.Context(), author, PostPayload{Body: "Root"})
	if err != nil {
		t.Fatal(err)
	}
	reply, err := service.createReply(t.Context(), author, root.ID, PostPayload{Body: "Reply"})
	if err != nil {
		t.Fatal(err)
	}
	mux := postTestMux(db)
	authorToken, otherToken, viewerToken := postTestToken(t, author), postTestToken(t, other), postTestToken(t, viewer)
	for _, post := range []Post{root, reply} {
		t.Run(*post.Body, func(t *testing.T) {
			path := "/api/v1/posts/" + post.ID + "/reactions/"
			react := func(method, reactionType, token, body string) {
				t.Helper()
				rec := postRequest(mux, method, path+url.PathEscape(reactionType), token, body)
				if rec.Code != http.StatusNoContent || rec.Body.Len() != 0 || rec.Header().Get("Cache-Control") != "no-store" {
					t.Fatalf("reaction returned %d: %s", rec.Code, rec.Body.String())
				}
			}
			react(http.MethodPut, "laugh", authorToken, fmt.Sprintf(`{"account_id":%q}`, other))
			var firstCreatedAt time.Time
			if err := db.QueryRow(t.Context(), `
				SELECT created_at FROM reactions
				WHERE post_id = $1 AND account_id = $2 AND reaction_type = 'laugh'`,
				post.ID, author).Scan(&firstCreatedAt); err != nil {
				t.Fatal(err)
			}
			react(http.MethodPut, "laugh", authorToken, "")
			var count int
			var unchangedCreatedAt time.Time
			if err := db.QueryRow(t.Context(), `
				SELECT count(*), min(created_at) FROM reactions WHERE post_id = $1`, post.ID).
				Scan(&count, &unchangedCreatedAt); err != nil {
				t.Fatal(err)
			}
			if count != 1 || !unchangedCreatedAt.Equal(firstCreatedAt) {
				t.Fatal("repeated PUT duplicated or replaced the reaction")
			}
			react(http.MethodPut, "laugh", otherToken, "")
			react(http.MethodPut, "like", authorToken, "")

			for _, current := range []struct {
				token string
				want  []ReactionSummary
			}{
				{authorToken, []ReactionSummary{{"laugh", 2, true}, {"like", 1, true}}},
				{otherToken, []ReactionSummary{{"laugh", 2, true}, {"like", 1, false}}},
				{viewerToken, []ReactionSummary{{"laugh", 2, false}, {"like", 1, false}}},
			} {
				rec := postRequest(mux, http.MethodGet, "/api/v1/posts/"+post.ID, current.token, "")
				got := decodePostResponse[Post](t, rec, http.StatusOK)
				if !reflect.DeepEqual(got.Reactions, current.want) {
					t.Fatalf("reaction summary = %+v, want %+v", got.Reactions, current.want)
				}
				listPath := "/api/v1/posts"
				if post.ParentPostID != nil {
					listPath += "/" + *post.ParentPostID + "/replies"
				}
				rec = postRequest(mux, http.MethodGet, listPath, current.token, "")
				page := decodePostResponse[PostPage](t, rec, http.StatusOK)
				if len(page.Items) != 1 || !reflect.DeepEqual(page.Items[0].Reactions, current.want) {
					t.Fatal("list response omitted or misattributed reaction summaries")
				}
			}

			react(http.MethodDelete, "laugh", authorToken, "")
			react(http.MethodDelete, "laugh", authorToken, "")
			react(http.MethodDelete, "laugh", viewerToken, fmt.Sprintf(`{"account_id":%q}`, other))
			rec := postRequest(mux, http.MethodGet, "/api/v1/posts/"+post.ID, authorToken, "")
			got := decodePostResponse[Post](t, rec, http.StatusOK)
			if !reflect.DeepEqual(got.Reactions, []ReactionSummary{{"laugh", 1, false}, {"like", 1, true}}) {
				t.Fatal("removing a reaction affected another account or reaction type")
			}
			react(http.MethodDelete, "laugh", otherToken, "")
			react(http.MethodDelete, "like", authorToken, "")
			react(http.MethodDelete, "absent", authorToken, "")
			rec = postRequest(mux, http.MethodGet, "/api/v1/posts/"+post.ID, authorToken, "")
			got = decodePostResponse[Post](t, rec, http.StatusOK)
			if got.Reactions == nil || len(got.Reactions) != 0 {
				t.Fatal("empty reaction summary must be an empty array")
			}
			var updatedAt time.Time
			if err := db.QueryRow(t.Context(), "SELECT updated_at FROM posts WHERE id = $1", post.ID).Scan(&updatedAt); err != nil {
				t.Fatal(err)
			}
			if !updatedAt.Equal(post.UpdatedAt) {
				t.Fatal("reactions changed the post's content timestamp")
			}
		})
	}

	t.Run("summary isolation", func(t *testing.T) {
		otherRoot, err := service.createPost(t.Context(), author, PostPayload{Body: "Other root"})
		if err != nil {
			t.Fatal(err)
		}
		otherReply, err := service.createReply(t.Context(), author, root.ID, PostPayload{Body: "Other reply"})
		if err != nil {
			t.Fatal(err)
		}
		want := map[string][]ReactionSummary{
			root.ID:       {{"like", 1, true}},
			otherRoot.ID:  {{"laugh", 1, false}},
			reply.ID:      {{"laugh", 1, true}},
			otherReply.ID: {{"like", 1, false}},
		}
		for _, reaction := range []struct {
			postID    string
			accountID string
			kind      string
		}{
			{root.ID, author, "like"},
			{otherRoot.ID, other, "laugh"},
			{reply.ID, author, "laugh"},
			{otherReply.ID, other, "like"},
		} {
			if err := service.addReaction(t.Context(), reaction.accountID, reaction.postID, reaction.kind); err != nil {
				t.Fatal(err)
			}
			rec := postRequest(mux, http.MethodGet, "/api/v1/posts/"+reaction.postID, authorToken, "")
			post := decodePostResponse[Post](t, rec, http.StatusOK)
			if !reflect.DeepEqual(post.Reactions, want[post.ID]) {
				t.Fatal("single-post summary included another post's reactions")
			}
		}
		for _, path := range []string{"/api/v1/posts", "/api/v1/posts/" + root.ID + "/replies"} {
			rec := postRequest(mux, http.MethodGet, path, authorToken, "")
			page := decodePostResponse[PostPage](t, rec, http.StatusOK)
			if len(page.Items) != 2 {
				t.Fatal("expected two independently summarized posts")
			}
			for _, post := range page.Items {
				if !reflect.DeepEqual(post.Reactions, want[post.ID]) {
					t.Fatal("page summary included another post's reactions")
				}
			}
		}
	})

	t.Run("case and Unicode boundaries", func(t *testing.T) {
		types := []string{"like", "Like", "👍", strings.Repeat("界", 32)}
		for _, reactionType := range types {
			rec := postRequest(mux, http.MethodPut, "/api/v1/posts/"+root.ID+"/reactions/"+url.PathEscape(reactionType), authorToken, "")
			if rec.Code != http.StatusNoContent {
				t.Fatalf("valid reaction returned %d: %s", rec.Code, rec.Body.String())
			}
		}
		rec := postRequest(mux, http.MethodGet, "/api/v1/posts/"+root.ID, authorToken, "")
		post := decodePostResponse[Post](t, rec, http.StatusOK)
		if len(post.Reactions) != len(types) {
			t.Fatal("distinct reaction names were lost or combined")
		}
		for _, summary := range post.Reactions {
			if summary.Count != 1 || !summary.Reacted {
				t.Fatal("incorrect custom reaction count or viewer state")
			}
		}
	})

	t.Run("missing targets", func(t *testing.T) {
		path := "/api/v1/posts/" + uuid.NewString() + "/reactions/like"
		for _, method := range []string{http.MethodPut, http.MethodDelete} {
			result := decodePostResponse[map[string]string](t, postRequest(mux, method, path, authorToken, ""), http.StatusNotFound)
			if result["code"] != "POST_NOT_FOUND" {
				t.Fatal("unexpected missing-target error")
			}
		}
	})

	t.Run("unavailable accounts", func(t *testing.T) {
		deleted := socialTestAccount(t, db, "HUMAN")
		deletedAgent := socialTestAccount(t, db, "AGENT")
		if _, err := db.Exec(t.Context(), "UPDATE accounts SET deleted_at = now() WHERE id = ANY($1::uuid[])", []string{deleted, deletedAgent}); err != nil {
			t.Fatal(err)
		}
		for _, accountID := range []string{deleted, deletedAgent, uuid.NewString()} {
			for _, method := range []string{http.MethodPut, http.MethodDelete} {
				rec := postRequest(mux, method, "/api/v1/posts/"+root.ID+"/reactions/like", postTestToken(t, accountID), "")
				result := decodePostResponse[map[string]string](t, rec, http.StatusForbidden)
				if result["code"] != "ACCOUNT_UNAVAILABLE" {
					t.Fatal("unexpected unavailable-account error")
				}
			}
		}
	})

	t.Run("stale targets", func(t *testing.T) {
		if _, err := db.Exec(t.Context(), "UPDATE posts SET deleted_at = now() WHERE id = $1", root.ID); err != nil {
			t.Fatal(err)
		}
		path := "/api/v1/posts/" + root.ID + "/reactions/like"
		rec := postRequest(mux, http.MethodPut, path, authorToken, "")
		result := decodePostResponse[map[string]string](t, rec, http.StatusConflict)
		if result["code"] != "POST_DELETED" {
			t.Fatal("unexpected stale-target error")
		}
		rec = postRequest(mux, http.MethodDelete, path, authorToken, "")
		if rec.Code != http.StatusNoContent {
			t.Fatal("existing reactions could not be removed from a stale target")
		}
		rec = postRequest(mux, http.MethodGet, "/api/v1/posts/"+root.ID, authorToken, "")
		post := decodePostResponse[Post](t, rec, http.StatusOK)
		if post.Reactions == nil || len(post.Reactions) != 0 {
			t.Fatal("tombstone exposed reaction summaries")
		}
	})

	db.Close()
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		rec := postRequest(mux, method, "/api/v1/posts/"+reply.ID+"/reactions/like", authorToken, "")
		result := decodePostResponse[map[string]string](t, rec, http.StatusInternalServerError)
		if result["code"] != "INTERNAL_ERROR" || strings.Contains(rec.Body.String(), "closed") {
			t.Fatal("reaction failure exposed database details")
		}
	}
}

// TestReactionConcurrentIdempotencyIntegration checks simultaneous duplicate additions and removals.
func TestReactionConcurrentIdempotencyIntegration(t *testing.T) {
	db := testDatabase(t)
	author := socialTestAccount(t, db, "HUMAN")
	service := NewService(NewRepository(db))
	post, err := service.createPost(t.Context(), author, PostPayload{Body: "Root"})
	if err != nil {
		t.Fatal(err)
	}
	for _, add := range []bool{true, false} {
		results := make(chan error, 8)
		for i := 0; i < cap(results); i++ {
			go func() {
				if add {
					results <- service.addReaction(t.Context(), author, post.ID, "laugh")
				} else {
					results <- service.removeReaction(t.Context(), author, post.ID, "laugh")
				}
			}()
		}
		for i := 0; i < cap(results); i++ {
			if err := <-results; err != nil {
				t.Errorf("concurrent reaction operation failed: %v", err)
			}
		}
		var count int
		if err := db.QueryRow(t.Context(), "SELECT count(*) FROM reactions WHERE post_id = $1", post.ID).Scan(&count); err != nil {
			t.Fatal(err)
		}
		want := 0
		if add {
			want = 1
		}
		if count != want {
			t.Fatalf("reaction count = %d, want %d", count, want)
		}
	}
}
