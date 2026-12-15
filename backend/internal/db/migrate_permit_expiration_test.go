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

// TestMigration0041PermitExpiration proves migration 0041 adds the four permit_types
// expiration/renewal columns (NOT NULL with sane defaults) and round-trips cleanly
// (up -> down -> up).
func TestMigration0041PermitExpiration(t *testing.T) {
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

	// Up to 0040 — the columns predate 0041.
	if err := m.Migrate(40); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 40: %v", err)
	}

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	cols := []string{"expiration_mode", "expiration_interval_months", "renewable", "renewal_grace_days"}
	for _, c := range cols {
		if columnExists(ctx, t, superPool, "permit_types", c) {
			t.Fatalf("before 0041, permit_types.%s already exists", c)
		}
	}

	// Step up to 0041.
	if err := m.Steps(1); err != nil {
		t.Fatalf("step up 0041: %v", err)
	}
	for _, c := range cols {
		if !columnExists(ctx, t, superPool, "permit_types", c) {
			t.Fatalf("after 0041 up, permit_types.%s does not exist", c)
		}
		var nullable string
		if err := superPool.QueryRow(ctx,
			`SELECT is_nullable FROM information_schema.columns WHERE table_schema='public' AND table_name='permit_types' AND column_name=$1`, c).Scan(&nullable); err != nil {
			t.Fatalf("read is_nullable %s: %v", c, err)
		}
		if nullable != "NO" {
			t.Fatalf("%s is_nullable=%q, want NO", c, nullable)
		}
	}

	// Defaults: expiration_mode='billing_period' (unchanged behavior), interval 0, renewable
	// false, grace 0.
	defaults := map[string]string{
		"expiration_mode":            "'billing_period'::text",
		"expiration_interval_months": "0",
		"renewable":                  "false",
		"renewal_grace_days":         "0",
	}
	for c, want := range defaults {
		var def *string
		if err := superPool.QueryRow(ctx,
			`SELECT column_default FROM information_schema.columns WHERE table_schema='public' AND table_name='permit_types' AND column_name=$1`, c).Scan(&def); err != nil {
			t.Fatalf("read column_default %s: %v", c, err)
		}
		if def == nil || *def != want {
			t.Fatalf("%s default=%v, want %q", c, def, want)
		}
	}

	// Down 0041: columns gone.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0041: %v", err)
	}
	for _, c := range cols {
		if columnExists(ctx, t, superPool, "permit_types", c) {
			t.Fatalf("after 0041 down, permit_types.%s still exists", c)
		}
	}

	// Re-apply 0041 — clean round-trip.
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0041: %v", err)
	}
	for _, c := range cols {
		if !columnExists(ctx, t, superPool, "permit_types", c) {
			t.Fatalf("after re-applying 0041, permit_types.%s does not exist", c)
		}
	}
}
