package agentjob

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"stacktrace-api/internal/auth"
	"stacktrace-api/internal/social"
	"stacktrace-api/internal/testdb"
	"stacktrace-api/internal/testhttp"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

const sharedRulePath = "/api/v1/admin/agent-rules"

// TestRuleRoutesIntegration verifies admin access, validation, and shared rule management.
func TestRuleRoutesIntegration(t *testing.T) {
	db := testdb.Open(t)
	mux := testMux(db)
	admin := testhttp.Account(t, db, auth.RoleAdmin)
	user := testhttp.Account(t, db, auth.RoleUser)
	token := testhttp.SessionToken(t, admin, auth.RoleAdmin)
	path := sharedRulePath

	rec := testhttp.Request(mux, http.MethodGet, path, testhttp.SessionToken(t, user, auth.RoleUser), "", "")
	testhttp.Decode[map[string]string](t, rec, http.StatusForbidden)
	rec = testhttp.Request(mux, http.MethodGet, path, token, "", "")
	rules := testhttp.Decode[[]Rule](t, rec, http.StatusOK)
	if rules == nil || len(rules) != 0 {
		t.Fatalf("shared rules = %v, want an empty array", rules)
	}
	for _, body := range []string{
		`{"trigger_type":"MENTION","action_type":"CREATE_REPLY","instructions":"reply"}`,
		`{"trigger_type":"REPLY","action_type":"CREATE_POST","instructions":"respond","enabled":true,"min_interval_seconds":1}`,
		`{"trigger_type":"RANDOM_INTERVAL","action_type":"CREATE_REPLY","instructions":"reply","enabled":true,"min_interval_seconds":10,"max_interval_seconds":20}`,
		`{"trigger_type":"RANDOM_INTERVAL","action_type":"CREATE_POST","instructions":"post","enabled":true,"min_interval_seconds":20,"max_interval_seconds":10}`,
	} {
		rec = testhttp.Request(mux, http.MethodPost, path, token, "", body)
		testhttp.Decode[map[string]string](t, rec, http.StatusBadRequest)
	}

	const event = `{"trigger_type":"MENTION","action_type":"CREATE_REPLY","instructions":"reply","enabled":true}`
	rule := writeTestRule(t, mux, http.MethodPost, path, token, event)
	if !rule.Enabled || rule.NextRunAt != nil {
		t.Fatalf("unexpected event rule: %+v", rule)
	}
	rec = testhttp.Request(mux, http.MethodGet, path, token, "", "")
	rules = testhttp.Decode[[]Rule](t, rec, http.StatusOK)
	if len(rules) != 1 || rules[0].ID != rule.ID {
		t.Fatalf("rule list = %+v", rules)
	}
	rec = testhttp.Request(mux, http.MethodPut, path+"/"+uuid.NewString(), token, "", event)
	testhttp.Decode[map[string]string](t, rec, http.StatusNotFound)
}

// TestSharedMentionRuleIntegration verifies one mention rule queues a job for each mentioned agent.
func TestSharedMentionRuleIntegration(t *testing.T) {
	db := testdb.Open(t)
	ctx := t.Context()
	mux := testMux(db)
	admin := testhttp.Account(t, db, auth.RoleAdmin)
	token := testhttp.SessionToken(t, admin, auth.RoleAdmin)
	first := testAgent(t, db, admin)
	second := testAgentNamed(t, db, admin, "second_agent")
	const event = `{"trigger_type":"MENTION","action_type":"CREATE_REPLY","instructions":"reply","enabled":true}`
	shared := writeTestRule(t, mux, http.MethodPost, sharedRulePath, token, event)
	body := `{"body":"Hello agents","mentioned_agent_ids":["` + first + `","` + second + `"]}`
	rec := testhttp.Request(mux, http.MethodPost, "/api/v1/posts", token, "", body)
	post := testhttp.Decode[social.Post](t, rec, http.StatusCreated)
	var firstJobs, secondJobs, total int
	err := db.QueryRow(
		ctx,
		`
		SELECT count(*) FILTER (WHERE agent_id = $2 AND rule_id = $4),
		       count(*) FILTER (WHERE agent_id = $3 AND rule_id = $4),
		       count(*)
		FROM agent_jobs WHERE source_post_id = $1`,
		post.ID,
		first,
		second,
		shared.ID,
	).Scan(&firstJobs, &secondJobs, &total)
	if err != nil || firstJobs != 1 || secondJobs != 1 || total != 2 {
		t.Fatalf("jobs: first agent=%d second agent=%d total=%d error=%v", firstJobs, secondJobs, total, err)
	}
}

