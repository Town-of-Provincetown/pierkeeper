package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0166TwoFactor checks the two-factor tables of migration 0166: the rules for
// each kind of factor, one email factor for each person, and down and re-up.
func TestMigration0166TwoFactor(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	if err := m.Migrate(165); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 165: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer pool.Close()

	if err := m.Migrate(166); err != nil {
		t.Fatalf("migrate 0166 up: %v", err)
	}
	id := uuid.New()
	exec := func(sql string, args ...any) error {
		_, err := pool.Exec(ctx, sql, args...)
		return err
	}
	if err := exec(`INSERT INTO identities (id, display_name) VALUES ($1, 'TF 0166')`, id); err != nil {
		t.Fatal(err)
	}
	if err := exec(`INSERT INTO identity_factors (identity_id, kind, label) VALUES ($1, 'totp', 'No secret')`, id); err == nil {
		t.Fatal("an authenticator without a secret was saved")
	}
	if err := exec(`INSERT INTO identity_factors (identity_id, kind, label) VALUES ($1, 'passkey', 'No key')`, id); err == nil {
		t.Fatal("a passkey without a credential was saved")
	}
	if err := exec(`INSERT INTO identity_factors (identity_id, kind, label) VALUES ($1, 'sms', 'Text')`, id); err == nil {
		t.Fatal("an unknown kind was saved")
	}
	if err := exec(`INSERT INTO identity_factors (identity_id, kind, label, secret_enc, key_version, last_step) VALUES ($1, 'totp', 'Phone', '\x01', 1, 10)`, id); err != nil {
		t.Fatalf("authenticator: %v", err)
	}
	if err := exec(`INSERT INTO identity_factors (identity_id, kind, label) VALUES ($1, 'email', 'Email codes')`, id); err != nil {
		t.Fatalf("email factor: %v", err)
	}
	if err := exec(`INSERT INTO identity_factors (identity_id, kind, label) VALUES ($1, 'email', 'Email codes')`, id); err == nil {
		t.Fatal("a second email factor was saved")
	}
	if err := exec(`INSERT INTO identity_factors (identity_id, kind, label, credential_id, public_key, sign_count) VALUES ($1, 'passkey', 'Mac', '\xaa', '\xbb', 0), ($1, 'passkey', 'Copy', '\xaa', '\xbb', 0)`, id); err == nil {
		t.Fatal("two passkeys with one credential id were saved")
	}
	if err := exec(`INSERT INTO identity_recovery_codes (identity_id, code_hash) VALUES ($1, 'h1')`, id); err != nil {
		t.Fatal(err)
	}
	if err := exec(`INSERT INTO identity_email_codes (identity_id, code_hash, expires_at) VALUES ($1, 'c1', now())`, id); err != nil {
		t.Fatal(err)
	}
	if err := exec(`INSERT INTO identity_factor_attempts (identity_id, failures) VALUES ($1, -1)`, id); err == nil {
		t.Fatal("a negative failure count was saved")
	}
	// Deleting the person deletes every two-factor row.
	if err := exec(`DELETE FROM identities WHERE id = $1`, id); err != nil {
		t.Fatalf("delete person: %v", err)
	}
	var left int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM identity_factors) + (SELECT count(*) FROM identity_recovery_codes) + (SELECT count(*) FROM identity_email_codes)`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("rows left after the person was deleted: %d (%v)", left, err)
	}

	if err := m.Migrate(165); err != nil {
		t.Fatalf("migrate 0166 down: %v", err)
	}
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('identity_factors') IS NOT NULL`).Scan(&exists); err != nil || exists {
		t.Fatalf("after down, identity_factors exists=%v err=%v", exists, err)
	}
	if err := m.Migrate(166); err != nil {
		t.Fatalf("migrate 0166 re-up: %v", err)
	}
}
