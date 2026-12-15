package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestProductsSalesMigration applies 0082: products and sales have RLS forced, a product
// line needs its product, existing admins get sales.record, and the migration round-trips.
// The down refuses while a product line exists.
func TestProductsSalesMigration(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)

	m, closeM := depthMigrator(t, superDSN)
	defer closeM()
	if err := m.Migrate(81); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 81: %v", err)
	}
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	defer pool.Close()

	var tid string
	if err := pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('sales-mig', 'Sales') RETURNING id::text`).Scan(&tid); err != nil {
		t.Fatalf("tenant: %v", err)
	}
	var adminID, userID string
	for i, role := range []string{"admin", "user"} {
		var ident, uid string
		email := []string{"a@sales.test", "u@sales.test"}[i]
		if err := pool.QueryRow(ctx, `INSERT INTO identities (email, status) VALUES ($1, 'active') RETURNING id::text`, email).Scan(&ident); err != nil {
			t.Fatalf("identity: %v", err)
		}
		if err := pool.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, email, role, status, permissions)
			VALUES ($1, $2, $3, $4, 'active', CASE WHEN $4 = 'admin' THEN ARRAY['messages.send'] ELSE '{}' END) RETURNING id::text`,
			tid, ident, email, role).Scan(&uid); err != nil {
			t.Fatalf("user: %v", err)
		}
		if role == "admin" {
			adminID = uid
		} else {
			userID = uid
		}
	}
	if err := m.Migrate(82); err != nil {
		t.Fatalf("migrate to 82: %v", err)
	}
	var adminPerms, userPerms []string
	if err := pool.QueryRow(ctx, `SELECT permissions FROM users WHERE id=$1`, adminID).Scan(&adminPerms); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT permissions FROM users WHERE id=$1`, userID).Scan(&userPerms); err != nil {
		t.Fatal(err)
	}
	if len(adminPerms) != 2 || adminPerms[1] != "sales.record" || len(userPerms) != 0 {
		t.Fatalf("grant: admin %v user %v", adminPerms, userPerms)
	}
	for _, table := range []string{"products", "sales"} {
		var forced, policy bool
		if err := pool.QueryRow(ctx, `SELECT relforcerowsecurity FROM pg_class WHERE relname=$1`, table).Scan(&forced); err != nil || !forced {
			t.Fatalf("%s must FORCE ROW LEVEL SECURITY: %v %v", table, forced, err)
		}
		if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_policies WHERE tablename=$1 AND policyname='tenant_isolation')`, table).Scan(&policy); err != nil || !policy {
			t.Fatalf("%s needs tenant_isolation: %v %v", table, policy, err)
		}
	}
	var allowed bool
	var limit *int
	if err := pool.QueryRow(ctx, `SELECT account_allowed, account_limit_cents FROM users WHERE id=$1`, userID).Scan(&allowed, &limit); err != nil || allowed || limit != nil {
		t.Fatalf("account defaults: %v %v %v", allowed, limit, err)
	}

	var gl string
	if err := pool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code) VALUES ($1, '4500-ICE') RETURNING id::text`, tid).Scan(&gl); err != nil {
		t.Fatal(err)
	}
	var product string
	if err := pool.QueryRow(ctx, `INSERT INTO products (tenant_id, name, unit, price_cents, gl_code_id) VALUES ($1, 'Ice', 'bag', 500, $2) RETURNING id::text`, tid, gl).Scan(&product); err != nil {
		t.Fatalf("product: %v", err)
	}
	// The name is unique in a municipality, whatever its case.
	if _, err := pool.Exec(ctx, `INSERT INTO products (tenant_id, name, price_cents, gl_code_id) VALUES ($1, 'ICE', 1, $2)`, tid, gl); err == nil {
		t.Fatal("a second product named ICE must be refused")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO products (tenant_id, name, price_cents, gl_code_id) VALUES ($1, 'Bait', -1, $2)`, tid, gl); err == nil {
		t.Fatal("a negative price must be refused")
	}
	// A product charge needs its product, quantity and unit price.
	if _, err := pool.Exec(ctx, `INSERT INTO charges (tenant_id, holder_user_id, kind, description, amount_cents, gl_code)
		VALUES ($1, $2, 'product', 'Ice', 500, '4500-ICE')`, tid, userID); err == nil {
		t.Fatal("a product charge without its product must be refused")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO charges (tenant_id, holder_user_id, kind, description, amount_cents, gl_code, product_id, quantity, unit_price_cents, on_account)
		VALUES ($1, $2, 'product', 'Ice × 2 (bag @ $5.00)', 1000, '4500-ICE', $3, 2, 500, true)`, tid, userID, product); err != nil {
		t.Fatalf("product charge: %v", err)
	}
	// The down refuses while a product line exists.
	if err := m.Steps(-1); err == nil {
		t.Fatal("down 0082 must refuse while a product charge exists")
	}
	// The failed down left the version dirty; the refusal rolled the whole file back.
	if err := m.Force(82); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM charges WHERE kind='product'`); err != nil {
		t.Fatal(err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("down 0082: %v", err)
	}
	var col bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_name='users' AND column_name='account_allowed')`).Scan(&col); err != nil || col {
		t.Fatalf("after down, users.account_allowed must be gone: %v %v", col, err)
	}
	if err := pool.QueryRow(ctx, `SELECT permissions FROM users WHERE id=$1`, adminID).Scan(&adminPerms); err != nil || len(adminPerms) != 1 {
		t.Fatalf("after down, sales.record is removed: %v %v", adminPerms, err)
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0082: %v", err)
	}
}
