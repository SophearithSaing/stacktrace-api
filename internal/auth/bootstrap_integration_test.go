package auth

import (
	"sync"
	"testing"
	"time"
)

// TestBootstrapAdminIntegration verifies concurrent startup and restart with a single real admin.
func TestBootstrapAdminIntegration(t *testing.T) {
	db := testDatabase(t)
	ctx := t.Context()
	const password = "initial-admin-password"
	service := NewService(NewRepository(db), TokenConfig{
		Secret:          "test-secret-that-is-at-least-32-bytes",
		Issuer:          "test-api",
		Audience:        "test-web",
		AccessLifetime:  time.Minute,
		RefreshLifetime: time.Hour,
	})
	for _, invalid := range []string{"", "short", "        "} {
		if err := service.BootstrapAdmin(ctx, invalid); err == nil {
			t.Fatal("empty database accepted an invalid bootstrap password")
		}
	}
	var group sync.WaitGroup
	for range 2 {
		group.Go(func() {
			if err := service.BootstrapAdmin(ctx, password); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	for _, subsequent := range []string{"", "different-admin-password"} {
		if err := service.BootstrapAdmin(ctx, subsequent); err != nil {
			t.Fatal(err)
		}
	}
	var count int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM accounts").Scan(&count); err != nil || count != 1 {
		t.Fatalf("account count = %d, error = %v", count, err)
	}
	tokens, err := service.login(ctx, LoginPayload{Username: "admin", Password: password}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	principal, err := service.authenticate(tokens.SessionToken)
	if err != nil || principal.Role != RoleAdmin {
		t.Fatalf("sign-in role = %q, error = %v", principal.Role, err)
	}
}

// TestBootstrapSkipsExistingAccountsIntegration checks that even a deleted account prevents seeding.
func TestBootstrapSkipsExistingAccountsIntegration(t *testing.T) {
	db := testDatabase(t)
	ctx := t.Context()
	if _, err := db.Exec(
		ctx,
		`
		INSERT INTO accounts (username, display_name, password_hash, deleted_at)
		VALUES ('former_user', 'Former User', 'test-hash', now())`,
	); err != nil {
		t.Fatal(err)
	}
	service := NewService(NewRepository(db), TokenConfig{})
	if err := service.BootstrapAdmin(ctx, ""); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM accounts WHERE role = 'ADMIN'").Scan(&count); err != nil || count != 0 {
		t.Fatalf("admin count = %d, error = %v", count, err)
	}
}
