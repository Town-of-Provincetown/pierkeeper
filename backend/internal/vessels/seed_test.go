package vessels_test

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
)

// TestSeedDefaults proves SeedDefaults seeds the 7 built-in vessel types + their field
// schemas for a tenant, is idempotent (re-seeding does not duplicate), and that the
// Powerboat type carries the expected registration/insurance defaults.
func TestSeedDefaults(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	// A tenant row must exist (FK target). Insert via the superuser pool (bypasses RLS).
	var tid uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug,name) VALUES ('vessels-seed','Vessels Seed') RETURNING id`).Scan(&tid); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatalf("app pool: %v", err)
	}
	defer appPool.Close()
	store := db.NewStore(appPool)
	svc := vessels.NewService(store)

	if err := svc.SeedDefaults(ctx, tid); err != nil {
		t.Fatalf("seed defaults: %v", err)
	}

	// 7 types seeded, each with at least one field.
	types := listTypes(ctx, t, store, tid)
	if len(types) != 7 {
		t.Fatalf("after seed, want 7 vessel types, got %d", len(types))
	}
	for _, ty := range types {
		fields := listFields(ctx, t, store, tid, ty.ID)
		if len(fields) == 0 {
			t.Fatalf("vessel type %q has no fields", ty.Name)
		}
	}

	// Idempotent: a second seed must not create duplicates.
	if err := svc.SeedDefaults(ctx, tid); err != nil {
		t.Fatalf("re-seed: %v", err)
	}
	if types := listTypes(ctx, t, store, tid); len(types) != 7 {
		t.Fatalf("after re-seed, still want 7 vessel types, got %d", len(types))
	}

	// The Powerboat type: insurance_required='required_if_commercial' and a
	// four vessel numbers together, none required.
	var powerboat *gen.ListVesselTypesRow
	for i := range types {
		if types[i].Slug == "powerboat" {
			powerboat = &types[i]
			break
		}
	}
	if powerboat == nil {
		t.Fatal("expected a 'powerboat' vessel type")
	}
	if powerboat.InsuranceRequired != "required_if_commercial" {
		t.Fatalf("powerboat insurance_required = %q, want required_if_commercial", powerboat.InsuranceRequired)
	}
	numbers := []string{"documentation_number", "registration_number", "hull_id", "serial_number"}
	for _, vt := range types {
		var got []string
		for _, f := range listFields(ctx, t, store, tid, vt.ID) {
			if slices.Contains(numbers, f.FieldKey) {
				got = append(got, f.FieldKey)
				if f.Requirement != "optional" || f.Show != "always" {
					t.Errorf("%s %s: requirement %q, show %q, want optional and always", vt.Slug, f.FieldKey, f.Requirement, f.Show)
				}
			}
		}
		if !slices.Equal(got, numbers) {
			t.Errorf("%s has the numbers %v, want %v", vt.Slug, got, numbers)
		}
	}
}

func listTypes(ctx context.Context, t *testing.T, store *db.Store, tid uuid.UUID) []gen.ListVesselTypesRow {
	t.Helper()
	var out []gen.ListVesselTypesRow
	if err := store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, err := q.ListVesselTypes(ctx)
		if err != nil {
			return err
		}
		out = rows
		return nil
	}); err != nil {
		t.Fatalf("list vessel types: %v", err)
	}
	return out
}

func listFields(ctx context.Context, t *testing.T, store *db.Store, tid, typeID uuid.UUID) []gen.ListFieldsForVesselTypeRow {
	t.Helper()
	var out []gen.ListFieldsForVesselTypeRow
	if err := store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, err := q.ListFieldsForVesselType(ctx, typeID)
		if err != nil {
			return err
		}
		out = rows
		return nil
	}); err != nil {
		t.Fatalf("list fields: %v", err)
	}
	return out
}
