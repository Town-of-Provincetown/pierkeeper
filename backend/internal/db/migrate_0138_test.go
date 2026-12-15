package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

func TestMigration0138MooringInspections(t *testing.T) {
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	if err := m.Migrate(137); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 137: %v", err)
	}

	superPool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("superpool: %v", err)
	}
	defer superPool.Close()

	// Seed two tenants with harbor_settings and moorings before migration 0138.
	tidA := uuid.New()
	tidB := uuid.New()
	mooringA := uuid.New()
	mooringB := uuid.New()
	if _, err := superPool.Exec(ctx, `
		INSERT INTO tenants (id, slug, name) VALUES
			($1, 't0138a', 'Town A'),
			($2, 't0138b', 'Town B')`, tidA, tidB); err != nil {
		t.Fatalf("seed tenants: %v", err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO harbor_settings (tenant_id, default_reserved_radius_m, ownership_visibility)
		VALUES ($1, 15, 'occupancy_only'), ($2, 15, 'occupancy_only')`, tidA, tidB); err != nil {
		t.Fatalf("seed harbor_settings: %v", err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO moorings (id, tenant_id, geom, status, label) VALUES
			($1, $3, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 'available', 'M-1'),
			($2, $4, ST_SetSRID(ST_MakePoint(-70.19, 42.06), 4326), 'available', 'M-2')`,
		mooringA, mooringB, tidA, tidB); err != nil {
		t.Fatalf("seed moorings: %v", err)
	}

	if err := m.Steps(1); err != nil {
		t.Fatalf("migrate 0138 up: %v", err)
	}

	// Verify defaults on existing harbor_settings and moorings.
	var interval int
	var tol float64
	if err := superPool.QueryRow(ctx, `
		SELECT mooring_inspection_interval_months, mooring_off_position_tolerance_m
		FROM harbor_settings WHERE tenant_id = $1`, tidA).Scan(&interval, &tol); err != nil {
		t.Fatalf("read harbor_settings defaults: %v", err)
	}
	if interval != 12 || tol != 10.0 {
		t.Fatalf("unexpected defaults: interval=%d tol=%v", interval, tol)
	}
	var depth *float64
	if err := superPool.QueryRow(ctx, `SELECT measured_depth_m FROM moorings WHERE id = $1`, mooringA).Scan(&depth); err != nil {
		t.Fatalf("read measured_depth_m: %v", err)
	}
	if depth != nil {
		t.Fatalf("expected nil measured_depth_m default, got %v", *depth)
	}

	// Verify CHECK constraints and composite tenant-safe FKs.
	badSQL := []struct {
		name string
		sql  string
		args []any
	}{
		{"zero_interval", `UPDATE harbor_settings SET mooring_inspection_interval_months = 0 WHERE tenant_id = $1`, []any{tidA}},
		{"negative_tolerance", `UPDATE harbor_settings SET mooring_off_position_tolerance_m = -0.1 WHERE tenant_id = $1`, []any{tidA}},
		{"negative_measured_depth", `UPDATE moorings SET measured_depth_m = -1 WHERE id = $1`, []any{mooringA}},
		{"blank_inspector", `INSERT INTO mooring_inspections (tenant_id, mooring_id, inspected_at, inspector_name, result) VALUES ($1, $2, now(), '   ', 'pass')`, []any{tidA, mooringA}},
		{"bad_inspection_result", `INSERT INTO mooring_inspections (tenant_id, mooring_id, inspected_at, inspector_name, result) VALUES ($1, $2, now(), 'Diver Pat', 'incomplete')`, []any{tidA, mooringA}},
		{"cross_tenant_inspection_fk", `INSERT INTO mooring_inspections (tenant_id, mooring_id, inspected_at, inspector_name, result) VALUES ($1, $2, now(), 'Diver Pat', 'pass')`, []any{tidA, mooringB}},
		{"blank_position_source", `INSERT INTO mooring_position_checks (tenant_id, mooring_id, observed_geom, observed_at, source, distance_m, tolerance_m, off_position) VALUES ($1, $2, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), now(), ' ', 0, 10, false)`, []any{tidA, mooringA}},
		{"negative_position_accuracy", `INSERT INTO mooring_position_checks (tenant_id, mooring_id, observed_geom, accuracy_m, observed_at, source, distance_m, tolerance_m, off_position) VALUES ($1, $2, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), -1, now(), 'gps', 0, 10, false)`, []any{tidA, mooringA}},
		{"cross_tenant_position_fk", `INSERT INTO mooring_position_checks (tenant_id, mooring_id, observed_geom, observed_at, source, distance_m, tolerance_m, off_position) VALUES ($1, $2, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), now(), 'gps', 0, 10, false)`, []any{tidA, mooringB}},
		{"bad_photo_kind", `INSERT INTO mooring_photos (tenant_id, mooring_id, kind, storage_key, thumb_storage_key, content_type, size_bytes, width, height) VALUES ($1, $2, 'vessel', 'k1', 't1', 'image/jpeg', 100, 10, 10)`, []any{tidA, mooringA}},
		{"negative_photo_size", `INSERT INTO mooring_photos (tenant_id, mooring_id, kind, storage_key, thumb_storage_key, content_type, size_bytes, width, height) VALUES ($1, $2, 'hardware', 'k2', 't2', 'image/jpeg', -1, 10, 10)`, []any{tidA, mooringA}},
		{"cross_tenant_photo_fk", `INSERT INTO mooring_photos (tenant_id, mooring_id, kind, storage_key, thumb_storage_key, content_type, size_bytes, width, height) VALUES ($1, $2, 'inspection', 'k3', 't3', 'image/jpeg', 100, 10, 10)`, []any{tidA, mooringB}},
	}
	for _, tc := range badSQL {
		if _, err := superPool.Exec(ctx, tc.sql, tc.args...); err == nil {
			t.Fatalf("expected constraint error for %s, got nil", tc.name)
		}
	}

	// Verify forced RLS and harbor_app isolation across all 3 new tables.
	appDSN := testutil.AppDSN(t, dsn)
	appPool, err := pgxpool.New(ctx, appDSN)
	if err != nil {
		t.Fatalf("appPool: %v", err)
	}
	defer appPool.Close()

	withTenant := func(tid uuid.UUID, fn func(tx pgx.Tx) error) {
		t.Helper()
		tx, err := appPool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := tx.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, tid.String()); err != nil {
			t.Fatalf("set_config: %v", err)
		}
		if err := fn(tx); err != nil {
			t.Fatalf("tx fn: %v", err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("commit: %v", err)
		}
	}

	withTenant(tidA, func(tx pgx.Tx) error {
		var inspID uuid.UUID
		if err := tx.QueryRow(ctx, `
			INSERT INTO mooring_inspections (tenant_id, mooring_id, inspected_at, inspector_name, result)
			VALUES ($1, $2, now(), 'Diver A', 'pass') RETURNING id`, tidA, mooringA).Scan(&inspID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO mooring_position_checks (tenant_id, mooring_id, inspection_id, observed_geom, observed_at, source, distance_m, tolerance_m, off_position)
			VALUES ($1, $2, $3, ST_SetSRID(ST_MakePoint(-70.1801, 42.0501), 4326), now(), 'gps', 12.0, 10.0, true)`, tidA, mooringA, inspID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO mooring_photos (tenant_id, mooring_id, inspection_id, kind, storage_key, thumb_storage_key, content_type, size_bytes, width, height)
			VALUES ($1, $2, $3, 'inspection', 'a/photo.webp', 'a/thumb.webp', 'image/webp', 500, 100, 100)`, tidA, mooringA, inspID)
		return err
	})

	withTenant(tidB, func(tx pgx.Tx) error {
		for _, tbl := range []string{"mooring_inspections", "mooring_position_checks", "mooring_photos"} {
			var n int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+tbl).Scan(&n); err != nil {
				return err
			}
			if n != 0 {
				t.Fatalf("tenant B saw %d rows in %s", n, tbl)
			}
		}
		return nil
	})
	// Writing with tenant A's tenant_id under tenant B's session must fail RLS WITH CHECK.
	txFail, err := appPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin rls fail check: %v", err)
	}
	if _, err := txFail.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, tidB.String()); err != nil {
		t.Fatalf("set_config: %v", err)
	}
	if _, err := txFail.Exec(ctx, `
		INSERT INTO mooring_inspections (tenant_id, mooring_id, inspected_at, inspector_name, result)
		VALUES ($1, $2, now(), 'Evil', 'pass')`, tidA, mooringA); err == nil {
		t.Fatalf("expected RLS error inserting into tenant A from tenant B session")
	}
	_ = txFail.Rollback(ctx)

	// Roll back migration 0138 and verify existing data survives intact.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("migrate 0138 down: %v", err)
	}
	var label string
	if err := superPool.QueryRow(ctx, `SELECT label FROM moorings WHERE id = $1`, mooringA).Scan(&label); err != nil || label != "M-1" {
		t.Fatalf("mooringA lost after down migration: label=%q err=%v", label, err)
	}
	for _, tbl := range []string{"mooring_inspections", "mooring_position_checks", "mooring_photos"} {
		var exists bool
		if err := superPool.QueryRow(ctx, `SELECT to_regclass('public.' || $1) IS NOT NULL`, tbl).Scan(&exists); err != nil {
			t.Fatalf("check regclass %s: %v", tbl, err)
		}
		if exists {
			t.Fatalf("table %s still exists after down migration", tbl)
		}
	}

	// Re-apply migration 0138 cleanly.
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0138 up: %v", err)
	}
}
