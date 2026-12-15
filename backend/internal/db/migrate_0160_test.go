package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0160SoftDeleteMedia proves migration 0160 adds removed_at to vessel_photos,
// mooring_photos, and attachments, refuses down individually while any table has soft-deleted
// rows, and round-trips cleanly once none remain.
func TestMigration0160SoftDeleteMedia(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()
	super, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer super.Close()

	if err := m.Migrate(159); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 159: %v", err)
	}
	for _, tbl := range []string{"vessel_photos", "mooring_photos", "attachments"} {
		if columnExists(ctx, t, super, tbl, "removed_at") {
			t.Fatalf("before 0160, %s.removed_at already exists", tbl)
		}
	}

	if err := m.Migrate(160); err != nil {
		t.Fatalf("0160 up: %v", err)
	}
	for _, tbl := range []string{"vessel_photos", "mooring_photos", "attachments"} {
		if !columnExists(ctx, t, super, tbl, "removed_at") {
			t.Fatalf("after 0160 up, %s.removed_at is missing", tbl)
		}
	}

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	var tid, iid, vtid, vid, mid, vpID, mpID, attID string
	must(super.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('t160', 'T160') RETURNING id::text`).Scan(&tid))
	must(super.QueryRow(ctx, `INSERT INTO identities (status) VALUES ('active') RETURNING id::text`).Scan(&iid))
	must(super.QueryRow(ctx, `INSERT INTO vessel_types (tenant_id, name, slug) VALUES ($1, 'Skiff', 'skiff') RETURNING id::text`, tid).Scan(&vtid))
	must(super.QueryRow(ctx, `INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		VALUES ($1, $2, $3, 'Skiff', 'skiff', 'Yak', 12) RETURNING id::text`, iid, tid, vtid).Scan(&vid))
	must(super.QueryRow(ctx, `INSERT INTO moorings (tenant_id, geom, status, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 'available', 'M-160') RETURNING id::text`, tid).Scan(&mid))

	must(super.QueryRow(ctx, `INSERT INTO vessel_photos (vessel_id, source, storage_key, thumb_storage_key, content_type, size_bytes, width, height)
		VALUES ($1, 'owner', 'vp/k', 'vp/t', 'image/jpeg', 100, 10, 10) RETURNING id::text`, vid).Scan(&vpID))
	must(super.QueryRow(ctx, `INSERT INTO mooring_photos (tenant_id, mooring_id, kind, storage_key, thumb_storage_key, content_type, size_bytes, width, height)
		VALUES ($1, $2, 'hardware', 'mp/k', 'mp/t', 'image/jpeg', 100, 10, 10) RETURNING id::text`, tid, mid).Scan(&mpID))
	must(super.QueryRow(ctx, `INSERT INTO attachments (tenant_id, entity_type, entity_id, storage_key, thumb_storage_key, content_type, size_bytes, width, height)
		VALUES ($1, 'inventory_node', gen_random_uuid(), 'att/k', 'att/t', 'image/jpeg', 100, 10, 10) RETURNING id::text`, tid).Scan(&attID))

	// Down refuses when each table individually holds a soft-deleted row.
	for _, tc := range []struct {
		tbl string
		id  string
	}{
		{"vessel_photos", vpID},
		{"mooring_photos", mpID},
		{"attachments", attID},
	} {
		_, err = super.Exec(ctx, `UPDATE `+tc.tbl+` SET removed_at = now() WHERE id = $1`, tc.id)
		must(err)
		if err := m.Migrate(159); err == nil {
			t.Fatalf("0160 down must refuse while %s has removed_at set", tc.tbl)
		}
		must(m.Force(160))
		_, err = super.Exec(ctx, `UPDATE `+tc.tbl+` SET removed_at = NULL WHERE id = $1`, tc.id)
		must(err)
	}

	if err := m.Migrate(159); err != nil {
		t.Fatalf("0160 down: %v", err)
	}
	for _, tbl := range []string{"vessel_photos", "mooring_photos", "attachments"} {
		if columnExists(ctx, t, super, tbl, "removed_at") {
			t.Fatalf("after 0160 down, %s.removed_at still exists", tbl)
		}
	}
	if err := m.Migrate(160); err != nil {
		t.Fatalf("0160 up again: %v", err)
	}
}
