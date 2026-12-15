package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0148 changes the default suppressed flag on permit_applications.public_waitlist_details
// to false so waitlist entries publish without opt-in when a municipality enables /waitlists.
func TestMigration0148PublicWaitlistDefaults(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	super, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer super.Close()

	if err := m.Migrate(147); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 147: %v", err)
	}

	tid := uuid.New()
	identID := uuid.New()
	uid := uuid.New()
	glID := uuid.New()
	ptID := uuid.New()
	if _, err := super.Exec(ctx, `INSERT INTO tenants (id, slug, name) VALUES ($1, 'wl-0148', 'WL 0148')`, tid); err != nil {
		t.Fatal(err)
	}
	if _, err := super.Exec(ctx, `INSERT INTO identities (id, email, display_name) VALUES ($1, 'wl0148@example.com', 'Ada Mariner')`, identID); err != nil {
		t.Fatal(err)
	}
	if _, err := super.Exec(ctx, `INSERT INTO users (id, tenant_id, identity_id, role, status) VALUES ($1, $2, $3, 'user', 'active')`, uid, tid, identID); err != nil {
		t.Fatal(err)
	}
	if _, err := super.Exec(ctx, `INSERT INTO gl_codes (id, tenant_id, code) VALUES ($1, $2, '4000-WL')`, glID, tid); err != nil {
		t.Fatal(err)
	}
	if _, err := super.Exec(ctx, `
		INSERT INTO permit_types (id, tenant_id, name, slug, price_cents, gl_code_id)
		VALUES ($1, $2, 'Mooring', 'mooring-0148', 1000, $3)`, ptID, tid, glID); err != nil {
		t.Fatal(err)
	}

	// Pre-0148: default suppressed is true; custom details remain distinct.
	var defaultAppID, customAppID uuid.UUID
	if err := super.QueryRow(ctx, `
		INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, waitlisted_at)
		VALUES ($1, $2, $3, 1, 'waitlisted', '2026-01-01')
		RETURNING id`, tid, uid, ptID).Scan(&defaultAppID); err != nil {
		t.Fatal(err)
	}
	if err := super.QueryRow(ctx, `
		INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, waitlisted_at, public_waitlist_details)
		VALUES ($1, $2, $3, 2, 'waitlisted', '2026-01-02', '{"suppressed":true,"redactedFields":["applicantName"]}')
		RETURNING id`, tid, uid, ptID).Scan(&customAppID); err != nil {
		t.Fatal(err)
	}

	var preSuppressed bool
	if err := super.QueryRow(ctx, `SELECT (public_waitlist_details->>'suppressed')::boolean FROM permit_applications WHERE id = $1`, defaultAppID).Scan(&preSuppressed); err != nil {
		t.Fatal(err)
	}
	if !preSuppressed {
		t.Fatal("expected pre-0148 default suppressed=true")
	}

	// Up 0148.
	if err := m.Steps(1); err != nil {
		t.Fatalf("0148 up: %v", err)
	}

	// RLS remains enabled and forced on permit_applications and public_waitlist_settings.
	for _, tbl := range []string{"permit_applications", "public_waitlist_settings"} {
		var rls, forced bool
		if err := super.QueryRow(ctx, `SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE relname = $1`, tbl).Scan(&rls, &forced); err != nil {
			t.Fatal(err)
		}
		if !rls || !forced {
			t.Fatalf("%s RLS rls=%v forced=%v, want true/true", tbl, rls, forced)
		}
	}

	// Existing untouched default row now defaults to suppressed=false; custom row stays suppressed=true.
	var defSup, custSup bool
	if err := super.QueryRow(ctx, `SELECT (public_waitlist_details->>'suppressed')::boolean FROM permit_applications WHERE id = $1`, defaultAppID).Scan(&defSup); err != nil {
		t.Fatal(err)
	}
	if err := super.QueryRow(ctx, `SELECT (public_waitlist_details->>'suppressed')::boolean FROM permit_applications WHERE id = $1`, customAppID).Scan(&custSup); err != nil {
		t.Fatal(err)
	}
	if defSup {
		t.Fatal("expected untouched default row to flip to suppressed=false")
	}
	if !custSup {
		t.Fatal("expected custom row with redactedFields to preserve suppressed=true")
	}

	// New rows via harbor_app insert with suppressed=false by default.
	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer appPool.Close()
	tx, err := appPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, tid.String()); err != nil {
		t.Fatal(err)
	}
	var newAppSup bool
	if err := tx.QueryRow(ctx, `
		INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, waitlisted_at)
		VALUES ($1, $2, $3, 3, 'waitlisted', '2026-01-03')
		RETURNING (public_waitlist_details->>'suppressed')::boolean`, tid, uid, ptID).Scan(&newAppSup); err != nil {
		t.Fatalf("insert as harbor_app: %v", err)
	}
	if newAppSup {
		t.Fatal("expected new row after 0148 up to default to suppressed=false")
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	// Down 0148 restores default suppressed=true for new rows.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("0148 down: %v", err)
	}
	var downSup bool
	if err := super.QueryRow(ctx, `
		INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, waitlisted_at)
		VALUES ($1, $2, $3, 4, 'waitlisted', '2026-01-04')
		RETURNING (public_waitlist_details->>'suppressed')::boolean`, tid, uid, ptID).Scan(&downSup); err != nil {
		t.Fatal(err)
	}
	if !downSup {
		t.Fatal("expected new row after 0148 down to default to suppressed=true")
	}

	// Re-up 0148 cleanly.
	if err := m.Steps(1); err != nil {
		t.Fatalf("0148 up again: %v", err)
	}
}
