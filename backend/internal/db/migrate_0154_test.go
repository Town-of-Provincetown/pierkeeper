package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0154: add refinement_review to tracker_items_status_check and
// tracker_item_transitions_status_check. Down moves refinement_review rows back to
// refinement before restoring the old constraints.
func TestMigration0154TrackerRefinementReview(t *testing.T) {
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

	if err := m.Migrate(153); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 153: %v", err)
	}
	if _, err := super.Exec(ctx, `INSERT INTO tracker_items (kind, title, status, reporter_name)
		VALUES ('feature', 'Before 0154', 'refinement_review', 'ops@harbor.app')`); err == nil {
		t.Fatal("refinement_review was accepted on tracker_items before 0154")
	}

	if err := m.Migrate(154); err != nil {
		t.Fatalf("0154 up: %v", err)
	}
	var itemID, transID string
	if err := super.QueryRow(ctx, `INSERT INTO tracker_items (kind, title, status, reporter_name)
		VALUES ('feature', 'In refinement review', 'refinement_review', 'ops@harbor.app') RETURNING id`).Scan(&itemID); err != nil {
		t.Fatalf("insert tracker_items refinement_review after 0154: %v", err)
	}
	if err := super.QueryRow(ctx, `INSERT INTO tracker_item_transitions (item_id, status)
		VALUES ($1, 'refinement_review') RETURNING id`, itemID).Scan(&transID); err != nil {
		t.Fatalf("insert tracker_item_transitions refinement_review after 0154: %v", err)
	}

	if err := m.Migrate(153); err != nil {
		t.Fatalf("0154 down: %v", err)
	}
	var status, transStatus string
	if err := super.QueryRow(ctx, `SELECT status FROM tracker_items WHERE id = $1`, itemID).Scan(&status); err != nil {
		t.Fatalf("select item after 0154 down: %v", err)
	}
	if status != "refinement" {
		t.Fatalf("tracker_items status after 0154 down = %q, want %q", status, "refinement")
	}
	if err := super.QueryRow(ctx, `SELECT status FROM tracker_item_transitions WHERE id = $1`, transID).Scan(&transStatus); err != nil {
		t.Fatalf("select transition after 0154 down: %v", err)
	}
	if transStatus != "refinement" {
		t.Fatalf("tracker_item_transitions status after 0154 down = %q, want %q", transStatus, "refinement")
	}
	if _, err := super.Exec(ctx, `INSERT INTO tracker_items (kind, title, status, reporter_name)
		VALUES ('feature', 'After 0154 down', 'refinement_review', 'ops@harbor.app')`); err == nil {
		t.Fatal("refinement_review was accepted on tracker_items after 0154 down")
	}
	if _, err := super.Exec(ctx, `INSERT INTO tracker_item_transitions (item_id, status)
		VALUES ($1, 'refinement_review')`, itemID); err == nil {
		t.Fatal("refinement_review was accepted on tracker_item_transitions after 0154 down")
	}

	if err := m.Migrate(154); err != nil {
		t.Fatalf("0154 up again: %v", err)
	}
}
