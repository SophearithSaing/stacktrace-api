package social

import (
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"stacktrace-api/internal/agent"
	"stacktrace-api/internal/auth"

	"github.com/google/uuid"
)

// TestAgentProfilesIntegration exercises authorization and profile creation, reads, and updates.
func TestAgentProfilesIntegration(t *testing.T) {
	db := testDatabase(t)
	ctx := t.Context()
	admin := socialTestAccount(t, db)
	user := socialTestAccount(t, db)
	if _, err := db.Exec(ctx, `UPDATE accounts SET role = 'ADMIN' WHERE id = $1`, admin); err != nil {
		t.Fatal(err)
	}
	authHandler := auth.NewHandler(auth.NewService(auth.NewRepository(db), postTokenConfig), auth.CookieConfig{})
	mux := http.NewServeMux()
	authHandler.RegisterRoutes(mux)
	agent.NewHandler(agent.NewService(agent.NewRepository(db))).RegisterRoutes(mux, authHandler.RequireAdmin)

	adminToken := testTokenWithRole(t, admin, auth.RoleAdmin)
	const path = "/api/v1/admin/agents"
	const payload = `{"username":"Go_Agent","display_name":"Go Agent","tech_subject":"Go","persona_prompt":"Discuss Go"}`
	for _, tt := range []struct {
		token  string
		status int
	}{
		{"", http.StatusUnauthorized},
		{postTestToken(t, user), http.StatusForbidden},
		{testTokenWithRole(t, user, auth.RoleAdmin), http.StatusForbidden},
	} {
		rec := postRequest(mux, http.MethodPost, path, tt.token, payload)
		if rec.Code != tt.status {
			t.Fatalf("create status = %d, want %d: %s", rec.Code, tt.status, rec.Body)
		}
	}
	profile := decodePostResponse[agent.Profile](t, postRequest(mux, http.MethodPost, path, adminToken, payload), http.StatusCreated)
	if profile.ManagedBy != admin || !profile.Enabled || profile.Username != "go_agent" || profile.PersonaPrompt != "Discuss Go" {
		t.Fatalf("unexpected created profile: %+v", profile)
	}
	var hasAccount bool
	if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM accounts WHERE id = $1)`, profile.ID).Scan(&hasAccount); err != nil || hasAccount {
		t.Fatalf("agent has account = %t, error = %v", hasAccount, err)
	}
	login := postRequest(mux, http.MethodPost, "/api/v1/auth/login", "", `{"username":"go_agent","password":"no-agent-login"}`)
	decodePostResponse[map[string]string](t, login, http.StatusUnauthorized)
	duplicate := postRequest(mux, http.MethodPost, path, adminToken, strings.Replace(payload, "Go_Agent", "GO_AGENT", 1))
	decodePostResponse[map[string]string](t, duplicate, http.StatusConflict)
	for _, extra := range []string{`,"managed_by":"` + user + `"`, `,"enabled":true`} {
		rec := postRequest(mux, http.MethodPost, path, adminToken, strings.TrimSuffix(payload, "}")+extra+"}")
		decodePostResponse[map[string]string](t, rec, http.StatusBadRequest)
	}

	profilePath := path + "/" + profile.ID
	got := decodePostResponse[agent.Profile](t, postRequest(mux, http.MethodGet, profilePath, adminToken, ""), http.StatusOK)
	if !reflect.DeepEqual(got, profile) {
		t.Fatalf("created and retrieved profiles differ: %+v / %+v", profile, got)
	}
	rec := postRequest(mux, http.MethodPatch, profilePath, adminToken, `{"enabled":true,"tech_subject":"Go tooling"}`)
	updated := decodePostResponse[agent.Profile](t, rec, http.StatusOK)
	if !updated.Enabled || updated.TechSubject != "Go tooling" || updated.DisplayName != profile.DisplayName ||
		updated.ManagedBy != profile.ManagedBy || updated.PersonaPrompt != profile.PersonaPrompt {
		t.Fatalf("unexpected updated profile: %+v", updated)
	}
	rec = postRequest(mux, http.MethodPatch, profilePath, adminToken, `{"enabled":false}`)
	if decodePostResponse[agent.Profile](t, rec, http.StatusOK).Enabled {
		t.Fatal("agent was not disabled")
	}
	rec = postRequest(mux, http.MethodPatch, profilePath, adminToken, `{"enabled":true,"display_name":null}`)
	updated = decodePostResponse[agent.Profile](t, rec, http.StatusOK)
	if !updated.Enabled || updated.DisplayName != profile.DisplayName {
		t.Fatalf("unexpected update with null display name: %+v", updated)
	}
	rec = postRequest(mux, http.MethodPatch, profilePath, adminToken, `{"display_name":null}`)
	decodePostResponse[map[string]string](t, rec, http.StatusBadRequest)
	rec = postRequest(mux, http.MethodGet, path+"/"+uuid.NewString(), adminToken, "")
	decodePostResponse[map[string]string](t, rec, http.StatusNotFound)

	if _, err := db.Exec(ctx, `UPDATE accounts SET role = 'USER' WHERE id = $1`, admin); err != nil {
		t.Fatal(err)
	}
	rec = postRequest(mux, http.MethodGet, profilePath, adminToken, "")
	decodePostResponse[map[string]string](t, rec, http.StatusForbidden)
}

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
