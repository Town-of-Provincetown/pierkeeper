package db_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

func TestCrossTenantIsolation(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)

	if err := db.RunMigrations(superDSN); err != nil {
		t.Fatalf("migrations: %v", err)
	}

	// Seed as superuser (bypasses RLS — privileged path, as per spec §4).
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	var tenantA, tenantB uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug, name) VALUES ('ptown','Provincetown') RETURNING id`).Scan(&tenantA); err != nil {
		t.Fatalf("seed A: %v", err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug, name) VALUES ('gloucester','Gloucester') RETURNING id`).Scan(&tenantB); err != nil {
		t.Fatalf("seed B: %v", err)
	}
	// users are memberships of a global identity (identity_id NOT NULL since migration 0054).
	if _, err := superPool.Exec(ctx, `
		WITH ia AS (INSERT INTO identities (status) VALUES ('active') RETURNING id),
		     ea AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'a@ptown.test', true FROM ia),
		     ib AS (INSERT INTO identities (status) VALUES ('active') RETURNING id),
		     eb AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'b@gloucester.test', true FROM ib)
		INSERT INTO users (tenant_id, identity_id, email, role)
		VALUES ($1,(SELECT id FROM ia),'a@ptown.test','user'),
		       ($2,(SELECT id FROM ib),'b@gloucester.test','user')`,
		tenantA, tenantB); err != nil {
		t.Fatalf("seed users: %v", err)
	}

	// Runtime app pool: non-superuser, RLS applies.
	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatalf("app pool: %v", err)
	}
	defer appPool.Close()
	store := db.NewStore(appPool)

	// (1) Unscoped SELECT returns only tenant A's rows when scoped to A.
	var aEmails []string
	if err := store.WithTenantTx(ctx, tenantA, func(q *gen.Queries) error {
		rows, err := q.ListUsers(ctx)
		if err != nil {
			return err
		}
		for _, r := range rows {
			aEmails = append(aEmails, r.Email)
		}
		return nil
	}); err != nil {
		t.Fatalf("scoped read A: %v", err)
	}
	if len(aEmails) != 1 || aEmails[0] != "a@ptown.test" {
		t.Fatalf("RLS leak: expected only a@ptown.test, got %v", aEmails)
	}

	// (2) WITH CHECK rejects inserting a row for tenant B while scoped to A.
	err = store.WithTenantTx(ctx, tenantA, func(q *gen.Queries) error {
		_, e := q.CreateUser(ctx, gen.CreateUserParams{
			TenantID: tenantB, // forging another tenant's id
			Email:    func() *string { e := "intruder@evil.test"; return &e }(),
			Role:     "user",
		})
		return e
	})
	if err == nil {
		t.Fatal("expected WITH CHECK violation inserting cross-tenant row, got nil")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "row-level security") &&
		!strings.Contains(strings.ToLower(err.Error()), "policy") {
		t.Fatalf("expected RLS violation, got: %v", err)
	}

	// (3) Scoped to B, the same unscoped SELECT returns only B's rows.
	var bCount int
	if err := store.WithTenantTx(ctx, tenantB, func(q *gen.Queries) error {
		rows, e := q.ListUsers(ctx)
		bCount = len(rows)
		return e
	}); err != nil {
		t.Fatalf("scoped read B: %v", err)
	}
	if bCount != 1 {
		t.Fatalf("expected exactly 1 row for tenant B, got %d", bCount)
	}
}
