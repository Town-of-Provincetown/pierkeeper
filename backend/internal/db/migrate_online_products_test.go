package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestOnlineProductsMigration applies 0088: a product carries online_sale, a sale can be
// settled 'online' with no seller, and purchase_tokens has RLS forced. The down refuses while
// an online purchase exists, and round-trips once it is gone.
func TestOnlineProductsMigration(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)

	m, closeM := depthMigrator(t, superDSN)
	defer closeM()
	if err := m.Migrate(87); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 87: %v", err)
	}
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	defer pool.Close()

	var tid, ident, uid, gl, product, invoice string
	if err := pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('shop-mig', 'Shop') RETURNING id::text`).Scan(&tid); err != nil {
		t.Fatalf("tenant: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO identities (email, status) VALUES ('g@shop.test', 'active') RETURNING id::text`).Scan(&ident); err != nil {
		t.Fatalf("identity: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, email, role, status) VALUES ($1, $2, 'g@shop.test', 'user', 'active') RETURNING id::text`, tid, ident).Scan(&uid); err != nil {
		t.Fatalf("user: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code) VALUES ($1, '4500-ICE') RETURNING id::text`, tid).Scan(&gl); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO products (tenant_id, name, unit, price_cents, gl_code_id) VALUES ($1, 'Ice', 'bag', 500, $2) RETURNING id::text`, tid, gl).Scan(&product); err != nil {
		t.Fatalf("product: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO invoices (tenant_id, holder_user_id, invoice_number, status) VALUES ($1, $2, 1, 'open') RETURNING id::text`, tid, uid).Scan(&invoice); err != nil {
		t.Fatalf("invoice: %v", err)
	}

	if err := m.Migrate(88); err != nil {
		t.Fatalf("migrate to 88: %v", err)
	}

	// The setting defaults to off and takes only the three values.
	var online string
	if err := pool.QueryRow(ctx, `SELECT online_sale FROM products WHERE id=$1`, product).Scan(&online); err != nil || online != "off" {
		t.Fatalf("online_sale default: %q %v", online, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE products SET online_sale='later' WHERE id=$1`, product); err == nil {
		t.Fatal("online_sale 'later' must be refused")
	}
	if _, err := pool.Exec(ctx, `UPDATE products SET online_sale='anyone' WHERE id=$1`, product); err != nil {
		t.Fatalf("online_sale anyone: %v", err)
	}

	// An online purchase has no seller.
	var sale string
	if err := pool.QueryRow(ctx, `INSERT INTO sales (tenant_id, holder_user_id, settlement, total_cents, invoice_id) VALUES ($1, $2, 'online', 1000, $3) RETURNING id::text`, tid, uid, invoice).Scan(&sale); err != nil {
		t.Fatalf("online sale: %v", err)
	}

	// purchase_tokens: RLS forced, the policy, a unique hash.
	var forced, policy bool
	if err := pool.QueryRow(ctx, `SELECT relforcerowsecurity FROM pg_class WHERE relname='purchase_tokens'`).Scan(&forced); err != nil || !forced {
		t.Fatalf("purchase_tokens must FORCE ROW LEVEL SECURITY: %v %v", forced, err)
	}
	if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_policies WHERE tablename='purchase_tokens' AND policyname='tenant_isolation')`).Scan(&policy); err != nil || !policy {
		t.Fatalf("purchase_tokens needs tenant_isolation: %v %v", policy, err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO purchase_tokens (tenant_id, invoice_id, holder_user_id, token_hash, expires_at) VALUES ($1, $2, $3, 'h1', now() + interval '2 hours')`, tid, invoice, uid); err != nil {
		t.Fatalf("token: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO purchase_tokens (tenant_id, invoice_id, holder_user_id, token_hash, expires_at) VALUES ($1, $2, $3, 'h1', now() + interval '2 hours')`, tid, invoice, uid); err == nil {
		t.Fatal("a repeated token hash must be refused")
	}

	// The down refuses while an online purchase exists.
	if err := m.Steps(-1); err == nil {
		t.Fatal("down 0088 must refuse while an online sale exists")
	}
	if err := m.Force(88); err != nil {
		t.Fatalf("force 88: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM sales WHERE id=$1`, sale); err != nil {
		t.Fatal(err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("down 0088: %v", err)
	}
	var hasCol bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_name='products' AND column_name='online_sale')`).Scan(&hasCol); err != nil || hasCol {
		t.Fatalf("online_sale must be gone after the down: %v %v", hasCol, err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO sales (tenant_id, holder_user_id, settlement, total_cents) VALUES ($1, $2, 'online', 1)`, tid, uid); err == nil {
		t.Fatal("'online' must be refused after the down")
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("up again: %v", err)
	}
}
