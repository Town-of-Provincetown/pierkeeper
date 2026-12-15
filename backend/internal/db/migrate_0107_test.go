package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

const navTree = "11111111-1111-1111-1111-111111111111"

// after0107 migrates a fresh database to 106, inserts the given slugs and an identity with a
// saved admin menu that names "ptown", and steps up to 107. It returns the slugs (sorted) and
// the menu. It then steps down once and checks that down changes nothing.
func after0107(t *testing.T, insert ...string) (string, string) {
	t.Helper()
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()
	if err := m.Migrate(106); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 106: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for _, s := range insert {
		if _, err := pool.Exec(ctx, `INSERT INTO tenants (slug,name) VALUES ($1,'T')`, s); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO identities (email,status,admin_navigation_order)
		VALUES ('nav@x.io','active',ARRAY['inventory:ptown:`+navTree+`','other:x'])`); err != nil {
		t.Fatal(err)
	}
	read := func() (string, string) {
		var slugs, nav string
		if err := pool.QueryRow(ctx, `SELECT string_agg(slug, ',' ORDER BY slug) FROM tenants`).Scan(&slugs); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx, `SELECT admin_navigation_order::text FROM identities WHERE email='nav@x.io'`).Scan(&nav); err != nil {
			t.Fatal(err)
		}
		return slugs, nav
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("up to 107: %v", err)
	}
	slugs, nav := read()
	if err := m.Steps(-1); err != nil {
		t.Fatalf("down from 107: %v", err)
	}
	if s2, n2 := read(); s2 != slugs || n2 != nav {
		t.Fatalf("down changed the data: %q %q -> %q %q", slugs, nav, s2, n2)
	}
	return slugs, nav
}

// Migration 0107 renames ptown to provincetown when the new slug is free.
func TestMigration0107RenamesPtown(t *testing.T) {
	slugs, nav := after0107(t, "ptown")
	if slugs != "provincetown" {
		t.Fatalf("slugs = %q, want provincetown", slugs)
	}
	if want := "{inventory:provincetown:" + navTree + ",other:x}"; nav != want {
		t.Fatalf("menu = %q, want %q", nav, want)
	}
}

// Migration 0107 changes nothing when both slugs exist (production-like data).
func TestMigration0107KeepsBothWhenTargetExists(t *testing.T) {
	slugs, nav := after0107(t, "ptown", "provincetown")
	if slugs != "provincetown,ptown" {
		t.Fatalf("slugs = %q, want provincetown,ptown", slugs)
	}
	if want := "{inventory:ptown:" + navTree + ",other:x}"; nav != want {
		t.Fatalf("menu = %q, want %q", nav, want)
	}
}
