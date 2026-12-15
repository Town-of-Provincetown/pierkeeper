package db_test

import (
	"context"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"
	"testing"
)

func TestTestLoginHandoffMigration(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()
	if err := m.Migrate(100); err != nil && err != migrate.ErrNoChange {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	count := func() int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_name='auth_handoff_tokens' AND column_name IN ('test_login_grant','test_login_expires_at')`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if count() != 2 {
		t.Fatal("test provenance columns are missing")
	}
	// Downgrade must discard test handoffs without removing ordinary handoffs.
	if _, err := pool.Exec(ctx, `WITH
 t AS (INSERT INTO tenants(slug,name) VALUES('handoff-migration','Handoff migration') RETURNING id),
 i AS (INSERT INTO identities(email) VALUES('handoff-migration@example.test') RETURNING id)
 INSERT INTO auth_handoff_tokens(token_hash,identity_id,tenant_id,expires_at,test_login_grant,test_login_expires_at)
 SELECT 'ordinary-fixture-hash',i.id,t.id,now()+interval '1 minute','',NULL FROM i,t
 UNION ALL
 SELECT 'test-fixture-hash',i.id,t.id,now()+interval '1 minute','synthetic-grant',now()+interval '1 hour' FROM i,t`); err != nil {
		t.Fatal(err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatal(err)
	}
	var remaining string
	if err := pool.QueryRow(ctx, `SELECT token_hash FROM auth_handoff_tokens`).Scan(&remaining); err != nil || remaining != "ordinary-fixture-hash" {
		t.Fatalf("ordinary handoff was not preserved: %s (%v)", remaining, err)
	}
	if count() != 0 {
		t.Fatal("down must remove provenance columns")
	}
	if err := m.Steps(1); err != nil {
		t.Fatal(err)
	}
	if count() != 2 {
		t.Fatal("up must restore provenance columns")
	}
}
