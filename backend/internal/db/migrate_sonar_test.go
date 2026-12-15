package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestSonarMigrationSchema applies migration 0044 and asserts the two sonar tables exist with
// RLS forced (mirrors the depth migration test; the GDAL drivers are already enabled by 0035/0036).
func TestSonarMigrationSchema(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)

	m, closeM := depthMigrator(t, superDSN)
	defer closeM()

	if err := m.Migrate(44); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 44: %v", err)
	}

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	for _, tbl := range []string{"sonar_surveys", "sonar_raster_tiles"} {
		var forced bool
		if err := superPool.QueryRow(ctx,
			`SELECT relforcerowsecurity FROM pg_class WHERE relname=$1`, tbl).Scan(&forced); err != nil {
			t.Fatalf("read relforcerowsecurity for %s: %v", tbl, err)
		}
		if !forced {
			t.Fatalf("table %s does not have FORCE ROW LEVEL SECURITY", tbl)
		}
		var hasPolicy bool
		if err := superPool.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM pg_policies WHERE tablename=$1 AND policyname='tenant_isolation')`,
			tbl).Scan(&hasPolicy); err != nil {
			t.Fatalf("read policy for %s: %v", tbl, err)
		}
		if !hasPolicy {
			t.Fatalf("table %s missing the tenant_isolation policy", tbl)
		}
	}
}

// TestSonarMigrationDownReversible proves 0044 round-trips: after migrating to 44, step DOWN -1
// drops the two sonar tables, then step UP +1 restores them.
func TestSonarMigrationDownReversible(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)

	m, closeM := depthMigrator(t, superDSN)
	defer closeM()

	if err := m.Migrate(44); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 44: %v", err)
	}

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	tableExists := func(table string) bool {
		var exists bool
		if err := superPool.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_name=$1)`, table).Scan(&exists); err != nil {
			t.Fatalf("check table %s exists: %v", table, err)
		}
		return exists
	}

	tables := []string{"sonar_surveys", "sonar_raster_tiles"}
	for _, tbl := range tables {
		if !tableExists(tbl) {
			t.Fatalf("after 0044 up, table %s missing", tbl)
		}
	}

	// Roll back exactly 0044.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0044: %v", err)
	}
	for _, tbl := range tables {
		if tableExists(tbl) {
			t.Fatalf("after 0044 down, table %s still exists", tbl)
		}
	}

	// Re-apply 0044.
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0044: %v", err)
	}
	for _, tbl := range tables {
		if !tableExists(tbl) {
			t.Fatalf("after re-applying 0044, table %s missing", tbl)
		}
	}
}
