package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0143: authority_sources and authority_research_state platform tables (#426).
// Verifies up, down, re-up, relrowsecurity = false, CHECK/FK constraints, and harbor_app CRUD.
func TestMigration0143AuthoritySourceChecks(t *testing.T) {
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

	if err := m.Migrate(142); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 142: %v", err)
	}
	for _, tbl := range []string{"authority_sources", "authority_research_state"} {
		if tableExists(tbl) {
			t.Fatalf("%s exists before 0143", tbl)
		}
	}

	if err := m.Steps(1); err != nil {
		t.Fatalf("0143 up: %v", err)
	}
	for _, tbl := range []string{"authority_sources", "authority_research_state"} {
		if !tableExists(tbl) {
			t.Fatalf("%s missing after 0143 up", tbl)
		}
		var rls bool
		if err := super.QueryRow(ctx, `SELECT relrowsecurity FROM pg_class WHERE relname = $1`, tbl).Scan(&rls); err != nil || rls {
			t.Fatalf("%s relrowsecurity = %v (%v), want false", tbl, rls, err)
		}
	}

	if _, err := super.Exec(ctx, `
		INSERT INTO towns (geoid, name, state, suggested_slug, coastal, geom, display_geom)
		VALUES (
			'2500174385', 'Wellfleet', 'MA', 'wellfleet-ma', true,
			ST_Multi(ST_GeomFromText('POLYGON((-70.1 41.9,-70.0 41.9,-70.0 42.0,-70.1 42.0,-70.1 41.9))', 4326)),
			ST_Multi(ST_GeomFromText('POLYGON((-70.1 41.9,-70.0 41.9,-70.0 42.0,-70.1 42.0,-70.1 41.9))', 4326))
		)`); err != nil {
		t.Fatalf("seed town: %v", err)
	}

	app, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	var srcID string
	if err := app.QueryRow(ctx, `
		INSERT INTO authority_sources (url, etag, content_hash, content_type, format, last_status, last_checked_at)
		VALUES ('https://www.wellfleet-ma.gov/harbormaster', '"v1"', 'abc123', 'text/html', 'html', 200, now())
		RETURNING id::text`).Scan(&srcID); err != nil {
		t.Fatalf("insert authority_sources as harbor_app: %v", err)
	}
	if _, err := app.Exec(ctx, `
		INSERT INTO authority_research_state (town_geoid, source_changed_at, source_change_reason)
		VALUES ('2500174385', now(), 'Source content changed')`); err != nil {
		t.Fatalf("insert authority_research_state as harbor_app: %v", err)
	}

	// Verify towns grants were not widened (harbor_app still cannot INSERT/DELETE towns).
	if _, err := app.Exec(ctx, `DELETE FROM towns WHERE geoid = '2500174385'`); err == nil {
		t.Fatal("harbor_app unexpectedly allowed to delete towns")
	}

	// Verify CHECK constraints and FK on authority_sources and authority_research_state.
	badStmts := map[string]string{
		"non-http url":        `INSERT INTO authority_sources (url) VALUES ('ftp://wellfleet-ma.gov/harbor')`,
		"duplicate url":       `INSERT INTO authority_sources (url) VALUES ('https://www.wellfleet-ma.gov/harbormaster')`,
		"bad format":          `INSERT INTO authority_sources (url, format) VALUES ('https://www.wellfleet-ma.gov/other', 'doc')`,
		"negative errorCount": `INSERT INTO authority_sources (url, error_count) VALUES ('https://www.wellfleet-ma.gov/err', -1)`,
		"unknown town":        `INSERT INTO authority_research_state (town_geoid) VALUES ('9999999999')`,
	}
	for name, stmt := range badStmts {
		if _, err := app.Exec(ctx, stmt); err == nil {
			t.Fatalf("%s: database accepted invalid row", name)
		}
	}

	if _, err := app.Exec(ctx, `DELETE FROM authority_sources WHERE id = $1::uuid`, srcID); err != nil {
		t.Fatalf("delete authority_sources as harbor_app: %v", err)
	}
	if _, err := app.Exec(ctx, `DELETE FROM authority_research_state WHERE town_geoid = '2500174385'`); err != nil {
		t.Fatalf("delete authority_research_state as harbor_app: %v", err)
	}

	// Down drops both tables cleanly.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("0143 down: %v", err)
	}
	for _, tbl := range []string{"authority_sources", "authority_research_state"} {
		if tableExists(tbl) {
			t.Fatalf("%s still exists after 0143 down", tbl)
		}
	}

	// Re-apply 0143 cleanly.
	if err := m.Steps(1); err != nil {
		t.Fatalf("0143 up again: %v", err)
	}
	for _, tbl := range []string{"authority_sources", "authority_research_state"} {
		if !tableExists(tbl) {
			t.Fatalf("%s missing after re-up", tbl)
		}
	}
}
