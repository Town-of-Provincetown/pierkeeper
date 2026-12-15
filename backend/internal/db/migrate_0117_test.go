package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0117: compliance_program gets emails_enabled, false for the row that exists and
// for a new row. Down drops the column; up again adds it, false again.
func TestMigration0117ComplianceEmailsSwitch(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()
	super, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer super.Close()
	columns := func() int {
		t.Helper()
		var n int
		if err := super.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_name = 'compliance_program' AND column_name = 'emails_enabled'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	off := func(name string) {
		t.Helper()
		var enabled bool
		if err := super.QueryRow(ctx, `SELECT emails_enabled FROM compliance_program WHERE id = 1`).Scan(&enabled); err != nil || enabled {
			t.Fatalf("%s: emails_enabled=%v err=%v, want false", name, enabled, err)
		}
	}

	if err := m.Migrate(116); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 116: %v", err)
	}
	if _, err := super.Exec(ctx, `INSERT INTO compliance_program (id) VALUES (1) ON CONFLICT (id) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	if columns() != 0 {
		t.Fatal("emails_enabled exists before 0117")
	}
	if err := m.Migrate(117); err != nil {
		t.Fatalf("0117 up: %v", err)
	}
	off("after 0117")
	if _, err := super.Exec(ctx, `UPDATE compliance_program SET emails_enabled = true WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if err := m.Migrate(116); err != nil {
		t.Fatalf("0117 down: %v", err)
	}
	if columns() != 0 {
		t.Fatal("the down of 0117 kept emails_enabled")
	}
	if err := m.Migrate(117); err != nil {
		t.Fatalf("0117 up again: %v", err)
	}
	off("after the second up")
}
