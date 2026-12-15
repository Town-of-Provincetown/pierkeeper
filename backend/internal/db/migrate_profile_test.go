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

// TestMigration0038ApplicantProfile proves migration 0038 creates profile_fields (RLS
// forced), adds users.profile_values + permits.conditional with the right defaults,
// backfills the 4 built-in profile fields for an EXISTING tenant, and round-trips
// (up -> down -> up).
func TestMigration0038ApplicantProfile(t *testing.T) {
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

	// Up to 0037 — the tenant predates the applicant-profile feature.
	if err := m.Migrate(37); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 37: %v", err)
	}

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	var tid string
	if err := superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug, name, primary_color, logo_url) VALUES ('mig38test','Mig38','#000000','') RETURNING id`).Scan(&tid); err != nil {
		t.Fatalf("insert tenant: %v", err)
	}

	// Step up to 0038.
	if err := m.Steps(1); err != nil {
		t.Fatalf("step up 0038: %v", err)
	}

	// profile_fields exists with RLS forced.
	if !tableExists(ctx, t, superPool, "profile_fields") {
		t.Fatalf("after 0038 up, profile_fields does not exist")
	}
	var enabled, forced bool
	if err := superPool.QueryRow(ctx,
		`SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE relname='profile_fields'`).Scan(&enabled, &forced); err != nil {
		t.Fatalf("read profile_fields RLS flags: %v", err)
	}
	if !enabled || !forced {
		t.Fatalf("profile_fields RLS: enabled=%v forced=%v, want both true", enabled, forced)
	}

	// users.profile_values + permits.conditional exist with the right defaults.
	assertColumnDefault(ctx, t, superPool, "users", "profile_values", "'{}'::jsonb")
	assertColumnDefault(ctx, t, superPool, "permits", "conditional", "false")

	// The backfill seeded the 4 built-ins for the existing tenant.
	var n int
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM profile_fields WHERE tenant_id=$1 AND built_in`, tid).Scan(&n); err != nil {
		t.Fatalf("count profile_fields: %v", err)
	}
	if n != 4 {
		t.Fatalf("after 0038 up, tenant has %d built-in profile fields, want 4", n)
	}
	// Spot-check the two address fields seeded.
	var addrCount int
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM profile_fields WHERE tenant_id=$1 AND field_type='address'`, tid).Scan(&addrCount); err != nil {
		t.Fatalf("count address fields: %v", err)
	}
	if addrCount != 2 {
		t.Fatalf("want 2 address profile fields (mailing/seasonal), got %d", addrCount)
	}

	// Down 0038: profile_fields gone, the two columns gone.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0038: %v", err)
	}
	if tableExists(ctx, t, superPool, "profile_fields") {
		t.Fatalf("after 0038 down, profile_fields still exists")
	}
	if columnExists(ctx, t, superPool, "users", "profile_values") {
		t.Fatalf("after 0038 down, users.profile_values still exists")
	}
	if columnExists(ctx, t, superPool, "permits", "conditional") {
		t.Fatalf("after 0038 down, permits.conditional still exists")
	}

	// Re-apply 0038 — clean round-trip; backfill seeds 4 again.
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0038: %v", err)
	}
	if !tableExists(ctx, t, superPool, "profile_fields") {
		t.Fatalf("after re-applying 0038, profile_fields does not exist")
	}
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM profile_fields WHERE tenant_id=$1 AND built_in`, tid).Scan(&n); err != nil {
		t.Fatalf("recount profile_fields: %v", err)
	}
	if n != 4 {
		t.Fatalf("after re-applying 0038, tenant has %d built-in profile fields, want 4", n)
	}
}

func columnExists(ctx context.Context, t *testing.T, pool *pgxpool.Pool, table, col string) bool {
	t.Helper()
	var exists bool
	if err := pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema='public' AND table_name=$1 AND column_name=$2)`,
		table, col).Scan(&exists); err != nil {
		t.Fatalf("check column %s.%s: %v", table, col, err)
	}
	return exists
}

func assertColumnDefault(ctx context.Context, t *testing.T, pool *pgxpool.Pool, table, col, wantDefault string) {
	t.Helper()
	var def *string
	if err := pool.QueryRow(ctx,
		`SELECT column_default FROM information_schema.columns WHERE table_schema='public' AND table_name=$1 AND column_name=$2`,
		table, col).Scan(&def); err != nil {
		t.Fatalf("read default for %s.%s: %v", table, col, err)
	}
	if def == nil || *def != wantDefault {
		got := "<nil>"
		if def != nil {
			got = *def
		}
		t.Fatalf("%s.%s default = %q, want %q", table, col, got, wantDefault)
	}
}
