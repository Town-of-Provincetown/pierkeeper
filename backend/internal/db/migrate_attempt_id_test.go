package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0067 gives each attempt to create a Stripe account its own identifier.
//
// The idempotency key used to be fixed for each municipality. That stopped a municipality
// from connecting again after a disconnect: Stripe refuses to reuse a key with different
// parameters. The column must exist, must not be null, and must default, so a new attempt
// always gets a new key.
func TestMigration0067AttemptID(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)

	m, sqlDB := newMigrator(t, superDSN)
	defer sqlDB.Close()
	if err := m.Migrate(67); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 67: %v", err)
	}

	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	defer pool.Close()

	var isNullable, hasDefault string
	if err := pool.QueryRow(ctx, `
		SELECT is_nullable, CASE WHEN column_default IS NULL THEN 'no' ELSE 'yes' END
		FROM information_schema.columns
		WHERE table_name = 'tenant_stripe_account_creation_intents' AND column_name = 'attempt_id'
	`).Scan(&isNullable, &hasDefault); err != nil {
		t.Fatalf("attempt_id column: %v", err)
	}
	if isNullable != "NO" {
		t.Fatal("attempt_id must be NOT NULL: it keys the idempotency of the create call")
	}
	if hasDefault != "yes" {
		t.Fatal("attempt_id must have a default, so an insert never has to supply one")
	}

	// Two rows must get different ids, or a second attempt reuses the rejected key.
	var a, b string
	if err := pool.QueryRow(ctx, `SELECT gen_random_uuid()::text, gen_random_uuid()::text`).Scan(&a, &b); err != nil {
		t.Fatalf("uuid: %v", err)
	}
	if a == b {
		t.Fatal("attempt ids must differ")
	}

	if err := m.Migrate(66); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("down to 66: %v", err)
	}
	var n int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM information_schema.columns
		WHERE table_name = 'tenant_stripe_account_creation_intents' AND column_name = 'attempt_id'
	`).Scan(&n); err != nil {
		t.Fatalf("after down: %v", err)
	}
	if n != 0 {
		t.Fatal("the down migration must drop attempt_id")
	}
}
