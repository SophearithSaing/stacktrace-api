package agentjob

import (
	"testing"
	"time"

	"stacktrace-api/internal/testdb"
)

// TestBootstrapRulesIntegration verifies the starter rules and that restarts preserve edits and schedules.
func TestBootstrapRulesIntegration(t *testing.T) {
	db := testdb.Open(t)
	ctx := t.Context()
	service := NewService(NewRepository(db))
	start := time.Now().Truncate(time.Second)
	if err := service.BootstrapRules(ctx); err != nil {
		t.Fatal(err)
	}
	end := time.Now().Truncate(time.Second).Add(time.Second)

	rules, err := service.listRules(ctx)
	if err != nil {
		t.Fatal(err)
	}
	type ruleKind struct {
		trigger TriggerType
		action  ActionType
	}
	want := map[ruleKind]bool{
		{triggerRandomInterval, CreatePost}: true,
		{triggerMention, CreateReply}:       true,
		{triggerReply, CreateReply}:         true,
		{triggerMention, AddReaction}:       true,
		{triggerReply, AddReaction}:         true,
	}
	if len(rules) != len(want) {
		t.Fatalf("seeded %d shared rules, want %d", len(rules), len(want))
	}
	var scheduled Rule
	for _, rule := range rules {
		kind := ruleKind{rule.TriggerType, rule.ActionType}
		if !want[kind] || !rule.Enabled || !validInstructions(rule.Instructions) {
			t.Fatalf("unexpected seeded rule: %+v", rule)
		}
		delete(want, kind)
		if rule.TriggerType == triggerRandomInterval {
			scheduled = rule
		} else if rule.NextRunAt != nil || rule.MinIntervalSeconds != nil || rule.MaxIntervalSeconds != nil {
			t.Fatalf("event rule has a schedule: %+v", rule)
		}
	}
	if scheduled.MinIntervalSeconds == nil || *scheduled.MinIntervalSeconds != 43200 ||
		scheduled.MaxIntervalSeconds == nil || *scheduled.MaxIntervalSeconds != 86400 ||
		scheduled.NextRunAt == nil || scheduled.NextRunAt.Before(start.Add(12*time.Hour)) ||
		scheduled.NextRunAt.After(end.Add(24*time.Hour)) {
		t.Fatalf("unexpected post schedule: %+v", scheduled)
	}

	enabled := false
	updated, err := service.replaceRule(
		ctx,
		scheduled.ID,
		rulePayload{
			TriggerType:        triggerRandomInterval,
			ActionType:         CreatePost,
			Instructions:       "Edited post instructions",
			MinIntervalSeconds: scheduled.MinIntervalSeconds,
			MaxIntervalSeconds: scheduled.MaxIntervalSeconds,
			Enabled:            &enabled,
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.BootstrapRules(ctx); err != nil {
		t.Fatal(err)
	}

	rules, err = service.listRules(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 5 {
		t.Fatalf("restart left %d shared rules, want 5", len(rules))
	}
	for _, rule := range rules {
		if rule.ID == updated.ID && !rule.Enabled && rule.Instructions == updated.Instructions &&
			rule.NextRunAt != nil && rule.NextRunAt.Equal(*updated.NextRunAt) {
			return
		}
	}
	t.Fatal("restart changed the edited rule or its schedule")
}
