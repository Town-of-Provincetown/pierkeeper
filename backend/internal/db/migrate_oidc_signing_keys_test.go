package db_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/workloadid"
)

// TestOIDCSigningKeysMigration applies 0094, uses the table through the issuer's key store
// (publish, list live keys, prune expired ones), checks the app role's rights, and
// round-trips the migration.
func TestOIDCSigningKeysMigration(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, superDSN)
	defer closeM()
	if err := m.Migrate(94); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 94: %v", err)
	}
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	store := workloadid.NewDBKeyStore(gen.New(pool))
	live := []byte(`{"kty":"EC","crv":"P-256","kid":"live","x":"a","y":"b"}`)
	if err := store.Publish(ctx, "live", live, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("publish: %v", err)
	}
	if err := store.Publish(ctx, "old", []byte(`{"kid":"old"}`), time.Now().Add(-time.Minute)); err != nil {
		t.Fatalf("publish an expired key: %v", err)
	}
	keys, err := store.Live(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 {
		t.Fatalf("live keys: %d, want 1 (the expired key must not be served)", len(keys))
	}
	var got map[string]string
	if err := json.Unmarshal(keys[0], &got); err != nil || got["kid"] != "live" {
		t.Fatalf("live key %s (%v)", keys[0], err)
	}
	if err := store.Prune(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM oidc_signing_keys`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("after prune: %d rows (%v), want 1", n, err)
	}

	for _, priv := range []string{"SELECT", "INSERT", "DELETE"} {
		var ok bool
		if err := pool.QueryRow(ctx, `SELECT has_table_privilege('harbor_app', 'oidc_signing_keys', $1)`, priv).Scan(&ok); err != nil || !ok {
			t.Fatalf("harbor_app lacks %s on oidc_signing_keys (%v)", priv, err)
		}
	}

	if err := m.Steps(-1); err != nil {
		t.Fatalf("0094 down: %v", err)
	}
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.oidc_signing_keys') IS NOT NULL`).Scan(&exists); err != nil || exists {
		t.Fatal("down must drop oidc_signing_keys")
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("0094 up again: %v", err)
	}
}
