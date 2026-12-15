package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0068 adds charges.reraised_from: the refunded line that an owed line replaces
// when a refund leaves the permit active. The column is nullable (every other charge has
// none) and the down migration removes it.
func TestMigration0068ReraisedFrom(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)

	m, sqlDB := newMigrator(t, superDSN)
	defer sqlDB.Close()
	if err := m.Migrate(68); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 68: %v", err)
	}
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	defer pool.Close()

	count := func() int {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
			WHERE table_name = 'charges' AND column_name = 'reraised_from' AND is_nullable = 'YES'`).Scan(&n); err != nil {
			t.Fatalf("column: %v", err)
		}
		return n
	}
	if count() != 1 {
		t.Fatal("charges.reraised_from must exist and be nullable")
	}
	if err := m.Migrate(67); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("down to 67: %v", err)
	}
	if count() != 0 {
		t.Fatal("the down migration must drop reraised_from")
	}
}

// Migration 0069 adds payments.applied_cents: the part of an invoice a payment pays. It is
// nullable (NULL = the whole balance, every older payment), positive when set, and the down
// migration removes it.
func TestMigration0069AppliedCents(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)
	m, sqlDB := newMigrator(t, superDSN)
	defer sqlDB.Close()
	if err := m.Migrate(69); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 69: %v", err)
	}
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	defer pool.Close()
	count := func() int {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
			WHERE table_name = 'payments' AND column_name = 'applied_cents' AND is_nullable = 'YES'`).Scan(&n); err != nil {
			t.Fatalf("column: %v", err)
		}
		return n
	}
	if count() != 1 {
		t.Fatal("payments.applied_cents must exist and be nullable")
	}
	if err := m.Migrate(68); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("down to 68: %v", err)
	}
	if count() != 0 {
		t.Fatal("the down migration must drop applied_cents")
	}
}

// Migration 0070 adds payments.card_brand and card_last4 (nullable), and the down removes them.
func TestMigration0070CardDetails(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)
	m, sqlDB := newMigrator(t, superDSN)
	defer sqlDB.Close()
	if err := m.Migrate(70); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 70: %v", err)
	}
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	defer pool.Close()
	count := func() int {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
			WHERE table_name = 'payments' AND column_name IN ('card_brand','card_last4') AND is_nullable = 'YES'`).Scan(&n); err != nil {
			t.Fatalf("columns: %v", err)
		}
		return n
	}
	if count() != 2 {
		t.Fatal("payments.card_brand and card_last4 must exist and be nullable")
	}
	if err := m.Migrate(69); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("down to 69: %v", err)
	}
	if count() != 0 {
		t.Fatal("the down migration must drop the card columns")
	}
}

// Migration 0073 adds the bank fee and the cap on what the municipality covers to
// finance_settings. The bank-fee columns have defaults (0.8%, $0, $5.00 cap). The cap is
// nullable: NULL (cover the whole fee) and 0 (cover nothing) are different rules. The down
// migration removes all four columns.
func TestMigration0073FinanceSettingsBankFees(t *testing.T) {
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
	count := func() int {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
			WHERE table_name = 'finance_settings' AND column_name IN
			('ach_fee_percent_bp','ach_fee_fixed_cents','ach_fee_cap_cents','contribution_cap_cents')`).Scan(&n); err != nil {
			t.Fatalf("columns: %v", err)
		}
		return n
	}
	if count() != 4 {
		t.Fatal("finance_settings must have the four new columns")
	}

	// A new row gets the defaults and a NULL cap; the checks refuse bad values.
	var tid string
	if err := pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('m73', 'M73') RETURNING id`).Scan(&tid); err != nil {
		t.Fatalf("tenant: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO finance_settings (tenant_id) VALUES ($1)`, tid); err != nil {
		t.Fatalf("settings row: %v", err)
	}
	var bp, fixed, capC int
	var contribution *int
	if err := pool.QueryRow(ctx, `SELECT ach_fee_percent_bp, ach_fee_fixed_cents, ach_fee_cap_cents, contribution_cap_cents
		FROM finance_settings WHERE tenant_id = $1`, tid).Scan(&bp, &fixed, &capC, &contribution); err != nil {
		t.Fatalf("read: %v", err)
	}
	if bp != 80 || fixed != 0 || capC != 500 || contribution != nil {
		t.Fatalf("defaults: bp=%d fixed=%d cap=%d contribution=%v", bp, fixed, capC, contribution)
	}
	if _, err := pool.Exec(ctx, `UPDATE finance_settings SET contribution_cap_cents = 0 WHERE tenant_id = $1`, tid); err != nil {
		t.Fatalf("a cap of 0 must be allowed: %v", err)
	}
	for _, bad := range []string{
		`ach_fee_percent_bp = 10000`, `ach_fee_percent_bp = -1`, `ach_fee_fixed_cents = -1`,
		`ach_fee_cap_cents = -1`, `contribution_cap_cents = -1`,
	} {
		if _, err := pool.Exec(ctx, `UPDATE finance_settings SET `+bad+` WHERE tenant_id = $1`, tid); err == nil {
			t.Fatalf("check must refuse %s", bad)
		}
	}

	if err := m.Migrate(72); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("down to 72: %v", err)
	}
	if count() != 0 {
		t.Fatal("the down migration must drop the four columns")
	}
}
