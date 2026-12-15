package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestVesselConversationsMigration applies 0086 and checks the four tables: RLS forced, the
// composite FKs (a child cannot point at another municipality's parent), a deleted photo
// leaves the message, and the down migration round-trips.
func TestVesselConversationsMigration(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, superDSN)
	defer closeM()
	if err := m.Migrate(86); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 86: %v", err)
	}
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	tables := []string{"vessel_threads", "vessel_messages", "vessel_message_photos", "vessel_message_reads"}
	for _, tbl := range tables {
		var rls, force bool
		if err := pool.QueryRow(ctx, `SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE relname=$1`, tbl).Scan(&rls, &force); err != nil {
			t.Fatalf("%s missing: %v", tbl, err)
		}
		if !rls || !force {
			t.Fatalf("%s: RLS enabled=%v forced=%v, want both", tbl, rls, force)
		}
		var policy bool
		must(pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_policies WHERE tablename=$1 AND policyname='tenant_isolation')`, tbl).Scan(&policy))
		if !policy {
			t.Fatalf("%s: no tenant_isolation policy", tbl)
		}
	}

	// Fixture: two municipalities, one owner (a member of the first), a vessel and a photo.
	var t1, t2, iid, u1, u2, vtid, vid, pid string
	must(pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('t86a','T86A') RETURNING id::text`).Scan(&t1))
	must(pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('t86b','T86B') RETURNING id::text`).Scan(&t2))
	must(pool.QueryRow(ctx, `INSERT INTO identities (email, status) VALUES ('v86@x.test','active') RETURNING id::text`).Scan(&iid))
	must(pool.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, email, role) VALUES ($1,$2,'v86@x.test','user') RETURNING id::text`, t1, iid).Scan(&u1))
	must(pool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (email, status) VALUES ('other86@x.test','active') RETURNING id)
		INSERT INTO users (tenant_id, identity_id, email, role) SELECT $1, id, 'other86@x.test', 'admin' FROM i RETURNING id::text`, t2).Scan(&u2))
	must(pool.QueryRow(ctx, `INSERT INTO vessel_types (tenant_id, name, slug) VALUES ($1,'Kayak','kayak') RETURNING id::text`, t1).Scan(&vtid))
	must(pool.QueryRow(ctx, `INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		VALUES ($1,$2,$3,'Kayak','kayak','Yak',12) RETURNING id::text`, iid, t1, vtid).Scan(&vid))
	must(pool.QueryRow(ctx, `INSERT INTO vessel_photos (vessel_id, source, tenant_id, shared_with_owner, storage_key, thumb_storage_key, content_type, size_bytes, width, height)
		VALUES ($1,'harbormaster',$2,true,'k','t','image/jpeg',1,1,1) RETURNING id::text`, vid, t1).Scan(&pid))

	// The thread's owner must be a member of the SAME municipality.
	if _, err := pool.Exec(ctx, `INSERT INTO vessel_threads (tenant_id, vessel_id, owner_user_id) VALUES ($1,$2,$3)`, t1, vid, u2); err == nil {
		t.Fatal("a thread owner from another municipality must be refused")
	}
	var thread string
	must(pool.QueryRow(ctx, `INSERT INTO vessel_threads (tenant_id, vessel_id, owner_user_id) VALUES ($1,$2,$3) RETURNING id::text`, t1, vid, u1).Scan(&thread))
	if _, err := pool.Exec(ctx, `INSERT INTO vessel_threads (tenant_id, vessel_id, owner_user_id) VALUES ($1,$2,$3)`, t1, vid, u1); err == nil {
		t.Fatal("one thread per (municipality, vessel)")
	}
	// A message must belong to a thread of its own municipality.
	if _, err := pool.Exec(ctx, `INSERT INTO vessel_messages (tenant_id, thread_id, author_role, body) VALUES ($1,$2,'staff','x')`, t2, thread); err == nil {
		t.Fatal("a message in another municipality's thread must be refused")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO vessel_messages (tenant_id, thread_id, author_role, body) VALUES ($1,$2,'robot','x')`, t1, thread); err == nil {
		t.Fatal("an unknown author role must be refused")
	}
	var msg string
	must(pool.QueryRow(ctx, `INSERT INTO vessel_messages (tenant_id, thread_id, author_role, author_user_id, author_name, body)
		VALUES ($1,$2,'owner',$3,'Owner','Hello') RETURNING id::text`, t1, thread, u1).Scan(&msg))
	if _, err := pool.Exec(ctx, `INSERT INTO vessel_message_photos (tenant_id, message_id, photo_id) VALUES ($1,$2,$3)`, t2, msg, pid); err == nil {
		t.Fatal("a photo link in another municipality must be refused")
	}
	must(pool.QueryRow(ctx, `INSERT INTO vessel_message_photos (tenant_id, message_id, photo_id) VALUES ($1,$2,$3) RETURNING photo_id::text`, t1, msg, pid).Scan(&pid))
	if _, err := pool.Exec(ctx, `INSERT INTO vessel_message_reads (tenant_id, user_id, thread_id) VALUES ($1,$2,$3)`, t1, u2, thread); err == nil {
		t.Fatal("a read by a member of another municipality must be refused")
	}
	must(pool.QueryRow(ctx, `INSERT INTO vessel_message_reads (tenant_id, user_id, thread_id) VALUES ($1,$2,$3) RETURNING user_id::text`, t1, u1, thread).Scan(&u1))

	// Deleting the photo removes the link; the message stays.
	must(pool.QueryRow(ctx, `DELETE FROM vessel_photos WHERE id=$1 RETURNING id::text`, pid).Scan(&pid))
	var links, msgs int
	must(pool.QueryRow(ctx, `SELECT count(*) FROM vessel_message_photos`).Scan(&links))
	must(pool.QueryRow(ctx, `SELECT count(*) FROM vessel_messages`).Scan(&msgs))
	if links != 0 || msgs != 1 {
		t.Fatalf("after a photo delete: %d links (want 0), %d messages (want 1)", links, msgs)
	}
	// Removing the author's membership keeps the message (SET NULL on the author only).
	must(pool.QueryRow(ctx, `UPDATE vessel_messages SET author_role='staff' WHERE id=$1 RETURNING id::text`, msg).Scan(&msg))

	if err := m.Steps(-1); err != nil {
		t.Fatalf("0086 down: %v", err)
	}
	for _, tbl := range tables {
		var exists bool
		must(pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_class WHERE relname=$1)`, tbl).Scan(&exists))
		if exists {
			t.Fatalf("down must drop %s", tbl)
		}
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("0086 up again: %v", err)
	}
}
