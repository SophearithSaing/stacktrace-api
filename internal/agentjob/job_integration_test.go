package agentjob

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"stacktrace-api/internal/auth"
	"stacktrace-api/internal/social"
	"stacktrace-api/internal/testdb"
	"stacktrace-api/internal/testhttp"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type generatorFunc func(context.Context, GenerationRequest) (json.RawMessage, error)

// Generate calls the test generator.
func (f generatorFunc) Generate(ctx context.Context, request GenerationRequest) (json.RawMessage, error) {
	return f(ctx, request)
}

// TestManualAgentJobsIntegration runs all supported actions through the admin API and worker.
func TestManualAgentJobsIntegration(t *testing.T) {
	db := testdb.Open(t)
	ctx := t.Context()
	mux := testMux(db)
	admin := testhttp.Account(t, db, auth.RoleAdmin)
	user := testhttp.Account(t, db, auth.RoleUser)
	token := testhttp.SessionToken(t, admin, auth.RoleAdmin)
	agentID := testAgent(t, db, admin)
	jobs := "/api/v1/admin/agents/" + agentID + "/jobs"

	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)
	body := fmt.Sprintf(`{"action_type":"CREATE_POST","instructions":"write a root post","scheduled_at":%q}`, future)
	rec := testhttp.Request(mux, http.MethodPost, jobs, "", "post", body)
	testhttp.Decode[map[string]string](t, rec, http.StatusUnauthorized)
	rec = testhttp.Request(mux, http.MethodPost, jobs, testhttp.SessionToken(t, user, auth.RoleUser), "post", body)
	testhttp.Decode[map[string]string](t, rec, http.StatusForbidden)
	rec = testhttp.Request(mux, http.MethodPost, jobs, token, "", body)
	testhttp.Decode[map[string]string](t, rec, http.StatusBadRequest)
	rec = testhttp.Request(mux, http.MethodPost, jobs, token, "no-target", `{"action_type":"CREATE_REPLY","instructions":"reply"}`)
	testhttp.Decode[map[string]string](t, rec, http.StatusBadRequest)

	rec = testhttp.Request(mux, http.MethodPost, jobs, token, "post", body)
	root := testhttp.Decode[Job](t, rec, http.StatusAccepted)
	rec = testhttp.Request(mux, http.MethodPost, jobs, token, "post", body)
	if replay := testhttp.Decode[Job](t, rec, http.StatusOK); replay.ID != root.ID {
		t.Fatal("idempotency replay returned a different job")
	}
	rec = testhttp.Request(mux, http.MethodPost, jobs, token, "post", strings.Replace(body, "root post", "different post", 1))
	testhttp.Decode[map[string]string](t, rec, http.StatusConflict)
	rec = testhttp.Request(mux, http.MethodGet, "/api/v1/admin/agents/"+uuid.NewString()+"/jobs/"+root.ID, token, "", "")
	testhttp.Decode[map[string]string](t, rec, http.StatusNotFound)

	var calls atomic.Int32
	worker := NewWorker(
		NewRepository(db),
		social.NewService(social.NewRepository(db), nil),
		generatorFunc(func(_ context.Context, input GenerationRequest) (json.RawMessage, error) {
			calls.Add(1)
			switch input.Action {
			case CreatePost:
				return json.RawMessage(`{"body":"Agent root","mentioned_account_ids":["` + user + `","@alex"]}`), nil
			case CreateReply:
				if input.SourceBody == nil || *input.SourceBody != "Agent root" || input.SourceUsername != "test_agent" {
					return nil, fmt.Errorf("unexpected reply context: %+v", input)
				}
				return json.RawMessage(fmt.Sprintf(
					`{"body":"Agent reply","mentioned_agent_ids":[%q,%q]}`,
					agentID,
					uuid.NewString(),
				)), nil
			default:
				return json.RawMessage(`{"reaction_type":"laugh"}`), nil
			}
		}),
	)
	if worked, err := worker.processNext(ctx); err != nil || worked {
		t.Fatalf("future job ran early: worked=%t error=%v", worked, err)
	}
	rec = testhttp.Request(mux, http.MethodPost, jobs+"/"+root.ID+"/run", token, "", "")
	testhttp.Decode[Job](t, rec, http.StatusOK)
	root = runTestJob(t, worker, mux, jobs, token, root.ID, "SUCCEEDED")
	if root.ResultPostID == nil || root.Attempts != 1 {
		t.Fatalf("unexpected root result: %+v", root)
	}
	rootID := *root.ResultPostID
	rec = testhttp.Request(mux, http.MethodGet, "/api/v1/posts/"+rootID, token, "", "")
	post := testhttp.Decode[social.Post](t, rec, http.StatusOK)
	if post.AuthorAgentID == nil || *post.AuthorAgentID != agentID ||
		len(post.MentionedAccountIDs) != 0 {
		t.Fatalf("unexpected generated post: %+v", post)
	}
	rec = testhttp.Request(mux, http.MethodPost, jobs+"/"+root.ID+"/run", token, "", "")
	testhttp.Decode[map[string]string](t, rec, http.StatusConflict)

	reply := enqueueTestJob(t, mux, jobs, token, "reply", CreateReply, &rootID)
	reply = runTestJob(t, worker, mux, jobs, token, reply.ID, "SUCCEEDED")
	if reply.ResultPostID == nil {
		t.Fatal("reply is missing its result post")
	}
	rec = testhttp.Request(mux, http.MethodGet, "/api/v1/posts/"+*reply.ResultPostID, token, "", "")
	post = testhttp.Decode[social.Post](t, rec, http.StatusOK)
	if post.ParentPostID == nil || *post.ParentPostID != rootID || post.RootPostID != rootID ||
		post.AuthorAgentID == nil || *post.AuthorAgentID != agentID || len(post.MentionedAgentIDs) != 0 {
		t.Fatalf("unexpected generated reply: %+v", post)
	}

	rec = testhttp.Request(mux, http.MethodPut, "/api/v1/posts/"+rootID+"/reactions/laugh", token, "", "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("add account reaction: %d %s", rec.Code, rec.Body)
	}
	for _, tt := range []struct {
		action ActionType
		count  int64
	}{
		{AddReaction, 2},
		{RemoveReaction, 1},
	} {
		for i := range 2 {
			key := fmt.Sprintf("%s-%d", tt.action, i)
			job := enqueueTestJob(t, mux, jobs, token, key, tt.action, &rootID)
			done := runTestJob(t, worker, mux, jobs, token, job.ID, "SUCCEEDED")
			if done.ResultPostID != nil {
				t.Fatal("reaction job unexpectedly recorded a result post")
			}
			rec = testhttp.Request(mux, http.MethodGet, "/api/v1/posts/"+rootID, token, "", "")
			post = testhttp.Decode[social.Post](t, rec, http.StatusOK)
			if len(post.Reactions) != 1 || post.Reactions[0].Count != tt.count || !post.Reactions[0].Reacted {
				t.Fatalf("unexpected reaction summary: %+v", post.Reactions)
			}
		}
	}
	if calls.Load() != 6 {
		t.Fatalf("generation calls = %d, want 6", calls.Load())
	}
}

