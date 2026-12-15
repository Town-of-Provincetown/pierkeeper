package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestVesselPhotosMigration applies 0084 and checks the table, the two vessel columns, the
// CHECKs, the hero FK, and that the down migration round-trips but refuses to drop data.
func TestVesselPhotosMigration(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, superDSN)
	defer closeM()
	if err := m.Migrate(84); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 84: %v", err)
	}
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	var rls bool
	if err := pool.QueryRow(ctx, `SELECT relrowsecurity FROM pg_class WHERE relname='vessel_photos'`).Scan(&rls); err != nil {
		t.Fatalf("vessel_photos missing: %v", err)
	}
	if rls {
		t.Fatal("vessel_photos is global: it must not have RLS")
	}
	for _, col := range []string{"removed_at", "hero_photo_id"} {
		var ok bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_name='vessels' AND column_name=$1)`, col).Scan(&ok); err != nil || !ok {
			t.Fatalf("vessels.%s missing: %v", col, err)
		}
	}

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// Fixture: a tenant, an identity, a vessel type and a vessel.
	var tid, iid, vtid, vid string
	must(pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('t84','T84') RETURNING id::text`).Scan(&tid))
	must(pool.QueryRow(ctx, `INSERT INTO identities (email, status) VALUES ('v84@x.test','active') RETURNING id::text`).Scan(&iid))
	must(pool.QueryRow(ctx, `INSERT INTO vessel_types (tenant_id, name, slug) VALUES ($1,'Kayak','kayak') RETURNING id::text`, tid).Scan(&vtid))
	must(pool.QueryRow(ctx, `INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		VALUES ($1,$2,$3,'Kayak','kayak','Yak',12) RETURNING id::text`, iid, tid, vtid).Scan(&vid))

	// The CHECKs: an owner photo with a tenant, a harbormaster photo without one.
	if _, err := pool.Exec(ctx, `INSERT INTO vessel_photos (vessel_id, source, tenant_id, storage_key, thumb_storage_key, content_type, size_bytes, width, height)
		VALUES ($1,'owner',$2,'k','t','image/jpeg',1,1,1)`, vid, tid); err == nil {
		t.Fatal("an owner photo must not carry a tenant")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO vessel_photos (vessel_id, source, storage_key, thumb_storage_key, content_type, size_bytes, width, height)
		VALUES ($1,'harbormaster','k','t','image/jpeg',1,1,1)`, vid); err == nil {
		t.Fatal("a harbormaster photo must carry a tenant")
	}
	var pid string
	must(pool.QueryRow(ctx, `INSERT INTO vessel_photos (vessel_id, source, uploader_identity_id, storage_key, thumb_storage_key, content_type, size_bytes, width, height)
		VALUES ($1,'owner',$2,'k','t','image/jpeg',1,1,1) RETURNING id::text`, vid, iid).Scan(&pid))
	must(pool.QueryRow(ctx, `UPDATE vessels SET hero_photo_id=$2 WHERE id=$1 RETURNING id::text`, vid, pid).Scan(&vid))

	// Down refuses while a photo exists. The refusal rolls the file back and leaves the
	// version dirty; Force clears it.
	if err := m.Steps(-1); err == nil {
		t.Fatal("0084 down must refuse while a photo exists")
	}
	must(m.Force(84))
	var deleted string
	must(pool.QueryRow(ctx, `DELETE FROM vessel_photos RETURNING vessel_id::text`).Scan(&deleted))
	// Deleting the hero cleared the pointer.
	var hero *string
	must(pool.QueryRow(ctx, `SELECT hero_photo_id::text FROM vessels WHERE id=$1`, vid).Scan(&hero))
	if hero != nil {
		t.Fatal("deleting the hero photo must clear vessels.hero_photo_id")
	}
	must(pool.QueryRow(ctx, `UPDATE vessels SET removed_at=now() WHERE id=$1 RETURNING id::text`, vid).Scan(&vid))
	if err := m.Steps(-1); err == nil {
		t.Fatal("0084 down must refuse while a vessel is removed")
	}
	must(m.Force(84))
	must(pool.QueryRow(ctx, `UPDATE vessels SET removed_at=NULL WHERE id=$1 RETURNING id::text`, vid).Scan(&vid))
	if err := m.Steps(-1); err != nil {
		t.Fatalf("0084 down: %v", err)
	}
	var exists bool
	must(pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_class WHERE relname='vessel_photos')`).Scan(&exists))
	if exists {
		t.Fatal("down must drop vessel_photos")
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("0084 up again: %v", err)
	}
}
