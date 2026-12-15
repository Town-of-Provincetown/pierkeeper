package spatial_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMooringRLSIsolation proves a tenant can neither read nor write another tenant's
// spatial rows even with an unscoped query.
func TestMooringRLSIsolation(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	var tenantA, tenantB uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('a','A') RETURNING id`).Scan(&tenantA); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('b','B') RETURNING id`).Scan(&tenantB); err != nil {
		t.Fatal(err)
	}
	for _, tid := range []uuid.UUID{tenantA, tenantB} {
		if _, err := superPool.Exec(ctx, fmt.Sprintf(
			`INSERT INTO moorings (tenant_id, geom) VALUES ('%s', ST_GeomFromText('POINT(-70.18 42.05)',4326))`, tid)); err != nil {
			t.Fatal(err)
		}
	}

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	defer appPool.Close()
	store := db.NewStore(appPool)

	// (1) Scoped to A, the unscoped ListMoorings returns only A's mooring.
	var count int
	if err := store.WithTenantTx(ctx, tenantA, func(q *gen.Queries) error {
		rows, e := q.ListMoorings(ctx)
		count = len(rows)
		return e
	}); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("RLS leak: expected 1 mooring for tenant A, got %d", count)
	}

	// (2) Scoped to A, inserting a mooring for tenant B is rejected by WITH CHECK.
	err = store.WithTenantTx(ctx, tenantA, func(q *gen.Queries) error {
		_, e := q.CreateMooring(ctx, gen.CreateMooringParams{
			TenantID: tenantB,
			Geom:     `{"type":"Point","coordinates":[-70.18,42.05]}`,
			Status:   "available",
		})
		return e
	})
	if err == nil || (!strings.Contains(strings.ToLower(err.Error()), "row-level security") &&
		!strings.Contains(strings.ToLower(err.Error()), "policy")) {
		t.Fatalf("expected RLS violation inserting cross-tenant mooring, got %v", err)
	}
}

// TestWaterfrontStructureRLSIsolation proves a municipality can neither read nor mutate another
// municipality's waterfront structures.
func TestWaterfrontStructureRLSIsolation(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.RequirePostgis(t)
	if err := db.RunMigrations(superDSN); err != nil {
		t.Fatal(err)
	}
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	var tenantA, tenantB uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('a','A') RETURNING id`).Scan(&tenantA); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('b','B') RETURNING id`).Scan(&tenantB); err != nil {
		t.Fatal(err)
	}

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	defer appPool.Close()
	store := db.NewStore(appPool)
	svc := spatial.NewService(store)

	const poly = `{"type":"Polygon","coordinates":[[[-70.18,42.05],[-70.17,42.05],[-70.17,42.06],[-70.18,42.06],[-70.18,42.05]]]}`
	actor := spatial.Actor{Email: "admin@a.test"}
	stA, err := svc.CreateStructure(ctx, tenantA, actor, spatial.StructureInput{
		Name: "Pier A", StructureGroup: "Harbor Pier", Kind: "pier_deck", GeomJSON: poly, BaseElevationM: 1, TopElevationM: 3, Color: "#64748b",
	})
	if err != nil {
		t.Fatalf("create structure A: %v", err)
	}
	if _, err := svc.CreateStructure(ctx, tenantB, actor, spatial.StructureInput{
		Name: "Pier B", Kind: "floating_dock", GeomJSON: poly, BaseElevationM: 0, TopElevationM: 0.6,
	}); err != nil {
		t.Fatalf("create structure B: %v", err)
	}

	listA, err := svc.ListStructures(ctx, tenantA)
	if err != nil {
		t.Fatal(err)
	}
	if len(listA) != 1 || listA[0].ID != stA.ID {
		t.Fatalf("tenant A listStructures = %+v, want only %s", listA, stA.ID)
	}

	// Tenant B cannot update or delete tenant A's structure.
	_, err = svc.UpdateStructure(ctx, tenantB, stA.ID, actor, spatial.StructureInput{
		Name: "Hijack", Kind: "other", GeomJSON: poly, BaseElevationM: 0, TopElevationM: 2,
	})
	if !errors.Is(err, spatial.ErrStructureNotFound) {
		t.Fatalf("cross-tenant update got %v, want ErrStructureNotFound", err)
	}
	if err := svc.DeleteStructure(ctx, tenantB, stA.ID, actor); !errors.Is(err, spatial.ErrStructureNotFound) {
		t.Fatalf("cross-tenant delete got %v, want ErrStructureNotFound", err)
	}

	// Direct cross-tenant insert under tenant A fails RLS WITH CHECK.
	err = store.WithTenantTx(ctx, tenantA, func(q *gen.Queries) error {
		_, e := q.InsertWaterfrontStructure(ctx, gen.InsertWaterfrontStructureParams{
			TenantID: tenantB, Name: "Cross", Kind: "other", Geom: poly, BaseElevationM: 0, TopElevationM: 1,
		})
		return e
	})
	if err == nil || (!strings.Contains(strings.ToLower(err.Error()), "row-level security") &&
		!strings.Contains(strings.ToLower(err.Error()), "policy")) {
		t.Fatalf("expected RLS violation inserting cross-tenant structure, got %v", err)
	}
}
