package db_test

import (
	"context"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0121: the API keys of the tracker (#305). The server role writes and revokes a
// key. The checks refuse an empty name, a hash of the wrong length, a second key with the same
// hash and a revocation without a name. Down drops the table; up again adds it.
func TestMigration0121TrackerAPIKeys(t *testing.T) {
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
	exists := func() bool {
		t.Helper()
		var ok bool
		if err := super.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_class WHERE relname = 'tracker_api_keys' AND relkind = 'r')`).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}

	// Steps, not version numbers: the migration before 0121 can be 0119 or 0120 (#304).
	if err := m.Migrate(121); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 121: %v", err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("migrate to the version before 121: %v", err)
	}
	if exists() {
		t.Fatal("tracker_api_keys exists before 0121")
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("0121 up: %v", err)
	}
	if !exists() {
		t.Fatal("0121 did not add tracker_api_keys")
	}

	app, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	hash := strings.Repeat("a", 64)
	var id string
	if err := app.QueryRow(ctx, `INSERT INTO tracker_api_keys (name, token_hash, hint, created_by_name)
		VALUES ('builder', $1, 'abcd', 'ops@harbor.app') RETURNING id`, hash).Scan(&id); err != nil {
		t.Fatalf("harbor_app writes a key: %v", err)
	}
	if _, err := app.Exec(ctx, `UPDATE tracker_api_keys SET revoked_at = now(), revoked_by_name = 'ops@harbor.app' WHERE id = $1`, id); err != nil {
		t.Fatalf("harbor_app revokes a key: %v", err)
	}
	for name, stmt := range map[string]string{
		"empty name":      `INSERT INTO tracker_api_keys (name, token_hash, hint, created_by_name) VALUES ('', '` + strings.Repeat("b", 64) + `', 'abcd', 'a')`,
		"short hash":      `INSERT INTO tracker_api_keys (name, token_hash, hint, created_by_name) VALUES ('x', 'abc', 'abcd', 'a')`,
		"same hash":       `INSERT INTO tracker_api_keys (name, token_hash, hint, created_by_name) VALUES ('x', '` + hash + `', 'abcd', 'a')`,
		"revoked no name": `INSERT INTO tracker_api_keys (name, token_hash, hint, created_by_name, revoked_at) VALUES ('x', '` + strings.Repeat("c", 64) + `', 'abcd', 'a', now())`,
	} {
		if _, err := app.Exec(ctx, stmt); err == nil {
			t.Fatalf("%s: the database accepted it", name)
		}
	}

	if err := m.Steps(-1); err != nil {
		t.Fatalf("0121 down: %v", err)
	}
	if exists() {
		t.Fatal("the down of 0121 kept tracker_api_keys")
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("0121 up again: %v", err)
	}
	if !exists() {
		t.Fatal("0121 up again did not add tracker_api_keys")
	}
}
