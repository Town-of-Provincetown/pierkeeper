package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestEmailInvoiceMigration applies 0077 (email_messages.invoice_id) and proves it
// round-trips.
func TestEmailInvoiceMigration(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)

	m, closeM := depthMigrator(t, superDSN)
	defer closeM()
	if err := m.Migrate(77); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 77: %v", err)
	}
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	defer pool.Close()
	has := func() bool {
		var e bool
		if err := pool.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_name='email_messages' AND column_name='invoice_id')`).Scan(&e); err != nil {
			t.Fatalf("check column: %v", err)
		}
		return e
	}
	if !has() {
		t.Fatal("0077 should add email_messages.invoice_id")
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0077: %v", err)
	}
	if has() {
		t.Fatal("after 0077 down, the column still exists")
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0077: %v", err)
	}
	if !has() {
		t.Fatal("after re-applying 0077, the column is missing")
	}
}
