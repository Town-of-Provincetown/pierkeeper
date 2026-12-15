package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0119: the comments, the history and the email opt-outs of the tracker (#303).
// An item that exists before the migration gets its "created" event. The server role writes a
// comment and an event. The checks refuse an empty comment and an unknown kind of event. Down
// drops the tables; up again adds them.
func TestMigration0119TrackerComments(t *testing.T) {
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
	tables := func() int {
		t.Helper()
		var n int
		if err := super.QueryRow(ctx, `SELECT count(*) FROM pg_class WHERE relname IN
			('tracker_comments', 'tracker_item_events', 'tracker_email_opt_outs') AND relkind = 'r'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	if err := m.Migrate(118); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 118: %v", err)
	}
	if tables() != 0 {
		t.Fatal("the tables of 0119 exist before 0119")
	}
	var itemID string
	if err := super.QueryRow(ctx, `INSERT INTO tracker_items (kind, title, reporter_name) VALUES ('bug', 'Old', 'ops@harbor.app') RETURNING id`).Scan(&itemID); err != nil {
		t.Fatal(err)
	}
	if err := m.Migrate(119); err != nil {
		t.Fatalf("0119 up: %v", err)
	}
	if tables() != 3 {
		t.Fatal("0119 did not add the three tables")
	}
	var actor, kind string
	if err := super.QueryRow(ctx, `SELECT actor_name, kind FROM tracker_item_events WHERE item_id = $1`, itemID).Scan(&actor, &kind); err != nil {
		t.Fatalf("the old item has no created event: %v", err)
	}
	if actor != "ops@harbor.app" || kind != "created" {
		t.Fatalf("event = %s by %s, want created by ops@harbor.app", kind, actor)
	}

	app, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if _, err := app.Exec(ctx, `INSERT INTO tracker_comments (item_id, author_name, body) VALUES ($1, 'a', 'Looks good')`, itemID); err != nil {
		t.Fatalf("harbor_app writes a comment: %v", err)
	}
	if _, err := app.Exec(ctx, `INSERT INTO tracker_item_events (item_id, actor_name, kind, changes)
		VALUES ($1, 'a', 'changed', '[{"field":"status","from":"Backlog","to":"Ready"}]')`, itemID); err != nil {
		t.Fatalf("harbor_app writes an event: %v", err)
	}
	for name, stmt := range map[string]string{
		"empty comment":    `INSERT INTO tracker_comments (item_id, author_name, body) VALUES ('` + itemID + `', 'a', '')`,
		"unknown event":    `INSERT INTO tracker_item_events (item_id, actor_name, kind) VALUES ('` + itemID + `', 'a', 'deleted')`,
		"changes not list": `INSERT INTO tracker_item_events (item_id, actor_name, kind, changes) VALUES ('` + itemID + `', 'a', 'changed', '{}')`,
	} {
		if _, err := app.Exec(ctx, stmt); err == nil {
			t.Fatalf("%s: the database accepted it", name)
		}
	}

	if err := m.Migrate(118); err != nil {
		t.Fatalf("0119 down: %v", err)
	}
	if tables() != 0 {
		t.Fatal("the down of 0119 kept the tables")
	}
	if err := m.Migrate(119); err != nil {
		t.Fatalf("0119 up again: %v", err)
	}
	if tables() != 3 {
		t.Fatal("0119 up again did not add the tables")
	}
}
