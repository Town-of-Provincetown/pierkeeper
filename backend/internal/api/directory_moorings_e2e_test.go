package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMooringsDirectoryHelpersAndPreDBGuards(t *testing.T) {
	t.Parallel()
	s := &Server{}

	// 401 without identity before DB access.
	res, err := s.ListMooringsDirectory(context.Background(), ListMooringsDirectoryRequestObject{})
	if err != nil {
		t.Fatalf("unauthed ListMooringsDirectory err: %v", err)
	}
	if _, ok := res.(ListMooringsDirectory401Response); !ok {
		t.Fatalf("unauthed directory response = %T, want 401", res)
	}
	mapRes, err := s.ListMooringsDirectoryMap(context.Background(), ListMooringsDirectoryMapRequestObject{})
	if err != nil {
		t.Fatalf("unauthed ListMooringsDirectoryMap err: %v", err)
	}
	if _, ok := mapRes.(ListMooringsDirectoryMap401Response); !ok {
		t.Fatalf("unauthed map response = %T, want 401", mapRes)
	}

	// 403 for non-admin customer before DB access.
	tid := uuid.New()
	custCtx := tenancy.WithTenant(context.Background(), &tenancy.Tenant{ID: tid, Slug: "ptown"})
	custCtx = auth.WithIdentity(custCtx, &auth.Identity{
		IdentityID:   uuid.New(),
		MembershipID: uuid.New(),
		TenantID:     tid,
		Role:         "user",
	})
	res, err = s.ListMooringsDirectory(custCtx, ListMooringsDirectoryRequestObject{})
	if err != nil {
		t.Fatalf("boater ListMooringsDirectory err: %v", err)
	}
	if _, ok := res.(ListMooringsDirectory403Response); !ok {
		t.Fatalf("boater directory response = %T, want 403", res)
	}
	mapRes, err = s.ListMooringsDirectoryMap(custCtx, ListMooringsDirectoryMapRequestObject{})
	if err != nil {
		t.Fatalf("boater ListMooringsDirectoryMap err: %v", err)
	}
	if _, ok := mapRes.(ListMooringsDirectoryMap403Response); !ok {
		t.Fatalf("boater map response = %T, want 403", mapRes)
	}

	// 400 validation errors before DB access.
	adminCtx := tenancy.WithTenant(context.Background(), &tenancy.Tenant{ID: tid, Slug: "ptown"})
	adminCtx = auth.WithIdentity(adminCtx, &auth.Identity{
		IdentityID:   uuid.New(),
		MembershipID: uuid.New(),
		TenantID:     tid,
		Role:         "admin",
	})
	badField := "not-a-uuid"
	longUseClass := strings.Repeat("a", 121)
	badStatus := MooringTenureState("bogus")
	badPhys := MooringPhysicalState("bogus")
	badInsp := MooringsDirectoryInspectionState("bogus")
	badSort := "invalid_sort"
	badView := "unknown_view"

	for _, tc := range []struct {
		name  string
		req   ListMooringsDirectoryRequestObject
		field string
	}{
		{"field", ListMooringsDirectoryRequestObject{Params: ListMooringsDirectoryParams{Field: &badField}}, "field"},
		{"useClass", ListMooringsDirectoryRequestObject{Params: ListMooringsDirectoryParams{UseClass: &longUseClass}}, "useClass"},
		{"status", ListMooringsDirectoryRequestObject{Params: ListMooringsDirectoryParams{Status: &badStatus}}, "status"},
		{"physicalState", ListMooringsDirectoryRequestObject{Params: ListMooringsDirectoryParams{PhysicalState: &badPhys}}, "physicalState"},
		{"inspection", ListMooringsDirectoryRequestObject{Params: ListMooringsDirectoryParams{Inspection: &badInsp}}, "inspection"},
		{"sort", ListMooringsDirectoryRequestObject{Params: ListMooringsDirectoryParams{Sort: &badSort}}, "sort"},
		{"view", ListMooringsDirectoryRequestObject{Params: ListMooringsDirectoryParams{View: &badView}}, "view"},
	} {
		out, err := s.ListMooringsDirectory(adminCtx, tc.req)
		if err != nil {
			t.Fatalf("%s err: %v", tc.name, err)
		}
		badResp, ok := out.(ListMooringsDirectory400JSONResponse)
		if !ok {
			t.Fatalf("%s response = %T, want 400", tc.name, out)
		}
		if badResp.Field == nil || *badResp.Field != tc.field {
			t.Fatalf("%s error field = %v, want %q", tc.name, badResp.Field, tc.field)
		}
	}

	for _, capVal := range []int{0, -1, 2001} {
		c := capVal
		out, err := s.ListMooringsDirectoryMap(adminCtx, ListMooringsDirectoryMapRequestObject{
			Params: ListMooringsDirectoryMapParams{Cap: &c},
		})
		if err != nil {
			t.Fatalf("cap=%d err: %v", capVal, err)
		}
		badResp, ok := out.(ListMooringsDirectoryMap400JSONResponse)
		if !ok {
			t.Fatalf("cap=%d response = %T, want 400", capVal, out)
		}
		if badResp.Field == nil || *badResp.Field != "cap" {
			t.Fatalf("cap=%d error field = %v, want cap", capVal, badResp.Field)
		}
	}

	// Zero vs nil distinction helpers.
	zero := 0.0
	if got := resolveMooringDirectoryDepth(false, 0, nil); got != nil {
		t.Fatalf("resolveMooringDirectoryDepth(false, 0, nil) = %v, want nil", *got)
	}
	if got := resolveMooringDirectoryDepth(true, 0, &zero); got == nil || *got != 0 {
		t.Fatalf("resolveMooringDirectoryDepth(true, 0, &0) = %v, want 0", got)
	}
	if got := resolveMooringDirectoryDepth(false, 4.5, &zero); got == nil || *got != 0 {
		t.Fatalf("resolveMooringDirectoryDepth(false, _, &0) = %v, want 0", got)
	}
	if got := numericFloatPtr(pgtype.Numeric{Valid: false}); got != nil {
		t.Fatalf("numericFloatPtr(invalid) = %v, want nil", *got)
	}
	var zeroNum pgtype.Numeric
	_ = zeroNum.Scan("0.00")
	if got := numericFloatPtr(zeroNum); got == nil || *got != 0 {
		t.Fatalf("numericFloatPtr(0.00) = %v, want 0", got)
	}
	if got := hasFloatPtr(false, 5.0); got != nil {
		t.Fatalf("hasFloatPtr(false) = %v, want nil", *got)
	}
	if got := hasFloatPtr(true, 0.0); got == nil || *got != 0 {
		t.Fatalf("hasFloatPtr(true, 0) = %v, want 0", got)
	}
}

