package db_test

import (
	"context"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/jackc/pgx/v5"
	"testing"
)

func TestRollbackCompatibility(t *testing.T) {
	ctx := context.Background()
	url := testutil.RequirePostgis(t)
	if err := db.RunMigrations(url); err != nil {
		t.Fatal(err)
	}
	if err := db.CheckRollback(ctx, url); err != nil {
		t.Fatal(err)
	}
	c, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	for _, change := range []string{"UPDATE schema_migrations SET dirty=true", "UPDATE schema_migrations SET dirty=false, version=version+1", "UPDATE schema_migrations SET version=version-1; ALTER TABLE tenants ADD COLUMN rollback_drift text", "ALTER TABLE tenants DROP COLUMN rollback_drift; DELETE FROM schema_migration_ledger"} {
		if _, err = c.Exec(ctx, change); err != nil {
			t.Fatal(err)
		}
		if db.CheckRollback(ctx, url) == nil {
			t.Fatalf("accepted %s", change)
		}
	}
}
