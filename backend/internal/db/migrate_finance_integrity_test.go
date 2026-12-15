package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0064FinanceIntegrity proves the database backstops behind Checkout:
// one pending attempt per invoice, immutable priced lines, and tenant-matching holders.
func TestMigration0064FinanceIntegrity(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)
	m, sqlDB := newMigrator(t, superDSN)
	defer sqlDB.Close()
	if err := m.Migrate(63); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 63: %v", err)
	}
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	defer pool.Close()

	var tenantA, tenantB, holderA, holderB string
	for _, seed := range []struct {
		slug, email string
		tenant      *string
		holder      *string
	}{
		{"fin-a", "fin-a@example.com", &tenantA, &holderA},
		{"fin-b", "fin-b@example.com", &tenantB, &holderB},
	} {
		if err := pool.QueryRow(ctx,
			`INSERT INTO tenants (slug,name) VALUES ($1,$1) RETURNING id`, seed.slug).Scan(seed.tenant); err != nil {
			t.Fatalf("tenant %s: %v", seed.slug, err)
		}
		if err := pool.QueryRow(ctx,
			`WITH ident AS (INSERT INTO identities (email,status) VALUES ($2,'active') RETURNING id)
			 INSERT INTO users (tenant_id,identity_id,email,role)
			 SELECT $1,id,$2,'user' FROM ident RETURNING id`, *seed.tenant, seed.email).Scan(seed.holder); err != nil {
			t.Fatalf("holder %s: %v", seed.slug, err)
		}
	}

	var invoiceID, chargeID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO invoices (tenant_id,invoice_number,holder_user_id) VALUES ($1,1,$2) RETURNING id`,
		tenantA, holderA).Scan(&invoiceID); err != nil {
		t.Fatalf("invoice: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO charges (tenant_id,holder_user_id,kind,invoice_id,description,amount_cents,gl_code)
		 VALUES ($1,$2,'manual',$3,'Integrity probe',1000,'4000-X') RETURNING id`,
		tenantA, holderA, invoiceID).Scan(&chargeID); err != nil {
		t.Fatalf("charge: %v", err)
	}

	for _, sessionID := range []string{"cs_pre_one", "cs_pre_two"} {
		if _, err := pool.Exec(ctx,
			`INSERT INTO payments (tenant_id,holder_user_id,amount_cents,method,status,stripe_checkout_session_id)
			 VALUES ($1,$2,1000,'card','pending',$3)`, tenantA, holderA, sessionID); err != nil {
			t.Fatalf("ambiguous legacy pending %s: %v", sessionID, err)
		}
	}
	if err := m.Migrate(64); err == nil {
		t.Fatal("0064 should refuse ambiguous legacy pending checkouts")
	}
	if err := m.Force(63); err != nil {
		t.Fatalf("clear expected 0064 dirty state: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM payments WHERE stripe_checkout_session_id IN ('cs_pre_one','cs_pre_two')`); err != nil {
		t.Fatalf("reconcile ambiguous legacy rows: %v", err)
	}

	if err := m.Migrate(64); err != nil {
		t.Fatalf("migrate to 64: %v", err)
	}

	var paymentID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO payments (tenant_id,holder_user_id,amount_cents,method,status,
		   stripe_checkout_session_id,checkout_invoice_id,checkout_url)
		 VALUES ($1,$2,1000,'card','pending','cs_one',$3,'https://checkout/one') RETURNING id`,
		tenantA, holderA, invoiceID).Scan(&paymentID); err != nil {
		t.Fatalf("first pending checkout: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO payments (tenant_id,holder_user_id,amount_cents,method,status,
		   stripe_checkout_session_id,checkout_invoice_id,checkout_url)
		 VALUES ($1,$2,1000,'card','pending','cs_two',$3,'https://checkout/two')`,
		tenantA, holderA, invoiceID); err == nil {
		t.Fatal("second pending checkout for one invoice should violate the unique index")
	}
	if _, err := pool.Exec(ctx, `UPDATE charges SET status='void' WHERE id=$1`, chargeID); err == nil {
		t.Fatal("a pending checkout should freeze its priced charge")
	}
	if _, err := pool.Exec(ctx, `UPDATE payments SET status='failed' WHERE id=$1`, paymentID); err != nil {
		t.Fatalf("terminal payment: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE charges SET status='void' WHERE id=$1`, chargeID); err != nil {
		t.Fatalf("terminal checkout should release the charge: %v", err)
	}
	var replacementPayment string
	if err := pool.QueryRow(ctx,
		`INSERT INTO payments (tenant_id,holder_user_id,amount_cents,method,status,
		   stripe_checkout_session_id,checkout_invoice_id,checkout_url)
		 VALUES ($1,$2,1000,'card','pending','cs_three',$3,'https://checkout/three') RETURNING id`,
		tenantA, holderA, invoiceID).Scan(&replacementPayment); err != nil {
		t.Fatalf("replacement after terminal attempt: %v", err)
	}

	for name, sql := range map[string]string{
		"charge":  `INSERT INTO charges (tenant_id,holder_user_id,kind,description,amount_cents,gl_code) VALUES ($1,$2,'manual','Cross tenant',1,'X')`,
		"invoice": `INSERT INTO invoices (tenant_id,invoice_number,holder_user_id) VALUES ($1,2,$2)`,
		"payment": `INSERT INTO payments (tenant_id,holder_user_id,amount_cents,method,status) VALUES ($1,$2,1,'cash','succeeded')`,
	} {
		if _, err := pool.Exec(ctx, sql, tenantA, holderB); err == nil {
			t.Fatalf("cross-tenant %s holder should violate composite FK", name)
		}
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO payments (tenant_id,holder_user_id,amount_cents,method,status,checkout_invoice_id)
		 VALUES ($1,$2,1,'card','failed',$3)`, tenantB, holderB, invoiceID); err == nil {
		t.Fatal("checkout invoice must match the payment tenant and holder")
	}

	// Refunds are durable tenant-scoped attempts. Only one live admin attempt may exist;
	// failed history and multiple dashboard partials are retained.
	var refundPayment, refundAttempt string
	if err := pool.QueryRow(ctx,
		`INSERT INTO payments (tenant_id,holder_user_id,amount_cents,method,status,stripe_payment_intent_id)
		 VALUES ($1,$2,1000,'card','succeeded','pi_integrity') RETURNING id`, tenantA, holderA).
		Scan(&refundPayment); err != nil {
		t.Fatalf("refundable payment: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO payment_refunds (tenant_id,payment_id,amount_cents,currency,status,source,requested_by)
		 VALUES ($1,$2,1000,'usd','pending','admin',$3) RETURNING id`, tenantA, refundPayment, holderA).
		Scan(&refundAttempt); err != nil {
		t.Fatalf("first refund attempt: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO payment_refunds (tenant_id,payment_id,amount_cents,currency,status,source)
		 VALUES ($1,$2,1000,'usd','pending','admin')`, tenantA, refundPayment); err == nil {
		t.Fatal("a payment must not have two live refund attempts")
	}
	if _, err := pool.Exec(ctx,
		`UPDATE payment_refunds SET status='failed',stripe_refund_id='re_old' WHERE id=$1`, refundAttempt); err != nil {
		t.Fatalf("fail first refund attempt: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO payment_refunds (tenant_id,payment_id,stripe_refund_id,amount_cents,currency,status,source)
		 VALUES ($1,$2,'re_new',600,'usd','succeeded','dashboard')`, tenantA, refundPayment); err != nil {
		t.Fatalf("retry after failed refund: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO payment_refunds (tenant_id,payment_id,stripe_refund_id,amount_cents,currency,status,source)
		 VALUES ($1,$2,'re_newer',400,'usd','succeeded','dashboard')`, tenantA, refundPayment); err != nil {
		t.Fatalf("cumulative partial dashboard refund: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO payment_refunds (tenant_id,payment_id,amount_cents,currency,status,source)
		 VALUES ($1,$2,1,'usd','failed','dashboard')`, tenantB, refundPayment); err == nil {
		t.Fatal("refund attempt payment must belong to the same tenant")
	}
	var refundRLS, refundForceRLS bool
	if err := pool.QueryRow(ctx,
		`SELECT relrowsecurity,relforcerowsecurity FROM pg_class WHERE relname='payment_refunds'`).
		Scan(&refundRLS, &refundForceRLS); err != nil || !refundRLS || !refundForceRLS {
		t.Fatalf("payment_refunds must force RLS: enabled=%t forced=%t err=%v", refundRLS, refundForceRLS, err)
	}

	// A legacy pending attempt has no invoice link. Conservatively freeze every invoice
	// line for that holder until its terminal event reconciles the attempt.
	var legacyInvoice, legacyCharge, legacyPayment string
	if err := pool.QueryRow(ctx,
		`INSERT INTO invoices (tenant_id,invoice_number,holder_user_id) VALUES ($1,1,$2) RETURNING id`,
		tenantB, holderB).Scan(&legacyInvoice); err != nil {
		t.Fatalf("legacy invoice: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO charges (tenant_id,holder_user_id,kind,invoice_id,description,amount_cents,gl_code)
		 VALUES ($1,$2,'manual',$3,'Legacy probe',500,'X') RETURNING id`,
		tenantB, holderB, legacyInvoice).Scan(&legacyCharge); err != nil {
		t.Fatalf("legacy charge: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO payments (tenant_id,holder_user_id,amount_cents,method,status,stripe_checkout_session_id)
		 VALUES ($1,$2,500,'card','pending','cs_legacy') RETURNING id`, tenantB, holderB).Scan(&legacyPayment); err != nil {
		t.Fatalf("legacy payment: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE charges SET status='void' WHERE id=$1`, legacyCharge); err == nil {
		t.Fatal("a legacy pending checkout should freeze the holder's priced charges")
	}
	if _, err := pool.Exec(ctx, `UPDATE payments SET status='failed' WHERE id=$1`, legacyPayment); err != nil {
		t.Fatalf("finish legacy payment: %v", err)
	}

	// 0063 cannot safely represent multiple pending checkouts for one holder. Its down
	// migration must refuse until operators drain the extra live attempt.
	var secondInvoice, secondPayment string
	if err := pool.QueryRow(ctx,
		`INSERT INTO invoices (tenant_id,invoice_number,holder_user_id) VALUES ($1,3,$2) RETURNING id`,
		tenantA, holderA).Scan(&secondInvoice); err != nil {
		t.Fatalf("second invoice: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO payments (tenant_id,holder_user_id,amount_cents,method,status,
		   stripe_checkout_session_id,checkout_invoice_id,checkout_url)
		 VALUES ($1,$2,1,'card','pending','cs_four',$3,'https://checkout/four') RETURNING id`,
		tenantA, holderA, secondInvoice).Scan(&secondPayment); err != nil {
		t.Fatalf("second invoice checkout: %v", err)
	}
	if err := m.Migrate(63); err == nil {
		t.Fatal("down migration should refuse multiple pending checkouts for one holder")
	}
	if err := m.Force(64); err != nil {
		t.Fatalf("clear expected dirty migration state: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM payments WHERE id=$1`, secondPayment); err != nil {
		t.Fatalf("drain extra pending checkout: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`UPDATE payments SET stripe_checkout_session_id=NULL, checkout_url=NULL WHERE id=$1`, replacementPayment); err != nil {
		t.Fatalf("make pending attempt unattached: %v", err)
	}
	if err := m.Migrate(63); err == nil {
		t.Fatal("down migration should refuse an unattached pending checkout")
	}
	if err := m.Force(64); err != nil {
		t.Fatalf("clear expected unattached down-migration state: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`UPDATE payments SET stripe_checkout_session_id='cs_three', checkout_url='https://checkout/three' WHERE id=$1`, replacementPayment); err != nil {
		t.Fatalf("reattach pending checkout for safe rollback: %v", err)
	}

	if err := m.Migrate(63); err != nil {
		t.Fatalf("migrate down to 63: %v", err)
	}
	var exists bool
	if err := pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM information_schema.columns
		 WHERE table_name='payments' AND column_name='checkout_invoice_id')`).Scan(&exists); err != nil {
		t.Fatalf("down column check: %v", err)
	}
	if exists {
		t.Fatal("0064 down should remove checkout_invoice_id")
	}
	if err := pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_name='payment_refunds')`).Scan(&exists); err != nil {
		t.Fatalf("down refund-table check: %v", err)
	}
	if exists {
		t.Fatal("0064 down should remove payment_refunds")
	}
}
