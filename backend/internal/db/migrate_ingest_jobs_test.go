package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestIngestJobsMigrationSchema applies migration 0055 and asserts the ingest_jobs table exists
// with RLS forced + the tenant_isolation policy.
func TestIngestJobsMigrationSchema(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)

	m, closeM := depthMigrator(t, superDSN)
	defer closeM()
	if err := m.Migrate(55); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 55: %v", err)
	}

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	var forced bool
	if err := superPool.QueryRow(ctx,
		`SELECT relforcerowsecurity FROM pg_class WHERE relname='ingest_jobs'`).Scan(&forced); err != nil {
		t.Fatalf("read relforcerowsecurity: %v", err)
	}
	if !forced {
		t.Fatal("ingest_jobs does not have FORCE ROW LEVEL SECURITY")
	}
	var hasPolicy bool
	if err := superPool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM pg_policies WHERE tablename='ingest_jobs' AND policyname='tenant_isolation')`).Scan(&hasPolicy); err != nil {
		t.Fatalf("read policy: %v", err)
	}
	if !hasPolicy {
		t.Fatal("ingest_jobs missing the tenant_isolation policy")
	}
}

// TestIngestJobsMigrationDownReversible proves 0055 round-trips.
func TestIngestJobsMigrationDownReversible(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)

	m, closeM := depthMigrator(t, superDSN)
	defer closeM()
	if err := m.Migrate(55); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 55: %v", err)
	}

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	exists := func() bool {
		var e bool
		if err := superPool.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM information_schema.tables WHERE table_name='ingest_jobs')`).Scan(&e); err != nil {
			t.Fatalf("check exists: %v", err)
		}
		return e
	}
	if !exists() {
		t.Fatal("after 0055 up, ingest_jobs missing")
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0055: %v", err)
	}
	if exists() {
		t.Fatal("after 0055 down, ingest_jobs still exists")
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0055: %v", err)
	}
	if !exists() {
		t.Fatal("after re-applying 0055, ingest_jobs missing")
	}
}
