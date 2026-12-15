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

// TestMigration0042ExpirationStatuses proves migration 0042: the widened moorings status CHECK
// accepts the new expiration statuses, permit_applications.offered_mooring_id is present, and
// the down narrows safely (rewriting new-status moorings to 'inactive' before re-adding the old
// CHECK) with a clean up -> down -> up round-trip.
func TestMigration0042ExpirationStatuses(t *testing.T) {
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

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	// Up to 0041 — before 0042, the new statuses must be rejected and the column absent.
	if err := m.Migrate(41); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 41: %v", err)
	}
	if columnExists(ctx, t, superPool, "permit_applications", "offered_mooring_id") {
		t.Fatalf("before 0042, offered_mooring_id already exists")
	}

	var tid string
	if err := superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug,name) VALUES ('exp','Exp') RETURNING id`).Scan(&tid); err != nil {
		t.Fatalf("insert tenant: %v", err)
	}
	insertMooring := func(status string) error {
		_, e := superPool.Exec(ctx,
			`INSERT INTO moorings (tenant_id, geom, status)
			 VALUES ($1, ST_SetSRID(ST_MakePoint(-70.18,41.05),4326), $2)`, tid, status)
		return e
	}
	// Before 0042: 'expired' is rejected by the old CHECK.
	if err := insertMooring("expired"); err == nil {
		t.Fatalf("before 0042, expected 'expired' status to be rejected by the CHECK")
	}

	// Step up to 0042.
	if err := m.Steps(1); err != nil {
		t.Fatalf("step up 0042: %v", err)
	}
	if !columnExists(ctx, t, superPool, "permit_applications", "offered_mooring_id") {
		t.Fatalf("after 0042 up, offered_mooring_id does not exist")
	}
	// All four new statuses are now accepted.
	for _, st := range []string{"expired_reserved", "expired", "removed", "derelict"} {
		if err := insertMooring(st); err != nil {
			t.Fatalf("after 0042, status %q should be accepted: %v", st, err)
		}
	}

	// Down 0042: the new-status rows are rewritten to 'inactive' (so the old CHECK is
	// satisfiable), the column is dropped, and the narrow CHECK is restored.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0042: %v", err)
	}
	if columnExists(ctx, t, superPool, "permit_applications", "offered_mooring_id") {
		t.Fatalf("after 0042 down, offered_mooring_id still exists")
	}
	var nNew int
	if err := superPool.QueryRow(ctx,
		`SELECT count(*) FROM moorings WHERE status IN ('expired_reserved','expired','removed','derelict')`).Scan(&nNew); err != nil {
		t.Fatalf("count new-status moorings: %v", err)
	}
	if nNew != 0 {
		t.Fatalf("after 0042 down, %d moorings still carry a new status (should be rewritten to inactive)", nNew)
	}
	if err := insertMooring("expired"); err == nil {
		t.Fatalf("after 0042 down, 'expired' should be rejected by the narrowed CHECK")
	}

	// Re-apply 0042 — clean round-trip.
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0042: %v", err)
	}
	if !columnExists(ctx, t, superPool, "permit_applications", "offered_mooring_id") {
		t.Fatalf("after re-applying 0042, offered_mooring_id does not exist")
	}
	if err := insertMooring("derelict"); err != nil {
		t.Fatalf("after re-applying 0042, 'derelict' should be accepted: %v", err)
	}
}
