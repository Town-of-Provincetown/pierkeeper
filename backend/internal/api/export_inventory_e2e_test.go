package api

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	csvexport "github.com/Town-of-Provincetown/pierkeeper/backend/internal/csv"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/inventory"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

func TestExportInventoryRecordsPreDBGuards(t *testing.T) {
	t.Parallel()
	s := &Server{}
	validRootID := uuid.New()

	callHandler := func(ctx context.Context, rawRootID string) *httptest.ResponseRecorder {
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("rootId", rawRootID)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/inventory/"+rawRootID+"/records/export", strings.NewReader("{}"))
		req = req.WithContext(context.WithValue(ctx, chi.RouteCtxKey, rctx))
		rec := httptest.NewRecorder()
		s.handleExportInventoryRecordsCSV(rec, req)
		return rec
	}

	// Missing tenant returns 404 before DB access.
	rec := callHandler(context.Background(), validRootID.String())
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing tenant status = %d, want 404", rec.Code)
	}

	tid := uuid.New()
	tenantCtx := tenancy.WithTenant(context.Background(), &tenancy.Tenant{ID: tid, Slug: "ptown"})

	// Missing identity returns 401 before DB access.
	rec = callHandler(tenantCtx, validRootID.String())
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", rec.Code)
	}

	// Non-admin customer returns 403 before DB access.
	custCtx := auth.WithIdentity(tenantCtx, &auth.Identity{
		IdentityID:   uuid.New(),
		MembershipID: uuid.New(),
		TenantID:     tid,
		Role:         "user",
	})
	rec = callHandler(custCtx, validRootID.String())
	if rec.Code != http.StatusForbidden {
		t.Fatalf("customer status = %d, want 403", rec.Code)
	}

	// Invalid rootId and nil UUID return 400 with field="rootId" before DB access.
	adminCtx := auth.WithIdentity(tenantCtx, &auth.Identity{
		IdentityID:   uuid.New(),
		MembershipID: uuid.New(),
		TenantID:     tid,
		Role:         "admin",
	})
	for _, bad := range []string{"not-a-uuid", uuid.Nil.String(), ""} {
		rec = callHandler(adminCtx, bad)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("rootId=%q status = %d, want 400", bad, rec.Code)
		}
		var errResp ErrorResponse
		if err := json.NewDecoder(rec.Body).Decode(&errResp); err != nil {
			t.Fatalf("decode error for rootId=%q: %v", bad, err)
		}
		if errResp.Field == nil || *errResp.Field != "rootId" {
			t.Fatalf("rootId=%q field = %v, want %q", bad, errResp.Field, "rootId")
		}
	}
}

func TestExportInventoryRecordsHelpers(t *testing.T) {
	t.Parallel()

	// Filename rules with and without root slug.
	if got := inventoryExportFilename("ptown", "kayak-racks"); got != "ptown-kayak-racks-records.csv" {
		t.Fatalf("filename(ptown, kayak-racks) = %q", got)
	}
	if got := inventoryExportFilename("ptown", ""); got != "ptown-inventory.csv" {
		t.Fatalf("filename(ptown, '') = %q", got)
	}
	if got := inventoryExportFilename("", "kayak-racks"); got != "kayak-racks-records.csv" {
		t.Fatalf("filename('', kayak-racks) = %q", got)
	}
	if got := inventoryExportFilename("", ""); got != "inventory.csv" {
		t.Fatalf("filename('', '') = %q", got)
	}

	// Configured-only trait value formatting keeps 0 and false distinct from blank.
	traits := map[string]any{
		"level":   "Top",
		"Width":   float64(0),
		"negZero": math.Copysign(0, -1),
		"power":   false,
		"nanVal":  math.NaN(),
		"objVal":  map[string]any{"nested": true},
		"notes":   "PRIVATE",
	}
	if got := inventoryExportFormatTrait(traits, nil); got != "" {
		t.Fatalf("unconfigured trait = %q, want blank", got)
	}
	if got := inventoryExportFormatTrait(traits, &gen.ListInventoryTraitDefsRow{Key: "width"}); got != "0" {
		t.Fatalf("width=0 trait = %q, want \"0\"", got)
	}
	if got := inventoryExportFormatTrait(traits, &gen.ListInventoryTraitDefsRow{Key: "negZero"}); got != "0" {
		t.Fatalf("negZero trait = %q, want \"0\"", got)
	}
	if got := inventoryExportFormatTrait(traits, &gen.ListInventoryTraitDefsRow{Key: "power"}); got != "No" {
		t.Fatalf("power=false trait = %q, want \"No\"", got)
	}
	if got := inventoryExportFormatTrait(traits, &gen.ListInventoryTraitDefsRow{Key: "missing"}); got != "" {
		t.Fatalf("missing trait = %q, want blank", got)
	}
	if got := inventoryExportFormatTrait(traits, &gen.ListInventoryTraitDefsRow{Key: "nanVal"}); got != "" {
		t.Fatalf("nan trait = %q, want blank", got)
	}
	if got := inventoryExportFormatTrait(traits, &gen.ListInventoryTraitDefsRow{Key: "objVal"}); got != "" {
		t.Fatalf("object trait = %q, want blank", got)
	}

	// Capacity edge cases for unlimited zero permits and full shared units.
	if got := inventoryExportFormatStatus(gen.ExportInventoryRecordsRow{DerivedStatus: "open", Unlimited: true, HeldCount: 0}); got != "No limit · 0 permits" {
		t.Fatalf("unlimited 0 status = %q, want %q", got, "No limit · 0 permits")
	}
	if got := inventoryExportFormatStatus(gen.ExportInventoryRecordsRow{DerivedStatus: "taken", UnitCapacity: 5, HeldCount: 5}); got != "0 of 5 open" {
		t.Fatalf("full shared status = %q, want %q", got, "0 of 5 open")
	}

	// Filter parser validation checks.
	defaults, err := inventoryExportParseFilters(nil)
	if err != nil {
		t.Fatalf("inventoryExportParseFilters(nil) err: %v", err)
	}
	if defaults.view != "all" || defaults.sortKey != "place" || defaults.sortDir != "asc" {
		t.Fatalf("unexpected defaults: %+v", defaults)
	}

	for _, tc := range []struct {
		name   string
		filter *csvexport.Filter
		field  string
	}{
		{"bad view", &csvexport.Filter{View: "bogus"}, "filters.view"},
		{"bad sortBy", &csvexport.Filter{SortBy: "notes"}, "filters.sortBy"},
		{"bad sortDir", &csvexport.Filter{SortDir: "sideways"}, "filters.sortDir"},
		{"unknown criterion", &csvexport.Filter{Criteria: map[string]any{"notes": "x"}}, "filters.criteria.notes"},
		{"bad site uuid", &csvexport.Filter{Criteria: map[string]any{"site": "not-uuid"}}, "filters.criteria.site"},
		{"nil site uuid", &csvexport.Filter{Criteria: map[string]any{"site": uuid.Nil.String()}}, "filters.criteria.site"},
		{"non-string site", &csvexport.Filter{Criteria: map[string]any{"site": 123}}, "filters.criteria.site"},
		{"bad permitType uuid", &csvexport.Filter{Criteria: map[string]any{"permitType": "bad"}}, "filters.criteria.permitType"},
		{"bad status", &csvexport.Filter{Criteria: map[string]any{"status": "archived"}}, "filters.criteria.status"},
	} {
		_, fErr := inventoryExportParseFilters(tc.filter)
		if fErr == nil {
			t.Fatalf("%s: expected error, got nil", tc.name)
		}
		ve, ok := fErr.(*csvexport.ValidationError)
		if !ok {
			t.Fatalf("%s: err type = %T, want *csv.ValidationError", tc.name, fErr)
		}
		if ve.Field != tc.field {
			t.Fatalf("%s: field = %q, want %q", tc.name, ve.Field, tc.field)
		}
	}
}

