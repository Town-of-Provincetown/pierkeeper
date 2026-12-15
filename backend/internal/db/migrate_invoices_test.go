package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0063InvoicesPayments proves 0063 creates invoices + payments (RLS
// forced), evolves charges (invoice/payment links; kind/status CHECKs widened), and
// backfills existing OWED un-invoiced charges into one open invoice per holder —
// while paid history stays un-invoiced. Down narrows the CHECKs and drops cleanly.
func TestMigration0063InvoicesPayments(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)

	m, sqlDB := newMigrator(t, superDSN)
	defer sqlDB.Close()
	if err := m.Migrate(62); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 62: %v", err)
	}
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	defer pool.Close()

	// Seed: tenant, member, permit type (registry-linked), three charges.
	var tid, member string
	if err := pool.QueryRow(ctx,
		`INSERT INTO tenants (slug, name) VALUES ('inv','Inv') RETURNING id`).Scan(&tid); err != nil {
		t.Fatalf("tenant: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`WITH i AS (INSERT INTO identities (email,status) VALUES ('inv@example.com','active') RETURNING id)
		 INSERT INTO users (tenant_id, identity_id, email, role)
		 SELECT $1, id, 'inv@example.com', 'user' FROM i RETURNING id`, tid).Scan(&member); err != nil {
		t.Fatalf("member: %v", err)
	}
	for _, c := range []struct {
		desc, status string
		cents        int
	}{
		{"Mooring permit", "owed", 15000},
		{"Kayak rack", "owed", 12000},
		{"Old paid fee", "paid", 5000},
	} {
		if _, err := pool.Exec(ctx,
			`INSERT INTO charges (tenant_id, holder_user_id, kind, description, amount_cents, gl_code, status)
			 VALUES ($1,$2,'permit_fee',$3,$4,'4000-X',$5)`, tid, member, c.desc, c.cents, c.status); err != nil {
			t.Fatalf("seed charge %s: %v", c.desc, err)
		}
	}

	// Up to 0063.
	if err := m.Migrate(63); err != nil {
		t.Fatalf("migrate to 63: %v", err)
	}
	for _, tbl := range []string{"invoices", "payments"} {
		var relforce bool
		if err := pool.QueryRow(ctx,
			`SELECT relforcerowsecurity FROM pg_class WHERE relname=$1`, tbl).Scan(&relforce); err != nil {
			t.Fatalf("%s rls check: %v", tbl, err)
		}
		if !relforce {
			t.Fatalf("%s does not FORCE row level security", tbl)
		}
	}

	// Backfill: the two owed charges share ONE open invoice numbered 1; paid stays out.
	var invoiceID string
	var n, num int
	if err := pool.QueryRow(ctx,
		`SELECT c.invoice_id::text, count(*) OVER (), i.invoice_number
		 FROM charges c JOIN invoices i ON i.id = c.invoice_id
		 WHERE c.tenant_id=$1 AND c.status='owed' LIMIT 1`, tid).Scan(&invoiceID, &n, &num); err != nil {
		t.Fatalf("backfill read: %v", err)
	}
	if n != 2 || num != 1 {
		t.Fatalf("expected 2 owed charges on invoice #1, got n=%d num=%d", n, num)
	}
	var distinct int
	if err := pool.QueryRow(ctx,
		`SELECT count(DISTINCT invoice_id) FROM charges WHERE tenant_id=$1 AND status='owed'`, tid).Scan(&distinct); err != nil {
		t.Fatalf("distinct: %v", err)
	}
	if distinct != 1 {
		t.Fatalf("owed charges should share one invoice, got %d", distinct)
	}
	var paidInvoice *string
	if err := pool.QueryRow(ctx,
		`SELECT invoice_id::text FROM charges WHERE tenant_id=$1 AND status='paid'`, tid).Scan(&paidInvoice); err != nil {
		t.Fatalf("paid read: %v", err)
	}
	if paidInvoice != nil {
		t.Fatal("paid charge must stay un-invoiced")
	}
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM invoices WHERE id=$1`, invoiceID).Scan(&status); err != nil {
		t.Fatalf("invoice status: %v", err)
	}
	if status != "open" {
		t.Fatalf("backfilled invoice status = %q, want open", status)
	}

	// Widened CHECKs accept the new values (probe rows, deleted after asserting so the
	// down migration exercises a clean narrowing).
	if _, err := pool.Exec(ctx,
		`INSERT INTO charges (tenant_id, holder_user_id, kind, description, amount_cents, gl_code, status)
		 VALUES ($1,$2,'manual','Probe',100,'X','refunded')`, tid, member); err != nil {
		t.Fatalf("widened CHECK should accept manual/refunded: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM charges WHERE description='Probe'`); err != nil {
		t.Fatalf("delete probe: %v", err)
	}

	// UNIQUE(tenant_id, invoice_number) backstop.
	if _, err := pool.Exec(ctx,
		`INSERT INTO invoices (tenant_id, invoice_number, holder_user_id) VALUES ($1, 1, $2)`, tid, member); err == nil {
		t.Fatal("duplicate invoice_number should violate UNIQUE(tenant_id, invoice_number)")
	}

	// Down to 0062: columns/tables gone, CHECKs narrowed again.
	if err := m.Migrate(62); err != nil {
		t.Fatalf("migrate down to 62: %v", err)
	}
	var exists bool
	if err := pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_name IN ('invoices','payments'))`).Scan(&exists); err != nil {
		t.Fatalf("down tables check: %v", err)
	}
	if exists {
		t.Fatal("0063 down should drop invoices + payments")
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO charges (tenant_id, holder_user_id, kind, description, amount_cents, gl_code)
		 VALUES ($1,$2,'manual','Nope',100,'X')`, tid, member); err == nil {
		t.Fatal("narrowed kind CHECK should reject 'manual' after down")
	}
}