// TestAgentReactionAllowlistIntegration rejects unsupported output and regenerates stale saved reactions.
func TestAgentReactionAllowlistIntegration(t *testing.T) {
	db := testdb.Open(t)
	ctx := t.Context()
	mux := testMux(db)
	admin := testhttp.Account(t, db, auth.RoleAdmin)
	token := testhttp.SessionToken(t, admin, auth.RoleAdmin)
	agentID := testAgent(t, db, admin)
	jobs := "/api/v1/admin/agents/" + agentID + "/jobs"
	rec := testhttp.Request(mux, http.MethodPost, "/api/v1/posts", token, "", `{"body":"Human post"}`)
	post := testhttp.Decode[social.Post](t, rec, http.StatusCreated)
	job := enqueueTestJob(t, mux, jobs, token, "reaction-allowlist", AddReaction, &post.ID)

	const unsupported = `{"reaction_type":"side_eye"}`
	output := json.RawMessage(unsupported)
	worker := NewWorker(
		NewRepository(db),
		social.NewService(social.NewRepository(db), nil),
		generatorFunc(func(context.Context, GenerationRequest) (json.RawMessage, error) {
			return output, nil
		}),
	)
	failed := runTestJob(t, worker, mux, jobs, token, job.ID, "FAILED")
	if failed.LastError == nil || *failed.LastError != "Together generated invalid action content" {
		t.Fatalf("unexpected job failure: %+v", failed)
	}
	_, err := db.Exec(ctx, `UPDATE agent_jobs SET action_payload = $2::jsonb WHERE id = $1`, job.ID, unsupported)
	if err != nil {
		t.Fatal(err)
	}
	output = json.RawMessage(`{"reaction_type":"fire"}`)
	rec = testhttp.Request(mux, http.MethodPost, jobs+"/"+job.ID+"/retry", token, "", "")
	testhttp.Decode[Job](t, rec, http.StatusOK)
	runTestJob(t, worker, mux, jobs, token, job.ID, "SUCCEEDED")

	rec = testhttp.Request(mux, http.MethodGet, "/api/v1/posts/"+post.ID, token, "", "")
	post = testhttp.Decode[social.Post](t, rec, http.StatusOK)
	if len(post.Reactions) != 1 || post.Reactions[0].ReactionType != "fire" {
		t.Fatalf("unexpected reactions: %+v", post.Reactions)
	}
}

