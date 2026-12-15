package db_test

import (
	"context"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestPNGDriverMigration applies migration 0036 and asserts the DB-level GDAL driver GUC now
// enables BOTH GTiff (from 0035, needed for GeoTIFF ingest) and PNG (from 0036, needed for
// ST_AsPNG tile rendering), observed on a connection opened AFTER the migration.
func TestPNGDriverMigration(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)

	m, closeM := depthMigrator(t, superDSN)
	defer closeM()

	if err := m.Migrate(36); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 36: %v", err)
	}

	// A connection opened AFTER the migration inherits the DB-level GUC.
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
	if !strings.Contains(drivers, "PNG") {
		t.Fatalf("postgis.gdal_enabled_drivers = %q, want it to contain PNG", drivers)
	}
}

// TestPNGDriverMigrationDownReversible proves 0036 round-trips: DOWN restores the GTiff-only
// driver set (0035), UP re-enables PNG.
func TestPNGDriverMigrationDownReversible(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)

	m, closeM := depthMigrator(t, superDSN)
	defer closeM()

	if err := m.Migrate(36); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 36: %v", err)
	}

	readDrivers := func() string {
		p, err := pgxpool.New(ctx, superDSN)
		if err != nil {
			t.Fatalf("pool: %v", err)
		}
		defer p.Close()
		var d string
		if err := p.QueryRow(ctx, `SELECT current_setting('postgis.gdal_enabled_drivers', true)`).Scan(&d); err != nil {
			t.Fatalf("read drivers: %v", err)
		}
		return d
	}

	if d := readDrivers(); !strings.Contains(d, "PNG") {
		t.Fatalf("after 0036 up, drivers = %q, want PNG", d)
	}

	// Step DOWN exactly 0036 → GTiff only.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0036: %v", err)
	}
	if d := readDrivers(); strings.Contains(d, "PNG") {
		t.Fatalf("after 0036 down, drivers = %q, want PNG removed", d)
	} else if !strings.Contains(d, "GTiff") {
		t.Fatalf("after 0036 down, drivers = %q, want GTiff retained", d)
	}

	// Re-apply 0036 → PNG back.
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0036: %v", err)
	}
	if d := readDrivers(); !strings.Contains(d, "PNG") {
		t.Fatalf("after re-applying 0036, drivers = %q, want PNG", d)
	}
}
