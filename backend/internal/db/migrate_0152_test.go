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

// TestMigration0152MFA verifies up, down, re-up, constraints, and token kind extension
// for migration 0152.
func TestMigration0152MFA(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	if err := m.Migrate(151); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 151: %v", err)
	}

	superPool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("superpool: %v", err)
	}
	defer superPool.Close()

	id := uuid.New()
	if _, err := superPool.Exec(ctx, `
		INSERT INTO identities (id, email, display_name)
		VALUES ($1, 'mfa0152@example.com', 'MFA Test')`, id); err != nil {
		t.Fatalf("seed identity: %v", err)
	}

	if err := m.Steps(1); err != nil {
		t.Fatalf("migrate 0152 up: %v", err)
	}

	// Verify valid MFA method and mfa_reset token kind work.
	if _, err := superPool.Exec(ctx, `
		UPDATE identities SET mfa_method = 'totp', mfa_enabled_at = now() WHERE id = $1`, id); err != nil {
		t.Fatalf("set mfa_method: %v", err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO identity_auth_tokens (identity_id, kind, token_hash, expires_at)
		VALUES ($1, 'mfa_reset', 'hash-0152', $2)`, id, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("insert mfa_reset token: %v", err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO identity_mfa_challenges (identity_id, method, code_hash, expires_at)
		VALUES ($1, 'email_otp', 'code-0152', $2)`, id, time.Now().Add(10*time.Minute)); err != nil {
		t.Fatalf("insert challenge: %v", err)
	}

	// Invalid mfa_method must fail check constraint.
	if _, err := superPool.Exec(ctx, `UPDATE identities SET mfa_method = 'bogus' WHERE id = $1`, id); err == nil {
		t.Fatal("expected check constraint error for invalid mfa_method")
	}

	// Down migration must clean up cleanly.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("migrate 0152 down: %v", err)
	}
	// Re-up must succeed.
	if err := m.Steps(1); err != nil {
		t.Fatalf("migrate 0152 re-up: %v", err)
	}
}
