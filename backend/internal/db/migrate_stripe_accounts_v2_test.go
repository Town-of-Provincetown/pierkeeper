package db_test

import (
	"context"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0065RejectsLegacyAccounts proves the greenfield cutover cannot
// silently retain an incompatible v1 Express account mapping.
func TestMigration0065RejectsLegacyAccounts(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)
	m, sqlDB := newMigrator(t, superDSN)
	defer sqlDB.Close()
	if err := m.Migrate(64); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 64: %v", err)
	}
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	defer pool.Close()

	var tenantID string
	if err := pool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('v2-town','V2 Town') RETURNING id`).Scan(&tenantID); err != nil {
		t.Fatalf("tenant: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO tenant_stripe_accounts (tenant_id,stripe_account_id,charges_enabled,details_submitted)
		 VALUES ($1,'acct_pre_v2',true,true)`, tenantID); err != nil {
		t.Fatalf("legacy account: %v", err)
	}
	if err := m.Migrate(65); err == nil || !strings.Contains(err.Error(), "requires tenant_stripe_accounts to be empty") {
		t.Fatalf("migration should reject legacy account rows, got %v", err)
	}
}

// TestMigration0065StripeAccountsV2 proves safe defaults, state constraints,
// and down reversibility for accounts created after the v2 cutover.
func TestMigration0065StripeAccountsV2(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)
	m, sqlDB := newMigrator(t, superDSN)
	defer sqlDB.Close()
	if err := m.Migrate(65); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 65: %v", err)
	}
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	defer pool.Close()

	var tenantID string
	if err := pool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('v2-town','V2 Town') RETURNING id`).Scan(&tenantID); err != nil {
		t.Fatalf("tenant: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO tenant_stripe_account_creation_intents (tenant_id,municipality_name,contact_email)
		 VALUES ($1,'V2 Town','admin@v2-town.test')`, tenantID); err != nil {
		t.Fatalf("v2 account creation intent: %v", err)
	}
	var rlsEnabled, rlsForced, tenantPolicy bool
	if err := pool.QueryRow(ctx, `
		SELECT c.relrowsecurity,
		       c.relforcerowsecurity,
		       EXISTS (
		           SELECT 1 FROM pg_policy p
		           WHERE p.polrelid = c.oid AND p.polname = 'tenant_isolation'
		       )
		FROM pg_class c
		WHERE c.oid = 'tenant_stripe_account_creation_intents'::regclass`).
		Scan(&rlsEnabled, &rlsForced, &tenantPolicy); err != nil {
		t.Fatalf("creation intent RLS metadata: %v", err)
	}
	if !rlsEnabled || !rlsForced || !tenantPolicy {
		t.Fatalf("creation intent must enable+force RLS with tenant policy: enabled=%t forced=%t policy=%t",
			rlsEnabled, rlsForced, tenantPolicy)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO tenant_stripe_accounts (tenant_id,stripe_account_id) VALUES ($1,'acct_v2')`, tenantID); err != nil {
		t.Fatalf("v2 account: %v", err)
	}

	var card, payouts string
	var due, futureDue int
	var closed bool
	if err := pool.QueryRow(ctx,
		`SELECT card_payments_status,payouts_status,requirements_due,future_requirements_due,closed
		 FROM tenant_stripe_accounts WHERE tenant_id=$1`, tenantID).
		Scan(&card, &payouts, &due, &futureDue, &closed); err != nil {
		t.Fatalf("v2 state: %v", err)
	}
	if card != "unknown" || payouts != "unknown" || due != 0 || futureDue != 0 || closed {
		t.Fatalf("new v2 row defaults must fail closed: card=%s payouts=%s due=%d future=%d closed=%t", card, payouts, due, futureDue, closed)
	}
	if _, err := pool.Exec(ctx, `UPDATE tenant_stripe_accounts SET card_payments_status='invented' WHERE tenant_id=$1`, tenantID); err == nil {
		t.Fatal("invalid capability status should violate the check")
	}
	if _, err := pool.Exec(ctx, `UPDATE tenant_stripe_accounts SET requirements_due=-1 WHERE tenant_id=$1`, tenantID); err == nil {
		t.Fatal("negative requirements count should violate the check")
	}
	if _, err := pool.Exec(ctx,
		`UPDATE tenant_stripe_accounts SET card_payments_status='active',payouts_status='active' WHERE tenant_id=$1`, tenantID); err != nil {
		t.Fatalf("set active state: %v", err)
	}

	if err := m.Migrate(64); err != nil {
		t.Fatalf("migrate down to 64: %v", err)
	}
	var chargesEnabled, detailsSubmitted bool
	if err := pool.QueryRow(ctx,
		`SELECT charges_enabled,details_submitted FROM tenant_stripe_accounts WHERE tenant_id=$1`, tenantID).
		Scan(&chargesEnabled, &detailsSubmitted); err != nil {
		t.Fatalf("rolled-back state: %v", err)
	}
	if !chargesEnabled || !detailsSubmitted {
		t.Fatalf("down migration did not preserve compatible active state: charges=%t details=%t", chargesEnabled, detailsSubmitted)
	}
	var intentTable string
	if err := pool.QueryRow(ctx,
		`SELECT COALESCE(to_regclass('public.tenant_stripe_account_creation_intents')::text,'')`).Scan(&intentTable); err != nil {
		t.Fatalf("check rolled-back creation intent table: %v", err)
	}
	if intentTable != "" {
		t.Fatalf("down migration retained creation intent table %q", intentTable)
	}
}
