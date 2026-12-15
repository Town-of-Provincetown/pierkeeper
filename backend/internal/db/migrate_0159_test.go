package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0159SoftDeleteInsurance proves migration 0159 adds removed_at to
// insurance_policies, refuses down while soft-deleted rows exist, and round-trips cleanly.
func TestMigration0159SoftDeleteInsurance(t *testing.T) {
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

	if err := m.Migrate(158); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 158: %v", err)
	}
	if columnExists(ctx, t, super, "insurance_policies", "removed_at") {
		t.Fatal("before 0159, insurance_policies.removed_at already exists")
	}

	if err := m.Migrate(159); err != nil {
		t.Fatalf("0159 up: %v", err)
	}
	if !columnExists(ctx, t, super, "insurance_policies", "removed_at") {
		t.Fatal("after 0159 up, insurance_policies.removed_at is missing")
	}

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var identID, policyID string
	must(super.QueryRow(ctx, `INSERT INTO identities (status) VALUES ('active') RETURNING id::text`).Scan(&identID))
	must(super.QueryRow(ctx, `INSERT INTO insurance_policies (identity_id, insured_name) VALUES ($1, 'Cap Ahab') RETURNING id::text`, identID).Scan(&policyID))

	// Soft-delete the policy and verify down refuses while removed_at IS NOT NULL.
	_, err = super.Exec(ctx, `UPDATE insurance_policies SET removed_at = now() WHERE id = $1`, policyID)
	must(err)

	if err := m.Migrate(158); err == nil {
		t.Fatal("0159 down must refuse while soft-deleted insurance policies exist")
	}
	must(m.Force(159))

	// Restore the row so down completes cleanly.
	_, err = super.Exec(ctx, `UPDATE insurance_policies SET removed_at = NULL WHERE id = $1`, policyID)
	must(err)

	if err := m.Migrate(158); err != nil {
		t.Fatalf("0159 down: %v", err)
	}
	if columnExists(ctx, t, super, "insurance_policies", "removed_at") {
		t.Fatal("after 0159 down, insurance_policies.removed_at still exists")
	}
	if err := m.Migrate(159); err != nil {
		t.Fatalf("0159 up again: %v", err)
	}
}
