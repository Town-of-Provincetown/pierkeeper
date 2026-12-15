package spatial_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

func TestGetMapAssemblyAndVisibility(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	var tid, ownerID uuid.UUID
	must := func(e error) {
		if e != nil {
			t.Fatal(e)
		}
	}
	must(pool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('m','M') RETURNING id`).Scan(&tid))
	// The owner's display name lives on the GLOBAL identity (migration 0054 dropped users.display_name).
	must(pool.QueryRow(ctx, fmt.Sprintf(`WITH i AS (INSERT INTO identities (status,display_name) VALUES ('active','Olive Owner') RETURNING id),
		e AS (INSERT INTO identity_emails (identity_id,email,is_primary) SELECT id,'owner@m.test',true FROM i)
		INSERT INTO users (tenant_id,identity_id,email,role,status) SELECT '%s', id, 'owner@m.test','user','active' FROM i RETURNING id`, tid)).Scan(&ownerID))
	for _, s := range []string{
		fmt.Sprintf(`INSERT INTO harbor_settings (tenant_id, ownership_visibility, center_lng, center_lat) VALUES ('%s','occupancy_only',-70.18,42.05)`, tid),
		fmt.Sprintf(`INSERT INTO harbors (tenant_id, name, geom) VALUES ('%s', 'Main', ST_Multi(ST_GeomFromText('POLYGON((-70.190 42.040,-70.170 42.040,-70.170 42.060,-70.190 42.060,-70.190 42.040))',4326)))`, tid),
		// restricted area overlapping the boundary (for approved-waters difference)
		fmt.Sprintf(`INSERT INTO restricted_areas (tenant_id, name, geom) VALUES ('%s','No Wake', ST_GeomFromText('POLYGON((-70.186 42.052,-70.184 42.052,-70.184 42.054,-70.186 42.054,-70.186 42.052))',4326))`, tid),
		// an assigned mooring owned by ownerID
		fmt.Sprintf(`INSERT INTO moorings (tenant_id, geom, status, physical_state, owner_user_id, label) VALUES ('%s', ST_GeomFromText('POINT(-70.180 42.050)',4326),'assigned','set_in_service','%s','A1')`, tid, ownerID),
		// expired, removed, and derelict moorings — all visible on both admin and public maps (#159)
		fmt.Sprintf(`INSERT INTO moorings (tenant_id, geom, status, physical_state, label) VALUES ('%s', ST_GeomFromText('POINT(-70.181 42.051)',4326),'expired','unknown','X1')`, tid),
		fmt.Sprintf(`INSERT INTO moorings (tenant_id, geom, status, physical_state, label) VALUES ('%s', ST_GeomFromText('POINT(-70.182 42.052)',4326),'removed','removed','R1')`, tid),
		fmt.Sprintf(`INSERT INTO moorings (tenant_id, geom, status, physical_state, label) VALUES ('%s', ST_GeomFromText('POINT(-70.183 42.053)',4326),'derelict','derelict','D1')`, tid),
	} {
		_, err := pool.Exec(ctx, s)
		must(err)
	}

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	must(err)
	t.Cleanup(appPool.Close)
	svc := spatial.NewService(db.NewStore(appPool))

	// admin sees owner identity AND all mooring statuses (assigned, expired, removed, derelict).
	adminMap, err := svc.GetMap(ctx, tid, true)
	must(err)
	if len(adminMap.Moorings.Features) != 4 {
		t.Fatalf("admin should see all 4 moorings, got %d", len(adminMap.Moorings.Features))
	}
	statuses := map[string]bool{}
	for _, f := range adminMap.Moorings.Features {
		statuses[fmt.Sprint(f.Properties["status"])] = true
	}
	for _, want := range []string{"assigned", "expired", "removed", "derelict"} {
		if !statuses[want] {
			t.Fatalf("admin /map should include %q mooring, got statuses %v", want, statuses)
		}
	}
	// the assigned mooring (created first) carries owner identity and physicalState for the admin.
	ap := adminMap.Moorings.Features[0].Properties
	if ap["ownerName"] != "Olive Owner" || ap["ownerUserId"] == nil || ap["physicalState"] != "set_in_service" {
		t.Fatalf("admin should see owner and physicalState, got %v", ap)
	}
	if len(adminMap.Harbors.Features) != 1 || len(adminMap.ApprovedWaters) == 0 {
		t.Fatalf("expected 1 harbor + approvedWaters present, got harbors=%d", len(adminMap.Harbors.Features))
	}
	if len(adminMap.RestrictedAreas.Features) != 1 {
		t.Fatalf("expected 1 restricted area, got %d", len(adminMap.RestrictedAreas.Features))
	}

	// anonymous/boater (occupancy_only) sees all 4 moorings (expired, removed, and derelict stay
	// visible on the visitor map) with status and physicalState, but NOT owner identity.
	pubMap, err := svc.GetMap(ctx, tid, false)
	must(err)
	if len(pubMap.Moorings.Features) != 4 {
		t.Fatalf("public /map should keep all 4 moorings visible, got %d", len(pubMap.Moorings.Features))
	}
	pubStatuses := map[string]bool{}
	for _, f := range pubMap.Moorings.Features {
		pubStatuses[fmt.Sprint(f.Properties["status"])] = true
		if _, hasName := f.Properties["ownerName"]; hasName {
			t.Fatalf("public must not see ownerName under occupancy_only, got %v", f.Properties)
		}
		if _, hasID := f.Properties["ownerUserId"]; hasID {
			t.Fatalf("public must not see ownerUserId, got %v", f.Properties)
		}
	}
	for _, want := range []string{"assigned", "expired", "removed", "derelict"} {
		if !pubStatuses[want] {
			t.Fatalf("public /map must keep %q mooring visible, got statuses %v", want, pubStatuses)
		}
	}
	pp := pubMap.Moorings.Features[0].Properties
	if pp["occupied"] != true || pp["status"] != "assigned" || pp["physicalState"] != "set_in_service" {
		t.Fatalf("public should see occupancy and physicalState, got %v", pp)
	}

	// Under fully_hidden, public /map keeps all 4 moorings visible but omits status,
	// physicalState, and owner identity.
	_, err = pool.Exec(ctx, `UPDATE harbor_settings SET ownership_visibility = 'fully_hidden' WHERE tenant_id = $1`, tid)
	must(err)
	hiddenMap, err := svc.GetMap(ctx, tid, false)
	must(err)
	if len(hiddenMap.Moorings.Features) != 4 {
		t.Fatalf("fully_hidden public /map should keep all 4 moorings visible, got %d", len(hiddenMap.Moorings.Features))
	}
	for _, f := range hiddenMap.Moorings.Features {
		for _, secret := range []string{"status", "tenure", "physicalState", "ownerName", "ownerUserId", "occupied"} {
			if _, has := f.Properties[secret]; has {
				t.Fatalf("fully_hidden public /map must omit %q, got %v", secret, f.Properties)
			}
		}
	}

	// approved waters excludes the restricted area: a point inside the restricted box
	// must NOT be contained by approvedWaters.
	var contained bool
	must(appPool.QueryRow(ctx, `SELECT ST_Contains(ST_GeomFromGeoJSON($1), ST_SetSRID(ST_MakePoint(-70.185,42.053),4326))`,
		string(pubMap.ApprovedWaters)).Scan(&contained))
	if contained {
		t.Fatal("approved waters should exclude the restricted area")
	}

	// permitAreas returns only active spatial_mode='area' permit types with area_geom, ordered by name.
	var glID uuid.UUID
	must(pool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code) VALUES ($1, '4100-AREA') RETURNING id`, tid).Scan(&glID))
	for _, q := range []string{
		fmt.Sprintf(`INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, active, spatial_mode, area_geom)
			VALUES ('%s', 'Winter storage', 'winter-storage', 1000, '%s', true, 'area', ST_GeomFromText('POLYGON((-70.185 42.045,-70.183 42.045,-70.183 42.047,-70.185 42.047,-70.185 42.045))',4326))`, tid, glID),
		fmt.Sprintf(`INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, active, spatial_mode, area_geom)
			VALUES ('%s', 'Beach access', 'beach-access', 500, '%s', true, 'area', ST_GeomFromText('POINT(-70.182 42.046)',4326))`, tid, glID),
		fmt.Sprintf(`INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, active, spatial_mode, area_geom)
			VALUES ('%s', 'Inactive area', 'inactive-area', 500, '%s', false, 'area', ST_GeomFromText('POINT(-70.181 42.046)',4326))`, tid, glID),
		fmt.Sprintf(`INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, active, spatial_mode)
			VALUES ('%s', 'Ramp pass', 'ramp-pass', 500, '%s', true, 'none')`, tid, glID),
	} {
		_, err := pool.Exec(ctx, q)
		must(err)
	}
	areaMap, err := svc.GetMap(ctx, tid, false)
	must(err)
	if len(areaMap.PermitAreas) != 2 {
		t.Fatalf("PermitAreas = %d, want 2: %+v", len(areaMap.PermitAreas), areaMap.PermitAreas)
	}
	if areaMap.PermitAreas[0].Name != "Beach access" || areaMap.PermitAreas[0].Slug != "beach-access" || len(areaMap.PermitAreas[0].AreaGeom) == 0 {
		t.Fatalf("PermitAreas[0] unexpected: %+v", areaMap.PermitAreas[0])
	}
	if areaMap.PermitAreas[1].Name != "Winter storage" || areaMap.PermitAreas[1].Slug != "winter-storage" || len(areaMap.PermitAreas[1].AreaGeom) == 0 {
		t.Fatalf("PermitAreas[1] unexpected: %+v", areaMap.PermitAreas[1])
	}
}

