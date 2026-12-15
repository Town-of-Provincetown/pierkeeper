package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0109 narrows the UPDATE right of harbor_app on towns to the website (and
// updated_at). Down gives back UPDATE on the whole table, as 0108 left it.
func TestMigration0109TownsWebsiteGrant(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()
	if err := m.Migrate(109); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 109: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	column := func(col string) bool {
		t.Helper()
		var got bool
		if err := pool.QueryRow(ctx, `SELECT has_column_privilege('harbor_app', 'towns', $1, 'UPDATE')`, col).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	table := func(priv string) bool {
		t.Helper()
		var got bool
		if err := pool.QueryRow(ctx, `SELECT has_table_privilege('harbor_app', 'towns', $1)`, priv).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}

	for col, want := range map[string]bool{
		"website": true, "updated_at": true,
		"geom": false, "display_geom": false, "name": false, "state": false, "geoid": false,
	} {
		if got := column(col); got != want {
			t.Fatalf("after 0109: harbor_app UPDATE on towns.%s = %v, want %v", col, got, want)
		}
	}
	if table("UPDATE") {
		t.Fatal("after 0109: harbor_app still has UPDATE on the whole towns table")
	}
	if !table("SELECT") {
		t.Fatal("after 0109: harbor_app lost SELECT on towns")
	}

	// Down: UPDATE on the whole table again.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("0109 down: %v", err)
	}
	if !table("UPDATE") || !column("geom") {
		t.Fatal("after 0109 down: harbor_app must have UPDATE on the whole towns table")
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("0109 up again: %v", err)
	}
	if column("geom") || !column("website") {
		t.Fatal("after 0109 up again: the column rights are wrong")
	}
}
