package db_test

import (
	"context"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestUnknownVesselOwnerMigration(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()
	if err := m.Migrate(92); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var town, owner, vt, id uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('unknown93','Discovery') RETURNING id`).Scan(&town); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO identities (email) VALUES ('unknown93@test.local') RETURNING id`).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO vessel_types (tenant_id,name,slug) VALUES ($1,'Kayak','kayak') RETURNING id`, town).Scan(&vt); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO vessels (identity_id,origin_tenant_id,vessel_type_id,vessel_type_name,vessel_type_slug,name,length_ft) VALUES ($1,$2,$3,'Kayak','kayak','Existing vessel',12) RETURNING id`, owner, town, vt).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := m.Steps(1); err != nil {
		t.Fatal(err)
	}
	var preserved uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT identity_id FROM vessels WHERE id=$1`, id).Scan(&preserved); err != nil || preserved != owner {
		t.Fatalf("existing ownership changed: %s %v", preserved, err)
	}
	var discovery uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO vessels (origin_tenant_id,vessel_type_id,vessel_type_name,vessel_type_slug,name,length_ft) VALUES ($1,$2,'Kayak','kayak','Discovered vessel',12) RETURNING id`, town, vt).Scan(&discovery); err != nil {
		t.Fatal(err)
	}
	// Rollback refuses to discard or silently assign an ownerless record.
	if err := m.Steps(-1); err == nil {
		t.Fatal("rollback accepted unknown owner")
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM vessels WHERE id=$1 AND identity_id IS NULL`, discovery).Scan(&count); err != nil || count != 1 {
		t.Fatalf("rollback changed discovered vessel: %d %v", count, err)
	}
	// An operator must resolve ownership before retrying a schema rollback.
	if _, err := pool.Exec(ctx, `UPDATE vessels SET identity_id=$1 WHERE id=$2`, owner, discovery); err != nil {
		t.Fatal(err)
	}
	if err := m.Force(93); err != nil {
		t.Fatal(err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM vessels`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("rollback lost records: %d %v", count, err)
	}
	if err := m.Steps(1); err != nil {
		t.Fatal(err)
	}
}
