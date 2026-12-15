package db_test

import (
	"context"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestTenantVesselRegistrationsMigration(t *testing.T) {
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
	var a, b, identity, vt, vid uuid.UUID
	for _, row := range []struct {
		query  string
		args   []any
		target *uuid.UUID
	}{
		{`INSERT INTO tenants (slug,name) VALUES ('reg92a','A') RETURNING id`, nil, &a},
		{`INSERT INTO tenants (slug,name) VALUES ('reg92b','B') RETURNING id`, nil, &b},
		{`INSERT INTO identities (email) VALUES ('reg92@test.local') RETURNING id`, nil, &identity},
	} {
		if err := pool.QueryRow(ctx, row.query, row.args...).Scan(row.target); err != nil {
			t.Fatal(err)
		}
	}
	if err := pool.QueryRow(ctx, `INSERT INTO vessel_types (tenant_id,name,slug) VALUES ($1,'Kayak','kayak') RETURNING id`, a).Scan(&vt); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO vessels (identity_id,origin_tenant_id,vessel_type_id,vessel_type_name,vessel_type_slug,name,length_ft) VALUES ($1,$2,$3,'Kayak','kayak','Retained vessel',12) RETURNING id`, identity, a, vt).Scan(&vid); err != nil {
		t.Fatal(err)
	}
	app, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	store := db.NewStore(app)
	if err := store.WithTenantTxRaw(ctx, a, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO tenant_vessel_registrations (tenant_id,vessel_id) VALUES ($1,$2)`, a, vid)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.WithTenantTxRaw(ctx, b, func(ctx context.Context, tx pgx.Tx) error {
		for _, table := range []string{"tenant_vessel_registrations", "tenant_vessel_usage"} {
			var n int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&n); err != nil {
				return err
			}
			if n != 0 {
				t.Fatalf("%s bypasses RLS: %d", table, n)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.WithTenantTxRaw(ctx, b, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO tenant_vessel_registrations (tenant_id,vessel_id) VALUES ($1,$2)`, a, vid)
		return err
	}); err == nil {
		t.Fatal("cross-tenant insert succeeded")
	}
	if err := m.Steps(-1); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM vessels WHERE id=$1`, vid).Scan(&n); err != nil || n != 1 {
		t.Fatalf("down lost vessel %d %v", n, err)
	}
	var relation *string
	if err := pool.QueryRow(ctx, `SELECT to_regclass('tenant_vessel_usage')::text`).Scan(&relation); err != nil || relation != nil {
		t.Fatal("down did not remove view", err)
	}
	if err := m.Steps(1); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM tenant_vessel_usage`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("up again: %d %v", n, err)
	}
}
