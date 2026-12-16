package api

import (
	"bytes"
	"context"
	stdcsv "encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/csv"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

func TestExportPermitsDirectoryGuardsAndValidation(t *testing.T) {
	t.Parallel()

	tid := uuid.New()
	noAuthCtx := tenancy.WithTenant(context.Background(), &tenancy.Tenant{ID: tid, Slug: "ptown"})
	userCtx := auth.WithIdentity(noAuthCtx, &auth.Identity{
		IdentityID:   uuid.New(),
		MembershipID: uuid.New(),
		TenantID:     tid,
		Role:         "user",
	})

	if _, _, status, _ := csv.Authorize(noAuthCtx); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated Authorize status = %d, want 401", status)
	}
	if _, _, status, _ := csv.Authorize(userCtx); status != http.StatusForbidden {
		t.Fatalf("non-admin Authorize status = %d, want 403", status)
	}

	// Column allowlist rejects "actions", unknown keys, blanks, and duplicates with field="columns".
	for _, tc := range []struct {
		name string
		cols []string
	}{
		{"actions_excluded", []string{"record", "actions"}},
		{"unknown_private_field", []string{"fieldValues"}},
		{"unknown_charges", []string{"charges"}},
		{"duplicate_column", []string{"record", "record"}},
		{"blank_column", []string{" "}},
	} {
		t.Run("columns_"+tc.name, func(t *testing.T) {
			_, err := permitsExportColumns.Resolve(tc.cols)
			if err == nil {
				t.Fatalf("Resolve(%v) = nil, want validation error", tc.cols)
			}
			ve, ok := err.(*csv.ValidationError)
			if !ok || ve.Field != "columns" {
				t.Fatalf("Resolve(%v) err = %#v, want ValidationError{Field: \"columns\"}", tc.cols, err)
			}
		})
	}

	// Default column set contains all 10 authorized keys in canonical order.
	wantKeys := []string{"record", "holder", "type", "stage", "payment", "term", "location", "vessel", "season", "rateClass"}
	if got := permitsExportColumns.Keys(); !slices.Equal(got, wantKeys) {
		t.Fatalf("permitsExportColumns.Keys() = %v, want %v", got, wantKeys)
	}

	// Filter validation rejects invalid view, sortBy, type, stage, year, and unknown criteria keys.
	for _, tc := range []struct {
		name  string
		req   csv.Request
		field string
	}{
		{"bad_view", csv.Request{Filters: &csv.Filter{View: "bogus"}}, "filters.view"},
		{"bad_sort", csv.Request{Filters: &csv.Filter{SortBy: "secret"}}, "filters.sortBy"},
		{"bad_type_uuid", csv.Request{Filters: &csv.Filter{Criteria: map[string]any{"type": "not-a-uuid"}}}, "filters.criteria.type"},
		{"bad_type_non_string", csv.Request{Filters: &csv.Filter{Criteria: map[string]any{"type": 123}}}, "filters.criteria.type"},
		{"bad_stage_value", csv.Request{Filters: &csv.Filter{Criteria: map[string]any{"stage": "made_up"}}}, "filters.criteria.stage"},
		{"bad_stage_non_string", csv.Request{Filters: &csv.Filter{Criteria: map[string]any{"stage": true}}}, "filters.criteria.stage"},
		{"bad_year_text", csv.Request{Filters: &csv.Filter{Criteria: map[string]any{"year": "twenty26"}}}, "filters.criteria.year"},
		{"bad_year_low", csv.Request{Filters: &csv.Filter{Criteria: map[string]any{"year": "1899"}}}, "filters.criteria.year"},
		{"bad_year_high", csv.Request{Filters: &csv.Filter{Criteria: map[string]any{"year": 2101.0}}}, "filters.criteria.year"},
		{"bad_year_fractional", csv.Request{Filters: &csv.Filter{Criteria: map[string]any{"year": 2026.5}}}, "filters.criteria.year"},
		{"bad_year_bool", csv.Request{Filters: &csv.Filter{Criteria: map[string]any{"year": true}}}, "filters.criteria.year"},
		{"unknown_criterion", csv.Request{Filters: &csv.Filter{Criteria: map[string]any{"secret": "x"}}}, "filters.criteria.secret"},
	} {
		t.Run("filter_"+tc.name, func(t *testing.T) {
			_, err := parsePermitsExportFilters(tc.req)
			if err == nil {
				t.Fatalf("parsePermitsExportFilters(%s) = nil, want error", tc.name)
			}
			ve, ok := err.(*csv.ValidationError)
			if !ok || ve.Field != tc.field {
				t.Fatalf("parsePermitsExportFilters(%s) err = %#v, want field %q", tc.name, err, tc.field)
			}
		})
	}

	// Valid defaults and numeric/string year parsing.
	def, err := parsePermitsExportFilters(csv.Request{})
	if err != nil {
		t.Fatalf("default parsePermitsExportFilters err: %v", err)
	}
	if def.view != "needs_action" || def.sortKey != "createdAt" || def.sortDir != "desc" {
		t.Fatalf("defaults = %+v, want needs_action/createdAt/desc", def)
	}

	// SortBy default direction follows permitsDirectorySpec (e.g. holder defaults to asc).
	holderSort, err := parsePermitsExportFilters(csv.Request{
		Filters: &csv.Filter{
			SortBy: "holder",
			Criteria: map[string]any{
				"year":  float64(2025),
				"stage": "active",
				"type":  uuid.New().String(),
			},
		},
	})
	if err != nil {
		t.Fatalf("valid filters err: %v", err)
	}
	if holderSort.sortDir != "asc" || holderSort.yearFilter == nil || *holderSort.yearFilter != 2025 || holderSort.stageFilter != "active" || !holderSort.typeID.Valid {
		t.Fatalf("parsed valid filters = %+v", holderSort)
	}

	// Missing tenant returns 404 directly from csv.Authorize.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/permits/directory/export", bytes.NewBufferString("{}"))
	if _, _, status, _ := csv.Authorize(req.Context()); status != http.StatusNotFound {
		t.Fatalf("missing tenant status = %d, want 404", status)
	}
	if fn := permitsExportFilename(req); fn != "permits.csv" {
		t.Fatalf("fallback filename = %q, want permits.csv", fn)
	}
	reqWithTenant := req.WithContext(noAuthCtx)
	if fn := permitsExportFilename(reqWithTenant); fn != "ptown-permits.csv" {
		t.Fatalf("tenant filename = %q, want ptown-permits.csv", fn)
	}
}