// TestManualJobRecoveryIntegration checks exclusive claiming, stale leases, and retry after rollback.
func TestManualJobRecoveryIntegration(t *testing.T) {
	db := testdb.Open(t)
	ctx := t.Context()
	mux := testMux(db)
	admin := testhttp.Account(t, db, auth.RoleAdmin)
	token := testhttp.SessionToken(t, admin, auth.RoleAdmin)
	agentID := testAgent(t, db, admin)
	jobs := "/api/v1/admin/agents/" + agentID + "/jobs"
	job := enqueueTestJob(t, mux, jobs, token, "recover", CreatePost, nil)
	repo := NewRepository(db)
	stale, err := repo.claimJob(ctx)
	if err != nil || stale.ID != job.ID {
		t.Fatalf("initial job claim: %+v error=%v", stale, err)
	}
	if _, err := db.Exec(ctx, `UPDATE agent_jobs SET lease_expires_at = now() - interval '1 second' WHERE id = $1`, job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `ALTER TABLE agent_jobs ADD CONSTRAINT test_completion_failure CHECK (status <> 'SUCCEEDED') NOT VALID`); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	worker := NewWorker(
		repo,
		social.NewService(social.NewRepository(db), nil),
		generatorFunc(func(context.Context, GenerationRequest) (json.RawMessage, error) {
			calls.Add(1)
			return json.RawMessage(`{"body":"Saved across retry"}`), nil
		}),
	)
	var group sync.WaitGroup
	for range 2 {
		group.Go(func() {
			if _, err := worker.processNext(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()

	failed := getTestJob(t, mux, jobs, token, job.ID)
	if failed.Status != "FAILED" || failed.Attempts != 2 || failed.LastError == nil || string(failed.ActionPayload) == "null" ||
		failed.ResultPostID != nil || calls.Load() != 1 {
		t.Fatalf("unexpected failed job: %+v; calls=%d", failed, calls.Load())
	}
	var count int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM posts WHERE author_agent_id = $1`, agentID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("failed job left a social write: count=%d error=%v", count, err)
	}
	if err := repo.saveJobPayload(ctx, stale, json.RawMessage(`{"body":"stale"}`)); err != errJobClaimLost {
		t.Fatalf("stale worker updated the payload: %v", err)
	}
	if _, err := db.Exec(ctx, `ALTER TABLE agent_jobs DROP CONSTRAINT test_completion_failure`); err != nil {
		t.Fatal(err)
	}
	rec := testhttp.Request(mux, http.MethodPost, jobs+"/"+job.ID+"/retry", token, "", "")
	testhttp.Decode[Job](t, rec, http.StatusOK)
	done := runTestJob(t, worker, mux, jobs, token, job.ID, "SUCCEEDED")
	if done.ResultPostID == nil || done.Attempts != 3 || calls.Load() != 1 {
		t.Fatalf("retry did not reuse the saved payload: %+v calls=%d", done, calls.Load())
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM posts WHERE author_agent_id = $1`, agentID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("retry wrote the wrong number of posts: count=%d error=%v", count, err)
	}
}

// TestManualJobGenerationFailureIntegration checks generation errors and an agent disabled in flight.
func TestManualJobGenerationFailureIntegration(t *testing.T) {
	db := testdb.Open(t)
	ctx := t.Context()
	mux := testMux(db)
	admin := testhttp.Account(t, db, auth.RoleAdmin)
	token := testhttp.SessionToken(t, admin, auth.RoleAdmin)
	agentID := testAgent(t, db, admin)
	jobs := "/api/v1/admin/agents/" + agentID + "/jobs"
	repo := NewRepository(db)
	service := social.NewService(social.NewRepository(db), nil)
	for _, tt := range []struct {
		key     string
		raw     json.RawMessage
		err     error
		message string
	}{
		{"invalid", json.RawMessage(`{"body":"hello","target_id":"other"}`), nil, "Together generated invalid action content"},
		{"rate-limit", nil, togetherHTTPError{status: 429}, "Together returned HTTP 429"},
	} {
		worker := NewWorker(repo, service, generatorFunc(func(context.Context, GenerationRequest) (json.RawMessage, error) {
			return tt.raw, tt.err
		}))
		job := enqueueTestJob(t, mux, jobs, token, tt.key, CreatePost, nil)
		failed := runTestJob(t, worker, mux, jobs, token, job.ID, "FAILED")
		if failed.LastError == nil || *failed.LastError != tt.message || string(failed.ActionPayload) != "null" {
			t.Fatalf("unexpected generation failure: %+v", failed)
		}
	}
	worker := NewWorker(repo, service, generatorFunc(func(ctx context.Context, _ GenerationRequest) (json.RawMessage, error) {
		_, err := db.Exec(ctx, `UPDATE agent_profiles SET enabled = false WHERE id = $1`, agentID)
		return json.RawMessage(`{"body":"Save this for later"}`), err
	}))
	job := enqueueTestJob(t, mux, jobs, token, "paused", CreatePost, nil)
	paused := runTestJob(t, worker, mux, jobs, token, job.ID, "PENDING")
	if string(paused.ActionPayload) == "null" || paused.ResultPostID != nil {
		t.Fatalf("unexpected paused job: %+v", paused)
	}
	if worked, err := worker.processNext(ctx); err != nil || worked {
		t.Fatalf("disabled agent's job was claimed: worked=%t error=%v", worked, err)
	}
	if _, err := db.Exec(ctx, `UPDATE agent_profiles SET enabled = true WHERE id = $1`, agentID); err != nil {
		t.Fatal(err)
	}
	runTestJob(t, worker, mux, jobs, token, job.ID, "SUCCEEDED")
}

// TestManualReplyFailureLogIntegration checks provider diagnostics for a failed reply.
func TestManualReplyFailureLogIntegration(t *testing.T) {
	db := testdb.Open(t)
	mux := testMux(db)
	admin := testhttp.Account(t, db, auth.RoleAdmin)
	token := testhttp.SessionToken(t, admin, auth.RoleAdmin)
	agentID := testAgent(t, db, admin)
	jobs := "/api/v1/admin/agents/" + agentID + "/jobs"
	rec := testhttp.Request(mux, http.MethodPost, "/api/v1/posts", token, "", `{"body":"source context"}`)
	source := testhttp.Decode[social.Post](t, rec, http.StatusCreated)

	var logs bytes.Buffer
	defaultLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(defaultLogger) })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("CF-Ray", "together-request")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","code":"context_length_exceeded","message":"context length exceeded (test-key)"},"extra":"raw response field"}`))
	}))
	defer server.Close()
	client := NewTogetherClient("test-key", "test-model", 16384)
	client.endpoint = server.URL
	worker := NewWorker(
		NewRepository(db),
		social.NewService(social.NewRepository(db), nil),
		client,
	)
	job := enqueueTestJob(t, mux, jobs, token, "failed-reply", CreateReply, &source.ID)
	failed := runTestJob(t, worker, mux, jobs, token, job.ID, "FAILED")
	if failed.LastError == nil || *failed.LastError != "Together returned HTTP 400" {
		t.Fatalf("unexpected failed job summary: %+v", failed)
	}
	for _, detail := range []string{
		"agent job attempt failed",
		"job_id=" + job.ID,
		"agent_id=" + agentID,
		"action_type=CREATE_REPLY",
		"trigger_type=MANUAL",
		"source_post_id=" + source.ID,
		"attempt=1",
		"error.http_status=400",
		"error.model=test-model",
		"error.request_id=together-request",
		"error.type=invalid_request_error",
		"error.code=context_length_exceeded",
		"context length exceeded ([redacted])",
	} {
		if !strings.Contains(logs.String(), detail) {
			t.Errorf("missing %q in worker log: %s", detail, &logs)
		}
	}
	for _, detail := range []string{"test-key", "source context", "raw response field"} {
		if strings.Contains(logs.String(), detail) {
			t.Errorf("unexpected %q in worker log: %s", detail, &logs)
		}
	}
}

