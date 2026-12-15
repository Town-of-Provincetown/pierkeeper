package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0129 adds 13 nullable *_identity_id columns across 11 tables and 2 indexes so
// standing Superuser actions record actor_identity_id without a town user row.
func TestMigration0129SuperuserActorIdentity(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	if err := m.Migrate(128); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 128: %v", err)
	}
	super, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer super.Close()

	cols := []struct{ table, col string }{
		{"admin_audit_log", "actor_identity_id"},
		{"activity_feed", "actor_identity_id"},
		{"permit_application_events", "actor_identity_id"},
		{"application_messages", "author_identity_id"},
		{"broadcasts", "sender_identity_id"},
		{"charges", "recorded_by_identity_id"},
		{"charges", "sold_by_identity_id"},
		{"invoices", "created_by_identity_id"},
		{"payments", "recorded_by_identity_id"},
		{"payments", "refunded_by_identity_id"},
		{"payment_refunds", "requested_by_identity_id"},
		{"sales", "sold_by_identity_id"},
		{"vessel_messages", "author_identity_id"},
	}
	idxs := []string{
		"idx_admin_audit_log_actor_identity",
		"idx_activity_feed_actor_identity",
	}

	hasCol := func(table, col string) bool {
		t.Helper()
		var ok bool
		if err := super.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM information_schema.columns
			WHERE table_schema = 'public' AND table_name = $1 AND column_name = $2
		)`, table, col).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	hasIdx := func(name string) bool {
		t.Helper()
		var ok bool
		if err := super.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_indexes WHERE schemaname = 'public' AND indexname = $1
		)`, name).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}

	for _, c := range cols {
		if hasCol(c.table, c.col) {
			t.Fatalf("before 0129: %s.%s already exists", c.table, c.col)
		}
	}
	for _, idx := range idxs {
		if hasIdx(idx) {
			t.Fatalf("before 0129: index %s already exists", idx)
		}
	}

	if err := m.Migrate(129); err != nil {
		t.Fatalf("0129 up: %v", err)
	}
	for _, c := range cols {
		if !hasCol(c.table, c.col) {
			t.Fatalf("after 0129 up: %s.%s missing", c.table, c.col)
		}
	}
	for _, idx := range idxs {
		if !hasIdx(idx) {
			t.Fatalf("after 0129 up: index %s missing", idx)
		}
	}

	// Insert rows as harbor_app with NULL user FK and non-null *_identity_id across all 11 tables.
	var tid, superID, holderIdentID, holderUserID, glID, ptID, appID, vtID, vesselID, threadID uuid.UUID
	if err := super.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('ptown', 'Provincetown') RETURNING id`).Scan(&tid); err != nil {
		t.Fatal(err)
	}
	if err := super.QueryRow(ctx, `INSERT INTO identities (email, display_name, is_platform_admin) VALUES ('super@pierkeeper.com', 'Super Admin', true) RETURNING id`).Scan(&superID); err != nil {
		t.Fatal(err)
	}
	if err := super.QueryRow(ctx, `INSERT INTO identities (email, display_name) VALUES ('boater@example.com', 'Boater') RETURNING id`).Scan(&holderIdentID); err != nil {
		t.Fatal(err)
	}
	if err := super.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, role) VALUES ($1, $2, 'user') RETURNING id`, tid, holderIdentID).Scan(&holderUserID); err != nil {
		t.Fatal(err)
	}
	if err := super.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code) VALUES ($1, '100-01') RETURNING id`, tid).Scan(&glID); err != nil {
		t.Fatal(err)
	}
	if err := super.QueryRow(ctx, `INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id) VALUES ($1, 'Mooring', 'mooring', 1000, $2) RETURNING id`, tid, glID).Scan(&ptID); err != nil {
		t.Fatal(err)
	}
	if err := super.QueryRow(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number) VALUES ($1, $2, $3, 1) RETURNING id`, tid, holderUserID, ptID).Scan(&appID); err != nil {
		t.Fatal(err)
	}
	if err := super.QueryRow(ctx, `INSERT INTO vessel_types (tenant_id, name, slug) VALUES ($1, 'Sail', 'sail') RETURNING id`, tid).Scan(&vtID); err != nil {
		t.Fatal(err)
	}
	if err := super.QueryRow(ctx, `INSERT INTO vessels (origin_tenant_id, identity_id, vessel_type_id, length_ft, name) VALUES ($1, $2, $3, 24, 'Sea Bird') RETURNING id`, tid, holderIdentID, vtID).Scan(&vesselID); err != nil {
		t.Fatal(err)
	}
	if err := super.QueryRow(ctx, `INSERT INTO vessel_threads (tenant_id, vessel_id, owner_user_id) VALUES ($1, $2, $3) RETURNING id`, tid, vesselID, holderUserID).Scan(&threadID); err != nil {
		t.Fatal(err)
	}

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

	if _, err := tx.Exec(ctx, `INSERT INTO admin_audit_log (tenant_id, actor_user_id, actor_identity_id, actor_email, action) VALUES ($1, NULL, $2, 'super@pierkeeper.com', 'test')`, tid, superID); err != nil {
		t.Fatalf("admin_audit_log: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO activity_feed (tenant_id, kind, category, prominence, actor_kind, actor_user_id, actor_identity_id, summary) VALUES ($1, 'application.approved', 'applications', 'major', 'staff', NULL, $2, 'Approved')`, tid, superID); err != nil {
		t.Fatalf("activity_feed: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO permit_application_events (tenant_id, application_id, to_status, actor_user_id, actor_identity_id, actor_kind) VALUES ($1, $2, 'under_review', NULL, $3, 'admin')`, tid, appID, superID); err != nil {
		t.Fatalf("permit_application_events: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO application_messages (tenant_id, application_id, author_user_id, author_identity_id, author_role, body) VALUES ($1, $2, NULL, $3, 'hm', 'Note')`, tid, appID, superID); err != nil {
		t.Fatalf("application_messages: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO broadcasts (tenant_id, sender_user_id, sender_identity_id, sender_email, subject, body, channels) VALUES ($1, NULL, $2, 'super@pierkeeper.com', 'Notice', 'Body', ARRAY['in_app'])`, tid, superID); err != nil {
		t.Fatalf("broadcasts: %v", err)
	}
	var invID, payID, saleID uuid.UUID
	if err := tx.QueryRow(ctx, `INSERT INTO invoices (tenant_id, invoice_number, holder_user_id, created_by_user_id, created_by_identity_id) VALUES ($1, 1, $2, NULL, $3) RETURNING id`, tid, holderUserID, superID).Scan(&invID); err != nil {
		t.Fatalf("invoices: %v", err)
	}
	if err := tx.QueryRow(ctx, `INSERT INTO payments (tenant_id, holder_user_id, amount_cents, method, status, recorded_by, recorded_by_identity_id, refunded_by, refunded_by_identity_id) VALUES ($1, $2, 1000, 'cash', 'refunded', NULL, $3, NULL, $3) RETURNING id`, tid, holderUserID, superID).Scan(&payID); err != nil {
		t.Fatalf("payments: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO payment_refunds (tenant_id, payment_id, amount_cents, currency, source, requested_by, requested_by_identity_id) VALUES ($1, $2, 1000, 'usd', 'admin', NULL, $3)`, tid, payID, superID); err != nil {
		t.Fatalf("payment_refunds: %v", err)
	}
	if err := tx.QueryRow(ctx, `INSERT INTO sales (tenant_id, holder_user_id, sold_by_user_id, sold_by_identity_id, settlement, method, total_cents) VALUES ($1, $2, NULL, $3, 'paid', 'cash', 500) RETURNING id`, tid, holderUserID, superID).Scan(&saleID); err != nil {
		t.Fatalf("sales: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO charges (tenant_id, holder_user_id, kind, invoice_id, description, amount_cents, gl_code, recorded_by, recorded_by_identity_id, sold_by_user_id, sold_by_identity_id) VALUES ($1, $2, 'manual', $3, 'Fee', 1000, '100-01', NULL, $4, NULL, $4)`, tid, holderUserID, invID, superID); err != nil {
		t.Fatalf("charges: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO vessel_messages (tenant_id, thread_id, author_role, author_user_id, author_identity_id, author_name, body) VALUES ($1, $2, 'staff', NULL, $3, 'Super Admin', 'Hello')`, tid, threadID, superID); err != nil {
		t.Fatalf("vessel_messages: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	// Down migration drops the 2 indexes and 13 columns cleanly.
	if err := m.Migrate(128); err != nil {
		t.Fatalf("0129 down: %v", err)
	}
	for _, c := range cols {
		if hasCol(c.table, c.col) {
			t.Fatalf("after 0129 down: %s.%s still exists", c.table, c.col)
		}
	}
	for _, idx := range idxs {
		if hasIdx(idx) {
			t.Fatalf("after 0129 down: index %s still exists", idx)
		}
	}

	// Up again restores all columns and indexes.
	if err := m.Migrate(129); err != nil {
		t.Fatalf("0129 up again: %v", err)
	}
	for _, c := range cols {
		if !hasCol(c.table, c.col) {
			t.Fatalf("after 0129 up again: %s.%s missing", c.table, c.col)
		}
	}
	for _, idx := range idxs {
		if !hasIdx(idx) {
			t.Fatalf("after 0129 up again: index %s missing", idx)
		}
	}
}
