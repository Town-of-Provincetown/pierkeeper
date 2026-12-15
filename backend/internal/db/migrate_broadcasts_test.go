package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestBroadcastsMigration applies 0078: the message tables and the admin audit log have RLS
// forced, existing admins keep the messages.send permission, and the migration round-trips.
func TestBroadcastsMigration(t *testing.T) {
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

	var tid string
	if err := pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('msg-mig', 'Msg') RETURNING id::text`).Scan(&tid); err != nil {
		t.Fatalf("tenant: %v", err)
	}
	for i, role := range []string{"admin", "user"} {
		var ident string
		email := []string{"a@msg.test", "u@msg.test"}[i]
		if err := pool.QueryRow(ctx, `INSERT INTO identities (email, status) VALUES ($1, 'active') RETURNING id::text`, email).Scan(&ident); err != nil {
			t.Fatalf("identity: %v", err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO users (tenant_id, identity_id, email, role, status) VALUES ($1, $2, $3, $4, 'active')`, tid, ident, email, role); err != nil {
			t.Fatalf("user: %v", err)
		}
	}
	if err := m.Migrate(78); err != nil {
		t.Fatalf("migrate to 78: %v", err)
	}
	var adminPerms, userPerms []string
	if err := pool.QueryRow(ctx, `SELECT permissions FROM users WHERE email='a@msg.test'`).Scan(&adminPerms); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT permissions FROM users WHERE email='u@msg.test'`).Scan(&userPerms); err != nil {
		t.Fatal(err)
	}
	if len(adminPerms) != 1 || adminPerms[0] != "messages.send" || len(userPerms) != 0 {
		t.Fatalf("backfill: admin %v user %v", adminPerms, userPerms)
	}
	for _, table := range []string{"admin_audit_log", "broadcasts", "broadcast_recipients", "broadcast_deliveries"} {
		var forced, policy bool
		if err := pool.QueryRow(ctx, `SELECT relforcerowsecurity FROM pg_class WHERE relname=$1`, table).Scan(&forced); err != nil || !forced {
			t.Fatalf("%s must FORCE ROW LEVEL SECURITY: %v %v", table, forced, err)
		}
		if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_policies WHERE tablename=$1 AND policyname='tenant_isolation')`, table).Scan(&policy); err != nil || !policy {
			t.Fatalf("%s needs tenant_isolation: %v %v", table, policy, err)
		}
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("down 0078: %v", err)
	}
	var col bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_name='users' AND column_name='permissions')`).Scan(&col); err != nil || col {
		t.Fatalf("after down, users.permissions must be gone: %v %v", col, err)
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0078: %v", err)
	}
}