func TestGetMooring(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	var tenantA, tenantB, ownerID uuid.UUID
	must := func(e error) {
		if e != nil {
			t.Fatal(e)
		}
	}
	must(pool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('a','Town A') RETURNING id`).Scan(&tenantA))
	must(pool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('b','Town B') RETURNING id`).Scan(&tenantB))
	must(pool.QueryRow(ctx, fmt.Sprintf(`WITH i AS (INSERT INTO identities (status,display_name) VALUES ('active','Hannah Holder') RETURNING id),
		e AS (INSERT INTO identity_emails (identity_id,email,is_primary) SELECT id,'holder@a.test',true FROM i)
		INSERT INTO users (tenant_id,identity_id,email,role,status) SELECT '%s', id, 'holder@a.test','user','active' FROM i RETURNING id`, tenantA)).Scan(&ownerID))

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	must(err)
	t.Cleanup(appPool.Close)
	svc := spatial.NewService(db.NewStore(appPool))

	radius := 18.5
	ps := "set_in_service"
	useClass := "recreational"
	season := "2026"
	capFt := 36.0
	transient := true
	created, err := svc.CreateMooring(ctx, tenantA, `{"type":"Point","coordinates":[-70.18,42.05]}`, &radius, "assigned", &ownerID, "M-101", spatial.MooringFieldsInput{
		PhysicalState:   &ps,
		UseClass:        &useClass,
		Season:          &season,
		RatedCapacityFt: &capFt,
		TransientUse:    &transient,
		FieldValues:     &map[string]any{"bottom": "sand"},
	})
	must(err)

	got, err := svc.GetMooring(ctx, tenantA, created.ID)
	must(err)
	if got.ID != created.ID ||
		got.Status != "assigned" ||
		got.PhysicalState != "set_in_service" ||
		got.Label != "M-101" ||
		got.OwnerUserID == nil || *got.OwnerUserID != ownerID.String() ||
		got.ReservedRadiusM == nil || *got.ReservedRadiusM != 18.5 ||
		got.UseClass == nil || *got.UseClass != "recreational" ||
		got.Season == nil || *got.Season != "2026" ||
		got.RatedCapacityFt == nil || *got.RatedCapacityFt != 36.0 ||
		got.TransientUse == nil || !*got.TransientUse ||
		got.FieldValues["bottom"] != "sand" {
		t.Fatalf("GetMooring returned unexpected record: %+v", got)
	}

	if _, err := svc.GetMooring(ctx, tenantA, uuid.New()); !errors.Is(err, spatial.ErrMooringNotFound) {
		t.Fatalf("missing ID got %v, want ErrMooringNotFound", err)
	}
	if _, err := svc.GetMooring(ctx, tenantB, created.ID); !errors.Is(err, spatial.ErrMooringNotFound) {
		t.Fatalf("cross-tenant read got %v, want ErrMooringNotFound", err)
	}
}

