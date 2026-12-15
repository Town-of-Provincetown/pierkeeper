package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0075 adds tenant_stripe_accounts.bank_method_enabled. An existing account
// gets false (fail closed) until the next status refresh, and the down migration
// removes the column.
func TestMigration0075BankMethodEnabled(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)
	m, sqlDB := newMigrator(t, superDSN)
	defer sqlDB.Close()
	if err := m.Migrate(74); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 74: %v", err)
	}
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	defer pool.Close()

	var tenantID string
	if err := pool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('bank-method-town','Bank Method Town') RETURNING id`).Scan(&tenantID); err != nil {
		t.Fatalf("tenant: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO tenant_stripe_accounts (tenant_id,stripe_account_id,bank_payments_status) VALUES ($1,'acct_bank_method','active')`, tenantID); err != nil {
		t.Fatalf("account: %v", err)
	}
	if err := m.Migrate(75); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 75: %v", err)
	}

	var enabled bool
	if err := pool.QueryRow(ctx,
		`SELECT bank_method_enabled FROM tenant_stripe_accounts WHERE tenant_id=$1`, tenantID).Scan(&enabled); err != nil {
		t.Fatalf("read: %v", err)
	}
	if enabled {
		t.Fatal("an existing account must start with the bank method off (fail closed)")
	}
	if _, err := pool.Exec(ctx,
		`UPDATE tenant_stripe_accounts SET bank_method_enabled=true WHERE tenant_id=$1`, tenantID); err != nil {
		t.Fatalf("set: %v", err)
	}

	if err := m.Migrate(74); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("down to 74: %v", err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
		WHERE table_name = 'tenant_stripe_accounts' AND column_name = 'bank_method_enabled'`).Scan(&n); err != nil {
		t.Fatalf("column: %v", err)
	}
	if n != 0 {
		t.Fatal("the down migration must drop bank_method_enabled")
	}
}
