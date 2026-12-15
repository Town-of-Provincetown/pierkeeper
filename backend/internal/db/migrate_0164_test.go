package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0164ActivitySubjectTags checks up, down, re-up, provable backfill without
// guessing or changing activity_feed IDs/order, uniqueness, composite tenant FK, forced RLS,
// and harbor_app CRUD/isolation for migration 0164.
func TestMigration0164ActivitySubjectTags(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	if err := m.Migrate(163); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 163: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer pool.Close()

	var exists bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('activity_subject_tags') IS NOT NULL`).Scan(&exists); err != nil || exists {
		t.Fatalf("before 0164, activity_subject_tags should not exist (exists=%v err=%v)", exists, err)
	}

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	var t1, t2, u1, u2, vt1, vt2, v1, vUnused, v2, m1, m2, gl1, gl2, pt1, pt2, app1, app2, pm1, pm2, inv1, inv2 uuid.UUID
	must(pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('mig164a', 'Mig164A') RETURNING id`).Scan(&t1))
	must(pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('mig164b', 'Mig164B') RETURNING id`).Scan(&t2))

	var id1, id2 uuid.UUID
	must(pool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (status) VALUES ('active') RETURNING id),
		e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'a164@x.test', true FROM i) SELECT id FROM i`).Scan(&id1))
	must(pool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (status) VALUES ('active') RETURNING id),
		e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'b164@x.test', true FROM i) SELECT id FROM i`).Scan(&id2))
	must(pool.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, email, role) VALUES ($1, $2, 'a164@x.test', 'user') RETURNING id`, t1, id1).Scan(&u1))
	must(pool.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, email, role) VALUES ($1, $2, 'b164@x.test', 'user') RETURNING id`, t2, id2).Scan(&u2))

	must(pool.QueryRow(ctx, `INSERT INTO vessel_types (tenant_id, name, slug) VALUES ($1, 'Sailboat', 'sailboat') RETURNING id`, t1).Scan(&vt1))
	must(pool.QueryRow(ctx, `INSERT INTO vessel_types (tenant_id, name, slug) VALUES ($1, 'Sailboat', 'sailboat') RETURNING id`, t2).Scan(&vt2))
	must(pool.QueryRow(ctx, `INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		VALUES ($1, $2, $3, 'Sailboat', 'sailboat', 'A Boat', 24) RETURNING id`, id1, t1, vt1).Scan(&v1))
	must(pool.QueryRow(ctx, `INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		VALUES ($1, $2, $3, 'Sailboat', 'sailboat', 'Unused Boat', 18) RETURNING id`, id1, t1, vt1).Scan(&vUnused))
	must(pool.QueryRow(ctx, `INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		VALUES ($1, $2, $3, 'Sailboat', 'sailboat', 'B Boat', 26) RETURNING id`, id2, t2, vt2).Scan(&v2))
	_, err = pool.Exec(ctx, `INSERT INTO tenant_vessel_registrations (tenant_id, vessel_id) VALUES ($1, $2), ($3, $4)`, t1, v1, t2, v2)
	must(err)

	must(pool.QueryRow(ctx, `INSERT INTO moorings (tenant_id, geom, status, owner_user_id, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 'assigned', $2, 'M-1') RETURNING id`, t1, u1).Scan(&m1))
	must(pool.QueryRow(ctx, `INSERT INTO moorings (tenant_id, geom, status, owner_user_id, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.20, 42.05), 4326), 'assigned', $2, 'M-2') RETURNING id`, t2, u2).Scan(&m2))

	must(pool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code) VALUES ($1, '4100') RETURNING id`, t1).Scan(&gl1))
	must(pool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code) VALUES ($1, '4100') RETURNING id`, t2).Scan(&gl2))
	must(pool.QueryRow(ctx, `INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, spatial_mode)
		VALUES ($1, 'Mooring', 'mooring', 1000, $2, 'mooring') RETURNING id`, t1, gl1).Scan(&pt1))
	must(pool.QueryRow(ctx, `INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, spatial_mode)
		VALUES ($1, 'Mooring', 'mooring', 1000, $2, 'mooring') RETURNING id`, t2, gl2).Scan(&pt2))

	must(pool.QueryRow(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, vessel_id, mooring_id)
		VALUES ($1, $2, $3, 1, 'granted', $4, $5) RETURNING id`, t1, u1, pt1, v1, m1).Scan(&app1))
	must(pool.QueryRow(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, vessel_id, mooring_id)
		VALUES ($1, $2, $3, 1, 'granted', $4, $5) RETURNING id`, t2, u2, pt2, v2, m2).Scan(&app2))

	must(pool.QueryRow(ctx, `INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id, mooring_id, permit_number, status)
		VALUES ($1, $2, $3, $4, $5, 'P-1', 'active') RETURNING id`, t1, pt1, app1, u1, m1).Scan(&pm1))
	must(pool.QueryRow(ctx, `INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id, mooring_id, permit_number, status)
		VALUES ($1, $2, $3, $4, $5, 'P-2', 'active') RETURNING id`, t2, pt2, app2, u2, m2).Scan(&pm2))

	must(pool.QueryRow(ctx, `INSERT INTO invoices (tenant_id, holder_user_id, invoice_number, status)
		VALUES ($1, $2, 1, 'open') RETURNING id`, t1, u1).Scan(&inv1))
	must(pool.QueryRow(ctx, `INSERT INTO invoices (tenant_id, holder_user_id, invoice_number, status)
		VALUES ($1, $2, 1, 'open') RETURNING id`, t2, u2).Scan(&inv2))

	// Seed historical activity_feed rows before 0164:
	// - feed1 has all 6 provable subject links in t1
	// - feed2 has unprovable/cross-tenant/missing links in t1 (must not be guessed)
	// - feed3 is in t2
	var feed1, feed2, feed3 int64
	must(pool.QueryRow(ctx, `INSERT INTO activity_feed (tenant_id, occurred_at, recorded_at, kind, category, prominence, actor_kind,
		subject_user_id, vessel_id, mooring_id, application_id, permit_id, invoice_id, summary)
		VALUES ($1, '2026-01-01T10:00:00Z', '2026-01-01T10:00:00Z', 'permit.renewed', 'permits', 'major', 'staff',
		$2, $3, $4, $5, $6, $7, 'provable row') RETURNING id`,
		t1, u1, v1, m1, app1, pm1, inv1).Scan(&feed1))
	must(pool.QueryRow(ctx, `INSERT INTO activity_feed (tenant_id, occurred_at, recorded_at, kind, category, prominence, actor_kind,
		vessel_id, application_id, permit_id, invoice_id, summary)
		VALUES ($1, '2026-01-02T10:00:00Z', '2026-01-02T10:00:00Z', 'application.status', 'applications', 'major', 'staff',
		$2, $3, $4, $5, 'unprovable row') RETURNING id`,
		t1, vUnused, app2, uuid.New(), inv2).Scan(&feed2))
	must(pool.QueryRow(ctx, `INSERT INTO activity_feed (tenant_id, occurred_at, recorded_at, kind, category, prominence, actor_kind,
		subject_user_id, summary)
		VALUES ($1, '2026-01-03T10:00:00Z', '2026-01-03T10:00:00Z', 'person.signed_in', 'people', 'minor', 'resident',
		$2, 't2 row') RETURNING id`, t2, u2).Scan(&feed3))

	if err := m.Steps(1); err != nil {
		t.Fatalf("step up 0164: %v", err)
	}

	// Historical rows keep exact IDs and order.
	rows, err := pool.Query(ctx, `SELECT id FROM activity_feed WHERE id = ANY($1::bigint[]) ORDER BY id ASC`, []int64{feed1, feed2, feed3})
	must(err)
	var gotIDs []int64
	for rows.Next() {
		var id int64
		must(rows.Scan(&id))
		gotIDs = append(gotIDs, id)
	}
	must(rows.Err())
	rows.Close()
	if len(gotIDs) != 3 || gotIDs[0] != feed1 || gotIDs[1] != feed2 || gotIDs[2] != feed3 {
		t.Fatalf("activity_feed IDs/order changed: got %v, want [%d %d %d]", gotIDs, feed1, feed2, feed3)
	}

	// feed1 gets all 6 provable tags; feed2 gets 0; feed3 gets 1.
	var n1, n2, n3 int
	must(pool.QueryRow(ctx, `SELECT count(*) FROM activity_subject_tags WHERE activity_id = $1`, feed1).Scan(&n1))
	must(pool.QueryRow(ctx, `SELECT count(*) FROM activity_subject_tags WHERE activity_id = $1`, feed2).Scan(&n2))
	must(pool.QueryRow(ctx, `SELECT count(*) FROM activity_subject_tags WHERE activity_id = $1`, feed3).Scan(&n3))
	if n1 != 6 || n2 != 0 || n3 != 1 {
		t.Fatalf("backfill counts = (%d, %d, %d), want (6, 0, 1)", n1, n2, n3)
	}

	// Forced RLS, policy, and unique constraint checks.
	var rls, force, policy, uniqueFeed bool
	must(pool.QueryRow(ctx, `SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE relname = 'activity_subject_tags'`).Scan(&rls, &force))
	if !rls || !force {
		t.Fatalf("activity_subject_tags: RLS enabled=%v forced=%v, want both", rls, force)
	}
	must(pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_policies WHERE tablename = 'activity_subject_tags' AND policyname = 'tenant_isolation')`).Scan(&policy))
	if !policy {
		t.Fatal("activity_subject_tags missing tenant_isolation policy")
	}
	must(pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_constraint WHERE conrelid = 'activity_feed'::regclass AND conname = 'activity_feed_tenant_id_id_key')`).Scan(&uniqueFeed))
	if !uniqueFeed {
		t.Fatal("activity_feed_tenant_id_id_key missing")
	}

	// Constraints: subject_kind check, uniqueness on (activity_id, subject_kind, subject_id), composite tenant FK.
	if _, err := pool.Exec(ctx, `INSERT INTO activity_subject_tags (tenant_id, activity_id, subject_kind, subject_id) VALUES ($1, $2, 'harbor', $3)`, t1, feed1, uuid.New()); err == nil {
		t.Fatal("must reject invalid subject_kind")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO activity_subject_tags (tenant_id, activity_id, subject_kind, subject_id) VALUES ($1, $2, 'person', $3)`, t1, feed1, u1); err == nil {
		t.Fatal("must reject duplicate (activity_id, subject_kind, subject_id)")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO activity_subject_tags (tenant_id, activity_id, subject_kind, subject_id) VALUES ($1, $2, 'person', $3)`, t2, feed1, u2); err == nil {
		t.Fatal("composite FK must reject cross-tenant activity_id")
	}

	// harbor_app CRUD + RLS isolation.
	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	must(err)
	defer appPool.Close()

	tx1, err := appPool.Begin(ctx)
	must(err)
	defer func() { _ = tx1.Rollback(ctx) }()
	_, err = tx1.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, t1.String())
	must(err)
	_, err = tx1.Exec(ctx, `INSERT INTO activity_subject_tags (tenant_id, activity_id, subject_kind, subject_id) VALUES ($1, $2, 'person', $3)`, t1, feed2, u1)
	must(err)
	var seen1 int
	must(tx1.QueryRow(ctx, `SELECT count(*) FROM activity_subject_tags`).Scan(&seen1))
	if seen1 != 7 {
		t.Fatalf("t1 expected 7 tags (6 backfilled + 1 inserted), got %d", seen1)
	}
	_, err = tx1.Exec(ctx, `DELETE FROM activity_subject_tags WHERE activity_id = $1 AND subject_kind = 'person'`, feed2)
	must(err)
	must(tx1.Commit(ctx))

	tx2, err := appPool.Begin(ctx)
	must(err)
	defer func() { _ = tx2.Rollback(ctx) }()
	_, err = tx2.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, t2.String())
	must(err)
	var seen2 int
	must(tx2.QueryRow(ctx, `SELECT count(*) FROM activity_subject_tags`).Scan(&seen2))
	if seen2 != 1 {
		t.Fatalf("RLS leak: t2 expected 1 own tag, got %d", seen2)
	}
	if _, err := tx2.Exec(ctx, `INSERT INTO activity_subject_tags (tenant_id, activity_id, subject_kind, subject_id) VALUES ($1, $2, 'person', $3)`, t1, feed2, u1); err == nil {
		t.Fatal("RLS allowed cross-tenant insert into activity_subject_tags")
	}
	_ = tx2.Rollback(ctx)

	// Deleting parent activity_feed row cascades to tags.
	_, err = pool.Exec(ctx, `DELETE FROM activity_feed WHERE id = $1`, feed1)
	must(err)
	must(pool.QueryRow(ctx, `SELECT count(*) FROM activity_subject_tags WHERE activity_id = $1`, feed1).Scan(&n1))
	if n1 != 0 {
		t.Fatalf("deleting activity_feed must cascade delete tags, got %d", n1)
	}

	// Down migration drops table + constraint cleanly without touching remaining activity_feed rows.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0164: %v", err)
	}
	must(pool.QueryRow(ctx, `SELECT to_regclass('activity_subject_tags') IS NOT NULL`).Scan(&exists))
	if exists {
		t.Fatal("after 0164 down, activity_subject_tags still exists")
	}
	must(pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_constraint WHERE conrelid = 'activity_feed'::regclass AND conname = 'activity_feed_tenant_id_id_key')`).Scan(&uniqueFeed))
	if uniqueFeed {
		t.Fatal("after 0164 down, activity_feed_tenant_id_id_key still exists")
	}

	// Re-up restores cleanly.
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0164: %v", err)
	}
	must(pool.QueryRow(ctx, `SELECT to_regclass('activity_subject_tags') IS NOT NULL`).Scan(&exists))
	if !exists {
		t.Fatal("after re-applying 0164, activity_subject_tags is missing")
	}
}
