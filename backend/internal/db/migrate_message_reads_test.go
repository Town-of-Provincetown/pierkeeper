package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMessageReadsMigration applies 0076 and asserts the table has RLS forced with the
// tenant_isolation policy, then proves the migration round-trips.
func TestMessageReadsMigration(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)

	m, closeM := depthMigrator(t, superDSN)
	defer closeM()
	if err := m.Migrate(76); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 76: %v", err)
	}
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	var forced, hasPolicy bool
	if err := superPool.QueryRow(ctx,
		`SELECT relforcerowsecurity FROM pg_class WHERE relname='application_message_reads'`).Scan(&forced); err != nil || !forced {
		t.Fatalf("application_message_reads must FORCE ROW LEVEL SECURITY: %v %v", forced, err)
	}
	if err := superPool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM pg_policies WHERE tablename='application_message_reads' AND policyname='tenant_isolation')`).Scan(&hasPolicy); err != nil || !hasPolicy {
		t.Fatalf("application_message_reads needs the tenant_isolation policy: %v %v", hasPolicy, err)
	}

	exists := func() bool {
		var e bool
		if err := superPool.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM information_schema.tables WHERE table_name='application_message_reads')`).Scan(&e); err != nil {
			t.Fatalf("check exists: %v", err)
		}
		return e
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0076: %v", err)
	}
	if exists() {
		t.Fatal("after 0076 down, the table still exists")
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0076: %v", err)
	}
	if !exists() {
		t.Fatal("after re-applying 0076, the table is missing")
	}
}
