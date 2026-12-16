package db_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/Town-of-Provincetown/pierkeeper/backend/migrations"
)

// prevMigrationBefore finds the largest embedded up-migration version strictly less than target.
// This stays valid whether migration 0177 is present on the branch or not.
func prevMigrationBefore(t *testing.T, target uint) uint {
	t.Helper()
	entries, err := fs.ReadDir(migrations.FS, ".")
	if err != nil {
		t.Fatal(err)
	}
	var prev uint
	for _, e := range entries {
		var n uint
		if _, err := fmt.Sscanf(e.Name(), "%d_", &n); err == nil && strings.HasSuffix(e.Name(), ".up.sql") && n < target && n > prev {
			prev = n
		}
	}
	if prev == 0 {
		t.Fatalf("no migration found before %d", target)
	}
	return prev
}

// TestMigration0178MooringMessagePhotos verifies migration 0178 up, down, and re-up:
// pre-0178 data preservation, mooring_photos kind expansion, idempotency keys, composite
// tenant-safe foreign keys, CHECK constraints, forced RLS under harbor_app, and rollback guards.
func TestMigration0178MooringMessagePhotos(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	prev := prevMigrationBefore(t, 178)
	if err := m.Migrate(prev); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		t.Fatalf("migrate to %d: %v", prev, err)
	}

	superPool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("superpool: %v", err)
	}
	defer superPool.Close()

	// Seed two towns, identities, users, moorings, gallery photos, threads, and messages before 0178.
	tidA := uuid.New()
	tidB := uuid.New()
	if _, err := superPool.Exec(ctx, `
		INSERT INTO tenants (id, slug, name) VALUES
			($1, 't0178a', 'Town A'),
			($2, 't0178b', 'Town B')`, tidA, tidB); err != nil {
		t.Fatalf("seed tenants: %v", err)
	}

	var identA, identB uuid.UUID
	if err := superPool.QueryRow(ctx, `
		WITH i AS (INSERT INTO identities (display_name, status) VALUES ('Holder A', 'active') RETURNING id),
		     e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'a@t0178.test', true FROM i)
		SELECT id FROM i`).Scan(&identA); err != nil {
		t.Fatalf("seed identA: %v", err)
	}
	if err := superPool.QueryRow(ctx, `
		WITH i AS (INSERT INTO identities (display_name, status) VALUES ('Holder B', 'active') RETURNING id),
		     e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'b@t0178.test', true FROM i)
		SELECT id FROM i`).Scan(&identB); err != nil {
		t.Fatalf("seed identB: %v", err)
	}

	var userA, userB uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, 'a@t0178.test', 'user', 'active') RETURNING id`, tidA, identA).Scan(&userA); err != nil {
		t.Fatalf("seed userA: %v", err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, 'b@t0178.test', 'user', 'active') RETURNING id`, tidB, identB).Scan(&userB); err != nil {
		t.Fatalf("seed userB: %v", err)
	}

	var mooringA, mooringB uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO moorings (tenant_id, geom, status, owner_user_id, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 'assigned', $2, 'M-1') RETURNING id`, tidA, userA).Scan(&mooringA); err != nil {
		t.Fatalf("seed mooringA: %v", err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO moorings (tenant_id, geom, status, owner_user_id, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.19, 42.05), 4326), 'assigned', $2, 'M-2') RETURNING id`, tidB, userB).Scan(&mooringB); err != nil {
		t.Fatalf("seed mooringB: %v", err)
	}

	var photoA, photoB uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO mooring_photos (tenant_id, mooring_id, kind, uploader_identity_id, uploader_user_id, storage_key, thumb_storage_key, content_type, size_bytes, width, height)
		VALUES ($1, $2, 'inspection', $3, $4, 'mooring-photos/a/1', 'mooring-photos/a/1.thumb.jpg', 'image/jpeg', 123, 10, 10) RETURNING id`,
		tidA, mooringA, identA, userA).Scan(&photoA); err != nil {
		t.Fatalf("seed photoA: %v", err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO mooring_photos (tenant_id, mooring_id, kind, uploader_identity_id, uploader_user_id, storage_key, thumb_storage_key, content_type, size_bytes, width, height)
		VALUES ($1, $2, 'hardware', $3, $4, 'mooring-photos/b/1', 'mooring-photos/b/1.thumb.jpg', 'image/jpeg', 123, 10, 10) RETURNING id`,
		tidB, mooringB, identB, userB).Scan(&photoB); err != nil {
		t.Fatalf("seed photoB: %v", err)
	}

	var threadA, threadB uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO mooring_threads (tenant_id, mooring_id, holder_user_id) VALUES ($1, $2, $3) RETURNING id`,
		tidA, mooringA, userA).Scan(&threadA); err != nil {
		t.Fatalf("seed threadA: %v", err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO mooring_threads (tenant_id, mooring_id, holder_user_id) VALUES ($1, $2, $3) RETURNING id`,
		tidB, mooringB, userB).Scan(&threadB); err != nil {
		t.Fatalf("seed threadB: %v", err)
	}

	var msgA, msgB uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO mooring_messages (tenant_id, thread_id, author_role, author_name, body)
		VALUES ($1, $2, 'staff', 'Staff', 'Pre-0178 message A') RETURNING id`, tidA, threadA).Scan(&msgA); err != nil {
		t.Fatalf("seed msgA: %v", err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO mooring_messages (tenant_id, thread_id, author_role, author_name, body)
		VALUES ($1, $2, 'staff', 'Staff', 'Pre-0178 message B') RETURNING id`, tidB, threadB).Scan(&msgB); err != nil {
		t.Fatalf("seed msgB: %v", err)
	}

	// Step up to 0178.
	if err := m.Steps(1); err != nil {
		t.Fatalf("migrate 0178 up: %v", err)
	}
	version, dirty, err := m.Version()
	if err != nil || dirty || version != 178 {
		t.Fatalf("after 0178 up: version=%d dirty=%v err=%v", version, dirty, err)
	}

	// Pre-existing rows remain intact.
	var prePhotos, preMsgs int
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM mooring_photos WHERE id IN ($1, $2)`, photoA, photoB).Scan(&prePhotos); err != nil || prePhotos != 2 {
		t.Fatalf("pre-0178 mooring_photos preserved: count=%d err=%v", prePhotos, err)
	}
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM mooring_messages WHERE id IN ($1, $2) AND idempotency_key IS NULL`, msgA, msgB).Scan(&preMsgs); err != nil || preMsgs != 2 {
		t.Fatalf("pre-0178 mooring_messages preserved: count=%d err=%v", preMsgs, err)
	}

	// Verify mooring_photos accepts kind='message' and rejects unknown kinds.
	var msgPhotoA uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO mooring_photos (tenant_id, mooring_id, kind, uploader_identity_id, uploader_user_id, storage_key, thumb_storage_key, content_type, size_bytes, width, height)
		VALUES ($1, $2, 'message', $3, $4, 'mooring-photo-drafts/a/msg', 'mooring-photo-drafts/a/msg.thumb.jpg', 'image/jpeg', 200, 20, 20) RETURNING id`,
		tidA, mooringA, identA, userA).Scan(&msgPhotoA); err != nil {
		t.Fatalf("insert message kind mooring_photo: %v", err)
	}
	_, err = superPool.Exec(ctx, `
		INSERT INTO mooring_photos (tenant_id, mooring_id, kind, storage_key, thumb_storage_key, content_type, size_bytes, width, height)
		VALUES ($1, $2, 'invalid', 'k', 'k.thumb.jpg', 'image/jpeg', 1, 1, 1)`, tidA, mooringA)
	assertPgCodeConstraint(t, err, "23514", "mooring_photos_kind_check")

	// Verify forced RLS, policy, and harbor_app privileges on both new tables.
	var rolSuper, rolBypass bool
	if err := superPool.QueryRow(ctx, `SELECT rolsuper, rolbypassrls FROM pg_roles WHERE rolname = 'harbor_app'`).Scan(&rolSuper, &rolBypass); err != nil || rolSuper || rolBypass {
		t.Fatalf("harbor_app role check: super=%v bypass=%v err=%v", rolSuper, rolBypass, err)
	}
	for _, tbl := range []string{"mooring_message_photos", "mooring_photo_drafts"} {
		var rls, forced bool
		if err := superPool.QueryRow(ctx, `SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE relname = $1`, tbl).Scan(&rls, &forced); err != nil || !rls || !forced {
			t.Fatalf("%s RLS flags: rls=%v forced=%v err=%v", tbl, rls, forced, err)
		}
		var policyCount int
		if err := superPool.QueryRow(ctx, `SELECT count(*) FROM pg_policies WHERE tablename = $1 AND policyname = 'tenant_isolation'`, tbl).Scan(&policyCount); err != nil || policyCount != 1 {
			t.Fatalf("%s tenant_isolation policy count=%d err=%v", tbl, policyCount, err)
		}
		for _, priv := range []string{"SELECT", "INSERT", "UPDATE", "DELETE"} {
			var has bool
			if err := superPool.QueryRow(ctx, `SELECT has_table_privilege('harbor_app', $1, $2)`, tbl, priv).Scan(&has); err != nil || !has {
				t.Fatalf("harbor_app missing %s on %s: err=%v", priv, tbl, err)
			}
		}
	}

	// Verify composite tenant-safe foreign keys reject cross-tenant references.
	_, err = superPool.Exec(ctx, `
		INSERT INTO mooring_message_photos (tenant_id, message_id, photo_id, position)
		VALUES ($1, $2, $3, 0)`, tidA, msgB, photoA)
	assertPgCodeConstraint(t, err, "23503", "mooring_message_photos_tenant_id_message_id_fkey")

	_, err = superPool.Exec(ctx, `
		INSERT INTO mooring_message_photos (tenant_id, message_id, photo_id, position)
		VALUES ($1, $2, $3, 0)`, tidA, msgA, photoB)
	assertPgCodeConstraint(t, err, "23503", "mooring_message_photos_tenant_id_photo_id_fkey")

	_, err = superPool.Exec(ctx, `
		INSERT INTO mooring_photo_drafts (id, tenant_id, mooring_id, uploader_identity_id, source)
		VALUES ($1, $2, $3, $4, 'staff')`, uuid.New(), tidA, mooringB, identA)
	assertPgCodeConstraint(t, err, "23503", "mooring_photo_drafts_tenant_id_mooring_id_fkey")

	_, err = superPool.Exec(ctx, `
		INSERT INTO mooring_photo_drafts (id, tenant_id, mooring_id, uploader_identity_id, uploader_user_id, source)
		VALUES ($1, $2, $3, $4, $5, 'staff')`, uuid.New(), tidA, mooringA, identA, userB)
	assertPgCodeConstraint(t, err, "23503", "mooring_photo_drafts_tenant_id_uploader_user_id_fkey")

	// Verify CHECK constraints on mooring_message_photos, mooring_photo_drafts, and idempotency_key.
	_, err = superPool.Exec(ctx, `
		INSERT INTO mooring_message_photos (tenant_id, message_id, photo_id, position)
		VALUES ($1, $2, $3, -1)`, tidA, msgA, photoA)
	assertPgCodeConstraint(t, err, "23514", "mooring_message_photos_position_check")

	_, err = superPool.Exec(ctx, `
		INSERT INTO mooring_photo_drafts (id, tenant_id, mooring_id, uploader_identity_id, source)
		VALUES ($1, $2, $3, $4, 'other')`, uuid.New(), tidA, mooringA, identA)
	assertPgCodeConstraint(t, err, "23514", "mooring_photo_drafts_source_check")

	_, err = superPool.Exec(ctx, `
		INSERT INTO mooring_photo_drafts (id, tenant_id, mooring_id, uploader_identity_id, source, storage_key)
		VALUES ($1, $2, $3, $4, 'staff', 'wrong-prefix/a')`, uuid.New(), tidA, mooringA, identA)
	assertPgCodeConstraint(t, err, "23514", "mooring_photo_drafts_storage_key_check")

	_, err = superPool.Exec(ctx, `
		INSERT INTO mooring_photo_drafts (id, tenant_id, mooring_id, uploader_identity_id, source, ready_at)
		VALUES ($1, $2, $3, $4, 'staff', now())`, uuid.New(), tidA, mooringA, identA)
	assertPgCodeConstraint(t, err, "23514", "mooring_photo_drafts_check")

	_, err = superPool.Exec(ctx, `
		INSERT INTO mooring_photo_drafts (id, tenant_id, mooring_id, uploader_identity_id, source, size_bytes)
		VALUES ($1, $2, $3, $4, 'staff', 20971521)`, uuid.New(), tidA, mooringA, identA)
	assertPgCodeConstraint(t, err, "23514", "mooring_photo_drafts_size_bytes_check")

	_, err = superPool.Exec(ctx, `
		INSERT INTO mooring_messages (tenant_id, thread_id, author_role, author_name, body, idempotency_key)
		VALUES ($1, $2, 'staff', 'Staff', 'Blank key', '   ')`, tidA, threadA)
	assertPgCodeConstraint(t, err, "23514", "mooring_messages_idempotency_key_check")

	_, err = superPool.Exec(ctx, `
		INSERT INTO mooring_messages (tenant_id, thread_id, author_role, author_name, body, idempotency_key)
		VALUES ($1, $2, 'staff', 'Staff', 'Long key', $3)`, tidA, threadA, strings.Repeat("k", 129))
	assertPgCodeConstraint(t, err, "23514", "mooring_messages_idempotency_key_check")

	// Partial unique index on idempotency_key allows multiple NULLs, blocks duplicate (tenant, thread, role, key),
	// and allows the same key for a different author_role.
	if _, err := superPool.Exec(ctx, `
		INSERT INTO mooring_messages (tenant_id, thread_id, author_role, author_name, body, idempotency_key)
		VALUES ($1, $2, 'staff', 'Staff', 'Null 1', NULL), ($1, $2, 'staff', 'Staff', 'Null 2', NULL)`, tidA, threadA); err != nil {
		t.Fatalf("multiple NULL idempotency keys: %v", err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO mooring_messages (tenant_id, thread_id, author_role, author_name, body, idempotency_key)
		VALUES ($1, $2, 'staff', 'Staff', 'Key 1', 'idem-1')`, tidA, threadA); err != nil {
		t.Fatalf("insert idem-1 staff: %v", err)
	}
	_, err = superPool.Exec(ctx, `
		INSERT INTO mooring_messages (tenant_id, thread_id, author_role, author_name, body, idempotency_key)
		VALUES ($1, $2, 'staff', 'Staff', 'Key 1 dup', 'idem-1')`, tidA, threadA)
	assertPgCodeConstraint(t, err, "23505", "idx_mooring_messages_idempotency")
	if _, err := superPool.Exec(ctx, `
		INSERT INTO mooring_messages (tenant_id, thread_id, author_role, author_name, body, idempotency_key)
		VALUES ($1, $2, 'holder', 'Holder A', 'Holder idem-1', 'idem-1')`, tidA, threadA); err != nil {
		t.Fatalf("same key under different author_role should succeed: %v", err)
	}

	// Verify forced RLS isolation under harbor_app.
	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatalf("appPool: %v", err)
	}
	defer appPool.Close()
	appStore := db.NewStore(appPool)

	draftA := uuid.New()
	if err := appStore.WithTenantTx(ctx, tidA, func(q *gen.Queries) error {
		if e := q.InsertMooringMessagePhoto(ctx, gen.InsertMooringMessagePhotoParams{
			TenantID: tidA, MessageID: msgA, PhotoID: photoA, Position: 0,
		}); e != nil {
			return e
		}
		_, e := q.ReserveMooringPhotoDraft(ctx, gen.ReserveMooringPhotoDraftParams{
			ID: draftA, TenantID: tidA, MooringID: mooringA, UploaderIdentityID: identA,
			Source: "staff", StorageKey: "mooring-photo-drafts/a/d1", ThumbStorageKey: "mooring-photo-drafts/a/d1.thumb.jpg",
			ContentHash: strings.Repeat("a", 64), ContentType: "image/jpeg", SizeBytes: 100, Width: 10, Height: 10,
		})
		return e
	}); err != nil {
		t.Fatalf("app role insert tidA: %v", err)
	}

	// Scoped to tidB, harbor_app sees 0 rows from tidA and cannot forge tidA rows.
	if err := appStore.WithTenantTx(ctx, tidB, func(q *gen.Queries) error {
		photos, e := q.ListMooringMessagePhotosByMessageID(ctx, msgA)
		if e != nil {
			return e
		}
		if len(photos) != 0 {
			t.Fatalf("RLS leak: tidB saw %d mooring_message_photos from tidA", len(photos))
		}
		n, e := q.CountMooringPhotoDraftsForUploader(ctx, identA)
		if e != nil {
			return e
		}
		if n != 0 {
			t.Fatalf("RLS leak: tidB saw %d mooring_photo_drafts from tidA", n)
		}
		return nil
	}); err != nil {
		t.Fatalf("app role read tidB: %v", err)
	}
	err = appStore.WithTenantTx(ctx, tidB, func(q *gen.Queries) error {
		return q.InsertMooringMessagePhoto(ctx, gen.InsertMooringMessagePhotoParams{
			TenantID: tidA, MessageID: msgA, PhotoID: photoA, Position: 1,
		})
	})
	if err == nil || (!strings.Contains(strings.ToLower(err.Error()), "row-level security") && !strings.Contains(strings.ToLower(err.Error()), "policy")) {
		t.Fatalf("expected RLS WITH CHECK violation on mooring_message_photos, got %v", err)
	}
	err = appStore.WithTenantTx(ctx, tidB, func(q *gen.Queries) error {
		_, e := q.ReserveMooringPhotoDraft(ctx, gen.ReserveMooringPhotoDraftParams{
			ID: uuid.New(), TenantID: tidA, MooringID: mooringA, UploaderIdentityID: identA,
			Source: "staff", StorageKey: "mooring-photo-drafts/a/forge", ThumbStorageKey: "mooring-photo-drafts/a/forge.thumb.jpg",
			ContentHash: strings.Repeat("b", 64), ContentType: "image/jpeg", SizeBytes: 100, Width: 10, Height: 10,
		})
		return e
	})
	if err == nil || (!strings.Contains(strings.ToLower(err.Error()), "row-level security") && !strings.Contains(strings.ToLower(err.Error()), "policy")) {
		t.Fatalf("expected RLS WITH CHECK violation on mooring_photo_drafts, got %v", err)
	}

	// Verify 0178 down rollback guards refuse data loss.
	assertIntegrationRollbackGuard(t, superPool, "0178_mooring_message_photos.down.sql", "unpublished mooring photo drafts remain")

	if _, err := superPool.Exec(ctx, `UPDATE mooring_photo_drafts SET committed_at = now() WHERE id = $1`, draftA); err != nil {
		t.Fatalf("commit draftA: %v", err)
	}
	assertIntegrationRollbackGuard(t, superPool, "0178_mooring_message_photos.down.sql", "mooring_photos contains message photos")

	// Clear message-kind photo, then down migration succeeds cleanly and preserves pre-0178 rows.
	if _, err := superPool.Exec(ctx, `DELETE FROM mooring_photos WHERE id = $1`, msgPhotoA); err != nil {
		t.Fatalf("delete msgPhotoA: %v", err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("migrate 0178 down: %v", err)
	}
	version, dirty, err = m.Version()
	if err != nil || dirty || version != prev {
		t.Fatalf("after 0178 down: version=%d want=%d dirty=%v err=%v", version, prev, dirty, err)
	}
	for _, tbl := range []string{"mooring_photo_drafts", "mooring_message_photos"} {
		var exists bool
		if err := superPool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, tbl).Scan(&exists); err != nil || exists {
			t.Fatalf("%s should be dropped after down: exists=%v err=%v", tbl, exists, err)
		}
	}
	var colExists bool
	if err := superPool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema='public' AND table_name='mooring_messages' AND column_name='idempotency_key')`).Scan(&colExists); err != nil || colExists {
		t.Fatalf("mooring_messages.idempotency_key should be dropped after down: exists=%v err=%v", colExists, err)
	}
	// Restored kind check refuses 'message'.
	_, err = superPool.Exec(ctx, `
		INSERT INTO mooring_photos (tenant_id, mooring_id, kind, storage_key, thumb_storage_key, content_type, size_bytes, width, height)
		VALUES ($1, $2, 'message', 'k2', 'k2.thumb.jpg', 'image/jpeg', 1, 1, 1)`, tidA, mooringA)
	assertPgCodeConstraint(t, err, "23514", "mooring_photos_kind_check")

	// Pre-0178 data still intact.
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM mooring_photos WHERE id IN ($1, $2)`, photoA, photoB).Scan(&prePhotos); err != nil || prePhotos != 2 {
		t.Fatalf("pre-0178 mooring_photos after down: count=%d err=%v", prePhotos, err)
	}
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM mooring_messages WHERE id IN ($1, $2)`, msgA, msgB).Scan(&preMsgs); err != nil || preMsgs != 2 {
		t.Fatalf("pre-0178 mooring_messages after down: count=%d err=%v", preMsgs, err)
	}

	// Re-up cleanly to 178.
	if err := m.Steps(1); err != nil {
		t.Fatalf("migrate 0178 re-up: %v", err)
	}
	version, dirty, err = m.Version()
	if err != nil || dirty || version != 178 {
		t.Fatalf("after 0178 re-up: version=%d dirty=%v err=%v", version, dirty, err)
	}
}
