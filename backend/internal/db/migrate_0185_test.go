package db_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0185MapCatalogs verifies the catalogs and the chosen layers, that one municipality
// never reads the choices of another, that a removed catalog takes its choices along, and the down
// migration.
func TestMigration0185MapCatalogs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(m.Migrate(185))
	pool, err := pgxpool.New(ctx, dsn)
	must(err)
	defer pool.Close()

	var catalog string
	must(pool.QueryRow(ctx, `INSERT INTO map_catalogs (url, title, layers) VALUES ('https://data.example/layers.json', 'Data', '[]') RETURNING id::text`).Scan(&catalog))
	ids := map[string]string{}
	for _, slug := range []string{"t0185a", "t0185b"} {
		var id string
		must(pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ($1, $1) RETURNING id::text`, slug).Scan(&id))
		_, err := pool.Exec(ctx, `INSERT INTO tenant_catalog_layers (tenant_id, catalog_id, layer_id) VALUES ($1, $2, 'eelgrass')`, id, catalog)
		must(err)
		ids[slug] = id
	}
	tx, err := pool.Begin(ctx)
	must(err)
	_, err = tx.Exec(ctx, `SET LOCAL ROLE harbor_app`)
	must(err)
	_, err = tx.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, ids["t0185a"])
	must(err)
	var n int
	must(tx.QueryRow(ctx, `SELECT count(*) FROM tenant_catalog_layers`).Scan(&n))
	if n != 1 {
		t.Errorf("one municipality reads %d choices, want 1", n)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO tenant_catalog_layers (tenant_id, catalog_id, layer_id) VALUES ($1, $2, 'roads')`, ids["t0185b"], catalog); err == nil {
		t.Error("one municipality wrote a choice of another")
	}
	must(tx.Rollback(ctx))
	_, err = pool.Exec(ctx, `DELETE FROM map_catalogs`)
	must(err)
	must(pool.QueryRow(ctx, `SELECT count(*) FROM tenant_catalog_layers`).Scan(&n))
	if n != 0 {
		t.Errorf("a removed catalog left %d choices", n)
	}

	must(m.Migrate(prevMigrationBefore(t, 185)))
	var there bool
	must(pool.QueryRow(ctx, `SELECT to_regclass('tenant_catalog_layers') IS NOT NULL OR to_regclass('map_catalogs') IS NOT NULL`).Scan(&there))
	if there {
		t.Error("the down migration left a table")
	}
	must(m.Migrate(185))
}
