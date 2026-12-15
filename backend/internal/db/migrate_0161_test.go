package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0161SoftDeleteSpatialMoorings proves migration 0161 adds removed_at to harbors,
// restricted_areas, mooring_fields, and moorings, refuses down while removed rows exist, and
// round-trips cleanly.
func TestMigration0161SoftDeleteSpatialMoorings(t *testing.T) {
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

	if err := m.Migrate(160); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 160: %v", err)
	}
	tables := []string{"harbors", "restricted_areas", "mooring_fields", "moorings"}
	for _, tbl := range tables {
		if columnExists(ctx, t, super, tbl, "removed_at") {
			t.Fatalf("before 0161, %s.removed_at already exists", tbl)
		}
	}

	if err := m.Migrate(161); err != nil {
		t.Fatalf("0161 up: %v", err)
	}
	for _, tbl := range tables {
		if !columnExists(ctx, t, super, tbl, "removed_at") {
			t.Fatalf("after 0161 up, %s.removed_at is missing", tbl)
		}
	}

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var tid, hID, rID, fID, mID string
	must(super.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('t161', 'T161') RETURNING id::text`).Scan(&tid))
	must(super.QueryRow(ctx, `INSERT INTO harbors (tenant_id, name, geom) VALUES ($1, 'Main Harbor', ST_GeomFromText('MULTIPOLYGON(((-70.19 42.04,-70.17 42.04,-70.17 42.06,-70.19 42.06,-70.19 42.04)))', 4326)) RETURNING id::text`, tid).Scan(&hID))
	must(super.QueryRow(ctx, `INSERT INTO restricted_areas (tenant_id, name, geom) VALUES ($1, 'Swim Zone', ST_GeomFromText('POLYGON((-70.186 42.052,-70.184 42.052,-70.184 42.054,-70.186 42.054,-70.186 42.052))', 4326)) RETURNING id::text`, tid).Scan(&rID))
	must(super.QueryRow(ctx, `INSERT INTO mooring_fields (tenant_id, name, geom) VALUES ($1, 'Field A', ST_GeomFromText('POLYGON((-70.188 42.042,-70.172 42.042,-70.172 42.058,-70.188 42.058,-70.188 42.042))', 4326)) RETURNING id::text`, tid).Scan(&fID))
	must(super.QueryRow(ctx, `INSERT INTO moorings (tenant_id, label, geom) VALUES ($1, 'M-1', ST_GeomFromText('POINT(-70.18 42.05)', 4326)) RETURNING id::text`, tid).Scan(&mID))

	for _, tc := range []struct {
		tbl string
		id  string
	}{
		{"harbors", hID},
		{"restricted_areas", rID},
		{"mooring_fields", fID},
		{"moorings", mID},
	} {
		_, err = super.Exec(ctx, `UPDATE `+tc.tbl+` SET removed_at = now() WHERE id = $1`, tc.id)
		must(err)
		if err := m.Migrate(160); err == nil {
			t.Fatalf("0161 down must refuse while %s has removed_at set", tc.tbl)
		}
		must(m.Force(161))
		_, err = super.Exec(ctx, `UPDATE `+tc.tbl+` SET removed_at = NULL WHERE id = $1`, tc.id)
		must(err)
	}

	if err := m.Migrate(160); err != nil {
		t.Fatalf("0161 down: %v", err)
	}
	for _, tbl := range tables {
		if columnExists(ctx, t, super, tbl, "removed_at") {
			t.Fatalf("after 0161 down, %s.removed_at still exists", tbl)
		}
	}
	if err := m.Migrate(161); err != nil {
		t.Fatalf("0161 up again: %v", err)
	}
}
