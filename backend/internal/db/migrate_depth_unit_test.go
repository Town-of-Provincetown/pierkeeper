package db_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	migpg "github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/Town-of-Provincetown/pierkeeper/backend/migrations"
)

// TestMigration0043DepthUnit proves migration 0043 adds harbor_settings.depth_unit
// (NOT NULL, default 'ft', CHECK ft|m) and round-trips up -> down -> up.
func TestMigration0043DepthUnit(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)

	sqlDB, err := sql.Open("pgx", superDSN)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer sqlDB.Close()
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

	if err := m.Migrate(42); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 42: %v", err)
	}
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	if columnExists(ctx, t, superPool, "harbor_settings", "depth_unit") {
		t.Fatalf("before 0043, harbor_settings.depth_unit should not exist")
	}

	if err := m.Steps(1); err != nil { // up to 0043
		t.Fatalf("step up 0043: %v", err)
	}
	if !columnExists(ctx, t, superPool, "harbor_settings", "depth_unit") {
		t.Fatalf("after 0043 up, harbor_settings.depth_unit missing")
	}
	assertColumnDefault(ctx, t, superPool, "harbor_settings", "depth_unit", "'ft'::text")
	// The CHECK rejects anything but ft|m.
	var tid string
	if err := superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug, name, primary_color, logo_url) VALUES ('mig43test','Mig43','#000000','') RETURNING id`).Scan(&tid); err != nil {
		t.Fatalf("insert tenant: %v", err)
	}
	if _, err := superPool.Exec(ctx,
		`INSERT INTO harbor_settings (tenant_id, depth_unit) VALUES ($1, 'fathoms')`, tid); err == nil {
		t.Fatalf("expected the depth_unit CHECK to reject 'fathoms'")
	}
	if _, err := superPool.Exec(ctx,
		`INSERT INTO harbor_settings (tenant_id, depth_unit) VALUES ($1, 'm')`, tid); err != nil {
		t.Fatalf("depth_unit='m' should be accepted: %v", err)
	}

	if err := m.Steps(-1); err != nil { // down 0043
		t.Fatalf("step down 0043: %v", err)
	}
	if columnExists(ctx, t, superPool, "harbor_settings", "depth_unit") {
		t.Fatalf("after 0043 down, harbor_settings.depth_unit still exists")
	}
	if err := m.Steps(1); err != nil { // re-up — clean round-trip
		t.Fatalf("re-apply 0043: %v", err)
	}
	if !columnExists(ctx, t, superPool, "harbor_settings", "depth_unit") {
		t.Fatalf("after re-applying 0043, depth_unit missing")
	}
}
