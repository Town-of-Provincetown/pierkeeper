package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestEmailTrackingMigrationSchema applies migration 0057 and asserts both email-tracking tables
// exist with RLS forced + the tenant_isolation policy, and the resolver function is present.
func TestEmailTrackingMigrationSchema(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)

	m, closeM := depthMigrator(t, superDSN)
	defer closeM()
	if err := m.Migrate(57); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 57: %v", err)
	}

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	for _, tbl := range []string{"email_messages", "email_events"} {
		var forced bool
		if err := superPool.QueryRow(ctx,
			`SELECT relforcerowsecurity FROM pg_class WHERE relname=$1`, tbl).Scan(&forced); err != nil {
			t.Fatalf("read relforcerowsecurity %s: %v", tbl, err)
		}
		if !forced {
			t.Fatalf("%s does not have FORCE ROW LEVEL SECURITY", tbl)
		}
		var hasPolicy bool
		if err := superPool.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM pg_policies WHERE tablename=$1 AND policyname='tenant_isolation')`, tbl).Scan(&hasPolicy); err != nil {
			t.Fatalf("read policy %s: %v", tbl, err)
		}
		if !hasPolicy {
			t.Fatalf("%s missing the tenant_isolation policy", tbl)
		}
	}

	var hasFn bool
	if err := superPool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM pg_proc WHERE proname='email_message_for_provider')`).Scan(&hasFn); err != nil {
		t.Fatalf("read fn: %v", err)
	}
	if !hasFn {
		t.Fatal("email_message_for_provider resolver function missing")
	}
}

// TestEmailTrackingMigrationDownReversible proves 0057 round-trips.
func TestEmailTrackingMigrationDownReversible(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)

	m, closeM := depthMigrator(t, superDSN)
	defer closeM()
	if err := m.Migrate(57); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 57: %v", err)
	}

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	exists := func() bool {
		var e bool
		if err := superPool.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM information_schema.tables WHERE table_name='email_messages')`).Scan(&e); err != nil {
			t.Fatalf("check exists: %v", err)
		}
		return e
	}
	if !exists() {
		t.Fatal("after 0057 up, email_messages missing")
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0057: %v", err)
	}
	if exists() {
		t.Fatal("after 0057 down, email_messages still exists")
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0057: %v", err)
	}
	if !exists() {
		t.Fatal("after re-applying 0057, email_messages missing")
	}
}
