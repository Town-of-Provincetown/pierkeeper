package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/attachments"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/inventory"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

func TestInventoryRecordsDirectoryPreDBGuards(t *testing.T) {
	t.Parallel()
	s := &Server{}
	rootID := openapi_types.UUID(uuid.New())

	// 401 without identity before DB access.
	res, err := s.ListInventoryRecords(context.Background(), ListInventoryRecordsRequestObject{RootId: rootID})
	if err != nil {
		t.Fatalf("unauthed ListInventoryRecords err: %v", err)
	}
	if _, ok := res.(ListInventoryRecords401Response); !ok {
		t.Fatalf("unauthed response = %T, want 401", res)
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
	res, err = s.ListInventoryRecords(custCtx, ListInventoryRecordsRequestObject{RootId: rootID})
	if err != nil {
		t.Fatalf("customer ListInventoryRecords err: %v", err)
	}
	if _, ok := res.(ListInventoryRecords403Response); !ok {
		t.Fatalf("customer response = %T, want 403", res)
	}

	// 400 validation errors before DB access.
	adminCtx := tenancy.WithTenant(context.Background(), &tenancy.Tenant{ID: tid, Slug: "ptown"})
	adminCtx = auth.WithIdentity(adminCtx, &auth.Identity{
		IdentityID:   uuid.New(),
		MembershipID: uuid.New(),
		TenantID:     tid,
		Role:         "admin",
	})
	badView := "unknown_view"
	badSort := "invalid_sort"
	badStatus := InventoryRecordStatus("bogus")
	badPageSize := 200
	longQ := strings.Repeat("a", 201)

	for _, tc := range []struct {
		name  string
		req   ListInventoryRecordsRequestObject
		field string
	}{
		{"view", ListInventoryRecordsRequestObject{RootId: rootID, Params: ListInventoryRecordsParams{View: &badView}}, "view"},
		{"sort", ListInventoryRecordsRequestObject{RootId: rootID, Params: ListInventoryRecordsParams{Sort: &badSort}}, "sort"},
		{"status", ListInventoryRecordsRequestObject{RootId: rootID, Params: ListInventoryRecordsParams{Status: &badStatus}}, "status"},
		{"pageSize", ListInventoryRecordsRequestObject{RootId: rootID, Params: ListInventoryRecordsParams{PageSize: &badPageSize}}, "pageSize"},
		{"q", ListInventoryRecordsRequestObject{RootId: rootID, Params: ListInventoryRecordsParams{Q: &longQ}}, "q"},
	} {
		out, err := s.ListInventoryRecords(adminCtx, tc.req)
		if err != nil {
			t.Fatalf("%s err: %v", tc.name, err)
		}
		badResp, ok := out.(ListInventoryRecords400JSONResponse)
		if !ok {
			t.Fatalf("%s response = %T, want 400", tc.name, out)
		}
		if badResp.Field == nil || *badResp.Field != tc.field {
			t.Fatalf("%s error field = %v, want %q", tc.name, badResp.Field, tc.field)
		}
	}
}

func TestInventoryRecordsDirectoryE2E(t *testing.T) {
	addr, superDSN, server, store, ptownID, glouID := setupTablePrefsEnv(t)
	server.inventory = inventory.NewService(store)
	ctx := context.Background()

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	// Seed admin and holder identities/memberships.
	adminID := seedIdentityWithPassword(t, superPool, "invdir-admin@ptown.test", "Harbor Admin", false)
	holderAlphaID := seedIdentityWithPassword(t, superPool, "alpha-rack@ptown.test", "Alice Skipper", false)
	holderBravoID := seedIdentityWithPassword(t, superPool, "bravo-rack@ptown.test", "Bob Mariner", false)
	holderClaraID := seedIdentityWithPassword(t, superPool, "clara-rack@ptown.test", "Clara Captain", false)
	glouAdminID := seedIdentityWithPassword(t, superPool, "invdir-admin@glou.test", "Glou Admin", false)

	var alphaMemberID, bravoMemberID, claraMemberID uuid.UUID
	if _, err := superPool.Exec(ctx,
		`INSERT INTO users (tenant_id, identity_id, role, status) VALUES ($1, $2, 'admin', 'active'), ($3, $4, 'admin', 'active')`,
		ptownID, adminID, glouID, glouAdminID,
	); err != nil {
		t.Fatalf("seed admins: %v", err)
	}
	for _, m := range []struct {
		ident uuid.UUID
		out   *uuid.UUID
	}{
		{holderAlphaID, &alphaMemberID},
		{holderBravoID, &bravoMemberID},
		{holderClaraID, &claraMemberID},
	} {
		if err := superPool.QueryRow(ctx,
			`INSERT INTO users (tenant_id, identity_id, role, status) VALUES ($1, $2, 'user', 'active') RETURNING id`,
			ptownID, m.ident,
		).Scan(m.out); err != nil {
			t.Fatal(err)
		}
	}

	// Seed vessel type & vessels.
	var vtID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO vessel_types (tenant_id, name, slug) VALUES ($1, 'Kayak', 'kayak') RETURNING id`,
		ptownID,
	).Scan(&vtID); err != nil {
		t.Fatal(err)
	}
	insertVessel := func(identID uuid.UUID, name string, loa float64) uuid.UUID {
		var vid uuid.UUID
		if err := superPool.QueryRow(ctx, `
			INSERT INTO vessels (origin_tenant_id, identity_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
			VALUES ($1, $2, $3, 'Kayak', 'kayak', $4, $5) RETURNING id`,
			ptownID, identID, vtID, name, loa,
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
	vSeaDuck := insertVessel(holderAlphaID, "Sea Duck", 14.5)
	vSharedIgnored := insertVessel(holderBravoID, "Shared Ignored Craft", 16.0)

	// Seed GL code & two permit types linked to inventory nodes.
	var glID, ptKayakID, ptBeachID uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code, description) VALUES ($1, '4200', 'Storage') RETURNING id`, ptownID).Scan(&glID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_types (tenant_id, gl_code_id, name, slug, price_cents, spatial_mode, active) VALUES ($1, $2, 'Kayak Rack Permit', 'kayak-rack-p', 2500, 'inventory', true) RETURNING id`,
		ptownID, glID,
	).Scan(&ptKayakID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_types (tenant_id, gl_code_id, name, slug, price_cents, spatial_mode, active) VALUES ($1, $2, 'Beach Storage Permit', 'beach-storage-p', 3500, 'inventory', true) RETURNING id`,
		ptownID, glID,
	).Scan(&ptBeachID); err != nil {
		t.Fatal(err)
	}

	// Seed inventory roots in ptown and foreign glou.
	ptownRootID := uuid.New()
	glouRootID := uuid.New()
	if _, err := superPool.Exec(ctx, `
		INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name, code, slug, position, active, shares_location, capacity)
		VALUES
		  ($1, $2, NULL, $1, ARRAY[$1]::uuid[], 'group', 'Kayak Racks', '', 'kayak-racks', 0, true, false, 1),
		  ($3, $4, NULL, $3, ARRAY[$3]::uuid[], 'group', 'Gloucester Secret', '', 'glou-secret', 0, true, false, 1)`,
		ptownRootID, ptownID, glouRootID, glouID,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO inventory_trait_defs (tenant_id, root_id, key, label, field_type, options, position)
		VALUES
		  ($1, $2, 'level', 'Level', 'text', '[]'::jsonb, 0),
		  ($1, $2, 'width', 'Width (in)', 'number', '[]'::jsonb, 1),
		  ($1, $2, 'power', 'Power', 'boolean', '[]'::jsonb, 2)`,
		ptownID, ptownRootID,
	); err != nil {
		t.Fatal(err)
	}

	insertGroup := func(tid, rootID, parentID uuid.UUID, parentPath []uuid.UUID, name string, active, sharesLoc bool, geomSQL string) uuid.UUID {
		gid := uuid.New()
		path := append(append([]uuid.UUID{}, parentPath...), gid)
		var query string
		if geomSQL != "" {
			query = fmt.Sprintf(`
				INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name, active, shares_location, geom, capacity)
				VALUES ($1, $2, $3, $4, $5, 'group', $6, $7, $8, %s, 1)`, geomSQL)
		} else {
			query = `
				INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name, active, shares_location, capacity)
				VALUES ($1, $2, $3, $4, $5, 'group', $6, $7, $8, 1)`
		}
		if _, err := superPool.Exec(ctx, query, gid, tid, parentID, rootID, path, name, active, sharesLoc); err != nil {
			t.Fatal(err)
		}
		return gid
	}

	insertUnit := func(tid, rootID, parentID uuid.UUID, parentPath []uuid.UUID, name, code string, active bool, capVal *int, traitsJSON string, geomSQL string) uuid.UUID {
		uid := uuid.New()
		path := append(append([]uuid.UUID{}, parentPath...), uid)
		if geomSQL != "" {
			q := fmt.Sprintf(`
				INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name, code, active, capacity, traits, geom)
				VALUES ($1, $2, $3, $4, $5, 'unit', $6, $7, $8, $9, $10::jsonb, %s)`, geomSQL)
			if _, err := superPool.Exec(ctx, q, uid, tid, parentID, rootID, path, name, code, active, capVal, traitsJSON); err != nil {
				t.Fatal(err)
			}
		} else {
			if _, err := superPool.Exec(ctx, `
				INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name, code, active, capacity, traits)
				VALUES ($1, $2, $3, $4, $5, 'unit', $6, $7, $8, $9, $10::jsonb)`,
				uid, tid, parentID, rootID, path, name, code, active, capVal, traitsJSON,
			); err != nil {
				t.Fatal(err)
			}
		}
		return uid
	}

	rootPath := []uuid.UUID{ptownRootID}
	// North Beach shares its point location.
	northBeachID := insertGroup(ptownID, ptownRootID, ptownRootID, rootPath, "North Beach", true, true, "ST_SetSRID(ST_MakePoint(-70.181, 42.051), 4326)")
	rackAID := insertGroup(ptownID, ptownRootID, northBeachID, []uuid.UUID{ptownRootID, northBeachID}, "Rack A", true, false, "")
	// South Beach does not share location; Retired Shelf inside it is retired.
	southBeachID := insertGroup(ptownID, ptownRootID, ptownRootID, rootPath, "South Beach", true, false, "")
	retiredShelfID := insertGroup(ptownID, ptownRootID, southBeachID, []uuid.UUID{ptownRootID, southBeachID}, "Retired Shelf", false, false, "")
	openSandID := insertGroup(ptownID, ptownRootID, southBeachID, []uuid.UUID{ptownRootID, southBeachID}, "Open Sand", true, false, "")

	// Foreign unit inside glouRootID (must never leak into ptown).
	_ = insertUnit(glouID, glouRootID, glouRootID, []uuid.UUID{glouRootID}, "Secret Spot", "G-99", true, new(1), `{}`, "")

	intPtr := func(n int) *int { return &n }

	// Link Kayak permit type to North Beach group (inherited by its descendants) and Beach permit type to Unit 5.
	if _, err := superPool.Exec(ctx,
		`INSERT INTO permit_type_inventory (tenant_id, permit_type_id, node_id) VALUES ($1, $2, $3)`,
		ptownID, ptKayakID, northBeachID,
	); err != nil {
		t.Fatal(err)
	}

	// Unit 1: "001%" under North Beach (inherited GPS, capacity=1, assigned to Alice w/ permit_vessels Sea Duck, traits with 0 & false).
	u1 := insertUnit(ptownID, ptownRootID, northBeachID, []uuid.UUID{ptownRootID, northBeachID}, "Slot One", "001%", true, intPtr(1), `{"level":"Bottom","width":0,"power":false}`, "")
	// Unit 2: "002" under North Beach > Rack A (own GPS point, open).
	u2 := insertUnit(ptownID, ptownRootID, rackAID, []uuid.UUID{ptownRootID, northBeachID, rackAID}, "Slot Two", "002", true, intPtr(1), `{"level":"Top","width":36,"power":true}`, "ST_SetSRID(ST_MakePoint(-70.182, 42.052), 4326)")
	// Unit 3: "003" under South Beach > Retired Shelf (u.active=true, retired by ancestor, no GPS).
	u3 := insertUnit(ptownID, ptownRootID, retiredShelfID, []uuid.UUID{ptownRootID, southBeachID, retiredShelfID}, "Slot Three", "003", true, intPtr(1), `{}`, "")
	// Unit 4: "004" directly under root, shared capacity=5 holding 2 permits (Bob and Clara).
	u4 := insertUnit(ptownID, ptownRootID, ptownRootID, rootPath, "Shared Bay", "004", true, intPtr(5), `{}`, "")
	// Unit 5: "005" under South Beach > Open Sand, unlimited (capacity=NULL), linked directly to Beach permit type.
	u5 := insertUnit(ptownID, ptownRootID, openSandID, []uuid.UUID{ptownRootID, southBeachID, openSandID}, "Sand Zone", "005", true, nil, `{}`, "")
	if _, err := superPool.Exec(ctx,
		`INSERT INTO permit_type_inventory (tenant_id, permit_type_id, node_id) VALUES ($1, $2, $3)`,
		ptownID, ptBeachID, u5,
	); err != nil {
		t.Fatal(err)
	}
	// Unit 6: "006" directly under root, self-retired (u.active=false).
	u6 := insertUnit(ptownID, ptownRootID, ptownRootID, rootPath, "Closed Spot", "006", false, intPtr(1), `{}`, "")

	// Units 7..28: 22 open units under North Beach > Rack A ("Zulu 01" .. "Zulu 22").
	for i := 1; i <= 22; i++ {
		_ = insertUnit(ptownID, ptownRootID, rackAID, []uuid.UUID{ptownRootID, northBeachID, rackAID}, fmt.Sprintf("Zulu %02d", i), "", true, intPtr(1), `{}`, "")
	}

	// Permits & vessel assignments:
	// u1: Alice Skipper, active permit PRM-101, 2027-09-30, approved permit_vessels = Sea Duck (14.5 ft).
	var p1ID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_number, status, inventory_unit_id, period_start, period_end)
		VALUES ($1, $2, $3, 'PRM-101', 'active', $4, '2027-01-01', '2027-09-30') RETURNING id`,
		ptownID, ptKayakID, alphaMemberID, u1,
	).Scan(&p1ID); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO permit_vessels (tenant_id, permit_id, vessel_id, status, is_primary)
		VALUES ($1, $2, $3, 'approved', true)`,
		ptownID, p1ID, vSeaDuck,
	); err != nil {
		t.Fatal(err)
	}

	// u4 (capacity=5): two active permits (Bob PRM-201 w/ app vessel ignored because capacity <> 1; Clara PRM-202 secondary holder).
	var appBravoID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, vessel_id, status)
		VALUES ($1, $2, $3, 2026001, $4, 'granted') RETURNING id`,
		ptownID, bravoMemberID, ptBeachID, vSharedIgnored,
	).Scan(&appBravoID); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id, permit_number, status, inventory_unit_id, period_end, created_at)
		VALUES
		  ($1, $2, $3, $4, 'PRM-201', 'active', $5, '2027-08-15', now() - interval '2 days'),
		  ($1, $2, NULL, $6, 'PRM-202', 'active', $5, '2027-10-15', now() - interval '1 day')`,
		ptownID, ptBeachID, appBravoID, bravoMemberID, u4, claraMemberID,
	); err != nil {
		t.Fatal(err)
	}

	admin := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, admin, "invdir-admin@ptown.test")

	getRecords := func(targetRoot uuid.UUID, qs string) (int, InventoryRecordsPage, ErrorResponse) {
		r := admin.do(http.MethodGet, fmt.Sprintf("/api/v1/admin/inventory/%s/records%s", targetRoot, qs), nil)
		defer r.Body.Close()
		var page InventoryRecordsPage
		var errResp ErrorResponse
		if r.StatusCode == http.StatusOK {
			if err := json.NewDecoder(r.Body).Decode(&page); err != nil {
				t.Fatalf("decode records %q: %v", qs, err)
			}
		} else {
			_ = json.NewDecoder(r.Body).Decode(&errResp)
		}
		return r.StatusCode, page, errResp
	}

	// 1. Default page 1 & page 2 across 28 units, view counts, and cross-tenant/non-root 404.
	code, p1, _ := getRecords(ptownRootID, "")
	if code != http.StatusOK {
		t.Fatalf("GET records default status = %d", code)
	}
	if len(p1.Items) != 25 || p1.Meta.Total != 28 || p1.Meta.From != 1 || p1.Meta.To != 25 {
		t.Fatalf("page1 len=%d meta=%+v, want len=25 total=28 from=1 to=25", len(p1.Items), p1.Meta)
	}
	if p1.Meta.ViewCounts["all"] != 28 || p1.Meta.ViewCounts["open"] != 25 || p1.Meta.ViewCounts["shared"] != 2 || p1.Meta.ViewCounts["retired"] != 2 {
		t.Fatalf("unexpected viewCounts: %+v", p1.Meta.ViewCounts)
	}
	if len(p1.TraitDefs) != 3 || len(p1.Sites) != 5 || len(p1.PermitTypes) != 2 {
		t.Fatalf("unexpected metadata lengths: traitDefs=%d sites=%d permitTypes=%d", len(p1.TraitDefs), len(p1.Sites), len(p1.PermitTypes))
	}
	if c, _, _ := getRecords(glouRootID, ""); c != http.StatusNotFound {
		t.Fatalf("foreign root status = %d, want 404", c)
	}
	if c, _, _ := getRecords(northBeachID, ""); c != http.StatusNotFound {
		t.Fatalf("group non-root status = %d, want 404", c)
	}

	code, p2, _ := getRecords(ptownRootID, "?page=2")
	if code != http.StatusOK || len(p2.Items) != 3 || p2.Meta.From != 26 || p2.Meta.To != 28 {
		t.Fatalf("page2 status=%d len=%d meta=%+v, want 3 items from 26..28", code, len(p2.Items), p2.Meta)
	}

	// 2. Inspect exact fields on u1..u6 from page 1.
	byID := map[uuid.UUID]InventoryRecordItem{}
	for _, it := range p1.Items {
		byID[it.Id] = it
	}
	item1 := byID[u1]
	if item1.Status != InventoryRecordStatusTaken || item1.GpsSource != InventoryRecordGpsSourceInherited || item1.GpsMissing || item1.MarkerPoint == nil {
		t.Fatalf("u1 status/gps mismatch: %+v", item1)
	}
	if item1.PathLabel != "North Beach" || item1.Holder == nil || item1.Holder.Name != "Alice Skipper" || item1.Holder.Email != "alpha-rack@ptown.test" || item1.Holder.Shared {
		t.Fatalf("u1 holder/path mismatch: %+v holder=%+v", item1, item1.Holder)
	}
	if item1.Vessel == nil || item1.Vessel.Name != "Sea Duck" || item1.Vessel.LengthFt == nil || *item1.Vessel.LengthFt != 14.5 {
		t.Fatalf("u1 vessel mismatch: %+v", item1.Vessel)
	}
	if item1.Traits["width"] != float64(0) || item1.Traits["power"] != false {
		t.Fatalf("u1 traits failed to preserve 0/false: %#v", item1.Traits)
	}
	if len(item1.PermitTypes) != 1 || item1.PermitTypes[0].Id != ptKayakID {
		t.Fatalf("u1 inherited permitTypes mismatch: %+v", item1.PermitTypes)
	}

	item2 := byID[u2]
	if item2.GpsSource != InventoryRecordGpsSourceOwn || item2.PathLabel != "North Beach › Rack A" || item2.Status != InventoryRecordStatusOpen {
		t.Fatalf("u2 own gps/path/status mismatch: %+v", item2)
	}

	item3 := byID[u3]
	if item3.Status != InventoryRecordStatusRetired || !item3.Active || item3.EffectiveActive || !item3.RetiredByAncestor || !item3.GpsMissing || item3.GpsSource != InventoryRecordGpsSourceNone || item3.MarkerPoint != nil {
		t.Fatalf("u3 ancestor-retired/missing-gps mismatch: %+v", item3)
	}

	item4 := byID[u4]
	if item4.Status != InventoryRecordStatusOpen || item4.HeldCount != 2 || item4.AvailableCount != 3 || item4.Holder == nil || !item4.Holder.Shared || item4.Vessel != nil {
		t.Fatalf("u4 shared unit mismatch: %+v holder=%+v vessel=%+v", item4, item4.Holder, item4.Vessel)
	}

	item5 := byID[u5]
	if !item5.Unlimited || item5.Status != InventoryRecordStatusOpen || item5.Capacity != 0 {
		t.Fatalf("u5 unlimited unit mismatch: %+v", item5)
	}

	item6 := byID[u6]
	if item6.Status != InventoryRecordStatusRetired || item6.Active || item6.EffectiveActive || item6.RetiredByAncestor {
		t.Fatalf("u6 self-retired mismatch: %+v", item6)
	}

	// 3. Special character search (% escaped), secondary holder search on shared unit, site, permitType, status, view, and sorting.
	_, qPct, _ := getRecords(ptownRootID, "?q=001%25")
	if len(qPct.Items) != 1 || qPct.Items[0].Id != u1 {
		t.Fatalf("q=001%% returned %d items, want only u1", len(qPct.Items))
	}
	_, qClara, _ := getRecords(ptownRootID, "?q=Clara")
	if len(qClara.Items) != 1 || qClara.Items[0].Id != u4 {
		t.Fatalf("q=Clara secondary holder returned %d items, want u4", len(qClara.Items))
	}
	_, qPRM202, _ := getRecords(ptownRootID, "?q=PRM-202")
	if len(qPRM202.Items) != 1 || qPRM202.Items[0].Id != u4 {
		t.Fatalf("q=PRM-202 secondary permit returned %d items, want u4", len(qPRM202.Items))
	}
	_, fSite, _ := getRecords(ptownRootID, "?site="+northBeachID.String())
	if fSite.Meta.Total != 24 { // u1 + u2 + 22 Zulus
		t.Fatalf("site=NorthBeach total = %d, want 24", fSite.Meta.Total)
	}
	_, fPT, _ := getRecords(ptownRootID, "?permitType="+ptBeachID.String())
	if fPT.Meta.Total != 1 || fPT.Items[0].Id != u5 {
		t.Fatalf("permitType=Beach total=%d items=%+v, want u5", fPT.Meta.Total, fPT.Items)
	}
	_, fStatus, _ := getRecords(ptownRootID, "?status=retired")
	if fStatus.Meta.Total != 2 {
		t.Fatalf("status=retired total=%d, want 2", fStatus.Meta.Total)
	}
	_, vShared, _ := getRecords(ptownRootID, "?view=shared")
	if vShared.Meta.Total != 2 {
		t.Fatalf("view=shared total=%d, want 2", vShared.Meta.Total)
	}
	_, sortHolder, _ := getRecords(ptownRootID, "?sort=holder&dir=asc")
	if sortHolder.Items[0].Id != u1 { // Alice Skipper before Bob Mariner (NULLS LAST)
		t.Fatalf("sort=holder asc first = %s, want u1 (Alice)", sortHolder.Items[0].Id)
	}
	_, sortTerm, _ := getRecords(ptownRootID, "?sort=term&dir=asc")
	if sortTerm.Items[0].Id != u4 { // Bob's 2027-08-15 before Alice's 2027-09-30
		t.Fatalf("sort=term asc first = %s, want u4 (2027-08-15)", sortTerm.Items[0].Id)
	}

	// 4. Unpaged admin tree & public available endpoints remain intact (and public never leaks holders).
	adminTreeRes := admin.do(http.MethodGet, "/api/v1/admin/inventory/"+ptownRootID.String(), nil)
	if adminTreeRes.StatusCode != http.StatusOK {
		t.Fatalf("GET unpaged /admin/inventory/{rootId} status = %d", adminTreeRes.StatusCode)
	}
	adminTreeRes.Body.Close()

	pubClient := newPrefTestClient(t, addr, "ptown")
	pubAvailRes := pubClient.do(http.MethodGet, "/api/v1/inventory/available", nil)
	if pubAvailRes.StatusCode != http.StatusOK {
		t.Fatalf("GET public /inventory/available status = %d", pubAvailRes.StatusCode)
	}
	var pubAvailRaw []map[string]any
	if err := json.NewDecoder(pubAvailRes.Body).Decode(&pubAvailRaw); err != nil {
		t.Fatal(err)
	}
	pubAvailRes.Body.Close()
	pubBytes, _ := json.Marshal(pubAvailRaw)
	if strings.Contains(string(pubBytes), "alpha-rack@ptown.test") || strings.Contains(string(pubBytes), "Alice Skipper") {
		t.Fatalf("public inventory leaked holder data: %s", string(pubBytes))
	}

	// 5. Table preferences round-trip for "places".
	putBody := map[string]any{
		"schemaVersion": 1,
		"columns": map[string]any{
			"order":  []string{"place", "status", "level", "width", "power", "holder", "term", "vessel", "permitTypes"},
			"hidden": []string{"holder", "term", "vessel", "permitTypes"},
		},
		"density":    "compact",
		"activeView": "open",
	}
	putRes := admin.do(http.MethodPut, "/api/v1/admin/table-preferences/places", putBody)
	if putRes.StatusCode != http.StatusOK {
		t.Fatalf("PUT table-preferences/places status = %d", putRes.StatusCode)
	}
	putRes.Body.Close()

	getPrefsRes := admin.do(http.MethodGet, "/api/v1/admin/table-preferences", nil)
	if getPrefsRes.StatusCode != http.StatusOK {
		t.Fatalf("GET table-preferences status = %d", getPrefsRes.StatusCode)
	}
	var prefsList ListTablePreferences200JSONResponse
	if err := json.NewDecoder(getPrefsRes.Body).Decode(&prefsList); err != nil {
		t.Fatal(err)
	}
	getPrefsRes.Body.Close()
	foundPlaces := false
	for _, p := range prefsList.Items {
		if p.ListKey == "places" && p.Density == Compact && p.ActiveView != nil && *p.ActiveView == "open" {
			foundPlaces = true
		}
	}
	if !foundPlaces {
		t.Fatalf("places preference not found after PUT: %+v", prefsList.Items)
	}

	delRes := admin.do(http.MethodDelete, "/api/v1/admin/table-preferences/places", nil)
	if delRes.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE table-preferences/places status = %d", delRes.StatusCode)
	}
	delRes.Body.Close()
}

func TestInventoryPlaceDetailPreDBGuards(t *testing.T) {
	t.Parallel()
	s := &Server{}
	nodeID := openapi_types.UUID(uuid.New())

	// 401 without identity before DB access.
	res, err := s.GetInventoryPlaceDetail(context.Background(), GetInventoryPlaceDetailRequestObject{Id: nodeID})
	if err != nil {
		t.Fatalf("unauthed GetInventoryPlaceDetail err: %v", err)
	}
	if _, ok := res.(GetInventoryPlaceDetail401Response); !ok {
		t.Fatalf("unauthed response = %T, want 401", res)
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
	res, err = s.GetInventoryPlaceDetail(custCtx, GetInventoryPlaceDetailRequestObject{Id: nodeID})
	if err != nil {
		t.Fatalf("customer GetInventoryPlaceDetail err: %v", err)
	}
	if _, ok := res.(GetInventoryPlaceDetail403Response); !ok {
		t.Fatalf("customer response = %T, want 403", res)
	}
}

func TestInventoryPlaceDetailE2E(t *testing.T) {
	addr, superDSN, server, store, ptownID, glouID := setupTablePrefsEnv(t)
	server.inventory = inventory.NewService(store)
	server.attachments = attachments.NewService(store, nil)
	ctx := context.Background()

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	// Seed admin and applicant identities/memberships.
	adminID := seedIdentityWithPassword(t, superPool, "placedet-admin@ptown.test", "Harbor Admin", false)
	holderAlphaID := seedIdentityWithPassword(t, superPool, "alice-detail@ptown.test", "Alice Skipper", false)
	if _, err := superPool.Exec(ctx, `UPDATE identities SET phone = '+15085550101' WHERE id = $1`, holderAlphaID); err != nil {
		t.Fatal(err)
	}
	holderBravoID := seedIdentityWithPassword(t, superPool, "bob-detail@ptown.test", "Bob Mariner", false)
	holderClaraID := seedIdentityWithPassword(t, superPool, "clara-detail@ptown.test", "Clara Captain", false)
	holderDanID := seedIdentityWithPassword(t, superPool, "dan-detail@ptown.test", "Dan Rower", false)

	var alphaMemberID, bravoMemberID, claraMemberID, danMemberID uuid.UUID
	if _, err := superPool.Exec(ctx,
		`INSERT INTO users (tenant_id, identity_id, role, status) VALUES ($1, $2, 'admin', 'active')`,
		ptownID, adminID,
	); err != nil {
		t.Fatal(err)
	}
	for _, m := range []struct {
		ident uuid.UUID
		out   *uuid.UUID
	}{
		{holderAlphaID, &alphaMemberID},
		{holderBravoID, &bravoMemberID},
		{holderClaraID, &claraMemberID},
		{holderDanID, &danMemberID},
	} {
		if err := superPool.QueryRow(ctx,
			`INSERT INTO users (tenant_id, identity_id, role, status) VALUES ($1, $2, 'user', 'active') RETURNING id`,
			ptownID, m.ident,
		).Scan(m.out); err != nil {
			t.Fatal(err)
		}
	}

	// Seed vessel type and vessels.
	var vtID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO vessel_types (tenant_id, name, slug) VALUES ($1, 'Kayak', 'kayak') RETURNING id`,
		ptownID,
	).Scan(&vtID); err != nil {
		t.Fatal(err)
	}
	insertVessel := func(identID uuid.UUID, name string, loa float64) uuid.UUID {
		var vid uuid.UUID
		if err := superPool.QueryRow(ctx, `
			INSERT INTO vessels (origin_tenant_id, identity_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
			VALUES ($1, $2, $3, 'Kayak', 'kayak', $4, $5) RETURNING id`,
			ptownID, identID, vtID, name, loa,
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
	vSeaDuck := insertVessel(holderAlphaID, "Sea Duck", 14.5)
	vMarlin := insertVessel(holderBravoID, "Marlin Craft", 16.0)
	vSkiff := insertVessel(holderClaraID, "Harbor Skiff", 13.0)

	// Seed GL code and permit type linked to North Beach.
	var glID, ptKayakID, ptBeachID uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code, description) VALUES ($1, '4200', 'Storage') RETURNING id`, ptownID).Scan(&glID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_types (tenant_id, gl_code_id, name, slug, price_cents, spatial_mode, active) VALUES ($1, $2, 'Kayak Rack Permit', 'kayak-rack-det', 2500, 'inventory', true) RETURNING id`,
		ptownID, glID,
	).Scan(&ptKayakID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_types (tenant_id, gl_code_id, name, slug, price_cents, spatial_mode, active) VALUES ($1, $2, 'Beach Zone Permit', 'beach-zone-det', 3500, 'inventory', true) RETURNING id`,
		ptownID, glID,
	).Scan(&ptBeachID); err != nil {
		t.Fatal(err)
	}

	ptownRootID := uuid.New()
	glouRootID := uuid.New()
	if _, err := superPool.Exec(ctx, `
		INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name, code, slug, position, active, shares_location, capacity)
		VALUES
		  ($1, $2, NULL, $1, ARRAY[$1]::uuid[], 'group', 'Kayak Racks', '', 'kayak-racks', 0, true, false, 1),
		  ($3, $4, NULL, $3, ARRAY[$3]::uuid[], 'group', 'Glou Root', '', 'glou-root', 0, true, false, 1)`,
		ptownRootID, ptownID, glouRootID, glouID,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO inventory_trait_defs (tenant_id, root_id, key, label, field_type, options, position)
		VALUES
		  ($1, $2, 'level', 'Level', 'text', '[]'::jsonb, 0),
		  ($1, $2, 'width', 'Width (in)', 'number', '[]'::jsonb, 1),
		  ($1, $2, 'power', 'Power', 'boolean', '[]'::jsonb, 2)`,
		ptownID, ptownRootID,
	); err != nil {
		t.Fatal(err)
	}

	insertGroup := func(tid, rootID, parentID uuid.UUID, parentPath []uuid.UUID, name string, active, sharesLoc bool, geomSQL string) uuid.UUID {
		gid := uuid.New()
		path := append(append([]uuid.UUID{}, parentPath...), gid)
		var q string
		if geomSQL != "" {
			q = fmt.Sprintf(`
				INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name, active, shares_location, geom, capacity)
				VALUES ($1, $2, $3, $4, $5, 'group', $6, $7, $8, %s, 1)`, geomSQL)
		} else {
			q = `
				INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name, active, shares_location, capacity)
				VALUES ($1, $2, $3, $4, $5, 'group', $6, $7, $8, 1)`
		}
		if _, err := superPool.Exec(ctx, q, gid, tid, parentID, rootID, path, name, active, sharesLoc); err != nil {
			t.Fatal(err)
		}
		return gid
	}

	insertUnit := func(tid, rootID, parentID uuid.UUID, parentPath []uuid.UUID, name, code string, active bool, capVal *int, traitsJSON string, geomSQL string, deleted bool) uuid.UUID {
		uid := uuid.New()
		path := append(append([]uuid.UUID{}, parentPath...), uid)
		removedExpr := "NULL"
		if deleted {
			removedExpr = "now()"
		}
		if geomSQL != "" {
			q := fmt.Sprintf(`
				INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name, code, active, capacity, traits, geom, removed_at)
				VALUES ($1, $2, $3, $4, $5, 'unit', $6, $7, $8, $9, $10::jsonb, %s, %s)`, geomSQL, removedExpr)
			if _, err := superPool.Exec(ctx, q, uid, tid, parentID, rootID, path, name, code, active, capVal, traitsJSON); err != nil {
				t.Fatal(err)
			}
		} else {
			q := fmt.Sprintf(`
				INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name, code, active, capacity, traits, removed_at)
				VALUES ($1, $2, $3, $4, $5, 'unit', $6, $7, $8, $9, $10::jsonb, %s)`, removedExpr)
			if _, err := superPool.Exec(ctx, q, uid, tid, parentID, rootID, path, name, code, active, capVal, traitsJSON); err != nil {
				t.Fatal(err)
			}
		}
		return uid
	}

	rootPath := []uuid.UUID{ptownRootID}
	northBeachID := insertGroup(ptownID, ptownRootID, ptownRootID, rootPath, "North Beach", true, true, "ST_SetSRID(ST_MakePoint(-70.181, 42.051), 4326)")
	rackAID := insertGroup(ptownID, ptownRootID, northBeachID, []uuid.UUID{ptownRootID, northBeachID}, "Rack A", true, false, "")
	southBeachID := insertGroup(ptownID, ptownRootID, ptownRootID, rootPath, "South Beach", true, false, "")
	retiredShelfID := insertGroup(ptownID, ptownRootID, southBeachID, []uuid.UUID{ptownRootID, southBeachID}, "Retired Shelf", false, false, "")

	if _, err := superPool.Exec(ctx,
		`INSERT INTO permit_type_inventory (tenant_id, permit_type_id, node_id) VALUES ($1, $2, $3), ($1, $4, $3)`,
		ptownID, ptKayakID, northBeachID, ptBeachID,
	); err != nil {
		t.Fatal(err)
	}

	intPtr := func(n int) *int { return &n }

	// u1: Occupied single spot under North Beach > Rack A (inherited GPS from North Beach, 0 & false traits).
	u1 := insertUnit(ptownID, ptownRootID, rackAID, []uuid.UUID{ptownRootID, northBeachID, rackAID}, "Slot One", "001", true, intPtr(1), `{"level":"Bottom","width":0,"power":false}`, "", false)
	// uShared: Shared bay capacity 5 with 2 active holders + approved permit_vessels.
	uShared := insertUnit(ptownID, ptownRootID, ptownRootID, rootPath, "Shared Bay", "004", true, intPtr(5), `{}`, "", false)
	// uRetired: Unit active=true under retired ancestor shelf, still holding an active permit.
	uRetired := insertUnit(ptownID, ptownRootID, retiredShelfID, []uuid.UUID{ptownRootID, southBeachID, retiredShelfID}, "Slot Three", "003", true, intPtr(1), `{}`, "", false)
	// uOpenNoGPS: Unlimited capacity, no GPS point anywhere in hierarchy.
	uOpenNoGPS := insertUnit(ptownID, ptownRootID, southBeachID, []uuid.UUID{ptownRootID, southBeachID}, "Sand Zone", "005", true, nil, `{}`, "", false)
	// uDeleted: Soft-deleted unit (must 404).
	uDeleted := insertUnit(ptownID, ptownRootID, ptownRootID, rootPath, "Gone Spot", "999", true, intPtr(1), `{}`, "", true)
	// uForeign: Foreign tenant unit (must 404).
	uForeign := insertUnit(glouID, glouRootID, glouRootID, []uuid.UUID{glouRootID}, "Glou Spot", "G-01", true, intPtr(1), `{}`, "", false)

	// Permits, applications, photo attachment, and activity on u1.
	var p1ActiveID, p1PastID, app1PendingID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_number, status, inventory_unit_id, period_start, period_end)
		VALUES ($1, $2, $3, 'PRM-101', 'active', $4, '2027-01-01', '2027-09-30') RETURNING id`,
		ptownID, ptKayakID, alphaMemberID, u1,
	).Scan(&p1ActiveID); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO permit_vessels (tenant_id, permit_id, vessel_id, status, is_primary)
		VALUES ($1, $2, $3, 'approved', true)`,
		ptownID, p1ActiveID, vSeaDuck,
	); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_number, status, inventory_unit_id, period_start, period_end)
		VALUES ($1, $2, $3, 'PRM-099', 'expired', $4, '2026-01-01', '2026-09-30') RETURNING id`,
		ptownID, ptKayakID, alphaMemberID, u1,
	).Scan(&p1PastID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, vessel_id, inventory_unit_id, status)
		VALUES ($1, $2, $3, 2026042, $4, $5, 'submitted') RETURNING id`,
		ptownID, danMemberID, ptKayakID, vSkiff, u1,
	).Scan(&app1PendingID); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO attachments (id, tenant_id, entity_type, entity_id, scope, caption, storage_key, thumb_storage_key, content_type, size_bytes, width, height, uploaded_by_identity_id)
		VALUES ($1, $2, 'inventory_node', $3, 'unit', 'Rack end view', 'ptown/inv/u1.jpg', 'ptown/inv/u1-thumb.jpg', 'image/jpeg', 2048, 800, 600, $4)`,
		uuid.New(), ptownID, u1, adminID,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO activity_feed (tenant_id, kind, category, prominence, actor_kind, actor_identity_id, actor_name, subject_user_id, subject_name, permit_id, summary, detail)
		VALUES
		  ($1, 'permit.issued', 'permits', 'major', 'staff', $2, 'Harbor Admin', $3, 'Alice Skipper', $4, 'Issued permit PRM-101 for Slot One', '{}'::jsonb),
		  ($1, 'setup.inventory', 'setup', 'minor', 'staff', $2, 'Harbor Admin', NULL, '', NULL, 'Updated traits on Slot One', jsonb_build_object('nodeId', $5::text))`,
		ptownID, adminID, alphaMemberID, p1ActiveID, u1,
	); err != nil {
		t.Fatal(err)
	}

	// Shared bay uShared: two active permits, each with approved vessel.
	var pShared1ID, pShared2ID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_number, status, inventory_unit_id, period_end, created_at)
		VALUES ($1, $2, $3, 'PRM-201', 'active', $4, '2027-08-15', now() - interval '2 days') RETURNING id`,
		ptownID, ptBeachID, bravoMemberID, uShared,
	).Scan(&pShared1ID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_number, status, inventory_unit_id, period_end, created_at)
		VALUES ($1, $2, $3, 'PRM-202', 'active', $4, '2027-10-15', now() - interval '1 day') RETURNING id`,
		ptownID, ptBeachID, claraMemberID, uShared,
	).Scan(&pShared2ID); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO permit_vessels (tenant_id, permit_id, vessel_id, status, is_primary)
		VALUES
		  ($1, $2, $3, 'approved', true),
		  ($1, $4, $5, 'approved', true)`,
		ptownID, pShared1ID, vMarlin, pShared2ID, vSkiff,
	); err != nil {
		t.Fatal(err)
	}

	// Retired-ancestor unit uRetired still holds an active permit.
	if _, err := superPool.Exec(ctx, `
		INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_number, status, inventory_unit_id, period_end)
		VALUES ($1, $2, $3, 'PRM-301', 'active', $4, '2027-12-31')`,
		ptownID, ptKayakID, danMemberID, uRetired,
	); err != nil {
		t.Fatal(err)
	}

	admin := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, admin, "placedet-admin@ptown.test")

	getDetail := func(nodeID uuid.UUID) (int, InventoryPlaceDetail) {
		r := admin.do(http.MethodGet, fmt.Sprintf("/api/v1/admin/inventory/nodes/%s/detail", nodeID), nil)
		defer r.Body.Close()
		var out InventoryPlaceDetail
		if r.StatusCode == http.StatusOK {
			if err := json.NewDecoder(r.Body).Decode(&out); err != nil {
				t.Fatalf("decode place detail %s: %v", nodeID, err)
			}
		}
		return r.StatusCode, out
	}

	// 1. 404 cases: group node, deleted unit, foreign-tenant unit.
	for _, tc := range []struct {
		name string
		id   uuid.UUID
	}{
		{"group node", northBeachID},
		{"soft-deleted unit", uDeleted},
		{"foreign-tenant unit", uForeign},
	} {
		if code, _ := getDetail(tc.id); code != http.StatusNotFound {
			t.Fatalf("%s detail status = %d, want 404", tc.name, code)
		}
	}

	// 2. Occupied single spot u1: hierarchy, inherited GPS, traits, permits, pending app, photo, activity.
	code, d1 := getDetail(u1)
	if code != http.StatusOK {
		t.Fatalf("u1 detail status = %d, want 200", code)
	}
	if d1.Node.Id != u1 || d1.Node.Status != InventoryRecordStatusTaken || d1.Node.PathLabel != "Kayak Racks › North Beach › Rack A › 001" {
		t.Fatalf("u1 node header mismatch: %+v", d1.Node)
	}
	if len(d1.Node.Ancestors) != 4 || d1.Node.Ancestors[0].Name != "Kayak Racks" || d1.Node.Ancestors[1].Name != "North Beach" || d1.Node.Ancestors[2].Name != "Rack A" || d1.Node.Ancestors[3].Name != "Slot One" {
		t.Fatalf("u1 ancestors = %+v, want [Kayak Racks, North Beach, Rack A, Slot One]", d1.Node.Ancestors)
	}
	if d1.Node.GpsMissing || d1.Node.GpsSource != InventoryRecordGpsSourceInherited || d1.Node.MarkerPoint == nil || d1.Node.InheritedFromName == nil || *d1.Node.InheritedFromName != "North Beach" {
		t.Fatalf("u1 GPS inheritance mismatch: %+v", d1.Node)
	}
	if d1.Node.Traits["width"] != float64(0) || d1.Node.Traits["power"] != false || d1.Node.Traits["level"] != "Bottom" {
		t.Fatalf("u1 traits mismatch: %#v", d1.Node.Traits)
	}
	if len(d1.Node.Photos) != 1 || d1.Node.Photos[0].Caption != "Rack end view" {
		t.Fatalf("u1 photos = %+v, want 1 photo", d1.Node.Photos)
	}
	if len(d1.ActivePermits) != 1 || d1.ActivePermits[0].PermitNumber != "PRM-101" || d1.ActivePermits[0].HolderEmail != "alice-detail@ptown.test" || d1.ActivePermits[0].HolderPhone != "+15085550101" {
		t.Fatalf("u1 activePermits mismatch: %+v", d1.ActivePermits)
	}
	if len(d1.PastPermits) != 1 || d1.PastPermits[0].PermitNumber != "PRM-099" {
		t.Fatalf("u1 pastPermits mismatch: %+v", d1.PastPermits)
	}
	if len(d1.PendingApplications) != 1 || d1.PendingApplications[0].ApplicationNumber != 2026042 || d1.PendingApplications[0].ApplicantEmail != "dan-detail@ptown.test" {
		t.Fatalf("u1 pendingApplications mismatch: %+v", d1.PendingApplications)
	}
	if len(d1.Vessels) != 1 || d1.Vessels[0].Name != "Sea Duck" || d1.Vessels[0].LengthFt == nil || *d1.Vessels[0].LengthFt != 14.5 {
		t.Fatalf("u1 vessels mismatch: %+v", d1.Vessels)
	}
	if len(d1.Activity) < 2 {
		t.Fatalf("u1 activity len = %d, want at least 2 (permit + setup.inventory)", len(d1.Activity))
	}
	foundSetup := false
	for _, a := range d1.Activity {
		if a.Kind == "setup.inventory" {
			foundSetup = true
		}
	}
	if !foundSetup {
		t.Fatalf("u1 activity missing setup.inventory row: %+v", d1.Activity)
	}
	if len(d1.PermitTypes) != 2 || len(d1.TraitDefs) != 3 {
		t.Fatalf("u1 permitTypes=%d traitDefs=%d, want 2 and 3", len(d1.PermitTypes), len(d1.TraitDefs))
	}

	// 3. Shared unit uShared: both active holders and both vessels returned.
	code, dShared := getDetail(uShared)
	if code != http.StatusOK {
		t.Fatalf("uShared detail status = %d", code)
	}
	if dShared.Node.Status != InventoryRecordStatusOpen || dShared.Node.Capacity != 5 || dShared.Node.HeldCount != 2 || dShared.Node.AvailableCount != 3 {
		t.Fatalf("uShared capacity mismatch: %+v", dShared.Node)
	}
	if len(dShared.ActivePermits) != 2 {
		t.Fatalf("uShared activePermits len = %d, want 2", len(dShared.ActivePermits))
	}
	if len(dShared.Vessels) != 2 {
		t.Fatalf("uShared vessels len = %d, want 2", len(dShared.Vessels))
	}

	// 4. Ancestor-retired unit uRetired preserves active permit and retiredAncestorName.
	code, dRetired := getDetail(uRetired)
	if code != http.StatusOK {
		t.Fatalf("uRetired detail status = %d", code)
	}
	if dRetired.Node.Status != InventoryRecordStatusRetired || !dRetired.Node.Active || dRetired.Node.EffectiveActive || !dRetired.Node.RetiredByAncestor || dRetired.Node.RetiredAncestorName == nil || *dRetired.Node.RetiredAncestorName != "Retired Shelf" {
		t.Fatalf("uRetired status/ancestor mismatch: %+v", dRetired.Node)
	}
	if len(dRetired.ActivePermits) != 1 || dRetired.ActivePermits[0].PermitNumber != "PRM-301" {
		t.Fatalf("uRetired activePermits = %+v, want PRM-301", dRetired.ActivePermits)
	}

	// 5. Unlimited open unit uOpenNoGPS has gpsMissing=true, gpsSource=none, markerPoint=nil.
	code, dOpen := getDetail(uOpenNoGPS)
	if code != http.StatusOK {
		t.Fatalf("uOpenNoGPS detail status = %d", code)
	}
	if !dOpen.Node.Unlimited || dOpen.Node.Status != InventoryRecordStatusOpen || !dOpen.Node.GpsMissing || dOpen.Node.GpsSource != InventoryRecordGpsSourceNone || dOpen.Node.MarkerPoint != nil {
		t.Fatalf("uOpenNoGPS mismatch: %+v", dOpen.Node)
	}

	// 6. Public /inventory/available remains PII-free.
	pubClient := newPrefTestClient(t, addr, "ptown")
	pubAvailRes := pubClient.do(http.MethodGet, "/api/v1/inventory/available", nil)
	if pubAvailRes.StatusCode != http.StatusOK {
		t.Fatalf("GET public /inventory/available status = %d", pubAvailRes.StatusCode)
	}
	var pubAvailRaw []map[string]any
	if err := json.NewDecoder(pubAvailRes.Body).Decode(&pubAvailRaw); err != nil {
		t.Fatal(err)
	}
	pubAvailRes.Body.Close()
	pubBytes, _ := json.Marshal(pubAvailRaw)
	if strings.Contains(string(pubBytes), "alice-detail@ptown.test") || strings.Contains(string(pubBytes), "Alice Skipper") {
		t.Fatalf("public inventory leaked holder data: %s", string(pubBytes))
	}
}

