package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0156SoftDeleteConfig proves migration 0156 adds removed_at to gl_codes,
// products, permit_types, and vessel_types, replaces their full unique constraints/indexes
// with partial unique indexes where removed_at IS NULL, refuses down while removed rows exist,
// and round-trips cleanly.
func TestMigration0156SoftDeleteConfig(t *testing.T) {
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

	if err := m.Migrate(155); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 155: %v", err)
	}
	for _, tbl := range []string{"gl_codes", "products", "permit_types", "vessel_types"} {
		if columnExists(ctx, t, super, tbl, "removed_at") {
			t.Fatalf("before 0156, %s.removed_at already exists", tbl)
		}
	}

	if err := m.Migrate(156); err != nil {
		t.Fatalf("0156 up: %v", err)
	}
	for _, tbl := range []string{"gl_codes", "products", "permit_types", "vessel_types"} {
		if !columnExists(ctx, t, super, tbl, "removed_at") {
			t.Fatalf("after 0156 up, %s.removed_at is missing", tbl)
		}
	}

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var tid, gl1, gl2, prod1, prod2, pt1, pt2, vt1, vt2 string
	must(super.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('t156', 'T156') RETURNING id::text`).Scan(&tid))

	// Insert active rows, soft-delete them, and reuse their codes/names/slugs.
	must(super.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code) VALUES ($1, '4100-ICE') RETURNING id::text`, tid).Scan(&gl1))
	must(super.QueryRow(ctx, `INSERT INTO products (tenant_id, name, price_cents, gl_code_id) VALUES ($1, 'Ice', 500, $2) RETURNING id::text`, tid, gl1).Scan(&prod1))
	must(super.QueryRow(ctx, `INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id) VALUES ($1, 'Kayak', 'kayak', 1000, $2) RETURNING id::text`, tid, gl1).Scan(&pt1))
	must(super.QueryRow(ctx, `INSERT INTO vessel_types (tenant_id, name, slug) VALUES ($1, 'Skiff', 'skiff') RETURNING id::text`, tid).Scan(&vt1))

	_, err = super.Exec(ctx, `UPDATE products SET removed_at = now() WHERE id = $1`, prod1)
	must(err)
	_, err = super.Exec(ctx, `UPDATE permit_types SET removed_at = now() WHERE id = $1`, pt1)
	must(err)
	_, err = super.Exec(ctx, `UPDATE vessel_types SET removed_at = now() WHERE id = $1`, vt1)
	must(err)
	_, err = super.Exec(ctx, `UPDATE gl_codes SET removed_at = now() WHERE id = $1`, gl1)
	must(err)

	// Reusing the removed code, case-insensitive name, and slugs succeeds.
	must(super.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code) VALUES ($1, '4100-ICE') RETURNING id::text`, tid).Scan(&gl2))
	must(super.QueryRow(ctx, `INSERT INTO products (tenant_id, name, price_cents, gl_code_id) VALUES ($1, 'ice', 600, $2) RETURNING id::text`, tid, gl2).Scan(&prod2))
	must(super.QueryRow(ctx, `INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id) VALUES ($1, 'Kayak 2', 'kayak', 1200, $2) RETURNING id::text`, tid, gl2).Scan(&pt2))
	must(super.QueryRow(ctx, `INSERT INTO vessel_types (tenant_id, name, slug) VALUES ($1, 'Skiff 2', 'skiff') RETURNING id::text`, tid).Scan(&vt2))

	// Active uniqueness is still enforced.
	if _, err := super.Exec(ctx, `INSERT INTO gl_codes (tenant_id, code) VALUES ($1, '4100-ICE')`, tid); err == nil {
		t.Fatal("duplicate active gl_code must fail")
	}
	if _, err := super.Exec(ctx, `INSERT INTO products (tenant_id, name, price_cents, gl_code_id) VALUES ($1, 'ICE', 600, $2)`, tid, gl2); err == nil {
		t.Fatal("duplicate active product name must fail")
	}
	if _, err := super.Exec(ctx, `INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id) VALUES ($1, 'Kayak 3', 'kayak', 1200, $2)`, tid, gl2); err == nil {
		t.Fatal("duplicate active permit_type slug must fail")
	}
	if _, err := super.Exec(ctx, `INSERT INTO vessel_types (tenant_id, name, slug) VALUES ($1, 'Skiff 3', 'skiff')`, tid); err == nil {
		t.Fatal("duplicate active vessel_type slug must fail")
	}

	// Down refuses while soft-deleted rows exist.
	if err := m.Migrate(155); err == nil {
		t.Fatal("0156 down must refuse while removed rows exist")
	}
	must(m.Force(156))

	// Remove the archived rows so down can restore full unique constraints cleanly.
	_, err = super.Exec(ctx, `DELETE FROM products WHERE id = $1`, prod1)
	must(err)
	_, err = super.Exec(ctx, `DELETE FROM permit_types WHERE id = $1`, pt1)
	must(err)
	_, err = super.Exec(ctx, `DELETE FROM vessel_types WHERE id = $1`, vt1)
	must(err)
	_, err = super.Exec(ctx, `DELETE FROM gl_codes WHERE id = $1`, gl1)
	must(err)

	if err := m.Migrate(155); err != nil {
		t.Fatalf("0156 down: %v", err)
	}
	for _, tbl := range []string{"gl_codes", "products", "permit_types", "vessel_types"} {
		if columnExists(ctx, t, super, tbl, "removed_at") {
			t.Fatalf("after 0156 down, %s.removed_at still exists", tbl)
		}
	}
	if err := m.Migrate(156); err != nil {
		t.Fatalf("0156 up again: %v", err)
	}
}
