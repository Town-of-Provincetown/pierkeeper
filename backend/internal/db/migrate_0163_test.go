package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0163EmailChangeTokens proves migration 0163 creates email_change_tokens,
// enforces its constraints, and drops cleanly on down.
func TestMigration0163EmailChangeTokens(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()
	super, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer super.Close()

	if err := m.Migrate(162); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 162: %v", err)
	}
	if tableExists(ctx, t, super, "email_change_tokens") {
		t.Fatal("before 0163, email_change_tokens already exists")
	}

	if err := m.Migrate(163); err != nil {
		t.Fatalf("0163 up: %v", err)
	}
	if !tableExists(ctx, t, super, "email_change_tokens") {
		t.Fatal("after 0163 up, email_change_tokens is missing")
	}
	for _, col := range []string{"id", "identity_id", "new_email", "token_hash", "expires_at", "used_at", "created_at"} {
		if !columnExists(ctx, t, super, "email_change_tokens", col) {
			t.Fatalf("after 0163 up, email_change_tokens.%s is missing", col)
		}
	}

	var identityID string
	if err := super.QueryRow(ctx, `INSERT INTO identities (display_name) VALUES ('M163') RETURNING id::text`).Scan(&identityID); err != nil {
		t.Fatal(err)
	}
	if _, err := super.Exec(ctx, `
		INSERT INTO email_change_tokens (identity_id, new_email, token_hash, expires_at)
		VALUES ($1, 'new@example.com', 'hash163', now() + interval '1 hour')
	`, identityID); err != nil {
		t.Fatalf("insert valid token: %v", err)
	}
	if _, err := super.Exec(ctx, `
		INSERT INTO email_change_tokens (identity_id, new_email, token_hash, expires_at)
		VALUES ($1, 'Upper@example.com', 'hash163_bad', now() + interval '1 hour')
	`, identityID); err == nil {
		t.Fatal("expected check constraint error for non-lowercased new_email")
	}

	if err := m.Migrate(162); err != nil {
		t.Fatalf("0163 down: %v", err)
	}
	if tableExists(ctx, t, super, "email_change_tokens") {
		t.Fatal("after 0163 down, email_change_tokens still exists")
	}

	if err := m.Migrate(163); err != nil {
		t.Fatalf("0163 re-up: %v", err)
	}
}
