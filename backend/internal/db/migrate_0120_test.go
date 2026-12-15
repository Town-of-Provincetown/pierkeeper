package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0120: the files of the tracker (#304). The server role writes a file of an item and
// a file of a comment, and history lines for them. The checks refuse a key outside "tracker/",
// a type that the tracker does not accept and an empty file. Down drops the table and the new
// history lines; up again adds the table.
func TestMigration0120TrackerAttachments(t *testing.T) {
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
		if err := super.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_class WHERE relname = 'tracker_attachments' AND relkind = 'r')`).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}

	if err := m.Migrate(119); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 119: %v", err)
	}
	if exists() {
		t.Fatal("tracker_attachments exists before 0120")
	}
	var itemID, commentID string
	if err := super.QueryRow(ctx, `INSERT INTO tracker_items (kind, title, reporter_name) VALUES ('bug', 'Old', 'ops@harbor.app') RETURNING id`).Scan(&itemID); err != nil {
		t.Fatal(err)
	}
	if err := super.QueryRow(ctx, `INSERT INTO tracker_comments (item_id, author_name, body) VALUES ($1, 'a', 'See the file') RETURNING id`, itemID).Scan(&commentID); err != nil {
		t.Fatal(err)
	}
	if err := m.Migrate(120); err != nil {
		t.Fatalf("0120 up: %v", err)
	}
	if !exists() {
		t.Fatal("0120 did not add tracker_attachments")
	}

	app, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	insert := `INSERT INTO tracker_attachments (item_id, comment_id, storage_key, filename, content_type, size_bytes, uploader_name)
		VALUES ($1, $2, $3, $4, $5, $6, 'a')`
	if _, err := app.Exec(ctx, insert, itemID, nil, "tracker/1", "shot.png", "image/png", 10); err != nil {
		t.Fatalf("harbor_app writes a file of the item: %v", err)
	}
	if _, err := app.Exec(ctx, insert, itemID, commentID, "tracker/2", "log.txt", "text/plain; charset=utf-8", 10); err != nil {
		t.Fatalf("harbor_app writes a file of a comment: %v", err)
	}
	if _, err := app.Exec(ctx, `INSERT INTO tracker_item_events (item_id, actor_name, kind, changes)
		VALUES ($1, 'a', 'file_added', '[{"field":"file","from":"","to":"shot.png"}]')`, itemID); err != nil {
		t.Fatalf("harbor_app writes a file_added event: %v", err)
	}
	for name, args := range map[string][]any{
		"key outside tracker/": {itemID, nil, "compliance/3", "a.png", "image/png", 10},
		"html":                 {itemID, nil, "tracker/4", "a.html", "text/html", 10},
		"empty file":           {itemID, nil, "tracker/5", "a.png", "image/png", 0},
		"empty name":           {itemID, nil, "tracker/6", "", "image/png", 10},
		"same key":             {itemID, nil, "tracker/1", "a.png", "image/png", 10},
	} {
		if _, err := app.Exec(ctx, insert, args...); err == nil {
			t.Fatalf("%s: the database accepted it", name)
		}
	}

	if err := m.Migrate(119); err != nil {
		t.Fatalf("0120 down: %v", err)
	}
	if exists() {
		t.Fatal("the down of 0120 kept tracker_attachments")
	}
	var n int
	if err := super.QueryRow(ctx, `SELECT count(*) FROM tracker_item_events WHERE kind = 'file_added'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("the down of 0120 kept %d file events (%v)", n, err)
	}
	if err := m.Migrate(120); err != nil {
		t.Fatalf("0120 up again: %v", err)
	}
	if !exists() {
		t.Fatal("0120 up again did not add tracker_attachments")
	}
}
