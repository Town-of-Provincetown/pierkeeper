package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0174 replaces the former operator name with the Town of Provincetown.
// A different saved name stays. Down puts the former name back. Up again changes it.
func TestMigration0174TownLegalEntity(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	entity := func() string {
		t.Helper()
		var name string
		if err := pool.QueryRow(ctx, `SELECT legal_entity FROM compliance_program`).Scan(&name); err != nil {
			t.Fatal(err)
		}
		return name
	}
	if err := m.Migrate(173); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 173: %v", err)
	}
	if entity() != "Menantic Aviation LLC" {
		t.Fatalf("before 0174: %q", entity())
	}
	if err := m.Migrate(174); err != nil {
		t.Fatalf("0174 up: %v", err)
	}
	if entity() != "Town of Provincetown" {
		t.Fatalf("after 0174: %q", entity())
	}
	if err := m.Migrate(173); err != nil {
		t.Fatalf("0174 down: %v", err)
	}
	if entity() != "Menantic Aviation LLC" {
		t.Fatalf("after the down: %q", entity())
	}
	if _, err := pool.Exec(ctx, `UPDATE compliance_program SET legal_entity = 'Harbor Office'`); err != nil {
		t.Fatal(err)
	}
	if err := m.Migrate(174); err != nil {
		t.Fatalf("0174 up with a saved name: %v", err)
	}
	if entity() != "Harbor Office" {
		t.Fatalf("0174 changed a name the town saved: %q", entity())
	}
}
