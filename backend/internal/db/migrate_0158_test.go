package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0158SoftDeleteInventory proves migration 0158 adds removed_at to inventory_nodes,
// replaces the code and slug unique indexes with partial unique indexes where removed_at IS NULL,
// refuses down while removed rows exist, and round-trips cleanly.
func TestMigration0158SoftDeleteInventory(t *testing.T) {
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

	if err := m.Migrate(157); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 157: %v", err)
	}
	if columnExists(ctx, t, super, "inventory_nodes", "removed_at") {
		t.Fatal("before 0158, inventory_nodes.removed_at already exists")
	}

	if err := m.Migrate(158); err != nil {
		t.Fatalf("0158 up: %v", err)
	}
	if !columnExists(ctx, t, super, "inventory_nodes", "removed_at") {
		t.Fatal("after 0158 up, inventory_nodes.removed_at is missing")
	}

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	var tid string
	must(super.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('t158', 'T158') RETURNING id::text`).Scan(&tid))

	var root1, unit1, root2, unit2 string
	must(super.QueryRow(ctx, `
		WITH r AS (SELECT gen_random_uuid() AS id)
		INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name, slug)
		SELECT r.id, $1, NULL, r.id, ARRAY[r.id], 'group', 'Town Beach', 'town-beach' FROM r
		RETURNING id::text`, tid).Scan(&root1))
	must(super.QueryRow(ctx, `
		WITH u AS (SELECT gen_random_uuid() AS id)
		INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name, code)
		SELECT u.id, $1, $2, $2, ARRAY[$2::uuid, u.id], 'unit', 'Slot 1', '097' FROM u
		RETURNING id::text`, tid, root1).Scan(&unit1))

	// Soft-delete unit1 and root1, then reuse their code and slug.
	_, err = super.Exec(ctx, `UPDATE inventory_nodes SET removed_at = now() WHERE id IN ($1, $2)`, unit1, root1)
	must(err)

	must(super.QueryRow(ctx, `
		WITH r AS (SELECT gen_random_uuid() AS id)
		INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name, slug)
		SELECT r.id, $1, NULL, r.id, ARRAY[r.id], 'group', 'Town Beach 2', 'town-beach' FROM r
		RETURNING id::text`, tid).Scan(&root2))
	must(super.QueryRow(ctx, `
		WITH u AS (SELECT gen_random_uuid() AS id)
		INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name, code)
		SELECT u.id, $1, $2, $2, ARRAY[$2::uuid, u.id], 'unit', 'Slot 1b', '097' FROM u
		RETURNING id::text`, tid, root2).Scan(&unit2))

	// Active uniqueness is still enforced for non-empty slugs and codes.
	if _, err := super.Exec(ctx, `
		WITH r AS (SELECT gen_random_uuid() AS id)
		INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name, slug)
		SELECT r.id, $1, NULL, r.id, ARRAY[r.id], 'group', 'Town Beach 3', 'town-beach' FROM r`, tid); err == nil {
		t.Fatal("duplicate active inventory slug must fail")
	}
	if _, err := super.Exec(ctx, `
		WITH u AS (SELECT gen_random_uuid() AS id)
		INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name, code)
		SELECT u.id, $1, $2, $2, ARRAY[$2::uuid, u.id], 'unit', 'Slot 1c', '097' FROM u`, tid, root2); err == nil {
		t.Fatal("duplicate active inventory code must fail")
	}

	// Empty codes and empty slugs can repeat among active rows.
	must(func() error {
		_, e := super.Exec(ctx, `
			WITH u AS (SELECT gen_random_uuid() AS id)
			INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name, code)
			SELECT u.id, $1, $2, $2, ARRAY[$2::uuid, u.id], 'unit', 'No code A', '' FROM u`, tid, root2)
		return e
	}())
	must(func() error {
		_, e := super.Exec(ctx, `
			WITH u AS (SELECT gen_random_uuid() AS id)
			INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name, code)
			SELECT u.id, $1, $2, $2, ARRAY[$2::uuid, u.id], 'unit', 'No code B', '' FROM u`, tid, root2)
		return e
	}())

	// Down refuses while soft-deleted rows exist.
	if err := m.Migrate(157); err == nil {
		t.Fatal("0158 down must refuse while removed rows exist")
	}
	must(m.Force(158))

	// Remove the archived rows so down can restore the previous indexes cleanly.
	_, err = super.Exec(ctx, `DELETE FROM inventory_nodes WHERE id IN ($1, $2)`, unit1, root1)
	must(err)

	if err := m.Migrate(157); err != nil {
		t.Fatalf("0158 down: %v", err)
	}
	if columnExists(ctx, t, super, "inventory_nodes", "removed_at") {
		t.Fatal("after 0158 down, inventory_nodes.removed_at still exists")
	}
	if err := m.Migrate(158); err != nil {
		t.Fatalf("0158 up again: %v", err)
	}
}
