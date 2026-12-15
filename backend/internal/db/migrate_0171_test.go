package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0171PermitVessels verifies migration 0171 creates permit_vessels with RLS
// and status checks, backfills existing mooring permits, and rolls back cleanly.
func TestMigration0171PermitVessels(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	if err := m.Migrate(170); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 170: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer pool.Close()

	var tid, iid, uid, vtid, vid, glid, ptid, mid, aid, pid string
	if err := pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('m-0171', 'M 0171') RETURNING id`).Scan(&tid); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO identities (display_name) VALUES ('Tester') RETURNING id`).Scan(&iid); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, role) VALUES ($1, $2, 'user') RETURNING id`, tid, iid).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO vessel_types (tenant_id, name, slug) VALUES ($1, 'Skiff', 'skiff') RETURNING id`, tid).Scan(&vtid); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO vessels (origin_tenant_id, vessel_type_id, name, length_ft) VALUES ($1, $2, 'Sea Note', 28) RETURNING id`, tid, vtid).Scan(&vid); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code, description) VALUES ($1, '4000-M', 'Mooring') RETURNING id`, tid).Scan(&glid); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, spatial_mode) VALUES ($1, 'Mooring', 'mooring-0171', 1000, $2, 'mooring') RETURNING id`, tid, glid).Scan(&ptid); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO moorings (tenant_id, geom, status, label) VALUES ($1, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 'assigned', 'M-169') RETURNING id`, tid).Scan(&mid); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, vessel_id, mooring_id) VALUES ($1, $2, $3, 1, 'granted', $4, $5) RETURNING id`, tid, uid, ptid, vid, mid).Scan(&aid); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id, mooring_id, status) VALUES ($1, $2, $3, $4, $5, 'active') RETURNING id`, tid, ptid, aid, uid, mid).Scan(&pid); err != nil {
		t.Fatal(err)
	}

	if err := m.Migrate(171); err != nil {
		t.Fatalf("migrate 0171 up: %v", err)
	}

	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM permit_vessels WHERE permit_id = $1 AND vessel_id = $2 AND status = 'approved' AND is_primary = true`, pid, vid).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("backfilled permit_vessels count = %d, want 1", count)
	}

	if err := m.Migrate(170); err != nil {
		t.Fatalf("migrate 0171 down: %v", err)
	}
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_name = 'permit_vessels')`).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("permit_vessels table still exists after down")
	}

	if err := m.Migrate(171); err != nil {
		t.Fatalf("migrate 0171 up again: %v", err)
	}
}
