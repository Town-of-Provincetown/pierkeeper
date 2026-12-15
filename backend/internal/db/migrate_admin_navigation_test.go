package db_test

import (
	"context"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestAdminNavigationMigration(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()
	if err := m.Migrate(90); err != nil && err != migrate.ErrNoChange {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var order []string
	if err := pool.QueryRow(ctx, `INSERT INTO identities (email) VALUES ('nav90@test.local') RETURNING admin_navigation_order`).Scan(&order); err != nil || order == nil || len(order) != 0 {
		t.Fatalf("default: %v %v", order, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE identities SET admin_navigation_order=ARRAY['/admin/activity']`); err != nil {
		t.Fatal(err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatal(err)
	}
	var has bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_name='identities' AND column_name='admin_navigation_order')`).Scan(&has); err != nil || has {
		t.Fatal("down must remove preference column", err)
	}
	if err := m.Steps(1); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT admin_navigation_order FROM identities WHERE email='nav90@test.local'`).Scan(&order); err != nil || order == nil || len(order) != 0 {
		t.Fatalf("up again: %v %v", order, err)
	}
}
