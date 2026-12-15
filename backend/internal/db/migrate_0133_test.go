package db_test

import (
	"context"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0133: store chronological status and priority transitions for tracker items (#460).
func TestMigration0133TrackerItemTransitions(t *testing.T) {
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
			WHERE table_name = 'tracker_item_transitions')`).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}

	if err := m.Migrate(132); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 132: %v", err)
	}
	if tableExists() {
		t.Fatal("tracker_item_transitions exists before 0133")
	}
	if err := m.Migrate(133); err != nil {
		t.Fatalf("0133 up: %v", err)
	}
	if !tableExists() {
		t.Fatal("0133 did not add tracker_item_transitions")
	}
	var rls bool
	if err := super.QueryRow(ctx, `SELECT relrowsecurity FROM pg_class WHERE relname = 'tracker_item_transitions'`).Scan(&rls); err != nil || rls {
		t.Fatalf("tracker_item_transitions has RLS=%v (%v): it is platform data", rls, err)
	}

	app, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	var itemID string
	if err := app.QueryRow(ctx, `INSERT INTO tracker_items (kind, title, reporter_name, source, github_issue_number)
		VALUES ('feature', 'Transition test', 'petergene', 'github', 460) RETURNING id`).Scan(&itemID); err != nil {
		t.Fatalf("harbor_app inserts tracker item: %v", err)
	}
	if _, err := app.Exec(ctx, `INSERT INTO tracker_item_transitions (item_id, at, status, priority, origin_key)
		VALUES ($1, '2026-12-01T00:00:00Z', 'backlog', 'P2', 'github:arelplane/harbormaster#460:created'),
		       ($1, '2026-12-02T00:00:00Z', 'staging_review', NULL, NULL),
		       ($1, '2026-12-03T00:00:00Z', 'done', NULL, NULL)`, itemID); err != nil {
		t.Fatalf("harbor_app inserts transitions: %v", err)
	}

	for name, stmt := range map[string]string{
		"bad status":      `INSERT INTO tracker_item_transitions (item_id, status) VALUES ('` + itemID + `', 'in_review')`,
		"bad priority":    `INSERT INTO tracker_item_transitions (item_id, status, priority) VALUES ('` + itemID + `', 'backlog', 'P9')`,
		"duplicate key":   `INSERT INTO tracker_item_transitions (item_id, status, origin_key) VALUES ('` + itemID + `', 'ready', 'github:arelplane/harbormaster#460:created')`,
		"empty key":       `INSERT INTO tracker_item_transitions (item_id, status, origin_key) VALUES ('` + itemID + `', 'ready', '')`,
		"overlong key":    `INSERT INTO tracker_item_transitions (item_id, status, origin_key) VALUES ('` + itemID + `', 'ready', '` + strings.Repeat("a", 201) + `')`,
		"missing item fk": `INSERT INTO tracker_item_transitions (item_id, status) VALUES ('00000000-0000-0000-0000-000000000001', 'backlog')`,
	} {
		if _, err := app.Exec(ctx, stmt); err == nil {
			t.Fatalf("%s: database accepted invalid row", name)
		}
	}

	// Deleting the tracker item cascades to its transitions.
	if _, err := app.Exec(ctx, `DELETE FROM tracker_items WHERE id = $1`, itemID); err != nil {
		t.Fatalf("delete tracker item: %v", err)
	}
	var remaining int
	if err := app.QueryRow(ctx, `SELECT count(*) FROM tracker_item_transitions WHERE item_id = $1`, itemID).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("transitions after delete = %d (%v), want 0", remaining, err)
	}

	if err := m.Migrate(132); err != nil {
		t.Fatalf("0133 down: %v", err)
	}
	if tableExists() {
		t.Fatal("0133 down kept tracker_item_transitions")
	}

	if err := m.Migrate(133); err != nil {
		t.Fatalf("0133 up again: %v", err)
	}
	if !tableExists() {
		t.Fatal("0133 up again did not add tracker_item_transitions")
	}
}
