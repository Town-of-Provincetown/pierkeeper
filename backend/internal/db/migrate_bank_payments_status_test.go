package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0074 adds tenant_stripe_accounts.bank_payments_status. An existing account
// gets 'unknown' (fail closed), the CHECK uses the card vocabulary, and the down
// migration removes the column.
func TestMigration0074BankPaymentsStatus(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)
	m, sqlDB := newMigrator(t, superDSN)
	defer sqlDB.Close()
	if err := m.Migrate(73); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 73: %v", err)
	}
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	defer pool.Close()

	var tenantID string
	if err := pool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('bank-town','Bank Town') RETURNING id`).Scan(&tenantID); err != nil {
		t.Fatalf("tenant: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO tenant_stripe_accounts (tenant_id,stripe_account_id) VALUES ($1,'acct_bank_town')`, tenantID); err != nil {
		t.Fatalf("account: %v", err)
	}
	if err := m.Migrate(74); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 74: %v", err)
	}

	var status string
	if err := pool.QueryRow(ctx,
		`SELECT bank_payments_status FROM tenant_stripe_accounts WHERE tenant_id=$1`, tenantID).Scan(&status); err != nil {
		t.Fatalf("read: %v", err)
	}
	if status != "unknown" {
		t.Fatalf("an existing account must start at unknown, got %q", status)
	}
	for _, ok := range []string{"active", "pending", "restricted", "unsupported", "unknown"} {
		if _, err := pool.Exec(ctx,
			`UPDATE tenant_stripe_accounts SET bank_payments_status=$2 WHERE tenant_id=$1`, tenantID, ok); err != nil {
			t.Fatalf("status %q must be allowed: %v", ok, err)
		}
	}
	if _, err := pool.Exec(ctx,
		`UPDATE tenant_stripe_accounts SET bank_payments_status='invented' WHERE tenant_id=$1`, tenantID); err == nil {
		t.Fatal("the CHECK must reject an unknown status word")
	}

	if err := m.Migrate(73); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("down to 73: %v", err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
		WHERE table_name = 'tenant_stripe_accounts' AND column_name = 'bank_payments_status'`).Scan(&n); err != nil {
		t.Fatalf("column: %v", err)
	}
	if n != 0 {
		t.Fatal("the down migration must drop bank_payments_status")
	}
}
