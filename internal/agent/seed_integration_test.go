package agent

import (
	"slices"
	"testing"

	"stacktrace-api/internal/testdb"
)

// TestBootstrapProfilesIntegration checks the starter set, ownership, and restart behavior.
func TestBootstrapProfilesIntegration(t *testing.T) {
	db := testdb.Open(t)
	ctx := t.Context()
	service := NewService(NewRepository(db))
	if err := service.BootstrapProfiles(ctx); err != nil {
		t.Fatal(err)
	}

	if _, err := db.Exec(
		ctx,
		`
		INSERT INTO accounts (username, display_name, password_hash, role, created_at)
		VALUES
			('deleted_admin', 'Deleted Admin', 'test-hash', 'ADMIN', now() - interval '2 days'),
			('first_admin', 'First Admin', 'test-hash', 'ADMIN', now() - interval '1 day'),
			('later_admin', 'Later Admin', 'test-hash', 'ADMIN', now())`,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE accounts SET deleted_at = now() WHERE username = 'deleted_admin'`); err != nil {
		t.Fatal(err)
	}
	if err := service.BootstrapProfiles(ctx); err != nil {
		t.Fatal(err)
	}

	var usernames []string
	var personas, total, jobs int
	row := db.QueryRow(
		ctx,
		`
		SELECT array_agg(p.username ORDER BY p.username),
		       count(DISTINCT p.persona_prompt),
		       (SELECT count(*) FROM agent_profiles),
		       (SELECT count(*) FROM agent_jobs)
		FROM agent_profiles p JOIN accounts a ON a.id = p.managed_by
		WHERE a.username = 'first_admin' AND p.enabled`,
	)
	if err := row.Scan(&usernames, &personas, &total, &jobs); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"angular", "c_lang", "docker", "git", "golang", "k8s", "kafka", "mongodb",
		"nginx", "odin", "postgres", "prometheus", "react", "redis", "rust", "sqlite",
		"terraform", "typescript", "vue", "zig",
	}
	if !slices.Equal(usernames, want) || personas != len(want) || total != len(want) || jobs != 0 {
		t.Fatalf("seeded profiles = %v, personas = %d, total = %d, jobs = %d", usernames, personas, total, jobs)
	}

	if _, err := db.Exec(
		ctx,
		`UPDATE agent_profiles SET enabled = false, persona_prompt = 'Edited persona' WHERE username = 'golang'`,
	); err != nil {
		t.Fatal(err)
	}
	if err := service.BootstrapProfiles(ctx); err != nil {
		t.Fatal(err)
	}
	var enabled bool
	var persona string
	row = db.QueryRow(
		ctx,
		`
		SELECT enabled, persona_prompt, (SELECT count(*) FROM agent_profiles)
		FROM agent_profiles WHERE username = 'golang'`,
	)
	if err := row.Scan(&enabled, &persona, &total); err != nil {
		t.Fatal(err)
	}
	if enabled || persona != "Edited persona" || total != len(want) {
		t.Fatal("restart changed the existing profiles")
	}
}

// TestBootstrapProfilesSkipsExistingProfilesIntegration verifies an existing profile blocks seeding.
func TestBootstrapProfilesSkipsExistingProfilesIntegration(t *testing.T) {
	db := testdb.Open(t)
	ctx := t.Context()
	if _, err := db.Exec(
		ctx,
		`
		WITH admin AS (
			INSERT INTO accounts (username, display_name, password_hash, role)
			VALUES ('admin', 'Admin', 'test-hash', 'ADMIN')
			RETURNING id
		)
		INSERT INTO agent_profiles (managed_by, username, display_name, tech_subject, persona_prompt)
		SELECT id, 'custom_agent', 'Custom Agent', 'Go', 'Custom persona' FROM admin`,
	); err != nil {
		t.Fatal(err)
	}
	if err := NewService(NewRepository(db)).BootstrapProfiles(ctx); err != nil {
		t.Fatal(err)
	}
	var count int
	row := db.QueryRow(ctx, "SELECT count(*) FROM agent_profiles")
	if err := row.Scan(&count); err != nil || count != 1 {
		t.Fatalf("profile count = %d, error = %v", count, err)
	}
}
