package db_test

import (
	"context"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0150MooringFieldDefinitions verifies up, down, re-up, constraints,
// forced RLS isolation, and existing mooring ID preservation for migration 0150.
func TestMigration0150MooringFieldDefinitions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	if err := m.Migrate(149); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 149: %v", err)
	}

	superPool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("superpool: %v", err)
	}
	defer superPool.Close()

	tidA := uuid.New()
	tidB := uuid.New()
	mooringA := uuid.New()
	mooringB := uuid.New()
	if _, err := superPool.Exec(ctx, `
		INSERT INTO tenants (id, slug, name) VALUES
			($1, 't0150a', 'Town A'),
			($2, 't0150b', 'Town B')`, tidA, tidB); err != nil {
		t.Fatalf("seed tenants: %v", err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO moorings (id, tenant_id, geom, status, physical_state, label, use_class, season, rated_capacity_ft, transient_use, field_values)
		VALUES
			($1, $3, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 'available', 'set_in_service', 'M-150A', 'recreational', '2026', 0.00, false, '{"bottom":"sand"}'::jsonb),
			($2, $4, ST_SetSRID(ST_MakePoint(-70.19, 42.06), 4326), 'assigned', 'unknown', 'M-150B', NULL, NULL, NULL, NULL, '{}'::jsonb)`,
		mooringA, mooringB, tidA, tidB); err != nil {
		t.Fatalf("seed moorings: %v", err)
	}

	if err := m.Steps(1); err != nil {
		t.Fatalf("migrate 0150 up: %v", err)
	}

	// Verify table exists, RLS is enabled and forced, and harbor_app is non-superuser without BYPASSRLS.
	var rls, forced bool
	if err := superPool.QueryRow(ctx, `
		SELECT relrowsecurity, relforcerowsecurity
		FROM pg_class WHERE relname = 'mooring_field_definitions'`).Scan(&rls, &forced); err != nil {
		t.Fatalf("check rls: %v", err)
	}
	if !rls || !forced {
		t.Fatalf("mooring_field_definitions rls=%v forced=%v, want true/true", rls, forced)
	}
	var isSuper, bypassRLS bool
	if err := superPool.QueryRow(ctx, `
		SELECT rolsuper, rolbypassrls FROM pg_roles WHERE rolname = 'harbor_app'`).Scan(&isSuper, &bypassRLS); err != nil {
		t.Fatalf("check harbor_app role: %v", err)
	}
	if isSuper || bypassRLS {
		t.Fatalf("harbor_app must lack superuser and BYPASSRLS (super=%v bypass=%v)", isSuper, bypassRLS)
	}

	// Verify existing moorings and their IDs/hybrid values are preserved intact.
	var gotLabel, gotFV string
	var gotCap float64
	var gotTransient bool
	if err := superPool.QueryRow(ctx, `
		SELECT label, rated_capacity_ft::float8, transient_use, field_values::text
		FROM moorings WHERE id = $1`, mooringA).Scan(&gotLabel, &gotCap, &gotTransient, &gotFV); err != nil {
		t.Fatalf("read preserved mooringA: %v", err)
	}
	if gotLabel != "M-150A" || gotCap != 0 || gotTransient != false || !strings.Contains(gotFV, `"bottom"`) {
		t.Fatalf("mooringA altered by 0150: label=%q cap=%v transient=%v fv=%s", gotLabel, gotCap, gotTransient, gotFV)
	}

	// Verify CHECK constraints and unique (tenant_id, key).
	badSQL := []struct {
		name string
		sql  string
		args []any
	}{
		{"blank_key", `INSERT INTO mooring_field_definitions (tenant_id, key, label, field_type) VALUES ($1, '  ', 'Bottom', 'text')`, []any{tidA}},
		{"uppercase_key", `INSERT INTO mooring_field_definitions (tenant_id, key, label, field_type) VALUES ($1, 'BottomType', 'Bottom', 'text')`, []any{tidA}},
		{"long_key", `INSERT INTO mooring_field_definitions (tenant_id, key, label, field_type) VALUES ($1, $2, 'Bottom', 'text')`, []any{tidA, strings.Repeat("a", 65)}},
		{"blank_label", `INSERT INTO mooring_field_definitions (tenant_id, key, label, field_type) VALUES ($1, 'bottom', '   ', 'text')`, []any{tidA}},
		{"long_label", `INSERT INTO mooring_field_definitions (tenant_id, key, label, field_type) VALUES ($1, 'bottom', $2, 'text')`, []any{tidA, strings.Repeat("b", 121)}},
		{"bad_field_type", `INSERT INTO mooring_field_definitions (tenant_id, key, label, field_type) VALUES ($1, 'bottom', 'Bottom', 'attachment')`, []any{tidA}},
		{"object_options", `INSERT INTO mooring_field_definitions (tenant_id, key, label, field_type, options) VALUES ($1, 'bottom', 'Bottom', 'text', '{}'::jsonb)`, []any{tidA}},
		{"empty_select_options", `INSERT INTO mooring_field_definitions (tenant_id, key, label, field_type, options) VALUES ($1, 'bottom', 'Bottom', 'select', '[]'::jsonb)`, []any{tidA}},
	}
	for _, tc := range badSQL {
		if _, err := superPool.Exec(ctx, tc.sql, tc.args...); err == nil {
			t.Fatalf("expected constraint error for %s, got nil", tc.name)
		}
	}

	// Duplicate key within same tenant fails; same key in another tenant succeeds.
	if _, err := superPool.Exec(ctx, `
		INSERT INTO mooring_field_definitions (tenant_id, key, label, field_type, options)
		VALUES ($1, 'bottom_type', 'Bottom type', 'select', '["sand","mud"]'::jsonb)`, tidA); err != nil {
		t.Fatalf("insert tidA bottom_type: %v", err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO mooring_field_definitions (tenant_id, key, label, field_type)
		VALUES ($1, 'bottom_type', 'Duplicate bottom', 'text')`, tidA); err == nil {
		t.Fatal("expected duplicate (tenant_id, key) error")
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO mooring_field_definitions (tenant_id, key, label, field_type)
		VALUES ($1, 'bottom_type', 'Town B bottom', 'text')`, tidB); err != nil {
		t.Fatalf("same key in tenant B should succeed: %v", err)
	}

	// Verify harbor_app CRUD and forced RLS tenant isolation.
	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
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

	var defA uuid.UUID
	withTenant(tidA, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `
			INSERT INTO mooring_field_definitions (tenant_id, key, label, field_type, required, sort_order)
			VALUES ($1, 'winter_stick', 'Winter stick', 'boolean', true, 2)
			RETURNING id`, tidA).Scan(&defA); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE mooring_field_definitions SET archived = true, updated_at = now() WHERE id = $1`, defA); err != nil {
			return err
		}
		return nil
	})

	// Tenant B sees only its own 1 row and cannot update tenant A's row.
	withTenant(tidB, func(tx pgx.Tx) error {
		var count int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM mooring_field_definitions`).Scan(&count); err != nil {
			return err
		}
		if count != 1 {
			t.Fatalf("tenant B saw %d rows, want 1", count)
		}
		tag, err := tx.Exec(ctx, `UPDATE mooring_field_definitions SET label = 'Hijack' WHERE id = $1`, defA)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 0 {
			t.Fatalf("tenant B updated %d rows of tenant A", tag.RowsAffected())
		}
		return nil
	})

	// Cross-tenant insert under tenant B's session must fail RLS WITH CHECK.
	txFail, err := appPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin rls fail: %v", err)
	}
	if _, err := txFail.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, tidB.String()); err != nil {
		t.Fatalf("set_config: %v", err)
	}
	if _, err := txFail.Exec(ctx, `
		INSERT INTO mooring_field_definitions (tenant_id, key, label, field_type)
		VALUES ($1, 'evil_field', 'Evil', 'text')`, tidA); err == nil {
		t.Fatal("expected RLS WITH CHECK error inserting for tenant A from tenant B session")
	}
	_ = txFail.Rollback(ctx)

	// Down rollback drops mooring_field_definitions while preserving moorings rows and IDs.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("migrate 0150 down: %v", err)
	}
	var exists bool
	if err := superPool.QueryRow(ctx, `SELECT to_regclass('public.mooring_field_definitions') IS NOT NULL`).Scan(&exists); err != nil {
		t.Fatalf("check regclass: %v", err)
	}
	if exists {
		t.Fatal("mooring_field_definitions still exists after down migration")
	}
	var preservedLabel string
	if err := superPool.QueryRow(ctx, `SELECT label FROM moorings WHERE id = $1`, mooringA).Scan(&preservedLabel); err != nil || preservedLabel != "M-150A" {
		t.Fatalf("mooringA lost or modified after 0150 down: label=%q err=%v", preservedLabel, err)
	}

	// Re-apply 0150 cleanly.
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0150 up: %v", err)
	}
}
