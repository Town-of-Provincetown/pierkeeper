package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0144: research_settings singleton platform table (#427).
// Verifies up, down, re-up, relrowsecurity = false, seeded default row, CHECK constraints, and harbor_app CRUD.
func TestMigration0144ResearchSettings(t *testing.T) {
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

	tableExists := func(name string) bool {
		t.Helper()
		var exists bool
		if err := super.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM pg_class
				WHERE relname = $1 AND relkind = 'r'
			)`, name).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		return exists
	}

	if err := m.Migrate(143); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 143: %v", err)
	}
	if tableExists("research_settings") {
		t.Fatal("research_settings exists before 0144")
	}

	if err := m.Steps(1); err != nil {
		t.Fatalf("0144 up: %v", err)
	}
	if !tableExists("research_settings") {
		t.Fatal("research_settings missing after 0144 up")
	}
	var rls bool
	if err := super.QueryRow(ctx, `SELECT relrowsecurity FROM pg_class WHERE relname = 'research_settings'`).Scan(&rls); err != nil || rls {
		t.Fatalf("research_settings relrowsecurity = %v (%v), want false", rls, err)
	}

	app, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	// Seeded default row id = 1 must exist and be readable/updatable by harbor_app.
	var enabled bool
	var threshold float64
	if err := app.QueryRow(ctx, `
		SELECT auto_approve_enabled, auto_approve_threshold::double precision
		FROM research_settings WHERE id = 1`).Scan(&enabled, &threshold); err != nil {
		t.Fatalf("read seeded research_settings as harbor_app: %v", err)
	}
	if enabled || threshold != 0.9 {
		t.Fatalf("seeded defaults = (%v, %v), want (false, 0.9)", enabled, threshold)
	}

	if _, err := app.Exec(ctx, `
		UPDATE research_settings
		SET auto_approve_enabled = true, auto_approve_threshold = 0.850
		WHERE id = 1`); err != nil {
		t.Fatalf("update research_settings as harbor_app: %v", err)
	}

	// Verify CHECK constraints reject invalid id and out-of-range thresholds.
	badStmts := map[string]string{
		"singleton id=2":    `INSERT INTO research_settings (id) VALUES (2)`,
		"threshold < 0":     `UPDATE research_settings SET auto_approve_threshold = -0.001 WHERE id = 1`,
		"threshold > 1":     `UPDATE research_settings SET auto_approve_threshold = 1.001 WHERE id = 1`,
		"unknown identity":  `UPDATE research_settings SET updated_by_identity_id = '00000000-0000-0000-0000-000000000000' WHERE id = 1`,
	}
	for name, stmt := range badStmts {
		if _, err := app.Exec(ctx, stmt); err == nil {
			t.Fatalf("%s: database accepted invalid row", name)
		}
	}

	// Down drops table cleanly.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("0144 down: %v", err)
	}
	if tableExists("research_settings") {
		t.Fatal("research_settings still exists after 0144 down")
	}

	// Re-apply 0144 cleanly.
	if err := m.Steps(1); err != nil {
		t.Fatalf("0144 up again: %v", err)
	}
	if !tableExists("research_settings") {
		t.Fatal("research_settings missing after re-up")
	}
}
