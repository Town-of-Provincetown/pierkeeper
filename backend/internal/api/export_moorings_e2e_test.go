package api

import (
	"bytes"
	"context"
	encodingcsv "encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/csv"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
)

func TestExportMooringsDirectoryFormattingAndValidation(t *testing.T) {
	t.Parallel()

	// Verify canonical 9-column order and headers.
	defaultCols := mooringsExportColumns.DefaultColumns()
	wantKeys := []string{"mooring", "holder", "vessel", "useClass", "nextInspection", "status", "depth", "ratedCapacity", "anchor"}
	wantHeaders := []string{"Mooring", "Holder", "Vessel", "Use class", "Next inspection", "Status", "Depth at MLLW", "Rated to", "Anchor"}
	if len(defaultCols) != len(wantKeys) {
		t.Fatalf("column count = %d, want %d", len(defaultCols), len(wantKeys))
	}
	for i := range wantKeys {
		if defaultCols[i].Key != wantKeys[i] || defaultCols[i].Header != wantHeaders[i] {
			t.Fatalf("col[%d] = (%q, %q), want (%q, %q)", i, defaultCols[i].Key, defaultCols[i].Header, wantKeys[i], wantHeaders[i])
		}
	}

	// Mooring label and field fallbacks.
	if got := formatMooringExportMooring(mooringExportRow{row: gen.ExportMooringsDirectoryRow{Label: "  ", FieldName: ""}}); got != "(unlabeled) (Outside fields)" {
		t.Fatalf("mooring fallback = %q", got)
	}
	if got := formatMooringExportMooring(mooringExportRow{row: gen.ExportMooringsDirectoryRow{Label: "A-1", FieldName: "West Basin"}}); got != "A-1 (West Basin)" {
		t.Fatalf("mooring labeled = %q", got)
	}

	// Holder formatting and unassigned privacy guard.
	if got := formatMooringExportHolder(mooringExportRow{row: gen.ExportMooringsDirectoryRow{DerivedTenure: "available", HolderName: "Leak", HolderEmail: "leak@ptown.test"}}); got != "" {
		t.Fatalf("unassigned holder = %q, want blank", got)
	}
	if got := formatMooringExportHolder(mooringExportRow{row: gen.ExportMooringsDirectoryRow{DerivedTenure: "assigned", HolderName: "Alice", HolderEmail: "alice@ptown.test"}}); got != "Alice (alice@ptown.test)" {
		t.Fatalf("assigned holder name+email = %q", got)
	}
	if got := formatMooringExportHolder(mooringExportRow{row: gen.ExportMooringsDirectoryRow{DerivedTenure: "assigned", HolderName: "alice@ptown.test", HolderEmail: "ALICE@ptown.test"}}); got != "alice@ptown.test" {
		t.Fatalf("assigned holder equal email = %q", got)
	}
	if got := formatMooringExportHolder(mooringExportRow{row: gen.ExportMooringsDirectoryRow{DerivedTenure: "assigned", HolderName: "508-555-0199"}}); got != "508-555-0199" {
		t.Fatalf("assigned holder phone only = %q", got)
	}
	if got := formatMooringExportHolder(mooringExportRow{row: gen.ExportMooringsDirectoryRow{DerivedTenure: "assigned", HolderEmail: "only@ptown.test"}}); got != "only@ptown.test" {
		t.Fatalf("assigned holder email only = %q", got)
	}

	// Vessel formatting and unassigned privacy guard.
	if got := formatMooringExportVessel(mooringExportRow{row: gen.ExportMooringsDirectoryRow{DerivedTenure: "expired", VesselName: "Leak Boat", HasVesselLoaFt: true, VesselLoaFt: 30}}); got != "" {
		t.Fatalf("unassigned vessel = %q, want blank", got)
	}
	if got := formatMooringExportVessel(mooringExportRow{row: gen.ExportMooringsDirectoryRow{DerivedTenure: "assigned", VesselName: "Sea Breeze", HasVesselLoaFt: true, VesselLoaFt: 28.0}}); got != "Sea Breeze (28 ft)" {
		t.Fatalf("vessel integer LOA = %q", got)
	}
	if got := formatMooringExportVessel(mooringExportRow{row: gen.ExportMooringsDirectoryRow{DerivedTenure: "assigned", VesselName: "Harbor Star", HasVesselLoaFt: true, VesselLoaFt: 34.5}}); got != "Harbor Star (34.5 ft)" {
		t.Fatalf("vessel decimal LOA = %q", got)
	}
	if got := formatMooringExportVessel(mooringExportRow{row: gen.ExportMooringsDirectoryRow{DerivedTenure: "assigned", VesselName: "Dinghy", HasVesselLoaFt: false}}); got != "Dinghy" {
		t.Fatalf("vessel no LOA = %q", got)
	}
	if got := formatMooringExportVessel(mooringExportRow{row: gen.ExportMooringsDirectoryRow{DerivedTenure: "assigned"}}); got != "" {
		t.Fatalf("vessel empty = %q", got)
	}

	// Inspection formatting.
	dueAt := time.Date(2026, time.September, 5, 14, 0, 0, 0, time.UTC)
	for state, want := range map[string]string{
		"passed":      "Passed (Sep 5, 2026)",
		"due":         "Due (Sep 5, 2026)",
		"needs_work":  "Needs work (Sep 5, 2026)",
		"overdue":     "Overdue (Sep 5, 2026)",
		"failed":      "Failed (Sep 5, 2026)",
		"uninspected": "Uninspected",
	} {
		got := formatMooringExportNextInspection(mooringExportRow{
			row: gen.ExportMooringsDirectoryRow{
				InspectionState:        state,
				HasNextInspectionDueAt: true,
				NextInspectionDueAt:    pgtype.Timestamptz{Time: dueAt, Valid: true},
			},
		})
		if got != want {
			t.Fatalf("inspection %q = %q, want %q", state, got, want)
		}
	}

	// Separated tenure and physical state + off-position.
	for tenure, want := range map[string]string{
		"available":        "Available",
		"applied_for":      "Applied for",
		"assigned":         "Assigned",
		"inactive":         "Inactive",
		"expired_reserved": "Expired – reserved",
		"expired":          "Expired",
		"removed":          "Removed",
		"derelict":         "Derelict",
		"custom_fallback":  "custom_fallback",
	} {
		if got := mooringTenureStateLabel(tenure); got != want {
			t.Fatalf("tenure %q = %q, want %q", tenure, got, want)
		}
	}
	for phys, want := range map[string]string{
		"unknown":         "Unknown",
		"planned":         "Planned",
		"set_in_service":  "Set in service",
		"out_of_water":    "Out of water",
		"damaged":         "Damaged",
		"derelict":        "Derelict",
		"removed":         "Removed",
		"custom_fallback": "custom_fallback",
	} {
		if got := mooringPhysicalStateExportLabel(phys); got != want {
			t.Fatalf("physical %q = %q, want %q", phys, got, want)
		}
	}
	if got := formatMooringExportStatus(mooringExportRow{row: gen.ExportMooringsDirectoryRow{
		DerivedTenure: "available", PhysicalState: "damaged", IsOffPosition: true,
	}}); got != "Tenure: Available; Physical: Damaged; Off position" {
		t.Fatalf("status off position = %q", got)
	}
	if got := formatMooringExportStatus(mooringExportRow{row: gen.ExportMooringsDirectoryRow{
		DerivedTenure: "expired_reserved", PhysicalState: "unknown", IsOffPosition: false,
	}}); got != "Tenure: Expired – reserved; Physical: Unknown" {
		t.Fatalf("status on position = %q", got)
	}

	// Depth formatting (survey vs measured vs nil, 0.0 vs nil, ft vs m).
	negZero := -0.0
	measured := 2.0
	if got := formatMooringExportDepth(mooringExportRow{depthUnit: "ft", row: gen.ExportMooringsDirectoryRow{}}); got != "" {
		t.Fatalf("nil depth = %q, want blank", got)
	}
	if got := formatMooringExportDepth(mooringExportRow{depthUnit: "ft", row: gen.ExportMooringsDirectoryRow{HasSurveyDepthM: true, SurveyDepthM: 5.0, MeasuredDepthM: &measured}}); got != "16.4 ft" {
		t.Fatalf("survey depth ft = %q, want 16.4 ft", got)
	}
	if got := formatMooringExportDepth(mooringExportRow{depthUnit: "m", row: gen.ExportMooringsDirectoryRow{HasSurveyDepthM: true, SurveyDepthM: 5.0, MeasuredDepthM: &measured}}); got != "5.0 m" {
		t.Fatalf("survey depth m = %q, want 5.0 m", got)
	}
	if got := formatMooringExportDepth(mooringExportRow{depthUnit: "ft", row: gen.ExportMooringsDirectoryRow{MeasuredDepthM: &negZero}}); got != "0.0 ft" {
		t.Fatalf("zero depth ft = %q, want 0.0 ft", got)
	}
	if got := formatMooringExportDepth(mooringExportRow{depthUnit: "m", row: gen.ExportMooringsDirectoryRow{MeasuredDepthM: &negZero}}); got != "0.0 m" {
		t.Fatalf("zero depth m = %q, want 0.0 m", got)
	}

	// Rated capacity formatting (0 ft distinct from blank).
	var zeroNum, capNum pgtype.Numeric
	_ = zeroNum.Scan("0.00")
	_ = capNum.Scan("42.50")
	if got := formatMooringExportRatedCapacity(mooringExportRow{row: gen.ExportMooringsDirectoryRow{}}); got != "" {
		t.Fatalf("nil ratedCapacity = %q, want blank", got)
	}
	if got := formatMooringExportRatedCapacity(mooringExportRow{row: gen.ExportMooringsDirectoryRow{RatedCapacityFt: zeroNum}}); got != "0 ft" {
		t.Fatalf("zero ratedCapacity = %q, want 0 ft", got)
	}
	if got := formatMooringExportRatedCapacity(mooringExportRow{row: gen.ExportMooringsDirectoryRow{RatedCapacityFt: capNum}}); got != "42.5 ft" {
		t.Fatalf("decimal ratedCapacity = %q, want 42.5 ft", got)
	}

	// Anchor stays strictly blank.
	if got := defaultCols[8].Value(mooringExportRow{}); got != "" {
		t.Fatalf("anchor = %q, want blank", got)
	}

	// Filter parsing defaults and validation errors.
	p, err := parseMooringsExportParams(csv.Request{})
	if err != nil {
		t.Fatalf("empty request parse err: %v", err)
	}
	if p.ViewName != "all" || p.SortKey != "label" || p.SortDir != "asc" || p.HasSelectedIds || p.SelectedIds == nil {
		t.Fatalf("unexpected default params: %+v", p)
	}

	pDepth, err := parseMooringsExportParams(csv.Request{Filters: &csv.Filter{
		Q:      `100%_a\b`,
		SortBy: "depth",
		Criteria: map[string]any{
			"field":         "outside",
			"useClass":      "commercial",
			"status":        "available",
			"physicalState": "damaged",
			"inspection":    nil,
		},
	}})
	if err != nil {
		t.Fatalf("valid criteria parse err: %v", err)
	}
	if pDepth.SortDir != "desc" || pDepth.QPattern != `%100\%\_a\\b%` || pDepth.FieldFilter != "outside" || pDepth.UseClassFilter != "commercial" {
		t.Fatalf("unexpected parsed depth params: %+v", pDepth)
	}

	fieldUUID := uuid.New()
	pField, err := parseMooringsExportParams(csv.Request{Filters: &csv.Filter{
		Criteria: map[string]any{"field": fieldUUID.String(), "inspection": "   "},
	}})
	if err != nil {
		t.Fatalf("valid UUID field err: %v", err)
	}
	if pField.FieldFilter != "id" || !pField.FieldID.Valid || pField.FieldID.Bytes != fieldUUID || pField.InspectionFilter != "" {
		t.Fatalf("unexpected parsed field UUID params: %+v", pField)
	}

	badCases := []struct {
		name      string
		req       csv.Request
		wantField string
	}{
		{"bad view", csv.Request{Filters: &csv.Filter{View: "bogus"}}, "filters.view"},
		{"bad sortBy", csv.Request{Filters: &csv.Filter{SortBy: "bogus"}}, "filters.sortBy"},
		{"bad sortDir", csv.Request{Filters: &csv.Filter{SortDir: "sideways"}}, "filters.sortDir"},
		{"unknown criterion", csv.Request{Filters: &csv.Filter{Criteria: map[string]any{"secret": "1"}}}, "filters.criteria.secret"},
		{"non-string criterion", csv.Request{Filters: &csv.Filter{Criteria: map[string]any{"status": 42}}}, "filters.criteria.status"},
		{"bad field uuid", csv.Request{Filters: &csv.Filter{Criteria: map[string]any{"field": "not-a-uuid"}}}, "filters.criteria.field"},
		{"long useClass", csv.Request{Filters: &csv.Filter{Criteria: map[string]any{"useClass": strings.Repeat("x", 121)}}}, "filters.criteria.useClass"},
		{"bad status", csv.Request{Filters: &csv.Filter{Criteria: map[string]any{"status": "bogus"}}}, "filters.criteria.status"},
		{"bad physicalState", csv.Request{Filters: &csv.Filter{Criteria: map[string]any{"physicalState": "bogus"}}}, "filters.criteria.physicalState"},
		{"bad inspection", csv.Request{Filters: &csv.Filter{Criteria: map[string]any{"inspection": "bogus"}}}, "filters.criteria.inspection"},
	}
	for _, tc := range badCases {
		_, err := parseMooringsExportParams(tc.req)
		ve, ok := err.(*csv.ValidationError)
		if !ok {
			t.Fatalf("%s: err = %T (%v), want *csv.ValidationError", tc.name, err, err)
		}
		if ve.Field != tc.wantField {
			t.Fatalf("%s: field = %q, want %q", tc.name, ve.Field, tc.wantField)
		}
	}
}