func TestExportPermitsDirectoryFormatters(t *testing.T) {
	t.Parallel()

	dStart := pgtype.Date{Time: time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC), Valid: true}
	dEnd := pgtype.Date{Time: time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC), Valid: true}

	// Record formatting.
	if got := formatPermitExportRecord(gen.ExportPermitsDirectoryRow{PermitNumber: "M-10", StatusKind: "permit", Status: "active", Conditional: true}); got != "Permit #M-10 (Conditional)" {
		t.Fatalf("record numbered conditional = %q", got)
	}
	if got := formatPermitExportRecord(gen.ExportPermitsDirectoryRow{ReferenceStr: "2026-0007", StatusKind: "permit", Status: "active"}); got != "#2026-0007 (Pending #)" {
		t.Fatalf("record pending number = %q", got)
	}
	if got := formatPermitExportRecord(gen.ExportPermitsDirectoryRow{StatusKind: "permit", Status: "active"}); got != "Permit record (Pending #)" {
		t.Fatalf("record fallback = %q", got)
	}

	// Holder formatting.
	if got := formatPermitExportHolder(gen.ExportPermitsDirectoryRow{HolderName: "Alice", HolderEmail: "alice@ptown.test"}); got != "Alice (alice@ptown.test)" {
		t.Fatalf("holder name+email = %q", got)
	}
	if got := formatPermitExportHolder(gen.ExportPermitsDirectoryRow{HolderName: "alice@ptown.test", HolderEmail: "ALICE@ptown.test"}); got != "alice@ptown.test" {
		t.Fatalf("holder same email = %q", got)
	}
	if got := formatPermitExportHolder(gen.ExportPermitsDirectoryRow{HolderName: "Bob Phone", HolderEmail: ""}); got != "Bob Phone" {
		t.Fatalf("holder email-less = %q", got)
	}

	// Stage formatting.
	if got := formatPermitExportStage(gen.ExportPermitsDirectoryRow{Status: "under_review"}); got != "under review" {
		t.Fatalf("stage under_review = %q", got)
	}
	if got := formatPermitExportStage(gen.ExportPermitsDirectoryRow{Status: "waitlisted", HasWaitlistPos: true, WaitlistPos: 2, WaitlistSz: 5}); got != "waitlisted (#2 of 5)" {
		t.Fatalf("stage waitlisted = %q", got)
	}

	// Payment formatting.
	if got := formatPermitExportPayment(gen.ExportPermitsDirectoryRow{HasPaymentState: true, PaymentState: "open", BilledCents: 12000, PaidCents: 4000, BalanceCents: 8000}); got != "$80.00 due · Fee $120.00 · $40.00 paid · $80.00 due" {
		t.Fatalf("payment partial = %q", got)
	}
	if got := formatPermitExportPayment(gen.ExportPermitsDirectoryRow{HasPaymentState: true, PaymentState: "unbilled", HasApplicationID: true, ChargeCount: 0, PricingMode: "per_foot", TypePriceCents: 1000, HasVesselLengthFt: true, VesselLengthFt: 25}); got != "Not billed · Estimated fee $250.00" {
		t.Fatalf("payment estimated per-foot = %q", got)
	}
	if got := formatPermitExportPayment(gen.ExportPermitsDirectoryRow{HasPaymentState: false, HasApplicationID: false, ChargeCount: 0}); got != "" {
		t.Fatalf("payment backfilled unbilled = %q, want empty", got)
	}

	// Term formatting.
	if got := formatPermitExportTerm(gen.ExportPermitsDirectoryRow{PeriodStart: dStart, PeriodEnd: dEnd}); got != "May 1, 2026 – Oct 31, 2026" {
		t.Fatalf("term both = %q", got)
	}
	if got := formatPermitExportTerm(gen.ExportPermitsDirectoryRow{PeriodStart: dStart}); got != "May 1, 2026 – no expiry" {
		t.Fatalf("term open end = %q", got)
	}
	if got := formatPermitExportTerm(gen.ExportPermitsDirectoryRow{PeriodEnd: dEnd}); got != "— – Oct 31, 2026" {
		t.Fatalf("term open start = %q", got)
	}
	if got := formatPermitExportTerm(gen.ExportPermitsDirectoryRow{HasRecordYear: true, RecordYear: 2026}); got != "2026" {
		t.Fatalf("term year fallback = %q", got)
	}
	if got := formatPermitExportTerm(gen.ExportPermitsDirectoryRow{}); got != "" {
		t.Fatalf("term empty = %q", got)
	}

	// Vessel formatting.
	if got := formatPermitExportVessel(gen.ExportPermitsDirectoryRow{VesselName: "Sea Breeze", HasVesselLengthFt: true, VesselLengthFt: 24.5}); got != "Sea Breeze (24.5 ft)" {
		t.Fatalf("vessel decimal = %q", got)
	}
	if got := formatPermitExportVessel(gen.ExportPermitsDirectoryRow{VesselName: "Skiff", HasVesselLengthFt: true, VesselLengthFt: 16.0}); got != "Skiff (16 ft)" {
		t.Fatalf("vessel integer = %q", got)
	}
	if got := formatPermitExportVessel(gen.ExportPermitsDirectoryRow{VesselName: "Kayak", HasVesselLengthFt: false}); got != "Kayak" {
		t.Fatalf("vessel no length = %q", got)
	}
	if got := formatPermitExportVessel(gen.ExportPermitsDirectoryRow{}); got != "" {
		t.Fatalf("vessel empty = %q", got)
	}

	// Schema-pending columns season (I37) and rateClass (I38) always return blank.
	cols, err := permitsExportColumns.Resolve([]string{"season", "rateClass"})
	if err != nil {
		t.Fatalf("resolve season/rateClass err: %v", err)
	}
	sampleRow := gen.ExportPermitsDirectoryRow{
		HasRecordYear: true,
		RecordYear:    2026,
		PeriodStart:   dStart,
		PeriodEnd:     dEnd,
	}
	if cols[0].Value(sampleRow) != "" || cols[1].Value(sampleRow) != "" {
		t.Fatalf("season/rateClass must always be blank, got %q / %q", cols[0].Value(sampleRow), cols[1].Value(sampleRow))
	}
}

