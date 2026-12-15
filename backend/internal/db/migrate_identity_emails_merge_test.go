package db_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0155IdentityEmailsAndAccountMerge verifies migration 0155 up backfill, schema
// constraints, identity_town_records SECURITY DEFINER execution, deferrable FK, down guard and
// reversal, and clean re-application.
func TestMigration0155IdentityEmailsAndAccountMerge(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	if err := m.Migrate(154); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 154: %v", err)
	}

	super, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("superpool: %v", err)
	}
	defer super.Close()

	// Seed pre-0155 tenants, identities (verified mixed-case, unverified, phone-only),
	// town memberships (active and deactivated), an invoice, and a checkout payment.
	var tidA, tidB uuid.UUID
	if err := super.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('m0155a', 'Town A') RETURNING id`).Scan(&tidA); err != nil {
		t.Fatalf("insert tenant A: %v", err)
	}
	if err := super.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('m0155b', 'Town B') RETURNING id`).Scan(&tidB); err != nil {
		t.Fatalf("insert tenant B: %v", err)
	}

	verifiedAt := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	var idAlice, idBob, idPhoneOnly uuid.UUID
	if err := super.QueryRow(ctx, `
		INSERT INTO identities (email, email_verified_at, phone, display_name, status)
		VALUES ('  Alice.Primary@Example.Test  ', $1, '+15085550101', 'Alice', 'active')
		RETURNING id`, verifiedAt).Scan(&idAlice); err != nil {
		t.Fatalf("insert alice: %v", err)
	}
	if err := super.QueryRow(ctx, `
		INSERT INTO identities (email, email_verified_at, phone, display_name, status)
		VALUES ('bob.unverified@example.test', NULL, NULL, 'Bob', 'active')
		RETURNING id`).Scan(&idBob); err != nil {
		t.Fatalf("insert bob: %v", err)
	}
	if err := super.QueryRow(ctx, `
		INSERT INTO identities (email, phone, display_name, status)
		VALUES (NULL, '+15085550102', 'Phone Only', 'active')
		RETURNING id`).Scan(&idPhoneOnly); err != nil {
		t.Fatalf("insert phone-only: %v", err)
	}

	var aliceUserA, aliceUserB, bobUserA uuid.UUID
	if err := super.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, 'alice.primary@example.test', 'user', 'active')
		RETURNING id`, tidA, idAlice).Scan(&aliceUserA); err != nil {
		t.Fatalf("insert alice user A: %v", err)
	}
	if err := super.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, 'alice.primary@example.test', 'admin', 'deactivated')
		RETURNING id`, tidB, idAlice).Scan(&aliceUserB); err != nil {
		t.Fatalf("insert alice user B: %v", err)
	}
	if err := super.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, 'bob.unverified@example.test', 'user', 'active')
		RETURNING id`, tidA, idBob).Scan(&bobUserA); err != nil {
		t.Fatalf("insert bob user A: %v", err)
	}

	var invID uuid.UUID
	if err := super.QueryRow(ctx, `
		INSERT INTO invoices (tenant_id, holder_user_id, invoice_number, status)
		VALUES ($1, $2, 1001, 'open')
		RETURNING id`, tidA, bobUserA).Scan(&invID); err != nil {
		t.Fatalf("insert invoice: %v", err)
	}
	var payID uuid.UUID
	if err := super.QueryRow(ctx, `
		INSERT INTO payments (tenant_id, holder_user_id, checkout_invoice_id, amount_cents, method, channel, status)
		VALUES ($1, $2, $3, 2500, 'card', 'online', 'pending')
		RETURNING id`, tidA, bobUserA, invID).Scan(&payID); err != nil {
		t.Fatalf("insert payment: %v", err)
	}

	// Apply migration 0155 up.
	if err := m.Steps(1); err != nil {
		t.Fatalf("migrate 0155 up: %v", err)
	}

	// Legacy columns and constraints on identities must be gone.
	var legacyCols int
	if err := super.QueryRow(ctx, `
		SELECT count(*) FROM information_schema.columns
		WHERE table_name = 'identities' AND column_name IN ('email', 'email_verified_at')`).Scan(&legacyCols); err != nil || legacyCols != 0 {
		t.Fatalf("legacy email columns still exist: count=%d err=%v", legacyCols, err)
	}
	var legacyConstraints int
	if err := super.QueryRow(ctx, `
		SELECT count(*) FROM pg_constraint
		WHERE conrelid = 'identities'::regclass AND conname IN ('identities_contact_check', 'identities_email_key')`).Scan(&legacyConstraints); err != nil || legacyConstraints != 0 {
		t.Fatalf("legacy constraints still exist: count=%d err=%v", legacyConstraints, err)
	}

	// Verify backfill in identity_emails.
	var aliceEmail string
	var alicePrimary bool
	var aliceVerified *time.Time
	if err := super.QueryRow(ctx, `
		SELECT email, is_primary, verified_at
		FROM identity_emails WHERE identity_id = $1`, idAlice).Scan(&aliceEmail, &alicePrimary, &aliceVerified); err != nil {
		t.Fatalf("query alice email: %v", err)
	}
	if aliceEmail != "alice.primary@example.test" || !alicePrimary || aliceVerified == nil || !aliceVerified.Equal(verifiedAt) {
		t.Fatalf("unexpected alice backfill: email=%q primary=%v verified=%v", aliceEmail, alicePrimary, aliceVerified)
	}

	var bobEmail string
	var bobPrimary bool
	var bobVerified *time.Time
	if err := super.QueryRow(ctx, `
		SELECT email, is_primary, verified_at
		FROM identity_emails WHERE identity_id = $1`, idBob).Scan(&bobEmail, &bobPrimary, &bobVerified); err != nil {
		t.Fatalf("query bob email: %v", err)
	}
	if bobEmail != "bob.unverified@example.test" || !bobPrimary || bobVerified != nil {
		t.Fatalf("unexpected bob backfill: email=%q primary=%v verified=%v", bobEmail, bobPrimary, bobVerified)
	}

	var phoneEmailCount int
	if err := super.QueryRow(ctx, `SELECT count(*) FROM identity_emails WHERE identity_id = $1`, idPhoneOnly).Scan(&phoneEmailCount); err != nil || phoneEmailCount != 0 {
		t.Fatalf("phone-only identity must have 0 email rows: count=%d err=%v", phoneEmailCount, err)
	}

	// Verify identity_emails constraints.
	expectFail := func(name, sql string, args ...any) {
		t.Helper()
		if _, err := super.Exec(ctx, sql, args...); err == nil {
			t.Fatalf("%s: expected error, got nil", name)
		}
	}
	expectFail("duplicate email across identities", `INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) VALUES ($1, 'alice.primary@example.test', false, now())`, idBob)
	expectFail("second primary email on same identity", `INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) VALUES ($1, 'alice.second@example.test', true, now())`, idAlice)
	expectFail("unverified alias", `INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) VALUES ($1, 'alice.unverified@example.test', false, NULL)`, idAlice)
	expectFail("uppercase email", `INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) VALUES ($1, 'Alice.Upper@example.test', false, now())`, idAlice)

	// Inserting a verified alias succeeds.
	if _, err := super.Exec(ctx, `
		INSERT INTO identity_emails (identity_id, email, is_primary, verified_at)
		VALUES ($1, 'alice.alias@example.test', false, now())`, idAlice); err != nil {
		t.Fatalf("insert verified alias: %v", err)
	}

	// Verify identity_merge_challenges allows NULL secondary_identity_id for dummy challenges.
	if _, err := super.Exec(ctx, `
		INSERT INTO identity_merge_challenges (primary_identity_id, secondary_identity_id, channel, destination, code_hash, challenge_token_hash, expires_at)
		VALUES ($1, NULL, 'email', 'nobody@example.test', 'codehash', 'tokhash', now() + interval '10 minutes')`, idAlice); err != nil {
		t.Fatalf("insert dummy merge challenge: %v", err)
	}

	// Verify identity_town_records(uuid) runs as harbor_app and returns both active and deactivated rows.
	tx, err := super.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `SET LOCAL ROLE harbor_app`); err != nil {
		t.Fatal(err)
	}
	rows, err := tx.Query(ctx, `SELECT user_id, tenant_id, slug, role, status FROM identity_town_records($1)`, idAlice)
	if err != nil {
		t.Fatalf("call identity_town_records as harbor_app: %v", err)
	}
	var townStatuses = map[string]string{}
	for rows.Next() {
		var uid, tid uuid.UUID
		var slug, role, status string
		if err := rows.Scan(&uid, &tid, &slug, &role, &status); err != nil {
			t.Fatal(err)
		}
		townStatuses[slug] = status
	}
	rows.Close()
	if len(townStatuses) != 2 || townStatuses["m0155a"] != "active" || townStatuses["m0155b"] != "deactivated" {
		t.Fatalf("unexpected identity_town_records output: %+v", townStatuses)
	}
	_ = tx.Rollback(ctx)

	// Verify payments_tenant_checkout_holder_key is deferrable and allows invoice/payment swap in one tx.
	var deferrable bool
	if err := super.QueryRow(ctx, `
		SELECT condeferrable FROM pg_constraint
		WHERE conrelid = 'payments'::regclass AND conname = 'payments_tenant_checkout_holder_key'`).Scan(&deferrable); err != nil || !deferrable {
		t.Fatalf("payments_tenant_checkout_holder_key must be deferrable: deferrable=%v err=%v", deferrable, err)
	}
	dtx, err := super.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dtx.Exec(ctx, `SET CONSTRAINTS payments_tenant_checkout_holder_key DEFERRED`); err != nil {
		t.Fatalf("defer constraint: %v", err)
	}
	if _, err := dtx.Exec(ctx, `UPDATE invoices SET holder_user_id = $1 WHERE id = $2`, aliceUserA, invID); err != nil {
		t.Fatalf("update invoice holder with deferred FK: %v", err)
	}
	if _, err := dtx.Exec(ctx, `UPDATE payments SET holder_user_id = $1 WHERE id = $2`, aliceUserA, payID); err != nil {
		t.Fatalf("update payment holder with deferred FK: %v", err)
	}
	if err := dtx.Commit(ctx); err != nil {
		t.Fatalf("commit deferred holder swap: %v", err)
	}

	// Down migration must refuse if any identity lacks both email and phone.
	var idContactless uuid.UUID
	if err := super.QueryRow(ctx, `INSERT INTO identities (display_name, status) VALUES ('No Contact', 'active') RETURNING id`).Scan(&idContactless); err != nil {
		t.Fatalf("insert contactless identity: %v", err)
	}
	err = m.Steps(-1)
	if err == nil || !strings.Contains(err.Error(), "cannot reverse 0155 while identities without an email or phone exist") {
		t.Fatalf("expected down guard refusal, got %v", err)
	}
	if _, dirty, _ := m.Version(); dirty {
		if err := m.Force(155); err != nil {
			t.Fatalf("force 155: %v", err)
		}
	}
	if _, err := super.Exec(ctx, `DELETE FROM identities WHERE id = $1`, idContactless); err != nil {
		t.Fatalf("delete contactless identity: %v", err)
	}

	// Now down migration succeeds (keeping phone-only identity intact) and restores pre-0155 state.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("migrate 0155 down: %v", err)
	}

	for _, tbl := range []string{"identity_emails", "identity_merge_challenges"} {
		var exists bool
		if err := super.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, tbl).Scan(&exists); err != nil || exists {
			t.Fatalf("table %s must be dropped after down: exists=%v err=%v", tbl, exists, err)
		}
	}
	var fnExists bool
	if err := super.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_proc WHERE proname = 'identity_town_records')`).Scan(&fnExists); err != nil || fnExists {
		t.Fatalf("identity_town_records must be dropped after down: exists=%v err=%v", fnExists, err)
	}

	// Primary email (not alias) and verification timestamps are restored onto identities.
	var restoredAliceEmail *string
	var restoredAliceVerified *time.Time
	if err := super.QueryRow(ctx, `SELECT email, email_verified_at FROM identities WHERE id = $1`, idAlice).Scan(&restoredAliceEmail, &restoredAliceVerified); err != nil {
		t.Fatalf("query restored alice: %v", err)
	}
	if restoredAliceEmail == nil || *restoredAliceEmail != "alice.primary@example.test" || restoredAliceVerified == nil || !restoredAliceVerified.Equal(verifiedAt) {
		t.Fatalf("unexpected restored alice: email=%v verified=%v", restoredAliceEmail, restoredAliceVerified)
	}
	var restoredPhoneEmail *string
	var restoredPhoneNumber *string
	if err := super.QueryRow(ctx, `SELECT email, phone FROM identities WHERE id = $1`, idPhoneOnly).Scan(&restoredPhoneEmail, &restoredPhoneNumber); err != nil {
		t.Fatalf("query restored phone-only: %v", err)
	}
	if restoredPhoneEmail != nil || restoredPhoneNumber == nil || *restoredPhoneNumber != "+15085550102" {
		t.Fatalf("unexpected restored phone-only: email=%v phone=%v", restoredPhoneEmail, restoredPhoneNumber)
	}

	// Restored constraints reject NULL/NULL contact and duplicate email, and payment FK is non-deferrable.
	expectFail("restored contact check", `INSERT INTO identities (email, phone) VALUES (NULL, NULL)`)
	expectFail("restored unique email", `INSERT INTO identities (email) VALUES ('alice.primary@example.test')`)
	if err := super.QueryRow(ctx, `
		SELECT condeferrable FROM pg_constraint
		WHERE conrelid = 'payments'::regclass AND conname = 'payments_tenant_checkout_holder_key'`).Scan(&deferrable); err != nil || deferrable {
		t.Fatalf("payments_tenant_checkout_holder_key must not be deferrable after down: deferrable=%v err=%v", deferrable, err)
	}

	// Re-applying 0155 up works cleanly and backfills identity_emails again.
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0155 up: %v", err)
	}
	var rebackfilled int
	if err := super.QueryRow(ctx, `SELECT count(*) FROM identity_emails WHERE identity_id IN ($1, $2)`, idAlice, idBob).Scan(&rebackfilled); err != nil || rebackfilled != 2 {
		t.Fatalf("expected 2 re-backfilled email rows, got %d (err=%v)", rebackfilled, err)
	}
}
