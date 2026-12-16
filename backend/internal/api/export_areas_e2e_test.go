package api

import (
	"bytes"
	"context"
	stdcsv "encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/csv"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestExportAreasDirectoryHelpersAndValidation(t *testing.T) {
	t.Parallel()

	// Verify authorized column allowlist order and rejection of UI-only "actions".
	wantKeys := []string{"area", "kind", "moorings", "waiting", "rules", "depthRange", "notices", "geometry"}
	gotKeys := areasExportColumns.Keys()
	if len(gotKeys) != len(wantKeys) {
		t.Fatalf("areasExportColumns keys = %v, want %v", gotKeys, wantKeys)
	}
	for i := range wantKeys {
		if gotKeys[i] != wantKeys[i] {
			t.Fatalf("areasExportColumns key[%d] = %q, want %q", i, gotKeys[i], wantKeys[i])
		}
	}
	if _, err := areasExportColumns.Resolve([]string{"actions"}); err == nil {
		t.Fatalf("expected actions column to be rejected")
	}

	// Verify area name formatting.
	if got := areasExportFormatName(gen.ExportAreasDirectoryRow{Name: "   "}); got != "Unnamed area" {
		t.Fatalf("blank name = %q, want Unnamed area", got)
	}
	if got := areasExportFormatName(gen.ExportAreasDirectoryRow{Name: " North Field ", HarborName: "Main Harbor", Archived: true}); got != "North Field · Main Harbor (Archived)" {
		t.Fatalf("archived field name = %q", got)
	}

	// Verify kind formatting.
	if got := areasExportFormatKind("mooring_field"); got != "Mooring field" {
		t.Fatalf("mooring_field kind = %q", got)
	}
	if got := areasExportFormatKind("restricted_area"); got != "Restricted area" {
		t.Fatalf("restricted_area kind = %q", got)
	}
	if got := areasExportFormatKind("unknown"); got != "" {
		t.Fatalf("unknown kind = %q, want empty", got)
	}

	// Verify moorings and waiting formatting, including explicit 0 vs blank.
	emptyField := gen.ExportAreasDirectoryRow{
		Kind:            "mooring_field",
		HasMooringCount: true,
		MooringCount:    0,
		HasWaitingCount: true,
		WaitingCount:    0,
		WaitlistOpen:    false,
	}
	if got := areasExportFormatMoorings(emptyField); got != "0 (0 assigned, 0 available)" {
		t.Fatalf("empty field moorings = %q", got)
	}
	if got := areasExportFormatWaiting(emptyField); got != "0 (Closed)" {
		t.Fatalf("empty closed field waiting = %q", got)
	}
	emptyField.WaitlistOpen = true
	if got := areasExportFormatWaiting(emptyField); got != "0 (Open)" {
		t.Fatalf("empty open field waiting = %q", got)
	}
	restrictedRow := gen.ExportAreasDirectoryRow{
		Kind:            "restricted_area",
		HasMooringCount: false,
		HasWaitingCount: false,
	}
	if got := areasExportFormatMoorings(restrictedRow); got != "" {
		t.Fatalf("restricted moorings = %q, want empty", got)
	}
	if got := areasExportFormatWaiting(restrictedRow); got != "" {
		t.Fatalf("restricted waiting = %q, want empty", got)
	}

	// Verify depth range formatting in ft and m, equal min/max, missing survey, and near-zero.
	if got := areasExportFormatDepthRange(gen.ExportAreasDirectoryRow{HasMinDepthM: false, HasMaxDepthM: false}, "ft"); got != "" {
		t.Fatalf("missing depth = %q, want empty", got)
	}
	variedDepth := gen.ExportAreasDirectoryRow{HasMinDepthM: true, MinDepthM: 2.0, HasMaxDepthM: true, MaxDepthM: 4.0}
	if got := areasExportFormatDepthRange(variedDepth, "m"); got != "2.0 m – 4.0 m" {
		t.Fatalf("varied depth m = %q", got)
	}
	if got := areasExportFormatDepthRange(variedDepth, "ft"); got != "6.6 ft – 13.1 ft" {
		t.Fatalf("varied depth ft = %q", got)
	}
	uniformDepth := gen.ExportAreasDirectoryRow{HasMinDepthM: true, MinDepthM: 3.0, HasMaxDepthM: true, MaxDepthM: 3.0}
	if got := areasExportFormatDepthRange(uniformDepth, "m"); got != "3.0 m" {
		t.Fatalf("uniform depth m = %q", got)
	}
	if got := areasExportFormatDepthRange(uniformDepth, "ft"); got != "9.8 ft" {
		t.Fatalf("uniform depth ft = %q", got)
	}
	nearZero := gen.ExportAreasDirectoryRow{HasMinDepthM: true, MinDepthM: -0.01, HasMaxDepthM: true, MaxDepthM: -0.01}
	if got := areasExportFormatDepthRange(nearZero, "ft"); got != "0.0 ft" {
		t.Fatalf("near-zero depth = %q, want 0.0 ft", got)
	}

	// Verify geometry formatting.
	if got := areasExportFormatGeometry(gen.ExportAreasDirectoryRow{HasGeometry: false}); got != "Missing geometry" {
		t.Fatalf("missing geometry = %q", got)
	}
	if got := areasExportFormatGeometry(gen.ExportAreasDirectoryRow{HasGeometry: true, HasAreaSqM: true, AreaSqM: 250.4}); got != "250 m²" {
		t.Fatalf("small geometry = %q, want 250 m²", got)
	}
	if got := areasExportFormatGeometry(gen.ExportAreasDirectoryRow{HasGeometry: true, HasAreaSqM: true, AreaSqM: 4046.8564224}); got != "1.0 acres" {
		t.Fatalf("acre geometry = %q, want 1.0 acres", got)
	}

	// Verify all six formula neutralization triggers (=, +, -, @, \t, \r) in the shared CSV writer.
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"=1+1", "'=1+1"},
		{"+1+1", "'+1+1"},
		{"-1+1", "'-1+1"},
		{"@SUM", "'@SUM"},
		{"\tTAB", "'\tTAB"},
		{"\rCR", "'\rCR"},
	} {
		if got := csv.SanitizeFormula(tc.in); got != tc.want {
			t.Fatalf("SanitizeFormula(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// Verify filename fallback and slug formatting.
	reqNoTenant, _ := http.NewRequest(http.MethodPost, "/api/v1/admin/areas/directory/export", nil)
	if got := areasExportFilename(reqNoTenant); got != "areas.csv" {
		t.Fatalf("filename without tenant = %q, want areas.csv", got)
	}
	reqWithTenant := reqNoTenant.WithContext(tenancy.WithTenant(context.Background(), &tenancy.Tenant{ID: uuid.New(), Slug: "ptown"}))
	if got := areasExportFilename(reqWithTenant); got != "ptown-areas.csv" {
		t.Fatalf("filename with tenant = %q, want ptown-areas.csv", got)
	}

	// Verify filter defaults and validation errors.
	defParams, err := areasExportParseFilters(csv.Request{})
	if err != nil {
		t.Fatalf("default areasExportParseFilters err: %v", err)
	}
	if defParams.view != "all" || defParams.sortKey != "name" || defParams.sortDir != "asc" {
		t.Fatalf("default params = %+v", defParams)
	}
	moorSortParams, err := areasExportParseFilters(csv.Request{Filters: &csv.Filter{SortBy: "moorings"}})
	if err != nil {
		t.Fatalf("moorings sort err: %v", err)
	}
	if moorSortParams.sortKey != "moorings" || moorSortParams.sortDir != "desc" {
		t.Fatalf("moorings default sort = %+v, want desc", moorSortParams)
	}
	if got := areasExportLikePattern(`a%b_c\d`); got != `%a\%b\_c\\d%` {
		t.Fatalf("escaped like pattern = %q", got)
	}

	badFilterCases := []struct {
		name      string
		filters   *csv.Filter
		wantField string
	}{
		{"bad view", &csv.Filter{View: "harbors"}, "filters.view"},
		{"bad sortBy", &csv.Filter{SortBy: "rules"}, "filters.sortBy"},
		{"bad sortDir", &csv.Filter{SortDir: "sideways"}, "filters.sortDir"},
		{"unknown criteria", &csv.Filter{Criteria: map[string]any{"bogus": "x"}}, "filters.criteria.bogus"},
		{"non-string criteria", &csv.Filter{Criteria: map[string]any{"kind": 123}}, "filters.criteria.kind"},
		{"bad kind", &csv.Filter{Criteria: map[string]any{"kind": "harbor"}}, "filters.criteria.kind"},
		{"bad waitlist", &csv.Filter{Criteria: map[string]any{"waitlist": "maybe"}}, "filters.criteria.waitlist"},
		{"bad geometry", &csv.Filter{Criteria: map[string]any{"geometry": "broken"}}, "filters.criteria.geometry"},
	}
	for _, tc := range badFilterCases {
		_, err := areasExportParseFilters(csv.Request{Filters: tc.filters})
		if err == nil {
			t.Fatalf("%s: expected validation error", tc.name)
		}
		ve, ok := err.(*csv.ValidationError)
		if !ok || ve.Field != tc.wantField {
			t.Fatalf("%s: err = %#v, want field %q", tc.name, err, tc.wantField)
		}
	}
}

func TestExportAreasDirectoryE2E(t *testing.T) {
	addr, superDSN, server, store, ptownID, glouID := setupTablePrefsEnv(t)
	server.spatial = spatial.NewService(store)
	ctx := context.Background()

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	// Seed town admins, regular boater with PII, foreign town admin, and a platform superuser.
	ptownAdminIdent := seedIdentityWithPassword(t, superPool, "aexp-admin@ptown.test", "Harbor Admin", false)
	ptownUserIdent := seedIdentityWithPassword(t, superPool, "secret-holder@ptown.test", "Secret Holder Name", false)
	glouAdminIdent := seedIdentityWithPassword(t, superPool, "aexp-admin@glou.test", "Glou Admin", false)
	glouUserIdent := seedIdentityWithPassword(t, superPool, "aexp-boater@glou.test", "Glou Boater", false)
	superIdent := seedIdentityWithPassword(t, superPool, "aexp-super@harbor.app", "Platform Super", true)
	_ = superIdent

	if _, err := superPool.Exec(ctx,
		`UPDATE identities SET phone = '+15085550199' WHERE id = $1`,
		ptownUserIdent,
	); err != nil {
		t.Fatalf("seed holder phone: %v", err)
	}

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
	// Area-mode permit type must never appear in Areas export.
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

	// Excluded harbor polygon covering (-70.20..-70.16, 42.03..42.07).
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

	// Seed a real PostGIS bathymetric survey covering only Alpha (-70.190..-70.180, 42.055..42.065)
	// and Delta Uniform (-70.190..-70.180, 42.040..42.050).
	var surveyID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO depth_surveys (tenant_id, name, source_srid, vertical_datum, low_water_offset_m, extent)
		 VALUES ($1, 'Harbor Survey 2026', 4326, 'MLLW', 0, ST_GeomFromText($2, 4326)) RETURNING id`,
		ptownID, boxWKT(-70.191, 42.039, -70.179, 42.066),
	).Scan(&surveyID); err != nil {
		t.Fatalf("seed depth survey: %v", err)
	}
	// Tile 1 over Alpha: elevations -2.0 and -4.0 => MLLW depth range 2.0 m to 4.0 m.
	if _, err := superPool.Exec(ctx, `
		INSERT INTO depth_raster_tiles (tenant_id, survey_id, rast)
		VALUES (
			$1,
			$2,
			ST_SetValue(
				ST_AddBand(
					ST_MakeEmptyRaster(2, 2, -70.190, 42.065, 0.005, -0.005, 0, 0, 4326),
					'32BF'::text,
					-2.0,
					-9999
				),
				1, 2, 2, -4.0
			)
		)`,
		ptownID, surveyID,
	); err != nil {
		t.Fatalf("seed alpha raster tile: %v", err)
	}
	// Tile 2 over Delta Uniform: constant elevation -3.0 => MLLW depth 3.0 m (min == max).
	if _, err := superPool.Exec(ctx, `
		INSERT INTO depth_raster_tiles (tenant_id, survey_id, rast)
		VALUES (
			$1,
			$2,
			ST_AddBand(
				ST_MakeEmptyRaster(2, 2, -70.190, 42.050, 0.005, -0.005, 0, 0, 4326),
				'32BF'::text,
				-3.0,
				-9999
			)
		)`,
		ptownID, surveyID,
	); err != nil {
		t.Fatalf("seed delta raster tile: %v", err)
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
			`INSERT INTO moorings (tenant_id, label, geom, status, removed_at, holder_name)
			 VALUES ($1, $2, ST_SetSRID(ST_Point($3, $4), 4326), $5, $6::timestamptz, 'Secret Holder Name') RETURNING id`,
			tid, label, lng, lat, status, removedSQL,
		).Scan(&id); err != nil {
			t.Fatalf("insert mooring %s: %v", label, err)
		}
		return id
	}

	// 1. Alpha Inner Field: in Main Harbor, open waitlist, 3 active moorings (2 assigned, 1 available), 2 waiters, varied depth survey.
	fieldAlphaID := insertField(ptownID, "Alpha Inner Field", boxWKT(-70.190, 42.055, -70.180, 42.065), true, false)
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
	_ = insertMooring(ptownID, "A-DEL", -70.188, 42.060, "assigned", true)

	// 2. Bravo Empty Field: in Main Harbor, small (< 0.1 acres => m²), closed waitlist, 0 moorings, 0 waiters, no survey coverage.
	fieldBravoID := insertField(ptownID, "Bravo Empty Field", boxWKT(-70.1750, 42.0550, -70.1748, 42.0551), false, false)

	// 3. Charlie No Geometry Field: POLYGON EMPTY, open waitlist, 1 waiter.
	fieldMissingID := insertField(ptownID, "Charlie No Geometry Field", "POLYGON EMPTY", true, false)

	// 4. Delta Uniform Restricted: in Main Harbor, covered by uniform 3.0 m survey tile.
	deltaUniformID := insertRestricted(ptownID, "Delta Uniform Restricted", boxWKT(-70.190, 42.040, -70.180, 42.050), false)

	// 5. Echo Dry Restricted: outside survey tiles -> blank depth range.
	echoDryID := insertRestricted(ptownID, "Echo Dry Restricted", boxWKT(-70.175, 42.040, -70.165, 42.050), false)

	// 6. 26 extra active areas (16 fields + 10 restricted) => 31 base active areas (> 25 page size).
	for i := 1; i <= 16; i++ {
		_ = insertField(
			ptownID,
			fmt.Sprintf("Foxtrot Field %02d", i),
			boxWKT(-70.159+float64(i)*0.001, 42.040, -70.1582+float64(i)*0.001, 42.041),
			false,
			false,
		)
	}
	for i := 1; i <= 10; i++ {
		_ = insertRestricted(
			ptownID,
			fmt.Sprintf("Golf Restricted %02d", i),
			boxWKT(-70.159+float64(i)*0.001, 42.032, -70.1582+float64(i)*0.001, 42.033),
			false,
		)
	}

	// 7. Formula-injection active areas (7 rows => 38 active rows total).
	formulaEqID := insertField(ptownID, "=CMD('calc')", boxWKT(-70.130, 42.040, -70.129, 42.041), false, false)
	formulaPlusID := insertField(ptownID, "+SUM(A1:A2)", boxWKT(-70.128, 42.040, -70.127, 42.041), false, false)
	formulaMinusID := insertRestricted(ptownID, "-1+1", boxWKT(-70.126, 42.040, -70.125, 42.041), false)
	formulaAtID := insertRestricted(ptownID, `@foo, "quoted"`, boxWKT(-70.124, 42.040, -70.123, 42.041), false)
	formulaSpaceEqID := insertField(ptownID, " =1+1", boxWKT(-70.122, 42.040, -70.121, 42.041), false, false)
	formulaTabEqID := insertField(ptownID, "\t=2+2", boxWKT(-70.120, 42.040, -70.119, 42.041), false, false)
	formulaCrPlusID := insertRestricted(ptownID, "\r+3+3", boxWKT(-70.118, 42.040, -70.117, 42.041), false)

	// 8. Archived areas (excluded from default view, included in view=archived and selectedIds).
	archivedFieldID := insertField(ptownID, "Zulu Archived Field", boxWKT(-70.175, 42.032, -70.165, 42.038), false, true)
	archivedRestrictedID := insertRestricted(ptownID, "Zulu Archived Restricted", boxWKT(-70.175, 42.025, -70.165, 42.029), true)

	// Waitlist applications: 2 on Alpha, 1 on Charlie Missing Geom, plus 1 unscoped (ignored).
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
	seedWaiter(ptownID, ptownUserID, ptownMooringTypeID, &fieldMissingID, "waitlisted")
	seedWaiter(ptownID, ptownUserID, ptownMooringTypeID, nil, "waitlisted")

	// Foreign municipality (Gloucester) fixtures.
	glouFieldID := insertField(glouID, "Glou Outer Field", boxWKT(-70.660, 42.600, -70.650, 42.610), true, false)
	glouRestrictedID := insertRestricted(glouID, "Glou Restricted Channel", boxWKT(-70.660, 42.590, -70.650, 42.595), false)
	_ = insertMooring(glouID, "G-1", -70.655, 42.605, "available", false)
	seedWaiter(glouID, glouUserID, glouMooringTypeID, &glouFieldID, "waitlisted")

	// Clients.
	ptownAdmin := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, ptownAdmin, "aexp-admin@ptown.test")

	ptownBoater := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, ptownBoater, "secret-holder@ptown.test")

	glouAdmin := newPrefTestClient(t, addr, "glou")
	loginPrefClient(t, glouAdmin, "aexp-admin@glou.test")

	superPtown := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, superPtown, "aexp-super@harbor.app")

	superApex := newPrefTestClient(t, addr, "")
	loginPrefClient(t, superApex, "aexp-super@harbor.app")

	unauthed := newPrefTestClient(t, addr, "ptown")
	unauthed.ensureCSRF()

	var auditBefore, feedBefore int
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM admin_audit_log WHERE tenant_id = $1`, ptownID).Scan(&auditBefore); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE tenant_id = $1`, ptownID).Scan(&feedBefore); err != nil {
		t.Fatal(err)
	}

	postExport := func(c *prefTestClient, body any) (int, http.Header, []byte) {
		r := c.do(http.MethodPost, "/api/v1/admin/areas/directory/export", body)
		defer r.Body.Close()
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read export body: %v", err)
		}
		return r.StatusCode, r.Header.Clone(), raw
	}

	parseCSV := func(raw []byte) [][]string {
		t.Helper()
		if !bytes.HasPrefix(raw, csv.BOM) {
			t.Fatalf("export missing UTF-8 BOM: got prefix %x", raw[:min(len(raw), 6)])
		}
		body := raw[len(csv.BOM):]
		// Verify RFC 4180 CRLF endings (no bare LF).
		for i := 0; i < len(body); i++ {
			if body[i] == '\n' && (i == 0 || body[i-1] != '\r') {
				t.Fatalf("export contains non-CRLF line ending at offset %d", i)
			}
		}
		if !bytes.HasSuffix(body, []byte("\r\n")) {
			t.Fatalf("export does not terminate with CRLF")
		}
		rdr := stdcsv.NewReader(bytes.NewReader(body))
		recs, err := rdr.ReadAll()
		if err != nil {
			t.Fatalf("parse CSV: %v\nraw=%q", err, string(body))
		}
		return recs
	}

	fetchAllDirItems := func(c *prefTestClient, q url.Values) []AreasDirectoryItem {
		t.Helper()
		var all []AreasDirectoryItem
		for page := 1; ; page++ {
			params := url.Values{}
			for k, vals := range q {
				for _, v := range vals {
					params.Add(k, v)
				}
			}
			params.Set("page", fmt.Sprintf("%d", page))
			params.Set("pageSize", "25")
			r := c.do(http.MethodGet, "/api/v1/admin/areas/directory?"+params.Encode(), nil)
			var pg AreasDirectoryPage
			if r.StatusCode != http.StatusOK {
				r.Body.Close()
				t.Fatalf("GET areas directory page %d (%s): status=%d", page, params.Encode(), r.StatusCode)
			}
			if err := json.NewDecoder(r.Body).Decode(&pg); err != nil {
				r.Body.Close()
				t.Fatalf("decode directory page %d: %v", page, err)
			}
			r.Body.Close()
			all = append(all, pg.Items...)
			if len(all) >= pg.Meta.Total || len(pg.Items) == 0 {
				break
			}
		}
		return all
	}

	// 1. Full unbounded export (> 25 rows), headers, BOM, CRLF, formatting, privacy, zero audit/feed writes.
	status, hdr, raw := postExport(ptownAdmin, map[string]any{})
	if status != http.StatusOK {
		t.Fatalf("default export status = %d, body = %s", status, string(raw))
	}
	if ct := hdr.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want text/csv; charset=utf-8", ct)
	}
	if cd := hdr.Get("Content-Disposition"); !strings.Contains(cd, "ptown-areas.csv") {
		t.Fatalf("Content-Disposition = %q, want ptown-areas.csv", cd)
	}
	if cc := hdr.Get("Cache-Control"); cc != "private, no-store" {
		t.Fatalf("Cache-Control = %q, want private, no-store", cc)
	}
	if xcto := hdr.Get("X-Content-Type-Options"); xcto != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", xcto)
	}

	recs := parseCSV(raw)
	wantHeaders := []string{"Area", "Kind", "Moorings", "Waiting", "Rules", "Depth range", "Notices", "Geometry"}
	if len(recs) < 1 || strings.Join(recs[0], "|") != strings.Join(wantHeaders, "|") {
		t.Fatalf("headers = %v, want %v", recs[0], wantHeaders)
	}
	const wantActiveRows = 38
	if len(recs)-1 != wantActiveRows {
		t.Fatalf("exported active rows = %d, want %d (> 25 unbounded)", len(recs)-1, wantActiveRows)
	}

	// Privacy and scope assertions on raw CSV output.
	rawStr := string(raw)
	for _, forbidden := range []string{
		"Secret Holder Name",
		"secret-holder@ptown.test",
		"555-0199",
		"5550199",
		"Excluded Area Permit",
		"Glou Outer Field",
		"Glou Restricted Channel",
		"Zulu Archived Field",
		"Zulu Archived Restricted",
	} {
		if strings.Contains(rawStr, forbidden) {
			t.Fatalf("export leaked forbidden string %q", forbidden)
		}
	}

	rowByArea := map[string][]string{}
	for _, row := range recs[1:] {
		if row[0] == "Main Harbor" {
			t.Fatalf("excluded harbor leaked as area row")
		}
		if row[4] != "" {
			t.Fatalf("rules column must remain blank (I41), got %q on row %q", row[4], row[0])
		}
		if row[6] != "" {
			t.Fatalf("notices column must remain blank (I42), got %q on row %q", row[6], row[0])
		}
		rowByArea[row[0]] = row
	}

	alphaRow := rowByArea["Alpha Inner Field · Main Harbor"]
	if len(alphaRow) == 0 {
		t.Fatalf("missing Alpha Inner Field row")
	}
	if alphaRow[1] != "Mooring field" ||
		alphaRow[2] != "3 (2 assigned, 1 available)" ||
		alphaRow[3] != "2 (Open)" ||
		alphaRow[5] != "6.6 ft – 13.1 ft" ||
		!strings.HasSuffix(alphaRow[7], " acres") {
		t.Fatalf("unexpected Alpha row: %#v", alphaRow)
	}

	bravoRow := rowByArea["Bravo Empty Field · Main Harbor"]
	if len(bravoRow) == 0 {
		t.Fatalf("missing Bravo Empty Field row")
	}
	if bravoRow[1] != "Mooring field" ||
		bravoRow[2] != "0 (0 assigned, 0 available)" ||
		bravoRow[3] != "0 (Closed)" ||
		bravoRow[5] != "" ||
		!strings.HasSuffix(bravoRow[7], " m²") {
		t.Fatalf("unexpected Bravo row: %#v", bravoRow)
	}

	missingRow := rowByArea["Charlie No Geometry Field"]
	if len(missingRow) == 0 {
		t.Fatalf("missing Charlie No Geometry Field row")
	}
	if missingRow[1] != "Mooring field" ||
		missingRow[2] != "" ||
		missingRow[3] != "1 (Open)" ||
		missingRow[5] != "" ||
		missingRow[7] != "Missing geometry" {
		t.Fatalf("unexpected Charlie row: %#v", missingRow)
	}

	deltaRow := rowByArea["Delta Uniform Restricted · Main Harbor"]
	if len(deltaRow) == 0 {
		t.Fatalf("missing Delta Uniform Restricted row")
	}
	if deltaRow[1] != "Restricted area" ||
		deltaRow[2] != "" ||
		deltaRow[3] != "" ||
		deltaRow[5] != "9.8 ft" ||
		!strings.HasSuffix(deltaRow[7], " acres") {
		t.Fatalf("unexpected Delta Uniform row: %#v", deltaRow)
	}

	echoRow := rowByArea["Echo Dry Restricted · Main Harbor"]
	if len(echoRow) == 0 {
		t.Fatalf("missing Echo Dry Restricted row")
	}
	if echoRow[1] != "Restricted area" || echoRow[2] != "" || echoRow[3] != "" || echoRow[5] != "" {
		t.Fatalf("unexpected Echo Dry row: %#v", echoRow)
	}

	// Verify nil/empty HTTP body works identically.
	statusEmpty, _, rawEmpty := postExport(ptownAdmin, nil)
	if statusEmpty != http.StatusOK || len(parseCSV(rawEmpty))-1 != wantActiveRows {
		t.Fatalf("empty body export status=%d rows=%d", statusEmpty, len(parseCSV(rawEmpty))-1)
	}

	// Verify read-only export writes zero audit or feed rows.
	var auditCount, feedCount int
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM admin_audit_log WHERE tenant_id = $1`, ptownID).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE tenant_id = $1`, ptownID).Scan(&feedCount); err != nil {
		t.Fatal(err)
	}
	if auditCount != auditBefore || feedCount != feedBefore {
		t.Fatalf("read-only export wrote audit=%d->%d feed=%d->%d", auditBefore, auditCount, feedBefore, feedCount)
	}

	// 2. Depth unit "m" formatting parity with harbor_settings.depth_unit.
	if _, err := superPool.Exec(ctx,
		`INSERT INTO harbor_settings (tenant_id, depth_unit) VALUES ($1, 'm')
		 ON CONFLICT (tenant_id) DO UPDATE SET depth_unit = 'm'`,
		ptownID,
	); err != nil {
		t.Fatalf("set depth_unit=m: %v", err)
	}
	status, _, rawM := postExport(ptownAdmin, map[string]any{
		"selectedIds": []uuid.UUID{fieldAlphaID, deltaUniformID, fieldBravoID},
		"columns":     []string{"area", "depthRange"},
	})
	if status != http.StatusOK {
		t.Fatalf("metric export status = %d, body = %s", status, string(rawM))
	}
	recsM := parseCSV(rawM)
	if len(recsM) != 4 {
		t.Fatalf("metric export rows = %d, want 4 (header + 3)", len(recsM))
	}
	if recsM[1][0] != "Alpha Inner Field · Main Harbor" || recsM[1][1] != "2.0 m – 4.0 m" {
		t.Fatalf("metric Alpha depth = %v, want 2.0 m – 4.0 m", recsM[1])
	}
	if recsM[2][0] != "Bravo Empty Field · Main Harbor" || recsM[2][1] != "" {
		t.Fatalf("metric Bravo depth = %v, want blank", recsM[2])
	}
	if recsM[3][0] != "Delta Uniform Restricted · Main Harbor" || recsM[3][1] != "3.0 m" {
		t.Fatalf("metric Delta depth = %v, want 3.0 m", recsM[3])
	}
	// Restore ft default for subsequent assertions.
	if _, err := superPool.Exec(ctx, `UPDATE harbor_settings SET depth_unit = 'ft' WHERE tenant_id = $1`, ptownID); err != nil {
		t.Fatal(err)
	}

	// 3. Filter, view, search, and sort parity against GET /admin/areas/directory.
	formatDirExpectedArea := func(it AreasDirectoryItem) string {
		name := strings.TrimSpace(it.Name)
		if name == "" {
			name = "Unnamed area"
		}
		if it.HarborName != nil && strings.TrimSpace(*it.HarborName) != "" {
			name += " · " + strings.TrimSpace(*it.HarborName)
		}
		if it.Archived {
			name += " (Archived)"
		}
		// Match CSV formula neutralization for parity comparison.
		return csv.SanitizeFormula(name)
	}

	parityCases := []struct {
		name    string
		query   url.Values
		filters map[string]any
	}{
		{
			name:    "default all name asc",
			query:   url.Values{},
			filters: map[string]any{"view": "all", "sortBy": "name", "sortDir": "asc"},
		},
		{
			name:    "mooring_fields moorings desc",
			query:   url.Values{"view": {"mooring_fields"}, "sort": {"moorings"}, "dir": {"desc"}},
			filters: map[string]any{"view": "mooring_fields", "sortBy": "moorings", "sortDir": "desc"},
		},
		{
			name:    "all moorings asc (nulls last)",
			query:   url.Values{"view": {"all"}, "sort": {"moorings"}, "dir": {"asc"}},
			filters: map[string]any{"view": "all", "sortBy": "moorings", "sortDir": "asc"},
		},
		{
			name:    "all waiting desc",
			query:   url.Values{"view": {"all"}, "sort": {"waiting"}, "dir": {"desc"}},
			filters: map[string]any{"view": "all", "sortBy": "waiting", "sortDir": "desc"},
		},
		{
			name:    "restricted kind desc",
			query:   url.Values{"view": {"restricted"}, "sort": {"kind"}, "dir": {"desc"}},
			filters: map[string]any{"view": "restricted", "sortBy": "kind", "sortDir": "desc"},
		},
		{
			name:    "archived name desc",
			query:   url.Values{"view": {"archived"}, "sort": {"name"}, "dir": {"desc"}},
			filters: map[string]any{"view": "archived", "sortBy": "name", "sortDir": "desc"},
		},
		{
			name:    "criteria kind + waitlist open",
			query:   url.Values{"kind": {"mooring_field"}, "waitlist": {"open"}},
			filters: map[string]any{"criteria": map[string]any{"kind": "mooring_field", "waitlist": "open"}},
		},
		{
			name:    "criteria waitlist closed",
			query:   url.Values{"waitlist": {"closed"}},
			filters: map[string]any{"criteria": map[string]any{"waitlist": "closed"}},
		},
		{
			name:    "criteria geometry missing",
			query:   url.Values{"geometry": {"missing"}},
			filters: map[string]any{"criteria": map[string]any{"geometry": "missing"}},
		},
		{
			name:    "search harbor name",
			query:   url.Values{"q": {"Main Harbor"}},
			filters: map[string]any{"q": "Main Harbor"},
		},
		{
			name:    "search LIKE wildcard escaped empty result",
			query:   url.Values{"q": {"100%_no_match"}},
			filters: map[string]any{"q": "100%_no_match"},
		},
	}

	for _, tc := range parityCases {
		dirItems := fetchAllDirItems(ptownAdmin, tc.query)
		st, _, body := postExport(ptownAdmin, map[string]any{
			"filters": tc.filters,
			"columns": []string{"area"},
		})
		if st != http.StatusOK {
			t.Fatalf("parity %s: export status=%d body=%s", tc.name, st, string(body))
		}
		rows := parseCSV(body)
		if len(rows)-1 != len(dirItems) {
			t.Fatalf("parity %s: export len=%d, directory len=%d", tc.name, len(rows)-1, len(dirItems))
		}
		for i, it := range dirItems {
			want := formatDirExpectedArea(it)
			if rows[i+1][0] != want {
				t.Fatalf("parity %s row %d: export=%q, directory=%q", tc.name, i, rows[i+1][0], want)
			}
		}
	}

	// 4. Exact selectedIds across mooring_fields + restricted_areas + archived rows + deduplication + custom column order.
	status, _, rawSel := postExport(ptownAdmin, map[string]any{
		"selectedIds": []uuid.UUID{
			fieldAlphaID,
			echoDryID,
			archivedFieldID,
			archivedRestrictedID,
			fieldAlphaID, // duplicate must deduplicate
		},
		// Filters other than sort must be ignored when selectedIds is non-empty.
		"filters": map[string]any{
			"view":     "restricted",
			"q":        "does-not-match-anything",
			"sortBy":   "name",
			"sortDir":  "desc",
			"criteria": map[string]any{"geometry": "missing"},
		},
		"columns": []string{"kind", "area", "geometry"},
	})
	if status != http.StatusOK {
		t.Fatalf("selectedIds export status = %d, body = %s", status, string(rawSel))
	}
	selRecs := parseCSV(rawSel)
	if strings.Join(selRecs[0], "|") != "Kind|Area|Geometry" {
		t.Fatalf("selectedIds custom headers = %v", selRecs[0])
	}
	if len(selRecs)-1 != 4 {
		t.Fatalf("selectedIds rows = %d, want 4: %v", len(selRecs)-1, selRecs)
	}
	wantSelAreasDesc := []string{
		"Zulu Archived Restricted (Archived)",
		"Zulu Archived Field · Main Harbor (Archived)",
		"Echo Dry Restricted · Main Harbor",
		"Alpha Inner Field · Main Harbor",
	}
	for i, wantArea := range wantSelAreasDesc {
		if selRecs[i+1][1] != wantArea {
			t.Fatalf("selectedIds row %d area = %q, want %q", i, selRecs[i+1][1], wantArea)
		}
	}

	// 5. Formula-injection neutralization (=CMD(), +SUM(), -1, @foo with quotes/comma, leading space/tab/CR).
	status, _, rawFormula := postExport(ptownAdmin, map[string]any{
		"selectedIds": []uuid.UUID{formulaEqID, formulaPlusID, formulaMinusID, formulaAtID, formulaSpaceEqID, formulaTabEqID, formulaCrPlusID},
		"columns":     []string{"area", "kind"},
	})
	if status != http.StatusOK {
		t.Fatalf("formula export status = %d, body = %s", status, string(rawFormula))
	}
	formulaRecs := parseCSV(rawFormula)
	if len(formulaRecs)-1 != 7 {
		t.Fatalf("formula export rows = %d, want 7", len(formulaRecs)-1)
	}
	gotFormulas := map[string]bool{}
	for _, r := range formulaRecs[1:] {
		if !strings.HasPrefix(r[0], "'") {
			t.Fatalf("formula cell was not neutralized with leading apostrophe: %q", r[0])
		}
		gotFormulas[r[0]] = true
	}
	for _, wantCell := range []string{
		"'=CMD('calc')",
		"'+SUM(A1:A2)",
		"'-1+1",
		`'@foo, "quoted"`,
		"'=1+1",
		"'=2+2",
		"'+3+3",
	} {
		if !gotFormulas[wantCell] {
			t.Fatalf("missing neutralized formula cell %q; got %v", wantCell, gotFormulas)
		}
	}
	// Verify RFC 4180 quoting on raw CSV line for `@foo, "quoted"`.
	if !strings.Contains(string(rawFormula), `"'@foo, ""quoted""",Restricted area`) {
		t.Fatalf("raw CSV missing RFC 4180 quoted formula cell; raw=%q", string(rawFormula))
	}

	// 6. Validation errors (400 with exact field).
	badRequests := []struct {
		name      string
		body      any
		wantField string
	}{
		{"actions column rejected", map[string]any{"columns": []string{"actions"}}, "columns"},
		{"unknown column", map[string]any{"columns": []string{"area", "bogus"}}, "columns"},
		{"duplicate column", map[string]any{"columns": []string{"area", "area"}}, "columns"},
		{"invalid view", map[string]any{"filters": map[string]any{"view": "harbors"}}, "filters.view"},
		{"invalid sortBy", map[string]any{"filters": map[string]any{"sortBy": "rules"}}, "filters.sortBy"},
		{"invalid sortDir", map[string]any{"filters": map[string]any{"sortDir": "up"}}, "filters.sortDir"},
		{"unknown criteria key", map[string]any{"filters": map[string]any{"criteria": map[string]any{"harbor": "main"}}}, "filters.criteria.harbor"},
		{"invalid kind", map[string]any{"filters": map[string]any{"criteria": map[string]any{"kind": "harbor"}}}, "filters.criteria.kind"},
		{"invalid waitlist", map[string]any{"filters": map[string]any{"criteria": map[string]any{"waitlist": "maybe"}}}, "filters.criteria.waitlist"},
		{"invalid geometry", map[string]any{"filters": map[string]any{"criteria": map[string]any{"geometry": "broken"}}}, "filters.criteria.geometry"},
		{"non-string criteria", map[string]any{"filters": map[string]any{"criteria": map[string]any{"kind": 42}}}, "filters.criteria.kind"},
		{"nil uuid selectedIds", map[string]any{"selectedIds": []string{uuid.Nil.String()}}, "selectedIds"},
		{"unknown body field", map[string]any{"unexpected": true}, ""},
	}
	for _, tc := range badRequests {
		st, _, body := postExport(ptownAdmin, tc.body)
		if st != http.StatusBadRequest {
			t.Fatalf("%s: status = %d, want 400 (body=%s)", tc.name, st, string(body))
		}
		var errResp ErrorResponse
		if err := json.Unmarshal(body, &errResp); err != nil {
			t.Fatalf("%s: decode error JSON: %v", tc.name, err)
		}
		if tc.wantField != "" && (errResp.Field == nil || *errResp.Field != tc.wantField) {
			t.Fatalf("%s: field = %v, want %q (msg=%q)", tc.name, errResp.Field, tc.wantField, errResp.Message)
		}
	}

	// 7. Security: 401 unauthenticated, 403 non-admin, foreign selectedIds, cross-tenant isolation, superuser in town.
	if st, _, _ := postExport(unauthed, map[string]any{}); st != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", st)
	}
	if st, _, _ := postExport(ptownBoater, map[string]any{}); st != http.StatusForbidden {
		t.Fatalf("non-admin boater status = %d, want 403", st)
	}

	// Cross-tenant selectedIds must return 0 data rows (header only).
	status, _, rawForeignSel := postExport(ptownAdmin, map[string]any{
		"selectedIds": []uuid.UUID{glouFieldID, glouRestrictedID},
	})
	if status != http.StatusOK {
		t.Fatalf("foreign selectedIds status = %d, want 200", status)
	}
	if foreignRecs := parseCSV(rawForeignSel); len(foreignRecs) != 1 {
		t.Fatalf("foreign selectedIds leaked rows: got %d records (want header only)", len(foreignRecs))
	}

	// Cross-tenant export as glou admin sees only Gloucester's 2 areas.
	status, glouHdr, rawGlou := postExport(glouAdmin, map[string]any{})
	if status != http.StatusOK {
		t.Fatalf("glou export status = %d", status)
	}
	if !strings.Contains(glouHdr.Get("Content-Disposition"), "glou-areas.csv") {
		t.Fatalf("glou Content-Disposition = %q, want glou-areas.csv", glouHdr.Get("Content-Disposition"))
	}
	glouRecs := parseCSV(rawGlou)
	if len(glouRecs)-1 != 2 || glouRecs[1][0] != "Glou Outer Field" || glouRecs[2][0] != "Glou Restricted Channel" {
		t.Fatalf("unexpected glou export rows: %v", glouRecs)
	}

	// Cross-town admin cookie sent to another town's export endpoint must be denied with 403.
	crossTownReq, err := http.NewRequest(http.MethodPost, "http://"+addr+"/ptown/api/v1/admin/areas/directory/export", bytes.NewReader([]byte(`{}`)))
	if err != nil {
		t.Fatal(err)
	}
	crossTownReq.Host = "harbor.app"
	crossTownReq.Header.Set("Content-Type", "application/json")
	crossTownReq.Header.Set("X-CSRF-Token", glouAdmin.csrf)
	crossResp, err := glouAdmin.http.Do(crossTownReq)
	if err != nil {
		t.Fatal(err)
	}
	crossResp.Body.Close()
	if crossResp.StatusCode != http.StatusForbidden {
		t.Fatalf("glou admin calling ptown export status = %d, want 403", crossResp.StatusCode)
	}

	// Platform superuser inside a town has standing access without a users row.
	status, _, rawSuper := postExport(superPtown, map[string]any{
		"selectedIds": []uuid.UUID{fieldAlphaID},
		"columns":     []string{"area", "kind"},
	})
	if status != http.StatusOK {
		t.Fatalf("superuser in ptown export status = %d, body = %s", status, string(rawSuper))
	}
	superRecs := parseCSV(rawSuper)
	if len(superRecs) != 2 || superRecs[1][0] != "Alpha Inner Field · Main Harbor" {
		t.Fatalf("superuser export rows = %v", superRecs)
	}
	var superUserRows int
	if err := superPool.QueryRow(ctx,
		`SELECT count(*) FROM users u JOIN identity_emails ie ON ie.identity_id = u.identity_id WHERE ie.email = 'aexp-super@harbor.app'`,
	).Scan(&superUserRows); err != nil {
		t.Fatal(err)
	}
	if superUserRows != 0 {
		t.Fatalf("superuser export created %d users rows, want 0", superUserRows)
	}

	// Platform superuser at apex (no town slug) must receive 403 on town-admin export route.
	if st, _, _ := postExport(superApex, map[string]any{}); st != http.StatusForbidden {
		t.Fatalf("superuser at apex export status = %d, want 403", st)
	}
}
