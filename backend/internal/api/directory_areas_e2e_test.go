package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestAreasDirectoryHelpersAndPreDBGuards(t *testing.T) {
	t.Parallel()
	s := &Server{}

	// 401 without identity before DB access.
	res, err := s.ListAreasDirectory(context.Background(), ListAreasDirectoryRequestObject{})
	if err != nil {
		t.Fatalf("unauthed ListAreasDirectory err: %v", err)
	}
	if _, ok := res.(ListAreasDirectory401Response); !ok {
		t.Fatalf("unauthed directory response = %T, want 401", res)
	}
	mapRes, err := s.ListAreasDirectoryMap(context.Background(), ListAreasDirectoryMapRequestObject{})
	if err != nil {
		t.Fatalf("unauthed ListAreasDirectoryMap err: %v", err)
	}
	if _, ok := mapRes.(ListAreasDirectoryMap401Response); !ok {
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
	res, err = s.ListAreasDirectory(custCtx, ListAreasDirectoryRequestObject{})
	if err != nil {
		t.Fatalf("customer ListAreasDirectory err: %v", err)
	}
	if _, ok := res.(ListAreasDirectory403Response); !ok {
		t.Fatalf("customer directory response = %T, want 403", res)
	}
	mapRes, err = s.ListAreasDirectoryMap(custCtx, ListAreasDirectoryMapRequestObject{})
	if err != nil {
		t.Fatalf("customer ListAreasDirectoryMap err: %v", err)
	}
	if _, ok := mapRes.(ListAreasDirectoryMap403Response); !ok {
		t.Fatalf("customer map response = %T, want 403", mapRes)
	}

	// 400 validation errors with exact field before DB access.
	adminCtx := tenancy.WithTenant(context.Background(), &tenancy.Tenant{ID: tid, Slug: "ptown"})
	adminCtx = auth.WithIdentity(adminCtx, &auth.Identity{
		IdentityID:   uuid.New(),
		MembershipID: uuid.New(),
		TenantID:     tid,
		Role:         "admin",
	})
	badView := "harbors"
	badSort := "rules"
	badKind := AreaDirectoryKind("harbor")
	badWaitlist := AreaDirectoryWaitlistFilter("maybe")
	badGeom := AreaDirectoryGeometryFilter("broken")

	for _, tc := range []struct {
		name  string
		req   ListAreasDirectoryRequestObject
		field string
	}{
		{"view", ListAreasDirectoryRequestObject{Params: ListAreasDirectoryParams{View: &badView}}, "view"},
		{"sort", ListAreasDirectoryRequestObject{Params: ListAreasDirectoryParams{Sort: &badSort}}, "sort"},
		{"kind", ListAreasDirectoryRequestObject{Params: ListAreasDirectoryParams{Kind: &badKind}}, "kind"},
		{"waitlist", ListAreasDirectoryRequestObject{Params: ListAreasDirectoryParams{Waitlist: &badWaitlist}}, "waitlist"},
		{"geometry", ListAreasDirectoryRequestObject{Params: ListAreasDirectoryParams{Geometry: &badGeom}}, "geometry"},
	} {
		out, err := s.ListAreasDirectory(adminCtx, tc.req)
		if err != nil {
			t.Fatalf("%s err: %v", tc.name, err)
		}
		badResp, ok := out.(ListAreasDirectory400JSONResponse)
		if !ok {
			t.Fatalf("%s response = %T, want 400", tc.name, out)
		}
		if badResp.Field == nil || *badResp.Field != tc.field {
			t.Fatalf("%s error field = %v, want %q", tc.name, badResp.Field, tc.field)
		}
	}

	for _, capVal := range []int{0, -1, 2001} {
		c := capVal
		out, err := s.ListAreasDirectoryMap(adminCtx, ListAreasDirectoryMapRequestObject{
			Params: ListAreasDirectoryMapParams{Cap: &c},
		})
		if err != nil {
			t.Fatalf("cap=%d err: %v", capVal, err)
		}
		badResp, ok := out.(ListAreasDirectoryMap400JSONResponse)
		if !ok {
			t.Fatalf("cap=%d response = %T, want 400", capVal, out)
		}
		if badResp.Field == nil || *badResp.Field != "cap" {
			t.Fatalf("cap=%d error field = %v, want cap", capVal, badResp.Field)
		}
	}
}

func TestAreasDirectoryE2E(t *testing.T) {
	addr, superDSN, server, store, ptownID, glouID := setupTablePrefsEnv(t)
	server.spatial = spatial.NewService(store)
	ctx := context.Background()

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	// Seed admin and member accounts in ptown, plus admin in glou.
	ptownAdminIdent := seedIdentityWithPassword(t, superPool, "adir-admin@ptown.test", "Harbor Admin", false)
	ptownUserIdent := seedIdentityWithPassword(t, superPool, "adir-boater@ptown.test", "Boater User", false)
	glouAdminIdent := seedIdentityWithPassword(t, superPool, "adir-admin@glou.test", "Glou Admin", false)
	glouUserIdent := seedIdentityWithPassword(t, superPool, "adir-boater@glou.test", "Glou Boater", false)

	var ptownUserID, glouUserID uuid.UUID
	if _, err := superPool.Exec(ctx,
		`INSERT INTO users (tenant_id, identity_id, role, status) VALUES ($1, $2, 'admin', 'active'), ($3, $4, 'admin', 'active')`,
		ptownID, ptownAdminIdent, glouID, glouAdminIdent,
	); err != nil {
		t.Fatalf("seed admins: %v", err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO users (tenant_id, identity_id, role, status) VALUES ($1, $2, 'user', 'active') RETURNING id`,
		ptownID, ptownUserIdent,
	).Scan(&ptownUserID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO users (tenant_id, identity_id, role, status) VALUES ($1, $2, 'user', 'active') RETURNING id`,
		glouID, glouUserIdent,
	).Scan(&glouUserID); err != nil {
		t.Fatal(err)
	}

	// Seed GL codes and permit types (including an excluded area-mode permit type).
	var ptownGL, glouGL uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO gl_codes (tenant_id, code, description) VALUES ($1, '4100', 'Mooring fees') RETURNING id`, ptownID,
	).Scan(&ptownGL); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO gl_codes (tenant_id, code, description) VALUES ($1, '4200', 'Mooring fees') RETURNING id`, glouID,
	).Scan(&glouGL); err != nil {
		t.Fatal(err)
	}

	var ptownMooringTypeID, glouMooringTypeID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, active, billing_period, spatial_mode)
		 VALUES ($1, 'Mooring permit', 'mooring-permit', 0, $2, true, 'seasonal', 'mooring') RETURNING id`,
		ptownID, ptownGL,
	).Scan(&ptownMooringTypeID); err != nil {
		t.Fatal(err)
	}
	// Area-mode permit type MUST be excluded per #185 D1 (C).
	if _, err := superPool.Exec(ctx,
		`INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, active, billing_period, spatial_mode)
		 VALUES ($1, 'Excluded Area Permit', 'excluded-area-permit', 0, $2, true, 'seasonal', 'area')`,
		ptownID, ptownGL,
	); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, active, billing_period, spatial_mode)
		 VALUES ($1, 'Mooring permit', 'mooring-permit', 0, $2, true, 'seasonal', 'mooring') RETURNING id`,
		glouID, glouGL,
	).Scan(&glouMooringTypeID); err != nil {
		t.Fatal(err)
	}

	// Seed excluded harbor row covering (-70.20..-70.16, 42.03..42.07).
	if _, err := superPool.Exec(ctx,
		`INSERT INTO harbors (tenant_id, name, geom)
		 VALUES ($1, 'Main Harbor', ST_Multi(ST_GeomFromText('POLYGON((-70.20 42.03,-70.16 42.03,-70.16 42.07,-70.20 42.07,-70.20 42.03))', 4326)))`,
		ptownID,
	); err != nil {
		t.Fatalf("seed harbor: %v", err)
	}

	boxWKT := func(lngMin, latMin, lngMax, latMax float64) string {
		return fmt.Sprintf("POLYGON((%.6f %.6f, %.6f %.6f, %.6f %.6f, %.6f %.6f, %.6f %.6f))",
			lngMin, latMin, lngMax, latMin, lngMax, latMax, lngMin, latMax, lngMin, latMin)
	}

	insertField := func(tid uuid.UUID, name string, wkt string, waitlistOpen bool, archived bool) uuid.UUID {
		var id uuid.UUID
		var removedSQL any
		if archived {
			removedSQL = "2026-11-01T12:00:00Z"
		}
		if err := superPool.QueryRow(ctx,
			`INSERT INTO mooring_fields (tenant_id, name, geom, waitlist_open, removed_at)
			 VALUES ($1, $2, ST_GeomFromText($3, 4326), $4, $5::timestamptz) RETURNING id`,
			tid, name, wkt, waitlistOpen, removedSQL,
		).Scan(&id); err != nil {
			t.Fatalf("insert mooring_field %s: %v", name, err)
		}
		return id
	}

	insertRestricted := func(tid uuid.UUID, name string, wkt string, archived bool) uuid.UUID {
		var id uuid.UUID
		var removedSQL any
		if archived {
			removedSQL = "2026-11-02T12:00:00Z"
		}
		if err := superPool.QueryRow(ctx,
			`INSERT INTO restricted_areas (tenant_id, name, geom, removed_at)
			 VALUES ($1, $2, ST_GeomFromText($3, 4326), $4::timestamptz) RETURNING id`,
			tid, name, wkt, removedSQL,
		).Scan(&id); err != nil {
			t.Fatalf("insert restricted_area %s: %v", name, err)
		}
		return id
	}

	insertMooring := func(tid uuid.UUID, label string, lng, lat float64, status string, removed bool) uuid.UUID {
		var id uuid.UUID
		var removedSQL any
		if removed {
			removedSQL = "2026-11-03T12:00:00Z"
		}
		if err := superPool.QueryRow(ctx,
			`INSERT INTO moorings (tenant_id, label, geom, status, removed_at)
			 VALUES ($1, $2, ST_SetSRID(ST_Point($3, $4), 4326), $5, $6::timestamptz) RETURNING id`,
			tid, label, lng, lat, status, removedSQL,
		).Scan(&id); err != nil {
			t.Fatalf("insert mooring %s: %v", label, err)
		}
		return id
	}

	// Primary ptown test areas:
	// 1. Field Alpha: open waitlist, 3 active moorings (2 assigned [1 via active permit, 1 via legacy status], 1 available) + 1 removed ignored, 2 field waiters.
	fieldAlphaID := insertField(ptownID, "Alpha Inner Field", boxWKT(-70.190, 42.055, -70.180, 42.065), true, false)
	// Active permit derives tenure='assigned' even when moorings.status='available'.
	mPermitAssigned := insertMooring(ptownID, "A-1", -70.185, 42.060, "available", false)
	if _, err := superPool.Exec(ctx,
		`INSERT INTO permits (tenant_id, holder_user_id, permit_type_id, mooring_id, permit_number, status)
		 VALUES ($1, $2, $3, $4, 'P-AREA-1', 'active')`,
		ptownID, ptownUserID, ptownMooringTypeID, mPermitAssigned,
	); err != nil {
		t.Fatalf("seed active permit on A-1: %v", err)
	}
	_ = insertMooring(ptownID, "A-2", -70.186, 42.060, "assigned", false)
	_ = insertMooring(ptownID, "A-3", -70.187, 42.060, "available", false)
	_ = insertMooring(ptownID, "A-DEL", -70.188, 42.060, "assigned", true) // removed mooring ignored

	// 2. Field Bravo Empty: closed waitlist, 0 moorings, 1 waiter.
	fieldBravoID := insertField(ptownID, "Bravo Empty Field", boxWKT(-70.175, 42.055, -70.165, 42.065), false, false)

	// 3. Field Missing Geom: POLYGON EMPTY, open waitlist, 1 waiter (still counts waitlisted entries!).
	fieldMissingID := insertField(ptownID, "Charlie No Geometry Field", "POLYGON EMPTY", true, false)

	// 4. Restricted Area Zero (active restricted area).
	restrictedID := insertRestricted(ptownID, "Delta Approach Restricted", boxWKT(-70.190, 42.040, -70.180, 42.050), false)

	// 5. Archived field & archived restricted area (only in view=archived).
	_ = insertField(ptownID, "Zulu Archived Field", boxWKT(-70.175, 42.040, -70.165, 42.050), false, true)
	_ = insertRestricted(ptownID, "Zulu Archived Restricted", boxWKT(-70.175, 42.032, -70.165, 42.038), true)

	// Waitlist applications: 2 on Field Alpha (waitlisted + offered), 1 on Bravo, 1 on Missing Geom, plus 1 unscoped (must NOT inflate any field count).
	appSeq := 1
	seedWaiter := func(tid, userID, typeID uuid.UUID, fieldID *uuid.UUID, status string) {
		var fid any
		if fieldID != nil {
			fid = *fieldID
		}
		if _, err := superPool.Exec(ctx,
			`INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, kind, status, waitlisted_at, mooring_field_id)
			 VALUES ($1, $2, $3, $4, 'field_waitlist', $5, now(), $6)`,
			tid, userID, typeID, appSeq, status, fid,
		); err != nil {
			t.Fatalf("seed waitlist app %d: %v", appSeq, err)
		}
		appSeq++
	}
	seedWaiter(ptownID, ptownUserID, ptownMooringTypeID, &fieldAlphaID, "waitlisted")
	seedWaiter(ptownID, ptownUserID, ptownMooringTypeID, &fieldAlphaID, "offered")
	seedWaiter(ptownID, ptownUserID, ptownMooringTypeID, &fieldBravoID, "waitlisted")
	seedWaiter(ptownID, ptownUserID, ptownMooringTypeID, &fieldMissingID, "waitlisted")
	seedWaiter(ptownID, ptownUserID, ptownMooringTypeID, nil, "waitlisted") // unscoped: never counted on a field

	// 23 extra active areas (13 fields + 10 restricted) -> 27 active total (>25 pagination) + 2 archived = 29 total.
	for i := 1; i <= 13; i++ {
		_ = insertField(
			ptownID,
			fmt.Sprintf("Echo Field %02d", i),
			boxWKT(-70.159+float64(i)*0.001, 42.040, -70.1582+float64(i)*0.001, 42.041),
			false,
			false,
		)
	}
	for i := 1; i <= 10; i++ {
		_ = insertRestricted(
			ptownID,
			fmt.Sprintf("Foxtrot Restricted %02d", i),
			boxWKT(-70.159+float64(i)*0.001, 42.032, -70.1582+float64(i)*0.001, 42.033),
			false,
		)
	}

	// Cross-municipality fixtures in Gloucester (glou).
	glouFieldID := insertField(glouID, "Glou Outer Field", boxWKT(-70.660, 42.600, -70.650, 42.610), true, false)
	_ = insertRestricted(glouID, "Glou Restricted Channel", boxWKT(-70.660, 42.590, -70.650, 42.595), false)
	_ = insertMooring(glouID, "G-1", -70.655, 42.605, "available", false)
	seedWaiter(glouID, glouUserID, glouMooringTypeID, &glouFieldID, "waitlisted")

	ptownAdmin := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, ptownAdmin, "adir-admin@ptown.test")

	glouAdmin := newPrefTestClient(t, addr, "glou")
	loginPrefClient(t, glouAdmin, "adir-admin@glou.test")

	getDir := func(c *prefTestClient, qs string) (int, AreasDirectoryPage, ErrorResponse) {
		r := c.do(http.MethodGet, "/api/v1/admin/areas/directory"+qs, nil)
		defer r.Body.Close()
		var page AreasDirectoryPage
		var errResp ErrorResponse
		if r.StatusCode == http.StatusOK {
			if err := json.NewDecoder(r.Body).Decode(&page); err != nil {
				t.Fatalf("decode areas directory %q: %v", qs, err)
			}
		} else {
			_ = json.NewDecoder(r.Body).Decode(&errResp)
		}
		return r.StatusCode, page, errResp
	}

	getDirMap := func(c *prefTestClient, qs string) (int, AreasDirectoryMapResponse, ErrorResponse) {
		r := c.do(http.MethodGet, "/api/v1/admin/areas/directory/map"+qs, nil)
		defer r.Body.Close()
		var mp AreasDirectoryMapResponse
		var errResp ErrorResponse
		if r.StatusCode == http.StatusOK {
			if err := json.NewDecoder(r.Body).Decode(&mp); err != nil {
				t.Fatalf("decode areas map %q: %v", qs, err)
			}
		} else {
			_ = json.NewDecoder(r.Body).Decode(&errResp)
		}
		return r.StatusCode, mp, errResp
	}

	// 1. Default page across 27 active areas (>25), view counts, and D1 (C) exclusions.
	code, p1, _ := getDir(ptownAdmin, "")
	if code != http.StatusOK {
		t.Fatalf("GET areas directory status = %d", code)
	}
	if len(p1.Items) != 25 || p1.Meta.Total != 27 || p1.Meta.From != 1 || p1.Meta.To != 25 {
		t.Fatalf("page1 len=%d meta=%+v, want len=25 total=27 from=1 to=25", len(p1.Items), p1.Meta)
	}
	if p1.Meta.ViewCounts["all"] != 27 ||
		p1.Meta.ViewCounts["mooring_fields"] != 16 ||
		p1.Meta.ViewCounts["restricted"] != 11 ||
		p1.Meta.ViewCounts["archived"] != 2 {
		t.Fatalf("unexpected viewCounts: %+v", p1.Meta.ViewCounts)
	}

	code, p2, _ := getDir(ptownAdmin, "?page=2")
	if code != http.StatusOK || len(p2.Items) != 2 || p2.Meta.From != 26 || p2.Meta.To != 27 {
		t.Fatalf("page2 len=%d meta=%+v, want len=2 from=26 to=27", len(p2.Items), p2.Meta)
	}

	byID := map[uuid.UUID]AreasDirectoryItem{}
	for _, it := range append(p1.Items, p2.Items...) {
		if it.Name == "Main Harbor" || it.Name == "Excluded Area Permit" {
			t.Fatalf("excluded harbor/permit-area leaked into areas directory: %s", it.Name)
		}
		if it.Name == "Glou Outer Field" || it.Name == "Glou Restricted Channel" {
			t.Fatalf("cross-tenant area leaked into ptown directory: %s", it.Name)
		}
		if _, dup := byID[it.Id]; dup {
			t.Fatalf("duplicate area id across pages: %s", it.Id)
		}
		byID[it.Id] = it
	}
	if len(byID) != 27 {
		t.Fatalf("distinct active ids across pages = %d, want 27", len(byID))
	}

	// Verify exact counts and nullability invariants.
	alpha := byID[fieldAlphaID]
	if alpha.Kind != AreaDirectoryKindMooringField || !alpha.HasGeometry || alpha.HarborName == nil || *alpha.HarborName != "Main Harbor" {
		t.Fatalf("alpha metadata unexpected: %+v", alpha)
	}
	if alpha.MooringCount == nil || *alpha.MooringCount != 3 ||
		alpha.AssignedMooringCount == nil || *alpha.AssignedMooringCount != 2 ||
		alpha.AvailableMooringCount == nil || *alpha.AvailableMooringCount != 1 {
		t.Fatalf("alpha mooring counts = total:%v assigned:%v avail:%v, want 3/2/1",
			alpha.MooringCount, alpha.AssignedMooringCount, alpha.AvailableMooringCount)
	}
	if alpha.WaitlistOpen == nil || !*alpha.WaitlistOpen || alpha.WaitingCount == nil || *alpha.WaitingCount != 2 {
		t.Fatalf("alpha waitlist = open:%v count:%v, want true/2", alpha.WaitlistOpen, alpha.WaitingCount)
	}

	bravo := byID[fieldBravoID]
	if bravo.MooringCount == nil || *bravo.MooringCount != 0 ||
		bravo.AssignedMooringCount == nil || *bravo.AssignedMooringCount != 0 ||
		bravo.AvailableMooringCount == nil || *bravo.AvailableMooringCount != 0 {
		t.Fatalf("empty field bravo counts = %v/%v/%v, want explicit 0/0/0",
			bravo.MooringCount, bravo.AssignedMooringCount, bravo.AvailableMooringCount)
	}
	if bravo.WaitlistOpen == nil || *bravo.WaitlistOpen || bravo.WaitingCount == nil || *bravo.WaitingCount != 1 {
		t.Fatalf("bravo waitlist = open:%v count:%v, want false/1", bravo.WaitlistOpen, bravo.WaitingCount)
	}

	missing := byID[fieldMissingID]
	if missing.HasGeometry || missing.AreaSqM != nil || missing.CentroidLng != nil || missing.CentroidLat != nil ||
		missing.MooringCount != nil || missing.AssignedMooringCount != nil || missing.AvailableMooringCount != nil ||
		missing.MinDepthM != nil || missing.MaxDepthM != nil {
		t.Fatalf("missing-geometry field exposed non-null spatial/mooring metrics: %+v", missing)
	}
	if missing.WaitlistOpen == nil || !*missing.WaitlistOpen || missing.WaitingCount == nil || *missing.WaitingCount != 1 {
		t.Fatalf("missing-geometry field waitlist = open:%v count:%v, want true/1", missing.WaitlistOpen, missing.WaitingCount)
	}

	restricted := byID[restrictedID]
	if restricted.Kind != AreaDirectoryKindRestrictedArea || !restricted.HasGeometry ||
		restricted.MooringCount != nil || restricted.AssignedMooringCount != nil || restricted.AvailableMooringCount != nil ||
		restricted.WaitlistOpen != nil || restricted.WaitingCount != nil {
		t.Fatalf("restricted area exposed non-null mooring/waitlist fields: %+v", restricted)
	}

	// 2. Archived view and NULLS LAST sorting.
	code, archivedPage, _ := getDir(ptownAdmin, "?view=archived")
	if code != http.StatusOK || len(archivedPage.Items) != 2 {
		t.Fatalf("archived view code=%d len=%d, want 2", code, len(archivedPage.Items))
	}
	for _, it := range archivedPage.Items {
		if !it.Archived || it.RemovedAt == nil {
			t.Fatalf("archived item missing archived/removedAt: %+v", it)
		}
	}

	code, moorSort, _ := getDir(ptownAdmin, "?sort=moorings&dir=desc&pageSize=25")
	if code != http.StatusOK || moorSort.Items[0].Id != fieldAlphaID {
		t.Fatalf("sort moorings desc first = %v, want Alpha Inner Field", moorSort.Items[0].Name)
	}
	// Restricted areas & missing geometry have NULL moorings -> pushed last even under ASC sort.
	code, moorAsc, _ := getDir(ptownAdmin, "?sort=moorings&dir=asc&pageSize=30")
	if code != http.StatusOK || moorAsc.Items[0].MooringCount == nil {
		t.Fatalf("sort moorings asc should place non-null rows before NULLs: first=%+v", moorAsc.Items[0])
	}
	lastItem := moorAsc.Items[len(moorAsc.Items)-1]
	if lastItem.MooringCount != nil {
		t.Fatalf("sort moorings asc last item had non-nil mooringCount: %+v", lastItem)
	}

	code, waitSort, _ := getDir(ptownAdmin, "?sort=waiting&dir=desc&pageSize=10")
	if code != http.StatusOK || waitSort.Items[0].Id != fieldAlphaID {
		t.Fatalf("sort waiting desc first = %v, want Alpha Inner Field", waitSort.Items[0].Name)
	}

	// 3. Filters & map parity (including geometry=missing + cap truncation).
	code, fullMap, _ := getDirMap(ptownAdmin, "")
	if code != http.StatusOK {
		t.Fatalf("GET full areas map status = %d", code)
	}
	if fullMap.Total != 27 || fullMap.MappedTotal != 26 || fullMap.MissingGeometryCount != 1 || fullMap.Truncated || len(fullMap.Features) != 26 {
		t.Fatalf("fullMap summary = total:%d mapped:%d missing:%d trunc:%v len:%d, want 27/26/1/false/26",
			fullMap.Total, fullMap.MappedTotal, fullMap.MissingGeometryCount, fullMap.Truncated, len(fullMap.Features))
	}
	for _, f := range fullMap.Features {
		props, _ := f["properties"].(map[string]any)
		if props["name"] == "Main Harbor" || props["name"] == "Glou Outer Field" || props["name"] == "Charlie No Geometry Field" {
			t.Fatalf("unexpected feature in ptown map response: %v", props["name"])
		}
	}

	code, missMap, _ := getDirMap(ptownAdmin, "?geometry=missing")
	if code != http.StatusOK || missMap.Total != 1 || missMap.MappedTotal != 0 || missMap.MissingGeometryCount != 1 || len(missMap.Features) != 0 || missMap.Truncated {
		t.Fatalf("missing geometry map = %+v, want total=1 mapped=0 missing=1 features=[] truncated=false", missMap)
	}

	code, capMap, _ := getDirMap(ptownAdmin, "?cap=2")
	if code != http.StatusOK || len(capMap.Features) != 2 || !capMap.Truncated || capMap.MappedTotal != 26 {
		t.Fatalf("capped map = len:%d trunc:%v mapped:%d, want 2/true/26", len(capMap.Features), capMap.Truncated, capMap.MappedTotal)
	}

	code, openWaitList, _ := getDir(ptownAdmin, "?waitlist=open")
	if code != http.StatusOK || len(openWaitList.Items) != 2 {
		t.Fatalf("waitlist=open len = %d, want 2 (Alpha + Charlie)", len(openWaitList.Items))
	}
	code, openWaitMap, _ := getDirMap(ptownAdmin, "?waitlist=open")
	if code != http.StatusOK || openWaitMap.Total != 2 || openWaitMap.MappedTotal != 1 || openWaitMap.MissingGeometryCount != 1 || len(openWaitMap.Features) != 1 {
		t.Fatalf("waitlist=open map = %+v, want total=2 mapped=1 missing=1 features=1", openWaitMap)
	}

	// 4. Table preferences validation & persistence for "areas".
	validPrefBody := `{"schemaVersion":1,"columns":{"order":["area","kind","moorings","waiting","rules","actions"],"hidden":["notices"]},"density":"compact","activeView":"mooring_fields","savedViews":[{"id":"open-wl","label":"Open waitlists","filters":{"kind":"mooring_field","waitlist":"open"}}]}`
	prefResp := ptownAdmin.do(http.MethodPut, "/api/v1/admin/table-preferences/areas", json.RawMessage(validPrefBody))
	prefResp.Body.Close()
	if prefResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT areas table preference status = %d, want 200", prefResp.StatusCode)
	}

	invalidPrefBody := `{"schemaVersion":1,"columns":{"order":["area","bogus"],"hidden":[]},"density":"comfortable"}`
	badPrefResp := ptownAdmin.do(http.MethodPut, "/api/v1/admin/table-preferences/areas", json.RawMessage(invalidPrefBody))
	badPrefResp.Body.Close()
	if badPrefResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("PUT invalid areas column status = %d, want 400", badPrefResp.StatusCode)
	}

	// 5. Cross-municipality isolation: Gloucester admin sees only Gloucester's 2 areas.
	code, glouPage, _ := getDir(glouAdmin, "")
	if code != http.StatusOK || glouPage.Meta.Total != 2 || len(glouPage.Items) != 2 {
		t.Fatalf("glou areas directory = code:%d total:%d len:%d, want 200/2/2", code, glouPage.Meta.Total, len(glouPage.Items))
	}
	for _, it := range glouPage.Items {
		if it.Name != "Glou Outer Field" && it.Name != "Glou Restricted Channel" {
			t.Fatalf("unexpected area in glou directory: %s", it.Name)
		}
	}
}

