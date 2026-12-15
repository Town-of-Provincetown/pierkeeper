package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestInventorySharesLocationMigration proves 0089 adds inventory_nodes.shares_location as a
// NOT NULL boolean defaulting to false, that it can be set, and that the down migration drops it.
func TestInventorySharesLocationMigration(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)

	m, sqlDB := newMigrator(t, superDSN)
	defer sqlDB.Close()
	if err := m.Migrate(89); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 89: %v", err)
	}

	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	defer pool.Close()

	columnExists := func() bool {
		var ok bool
		if err := pool.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM information_schema.columns
			   WHERE table_name='inventory_nodes' AND column_name='shares_location')`).Scan(&ok); err != nil {
			t.Fatalf("column lookup: %v", err)
		}
		return ok
	}
	if !columnExists() {
		t.Fatal("inventory_nodes.shares_location is missing after 0089 up")
	}

	var tid uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('shares89','shares89') RETURNING id`).Scan(&tid); err != nil {
		t.Fatalf("tenant: %v", err)
	}
	id := uuid.New()
	// A new row defaults to false.
	if _, err := pool.Exec(ctx,
		`INSERT INTO inventory_nodes (id, tenant_id, root_id, path, kind, name)
		 VALUES ($1,$2,$1,ARRAY[$1]::uuid[],'group','Racks')`, id, tid); err != nil {
		t.Fatalf("insert node: %v", err)
	}
	var shares bool
	if err := pool.QueryRow(ctx, `SELECT shares_location FROM inventory_nodes WHERE id=$1`, id).Scan(&shares); err != nil {
		t.Fatalf("read default: %v", err)
	}
	if shares {
		t.Fatal("shares_location should default to false")
	}
	if _, err := pool.Exec(ctx, `UPDATE inventory_nodes SET shares_location=true WHERE id=$1`, id); err != nil {
		t.Fatalf("set shares_location: %v", err)
	}

	// Down drops the column.
	if err := m.Migrate(88); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate down to 88: %v", err)
	}
	if columnExists() {
		t.Fatal("inventory_nodes.shares_location should be gone after 0089 down")
	}
}
