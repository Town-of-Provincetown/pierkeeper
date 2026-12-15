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

// TestMigration0039ApplicationNumber proves migration 0039 adds permit_applications.application_number
// (NOT NULL, with the per-tenant unique constraint) and round-trips cleanly (up -> down -> up).
func TestMigration0039ApplicationNumber(t *testing.T) {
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

	// Up to 0038 — the column predates 0039.
	if err := m.Migrate(38); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 38: %v", err)
	}

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	if columnExists(ctx, t, superPool, "permit_applications", "application_number") {
		t.Fatalf("before 0039, permit_applications.application_number already exists")
	}

	// Step up to 0039.
	if err := m.Steps(1); err != nil {
		t.Fatalf("step up 0039: %v", err)
	}
	if !columnExists(ctx, t, superPool, "permit_applications", "application_number") {
		t.Fatalf("after 0039 up, permit_applications.application_number does not exist")
	}
	// NOT NULL.
	var nullable string
	if err := superPool.QueryRow(ctx,
		`SELECT is_nullable FROM information_schema.columns WHERE table_schema='public' AND table_name='permit_applications' AND column_name='application_number'`).Scan(&nullable); err != nil {
		t.Fatalf("read is_nullable: %v", err)
	}
	if nullable != "NO" {
		t.Fatalf("application_number is_nullable=%q, want NO", nullable)
	}
	// The per-tenant unique constraint exists.
	var hasConstraint bool
	if err := superPool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_constraint WHERE conname='permit_applications_tenant_number_key')`).Scan(&hasConstraint); err != nil {
		t.Fatalf("check constraint: %v", err)
	}
	if !hasConstraint {
		t.Fatalf("after 0039 up, permit_applications_tenant_number_key constraint missing")
	}

	// Down 0039: column gone (constraint goes with it).
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0039: %v", err)
	}
	if columnExists(ctx, t, superPool, "permit_applications", "application_number") {
		t.Fatalf("after 0039 down, permit_applications.application_number still exists")
	}

	// Re-apply 0039 — clean round-trip.
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0039: %v", err)
	}
	if !columnExists(ctx, t, superPool, "permit_applications", "application_number") {
		t.Fatalf("after re-applying 0039, permit_applications.application_number does not exist")
	}
}
