package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0125 adds towns.hidden (default false, NOT NULL) and grants UPDATE on hidden to harbor_app.
func TestMigration0125TownsHidden(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()
	if err := m.Migrate(125); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 125: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	// Insert a town without hidden: hidden must default to false.
	if _, err := pool.Exec(ctx, `INSERT INTO towns (geoid, name, state, geom, display_geom)
		VALUES ('2500155500', 'Provincetown', 'MA',
			ST_Multi(ST_GeomFromText('POLYGON((-70.2 42.0,-70.1 42.0,-70.1 42.1,-70.2 42.1,-70.2 42.0))', 4326)),
			ST_Multi(ST_GeomFromText('POLYGON((-70.2 42.0,-70.1 42.0,-70.1 42.1,-70.2 42.1,-70.2 42.0))', 4326)))`); err != nil {
		t.Fatalf("insert town: %v", err)
	}
	var hidden bool
	if err := pool.QueryRow(ctx, `SELECT hidden FROM towns WHERE geoid = '2500155500'`).Scan(&hidden); err != nil || hidden {
		t.Fatalf("default hidden = %v (%v), want false", hidden, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE towns SET hidden = NULL WHERE geoid = '2500155500'`); err == nil {
		t.Fatal("towns.hidden accepted NULL")
	}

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
		"hidden": true, "website": true, "updated_at": true,
		"geom": false, "display_geom": false, "name": false, "state": false, "geoid": false,
	} {
		if got := column(col); got != want {
			t.Fatalf("after 0125: harbor_app UPDATE on towns.%s = %v, want %v", col, got, want)
		}
	}
	if table("UPDATE") {
		t.Fatal("after 0125: harbor_app still has UPDATE on the whole towns table")
	}
	if !table("SELECT") {
		t.Fatal("after 0125: harbor_app lost SELECT on towns")
	}

	hasHiddenColumn := func() bool {
		t.Helper()
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM information_schema.columns
			WHERE table_schema = 'public' AND table_name = 'towns' AND column_name = 'hidden'
		)`).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		return exists
	}

	// Down: remove the hidden column.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("0125 down: %v", err)
	}
	if hasHiddenColumn() {
		t.Fatal("after 0125 down: towns.hidden still exists")
	}

	// Up again: column and privilege return.
	if err := m.Steps(1); err != nil {
		t.Fatalf("0125 up again: %v", err)
	}
	if !hasHiddenColumn() || !column("hidden") || column("geom") {
		t.Fatal("after 0125 up again: column or privileges are wrong")
	}
}
