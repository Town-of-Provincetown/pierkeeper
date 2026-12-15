package db_test

import (
	"context"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"testing"
)

func TestPublicWaitlistMigration(t *testing.T) {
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
	var appID uuid.UUID
	// Seed a pre-migration record with known original data, but no known rejection total.
	err = pool.QueryRow(ctx, `WITH t AS (INSERT INTO tenants(slug,name) VALUES ('public-migration','Synthetic') RETURNING id),
 i AS (INSERT INTO identities(email) VALUES ('migration@example.test') RETURNING id),
 u AS (INSERT INTO users(tenant_id,identity_id,email,role,status) SELECT t.id,i.id,'migration@example.test','user','active' FROM t,i RETURNING id,tenant_id),
 g AS (INSERT INTO gl_codes(tenant_id,code) SELECT id,'TEST' FROM t RETURNING id,tenant_id),
 p AS (INSERT INTO permit_types(tenant_id,name,slug,gl_code_id,price_cents,billing_period,spatial_mode) SELECT tenant_id,'Test','test',id,0,'seasonal','none' FROM g RETURNING id,tenant_id)
 INSERT INTO permit_applications(tenant_id,user_id,permit_type_id,application_number,status,waitlisted_at,note)
 SELECT u.tenant_id,u.id,p.id,1,'waitlisted','2026-01-01','preserve this' FROM u,p RETURNING id`).Scan(&appID)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Migrate(98); err != nil {
		t.Fatal(err)
	}
	// The integrated tree applies 0096 and 0097 before 0098.
	if version, dirty, err := m.Version(); err != nil || dirty || version != 98 {
		t.Fatalf("migration version=%d dirty=%v err=%v", version, dirty, err)
	}
	var count *int
	var suppressed bool
	var note string
	if err := pool.QueryRow(ctx, `SELECT rejected_mooring_offers,(public_waitlist_details->>'suppressed')::boolean,note FROM permit_applications WHERE id=$1`, appID).Scan(&count, &suppressed, &note); err != nil {
		t.Fatal(err)
	}
	if count != nil || !suppressed || note != "preserve this" {
		t.Fatal("invented history or altered existing record")
	}
	var enabledCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM public_waitlist_settings WHERE enabled`).Scan(&enabledCount); err != nil || enabledCount != 0 {
		t.Fatal("rollout enabled", err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatal(err)
	}
	if version, dirty, err := m.Version(); err != nil || dirty || version != 97 {
		t.Fatalf("rollback version=%d dirty=%v err=%v", version, dirty, err)
	}
	if err := pool.QueryRow(ctx, `SELECT note FROM permit_applications WHERE id=$1`, appID).Scan(&note); err != nil || note != "preserve this" {
		t.Fatal("down lost original data", err)
	}
	if err := m.Steps(1); err != nil {
		t.Fatal(err)
	}
}
