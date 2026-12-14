package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/arelenglish/harbor_master/backend/internal/testutil"
)

// TestMigration0168MooringSwingDepth verifies that migration 0168 adds
// shallowest_swing_depth_m with a non-negative check, and rolls back cleanly.
func TestMigration0168MooringSwingDepth(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	if err := m.Migrate(167); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 167: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer pool.Close()

	var tid string
	if err := pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('m-0168', 'M 0168') RETURNING id`).Scan(&tid); err != nil {
		t.Fatal(err)
	}

	if err := m.Migrate(168); err != nil {
		t.Fatalf("migrate 0168 up: %v", err)
	}

	// Valid non-negative value succeeds; negative value fails the CHECK constraint.
	if _, err := pool.Exec(ctx, `
		INSERT INTO moorings (tenant_id, geom, status, label, shallowest_swing_depth_m)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 'available', 'M-1', 3.5)
	`, tid); err != nil {
		t.Fatalf("insert valid shallowest_swing_depth_m: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO moorings (tenant_id, geom, status, label, shallowest_swing_depth_m)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.181, 42.05), 4326), 'available', 'M-2', -0.5)
	`, tid); err == nil {
		t.Fatal("negative shallowest_swing_depth_m was allowed")
	}

	if err := m.Migrate(167); err != nil {
		t.Fatalf("migrate 0168 down: %v", err)
	}
	var n int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM information_schema.columns
		WHERE table_name = 'moorings' AND column_name = 'shallowest_swing_depth_m'
	`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("shallowest_swing_depth_m column still exists after down (%d)", n)
	}

	if err := m.Migrate(168); err != nil {
		t.Fatalf("migrate 0168 up again: %v", err)
	}
}
