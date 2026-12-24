package api

import (
	"bytes"
	"context"
	stdcsv "encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/csv"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
)

func TestExportVesselsDirectoryValidationAndFormatting(t *testing.T) {
	t.Parallel()

	// Default query values match ListVesselsDirectory.
	def, err := parseVesselsExportRequest(csv.Request{})
	if err != nil {
		t.Fatalf("parse default request: %v", err)
	}
	if def.view != "all" || def.sortBy != "name" || def.sortDir != "asc" || def.qPattern != "" {
		t.Fatalf("unexpected default query: %+v", def)
	}

	// Default sort directions match vesselsDirectorySpec.
	for _, tc := range []struct {
		sortBy  string
		wantDir string
	}{
		{"name", "asc"},
		{"owner", "asc"},
		{"loa", "desc"},
		{"registration", "asc"},
		{"draft", "desc"},
	} {
		parsed, err := parseVesselsExportRequest(csv.Request{
			Filters: &csv.Filter{SortBy: tc.sortBy},
		})
		if err != nil {
			t.Fatalf("sortBy=%s err: %v", tc.sortBy, err)
		}
		if parsed.sortDir != tc.wantDir {
			t.Fatalf("sortBy=%s default sortDir = %q, want %q", tc.sortBy, parsed.sortDir, tc.wantDir)
		}
	}

	// Criteria accepts string or boolean for commercial, ignores nil or empty values, and trims inputs.
	validTypeID := uuid.New()
	parsed, err := parseVesselsExportRequest(csv.Request{
		Filters: &csv.Filter{
			Q:       "  alpha%100_  ",
			View:    "on_location",
			SortBy:  "loa",
			SortDir: "asc",
			Criteria: map[string]any{
				"type":       " " + validTypeID.String() + " ",
				"insurance":  "expiring",
				"location":   "on_location",
				"commercial": true,
			},
		},
	})
	if err != nil {
		t.Fatalf("parse valid filters: %v", err)
	}
	if !parsed.vesselTypeID.Valid || uuid.UUID(parsed.vesselTypeID.Bytes) != validTypeID {
		t.Fatalf("parsed vesselTypeID = %v, want %s", parsed.vesselTypeID, validTypeID)
	}
	if parsed.qPattern != `%alpha\%100\_%` {
		t.Fatalf("qPattern = %q, want %%alpha\\%%100\\_%%", parsed.qPattern)
	}
	if parsed.commercial != "true" || parsed.insurance != "expiring" || parsed.location != "on_location" {
		t.Fatalf("unexpected parsed criteria: %+v", parsed)
	}

	parsedBoolFalse, err := parseVesselsExportRequest(csv.Request{
		Filters: &csv.Filter{Criteria: map[string]any{
			"type":       nil,
			"insurance":  "",
			"location":   "   ",
			"commercial": false,
		}},
	})
	if err != nil {
		t.Fatalf("parse bool false criteria: %v", err)
	}
	if parsedBoolFalse.commercial != "false" || parsedBoolFalse.vesselTypeID.Valid {
		t.Fatalf("unexpected parsed bool false: %+v", parsedBoolFalse)
	}

	// Validation refusals name the exact field.
	badCases := []struct {
		name      string
		filters   *csv.Filter
		wantField string
	}{
		{"unknown_view", &csv.Filter{View: "secret"}, "filters.view"},
		{"unknown_sort", &csv.Filter{SortBy: "bogus"}, "filters.sortBy"},
		{"bad_sort_dir", &csv.Filter{SortDir: "sideways"}, "filters.sortDir"},
		{"bad_type_uuid", &csv.Filter{Criteria: map[string]any{"type": "not-a-uuid"}}, "filters.criteria.type"},
		{"nil_type_uuid", &csv.Filter{Criteria: map[string]any{"type": uuid.Nil.String()}}, "filters.criteria.type"},
		{"non_string_type", &csv.Filter{Criteria: map[string]any{"type": 42}}, "filters.criteria.type"},
		{"bad_insurance", &csv.Filter{Criteria: map[string]any{"insurance": "bad"}}, "filters.criteria.insurance"},
		{"non_string_insurance", &csv.Filter{Criteria: map[string]any{"insurance": true}}, "filters.criteria.insurance"},
		{"bad_location", &csv.Filter{Criteria: map[string]any{"location": "mars"}}, "filters.criteria.location"},
		{"non_string_location", &csv.Filter{Criteria: map[string]any{"location": 12}}, "filters.criteria.location"},
		{"bad_commercial_str", &csv.Filter{Criteria: map[string]any{"commercial": "maybe"}}, "filters.criteria.commercial"},
		{"bad_commercial_num", &csv.Filter{Criteria: map[string]any{"commercial": 1}}, "filters.criteria.commercial"},
		{"unknown_criteria_key", &csv.Filter{Criteria: map[string]any{"secret": "x"}}, "filters.criteria.secret"},
		{"unknown_criteria_nil", &csv.Filter{Criteria: map[string]any{"secret": nil}}, "filters.criteria.secret"},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateVesselsExportFilters(csv.Request{Filters: tc.filters})
			var ve *csv.ValidationError
			if !errors.As(err, &ve) {
				t.Fatalf("expected *csv.ValidationError, got %v", err)
			}
			if ve.Field != tc.wantField {
				t.Fatalf("Field = %q, want %q", ve.Field, tc.wantField)
			}
		})
	}

	// Cell formatting checks.
	now := time.Date(2026, time.July, 4, 0, 0, 0, 0, time.UTC)
	if got := formatVesselExportCell(gen.ExportVesselsDirectoryRow{
		Name:       "  ",
		TypeName:   "Powerboat",
		Commercial: false,
		RemovedAt:  pgtype.Timestamptz{Time: now, Valid: true},
	}); got != "(unnamed) · Powerboat · Recreational · Removed" {
		t.Fatalf("formatVesselExportCell = %q", got)
	}
	if got := formatVesselExportCell(gen.ExportVesselsDirectoryRow{
		Name:       "Alpha Wave",
		TypeName:   "Charter",
		Commercial: true,
	}); got != "Alpha Wave · Charter · Commercial" {
		t.Fatalf("formatVesselExportCell(commercial) = %q", got)
	}

	if got := formatVesselOwnerCell(gen.ExportVesselsDirectoryRow{}); got != "Owner unknown" {
		t.Fatalf("formatVesselOwnerCell(nil identity) = %q", got)
	}
	identUUID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if got := formatVesselOwnerCell(gen.ExportVesselsDirectoryRow{
		IdentityID: identUUID,
		OwnerEmail: "owner@ptown.test",
	}); got != "owner@ptown.test" {
		t.Fatalf("formatVesselOwnerCell(email fallback) = %q", got)
	}
	if got := formatVesselOwnerCell(gen.ExportVesselsDirectoryRow{
		IdentityID: identUUID,
	}); got != "Owner unknown" {
		t.Fatalf("formatVesselOwnerCell(empty identity info) = %q", got)
	}

	negZero := -0.0
	if got := formatVesselFeet(negZero); got != "0 ft" {
		t.Fatalf("formatVesselFeet(-0.0) = %q, want 0 ft", got)
	}
	if got := formatVesselDraftCell(nil); got != "" {
		t.Fatalf("formatVesselDraftCell(nil) = %q, want empty", got)
	}
	if got := formatVesselDraftCell(float64(0)); got != "0 ft" {
		t.Fatalf("formatVesselDraftCell(0) = %q, want 0 ft", got)
	}
	if got := formatVesselDraftCell(float64(2.5)); got != "2.5 ft" {
		t.Fatalf("formatVesselDraftCell(2.5) = %q, want 2.5 ft", got)
	}

	if got := formatVesselRegistrationCell(gen.ExportVesselsDirectoryRow{
		RegistrationNumber: "MA-1",
		TownPermitNumber:   "TP-9",
	}); got != "MA-1 · Town TP-9" {
		t.Fatalf("formatVesselRegistrationCell(both) = %q", got)
	}
	if got := formatVesselRegistrationCell(gen.ExportVesselsDirectoryRow{
		TownPermitNumber: "TP-9",
	}); got != "Town TP-9" {
		t.Fatalf("formatVesselRegistrationCell(town only) = %q", got)
	}
	if got := formatVesselRegistrationCell(gen.ExportVesselsDirectoryRow{}); got != "" {
		t.Fatalf("formatVesselRegistrationCell(empty) = %q", got)
	}

	expDate := pgtype.Date{Time: now, Valid: true}
	for _, tc := range []struct {
		status string
		exp    pgtype.Date
		want   string
	}{
		{"valid", expDate, "Valid (expires Jul 4, 2026)"},
		{"expiring", expDate, "Expiring (expires Jul 4, 2026)"},
		{"expired", expDate, "Expired (expires Jul 4, 2026)"},
		{"missing", pgtype.Date{}, "Missing"},
		{"not_needed", pgtype.Date{}, "Not needed"},
		{"unexpected", pgtype.Date{}, "Missing"},
	} {
		if got := formatVesselInsuranceCell(gen.ExportVesselsDirectoryRow{
			InsuranceStatus:     tc.status,
			InsuranceExpiryDate: tc.exp,
		}); got != tc.want {
			t.Fatalf("formatVesselInsuranceCell(%q) = %q, want %q", tc.status, got, tc.want)
		}
	}

	reqNoTenant := httptest.NewRequest(http.MethodPost, "/admin/vessels/directory/export", nil)
	if got := vesselsExportFilename(reqNoTenant); got != "vessels.csv" {
		t.Fatalf("vesselsExportFilename(no tenant) = %q, want vessels.csv", got)
	}
	reqTenant := reqNoTenant.WithContext(tenancy.WithTenant(reqNoTenant.Context(), &tenancy.Tenant{
		ID:   uuid.New(),
		Slug: "ptown",
	}))
	if got := vesselsExportFilename(reqTenant); got != "ptown-vessels.csv" {
		t.Fatalf("vesselsExportFilename(ptown) = %q, want ptown-vessels.csv", got)
	}

	if !vesselsExportIncludesColumn(nil, "location") {
		t.Fatal("default columns must include location")
	}
	if vesselsExportIncludesColumn([]string{"vessel", "owner"}, "location") {
		t.Fatal("explicit subset without location must return false")
	}
	if !vesselsExportIncludesColumn([]string{"vessel", " location "}, "location") {
		t.Fatal("explicit subset with location must return true")
	}

	// Nil store returns 500 JSON safely without panicking.
	rec := httptest.NewRecorder()
	(&Server{}).handleExportVesselsDirectoryCSV(rec, reqTenant)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("nil store status = %d, want 500", rec.Code)
	}
}

