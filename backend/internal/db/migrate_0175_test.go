package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0175HarborLogAndIncidents verifies migration 0175 tables, constraints,
// report immutability, forced RLS, cross-town share readers, and down reversibility.
func TestMigration0175HarborLogAndIncidents(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	if err := m.Migrate(174); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 174: %v", err)
	}

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer pool.Close()

	var tA, tB, tC uuid.UUID
	var iA, iB, uA, uB uuid.UUID
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('town-a-0175', 'Town A') RETURNING id`).Scan(&tA))
	must(pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('town-b-0175', 'Town B') RETURNING id`).Scan(&tB))
	must(pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('town-c-0175', 'Town C') RETURNING id`).Scan(&tC))
	must(pool.QueryRow(ctx, `INSERT INTO identities (display_name) VALUES ('Officer A') RETURNING id`).Scan(&iA))
	must(pool.QueryRow(ctx, `INSERT INTO identities (display_name) VALUES ('Officer B') RETURNING id`).Scan(&iB))
	must(pool.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, role) VALUES ($1, $2, 'admin') RETURNING id`, tA, iA).Scan(&uA))
	must(pool.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, role) VALUES ($1, $2, 'admin') RETURNING id`, tB, iB).Scan(&uB))

	if err := m.Migrate(175); err != nil {
		t.Fatalf("migrate 0175 up: %v", err)
	}

	// Verify forced RLS and tenant_isolation policy on all new tables.
	tables := []string{
		"log_entries",
		"log_entry_subjects",
		"incident_counters",
		"incidents",
		"incident_entries",
		"incident_reports",
		"evidence_custody_transfers",
		"incident_report_shares",
	}
	for _, tbl := range tables {
		var rls, force, policy bool
		must(pool.QueryRow(ctx, `SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE relname = $1`, tbl).Scan(&rls, &force))
		if !rls || !force {
			t.Fatalf("%s: RLS enabled=%v forced=%v, want both true", tbl, rls, force)
		}
		must(pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_policies WHERE tablename = $1 AND policyname = 'tenant_isolation')`, tbl).Scan(&policy))
		if !policy {
			t.Fatalf("%s missing tenant_isolation policy", tbl)
		}
	}

	// Verify activity_feed allows category 'harbor'.
	if _, err := pool.Exec(ctx, `
		INSERT INTO activity_feed (tenant_id, kind, category, prominence, actor_kind, summary)
		VALUES ($1, 'log_entry.created', 'harbor', 'major', 'staff', 'Officer A logged a patrol')
	`, tA); err != nil {
		t.Fatalf("activity_feed harbor category rejected: %v", err)
	}

	// Use harbor_app pool to enforce RLS and grant checks.
	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatalf("app pool: %v", err)
	}
	defer appPool.Close()

	var entryID, incID, reportID, attSelected, attHidden, shareID uuid.UUID

	txA, err := appPool.Begin(ctx)
	must(err)
	defer func() { _ = txA.Rollback(ctx) }()
	_, err = txA.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, tA.String())
	must(err)

	must(txA.QueryRow(ctx, `
		INSERT INTO log_entries (tenant_id, entry_type, note, author_user_id, author_identity_id, author_name)
		VALUES ($1, 'observation', 'Found fiberglass panel', $2, $3, 'Officer A')
		RETURNING id
	`, tA, uA, iA).Scan(&entryID))

	// Self-correction must fail.
	if _, err := txA.Exec(ctx, `SAVEPOINT self_correct`); err != nil {
		t.Fatal(err)
	}
	if _, err := txA.Exec(ctx, `
		INSERT INTO log_entries (id, tenant_id, entry_type, note, corrects_entry_id)
		VALUES ($1, $2, 'observation', 'Self', $1)
	`, uuid.New(), tA); err == nil {
		t.Fatal("self-correcting log entry was allowed")
	}
	if _, err := txA.Exec(ctx, `ROLLBACK TO SAVEPOINT self_correct`); err != nil {
		t.Fatal(err)
	}

	// Attachment rows for selected vs unselected share verification.
	must(txA.QueryRow(ctx, `
		INSERT INTO attachments (tenant_id, entity_type, entity_id, scope, caption, storage_key, content_type, size_bytes, original_filename, kind, uploaded_by_identity_id)
		VALUES ($1, 'log_entry', $2, 'both', 'Panel photo', 'attachments/a/selected.jpg', 'image/jpeg', 120, 'panel.jpg', 'photo', $3)
		RETURNING id
	`, tA, entryID, iA).Scan(&attSelected))

	must(txA.QueryRow(ctx, `
		INSERT INTO attachments (tenant_id, entity_type, entity_id, scope, caption, storage_key, content_type, size_bytes, original_filename, kind, uploaded_by_identity_id)
		VALUES ($1, 'log_entry', $2, 'both', 'Private note scan', 'attachments/a/private.pdf', 'application/pdf', 240, 'private.pdf', 'document', $3)
		RETURNING id
	`, tA, entryID, iA).Scan(&attHidden))

	must(txA.QueryRow(ctx, `
		INSERT INTO incidents (tenant_id, incident_number, title, incident_type, status, location_text, weather_text, narrative, created_by_user_id, created_by_identity_id, created_by_name)
		VALUES ($1, 'INC-2026-001', 'Fiberglass panel', 'salvage_debris', 'filed', 'M-114', 'Overcast', 'Recovered panel.', $2, $3, 'Officer A')
		RETURNING id
	`, tA, uA, iA).Scan(&incID))

	_, err = txA.Exec(ctx, `
		INSERT INTO incident_entries (tenant_id, incident_id, log_entry_id, added_by_user_id, added_by_identity_id)
		VALUES ($1, $2, $3, $4, $5)
	`, tA, incID, entryID, uA, iA)
	must(err)

	must(txA.QueryRow(ctx, `
		INSERT INTO incident_reports (
			tenant_id, incident_id, version_number, report_kind, title, incident_number, incident_type,
			status_at_filing, occurred_at, location_text, weather_text, responsible_name, narrative,
			filed_by_user_id, filed_by_identity_id, filed_by_name
		)
		VALUES ($1, $2, 1, 'initial', 'Fiberglass panel', 'INC-2026-001', 'salvage_debris', 'filed', now(), 'M-114', 'Overcast', 'Officer A', 'Recovered panel.', $3, $4, 'Officer A')
		RETURNING id
	`, tA, incID, uA, iA).Scan(&reportID))

	// Filed reports are immutable under UPDATE.
	if _, err := txA.Exec(ctx, `SAVEPOINT upd_guard`); err != nil {
		t.Fatal(err)
	}
	if _, err := txA.Exec(ctx, `UPDATE incident_reports SET narrative = 'Changed' WHERE id = $1`, reportID); err == nil {
		t.Fatal("UPDATE on filed incident_report succeeded; expected immutability trigger error")
	}
	if _, err := txA.Exec(ctx, `ROLLBACK TO SAVEPOINT upd_guard`); err != nil {
		t.Fatal(err)
	}

	// Self-share must fail.
	if _, err := txA.Exec(ctx, `SAVEPOINT self_share`); err != nil {
		t.Fatal(err)
	}
	if _, err := txA.Exec(ctx, `
		INSERT INTO incident_report_shares (tenant_id, incident_id, report_id, recipient_tenant_id)
		VALUES ($1, $2, $3, $1)
	`, tA, incID, reportID); err == nil {
		t.Fatal("self-share was allowed")
	}
	if _, err := txA.Exec(ctx, `ROLLBACK TO SAVEPOINT self_share`); err != nil {
		t.Fatal(err)
	}

	// Approve share to Town B with only attSelected.
	must(txA.QueryRow(ctx, `
		INSERT INTO incident_report_shares (tenant_id, incident_id, report_id, recipient_tenant_id, selected_attachment_ids, note, approved_by_user_id, approved_by_identity_id, approved_by_name)
		VALUES ($1, $2, $3, $4, $5, 'For mutual aid review', $6, $7, 'Officer A')
		RETURNING id
	`, tA, incID, reportID, tB, []uuid.UUID{attSelected}, uA, iA).Scan(&shareID))

	// Cross-tenant WITH CHECK must reject Town B insert while scoped to Town A.
	if _, err := txA.Exec(ctx, `SAVEPOINT rls_guard`); err != nil {
		t.Fatal(err)
	}
	if _, err := txA.Exec(ctx, `INSERT INTO incidents (tenant_id, incident_number, title) VALUES ($1, 'INC-2026-999', 'Bad')`, tB); err == nil {
		t.Fatal("RLS allowed cross-tenant insert into incidents")
	}
	if _, err := txA.Exec(ctx, `ROLLBACK TO SAVEPOINT rls_guard`); err != nil {
		t.Fatal(err)
	}
	must(txA.Commit(ctx))

	// Town B sees the share via SECURITY DEFINER functions; Town C sees nothing; unselected attachment is blocked.
	var listCountB, listCountC int
	must(appPool.QueryRow(ctx, `SELECT count(*) FROM list_shared_incident_reports_for_recipient($1)`, tB).Scan(&listCountB))
	must(appPool.QueryRow(ctx, `SELECT count(*) FROM list_shared_incident_reports_for_recipient($1)`, tC).Scan(&listCountC))
	if listCountB != 1 || listCountC != 0 {
		t.Fatalf("shared counts B=%d C=%d, want 1/0", listCountB, listCountC)
	}

	var gotKey string
	must(appPool.QueryRow(ctx, `SELECT storage_key FROM get_shared_incident_attachment_for_recipient($1, $2, $3)`, tB, shareID, attSelected).Scan(&gotKey))
	if gotKey != "attachments/a/selected.jpg" {
		t.Fatalf("selected attachment storage_key = %q", gotKey)
	}
	var hiddenCount int
	must(appPool.QueryRow(ctx, `SELECT count(*) FROM get_shared_incident_attachment_for_recipient($1, $2, $3)`, tB, shareID, attHidden).Scan(&hiddenCount))
	if hiddenCount != 0 {
		t.Fatalf("unselected attachment returned %d rows, want 0", hiddenCount)
	}
	var cShareCount int
	must(appPool.QueryRow(ctx, `SELECT count(*) FROM get_shared_incident_report_for_recipient($1, $2)`, tC, shareID).Scan(&cShareCount))
	if cShareCount != 0 {
		t.Fatalf("Town C accessed Town B share (%d rows)", cShareCount)
	}

	// Revoke share as Town A and confirm immediate cutoff for Town B.
	txRev, err := appPool.Begin(ctx)
	must(err)
	_, err = txRev.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, tA.String())
	must(err)
	_, err = txRev.Exec(ctx, `
		UPDATE incident_report_shares
		SET status = 'revoked', revoked_at = now(), revoked_by_user_id = $2, revoked_by_identity_id = $3, revoked_by_name = 'Officer A'
		WHERE id = $1
	`, shareID, uA, iA)
	must(err)
	must(txRev.Commit(ctx))

	must(appPool.QueryRow(ctx, `SELECT count(*) FROM list_shared_incident_reports_for_recipient($1)`, tB).Scan(&listCountB))
	if listCountB != 0 {
		t.Fatalf("after revocation, Town B still saw %d shares", listCountB)
	}

	// Down migration removes all 0175 objects cleanly and survives re-apply.
	if err := m.Migrate(174); err != nil {
		t.Fatalf("migrate 0175 down: %v", err)
	}
	for _, tbl := range tables {
		var exists bool
		must(pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, tbl).Scan(&exists))
		if exists {
			t.Fatalf("%s still exists after 0175 down", tbl)
		}
	}
	var harborCount int
	must(pool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE category = 'harbor'`).Scan(&harborCount))
	if harborCount != 0 {
		t.Fatalf("harbor activity_feed rows remain after 0175 down: %d", harborCount)
	}

	if err := m.Migrate(175); err != nil {
		t.Fatalf("re-apply 0175: %v", err)
	}
}
