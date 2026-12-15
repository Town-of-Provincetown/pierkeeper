package spatial_test

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// seedHarbor inserts (as superuser, RLS bypassed) a boundary square, a mooring field
// (the placement gate), a restricted box, and one mooring (radius 15 m) for a fresh
// tenant. Returns the tenant id.
func seedHarbor(t *testing.T, superDSN string) (uuid.UUID, *db.Store) {
	t.Helper()
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	var tid uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('geo','Geo Harbor') RETURNING id`).Scan(&tid); err != nil {
		t.Fatal(err)
	}
	stmts := []string{
		fmt.Sprintf(`INSERT INTO harbor_settings (tenant_id, default_reserved_radius_m) VALUES ('%s', 15)`, tid),
		// boundary: lng -70.190..-70.170, lat 42.040..42.060
		fmt.Sprintf(`INSERT INTO harbors (tenant_id, name, geom) VALUES ('%s', 'Main',
			ST_Multi(ST_GeomFromText('POLYGON((-70.190 42.040,-70.170 42.040,-70.170 42.060,-70.190 42.060,-70.190 42.040))',4326)))`, tid),
		// mooring field (placement gate): a sub-rectangle inside the boundary that encloses the
		// "valid" coords the tests assert (-70.178,42.046 and -70.180,42.050) but excludes the
		// open-water coords (-70.200,42.050 and the out-of-bounds checks).
		fmt.Sprintf(`INSERT INTO mooring_fields (tenant_id, name, geom) VALUES ('%s', 'Field A',
			ST_GeomFromText('POLYGON((-70.186 42.044,-70.174 42.044,-70.174 42.056,-70.186 42.056,-70.186 42.044))',4326))`, tid),
		// restricted box around (-70.185, 42.053)
		fmt.Sprintf(`INSERT INTO restricted_areas (tenant_id, geom) VALUES ('%s',
			ST_GeomFromText('POLYGON((-70.186 42.052,-70.184 42.052,-70.184 42.054,-70.186 42.054,-70.186 42.052))',4326))`, tid),
		// mooring point at (-70.180, 42.050)
		fmt.Sprintf(`INSERT INTO moorings (tenant_id, geom, reserved_radius_m) VALUES ('%s',
			ST_GeomFromText('POINT(-70.180 42.050)',4326), 15)`, tid),
	}
	for _, s := range stmts {
		if _, err := pool.Exec(ctx, s); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appPool.Close)
	return tid, db.NewStore(appPool)
}

func reasons(r spatial.ValidationResult) string {
	return fmt.Sprintf("%v reasons=%v", r.Valid, r.Reasons)
}

func has(r spatial.ValidationResult, code string) bool {
	return slices.Contains(r.Reasons, code)
}

func TestValidateMooringPoint(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	tid, store := seedHarbor(t, superDSN)
	svc := spatial.NewService(store)

	pt := func(lng, lat float64) string {
		return fmt.Sprintf(`{"type":"Point","coordinates":[%f,%f]}`, lng, lat)
	}

	// valid: inside a mooring field, not restricted, far from mooring -> resolves a field
	if r, err := svc.Validate(ctx, tid, pt(-70.178, 42.046), nil, nil, nil); err != nil || !r.Valid {
		t.Fatalf("expected valid, got %s err=%v", reasons(r), err)
	} else if r.MooringFieldID == nil {
		t.Fatalf("expected a resolved mooring field id for an inside point, got nil")
	}
	// inside a restricted area
	if r, _ := svc.Validate(ctx, tid, pt(-70.185, 42.053), nil, nil, nil); r.Valid || !has(r, "in_restricted_area") {
		t.Fatalf("expected in_restricted_area, got %s", reasons(r))
	}
	// outside every mooring field (the field is now the placement gate, not the harbor boundary)
	if r, _ := svc.Validate(ctx, tid, pt(-70.200, 42.050), nil, nil, nil); r.Valid || !has(r, "outside_mooring_field") {
		t.Fatalf("expected outside_mooring_field, got %s", reasons(r))
	}
	// ~5 m north of the mooring (radius 15 m) -> too close
	if r, _ := svc.Validate(ctx, tid, pt(-70.180, 42.050045), nil, nil, nil); r.Valid || !has(r, "too_close_to_mooring") {
		t.Fatalf("expected too_close_to_mooring, got %s", reasons(r))
	}
	// ~50 m north of the mooring -> NOT too close (and otherwise valid)
	if r, err := svc.Validate(ctx, tid, pt(-70.180, 42.05045), nil, nil, nil); err != nil || !r.Valid {
		t.Fatalf("expected valid at ~50m, got %s err=%v", reasons(r), err)
	}
}