func TestValidateVesselLoaAndPlacementMessages(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	var tid uuid.UUID
	must := func(e error) {
		if e != nil {
			t.Fatal(e)
		}
	}
	must(pool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('val','Val Harbor') RETURNING id`).Scan(&tid))
	for _, s := range []string{
		fmt.Sprintf(`INSERT INTO harbor_settings (tenant_id, default_reserved_radius_m, mooring_swing_allowance_m) VALUES ('%s', 15, 5)`, tid),
		fmt.Sprintf(`INSERT INTO mooring_fields (tenant_id, name, geom) VALUES ('%s', 'Field A', ST_GeomFromText('POLYGON((-70.190 42.040,-70.170 42.040,-70.170 42.060,-70.190 42.060,-70.190 42.040))',4326))`, tid),
		fmt.Sprintf(`INSERT INTO restricted_areas (tenant_id, name, geom) VALUES ('%s', 'Swim', ST_GeomFromText('POLYGON((-70.186 42.052,-70.184 42.052,-70.184 42.054,-70.186 42.054,-70.186 42.052))',4326))`, tid),
		fmt.Sprintf(`INSERT INTO moorings (tenant_id, geom, reserved_radius_m) VALUES ('%s', ST_GeomFromText('POINT(-70.180 42.050)',4326), 15)`, tid),
	} {
		_, e := pool.Exec(ctx, s)
		must(e)
	}

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	must(err)
	t.Cleanup(appPool.Close)
	svc := spatial.NewService(db.NewStore(appPool))

	pt := func(lng, lat float64) string {
		return fmt.Sprintf(`{"type":"Point","coordinates":[%f,%f]}`, lng, lat)
	}

	// Valid placement with vesselLoaFt populates RadiusM and omits Message/Field.
	loa30 := 30.0
	res, err := svc.Validate(ctx, tid, pt(-70.175, 42.045), nil, nil, &loa30)
	must(err)
	if !res.Valid || res.Message != nil || res.Field != nil {
		t.Fatalf("expected valid with nil Message/Field, got %+v", res)
	}
	wantR := spatial.SwingRadiusM(30, 5)
	if res.RadiusM == nil || math.Abs(*res.RadiusM-wantR) > 1e-6 {
		t.Fatalf("RadiusM = %v, want %v", res.RadiusM, wantR)
	}

	// ~25 m north of existing mooring (reserved 15m): valid without LOA, too close with LOA 40 ft (R_c=17.192m -> sum 32.192m).
	near := pt(-70.180, 42.050+25.0/111054.84518809509)
	res0, err := svc.Validate(ctx, tid, near, nil, nil, nil)
	must(err)
	if !res0.Valid {
		t.Fatalf("expected valid at 25m without LOA, got %+v", res0)
	}
	loa40 := 40.0
	resNear, err := svc.Validate(ctx, tid, near, nil, nil, &loa40)
	must(err)
	if resNear.Valid || !slices.Contains(resNear.Reasons, "too_close_to_mooring") {
		t.Fatalf("expected too_close_to_mooring with 40ft LOA, got %+v", resNear)
	}
	if resNear.Field == nil || *resNear.Field != "point" {
		t.Fatalf("Field = %v, want point", resNear.Field)
	}
	if resNear.Message == nil || !strings.Contains(*resNear.Message, "too close to another mooring") {
		t.Fatalf("Message = %v, want descriptive too-close message", resNear.Message)
	}

	// Active vesselId takes precedence over vesselLoaFt when both are supplied; unknown
	// vesselId falls back to vesselLoaFt; invalid vesselLoaFt is still rejected with 400.
	var identityID, vesselTypeID, vesselID uuid.UUID
	must(pool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (status) VALUES ('active') RETURNING id), e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'owner@val.test', true FROM i) SELECT id FROM i`).Scan(&identityID))
	must(pool.QueryRow(ctx, `INSERT INTO vessel_types (tenant_id, name, slug) VALUES ($1, 'Skiff', 'skiff') RETURNING id`, tid).Scan(&vesselTypeID))
	must(pool.QueryRow(ctx, `INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, name, length_ft) VALUES ($1, $2, $3, 'Tiny', 10.0) RETURNING id`, identityID, tid, vesselTypeID).Scan(&vesselID))

	resPref, err := svc.Validate(ctx, tid, near, &vesselID, &identityID, &loa40)
	must(err)
	wantSmall := spatial.SwingRadiusM(10, 5)
	if !resPref.Valid || resPref.RadiusM == nil || math.Abs(*resPref.RadiusM-wantSmall) > 1e-6 {
		t.Fatalf("active vesselId precedence: got Valid=%v RadiusM=%v, want Valid=true RadiusM=%v", resPref.Valid, resPref.RadiusM, wantSmall)
	}

	unknownVessel := uuid.New()
	resFallback, err := svc.Validate(ctx, tid, near, &unknownVessel, &identityID, &loa40)
	must(err)
	wantBig := spatial.SwingRadiusM(40, 5)
	if resFallback.Valid || resFallback.RadiusM == nil || math.Abs(*resFallback.RadiusM-wantBig) > 1e-6 {
		t.Fatalf("unknown vesselId should fall back to vesselLoaFt: got %+v, want RadiusM=%v invalid", resFallback, wantBig)
	}

	neg := -5.0
	_, badWithVesselErr := svc.Validate(ctx, tid, near, &vesselID, &identityID, &neg)
	feNeg, okNeg := errors.AsType[*spatial.FieldError](badWithVesselErr)
	if !okNeg || feNeg.Field != "vesselLoaFt" {
		t.Fatalf("invalid vesselLoaFt with active vesselId: got (%T, %v), want *FieldError{Field: vesselLoaFt}", badWithVesselErr, badWithVesselErr)
	}

	// Outside mooring field and inside restricted area return readable messages.
	resOut, err := svc.Validate(ctx, tid, pt(-70.200, 42.050), nil, nil, nil)
	must(err)
	if resOut.Valid || resOut.Message == nil || !strings.Contains(*resOut.Message, "outside the mooring fields") {
		t.Fatalf("outside message = %v", resOut.Message)
	}
	resRest, err := svc.Validate(ctx, tid, pt(-70.185, 42.053), nil, nil, nil)
	must(err)
	if resRest.Valid || resRest.Message == nil || !strings.Contains(*resRest.Message, "in a restricted area") {
		t.Fatalf("restricted message = %v", resRest.Message)
	}

	// Invalid, negative, zero, and excessive vesselLoaFt values return *spatial.FieldError{Field: "vesselLoaFt"}.
	for _, bad := range []float64{0, -5, 1001, math.NaN(), math.Inf(1)} {
		v := bad
		_, verr := svc.Validate(ctx, tid, pt(-70.175, 42.045), nil, nil, &v)
		fe, ok := errors.AsType[*spatial.FieldError](verr)
		if !ok || fe.Field != "vesselLoaFt" || fe.Message == "" {
			t.Fatalf("bad LOA %v: got (%T, %v), want *FieldError{Field: vesselLoaFt}", bad, verr, verr)
		}
	}

	// Malformed point returns *spatial.FieldError{Field: "point"}.
	_, perr := svc.Validate(ctx, tid, `{}`, nil, nil, nil)
	fe, ok := errors.AsType[*spatial.FieldError](perr)
	if !ok || fe.Field != "point" || fe.Message == "" {
		t.Fatalf("bad point: got (%T, %v), want *FieldError{Field: point}", perr, perr)
	}

	// PlacementMessage covers remaining codes cleanly.
	if got := spatial.PlacementMessage(nil); got != "" {
		t.Fatalf("empty reasons message = %q, want empty", got)
	}
	if got := spatial.PlacementMessage([]string{"too_shallow"}); !strings.Contains(got, "too shallow for this boat") {
		t.Fatalf("too_shallow message = %q", got)
	}
	if got := spatial.PlacementMessage([]string{"no_available_spot"}); !strings.Contains(got, "No open spot") {
		t.Fatalf("no_available_spot message = %q", got)
	}

	// ValidatePlacement: excludeMooringId excludes the edited mooring from neighbor overlap
	// while still detecting a nearby second mooring, and validates draftFt / radiusM overrides.
	var firstMooringID uuid.UUID
	must(pool.QueryRow(ctx, `SELECT id FROM moorings WHERE tenant_id = $1 LIMIT 1`, tid).Scan(&firstMooringID))
	// At the first mooring's own coordinates (-70.180, 42.050), without exclusion -> too_close_to_mooring.
	resSelf, err := svc.ValidatePlacement(ctx, tid, pt(-70.180, 42.050), spatial.ValidateOptions{VesselLoaFt: &loa30})
	must(err)
	if resSelf.Valid || !slices.Contains(resSelf.Reasons, "too_close_to_mooring") {
		t.Fatalf("expected too_close_to_mooring without excludeMooringId, got %+v", resSelf)
	}
	// With ExcludeMooringID == firstMooringID -> valid!
	resExcl, err := svc.ValidatePlacement(ctx, tid, pt(-70.180, 42.050), spatial.ValidateOptions{
		VesselLoaFt:      &loa30,
		ExcludeMooringID: &firstMooringID,
	})
	must(err)
	if !resExcl.Valid {
		t.Fatalf("expected valid when excluding self mooring, got %+v", resExcl)
	}
	// Manual RadiusM override (without VesselLoaFt) reaches an existing mooring from 25 m away.
	manualR := 18.0
	resManual, err := svc.ValidatePlacement(ctx, tid, near, spatial.ValidateOptions{RadiusM: &manualR})
	must(err)
	if resManual.Valid || !slices.Contains(resManual.Reasons, "too_close_to_mooring") {
		t.Fatalf("expected too_close_to_mooring with manual radiusM=18m at 25m, got %+v", resManual)
	}
	if resManual.RadiusM == nil || math.Abs(*resManual.RadiusM-manualR) > 1e-6 {
		t.Fatalf("RadiusM = %v, want %v", resManual.RadiusM, manualR)
	}
	// Invalid draftFt and radiusM return *spatial.FieldError with exact field name.
	for _, badDraft := range []float64{-0.5, 101, math.NaN(), math.Inf(1)} {
		d := badDraft
		_, derr := svc.ValidatePlacement(ctx, tid, pt(-70.175, 42.045), spatial.ValidateOptions{DraftFt: &d})
		feD, okD := errors.AsType[*spatial.FieldError](derr)
		if !okD || feD.Field != "draftFt" {
			t.Fatalf("bad draftFt %v: got (%T, %v), want *FieldError{Field: draftFt}", badDraft, derr, derr)
		}
	}
	for _, badRad := range []float64{-1, 1001, math.NaN(), math.Inf(1)} {
		r := badRad
		_, rerr := svc.ValidatePlacement(ctx, tid, pt(-70.175, 42.045), spatial.ValidateOptions{RadiusM: &r})
		feR, okR := errors.AsType[*spatial.FieldError](rerr)
		if !okR || feR.Field != "radiusM" {
			t.Fatalf("bad radiusM %v: got (%T, %v), want *FieldError{Field: radiusM}", badRad, rerr, rerr)
		}
	}
	nilMooringID := uuid.Nil
	_, nilExclErr := svc.ValidatePlacement(ctx, tid, pt(-70.175, 42.045), spatial.ValidateOptions{ExcludeMooringID: &nilMooringID})
	feExcl, okExcl := errors.AsType[*spatial.FieldError](nilExclErr)
	if !okExcl || feExcl.Field != "excludeMooringId" {
		t.Fatalf("uuid.Nil excludeMooringId: got (%T, %v), want *FieldError{Field: excludeMooringId}", nilExclErr, nilExclErr)
	}
}
