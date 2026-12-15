package db_test

import (
	"context"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0151VesselTenderLinks verifies up, down, re-up, constraints,
// partial active uniqueness, multi-parent DAG rows, forced RLS isolation, and
// existing vessel preservation for migration 0151.
func TestMigration0151VesselTenderLinks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	if err := m.Migrate(150); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 150: %v", err)
	}

	superPool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("superpool: %v", err)
	}
	defer superPool.Close()

	tidA := uuid.New()
	tidB := uuid.New()
	if _, err := superPool.Exec(ctx, `
		INSERT INTO tenants (id, slug, name) VALUES
			($1, 't0151a', 'Town A'),
			($2, 't0151b', 'Town B')`, tidA, tidB); err != nil {
		t.Fatalf("seed tenants: %v", err)
	}

	var typeA uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO vessel_types (tenant_id, name, slug, position, built_in, active, insurance_show, insurance_required)
		VALUES ($1, 'Dinghy', 'dinghy', 1, true, true, 'always', 'optional')
		RETURNING id`, tidA).Scan(&typeA); err != nil {
		t.Fatalf("seed vessel type: %v", err)
	}

	parent1 := uuid.New()
	parent2 := uuid.New()
	tender1 := uuid.New()
	if _, err := superPool.Exec(ctx, `
		INSERT INTO vessels (id, origin_tenant_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		VALUES
			($1, $4, $5, 'Dinghy', 'dinghy', 'Parent One', 34),
			($2, $4, $5, 'Dinghy', 'dinghy', 'Parent Two', 40),
			($3, $4, $5, 'Dinghy', 'dinghy', 'Shared Tender', 10)`,
		parent1, parent2, tender1, tidA, typeA); err != nil {
		t.Fatalf("seed vessels: %v", err)
	}

	if err := m.Steps(1); err != nil {
		t.Fatalf("migrate 0151 up: %v", err)
	}

	// Verify table exists, RLS is enabled and forced, and harbor_app lacks superuser/BYPASSRLS.
	var rls, forced bool
	if err := superPool.QueryRow(ctx, `
		SELECT relrowsecurity, relforcerowsecurity
		FROM pg_class WHERE relname = 'vessel_tender_links'`).Scan(&rls, &forced); err != nil {
		t.Fatalf("check rls: %v", err)
	}
	if !rls || !forced {
		t.Fatalf("vessel_tender_links rls=%v forced=%v, want true/true", rls, forced)
	}
	var isSuper, bypassRLS bool
	if err := superPool.QueryRow(ctx, `
		SELECT rolsuper, rolbypassrls FROM pg_roles WHERE rolname = 'harbor_app'`).Scan(&isSuper, &bypassRLS); err != nil {
		t.Fatalf("check harbor_app role: %v", err)
	}
	if isSuper || bypassRLS {
		t.Fatalf("harbor_app must lack superuser and BYPASSRLS (super=%v bypass=%v)", isSuper, bypassRLS)
	}

	now := time.Now().UTC()
	earlier := now.Add(-1 * time.Hour)

	// Verify CHECK constraints: self-link, end_at < start_at, invalid source_kind.
	badSQL := []struct {
		name string
		sql  string
		args []any
	}{
		{
			"self_link",
			`INSERT INTO vessel_tender_links (tenant_id, parent_vessel_id, tender_vessel_id) VALUES ($1, $2, $2)`,
			[]any{tidA, parent1},
		},
		{
			"end_before_start",
			`INSERT INTO vessel_tender_links (tenant_id, parent_vessel_id, tender_vessel_id, start_at, end_at) VALUES ($1, $2, $3, $4, $5)`,
			[]any{tidA, parent1, tender1, now, earlier},
		},
		{
			"bad_source_kind",
			`INSERT INTO vessel_tender_links (tenant_id, parent_vessel_id, tender_vessel_id, source_kind) VALUES ($1, $2, $3, 'guess')`,
			[]any{tidA, parent1, tender1},
		},
	}
	for _, tc := range badSQL {
		if _, err := superPool.Exec(ctx, tc.sql, tc.args...); err == nil {
			t.Fatalf("expected constraint error for %s, got nil", tc.name)
		}
	}

	// Verify DAG support (one tender serving two active parents) and partial active unique index.
	if _, err := superPool.Exec(ctx, `
		INSERT INTO vessel_tender_links (tenant_id, parent_vessel_id, tender_vessel_id, source_kind)
		VALUES
			($1, $2, $4, 'staff_entry'),
			($1, $3, $4, 'application')`, tidA, parent1, parent2, tender1); err != nil {
		t.Fatalf("insert multi-parent tender links: %v", err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO vessel_tender_links (tenant_id, parent_vessel_id, tender_vessel_id)
		VALUES ($1, $2, $3)`, tidA, parent1, tender1); err == nil {
		t.Fatal("expected duplicate active pair error")
	}

	// Same pair in another town succeeds; ending a link allows creating a new active link for the same pair.
	if _, err := superPool.Exec(ctx, `
		INSERT INTO vessel_tender_links (tenant_id, parent_vessel_id, tender_vessel_id)
		VALUES ($1, $2, $3)`, tidB, parent1, tender1); err != nil {
		t.Fatalf("same pair in tenant B should succeed: %v", err)
	}
	if _, err := superPool.Exec(ctx, `
		UPDATE vessel_tender_links SET end_at = now()
		WHERE tenant_id = $1 AND parent_vessel_id = $2 AND tender_vessel_id = $3 AND end_at IS NULL`,
		tidA, parent1, tender1); err != nil {
		t.Fatalf("end link in tenant A: %v", err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO vessel_tender_links (tenant_id, parent_vessel_id, tender_vessel_id, source_kind)
		VALUES ($1, $2, $3, 'staff_entry')`, tidA, parent1, tender1); err != nil {
		t.Fatalf("re-link after ending should succeed: %v", err)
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

	var linkA uuid.UUID
	withTenant(tidA, func(tx pgx.Tx) error {
		var count int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM vessel_tender_links`).Scan(&count); err != nil {
			return err
		}
		if count != 3 {
			t.Fatalf("tenant A saw %d rows, want 3", count)
		}
		return tx.QueryRow(ctx, `
			SELECT id FROM vessel_tender_links WHERE parent_vessel_id = $1 AND end_at IS NULL`, parent1).Scan(&linkA)
	})

	withTenant(tidB, func(tx pgx.Tx) error {
		var count int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM vessel_tender_links`).Scan(&count); err != nil {
			return err
		}
		if count != 1 {
			t.Fatalf("tenant B saw %d rows, want 1", count)
		}
		tag, err := tx.Exec(ctx, `UPDATE vessel_tender_links SET end_at = now() WHERE id = $1`, linkA)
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
		INSERT INTO vessel_tender_links (tenant_id, parent_vessel_id, tender_vessel_id)
		VALUES ($1, $2, $3)`, tidA, parent2, tender1); err == nil {
		t.Fatal("expected RLS WITH CHECK error inserting for tenant A from tenant B session")
	}
	_ = txFail.Rollback(ctx)

	// Down rollback drops vessel_tender_links while preserving vessels rows.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("migrate 0151 down: %v", err)
	}
	var exists bool
	if err := superPool.QueryRow(ctx, `SELECT to_regclass('public.vessel_tender_links') IS NOT NULL`).Scan(&exists); err != nil {
		t.Fatalf("check regclass: %v", err)
	}
	if exists {
		t.Fatal("vessel_tender_links still exists after down migration")
	}
	var vesselCount int
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM vessels WHERE id IN ($1, $2, $3)`, parent1, parent2, tender1).Scan(&vesselCount); err != nil || vesselCount != 3 {
		t.Fatalf("vessels altered after 0151 down: count=%d err=%v", vesselCount, err)
	}

	// Re-apply 0151 cleanly.
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0151 up: %v", err)
	}
}
