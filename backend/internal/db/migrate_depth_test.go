package db_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	migpg "github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/Town-of-Provincetown/pierkeeper/backend/migrations"
)

// migrator builds a golang-migrate instance over the embedded migration FS for the given DSN.
func depthMigrator(t *testing.T, superDSN string) (*migrate.Migrate, func()) {
	t.Helper()
	sqlDB, err := sql.Open("pgx", superDSN)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	src, err := iofs.New(migrations.FS, ".")
	if err != nil {
		t.Fatalf("source: %v", err)
	}
	driver, err := migpg.WithInstance(sqlDB, &migpg.Config{})
	if err != nil {
		t.Fatalf("driver: %v", err)
	}
	m, err := migrate.NewWithInstance("iofs", src, "postgres", driver)
	if err != nil {
		t.Fatalf("migrate init: %v", err)
	}
	return m, func() { _ = sqlDB.Close() }
}

// TestDepthMigrationSchema applies migration 0035 and asserts: postgis_raster is installed, the
// DB-level GDAL GTiff driver GUC is set (observed on a fresh connection opened AFTER migration),
// the three depth tables exist with RLS forced, and the two new columns landed correctly.
func TestDepthMigrationSchema(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)

	m, closeM := depthMigrator(t, superDSN)
	defer closeM()

	if err := m.Migrate(35); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 35: %v", err)
	}

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	// postgis_raster extension present.
	var hasRaster bool
	if err := superPool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM pg_extension WHERE extname='postgis_raster')`).Scan(&hasRaster); err != nil {
		t.Fatalf("check postgis_raster: %v", err)
	}
	if !hasRaster {
		t.Fatal("postgis_raster extension missing after 0035")
	}

	// DB-level GUC: a connection opened AFTER the migration must inherit the GTiff driver setting.
	freshPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("fresh pool: %v", err)
	}
	defer freshPool.Close()
	var drivers string
	if err := freshPool.QueryRow(ctx,
		`SELECT current_setting('postgis.gdal_enabled_drivers', true)`).Scan(&drivers); err != nil {
		t.Fatalf("read gdal_enabled_drivers: %v", err)
	}
	if !strings.Contains(drivers, "GTiff") {
		t.Fatalf("postgis.gdal_enabled_drivers = %q, want it to contain GTiff", drivers)
	}

	// The three tables exist with RLS forced.
	for _, tbl := range []string{"depth_surveys", "depth_raster_tiles", "survey_vector_features"} {
		var forced bool
		if err := superPool.QueryRow(ctx,
			`SELECT relforcerowsecurity FROM pg_class WHERE relname=$1`, tbl).Scan(&forced); err != nil {
			t.Fatalf("read relforcerowsecurity for %s: %v", tbl, err)
		}
		if !forced {
			t.Fatalf("table %s does not have FORCE ROW LEVEL SECURITY", tbl)
		}
	}

	// harbor_settings.depth_safety_margin_m default 0.5.
	var defaultExpr sql.NullString
	if err := superPool.QueryRow(ctx,
		`SELECT column_default FROM information_schema.columns
		 WHERE table_name='harbor_settings' AND column_name='depth_safety_margin_m'`).Scan(&defaultExpr); err != nil {
		t.Fatalf("read depth_safety_margin_m default: %v", err)
	}
	if !defaultExpr.Valid || !strings.Contains(defaultExpr.String, "0.5") {
		t.Fatalf("depth_safety_margin_m default = %v, want 0.5", defaultExpr.String)
	}

	// permit_applications.vessel_draft_ft is nullable.
	var nullable string
	if err := superPool.QueryRow(ctx,
		`SELECT is_nullable FROM information_schema.columns
		 WHERE table_name='permit_applications' AND column_name='vessel_draft_ft'`).Scan(&nullable); err != nil {
		t.Fatalf("read vessel_draft_ft nullability: %v", err)
	}
	if nullable != "YES" {
		t.Fatalf("permit_applications.vessel_draft_ft is_nullable = %q, want YES", nullable)
	}
}

// TestDepthMigrationDownReversible proves 0035 round-trips: after migrating to 35, step DOWN -1
// drops the three tables, then step UP +1 restores them.
func TestDepthMigrationDownReversible(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)

	m, closeM := depthMigrator(t, superDSN)
	defer closeM()

	if err := m.Migrate(35); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 35: %v", err)
	}

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	tableExists := func(table string) bool {
		var exists bool
		if err := superPool.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM information_schema.tables
			 WHERE table_name=$1)`, table).Scan(&exists); err != nil {
			t.Fatalf("check table %s exists: %v", table, err)
		}
		return exists
	}

	tables := []string{"depth_surveys", "depth_raster_tiles", "survey_vector_features"}
	for _, tbl := range tables {
		if !tableExists(tbl) {
			t.Fatalf("after 0035 up, table %s missing", tbl)
		}
	}

	// Roll back exactly 0035.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0035: %v", err)
	}
	for _, tbl := range tables {
		if tableExists(tbl) {
			t.Fatalf("after 0035 down, table %s still exists", tbl)
		}
	}

	// Re-apply 0035.
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0035: %v", err)
	}
	for _, tbl := range tables {
		if !tableExists(tbl) {
			t.Fatalf("after re-applying 0035, table %s missing", tbl)
		}
	}
}
