package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0122: the export and the import of the tracker (#333). It adds the one row with
// the id of the instance, the origin key of an item and of a comment, and the "imported" event.
// A second instance row and a second item with the same origin key are refused. Down makes an
// "imported" event a "created" event and drops the rest; up again adds them.
func TestMigration0122TrackerImport(t *testing.T) {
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
	exists := func() bool {
		t.Helper()
		var ok bool
		if err := super.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns
			WHERE table_name = 'tracker_items' AND column_name = 'origin_key')`).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}

	if err := m.Migrate(121); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 121: %v", err)
	}
	if exists() {
		t.Fatal("origin_key exists before 0122")
	}
	if err := m.Migrate(122); err != nil {
		t.Fatalf("0122 up: %v", err)
	}
	if !exists() {
		t.Fatal("0122 did not add origin_key")
	}
	var n int
	if err := super.QueryRow(ctx, `SELECT count(*) FROM tracker_instance`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("instance rows: %d (%v), want 1", n, err)
	}

	app, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	var itemID string
	if err := app.QueryRow(ctx, `INSERT INTO tracker_items (kind, title, reporter_name, source, origin_key)
		VALUES ('bug', 'From staging', 'a', 'import', 'abc#1') RETURNING id`).Scan(&itemID); err != nil {
		t.Fatalf("harbor_app imports an item: %v", err)
	}
	if _, err := app.Exec(ctx, `INSERT INTO tracker_item_events (item_id, actor_name, kind) VALUES ($1, 'a', 'imported')`, itemID); err != nil {
		t.Fatalf("harbor_app writes an imported event: %v", err)
	}
	if _, err := app.Exec(ctx, `INSERT INTO tracker_comments (item_id, author_name, body, origin_key) VALUES ($1, 'a', 'x', 'abc/comment/1')`, itemID); err != nil {
		t.Fatalf("harbor_app imports a comment: %v", err)
	}
	for name, stmt := range map[string]string{
		"second instance": `INSERT INTO tracker_instance DEFAULT VALUES`,
		"same origin":     `INSERT INTO tracker_items (kind, title, reporter_name, origin_key) VALUES ('bug', 'x', 'a', 'abc#1')`,
		"empty origin":    `INSERT INTO tracker_items (kind, title, reporter_name, origin_key) VALUES ('bug', 'x', 'a', '')`,
	} {
		if _, err := app.Exec(ctx, stmt); err == nil {
			t.Fatalf("%s: the database accepted it", name)
		}
	}

	if err := m.Migrate(121); err != nil {
		t.Fatalf("0122 down: %v", err)
	}
	if exists() {
		t.Fatal("the down of 0122 kept origin_key")
	}
	var kind string
	if err := super.QueryRow(ctx, `SELECT kind FROM tracker_item_events WHERE item_id = $1`, itemID).Scan(&kind); err != nil || kind != "created" {
		t.Fatalf("the imported event after the down: %q (%v), want created", kind, err)
	}
	if err := m.Migrate(122); err != nil {
		t.Fatalf("0122 up again: %v", err)
	}
	if !exists() {
		t.Fatal("0122 up again did not add origin_key")
	}
}
