package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0167TwoFactorPolicy checks the two policy columns of migration 0167: both are off
// for an existing town, and down and re-up work.
func TestMigration0167TwoFactorPolicy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	if err := m.Migrate(166); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 166: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer pool.Close()
	if _, err := pool.Exec(ctx, `INSERT INTO tenants (slug, name) VALUES ('tf-0167', 'TF 0167')`); err != nil {
		t.Fatal(err)
	}

	if err := m.Migrate(167); err != nil {
		t.Fatalf("migrate 0167 up: %v", err)
	}
	var employees, customers bool
	if err := pool.QueryRow(ctx, `SELECT two_factor_employees, two_factor_customers FROM tenants WHERE slug = 'tf-0167'`).Scan(&employees, &customers); err != nil {
		t.Fatal(err)
	}
	if employees || customers {
		t.Fatalf("an existing town has a policy: employees %v, customers %v", employees, customers)
	}
	if _, err := pool.Exec(ctx, `UPDATE tenants SET two_factor_employees = NULL WHERE slug = 'tf-0167'`); err == nil {
		t.Fatal("a policy of NULL was saved")
	}

	if err := m.Migrate(166); err != nil {
		t.Fatalf("migrate 0167 down: %v", err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_name = 'tenants' AND column_name LIKE 'two_factor_%'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("%d policy columns are left after down", n)
	}
	if err := m.Migrate(167); err != nil {
		t.Fatalf("migrate 0167 up again: %v", err)
	}
}
