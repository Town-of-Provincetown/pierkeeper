package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0126: a setting for each kind of tracker email, and the unsubscribe links (#387).
// An opt-out row from before 0126 turns off both kinds. The down migration keeps only the
// rows that turn off both kinds, because the old table has no kind.
func TestMigration0126TrackerEmailKinds(t *testing.T) {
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

	tableExists := func() bool {
		t.Helper()
		var ok bool
		if err := super.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.tables
			WHERE table_name = 'tracker_email_unsubscribe_tokens')`).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	identity := func(email string) string {
		t.Helper()
		var id string
		if err := super.QueryRow(ctx, `INSERT INTO identities (email, status) VALUES ($1, 'active') RETURNING id`, email).Scan(&id); err != nil {
			t.Fatalf("insert identity %s: %v", email, err)
		}
		return id
	}

	if err := m.Migrate(125); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 125: %v", err)
	}
	if tableExists() {
		t.Fatal("tracker_email_unsubscribe_tokens exists before 0126")
	}
	ops, ann, bob := identity("ops-0126@harbor.app"), identity("ann-0126@harbor.app"), identity("bob-0126@harbor.app")
	if _, err := super.Exec(ctx, `INSERT INTO tracker_email_opt_outs (identity_id) VALUES ($1)`, ops); err != nil {
		t.Fatalf("insert the old opt-out: %v", err)
	}

	if err := m.Migrate(126); err != nil {
		t.Fatalf("0126 up: %v", err)
	}
	if !tableExists() {
		t.Fatal("0126 did not create tracker_email_unsubscribe_tokens")
	}
	var itemsOff, commentsOff bool
	if err := super.QueryRow(ctx, `SELECT new_items_off, new_comments_off FROM tracker_email_opt_outs
		WHERE identity_id = $1`, ops).Scan(&itemsOff, &commentsOff); err != nil || !itemsOff || !commentsOff {
		t.Fatalf("the old opt-out after 0126: items off %v, comments off %v (%v), want both off", itemsOff, commentsOff, err)
	}

	app, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if _, err := app.Exec(ctx, `INSERT INTO tracker_email_opt_outs (identity_id, new_items_off, new_comments_off)
		VALUES ($1, false, true), ($2, true, true)`, ann, bob); err != nil {
		t.Fatalf("harbor_app writes the settings: %v", err)
	}
	if _, err := app.Exec(ctx, `INSERT INTO tracker_email_unsubscribe_tokens (token_hash, identity_id, kind)
		VALUES ('\x01'::bytea, $1, 'new_items')`, ann); err != nil {
		t.Fatalf("harbor_app inserts a token: %v", err)
	}
	if _, err := app.Exec(ctx, `INSERT INTO tracker_email_unsubscribe_tokens (token_hash, identity_id, kind)
		VALUES ('\x02'::bytea, $1, 'all')`, ann); err == nil {
		t.Fatal("an unknown kind was accepted")
	}

	if err := m.Migrate(125); err != nil {
		t.Fatalf("0126 down: %v", err)
	}
	if tableExists() {
		t.Fatal("0126 down kept tracker_email_unsubscribe_tokens")
	}
	// Ann turned off only the comments: she keeps no row, so she gets both kinds again.
	rows, err := super.Query(ctx, `SELECT identity_id::text FROM tracker_email_opt_outs
		WHERE identity_id IN ($1, $2, $3) ORDER BY identity_id`, ops, ann, bob)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		got[id] = true
	}
	rows.Close()
	if len(got) != 2 || !got[ops] || !got[bob] || got[ann] {
		t.Fatalf("opt-outs after 0126 down: %v, want ops and bob only", got)
	}

	if err := m.Migrate(126); err != nil {
		t.Fatalf("0126 up again: %v", err)
	}
	if !tableExists() {
		t.Fatal("0126 up again did not create tracker_email_unsubscribe_tokens")
	}
}
