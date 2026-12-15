package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0127 adds the waterfront_structures table with geometry, elevation, and kind
// constraints, indexes, and forced row-level security.
func TestMigrate0127WaterfrontStructures(t *testing.T) {
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()
	if err := m.Migrate(126); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 126: %v", err)
	}
	super, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer super.Close()

	tableExists := func() bool {
		t.Helper()
		var exists bool
		if err := super.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM information_schema.tables
			WHERE table_schema = 'public' AND table_name = 'waterfront_structures'
		)`).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		return exists
	}
	if tableExists() {
		t.Fatal("waterfront_structures exists before migration 0127")
	}

	if err := m.Steps(1); err != nil {
		t.Fatalf("0127 up: %v", err)
	}
	if !tableExists() {
		t.Fatal("0127 did not create waterfront_structures")
	}

	var tenantA, tenantB uuid.UUID
	if err := super.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('a', 'A') RETURNING id`).Scan(&tenantA); err != nil {
		t.Fatal(err)
	}
	if err := super.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('b', 'B') RETURNING id`).Scan(&tenantB); err != nil {
		t.Fatal(err)
	}

	const polySQL = `ST_GeomFromText('POLYGON((-70.18 42.05,-70.17 42.05,-70.17 42.06,-70.18 42.06,-70.18 42.05))', 4326)`
	const multiSQL = `ST_Multi(` + polySQL + `)`

	// Valid Polygon and MultiPolygon inserts succeed.
	if _, err := super.Exec(ctx, `INSERT INTO waterfront_structures (tenant_id, name, structure_group, kind, geom, base_elevation_m, top_elevation_m, color)
		VALUES ($1, 'Main Deck', 'MacMillan Pier', 'pier_deck', `+polySQL+`, 1.5, 3.0, '#64748b')`, tenantA); err != nil {
		t.Fatalf("insert valid polygon structure: %v", err)
	}
	if _, err := super.Exec(ctx, `INSERT INTO waterfront_structures (tenant_id, name, kind, geom, top_elevation_m)
		VALUES ($1, 'North Float', 'floating_dock', `+multiSQL+`, 0.5)`, tenantB); err != nil {
		t.Fatalf("insert valid multipolygon structure: %v", err)
	}

	// Constraint checks reject blank name, invalid kind, non-polygon geometry, and top <= base.
	for name, stmt := range map[string]string{
		"blank name": `INSERT INTO waterfront_structures (tenant_id, name, kind, geom, top_elevation_m)
			VALUES ($1, '   ', 'pier_deck', ` + polySQL + `, 2.0)`,
		"bad kind": `INSERT INTO waterfront_structures (tenant_id, name, kind, geom, top_elevation_m)
			VALUES ($1, 'Pier', 'lighthouse', ` + polySQL + `, 2.0)`,
		"point geom": `INSERT INTO waterfront_structures (tenant_id, name, kind, geom, top_elevation_m)
			VALUES ($1, 'Pier', 'pier_deck', ST_GeomFromText('POINT(-70.18 42.05)', 4326), 2.0)`,
		"top equal base": `INSERT INTO waterfront_structures (tenant_id, name, kind, geom, base_elevation_m, top_elevation_m)
			VALUES ($1, 'Pier', 'pier_deck', ` + polySQL + `, 2.0, 2.0)`,
		"top below base": `INSERT INTO waterfront_structures (tenant_id, name, kind, geom, base_elevation_m, top_elevation_m)
			VALUES ($1, 'Pier', 'pier_deck', ` + polySQL + `, 2.0, 1.0)`,
	} {
		if _, err := super.Exec(ctx, stmt, tenantA); err == nil {
			t.Fatalf("%s: database accepted invalid row", name)
		}
	}

	// harbor_app RLS isolation: tenant A sees only its own row and cannot write tenant B's row.
	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer appPool.Close()
	store := db.NewStore(appPool)

	tx, err := appPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, tenantA.String()); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM waterfront_structures`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("RLS leak: expected 1 structure for tenant A, got %d", count)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO waterfront_structures (tenant_id, name, kind, geom, top_elevation_m)
		VALUES ($1, 'Cross Tenant', 'other', `+polySQL+`, 1.0)`, tenantB); err == nil {
		t.Fatal("RLS allowed harbor_app to insert for another tenant")
	}
	_ = tx.Rollback(ctx)
	_ = store

	// Down rollback drops the table.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("0127 down: %v", err)
	}
	if tableExists() {
		t.Fatal("after 0127 down: waterfront_structures still exists")
	}

	// Up again restores the table.
	if err := m.Steps(1); err != nil {
		t.Fatalf("0127 up again: %v", err)
	}
	if !tableExists() {
		t.Fatal("after 0127 up again: waterfront_structures missing")
	}
}
