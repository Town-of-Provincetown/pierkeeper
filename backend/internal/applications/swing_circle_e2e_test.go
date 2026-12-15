package applications_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/applications"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// swingScene seeds a tenant with a mooring permit type, a harbor_settings row (allowance 5),
// a big mooring field (placement gate), an existing neighbor mooring (reserved radius 20, at
// (-70.180, 41.050)), a caller user with a 40-ft vessel, and a foreign user with an 80-ft
// vessel. Returns the ids needed to drive the Service.
type swingScene struct {
	tid                                              uuid.UUID
	store                                            *db.Store
	callerID, foreignID, callerVessel, foreignVessel uuid.UUID
	callerIdentity, foreignIdentity                  uuid.UUID
}

func seedSwingScene(t *testing.T, superDSN string) swingScene {
	t.Helper()
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	sc := swingScene{}
	if err := pool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('swingapp','Swing App Harbor') RETURNING id`).Scan(&sc.tid); err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		if _, e := pool.Exec(ctx, sql, args...); e != nil {
			t.Fatalf("seed (%s): %v", sql, e)
		}
	}
	exec(`INSERT INTO harbor_settings (tenant_id, default_reserved_radius_m, mooring_swing_allowance_m) VALUES ($1, 15, 5)`, sc.tid)
	// big mooring field (placement gate)
	exec(`INSERT INTO mooring_fields (tenant_id, name, geom) VALUES ($1, 'Field A',
		ST_GeomFromText('POLYGON((-70.190 41.040,-70.170 41.040,-70.170 41.060,-70.190 41.060,-70.190 41.040))',4326))`, sc.tid)
	// existing neighbor mooring at (-70.180, 41.050), reserved radius 20 m
	exec(`INSERT INTO moorings (tenant_id, geom, reserved_radius_m, status) VALUES ($1,
		ST_GeomFromText('POINT(-70.180 41.050)',4326), 20, 'available')`, sc.tid)
	// built-in mooring permit type
	exec(`WITH g AS (
		  INSERT INTO gl_codes (tenant_id, code) VALUES ($1,'4000-MOORING')
		  ON CONFLICT (tenant_id, code) WHERE removed_at IS NULL DO UPDATE SET code = EXCLUDED.code RETURNING id
		)
		INSERT INTO permit_types (tenant_id, name, slug, description, price_cents, gl_code_id, active, billing_period, spatial_mode)
		SELECT $1,'Mooring permit','mooring-permit','',0,g.id,true,'seasonal','mooring' FROM g`, sc.tid)

	// global identities + memberships; vessels are identity-owned (global).
	mkMember := func(email string) (identityID, memberID uuid.UUID) {
		if e := pool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (status) VALUES ('active') RETURNING id), e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, $1, true FROM i) SELECT id FROM i`, email).Scan(&identityID); e != nil {
			t.Fatal(e)
		}
		if e := pool.QueryRow(ctx, `INSERT INTO users (tenant_id,identity_id,email,role) VALUES ($1,$2,$3,'user') RETURNING id`, sc.tid, identityID, email).Scan(&memberID); e != nil {
			t.Fatal(e)
		}
		return
	}
	sc.callerIdentity, sc.callerID = mkMember("caller@swing.test")
	sc.foreignIdentity, sc.foreignID = mkMember("foreign@swing.test")
	var vtID uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO vessel_types (tenant_id,name,slug) VALUES ($1,'Powerboat','powerboat') RETURNING id`, sc.tid).Scan(&vtID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO vessels (identity_id,origin_tenant_id,vessel_type_id,vessel_type_name,vessel_type_slug,name,length_ft) VALUES ($1,$2,$3,'Powerboat','powerboat','Caller Boat',40) RETURNING id`,
		sc.callerIdentity, sc.tid, vtID).Scan(&sc.callerVessel); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO vessels (identity_id,origin_tenant_id,vessel_type_id,vessel_type_name,vessel_type_slug,name,length_ft) VALUES ($1,$2,$3,'Powerboat','powerboat','Foreign Boat',80) RETURNING id`,
		sc.foreignIdentity, sc.tid, vtID).Scan(&sc.foreignVessel); err != nil {
		t.Fatal(err)
	}

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appPool.Close)
	sc.store = db.NewStore(appPool)
	return sc
}

func swingPt(lng, lat float64) string {
	return fmt.Sprintf(`{"type":"Point","coordinates":[%f,%f]}`, lng, lat)
}

// TestSwingCircleApplyGrantE2E proves the swing-circle sizing seam end to end through the
// Service: a vessel picker selection sizes R_c at submit (and snapshots LOA/name), grant
// sets the mooring's reserved_radius_m from R_c, propose+grant both pass R_c (not 0), and
// the foreign-vessel resolution is holder-scoped.
func TestSwingCircleApplyGrantE2E(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	sc := seedSwingScene(t, superDSN)
	svc := applications.NewService(sc.store, auth.LogMailer{}, func(slug string) string { return "http://harbor.app/" + slug }, billing.NewService(sc.store))

	// Meters-per-degree-latitude at lat 41.05 (matches the spatial radius test).
	const mlat = 111054.84518809509
	offN := func(lat, meters float64) float64 { return lat + meters/mlat }

	// --- 1. Submit with VesselID and NO free-text vessel (matches the web picker body, which
	// sends only vesselId): LOA + name + TYPE all snapshot from the vessel, satisfying the
	// mooring intake gate (which requires a non-empty vessel type). This is the integration
	// path that a picker selection takes; if the type weren't snapshotted, intake would 400. ---
	// A point ~555 m from the neighbor mooring, inside the field, clear of restricted.
	validPoint := swingPt(-70.182, 41.045)
	subPoint := validPoint
	appID, _, err := svc.Submit(ctx, sc.tid, applications.SubmitInput{
		Kind:             applications.KindPoint,
		Point:            &subPoint,
		Phone:            "555-0100",
		VesselID:         &sc.callerVessel,
		AuthedUserID:     &sc.callerID,
		AuthedIdentityID: &sc.callerIdentity,
	})
	if err != nil {
		t.Fatalf("Submit with VesselID (no free-text vessel): %v", err)
	}
	// Assert the application snapshotted vessel_id, LOA (40), name, and type from the vessel.
	pool := openSuper(t, superDSN)
	defer pool.Close()
	var gotVesselID *string
	var gotLOA *float64
	var gotName, gotType string
	if e := pool.QueryRow(ctx, `SELECT vessel_id::text, vessel_loa_ft, vessel_name, vessel_type FROM permit_applications WHERE id=$1`, appID).
		Scan(&gotVesselID, &gotLOA, &gotName, &gotType); e != nil {
		t.Fatalf("read application: %v", e)
	}
	if gotVesselID == nil || *gotVesselID != sc.callerVessel.String() {
		t.Fatalf("vessel_id not stored: got %v want %s", gotVesselID, sc.callerVessel)
	}
	if gotLOA == nil || *gotLOA != 40 {
		t.Fatalf("vessel_loa_ft snapshot: got %v want 40", gotLOA)
	}
	if gotName != "Caller Boat" {
		t.Fatalf("vessel_name snapshot: got %q want %q", gotName, "Caller Boat")
	}
	if gotType != "Powerboat" {
		t.Fatalf("vessel_type snapshot: got %q want %q (must come from the vessel's type, not free-text)", gotType, "Powerboat")
	}

	// --- 2. Grant: reserved_radius_m set from R_c = SwingRadiusM(40, 5) ---
	if e := svc.Approve(ctx, sc.tid, appID, sc.callerID, "", ""); e != nil {
		t.Fatalf("Approve: %v", e)
	}
	if e := svc.Assign(ctx, sc.tid, appID, sc.callerID, "", "", applications.AssignOpts{PermitNumber: "SWING-1"}); e != nil {
		t.Fatalf("Assign(grant): %v", e)
	}
	wantRadius := spatial.SwingRadiusM(40, 5)
	var gotRadius float64
	var gotMooringName string
	if e := pool.QueryRow(ctx, `SELECT reserved_radius_m, vessel_name FROM moorings WHERE permit_number='SWING-1'`).
		Scan(&gotRadius, &gotMooringName); e != nil {
		t.Fatalf("read granted mooring: %v", e)
	}
	if !almostEqual(gotRadius, wantRadius) {
		t.Fatalf("granted mooring reserved_radius_m = %g, want %g", gotRadius, wantRadius)
	}
	if gotMooringName != "Caller Boat" {
		t.Fatalf("granted mooring vessel_name = %q, want Caller Boat", gotMooringName)
	}

	// --- 3. Propose + grant pass R_c (mandatory) ---
	// The conflicting point sits 30 m from the neighbor's 20 m reserved circle: valid at radius
	// 0 (30 > 20) but rejected at R_c≈17.2 (17.2+20=37.2 ≥ 30 → too_close).
	tooClosePoint := swingPt(-70.180, offN(41.050, 30))
	// Submit a SECOND app at a DISTINCT valid location (far from the neighbor and the part-2
	// granted mooring) so submit succeeds; propose/grant then target the conflicting point.
	farValid := swingPt(-70.188, 41.058)
	sub2 := farValid
	app2, _, err := svc.Submit(ctx, sc.tid, applications.SubmitInput{
		Kind:             applications.KindPoint,
		Point:            &sub2,
		Phone:            "555-0101",
		VesselType:       "powerboat",
		VesselID:         &sc.callerVessel,
		AuthedUserID:     &sc.callerID,
		AuthedIdentityID: &sc.callerIdentity,
	})
	if err != nil {
		t.Fatalf("Submit second app: %v", err)
	}
	if e := svc.StartReview(ctx, sc.tid, app2, sc.callerID, "", ""); e != nil {
		t.Fatalf("StartReview app2: %v", e)
	}
	// Propose at the same point must be rejected — proving Propose sizes R_c (at radius 0 it'd pass).
	proposePoint := tooClosePoint
	if e := svc.Propose(ctx, sc.tid, app2, sc.callerID, proposePoint, "SWING-2", ""); !isInvalidPlacement(e) {
		t.Fatalf("Propose at R_c-conflicting point: want ErrInvalidPlacement, got %v", e)
	}
	// Grant at the same point must also be rejected — proving grant sizes R_c.
	if e := svc.Approve(ctx, sc.tid, app2, sc.callerID, "", ""); e != nil {
		t.Fatalf("Approve app2: %v", e)
	}
	if e := svc.Assign(ctx, sc.tid, app2, sc.callerID, "", "", applications.AssignOpts{Point: &proposePoint, PermitNumber: "SWING-2"}); !isInvalidPlacement(e) {
		t.Fatalf("Assign at R_c-conflicting point: want ErrInvalidPlacement, got %v", e)
	}

	// --- 4. Holder-scoping: a foreign vessel id is never read ---
	// The caller passes the foreign user's vessel id but their OWN free-text LOA (40). Since
	// the foreign vessel belongs to another user, GetVesselForUser returns no rows and the
	// vessel is ignored — the stored LOA must be the caller's 40, NOT the foreign 80.
	foreignLOA := 40.0
	sub3 := swingPt(-70.172, 41.042) // a fresh valid spot, clear of the part-2 granted mooring
	app3, _, err := svc.Submit(ctx, sc.tid, applications.SubmitInput{
		Kind:             applications.KindPoint,
		Point:            &sub3,
		Phone:            "555-0102",
		VesselName:       "My Own Boat",
		VesselType:       "powerboat",
		VesselLoaFt:      &foreignLOA,
		VesselID:         &sc.foreignVessel, // owned by foreignID, NOT callerID
		AuthedUserID:     &sc.callerID,
		AuthedIdentityID: &sc.callerIdentity,
	})
	if err != nil {
		t.Fatalf("Submit with foreign vessel id: %v", err)
	}
	var loa3 *float64
	if e := pool.QueryRow(ctx, `SELECT vessel_loa_ft FROM permit_applications WHERE id=$1`, app3).Scan(&loa3); e != nil {
		t.Fatalf("read app3: %v", e)
	}
	if loa3 == nil || *loa3 != 40 {
		t.Fatalf("holder-scoping: stored vessel_loa_ft = %v, want 40 (foreign 80 must NOT be read)", loa3)
	}
}

func openSuper(t *testing.T, dsn string) *pgxpool.Pool {
	t.Helper()
	p, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func almostEqual(a, b float64) bool {
	d := a - b
	if d < 0 {
		d = -d
	}
	return d < 1e-6
}

func isInvalidPlacement(err error) bool {
	if err == nil {
		return false
	}
	_, ok := err.(applications.ErrInvalidPlacement)
	return ok
}

// TestGrantMooringFromUnderReviewE2E proves the HM can place-and-grant a mooring application
// directly from under_review (Start review → Assign, with NO intervening Approve): the grant
// succeeds (under_review → granted) and a mooring row + permit are created.
func TestGrantMooringFromUnderReviewE2E(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	sc := seedSwingScene(t, superDSN)
	svc := applications.NewService(sc.store, auth.LogMailer{}, func(slug string) string { return "http://harbor.app/" + slug }, billing.NewService(sc.store))

	validPoint := swingPt(-70.182, 41.045)
	subPoint := validPoint
	appID, _, err := svc.Submit(ctx, sc.tid, applications.SubmitInput{
		Kind:             applications.KindPoint,
		Point:            &subPoint,
		Phone:            "555-0200",
		VesselID:         &sc.callerVessel,
		AuthedUserID:     &sc.callerID,
		AuthedIdentityID: &sc.callerIdentity,
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	// Start review, then grant directly — NO Approve in between.
	if e := svc.StartReview(ctx, sc.tid, appID, sc.callerID, "", ""); e != nil {
		t.Fatalf("StartReview: %v", e)
	}
	if e := svc.Assign(ctx, sc.tid, appID, sc.callerID, "", "", applications.AssignOpts{PermitNumber: "UR-GRANT-1"}); e != nil {
		t.Fatalf("Assign(grant) from under_review: %v", e)
	}

	pool := openSuper(t, superDSN)
	defer pool.Close()
	// The application is granted.
	var status string
	if e := pool.QueryRow(ctx, `SELECT status FROM permit_applications WHERE id=$1`, appID).Scan(&status); e != nil {
		t.Fatalf("read application status: %v", e)
	}
	if status != "granted" {
		t.Fatalf("application status = %q, want granted", status)
	}
	// A mooring row was created for the permit.
	var mooringCount int
	if e := pool.QueryRow(ctx, `SELECT COUNT(*) FROM moorings WHERE permit_number='UR-GRANT-1'`).Scan(&mooringCount); e != nil {
		t.Fatalf("read mooring: %v", e)
	}
	if mooringCount != 1 {
		t.Fatalf("expected 1 mooring for UR-GRANT-1, got %d", mooringCount)
	}
	// A permit instance was created for the holder.
	var permitCount int
	if e := pool.QueryRow(ctx, `SELECT COUNT(*) FROM permits WHERE application_id=$1`, appID).Scan(&permitCount); e != nil {
		t.Fatalf("read permit: %v", e)
	}
	if permitCount != 1 {
		t.Fatalf("expected 1 permit for application, got %d", permitCount)
	}
}
