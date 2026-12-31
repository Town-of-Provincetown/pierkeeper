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
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

func TestVesselsDirectoryHelpersAndPreDBGuards(t *testing.T) {
	t.Parallel()
	s := &Server{}

	// 401 without identity, before touching DB.
	res, err := s.ListVesselsDirectory(context.Background(), ListVesselsDirectoryRequestObject{})
	if err != nil {
		t.Fatalf("unauthed ListVesselsDirectory err: %v", err)
	}
	if _, ok := res.(ListVesselsDirectory401Response); !ok {
		t.Fatalf("unauthed response = %T, want 401", res)
	}

	// 403 for non-admin customer, before touching DB.
	custCtx := tenancy.WithTenant(context.Background(), &tenancy.Tenant{ID: uuid.New(), Slug: "ptown"})
	custCtx = auth.WithIdentity(custCtx, &auth.Identity{
		IdentityID:   uuid.New(),
		MembershipID: uuid.New(),
		TenantID:     uuid.New(),
		Role:         "user",
	})
	res, err = s.ListVesselsDirectory(custCtx, ListVesselsDirectoryRequestObject{})
	if err != nil {
		t.Fatalf("non-admin ListVesselsDirectory err: %v", err)
	}
	if _, ok := res.(ListVesselsDirectory403Response); !ok {
		t.Fatalf("non-admin response = %T, want 403", res)
	}

	// 400 validation errors for bad query parameters before any DB access.
	tid := uuid.New()
	adminCtx := tenancy.WithTenant(context.Background(), &tenancy.Tenant{ID: tid, Slug: "ptown"})
	adminCtx = auth.WithIdentity(adminCtx, &auth.Identity{
		IdentityID:   uuid.New(),
		MembershipID: uuid.New(),
		TenantID:     tid,
		Role:         "admin",
	})
	badIns := ListVesselsDirectoryParamsInsurance("bogus")
	badLoc := ListVesselsDirectoryParamsLocation("elsewhere")
	badComm := ListVesselsDirectoryParamsCommercial("maybe")
	badSort := "invalid_sort"
	for _, tc := range []struct {
		name  string
		req   ListVesselsDirectoryRequestObject
		field string
	}{
		{"insurance", ListVesselsDirectoryRequestObject{Params: ListVesselsDirectoryParams{Insurance: &badIns}}, "insurance"},
		{"location", ListVesselsDirectoryRequestObject{Params: ListVesselsDirectoryParams{Location: &badLoc}}, "location"},
		{"commercial", ListVesselsDirectoryRequestObject{Params: ListVesselsDirectoryParams{Commercial: &badComm}}, "commercial"},
		{"sort", ListVesselsDirectoryRequestObject{Params: ListVesselsDirectoryParams{Sort: &badSort}}, "sort"},
	} {
		out, err := s.ListVesselsDirectory(adminCtx, tc.req)
		if err != nil {
			t.Fatalf("%s err: %v", tc.name, err)
		}
		badResp, ok := out.(ListVesselsDirectory400JSONResponse)
		if !ok {
			t.Fatalf("%s response = %T, want 400", tc.name, out)
		}
		if badResp.Field == nil || *badResp.Field != tc.field {
			t.Fatalf("%s error field = %v, want %q", tc.name, badResp.Field, tc.field)
		}
	}

	// Helper null vs 0 distinction.
	if got := nullableFloat64(nil); got != nil {
		t.Fatalf("nullableFloat64(nil) = %v, want nil", *got)
	}
	if got := nullableFloat64(float64(0)); got == nil || *got != 0 {
		t.Fatalf("nullableFloat64(0) = %v, want 0", got)
	}
	if got := optStringPtr(""); got != nil {
		t.Fatalf("optStringPtr(\"\") = %v, want nil", *got)
	}
	if got := optUUIDPtr(pgtype.UUID{}); got != nil {
		t.Fatalf("optUUIDPtr(invalid) = %v, want nil", *got)
	}
	if got := optTSToPtr(pgtype.Timestamptz{}); got != nil {
		t.Fatalf("optTSToPtr(invalid) = %v, want nil", *got)
	}
}

