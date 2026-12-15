package db_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	migpg "github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/Town-of-Provincetown/pierkeeper/backend/migrations"
)

// newMigrator builds a golang-migrate instance over the embedded migrations FS.
func newMigrator(t *testing.T, superDSN string) (*migrate.Migrate, *sql.DB) {
	t.Helper()
	sqlDB, err := sql.Open("pgx", superDSN)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	src, err := iofs.New(migrations.FS, ".")
	if err != nil {
		t.Fatalf("source: %v", err)
	}
	driver, err := migpg.WithInstance(sqlDB, &migpg.Config{})
	if err != nil {
		t.Fatalf("driver: %v", err)
	}
	m, err := migrate.NewWithInstance("iofs", src, "postgres", driver)
	if err != nil {
		t.Fatalf("migrate init: %v", err)
	}
	return m, sqlDB
}

// TestMigration0037MessagesAndStatus proves migration 0037 creates the application_messages
// table (with RLS forced) and widens the status CHECK to accept `awaiting_applicant`.
func TestMigration0037MessagesAndStatus(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)

	m, sqlDB := newMigrator(t, superDSN)
	defer sqlDB.Close()
	if err := m.Migrate(37); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 37: %v", err)
	}

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	// application_messages exists.
	var exists bool
	if err := superPool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_name='application_messages')`).Scan(&exists); err != nil {
		t.Fatalf("check table exists: %v", err)
	}
	if !exists {
		t.Fatal("application_messages table missing after 0037 up")
	}

	// RLS is forced on it.
	var relforce bool
	if err := superPool.QueryRow(ctx,
		`SELECT relforcerowsecurity FROM pg_class WHERE relname='application_messages'`).Scan(&relforce); err != nil {
		t.Fatalf("check relforcerowsecurity: %v", err)
	}
	if !relforce {
		t.Fatal("application_messages does not FORCE row level security")
	}

	// Seed a tenant + permit type + applicant so we can insert an application.
	var tid, ptID, uid uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug,name) VALUES ('msg','Msg') RETURNING id`).Scan(&tid); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_types (tenant_id,name,slug,price_cents,gl_code,active,billing_period,spatial_mode)
		 VALUES ($1,'Mooring permit','mooring-permit',0,'4000-MOORING',true,'seasonal','mooring') RETURNING id`, tid).Scan(&ptID); err != nil {
		t.Fatalf("seed permit type: %v", err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO users (tenant_id,email,role,status) VALUES ($1,'a@msg.test','user','active') RETURNING id`, tid).Scan(&uid); err != nil {
		t.Fatalf("seed user: %v", err)
	}

	// The CHECK accepts an `awaiting_applicant` insert.
	var appID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_applications (tenant_id,user_id,permit_type_id,status)
		 VALUES ($1,$2,$3,'awaiting_applicant') RETURNING id`, tid, uid, ptID).Scan(&appID); err != nil {
		t.Fatalf("insert awaiting_applicant application: %v (CHECK should accept it)", err)
	}

	// The CHECK rejects a bogus status.
	if _, err := superPool.Exec(ctx,
		`INSERT INTO permit_applications (tenant_id,user_id,permit_type_id,status)
		 VALUES ($1,$2,$3,'totally_bogus')`, tid, uid, ptID); err == nil {
		t.Fatal("CHECK accepted a bogus status; expected rejection")
	}

	// A message inserts cleanly.
	if _, err := superPool.Exec(ctx,
		`INSERT INTO application_messages (tenant_id,application_id,author_user_id,author_role,body)
		 VALUES ($1,$2,$3,'hm','please send your registration')`, tid, appID, uid); err != nil {
		t.Fatalf("insert message: %v", err)
	}
}

// TestMigration0037DownRewritesOrphans proves the down migration rewrites orphaned
// awaiting_applicant rows back to under_review (so the narrower CHECK can re-apply) and drops
// the messages table, then re-applies cleanly.
func TestMigration0037DownRewritesOrphans(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)

	m, sqlDB := newMigrator(t, superDSN)
	defer sqlDB.Close()
	if err := m.Migrate(37); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 37: %v", err)
	}

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	// Seed an application AT awaiting_applicant + an event referencing it, so the down's
	// orphan-rewrite genuinely has rows to fix.
	var tid, ptID, uid, appID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug,name) VALUES ('orphan','Orphan') RETURNING id`).Scan(&tid); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_types (tenant_id,name,slug,price_cents,gl_code,active,billing_period,spatial_mode)
		 VALUES ($1,'Mooring permit','mooring-permit',0,'4000-MOORING',true,'seasonal','mooring') RETURNING id`, tid).Scan(&ptID); err != nil {
		t.Fatalf("seed permit type: %v", err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO users (tenant_id,email,role,status) VALUES ($1,'o@orphan.test','user','active') RETURNING id`, tid).Scan(&uid); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_applications (tenant_id,user_id,permit_type_id,status)
		 VALUES ($1,$2,$3,'awaiting_applicant') RETURNING id`, tid, uid, ptID).Scan(&appID); err != nil {
		t.Fatalf("insert awaiting_applicant application: %v", err)
	}
	if _, err := superPool.Exec(ctx,
		`INSERT INTO permit_application_events (tenant_id,application_id,from_status,to_status,actor_kind)
		 VALUES ($1,$2,'under_review','awaiting_applicant','admin')`, tid, appID); err != nil {
		t.Fatalf("insert event: %v", err)
	}

	// Step 0037 DOWN — must rewrite the orphan then drop the table.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0037: %v", err)
	}

	// The orphaned application is now under_review.
	var status string
	if err := superPool.QueryRow(ctx,
		`SELECT status FROM permit_applications WHERE id=$1`, appID).Scan(&status); err != nil {
		t.Fatalf("read app status: %v", err)
	}
	if status != "under_review" {
		t.Fatalf("after down, app status = %q, want under_review", status)
	}
	// The event's to_status was rewritten too.
	var toStatus string
	if err := superPool.QueryRow(ctx,
		`SELECT to_status FROM permit_application_events WHERE application_id=$1`, appID).Scan(&toStatus); err != nil {
		t.Fatalf("read event to_status: %v", err)
	}
	if toStatus != "under_review" {
		t.Fatalf("after down, event to_status = %q, want under_review", toStatus)
	}
	// The messages table is gone.
	var exists bool
	if err := superPool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_name='application_messages')`).Scan(&exists); err != nil {
		t.Fatalf("check table exists: %v", err)
	}
	if exists {
		t.Fatal("application_messages still exists after 0037 down")
	}

	// Re-apply 0037 to confirm the round-trip is clean.
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0037: %v", err)
	}
	if err := superPool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_name='application_messages')`).Scan(&exists); err != nil {
		t.Fatalf("re-check table exists: %v", err)
	}
	if !exists {
		t.Fatal("application_messages missing after re-applying 0037")
	}
}