func TestMooringsDirectoryE2E(t *testing.T) {
	addr, superDSN, server, store, ptownID, glouID := setupTablePrefsEnv(t)
	server.spatial = spatial.NewService(store)
	ctx := context.Background()

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	// Seed admin & boater accounts in ptown and another user in glou.
	adminID := seedIdentityWithPassword(t, superPool, "mdir-admin@ptown.test", "Harbor Admin", false)
	holderAlphaID := seedIdentityWithPassword(t, superPool, "alpha-holder@ptown.test", "Alice Skipper", false)
	holderBravoID := seedIdentityWithPassword(t, superPool, "bravo-holder@ptown.test", "Bob Mariner", false)
	holderCharlieID := seedIdentityWithPassword(t, superPool, "charlie-holder@ptown.test", "Clara Captain", false)
	glouAdminID := seedIdentityWithPassword(t, superPool, "mdir-admin@glou.test", "Glou Admin", false)

	var holderAlphaMember, holderBravoMember, holderCharlieMember uuid.UUID
	if _, err := superPool.Exec(ctx,
		`INSERT INTO users (tenant_id, identity_id, role, status) VALUES ($1, $2, 'admin', 'active'), ($3, $4, 'admin', 'active')`,
		ptownID, adminID, glouID, glouAdminID,
	); err != nil {
		t.Fatalf("seed admins: %v", err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO users (tenant_id, identity_id, role, status) VALUES ($1, $2, 'user', 'active') RETURNING id`,
		ptownID, holderAlphaID,
	).Scan(&holderAlphaMember); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO users (tenant_id, identity_id, role, status) VALUES ($1, $2, 'user', 'active') RETURNING id`,
		ptownID, holderBravoID,
	).Scan(&holderBravoMember); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO users (tenant_id, identity_id, role, status) VALUES ($1, $2, 'user', 'active') RETURNING id`,
		ptownID, holderCharlieID,
	).Scan(&holderCharlieMember); err != nil {
		t.Fatal(err)
	}

	// Seed harbor settings (occupancy_only so public /map keeps holderEmail hidden) and mooring fields.
	if _, err := superPool.Exec(ctx,
		`INSERT INTO harbor_settings (tenant_id, ownership_visibility, mooring_inspection_interval_months, mooring_off_position_tolerance_m) VALUES ($1, 'occupancy_only', 12, 10.0)`,
		ptownID,
	); err != nil {
		t.Fatal(err)
	}
	var westFieldID, eastFieldID, glouFieldID uuid.UUID
	// West Field spans (-70.20..-70.18, 42.04..42.06)
	if err := superPool.QueryRow(ctx, `
		INSERT INTO mooring_fields (tenant_id, name, geom)
		VALUES ($1, 'West Basin', ST_GeomFromText('POLYGON((-70.20 42.04, -70.18 42.04, -70.18 42.06, -70.20 42.06, -70.20 42.04))', 4326))
		RETURNING id`, ptownID).Scan(&westFieldID); err != nil {
		t.Fatal(err)
	}
	// East Field spans (-70.17..-70.15, 42.04..42.06)
	if err := superPool.QueryRow(ctx, `
		INSERT INTO mooring_fields (tenant_id, name, geom)
		VALUES ($1, 'East Reach', ST_GeomFromText('POLYGON((-70.17 42.04, -70.15 42.04, -70.15 42.06, -70.17 42.06, -70.17 42.04))', 4326))
		RETURNING id`, ptownID).Scan(&eastFieldID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO mooring_fields (tenant_id, name, geom)
		VALUES ($1, 'Gloucester Cove', ST_GeomFromText('POLYGON((-70.68 42.60, -70.65 42.60, -70.65 42.62, -70.68 42.62, -70.68 42.60))', 4326))
		RETURNING id`, glouID).Scan(&glouFieldID); err != nil {
		t.Fatal(err)
	}
	_ = glouFieldID

	// Vessel types + vessels for assigned moorings.
	var vtPowerID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO vessel_types (tenant_id, name, slug) VALUES ($1, 'Powerboat', 'powerboat') RETURNING id`,
		ptownID,
	).Scan(&vtPowerID); err != nil {
		t.Fatal(err)
	}
	insertVessel := func(identID uuid.UUID, name string, loa float64) uuid.UUID {
		var vid uuid.UUID
		if err := superPool.QueryRow(ctx, `
			INSERT INTO vessels (origin_tenant_id, identity_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
			VALUES ($1, $2, $3, 'Powerboat', 'powerboat', $4, $5) RETURNING id`,
			ptownID, identID, vtPowerID, name, loa,
		).Scan(&vid); err != nil {
			t.Fatal(err)
		}
		if _, err := superPool.Exec(ctx,
			`INSERT INTO tenant_vessel_registrations (tenant_id, vessel_id) VALUES ($1, $2)`,
			ptownID, vid,
		); err != nil {
			t.Fatal(err)
		}
		return vid
	}
	vAlpha := insertVessel(holderAlphaID, "Sea Breeze", 28.0)
	vBravo := insertVessel(holderBravoID, "Harbor Star", 34.5)
	vCharlie := insertVessel(holderCharlieID, "Wave Crest", 22.0)

	// Permit type for assigned/expired permits.
	var glID, ptMooringID uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code, description) VALUES ($1, '4100', 'Moorings') RETURNING id`, ptownID).Scan(&glID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_types (tenant_id, gl_code_id, name, slug, price_cents, spatial_mode) VALUES ($1, $2, 'Mooring Permit', 'mooring-p', 5000, 'mooring') RETURNING id`,
		ptownID, glID,
	).Scan(&ptMooringID); err != nil {
		t.Fatal(err)
	}

	insertMooring := func(tid uuid.UUID, label string, lng, lat float64, status, physicalState string, useClass, season *string, measuredDepth, ratedCapacity *float64) uuid.UUID {
		var mid uuid.UUID
		if err := superPool.QueryRow(ctx, `
			INSERT INTO moorings (tenant_id, label, geom, reserved_radius_m, status, physical_state, use_class, season, measured_depth_m, rated_capacity_ft)
			VALUES ($1, $2, ST_SetSRID(ST_MakePoint($3, $4), 4326), 15.0, $5, $6, $7, $8, $9, $10)
			RETURNING id`,
			tid, label, lng, lat, status, physicalState, useClass, season, measuredDepth, ratedCapacity,
		).Scan(&mid); err != nil {
			t.Fatalf("insert mooring %s: %v", label, err)
		}
		return mid
	}

	appSeq := 2026000
	assignPermitAndTenure := func(mooringID, holderMemberID, vesselID uuid.UUID, permitNum, permitStatus string, openTenure bool) {
		appSeq++
		var appID, permitID uuid.UUID
		if err := superPool.QueryRow(ctx, `
			INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, vessel_id, status, mooring_id)
			VALUES ($1, $2, $3, $4, $5, 'granted', $6) RETURNING id`,
			ptownID, holderMemberID, ptMooringID, appSeq, vesselID, mooringID,
		).Scan(&appID); err != nil {
			t.Fatal(err)
		}
		if err := superPool.QueryRow(ctx, `
			INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id, permit_number, status, mooring_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id`,
			ptownID, ptMooringID, appID, holderMemberID, permitNum, permitStatus, mooringID,
		).Scan(&permitID); err != nil {
			t.Fatal(err)
		}
		if openTenure {
			if _, err := superPool.Exec(ctx, `
				INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, permit_id, vessel_id, recorded_at)
				VALUES ($1, $2, $3, $4, $5, now() - interval '60 days')`,
				ptownID, mooringID, holderMemberID, permitID, vesselID,
			); err != nil {
				t.Fatal(err)
			}
		} else {
			if _, err := superPool.Exec(ctx, `
				INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, permit_id, vessel_id, recorded_at, ended_recorded_at)
				VALUES ($1, $2, $3, $4, $5, now() - interval '400 days', now() - interval '30 days')`,
				ptownID, mooringID, holderMemberID, permitID, vesselID,
			); err != nil {
				t.Fatal(err)
			}
		}
	}

	insertInspection := func(tid, mooringID uuid.UUID, inspectedAt time.Time, result string) {
		if _, err := superPool.Exec(ctx, `
			INSERT INTO mooring_inspections (tenant_id, mooring_id, inspected_at, inspector_name, result, recorded_by_user_id)
			VALUES ($1, $2, $3, 'Chief Inspector', $4, NULL)`,
			tid, mooringID, inspectedAt, result,
		); err != nil {
			t.Fatal(err)
		}
	}

	insertPositionCheck := func(tid, mooringID uuid.UUID, lng, lat, distM float64, offPos bool, adoptedAt *time.Time) {
		if _, err := superPool.Exec(ctx, `
			INSERT INTO mooring_position_checks (tenant_id, mooring_id, observed_geom, observed_at, source, distance_m, tolerance_m, off_position, adopted_at)
			VALUES ($1, $2, ST_SetSRID(ST_MakePoint($3, $4), 4326), now() - interval '1 day', 'gps', $5, 10.0, $6, $7)`,
			tid, mooringID, lng, lat, distM, offPos, adoptedAt,
		); err != nil {
			t.Fatal(err)
		}
	}

	strPtr := func(s string) *string { return &s }
	f64Ptr := func(v float64) *float64 { return &v }
	now := time.Now().UTC()

	// Cross-tenant Gloucester secret mooring (must never appear in ptown).
	_ = insertMooring(glouID, "GL-99", -70.66, 42.61, "available", "set_in_service", strPtr("commercial"), strPtr("summer"), f64Ptr(5.5), f64Ptr(40.0))

	// 1) A-100%: assigned, West Basin, passed inspection (due in 6 months), off-position (unadopted), depth=0, rated=0.
	m1 := insertMooring(ptownID, "A-100%", -70.19, 42.05, "available", "set_in_service", strPtr("commercial"), strPtr("annual"), f64Ptr(0), f64Ptr(0))
	assignPermitAndTenure(m1, holderAlphaMember, vAlpha, "PRM-101", "active", true)
	insertInspection(ptownID, m1, now.AddDate(0, -6, 0), "pass")
	insertPositionCheck(ptownID, m1, -70.1903, 42.0502, 24.5, true, nil)

	// 2) B-200: assigned, West Basin, overdue inspection (14 months ago pass).
	m2 := insertMooring(ptownID, "B-200", -70.185, 42.05, "assigned", "set_in_service", strPtr("recreational"), strPtr("summer"), f64Ptr(6.2), f64Ptr(42.0))
	assignPermitAndTenure(m2, holderBravoMember, vBravo, "PRM-202", "active", true)
	insertInspection(ptownID, m2, now.AddDate(0, -14, 0), "pass")

	// 3) C-300: assigned, East Reach, needs_work inspection.
	m3 := insertMooring(ptownID, "C-300", -70.16, 42.05, "assigned", "out_of_water", strPtr("commercial"), nil, f64Ptr(4.1), f64Ptr(30.0))
	assignPermitAndTenure(m3, holderCharlieMember, vCharlie, "PRM-303", "active", true)
	insertInspection(ptownID, m3, now.AddDate(0, -2, 0), "needs_work")

	// 4) D-400: available tenure + damaged physical state (tenure != physicalState), outside fields, unknown useClass, failed inspection, off-position.
	m4 := insertMooring(ptownID, "D-400", -70.10, 42.02, "available", "damaged", nil, nil, f64Ptr(2.5), f64Ptr(20.0))
	insertInspection(ptownID, m4, now.AddDate(0, -1, 0), "fail")
	insertPositionCheck(ptownID, m4, -70.1004, 42.0203, 31.0, true, nil)

	// 5) E-500: available tenure + due inspection (within 30d, pass), East Reach.
	m5 := insertMooring(ptownID, "E-500", -70.155, 42.05, "available", "set_in_service", strPtr("recreational"), nil, f64Ptr(3.8), f64Ptr(28.0))
	insertInspection(ptownID, m5, now.AddDate(0, -11, -15), "pass")

	// 6) F-600: expired derived tenure (legacy 'assigned' + historical expired permit), outside fields, uninspected, null depth/capacity, ADOPTED off-position (NOT flagged offPosition).
	m6 := insertMooring(ptownID, "F-600", -70.12, 42.01, "assigned", "unknown", nil, nil, nil, nil)
	assignPermitAndTenure(m6, holderBravoMember, vBravo, "PRM-OLD", "expired", false)
	adoptedTime := now.Add(-2 * time.Hour)
	insertPositionCheck(ptownID, m6, -70.1202, 42.0102, 18.0, true, &adoptedTime)

	// 7..28) 22 padded available moorings in West Basin (Zulu 01..Zulu 22) -> uninspected -> total 28 in ptown.
	for i := 1; i <= 22; i++ {
		_ = insertMooring(
			ptownID,
			fmt.Sprintf("Zulu %02d", i),
			-70.195+float64(i)*0.0004,
			42.045,
			"available",
			"set_in_service",
			strPtr("recreational"),
			nil,
			f64Ptr(float64(3)+float64(i)*0.1),
			f64Ptr(float64(25+i)),
		)
	}

	// Expected counts in ptown:
	// all = 28
	// assigned = 3 (m1, m2, m3)
	// available = 24 (m4, m5, + 22 Zulus) (m6 derived_tenure is 'expired')
	// inspection_due = 26 (m1 passed not due, m5 due pass within cadence -> NOT due; m2 overdue + m3 needs_work + m4 failed + m6 uninspected + 22 uninspected Zulus = 26)
	// off_position = 2 (m1, m4; m6 was adopted)

	admin := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, admin, "mdir-admin@ptown.test")

	getDir := func(qs string) (int, MooringsDirectoryPage, ErrorResponse) {
		r := admin.do(http.MethodGet, "/api/v1/admin/moorings/directory"+qs, nil)
		defer r.Body.Close()
		var page MooringsDirectoryPage
		var errResp ErrorResponse
		if r.StatusCode == http.StatusOK {
			if err := json.NewDecoder(r.Body).Decode(&page); err != nil {
				t.Fatalf("decode directory page %q: %v", qs, err)
			}
		} else {
			_ = json.NewDecoder(r.Body).Decode(&errResp)
		}
		return r.StatusCode, page, errResp
	}

	getDirMap := func(qs string) (int, MooringsDirectoryMapResponse, ErrorResponse) {
		r := admin.do(http.MethodGet, "/api/v1/admin/moorings/directory/map"+qs, nil)
		defer r.Body.Close()
		var mp MooringsDirectoryMapResponse
		var errResp ErrorResponse
		if r.StatusCode == http.StatusOK {
			if err := json.NewDecoder(r.Body).Decode(&mp); err != nil {
				t.Fatalf("decode map %q: %v", qs, err)
			}
		} else {
			_ = json.NewDecoder(r.Body).Decode(&errResp)
		}
		return r.StatusCode, mp, errResp
	}

	// 1. Default paged list across >25 moorings (page 1 & page 2), view counts, and GL-99 exclusion.
	code, p1, _ := getDir("")
	if code != http.StatusOK {
		t.Fatalf("GET directory default status = %d", code)
	}
	if len(p1.Items) != 25 || p1.Meta.Total != 28 || p1.Meta.From != 1 || p1.Meta.To != 25 {
		t.Fatalf("page1 len=%d meta=%+v, want len=25 total=28 from=1 to=25", len(p1.Items), p1.Meta)
	}
	if p1.Meta.ViewCounts["all"] != 28 ||
		p1.Meta.ViewCounts["assigned"] != 3 ||
		p1.Meta.ViewCounts["available"] != 24 ||
		p1.Meta.ViewCounts["inspection_due"] != 26 ||
		p1.Meta.ViewCounts["off_position"] != 2 {
		t.Fatalf("unexpected viewCounts: %+v", p1.Meta.ViewCounts)
	}
	if len(p1.UseClasses) != 2 || p1.UseClasses[0] != "commercial" || p1.UseClasses[1] != "recreational" {
		t.Fatalf("unexpected useClasses = %v, want [commercial recreational]", p1.UseClasses)
	}

	// Zero vs NULL verification on m1 ("A-100%") and m6 ("F-600").
	if p1.Items[0].Id != m1 {
		t.Fatalf("first sorted mooring = %s (%s), want A-100%%", p1.Items[0].Label, p1.Items[0].Id)
	}
	if p1.Items[0].DepthMllwM == nil || *p1.Items[0].DepthMllwM != 0 {
		t.Fatalf("m1 DepthMllwM = %v, want 0 (non-nil)", p1.Items[0].DepthMllwM)
	}
	if p1.Items[0].RatedCapacityFt == nil || *p1.Items[0].RatedCapacityFt != 0 {
		t.Fatalf("m1 RatedCapacityFt = %v, want 0 (non-nil)", p1.Items[0].RatedCapacityFt)
	}
	if p1.Items[0].HolderEmail == nil || *p1.Items[0].HolderEmail != "alpha-holder@ptown.test" {
		t.Fatalf("m1 HolderEmail = %v, want alpha-holder@ptown.test", p1.Items[0].HolderEmail)
	}

	seenIDs := make(map[uuid.UUID]bool, 28)
	for _, it := range p1.Items {
		if it.Label == "GL-99" {
			t.Fatal("cross-tenant GL-99 leaked into ptown")
		}
		if it.Id == m6 {
			if it.Tenure != MooringTenureStateExpired || it.PhysicalState != MooringPhysicalStateUnknown {
				t.Fatalf("m6 tenure/physical = %s/%s, want expired/unknown", it.Tenure, it.PhysicalState)
			}
			if it.DepthMllwM != nil || it.RatedCapacityFt != nil {
				t.Fatalf("m6 unset depth/rated = %v/%v, want nil/nil", it.DepthMllwM, it.RatedCapacityFt)
			}
			if it.OffPosition {
				t.Fatal("m6 adopted position check must not mark offPosition")
			}
		}
		seenIDs[it.Id] = true
	}

	code, p2, _ := getDir("?page=2")
	if code != http.StatusOK {
		t.Fatalf("GET directory page 2 status = %d", code)
	}
	if len(p2.Items) != 3 || p2.Meta.From != 26 || p2.Meta.To != 28 {
		t.Fatalf("page2 len=%d meta=%+v, want len=3 from=26 to=28", len(p2.Items), p2.Meta)
	}
	for _, it := range p2.Items {
		if seenIDs[it.Id] {
			t.Fatalf("duplicate mooring %s across pages 1 and 2", it.Label)
		}
		seenIDs[it.Id] = true
	}

	// 2. Views + sorting + search escaping + filters.
	code, assignedPage, _ := getDir("?view=assigned&sort=holder&dir=desc")
	if code != http.StatusOK || len(assignedPage.Items) != 3 {
		t.Fatalf("assigned view = %d len=%d", code, len(assignedPage.Items))
	}
	if assignedPage.Items[0].Id != m3 || assignedPage.Items[1].Id != m2 || assignedPage.Items[2].Id != m1 {
		t.Fatalf("sort holder desc = [%s, %s, %s], want [C-300, B-200, A-100%%]",
			assignedPage.Items[0].Label, assignedPage.Items[1].Label, assignedPage.Items[2].Label)
	}

	// Sort by ratedCapacity desc puts Zulu 22 (47 ft) first.
	code, capDesc, _ := getDir("?sort=ratedCapacity&dir=desc&pageSize=5")
	if code != http.StatusOK || capDesc.Items[0].Label != "Zulu 22" {
		t.Fatalf("sort ratedCapacity desc first = %v", capDesc.Items[0].Label)
	}

	// Sort by depth asc puts m1 (0m) first, m4 (2.5m) second.
	code, depthAsc, _ := getDir("?sort=depth&dir=asc&pageSize=5")
	if code != http.StatusOK || depthAsc.Items[0].Id != m1 || depthAsc.Items[1].Id != m4 {
		t.Fatalf("sort depth asc = [%s, %s], want [A-100%%, D-400]", depthAsc.Items[0].Label, depthAsc.Items[1].Label)
	}

	// Sort by vessel asc across assigned moorings (Harbor Star < Sea Breeze < Wave Crest).
	code, vesselAsc, _ := getDir("?view=assigned&sort=vessel&dir=asc")
	if code != http.StatusOK || vesselAsc.Items[0].Id != m2 || vesselAsc.Items[1].Id != m1 || vesselAsc.Items[2].Id != m3 {
		t.Fatalf("sort vessel asc = [%s, %s, %s], want [B-200, A-100%%, C-300]",
			vesselAsc.Items[0].Label, vesselAsc.Items[1].Label, vesselAsc.Items[2].Label)
	}

	// Sort by nextInspection asc across inspected moorings (m2 overdue < m3 recent < m5 due soon < m1 later? Wait: let's check inspectedAt + 12mo):
	// m2: -14m + 12m = -2m; m5: -11m15d + 12m = +15d; m1: -6m + 12m = +6m; m3: -2m + 12m = +10m.
	code, inspAsc, _ := getDir("?sort=nextInspection&dir=asc&pageSize=5")
	if code != http.StatusOK || inspAsc.Items[0].Id != m2 || inspAsc.Items[1].Id != m5 || inspAsc.Items[2].Id != m1 || inspAsc.Items[3].Id != m3 {
		t.Fatalf("sort nextInspection asc = [%s, %s, %s, %s], want [B-200, E-500, A-100%%, C-300]",
			inspAsc.Items[0].Label, inspAsc.Items[1].Label, inspAsc.Items[2].Label, inspAsc.Items[3].Label)
	}

	// Wildcard '%' in query escapes safely so ONLY "A-100%" matches.
	code, qEscaped, _ := getDir("?q=100%25")
	if code != http.StatusOK || len(qEscaped.Items) != 1 || qEscaped.Items[0].Id != m1 {
		t.Fatalf("q=100%% matched %d items, want 1 (A-100%%)", len(qEscaped.Items))
	}

	// Field=outside filter returns m4 and m6.
	code, outsidePage, _ := getDir("?field=outside")
	if code != http.StatusOK || len(outsidePage.Items) != 2 {
		t.Fatalf("field=outside matched %d items, want 2", len(outsidePage.Items))
	}

	// Field=eastFieldID + inspection=due returns m5 only.
	code, eastDue, _ := getDir("?field=" + eastFieldID.String() + "&inspection=due")
	if code != http.StatusOK || len(eastDue.Items) != 1 || eastDue.Items[0].Id != m5 {
		t.Fatalf("field=East&inspection=due matched %+v, want [E-500]", eastDue.Items)
	}

	// Separation of tenure status and physical state: available + damaged = m4.
	code, availDamaged, _ := getDir("?status=available&physicalState=damaged&useClass=unknown")
	if code != http.StatusOK || len(availDamaged.Items) != 1 || availDamaged.Items[0].Id != m4 {
		t.Fatalf("status=available&physicalState=damaged&useClass=unknown matched %d items, want m4", len(availDamaged.Items))
	}

	// 3. List / Map filter parity + explicit cap/truncation.
	filterQS := "?view=off_position&useClass=commercial"
	code, listOff, _ := getDir(filterQS)
	if code != http.StatusOK || len(listOff.Items) != 1 || listOff.Items[0].Id != m1 {
		t.Fatalf("list %s got %d items, want m1", filterQS, len(listOff.Items))
	}
	code, mapOff, _ := getDirMap(filterQS)
	if code != http.StatusOK || mapOff.Type != FeatureCollection || mapOff.Total != 1 || mapOff.Truncated || len(mapOff.Features) != 1 {
		t.Fatalf("map %s got total=%d truncated=%v features=%d", filterQS, mapOff.Total, mapOff.Truncated, len(mapOff.Features))
	}
	props, _ := mapOff.Features[0]["properties"].(map[string]any)
	if props["id"] != m1.String() || props["status"] != "assigned" || props["physicalState"] != "set_in_service" || props["ownerEmail"] != "alpha-holder@ptown.test" {
		t.Fatalf("map feature properties mismatch: %+v", props)
	}

	// Cap truncation verification across all 28 moorings.
	code, mapCapped, _ := getDirMap("?cap=2")
	if code != http.StatusOK || !mapCapped.Truncated || mapCapped.Cap != 2 || mapCapped.Total != 28 || len(mapCapped.Features) != 2 {
		t.Fatalf("map cap=2 got cap=%d total=%d truncated=%v len=%d", mapCapped.Cap, mapCapped.Total, mapCapped.Truncated, len(mapCapped.Features))
	}

	// 4. Unpaged /admin/moorings and public /map stay intact and hide private holder email.
	rAdminMoorings := admin.do(http.MethodGet, "/api/v1/admin/moorings", nil)
	var legacyMoorings []Mooring
	if err := json.NewDecoder(rAdminMoorings.Body).Decode(&legacyMoorings); err != nil {
		t.Fatalf("decode /admin/moorings: %v", err)
	}
	_ = rAdminMoorings.Body.Close()
	if rAdminMoorings.StatusCode != http.StatusOK || len(legacyMoorings) != 28 {
		t.Fatalf("unpaged /admin/moorings status=%d len=%d, want 200 and 28", rAdminMoorings.StatusCode, len(legacyMoorings))
	}

	anon := newPrefTestClient(t, addr, "ptown")
	rPubMap := anon.do(http.MethodGet, "/api/v1/map", nil)
	var pubBody map[string]any
	if err := json.NewDecoder(rPubMap.Body).Decode(&pubBody); err != nil {
		t.Fatalf("decode public /map: %v", err)
	}
	_ = rPubMap.Body.Close()
	if rPubMap.StatusCode != http.StatusOK {
		t.Fatalf("public /map status=%d", rPubMap.StatusCode)
	}
	pubJSON, _ := json.Marshal(pubBody)
	if strings.Contains(string(pubJSON), "alpha-holder@ptown.test") || strings.Contains(string(pubJSON), "GL-99") {
		t.Fatal("public /map leaked private holderEmail or foreign GL-99")
	}

	// 5. Cross-tenant isolation for glou admin (must see only GL-99, never ptown moorings).
	glouAdmin := newPrefTestClient(t, addr, "glou")
	loginPrefClient(t, glouAdmin, "mdir-admin@glou.test")
	rGlou := glouAdmin.do(http.MethodGet, "/api/v1/admin/moorings/directory", nil)
	var glouPage MooringsDirectoryPage
	if err := json.NewDecoder(rGlou.Body).Decode(&glouPage); err != nil {
		t.Fatal(err)
	}
	_ = rGlou.Body.Close()
	if rGlou.StatusCode != http.StatusOK || len(glouPage.Items) != 1 || glouPage.Items[0].Label != "GL-99" {
		t.Fatalf("glou directory = status %d len %d, want 1 (GL-99)", rGlou.StatusCode, len(glouPage.Items))
	}

	// 6. Table preferences PUT/GET round-trip for "moorings".
	rPut := admin.do(http.MethodPut, "/api/v1/admin/table-preferences/moorings", map[string]any{
		"schemaVersion": 1,
		"columns": map[string]any{
			"order":  []string{"mooring", "status", "holder", "vessel", "useClass", "nextInspection", "depth", "ratedCapacity", "anchor"},
			"hidden": []string{"anchor"},
		},
		"density":    "compact",
		"activeView": "off_position",
	})
	var putPref TablePreferenceRecord
	if err := json.NewDecoder(rPut.Body).Decode(&putPref); err != nil {
		_ = rPut.Body.Close()
		t.Fatal(err)
	}
	_ = rPut.Body.Close()
	if rPut.StatusCode != http.StatusOK || putPref.ListKey != "moorings" || putPref.Density != Compact {
		t.Fatalf("PUT table-preferences/moorings = status %d body=%+v", rPut.StatusCode, putPref)
	}
	rGetPref := admin.do(http.MethodGet, "/api/v1/admin/table-preferences", nil)
	var prefList TablePreferencesList
	if err := json.NewDecoder(rGetPref.Body).Decode(&prefList); err != nil {
		_ = rGetPref.Body.Close()
		t.Fatal(err)
	}
	_ = rGetPref.Body.Close()
	if rGetPref.StatusCode != http.StatusOK || len(prefList.Items) != 1 || prefList.Items[0].ListKey != "moorings" || prefList.Items[0].Density != Compact || prefList.Items[0].ActiveView == nil || *prefList.Items[0].ActiveView != "off_position" {
		t.Fatalf("GET table-preferences = status %d body=%+v", rGetPref.StatusCode, prefList)
	}
}