func TestExportPermitsDirectoryE2E(t *testing.T) {
	addr, superDSN, _, _, ptownID, glouID := setupTablePrefsEnv(t)
	ctx := context.Background()

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	ptownAdminIdent := seedIdentityWithPassword(t, superPool, "pexp-admin@ptown.test", "Harbor Admin", false)
	ptownUserIdent := seedIdentityWithPassword(t, superPool, "pexp-boater@ptown.test", "Alice Mariner", false)
	formulaIdent := seedIdentityWithPassword(t, superPool, "pexp-formula@ptown.test", "=1+1", false)
	glouAdminIdent := seedIdentityWithPassword(t, superPool, "pexp-admin@glou.test", "Glou Admin", false)
	glouUserIdent := seedIdentityWithPassword(t, superPool, "pexp-boater@glou.test", "Glou Boater", false)

	// Email-less phone-only holder (no identity_emails row).
	var phoneOnlyIdent uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO identities (display_name, phone, is_platform_admin, status)
		 VALUES ('Bob Phone', '+15085551234', false, 'active') RETURNING id`,
	).Scan(&phoneOnlyIdent); err != nil {
		t.Fatal(err)
	}

	var ptownUserID, formulaUserID, phoneUserID, glouUserID uuid.UUID
	if _, err := superPool.Exec(ctx,
		`INSERT INTO users (tenant_id, identity_id, role, status) VALUES ($1, $2, 'admin', 'active'), ($3, $4, 'admin', 'active')`,
		ptownID, ptownAdminIdent, glouID, glouAdminIdent,
	); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO users (tenant_id, identity_id, role, status) VALUES ($1, $2, 'user', 'active') RETURNING id`,
		ptownID, ptownUserIdent,
	).Scan(&ptownUserID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO users (tenant_id, identity_id, role, status) VALUES ($1, $2, 'user', 'active') RETURNING id`,
		ptownID, formulaIdent,
	).Scan(&formulaUserID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO users (tenant_id, identity_id, role, status) VALUES ($1, $2, 'user', 'active') RETURNING id`,
		ptownID, phoneOnlyIdent,
	).Scan(&phoneUserID); err != nil {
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
		`INSERT INTO gl_codes (tenant_id, code, description) VALUES ($1, '4100', 'Permits') RETURNING id`,
		ptownID,
	).Scan(&ptownGL); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO gl_codes (tenant_id, code, description) VALUES ($1, '4200', 'Permits') RETURNING id`,
		glouID,
	).Scan(&glouGL); err != nil {
		t.Fatal(err)
	}

	var mooringTypeID, rackTypeID, glouTypeID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, active, billing_period, spatial_mode)
		 VALUES ($1, 'Mooring permit', 'mooring-permit', 12000, $2, true, 'seasonal', 'mooring') RETURNING id`,
		ptownID, ptownGL,
	).Scan(&mooringTypeID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, active, billing_period, spatial_mode)
		 VALUES ($1, 'Kayak rack', 'kayak-rack', 5000, $2, true, 'seasonal', 'none') RETURNING id`,
		ptownID, ptownGL,
	).Scan(&rackTypeID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, active, billing_period, spatial_mode)
		 VALUES ($1, 'Gloucester Mooring', 'glou-mooring', 9000, $2, true, 'seasonal', 'mooring') RETURNING id`,
		glouID, glouGL,
	).Scan(&glouTypeID); err != nil {
		t.Fatal(err)
	}

	// Seed a mooring and an approved vessel for location + vessel export verification.
	var mooringID, formulaMooringID, vesselTypeID, vesselID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO moorings (tenant_id, label, geom, status)
		 VALUES ($1, 'M-42', ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 'assigned') RETURNING id`,
		ptownID,
	).Scan(&mooringID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO moorings (tenant_id, label, geom, status)
		 VALUES ($1, '+CALC_SPOT', ST_SetSRID(ST_MakePoint(-70.181, 42.051), 4326), 'assigned') RETURNING id`,
		ptownID,
	).Scan(&formulaMooringID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO vessel_types (tenant_id, name, slug) VALUES ($1, 'Powerboat', 'powerboat') RETURNING id`,
		ptownID,
	).Scan(&vesselTypeID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO vessels (origin_tenant_id, identity_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		 VALUES ($1, $2, $3, 'Powerboat', 'powerboat', 'Sea Breeze', 24.5) RETURNING id`,
		ptownID, ptownUserIdent, vesselTypeID,
	).Scan(&vesselID); err != nil {
		t.Fatal(err)
	}

	var appSeq int
	insertApp := func(tid, userID, typeID uuid.UUID, status string, kind *string, waitlisted bool, vesselName string, vesselLOA *float64, fieldJSON, note string) uuid.UUID {
		appSeq++
		var id uuid.UUID
		var wlAt any
		if waitlisted {
			// Earlier appSeq gets earlier waitlisted_at -> rank #1, #2, ...
			wlAt = time.Now().UTC().Add(-time.Duration(100-appSeq) * time.Minute)
		}
		if err := superPool.QueryRow(ctx,
			`INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, kind, status, waitlisted_at, vessel_name, vessel_loa_ft, field_values, note)
			 VALUES ($1, $2, $3, $4, $5, $6, $7::timestamptz, $8, $9, $10::jsonb, $11) RETURNING id`,
			tid, userID, typeID, appSeq, kind, status, wlAt, vesselName, vesselLOA, fieldJSON, note,
		).Scan(&id); err != nil {
			t.Fatalf("insert app #%d (%s): %v", appSeq, status, err)
		}
		return id
	}

	insertPermit := func(tid, holderID, typeID uuid.UUID, appID, mID *uuid.UUID, number, status string, conditional bool, startDay, endDay string) uuid.UUID {
		var id uuid.UUID
		var sPtr, ePtr any
		if startDay != "" {
			sPtr = startDay
		}
		if endDay != "" {
			ePtr = endDay
		}
		if err := superPool.QueryRow(ctx,
			`INSERT INTO permits (tenant_id, application_id, holder_user_id, permit_type_id, mooring_id, permit_number, status, conditional, period_start, period_end)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::date, $10::date) RETURNING id`,
			tid, appID, holderID, typeID, mID, number, status, conditional, sPtr, ePtr,
		).Scan(&id); err != nil {
			t.Fatalf("insert permit %s: %v", number, err)
		}
		return id
	}

	insertCharge := func(tid, holderID uuid.UUID, appID, permitID, paymentID *uuid.UUID, status string, amount int, desc string) {
		if _, err := superPool.Exec(ctx,
			`INSERT INTO charges (tenant_id, holder_user_id, application_id, permit_id, payment_id, kind, description, amount_cents, gl_code, status)
			 VALUES ($1, $2, $3, $4, $5, 'permit_fee', $6, $7, '4100', $8)`,
			tid, holderID, appID, permitID, paymentID, desc, amount, status,
		); err != nil {
			t.Fatalf("insert charge (%s): %v", status, err)
		}
	}

	today := time.Now().UTC()
	end15 := today.AddDate(0, 0, 15).Format("2006-01-02")
	end60 := today.AddDate(0, 0, 60).Format("2006-01-02")
	mooringKind := "point"

	// 1. Linked granted active paid permit with mooring, vessel, private field_values/note, and secret charge line description.
	appPaid := insertApp(ptownID, ptownUserID, mooringTypeID, "granted", &mooringKind, false, "", nil,
		`{"secretAnswer":"top-secret-42"}`, "private-staff-note-xyz")
	pmPaid := insertPermit(ptownID, ptownUserID, mooringTypeID, &appPaid, &mooringID, "M-PAID-1", "active", false, "2026-01-01", end60)
	if _, err := superPool.Exec(ctx,
		`INSERT INTO permit_vessels (tenant_id, permit_id, vessel_id, status, is_primary)
		 VALUES ($1, $2, $3, 'approved', true)`,
		ptownID, pmPaid, vesselID,
	); err != nil {
		t.Fatal(err)
	}
	insertCharge(ptownID, ptownUserID, &appPaid, &pmPaid, nil, "paid", 12000, "SECRET-LEDGER-LINE-DESC-999")

	// 2. Linked granted pending permit number + partial payment ($20 paid, $30 due).
	appPend := insertApp(ptownID, ptownUserID, rackTypeID, "granted", nil, false, "", nil, `{}`, "")
	pmPend := insertPermit(ptownID, ptownUserID, rackTypeID, &appPend, nil, "", "active", false, "2026-01-01", end60)
	insertCharge(ptownID, ptownUserID, &appPend, &pmPend, nil, "paid", 2000, "Partial paid line")
	insertCharge(ptownID, ptownUserID, &appPend, &pmPend, nil, "owed", 3000, "Partial owed line")

	// 3. Linked active conditional permit ending within 30 days.
	appEnding := insertApp(ptownID, ptownUserID, mooringTypeID, "granted", &mooringKind, false, "", nil, `{}`, "")
	_ = insertPermit(ptownID, ptownUserID, mooringTypeID, &appEnding, nil, "M-END-1", "active", true, "2026-01-01", end15)

	// 4. Linked active permit with failed ACH payment.
	var failedPayID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO payments (tenant_id, holder_user_id, amount_cents, method, channel, status, ach_failed_at)
		 VALUES ($1, $2, 12000, 'us_bank_account', 'online', 'failed', now()) RETURNING id`,
		ptownID, ptownUserID,
	).Scan(&failedPayID); err != nil {
		t.Fatal(err)
	}
	appAch := insertApp(ptownID, ptownUserID, mooringTypeID, "granted", &mooringKind, false, "", nil, `{}`, "")
	pmAch := insertPermit(ptownID, ptownUserID, mooringTypeID, &appAch, nil, "M-ACH-1", "active", false, "2026-01-01", end60)
	insertCharge(ptownID, ptownUserID, &appAch, &pmAch, &failedPayID, "owed", 12000, "Failed ACH line")

	// 5. Linked active permit with refunded charge.
	appRef := insertApp(ptownID, ptownUserID, rackTypeID, "granted", nil, false, "", nil, `{}`, "")
	pmRef := insertPermit(ptownID, ptownUserID, rackTypeID, &appRef, nil, "K-REF-1", "active", false, "2026-01-01", end60)
	insertCharge(ptownID, ptownUserID, &appRef, &pmRef, nil, "refunded", 5000, "Refunded line")

	// 6. Revoked & expired permits + 2 waitlisted + rejected + withdrawn applications.
	appRev := insertApp(ptownID, ptownUserID, rackTypeID, "granted", nil, false, "", nil, `{}`, "")
	pmRev := insertPermit(ptownID, ptownUserID, rackTypeID, &appRev, nil, "K-REV-1", "revoked", false, "2025-05-01", "2025-10-01")

	appExp := insertApp(ptownID, ptownUserID, rackTypeID, "granted", nil, false, "", nil, `{}`, "")
	pmExp := insertPermit(ptownID, ptownUserID, rackTypeID, &appExp, nil, "K-EXP-1", "expired", false, "2025-05-01", "2025-10-01")

	appWait1 := insertApp(ptownID, ptownUserID, mooringTypeID, "waitlisted", &mooringKind, true, "", nil, `{}`, "")
	_ = insertApp(ptownID, ptownUserID, mooringTypeID, "waitlisted", &mooringKind, true, "", nil, `{}`, "")
	_ = insertApp(ptownID, ptownUserID, rackTypeID, "rejected", nil, false, "", nil, `{}`, "")
	_ = insertApp(ptownID, ptownUserID, rackTypeID, "withdrawn", nil, false, "", nil, `{}`, "")

	// 7. Backfilled permit (application_id IS NULL, 2024, no charges).
	pmBackfill := insertPermit(ptownID, ptownUserID, rackTypeID, nil, nil, "K-BACK-1", "active", false, "2024-05-01", end60)

	// 8. Formula-injection records covering =, @, +, -, and \t.
	loa20 := 20.0
	appFormula := insertApp(ptownID, formulaUserID, mooringTypeID, "granted", &mooringKind, false, "@cmd", &loa20, `{}`, "")
	pmFormula := insertPermit(ptownID, formulaUserID, mooringTypeID, &appFormula, &formulaMooringID, "M-FORM-1", "active", false, "2026-01-01", end60)
	appFormulaDash := insertApp(ptownID, ptownUserID, rackTypeID, "submitted", nil, false, "-danger", nil, `{}`, "")
	appFormulaTab := insertApp(ptownID, ptownUserID, rackTypeID, "submitted", nil, false, "\t=tab", nil, `{}`, "")

	// 9. Email-less phone-only holder application.
	appPhoneOnly := insertApp(ptownID, phoneUserID, rackTypeID, "submitted", nil, false, "Phone_Boat_100%", nil, `{}`, "")

	// 10. 15 more submitted applications -> 31 unified ptown records total (>25 pagination).
	for i := 0; i < 15; i++ {
		_ = insertApp(ptownID, ptownUserID, rackTypeID, "submitted", nil, false, "", nil, `{}`, "")
	}

	// Cross-municipality Gloucester fixtures.
	appGlou := insertApp(glouID, glouUserID, glouTypeID, "granted", &mooringKind, false, "", nil, `{}`, "")
	pmGlou := insertPermit(glouID, glouUserID, glouTypeID, &appGlou, nil, "G-ONLY-1", "active", false, "2026-01-01", end60)
	_ = insertApp(glouID, glouUserID, glouTypeID, "submitted", &mooringKind, false, "", nil, `{}`, "")

	ptownAdmin := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, ptownAdmin, "pexp-admin@ptown.test")
	ptownUser := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, ptownUser, "pexp-boater@ptown.test")
	glouAdmin := newPrefTestClient(t, addr, "glou")
	loginPrefClient(t, glouAdmin, "pexp-admin@glou.test")
	anonClient := newPrefTestClient(t, addr, "ptown")
	anonClient.ensureCSRF()

	postExport := func(c *prefTestClient, body any) (*http.Response, []byte) {
		t.Helper()
		resp := c.do(http.MethodPost, "/api/v1/admin/permits/directory/export", body)
		raw, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			t.Fatalf("read export response: %v", err)
		}
		return resp, raw
	}

	parseCSV := func(raw []byte) [][]string {
		t.Helper()
		if !bytes.HasPrefix(raw, csv.BOM) {
			t.Fatalf("CSV response missing UTF-8 BOM prefix")
		}
		trimmed := raw[len(csv.BOM):]
		if !bytes.Contains(trimmed, []byte("\r\n")) {
			t.Fatalf("CSV response missing CRLF line endings")
		}
		r := stdcsv.NewReader(bytes.NewReader(trimmed))
		r.FieldsPerRecord = -1
		rows, err := r.ReadAll()
		if err != nil {
			t.Fatalf("parse CSV: %v\nraw=%q", err, string(trimmed))
		}
		return rows
	}

	// Capture audit and activity feed counts before exports so we verify zero writes.
	var auditBefore, feedBefore int
	if err := superPool.QueryRow(ctx, `SELECT COUNT(*) FROM admin_audit_log`).Scan(&auditBefore); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `SELECT COUNT(*) FROM activity_feed`).Scan(&feedBefore); err != nil {
		t.Fatal(err)
	}

	// 1. Unbounded >25 streaming export with view=all, headers, BOM, CRLF, unified identity, privacy, and schema-pending blanks.
	resp, rawAll := postExport(ptownAdmin, map[string]any{
		"filters": map[string]any{"view": "all"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST view=all status = %d, body = %s", resp.StatusCode, string(rawAll))
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want text/csv; charset=utf-8", ct)
	}
	if cd := resp.Header.Get("Content-Disposition"); !strings.Contains(cd, "attachment") || !strings.Contains(cd, "ptown-permits.csv") {
		t.Fatalf("Content-Disposition = %q, want attachment filename ptown-permits.csv", cd)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "private, no-store" {
		t.Fatalf("Cache-Control = %q, want private, no-store", cc)
	}
	if xcto := resp.Header.Get("X-Content-Type-Options"); xcto != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", xcto)
	}

	allRows := parseCSV(rawAll)
	wantHeader := []string{"Record", "Holder", "Type", "Stage", "Payment", "Term", "Location", "Vessel", "Season", "Rate class"}
	if !slices.Equal(allRows[0], wantHeader) {
		t.Fatalf("CSV header = %v, want %v", allRows[0], wantHeader)
	}
	const wantTotal = 31
	if len(allRows)-1 != wantTotal {
		t.Fatalf("exported view=all data rows = %d, want %d", len(allRows)-1, wantTotal)
	}

	// Privacy: raw CSV must never leak private application answers, notes, raw line-item charge descriptions, or Gloucester data.
	rawAllStr := string(rawAll)
	for _, forbidden := range []string{
		"secretAnswer",
		"top-secret-42",
		"private-staff-note-xyz",
		"SECRET-LEDGER-LINE-DESC-999",
		"Partial paid line",
		"G-ONLY-1",
		"Gloucester Mooring",
	} {
		if strings.Contains(rawAllStr, forbidden) {
			t.Fatalf("CSV leaked forbidden string %q", forbidden)
		}
	}

	// Every row has blank Season and Rate class; verify deduplication & formatting of specific records.
	byRecord := map[string][]string{}
	paidCount := 0
	for _, row := range allRows[1:] {
		if len(row) != 10 {
			t.Fatalf("row column count = %d, want 10: %v", len(row), row)
		}
		if row[8] != "" || row[9] != "" {
			t.Fatalf("season/rateClass must be blank on row %q, got %q / %q", row[0], row[8], row[9])
		}
		if row[0] == "Permit #M-PAID-1" {
			paidCount++
		}
		byRecord[row[0]] = row
	}
	if paidCount != 1 {
		t.Fatalf("Permit #M-PAID-1 appeared %d times, want strictly 1", paidCount)
	}

	paidRow := byRecord["Permit #M-PAID-1"]
	if paidRow[1] != "Alice Mariner (pexp-boater@ptown.test)" ||
		paidRow[2] != "Mooring permit" ||
		paidRow[3] != "active" ||
		paidRow[4] != "Paid · Fee $120.00" ||
		paidRow[6] != "M-42" ||
		paidRow[7] != "Sea Breeze (24.5 ft)" {
		t.Fatalf("Permit #M-PAID-1 row mismatch: %#v", paidRow)
	}

	backfillRow := byRecord["Permit #K-BACK-1"]
	if backfillRow == nil || backfillRow[3] != "active" || backfillRow[4] != "" || !strings.HasPrefix(backfillRow[5], "May 1, 2024 – ") {
		t.Fatalf("backfilled row mismatch: %#v", backfillRow)
	}

	condRow := byRecord["Permit #M-END-1 (Conditional)"]
	if condRow == nil || condRow[3] != "active" {
		t.Fatalf("conditional row mismatch: %#v", condRow)
	}

	// Verify partial payment + Pending # row, waitlisted rank rows, and email-less holder row.
	foundPartial := false
	foundWait1 := false
	foundWait2 := false
	foundPhoneOnly := false
	for _, row := range allRows[1:] {
		if strings.HasSuffix(row[0], "(Pending #)") && row[4] == "$30.00 due · Fee $50.00 · $20.00 paid · $30.00 due" {
			foundPartial = true
		}
		if row[3] == "waitlisted (#1 of 2)" {
			foundWait1 = true
		}
		if row[3] == "waitlisted (#2 of 2)" {
			foundWait2 = true
		}
		if row[1] == "Bob Phone" && row[7] == "Phone_Boat_100%" {
			foundPhoneOnly = true
		}
	}
	if !foundPartial || !foundWait1 || !foundWait2 || !foundPhoneOnly {
		t.Fatalf("missing expected formatted rows: partial=%v wait1=%v wait2=%v phoneOnly=%v", foundPartial, foundWait1, foundWait2, foundPhoneOnly)
	}

	// 2. Formula neutralization checks (=, @, +, -, \t).
	resp, rawForm := postExport(ptownAdmin, map[string]any{
		"selectedIds": []uuid.UUID{pmFormula, appFormulaDash, appFormulaTab},
		"filters":     map[string]any{"sortBy": "permitNumber", "sortDir": "asc"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("formula export status = %d, body = %s", resp.StatusCode, string(rawForm))
	}
	formRows := parseCSV(rawForm)
	if len(formRows)-1 != 3 {
		t.Fatalf("formula rows = %d, want 3", len(formRows)-1)
	}
	sawEqHolder, sawAtVessel, sawPlusLoc, sawDashVessel, sawTabVessel := false, false, false, false, false
	for _, row := range formRows[1:] {
		if strings.HasPrefix(row[1], "'=1+1 (pexp-formula@ptown.test)") {
			sawEqHolder = true
		}
		if row[7] == "'@cmd (20 ft)" {
			sawAtVessel = true
		}
		if row[6] == "'+CALC_SPOT" {
			sawPlusLoc = true
		}
		if row[7] == "'-danger" {
			sawDashVessel = true
		}
		if row[7] == "'\t=tab" {
			sawTabVessel = true
		}
	}
	if !sawEqHolder || !sawAtVessel || !sawPlusLoc || !sawDashVessel || !sawTabVessel {
		t.Fatalf("formula escaping failed: eq=%v at=%v plus=%v dash=%v tab=%v; rows=%#v",
			sawEqHolder, sawAtVessel, sawPlusLoc, sawDashVessel, sawTabVessel, formRows[1:])
	}

	// 3. CRITICAL selectedIds dual-ID matching, deduplication, default view bypass, and cross-tenant filtering.
	for _, tc := range []struct {
		name        string
		selectedIDs []uuid.UUID
		wantRecords []string
	}{
		{"by_application_id", []uuid.UUID{appPaid}, []string{"Permit #M-PAID-1"}},
		{"by_permit_id", []uuid.UUID{pmPaid}, []string{"Permit #M-PAID-1"}},
		{"by_both_app_and_permit_id_deduped", []uuid.UUID{appPaid, pmPaid}, []string{"Permit #M-PAID-1"}},
		{"backfilled_by_permit_id", []uuid.UUID{pmBackfill}, []string{"Permit #K-BACK-1"}},
		{"non_needs_action_records_bypass_default_view", []uuid.UUID{pmExp, pmRev, appWait1}, []string{"Permit #K-EXP-1", "Permit #K-REV-1"}},
		{"foreign_ids_ignored", []uuid.UUID{appPaid, appGlou, pmGlou}, []string{"Permit #M-PAID-1"}},
	} {
		t.Run("selectedIds_"+tc.name, func(t *testing.T) {
			r, b := postExport(ptownAdmin, map[string]any{
				"selectedIds": tc.selectedIDs,
				"columns":     []string{"record", "stage"},
			})
			if r.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, body = %s", r.StatusCode, string(b))
			}
			rows := parseCSV(b)
			if tc.name == "non_needs_action_records_bypass_default_view" {
				if len(rows)-1 != 3 {
					t.Fatalf("got %d rows, want 3: %#v", len(rows)-1, rows)
				}
			} else if len(rows)-1 != len(tc.wantRecords) {
				t.Fatalf("got %d rows (%#v), want %d (%v)", len(rows)-1, rows[1:], len(tc.wantRecords), tc.wantRecords)
			}
			gotRecords := make([]string, 0, len(rows)-1)
			for _, row := range rows[1:] {
				gotRecords = append(gotRecords, row[0])
			}
			for _, want := range tc.wantRecords {
				if !slices.Contains(gotRecords, want) {
					t.Fatalf("missing expected record %q in %v", want, gotRecords)
				}
			}
		})
	}

	// 4. Filter, view, search (including LIKE metacharacters), and sort parity against GET /admin/permits/directory.
	fetchDirItems := func(qs string) []PermitsDirectoryItem {
		t.Helper()
		var all []PermitsDirectoryItem
		for page := 1; ; page++ {
			sep := "?"
			if strings.Contains(qs, "?") {
				sep = "&"
			}
			r := ptownAdmin.do(http.MethodGet, fmt.Sprintf("/api/v1/admin/permits/directory%s%spage=%d&pageSize=100", qs, sep, page), nil)
			var out PermitsDirectoryPage
			if r.StatusCode != http.StatusOK {
				body, _ := io.ReadAll(r.Body)
				r.Body.Close()
				t.Fatalf("GET directory %q status=%d body=%s", qs, r.StatusCode, string(body))
			}
			if err := json.NewDecoder(r.Body).Decode(&out); err != nil {
				r.Body.Close()
				t.Fatal(err)
			}
			r.Body.Close()
			all = append(all, out.Items...)
			if len(all) >= out.Meta.Total || len(out.Items) == 0 {
				break
			}
		}
		return all
	}

	expectedRecordCell := func(it PermitsDirectoryItem) string {
		var s string
		switch {
		case it.PermitNumber != nil && *it.PermitNumber != "":
			s = "Permit #" + *it.PermitNumber
		case it.Reference != nil && *it.Reference != "":
			s = "#" + *it.Reference
		default:
			s = "Permit record"
		}
		if it.StatusKind == PermitsDirectoryItemStatusKindPermit && it.Status == "active" && (it.PermitNumber == nil || *it.PermitNumber == "") {
			s += " (Pending #)"
		}
		if it.Conditional {
			s += " (Conditional)"
		}
		return s
	}

	for _, tc := range []struct {
		name    string
		getQS   string
		postReq map[string]any
	}{
		{"default_view_empty_body", "", map[string]any{}},
		{"view_payment_due", "?view=payment_due", map[string]any{"filters": map[string]any{"view": "payment_due"}}},
		{"view_active", "?view=active", map[string]any{"filters": map[string]any{"view": "active"}}},
		{"view_ending_soon", "?view=ending_soon", map[string]any{"filters": map[string]any{"view": "ending_soon"}}},
		{"type_and_stage", fmt.Sprintf("?view=all&type=%s&stage=payment_failed", mooringTypeID), map[string]any{
			"filters": map[string]any{
				"view":     "all",
				"criteria": map[string]any{"type": mooringTypeID.String(), "stage": "payment_failed"},
			},
		}},
		{"year_string_2024", "?view=all&year=2024", map[string]any{
			"filters": map[string]any{
				"view":     "all",
				"criteria": map[string]any{"year": "2024"},
			},
		}},
		{"year_number_2024", "?view=all&year=2024", map[string]any{
			"filters": map[string]any{
				"view":     "all",
				"criteria": map[string]any{"year": 2024},
			},
		}},
		{"search_like_metachars", "?view=all&q=Phone_Boat_100%25", map[string]any{
			"filters": map[string]any{"view": "all", "q": "Phone_Boat_100%"},
		}},
		{"sort_holder_asc", "?view=all&sort=holder&dir=asc", map[string]any{
			"filters": map[string]any{"view": "all", "sortBy": "holder", "sortDir": "asc"},
		}},
		{"sort_balance_desc", "?view=all&sort=balance&dir=desc", map[string]any{
			"filters": map[string]any{"view": "all", "sortBy": "balance", "sortDir": "desc"},
		}},
		{"sort_permitNumber_asc", "?view=all&sort=permitNumber&dir=asc", map[string]any{
			"filters": map[string]any{"view": "all", "sortBy": "permitNumber", "sortDir": "asc"},
		}},
		{"sort_periodEnd_asc", "?view=all&sort=periodEnd&dir=asc", map[string]any{
			"filters": map[string]any{"view": "all", "sortBy": "periodEnd", "sortDir": "asc"},
		}},
	} {
		t.Run("parity_"+tc.name, func(t *testing.T) {
			dirItems := fetchDirItems(tc.getQS)
			wantOrder := make([]string, len(dirItems))
			for i, it := range dirItems {
				wantOrder[i] = expectedRecordCell(it)
			}
			body := make(map[string]any, len(tc.postReq)+1)
			for k, v := range tc.postReq {
				body[k] = v
			}
			body["columns"] = []string{"record"}
			r, b := postExport(ptownAdmin, body)
			if r.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, body = %s", r.StatusCode, string(b))
			}
			rows := parseCSV(b)
			gotOrder := make([]string, 0, len(rows)-1)
			for _, row := range rows[1:] {
				gotOrder = append(gotOrder, row[0])
			}
			if !slices.Equal(gotOrder, wantOrder) {
				t.Fatalf("parity mismatch for %s:\ngot:  %v\nwant: %v", tc.name, gotOrder, wantOrder)
			}
		})
	}

	// Custom column subset & ordering + empty result set returns valid header-only CSV.
	resp, rawCustom := postExport(ptownAdmin, map[string]any{
		"selectedIds": []uuid.UUID{appPhoneOnly},
		"columns":     []string{"vessel", "record", "holder"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("custom columns status = %d", resp.StatusCode)
	}
	customRows := parseCSV(rawCustom)
	if !slices.Equal(customRows[0], []string{"Vessel", "Record", "Holder"}) || len(customRows) != 2 || customRows[1][0] != "Phone_Boat_100%" || customRows[1][2] != "Bob Phone" {
		t.Fatalf("custom columns mismatch: %#v", customRows)
	}

	resp, rawEmpty := postExport(ptownAdmin, map[string]any{
		"filters": map[string]any{"view": "all", "q": "does-not-match-anything-999"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("empty export status = %d", resp.StatusCode)
	}
	emptyRows := parseCSV(rawEmpty)
	if len(emptyRows) != 1 || !slices.Equal(emptyRows[0], wantHeader) {
		t.Fatalf("empty export rows = %#v, want header only", emptyRows)
	}

	// 5. Validation rejections: "actions", unknown column, bad filters, and nil selectedIds -> 400 with exact field.
	for _, badCols := range [][]string{{"record", "actions"}, {"fieldValues"}} {
		r, b := postExport(ptownAdmin, map[string]any{"columns": badCols})
		if r.StatusCode != http.StatusBadRequest {
			t.Fatalf("columns=%v status = %d, want 400", badCols, r.StatusCode)
		}
		var er ErrorResponse
		if err := json.Unmarshal(b, &er); err != nil {
			t.Fatalf("decode 400 body: %v", err)
		}
		if er.Field == nil || *er.Field != "columns" {
			t.Fatalf("columns=%v error field = %v, want \"columns\"", badCols, er.Field)
		}
	}
	for _, tc := range []struct {
		name  string
		body  map[string]any
		field string
	}{
		{"nil_selected_id", map[string]any{"selectedIds": []uuid.UUID{uuid.Nil}}, "selectedIds"},
		{"bad_view", map[string]any{"filters": map[string]any{"view": "unknown"}}, "filters.view"},
		{"bad_sort", map[string]any{"filters": map[string]any{"sortBy": "bogus"}}, "filters.sortBy"},
		{"bad_type", map[string]any{"filters": map[string]any{"criteria": map[string]any{"type": "nope"}}}, "filters.criteria.type"},
		{"bad_stage", map[string]any{"filters": map[string]any{"criteria": map[string]any{"stage": "nope"}}}, "filters.criteria.stage"},
		{"bad_year", map[string]any{"filters": map[string]any{"criteria": map[string]any{"year": "1800"}}}, "filters.criteria.year"},
		{"unknown_criterion", map[string]any{"filters": map[string]any{"criteria": map[string]any{"foo": "bar"}}}, "filters.criteria.foo"},
	} {
		r, b := postExport(ptownAdmin, tc.body)
		if r.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400 (body=%s)", tc.name, r.StatusCode, string(b))
		}
		var er ErrorResponse
		if err := json.Unmarshal(b, &er); err != nil {
			t.Fatalf("decode %s 400 body: %v", tc.name, err)
		}
		if er.Field == nil || *er.Field != tc.field {
			t.Fatalf("%s error field = %v, want %q", tc.name, er.Field, tc.field)
		}
	}

	// 6. Auth guards: unauthenticated 401, non-admin 403.
	rUnauth, _ := postExport(anonClient, map[string]any{})
	if rUnauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST status = %d, want 401", rUnauth.StatusCode)
	}
	rUser, _ := postExport(ptownUser, map[string]any{})
	if rUser.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin POST status = %d, want 403", rUser.StatusCode)
	}

	// 7. Cross-tenant isolation: Gloucester admin gets only Gloucester's 2 records and 0 rows for ptown selectedIds.
	rGlou, bGlou := postExport(glouAdmin, map[string]any{"filters": map[string]any{"view": "all"}})
	if rGlou.StatusCode != http.StatusOK {
		t.Fatalf("glou export status = %d", rGlou.StatusCode)
	}
	if cd := rGlou.Header.Get("Content-Disposition"); !strings.Contains(cd, "glou-permits.csv") {
		t.Fatalf("glou Content-Disposition = %q, want glou-permits.csv", cd)
	}
	glouRows := parseCSV(bGlou)
	if len(glouRows)-1 != 2 || strings.Contains(string(bGlou), "M-PAID-1") {
		t.Fatalf("glou export isolation failed: rows=%#v", glouRows)
	}

	rGlouCross, bGlouCross := postExport(glouAdmin, map[string]any{
		"selectedIds": []uuid.UUID{appPaid, pmPaid, pmBackfill},
	})
	if rGlouCross.StatusCode != http.StatusOK {
		t.Fatalf("glou cross selectedIds status = %d", rGlouCross.StatusCode)
	}
	glouCrossRows := parseCSV(bGlouCross)
	if len(glouCrossRows) != 1 {
		t.Fatalf("glou cross-tenant selectedIds leaked rows: %#v", glouCrossRows)
	}

	// 8. Verify read-only export wrote ZERO audit log or activity feed entries.
	var auditAfter, feedAfter int
	if err := superPool.QueryRow(ctx, `SELECT COUNT(*) FROM admin_audit_log`).Scan(&auditAfter); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `SELECT COUNT(*) FROM activity_feed`).Scan(&feedAfter); err != nil {
		t.Fatal(err)
	}
	if auditAfter != auditBefore || feedAfter != feedBefore {
		t.Fatalf("export mutated audit/feed: audit %d->%d, feed %d->%d", auditBefore, auditAfter, feedBefore, feedAfter)
	}
}
