package db_test

import (
	"context"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0136ThreadsAndFeedMooring checks up, down, re-up, unique constraints,
// composite FKs, partial index, forced RLS, and harbor_app CRUD for migration 0136.
func TestMigration0136ThreadsAndFeedMooring(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	if err := m.Migrate(135); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 135: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer pool.Close()

	newTables := []string{
		"person_threads", "person_messages", "person_message_reads",
		"mooring_threads", "mooring_messages", "mooring_message_reads",
	}
	if columnExists(ctx, t, pool, "activity_feed", "mooring_id") {
		t.Fatal("before 0136, activity_feed.mooring_id should not exist")
	}
	for _, tbl := range newTables {
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, tbl).Scan(&exists); err != nil || exists {
			t.Fatalf("before 0136, %s should not exist (exists=%v err=%v)", tbl, exists, err)
		}
	}

	if err := m.Steps(1); err != nil {
		t.Fatalf("step up 0136: %v", err)
	}

	if !columnExists(ctx, t, pool, "activity_feed", "mooring_id") {
		t.Fatal("after 0136 up, activity_feed.mooring_id is missing")
	}
	var hasMooringUnique bool
	if err := pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM pg_constraint
			WHERE conrelid = 'moorings'::regclass AND conname = 'moorings_tenant_id_id_key'
		)`).Scan(&hasMooringUnique); err != nil || !hasMooringUnique {
		t.Fatalf("moorings_tenant_id_id_key missing (exists=%v err=%v)", hasMooringUnique, err)
	}
	var partialIdx string
	if err := pool.QueryRow(ctx, `
		SELECT indexdef FROM pg_indexes
		WHERE tablename = 'activity_feed' AND indexname = 'idx_activity_feed_mooring'`).Scan(&partialIdx); err != nil {
		t.Fatalf("idx_activity_feed_mooring missing: %v", err)
	}
	if !strings.Contains(partialIdx, "WHERE (mooring_id IS NOT NULL)") {
		t.Fatalf("idx_activity_feed_mooring must be partial on mooring_id IS NOT NULL, got: %s", partialIdx)
	}

	for _, tbl := range newTables {
		var rls, force bool
		if err := pool.QueryRow(ctx, `SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE relname = $1`, tbl).Scan(&rls, &force); err != nil {
			t.Fatalf("%s missing: %v", tbl, err)
		}
		if !rls || !force {
			t.Fatalf("%s: RLS enabled=%v forced=%v, want both", tbl, rls, force)
		}
		var policy bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_policies WHERE tablename = $1 AND policyname = 'tenant_isolation')`, tbl).Scan(&policy); err != nil || !policy {
			t.Fatalf("%s missing tenant_isolation policy (err=%v)", tbl, err)
		}
	}

	// Seed two tenants, members, and moorings.
	var t1, t2, u1a, u1b, u2, m1, m1Del, m2 uuid.UUID
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('mig136a', 'Mig136A') RETURNING id`).Scan(&t1))
	must(pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('mig136b', 'Mig136B') RETURNING id`).Scan(&t2))
	must(pool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (email, status) VALUES ('a136@x.test', 'active') RETURNING id)
		INSERT INTO users (tenant_id, identity_id, email, role) SELECT $1, id, 'a136@x.test', 'user' FROM i RETURNING id`, t1).Scan(&u1a))
	must(pool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (email, status) VALUES ('b136@x.test', 'active') RETURNING id)
		INSERT INTO users (tenant_id, identity_id, email, role) SELECT $1, id, 'b136@x.test', 'user' FROM i RETURNING id`, t1).Scan(&u1b))
	must(pool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (email, status) VALUES ('c136@x.test', 'active') RETURNING id)
		INSERT INTO users (tenant_id, identity_id, email, role) SELECT $1, id, 'c136@x.test', 'user' FROM i RETURNING id`, t2).Scan(&u2))
	must(pool.QueryRow(ctx, `INSERT INTO moorings (tenant_id, geom, status, owner_user_id, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 'assigned', $2, 'M-1') RETURNING id`, t1, u1a).Scan(&m1))
	must(pool.QueryRow(ctx, `INSERT INTO moorings (tenant_id, geom, status, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.19, 42.05), 4326), 'available', 'M-DEL') RETURNING id`, t1).Scan(&m1Del))
	must(pool.QueryRow(ctx, `INSERT INTO moorings (tenant_id, geom, status, owner_user_id, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.20, 42.05), 4326), 'assigned', $2, 'M-2') RETURNING id`, t2, u2).Scan(&m2))

	// activity_feed composite FK rejects cross-tenant mooring_id and keeps row when mooring is deleted.
	if _, err := pool.Exec(ctx, `INSERT INTO activity_feed (tenant_id, kind, category, prominence, actor_kind, mooring_id, summary)
		VALUES ($1, 'setup.harbor', 'setup', 'major', 'staff', $2, 'cross-tenant mooring')`, t1, m2); err == nil {
		t.Fatal("activity_feed must reject mooring_id from another tenant")
	}
	var feedID int64
	must(pool.QueryRow(ctx, `INSERT INTO activity_feed (tenant_id, kind, category, prominence, actor_kind, mooring_id, summary)
		VALUES ($1, 'setup.harbor', 'setup', 'major', 'staff', $2, 'deleted mooring row') RETURNING id`, t1, m1Del).Scan(&feedID))
	must(func() error { _, e := pool.Exec(ctx, `DELETE FROM moorings WHERE id = $1`, m1Del); return e }())
	var mooringCleared bool
	must(pool.QueryRow(ctx, `SELECT mooring_id IS NULL FROM activity_feed WHERE id = $1`, feedID).Scan(&mooringCleared))
	if !mooringCleared {
		t.Fatal("deleting mooring must set activity_feed.mooring_id to NULL and preserve the row")
	}

	// person_threads + person_messages + person_message_reads FKs and constraints.
	if _, err := pool.Exec(ctx, `INSERT INTO person_threads (tenant_id, user_id) VALUES ($1, $2)`, t1, u2); err == nil {
		t.Fatal("person_threads must reject user from another tenant")
	}
	var ptID uuid.UUID
	must(pool.QueryRow(ctx, `INSERT INTO person_threads (tenant_id, user_id) VALUES ($1, $2) RETURNING id`, t1, u1a).Scan(&ptID))
	if _, err := pool.Exec(ctx, `INSERT INTO person_threads (tenant_id, user_id) VALUES ($1, $2)`, t1, u1a); err == nil {
		t.Fatal("person_threads must enforce unique (tenant_id, user_id)")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO person_messages (tenant_id, thread_id, author_role, body) VALUES ($1, $2, 'staff', 'cross')`, t2, ptID); err == nil {
		t.Fatal("person_messages must reject cross-tenant thread_id")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO person_messages (tenant_id, thread_id, author_role, body) VALUES ($1, $2, 'robot', 'bad')`, t1, ptID); err == nil {
		t.Fatal("person_messages must reject invalid author_role")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO person_messages (tenant_id, thread_id, author_role, body, email_status) VALUES ($1, $2, 'staff', 'bad', 'sent')`, t1, ptID); err == nil {
		t.Fatal("person_messages must enforce email_status requires email_requested")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO person_messages (tenant_id, thread_id, author_role, body) VALUES ($1, $2, 'staff', $3)`, t1, ptID, strings.Repeat("a", 5001)); err == nil {
		t.Fatal("person_messages must reject body over 5000 chars")
	}

	// mooring_threads + mooring_messages + mooring_message_reads FKs, multi-holder uniqueness, and constraints.
	if _, err := pool.Exec(ctx, `INSERT INTO mooring_threads (tenant_id, mooring_id, holder_user_id) VALUES ($1, $2, $3)`, t1, m2, u1a); err == nil {
		t.Fatal("mooring_threads must reject mooring from another tenant")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO mooring_threads (tenant_id, mooring_id, holder_user_id) VALUES ($1, $2, $3)`, t1, m1, u2); err == nil {
		t.Fatal("mooring_threads must reject holder from another tenant")
	}
	var mtA, mtB uuid.UUID
	must(pool.QueryRow(ctx, `INSERT INTO mooring_threads (tenant_id, mooring_id, holder_user_id) VALUES ($1, $2, $3) RETURNING id`, t1, m1, u1a).Scan(&mtA))
	if _, err := pool.Exec(ctx, `INSERT INTO mooring_threads (tenant_id, mooring_id, holder_user_id) VALUES ($1, $2, $3)`, t1, m1, u1a); err == nil {
		t.Fatal("mooring_threads must enforce unique (tenant_id, mooring_id, holder_user_id)")
	}
	// A second holder on the SAME mooring gets a separate thread row.
	must(pool.QueryRow(ctx, `INSERT INTO mooring_threads (tenant_id, mooring_id, holder_user_id) VALUES ($1, $2, $3) RETURNING id`, t1, m1, u1b).Scan(&mtB))
	if mtA == mtB {
		t.Fatal("distinct holders on the same mooring must have distinct mooring_threads rows")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO mooring_messages (tenant_id, thread_id, author_role, body) VALUES ($1, $2, 'staff', 'cross')`, t2, mtA); err == nil {
		t.Fatal("mooring_messages must reject cross-tenant thread_id")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO mooring_messages (tenant_id, thread_id, author_role, body) VALUES ($1, $2, 'owner', 'bad')`, t1, mtA); err == nil {
		t.Fatal("mooring_messages must reject invalid author_role")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO mooring_message_reads (tenant_id, user_id, thread_id) VALUES ($1, $2, $3)`, t1, u2, mtA); err == nil {
		t.Fatal("mooring_message_reads must reject cross-tenant user_id")
	}

	// harbor_app CRUD + RLS isolation.
	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatalf("app pool: %v", err)
	}
	defer appPool.Close()

	tx1, err := appPool.Begin(ctx)
	must(err)
	defer func() { _ = tx1.Rollback(ctx) }()
	_, err = tx1.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, t1.String())
	must(err)

	var appPM, appMM uuid.UUID
	must(tx1.QueryRow(ctx, `INSERT INTO person_messages (tenant_id, thread_id, author_role, author_user_id, body) VALUES ($1, $2, 'person', $3, 'Hi staff') RETURNING id`, t1, ptID, u1a).Scan(&appPM))
	must(tx1.QueryRow(ctx, `INSERT INTO mooring_messages (tenant_id, thread_id, author_role, author_user_id, body) VALUES ($1, $2, 'holder', $3, 'Hi mooring') RETURNING id`, t1, mtB, u1b).Scan(&appMM))
	_, err = tx1.Exec(ctx, `INSERT INTO person_message_reads (tenant_id, user_id, thread_id) VALUES ($1, $2, $3)`, t1, u1a, ptID)
	must(err)
	_, err = tx1.Exec(ctx, `INSERT INTO mooring_message_reads (tenant_id, user_id, thread_id) VALUES ($1, $2, $3)`, t1, u1b, mtB)
	must(err)
	_, err = tx1.Exec(ctx, `UPDATE person_messages SET body = 'Edited' WHERE id = $1`, appPM)
	must(err)
	_, err = tx1.Exec(ctx, `UPDATE mooring_messages SET body = 'Edited mooring' WHERE id = $1`, appMM)
	must(err)
	_, err = tx1.Exec(ctx, `DELETE FROM person_messages WHERE id = $1`, appPM)
	must(err)
	_, err = tx1.Exec(ctx, `DELETE FROM mooring_messages WHERE id = $1`, appMM)
	must(err)
	must(tx1.Commit(ctx))

	// Under t2, harbor_app sees 0 rows from t1 and cannot insert into t1.
	tx2, err := appPool.Begin(ctx)
	must(err)
	defer func() { _ = tx2.Rollback(ctx) }()
	_, err = tx2.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, t2.String())
	must(err)
	for _, tbl := range []string{"person_threads", "person_message_reads", "mooring_threads", "mooring_message_reads"} {
		var n int
		must(tx2.QueryRow(ctx, `SELECT count(*) FROM `+tbl).Scan(&n))
		if n != 0 {
			t.Fatalf("RLS leak: tenant t2 saw %d rows in %s", n, tbl)
		}
	}
	if _, err := tx2.Exec(ctx, `INSERT INTO person_threads (tenant_id, user_id) VALUES ($1, $2)`, t1, u1b); err == nil {
		t.Fatal("RLS allowed cross-tenant insert into person_threads")
	}
	_ = tx2.Rollback(ctx)

	tx3, err := appPool.Begin(ctx)
	must(err)
	defer func() { _ = tx3.Rollback(ctx) }()
	_, err = tx3.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, t2.String())
	must(err)
	if _, err := tx3.Exec(ctx, `INSERT INTO mooring_threads (tenant_id, mooring_id, holder_user_id) VALUES ($1, $2, $3)`, t1, m1, u1a); err == nil {
		t.Fatal("RLS allowed cross-tenant insert into mooring_threads")
	}
	_ = tx3.Rollback(ctx)

	// Down rollback drops everything cleanly.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0136: %v", err)
	}
	if columnExists(ctx, t, pool, "activity_feed", "mooring_id") {
		t.Fatal("after 0136 down, activity_feed.mooring_id still exists")
	}
	for _, tbl := range newTables {
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, tbl).Scan(&exists); err != nil || exists {
			t.Fatalf("after 0136 down, %s still exists (exists=%v err=%v)", tbl, exists, err)
		}
	}
	if err := pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM pg_constraint
			WHERE conrelid = 'moorings'::regclass AND conname = 'moorings_tenant_id_id_key'
		)`).Scan(&hasMooringUnique); err != nil || hasMooringUnique {
		t.Fatalf("after 0136 down, moorings_tenant_id_id_key still exists (exists=%v err=%v)", hasMooringUnique, err)
	}

	// Re-up restores everything cleanly.
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0136: %v", err)
	}
	if !columnExists(ctx, t, pool, "activity_feed", "mooring_id") {
		t.Fatal("after re-applying 0136, activity_feed.mooring_id is missing")
	}
	for _, tbl := range newTables {
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, tbl).Scan(&exists); err != nil || !exists {
			t.Fatalf("after re-applying 0136, %s is missing (exists=%v err=%v)", tbl, exists, err)
		}
	}
}
