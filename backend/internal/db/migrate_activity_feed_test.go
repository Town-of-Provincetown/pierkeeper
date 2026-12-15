package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestActivityFeedMigration applies 0083 over seeded history: the backfill writes one row per
// source fact with recorded_at = occurred_at and ids in time order, a full refund shows once,
// RLS is forced, the composite FK refuses another municipality's member, and the migration
// round-trips.
func TestActivityFeedMigration(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)

	m, closeM := depthMigrator(t, superDSN)
	defer closeM()
	if err := m.Migrate(82); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 82: %v", err)
	}
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	one := func(sql string, args ...any) string {
		t.Helper()
		var s string
		if err := pool.QueryRow(ctx, sql, args...).Scan(&s); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return s
	}

	tid := one(`INSERT INTO tenants (slug, name) VALUES ('feed-mig', 'Feed') RETURNING id::text`)
	otherTid := one(`INSERT INTO tenants (slug, name) VALUES ('feed-mig-b', 'Other') RETURNING id::text`)
	addMember := func(t2, email, name, role string) string {
		ident := one(`INSERT INTO identities (email, status, display_name) VALUES ($1, 'active', NULLIF($2, '')) RETURNING id::text`, email, name)
		return one(`INSERT INTO users (tenant_id, identity_id, email, role, status) VALUES ($1, $2, $3, $4, 'active') RETURNING id::text`,
			t2, ident, email, role)
	}
	staff := addMember(tid, "ann@feed.test", "", "admin")
	jane := addMember(tid, "jane@feed.test", "Jane Doe", "user")
	bob := addMember(otherTid, "bob@feed.test", "Bob", "user")

	gl := one(`INSERT INTO gl_codes (tenant_id, code) VALUES ($1, '4100') RETURNING id::text`, tid)
	pt := one(`INSERT INTO permit_types (tenant_id, name, slug, description, price_cents, gl_code_id, active, billing_period, spatial_mode)
		VALUES ($1, 'Kayak rack', 'kayak-rack', '', 5000, $2, true, 'annual', 'none') RETURNING id::text`, tid, gl)
	app := one(`INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, vessel_name)
		VALUES ($1, $2, $3, 1, 'granted', 'Sea Breeze') RETURNING id::text`, tid, jane, pt)
	// Application events: submitted (first), then granted by staff.
	exec(`INSERT INTO permit_application_events (tenant_id, application_id, from_status, to_status, actor_user_id, actor_kind, created_at)
		VALUES ($1, $2, NULL, 'submitted', $3, 'applicant', '2026-01-01T10:00:00Z'),
		       ($1, $2, 'submitted', 'granted', $4, 'admin', '2026-01-02T10:00:00Z')`, tid, app, jane, staff)
	// Messages: one each way, plus a system message that is skipped.
	exec(`INSERT INTO application_messages (tenant_id, application_id, author_user_id, author_role, body, created_at)
		VALUES ($1, $2, $3, 'hm', 'Hello', '2026-01-03T10:00:00Z'),
		       ($1, $2, $4, 'applicant', 'Hi', '2026-01-03T11:00:00Z'),
		       ($1, $2, NULL, 'system', 'Auto', '2026-01-03T12:00:00Z')`, tid, app, staff, jane)
	inv := one(`INSERT INTO invoices (tenant_id, holder_user_id, invoice_number, status) VALUES ($1, $2, 1, 'paid') RETURNING id::text`, tid, jane)
	// A succeeded card payment.
	exec(`INSERT INTO payments (tenant_id, holder_user_id, amount_cents, method, status, channel, checkout_invoice_id, created_at, succeeded_at)
		VALUES ($1, $2, 5000, 'card', 'succeeded', 'online', $3, '2026-01-04T10:00:00Z', '2026-01-04T10:01:00Z')`, tid, jane, inv)
	// A refunded cash payment WITH a succeeded refund row: one refund.issued only.
	refunded := one(`INSERT INTO payments (tenant_id, holder_user_id, amount_cents, method, status, channel, recorded_by, refunded_by, created_at, succeeded_at, refunded_at)
		VALUES ($1, $2, 2000, 'cash', 'refunded', 'offline', $3, $3, '2026-01-05T10:00:00Z', '2026-01-05T10:00:00Z', '2026-01-06T10:00:00Z') RETURNING id::text`, tid, jane, staff)
	exec(`INSERT INTO payment_refunds (tenant_id, payment_id, amount_cents, currency, status, source, requested_by, created_at)
		VALUES ($1, $2, 2000, 'usd', 'succeeded', 'admin', $3, '2026-01-06T10:00:00Z')`, tid, refunded, staff)
	// A counter sale.
	exec(`INSERT INTO sales (tenant_id, holder_user_id, sold_by_user_id, settlement, total_cents, created_at)
		VALUES ($1, $2, $3, 'account', 1000, '2026-01-07T10:00:00Z')`, tid, jane, staff)
	// An email and one delivery event.
	em := one(`INSERT INTO email_messages (tenant_id, kind, subject, recipient_email, recipient_user_id, application_id, created_at)
		VALUES ($1, 'invoice', 'Your invoice', 'jane@feed.test', $2, $3, '2026-01-08T10:00:00Z') RETURNING id::text`, tid, jane, app)
	exec(`INSERT INTO email_events (tenant_id, email_message_id, type, occurred_at) VALUES ($1, $2, 'opened', '2026-01-08T11:00:00Z')`, tid, em)
	// Audit rows: product.create maps to setup.product; sale.record is left out.
	exec(`INSERT INTO admin_audit_log (tenant_id, actor_user_id, actor_email, action, detail, created_at)
		VALUES ($1, $2, 'ann@feed.test', 'product.create', '{"name":"Ice"}', '2026-01-09T10:00:00Z'),
		       ($1, $2, 'ann@feed.test', 'sale.record', '{}', '2026-01-07T10:00:00Z')`, tid, staff)

	if err := m.Migrate(83); err != nil {
		t.Fatalf("migrate to 83: %v", err)
	}

	rows, err := pool.Query(ctx, `SELECT kind, category, prominence, actor_kind, actor_name, subject_name, summary, link,
		recorded_at = occurred_at FROM activity_feed WHERE tenant_id = $1 ORDER BY id`, tid)
	if err != nil {
		t.Fatal(err)
	}
	type row struct{ kind, cat, prom, actorKind, actor, subject, summary, link string }
	var got []row
	for rows.Next() {
		var r row
		var same bool
		if err := rows.Scan(&r.kind, &r.cat, &r.prom, &r.actorKind, &r.actor, &r.subject, &r.summary, &r.link, &same); err != nil {
			t.Fatal(err)
		}
		if !same {
			t.Fatalf("%s: recorded_at must equal occurred_at", r.kind)
		}
		got = append(got, r)
	}
	if rows.Err() != nil {
		t.Fatal(rows.Err())
	}
	counts := map[string]int{}
	for _, r := range got {
		counts[r.kind]++
	}
	want := map[string]int{
		"application.submitted": 1, "application.status": 1, "message.from_staff": 1,
		"message.from_resident": 1, "payment.received": 2, "refund.issued": 1, "sale.recorded": 1,
		"email.sent": 1, "email.opened": 1, "setup.product": 1,
	}
	for k, n := range want {
		if counts[k] != n {
			t.Errorf("%s: want %d, got %d (all: %v)", k, n, counts[k], counts)
		}
	}
	if len(got) != 11 {
		t.Fatalf("want 11 rows, got %d: %+v", len(got), got)
	}
	byKind := map[string]row{}
	for _, r := range got {
		byKind[r.kind] = r
	}
	if r := byKind["application.submitted"]; r.summary != "Jane Doe applied for a Kayak rack permit" || r.actorKind != "resident" || r.link != "/admin/permits/"+app {
		t.Errorf("submitted: %+v", r)
	}
	if r := byKind["application.status"]; r.actor != "ann@feed.test" || r.actorKind != "staff" || r.subject != "Jane Doe" {
		t.Errorf("status: %+v", r)
	}
	if r := byKind["refund.issued"]; r.summary != "Refunded $20.00 to Jane Doe" || r.cat != "payments" {
		t.Errorf("refund: %+v", r)
	}
	if r := byKind["email.opened"]; r.prom != "minor" || r.actorKind != "resident" || r.cat != "email" {
		t.Errorf("email opened: %+v", r)
	}
	if r := byKind["setup.product"]; r.summary != "ann@feed.test created the product Ice" || r.link != "/admin/products" {
		t.Errorf("product: %+v", r)
	}
	// Ids follow time within a source: the two application rows keep their order.
	if got[0].kind != "application.submitted" || got[1].kind != "application.status" {
		t.Errorf("order: %+v", got[:2])
	}

	var forced, policy bool
	if err := pool.QueryRow(ctx, `SELECT relforcerowsecurity FROM pg_class WHERE relname='activity_feed'`).Scan(&forced); err != nil || !forced {
		t.Fatalf("activity_feed must FORCE ROW LEVEL SECURITY: %v %v", forced, err)
	}
	if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_policies WHERE tablename='activity_feed' AND policyname='tenant_isolation')`).Scan(&policy); err != nil || !policy {
		t.Fatalf("tenant_isolation policy: %v %v", policy, err)
	}

	// RLS: the app role sees only the current municipality's rows.
	app2, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	defer app2.Close()
	countAs := func(tenant string) int {
		t.Helper()
		tx, err := app2.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := tx.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, tenant); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM activity_feed`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := countAs(tid); n != 11 {
		t.Fatalf("own tenant sees %d rows", n)
	}
	if n := countAs(otherTid); n != 0 {
		t.Fatalf("another tenant sees %d rows", n)
	}
	// The composite FK refuses a member of another municipality.
	if _, err := pool.Exec(ctx, `INSERT INTO activity_feed (tenant_id, kind, category, prominence, actor_kind, actor_user_id, summary)
		VALUES ($1, 'person.signed_in', 'people', 'minor', 'resident', $2, 'Bob signed in')`, tid, bob); err == nil {
		t.Fatal("another municipality's member must be refused")
	}
	// Removing a member keeps the row and clears the id.
	exec(`INSERT INTO activity_feed (tenant_id, kind, category, prominence, actor_kind, actor_user_id, summary)
		VALUES ($1, 'person.signed_in', 'people', 'minor', 'resident', $2, 'Bob signed in')`, otherTid, bob)
	exec(`DELETE FROM users WHERE id = $1`, bob)
	var cleared bool
	if err := pool.QueryRow(ctx, `SELECT actor_user_id IS NULL FROM activity_feed WHERE tenant_id = $1`, otherTid).Scan(&cleared); err != nil || !cleared {
		t.Fatalf("ON DELETE SET NULL (actor_user_id): %v %v", cleared, err)
	}

	if err := m.Steps(-1); err != nil {
		t.Fatalf("down 0083: %v", err)
	}
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('activity_feed') IS NOT NULL`).Scan(&exists); err != nil || exists {
		t.Fatalf("after down, activity_feed must be gone: %v %v", exists, err)
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0083: %v", err)
	}
}
