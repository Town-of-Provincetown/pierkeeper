package db_test

import (
	"context"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"
	"reflect"
	"testing"
)

func TestAdminNavigationCargoMigration(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()
	if err := m.Migrate(94); err != nil && err != migrate.ErrNoChange {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	legacy := []string{"section:setup", "/admin/inventory", "section:work", "/admin/activity", "section:platform"}
	if _, err := pool.Exec(ctx, `INSERT INTO identities (email,admin_navigation_order) VALUES ('nav95@test.local',$1)`, legacy); err != nil {
		t.Fatal(err)
	}
	if err := m.Steps(1); err != nil {
		t.Fatal(err)
	}
	var stored []string
	if err := pool.QueryRow(ctx, `SELECT admin_navigation_order FROM identities WHERE email='nav95@test.local'`).Scan(&stored); err != nil || !reflect.DeepEqual(stored, legacy) {
		t.Fatalf("up changed legacy: %v %v", stored, err)
	}
	expanded := append(append([]string{}, legacy...), "section:cargo", "inventory:provincetown:00000000-0000-0000-0000-000000000001")
	if _, err := pool.Exec(ctx, `UPDATE identities SET admin_navigation_order=$1 WHERE email='nav95@test.local'`, expanded); err != nil {
		t.Fatal(err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT admin_navigation_order FROM identities WHERE email='nav95@test.local'`).Scan(&stored); err != nil || !reflect.DeepEqual(stored, legacy) {
		t.Fatalf("down changed old placements: %v %v", stored, err)
	}
	if err := m.Steps(1); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE identities SET admin_navigation_order=array_fill('/admin/activity'::text,ARRAY[4096]) WHERE email='nav95@test.local'`); err != nil {
		t.Fatal("dynamic capacity", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE identities SET admin_navigation_order=array_fill('/admin/activity'::text,ARRAY[4097]) WHERE email='nav95@test.local'`); err == nil {
		t.Fatal("unbounded array accepted")
	}
}
