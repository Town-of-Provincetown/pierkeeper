package db_test

import (
	"context"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestLoginLimitsMigration(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()
	if err := m.Migrate(95); err != nil && err != migrate.ErrNoChange {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := pool.Exec(ctx, `INSERT INTO identities (email,password_hash) VALUES ('login97@example.test','existing-hash')`); err != nil {
		t.Fatal(err)
	}
	// The complete integration applies 0096 before the login limits.
	if err := m.Migrate(97); err != nil {
		t.Fatal(err)
	}
	if version, dirty, err := m.Version(); err != nil || dirty || version != 97 {
		t.Fatalf("up did not reach a clean migration 0097: version=%d dirty=%v err=%v", version, dirty, err)
	}
	var valid bool
	if err := pool.QueryRow(ctx, `SELECT failed_login_attempts=0 AND login_window_started_at IS NULL AND login_locked_until IS NULL AND password_hash='existing-hash' FROM identities WHERE email='login97@example.test'`).Scan(&valid); err != nil || !valid {
		t.Fatalf("up did not preserve the credential with an empty limit: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE identities SET failed_login_attempts=6`); err == nil {
		t.Fatal("counter exceeded its bound")
	}
	if _, err := pool.Exec(ctx, `UPDATE identities SET failed_login_attempts=5, login_window_started_at=now(), login_locked_until=now()+interval '15 minutes'`); err != nil {
		t.Fatal(err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT password_hash='existing-hash' FROM identities WHERE email='login97@example.test'`).Scan(&valid); err != nil || !valid {
		t.Fatalf("down changed the existing credential: %v", err)
	}
	var columns int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_name='identities' AND column_name IN ('failed_login_attempts','login_window_started_at','login_locked_until')`).Scan(&columns); err != nil || columns != 0 {
		t.Fatalf("down left limit columns: %d %v", columns, err)
	}
	if err := m.Migrate(97); err != nil {
		t.Fatal(err)
	}
}
