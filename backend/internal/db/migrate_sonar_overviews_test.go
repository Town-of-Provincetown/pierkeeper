package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestSonarOverviewsMigration applies 0056 and asserts the overview/base_pixel columns exist, then
// proves the down migration round-trips.
func TestSonarOverviewsMigration(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, superDSN)
	defer closeM()
	if err := m.Migrate(56); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 56: %v", err)
	}
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	colExists := func(table, col string) bool {
		var ok bool
		if err := superPool.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_name=$1 AND column_name=$2)`,
			table, col).Scan(&ok); err != nil {
			t.Fatalf("column check %s.%s: %v", table, col, err)
		}
		return ok
	}
	if !colExists("sonar_raster_tiles", "overview") {
		t.Fatal("sonar_raster_tiles.overview missing after 0056 up")
	}
	if !colExists("sonar_surveys", "base_pixel_size_m") {
		t.Fatal("sonar_surveys.base_pixel_size_m missing after 0056 up")
	}

	if err := m.Steps(-1); err != nil {
		t.Fatalf("down 0056: %v", err)
	}
	if colExists("sonar_raster_tiles", "overview") {
		t.Fatal("sonar_raster_tiles.overview still present after 0056 down")
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0056: %v", err)
	}
	if !colExists("sonar_surveys", "base_pixel_size_m") {
		t.Fatal("base_pixel_size_m missing after re-applying 0056")
	}
}
