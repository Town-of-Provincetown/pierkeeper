package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0118: the tracker tables (#301). They are platform tables with no RLS. The
// server role (harbor_app) files an item and gets the next number. The checks refuse an
// unknown area and a duplicate with no other item. Down drops the tables; up again adds them.
func TestMigration0118Tracker(t *testing.T) {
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
		if err := super.QueryRow(ctx, `SELECT count(*) FROM pg_class WHERE relname IN ('tracker_items', 'tracker_item_links') AND relkind = 'r'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	if err := m.Migrate(117); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 117: %v", err)
	}
	if tables() != 0 {
		t.Fatal("the tracker tables exist before 0118")
	}
	if err := m.Migrate(118); err != nil {
		t.Fatalf("0118 up: %v", err)
	}
	if tables() != 2 {
		t.Fatal("0118 did not add the tracker tables")
	}
	var rls bool
	if err := super.QueryRow(ctx, `SELECT relrowsecurity FROM pg_class WHERE relname = 'tracker_items'`).Scan(&rls); err != nil || rls {
		t.Fatalf("tracker_items has RLS=%v (%v): it is platform data", rls, err)
	}

	app, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	var first, second int
	if err := app.QueryRow(ctx, `INSERT INTO tracker_items (kind, title, reporter_name) VALUES ('bug', 'One', 'ops@harbor.app') RETURNING number`).Scan(&first); err != nil {
		t.Fatalf("harbor_app files an item: %v", err)
	}
	if err := app.QueryRow(ctx, `INSERT INTO tracker_items (kind, title, reporter_name, areas) VALUES ('feature', 'Two', 'ops@harbor.app', '{maps,platform}') RETURNING number`).Scan(&second); err != nil {
		t.Fatalf("harbor_app files a second item: %v", err)
	}
	if second != first+1 {
		t.Fatalf("numbers %d then %d, want one after the other", first, second)
	}
	for name, stmt := range map[string]string{
		"unknown area":       `INSERT INTO tracker_items (kind, title, reporter_name, areas) VALUES ('bug', 'x', 'a', '{boats}')`,
		"duplicate of none":  `INSERT INTO tracker_items (kind, title, reporter_name, status) VALUES ('bug', 'x', 'a', 'duplicate')`,
		"unknown status":     `INSERT INTO tracker_items (kind, title, reporter_name, status) VALUES ('bug', 'x', 'a', 'closed')`,
		"empty title":        `INSERT INTO tracker_items (kind, title, reporter_name) VALUES ('bug', '', 'a')`,
		"link not on github": `INSERT INTO tracker_item_links (item_id, kind, url) SELECT id, 'commit', 'https://example.com/x' FROM tracker_items LIMIT 1`,
	} {
		if _, err := app.Exec(ctx, stmt); err == nil {
			t.Fatalf("%s: the database accepted it", name)
		}
	}

	if err := m.Migrate(117); err != nil {
		t.Fatalf("0118 down: %v", err)
	}
	if tables() != 0 {
		t.Fatal("the down of 0118 kept the tracker tables")
	}
	if err := m.Migrate(118); err != nil {
		t.Fatalf("0118 up again: %v", err)
	}
	if tables() != 2 {
		t.Fatal("0118 up again did not add the tracker tables")
	}
}
