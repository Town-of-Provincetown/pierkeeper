package db_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestAdminNavigationSectionsMigration(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()
	if err := m.Migrate(91); err != nil && err != migrate.ErrNoChange {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	order := []string{"section:setup", "/admin/inventory", "section:work", "/admin/activity", "section:platform", "/admin/municipalities"}
	if _, err := pool.Exec(ctx, `INSERT INTO identities (email,admin_navigation_order) VALUES ('nav91@test.local',$1)`, order); err != nil {
		t.Fatal(err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatal(err)
	}
	var stored []string
	if err := pool.QueryRow(ctx, `SELECT admin_navigation_order FROM identities WHERE email='nav91@test.local'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(stored, []string{"/admin/inventory", "/admin/activity", "/admin/municipalities"}) {
		t.Fatalf("down must retain links: %v", stored)
	}
	if err := m.Steps(1); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT admin_navigation_order FROM identities WHERE email='nav91@test.local'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if len(stored) != 3 {
		t.Fatal("up must preserve the legacy order")
	}
	var count int
	// Nineteen entries fit after 0091; twenty remain bounded.
	if err := pool.QueryRow(ctx, `UPDATE identities SET admin_navigation_order=array_fill('/admin/activity'::text,ARRAY[19]) WHERE email='nav91@test.local' RETURNING cardinality(admin_navigation_order)`).Scan(&count); err != nil || count != 19 {
		t.Fatalf("19 entries: %v %d", err, count)
	}
	if _, err := pool.Exec(ctx, `UPDATE identities SET admin_navigation_order=array_fill('/admin/activity'::text,ARRAY[20]) WHERE email='nav91@test.local'`); err == nil {
		t.Fatal("20 entries must be refused")
	}
}
