package db_test

import (
	"context"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0130TownsSuggestedSlug checks backfill, constraints, privileges, and down/up on 0130.
func TestMigration0130TownsSuggestedSlug(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()
	if err := m.Migrate(129); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 129: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	const poly = `ST_Multi(ST_GeomFromText('POLYGON((-70.2 42.0,-70.1 42.0,-70.1 42.1,-70.2 42.1,-70.2 42.0))', 4326))`
	longName := strings.Repeat("Longtown ", 9) + "North"
	seed := []struct {
		geoid, name, state string
	}{
		{"2500155500", "Provincetown", "MA"},
		{"3300334420", "Hart's Location", "NH"},
		{"2300900001", "Hale\u2019s", "ME"},
		{"5002161225", "Rutland", "VT"},
		{"5002161300", "Rutland", "VT"},
		{"2300100001", longName, "ME"},
		{"2300100002", longName, "ME"},
	}
	for _, s := range seed {
		if _, err := pool.Exec(ctx, `INSERT INTO towns (geoid, name, state, geom, display_geom) VALUES ($1, $2, $3, `+poly+`, `+poly+`)`,
			s.geoid, s.name, s.state); err != nil {
			t.Fatalf("insert %s: %v", s.geoid, err)
		}
	}

	if err := m.Steps(1); err != nil {
		t.Fatalf("migrate to 130: %v", err)
	}

	wantSlugs := map[string]string{
		"2500155500": "provincetown-ma",
		"3300334420": "harts-location-nh",
		"2300900001": "hales-me",
		"5002161225": "rutland-vt-5002161225",
		"5002161300": "rutland-vt-5002161300",
	}
	for geoid, want := range wantSlugs {
		var gotSlug, gotKind string
		if err := pool.QueryRow(ctx, `SELECT suggested_slug, census_kind FROM towns WHERE geoid = $1`, geoid).
			Scan(&gotSlug, &gotKind); err != nil {
			t.Fatalf("select %s: %v", geoid, err)
		}
		if gotSlug != want || gotKind != "" {
			t.Fatalf("%s = (%q, %q), want (%q, \"\")", geoid, gotSlug, gotKind, want)
		}
	}
	for _, geoid := range []string{"2300100001", "2300100002"} {
		var gotSlug string
		if err := pool.QueryRow(ctx, `SELECT suggested_slug FROM towns WHERE geoid = $1`, geoid).Scan(&gotSlug); err != nil {
			t.Fatal(err)
		}
		if len(gotSlug) > 80 || !strings.HasSuffix(gotSlug, "-"+geoid) {
			t.Fatalf("long duplicate %s = %q (len %d), want len <= 80 and suffix -%s", geoid, gotSlug, len(gotSlug), geoid)
		}
	}

	// Constraints: NOT NULL, UNIQUE, CHECK.
	badUpdates := []string{
		`UPDATE towns SET suggested_slug = NULL WHERE geoid = '2500155500'`,
		`UPDATE towns SET census_kind = NULL WHERE geoid = '2500155500'`,
		`UPDATE towns SET suggested_slug = 'rutland-vt-5002161225' WHERE geoid = '5002161300'`,
		`UPDATE towns SET suggested_slug = 'Provincetown-MA' WHERE geoid = '2500155500'`,
		`UPDATE towns SET suggested_slug = 'bad--slug' WHERE geoid = '2500155500'`,
		`UPDATE towns SET suggested_slug = '` + strings.Repeat("a", 81) + `' WHERE geoid = '2500155500'`,
	}
	for _, stmt := range badUpdates {
		if _, err := pool.Exec(ctx, stmt); err == nil {
			t.Fatalf("expected failure for %s", stmt)
		}
	}

	// harbor_app keeps SELECT only on census_kind and suggested_slug.
	colPriv := func(col, priv string) bool {
		t.Helper()
		var got bool
		if err := pool.QueryRow(ctx, `SELECT has_column_privilege('harbor_app', 'towns', $1, $2)`, col, priv).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	for _, col := range []string{"census_kind", "suggested_slug"} {
		if !colPriv(col, "SELECT") {
			t.Fatalf("harbor_app lacks SELECT on towns.%s", col)
		}
		if colPriv(col, "UPDATE") {
			t.Fatalf("harbor_app must not have UPDATE on towns.%s", col)
		}
	}
	if !colPriv("website", "UPDATE") || !colPriv("hidden", "UPDATE") {
		t.Fatal("harbor_app lost UPDATE on website or hidden")
	}

	hasColumn := func(col string) bool {
		t.Helper()
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM information_schema.columns
			WHERE table_schema = 'public' AND table_name = 'towns' AND column_name = $1
		)`, col).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		return exists
	}

	// Down removes both columns and constraints.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("0130 down: %v", err)
	}
	if hasColumn("census_kind") || hasColumn("suggested_slug") {
		t.Fatal("after 0130 down: new columns still exist")
	}

	// Up restores columns, backfill, and privileges.
	if err := m.Steps(1); err != nil {
		t.Fatalf("0130 up again: %v", err)
	}
	if !hasColumn("census_kind") || !hasColumn("suggested_slug") || colPriv("suggested_slug", "UPDATE") {
		t.Fatal("after 0130 up again: columns or privileges are wrong")
	}
}
