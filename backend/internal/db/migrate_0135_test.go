package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0135MooringStateFields checks up, down, re-up, constraints, legacy backfill,
// and harbor_app CRUD for migration 0135.
func TestMigration0135MooringStateFields(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	if err := m.Migrate(134); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 134: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer pool.Close()

	cols := []string{"physical_state", "use_class", "season", "rated_capacity_ft", "transient_use", "field_values"}
	for _, col := range cols {
		if columnExists(ctx, t, pool, "moorings", col) {
			t.Fatalf("before 0135, moorings.%s should not exist", col)
		}
	}

	var tidA, tidB uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('mig135a', 'Mig135A') RETURNING id`).Scan(&tidA); err != nil {
		t.Fatalf("insert tenant A: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('mig135b', 'Mig135B') RETURNING id`).Scan(&tidB); err != nil {
		t.Fatalf("insert tenant B: %v", err)
	}

	legacyStatuses := []string{"available", "applied_for", "assigned", "inactive", "expired_reserved", "expired", "derelict", "removed"}
	legacyIDs := map[string]uuid.UUID{}
	for _, st := range legacyStatuses {
		var id uuid.UUID
		if err := pool.QueryRow(ctx,
			`INSERT INTO moorings (tenant_id, geom, status, label)
			 VALUES ($1, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), $2, $3)
			 RETURNING id`,
			tidA, st, "LEG-"+st,
		).Scan(&id); err != nil {
			t.Fatalf("insert legacy mooring %s: %v", st, err)
		}
		legacyIDs[st] = id
	}

	if err := m.Steps(1); err != nil {
		t.Fatalf("step up 0135: %v", err)
	}
	for _, col := range cols {
		if !columnExists(ctx, t, pool, "moorings", col) {
			t.Fatalf("after 0135 up, moorings.%s is missing", col)
		}
	}
	assertColumnDefault(ctx, t, pool, "moorings", "physical_state", "'unknown'::text")
	assertColumnDefault(ctx, t, pool, "moorings", "field_values", "'{}'::jsonb")

	// Uncertain legacy statuses remain 'unknown'; only explicitly physical derelict/removed map.
	for _, st := range []string{"available", "applied_for", "assigned", "inactive", "expired_reserved", "expired"} {
		var ps string
		if err := pool.QueryRow(ctx, `SELECT physical_state FROM moorings WHERE id = $1`, legacyIDs[st]).Scan(&ps); err != nil {
			t.Fatalf("query physical_state for %s: %v", st, err)
		}
		if ps != "unknown" {
			t.Fatalf("legacy status %q backfilled physical_state=%q, want 'unknown'", st, ps)
		}
	}
	for _, st := range []string{"derelict", "removed"} {
		var ps string
		if err := pool.QueryRow(ctx, `SELECT physical_state FROM moorings WHERE id = $1`, legacyIDs[st]).Scan(&ps); err != nil {
			t.Fatalf("query physical_state for %s: %v", st, err)
		}
		if ps != st {
			t.Fatalf("legacy status %q backfilled physical_state=%q, want %q", st, ps, st)
		}
	}

	// All 7 physical states succeed.
	for _, ps := range []string{"unknown", "planned", "set_in_service", "out_of_water", "damaged", "derelict", "removed"} {
		if _, err := pool.Exec(ctx,
			`INSERT INTO moorings (tenant_id, geom, status, physical_state, label)
			 VALUES ($1, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 'available', $2, $3)`,
			tidA, ps, "PS-"+ps,
		); err != nil {
			t.Fatalf("valid physical_state %q rejected: %v", ps, err)
		}
	}

	// Constraint checks reject invalid physical_state, negative rated_capacity_ft, and non-object field_values.
	for name, stmt := range map[string]string{
		"bad physical_state": `INSERT INTO moorings (tenant_id, geom, status, physical_state)
			VALUES ($1, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 'available', 'broken')`,
		"blank physical_state": `INSERT INTO moorings (tenant_id, geom, status, physical_state)
			VALUES ($1, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 'available', '')`,
		"negative rated_capacity_ft": `INSERT INTO moorings (tenant_id, geom, status, rated_capacity_ft)
			VALUES ($1, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 'available', -1.50)`,
		"array field_values": `INSERT INTO moorings (tenant_id, geom, status, field_values)
			VALUES ($1, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 'available', '[]'::jsonb)`,
		"scalar field_values": `INSERT INTO moorings (tenant_id, geom, status, field_values)
			VALUES ($1, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 'available', '42'::jsonb)`,
	} {
		if _, err := pool.Exec(ctx, stmt, tidA); err == nil {
			t.Fatalf("expected constraint to reject %s", name)
		}
	}

	// harbor_app CRUD under WithTenantTx + RLS isolation.
	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatalf("app pool: %v", err)
	}
	defer appPool.Close()

	tx, err := appPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin app tx: %v", err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, tidB.String()); err != nil {
		t.Fatalf("set tenant: %v", err)
	}
	var appMooringID uuid.UUID
	if err := tx.QueryRow(ctx,
		`INSERT INTO moorings (tenant_id, geom, status, physical_state, use_class, season, rated_capacity_ft, transient_use, field_values, label)
		 VALUES ($1, ST_SetSRID(ST_MakePoint(-70.19, 42.06), 4326), 'available', 'set_in_service', 'commercial', '2026', 42.50, true, '{"bottom":"sand"}'::jsonb, 'B-1')
		 RETURNING id`,
		tidB,
	).Scan(&appMooringID); err != nil {
		t.Fatalf("harbor_app insert: %v", err)
	}

	var gotState, gotClass, gotSeason, gotFields string
	var gotCap float64
	var gotTransient bool
	if err := tx.QueryRow(ctx,
		`SELECT physical_state, use_class, season, rated_capacity_ft::float8, transient_use, field_values::text
		 FROM moorings WHERE id = $1`,
		appMooringID,
	).Scan(&gotState, &gotClass, &gotSeason, &gotCap, &gotTransient, &gotFields); err != nil {
		t.Fatalf("harbor_app select: %v", err)
	}
	if gotState != "set_in_service" || gotClass != "commercial" || gotSeason != "2026" || gotCap != 42.50 || !gotTransient {
		t.Fatalf("harbor_app select mismatch: state=%q class=%q season=%q cap=%v transient=%v", gotState, gotClass, gotSeason, gotCap, gotTransient)
	}

	if _, err := tx.Exec(ctx,
		`UPDATE moorings SET physical_state = 'out_of_water', rated_capacity_ft = 38.00, field_values = '{"bottom":"mud"}'::jsonb WHERE id = $1`,
		appMooringID,
	); err != nil {
		t.Fatalf("harbor_app update: %v", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM moorings WHERE id = $1`, appMooringID); err != nil {
		t.Fatalf("harbor_app delete: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit app tx: %v", err)
	}

	// Cross-tenant insert under tidB must be rejected by RLS WITH CHECK.
	rlsTx, err := appPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin rls tx: %v", err)
	}
	defer rlsTx.Rollback(ctx)
	if _, err := rlsTx.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, tidB.String()); err != nil {
		t.Fatalf("set rls tenant: %v", err)
	}
	if _, err := rlsTx.Exec(ctx,
		`INSERT INTO moorings (tenant_id, geom, status, physical_state)
		 VALUES ($1, ST_SetSRID(ST_MakePoint(-70.19, 42.06), 4326), 'available', 'planned')`,
		tidA,
	); err == nil {
		t.Fatal("RLS allowed harbor_app to insert mooring for another tenant")
	}
	_ = rlsTx.Rollback(ctx)

	// Down rollback drops all 6 columns.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0135: %v", err)
	}
	for _, col := range cols {
		if columnExists(ctx, t, pool, "moorings", col) {
			t.Fatalf("after 0135 down, moorings.%s still exists", col)
		}
	}

	// Re-apply 0135 restores all 6 columns.
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0135: %v", err)
	}
	for _, col := range cols {
		if !columnExists(ctx, t, pool, "moorings", col) {
			t.Fatalf("after re-applying 0135, moorings.%s is missing", col)
		}
	}
}