func TestExportMooringsDirectoryE2E(t *testing.T) {
	addr, superDSN, server, store, ptownID, glouID := setupTablePrefsEnv(t)
	server.spatial = spatial.NewService(store)
	ctx := context.Background()

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	// Seed identities: ptown admin, ptown boater, holders, glou admin, and platform superuser without a ptown row.
	adminID := seedIdentityWithPassword(t, superPool, "mexp-admin@ptown.test", "Harbor Admin", false)
	boaterID := seedIdentityWithPassword(t, superPool, "mexp-boater@ptown.test", "Plain Boater", false)
	holderAlphaID := seedIdentityWithPassword(t, superPool, "mexp-alpha@ptown.test", "Alice Skipper", false)
	holderBravoID := seedIdentityWithPassword(t, superPool, "mexp-bravo@ptown.test", "Bob Mariner", false)
	holderFormulaID := seedIdentityWithPassword(t, superPool, "mexp-formula@ptown.test", "=SUM(1,2)", false)
	glouAdminID := seedIdentityWithPassword(t, superPool, "mexp-admin@glou.test", "Glou Admin", false)
	_ = seedIdentityWithPassword(t, superPool, "mexp-super@harbor.app", "Platform Super", true)

	var holderAlphaMember, holderBravoMember, holderFormulaMember uuid.UUID
	if _, err := superPool.Exec(ctx,
		`INSERT INTO users (tenant_id, identity_id, role, status)
		 VALUES ($1, $2, 'admin', 'active'), ($1, $3, 'user', 'active'), ($4, $5, 'admin', 'active')`,
		ptownID, adminID, boaterID, glouID, glouAdminID,
	); err != nil {
		t.Fatalf("seed users: %v", err)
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
		ptownID, holderFormulaID,
	).Scan(&holderFormulaMember); err != nil {
		t.Fatal(err)
	}

	// Seed ptown harbor settings (depth_unit = 'ft' initially; glou has NO harbor_settings row so it tests default 'ft').
	if _, err := superPool.Exec(ctx,
		`INSERT INTO harbor_settings (tenant_id, ownership_visibility, depth_unit, mooring_inspection_interval_months, mooring_off_position_tolerance_m)
		 VALUES ($1, 'occupancy_only', 'ft', 12, 10.0)`,
		ptownID,
	); err != nil {
		t.Fatal(err)
	}

	// Seed active PostGIS depth survey covering (-70.20..-70.18, 42.04..42.06) = West Basin with constant 5.0 m MLLW depth.
	// low_water_offset_m (0.0) - raster pixel (-5.0) = 5.0 m -> 16.4 ft.
	var surveyID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO depth_surveys (tenant_id, name, source_srid, vertical_datum, low_water_offset_m)
		VALUES ($1, 'West Basin Survey', 4326, 'MLLW', 0.0) RETURNING id`,
		ptownID,
	).Scan(&surveyID); err != nil {
		t.Fatalf("seed depth_surveys: %v", err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO depth_raster_tiles (tenant_id, survey_id, rast)
		VALUES ($1, $2, ST_AddBand(ST_MakeEmptyRaster(10, 10, -70.20, 42.06, 0.002, -0.002, 0, 0, 4326), '32BF'::text, -5.0, -9999))`,
		ptownID, surveyID,
	); err != nil {
		t.Fatalf("seed depth_raster_tiles: %v", err)
	}

	// Seed mooring fields.
	var westFieldID, eastFieldID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO mooring_fields (tenant_id, name, geom)
		VALUES ($1, 'West Basin', ST_GeomFromText('POLYGON((-70.20 42.04, -70.18 42.04, -70.18 42.06, -70.20 42.06, -70.20 42.04))', 4326))
		RETURNING id`, ptownID).Scan(&westFieldID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO mooring_fields (tenant_id, name, geom)
		VALUES ($1, 'East Reach', ST_GeomFromText('POLYGON((-70.17 42.04, -70.15 42.04, -70.15 42.06, -70.17 42.06, -70.17 42.04))', 4326))
		RETURNING id`, ptownID).Scan(&eastFieldID); err != nil {
		t.Fatal(err)
	}

	// Seed vessel type and vessels.
	var vtPowerID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO vessel_types (tenant_id, name, slug) VALUES ($1, 'Powerboat', 'powerboat') RETURNING id`,
		ptownID,
	).Scan(&vtPowerID); err != nil {
		t.Fatal(err)
	}
	insertVessel := func(identID uuid.UUID, name string, loa float64, registerInPtown bool) uuid.UUID {
		var vid uuid.UUID
		if err := superPool.QueryRow(ctx, `
			INSERT INTO vessels (origin_tenant_id, identity_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
			VALUES ($1, $2, $3, 'Powerboat', 'powerboat', $4, $5) RETURNING id`,
			ptownID, identID, vtPowerID, name, loa,
		).Scan(&vid); err != nil {
			t.Fatal(err)
		}
		if registerInPtown {
			if _, err := superPool.Exec(ctx,
				`INSERT INTO tenant_vessel_registrations (tenant_id, vessel_id) VALUES ($1, $2)`,
				ptownID, vid,
			); err != nil {
				t.Fatal(err)
			}
		}
		return vid
	}
	vAlpha := insertVessel(holderAlphaID, "Sea Breeze", 28.0, true)
	vBravo := insertVessel(holderBravoID, "Harbor Star", 34.5, true)
	vFormula := insertVessel(holderFormulaID, "+1+1 Yacht", 22.0, true)

	// Permit type for assignments.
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

	insertMooring := func(tid uuid.UUID, label string, lng, lat float64, status, physicalState string, useClass *string, measuredDepth, ratedCapacity *float64, legacyHolder, legacyVessel *string, removed bool) uuid.UUID {
		var mid uuid.UUID
		var removedAt *time.Time
		if removed {
			now := time.Now().UTC()
			removedAt = &now
		}
		holderName := ""
		if legacyHolder != nil {
			holderName = *legacyHolder
		}
		vesselName := ""
		if legacyVessel != nil {
			vesselName = *legacyVessel
		}
		if err := superPool.QueryRow(ctx, `
			INSERT INTO moorings (tenant_id, label, geom, reserved_radius_m, status, physical_state, use_class, measured_depth_m, rated_capacity_ft, holder_name, vessel_name, removed_at)
			VALUES ($1, $2, ST_SetSRID(ST_MakePoint($3, $4), 4326), 15.0, $5, $6, $7, $8, $9, $10, $11, $12)
			RETURNING id`,
			tid, label, lng, lat, status, physicalState, useClass, measuredDepth, ratedCapacity, holderName, vesselName, removedAt,
		).Scan(&mid); err != nil {
			t.Fatalf("insert mooring %s: %v", label, err)
		}
		return mid
	}

	appSeq := 2026100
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

	// Cross-tenant Gloucester mooring (must never leak into ptown even by selectedIds).
	glouMooringID := insertMooring(glouID, "GL-99", -70.66, 42.61, "available", "set_in_service", strPtr("commercial"), f64Ptr(5.5), f64Ptr(40.0), nil, nil, false)

	// Soft-deleted ptown mooring (must never export even by selectedIds).
	removedMooringID := insertMooring(ptownID, "REM-01", -70.16, 42.05, "available", "removed", strPtr("recreational"), f64Ptr(4.0), f64Ptr(30.0), nil, nil, true)

	// 1) A-100%: assigned, inside West Basin survey raster (5.0 m survey overrides 2.0 m measured), rated=0 ("0 ft"), passed inspection, off-position.
	m1 := insertMooring(ptownID, "A-100%", -70.19, 42.05, "available", "set_in_service", strPtr("commercial"), f64Ptr(2.0), f64Ptr(0.0), nil, nil, false)
	assignPermitAndTenure(m1, holderAlphaMember, vAlpha, "PRM-101", "active", true)
	insertInspection(ptownID, m1, now.AddDate(0, -6, 0), "pass")
	insertPositionCheck(ptownID, m1, -70.1903, 42.0502, 24.5, true, nil)

	// 2) B-200: assigned, East Reach (outside survey raster), measured depth = 0.0 ("0.0 ft" / "0.0 m"), rated = 42, overdue inspection.
	m2 := insertMooring(ptownID, "B-200", -70.16, 42.05, "assigned", "set_in_service", strPtr("recreational"), f64Ptr(0.0), f64Ptr(42.0), nil, nil, false)
	assignPermitAndTenure(m2, holderBravoMember, vBravo, "PRM-202", "active", true)
	insertInspection(ptownID, m2, now.AddDate(0, -14, 0), "pass")

	// 3) =CMD(): assigned, East Reach, formula triggers in label, holder name, vessel name, and useClass; needs_work inspection.
	m3 := insertMooring(ptownID, "=CMD()", -70.158, 42.05, "assigned", "out_of_water", strPtr("@commercial"), f64Ptr(4.1), f64Ptr(30.0), nil, nil, false)
	assignPermitAndTenure(m3, holderFormulaMember, vFormula, "PRM-303", "active", true)
	insertInspection(ptownID, m3, now.AddDate(0, -2, 0), "needs_work")

	// 4) D-400: available + damaged (separated tenure & physical), outside fields, unknown useClass, failed inspection, off-position, legacy holder/vessel MUST STAY HIDDEN.
	m4 := insertMooring(ptownID, "D-400", -70.10, 42.02, "available", "damaged", nil, f64Ptr(2.5), f64Ptr(20.0), strPtr("Hidden Legacy Holder"), strPtr("Hidden Legacy Boat"), false)
	insertInspection(ptownID, m4, now.AddDate(0, -1, 0), "fail")
	insertPositionCheck(ptownID, m4, -70.1004, 42.0203, 31.0, true, nil)

	// 5) E-500: available + due inspection (within 30 days), East Reach.
	m5 := insertMooring(ptownID, "E-500", -70.155, 42.05, "available", "set_in_service", strPtr("recreational"), f64Ptr(3.8), f64Ptr(28.0), nil, nil, false)
	insertInspection(ptownID, m5, now.AddDate(0, -11, -15), "pass")

	// 6) F-600: expired tenure + unknown physical state, outside fields, uninspected, NULL depth & NULL ratedCapacity, adopted position check (NOT off-position).
	m6 := insertMooring(ptownID, "F-600", -70.12, 42.01, "assigned", "unknown", nil, nil, nil, nil, nil, false)
	assignPermitAndTenure(m6, holderBravoMember, vBravo, "PRM-OLD", "expired", false)
	adoptedTime := now.Add(-2 * time.Hour)
	insertPositionCheck(ptownID, m6, -70.1202, 42.0102, 18.0, true, &adoptedTime)

	// 7..30) 24 additional available moorings in East Reach (Zulu 01..Zulu 24) -> 30 active ptown moorings (> 25 page size).
	for i := 1; i <= 24; i++ {
		_ = insertMooring(
			ptownID,
			fmt.Sprintf("Zulu %02d", i),
			-70.165+float64(i)*0.0004,
			42.045,
			"available",
			"set_in_service",
			strPtr("recreational"),
			f64Ptr(float64(3)+float64(i)*0.1),
			f64Ptr(float64(25+i)),
			nil,
			nil,
			false,
		)
	}

	admin := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, admin, "mexp-admin@ptown.test")

	boater := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, boater, "mexp-boater@ptown.test")

	superClient := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, superClient, "mexp-super@harbor.app")

	glouAdmin := newPrefTestClient(t, addr, "glou")
	loginPrefClient(t, glouAdmin, "mexp-admin@glou.test")

	var auditBefore, feedBefore int
	if err := superPool.QueryRow(ctx, `SELECT COUNT(*) FROM admin_audit_log WHERE tenant_id = $1`, ptownID).Scan(&auditBefore); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `SELECT COUNT(*) FROM activity_feed WHERE tenant_id = $1`, ptownID).Scan(&feedBefore); err != nil {
		t.Fatal(err)
	}

	postExport := func(client *prefTestClient, body any) (int, http.Header, []byte) {
		r := client.do(http.MethodPost, "/api/v1/admin/moorings/directory/export", body)
		defer r.Body.Close()
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read export body: %v", err)
		}
		return r.StatusCode, r.Header, raw
	}

	parseCSV := func(raw []byte) [][]string {
		if !bytes.HasPrefix(raw, csv.BOM) {
			t.Fatalf("export missing UTF-8 BOM prefix: %x", raw[:min(6, len(raw))])
		}
		withoutBOM := raw[len(csv.BOM):]
		if !bytes.Contains(withoutBOM, []byte("\r\n")) {
			t.Fatalf("export missing CRLF line endings")
		}
		rd := encodingcsv.NewReader(bytes.NewReader(withoutBOM))
		recs, err := rd.ReadAll()
		if err != nil {
			t.Fatalf("parse CSV: %v", err)
		}
		return recs
	}

	getDirAllPages := func(qs string) []MooringsDirectoryItem {
		var out []MooringsDirectoryItem
		for page := 1; ; page++ {
			sep := "?"
			if strings.Contains(qs, "?") {
				sep = "&"
			}
			r := admin.do(http.MethodGet, fmt.Sprintf("/api/v1/admin/moorings/directory%s%spage=%d&pageSize=25", qs, sep, page), nil)
			var p MooringsDirectoryPage
			if r.StatusCode != http.StatusOK {
				_ = r.Body.Close()
				t.Fatalf("GET directory %q page %d status = %d", qs, page, r.StatusCode)
			}
			if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
				_ = r.Body.Close()
				t.Fatalf("decode directory %q: %v", qs, err)
			}
			_ = r.Body.Close()
			out = append(out, p.Items...)
			if len(out) >= p.Meta.Total || len(p.Items) == 0 {
				break
			}
		}
		return out
	}

	// 1. Auth guards: 401 unauthenticated, 403 non-admin boater, 200 platform superuser without town row.
	anon := newPrefTestClient(t, addr, "ptown")
	anon.ensureCSRF()
	if code, _, _ := postExport(anon, map[string]any{}); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated export status = %d, want 401", code)
	}

	if code, _, _ := postExport(boater, map[string]any{}); code != http.StatusForbidden {
		t.Fatalf("non-admin export status = %d, want 403", code)
	}

	if code, _, superRaw := postExport(superClient, map[string]any{}); code != http.StatusOK {
		t.Fatalf("platform superuser export status = %d, want 200", code)
	} else if recs := parseCSV(superRaw); len(recs) != 31 {
		t.Fatalf("platform superuser export rows = %d (incl header), want 31", len(recs))
	}

	// 2. Full unbounded (>25 rows) default export, headers, BOM, CRLF, cell values, formula escaping, zero vs null, blank anchor.
	code, hdrs, raw := postExport(admin, map[string]any{})
	if code != http.StatusOK {
		t.Fatalf("default export status = %d body=%s", code, string(raw))
	}
	if ct := hdrs.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want text/csv; charset=utf-8", ct)
	}
	if cd := hdrs.Get("Content-Disposition"); !strings.Contains(cd, "attachment") || !strings.Contains(cd, "ptown-moorings.csv") {
		t.Fatalf("Content-Disposition = %q, want attachment ptown-moorings.csv", cd)
	}
	if cc := hdrs.Get("Cache-Control"); cc != "private, no-store" {
		t.Fatalf("Cache-Control = %q, want private, no-store", cc)
	}
	if xcto := hdrs.Get("X-Content-Type-Options"); xcto != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", xcto)
	}

	recs := parseCSV(raw)
	if len(recs) != 31 {
		t.Fatalf("default export record count = %d (incl header), want 31 (30 moorings > 25 page size)", len(recs))
	}
	wantHdr := []string{"Mooring", "Holder", "Vessel", "Use class", "Next inspection", "Status", "Depth at MLLW", "Rated to", "Anchor"}
	for i, w := range wantHdr {
		if recs[0][i] != w {
			t.Fatalf("header[%d] = %q, want %q", i, recs[0][i], w)
		}
	}

	// Parity check against GET /admin/moorings/directory (all 30 items across 2 pages).
	dirAll := getDirAllPages("")
	if len(dirAll) != 30 {
		t.Fatalf("GET directory all len = %d, want 30", len(dirAll))
	}
	byMooring := map[string][]string{}
	for idx, row := range recs[1:] {
		if row[8] != "" {
			t.Fatalf("row %d anchor = %q, want strictly blank", idx, row[8])
		}
		if strings.Contains(row[0], "GL-99") || strings.Contains(row[0], "REM-01") {
			t.Fatalf("leaked foreign or removed mooring: %v", row)
		}
		byMooring[row[0]] = row

		// Verify ordering parity with GET /admin/moorings/directory.
		item := dirAll[idx]
		expectedPrefix := item.Label
		if strings.HasPrefix(expectedPrefix, "=") {
			expectedPrefix = "'" + expectedPrefix
		}
		if !strings.HasPrefix(row[0], expectedPrefix+" (") {
			t.Fatalf("row[%d] mooring = %q, want prefix %q (matching GET directory)", idx, row[0], expectedPrefix+" (")
		}
		// Verify inspection due date matches #247.
		if item.InspectionState != MooringsDirectoryInspectionStateUninspected && item.NextInspectionDueAt != nil {
			wantDate := item.NextInspectionDueAt.UTC().Format("Jan 2, 2006")
			if !strings.Contains(row[4], "("+wantDate+")") {
				t.Fatalf("row[%d] nextInspection = %q, want date (%s)", idx, row[4], wantDate)
			}
		}
	}

	// Verify A-100%: survey depth (5.0 m -> 16.4 ft) overrides measured 2.0 m; rated=0 -> "0 ft"; separated status + Off position.
	rA100 := byMooring["A-100% (West Basin)"]
	if rA100 == nil {
		t.Fatalf("missing A-100%% row in export")
	}
	if rA100[1] != "Alice Skipper (mexp-alpha@ptown.test)" {
		t.Fatalf("A-100%% holder = %q", rA100[1])
	}
	if rA100[2] != "Sea Breeze (28 ft)" {
		t.Fatalf("A-100%% vessel = %q", rA100[2])
	}
	if rA100[3] != "commercial" {
		t.Fatalf("A-100%% useClass = %q", rA100[3])
	}
	if !strings.HasPrefix(rA100[4], "Passed (") {
		t.Fatalf("A-100%% nextInspection = %q, want Passed (...)", rA100[4])
	}
	if rA100[5] != "Tenure: Assigned; Physical: Set in service; Off position" {
		t.Fatalf("A-100%% status = %q", rA100[5])
	}
	if rA100[6] != "16.4 ft" {
		t.Fatalf("A-100%% depth = %q, want 16.4 ft (survey overrides measured)", rA100[6])
	}
	if rA100[7] != "0 ft" {
		t.Fatalf("A-100%% ratedCapacity = %q, want 0 ft", rA100[7])
	}

	// Verify B-200: measured depth 0.0 -> "0.0 ft"; decimal vessel LOA 34.5 ft; overdue inspection.
	rB200 := byMooring["B-200 (East Reach)"]
	if rB200 == nil {
		t.Fatalf("missing B-200 row")
	}
	if rB200[2] != "Harbor Star (34.5 ft)" || rB200[6] != "0.0 ft" || rB200[7] != "42 ft" || !strings.HasPrefix(rB200[4], "Overdue (") {
		t.Fatalf("B-200 row mismatch: %v", rB200)
	}

	// Verify formula neutralization on =CMD() row (=, +, @ triggers prefixed with single quote).
	rFormula := byMooring["'=CMD() (East Reach)"]
	if rFormula == nil {
		t.Fatalf("missing formula-neutralized '=CMD() (East Reach) row; keys=%v", len(byMooring))
	}
	if rFormula[1] != "'=SUM(1,2) (mexp-formula@ptown.test)" {
		t.Fatalf("formula holder = %q, want leading quote", rFormula[1])
	}
	if rFormula[2] != "'+1+1 Yacht (22 ft)" {
		t.Fatalf("formula vessel = %q, want leading quote", rFormula[2])
	}
	if rFormula[3] != "'@commercial" {
		t.Fatalf("formula useClass = %q, want leading quote", rFormula[3])
	}
	if !strings.HasPrefix(rFormula[4], "Needs work (") || rFormula[5] != "Tenure: Assigned; Physical: Out of water" {
		t.Fatalf("formula status/insp mismatch: %v", rFormula)
	}

	// Verify D-400: unassigned hides legacy holder/vessel; separated tenure & physical state + Off position; failed inspection.
	rD400 := byMooring["D-400 (Outside fields)"]
	if rD400 == nil {
		t.Fatalf("missing D-400 row")
	}
	if rD400[1] != "" || rD400[2] != "" {
		t.Fatalf("unassigned D-400 leaked holder/vessel: holder=%q vessel=%q", rD400[1], rD400[2])
	}
	if rD400[5] != "Tenure: Available; Physical: Damaged; Off position" || !strings.HasPrefix(rD400[4], "Failed (") {
		t.Fatalf("D-400 status/insp mismatch: %v", rD400)
	}

	// Verify F-600: expired tenure + unknown physical state (no Off position after adoption); uninspected (no date); nil depth & ratedCapacity stay blank.
	rF600 := byMooring["F-600 (Outside fields)"]
	if rF600 == nil {
		t.Fatalf("missing F-600 row")
	}
	if rF600[1] != "" || rF600[2] != "" || rF600[4] != "Uninspected" || rF600[5] != "Tenure: Expired; Physical: Unknown" || rF600[6] != "" || rF600[7] != "" {
		t.Fatalf("F-600 row mismatch: %v", rF600)
	}

	// 3. Depth unit switching: switch ptown harbor_settings.depth_unit to 'm' and verify metric output.
	if _, err := superPool.Exec(ctx, `UPDATE harbor_settings SET depth_unit = 'm' WHERE tenant_id = $1`, ptownID); err != nil {
		t.Fatal(err)
	}
	code, _, rawMetric := postExport(admin, map[string]any{
		"selectedIds": []uuid.UUID{m1, m2, m3, m6},
		"columns":     []string{"mooring", "depth", "ratedCapacity", "anchor"},
	})
	if code != http.StatusOK {
		t.Fatalf("metric export status = %d", code)
	}
	metricRecs := parseCSV(rawMetric)
	if len(metricRecs) != 5 {
		t.Fatalf("metric export rows = %d, want 5", len(metricRecs))
	}
	if metricRecs[0][0] != "Mooring" || metricRecs[0][1] != "Depth at MLLW" || metricRecs[0][2] != "Rated to" || metricRecs[0][3] != "Anchor" {
		t.Fatalf("metric custom headers = %v", metricRecs[0])
	}
	metricByMooring := map[string]string{}
	for _, row := range metricRecs[1:] {
		metricByMooring[row[0]] = row[1]
	}
	if metricByMooring["A-100% (West Basin)"] != "5.0 m" ||
		metricByMooring["B-200 (East Reach)"] != "0.0 m" ||
		metricByMooring["'=CMD() (East Reach)"] != "4.1 m" ||
		metricByMooring["F-600 (Outside fields)"] != "" {
		t.Fatalf("metric depths mismatch: %+v", metricByMooring)
	}
	// Restore 'ft' for remaining checks.
	if _, err := superPool.Exec(ctx, `UPDATE harbor_settings SET depth_unit = 'ft' WHERE tenant_id = $1`, ptownID); err != nil {
		t.Fatal(err)
	}

	// 4. Views, filters, search, and sorts parity with GET /admin/moorings/directory.
	parityCases := []struct {
		name   string
		qs     string
		filter map[string]any
	}{
		{"view=assigned", "?view=assigned", map[string]any{"view": "assigned"}},
		{"view=available", "?view=available", map[string]any{"view": "available"}},
		{"view=inspection_due", "?view=inspection_due", map[string]any{"view": "inspection_due"}},
		{"view=off_position", "?view=off_position", map[string]any{"view": "off_position"}},
		{"search wildcard 100%", "?q=100%25", map[string]any{"q": "100%"}},
		{"field=outside", "?field=outside", map[string]any{"criteria": map[string]any{"field": "outside"}}},
		{"field=east&inspection=due", "?field=" + eastFieldID.String() + "&inspection=due", map[string]any{"criteria": map[string]any{"field": eastFieldID.String(), "inspection": "due"}}},
		{"field=west", "?field=" + westFieldID.String(), map[string]any{"criteria": map[string]any{"field": westFieldID.String()}}},
		{"status+physicalState+useClass=unknown", "?status=available&physicalState=damaged&useClass=unknown", map[string]any{"criteria": map[string]any{"status": "available", "physicalState": "damaged", "useClass": "unknown"}}},
		{"useClass=commercial", "?useClass=commercial", map[string]any{"criteria": map[string]any{"useClass": "commercial"}}},
		{"sort=holder desc", "?view=assigned&sort=holder&dir=desc", map[string]any{"view": "assigned", "sortBy": "holder", "sortDir": "desc"}},
		{"sort=vessel asc", "?view=assigned&sort=vessel&dir=asc", map[string]any{"view": "assigned", "sortBy": "vessel", "sortDir": "asc"}},
		{"sort=nextInspection asc", "?sort=nextInspection&dir=asc", map[string]any{"sortBy": "nextInspection", "sortDir": "asc"}},
		{"sort=depth asc", "?sort=depth&dir=asc", map[string]any{"sortBy": "depth", "sortDir": "asc"}},
		{"sort=ratedCapacity desc", "?sort=ratedCapacity&dir=desc", map[string]any{"sortBy": "ratedCapacity", "sortDir": "desc"}},
	}
	for _, tc := range parityCases {
		t.Run(tc.name, func(t *testing.T) {
			dirItems := getDirAllPages(tc.qs)
			code, _, body := postExport(admin, map[string]any{
				"filters": tc.filter,
				"columns": []string{"mooring"},
			})
			if code != http.StatusOK {
				t.Fatalf("export status = %d body=%s", code, string(body))
			}
			rows := parseCSV(body)
			if len(rows)-1 != len(dirItems) {
				t.Fatalf("export rows = %d, GET directory = %d", len(rows)-1, len(dirItems))
			}
			for i, item := range dirItems {
				prefix := item.Label
				if strings.HasPrefix(prefix, "=") {
					prefix = "'" + prefix
				}
				if !strings.HasPrefix(rows[i+1][0], prefix+" (") {
					t.Fatalf("row[%d] = %q, want prefix %q", i, rows[i+1][0], prefix+" (")
				}
			}
		})
	}

	// 5. selectedIds bypasses view/q/criteria, honors sortBy/sortDir, excludes removed & foreign moorings.
	code, _, selRaw := postExport(admin, map[string]any{
		"selectedIds": []uuid.UUID{m5, m6, removedMooringID, glouMooringID},
		"filters": map[string]any{
			"view":    "assigned", // neither m5 (available) nor m6 (expired) is assigned; selectedIds must bypass view
			"q":       "nonexistent-query",
			"sortBy":  "label",
			"sortDir": "desc",
		},
		"columns": []string{"status", "mooring"},
	})
	if code != http.StatusOK {
		t.Fatalf("selectedIds export status = %d body=%s", code, string(selRaw))
	}
	selRecs := parseCSV(selRaw)
	if len(selRecs) != 3 {
		t.Fatalf("selectedIds export rows = %d, want 3 (header + F-600 + E-500)", len(selRecs))
	}
	if selRecs[0][0] != "Status" || selRecs[0][1] != "Mooring" {
		t.Fatalf("selectedIds custom column order = %v", selRecs[0])
	}
	if selRecs[1][1] != "F-600 (Outside fields)" || selRecs[2][1] != "E-500 (East Reach)" {
		t.Fatalf("selectedIds desc order = [%q, %q], want [F-600, E-500]", selRecs[1][1], selRecs[2][1])
	}

	// Empty filter match returns valid header-only CSV with BOM.
	code, _, emptyRaw := postExport(admin, map[string]any{
		"filters": map[string]any{"q": "no-mooring-matches-this-999"},
	})
	if code != http.StatusOK {
		t.Fatalf("empty export status = %d", code)
	}
	if emptyRecs := parseCSV(emptyRaw); len(emptyRecs) != 1 {
		t.Fatalf("empty export rows = %d, want 1 (header only)", len(emptyRecs))
	}

	// 6. Validation errors: unknown column, duplicate column, nil selectedId, bad criteria.
	for _, tc := range []struct {
		name      string
		body      map[string]any
		wantField string
	}{
		{"unknown column", map[string]any{"columns": []string{"mooring", "actions"}}, "columns"},
		{"duplicate column", map[string]any{"columns": []string{"mooring", "mooring"}}, "columns"},
		{"nil selectedId", map[string]any{"selectedIds": []uuid.UUID{uuid.Nil}}, "selectedIds"},
		{"unknown filter key", map[string]any{"filters": map[string]any{"criteria": map[string]any{"bogus": "1"}}}, "filters.criteria.bogus"},
		{"invalid view", map[string]any{"filters": map[string]any{"view": "bogus"}}, "filters.view"},
		{"invalid sortBy", map[string]any{"filters": map[string]any{"sortBy": "bogus"}}, "filters.sortBy"},
	} {
		code, _, body := postExport(admin, tc.body)
		if code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400 body=%s", tc.name, code, string(body))
		}
		var errResp ErrorResponse
		if err := json.Unmarshal(body, &errResp); err != nil {
			t.Fatalf("%s decode ErrorResponse: %v", tc.name, err)
		}
		if errResp.Field == nil || *errResp.Field != tc.wantField {
			t.Fatalf("%s error field = %v, want %q", tc.name, errResp.Field, tc.wantField)
		}
	}

	// 7. Cross-tenant isolation: glou admin exports ONLY GL-99, defaults to ft when harbor_settings missing, filename glou-moorings.csv.
	code, glouHdrs, glouRaw := postExport(glouAdmin, map[string]any{})
	if code != http.StatusOK {
		t.Fatalf("glou export status = %d body=%s", code, string(glouRaw))
	}
	if cd := glouHdrs.Get("Content-Disposition"); !strings.Contains(cd, "glou-moorings.csv") {
		t.Fatalf("glou Content-Disposition = %q, want glou-moorings.csv", cd)
	}
	glouRecs := parseCSV(glouRaw)
	if len(glouRecs) != 2 || glouRecs[1][0] != "GL-99 (Outside fields)" || glouRecs[1][6] != "18.0 ft" {
		t.Fatalf("glou export rows = %v, want GL-99 with default ft depth 18.0 ft", glouRecs)
	}
	// glou admin attempting to select ptown's m1 gets 0 data rows.
	code, _, glouCrossRaw := postExport(glouAdmin, map[string]any{"selectedIds": []uuid.UUID{m1}})
	if code != http.StatusOK {
		t.Fatalf("glou cross-tenant selectedIds status = %d", code)
	}
	if crossRecs := parseCSV(glouCrossRaw); len(crossRecs) != 1 {
		t.Fatalf("glou cross-tenant selectedIds leaked rows: %v", crossRecs)
	}

	// 8. Verify read-only export wrote ZERO admin_audit_log and ZERO activity_feed rows.
	var auditCount, feedCount int
	if err := superPool.QueryRow(ctx, `SELECT COUNT(*) FROM admin_audit_log WHERE tenant_id = $1`, ptownID).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `SELECT COUNT(*) FROM activity_feed WHERE tenant_id = $1`, ptownID).Scan(&feedCount); err != nil {
		t.Fatal(err)
	}
	if auditCount != auditBefore || feedCount != feedBefore {
		t.Fatalf("read-only export wrote audit/feed rows: audit=%d->%d feed=%d->%d", auditBefore, auditCount, feedBefore, feedCount)
	}
}
