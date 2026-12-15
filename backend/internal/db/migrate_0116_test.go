package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0116: the provider records say "PierKeeper", not "Harbor Master". The evidence
// record keeps the name of the Railway project. Down puts the old name back; up again
// changes it.
func TestMigration0116ProductName(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()
	super, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer super.Close()
	count := func(q string) int {
		t.Helper()
		var n int
		if err := super.QueryRow(ctx, q).Scan(&n); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return n
	}
	const oldName = `SELECT count(*) FROM compliance_providers WHERE data_shared LIKE '%Harbor Master%'`
	const newName = `SELECT count(*) FROM compliance_providers WHERE name = 'Stripe' AND data_shared LIKE '%Card numbers never reach PierKeeper.%'`
	const project = `SELECT count(*) FROM compliance_evidence WHERE notes LIKE '%Railway project "Harbor Master"%'`

	if err := m.Migrate(115); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 115: %v", err)
	}
	if count(oldName) != 1 || count(newName) != 0 {
		t.Fatalf("before 0116: %d records with the old name, %d with the new name", count(oldName), count(newName))
	}
	if err := m.Migrate(116); err != nil {
		t.Fatalf("0116 up: %v", err)
	}
	if count(oldName) != 0 || count(newName) != 1 {
		t.Fatalf("after 0116: %d records with the old name, %d with the new name", count(oldName), count(newName))
	}
	if count(project) != 1 {
		t.Fatal("0116 changed the name of the Railway project in the evidence record")
	}
	if err := m.Migrate(115); err != nil {
		t.Fatalf("0116 down: %v", err)
	}
	if count(oldName) != 1 || count(newName) != 0 {
		t.Fatalf("after the down: %d records with the old name, %d with the new name", count(oldName), count(newName))
	}
	if err := m.Migrate(116); err != nil {
		t.Fatalf("0116 up again: %v", err)
	}
	if count(newName) != 1 {
		t.Fatal("0116 up again did not change the name")
	}
}
