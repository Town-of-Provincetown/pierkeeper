package db_test

import (
	"context"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

const square0108 = `ST_Multi(ST_MakeEnvelope(-70.25, 42.0, -70.1, 42.1, 4326))`

// Migration 0108 adds the towns (platform data), the one-row import record and the link from
// a municipality to its town. harbor_app reads the towns and sets a website, and nothing else.
func TestMigration0108Towns(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()
	if err := m.Migrate(108); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 108: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(sql string) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}

	exec(`INSERT INTO towns (geoid, name, state, geom, display_geom)
		VALUES ('2500155500', 'Provincetown', 'MA', ` + square0108 + `, ` + square0108 + `)`)
	exec(`INSERT INTO tenants (slug, name, town_geoid) VALUES ('provincetown', 'P', '2500155500'), ('truro', 'T', NULL)`)

	// One town has at most one municipality.
	if _, err := pool.Exec(ctx, `UPDATE tenants SET town_geoid = '2500155500' WHERE slug = 'truro'`); err == nil ||
		!strings.Contains(err.Error(), "tenants_town_geoid_key") {
		t.Fatalf("a second link must fail on tenants_town_geoid_key: %v", err)
	}
	// A municipality cannot point at a town that does not exist.
	if _, err := pool.Exec(ctx, `UPDATE tenants SET town_geoid = '2599999999' WHERE slug = 'truro'`); err == nil {
		t.Fatal("a link to a missing town must fail")
	}
	// The checks refuse a short geoid and a state outside New England.
	for _, bad := range []string{`('25001', 'X', 'MA')`, `('3600100000', 'Albany', 'NY')`} {
		if _, err := pool.Exec(ctx, `INSERT INTO towns (geoid, name, state, geom, display_geom)
			SELECT v.geoid, v.name, v.state, `+square0108+`, `+square0108+`
			FROM (VALUES `+bad+`) AS v (geoid, name, state)`); err == nil {
			t.Fatalf("towns accepted %s", bad)
		}
	}

	// harbor_app: SELECT and UPDATE on towns. Nothing on towns_import.
	for priv, want := range map[string]bool{"SELECT": true, "UPDATE": true, "INSERT": false, "DELETE": false} {
		var got bool
		if err := pool.QueryRow(ctx, `SELECT has_table_privilege('harbor_app', 'towns', $1)`, priv).Scan(&got); err != nil || got != want {
			t.Fatalf("harbor_app %s on towns = %v (%v), want %v", priv, got, err, want)
		}
	}
	var importRight bool
	if err := pool.QueryRow(ctx, `SELECT has_table_privilege('harbor_app', 'towns_import', 'SELECT')
		OR has_table_privilege('harbor_app', 'towns_import', 'INSERT')
		OR has_table_privilege('harbor_app', 'towns_import', 'UPDATE')`).Scan(&importRight); err != nil || importRight {
		t.Fatalf("harbor_app must have no right on towns_import (%v)", err)
	}

	// towns_import holds one row only.
	exec(`INSERT INTO towns_import (sha256, town_count) VALUES ('a', 1)`)
	if _, err := pool.Exec(ctx, `INSERT INTO towns_import (id, sha256, town_count) VALUES (false, 'b', 1)`); err == nil {
		t.Fatal("towns_import accepted a second row")
	}

	// Deleting a town removes the link and keeps the municipality.
	exec(`DELETE FROM towns WHERE geoid = '2500155500'`)
	var link *string
	if err := pool.QueryRow(ctx, `SELECT town_geoid FROM tenants WHERE slug = 'provincetown'`).Scan(&link); err != nil || link != nil {
		t.Fatalf("after the delete, town_geoid = %v (%v), want NULL", link, err)
	}

	// Down removes the two tables and the column. Up again works.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("0108 down: %v", err)
	}
	var towns, imports, column bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.towns') IS NOT NULL,
		to_regclass('public.towns_import') IS NOT NULL,
		EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name = 'tenants' AND column_name = 'town_geoid')`).
		Scan(&towns, &imports, &column); err != nil || towns || imports || column {
		t.Fatalf("after down: towns %v, towns_import %v, town_geoid %v (%v)", towns, imports, column, err)
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("0108 up again: %v", err)
	}
}
