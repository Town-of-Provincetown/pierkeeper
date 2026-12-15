package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0149 adds tier, transaction_fee_cents, and features to tenants with free-tier
// defaults (free, 100 cents, all features enabled) and enforces constraints.
func TestMigration0149AuthorityTiers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	super, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer super.Close()

	if err := m.Migrate(148); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 148: %v", err)
	}

	// Pre-0149 tenant row is seeded before the migration runs.
	existingID := uuid.New()
	if _, err := super.Exec(ctx, `INSERT INTO tenants (id, slug, name) VALUES ($1, 'tier-0149-pre', 'Tier Pre')`, existingID); err != nil {
		t.Fatal(err)
	}

	// Up 0149.
	if err := m.Steps(1); err != nil {
		t.Fatalf("0149 up: %v", err)
	}

	// Existing row receives free-tier defaults.
	var tier string
	var feeCents int32
	var chart, townSheet, messaging, waitlists, permits bool
	if err := super.QueryRow(ctx, `
		SELECT tier, transaction_fee_cents,
		       (features->>'chart')::boolean,
		       (features->>'townSheet')::boolean,
		       (features->>'messaging')::boolean,
		       (features->>'waitlists')::boolean,
		       (features->>'permits')::boolean
		FROM tenants WHERE id = $1`, existingID).Scan(&tier, &feeCents, &chart, &townSheet, &messaging, &waitlists, &permits); err != nil {
		t.Fatal(err)
	}
	if tier != "free" || feeCents != 100 || !chart || !townSheet || !messaging || !waitlists || !permits {
		t.Fatalf("backfilled row = (%q, %d, %v,%v,%v,%v,%v)", tier, feeCents, chart, townSheet, messaging, waitlists, permits)
	}

	// New row inserted via harbor_app gets free-tier defaults and allows overrides.
	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer appPool.Close()

	newID := uuid.New()
	if err := appPool.QueryRow(ctx, `
		INSERT INTO tenants (id, slug, name) VALUES ($1, 'tier-0149-new', 'Tier New')
		RETURNING tier, transaction_fee_cents, (features->>'permits')::boolean`, newID).Scan(&tier, &feeCents, &permits); err != nil {
		t.Fatalf("insert as harbor_app: %v", err)
	}
	if tier != "free" || feeCents != 100 || !permits {
		t.Fatalf("new row defaults = (%q, %d, %v)", tier, feeCents, permits)
	}

	// Invalid tier, negative fee, and malformed features fail CHECK constraints.
	for _, stmt := range []string{
		`UPDATE tenants SET tier = 'enterprise' WHERE id = $1`,
		`UPDATE tenants SET transaction_fee_cents = -1 WHERE id = $1`,
		`UPDATE tenants SET features = '{}'::jsonb WHERE id = $1`,
		`UPDATE tenants SET features = '[]'::jsonb WHERE id = $1`,
		`UPDATE tenants SET features = '{"chart":"yes","townSheet":true,"messaging":true,"waitlists":true,"permits":true}'::jsonb WHERE id = $1`,
	} {
		if _, err := super.Exec(ctx, stmt, newID); err == nil {
			t.Fatalf("expected CHECK failure for %s", stmt)
		}
	}

	// Valid override succeeds.
	if _, err := super.Exec(ctx, `
		UPDATE tenants
		SET tier = 'custom',
		    transaction_fee_cents = 250,
		    features = '{"chart":true,"townSheet":true,"messaging":false,"waitlists":true,"permits":false}'::jsonb
		WHERE id = $1`, newID); err != nil {
		t.Fatalf("valid override: %v", err)
	}

	// Down 0149 removes the columns cleanly.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("0149 down: %v", err)
	}
	var colCount int
	if err := super.QueryRow(ctx, `
		SELECT count(*) FROM information_schema.columns
		WHERE table_name = 'tenants' AND column_name IN ('tier', 'transaction_fee_cents', 'features')`).Scan(&colCount); err != nil {
		t.Fatal(err)
	}
	if colCount != 0 {
		t.Fatalf("expected 0 columns after 0149 down, got %d", colCount)
	}

	// Re-up 0149 cleanly.
	if err := m.Steps(1); err != nil {
		t.Fatalf("0149 up again: %v", err)
	}
}
