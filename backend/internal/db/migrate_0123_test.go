package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0123: the GitHub mirror of the tracker (#353). Adds source 'github', github_state,
// github_assignees, github_url, tracker_github_pull_requests, and tracker_github_sync_state.
func TestMigration0123TrackerGitHubMirror(t *testing.T) {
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

	exists := func(table, col string) bool {
		t.Helper()
		var ok bool
		if err := super.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns
			WHERE table_name = $1 AND column_name = $2)`, table, col).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}

	if err := m.Migrate(122); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 122: %v", err)
	}
	if exists("tracker_items", "github_state") {
		t.Fatal("github_state exists before 0123")
	}
	if err := m.Migrate(123); err != nil {
		t.Fatalf("0123 up: %v", err)
	}
	for _, col := range []string{"github_state", "github_assignees", "github_url"} {
		if !exists("tracker_items", col) {
			t.Fatalf("0123 did not add %s", col)
		}
	}
	var syncRows int
	if err := super.QueryRow(ctx, `SELECT count(*) FROM tracker_github_sync_state`).Scan(&syncRows); err != nil || syncRows != 1 {
		t.Fatalf("sync state rows: %d (%v), want 1", syncRows, err)
	}

	app, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	var itemID string
	if err := app.QueryRow(ctx, `INSERT INTO tracker_items (kind, title, reporter_name, source, github_issue_number, github_state, github_assignees, github_url)
		VALUES ('feature', 'Mirror issue', 'petergene', 'github', 353, 'open', ARRAY['petergene'], 'https://github.com/arelplane/harbormaster/issues/353')
		RETURNING id`).Scan(&itemID); err != nil {
		t.Fatalf("harbor_app inserts github item: %v", err)
	}
	if _, err := app.Exec(ctx, `INSERT INTO tracker_github_pull_requests
		(number, title, state, draft, head_ref, base_ref, author_login, url, linked_issue_numbers, created_at, updated_at)
		VALUES (400, 'Mirror PR', 'open', false, 'feat/353', 'staging', 'petergene', 'https://github.com/arelplane/harbormaster/pull/400', ARRAY[353], now(), now())`); err != nil {
		t.Fatalf("harbor_app inserts pull request: %v", err)
	}
	for name, stmt := range map[string]string{
		"bad github_state": `INSERT INTO tracker_items (kind, title, reporter_name, source, github_state) VALUES ('bug', 'x', 'a', 'github', 'merged')`,
		"bad pr state":     `INSERT INTO tracker_github_pull_requests (number, title, state, head_ref, base_ref, url, created_at, updated_at) VALUES (401, 'x', 'draft', 'a', 'staging', 'https://github.com/a/b/pull/401', now(), now())`,
		"second sync row":  `INSERT INTO tracker_github_sync_state (one) VALUES (true)`,
	} {
		if _, err := app.Exec(ctx, stmt); err == nil {
			t.Fatalf("%s: database accepted invalid row", name)
		}
	}

	if err := m.Migrate(122); err != nil {
		t.Fatalf("0123 down: %v", err)
	}
	if exists("tracker_items", "github_state") {
		t.Fatal("0123 down kept github_state")
	}
	var src string
	if err := super.QueryRow(ctx, `SELECT source FROM tracker_items WHERE id = $1`, itemID).Scan(&src); err != nil || src != "import" {
		t.Fatalf("source after down = %q (%v), want import", src, err)
	}
	if err := m.Migrate(123); err != nil {
		t.Fatalf("0123 up again: %v", err)
	}
	if !exists("tracker_items", "github_url") {
		t.Fatal("0123 up again did not add github_url")
	}
}
