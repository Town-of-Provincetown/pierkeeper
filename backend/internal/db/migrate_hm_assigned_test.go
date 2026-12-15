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

// TestMigration0040HMAssignedFields proves migration 0040 adds permit_type_fields.hm_assigned
// (NOT NULL, default false) and round-trips cleanly (up -> down -> up).
func TestMigration0040HMAssignedFields(t *testing.T) {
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

	// Up to 0039 — the column predates 0040.
	if err := m.Migrate(39); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 39: %v", err)
	}

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	if columnExists(ctx, t, superPool, "permit_type_fields", "hm_assigned") {
		t.Fatalf("before 0040, permit_type_fields.hm_assigned already exists")
	}

	// Step up to 0040.
	if err := m.Steps(1); err != nil {
		t.Fatalf("step up 0040: %v", err)
	}
	if !columnExists(ctx, t, superPool, "permit_type_fields", "hm_assigned") {
		t.Fatalf("after 0040 up, permit_type_fields.hm_assigned does not exist")
	}
	// NOT NULL.
	var nullable string
	if err := superPool.QueryRow(ctx,
		`SELECT is_nullable FROM information_schema.columns WHERE table_schema='public' AND table_name='permit_type_fields' AND column_name='hm_assigned'`).Scan(&nullable); err != nil {
		t.Fatalf("read is_nullable: %v", err)
	}
	if nullable != "NO" {
		t.Fatalf("hm_assigned is_nullable=%q, want NO", nullable)
	}
	// Default false.
	var def *string
	if err := superPool.QueryRow(ctx,
		`SELECT column_default FROM information_schema.columns WHERE table_schema='public' AND table_name='permit_type_fields' AND column_name='hm_assigned'`).Scan(&def); err != nil {
		t.Fatalf("read column_default: %v", err)
	}
	if def == nil || *def != "false" {
		t.Fatalf("hm_assigned default=%v, want false", def)
	}

	// Down 0040: column gone.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0040: %v", err)
	}
	if columnExists(ctx, t, superPool, "permit_type_fields", "hm_assigned") {
		t.Fatalf("after 0040 down, permit_type_fields.hm_assigned still exists")
	}

	// Re-apply 0040 — clean round-trip.
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0040: %v", err)
	}
	if !columnExists(ctx, t, superPool, "permit_type_fields", "hm_assigned") {
		t.Fatalf("after re-applying 0040, permit_type_fields.hm_assigned does not exist")
	}
}
