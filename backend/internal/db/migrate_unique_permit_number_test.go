package db_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	migpg "github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/Town-of-Provincetown/pierkeeper/backend/migrations"
)

// TestMigration0058UniquePermitNumber proves migration 0058 adds the partial unique index
// permits_tenant_number_key (UNIQUE, partial on permit_number <> ”) and round-trips cleanly
// (up -> down -> up).
func TestMigration0058UniquePermitNumber(t *testing.T) {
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

	// Up to 0057 — the index predates 0058.
	if err := m.Migrate(57); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 57: %v", err)
	}

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	indexDef := func() (string, bool) {
		var def string
		err := superPool.QueryRow(ctx,
			`SELECT indexdef FROM pg_indexes WHERE indexname='permits_tenant_number_key'`).Scan(&def)
		if err == sql.ErrNoRows || (err != nil && err.Error() == "no rows in result set") {
			return "", false
		}
		if err != nil {
			t.Fatalf("read indexdef: %v", err)
		}
		return def, true
	}

	if _, ok := indexDef(); ok {
		t.Fatalf("before 0058, permits_tenant_number_key already exists")
	}

	// Step up to 0058.
	if err := m.Steps(1); err != nil {
		t.Fatalf("step up 0058: %v", err)
	}
	def, ok := indexDef()
	if !ok {
		t.Fatalf("after 0058 up, permits_tenant_number_key does not exist")
	}
	// It must be UNIQUE and PARTIAL (a WHERE clause excluding blanks).
	for _, want := range []string{"UNIQUE", "WHERE", "permit_number"} {
		if !strings.Contains(def, want) {
			t.Fatalf("index def is missing %q; not a unique partial index on permit_number: %q", want, def)
		}
	}

	// Down 0058: index gone.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0058: %v", err)
	}
	if _, ok := indexDef(); ok {
		t.Fatalf("after 0058 down, permits_tenant_number_key still exists")
	}

	// Re-apply 0058 — clean round-trip.
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0058: %v", err)
	}
	if _, ok := indexDef(); !ok {
		t.Fatalf("after re-applying 0058, permits_tenant_number_key does not exist")
	}
}
