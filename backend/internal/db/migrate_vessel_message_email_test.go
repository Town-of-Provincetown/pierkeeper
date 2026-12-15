package db_test

import (
	"context"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"
	"testing"
)

func TestVesselMessageEmailMigration(t *testing.T) {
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
	if err := m.Steps(1); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM information_schema.columns WHERE table_name='vessel_messages' AND column_name IN ('email_requested','email_status')").Scan(&count); err != nil || count != 2 {
		t.Fatalf("new columns=%d: %v", count, err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM information_schema.columns WHERE table_name='vessel_messages' AND column_name IN ('email_requested','email_status')").Scan(&count); err != nil || count != 0 {
		t.Fatalf("down columns=%d: %v", count, err)
	}
	if err := m.Steps(1); err != nil {
		t.Fatal(err)
	}
	var rls bool
	if err := pool.QueryRow(ctx, "SELECT relrowsecurity AND relforcerowsecurity FROM pg_class WHERE relname='vessel_messages'").Scan(&rls); err != nil || !rls {
		t.Fatalf("RLS changed: %v %v", rls, err)
	}
	var messageID string
	if err := pool.QueryRow(ctx, `WITH
      t AS (INSERT INTO tenants(slug,name) VALUES('email-migration','Email migration') RETURNING id),
      i AS (INSERT INTO identities(email,status) VALUES('email-migration@example.test','active') RETURNING id),
      u AS (INSERT INTO users(tenant_id,identity_id,email,role) SELECT t.id,i.id,'email-migration@example.test','user' FROM t,i RETURNING id,tenant_id),
      vt AS (INSERT INTO vessel_types(tenant_id,name,slug) SELECT t.id,'Kayak','kayak' FROM t RETURNING id,tenant_id),
      v AS (INSERT INTO vessels(origin_tenant_id,identity_id,vessel_type_id,name,length_ft)
            SELECT t.id,i.id,vt.id,'Migration vessel',12 FROM t,i,vt RETURNING id),
      th AS (INSERT INTO vessel_threads(tenant_id,vessel_id,owner_user_id) SELECT u.tenant_id,v.id,u.id FROM u,v RETURNING id,tenant_id)
      INSERT INTO vessel_messages(tenant_id,thread_id,author_role,body,email_requested,email_status)
      SELECT th.tenant_id,th.id,'staff','Keep this audit',true,'pending' FROM th RETURNING id::text`).Scan(&messageID); err != nil {
		t.Fatal(err)
	}
	assertIntegrationRollbackGuard(t, pool, "0096_vessel_message_email.down.sql", "Cannot remove recorded vessel message email choices")
	if _, err := pool.Exec(ctx, "UPDATE vessel_messages SET email_requested=NULL,email_status=NULL WHERE id=$1", messageID); err != nil {
		t.Fatal(err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM vessel_messages WHERE id=$1", messageID).Scan(&count); err != nil || count != 1 {
		t.Fatal("down lost the historical message", count, err)
	}
}
