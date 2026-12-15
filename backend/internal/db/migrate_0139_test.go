package db_test

import (
	"context"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0139: add scope ('tracker' or 'research') on tracker_api_keys (#423).
// Existing keys default to 'tracker'. Invalid scope values fail the CHECK constraint.
// Down removes the column; up again adds it back cleanly.
func TestMigration0139TrackerAPIKeyScope(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	if err := m.Migrate(138); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 138: %v", err)
	}

	superPool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("superPool: %v", err)
	}
	defer superPool.Close()

	// Seed an existing key before 0139 runs.
	existingHash := strings.Repeat("a", 64)
	var existingID string
	if err := superPool.QueryRow(ctx, `
		INSERT INTO tracker_api_keys (name, token_hash, hint, created_by_name)
		VALUES ('Legacy builder', $1, '1234', 'ops@harbor.app')
		RETURNING id`, existingHash).Scan(&existingID); err != nil {
		t.Fatalf("seed legacy key: %v", err)
	}

	if err := m.Steps(1); err != nil {
		t.Fatalf("0139 up: %v", err)
	}

	// Existing rows receive default scope 'tracker'.
	var existingScope string
	if err := superPool.QueryRow(ctx, `SELECT scope FROM tracker_api_keys WHERE id = $1`, existingID).Scan(&existingScope); err != nil {
		t.Fatalf("read existing scope: %v", err)
	}
	if existingScope != "tracker" {
		t.Fatalf("existing key scope = %q, want tracker", existingScope)
	}

	// harbor_app can insert both valid scopes and is blocked on invalid scopes.
	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatalf("appPool: %v", err)
	}
	defer appPool.Close()

	if _, err := appPool.Exec(ctx, `
		INSERT INTO tracker_api_keys (name, scope, token_hash, hint, created_by_name)
		VALUES ('Tracker agent', 'tracker', $1, '2345', 'ops@harbor.app'),
		       ('Research agent', 'research', $2, '3456', 'ops@harbor.app')`,
		strings.Repeat("b", 64), strings.Repeat("c", 64)); err != nil {
		t.Fatalf("insert valid scopes as harbor_app: %v", err)
	}

	for name, badScope := range map[string]string{
		"unknown":   "admin",
		"empty":     "",
		"uppercase": "RESEARCH",
	} {
		if _, err := appPool.Exec(ctx, `
			INSERT INTO tracker_api_keys (name, scope, token_hash, hint, created_by_name)
			VALUES ('Bad', $1, $2, '9999', 'ops@harbor.app')`,
			badScope, strings.Repeat("d", 64)); err == nil {
			t.Fatalf("%s scope %q: database accepted invalid scope", name, badScope)
		}
	}

	// Down migration drops scope and preserves existing rows.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("0139 down: %v", err)
	}
	var hasScope bool
	if err := superPool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM information_schema.columns
			WHERE table_schema = 'public' AND table_name = 'tracker_api_keys' AND column_name = 'scope'
		)`).Scan(&hasScope); err != nil {
		t.Fatalf("check scope column after down: %v", err)
	}
	if hasScope {
		t.Fatal("scope column still exists after 0139 down")
	}
	var legacyName string
	if err := superPool.QueryRow(ctx, `SELECT name FROM tracker_api_keys WHERE id = $1`, existingID).Scan(&legacyName); err != nil || legacyName != "Legacy builder" {
		t.Fatalf("legacy key missing after down: name=%q err=%v", legacyName, err)
	}

	// Re-apply 0139 cleanly.
	if err := m.Steps(1); err != nil {
		t.Fatalf("0139 up again: %v", err)
	}
	if err := superPool.QueryRow(ctx, `SELECT scope FROM tracker_api_keys WHERE id = $1`, existingID).Scan(&existingScope); err != nil || existingScope != "tracker" {
		t.Fatalf("re-applied scope = %q (%v), want tracker", existingScope, err)
	}
}
