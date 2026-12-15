package db_test

import (
	"context"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0165RemoveFirstMFA checks that migration 0165 deletes every MFA setting, secret,
// challenge and reset token of the first MFA build, keeps the other token kinds, and that the
// down migration puts back the empty 0152 schema.
func TestMigration0165RemoveFirstMFA(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	if err := m.Migrate(164); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 164: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer pool.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	id := uuid.New()
	must2 := func(_ any, err error) { t.Helper(); must(err) }
	must2(pool.Exec(ctx, `INSERT INTO identities (id, display_name) VALUES ($1, 'MFA 0165')`, id))
	must2(pool.Exec(ctx, `UPDATE identities SET mfa_method = 'totp', mfa_totp_secret_enc = '\x01'::bytea, mfa_enabled_at = now() WHERE id = $1`, id))
	must2(pool.Exec(ctx, `INSERT INTO identity_mfa_challenges (identity_id, method, code_hash, expires_at) VALUES ($1, 'email_otp', 'h', $2)`, id, time.Now().Add(time.Hour)))
	must2(pool.Exec(ctx, `INSERT INTO identity_auth_tokens (identity_id, kind, token_hash, expires_at) VALUES ($1, 'mfa_reset', 'reset-0165', $2)`, id, time.Now().Add(time.Hour)))
	must2(pool.Exec(ctx, `INSERT INTO identity_auth_tokens (identity_id, kind, token_hash, expires_at) VALUES ($1, 'set_password', 'set-0165', $2)`, id, time.Now().Add(time.Hour)))

	if err := m.Migrate(165); err != nil {
		t.Fatalf("migrate 0165 up: %v", err)
	}

	var cols int
	must(pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_name = 'identities' AND column_name LIKE 'mfa_%'`).Scan(&cols))
	if cols != 0 {
		t.Fatalf("after 0165, identities has %d mfa_ columns, want 0", cols)
	}
	var exists bool
	must(pool.QueryRow(ctx, `SELECT to_regclass('identity_mfa_challenges') IS NOT NULL`).Scan(&exists))
	if exists {
		t.Fatal("after 0165, identity_mfa_challenges still exists")
	}
	var kinds []string
	must(pool.QueryRow(ctx, `SELECT array_agg(kind ORDER BY kind) FROM identity_auth_tokens WHERE identity_id = $1`, id).Scan(&kinds))
	if len(kinds) != 1 || kinds[0] != "set_password" {
		t.Fatalf("after 0165, token kinds = %v, want only set_password", kinds)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO identity_auth_tokens (identity_id, kind, token_hash, expires_at) VALUES ($1, 'mfa_reset', 'again-0165', now())`, id); err == nil {
		t.Fatal("after 0165, the mfa_reset token kind is still allowed")
	}

	if err := m.Migrate(164); err != nil {
		t.Fatalf("migrate 0165 down: %v", err)
	}
	must2(pool.Exec(ctx, `UPDATE identities SET mfa_method = 'email_otp' WHERE id = $1`, id))
	must2(pool.Exec(ctx, `INSERT INTO identity_auth_tokens (identity_id, kind, token_hash, expires_at) VALUES ($1, 'mfa_reset', 'down-0165', now())`, id))

	if err := m.Migrate(165); err != nil {
		t.Fatalf("migrate 0165 re-up: %v", err)
	}
}