// testMux registers job and social routes using real authentication middleware.
func testMux(db *pgxpool.Pool) *http.ServeMux {
	mux, authHandler := testhttp.NewMux(db)
	jobService := NewService(NewRepository(db))
	NewHandler(jobService).RegisterRoutes(mux, authHandler.RequireAdmin)
	socialService := social.NewService(social.NewRepository(db), jobService.QueuePostTriggers)
	social.NewHandler(socialService).RegisterRoutes(mux, authHandler.RequireAuth)
	return mux
}

// testAgent inserts a profile for the worker to use.
func testAgent(t *testing.T, db *pgxpool.Pool, adminID string) string {
	t.Helper()
	return testAgentNamed(t, db, adminID, "test_agent")
}

// testAgentNamed inserts a profile with a distinct username for multi-agent tests.
func testAgentNamed(t *testing.T, db *pgxpool.Pool, adminID, username string) string {
	t.Helper()
	row := db.QueryRow(
		t.Context(),
		`
		INSERT INTO agent_profiles (username, display_name, managed_by, tech_subject, persona_prompt)
		VALUES ($2, 'Test agent', $1, 'Go', 'Talk about Go')
		RETURNING id`,
		adminID,
		username,
	)
	var id string
	if err := row.Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// enqueueTestJob queues an immediate job through the admin API.
func enqueueTestJob(t *testing.T, mux *http.ServeMux, path, token, key string, action ActionType, source *string) Job {
	t.Helper()
	body, err := json.Marshal(jobPayload{ActionType: action, Instructions: "Test this action", SourcePostID: source})
	if err != nil {
		t.Fatal(err)
	}
	rec := testhttp.Request(mux, http.MethodPost, path, token, key, string(body))
	return testhttp.Decode[Job](t, rec, http.StatusAccepted)
}

// getTestJob reads a job through the admin API.
func getTestJob(t *testing.T, mux *http.ServeMux, path, token, id string) Job {
	t.Helper()
	rec := testhttp.Request(mux, http.MethodGet, path+"/"+id, token, "", "")
	return testhttp.Decode[Job](t, rec, http.StatusOK)
}

// runTestJob processes the next job and checks the expected status.
func runTestJob(t *testing.T, worker *Worker, mux *http.ServeMux, path, token, id, status string) Job {
	t.Helper()
	if worked, err := worker.processNext(t.Context()); err != nil || !worked {
		t.Fatalf("worker processed job = %t, error = %v", worked, err)
	}
	job := getTestJob(t, mux, path, token, id)
	if job.Status != status {
		t.Fatalf("job status = %s, want %s: %+v", job.Status, status, job)
	}
	return job
}
