package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0132: store the GitHub issue description on mirrored tracker items (#441).
func TestMigration0132TrackerGitHubBody(t *testing.T) {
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

	colExists := func() bool {
		t.Helper()
		var ok bool
		if err := super.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns
			WHERE table_name = 'tracker_items' AND column_name = 'github_body')`).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}

	if err := m.Migrate(131); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 131: %v", err)
	}
	if colExists() {
		t.Fatal("github_body exists before 0132")
	}

	var preID string
	if err := super.QueryRow(ctx, `INSERT INTO tracker_items (kind, title, reporter_name, source, github_issue_number)
		VALUES ('feature', 'Existing mirror item', 'petergene', 'github', 440) RETURNING id`).Scan(&preID); err != nil {
		t.Fatalf("insert pre-existing item: %v", err)
	}

	if err := m.Migrate(132); err != nil {
		t.Fatalf("0132 up: %v", err)
	}
	if !colExists() {
		t.Fatal("0132 did not add github_body")
	}

	var preBody string
	if err := super.QueryRow(ctx, `SELECT github_body FROM tracker_items WHERE id = $1`, preID).Scan(&preBody); err != nil {
		t.Fatalf("read pre-existing github_body: %v", err)
	}
	if preBody != "" {
		t.Fatalf("pre-existing github_body = %q, want empty string", preBody)
	}

	app, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	var itemID, gotBody string
	const wantBody = "## What it does\n\nShows the issue text."
	if err := app.QueryRow(ctx, `INSERT INTO tracker_items (kind, title, reporter_name, source, github_issue_number, github_body)
		VALUES ('feature', 'Mirror with body', 'petergene', 'github', 441, $1)
		RETURNING id, github_body`, wantBody).Scan(&itemID, &gotBody); err != nil {
		t.Fatalf("harbor_app inserts github item with github_body: %v", err)
	}
	if gotBody != wantBody {
		t.Fatalf("got github_body = %q, want %q", gotBody, wantBody)
	}

	if _, err := app.Exec(ctx, `INSERT INTO tracker_items (kind, title, reporter_name, source, github_body)
		VALUES ('bug', 'Null body', 'petergene', 'github', NULL)`); err == nil {
		t.Fatal("database accepted NULL github_body")
	}

	if err := m.Migrate(131); err != nil {
		t.Fatalf("0132 down: %v", err)
	}
	if colExists() {
		t.Fatal("0132 down kept github_body")
	}
	var count int
	if err := super.QueryRow(ctx, `SELECT count(*) FROM tracker_items WHERE id IN ($1, $2)`, preID, itemID).Scan(&count); err != nil || count != 2 {
		t.Fatalf("rows after down = %d (%v), want 2", count, err)
	}

	if err := m.Migrate(132); err != nil {
		t.Fatalf("0132 up again: %v", err)
	}
	if !colExists() {
		t.Fatal("0132 up again did not add github_body")
	}
	if err := super.QueryRow(ctx, `SELECT github_body FROM tracker_items WHERE id = $1`, itemID).Scan(&gotBody); err != nil || gotBody != "" {
		t.Fatalf("github_body after re-up = %q (%v), want empty string", gotBody, err)
	}
}
