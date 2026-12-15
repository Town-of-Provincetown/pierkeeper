package db_test

import (
	"context"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0142: authority_research_submissions platform table (#425).
// Verifies up, down, relrowsecurity = false, CHECK constraints, and harbor_app CRUD.
func TestMigration0142AuthorityResearchSubmissions(t *testing.T) {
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

	tableExists := func() bool {
		t.Helper()
		var exists bool
		if err := super.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM pg_class
				WHERE relname = 'authority_research_submissions' AND relkind = 'r'
			)`).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		return exists
	}

	if err := m.Migrate(141); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 141: %v", err)
	}
	if tableExists() {
		t.Fatal("authority_research_submissions exists before 0142")
	}

	if err := m.Steps(1); err != nil {
		t.Fatalf("0142 up: %v", err)
	}
	if !tableExists() {
		t.Fatal("authority_research_submissions missing after 0142 up")
	}

	var rls bool
	if err := super.QueryRow(ctx, `SELECT relrowsecurity FROM pg_class WHERE relname = 'authority_research_submissions'`).Scan(&rls); err != nil || rls {
		t.Fatalf("relrowsecurity = %v (%v), want false", rls, err)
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

	var keyID string
	if err := super.QueryRow(ctx, `
		INSERT INTO tracker_api_keys (name, scope, token_hash, hint, created_by_name)
		VALUES ('Research bot', 'research', $1, '1234', 'ops@harbor.app')
		RETURNING id::text`, strings.Repeat("a", 64)).Scan(&keyID); err != nil {
		t.Fatalf("seed key: %v", err)
	}

	app, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	var subID string
	if err := app.QueryRow(ctx, `
		INSERT INTO authority_research_submissions (
			town_geoid, api_key_id, actor_name, facts_proposed, facts_confirmed, fields_proposed,
			not_found_fields, notes, payload
		) VALUES (
			'2500174385', $1::uuid, 'Research bot (API key)', 3, 1, 0,
			'["slips.waitlist"]'::jsonb, 'Checked harbor page.', '{"notes":"Checked harbor page."}'::jsonb
		) RETURNING id::text`, keyID).Scan(&subID); err != nil {
		t.Fatalf("insert submission as harbor_app: %v", err)
	}

	badStmts := map[string]string{
		"negative facts_proposed":  `INSERT INTO authority_research_submissions (town_geoid, facts_proposed) VALUES ('2500174385', -1)`,
		"negative facts_confirmed": `INSERT INTO authority_research_submissions (town_geoid, facts_confirmed) VALUES ('2500174385', -1)`,
		"negative fields_proposed": `INSERT INTO authority_research_submissions (town_geoid, fields_proposed) VALUES ('2500174385', -1)`,
		"not_found object":         `INSERT INTO authority_research_submissions (town_geoid, not_found_fields) VALUES ('2500174385', '{}'::jsonb)`,
		"payload array":            `INSERT INTO authority_research_submissions (town_geoid, payload) VALUES ('2500174385', '[]'::jsonb)`,
		"unknown town":             `INSERT INTO authority_research_submissions (town_geoid) VALUES ('9999999999')`,
	}
	for name, stmt := range badStmts {
		if _, err := app.Exec(ctx, stmt); err == nil {
			t.Fatalf("%s: database accepted invalid row", name)
		}
	}

	if _, err := app.Exec(ctx, `DELETE FROM authority_research_submissions WHERE id = $1::uuid`, subID); err != nil {
		t.Fatalf("delete submission as harbor_app: %v", err)
	}

	// Down drops the table cleanly.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("0142 down: %v", err)
	}
	if tableExists() {
		t.Fatal("authority_research_submissions still exists after 0142 down")
	}

	// Re-apply 0142 cleanly.
	if err := m.Steps(1); err != nil {
		t.Fatalf("0142 up again: %v", err)
	}
	if !tableExists() {
		t.Fatal("authority_research_submissions missing after re-up")
	}
}
