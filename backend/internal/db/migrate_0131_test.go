package db_test

import (
	"context"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0131TenantSlugAliases checks up, down, re-up, constraints, and privileges on 0131.
func TestMigration0131TenantSlugAliases(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()
	if err := m.Migrate(130); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 130: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	const poly = `ST_Multi(ST_GeomFromText('POLYGON((-70.2 42.0,-70.1 42.0,-70.1 42.1,-70.2 42.1,-70.2 42.0))', 4326))`
	for _, tw := range []struct{ geoid, name, state, slug string }{
		{"2500155500", "Provincetown", "MA", "provincetown-ma"},
		{"2500174385", "Wellfleet", "MA", "wellfleet-ma"},
		{"2500170605", "Truro", "MA", "truro-ma"},
	} {
		if _, err := pool.Exec(ctx,
			`INSERT INTO towns (geoid, name, state, geom, display_geom, suggested_slug) VALUES ($1, $2, $3, `+poly+`, `+poly+`, $4)`,
			tw.geoid, tw.name, tw.state, tw.slug); err != nil {
			t.Fatalf("insert town %s: %v", tw.geoid, err)
		}
	}

	var ptownID, wellfleetID uuid.UUID
	if err := pool.QueryRow(ctx,
		`INSERT INTO tenants (slug, name, town_geoid) VALUES ('provincetown', 'Provincetown', '2500155500') RETURNING id`,
	).Scan(&ptownID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO tenants (slug, name, town_geoid) VALUES ('wellfleet', 'Wellfleet', '2500174385') RETURNING id`,
	).Scan(&wellfleetID); err != nil {
		t.Fatal(err)
	}
	// wellfleet-ma is already taken by another tenant, so wellfleet must not rename or add an alias.
	for _, stmt := range []string{
		`INSERT INTO tenants (slug, name) VALUES ('wellfleet-ma', 'Taken')`,
		`INSERT INTO tenants (slug, name, town_geoid) VALUES ('truro-ma', 'Truro', '2500170605')`,
		`INSERT INTO tenants (slug, name) VALUES ('rockport', 'Rockport')`,
	} {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := pool.Exec(ctx, `INSERT INTO identities (email, status, admin_navigation_order)
		VALUES ('nav@x.io', 'active', ARRAY['other:a', 'inventory:provincetown:`+navTree+`', 'inventory:wellfleet:`+navTree+`', 'inventory:rockport:`+navTree+`', 'other:b'])`); err != nil {
		t.Fatal(err)
	}

	if err := m.Steps(1); err != nil {
		t.Fatalf("migrate to 131: %v", err)
	}

	readState := func() (slugs, aliases, nav string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT string_agg(slug, ',' ORDER BY slug) FROM tenants`).Scan(&slugs); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx, `SELECT COALESCE(string_agg(slug || '=' || tenant_id::text, ',' ORDER BY slug), '') FROM tenant_slug_aliases`).Scan(&aliases); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx, `SELECT admin_navigation_order::text FROM identities WHERE email = 'nav@x.io'`).Scan(&nav); err != nil {
			t.Fatal(err)
		}
		return slugs, aliases, nav
	}

	slugs, aliases, nav := readState()
	if slugs != "provincetown-ma,rockport,truro-ma,wellfleet,wellfleet-ma" {
		t.Fatalf("after 131 up: slugs = %q", slugs)
	}
	if aliases != "provincetown="+ptownID.String() {
		t.Fatalf("after 131 up: aliases = %q, want provincetown=%s", aliases, ptownID)
	}
	wantNavUp := "{other:a,inventory:provincetown-ma:" + navTree + ",inventory:wellfleet:" + navTree + ",inventory:rockport:" + navTree + ",other:b}"
	if nav != wantNavUp {
		t.Fatalf("after 131 up: nav = %q, want %q", nav, wantNavUp)
	}

	// Constraints: PK, FK, CHECK on slug shape and length.
	for _, stmt := range []string{
		`INSERT INTO tenant_slug_aliases (slug, tenant_id) VALUES ('provincetown', '` + wellfleetID.String() + `')`,
		`INSERT INTO tenant_slug_aliases (slug, tenant_id) VALUES ('missing-fk', '` + uuid.NewString() + `')`,
		`INSERT INTO tenant_slug_aliases (slug, tenant_id) VALUES ('BadSlug', '` + ptownID.String() + `')`,
		`INSERT INTO tenant_slug_aliases (slug, tenant_id) VALUES ('bad--slug', '` + ptownID.String() + `')`,
		`INSERT INTO tenant_slug_aliases (slug, tenant_id) VALUES ('` + strings.Repeat("a", 81) + `', '` + ptownID.String() + `')`,
	} {
		if _, err := pool.Exec(ctx, stmt); err == nil {
			t.Fatalf("expected constraint failure for %s", stmt)
		}
	}

	// Privileges and no RLS on platform table tenant_slug_aliases.
	for _, priv := range []string{"SELECT", "INSERT", "UPDATE", "DELETE"} {
		var has bool
		if err := pool.QueryRow(ctx, `SELECT has_table_privilege('harbor_app', 'tenant_slug_aliases', $1)`, priv).Scan(&has); err != nil {
			t.Fatal(err)
		}
		if !has {
			t.Fatalf("harbor_app lacks %s on tenant_slug_aliases", priv)
		}
	}
	var rls bool
	if err := pool.QueryRow(ctx, `SELECT relrowsecurity FROM pg_class WHERE relname = 'tenant_slug_aliases'`).Scan(&rls); err != nil {
		t.Fatal(err)
	}
	if rls {
		t.Fatal("tenant_slug_aliases must not have RLS enabled")
	}

	// Down restores prior slugs, navigation order, and drops tenant_slug_aliases.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("131 down: %v", err)
	}
	var tableExists bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.tenant_slug_aliases') IS NOT NULL`).Scan(&tableExists); err != nil {
		t.Fatal(err)
	}
	if tableExists {
		t.Fatal("tenant_slug_aliases still exists after 131 down")
	}
	if err := pool.QueryRow(ctx, `SELECT string_agg(slug, ',' ORDER BY slug) FROM tenants`).Scan(&slugs); err != nil {
		t.Fatal(err)
	}
	if slugs != "provincetown,rockport,truro-ma,wellfleet,wellfleet-ma" {
		t.Fatalf("after 131 down: slugs = %q", slugs)
	}
	if err := pool.QueryRow(ctx, `SELECT admin_navigation_order::text FROM identities WHERE email = 'nav@x.io'`).Scan(&nav); err != nil {
		t.Fatal(err)
	}
	wantNavDown := "{other:a,inventory:provincetown:" + navTree + ",inventory:wellfleet:" + navTree + ",inventory:rockport:" + navTree + ",other:b}"
	if nav != wantNavDown {
		t.Fatalf("after 131 down: nav = %q, want %q", nav, wantNavDown)
	}

	// Re-up applies the rename, aliases, and navigation rewrite cleanly again.
	if err := m.Steps(1); err != nil {
		t.Fatalf("131 up again: %v", err)
	}
	slugs, aliases, nav = readState()
	if slugs != "provincetown-ma,rockport,truro-ma,wellfleet,wellfleet-ma" || aliases != "provincetown="+ptownID.String() || nav != wantNavUp {
		t.Fatalf("after 131 re-up: slugs=%q aliases=%q nav=%q", slugs, aliases, nav)
	}
}
