package db_test

import (
	"context"
	"database/sql"
	"math"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	migpg "github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/Town-of-Provincetown/pierkeeper/backend/migrations"
)

// TestMigration0034BackfillsMooringRadii proves migration 0034's backfill step actually runs
// against real PostGIS data. We migrate to 0033 (before 0034), seed — via the superuser pool
// (RLS bypassed) — a tenant with a harbor_settings row and three moorings exercising the WHERE
// clauses, then apply 0034 (which runs the per-tenant DO block). We assert:
//   - an assigned mooring with a snapshotted LOA + NULL radius is backfilled to
//     LOA_m + allowance (the load-bearing formula);
//   - an assigned mooring with NULL LOA stays NULL (renders at the tenant default);
//   - an assigned mooring that ALREADY has a radius is left untouched (idempotent guard).
//
// We seed the rows AFTER stepping to 0033 but BEFORE applying 0034, so the migration's DO
// block (which runs during the 0033→0034 step) genuinely sees and updates them — this exercises
// the real backfill SQL, not a hand-rerun copy.
//
// NOTE on the allowance value: 0034 ADDs mooring_swing_allowance_m with DEFAULT 5 in the SAME
// migration as the backfill, so the ALTER stamps every pre-existing harbor_settings row at 5
// BEFORE the DO block reads it. The backfill therefore always observes the default 5 at migration
// time (a non-default allowance is impossible to configure before the column exists) — this is a
// one-time, at-default backfill by design; the HM-configured allowance only affects radii computed
// later (apply/grant). Hence the expected value below uses allowance = 5.
func TestMigration0034BackfillsMooringRadii(t *testing.T) {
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

	// Apply everything up to (and including) 0033 — moorings + harbor_settings exist, but
	// 0034 (the swing-allowance column + backfill) has not run yet.
	if err := m.Migrate(33); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 33: %v", err)
	}

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	var tid uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug,name) VALUES ('swing','Swing') RETURNING id`).Scan(&tid); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	// A harbor_settings row (no allowance column yet — it's added by 0034). After 0034's ALTER
	// stamps it with DEFAULT 5, the backfill DO block reads MAX(...) = 5 for this tenant.
	const allowance = 5.0
	if _, err := superPool.Exec(ctx,
		`INSERT INTO harbor_settings (tenant_id) VALUES ($1)`, tid); err != nil {
		t.Fatalf("seed harbor_settings: %v", err)
	}

	// Assigned, LOA=40, NULL radius → must be backfilled to 40*0.3048 + 5.
	const loaFt = 40.0
	var backfillID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO moorings (tenant_id, geom, status, vessel_loa_ft, reserved_radius_m)
		 VALUES ($1, ST_SetSRID(ST_MakePoint(-70.18,41.05),4326), 'assigned', $2, NULL)
		 RETURNING id`, tid, loaFt).Scan(&backfillID); err != nil {
		t.Fatalf("seed backfill mooring: %v", err)
	}
	// Assigned, NULL LOA → must stay NULL.
	var nullLoaID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO moorings (tenant_id, geom, status, vessel_loa_ft, reserved_radius_m)
		 VALUES ($1, ST_SetSRID(ST_MakePoint(-70.19,41.06),4326), 'assigned', NULL, NULL)
		 RETURNING id`, tid).Scan(&nullLoaID); err != nil {
		t.Fatalf("seed null-loa mooring: %v", err)
	}
	// Assigned, LOA=40, but radius ALREADY set (99) → must be left untouched (idempotency guard).
	const existingRadius = 99.0
	var existingID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO moorings (tenant_id, geom, status, vessel_loa_ft, reserved_radius_m)
		 VALUES ($1, ST_SetSRID(ST_MakePoint(-70.20,41.07),4326), 'assigned', $2, $3)
		 RETURNING id`, tid, loaFt, existingRadius).Scan(&existingID); err != nil {
		t.Fatalf("seed existing-radius mooring: %v", err)
	}

	// Now apply 0034 — adds the column(s) and runs the per-tenant backfill DO block.
	if err := m.Migrate(34); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 34: %v", err)
	}

	// The load-bearing formula: R = LOA_m + allowance = 40*0.3048 + 7.
	want := loaFt*0.3048 + allowance
	var gotRadius sql.NullFloat64
	if err := superPool.QueryRow(ctx,
		`SELECT reserved_radius_m FROM moorings WHERE id=$1`, backfillID).Scan(&gotRadius); err != nil {
		t.Fatalf("read backfilled radius: %v", err)
	}
	if !gotRadius.Valid {
		t.Fatalf("backfilled mooring radius is NULL, want %v", want)
	}
	if math.Abs(gotRadius.Float64-want) > 1e-6 {
		t.Fatalf("backfilled radius = %v, want %v", gotRadius.Float64, want)
	}

	// NULL-LOA mooring stays NULL.
	var nullRadius sql.NullFloat64
	if err := superPool.QueryRow(ctx,
		`SELECT reserved_radius_m FROM moorings WHERE id=$1`, nullLoaID).Scan(&nullRadius); err != nil {
		t.Fatalf("read null-loa radius: %v", err)
	}
	if nullRadius.Valid {
		t.Fatalf("null-loa mooring radius = %v, want NULL", nullRadius.Float64)
	}

	// Already-set radius is left untouched.
	var keptRadius sql.NullFloat64
	if err := superPool.QueryRow(ctx,
		`SELECT reserved_radius_m FROM moorings WHERE id=$1`, existingID).Scan(&keptRadius); err != nil {
		t.Fatalf("read existing radius: %v", err)
	}
	if !keptRadius.Valid || math.Abs(keptRadius.Float64-existingRadius) > 1e-6 {
		t.Fatalf("existing-radius mooring = %v (valid=%v), want %v untouched", keptRadius.Float64, keptRadius.Valid, existingRadius)
	}

	// Schema assertions: the new column exists with the right default, and vessel_id is nullable.
	var defaultExpr sql.NullString
	if err := superPool.QueryRow(ctx,
		`SELECT column_default FROM information_schema.columns
		 WHERE table_name='harbor_settings' AND column_name='mooring_swing_allowance_m'`).Scan(&defaultExpr); err != nil {
		t.Fatalf("read swing-allowance column default: %v", err)
	}
	if !defaultExpr.Valid || defaultExpr.String == "" {
		t.Fatal("mooring_swing_allowance_m has no default; expected 5")
	}
	var nullable string
	if err := superPool.QueryRow(ctx,
		`SELECT is_nullable FROM information_schema.columns
		 WHERE table_name='permit_applications' AND column_name='vessel_id'`).Scan(&nullable); err != nil {
		t.Fatalf("read permit_applications.vessel_id nullability: %v", err)
	}
	if nullable != "YES" {
		t.Fatalf("permit_applications.vessel_id is_nullable = %q, want YES", nullable)
	}
}

