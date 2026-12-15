package db_test

import (
	"context"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0145: authority_logos platform table (#445).
// Verifies up, down, re-up, relrowsecurity = false, partial unique indexes, CHECK constraints, and harbor_app CRUD.
func TestMigration0145AuthorityLogos(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	super, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer super.Close()

	tableExists := func(name string) bool {
		t.Helper()
		var exists bool
		if err := super.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM pg_class
				WHERE relname = $1 AND relkind = 'r'
			)`, name).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		return exists
	}

	if err := m.Migrate(144); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 144: %v", err)
	}
	if tableExists("authority_logos") {
		t.Fatal("authority_logos exists before 0145")
	}

	if err := m.Steps(1); err != nil {
		t.Fatalf("0145 up: %v", err)
	}
	if !tableExists("authority_logos") {
		t.Fatal("authority_logos missing after 0145 up")
	}
	var rls bool
	if err := super.QueryRow(ctx, `SELECT relrowsecurity FROM pg_class WHERE relname = 'authority_logos'`).Scan(&rls); err != nil || rls {
		t.Fatalf("authority_logos relrowsecurity = %v (%v), want false", rls, err)
	}

	const poly = `ST_Multi(ST_GeomFromText('POLYGON((-70.1 41.9,-70.0 41.9,-70.0 42.0,-70.1 42.0,-70.1 41.9))', 4326))`
	if _, err := super.Exec(ctx, `
		INSERT INTO towns (geoid, name, state, census_kind, suggested_slug, coastal, hidden, geom, display_geom)
		VALUES ('2500174385', 'Wellfleet', 'MA', 'town', 'wellfleet-ma', true, false, `+poly+`, `+poly+`)
	`); err != nil {
		t.Fatal(err)
	}

	app, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	sha1 := strings.Repeat("a", 64)
	sha2 := strings.Repeat("b", 64)
	var id1 string
	if err := app.QueryRow(ctx, `
		INSERT INTO authority_logos (town_geoid, state, storage_key, content_type, byte_size, sha256, width, height, source_url, source_kind)
		VALUES ('2500174385', 'approved', 'authority-logos/2500174385/1.png', 'image/png', 1024, $1, 64, 64, 'https://www.wellfleet-ma.gov/logo.png', 'official')
		RETURNING id::text`, sha1).Scan(&id1); err != nil {
		t.Fatalf("insert approved logo as harbor_app: %v", err)
	}

	// Partial unique index prevents a second approved logo for the same town, while allowing one proposed logo.
	if _, err := app.Exec(ctx, `
		INSERT INTO authority_logos (town_geoid, state, storage_key, content_type, byte_size, sha256)
		VALUES ('2500174385', 'approved', 'authority-logos/2500174385/2.png', 'image/png', 512, $1)`, sha2); err == nil {
		t.Fatal("expected unique violation for second approved logo")
	}
	var id2 string
	if err := app.QueryRow(ctx, `
		INSERT INTO authority_logos (town_geoid, state, storage_key, content_type, byte_size, sha256)
		VALUES ('2500174385', 'proposed', 'authority-logos/2500174385/2.png', 'image/png', 512, $1)
		RETURNING id::text`, sha2).Scan(&id2); err != nil {
		t.Fatalf("insert proposed logo alongside approved: %v", err)
	}
	if _, err := app.Exec(ctx, `
		INSERT INTO authority_logos (town_geoid, state, storage_key, content_type, byte_size, sha256)
		VALUES ('2500174385', 'proposed', 'authority-logos/2500174385/3.png', 'image/png', 512, $1)`, sha2); err == nil {
		t.Fatal("expected unique violation for second proposed logo")
	}

	// Invalid values are rejected by CHECK constraints.
	badStmts := map[string]string{
		"bad state":        `INSERT INTO authority_logos (town_geoid, state, storage_key, content_type, byte_size, sha256) VALUES ('2500174385', 'pending', 'k', 'image/png', 10, '` + sha1 + `')`,
		"bad content_type": `INSERT INTO authority_logos (town_geoid, state, storage_key, content_type, byte_size, sha256) VALUES ('2500174385', 'rejected', 'k', 'text/html', 10, '` + sha1 + `')`,
		"zero byte_size":   `INSERT INTO authority_logos (town_geoid, state, storage_key, content_type, byte_size, sha256) VALUES ('2500174385', 'rejected', 'k', 'image/png', 0, '` + sha1 + `')`,
		"bad sha256":       `INSERT INTO authority_logos (town_geoid, state, storage_key, content_type, byte_size, sha256) VALUES ('2500174385', 'rejected', 'k', 'image/png', 10, 'not-hex')`,
		"bad source_url":   `INSERT INTO authority_logos (town_geoid, state, storage_key, content_type, byte_size, sha256, source_url) VALUES ('2500174385', 'rejected', 'k', 'image/png', 10, '` + sha1 + `', 'javascript:alert(1)')`,
	}
	for name, stmt := range badStmts {
		if _, err := app.Exec(ctx, stmt); err == nil {
			t.Fatalf("%s: database accepted invalid row", name)
		}
	}

	// Update and delete work for harbor_app.
	if _, err := app.Exec(ctx, `UPDATE authority_logos SET state = 'rejected' WHERE id = $1::uuid`, id2); err != nil {
		t.Fatalf("update as harbor_app: %v", err)
	}
	if _, err := app.Exec(ctx, `DELETE FROM authority_logos WHERE id = $1::uuid`, id1); err != nil {
		t.Fatalf("delete as harbor_app: %v", err)
	}

	// Down drops table cleanly.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("0145 down: %v", err)
	}
	if tableExists("authority_logos") {
		t.Fatal("authority_logos still exists after 0145 down")
	}

	// Re-apply 0145 cleanly.
	if err := m.Steps(1); err != nil {
		t.Fatalf("0145 up again: %v", err)
	}
	if !tableExists("authority_logos") {
		t.Fatal("authority_logos missing after re-up")
	}
}
