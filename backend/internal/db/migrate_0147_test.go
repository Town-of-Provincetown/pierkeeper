package db_test

import (
	"context"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

func TestMigration0147Patons(t *testing.T) {
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	if err := m.Migrate(146); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 146: %v", err)
	}

	superPool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("superpool: %v", err)
	}
	defer superPool.Close()

	tidA := uuid.New()
	tidB := uuid.New()
	if _, err := superPool.Exec(ctx, `
		INSERT INTO tenants (id, slug, name) VALUES
			($1, 't0147a', 'Town A'),
			($2, 't0147b', 'Town B')`, tidA, tidB); err != nil {
		t.Fatalf("seed tenants: %v", err)
	}

	if err := m.Steps(1); err != nil {
		t.Fatalf("migrate 0147 up: %v", err)
	}

	// Verify RLS is enabled and forced on all 3 tables, and harbor_app lacks BYPASSRLS.
	for _, tbl := range []string{"patons", "paton_checks", "paton_check_photos"} {
		var rls, forced bool
		if err := superPool.QueryRow(ctx, `
			SELECT relrowsecurity, relforcerowsecurity
			FROM pg_class WHERE relname = $1`, tbl).Scan(&rls, &forced); err != nil {
			t.Fatalf("check rls %s: %v", tbl, err)
		}
		if !rls || !forced {
			t.Fatalf("table %s rls=%v forced=%v, want true/true", tbl, rls, forced)
		}
	}
	var isSuper, bypassRLS bool
	if err := superPool.QueryRow(ctx, `
		SELECT rolsuper, rolbypassrls FROM pg_roles WHERE rolname = 'harbor_app'`).Scan(&isSuper, &bypassRLS); err != nil {
		t.Fatalf("check harbor_app role: %v", err)
	}
	if isSuper || bypassRLS {
		t.Fatalf("harbor_app must be non-superuser without BYPASSRLS (super=%v bypass=%v)", isSuper, bypassRLS)
	}

	// Seed one PATON per tenant to test constraints and cross-tenant FKs.
	patonA := uuid.New()
	patonB := uuid.New()
	checkA := uuid.New()
	if _, err := superPool.Exec(ctx, `
		INSERT INTO patons (id, tenant_id, aid_name, llnr_or_local_id, waterway, permitted_point, structure_type, color_and_daymark, characteristic_or_signal, seasonal_dates, owner_contact) VALUES
			($1, $3, 'Channel Buoy 1', 'LLNR-101', 'Provincetown Harbor', ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 'Can', 'Green', 'Fl G 4s', 'May 1 - Oct 31', 'Harbormaster 508-555-0100'),
			($2, $4, 'Channel Buoy 2', 'LLNR-102', 'Wellfleet Harbor', ST_SetSRID(ST_MakePoint(-70.03, 41.93), 4326), 'Nun', 'Red', 'Fl R 4s', 'May 1 - Oct 31', 'Harbormaster 508-555-0200')`,
		patonA, patonB, tidA, tidB); err != nil {
		t.Fatalf("seed patons: %v", err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO paton_checks (id, tenant_id, paton_id, observed_point, distance_m, checked_at, status, notes)
		VALUES ($1, $2, $3, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 0, now(), 'on_station', 'Initial check')`,
		checkA, tidA, patonA); err != nil {
		t.Fatalf("seed checkA: %v", err)
	}

	badSQL := []struct {
		name string
		sql  string
		args []any
	}{
		{"blank_aid_name", `INSERT INTO patons (tenant_id, aid_name, permitted_point) VALUES ($1, '   ', ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326))`, []any{tidA}},
		{"bad_check_status", `INSERT INTO paton_checks (tenant_id, paton_id, observed_point, distance_m, checked_at, status) VALUES ($1, $2, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 0, now(), 'advisory')`, []any{tidA, patonA}},
		{"negative_distance", `INSERT INTO paton_checks (tenant_id, paton_id, observed_point, distance_m, checked_at, status) VALUES ($1, $2, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), -0.5, now(), 'on_station')`, []any{tidA, patonA}},
		{"cross_tenant_check_fk", `INSERT INTO paton_checks (tenant_id, paton_id, observed_point, distance_m, checked_at, status) VALUES ($1, $2, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 0, now(), 'on_station')`, []any{tidA, patonB}},
		{"blank_photo_key", `INSERT INTO paton_check_photos (tenant_id, paton_id, check_id, storage_key, thumb_storage_key, content_type, size_bytes, width, height) VALUES ($1, $2, $3, '  ', 't1', 'image/jpeg', 100, 10, 10)`, []any{tidA, patonA, checkA}},
		{"negative_photo_size", `INSERT INTO paton_check_photos (tenant_id, paton_id, check_id, storage_key, thumb_storage_key, content_type, size_bytes, width, height) VALUES ($1, $2, $3, 'k1', 't1', 'image/jpeg', -1, 10, 10)`, []any{tidA, patonA, checkA}},
		{"zero_photo_width", `INSERT INTO paton_check_photos (tenant_id, paton_id, check_id, storage_key, thumb_storage_key, content_type, size_bytes, width, height) VALUES ($1, $2, $3, 'k1', 't1', 'image/jpeg', 100, 0, 10)`, []any{tidA, patonA, checkA}},
		{"long_photo_caption", `INSERT INTO paton_check_photos (tenant_id, paton_id, check_id, storage_key, thumb_storage_key, content_type, size_bytes, width, height, caption) VALUES ($1, $2, $3, 'k1', 't1', 'image/jpeg', 100, 10, 10, $4)`, []any{tidA, patonA, checkA, strings.Repeat("a", 301)}},
		{"cross_tenant_photo_fk", `INSERT INTO paton_check_photos (tenant_id, paton_id, check_id, storage_key, thumb_storage_key, content_type, size_bytes, width, height) VALUES ($1, $2, $3, 'k1', 't1', 'image/jpeg', 100, 10, 10)`, []any{tidB, patonA, checkA}},
	}
	for _, tc := range badSQL {
		if _, err := superPool.Exec(ctx, tc.sql, tc.args...); err == nil {
			t.Fatalf("expected constraint error for %s, got nil", tc.name)
		}
	}

	// Verify harbor_app CRUD and RLS tenant isolation.
	appDSN := testutil.AppDSN(t, dsn)
	appPool, err := pgxpool.New(ctx, appDSN)
	if err != nil {
		t.Fatalf("appPool: %v", err)
	}
	defer appPool.Close()

	withTenant := func(tid uuid.UUID, fn func(tx pgx.Tx) error) {
		t.Helper()
		tx, err := appPool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := tx.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, tid.String()); err != nil {
			t.Fatalf("set_config: %v", err)
		}
		if err := fn(tx); err != nil {
			t.Fatalf("tx fn: %v", err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("commit: %v", err)
		}
	}

	var appPatonID uuid.UUID
	withTenant(tidA, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `
			INSERT INTO patons (tenant_id, aid_name, permitted_point)
			VALUES ($1, 'North Shoal Marker', ST_SetSRID(ST_MakePoint(-70.181, 42.051), 4326))
			RETURNING id`, tidA).Scan(&appPatonID); err != nil {
			return err
		}
		var cid uuid.UUID
		if err := tx.QueryRow(ctx, `
			INSERT INTO paton_checks (tenant_id, paton_id, observed_point, distance_m, checked_at, status, notes)
			VALUES ($1, $2, ST_SetSRID(ST_MakePoint(-70.1812, 42.0512), 4326), 27.5, now(), 'off_station', 'Drifted east')
			RETURNING id`, tidA, appPatonID).Scan(&cid); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO paton_check_photos (tenant_id, paton_id, check_id, storage_key, thumb_storage_key, content_type, size_bytes, width, height, caption)
			VALUES ($1, $2, $3, 'paton/a.jpg', 'paton/a.thumb.jpg', 'image/jpeg', 1234, 400, 300, 'Buoy tilted')`,
			tidA, appPatonID, cid); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE patons SET waterway = 'Outer Harbor' WHERE id = $1`, appPatonID); err != nil {
			return err
		}
		var got string
		if err := tx.QueryRow(ctx, `SELECT waterway FROM patons WHERE id = $1`, appPatonID).Scan(&got); err != nil {
			return err
		}
		if got != "Outer Harbor" {
			t.Fatalf("updated waterway = %q, want Outer Harbor", got)
		}
		return nil
	})

	// Tenant B must see only its own seeded paton (1) and 0 checks/photos from tenant A.
	withTenant(tidB, func(tx pgx.Tx) error {
		var nPatons, nChecks, nPhotos int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM patons`).Scan(&nPatons); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM paton_checks`).Scan(&nChecks); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM paton_check_photos`).Scan(&nPhotos); err != nil {
			return err
		}
		if nPatons != 1 || nChecks != 0 || nPhotos != 0 {
			t.Fatalf("tenant B saw patons=%d checks=%d photos=%d, want 1/0/0", nPatons, nChecks, nPhotos)
		}
		return nil
	})

	// Tenant B inserting with tenant A's tenant_id must fail RLS WITH CHECK.
	txFail, err := appPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin rls fail: %v", err)
	}
	if _, err := txFail.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, tidB.String()); err != nil {
		t.Fatalf("set_config: %v", err)
	}
	if _, err := txFail.Exec(ctx, `
		INSERT INTO patons (tenant_id, aid_name, permitted_point)
		VALUES ($1, 'Spoof Aid', ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326))`, tidA); err == nil {
		t.Fatalf("expected RLS error inserting into tenant A from tenant B session")
	}
	_ = txFail.Rollback(ctx)

	// Delete via harbor_app cascades cleanly.
	withTenant(tidA, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM patons WHERE id = $1`, appPatonID)
		return err
	})

	// Roll back migration 0147 and verify existing tenants survive intact.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("migrate 0147 down: %v", err)
	}
	var tname string
	if err := superPool.QueryRow(ctx, `SELECT name FROM tenants WHERE id = $1`, tidA).Scan(&tname); err != nil || tname != "Town A" {
		t.Fatalf("tenant A lost after down migration: %q err=%v", tname, err)
	}
	for _, tbl := range []string{"patons", "paton_checks", "paton_check_photos"} {
		var exists bool
		if err := superPool.QueryRow(ctx, `SELECT to_regclass('public.' || $1) IS NOT NULL`, tbl).Scan(&exists); err != nil {
			t.Fatalf("check regclass %s: %v", tbl, err)
		}
		if exists {
			t.Fatalf("table %s still exists after down migration", tbl)
		}
	}

	// Re-apply migration 0147 cleanly.
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0147 up: %v", err)
	}
}
