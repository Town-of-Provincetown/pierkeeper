package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0162SoftDeletePatonsSurveys proves migration 0162 adds removed_at to
// waterfront_structures, patons, paton_check_photos, depth_surveys, sonar_surveys, and
// survey_vector_features, refuses down while soft-deleted rows exist, and round-trips cleanly.
func TestMigration0162SoftDeletePatonsSurveys(t *testing.T) {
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

	tables := []string{
		"waterfront_structures",
		"patons",
		"paton_check_photos",
		"depth_surveys",
		"sonar_surveys",
		"survey_vector_features",
	}

	if err := m.Migrate(161); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 161: %v", err)
	}
	for _, tbl := range tables {
		if columnExists(ctx, t, super, tbl, "removed_at") {
			t.Fatalf("before 0162, %s.removed_at already exists", tbl)
		}
	}

	if err := m.Migrate(162); err != nil {
		t.Fatalf("0162 up: %v", err)
	}
	for _, tbl := range tables {
		if !columnExists(ctx, t, super, tbl, "removed_at") {
			t.Fatalf("after 0162 up, %s.removed_at is missing", tbl)
		}
	}

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	var tid, wsID, patonID, chkID, photoID, depthID, sonarID, featID string
	must(super.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('t162', 'T162') RETURNING id::text`).Scan(&tid))
	must(super.QueryRow(ctx, `
		INSERT INTO waterfront_structures (tenant_id, name, kind, geom, top_elevation_m)
		VALUES ($1, 'Main Pier', 'pier_deck', ST_SetSRID(ST_GeomFromText('POLYGON((-70.18 42.05,-70.17 42.05,-70.17 42.06,-70.18 42.06,-70.18 42.05))'), 4326), 2.5)
		RETURNING id::text`, tid).Scan(&wsID))
	must(super.QueryRow(ctx, `
		INSERT INTO patons (tenant_id, aid_name, permitted_point)
		VALUES ($1, 'Buoy 1', ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326))
		RETURNING id::text`, tid).Scan(&patonID))
	must(super.QueryRow(ctx, `
		INSERT INTO paton_checks (tenant_id, paton_id, observed_point, distance_m, checked_at, status)
		VALUES ($1, $2, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 0, now(), 'on_station')
		RETURNING id::text`, tid, patonID).Scan(&chkID))
	must(super.QueryRow(ctx, `
		INSERT INTO paton_check_photos (tenant_id, paton_id, check_id, storage_key, thumb_storage_key, content_type, size_bytes, width, height)
		VALUES ($1, $2, $3, 'k162', 't162', 'image/png', 100, 10, 10)
		RETURNING id::text`, tid, patonID, chkID).Scan(&photoID))
	must(super.QueryRow(ctx, `
		INSERT INTO depth_surveys (tenant_id, name, source_srid)
		VALUES ($1, 'Depth 162', 6348)
		RETURNING id::text`, tid).Scan(&depthID))
	must(super.QueryRow(ctx, `
		INSERT INTO sonar_surveys (tenant_id, name, source_srid)
		VALUES ($1, 'Sonar 162', 6348)
		RETURNING id::text`, tid).Scan(&sonarID))
	must(super.QueryRow(ctx, `
		INSERT INTO survey_vector_features (tenant_id, kind, geom)
		VALUES ($1, 'eelgrass', ST_SetSRID(ST_GeomFromText('LINESTRING(-70.18 42.05,-70.17 42.06)'), 4326))
		RETURNING id::text`, tid).Scan(&featID))

	// Soft-delete one table at a time and verify 0162 down refuses while any soft-deleted row exists.
	updates := []struct {
		tbl string
		id  string
	}{
		{"waterfront_structures", wsID},
		{"paton_check_photos", photoID},
		{"patons", patonID},
		{"depth_surveys", depthID},
		{"sonar_surveys", sonarID},
		{"survey_vector_features", featID},
	}
	for _, u := range updates {
		_, err = super.Exec(ctx, `UPDATE `+u.tbl+` SET removed_at = now() WHERE id = $1`, u.id)
		must(err)
		if err := m.Migrate(161); err == nil {
			t.Fatalf("0162 down must refuse while %s has removed rows", u.tbl)
		}
		must(m.Force(162))
		_, err = super.Exec(ctx, `UPDATE `+u.tbl+` SET removed_at = NULL WHERE id = $1`, u.id)
		must(err)
	}

	if err := m.Migrate(161); err != nil {
		t.Fatalf("0162 down: %v", err)
	}
	for _, tbl := range tables {
		if columnExists(ctx, t, super, tbl, "removed_at") {
			t.Fatalf("after 0162 down, %s.removed_at still exists", tbl)
		}
	}
	if err := m.Migrate(162); err != nil {
		t.Fatalf("0162 up again: %v", err)
	}
}
