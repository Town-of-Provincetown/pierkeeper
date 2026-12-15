package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0128 splits in_review into staging_review and ready_to_promote (#413).
// Items in in_review with verified = true move to ready_to_promote (verified resets to false).
// The down migration merges both back to in_review and restores verified = true for ready_to_promote.
func TestMigration0128TrackerStagingStatuses(t *testing.T) {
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

	if err := m.Migrate(127); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 127: %v", err)
	}

	var unverifiedID, verifiedID string
	if err := super.QueryRow(ctx, `INSERT INTO tracker_items (kind, title, status, verified, reporter_name)
		VALUES ('bug', 'Staging item not verified', 'in_review', false, 'pete') RETURNING id::text`).Scan(&unverifiedID); err != nil {
		t.Fatalf("insert unverified item: %v", err)
	}
	if err := super.QueryRow(ctx, `INSERT INTO tracker_items (kind, title, status, verified, reporter_name)
		VALUES ('feature', 'Staging item verified', 'in_review', true, 'pete') RETURNING id::text`).Scan(&verifiedID); err != nil {
		t.Fatalf("insert verified item: %v", err)
	}

	if err := m.Migrate(128); err != nil {
		t.Fatalf("0128 up: %v", err)
	}

	readState := func(id string) (string, bool) {
		t.Helper()
		var st string
		var v bool
		if err := super.QueryRow(ctx, `SELECT status, verified FROM tracker_items WHERE id = $1::uuid`, id).Scan(&st, &v); err != nil {
			t.Fatalf("read item %s: %v", id, err)
		}
		return st, v
	}

	if st, v := readState(unverifiedID); st != "staging_review" || v {
		t.Fatalf("unverified after 0128 up: status=%q verified=%v, want staging_review false", st, v)
	}
	if st, v := readState(verifiedID); st != "ready_to_promote" || v {
		t.Fatalf("verified after 0128 up: status=%q verified=%v, want ready_to_promote false", st, v)
	}

	app, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if _, err := app.Exec(ctx, `INSERT INTO tracker_items (kind, title, status, reporter_name)
		VALUES ('feature', 'App staging review', 'staging_review', 'pete'),
		       ('feature', 'App ready to promote', 'ready_to_promote', 'pete')`); err != nil {
		t.Fatalf("harbor_app inserts new statuses: %v", err)
	}
	if _, err := app.Exec(ctx, `INSERT INTO tracker_items (kind, title, status, reporter_name)
		VALUES ('feature', 'Old status rejected', 'in_review', 'pete')`); err == nil {
		t.Fatal("in_review was accepted after 0128 up")
	}

	// Clean up rows inserted with new statuses before rolling back so down check constraint succeeds.
	if _, err := super.Exec(ctx, `DELETE FROM tracker_items WHERE title IN ('App staging review', 'App ready to promote')`); err != nil {
		t.Fatalf("cleanup app rows: %v", err)
	}
	if err := m.Migrate(127); err != nil {
		t.Fatalf("0128 down: %v", err)
	}
	if st, v := readState(unverifiedID); st != "in_review" || v {
		t.Fatalf("unverified after 0128 down: status=%q verified=%v, want in_review false", st, v)
	}
	if st, v := readState(verifiedID); st != "in_review" || !v {
		t.Fatalf("verified after 0128 down: status=%q verified=%v, want in_review true", st, v)
	}

	if err := m.Migrate(128); err != nil {
		t.Fatalf("0128 up again: %v", err)
	}
	if st, v := readState(unverifiedID); st != "staging_review" || v {
		t.Fatalf("unverified after second 0128 up: status=%q verified=%v, want staging_review false", st, v)
	}
	if st, v := readState(verifiedID); st != "ready_to_promote" || v {
		t.Fatalf("verified after second 0128 up: status=%q verified=%v, want ready_to_promote false", st, v)
	}
}
