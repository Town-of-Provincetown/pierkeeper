package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0146: standard_conditions on permit_types and standard_conditions +
// special_conditions on permits (#490). Verifies up, down, re-up, RLS preserved,
// existing rows keep empty-string defaults, and permits.conditional stays intact.
func TestMigration0146PermitConditions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	super, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer super.Close()

	colExists := func(table, col string) bool {
		t.Helper()
		var exists bool
		if err := super.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM information_schema.columns
				WHERE table_schema = 'public' AND table_name = $1 AND column_name = $2
			)`, table, col).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		return exists
	}

	if err := m.Migrate(145); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 145: %v", err)
	}
	if colExists("permit_types", "standard_conditions") ||
		colExists("permits", "standard_conditions") ||
		colExists("permits", "special_conditions") {
		t.Fatal("condition columns exist before 0146")
	}

	// Seed an existing tenant, GL code, permit type, user, and conditional permit before 0146.
	tid := uuid.New()
	identID := uuid.New()
	uid := uuid.New()
	glID := uuid.New()
	ptID := uuid.New()
	permitID := uuid.New()
	if _, err := super.Exec(ctx, `INSERT INTO tenants (id, slug, name) VALUES ($1, 'cond-town', 'Cond Town')`, tid); err != nil {
		t.Fatal(err)
	}
	if _, err := super.Exec(ctx, `INSERT INTO identities (id, email) VALUES ($1, 'cond@example.com')`, identID); err != nil {
		t.Fatal(err)
	}
	if _, err := super.Exec(ctx, `INSERT INTO users (id, tenant_id, identity_id, role, status) VALUES ($1, $2, $3, 'user', 'active')`, uid, tid, identID); err != nil {
		t.Fatal(err)
	}
	if _, err := super.Exec(ctx, `INSERT INTO gl_codes (id, tenant_id, code) VALUES ($1, $2, '4000-COND')`, glID, tid); err != nil {
		t.Fatal(err)
	}
	if _, err := super.Exec(ctx, `
		INSERT INTO permit_types (id, tenant_id, name, slug, price_cents, gl_code_id)
		VALUES ($1, $2, 'Rack', 'rack', 1000, $3)`, ptID, tid, glID); err != nil {
		t.Fatal(err)
	}
	if _, err := super.Exec(ctx, `
		INSERT INTO permits (id, tenant_id, permit_type_id, holder_user_id, permit_number, conditional)
		VALUES ($1, $2, $3, $4, 'R-1', true)`, permitID, tid, ptID, uid); err != nil {
		t.Fatal(err)
	}

	// Up 0146.
	if err := m.Steps(1); err != nil {
		t.Fatalf("0146 up: %v", err)
	}
	for _, tc := range []struct{ table, col string }{
		{"permit_types", "standard_conditions"},
		{"permits", "standard_conditions"},
		{"permits", "special_conditions"},
	} {
		if !colExists(tc.table, tc.col) {
			t.Fatalf("%s.%s missing after 0146 up", tc.table, tc.col)
		}
	}

	// RLS remains enabled and forced on both tables.
	for _, tbl := range []string{"permit_types", "permits"} {
		var rls, forced bool
		if err := super.QueryRow(ctx, `SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE relname = $1`, tbl).Scan(&rls, &forced); err != nil {
			t.Fatal(err)
		}
		if !rls || !forced {
			t.Fatalf("%s RLS rls=%v forced=%v, want true/true", tbl, rls, forced)
		}
	}

	// Existing rows receive empty-string defaults and keep conditional=true.
	var ptStd, pStd, pSpec string
	var conditional bool
	if err := super.QueryRow(ctx, `SELECT standard_conditions FROM permit_types WHERE id = $1`, ptID).Scan(&ptStd); err != nil {
		t.Fatal(err)
	}
	if err := super.QueryRow(ctx, `SELECT standard_conditions, special_conditions, conditional FROM permits WHERE id = $1`, permitID).Scan(&pStd, &pSpec, &conditional); err != nil {
		t.Fatal(err)
	}
	if ptStd != "" || pStd != "" || pSpec != "" || !conditional {
		t.Fatalf("existing rows got (%q, %q, %q, conditional=%v), want ('', '', '', true)", ptStd, pStd, pSpec, conditional)
	}

	// harbor_app can update and read the new columns inside tenant RLS.
	app, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	tx, err := app.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, tid.String()); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE permit_types SET standard_conditions = 'Display sticker.' WHERE id = $1`, ptID); err != nil {
		t.Fatalf("update permit_types as harbor_app: %v", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE permits SET standard_conditions = 'Display sticker.', special_conditions = 'Bow in.' WHERE id = $1`, permitID); err != nil {
		t.Fatalf("update permits as harbor_app: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	// Down 0146 drops the new columns and preserves permits.conditional.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("0146 down: %v", err)
	}
	if colExists("permit_types", "standard_conditions") ||
		colExists("permits", "standard_conditions") ||
		colExists("permits", "special_conditions") {
		t.Fatal("condition columns still exist after 0146 down")
	}
	if !colExists("permits", "conditional") {
		t.Fatal("permits.conditional missing after 0146 down")
	}

	// Re-up 0146 cleanly.
	if err := m.Steps(1); err != nil {
		t.Fatalf("0146 up again: %v", err)
	}
	if !colExists("permit_types", "standard_conditions") ||
		!colExists("permits", "standard_conditions") ||
		!colExists("permits", "special_conditions") {
		t.Fatal("condition columns missing after 0146 re-up")
	}
}