// TestMigration0034DownIsReversible proves migration 0034 round-trips. After applying all
// migrations we step 0034 DOWN (dropping vessel_id + mooring_swing_allowance_m) asserting both
// columns are gone, then re-apply 0034 asserting they're back.
func TestMigration0034DownIsReversible(t *testing.T) {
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

	// Up to 0034 (the latest).
	if err := m.Migrate(34); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 34: %v", err)
	}

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	columnExists := func(table, column string) bool {
		var exists bool
		if err := superPool.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM information_schema.columns
			 WHERE table_name=$1 AND column_name=$2)`, table, column).Scan(&exists); err != nil {
			t.Fatalf("check %s.%s exists: %v", table, column, err)
		}
		return exists
	}

	if !columnExists("harbor_settings", "mooring_swing_allowance_m") {
		t.Fatal("after 0034 up, harbor_settings.mooring_swing_allowance_m missing")
	}
	if !columnExists("permit_applications", "vessel_id") {
		t.Fatal("after 0034 up, permit_applications.vessel_id missing")
	}

	// Roll back exactly 0034 (drops both columns).
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0034: %v", err)
	}
	if columnExists("harbor_settings", "mooring_swing_allowance_m") {
		t.Fatal("after 0034 down, harbor_settings.mooring_swing_allowance_m still exists")
	}
	if columnExists("permit_applications", "vessel_id") {
		t.Fatal("after 0034 down, permit_applications.vessel_id still exists")
	}

	// Re-apply 0034 to confirm the round-trip is clean.
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0034: %v", err)
	}
	if !columnExists("harbor_settings", "mooring_swing_allowance_m") || !columnExists("permit_applications", "vessel_id") {
		t.Fatal("after re-applying 0034, expected both columns present")
	}
}
