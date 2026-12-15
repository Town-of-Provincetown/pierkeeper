package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0172MooringFieldWaitlists verifies that migration 0172 adds waitlist_open to
// mooring_fields, allows kind='field_waitlist', creates idx_permit_applications_field_waitlist,
// and rolls back cleanly.
func TestMigration0172MooringFieldWaitlists(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	if err := m.Migrate(171); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 171: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer pool.Close()

	var tid, iid, uid, glid, ptid, mfid string
	if err := pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('m-0172', 'M 0172') RETURNING id`).Scan(&tid); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO identities (display_name) VALUES ('Field Waiter') RETURNING id`).Scan(&iid); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, role) VALUES ($1, $2, 'user') RETURNING id`, tid, iid).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code, description) VALUES ($1, '4000-M', 'Mooring') RETURNING id`, tid).Scan(&glid); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, spatial_mode) VALUES ($1, 'Mooring', 'mooring-0172', 1000, $2, 'mooring') RETURNING id`, tid, glid).Scan(&ptid); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO mooring_fields (tenant_id, name, geom)
		VALUES ($1, 'Field North', ST_GeomFromText('POLYGON((-70.19 42.04,-70.17 42.04,-70.17 42.06,-70.19 42.06,-70.19 42.04))', 4326))
		RETURNING id
	`, tid).Scan(&mfid); err != nil {
		t.Fatal(err)
	}

	if err := m.Migrate(172); err != nil {
		t.Fatalf("migrate 0172 up: %v", err)
	}

	var wlOpen bool
	if err := pool.QueryRow(ctx, `SELECT waitlist_open FROM mooring_fields WHERE id = $1`, mfid).Scan(&wlOpen); err != nil {
		t.Fatal(err)
	}
	if wlOpen {
		t.Fatal("waitlist_open should default to false")
	}
	if _, err := pool.Exec(ctx, `UPDATE mooring_fields SET waitlist_open = true WHERE id = $1`, mfid); err != nil {
		t.Fatal(err)
	}

	var aid string
	if err := pool.QueryRow(ctx, `
		INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, kind, status, mooring_field_id)
		VALUES ($1, $2, $3, 1, 'field_waitlist', 'waitlisted', $4)
		RETURNING id
	`, tid, uid, ptid, mfid).Scan(&aid); err != nil {
		t.Fatalf("insert field_waitlist application: %v", err)
	}

	if _, err := pool.Exec(ctx, `
		INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, kind, status)
		VALUES ($1, $2, $3, 2, 'bogus', 'submitted')
	`, tid, uid, ptid); err == nil {
		t.Fatal("invalid kind 'bogus' was allowed")
	}

	var idxCount int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM pg_indexes
		WHERE schemaname = 'public' AND indexname = 'idx_permit_applications_field_waitlist'
	`).Scan(&idxCount); err != nil {
		t.Fatal(err)
	}
	if idxCount != 1 {
		t.Fatalf("idx_permit_applications_field_waitlist count = %d, want 1", idxCount)
	}

	if err := m.Migrate(171); err != nil {
		t.Fatalf("migrate 0172 down: %v", err)
	}

	var colCount int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM information_schema.columns
		WHERE table_name = 'mooring_fields' AND column_name = 'waitlist_open'
	`).Scan(&colCount); err != nil {
		t.Fatal(err)
	}
	if colCount != 0 {
		t.Fatalf("waitlist_open still exists after down (%d)", colCount)
	}
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM pg_indexes
		WHERE schemaname = 'public' AND indexname = 'idx_permit_applications_field_waitlist'
	`).Scan(&idxCount); err != nil {
		t.Fatal(err)
	}
	if idxCount != 0 {
		t.Fatalf("idx_permit_applications_field_waitlist still exists after down (%d)", idxCount)
	}
	var kindPtr *string
	if err := pool.QueryRow(ctx, `SELECT kind FROM permit_applications WHERE id = $1`, aid).Scan(&kindPtr); err != nil {
		t.Fatal(err)
	}
	if kindPtr != nil {
		t.Fatalf("field_waitlist kind after down = %q, want NULL", *kindPtr)
	}

	if err := m.Migrate(172); err != nil {
		t.Fatalf("migrate 0172 up again: %v", err)
	}
}
