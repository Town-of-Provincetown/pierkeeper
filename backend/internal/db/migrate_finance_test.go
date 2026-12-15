package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0062FinanceSettings proves 0062 creates finance_settings (RLS forced,
// with the documented defaults) and tenant_stripe_accounts (a NON-RLS platform table
// with a unique stripe_account_id), and that down drops both.
func TestMigration0062FinanceSettings(t *testing.T) {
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

	// finance_settings: RLS forced + defaults.
	var relforce bool
	if err := pool.QueryRow(ctx,
		`SELECT relforcerowsecurity FROM pg_class WHERE relname='finance_settings'`).Scan(&relforce); err != nil {
		t.Fatalf("rls check: %v", err)
	}
	if !relforce {
		t.Fatal("finance_settings does not FORCE row level security")
	}
	var tid string
	if err := pool.QueryRow(ctx,
		`INSERT INTO tenants (slug, name) VALUES ('fin','Fin') RETURNING id`).Scan(&tid); err != nil {
		t.Fatalf("tenant: %v", err)
	}
	var mode string
	var bp, fixed int
	if err := pool.QueryRow(ctx,
		`INSERT INTO finance_settings (tenant_id) VALUES ($1)
		 RETURNING convenience_fee_mode, convenience_fee_percent_bp, convenience_fee_fixed_cents`, tid).
		Scan(&mode, &bp, &fixed); err != nil {
		t.Fatalf("defaults insert: %v", err)
	}
	if mode != "absorb" || bp != 290 || fixed != 30 {
		t.Fatalf("defaults: mode=%q bp=%d fixed=%d", mode, bp, fixed)
	}

	// tenant_stripe_accounts: NO RLS (platform table), unique account id.
	var rls bool
	if err := pool.QueryRow(ctx,
		`SELECT relrowsecurity FROM pg_class WHERE relname='tenant_stripe_accounts'`).Scan(&rls); err != nil {
		t.Fatalf("stripe accounts rls check: %v", err)
	}
	if rls {
		t.Fatal("tenant_stripe_accounts must be a non-RLS platform table")
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO tenant_stripe_accounts (tenant_id, stripe_account_id) VALUES ($1,'acct_x1')`, tid); err != nil {
		t.Fatalf("insert account: %v", err)
	}
	var tid2 string
	if err := pool.QueryRow(ctx,
		`INSERT INTO tenants (slug, name) VALUES ('fin2','Fin2') RETURNING id`).Scan(&tid2); err != nil {
		t.Fatalf("tenant2: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO tenant_stripe_accounts (tenant_id, stripe_account_id) VALUES ($1,'acct_x1')`, tid2); err == nil {
		t.Fatal("duplicate stripe_account_id should violate the UNIQUE constraint")
	}

	// Down to 0061 drops both tables cleanly.
	if err := m.Migrate(61); err != nil {
		t.Fatalf("migrate down to 61: %v", err)
	}
	var exists bool
	if err := pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_name IN ('finance_settings','tenant_stripe_accounts'))`).Scan(&exists); err != nil {
		t.Fatalf("down check: %v", err)
	}
	if exists {
		t.Fatal("0062 down should drop finance_settings + tenant_stripe_accounts")
	}
}