func TestVesselsDirectoryE2E(t *testing.T) {
	addr, superDSN, server, store, ptownID, glouID := setupTablePrefsEnv(t)
	server.vessels = vessels.NewService(store)
	ctx := context.Background()

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	// Seed admin & boater accounts in ptown, plus an out-of-town identity in glou only.
	adminID := seedIdentityWithPassword(t, superPool, "vdir-admin@ptown.test", "Harbor Admin", false)
	boaterID := seedIdentityWithPassword(t, superPool, "vdir-boater@ptown.test", "Sam Boater", false)
	otherOwnerID := seedIdentityWithPassword(t, superPool, "vdir-visitor@glou.test", "Visitor Owner", false)
	if _, err := superPool.Exec(ctx,
		`INSERT INTO users (tenant_id, identity_id, role, status) VALUES ($1, $2, 'admin', 'active'), ($1, $3, 'user', 'active'), ($4, $5, 'user', 'active')`,
		ptownID, adminID, boaterID, glouID, otherOwnerID,
	); err != nil {
		t.Fatalf("seed users: %v", err)
	}
	var boaterMemberID uuid.UUID
	if err := superPool.QueryRow(ctx, `SELECT id FROM users WHERE tenant_id = $1 AND identity_id = $2`, ptownID, boaterID).Scan(&boaterMemberID); err != nil {
		t.Fatalf("fetch boater member id: %v", err)
	}

	// Seed vessel types in ptown (required_if_commercial vs required) and glou.
	var vtPowerID, vtKayakID, vtCommercialOnlyID, vtGlouID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO vessel_types (tenant_id, name, slug, insurance_show, insurance_required) VALUES ($1, 'Powerboat', 'powerboat', 'always', 'required') RETURNING id`,
		ptownID,
	).Scan(&vtPowerID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO vessel_types (tenant_id, name, slug, insurance_show, insurance_required) VALUES ($1, 'Kayak', 'kayak', 'never', 'optional') RETURNING id`,
		ptownID,
	).Scan(&vtKayakID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO vessel_types (tenant_id, name, slug, insurance_show, insurance_required) VALUES ($1, 'Charter', 'charter', 'commercial', 'required_if_commercial') RETURNING id`,
		ptownID,
	).Scan(&vtCommercialOnlyID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO vessel_types (tenant_id, name, slug, insurance_show, insurance_required) VALUES ($1, 'Skiff', 'skiff', 'always', 'required') RETURNING id`,
		glouID,
	).Scan(&vtGlouID); err != nil {
		t.Fatal(err)
	}

	// Seed policies covering valid, expiring (within 30d), and expired.
	today := time.Now().UTC().Truncate(24 * time.Hour)
	seedPolicy := func(identID uuid.UUID, insured string, expiry time.Time) uuid.UUID {
		var pid uuid.UUID
		if err := superPool.QueryRow(ctx,
			`INSERT INTO insurance_policies (identity_id, insured_name, provider, policy_number, expiry_date) VALUES ($1, $2, 'HarborIns', 'POL-1', $3) RETURNING id`,
			identID, insured, expiry,
		).Scan(&pid); err != nil {
			t.Fatal(err)
		}
		return pid
	}
	validPolicyID := seedPolicy(boaterID, "Sam Valid", today.AddDate(0, 6, 0))
	expiringPolicyID := seedPolicy(boaterID, "Sam Expiring", today.AddDate(0, 0, 10))
	expiredPolicyID := seedPolicy(boaterID, "Sam Expired", today.AddDate(0, 0, -5))
	visitorPolicyID := seedPolicy(otherOwnerID, "Visitor Valid", today.AddDate(0, 4, 0))

	insertVessel := func(originTid uuid.UUID, identID *uuid.UUID, vtID uuid.UUID, typeName, name string, loa float64, commercial bool, policyID *uuid.UUID, fv map[string]any, removed bool) uuid.UUID {
		b, _ := json.Marshal(fv)
		var rem any
		if removed {
			rem = time.Now().UTC()
		}
		var vid uuid.UUID
		if err := superPool.QueryRow(ctx, `
			INSERT INTO vessels (origin_tenant_id, identity_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft, commercial, insurance_policy_id, field_values, removed_at)
			VALUES ($1, $2, $3, $4, lower($4), $5, $6, $7, $8, $9, $10) RETURNING id`,
			originTid, identID, vtID, typeName, name, loa, commercial, policyID, b, rem,
		).Scan(&vid); err != nil {
			t.Fatalf("insert vessel %s: %v", name, err)
		}
		return vid
	}
	registerInTenant := func(tid, vid uuid.UUID) {
		if _, err := superPool.Exec(ctx, `INSERT INTO tenant_vessel_registrations (tenant_id, vessel_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, tid, vid); err != nil {
			t.Fatalf("register vessel %s: %v", vid, err)
		}
	}

	// Seed 28 vessels used in ptown (and 1 glou-only vessel owned by boaterID that must never leak).
	glouOnlyID := insertVessel(glouID, &boaterID, vtGlouID, "Skiff", "Gloucester Secret", 18, false, nil, map[string]any{"registration_number": "GL-999"}, false)
	registerInTenant(glouID, glouOnlyID)

	// 1) Valid insurance + mooring permit via application + draft = 0 (must stay 0, distinct from nil).
	vMooringValid := insertVessel(ptownID, &boaterID, vtPowerID, "Powerboat", "Alpha Wave", 28.5, true, &validPolicyID, map[string]any{
		"registration_number": "MA-100%",
		"town_permit_number":  "TP-01",
		"hull_id":             "HIN1001",
		"draft_ft":            0,
		"make":                "Boston Whaler",
		"model":               "Montauk",
	}, false)
	registerInTenant(ptownID, vMooringValid)

	// 2) Expiring insurance + extra vessel approved on mooring permit via permit_vessels (#171).
	vExtraPv := insertVessel(ptownID, &boaterID, vtPowerID, "Powerboat", "Bravo Tender", 16.0, false, &expiringPolicyID, map[string]any{
		"registration_number":  "MA-2002",
		"documentation_number": "1234567",
		"serial_number":        "SN-2002",
		"draft_ft":             2.5,
		"make":                 "Grady-White",
	}, false)

	// 3) Expired insurance + active inventory slip location.
	vSlipExpired := insertVessel(ptownID, &boaterID, vtCommercialOnlyID, "Charter", "Charlie Charter", 34.0, true, &expiredPolicyID, map[string]any{
		"registration_number": "MA-3003",
		"hull_id":             "HIN_CHARTER",
		"draft_ft":            4.2,
	}, false)
	registerInTenant(ptownID, vSlipExpired)

	// 4) Out-of-town visitor owner (no users row in ptown -> ownerMemberId must be nil) + required_if_commercial=false -> not_needed.
	vVisitor := insertVessel(glouID, &otherOwnerID, vtCommercialOnlyID, "Charter", "Delta Visitor", 22.0, false, nil, map[string]any{
		"registration_number": "MA-4004",
	}, false)
	registerInTenant(ptownID, vVisitor)

	// 5) Owner unknown (identity_id IS NULL) + required -> missing insurance.
	vUnknownOwner := insertVessel(ptownID, nil, vtPowerID, "Powerboat", "Echo Unclaimed", 19.0, false, nil, map[string]any{}, false)
	registerInTenant(ptownID, vUnknownOwner)

	// 6) Removed vessel with missing insurance (must appear in "all" & "removed", NOT in "insurance_needed").
	vRemovedMissing := insertVessel(ptownID, &boaterID, vtPowerID, "Powerboat", "Foxtrot Retired", 21.0, false, nil, map[string]any{"hull_id": "HIN_GONE"}, true)
	registerInTenant(ptownID, vRemovedMissing)

	// 7) Kayak (optional, no policy -> not_needed), plus visitor valid boat, plus 20 more padded vessels -> 28 total in ptown.
	vKayakNotNeeded := insertVessel(ptownID, &boaterID, vtKayakID, "Kayak", "Golf Paddle", 11.0, false, nil, map[string]any{}, false)
	registerInTenant(ptownID, vKayakNotNeeded)

	vVisitorValid := insertVessel(glouID, &otherOwnerID, vtPowerID, "Powerboat", "Hotel Guest", 26.0, false, &visitorPolicyID, map[string]any{}, false)
	registerInTenant(ptownID, vVisitorValid)

	for i := 1; i <= 20; i++ {
		id := insertVessel(ptownID, &boaterID, vtPowerID, "Powerboat", fmt.Sprintf("Zulu Fleet %02d", i), float64(20+i), false, &validPolicyID, map[string]any{}, false)
		registerInTenant(ptownID, id)
	}

	// Seed permits/mooring/inventory locations for vMooringValid, vExtraPv, and vSlipExpired.
	var glID uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code, description) VALUES ($1, '4000', 'Moorings') RETURNING id`, ptownID).Scan(&glID); err != nil {
		t.Fatal(err)
	}
	var ptMooringID, ptSlipID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_types (tenant_id, gl_code_id, name, slug, price_cents, spatial_mode) VALUES ($1, $2, 'Mooring Permit', 'mooring-p', 5000, 'mooring') RETURNING id`,
		ptownID, glID,
	).Scan(&ptMooringID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_types (tenant_id, gl_code_id, name, slug, price_cents, spatial_mode) VALUES ($1, $2, 'Slip Permit', 'slip-p', 5000, 'inventory') RETURNING id`,
		ptownID, glID,
	).Scan(&ptSlipID); err != nil {
		t.Fatal(err)
	}
	var mooringID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO moorings (tenant_id, label, geom) VALUES ($1, 'M-14', ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326)) RETURNING id`,
		ptownID,
	).Scan(&mooringID); err != nil {
		t.Fatal(err)
	}
	rootID := uuid.New()
	unitID := uuid.New()
	if _, err := superPool.Exec(ctx,
		`INSERT INTO inventory_nodes (id, tenant_id, root_id, parent_id, kind, name, code, path) VALUES ($1::uuid, $2, $1::uuid, NULL, 'group', 'MacMillan Pier', '', ARRAY[$1::uuid]), ($3::uuid, $2, $1::uuid, $1::uuid, 'unit', 'Slip 4', 'S4', ARRAY[$1::uuid, $3::uuid])`,
		rootID, ptownID, unitID,
	); err != nil {
		t.Fatal(err)
	}
	var appMooringID, appSlipID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, vessel_id, mooring_id) VALUES ($1, $2, $3, 2026001, 'granted', $4, $5) RETURNING id`,
		ptownID, boaterMemberID, ptMooringID, vMooringValid, mooringID,
	).Scan(&appMooringID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, vessel_id, inventory_unit_id) VALUES ($1, $2, $3, 2026002, 'granted', $4, $5) RETURNING id`,
		ptownID, boaterMemberID, ptSlipID, vSlipExpired, unitID,
	).Scan(&appSlipID); err != nil {
		t.Fatal(err)
	}
	var pmMooringID, pmSlipID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id, permit_number, status, mooring_id) VALUES ($1, $2, $3, $4, 'P-M14', 'active', $5) RETURNING id`,
		ptownID, ptMooringID, appMooringID, boaterMemberID, mooringID,
	).Scan(&pmMooringID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id, permit_number, status, inventory_unit_id) VALUES ($1, $2, $3, $4, 'P-S4', 'active', $5) RETURNING id`,
		ptownID, ptSlipID, appSlipID, boaterMemberID, unitID,
	).Scan(&pmSlipID); err != nil {
		t.Fatal(err)
	}
	// Link Bravo Tender to pmMooringID via approved permit_vessels (without tenant_vessel_registrations row!).
	if _, err := superPool.Exec(ctx,
		`INSERT INTO permit_vessels (tenant_id, permit_id, vessel_id, status, is_primary) VALUES ($1, $2, $3, 'approved', false)`,
		ptownID, pmMooringID, vExtraPv,
	); err != nil {
		t.Fatal(err)
	}

	// 1. Auth checks: 401 unauthenticated, 403 boater.
	anon := newPrefTestClient(t, addr, "ptown")
	if r := anon.do(http.MethodGet, "/api/v1/admin/vessels/directory", nil); r.StatusCode != http.StatusUnauthorized {
		_ = r.Body.Close()
		t.Fatalf("anon directory status = %d, want 401", r.StatusCode)
	} else {
		_ = r.Body.Close()
	}

	boater := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, boater, "vdir-boater@ptown.test")
	if r := boater.do(http.MethodGet, "/api/v1/admin/vessels/directory", nil); r.StatusCode != http.StatusForbidden {
		_ = r.Body.Close()
		t.Fatalf("boater directory status = %d, want 403", r.StatusCode)
	} else {
		_ = r.Body.Close()
	}

	admin := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, admin, "vdir-admin@ptown.test")

	getDir := func(qs string) (int, VesselsDirectoryPage, ErrorResponse) {
		r := admin.do(http.MethodGet, "/api/v1/admin/vessels/directory"+qs, nil)
		defer r.Body.Close()
		var page VesselsDirectoryPage
		var errResp ErrorResponse
		if r.StatusCode == http.StatusOK {
			if err := json.NewDecoder(r.Body).Decode(&page); err != nil {
				t.Fatalf("decode page: %v", err)
			}
		} else {
			_ = json.NewDecoder(r.Body).Decode(&errResp)
		}
		return r.StatusCode, page, errResp
	}

	// 2. 400 validation errors (including malformed UUID type & unknown enums).
	for _, tc := range []struct {
		qs    string
		field string
	}{
		{"?type=not-a-uuid", "type"},
		{"?insurance=bad", "insurance"},
		{"?location=somewhere", "location"},
		{"?commercial=nope", "commercial"},
		{"?sort=bogus", "sort"},
		{"?dir=sideways", "dir"},
		{"?view=secret", "view"},
		{"?page=0", "page"},
		{"?pageSize=101", "pageSize"},
	} {
		code, _, errResp := getDir(tc.qs)
		if code != http.StatusBadRequest {
			t.Fatalf("GET %s status = %d, want 400", tc.qs, code)
		}
		if errResp.Field == nil || *errResp.Field != tc.field {
			t.Fatalf("GET %s error field = %v, want %q", tc.qs, errResp.Field, tc.field)
		}
	}

	// 3. >25 vessels, paging, viewCounts, isolation, unknown owner, out-of-town owner, locations, draft 0.
	code, p1, _ := getDir("")
	if code != http.StatusOK || len(p1.Items) != 25 || p1.Meta.Total != 28 || p1.Meta.From != 1 || p1.Meta.To != 25 {
		t.Fatalf("page 1 = code %d len=%d meta=%+v", code, len(p1.Items), p1.Meta)
	}
	wantCounts := map[string]int{"all": 28, "on_location": 3, "insurance_needed": 2, "removed": 1}
	for k, want := range wantCounts {
		if p1.Meta.ViewCounts[k] != want {
			t.Fatalf("viewCounts[%q] = %d, want %d", k, p1.Meta.ViewCounts[k], want)
		}
	}

	code, p2, _ := getDir("?page=2")
	if code != http.StatusOK || len(p2.Items) != 3 || p2.Meta.From != 26 || p2.Meta.To != 28 {
		t.Fatalf("page 2 = code %d len=%d meta=%+v", code, len(p2.Items), p2.Meta)
	}

	byID := map[openapi_types.UUID]VesselsDirectoryItem{}
	for _, it := range append(p1.Items, p2.Items...) {
		if it.Id == glouOnlyID || strings.Contains(it.Name, "Gloucester") {
			t.Fatalf("leaked foreign glou-only vessel %q into ptown directory", it.Name)
		}
		byID[it.Id] = it
	}

	mv := byID[vMooringValid]
	if mv.DraftFt == nil || *mv.DraftFt != 0 {
		t.Fatalf("Alpha Wave DraftFt = %v, want *0", mv.DraftFt)
	}
	if mv.MakeModel == nil || *mv.MakeModel != "Boston Whaler Montauk" {
		t.Fatalf("Alpha Wave MakeModel = %v, want Boston Whaler Montauk", mv.MakeModel)
	}
	if mv.InsuranceStatus != VesselsDirectoryInsuranceStatusValid || len(mv.Locations) != 1 || mv.Locations[0].Href != "/console/moorings/"+mooringID.String() {
		t.Fatalf("Alpha Wave status/loc unexpected: status=%s locs=%+v", mv.InsuranceStatus, mv.Locations)
	}
	extra := byID[vExtraPv]
	if extra.InsuranceStatus != VesselsDirectoryInsuranceStatusExpiring || len(extra.Locations) != 1 || extra.Locations[0].Label != "M-14" {
		t.Fatalf("Bravo Tender (permit_vessels) unexpected: status=%s locs=%+v", extra.InsuranceStatus, extra.Locations)
	}
	slip := byID[vSlipExpired]
	if slip.InsuranceStatus != VesselsDirectoryInsuranceStatusExpired || len(slip.Locations) != 1 || !strings.HasPrefix(slip.Locations[0].Href, "/console/permits/P-S4") {
		t.Fatalf("Charlie Charter slip unexpected: status=%s locs=%+v", slip.InsuranceStatus, slip.Locations)
	}
	vis := byID[vVisitor]
	if vis.OwnerMemberId != nil || vis.OwnerName == nil || *vis.OwnerName != "Visitor Owner" || vis.InsuranceStatus != VesselsDirectoryInsuranceStatusNotNeeded {
		t.Fatalf("Delta Visitor unexpected: %+v", vis)
	}
	unk := byID[vUnknownOwner]
	if unk.OwnerMemberId != nil || unk.OwnerName != nil || unk.OwnerEmail != "" || unk.InsuranceStatus != VesselsDirectoryInsuranceStatusMissing {
		t.Fatalf("Echo Unclaimed unexpected: %+v", unk)
	}
	rem := byID[vRemovedMissing]
	if rem.RemovedAt == nil {
		t.Fatalf("Foxtrot Retired missing removedAt")
	}
	kay := byID[vKayakNotNeeded]
	if kay.InsuranceStatus != VesselsDirectoryInsuranceStatusNotNeeded || kay.DraftFt != nil {
		t.Fatalf("Golf Paddle unexpected: status=%s draft=%v", kay.InsuranceStatus, kay.DraftFt)
	}

	// 4. Views & filters.
	_, insNeed, _ := getDir("?view=insurance_needed")
	if len(insNeed.Items) != 2 {
		t.Fatalf("insurance_needed len = %d, want 2 (removed excluded)", len(insNeed.Items))
	}
	_, typeFiltered, _ := getDir("?type=" + vtKayakID.String())
	if len(typeFiltered.Items) != 1 || typeFiltered.Items[0].Id != vKayakNotNeeded {
		t.Fatalf("type filter unexpected: %+v", typeFiltered.Items)
	}
	_, locFiltered, _ := getDir("?location=on_location&commercial=true")
	if len(locFiltered.Items) != 2 {
		t.Fatalf("location+commercial len = %d, want 2", len(locFiltered.Items))
	}
	_, insFilter, _ := getDir("?insurance=expiring")
	if len(insFilter.Items) != 1 || insFilter.Items[0].Id != vExtraPv {
		t.Fatalf("insurance=expiring unexpected: %+v", insFilter.Items)
	}

	// 5. Search & LIKE wildcard escaping (100% and _CHARTER must match exact wildcards, not every boat).
	for _, q := range []string{"1234567", "sn-2002"} {
		_, byNumber, _ := getDir("?q=" + q)
		if len(byNumber.Items) != 1 || byNumber.Items[0].Id != vExtraPv || byNumber.Items[0].DocumentationNumber == nil || byNumber.Items[0].SerialNumber == nil {
			t.Fatalf("q=%s returned %+v, want Bravo Tender with both numbers", q, byNumber.Items)
		}
	}
	_, pctSearch, _ := getDir("?q=100%25")
	if len(pctSearch.Items) != 1 || pctSearch.Items[0].Id != vMooringValid {
		t.Fatalf("q=100%% unexpected len=%d", len(pctSearch.Items))
	}
	_, underSearch, _ := getDir("?q=_CHARTER")
	if len(underSearch.Items) != 1 || underSearch.Items[0].Id != vSlipExpired {
		t.Fatalf("q=_CHARTER unexpected len=%d", len(underSearch.Items))
	}

	// 6. Draft sort: 0 stays non-null (distinct from nil NULLS LAST).
	_, draftAsc, _ := getDir("?sort=draft&dir=asc")
	if draftAsc.Items[0].Id != vMooringValid || draftAsc.Items[0].DraftFt == nil || *draftAsc.Items[0].DraftFt != 0 {
		t.Fatalf("draft asc first item = %s draft=%v, want Alpha Wave 0", draftAsc.Items[0].Name, draftAsc.Items[0].DraftFt)
	}

	// 7. Table preferences ("vessels") with savedViews.
	prefBody := map[string]any{
		"schemaVersion": 1,
		"columns": map[string]any{
			"order":  []string{"vessel", "owner", "loa", "registration", "location", "insurance", "documentation", "hullId", "serial", "draft", "makeModel"},
			"hidden": []string{"hullId", "makeModel"},
		},
		"density":    "compact",
		"activeView": "insurance_needed",
		"savedViews": []map[string]any{{
			"id":      "needs-ins",
			"label":   "Needs Insurance",
			"filters": map[string]string{"view": "insurance_needed", "commercial": "true"},
		}},
	}
	pr := admin.do(http.MethodPut, "/api/v1/admin/table-preferences/vessels", prefBody)
	_ = pr.Body.Close()
	if pr.StatusCode != http.StatusOK {
		t.Fatalf("PUT vessels table prefs = %d, want 200", pr.StatusCode)
	}
	gr := admin.do(http.MethodGet, "/api/v1/admin/table-preferences", nil)
	_ = gr.Body.Close()
	if gr.StatusCode != http.StatusOK {
		t.Fatalf("GET table prefs = %d, want 200", gr.StatusCode)
	}
	dr := admin.do(http.MethodDelete, "/api/v1/admin/table-preferences/vessels", nil)
	_ = dr.Body.Close()
	if dr.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE vessels table prefs = %d, want 204", dr.StatusCode)
	}

	// 8. Unpaged picker endpoint GET /api/v1/admin/vessels remains intact.
	unpagedRes := admin.do(http.MethodGet, "/api/v1/admin/vessels", nil)
	defer unpagedRes.Body.Close()
	if unpagedRes.StatusCode != http.StatusOK {
		t.Fatalf("unpaged /admin/vessels status = %d, want 200", unpagedRes.StatusCode)
	}
	var unpaged []AdminVessel
	if err := json.NewDecoder(unpagedRes.Body).Decode(&unpaged); err != nil {
		t.Fatalf("decode unpaged vessels: %v", err)
	}
	if len(unpaged) == 0 {
		t.Fatal("unpaged /admin/vessels returned empty slice")
	}
}