func TestExportVesselsDirectoryE2E(t *testing.T) {
	addr, superDSN, server, store, ptownID, glouID := setupTablePrefsEnv(t)
	server.vessels = vessels.NewService(store)
	ctx := context.Background()

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	// Seed ptown admin, ptown boater, glou admin, glou visitor owner, and platform superuser (no ptown users row).
	adminID := seedIdentityWithPassword(t, superPool, "vexp-admin@ptown.test", "Harbor Admin", false)
	boaterID := seedIdentityWithPassword(t, superPool, "vexp-boater@ptown.test", "Sam Boater", false)
	glouAdminID := seedIdentityWithPassword(t, superPool, "vexp-admin@glou.test", "Gloucester Admin", false)
	otherOwnerID := seedIdentityWithPassword(t, superPool, "vexp-visitor@glou.test", "Visitor Owner", false)
	_ = seedIdentityWithPassword(t, superPool, "vexp-super@harbor.app", "Platform Super", true)

	if _, err := superPool.Exec(ctx,
		`INSERT INTO users (tenant_id, identity_id, role, status)
		 VALUES ($1, $2, 'admin', 'active'),
		        ($1, $3, 'user', 'active'),
		        ($4, $5, 'admin', 'active'),
		        ($4, $6, 'user', 'active')`,
		ptownID, adminID, boaterID, glouID, glouAdminID, otherOwnerID,
	); err != nil {
		t.Fatalf("seed users: %v", err)
	}
	var boaterMemberID uuid.UUID
	if err := superPool.QueryRow(ctx, `SELECT id FROM users WHERE tenant_id = $1 AND identity_id = $2`, ptownID, boaterID).Scan(&boaterMemberID); err != nil {
		t.Fatalf("fetch boater member id: %v", err)
	}

	// Seed vessel types in ptown and glou.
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

	// Seed insurance policies covering valid, expiring, and expired.
	today := time.Now().UTC().Truncate(24 * time.Hour)
	validExpiry := today.AddDate(0, 6, 0)
	expiringExpiry := today.AddDate(0, 0, 10)
	expiredExpiry := today.AddDate(0, 0, -5)
	visitorExpiry := today.AddDate(0, 4, 0)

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
	validPolicyID := seedPolicy(boaterID, "Sam Valid", validExpiry)
	expiringPolicyID := seedPolicy(boaterID, "Sam Expiring", expiringExpiry)
	expiredPolicyID := seedPolicy(boaterID, "Sam Expired", expiredExpiry)
	visitorPolicyID := seedPolicy(otherOwnerID, "Visitor Valid", visitorExpiry)

	insertVessel := func(originTid uuid.UUID, identID *uuid.UUID, vtID uuid.UUID, typeName, name string, loa float64, commercial bool, policyID *uuid.UUID, fv map[string]any, removed bool) uuid.UUID {
		b, err := json.Marshal(fv)
		if err != nil {
			t.Fatal(err)
		}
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

	// SECURITY FIXTURES:
	// 1. Global vessel owned by ptown member boaterID with usage ONLY in glou (never in ptown).
	glouOnlyVesselID := insertVessel(glouID, &boaterID, vtGlouID, "Skiff", "Gloucester Secret", 18, false, nil, map[string]any{
		"registration_number": "GL-999",
	}, false)
	registerInTenant(glouID, glouOnlyVesselID)

	// 2. Global vessel owned by boaterID with origin_tenant_id = ptownID but NO town usage anywhere.
	orphanGlobalVesselID := insertVessel(ptownID, &boaterID, vtPowerID, "Powerboat", "Orphan Global Boat", 25, false, nil, map[string]any{
		"registration_number": "ORPHAN-1",
	}, false)

	// Seed 29 vessels used in ptown (>25 page size).
	// 1) Alpha Wave: commercial=true, valid policy, draft=0 (distinct from blank), two active locations (mooring + slip), extra unmapped JSONB field.
	vMooringValid := insertVessel(ptownID, &boaterID, vtPowerID, "Powerboat", "Alpha Wave", 28.5, true, &validPolicyID, map[string]any{
		"registration_number": "MA-100%",
		"town_permit_number":  "TP-01",
		"hull_id":             "HIN1001",
		"draft_ft":            0,
		"make":                "Boston Whaler",
		"model":               "Montauk",
		"secret_private_note": "PRIVATE_RAW_JSON_DO_NOT_EXPORT",
	}, false)
	registerInTenant(ptownID, vMooringValid)

	// 2) Bravo Tender: commercial=false (explicit Recreational), expiring policy, usage ONLY via approved permit_vessels.
	vExtraPv := insertVessel(ptownID, &boaterID, vtPowerID, "Powerboat", "Bravo Tender", 16.0, false, &expiringPolicyID, map[string]any{
		"registration_number":  "MA-2002",
		"documentation_number": "1234567",
		"serial_number":        "SN-2002",
		"draft_ft":             2.5,
		"make":                 "Grady-White",
	}, false)

	// 3) Charlie Charter: commercial=true, expired policy, active inventory slip location.
	vSlipExpired := insertVessel(ptownID, &boaterID, vtCommercialOnlyID, "Charter", "Charlie Charter", 34.0, true, &expiredPolicyID, map[string]any{
		"registration_number": "MA-3003",
		"hull_id":             "HIN_CHARTER",
		"draft_ft":            4.2,
	}, false)
	registerInTenant(ptownID, vSlipExpired)

	// 4) Delta Visitor: out-of-town visitor owner (no ptown users row) + not_needed insurance.
	vVisitor := insertVessel(glouID, &otherOwnerID, vtCommercialOnlyID, "Charter", "Delta Visitor", 22.0, false, nil, map[string]any{
		"registration_number": "MA-4004",
	}, false)
	registerInTenant(ptownID, vVisitor)

	// 5) Echo Unclaimed: identity_id IS NULL -> "Owner unknown", missing insurance, blank draft.
	vUnknownOwner := insertVessel(ptownID, nil, vtPowerID, "Powerboat", "Echo Unclaimed", 19.0, false, nil, map[string]any{}, false)
	registerInTenant(ptownID, vUnknownOwner)

	// 6) Foxtrot Retired: removed_at IS NOT NULL + missing insurance.
	vRemovedMissing := insertVessel(ptownID, &boaterID, vtPowerID, "Powerboat", "Foxtrot Retired", 21.0, false, nil, map[string]any{
		"hull_id": "HIN_GONE",
	}, true)
	registerInTenant(ptownID, vRemovedMissing)

	// 7) Golf Paddle: Kayak optional -> not_needed insurance, blank draft.
	vKayakNotNeeded := insertVessel(ptownID, &boaterID, vtKayakID, "Kayak", "Golf Paddle", 11.0, false, nil, map[string]any{}, false)
	registerInTenant(ptownID, vKayakNotNeeded)

	// 8) Hotel Guest: out-of-town owner with valid policy.
	vVisitorValid := insertVessel(glouID, &otherOwnerID, vtPowerID, "Powerboat", "Hotel Guest", 26.0, false, &visitorPolicyID, map[string]any{}, false)
	registerInTenant(ptownID, vVisitorValid)

	// 9) Formula injection + RFC 4180 punctuation payloads.
	vFormula := insertVessel(ptownID, &boaterID, vtKayakID, "Kayak", `=CMD("calc"), "Quoted"`, 12.5, false, nil, map[string]any{
		"registration_number": "+1+1",
		"hull_id":             "-2+3",
		"make":                "@SUM(A1:A2)",
		"model":               "Trim",
	}, false)
	registerInTenant(ptownID, vFormula)

	// 10..29) 20 padded fleet vessels -> 29 total in ptown (>25 page limit).
	for i := 1; i <= 20; i++ {
		id := insertVessel(ptownID, &boaterID, vtPowerID, "Powerboat", fmt.Sprintf("Zulu Fleet %02d", i), float64(20+i), false, &validPolicyID, map[string]any{}, false)
		registerInTenant(ptownID, id)
	}

	// Seed permits, mooring M-14, and inventory slip MacMillan Pier › S4.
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
		`INSERT INTO inventory_nodes (id, tenant_id, root_id, parent_id, kind, name, code, path)
		 VALUES ($1::uuid, $2, $1::uuid, NULL, 'group', 'MacMillan Pier', '', ARRAY[$1::uuid]),
		        ($3::uuid, $2, $1::uuid, $1::uuid, 'unit', 'Slip 4', 'S4', ARRAY[$1::uuid, $3::uuid])`,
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
	// Link Bravo Tender to pmMooringID via approved permit_vessels (no tenant_vessel_registrations row).
	// Also link Alpha Wave to pmSlipID via approved permit_vessels so Alpha Wave has two active locations.
	// Also add Alpha Wave to pmMooringID in permit_vessels to verify deduplication when linked via both application and permit_vessels.
	if _, err := superPool.Exec(ctx,
		`INSERT INTO permit_vessels (tenant_id, permit_id, vessel_id, status, is_primary)
		 VALUES ($1, $2, $3, 'approved', false),
		        ($1, $4, $5, 'approved', false),
		        ($1, $2, $5, 'approved', true)`,
		ptownID, pmMooringID, vExtraPv, pmSlipID, vMooringValid,
	); err != nil {
		t.Fatal(err)
	}

	boater := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, boater, "vexp-boater@ptown.test")

	glouAdminAtPtown := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, glouAdminAtPtown, "vexp-admin@glou.test")

	superAtPtown := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, superAtPtown, "vexp-super@harbor.app")

	admin := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, admin, "vexp-admin@ptown.test")

	glouAdmin := newPrefTestClient(t, addr, "glou")
	loginPrefClient(t, glouAdmin, "vexp-admin@glou.test")

	// Count audit and feed rows after logins and before exports to prove exports are strictly read-only.
	countAuditAndFeed := func() (int64, int64) {
		var auditCount, feedCount int64
		if err := superPool.QueryRow(ctx, `SELECT COUNT(*) FROM admin_audit_log`).Scan(&auditCount); err != nil {
			t.Fatalf("count admin_audit_log: %v", err)
		}
		if err := superPool.QueryRow(ctx, `SELECT COUNT(*) FROM activity_feed`).Scan(&feedCount); err != nil {
			t.Fatalf("count activity_feed: %v", err)
		}
		return auditCount, feedCount
	}
	auditBefore, feedBefore := countAuditAndFeed()

	// Helper to POST /api/v1/admin/vessels/directory/export and parse CSV bytes.
	postExport := func(c *prefTestClient, body any) (int, http.Header, []byte) {
		t.Helper()
		resp := c.do(http.MethodPost, "/api/v1/admin/vessels/directory/export", body)
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read export response: %v", err)
		}
		return resp.StatusCode, resp.Header, raw
	}
	parseExportCSV := func(raw []byte) [][]string {
		t.Helper()
		if !bytes.HasPrefix(raw, csv.BOM) {
			t.Fatalf("CSV response missing UTF-8 BOM prefix: got %x", raw[:min(len(raw), 6)])
		}
		trimmed := bytes.TrimPrefix(raw, csv.BOM)
		if !bytes.Contains(trimmed, []byte("\r\n")) {
			t.Fatalf("CSV response does not use CRLF line endings")
		}
		r := stdcsv.NewReader(bytes.NewReader(trimmed))
		r.FieldsPerRecord = -1
		recs, err := r.ReadAll()
		if err != nil {
			t.Fatalf("parse CSV: %v\nraw:\n%s", err, string(trimmed))
		}
		return recs
	}

	// 1. Auth & tenant access checks: 401 anon, 403 boater, 403 foreign town admin, 200 platform superuser.
	anon := newPrefTestClient(t, addr, "ptown")
	anon.ensureCSRF()
	if code, _, _ := postExport(anon, map[string]any{}); code != http.StatusUnauthorized {
		t.Fatalf("anon export status = %d, want 401", code)
	}

	if code, _, _ := postExport(boater, map[string]any{}); code != http.StatusForbidden {
		t.Fatalf("boater export status = %d, want 403", code)
	}

	if code, _, _ := postExport(glouAdminAtPtown, map[string]any{}); code != http.StatusForbidden {
		t.Fatalf("glou admin at ptown status = %d, want 403", code)
	}

	if code, _, raw := postExport(superAtPtown, map[string]any{}); code != http.StatusOK {
		t.Fatalf("platform superuser at ptown status = %d, want 200 (body=%s)", code, string(raw))
	} else {
		recs := parseExportCSV(raw)
		if len(recs)-1 != 29 {
			t.Fatalf("superuser exported %d rows, want 29", len(recs)-1)
		}
	}

	// 2. Full unbounded export (>25 vessels), headers, BOM, CRLF, cell formatting, formula neutralization, and privacy.
	code, hdr, raw := postExport(admin, map[string]any{})
	if code != http.StatusOK {
		t.Fatalf("default export status = %d, want 200 (body=%s)", code, string(raw))
	}
	if ct := hdr.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want text/csv; charset=utf-8", ct)
	}
	if cc := hdr.Get("Cache-Control"); cc != "private, no-store" {
		t.Fatalf("Cache-Control = %q, want private, no-store", cc)
	}
	if xcto := hdr.Get("X-Content-Type-Options"); xcto != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", xcto)
	}
	dispType, dispParams, err := mime.ParseMediaType(hdr.Get("Content-Disposition"))
	if err != nil || dispType != "attachment" || dispParams["filename"] != "ptown-vessels.csv" {
		t.Fatalf("Content-Disposition = %q (parsed=%q, %v, err=%v), want attachment filename=ptown-vessels.csv",
			hdr.Get("Content-Disposition"), dispType, dispParams, err)
	}

	rawText := string(raw)
	for _, forbidden := range []string{"Gloucester Secret", "Orphan Global Boat", "PRIVATE_RAW_JSON_DO_NOT_EXPORT", "secret_private_note"} {
		if strings.Contains(rawText, forbidden) {
			t.Fatalf("CSV response leaked forbidden text %q", forbidden)
		}
	}

	records := parseExportCSV(raw)
	wantHeaders := []string{"Vessel", "Owner", "LOA", "Registration", "On", "Insurance", "Hull ID", "USCG documentation", "Manufacturer serial", "Draft", "Make and model"}
	if !slices.Equal(records[0], wantHeaders) {
		t.Fatalf("headers = %v, want %v", records[0], wantHeaders)
	}
	if len(records)-1 != 29 {
		t.Fatalf("exported row count = %d, want 29 (>25 unbounded)", len(records)-1)
	}

	rowByVesselPrefix := func(recs [][]string, prefix string) []string {
		t.Helper()
		for _, rec := range recs[1:] {
			if strings.HasPrefix(rec[0], prefix) {
				return rec
			}
		}
		t.Fatalf("missing row starting with %q", prefix)
		return nil
	}

	alpha := rowByVesselPrefix(records, "Alpha Wave ·")
	wantAlpha := []string{
		"Alpha Wave · Powerboat · Commercial",
		"Sam Boater",
		"28.5 ft",
		"MA-100% · Town TP-01",
		"M-14; MacMillan Pier › S4",
		"Valid (expires " + validExpiry.Format("Jan 2, 2006") + ")",
		"HIN1001",
		"",
		"",
		"0 ft",
		"Boston Whaler Montauk",
	}
	if !slices.Equal(alpha, wantAlpha) {
		t.Fatalf("Alpha Wave row = %#v\nwant             %#v", alpha, wantAlpha)
	}

	bravo := rowByVesselPrefix(records, "Bravo Tender ·")
	wantBravo := []string{
		"Bravo Tender · Powerboat · Recreational",
		"Sam Boater",
		"16 ft",
		"MA-2002",
		"M-14",
		"Expiring (expires " + expiringExpiry.Format("Jan 2, 2006") + ")",
		"",
		"1234567",
		"SN-2002",
		"2.5 ft",
		"Grady-White",
	}
	if !slices.Equal(bravo, wantBravo) {
		t.Fatalf("Bravo Tender row = %#v\nwant               %#v", bravo, wantBravo)
	}

	charlie := rowByVesselPrefix(records, "Charlie Charter ·")
	wantCharlie := []string{
		"Charlie Charter · Charter · Commercial",
		"Sam Boater",
		"34 ft",
		"MA-3003",
		"MacMillan Pier › S4",
		"Expired (expires " + expiredExpiry.Format("Jan 2, 2006") + ")",
		"HIN_CHARTER",
		"",
		"",
		"4.2 ft",
		"",
	}
	if !slices.Equal(charlie, wantCharlie) {
		t.Fatalf("Charlie Charter row = %#v\nwant                  %#v", charlie, wantCharlie)
	}

	echo := rowByVesselPrefix(records, "Echo Unclaimed ·")
	wantEcho := []string{
		"Echo Unclaimed · Powerboat · Recreational",
		"Owner unknown",
		"19 ft",
		"",
		"",
		"Missing",
		"",
		"",
		"",
		"",
		"",
	}
	if !slices.Equal(echo, wantEcho) {
		t.Fatalf("Echo Unclaimed row = %#v\nwant                 %#v", echo, wantEcho)
	}

	foxtrot := rowByVesselPrefix(records, "Foxtrot Retired ·")
	if foxtrot[0] != "Foxtrot Retired · Powerboat · Recreational · Removed" || foxtrot[6] != "HIN_GONE" {
		t.Fatalf("Foxtrot Retired row unexpected: %#v", foxtrot)
	}

	golf := rowByVesselPrefix(records, "Golf Paddle ·")
	if golf[5] != "Not needed" || golf[9] != "" {
		t.Fatalf("Golf Paddle row unexpected: %#v", golf)
	}

	// Formula injection neutralization checks.
	formulaRow := rowByVesselPrefix(records, `'=CMD("calc"), "Quoted"`)
	if formulaRow[0] != `'=CMD("calc"), "Quoted" · Kayak · Recreational` {
		t.Fatalf("formula vessel cell = %q", formulaRow[0])
	}
	if formulaRow[3] != `'+1+1` {
		t.Fatalf("formula registration cell = %q, want '+1+1", formulaRow[3])
	}
	if formulaRow[6] != `'-2+3` {
		t.Fatalf("formula hullId cell = %q, want '-2+3", formulaRow[6])
	}
	if formulaRow[10] != `'@SUM(A1:A2) Trim` {
		t.Fatalf("formula makeModel cell = %q, want '@SUM(A1:A2) Trim", formulaRow[10])
	}

	// 3. Exact parity with GET /api/v1/admin/vessels/directory across views, filters, search, and sorts.
	fetchDirectoryNames := func(qs url.Values) []string {
		t.Helper()
		var names []string
		for page := 1; ; page++ {
			q := url.Values{}
			for k, vals := range qs {
				q[k] = append([]string(nil), vals...)
			}
			q.Set("page", fmt.Sprintf("%d", page))
			q.Set("pageSize", "25")
			resp := admin.do(http.MethodGet, "/api/v1/admin/vessels/directory?"+q.Encode(), nil)
			var out VesselsDirectoryPage
			if resp.StatusCode != http.StatusOK {
				body, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				t.Fatalf("GET directory ?%s status=%d body=%s", q.Encode(), resp.StatusCode, string(body))
			}
			if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
				_ = resp.Body.Close()
				t.Fatalf("decode directory page: %v", err)
			}
			_ = resp.Body.Close()
			for _, it := range out.Items {
				name := strings.TrimSpace(it.Name)
				if name == "" {
					name = "(unnamed)"
				}
				names = append(names, csv.SanitizeFormula(name))
			}
			if len(out.Items) < 25 || len(names) >= out.Meta.Total {
				break
			}
		}
		return names
	}

	extractExportNames := func(recs [][]string) []string {
		out := make([]string, 0, len(recs)-1)
		for _, r := range recs[1:] {
			name, _, _ := strings.Cut(r[0], " · ")
			out = append(out, name)
		}
		return out
	}

	parityCases := []struct {
		name    string
		getQS   url.Values
		filters map[string]any
	}{
		{"view_all", url.Values{"view": {"all"}}, map[string]any{"view": "all"}},
		{"view_on_location", url.Values{"view": {"on_location"}}, map[string]any{"view": "on_location"}},
		{"view_insurance_needed", url.Values{"view": {"insurance_needed"}}, map[string]any{"view": "insurance_needed"}},
		{"view_removed", url.Values{"view": {"removed"}}, map[string]any{"view": "removed"}},
		{"filter_type_kayak", url.Values{"type": {vtKayakID.String()}}, map[string]any{"criteria": map[string]any{"type": vtKayakID.String()}}},
		{"filter_insurance_expiring", url.Values{"insurance": {"expiring"}}, map[string]any{"criteria": map[string]any{"insurance": "expiring"}}},
		{"filter_location_and_commercial_str", url.Values{"location": {"on_location"}, "commercial": {"true"}}, map[string]any{"criteria": map[string]any{"location": "on_location", "commercial": "true"}}},
		{"filter_commercial_bool_true", url.Values{"commercial": {"true"}}, map[string]any{"criteria": map[string]any{"commercial": true}}},
		{"filter_commercial_bool_false", url.Values{"commercial": {"false"}}, map[string]any{"criteria": map[string]any{"commercial": false}}},
		{"filter_not_on_location", url.Values{"location": {"not_on_location"}}, map[string]any{"criteria": map[string]any{"location": "not_on_location"}}},
		{"search_like_percent", url.Values{"q": {"100%"}}, map[string]any{"q": "100%"}},
		{"search_like_underscore", url.Values{"q": {"_CHARTER"}}, map[string]any{"q": "_CHARTER"}},
		{"sort_name_desc", url.Values{"sort": {"name"}, "dir": {"desc"}}, map[string]any{"sortBy": "name", "sortDir": "desc"}},
		{"sort_owner_asc", url.Values{"sort": {"owner"}, "dir": {"asc"}}, map[string]any{"sortBy": "owner", "sortDir": "asc"}},
		{"sort_owner_desc", url.Values{"sort": {"owner"}, "dir": {"desc"}}, map[string]any{"sortBy": "owner", "sortDir": "desc"}},
		{"sort_loa_desc", url.Values{"sort": {"loa"}, "dir": {"desc"}}, map[string]any{"sortBy": "loa", "sortDir": "desc"}},
		{"sort_loa_asc", url.Values{"sort": {"loa"}, "dir": {"asc"}}, map[string]any{"sortBy": "loa", "sortDir": "asc"}},
		{"sort_registration_asc", url.Values{"sort": {"registration"}, "dir": {"asc"}}, map[string]any{"sortBy": "registration", "sortDir": "asc"}},
		{"sort_draft_asc", url.Values{"sort": {"draft"}, "dir": {"asc"}}, map[string]any{"sortBy": "draft", "sortDir": "asc"}},
		{"sort_draft_desc", url.Values{"sort": {"draft"}, "dir": {"desc"}}, map[string]any{"sortBy": "draft", "sortDir": "desc"}},
	}
	for _, tc := range parityCases {
		t.Run("parity_"+tc.name, func(t *testing.T) {
			wantNames := fetchDirectoryNames(tc.getQS)
			c, _, b := postExport(admin, map[string]any{"filters": tc.filters})
			if c != http.StatusOK {
				t.Fatalf("export status = %d, want 200 (body=%s)", c, string(b))
			}
			gotNames := extractExportNames(parseExportCSV(b))
			if !slices.Equal(gotNames, wantNames) {
				t.Fatalf("export names = %v\nwant directory = %v", gotNames, wantNames)
			}
		})
	}

	// Verify draft asc puts Alpha Wave (0 ft) first ahead of blank drafts.
	if c, _, b := postExport(admin, map[string]any{"filters": map[string]any{"sortBy": "draft", "sortDir": "asc"}}); c != http.StatusOK {
		t.Fatalf("draft asc export status = %d", c)
	} else {
		recs := parseExportCSV(b)
		if !strings.HasPrefix(recs[1][0], "Alpha Wave ·") || recs[1][9] != "0 ft" {
			t.Fatalf("draft asc first row = %#v, want Alpha Wave with 0 ft", recs[1])
		}
	}

	// 4. CRITICAL SECURITY TEST: global vessels without town usage MUST NEVER leak via selectedIds.
	// Case A: only foreign Town B vessel + orphan global vessel -> header-only CSV (0 data rows).
	if c, _, b := postExport(admin, map[string]any{
		"selectedIds": []uuid.UUID{glouOnlyVesselID, orphanGlobalVesselID},
	}); c != http.StatusOK {
		t.Fatalf("foreign+orphan selectedIds status = %d, want 200 (body=%s)", c, string(b))
	} else {
		recs := parseExportCSV(b)
		if len(recs) != 1 {
			t.Fatalf("leaked foreign/orphan vessels via selectedIds: got %d data rows: %#v", len(recs)-1, recs[1:])
		}
	}

	// Case B: mixed valid ptown vessel + foreign Town B vessel + orphan global vessel -> only Alpha Wave.
	if c, _, b := postExport(admin, map[string]any{
		"selectedIds": []uuid.UUID{vMooringValid, glouOnlyVesselID, orphanGlobalVesselID},
	}); c != http.StatusOK {
		t.Fatalf("mixed selectedIds status = %d, want 200 (body=%s)", c, string(b))
	} else {
		recs := parseExportCSV(b)
		if len(recs) != 2 || !strings.HasPrefix(recs[1][0], "Alpha Wave ·") {
			t.Fatalf("mixed selectedIds rows = %#v, want only Alpha Wave", recs[1:])
		}
	}

	// Prove glouOnlyVesselID genuinely exports inside glou (so ptown exclusion is real isolation).
	if c, _, b := postExport(glouAdmin, map[string]any{
		"selectedIds": []uuid.UUID{glouOnlyVesselID, vMooringValid},
	}); c != http.StatusOK {
		t.Fatalf("glou admin export status = %d, want 200 (body=%s)", c, string(b))
	} else {
		recs := parseExportCSV(b)
		if len(recs) != 2 || !strings.HasPrefix(recs[1][0], "Gloucester Secret ·") {
			t.Fatalf("glou admin export rows = %#v, want only Gloucester Secret", recs[1:])
		}
	}

	// 5. Selected IDs override filters.view (selected removed vessel still exports), deduplicate IDs, and honor sortBy/sortDir.
	if c, _, b := postExport(admin, map[string]any{
		"selectedIds": []uuid.UUID{vRemovedMissing, vMooringValid, vRemovedMissing},
		"filters": map[string]any{
			"view":    "on_location",
			"sortBy":  "loa",
			"sortDir": "asc",
		},
	}); c != http.StatusOK {
		t.Fatalf("selectedIds with sort status = %d, want 200 (body=%s)", c, string(b))
	} else {
		recs := parseExportCSV(b)
		if len(recs) != 3 {
			t.Fatalf("selectedIds row count = %d, want 2", len(recs)-1)
		}
		if !strings.HasPrefix(recs[1][0], "Foxtrot Retired ·") || !strings.HasPrefix(recs[2][0], "Alpha Wave ·") {
			t.Fatalf("selectedIds sorted rows = %q, %q, want Foxtrot Retired then Alpha Wave", recs[1][0], recs[2][0])
		}
	}

	// 6. Custom column subset and order (including omitting location).
	if c, _, b := postExport(admin, map[string]any{
		"selectedIds": []uuid.UUID{vMooringValid, vUnknownOwner},
		"columns":     []string{"draft", "vessel", "owner"},
	}); c != http.StatusOK {
		t.Fatalf("custom columns status = %d, want 200 (body=%s)", c, string(b))
	} else {
		recs := parseExportCSV(b)
		if !slices.Equal(recs[0], []string{"Draft", "Vessel", "Owner"}) {
			t.Fatalf("custom headers = %v, want [Draft Vessel Owner]", recs[0])
		}
		if len(recs) != 3 {
			t.Fatalf("custom columns row count = %d, want 2", len(recs)-1)
		}
		if !slices.Equal(recs[1], []string{"0 ft", "Alpha Wave · Powerboat · Commercial", "Sam Boater"}) {
			t.Fatalf("custom row 1 = %#v", recs[1])
		}
		if !slices.Equal(recs[2], []string{"", "Echo Unclaimed · Powerboat · Recreational", "Owner unknown"}) {
			t.Fatalf("custom row 2 = %#v", recs[2])
		}
	}

	// 7. HTTP 400 validation errors return JSON ErrorResponse with exact field names.
	httpBadCases := []struct {
		name      string
		body      map[string]any
		wantField string
	}{
		{"unknown_column_actions", map[string]any{"columns": []string{"vessel", "actions"}}, "columns"},
		{"unknown_column_fieldValues", map[string]any{"columns": []string{"vessel", "fieldValues"}}, "columns"},
		{"duplicate_column", map[string]any{"columns": []string{"vessel", "vessel"}}, "columns"},
		{"nil_selected_id", map[string]any{"selectedIds": []uuid.UUID{uuid.Nil}}, "selectedIds"},
		{"bad_view", map[string]any{"filters": map[string]any{"view": "bogus"}}, "filters.view"},
		{"bad_sortBy", map[string]any{"filters": map[string]any{"sortBy": "bogus"}}, "filters.sortBy"},
		{"bad_sortDir", map[string]any{"filters": map[string]any{"sortDir": "sideways"}}, "filters.sortDir"},
		{"bad_criteria_type", map[string]any{"filters": map[string]any{"criteria": map[string]any{"type": "bad"}}}, "filters.criteria.type"},
		{"bad_criteria_insurance", map[string]any{"filters": map[string]any{"criteria": map[string]any{"insurance": "bad"}}}, "filters.criteria.insurance"},
		{"bad_criteria_location", map[string]any{"filters": map[string]any{"criteria": map[string]any{"location": "bad"}}}, "filters.criteria.location"},
		{"bad_criteria_commercial", map[string]any{"filters": map[string]any{"criteria": map[string]any{"commercial": "nope"}}}, "filters.criteria.commercial"},
		{"unknown_criteria", map[string]any{"filters": map[string]any{"criteria": map[string]any{"tenantId": glouID.String()}}}, "filters.criteria.tenantId"},
	}
	for _, tc := range httpBadCases {
		t.Run("400_"+tc.name, func(t *testing.T) {
			c, h, b := postExport(admin, tc.body)
			if c != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body=%s)", c, string(b))
			}
			if ct := h.Get("Content-Type"); !strings.Contains(ct, "application/json") {
				t.Fatalf("Content-Type = %q, want application/json", ct)
			}
			var errResp ErrorResponse
			if err := json.Unmarshal(b, &errResp); err != nil {
				t.Fatalf("decode 400 JSON: %v", err)
			}
			if errResp.Field == nil || *errResp.Field != tc.wantField {
				t.Fatalf("error field = %v, want %q (msg=%q)", errResp.Field, tc.wantField, errResp.Message)
			}
		})
	}

	// 8. Verify read-only contract: ZERO audit or Logbook rows written by exports.
	auditAfter, feedAfter := countAuditAndFeed()
	if auditAfter != auditBefore || feedAfter != feedBefore {
		t.Fatalf("export mutated audit/feed: audit %d->%d, feed %d->%d", auditBefore, auditAfter, feedBefore, feedAfter)
	}
}