func TestExportInventoryRecordsE2E(t *testing.T) {
	addr, superDSN, server, store, ptownID, glouID := setupTablePrefsEnv(t)
	server.inventory = inventory.NewService(store)
	ctx := context.Background()

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	// Seed staff, non-admin customer, platform superuser, foreign admin, and permit holders.
	adminID := seedIdentityWithPassword(t, superPool, "invexp-admin@ptown.test", "Harbor Admin", false)
	customerID := seedIdentityWithPassword(t, superPool, "invexp-user@ptown.test", "Plain Resident", false)
	superUserID := seedIdentityWithPassword(t, superPool, "invexp-super@harbor.app", "Platform Super", true)
	glouAdminID := seedIdentityWithPassword(t, superPool, "invexp-admin@glou.test", "Glou Admin", false)
	holderAlphaID := seedIdentityWithPassword(t, superPool, "alpha-exp@ptown.test", "Alice Skipper", false)
	holderBravoID := seedIdentityWithPassword(t, superPool, "bravo-exp@ptown.test", "Bob Mariner", false)
	holderClaraID := seedIdentityWithPassword(t, superPool, "clara-exp@ptown.test", "Clara Captain", false)
	holderFormulaID := seedIdentityWithPassword(t, superPool, "formula-exp@ptown.test", "=CMD|' /C calc'!A0", false)
	_ = superUserID

	var alphaMemberID, bravoMemberID, claraMemberID, formulaMemberID uuid.UUID
	if _, err := superPool.Exec(ctx,
		`INSERT INTO users (tenant_id, identity_id, role, status) VALUES
		  ($1, $2, 'admin', 'active'),
		  ($1, $3, 'user', 'active'),
		  ($4, $5, 'admin', 'active')`,
		ptownID, adminID, customerID, glouID, glouAdminID,
	); err != nil {
		t.Fatalf("seed memberships: %v", err)
	}
	for _, m := range []struct {
		ident uuid.UUID
		out   *uuid.UUID
	}{
		{holderAlphaID, &alphaMemberID},
		{holderBravoID, &bravoMemberID},
		{holderClaraID, &claraMemberID},
		{holderFormulaID, &formulaMemberID},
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
	vSharedIgnored := insertVessel(holderBravoID, "Shared Ignored Craft", 16.0)
	vFormulaBoat := insertVessel(holderFormulaID, "+Formula Boat", 12.0)

	// Removed vessel linked to uOpenEnded must stay hidden in exports.
	var vRemovedCraft uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO vessels (origin_tenant_id, identity_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft, removed_at)
		VALUES ($1, $2, $3, 'Kayak', 'kayak', 'Removed Craft', 15.0, now()) RETURNING id`,
		ptownID, holderClaraID, vtID,
	).Scan(&vRemovedCraft); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx,
		`INSERT INTO tenant_vessel_registrations (tenant_id, vessel_id) VALUES ($1, $2)`,
		ptownID, vRemovedCraft,
	); err != nil {
		t.Fatal(err)
	}

	// Foreign-only vessel with no town usage in ptown must never leak.
	var glouVTID, vForeignOnly uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO vessel_types (tenant_id, name, slug) VALUES ($1, 'Skiff', 'skiff') RETURNING id`,
		glouID,
	).Scan(&glouVTID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO vessels (origin_tenant_id, identity_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		VALUES ($1, $2, $3, 'Skiff', 'skiff', 'Foreign Only Vessel', 18.0) RETURNING id`,
		glouID, holderClaraID, glouVTID,
	).Scan(&vForeignOnly); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx,
		`INSERT INTO tenant_vessel_registrations (tenant_id, vessel_id) VALUES ($1, $2)`,
		glouID, vForeignOnly,
	); err != nil {
		t.Fatal(err)
	}

	// Seed GL code and two permit types.
	var glID, ptKayakID, ptBeachID uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code, description) VALUES ($1, '4200', 'Storage') RETURNING id`, ptownID).Scan(&glID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_types (tenant_id, gl_code_id, name, slug, price_cents, spatial_mode, active) VALUES ($1, $2, 'Kayak Rack Permit', 'kayak-rack-exp', 2500, 'inventory', true) RETURNING id`,
		ptownID, glID,
	).Scan(&ptKayakID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_types (tenant_id, gl_code_id, name, slug, price_cents, spatial_mode, active) VALUES ($1, $2, 'Beach Storage Permit', 'beach-storage-exp', 3500, 'inventory', true) RETURNING id`,
		ptownID, glID,
	).Scan(&ptBeachID); err != nil {
		t.Fatal(err)
	}

	// Seed three roots in ptown (configured traits, unconfigured traits, empty slug) and one foreign root in glou.
	ptownRootID := uuid.New()
	ptownUnconfiguredRootID := uuid.New()
	ptownEmptySlugRootID := uuid.New()
	glouRootID := uuid.New()
	if _, err := superPool.Exec(ctx, `
		INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name, code, slug, position, active, shares_location, capacity)
		VALUES
		  ($1, $2, NULL, $1, ARRAY[$1]::uuid[], 'group', 'Kayak Racks', '', 'kayak-racks', 0, true, false, 1),
		  ($3, $2, NULL, $3, ARRAY[$3]::uuid[], 'group', 'Dinghy Docks', '', 'dinghy-docks', 1, true, false, 1),
		  ($4, $2, NULL, $4, ARRAY[$4]::uuid[], 'group', 'Temp Racks', '', '', 2, true, false, 1),
		  ($5, $6, NULL, $5, ARRAY[$5]::uuid[], 'group', 'Gloucester Secret', '', 'glou-secret', 0, true, false, 1)`,
		ptownRootID, ptownID, ptownUnconfiguredRootID, ptownEmptySlugRootID, glouRootID, glouID,
	); err != nil {
		t.Fatal(err)
	}

	// Configure aliased trait definitions on ptownRootID only.
	if _, err := superPool.Exec(ctx, `
		INSERT INTO inventory_trait_defs (tenant_id, root_id, key, label, field_type, options, position)
		VALUES
		  ($1, $2, 'tier', 'Rack Tier', 'text', '[]'::jsonb, 0),
		  ($1, $2, 'width_in', 'Width (in)', 'number', '[]'::jsonb, 1),
		  ($1, $2, 'shore_power', 'Shore Power', 'boolean', '[]'::jsonb, 2)`,
		ptownID, ptownRootID,
	); err != nil {
		t.Fatal(err)
	}

	insertGroup := func(tid, rootID, parentID uuid.UUID, parentPath []uuid.UUID, name string, active bool) uuid.UUID {
		gid := uuid.New()
		path := append(append([]uuid.UUID{}, parentPath...), gid)
		if _, err := superPool.Exec(ctx, `
			INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name, active, shares_location, capacity)
			VALUES ($1, $2, $3, $4, $5, 'group', $6, $7, false, 1)`,
			gid, tid, parentID, rootID, path, name, active,
		); err != nil {
			t.Fatal(err)
		}
		return gid
	}

	insertUnit := func(tid, rootID, parentID uuid.UUID, parentPath []uuid.UUID, name, code string, active bool, capVal *int, traitsJSON string, removed bool) uuid.UUID {
		uid := uuid.New()
		path := append(append([]uuid.UUID{}, parentPath...), uid)
		removedExpr := "NULL"
		if removed {
			removedExpr = "now()"
		}
		q := fmt.Sprintf(`
			INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name, code, active, capacity, traits, removed_at)
			VALUES ($1, $2, $3, $4, $5, 'unit', $6, $7, $8, $9, $10::jsonb, %s)`, removedExpr)
		if _, err := superPool.Exec(ctx, q, uid, tid, parentID, rootID, path, name, code, active, capVal, traitsJSON); err != nil {
			t.Fatal(err)
		}
		return uid
	}

	intPtr := func(n int) *int { return &n }

	rootPath := []uuid.UUID{ptownRootID}
	northBeachID := insertGroup(ptownID, ptownRootID, ptownRootID, rootPath, "North Beach", true)
	rackAID := insertGroup(ptownID, ptownRootID, northBeachID, []uuid.UUID{ptownRootID, northBeachID}, "Rack A", true)
	southBeachID := insertGroup(ptownID, ptownRootID, ptownRootID, rootPath, "South Beach", true)
	retiredShelfID := insertGroup(ptownID, ptownRootID, southBeachID, []uuid.UUID{ptownRootID, southBeachID}, "Retired Shelf", false)
	openSandID := insertGroup(ptownID, ptownRootID, southBeachID, []uuid.UUID{ptownRootID, southBeachID}, "Open Sand", true)

	// Link Kayak permit type to North Beach group (inherited by descendants).
	if _, err := superPool.Exec(ctx,
		`INSERT INTO permit_type_inventory (tenant_id, permit_type_id, node_id) VALUES ($1, $2, $3)`,
		ptownID, ptKayakID, northBeachID,
	); err != nil {
		t.Fatal(err)
	}

	// Units under ptownRootID (30 non-removed units + 1 removed unit).
	// u1: single unit, occupied by Alice, vessel Sea Duck (14.5 ft), traits 0 & false + unconfigured/private keys.
	u1 := insertUnit(ptownID, ptownRootID, northBeachID, []uuid.UUID{ptownRootID, northBeachID}, "Slot One", "001%", true, intPtr(1),
		`{"tier":"Bottom","width_in":0,"shore_power":false,"level":"UNCONFIGURED_LEVEL","secret_key":"TOP_SECRET_VALUE","notes":"PRIVATE_UNIT_NOTE"}`, false)
	// Also link Beach permit type directly to u1 so u1 shows two sorted permit types.
	if _, err := superPool.Exec(ctx,
		`INSERT INTO permit_type_inventory (tenant_id, permit_type_id, node_id) VALUES ($1, $2, $3)`,
		ptownID, ptBeachID, u1,
	); err != nil {
		t.Fatal(err)
	}

	// u2: open single unit under North Beach > Rack A with populated traits.
	u2 := insertUnit(ptownID, ptownRootID, rackAID, []uuid.UUID{ptownRootID, northBeachID, rackAID}, "Slot Two", "002", true, intPtr(1),
		`{"tier":"Top","width_in":36,"shore_power":true}`, false)

	// u3: active unit under retired ancestor -> "Retired (parent retired)", blank traits distinct from 0/false.
	u3 := insertUnit(ptownID, ptownRootID, retiredShelfID, []uuid.UUID{ptownRootID, southBeachID, retiredShelfID}, "Slot Three", "003", true, intPtr(1), `{}`, false)

	// u4: shared capacity=5 directly under root, holding 2 active permits (Bob and Clara).
	u4 := insertUnit(ptownID, ptownRootID, ptownRootID, rootPath, "Shared Bay", "004", true, intPtr(5), `{}`, false)

	// u5: unlimited capacity under South Beach > Open Sand, holding 1 active permit.
	u5 := insertUnit(ptownID, ptownRootID, openSandID, []uuid.UUID{ptownRootID, southBeachID, openSandID}, "Sand Zone", "005", true, nil, `{}`, false)
	if _, err := superPool.Exec(ctx,
		`INSERT INTO permit_type_inventory (tenant_id, permit_type_id, node_id) VALUES ($1, $2, $3)`,
		ptownID, ptBeachID, u5,
	); err != nil {
		t.Fatal(err)
	}

	// u6: self-retired directly under root -> "Retired".
	u6 := insertUnit(ptownID, ptownRootID, ptownRootID, rootPath, "Closed Spot", "006", false, intPtr(1), `{}`, false)

	// uOpenEnded: single unit with open-ended permit (period_end IS NULL).
	uOpenEnded := insertUnit(ptownID, ptownRootID, ptownRootID, rootPath, "Open Term Spot", "007", true, intPtr(1), `{}`, false)

	// uFormula: formula-trigger values directly under root (place, holder, vessel, and tier start with formula chars).
	uFormula := insertUnit(ptownID, ptownRootID, ptownRootID, rootPath, "Formula Spot", "=SUM(A1:A2)", true, intPtr(1),
		`{"tier":"@row1","width_in":24.5,"shore_power":true}`, false)

	// uRemoved: soft-deleted unit (must never export even when requested in selectedIds).
	uRemoved := insertUnit(ptownID, ptownRootID, ptownRootID, rootPath, "Gone Spot", "999", true, intPtr(1), `{}`, true)

	// 22 additional open units so total active+retired non-removed units = 30 (> 25 page cap).
	for i := 1; i <= 22; i++ {
		_ = insertUnit(ptownID, ptownRootID, rackAID, []uuid.UUID{ptownRootID, northBeachID, rackAID}, fmt.Sprintf("Zulu %02d", i), "", true, intPtr(1), `{}`, false)
	}

	// Unit in second ptown root with NO configured trait defs (raw JSONB contains level/width/power/notes).
	uOtherRoot := insertUnit(ptownID, ptownUnconfiguredRootID, ptownUnconfiguredRootID, []uuid.UUID{ptownUnconfiguredRootID}, "Dinghy Slot", "D-01", true, intPtr(1),
		`{"level":"Top","width":48,"power":true,"notes":"OTHER_ROOT_SECRET"}`, false)

	// Foreign unit in glou (must never export or leak).
	uGlou := insertUnit(glouID, glouRootID, glouRootID, []uuid.UUID{glouRootID}, "Secret Spot", "G-99", true, intPtr(1), `{}`, false)

	// Permits, applications (including private application notes), and vessel links.
	var appAliceID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, note, status)
		VALUES ($1, $2, $3, 2026101, 'PRIVATE_APP_NOTE', 'granted') RETURNING id`,
		ptownID, alphaMemberID, ptKayakID,
	).Scan(&appAliceID); err != nil {
		t.Fatal(err)
	}
	var p1ID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id, permit_number, status, inventory_unit_id, period_start, period_end)
		VALUES ($1, $2, $3, $4, 'PRM-101', 'active', $5, '2027-01-01', '2027-09-30') RETURNING id`,
		ptownID, ptKayakID, appAliceID, alphaMemberID, u1,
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

	// u4 (shared capacity=5): Bob PRM-201 + Clara PRM-202 (vessel ignored because capacity != 1).
	var appBravoID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, vessel_id, status)
		VALUES ($1, $2, $3, 2026201, $4, 'granted') RETURNING id`,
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

	// u5 (unlimited): 1 active permit.
	if _, err := superPool.Exec(ctx, `
		INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_number, status, inventory_unit_id)
		VALUES ($1, $2, $3, 'PRM-205', 'active', $4)`,
		ptownID, ptBeachID, bravoMemberID, u5,
	); err != nil {
		t.Fatal(err)
	}

	// uOpenEnded: single unit with period_start only (no period_end -> "Open-ended").
	// Link a removed vessel and a soft-deleted foreign vessel association to verify both stay hidden.
	var pOpenEndedID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_number, status, inventory_unit_id, period_start)
		VALUES ($1, $2, $3, 'PRM-302', 'active', $4, '2027-01-01') RETURNING id`,
		ptownID, ptBeachID, claraMemberID, uOpenEnded,
	).Scan(&pOpenEndedID); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO permit_vessels (tenant_id, permit_id, vessel_id, status, is_primary, removed_at)
		VALUES
		  ($1, $2, $3, 'approved', true, NULL),
		  ($1, $2, $4, 'approved', false, now())`,
		ptownID, pOpenEndedID, vRemovedCraft, vForeignOnly,
	); err != nil {
		t.Fatal(err)
	}

	// uFormula: single unit with period_end only ("Ends Dec 31, 2027") and formula vessel/holder.
	var pFormulaID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_number, status, inventory_unit_id, period_end)
		VALUES ($1, $2, $3, 'PRM-301', 'active', $4, '2027-12-31') RETURNING id`,
		ptownID, ptBeachID, formulaMemberID, uFormula,
	).Scan(&pFormulaID); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO permit_vessels (tenant_id, permit_id, vessel_id, status, is_primary)
		VALUES ($1, $2, $3, 'approved', true)`,
		ptownID, pFormulaID, vFormulaBoat,
	); err != nil {
		t.Fatal(err)
	}

	admin := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, admin, "invexp-admin@ptown.test")

	customer := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, customer, "invexp-user@ptown.test")

	foreignAdmin := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, foreignAdmin, "invexp-admin@glou.test")

	superClient := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, superClient, "invexp-super@harbor.app")

	// Record baseline audit/feed counts after logins so exports stay strictly read-only.
	var auditBefore, feedBefore int64
	if err := superPool.QueryRow(ctx, `SELECT COUNT(*) FROM admin_audit_log`).Scan(&auditBefore); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `SELECT COUNT(*) FROM activity_feed`).Scan(&feedBefore); err != nil {
		t.Fatal(err)
	}

	postExport := func(client *prefTestClient, targetRoot string, body any) (int, http.Header, []byte) {
		res := client.do(http.MethodPost, fmt.Sprintf("/api/v1/admin/inventory/%s/records/export", targetRoot), body)
		defer res.Body.Close()
		raw, rErr := io.ReadAll(res.Body)
		if rErr != nil {
			t.Fatalf("read export response: %v", rErr)
		}
		return res.StatusCode, res.Header.Clone(), raw
	}

	parseCSV := func(raw []byte) [][]string {
		if !bytes.HasPrefix(raw, csvexport.BOM) {
			t.Fatalf("CSV missing UTF-8 BOM prefix: %x", raw[:min(len(raw), 8)])
		}
		body := bytes.TrimPrefix(raw, csvexport.BOM)
		if !bytes.Contains(body, []byte("\r\n")) {
			t.Fatalf("CSV missing CRLF line endings")
		}
		r := csv.NewReader(bytes.NewReader(body))
		records, pErr := r.ReadAll()
		if pErr != nil {
			t.Fatalf("parse CSV: %v\nbody:\n%s", pErr, string(body))
		}
		return records
	}

	// 1. Unbounded >25 streaming, headers, configured trait headers, formula neutralization, and privacy exclusions.
	statusCode, hdrs, raw := postExport(admin, ptownRootID.String(), map[string]any{})
	if statusCode != http.StatusOK {
		t.Fatalf("default export status = %d, body=%s", statusCode, string(raw))
	}
	if ct := hdrs.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want text/csv; charset=utf-8", ct)
	}
	if cd := hdrs.Get("Content-Disposition"); !strings.Contains(cd, "ptown-kayak-racks-records.csv") {
		t.Fatalf("Content-Disposition = %q, want filename ptown-kayak-racks-records.csv", cd)
	}
	if cc := hdrs.Get("Cache-Control"); cc != "private, no-store" {
		t.Fatalf("Cache-Control = %q, want private, no-store", cc)
	}
	if nosniff := hdrs.Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", nosniff)
	}

	rawStr := string(raw)
	for _, forbidden := range []string{
		"TOP_SECRET_VALUE",
		"UNCONFIGURED_LEVEL",
		"PRIVATE_UNIT_NOTE",
		"PRIVATE_APP_NOTE",
		"OTHER_ROOT_SECRET",
		"Shared Ignored Craft",
		"Removed Craft",
		"Foreign Only Vessel",
		"Gloucester Secret",
		"G-99",
		"Gone Spot",
		"999",
	} {
		if strings.Contains(rawStr, forbidden) {
			t.Fatalf("export leaked forbidden string %q", forbidden)
		}
	}

	records := parseCSV(raw)
	wantHeaders := []string{"Place", "Status", "Holder", "Term", "Vessel", "Permit types", "Rack Tier", "Width (in)", "Shore Power"}
	if len(records) != 31 { // 1 header + 30 non-removed units
		t.Fatalf("row count = %d, want 31 (1 header + 30 units)", len(records))
	}
	if strings.Join(records[0], "|") != strings.Join(wantHeaders, "|") {
		t.Fatalf("headers = %v, want %v", records[0], wantHeaders)
	}

	byPlace := map[string][]string{}
	for _, rec := range records[1:] {
		byPlace[rec[0]] = rec
	}

	assertRow := func(place string, want []string) {
		t.Helper()
		got, ok := byPlace[place]
		if !ok {
			t.Fatalf("missing CSV row for place %q", place)
		}
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Fatalf("row[%q] =\n  got:  %q\n  want: %q", place, got, want)
		}
	}

	assertRow("North Beach › 001%", []string{
		"North Beach › 001%",
		"Occupied",
		"Alice Skipper · PRM-101",
		"Jan 1, 2027 – Sep 30, 2027",
		"Sea Duck (14.5 ft)",
		"Beach Storage Permit, Kayak Rack Permit",
		"Bottom",
		"0",
		"No",
	})
	assertRow("North Beach › Rack A › 002", []string{
		"North Beach › Rack A › 002",
		"Open",
		"",
		"",
		"",
		"Kayak Rack Permit",
		"Top",
		"36",
		"Yes",
	})
	assertRow("South Beach › Retired Shelf › 003", []string{
		"South Beach › Retired Shelf › 003",
		"Retired (parent retired)",
		"",
		"",
		"",
		"",
		"",
		"",
		"",
	})
	assertRow("004", []string{
		"004",
		"3 of 5 open",
		"2 holders",
		"",
		"",
		"",
		"",
		"",
		"",
	})
	assertRow("South Beach › Open Sand › 005", []string{
		"South Beach › Open Sand › 005",
		"No limit · 1 permit",
		"1 holder",
		"",
		"",
		"Beach Storage Permit",
		"",
		"",
		"",
	})
	assertRow("006", []string{
		"006",
		"Retired",
		"",
		"",
		"",
		"",
		"",
		"",
		"",
	})
	assertRow("007", []string{
		"007",
		"Occupied",
		"Clara Captain · PRM-302",
		"Open-ended",
		"",
		"",
		"",
		"",
		"",
	})
	// Formula cells are prefixed with a leading single quote.
	assertRow("'=SUM(A1:A2)", []string{
		"'=SUM(A1:A2)",
		"Occupied",
		"'=CMD|' /C calc'!A0 · PRM-301",
		"Ends Dec 31, 2027",
		"'+Formula Boat (12 ft)",
		"",
		"'@row1",
		"24.5",
		"Yes",
	})

	// 2. Parity with GET /admin/inventory/{rootId}/records across views, filters, search, and sorts.
	getPlaceOrder := func(qs string) []string {
		res := admin.do(http.MethodGet, fmt.Sprintf("/api/v1/admin/inventory/%s/records?pageSize=100%s", ptownRootID, qs), nil)
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("GET records%s status = %d", qs, res.StatusCode)
		}
		var page InventoryRecordsPage
		if err := json.NewDecoder(res.Body).Decode(&page); err != nil {
			t.Fatalf("decode records%s: %v", qs, err)
		}
		out := make([]string, 0, len(page.Items))
		for _, it := range page.Items {
			place := it.Title
			if it.PathLabel != "" {
				place = it.PathLabel + " › " + it.Title
			}
			out = append(out, csvexport.SanitizeFormula(place))
		}
		return out
	}

	for _, tc := range []struct {
		name   string
		qs     string
		filter map[string]any
	}{
		{"default", "", map[string]any{}},
		{"view open", "&view=open", map[string]any{"view": "open"}},
		{"view shared", "&view=shared", map[string]any{"view": "shared"}},
		{"view retired", "&view=retired", map[string]any{"view": "retired"}},
		{"q escaped percent", "&q=001%25", map[string]any{"q": "001%"}},
		{"q secondary holder Clara", "&q=Clara", map[string]any{"q": "Clara"}},
		{"q secondary permit PRM-202", "&q=PRM-202", map[string]any{"q": "PRM-202"}},
		{"site North Beach", "&site=" + northBeachID.String(), map[string]any{"criteria": map[string]any{"site": northBeachID.String()}}},
		{"permitType Beach", "&permitType=" + ptBeachID.String(), map[string]any{"criteria": map[string]any{"permitType": ptBeachID.String()}}},
		{"status retired", "&status=retired", map[string]any{"criteria": map[string]any{"status": "retired"}}},
		{"sort holder asc", "&sort=holder&dir=asc", map[string]any{"sortBy": "holder", "sortDir": "asc"}},
		{"sort term desc", "&sort=term&dir=desc", map[string]any{"sortBy": "term", "sortDir": "desc"}},
	} {
		wantPlaces := getPlaceOrder(tc.qs)
		code, _, body := postExport(admin, ptownRootID.String(), map[string]any{
			"filters": tc.filter,
			"columns": []string{"place"},
		})
		if code != http.StatusOK {
			t.Fatalf("parity %s status = %d, body=%s", tc.name, code, string(body))
		}
		rows := parseCSV(body)
		gotPlaces := make([]string, 0, len(rows)-1)
		for _, r := range rows[1:] {
			gotPlaces = append(gotPlaces, r[0])
		}
		if strings.Join(gotPlaces, "|") != strings.Join(wantPlaces, "|") {
			t.Fatalf("parity %s mismatch:\n  got:  %v\n  want: %v", tc.name, gotPlaces, wantPlaces)
		}
	}

	// 3. Unconfigured trait root never leaks raw JSONB traits or notes, and uses fallback headers.
	code, _, body := postExport(admin, ptownUnconfiguredRootID.String(), map[string]any{})
	if code != http.StatusOK {
		t.Fatalf("unconfigured root export status = %d, body=%s", code, string(body))
	}
	if strings.Contains(string(body), "OTHER_ROOT_SECRET") {
		t.Fatalf("unconfigured root leaked private note")
	}
	unconfRows := parseCSV(body)
	wantFallbackHeaders := []string{"Place", "Status", "Holder", "Term", "Vessel", "Permit types", "Level", "Width", "Power"}
	if strings.Join(unconfRows[0], "|") != strings.Join(wantFallbackHeaders, "|") {
		t.Fatalf("unconfigured headers = %v, want %v", unconfRows[0], wantFallbackHeaders)
	}
	if len(unconfRows) != 2 {
		t.Fatalf("unconfigured row count = %d, want 2", len(unconfRows))
	}
	if unconfRows[1][6] != "" || unconfRows[1][7] != "" || unconfRows[1][8] != "" {
		t.Fatalf("unconfigured traits leaked values: level=%q width=%q power=%q", unconfRows[1][6], unconfRows[1][7], unconfRows[1][8])
	}

	// 4. Empty root slug falls back to <slug>-inventory.csv and writes header-only CSV when empty.
	code, hdrs, body = postExport(admin, ptownEmptySlugRootID.String(), map[string]any{})
	if code != http.StatusOK {
		t.Fatalf("empty slug root status = %d", code)
	}
	if cd := hdrs.Get("Content-Disposition"); !strings.Contains(cd, "ptown-inventory.csv") {
		t.Fatalf("empty slug Content-Disposition = %q, want ptown-inventory.csv", cd)
	}
	if emptyRows := parseCSV(body); len(emptyRows) != 1 {
		t.Fatalf("empty root row count = %d, want 1 header row", len(emptyRows))
	}

	// 5. Custom column ordering and unknown/duplicate column rejection.
	code, _, body = postExport(admin, ptownRootID.String(), map[string]any{
		"selectedIds": []string{u1.String(), u2.String()},
		"columns":     []string{"power", "place", "width"},
	})
	if code != http.StatusOK {
		t.Fatalf("custom columns status = %d", code)
	}
	customRows := parseCSV(body)
	if len(customRows) != 3 ||
		strings.Join(customRows[0], "|") != "Shore Power|Place|Width (in)" ||
		strings.Join(customRows[1], "|") != "No|North Beach › 001%|0" ||
		strings.Join(customRows[2], "|") != "Yes|North Beach › Rack A › 002|36" {
		t.Fatalf("unexpected custom column rows: %v", customRows)
	}

	for _, badCols := range [][]string{{"notes"}, {"actions"}, {"place", "place"}} {
		code, _, body = postExport(admin, ptownRootID.String(), map[string]any{"columns": badCols})
		if code != http.StatusBadRequest {
			t.Fatalf("bad columns %v status = %d, want 400", badCols, code)
		}
		var errResp ErrorResponse
		if err := json.Unmarshal(body, &errResp); err != nil {
			t.Fatalf("decode bad columns error: %v", err)
		}
		if errResp.Field == nil || *errResp.Field != "columns" {
			t.Fatalf("bad columns %v field = %v, want columns", badCols, errResp.Field)
		}
	}

	// 6. Exact selectedIds (includes retired units, bypasses view/q, excludes removed/group/other-root/foreign).
	code, _, body = postExport(admin, ptownRootID.String(), map[string]any{
		"selectedIds": []string{
			u3.String(),
			u6.String(),
			u1.String(),
			uRemoved.String(),
			northBeachID.String(),
			uOtherRoot.String(),
			uGlou.String(),
		},
		"filters": map[string]any{
			"view":    "open",
			"q":       "definitely-no-match",
			"sortBy":  "place",
			"sortDir": "desc",
		},
		"columns": []string{"place", "status"},
	})
	if code != http.StatusOK {
		t.Fatalf("selectedIds export status = %d, body=%s", code, string(body))
	}
	selRows := parseCSV(body)
	if len(selRows) != 4 {
		t.Fatalf("selectedIds rows = %v, want 1 header + 3 units (u6, u3, u1)", selRows)
	}
	wantSel := [][]string{
		{"Place", "Status"},
		{"006", "Retired"},
		{"South Beach › Retired Shelf › 003", "Retired (parent retired)"},
		{"North Beach › 001%", "Occupied"},
	}
	for i := range wantSel {
		if strings.Join(selRows[i], "|") != strings.Join(wantSel[i], "|") {
			t.Fatalf("selectedIds row %d = %v, want %v", i, selRows[i], wantSel[i])
		}
	}

	// Only cross-root/foreign IDs returns header-only CSV (zero rows leaked).
	code, _, body = postExport(admin, ptownRootID.String(), map[string]any{
		"selectedIds": []string{uOtherRoot.String(), uGlou.String()},
		"columns":     []string{"place"},
	})
	if code != http.StatusOK {
		t.Fatalf("foreign selectedIds status = %d", code)
	}
	if foreignSelRows := parseCSV(body); len(foreignSelRows) != 1 {
		t.Fatalf("foreign selectedIds rows = %v, want header only", foreignSelRows)
	}

	// Nil UUID in selectedIds returns 400 field="selectedIds".
	code, _, body = postExport(admin, ptownRootID.String(), map[string]any{
		"selectedIds": []string{uuid.Nil.String()},
	})
	if code != http.StatusBadRequest {
		t.Fatalf("nil selectedId status = %d, want 400", code)
	}
	var selErr ErrorResponse
	if err := json.Unmarshal(body, &selErr); err != nil {
		t.Fatal(err)
	}
	if selErr.Field == nil || *selErr.Field != "selectedIds" {
		t.Fatalf("nil selectedId field = %v, want selectedIds", selErr.Field)
	}

	// 7. Root authorization, invalid rootId, unauthenticated 401, non-admin 403, foreign admin 403, and platform superuser 200.
	for _, missingID := range []string{glouRootID.String(), northBeachID.String(), u1.String(), uuid.New().String()} {
		code, _, _ = postExport(admin, missingID, map[string]any{})
		if code != http.StatusNotFound {
			t.Fatalf("rootId=%s status = %d, want 404", missingID, code)
		}
	}

	code, _, body = postExport(admin, "not-a-uuid", map[string]any{})
	if code != http.StatusBadRequest {
		t.Fatalf("invalid rootId status = %d, want 400", code)
	}
	var rootErr ErrorResponse
	if err := json.Unmarshal(body, &rootErr); err != nil {
		t.Fatal(err)
	}
	if rootErr.Field == nil || *rootErr.Field != "rootId" {
		t.Fatalf("invalid rootId field = %v, want rootId", rootErr.Field)
	}

	// Unauthenticated request returns 401.
	anon := newPrefTestClient(t, addr, "ptown")
	anon.ensureCSRF()
	if code, _, _ = postExport(anon, ptownRootID.String(), map[string]any{}); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated export status = %d, want 401", code)
	}

	// Non-admin resident returns 403.
	if code, _, _ = postExport(customer, ptownRootID.String(), map[string]any{}); code != http.StatusForbidden {
		t.Fatalf("customer export status = %d, want 403", code)
	}

	// Foreign town admin calling ptown returns 403.
	if code, _, _ = postExport(foreignAdmin, ptownRootID.String(), map[string]any{}); code != http.StatusForbidden {
		t.Fatalf("foreign admin export status = %d, want 403", code)
	}

	// Platform superuser with no ptown users row exports ptown root (200) and gets 404 on foreign root.
	if code, _, body = postExport(superClient, ptownRootID.String(), map[string]any{"selectedIds": []string{u1.String()}}); code != http.StatusOK {
		t.Fatalf("superuser export status = %d, body=%s", code, string(body))
	}
	if rows := parseCSV(body); len(rows) != 2 {
		t.Fatalf("superuser export row count = %d, want 2", len(rows))
	}
	if code, _, _ = postExport(superClient, glouRootID.String(), map[string]any{}); code != http.StatusNotFound {
		t.Fatalf("superuser foreign root status = %d, want 404", code)
	}

	// 8. Verify read-only export wrote zero audit or Logbook rows.
	var auditAfter, feedAfter int64
	if err := superPool.QueryRow(ctx, `SELECT COUNT(*) FROM admin_audit_log`).Scan(&auditAfter); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `SELECT COUNT(*) FROM activity_feed`).Scan(&feedAfter); err != nil {
		t.Fatal(err)
	}
	if auditAfter != auditBefore || feedAfter != feedBefore {
		t.Fatalf("export wrote audit/feed rows: audit %d->%d, feed %d->%d", auditBefore, auditAfter, feedBefore, feedAfter)
	}
}