func TestAreaDetailGuardsAndE2E(t *testing.T) {
	// 1. Pre-DB auth and kind validation guards.
	s := &Server{}
	missingID := uuid.New()

	if res, err := s.GetAreaDetail(context.Background(), GetAreaDetailRequestObject{
		Kind: "mooring_field",
		Id:   missingID,
	}); err != nil {
		t.Fatalf("unauthed GetAreaDetail err: %v", err)
	} else if _, ok := res.(GetAreaDetail401Response); !ok {
		t.Fatalf("unauthed GetAreaDetail response = %T, want 401", res)
	}

	tid := uuid.New()
	custCtx := tenancy.WithTenant(context.Background(), &tenancy.Tenant{ID: tid, Slug: "ptown"})
	custCtx = auth.WithIdentity(custCtx, &auth.Identity{
		IdentityID:   uuid.New(),
		MembershipID: uuid.New(),
		TenantID:     tid,
		Role:         "user",
	})
	if res, err := s.GetAreaDetail(custCtx, GetAreaDetailRequestObject{
		Kind: "mooring_field",
		Id:   missingID,
	}); err != nil {
		t.Fatalf("customer GetAreaDetail err: %v", err)
	} else if _, ok := res.(GetAreaDetail403Response); !ok {
		t.Fatalf("customer GetAreaDetail response = %T, want 403", res)
	}

	adminCtx := tenancy.WithTenant(context.Background(), &tenancy.Tenant{ID: tid, Slug: "ptown"})
	adminCtx = auth.WithIdentity(adminCtx, &auth.Identity{
		IdentityID:   uuid.New(),
		MembershipID: uuid.New(),
		TenantID:     tid,
		Role:         "admin",
	})
	for _, badKind := range []string{"harbor", "permit_area", "bogus"} {
		res, err := s.GetAreaDetail(adminCtx, GetAreaDetailRequestObject{
			Kind: badKind,
			Id:   missingID,
		})
		if err != nil {
			t.Fatalf("kind=%s err: %v", badKind, err)
		}
		badResp, ok := res.(GetAreaDetail400JSONResponse)
		if !ok {
			t.Fatalf("kind=%s response = %T, want 400", badKind, res)
		}
		if badResp.Field == nil || *badResp.Field != "kind" {
			t.Fatalf("kind=%s error field = %v, want \"kind\"", badKind, badResp.Field)
		}
	}

	// 2. Full E2E with PostGIS fixtures and cross-tenant RLS isolation.
	addr, superDSN, server, store, ptownID, glouID := setupTablePrefsEnv(t)
	server.spatial = spatial.NewService(store)
	ctx := context.Background()

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	ptownAdminIdent := seedIdentityWithPassword(t, superPool, "adetail-admin@ptown.test", "Harbor Admin", false)
	ptownUserIdent := seedIdentityWithPassword(t, superPool, "adetail-boater@ptown.test", "Maria Costa", false)
	glouAdminIdent := seedIdentityWithPassword(t, superPool, "adetail-admin@glou.test", "Glou Admin", false)

	var ptownUserID uuid.UUID
	if _, err := superPool.Exec(ctx,
		`INSERT INTO users (tenant_id, identity_id, role, status) VALUES ($1, $2, 'admin', 'active'), ($3, $4, 'admin', 'active')`,
		ptownID, ptownAdminIdent, glouID, glouAdminIdent,
	); err != nil {
		t.Fatalf("seed admins: %v", err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO users (tenant_id, identity_id, role, status) VALUES ($1, $2, 'user', 'active') RETURNING id`,
		ptownID, ptownUserIdent,
	).Scan(&ptownUserID); err != nil {
		t.Fatal(err)
	}

	var ptownGL uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO gl_codes (tenant_id, code, description) VALUES ($1, '4100', 'Mooring fees') RETURNING id`,
		ptownID,
	).Scan(&ptownGL); err != nil {
		t.Fatal(err)
	}

	var ptownMooringTypeID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, active, billing_period, spatial_mode)
		 VALUES ($1, 'Mooring permit', 'mooring-permit', 0, $2, true, 'seasonal', 'mooring') RETURNING id`,
		ptownID, ptownGL,
	).Scan(&ptownMooringTypeID); err != nil {
		t.Fatal(err)
	}

	if _, err := superPool.Exec(ctx,
		`INSERT INTO harbors (tenant_id, name, geom)
		 VALUES ($1, 'Main Harbor', ST_Multi(ST_GeomFromText('POLYGON((-70.20 42.03,-70.16 42.03,-70.16 42.07,-70.20 42.07,-70.20 42.03))', 4326)))`,
		ptownID,
	); err != nil {
		t.Fatalf("seed harbor: %v", err)
	}

	boxWKT := func(lngMin, latMin, lngMax, latMax float64) string {
		return fmt.Sprintf(
			"POLYGON((%f %f,%f %f,%f %f,%f %f,%f %f))",
			lngMin, latMin, lngMax, latMin, lngMax, latMax, lngMin, latMax, lngMin, latMin,
		)
	}

	var fieldAlphaID, fieldMissingID, fieldArchivedID, restrictedID, glouFieldID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO mooring_fields (tenant_id, name, geom, waitlist_open)
		 VALUES ($1, 'Inner Harbor Mooring Field', ST_GeomFromText($2, 4326), true) RETURNING id`,
		ptownID, boxWKT(-70.190, 42.055, -70.180, 42.065),
	).Scan(&fieldAlphaID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO mooring_fields (tenant_id, name, geom, waitlist_open)
		 VALUES ($1, 'Missing Geometry Field', ST_GeomFromText('POLYGON EMPTY', 4326), true) RETURNING id`,
		ptownID,
	).Scan(&fieldMissingID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO mooring_fields (tenant_id, name, geom, waitlist_open, removed_at)
		 VALUES ($1, 'Archived North Field', ST_GeomFromText($2, 4326), false, '2026-11-02T12:00:00Z'::timestamptz) RETURNING id`,
		ptownID, boxWKT(-70.175, 42.055, -70.165, 42.065),
	).Scan(&fieldArchivedID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO restricted_areas (tenant_id, name, geom)
		 VALUES ($1, 'MacMillan Pier Approach', ST_GeomFromText($2, 4326)) RETURNING id`,
		ptownID, boxWKT(-70.190, 42.040, -70.180, 42.050),
	).Scan(&restrictedID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO mooring_fields (tenant_id, name, geom, waitlist_open)
		 VALUES ($1, 'Gloucester Outer Field', ST_GeomFromText($2, 4326), true) RETURNING id`,
		glouID, boxWKT(-70.660, 42.600, -70.650, 42.610),
	).Scan(&glouFieldID); err != nil {
		t.Fatal(err)
	}

	insertMooring := func(label string, lng, lat float64, status string, removed bool) uuid.UUID {
		var id uuid.UUID
		var removedSQL any
		if removed {
			removedSQL = "2026-11-03T12:00:00Z"
		}
		if err := superPool.QueryRow(ctx,
			`INSERT INTO moorings (tenant_id, label, geom, status, removed_at, holder_name, permit_number, vessel_name)
			 VALUES ($1, $2, ST_SetSRID(ST_Point($3, $4), 4326), $5, $6::timestamptz, 'Legacy Mask Test', 'LEG-0', 'Phantom') RETURNING id`,
			ptownID, label, lng, lat, status, removedSQL,
		).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}

	mAssignedID := insertMooring("M-114", -70.185, 42.060, "available", false)
	mAvailID := insertMooring("M-115", -70.186, 42.060, "available", false)
	mAppliedID := insertMooring("M-116", -70.187, 42.060, "available", false)
	_ = insertMooring("M-121", -70.188, 42.060, "expired", false)
	_ = insertMooring("M-DEL", -70.189, 42.060, "assigned", true)

	if _, err := superPool.Exec(ctx,
		`INSERT INTO permits (tenant_id, holder_user_id, permit_type_id, mooring_id, permit_number, status)
		 VALUES ($1, $2, $3, $4, 'P-2026-114', 'active')`,
		ptownID, ptownUserID, ptownMooringTypeID, mAssignedID,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx,
		`INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, kind, status, mooring_id)
		 VALUES ($1, $2, $3, 901, 'point', 'submitted', $4)`,
		ptownID, ptownUserID, ptownMooringTypeID, mAppliedID,
	); err != nil {
		t.Fatal(err)
	}

	// Waitlist applications: 2 on fieldAlpha, 1 on fieldMissing, 1 unscoped.
	var appW1, appW2 uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, kind, status, waitlisted_at, mooring_field_id)
		 VALUES ($1, $2, $3, 101, 'field_waitlist', 'waitlisted', now() - interval '2 days', $4) RETURNING id`,
		ptownID, ptownUserID, ptownMooringTypeID, fieldAlphaID,
	).Scan(&appW1); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, kind, status, waitlisted_at, mooring_field_id)
		 VALUES ($1, $2, $3, 102, 'field_waitlist', 'offered', now() - interval '1 day', $4) RETURNING id`,
		ptownID, ptownUserID, ptownMooringTypeID, fieldAlphaID,
	).Scan(&appW2); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx,
		`INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, kind, status, waitlisted_at, mooring_field_id)
		 VALUES ($1, $2, $3, 103, 'field_waitlist', 'waitlisted', now(), $4), ($1, $2, $3, 104, 'field_waitlist', 'waitlisted', now(), NULL)`,
		ptownID, ptownUserID, ptownMooringTypeID, fieldMissingID,
	); err != nil {
		t.Fatal(err)
	}

	// Seed activity_feed rows matching setup.harbor fieldId, covered mooring, field application, and restricted_area areaId.
	if _, err := superPool.Exec(ctx,
		`INSERT INTO activity_feed (tenant_id, kind, category, prominence, actor_kind, actor_name, summary, link, detail)
		 VALUES
		   ($1, 'setup.harbor', 'setup', 'major', 'staff', 'Dana Reyes', 'added the mooring field Inner Harbor Mooring Field', '/admin/harbor', jsonb_build_object('fieldId', $2::text)),
		   ($1, 'setup.harbor', 'setup', 'major', 'staff', 'Dana Reyes', 'added the restricted area MacMillan Pier Approach', '/admin/harbor', jsonb_build_object('areaId', $3::text))`,
		ptownID, fieldAlphaID.String(), restrictedID.String(),
	); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx,
		`INSERT INTO activity_feed (tenant_id, kind, category, prominence, actor_kind, actor_name, mooring_id, summary, link, detail)
		 VALUES ($1, 'mooring.inspected', 'setup', 'minor', 'staff', 'Dana Reyes', $2, 'inspected mooring M-114', '/admin/moorings', '{}'::jsonb)`,
		ptownID, mAssignedID,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx,
		`INSERT INTO activity_feed (tenant_id, kind, category, prominence, actor_kind, actor_name, application_id, summary, link, detail)
		 VALUES ($1, 'application.waitlisted', 'applications', 'minor', 'system', 'System', $2, 'joined field waitlist #101', '/admin/waitlists', '{}'::jsonb)`,
		ptownID, appW1,
	); err != nil {
		t.Fatal(err)
	}

	ptownAdmin := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, ptownAdmin, "adetail-admin@ptown.test")
	glouAdmin := newPrefTestClient(t, addr, "glou")
	loginPrefClient(t, glouAdmin, "adetail-admin@glou.test")

	getDetail := func(c *prefTestClient, kind string, id uuid.UUID) (int, AreaDetail) {
		r := c.do(http.MethodGet, fmt.Sprintf("/api/v1/admin/areas/%s/%s/detail", kind, id), nil)
		defer r.Body.Close()
		var out AreaDetail
		if r.StatusCode == http.StatusOK {
			if err := json.NewDecoder(r.Body).Decode(&out); err != nil {
				t.Fatalf("decode %s/%s: %v", kind, id, err)
			}
		}
		return r.StatusCode, out
	}

	// Active mooring field checks.
	code, alphaDetail := getDetail(ptownAdmin, "mooring_field", fieldAlphaID)
	if code != http.StatusOK {
		t.Fatalf("alpha detail status = %d, want 200", code)
	}
	if alphaDetail.Area.HarborName != "Main Harbor" || !alphaDetail.Area.HasGeometry || alphaDetail.Area.Geometry == nil ||
		alphaDetail.Area.Bbox == nil || len(*alphaDetail.Area.Bbox) != 4 || alphaDetail.Area.AreaSqM == nil || *alphaDetail.Area.AreaSqM <= 0 {
		t.Fatalf("unexpected alpha geometry/harbor metadata: %+v", alphaDetail.Area)
	}
	if alphaDetail.Area.WaitlistOpen == nil || !*alphaDetail.Area.WaitlistOpen || alphaDetail.Area.WaitingCount == nil || *alphaDetail.Area.WaitingCount != 2 {
		t.Fatalf("unexpected alpha waitlist header: open=%v count=%v", alphaDetail.Area.WaitlistOpen, alphaDetail.Area.WaitingCount)
	}
	mc := alphaDetail.Area.MooringCounts
	if mc == nil || mc.Total != 4 || mc.Assigned != 1 || mc.Available != 1 || mc.AppliedFor != 1 || mc.Expired != 1 || mc.Inactive != 0 || mc.Other != 0 {
		t.Fatalf("unexpected mooringCounts = %+v, want total=4 assigned=1 available=1 appliedFor=1 expired=1", mc)
	}
	if len(alphaDetail.Moorings) != 4 {
		t.Fatalf("len(alphaDetail.Moorings) = %d, want 4", len(alphaDetail.Moorings))
	}
	for _, m := range alphaDetail.Moorings {
		switch m.Id {
		case mAssignedID:
			if m.Status != "assigned" || m.HolderEmail == nil || *m.HolderEmail != "adetail-boater@ptown.test" ||
				m.HolderName == nil || *m.HolderName != "Maria Costa" || m.PermitNumber == nil || *m.PermitNumber != "P-2026-114" {
				t.Fatalf("assigned mooring M-114 mismatch: %+v", m)
			}
		case mAvailID, mAppliedID:
			if m.HolderUserId != nil || m.HolderName != nil || m.HolderEmail != nil || m.PermitId != nil || m.VesselId != nil {
				t.Fatalf("non-assigned mooring %s leaked holder/permit fields: %+v", m.Label, m)
			}
		}
	}
	if len(alphaDetail.Waitlist) != 2 || alphaDetail.Waitlist[0].ApplicationId != appW1 || alphaDetail.Waitlist[0].Position != 1 ||
		alphaDetail.Waitlist[0].QueueSize != 2 || alphaDetail.Waitlist[0].ApplicantEmail != "adetail-boater@ptown.test" ||
		alphaDetail.Waitlist[1].ApplicationId != appW2 || alphaDetail.Waitlist[1].Position != 2 {
		t.Fatalf("unexpected waitlist entries: %+v", alphaDetail.Waitlist)
	}
	if len(alphaDetail.Activity) < 3 {
		t.Fatalf("expected >= 3 area-scoped activity rows (field setup + mooring + app), got %d", len(alphaDetail.Activity))
	}

	// Missing geometry field still reports waitlistOpen and waiting list without spatial counts.
	code, missDetail := getDetail(ptownAdmin, "mooring_field", fieldMissingID)
	if code != http.StatusOK || missDetail.Area.HasGeometry || missDetail.Area.Geometry != nil || missDetail.Area.Bbox != nil ||
		missDetail.Area.MooringCounts != nil || len(missDetail.Moorings) != 0 ||
		missDetail.Area.WaitingCount == nil || *missDetail.Area.WaitingCount != 1 || len(missDetail.Waitlist) != 1 {
		t.Fatalf("missing geometry detail unexpected: code=%d detail=%+v", code, missDetail)
	}

	// Restricted area omits mooring counts and waitlist while surfacing areaId activity.
	code, restDetail := getDetail(ptownAdmin, "restricted_area", restrictedID)
	if code != http.StatusOK || restDetail.Area.MooringCounts != nil || restDetail.Area.WaitlistOpen != nil ||
		restDetail.Area.WaitingCount != nil || len(restDetail.Moorings) != 0 || len(restDetail.Waitlist) != 0 ||
		len(restDetail.Activity) == 0 {
		t.Fatalf("restricted area detail unexpected: code=%d detail=%+v", code, restDetail)
	}

	// Archived field returns archived=true and non-nil removedAt.
	code, archDetail := getDetail(ptownAdmin, "mooring_field", fieldArchivedID)
	if code != http.StatusOK || !archDetail.Area.Archived || archDetail.Area.RemovedAt == nil {
		t.Fatalf("archived detail unexpected: code=%d area=%+v", code, archDetail.Area)
	}

	// 404 cases: missing UUID, wrong kind, and cross-municipality RLS isolation.
	if c, _ := getDetail(ptownAdmin, "mooring_field", uuid.New()); c != http.StatusNotFound {
		t.Fatalf("unknown uuid status = %d, want 404", c)
	}
	if c, _ := getDetail(ptownAdmin, "restricted_area", fieldAlphaID); c != http.StatusNotFound {
		t.Fatalf("mismatched kind status = %d, want 404", c)
	}
	if c, _ := getDetail(ptownAdmin, "mooring_field", glouFieldID); c != http.StatusNotFound {
		t.Fatalf("cross-tenant ptown->glou status = %d, want 404", c)
	}
	if c, _ := getDetail(glouAdmin, "mooring_field", fieldAlphaID); c != http.StatusNotFound {
		t.Fatalf("cross-tenant glou->ptown status = %d, want 404", c)
	}
}
