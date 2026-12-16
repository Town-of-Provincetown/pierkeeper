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
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/applications"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/csv"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

func TestExportWaitlistDirectoryPreDBGuards(t *testing.T) {
	t.Parallel()
	// Use a non-nil Store wrapper so csv.Serve executes auth, body, column, and filter validation before DB access.
	s := &Server{store: &db.Store{}}
	tid := uuid.New()

	runReq := func(ctx context.Context, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/waitlist/directory/export", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(ctx)
		rec := httptest.NewRecorder()
		s.handleExportWaitlistDirectoryCSV(rec, req)
		return rec
	}

	// 404 when municipality context is missing.
	rec := runReq(context.Background(), `{}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing tenant status = %d, want 404", rec.Code)
	}

	// 401 when unauthenticated inside a municipality.
	tenantCtx := tenancy.WithTenant(context.Background(), &tenancy.Tenant{ID: tid, Slug: "ptown"})
	rec = runReq(tenantCtx, `{}`)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthed status = %d, want 401", rec.Code)
	}

	// 403 for non-admin customer.
	custCtx := auth.WithIdentity(tenantCtx, &auth.Identity{
		IdentityID:   uuid.New(),
		MembershipID: uuid.New(),
		TenantID:     tid,
		Role:         "user",
	})
	rec = runReq(custCtx, `{}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("customer status = %d, want 403", rec.Code)
	}

	// 403 with field="waitlists" when waitlists feature is disabled.
	disabledCtx := tenancy.WithTenant(context.Background(), &tenancy.Tenant{
		ID:   tid,
		Slug: "ptown",
		Features: &tenancy.Features{
			Chart:     true,
			TownSheet: true,
			Messaging: true,
			Permits:   true,
			Waitlists: false,
		},
	})
	disabledCtx = auth.WithIdentity(disabledCtx, &auth.Identity{
		IdentityID:   uuid.New(),
		MembershipID: uuid.New(),
		TenantID:     tid,
		Role:         "admin",
	})
	rec = runReq(disabledCtx, `{}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("disabled waitlists status = %d, want 403", rec.Code)
	}
	var errBody ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil {
		t.Fatalf("decode disabled waitlists error: %v", err)
	}
	if errBody.Field == nil || *errBody.Field != "waitlists" {
		t.Fatalf("disabled waitlists field = %v, want waitlists", errBody.Field)
	}

	// 400 validation errors for bad filters, criteria, columns, and selectedIds.
	adminCtx := auth.WithIdentity(tenantCtx, &auth.Identity{
		IdentityID:   uuid.New(),
		MembershipID: uuid.New(),
		TenantID:     tid,
		Role:         "admin",
	})

	cases := []struct {
		name  string
		body  string
		field string
	}{
		{"unknown view", `{"filters":{"view":"unknown_view"}}`, "filters.view"},
		{"unknown sortBy", `{"filters":{"sortBy":"bogus"}}`, "filters.sortBy"},
		{"invalid sortDir", `{"filters":{"sortDir":"sideways"}}`, "filters.sortDir"},
		{"q too long", fmt.Sprintf(`{"filters":{"q":%q}}`, strings.Repeat("a", 501)), "filters.q"},
		{"bad queue uuid", `{"filters":{"criteria":{"queue":"not-a-uuid"}}}`, "filters.criteria.queue"},
		{"nil queue uuid", fmt.Sprintf(`{"filters":{"criteria":{"queue":%q}}}`, uuid.Nil.String()), "filters.criteria.queue"},
		{"non-string queue", `{"filters":{"criteria":{"queue":123}}}`, "filters.criteria.queue"},
		{"bad mooringFieldId uuid", `{"filters":{"criteria":{"mooringFieldId":"bad"}}}`, "filters.criteria.mooringFieldId"},
		{"nil mooringFieldId uuid", fmt.Sprintf(`{"filters":{"criteria":{"mooringFieldId":%q}}}`, uuid.Nil.String()), "filters.criteria.mooringFieldId"},
		{"non-string mooringFieldId", `{"filters":{"criteria":{"mooringFieldId":true}}}`, "filters.criteria.mooringFieldId"},
		{"bad publicVisibility", `{"filters":{"criteria":{"publicVisibility":"secret"}}}`, "filters.criteria.publicVisibility"},
		{"non-string publicVisibility", `{"filters":{"criteria":{"publicVisibility":42}}}`, "filters.criteria.publicVisibility"},
		{"unknown criteria key", `{"filters":{"criteria":{"extra":"val"}}}`, "filters.criteria.extra"},
		{"unknown column", `{"columns":["rank","notAColumn"]}`, "columns"},
		{"duplicate column", `{"columns":["rank","rank"]}`, "columns"},
		{"blank column", `{"columns":[""]}`, "columns"},
		{"nil selectedId", fmt.Sprintf(`{"selectedIds":[%q]}`, uuid.Nil.String()), "selectedIds"},
	}

	for _, tc := range cases {
		rec := runReq(adminCtx, tc.body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400 (body=%s)", tc.name, rec.Code, rec.Body.String())
		}
		var out ErrorResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s decode error body: %v", tc.name, err)
		}
		if out.Field == nil || *out.Field != tc.field {
			t.Fatalf("%s error field = %v, want %q (body=%s)", tc.name, out.Field, tc.field, rec.Body.String())
		}
	}

	// Verify helper edge cases for nil/empty criteria and cell formatters.
	parsed, err := parseWaitlistExportFilters(&csv.Filter{
		Criteria: map[string]any{
			"queue":            nil,
			"mooringFieldId":   "",
			"publicVisibility": nil,
		},
	})
	if err != nil {
		t.Fatalf("nil/empty criteria returned unexpected error: %v", err)
	}
	if parsed.view != "all" || parsed.sortBy != "rank" || parsed.sortDir != "asc" {
		t.Fatalf("default parsed filter = %+v, want all/rank/asc", parsed)
	}

	if got := formatWaitlistExportApplicant(gen.ExportWaitlistDirectoryRow{ReferenceStr: "2026-0099"}); got != "2026-0099" {
		t.Fatalf("applicant ref fallback = %q, want 2026-0099", got)
	}
	if got := formatWaitlistExportVessel(gen.ExportWaitlistDirectoryRow{HasVesselLengthFt: true, VesselLengthFt: 18}); got != "Vessel (18 ft)" {
		t.Fatalf("vessel length-only = %q, want Vessel (18 ft)", got)
	}
	if got := formatWaitlistExportVessel(gen.ExportWaitlistDirectoryRow{VesselName: "Dinghy"}); got != "Dinghy" {
		t.Fatalf("vessel name-only = %q, want Dinghy", got)
	}
	if got := formatWaitlistExportPublicVisibility([]byte(`not-json`)); got != "Suppressed" {
		t.Fatalf("malformed public details = %q, want Suppressed", got)
	}
}

func TestExportWaitlistDirectoryE2E(t *testing.T) {
	addr, superDSN, server, store, ptownID, glouID := setupTablePrefsEnv(t)
	server.apps = applications.NewService(
		store,
		auth.LogMailer{},
		func(slug string) string { return "http://harbor.app/" + slug },
		billing.NewService(store),
	)
	ctx := context.Background()

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	// Seed a third tenant with waitlists feature disabled.
	var nowlID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO tenants (slug, name, features)
		VALUES ('nowl', 'No Waitlists Town', '{"chart":true,"townSheet":true,"messaging":true,"permits":true,"waitlists":false}'::jsonb)
		RETURNING id`,
	).Scan(&nowlID); err != nil {
		t.Fatal(err)
	}

	// Seed town admins, customer, foreign admin, disabled-waitlists admin, and platform superuser without town record.
	adminID := seedIdentityWithPassword(t, superPool, "wlexp-admin@ptown.test", "Dana Reyes", false)
	custID := seedIdentityWithPassword(t, superPool, "wlexp-cust@ptown.test", "Sam Resident", false)
	glouAdminID := seedIdentityWithPassword(t, superPool, "wlexp-admin@glou.test", "Glou Admin", false)
	nowlAdminID := seedIdentityWithPassword(t, superPool, "wlexp-admin@nowl.test", "NoWL Admin", false)
	_ = seedIdentityWithPassword(t, superPool, "wlexp-super@harbor.app", "Platform Super", true)

	if _, err := superPool.Exec(ctx, `
		INSERT INTO users (tenant_id, identity_id, role, status)
		VALUES
		  ($1, $2, 'admin', 'active'),
		  ($1, $3, 'user', 'active'),
		  ($4, $5, 'admin', 'active'),
		  ($6, $7, 'admin', 'active')`,
		ptownID, adminID, custID, glouID, glouAdminID, nowlID, nowlAdminID,
	); err != nil {
		t.Fatal(err)
	}

	if _, err := superPool.Exec(ctx,
		`INSERT INTO public_waitlist_settings (tenant_id, enabled) VALUES ($1, true)`,
		ptownID,
	); err != nil {
		t.Fatal(err)
	}

	var glID, glouGLID uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code, description) VALUES ($1, '4100', 'Waitlist') RETURNING id`, ptownID).Scan(&glID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code, description) VALUES ($1, '4100', 'Waitlist') RETURNING id`, glouID).Scan(&glouGLID); err != nil {
		t.Fatal(err)
	}

	insertPermitType := func(tid, gl uuid.UUID, name, slug, mode string) uuid.UUID {
		var ptID uuid.UUID
		if err := superPool.QueryRow(ctx, `
			INSERT INTO permit_types (tenant_id, gl_code_id, name, slug, price_cents, spatial_mode, waitlist_mode, active)
			VALUES ($1, $2, $3, $4, 2500, 'mooring', $5, true) RETURNING id`,
			tid, gl, name, slug, mode,
		).Scan(&ptID); err != nil {
			t.Fatal(err)
		}
		return ptID
	}

	ptMooring := insertPermitType(ptownID, glID, "Mooring Waitlist", "mooring-wl", "always")
	ptKayak := insertPermitType(ptownID, glID, "Kayak Waitlist", "kayak-wl", "always")
	ptEmpty := insertPermitType(ptownID, glID, "Empty Open Waitlist", "empty-wl", "always")
	ptClosed := insertPermitType(ptownID, glID, "Closed Queue Holdover", "closed-wl", "none")
	ptGlou := insertPermitType(glouID, glouGLID, "Secret Glou Waitlist", "glou-wl", "always")

	// Vessel type, offered mooring, mooring fields for per-field waitlists, and inventory unit.
	var vtID uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO vessel_types (tenant_id, name, slug) VALUES ($1, 'Powerboat', 'power') RETURNING id`, ptownID).Scan(&vtID); err != nil {
		t.Fatal(err)
	}
	var offeredMooringID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO moorings (tenant_id, label, geom, status) VALUES ($1, 'M-084', ST_SetSRID(ST_MakePoint(-70.184, 42.048), 4326), 'applied_for') RETURNING id`,
		ptownID,
	).Scan(&offeredMooringID); err != nil {
		t.Fatal(err)
	}
	var mfNorthID, mfSouthID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO mooring_fields (tenant_id, name, geom, waitlist_open)
		VALUES ($1, 'North Field', ST_GeomFromText('POLYGON((-70.19 42.05,-70.18 42.05,-70.18 42.06,-70.19 42.06,-70.19 42.05))', 4326), true)
		RETURNING id`, ptownID,
	).Scan(&mfNorthID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO mooring_fields (tenant_id, name, geom, waitlist_open)
		VALUES ($1, 'South Field', ST_GeomFromText('POLYGON((-70.17 42.05,-70.16 42.05,-70.16 42.06,-70.17 42.06,-70.17 42.05))', 4326), true)
		RETURNING id`, ptownID,
	).Scan(&mfSouthID); err != nil {
		t.Fatal(err)
	}

	invRootID := uuid.New()
	invUnitID := uuid.New()
	if _, err := superPool.Exec(ctx, `
		INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name, code, slug, active, capacity)
		VALUES
		  ($1, $2, NULL, $1, ARRAY[$1]::uuid[], 'group', 'Racks', '', 'racks', true, 1),
		  ($3, $2, $1, $1, ARRAY[$1, $3]::uuid[], 'unit', 'Slip R-01', 'R-01', '', true, 1)`,
		invRootID, ptownID, invUnitID,
	); err != nil {
		t.Fatal(err)
	}

	seedApplicant := func(tid uuid.UUID, email, name string) (uuid.UUID, uuid.UUID) {
		ident := seedIdentityWithPassword(t, superPool, email, name, false)
		var mem uuid.UUID
		if err := superPool.QueryRow(ctx,
			`INSERT INTO users (tenant_id, identity_id, role, status) VALUES ($1, $2, 'user', 'active') RETURNING id`,
			tid, ident,
		).Scan(&mem); err != nil {
			t.Fatal(err)
		}
		return ident, mem
	}

	seedEmaillessApplicant := func(tid uuid.UUID, name string) (uuid.UUID, uuid.UUID) {
		var ident uuid.UUID
		if err := superPool.QueryRow(ctx,
			`INSERT INTO identities (display_name, status) VALUES ($1, 'active') RETURNING id`,
			name,
		).Scan(&ident); err != nil {
			t.Fatal(err)
		}
		var mem uuid.UUID
		if err := superPool.QueryRow(ctx,
			`INSERT INTO users (tenant_id, identity_id, role, status) VALUES ($1, $2, 'user', 'active') RETURNING id`,
			tid, ident,
		).Scan(&mem); err != nil {
			t.Fatal(err)
		}
		return ident, mem
	}

	insertVessel := func(ident uuid.UUID, name string, loa float64) uuid.UUID {
		var vid uuid.UUID
		if err := superPool.QueryRow(ctx, `
			INSERT INTO vessels (origin_tenant_id, identity_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
			VALUES ($1, $2, $3, 'Powerboat', 'power', $4, $5) RETURNING id`,
			ptownID, ident, vtID, name, loa,
		).Scan(&vid); err != nil {
			t.Fatal(err)
		}
		return vid
	}

	appSeq := 200
	insertWLApp := func(
		tid, memberID, ptID uuid.UUID,
		kind, status, waitlistedSQL, pubJSON string,
		rejectedOffers int,
		vesselID, offeredMID, invUID, fieldID *uuid.UUID,
		inlineVesselName string,
	) uuid.UUID {
		appSeq++
		var aid uuid.UUID
		if err := superPool.QueryRow(ctx, fmt.Sprintf(`
			INSERT INTO permit_applications (
				tenant_id, user_id, permit_type_id, application_number, kind, status,
				waitlisted_at, updated_at, public_waitlist_details, rejected_mooring_offers,
				vessel_id, vessel_name, offered_mooring_id, inventory_unit_id, mooring_field_id
			)
			VALUES ($1, $2, $3, $4, $5, $6, %s, now(), $7::jsonb, $8, $9, $10, $11, $12, $13) RETURNING id`, waitlistedSQL),
			tid, memberID, ptID, appSeq, kind, status, pubJSON, rejectedOffers, vesselID, inlineVesselName, offeredMID, invUID, fieldID,
		).Scan(&aid); err != nil {
			t.Fatal(err)
		}
		return aid
	}

	// Seed 30 unscoped entries on ptMooring (>25 rows).
	// #1: Offered Maria Costa with Blue Heron, M-084, plus a real charge row and recent updated_at.
	idMaria, memMaria := seedApplicant(ptownID, "maria-exp@ptown.test", "Maria Costa")
	vHeron := insertVessel(idMaria, "Blue Heron", 23.5)
	appOffered1 := insertWLApp(ptownID, memMaria, ptMooring, "point", "offered", "'2026-01-01T10:00:00Z'", `{"suppressed":false,"redactedFields":[]}`, 0, &vHeron, &offeredMooringID, nil, nil, "")

	// Insert a real paid charge linked to appOffered1 to prove thisSeason never infers seasonal renewal from charges or updated_at.
	var invID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO invoices (tenant_id, invoice_number, holder_user_id, status)
		VALUES ($1, 8801, $2, 'paid') RETURNING id`,
		ptownID, memMaria,
	).Scan(&invID); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO charges (tenant_id, holder_user_id, kind, application_id, invoice_id, description, amount_cents, gl_code, status)
		VALUES ($1, $2, 'waitlist_fee', $3, $4, 'Annual waitlist fee', 2500, '4100', 'paid')`,
		ptownID, memMaria, appOffered1, invID,
	); err != nil {
		t.Fatal(err)
	}

	// #2: Kept-place declined applicant Bob Mariner with redacted vesselName.
	idBob, memBob := seedApplicant(ptownID, "bob-exp@ptown.test", "Bob Mariner")
	vGull := insertVessel(idBob, "Sea Gull", 21.0)
	appKept2 := insertWLApp(ptownID, memBob, ptMooring, "point", "waitlisted", "'2026-01-02T10:00:00Z'", `{"suppressed":false,"redactedFields":["vesselName"]}`, 1, &vGull, nil, nil, nil, "")

	// #3 & #4: Exact waitlisted_at timestamp tie (both rank #3 of 30; next entry ranks #5 of 30).
	_, memTieA := seedApplicant(ptownID, "tie-a-exp@ptown.test", "Tie Alpha")
	_, memTieB := seedApplicant(ptownID, "tie-b-exp@ptown.test", "Tie Bravo")
	appTieA := insertWLApp(ptownID, memTieA, ptMooring, "point", "waitlisted", "'2026-01-03T10:00:00Z'", `{"suppressed":false,"redactedFields":[]}`, 0, nil, nil, nil, nil, "")
	appTieB := insertWLApp(ptownID, memTieB, ptMooring, "point", "waitlisted", "'2026-01-03T10:00:00Z'", `{"suppressed":false,"redactedFields":[]}`, 0, nil, nil, nil, nil, "")

	// #5: Escaped % applicant name ("100% Runner").
	_, memPct := seedApplicant(ptownID, "pct-exp@ptown.test", "100% Runner")
	appPct5 := insertWLApp(ptownID, memPct, ptMooring, "point", "waitlisted", "'2026-01-05T10:00:00Z'", `{"suppressed":false,"redactedFields":[]}`, 0, nil, nil, nil, nil, "")

	// #6: Formula injection applicant (=CMD) and vessel (+1+1) with 0.0 ft application LOA.
	idForm1, memForm1 := seedApplicant(ptownID, "form1-exp@ptown.test", "=CMD|' /C calc'!A0")
	vPlus := insertVessel(idForm1, "+1+1", 19.0)
	appForm1 := insertWLApp(ptownID, memForm1, ptMooring, "point", "waitlisted", "'2026-01-06T10:00:00Z'", `{"suppressed":false,"redactedFields":[]}`, 0, &vPlus, nil, nil, nil, "")
	if _, err := superPool.Exec(ctx, `UPDATE permit_applications SET vessel_loa_ft = 0 WHERE id = $1`, appForm1); err != nil {
		t.Fatal(err)
	}

	// #7: Formula injection applicant (-SUM) and inline vessel name (@HYPERLINK) without length.
	_, memForm2 := seedApplicant(ptownID, "form2-exp@ptown.test", "-SUM(A1:A2)")
	_ = insertWLApp(ptownID, memForm2, ptMooring, "point", "waitlisted", "'2026-01-07T10:00:00Z'", `{"suppressed":false,"redactedFields":[]}`, 0, nil, nil, nil, nil, `@HYPERLINK("http://evil")`)

	// #8: Email-less applicant.
	_, memNoEmail := seedEmaillessApplicant(ptownID, "Phone Only Applicant")
	_ = insertWLApp(ptownID, memNoEmail, ptMooring, "point", "waitlisted", "'2026-01-08T10:00:00Z'", `{"suppressed":false,"redactedFields":[]}`, 0, nil, nil, nil, nil, "")

	// #9: Blank display name -> applicant_name falls back to email (must not repeat email).
	_, memEmailOnly := seedApplicant(ptownID, "onlyemail-exp@ptown.test", "")
	_ = insertWLApp(ptownID, memEmailOnly, ptMooring, "point", "waitlisted", "'2026-01-09T10:00:00Z'", `{"suppressed":false,"redactedFields":[]}`, 0, nil, nil, nil, nil, "")

	// #10..#29: Include a second offered entry at #17 and save #19 for selectedIds testing.
	var appOffered17, appRank19 uuid.UUID
	for i := 10; i <= 29; i++ {
		status := "waitlisted"
		name := fmt.Sprintf("Waiter %02d", i)
		if i == 17 {
			status = "offered"
			name = "Mid Queue Offered"
		}
		_, m := seedApplicant(ptownID, fmt.Sprintf("waiter-exp-%02d@ptown.test", i), name)
		aid := insertWLApp(ptownID, m, ptMooring, "point", status, fmt.Sprintf("'2026-01-%02dT10:00:00Z'", i), `{"suppressed":false,"redactedFields":[]}`, 0, nil, nil, nil, nil, "")
		if i == 17 {
			appOffered17 = aid
		}
		if i == 19 {
			appRank19 = aid
		}
	}

	// #30: Historical NULL waitlisted_at sorts last at #30 of 30 with blank Waiting since.
	_, memNull := seedApplicant(ptownID, "null-ts-exp@ptown.test", "Historical Null")
	_ = insertWLApp(ptownID, memNull, ptMooring, "point", "waitlisted", "NULL", `{"suppressed":false,"redactedFields":[]}`, 0, nil, nil, nil, nil, "")

	// Per-mooring-field waitlists on ptMooring: North Field (3 entries) and South Field (2 entries).
	var appNorth2 uuid.UUID
	for i := 1; i <= 3; i++ {
		_, m := seedApplicant(ptownID, fmt.Sprintf("north-%d@ptown.test", i), fmt.Sprintf("North Fielder %d", i))
		aid := insertWLApp(ptownID, m, ptMooring, "field_waitlist", "waitlisted", fmt.Sprintf("'2026-02-0%dT10:00:00Z'", i), `{"suppressed":false,"redactedFields":[]}`, 0, nil, nil, nil, &mfNorthID, "")
		if i == 2 {
			appNorth2 = aid
		}
	}
	for i := 1; i <= 2; i++ {
		_, m := seedApplicant(ptownID, fmt.Sprintf("south-%d@ptown.test", i), fmt.Sprintf("South Fielder %d", i))
		_ = insertWLApp(ptownID, m, ptMooring, "field_waitlist", "waitlisted", fmt.Sprintf("'2026-02-1%dT10:00:00Z'", i), `{"suppressed":false,"redactedFields":[]}`, 0, nil, nil, nil, &mfSouthID, "")
	}

	// ptKayak (1 suppressed entry with inventory unit R-01).
	_, memKayak := seedApplicant(ptownID, "kayak-exp@ptown.test", "Kayak Suppressed")
	_ = insertWLApp(ptownID, memKayak, ptKayak, "point", "waitlisted", "'2026-03-01T10:00:00Z'", `{"suppressed":true,"redactedFields":[]}`, 0, nil, nil, &invUnitID, nil, "")

	// ptClosed (1 holdover entry).
	_, memClosed := seedApplicant(ptownID, "closed-exp@ptown.test", "Closed Holdover")
	_ = insertWLApp(ptownID, memClosed, ptClosed, "point", "waitlisted", "'2026-03-02T10:00:00Z'", `{"suppressed":false,"redactedFields":[]}`, 0, nil, nil, nil, nil, "")

	// Non-waitlist application in ptown (status = under_review): must never export, even in selectedIds.
	_, memReview := seedApplicant(ptownID, "review-exp@ptown.test", "In Review Not Waitlisted")
	appInReview := insertWLApp(ptownID, memReview, ptMooring, "point", "under_review", "NULL", `{"suppressed":false,"redactedFields":[]}`, 0, nil, nil, nil, nil, "")

	// Foreign Gloucester waitlist entry: must never leak to Provincetown.
	_, memGlou := seedApplicant(glouID, "secret-exp@glou.test", "Glou Secret")
	appGlou := insertWLApp(glouID, memGlou, ptGlou, "point", "waitlisted", "'2026-01-01T00:00:00Z'", `{"suppressed":false,"redactedFields":[]}`, 0, nil, nil, nil, nil, "")

	admin := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, admin, "wlexp-admin@ptown.test")

	postExport := func(c *prefTestClient, body any) (*http.Response, []byte) {
		t.Helper()
		resp := c.do(http.MethodPost, "/api/v1/admin/waitlist/directory/export", body)
		raw, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			t.Fatalf("read export response: %v", err)
		}
		return resp, raw
	}

	parseExportCSV := func(raw []byte) [][]string {
		t.Helper()
		if !bytes.HasPrefix(raw, csv.BOM) {
			t.Fatalf("export missing UTF-8 BOM prefix; first bytes = %x", raw[:min(len(raw), 6)])
		}
		trimmed := bytes.TrimPrefix(raw, csv.BOM)
		if !bytes.Contains(trimmed, []byte("\r\n")) {
			t.Fatalf("export missing CRLF line endings")
		}
		for i := 0; i < len(trimmed); i++ {
			if trimmed[i] == '\n' && (i == 0 || trimmed[i-1] != '\r') {
				t.Fatalf("export contains bare LF at byte %d", i)
			}
		}
		r := stdcsv.NewReader(bytes.NewReader(trimmed))
		r.FieldsPerRecord = -1
		rows, err := r.ReadAll()
		if err != nil {
			t.Fatalf("parse CSV: %v\nraw:\n%s", err, string(trimmed))
		}
		return rows
	}

	getDirAll := func(qs string) []WaitlistDirectoryItem {
		t.Helper()
		var all []WaitlistDirectoryItem
		for page := 1; ; page++ {
			sep := "?"
			if strings.Contains(qs, "?") {
				sep = "&"
			}
			resp := admin.do(http.MethodGet, fmt.Sprintf("/api/v1/admin/waitlist/directory%s%spage=%d&pageSize=25", qs, sep, page), nil)
			var pg WaitlistDirectoryPage
			if resp.StatusCode != http.StatusOK {
				resp.Body.Close()
				t.Fatalf("GET waitlist directory %q page %d status = %d", qs, page, resp.StatusCode)
			}
			if err := json.NewDecoder(resp.Body).Decode(&pg); err != nil {
				resp.Body.Close()
				t.Fatalf("decode waitlist directory %q: %v", qs, err)
			}
			resp.Body.Close()
			all = append(all, pg.Items...)
			if len(all) >= pg.Meta.Total || len(pg.Items) == 0 {
				break
			}
		}
		return all
	}

	// 1. Full unbounded export (>25 rows = 37 ptown rows) matches GET /admin/waitlist/directory 100%.
	resp, raw := postExport(admin, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("full export status = %d, want 200 (body=%s)", resp.StatusCode, string(raw))
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want text/csv; charset=utf-8", ct)
	}
	if cd := resp.Header.Get("Content-Disposition"); !strings.Contains(cd, "attachment") || !strings.Contains(cd, "ptown-waitlists.csv") {
		t.Fatalf("Content-Disposition = %q, want attachment ptown-waitlists.csv", cd)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "private, no-store" {
		t.Fatalf("Cache-Control = %q, want private, no-store", cc)
	}
	if xcto := resp.Header.Get("X-Content-Type-Options"); xcto != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", xcto)
	}

	records := parseExportCSV(raw)
	wantHeaders := []string{
		"Rank", "Applicant", "Queue", "Status", "Vessel",
		"Location", "Waiting since", "Public waitlist",
		"Rate class", "This season", "Offer history",
	}
	if len(records) != 38 {
		t.Fatalf("full export row count = %d (incl header), want 38 (1 header + 37 rows)", len(records))
	}
	for i, h := range wantHeaders {
		if records[0][i] != h {
			t.Fatalf("header[%d] = %q, want %q", i, records[0][i], h)
		}
	}

	dirItems := getDirAll("")
	if len(dirItems) != 37 {
		t.Fatalf("GET directory total items = %d, want 37", len(dirItems))
	}

	// Verify 100% order and rank parity between GET /admin/waitlist/directory and CSV export,
	// plus strictly blank schema-pending columns on every row.
	rowByApplicantSubstr := map[string][]string{}
	for idx, item := range dirItems {
		row := records[idx+1]
		wantRank := fmt.Sprintf("#%d of %d", item.Position, item.QueueSize)
		if item.RejectedOffers > 0 {
			wantRank += " (Kept place)"
		}
		if row[0] != wantRank {
			t.Fatalf("row %d (%s) rank = %q, want %q", idx, item.ApplicantName, row[0], wantRank)
		}
		if row[2] != item.PermitTypeName {
			t.Fatalf("row %d queue = %q, want %q", idx, row[2], item.PermitTypeName)
		}
		wantStatus := "Waitlisted"
		if item.Status == WaitlistDirectoryItemStatusOffered {
			wantStatus = "Offered"
		}
		if row[3] != wantStatus {
			t.Fatalf("row %d status = %q, want %q", idx, row[3], wantStatus)
		}
		// Never infer rateClass, thisSeason, or offerHistory from updated_at or charges.
		if row[8] != "" || row[9] != "" || row[10] != "" {
			t.Fatalf("row %d schema-pending cols not blank: rateClass=%q thisSeason=%q offerHistory=%q", idx, row[8], row[9], row[10])
		}
		rowByApplicantSubstr[item.ApplicantName] = row
	}

	// Ensure non-waitlist and foreign entries never appear in full export.
	rawText := string(raw)
	if strings.Contains(rawText, "In Review Not Waitlisted") || strings.Contains(rawText, "Glou Secret") || strings.Contains(rawText, "secret-exp@glou.test") {
		t.Fatalf("full export leaked non-waitlist or foreign records")
	}

	// Spot-check cell formatting across special cases.
	mariaRow := rowByApplicantSubstr["Maria Costa"]
	if mariaRow == nil {
		t.Fatalf("missing Maria Costa row")
	}
	if mariaRow[0] != "#1 of 30" || !strings.HasPrefix(mariaRow[1], "Maria Costa · maria-exp@ptown.test · ") ||
		mariaRow[3] != "Offered" || mariaRow[4] != "Blue Heron (Powerboat · 23.5 ft)" ||
		mariaRow[5] != "M-084 (Offered spot)" || mariaRow[6] != "Jan 1, 2026" ||
		mariaRow[7] != "Publicly visible" || mariaRow[8] != "" || mariaRow[9] != "" || mariaRow[10] != "" {
		t.Fatalf("Maria Costa row mismatch: %#v", mariaRow)
	}

	bobRow := rowByApplicantSubstr["Bob Mariner"]
	if bobRow == nil || bobRow[0] != "#2 of 30 (Kept place)" || bobRow[4] != "Sea Gull (Powerboat · 21 ft)" || bobRow[7] != "Redacted (vesselName)" {
		t.Fatalf("Bob Mariner row mismatch: %#v", bobRow)
	}

	if rowByApplicantSubstr["Tie Alpha"][0] != "#3 of 30" || rowByApplicantSubstr["Tie Bravo"][0] != "#3 of 30" || rowByApplicantSubstr["100% Runner"][0] != "#5 of 30" {
		t.Fatalf("tie/post-tie ranks mismatch: tieA=%q tieB=%q pct=%q",
			rowByApplicantSubstr["Tie Alpha"][0], rowByApplicantSubstr["Tie Bravo"][0], rowByApplicantSubstr["100% Runner"][0])
	}

	// Formula neutralization (=, +, -, @) and 0 ft distinct from blank.
	form1Row := rowByApplicantSubstr["=CMD|' /C calc'!A0"]
	if form1Row == nil || !strings.HasPrefix(form1Row[1], "'=CMD|' /C calc'!A0 · form1-exp@ptown.test · ") || form1Row[4] != "'+1+1 (Powerboat · 0 ft)" {
		t.Fatalf("formula row 1 mismatch: %#v", form1Row)
	}
	form2Row := rowByApplicantSubstr["-SUM(A1:A2)"]
	if form2Row == nil || !strings.HasPrefix(form2Row[1], "'-SUM(A1:A2) · form2-exp@ptown.test · ") || form2Row[4] != `'@HYPERLINK("http://evil")` {
		t.Fatalf("formula row 2 mismatch: %#v", form2Row)
	}

	// Email-less applicant and name-equals-email applicant.
	noEmailRow := rowByApplicantSubstr["Phone Only Applicant"]
	if noEmailRow == nil || !strings.HasPrefix(noEmailRow[1], "Phone Only Applicant · ") || strings.Count(noEmailRow[1], " · ") != 1 {
		t.Fatalf("email-less applicant row mismatch: %#v", noEmailRow)
	}
	emailOnlyRow := rowByApplicantSubstr["onlyemail-exp@ptown.test"]
	if emailOnlyRow == nil || !strings.HasPrefix(emailOnlyRow[1], "onlyemail-exp@ptown.test · ") || strings.Count(emailOnlyRow[1], "onlyemail-exp@ptown.test") != 1 {
		t.Fatalf("email-only applicant row duplicated email: %#v", emailOnlyRow)
	}

	// Historical NULL waitlisted_at sorts at #30 of 30 with blank Waiting since.
	nullRow := rowByApplicantSubstr["Historical Null"]
	if nullRow == nil || nullRow[0] != "#30 of 30" || nullRow[6] != "" {
		t.Fatalf("historical null row mismatch: %#v", nullRow)
	}

	// Suppressed Kayak entry with inventory location R-01.
	kayakRow := rowByApplicantSubstr["Kayak Suppressed"]
	if kayakRow == nil || kayakRow[0] != "#1 of 1" || kayakRow[5] != "R-01" || kayakRow[7] != "Suppressed" {
		t.Fatalf("kayak row mismatch: %#v", kayakRow)
	}

	// 2. CRITICAL FULL-QUEUE FIFO RANK UNDER FILTERS:
	// 2a. Search q="100%" preserves rank #5 of 30 (NOT #1 of 1).
	resp, raw = postExport(admin, map[string]any{
		"filters": map[string]any{"q": "100%"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("q=100%% export status = %d", resp.StatusCode)
	}
	pctRows := parseExportCSV(raw)
	if len(pctRows) != 2 || pctRows[1][0] != "#5 of 30" || !strings.HasPrefix(pctRows[1][1], "100% Runner · ") {
		t.Fatalf("q=100%% export = %#v, want 1 row at #5 of 30", pctRows)
	}

	// 2b. Filter view="offered" preserves true full-queue ranks #1 of 30 and #17 of 30 (NOT #1 of 2 / #2 of 2).
	resp, raw = postExport(admin, map[string]any{
		"filters": map[string]any{"view": "offered"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("view=offered export status = %d", resp.StatusCode)
	}
	offeredRows := parseExportCSV(raw)
	offeredDir := getDirAll("?view=offered")
	if len(offeredRows) != 3 || len(offeredDir) != 2 {
		t.Fatalf("view=offered len export=%d dir=%d, want 2 rows", len(offeredRows)-1, len(offeredDir))
	}
	if offeredRows[1][0] != "#1 of 30" || offeredRows[2][0] != "#17 of 30" {
		t.Fatalf("view=offered ranks = [%q, %q], want [#1 of 30, #17 of 30]", offeredRows[1][0], offeredRows[2][0])
	}
	if offeredDir[0].Id != appOffered1 || offeredDir[1].Id != appOffered17 || offeredDir[1].Position != 17 || offeredDir[1].QueueSize != 30 {
		t.Fatalf("GET view=offered mismatch: %+v", offeredDir)
	}

	// 2c. Filter queue + view + publicVisibility="redacted" preserves #2 of 30 (Kept place).
	resp, raw = postExport(admin, map[string]any{
		"filters": map[string]any{
			"view": "waitlisted",
			"criteria": map[string]any{
				"queue":            ptMooring.String(),
				"publicVisibility": "redacted",
			},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("redacted filter export status = %d", resp.StatusCode)
	}
	redRows := parseExportCSV(raw)
	if len(redRows) != 2 || redRows[1][0] != "#2 of 30 (Kept place)" || redRows[1][7] != "Redacted (vesselName)" {
		t.Fatalf("redacted filter export = %#v, want Bob Mariner #2 of 30 (Kept place)", redRows)
	}

	// 2d. Filter mooringFieldId=mfNorth returns only North Field's independent FIFO partition (#1..#3 of 3).
	resp, raw = postExport(admin, map[string]any{
		"filters": map[string]any{
			"criteria": map[string]any{
				"queue":          ptMooring.String(),
				"mooringFieldId": mfNorthID.String(),
			},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("mooringFieldId export status = %d", resp.StatusCode)
	}
	northRows := parseExportCSV(raw)
	northDir := getDirAll(fmt.Sprintf("?queue=%s&mooringFieldId=%s", ptMooring, mfNorthID))
	if len(northRows) != 4 || len(northDir) != 3 {
		t.Fatalf("north field export len=%d dir=%d, want 3 rows", len(northRows)-1, len(northDir))
	}
	for i := 0; i < 3; i++ {
		wantRank := fmt.Sprintf("#%d of 3", i+1)
		if northRows[i+1][0] != wantRank || northRows[i+1][5] != "North Field" {
			t.Fatalf("north field row %d = %#v, want rank %q location North Field", i, northRows[i+1], wantRank)
		}
	}

	// 3. CRITICAL FULL-QUEUE FIFO RANK UNDER selectedIds (including tied rank, non-waitlist exclusion, foreign exclusion):
	resp, raw = postExport(admin, map[string]any{
		"selectedIds": []string{
			appTieA.String(),
			appTieB.String(),
			appPct5.String(),
			appRank19.String(),
			appNorth2.String(),
			appInReview.String(),
			appGlou.String(),
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("selectedIds export status = %d (body=%s)", resp.StatusCode, string(raw))
	}
	selRows := parseExportCSV(raw)
	if len(selRows) != 6 {
		t.Fatalf("selectedIds export rows = %d, want 6 (header + 5 valid ptown waitlisted rows); got %#v", len(selRows), selRows)
	}
	selRanks := map[string]string{}
	for _, r := range selRows[1:] {
		name := strings.Split(r[1], " · ")[0]
		selRanks[name] = r[0]
	}
	if selRanks["North Fielder 2"] != "#2 of 3" || selRanks["Tie Alpha"] != "#3 of 30" ||
		selRanks["Tie Bravo"] != "#3 of 30" || selRanks["100% Runner"] != "#5 of 30" ||
		selRanks["Waiter 19"] != "#19 of 30" {
		t.Fatalf("selectedIds preserved ranks mismatch: %+v", selRanks)
	}

	// selectedIds bypasses view="offered" filter while still honoring sortBy/sortDir.
	resp, raw = postExport(admin, map[string]any{
		"selectedIds": []string{appKept2.String(), appRank19.String()},
		"filters": map[string]any{
			"view":    "offered",
			"sortBy":  "applicant",
			"sortDir": "desc",
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("selectedIds + sort export status = %d", resp.StatusCode)
	}
	selSortRows := parseExportCSV(raw)
	if len(selSortRows) != 3 {
		t.Fatalf("selectedIds + sort len = %d, want 3", len(selSortRows))
	}
	if selSortRows[1][0] != "#19 of 30" || selSortRows[2][0] != "#2 of 30 (Kept place)" {
		t.Fatalf("selectedIds sorted applicant desc ranks = [%q, %q], want [#19 of 30, #2 of 30 (Kept place)]", selSortRows[1][0], selSortRows[2][0])
	}

	// 4. Custom columns subset & order, strictly blank placeholders, and unknown column 400.
	resp, raw = postExport(admin, map[string]any{
		"selectedIds": []string{appOffered1.String()},
		"columns":     []string{"applicant", "rank", "thisSeason", "rateClass", "offerHistory"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("custom columns export status = %d", resp.StatusCode)
	}
	colRows := parseExportCSV(raw)
	wantSubHeaders := []string{"Applicant", "Rank", "This season", "Rate class", "Offer history"}
	if len(colRows) != 2 || len(colRows[0]) != 5 {
		t.Fatalf("custom columns shape = %#v", colRows)
	}
	for i, h := range wantSubHeaders {
		if colRows[0][i] != h {
			t.Fatalf("custom header[%d] = %q, want %q", i, colRows[0][i], h)
		}
	}
	if colRows[1][1] != "#1 of 30" || colRows[1][2] != "" || colRows[1][3] != "" || colRows[1][4] != "" {
		t.Fatalf("custom row values = %#v, want #1 of 30 with blank placeholders", colRows[1])
	}

	resp, raw = postExport(admin, map[string]any{
		"columns": []string{"rank", "secretInternalCol"},
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown column status = %d, want 400", resp.StatusCode)
	}
	var colErr ErrorResponse
	if err := json.Unmarshal(raw, &colErr); err != nil {
		t.Fatalf("decode unknown column error: %v", err)
	}
	if colErr.Field == nil || *colErr.Field != "columns" {
		t.Fatalf("unknown column error field = %v, want columns", colErr.Field)
	}

	// 5. Sort waitingSince DESC keeps NULL waitlisted_at last (NULLS LAST).
	resp, raw = postExport(admin, map[string]any{
		"filters": map[string]any{
			"sortBy":  "waitingSince",
			"sortDir": "desc",
			"criteria": map[string]any{
				"queue": ptMooring.String(),
			},
		},
		"columns": []string{"rank", "applicant", "waitingSince"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("waitingSince desc export status = %d", resp.StatusCode)
	}
	wsRows := parseExportCSV(raw)
	lastRow := wsRows[len(wsRows)-1]
	if lastRow[0] != "#30 of 30" || !strings.HasPrefix(lastRow[1], "Historical Null · ") || lastRow[2] != "" {
		t.Fatalf("waitingSince desc last row = %#v, want Historical Null #30 of 30 last", lastRow)
	}

	// 6. Empty queue returns valid 200 CSV with BOM and header row only.
	resp, raw = postExport(admin, map[string]any{
		"filters": map[string]any{
			"criteria": map[string]any{"queue": ptEmpty.String()},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("empty queue export status = %d", resp.StatusCode)
	}
	emptyRows := parseExportCSV(raw)
	if len(emptyRows) != 1 {
		t.Fatalf("empty queue export rows = %d, want 1 (header only)", len(emptyRows))
	}

	// 7. Auth, superuser, waitlists-disabled feature gate, foreign tenant isolation, and public endpoint privacy.
	anon := newPrefTestClient(t, addr, "ptown")
	anon.ensureCSRF()
	resp, _ = postExport(anon, map[string]any{})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous export status = %d, want 401", resp.StatusCode)
	}

	cust := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, cust, "wlexp-cust@ptown.test")
	resp, _ = postExport(cust, map[string]any{})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("customer export status = %d, want 403", resp.StatusCode)
	}

	// Platform superuser inside ptown without a town users row can export cleanly.
	superClient := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, superClient, "wlexp-super@harbor.app")
	resp, raw = postExport(superClient, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("superuser export status = %d, want 200 (body=%s)", resp.StatusCode, string(raw))
	}
	if len(parseExportCSV(raw)) != 38 {
		t.Fatalf("superuser export rows = %d, want 38", len(parseExportCSV(raw)))
	}

	// Waitlists-disabled tenant returns 403 JSON with field="waitlists".
	nowlAdmin := newPrefTestClient(t, addr, "nowl")
	loginPrefClient(t, nowlAdmin, "wlexp-admin@nowl.test")
	resp, raw = postExport(nowlAdmin, map[string]any{})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("disabled waitlists tenant export status = %d, want 403 (body=%s)", resp.StatusCode, string(raw))
	}
	var disErr ErrorResponse
	if err := json.Unmarshal(raw, &disErr); err != nil {
		t.Fatalf("decode disabled waitlists error: %v", err)
	}
	if disErr.Field == nil || *disErr.Field != "waitlists" {
		t.Fatalf("disabled waitlists error field = %v, want waitlists", disErr.Field)
	}

	// Foreign town admin exports only Gloucester entries and zero Provincetown rows.
	glouAdmin := newPrefTestClient(t, addr, "glou")
	loginPrefClient(t, glouAdmin, "wlexp-admin@glou.test")
	resp, raw = postExport(glouAdmin, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("glou export status = %d, want 200", resp.StatusCode)
	}
	if cd := resp.Header.Get("Content-Disposition"); !strings.Contains(cd, "glou-waitlists.csv") {
		t.Fatalf("glou Content-Disposition = %q, want glou-waitlists.csv", cd)
	}
	glouRows := parseExportCSV(raw)
	if len(glouRows) != 2 || !strings.HasPrefix(glouRows[1][1], "Glou Secret · ") {
		t.Fatalf("glou export rows = %#v, want only Glou Secret", glouRows)
	}
	if strings.Contains(string(raw), "Maria Costa") || strings.Contains(string(raw), "maria-exp@ptown.test") {
		t.Fatalf("glou export leaked Provincetown data")
	}

	// Public /public/waitlists remains completely unaffected and PII-free.
	pubClient := newPrefTestClient(t, addr, "ptown")
	pubRes := pubClient.do(http.MethodGet, "/api/v1/public/waitlists", nil)
	if pubRes.StatusCode != http.StatusOK {
		pubRes.Body.Close()
		t.Fatalf("GET /public/waitlists status = %d, want 200", pubRes.StatusCode)
	}
	pubBytes, err := io.ReadAll(pubRes.Body)
	pubRes.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	pubStr := string(pubBytes)
	if strings.Contains(pubStr, "maria-exp@ptown.test") || strings.Contains(pubStr, appOffered1.String()) ||
		strings.Contains(pubStr, "Kayak Suppressed") || strings.Contains(pubStr, "Glou Secret") {
		t.Fatalf("public waitlists leaked private or suppressed data: %s", pubStr)
	}
}
