package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0124: linking an idea or feedback item to one or more GitHub issues (#354).
func TestMigration0124TrackerGitHubIssueLinks(t *testing.T) {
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
			WHERE table_name = 'tracker_item_github_issues')`).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}

	if err := m.Migrate(123); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 123: %v", err)
	}
	if tableExists() {
		t.Fatal("tracker_item_github_issues exists before 0124")
	}
	if err := m.Migrate(124); err != nil {
		t.Fatalf("0124 up: %v", err)
	}
	if !tableExists() {
		t.Fatal("0124 did not create tracker_item_github_issues")
	}

	app, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	var itemID string
	if err := app.QueryRow(ctx, `INSERT INTO tracker_items (kind, title, what_it_does, reporter_name)
		VALUES ('feature', 'Idea', 'Do things', 'pete@pierkeeper.com') RETURNING id`).Scan(&itemID); err != nil {
		t.Fatalf("insert tracker item: %v", err)
	}
	if _, err := app.Exec(ctx, `INSERT INTO tracker_item_github_issues (item_id, github_issue_number) VALUES ($1, 353), ($1, 354)`, itemID); err != nil {
		t.Fatalf("harbor_app inserts github issue links: %v", err)
	}
	if _, err := app.Exec(ctx, `INSERT INTO tracker_item_github_issues (item_id, github_issue_number) VALUES ($1, 353)`, itemID); err == nil {
		t.Fatal("duplicate (item_id, github_issue_number) accepted")
	}
	if _, err := app.Exec(ctx, `INSERT INTO tracker_item_github_issues (item_id, github_issue_number) VALUES ($1, 0)`, itemID); err == nil {
		t.Fatal("non-positive github_issue_number accepted")
	}
	if _, err := app.Exec(ctx, `INSERT INTO tracker_item_events (item_id, actor_name, kind) VALUES
		($1, 'pete', 'github_issue_created'), ($1, 'pete', 'github_issue_linked'), ($1, 'pete', 'github_issue_unlinked')`, itemID); err != nil {
		t.Fatalf("new event kinds failed: %v", err)
	}

	if err := m.Migrate(123); err != nil {
		t.Fatalf("0124 down: %v", err)
	}
	if tableExists() {
		t.Fatal("0124 down kept tracker_item_github_issues")
	}
	var linkAddedCount int
	if err := super.QueryRow(ctx, `SELECT count(*) FROM tracker_item_events WHERE item_id = $1 AND kind = 'link_added'`, itemID).Scan(&linkAddedCount); err != nil || linkAddedCount != 2 {
		t.Fatalf("link_added count after down = %d (%v), want 2", linkAddedCount, err)
	}
	if err := m.Migrate(124); err != nil {
		t.Fatalf("0124 up again: %v", err)
	}
	if !tableExists() {
		t.Fatal("0124 up again did not create tracker_item_github_issues")
	}
}
