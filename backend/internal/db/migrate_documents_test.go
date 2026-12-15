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

// TestMigration0059And0060 proves migration 0059 adds the documents table and 0060 unifies the
// field requirement model (adds `requirement`/`config` to the three *_fields tables + a vessel
// `required_commercial_only`, dropping permit_type_fields.required), and that both round-trip
// (up → down → up).
func TestMigration0059And0060(t *testing.T) {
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

	// Up to 0058 — documents + the requirement unify come next.
	if err := m.Migrate(58); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 58: %v", err)
	}

	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	defer pool.Close()

	tableExists := func(name string) bool {
		var ok bool
		if e := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema='public' AND table_name=$1)`, name).Scan(&ok); e != nil {
			t.Fatalf("table check %s: %v", name, e)
		}
		return ok
	}

	if tableExists("documents") {
		t.Fatal("documents table exists before 0059")
	}
	if !columnExists(ctx, t, pool, "permit_type_fields", "required") {
		t.Fatal("permit_type_fields.required should exist before 0060")
	}

	// Step up through 0059 + 0060.
	if err := m.Steps(2); err != nil {
		t.Fatalf("step up 0059+0060: %v", err)
	}
	// 0059: documents table + finalized_at.
	if !tableExists("documents") {
		t.Fatal("documents table missing after 0059")
	}
	if !columnExists(ctx, t, pool, "documents", "finalized_at") {
		t.Fatal("documents.finalized_at missing")
	}
	// 0060: the three field tables now carry requirement + config; vessel carries the modifier;
	// permit dropped `required`.
	if columnExists(ctx, t, pool, "permit_type_fields", "required") {
		t.Fatal("permit_type_fields.required should be dropped by 0060")
	}
	for _, tbl := range []string{"permit_type_fields", "vessel_type_fields", "profile_fields"} {
		if !columnExists(ctx, t, pool, tbl, "requirement") {
			t.Fatalf("%s.requirement missing after 0060", tbl)
		}
		if !columnExists(ctx, t, pool, tbl, "config") {
			t.Fatalf("%s.config missing after 0060", tbl)
		}
	}
	if !columnExists(ctx, t, pool, "vessel_type_fields", "required_commercial_only") {
		t.Fatal("vessel_type_fields.required_commercial_only missing after 0060")
	}

	// Down 0060 + 0059.
	if err := m.Steps(-2); err != nil {
		t.Fatalf("step down 0060+0059: %v", err)
	}
	if tableExists("documents") {
		t.Fatal("documents table still exists after 0059 down")
	}
	if !columnExists(ctx, t, pool, "permit_type_fields", "required") {
		t.Fatal("permit_type_fields.required should be restored after 0060 down")
	}
	if columnExists(ctx, t, pool, "vessel_type_fields", "required_commercial_only") {
		t.Fatal("vessel_type_fields.required_commercial_only should be dropped after 0060 down")
	}

	// Re-apply — clean round-trip.
	if err := m.Steps(2); err != nil {
		t.Fatalf("re-apply 0059+0060: %v", err)
	}
	if !tableExists("documents") || columnExists(ctx, t, pool, "permit_type_fields", "required") {
		t.Fatal("re-apply did not restore the 0059/0060 state")
	}
}
