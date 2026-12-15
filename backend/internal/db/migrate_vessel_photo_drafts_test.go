package db_test

import (
	"context"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"
	"testing"
)

func TestVesselPhotoDraftMigration(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()
	if err := m.Migrate(98); err != nil && err != migrate.ErrNoChange {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := m.Steps(1); err != nil {
		t.Fatal(err)
	}
	version, dirty, err := m.Version()
	if err != nil || version != 99 || dirty {
		t.Fatalf("integrated version=%d dirty=%v: %v", version, dirty, err)
	}
	var forced bool
	if err := pool.QueryRow(ctx, "SELECT relrowsecurity AND relforcerowsecurity FROM pg_class WHERE relname='vessel_photo_drafts'").Scan(&forced); err != nil || !forced {
		t.Fatal("draft RLS", forced, err)
	}
	var draftID, vesselID string
	if err := pool.QueryRow(ctx, `WITH
 t AS (INSERT INTO tenants(slug,name) VALUES('draft-migration','Draft migration') RETURNING id),
 i AS (INSERT INTO identities(email,status) VALUES('draft-migration@example.test','active') RETURNING id),
 vt AS (INSERT INTO vessel_types(tenant_id,name,slug) SELECT t.id,'Kayak','kayak' FROM t RETURNING id),
 v AS (INSERT INTO vessels(origin_tenant_id,identity_id,vessel_type_id,name,length_ft) SELECT t.id,i.id,vt.id,'Keep this vessel',12 FROM t,i,vt RETURNING id),
 p AS (INSERT INTO vessel_photos(vessel_id,source,uploader_identity_id,shared_with_owner,storage_key,thumb_storage_key,content_type,size_bytes,width,height)
 SELECT v.id,'owner',i.id,true,'keep-existing','keep-existing-thumb','image/png',1,1,1 FROM v,i)
 INSERT INTO vessel_photo_drafts(id,tenant_id,vessel_id,uploader_identity_id,source)
 SELECT gen_random_uuid(),t.id,v.id,i.id,'owner' FROM t,v,i RETURNING id::text,vessel_id::text`).Scan(&draftID, &vesselID); err != nil {
		t.Fatal(err)
	}
	assertIntegrationRollbackGuard(t, pool, "0099_vessel_photo_drafts.down.sql", "unpublished photo drafts remain")
	if _, err := pool.Exec(ctx, "UPDATE vessel_photo_drafts SET committed_at=now() WHERE id=$1", draftID); err != nil {
		t.Fatal(err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatal(err)
	}
	version, dirty, err = m.Version()
	if err != nil || version != 98 || dirty {
		t.Fatalf("down version=%d dirty=%v: %v", version, dirty, err)
	}
	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM vessel_photos WHERE vessel_id=$1 AND storage_key='keep-existing'", vesselID).Scan(&count); err != nil || count != 1 {
		t.Fatal("down altered a published photo", count, err)
	}
	if err := m.Steps(1); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM vessel_photo_drafts").Scan(&count); err != nil || count != 0 {
		t.Fatal("up after down", count, err)
	}
}