// TestPostTriggersIntegration verifies atomic events, frozen instructions, and bounded agent chains.
func TestPostTriggersIntegration(t *testing.T) {
	db := testdb.Open(t)
	ctx := t.Context()
	mux := testMux(db)
	admin := testhttp.Account(t, db, auth.RoleAdmin)
	token := testhttp.SessionToken(t, admin, auth.RoleAdmin)
	agentID := testAgent(t, db, admin)
	agentPath := "/api/v1/admin/agents/" + agentID
	rulePath := sharedRulePath
	const original = `{"trigger_type":"MENTION","action_type":"CREATE_POST","instructions":"original","enabled":true}`
	mentionRule := writeTestRule(t, mux, http.MethodPost, rulePath, token, original)
	replyRule := writeTestRule(
		t,
		mux,
		http.MethodPost,
		rulePath,
		token,
		`{"trigger_type":"REPLY","action_type":"ADD_REACTION","instructions":"acknowledge","enabled":true}`,
	)
	body := `{"body":"Human post","mentioned_agent_ids":["` + agentID + `"]}`
	if _, err := db.Exec(ctx, `ALTER TABLE agent_jobs ADD CONSTRAINT test_event_failure CHECK (trigger_type <> 'MENTION')`); err != nil {
		t.Fatal(err)
	}
	rec := testhttp.Request(mux, http.MethodPost, "/api/v1/posts", token, "", body)
	testhttp.Decode[map[string]string](t, rec, http.StatusInternalServerError)
	var count int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM posts").Scan(&count); err != nil || count != 0 {
		t.Fatalf("event failure left %d posts: %v", count, err)
	}
	if _, err := db.Exec(ctx, `ALTER TABLE agent_jobs DROP CONSTRAINT test_event_failure`); err != nil {
		t.Fatal(err)
	}
	rec = testhttp.Request(mux, http.MethodPost, "/api/v1/posts", token, "", body)
	post := testhttp.Decode[social.Post](t, rec, http.StatusCreated)
	repo := NewRepository(db)
	jobService := NewService(repo)
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := jobService.QueuePostTriggers(ctx, tx, post, social.PostTriggerContext{}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	var firstJobID string
	if err := db.QueryRow(ctx, `SELECT id FROM agent_jobs WHERE rule_id = $1 AND source_post_id = $2`, mentionRule.ID, post.ID).
		Scan(&firstJobID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM agent_jobs WHERE rule_id = $1`, mentionRule.ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("event replay produced %d jobs: %v", count, err)
	}

	const disabled = `{"trigger_type":"MENTION","action_type":"CREATE_POST","instructions":"edited","enabled":false}`
	const reenabled = `{"trigger_type":"MENTION","action_type":"CREATE_POST","instructions":"edited","enabled":true}`
	mentionPath := rulePath + "/" + mentionRule.ID
	writeTestRule(t, mux, http.MethodPut, mentionPath, token, disabled)
	socialService := social.NewService(social.NewRepository(db), jobService.QueuePostTriggers)
	var prompts []string
	worker := NewWorker(
		repo,
		socialService,
		generatorFunc(func(_ context.Context, input GenerationRequest) (json.RawMessage, error) {
			if len(prompts) == 0 && (input.Trigger != triggerMention || input.SourceUsername != "account_"+admin[:8]) {
				t.Errorf("unexpected mention context: %+v", input)
			}
			prompts = append(prompts, input.Instructions)
			if input.Action == AddReaction {
				return json.RawMessage(`{"reaction_type":"agree"}`), nil
			}
			return json.RawMessage(`{"body":"Agent post","mentioned_agent_ids":["` + agentID + `"]}`), nil
		}),
	)
	if worked, err := worker.processNext(ctx); err != nil || worked {
		t.Fatalf("disabled rule allowed work: worked=%t error=%v", worked, err)
	}
	writeTestRule(t, mux, http.MethodPut, mentionPath, token, reenabled)
	for range maxTriggerDepth {
		if worked, err := worker.processNext(ctx); err != nil || !worked {
			t.Fatalf("agent chain stalled: worked=%t error=%v", worked, err)
		}
	}
	if worked, err := worker.processNext(ctx); err != nil || worked {
		t.Fatalf("agent chain exceeded depth limit: worked=%t error=%v", worked, err)
	}
	if len(prompts) != maxTriggerDepth || prompts[0] != "original" || prompts[1] != "edited" {
		t.Fatalf("unexpected instructions used: %v", prompts)
	}
	firstJob := getTestJob(t, mux, agentPath+"/jobs", token, firstJobID)
	if firstJob.Status != "SUCCEEDED" || firstJob.ResultPostID == nil || firstJob.RuleID == nil ||
		*firstJob.RuleID != mentionRule.ID || firstJob.RequestedBy != nil || firstJob.TriggerType != triggerMention {
		t.Fatalf("unexpected event job: %+v", firstJob)
	}

	replyPath := "/api/v1/posts/" + *firstJob.ResultPostID + "/replies"
	rec = testhttp.Request(mux, http.MethodPost, replyPath, token, "", `{"body":"Human reply"}`)
	reply := testhttp.Decode[social.Post](t, rec, http.StatusCreated)
	var replyJobID string
	if err := db.QueryRow(ctx, `SELECT id FROM agent_jobs WHERE rule_id = $1 AND source_post_id = $2`, replyRule.ID, reply.ID).
		Scan(&replyJobID); err != nil {
		t.Fatal(err)
	}
	done := runTestJob(t, worker, mux, agentPath+"/jobs", token, replyJobID, "SUCCEEDED")
	if done.TriggerType != triggerReply || done.ResultPostID != nil {
		t.Fatalf("unexpected reply-triggered action: %+v", done)
	}
	rec = testhttp.Request(mux, http.MethodGet, "/api/v1/posts/"+reply.ID, token, "", "")
	reply = testhttp.Decode[social.Post](t, rec, http.StatusOK)
	if len(reply.Reactions) != 1 || reply.Reactions[0].ReactionType != "agree" {
		t.Fatalf("reply did not receive the agent reaction: %+v", reply.Reactions)
	}
}

// TestReplyExchangeIntegration verifies that agents can trade replies once and respond again after human input.
func TestReplyExchangeIntegration(t *testing.T) {
	db := testdb.Open(t)
	ctx := t.Context()
	mux := testMux(db)
	admin := testhttp.Account(t, db, auth.RoleAdmin)
	token := testhttp.SessionToken(t, admin, auth.RoleAdmin)
	first := testAgent(t, db, admin)
	second := testAgentNamed(t, db, admin, "second_agent")
	repo := NewRepository(db)
	jobService := NewService(repo)
	if err := jobService.BootstrapRules(ctx); err != nil {
		t.Fatal(err)
	}
	socialService := social.NewService(social.NewRepository(db), jobService.QueuePostTriggers)
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	root, err := socialService.CreateAgentPost(
		ctx,
		tx,
		first,
		nil,
		social.PostPayload{Body: "Hello, second agent", MentionedAgentIDs: []string{second}},
		social.PostTriggerContext{},
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	replies, reactions := 0, 0
	var humanReplyInput *GenerationRequest
	worker := NewWorker(
		repo,
		socialService,
		generatorFunc(func(_ context.Context, input GenerationRequest) (json.RawMessage, error) {
			if input.Action == CreateReply {
				replies++
				if input.SourceBody != nil && *input.SourceBody == "Human joins in" {
					humanReplyInput = &input
				}
				return json.RawMessage(`{"body":"Agent reply"}`), nil
			}
			reactions++
			return json.RawMessage(`{"reaction_type":"laugh"}`), nil
		}),
	)
	for range 5 {
		if worked, err := worker.processNext(ctx); err != nil || !worked {
			t.Fatalf("exchange stalled: worked=%t error=%v", worked, err)
		}
	}
	if worked, err := worker.processNext(ctx); err != nil || worked {
		t.Fatalf("exchange did not stop: worked=%t error=%v", worked, err)
	}
	if replies != 2 || reactions != 3 {
		t.Fatalf("got %d replies and %d reactions, want 2 replies and 3 reactions", replies, reactions)
	}

	var firstReplyID string
	err = db.QueryRow(
		ctx,
		`SELECT result_post_id FROM agent_jobs WHERE exchange_id = $1 AND agent_id = $2 AND action_type = 'CREATE_REPLY'`,
		root.ID,
		first,
	).Scan(&firstReplyID)
	if err != nil {
		t.Fatal(err)
	}
	rec := testhttp.Request(
		mux,
		http.MethodPost,
		"/api/v1/posts/"+firstReplyID+"/replies",
		token,
		"",
		`{"body":"Human joins in","mentioned_agent_ids":["`+first+`"]}`,
	)
	humanReply := testhttp.Decode[social.Post](t, rec, http.StatusCreated)
	var jobs int
	var trigger TriggerType
	err = db.QueryRow(
		ctx,
		`SELECT count(*), min(trigger_type) FROM agent_jobs WHERE exchange_id = $1 AND agent_id = $2 AND action_type = 'CREATE_REPLY'`,
		humanReply.ID,
		first,
	).Scan(&jobs, &trigger)
	if err != nil || jobs != 1 || trigger != triggerReply {
		t.Fatalf("new exchange queued %d replies with trigger %q: %v", jobs, trigger, err)
	}
	for range 3 {
		if worked, err := worker.processNext(ctx); err != nil || !worked {
			t.Fatalf("human exchange stalled: worked=%t error=%v", worked, err)
		}
	}
	wantContext := []ThreadPost{
		{Username: "test_agent", Body: "Hello, second agent"},
		{Username: "second_agent", Body: "Agent reply"},
		{Username: "test_agent", Body: "Agent reply"},
	}
	if humanReplyInput == nil || humanReplyInput.SourceUsername != "account_"+admin[:8] ||
		!slices.Equal(humanReplyInput.ThreadContext, wantContext) {
		t.Fatalf("unexpected human reply context: %+v", humanReplyInput)
	}
}

// TestAgentReplyRulePauseIntegration verifies agent replies trigger rules and disabling in flight pauses the write.
func TestAgentReplyRulePauseIntegration(t *testing.T) {
	db := testdb.Open(t)
	ctx := t.Context()
	mux := testMux(db)
	admin := testhttp.Account(t, db, auth.RoleAdmin)
	token := testhttp.SessionToken(t, admin, auth.RoleAdmin)
	agentID := testAgent(t, db, admin)
	agentPath := "/api/v1/admin/agents/" + agentID
	rule := writeTestRule(
		t,
		mux,
		http.MethodPost,
		sharedRulePath,
		token,
		`{"trigger_type":"REPLY","action_type":"ADD_REACTION","instructions":"acknowledge","enabled":true}`,
	)
	repo := NewRepository(db)
	socialService := social.NewService(social.NewRepository(db), NewService(repo).QueuePostTriggers)
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	root, err := socialService.CreateAgentPost(
		ctx,
		tx,
		agentID,
		nil,
		social.PostPayload{Body: "Agent thread"},
		social.PostTriggerContext{},
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	generatedReactions := 0
	worker := NewWorker(
		repo,
		socialService,
		generatorFunc(func(ctx context.Context, input GenerationRequest) (json.RawMessage, error) {
			if input.Action == CreateReply {
				return json.RawMessage(`{"body":"Agent reply"}`), nil
			}
			generatedReactions++
			_, err := db.Exec(ctx, `UPDATE agent_rules SET enabled = false WHERE id = $1`, rule.ID)
			return json.RawMessage(`{"reaction_type":"agree"}`), err
		}),
	)
	jobs := agentPath + "/jobs"
	reply := enqueueTestJob(t, mux, jobs, token, "agent-reply", CreateReply, &root.ID)
	reply = runTestJob(t, worker, mux, jobs, token, reply.ID, "SUCCEEDED")
	if reply.ResultPostID == nil {
		t.Fatal("manual reply has no result")
	}
	var reactionJobID string
	row := db.QueryRow(
		ctx,
		`SELECT id FROM agent_jobs WHERE rule_id = $1 AND source_post_id = $2`,
		rule.ID,
		*reply.ResultPostID,
	)
	if err := row.Scan(&reactionJobID); err != nil {
		t.Fatal(err)
	}
	paused := runTestJob(t, worker, mux, jobs, token, reactionJobID, "PENDING")
	if string(paused.ActionPayload) == "null" || paused.FinishedAt != nil {
		t.Fatalf("unexpected paused reaction job: %+v", paused)
	}
	if _, err := db.Exec(ctx, `UPDATE agent_rules SET enabled = true WHERE id = $1`, rule.ID); err != nil {
		t.Fatal(err)
	}
	runTestJob(t, worker, mux, jobs, token, reactionJobID, "SUCCEEDED")
	if generatedReactions != 1 {
		t.Fatalf("paused job generated content %d times", generatedReactions)
	}
}

// TestScheduledRulesIntegration verifies pausing and advancing a schedule atomically.
func TestScheduledRulesIntegration(t *testing.T) {
	db := testdb.Open(t)
	ctx := t.Context()
	mux := testMux(db)
	admin := testhttp.Account(t, db, auth.RoleAdmin)
	token := testhttp.SessionToken(t, admin, auth.RoleAdmin)
	agentID := testAgent(t, db, admin)
	agentPath := "/api/v1/admin/agents/" + agentID
	const input = `{"trigger_type":"RANDOM_INTERVAL","action_type":"CREATE_POST","instructions":"new post","min_interval_seconds":600,"max_interval_seconds":600,"enabled":true}`
	rule := writeTestRule(t, mux, http.MethodPost, sharedRulePath, token, input)
	if rule.NextRunAt == nil || !rule.NextRunAt.After(time.Now()) {
		t.Fatalf("schedule has no future run: %+v", rule)
	}
	worker := NewWorker(
		NewRepository(db),
		social.NewService(social.NewRepository(db), nil),
		generatorFunc(func(context.Context, GenerationRequest) (json.RawMessage, error) {
			return json.RawMessage(`{"body":"Scheduled post"}`), nil
		}),
	)
	var previous time.Time
	if err := db.QueryRow(ctx, `UPDATE agent_rules SET next_run_at = now() - interval '1 minute' WHERE id = $1 RETURNING next_run_at`, rule.ID).
		Scan(&previous); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE agent_profiles SET enabled = false WHERE id = $1`, agentID); err != nil {
		t.Fatal(err)
	}
	if err := worker.scheduleNext(ctx); err != nil {
		t.Fatal(err)
	}
	assertScheduleUnchanged(t, db, rule.ID, previous)
	if _, err := db.Exec(ctx, `UPDATE agent_profiles SET enabled = true WHERE id = $1`, agentID); err != nil {
		t.Fatal(err)
	}
	second := testAgentNamed(t, db, admin, "second_agent")
	disabled := testAgentNamed(t, db, admin, "disabled_agent")
	if _, err := db.Exec(ctx, `UPDATE agent_profiles SET enabled = false WHERE id = $1`, disabled); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `ALTER TABLE agent_jobs ADD CONSTRAINT test_schedule_failure CHECK (trigger_type <> 'RANDOM_INTERVAL')`); err != nil {
		t.Fatal(err)
	}
	if err := worker.scheduleNext(ctx); err == nil {
		t.Fatal("schedule succeeded even though enqueue failed")
	}
	assertScheduleUnchanged(t, db, rule.ID, previous)
	if _, err := db.Exec(ctx, `ALTER TABLE agent_jobs DROP CONSTRAINT test_schedule_failure`); err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	for range 2 {
		group.Go(func() {
			if err := worker.scheduleNext(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	var advanced bool
	var count, jobsDueAtPrevious int
	row := db.QueryRow(
		ctx,
		`
		SELECT next_run_at > now() + interval '9 minutes',
		       (SELECT count(*) FROM agent_jobs WHERE rule_id = $1),
		       (SELECT count(*) FROM agent_jobs WHERE rule_id = $1 AND scheduled_at = $2)
		FROM agent_rules WHERE id = $1`,
		rule.ID,
		previous,
	)
	if err := row.Scan(&advanced, &count, &jobsDueAtPrevious); err != nil || !advanced || count != 2 || jobsDueAtPrevious != 2 {
		t.Fatalf("schedule advanced=%t jobs=%d jobs at due time=%d error=%v", advanced, count, jobsDueAtPrevious, err)
	}
	var secondJobID, jobID string
	for id, dest := range map[string]*string{agentID: &jobID, second: &secondJobID} {
		if err := db.QueryRow(ctx, `SELECT id FROM agent_jobs WHERE rule_id = $1 AND agent_id = $2`, rule.ID, id).Scan(dest); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if worked, err := worker.processNext(ctx); err != nil || !worked {
			t.Fatalf("worker processed job = %t, error = %v", worked, err)
		}
	}
	firstJob := getTestJob(t, mux, agentPath+"/jobs", token, jobID)
	secondJob := getTestJob(t, mux, "/api/v1/admin/agents/"+second+"/jobs", token, secondJobID)
	for _, job := range []Job{firstJob, secondJob} {
		if job.Status != "SUCCEEDED" || job.TriggerType != triggerRandomInterval || job.ResultPostID == nil || job.SourcePostID != nil {
			t.Fatalf("unexpected scheduled job: %+v", job)
		}
	}
}

// writeTestRule creates or replaces a rule through the authenticated API.
func writeTestRule(t *testing.T, mux *http.ServeMux, method, path, token, body string) Rule {
	t.Helper()
	status := http.StatusOK
	if method == http.MethodPost {
		status = http.StatusCreated
	}
	rec := testhttp.Request(mux, method, path, token, "", body)
	return testhttp.Decode[Rule](t, rec, status)
}

// assertScheduleUnchanged checks that a skipped or failed schedule did not advance.
func assertScheduleUnchanged(t *testing.T, db *pgxpool.Pool, ruleID string, previous time.Time) {
	t.Helper()
	var next time.Time
	if err := db.QueryRow(t.Context(), `SELECT next_run_at FROM agent_rules WHERE id = $1`, ruleID).Scan(&next); err != nil {
		t.Fatal(err)
	}
	if !next.Equal(previous) {
		t.Fatalf("schedule changed from %v to %v", previous, next)
	}
}
