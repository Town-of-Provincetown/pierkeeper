package spatial_test

import (
	"context"
	"fmt"
	"math"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestValidateRadiusFromVessel proves that Validate resolves the chosen vessel's LOA
// into a swing radius (R = LOA_m + allowance), threads it through the authoritative
// two-sided placement check, and is HOLDER-SCOPED (only the owner may read the vessel).
//
// Scene (seeded as superuser, RLS bypassed), reused from the two-sided harbor:
//   - one big mooring field F
//   - one existing mooring M at (-70.180, 41.050) with reserved_radius_m = 20
//   - harbor_settings allowance = 5
//   - a user U owning a vessel V (length_ft 40); a second user U2 owning nothing.
func seedVesselHarbor(t *testing.T, superDSN string) (uuid.UUID, uuid.UUID, uuid.UUID, uuid.UUID, *db.Store) {
	t.Helper()
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	var tid uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('swingv','Swing V Harbor') RETURNING id`).Scan(&tid); err != nil {
		t.Fatal(err)
	}
	// Vessels are global (identity-owned); Validate resolves the chosen vessel by the acting
	// IDENTITY, so userID/otherUserID here are identity ids.
	var userID, otherUserID, vesselTypeID, vesselID uuid.UUID
	if err := pool.QueryRow(ctx,
		`WITH i AS (INSERT INTO identities (status) VALUES ('active') RETURNING id), e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'owner@example.com', true FROM i) SELECT id FROM i`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx,
		`WITH i AS (INSERT INTO identities (status) VALUES ('active') RETURNING id), e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'other@example.com', true FROM i) SELECT id FROM i`).Scan(&otherUserID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO vessel_types (tenant_id, name, slug, built_in) VALUES ($1, 'Powerboat', 'powerboat', true) RETURNING id`, tid).Scan(&vesselTypeID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, name, length_ft) VALUES ($1, $2, $3, 'Boaty', 40) RETURNING id`,
		userID, tid, vesselTypeID).Scan(&vesselID); err != nil {
		t.Fatal(err)
	}

	stmts := []string{
		fmt.Sprintf(`INSERT INTO harbor_settings (tenant_id, default_reserved_radius_m, mooring_swing_allowance_m) VALUES ('%s', 15, 5)`, tid),
		fmt.Sprintf(`INSERT INTO mooring_fields (tenant_id, name, geom) VALUES ('%s', 'Field A',
			ST_GeomFromText('POLYGON((-70.190 41.040,-70.170 41.040,-70.170 41.060,-70.190 41.060,-70.190 41.040))',4326))`, tid),
		fmt.Sprintf(`INSERT INTO moorings (tenant_id, geom, reserved_radius_m) VALUES ('%s',
			ST_GeomFromText('POINT(-70.180 41.050)',4326), 20)`, tid),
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
	return tid, userID, otherUserID, vesselID, db.NewStore(appPool)
}

func TestValidateRadiusFromVessel(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	tid, userID, otherUserID, vesselID, store := seedVesselHarbor(t, superDSN)
	svc := spatial.NewService(store)

	pt := func(lng, lat float64) string {
		return fmt.Sprintf(`{"type":"Point","coordinates":[%f,%f]}`, lng, lat)
	}
	const mlat = 111054.84518809509
	offN := func(lat, meters float64) float64 { return lat + meters/mlat }

	wantR := spatial.SwingRadiusM(40, 5) // 40ft -> 12.192m + 5 = 17.192m

	// --- (1) vessel + owner: RadiusM set to the swing radius ---
	// Place far from M and RA, inside the field, so it's a clean valid placement.
	res, err := svc.Validate(ctx, tid, pt(-70.182, 41.045), &vesselID, &userID, nil)
	if err != nil {
		t.Fatalf("Validate(vessel,owner): %v", err)
	}
	if res.RadiusM == nil {
		t.Fatalf("(1) expected RadiusM != nil for owner's vessel")
	}
	if math.Abs(*res.RadiusM-wantR) > 1e-6 {
		t.Fatalf("(1) RadiusM = %v, want %v", *res.RadiusM, wantR)
	}
	if !res.Valid {
		t.Fatalf("(1) expected valid placement, got reasons %v", res.Reasons)
	}

	// --- (1b) the radius flows through too_close: a neighbor that clears the
	// point-only check is rejected once the vessel's swing circle is applied. ---
	// Center ~30 m from M. radius 0 -> not too close; radius 17.19 -> 17.19+20=37.19 >= 30 -> too close.
	near := pt(-70.180, offN(41.050, 30))
	res2, err := svc.Validate(ctx, tid, near, &vesselID, &userID, nil)
	if err != nil {
		t.Fatalf("Validate(near,vessel): %v", err)
	}
	tooClose := false
	for _, r := range res2.Reasons {
		if r == "too_close_to_mooring" {
			tooClose = true
		}
	}
	if !tooClose {
		t.Fatalf("(1b) expected too_close_to_mooring with vessel radius, got %v", res2.Reasons)
	}

	// --- (2) no vessel: RadiusM nil, legacy behavior ---
	resNil, err := svc.Validate(ctx, tid, pt(-70.182, 41.045), nil, nil, nil)
	if err != nil {
		t.Fatalf("Validate(nil,nil): %v", err)
	}
	if resNil.RadiusM != nil {
		t.Fatalf("(2) expected RadiusM nil without a vessel, got %v", *resNil.RadiusM)
	}
	if !resNil.Valid {
		t.Fatalf("(2) expected valid placement, got %v", resNil.Reasons)
	}
	// The same near point with no radius is NOT too close (legacy).
	resNear0, err := svc.Validate(ctx, tid, near, nil, nil, nil)
	if err != nil {
		t.Fatalf("Validate(near,nil): %v", err)
	}
	for _, r := range resNear0.Reasons {
		if r == "too_close_to_mooring" {
			t.Fatalf("(2) near point should NOT be too_close with no radius, got %v", resNear0.Reasons)
		}
	}

	// --- (3) holder-scoping: a DIFFERENT user can't read the vessel -> RadiusM nil ---
	resForeign, err := svc.Validate(ctx, tid, pt(-70.182, 41.045), &vesselID, &otherUserID, nil)
	if err != nil {
		t.Fatalf("Validate(vessel,otherUser): %v", err)
	}
	if resForeign.RadiusM != nil {
		t.Fatalf("(3) foreign user must NOT read the vessel; expected RadiusM nil, got %v", *resForeign.RadiusM)
	}
}
