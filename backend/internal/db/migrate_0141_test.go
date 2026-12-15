package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0141: add coastal boolean NOT NULL DEFAULT false to towns (#425).
// Verifies up, down, default false, NOT NULL constraint, and that harbor_app keeps SELECT
// only on coastal (no UPDATE grant).
func TestMigration0141TownsCoastal(t *testing.T) {
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	if err := m.Migrate(140); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 140: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	// Seed a town before 0141 runs.
	if _, err := pool.Exec(ctx, `
		INSERT INTO towns (geoid, name, state, suggested_slug, geom, display_geom)
		VALUES (
			'2500174385', 'Wellfleet', 'MA', 'wellfleet-ma',
			ST_Multi(ST_GeomFromText('POLYGON((-70.1 41.9,-70.0 41.9,-70.0 42.0,-70.1 42.0,-70.1 41.9))', 4326)),
			ST_Multi(ST_GeomFromText('POLYGON((-70.1 41.9,-70.0 41.9,-70.0 42.0,-70.1 42.0,-70.1 41.9))', 4326))
		)`); err != nil {
		t.Fatalf("seed town: %v", err)
	}

	if err := m.Steps(1); err != nil {
		t.Fatalf("0141 up: %v", err)
	}

	var coastal bool
	if err := pool.QueryRow(ctx, `SELECT coastal FROM towns WHERE geoid = '2500174385'`).Scan(&coastal); err != nil || coastal {
		t.Fatalf("default coastal = %v (%v), want false", coastal, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE towns SET coastal = NULL WHERE geoid = '2500174385'`); err == nil {
		t.Fatal("towns.coastal accepted NULL")
	}

	colPriv := func(col, priv string) bool {
		t.Helper()
		var got bool
		if err := pool.QueryRow(ctx, `SELECT has_column_privilege('harbor_app', 'towns', $1, $2)`, col, priv).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	if !colPriv("coastal", "SELECT") {
		t.Fatal("harbor_app lacks SELECT on towns.coastal")
	}
	if colPriv("coastal", "UPDATE") {
		t.Fatal("harbor_app must not have UPDATE on towns.coastal")
	}
	if !colPriv("website", "UPDATE") || !colPriv("hidden", "UPDATE") || !colPriv("updated_at", "UPDATE") {
		t.Fatal("harbor_app lost UPDATE on website, hidden, or updated_at")
	}

	app, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if _, err := app.Exec(ctx, `UPDATE towns SET coastal = true WHERE geoid = '2500174385'`); err == nil {
		t.Fatal("harbor_app UPDATE towns.coastal succeeded, want permission denied")
	}

	hasCoastal := func() bool {
		t.Helper()
		var exists bool
		if err := pool.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM information_schema.columns
				WHERE table_schema = 'public' AND table_name = 'towns' AND column_name = 'coastal'
			)`).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		return exists
	}

	// Down removes coastal column cleanly.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("0141 down: %v", err)
	}
	if hasCoastal() {
		t.Fatal("after 0141 down: towns.coastal still exists")
	}

	// Re-apply 0141 cleanly.
	if err := m.Steps(1); err != nil {
		t.Fatalf("0141 up again: %v", err)
	}
	if !hasCoastal() || colPriv("coastal", "UPDATE") || !colPriv("coastal", "SELECT") {
		t.Fatal("after 0141 up again: column or privileges are wrong")
	}
}
