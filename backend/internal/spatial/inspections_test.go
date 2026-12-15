package spatial_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/config"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

type inspectionHarness struct {
	superPool *pgxpool.Pool
	store     *db.Store
	svc       *spatial.Service
	tidA      uuid.UUID
	tidB      uuid.UUID
	adminA    *auth.Identity
	superAdm  *auth.Identity
	holderA   *auth.Identity
	otherResA *auth.Identity
	adminB    *auth.Identity
	mooringA  uuid.UUID
	mooringB  uuid.UUID
	permitID  uuid.UUID
}

func setupInspectionHarness(t *testing.T) *inspectionHarness {
	t.Helper()
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("superpool: %v", err)
	}
	t.Cleanup(superPool.Close)

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatalf("apppool: %v", err)
	}
	t.Cleanup(appPool.Close)

	store := db.NewStore(appPool)
	svc := spatial.NewService(store)

	tidA, tidB := uuid.New(), uuid.New()
	if _, err := superPool.Exec(ctx, `
		INSERT INTO tenants (id, slug, name) VALUES
			($1, 'insptowna', 'Insp Town A'),
			($2, 'insptownb', 'Insp Town B')`, tidA, tidB); err != nil {
		t.Fatalf("insert tenants: %v", err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO harbor_settings (tenant_id, default_reserved_radius_m, ownership_visibility)
		VALUES ($1, 15, 'occupancy_only'), ($2, 15, 'occupancy_only')`, tidA, tidB); err != nil {
		t.Fatalf("insert harbor_settings: %v", err)
	}

	mkUser := func(tid uuid.UUID, email, name, role string, isPlat bool) (*auth.Identity, uuid.UUID) {
		identID, userID := uuid.New(), uuid.New()
		if _, err := superPool.Exec(ctx, `
			WITH i AS (
				INSERT INTO identities (id, display_name, is_platform_admin)
				VALUES ($1, $3, $4)
			)
			INSERT INTO identity_emails (identity_id, email, is_primary)
			VALUES ($1, $2, true)`, identID, email, name, isPlat); err != nil {
			t.Fatalf("insert identity %s: %v", email, err)
		}
		if _, err := superPool.Exec(ctx, `
			INSERT INTO users (id, tenant_id, identity_id, role, status)
			VALUES ($1, $2, $3, $4, 'active')`, userID, tid, identID, role); err != nil {
			t.Fatalf("insert user %s: %v", email, err)
		}
		return &auth.Identity{
			IdentityID:      identID,
			Email:           email,
			DisplayName:     name,
			EmailVerified:   true,
			IsPlatformAdmin: isPlat,
			TenantID:        tid,
			MembershipID:    userID,
			Role:            role,
		}, userID
	}

	adminA, _ := mkUser(tidA, "admin@towna.test", "Harbormaster A", "admin", false)
	holderA, holderUserA := mkUser(tidA, "holder@towna.test", "Holder A", "user", false)
	otherResA, _ := mkUser(tidA, "stranger@towna.test", "Stranger A", "user", false)
	adminB, _ := mkUser(tidB, "admin@townb.test", "Harbormaster B", "admin", false)

	superIdentID := uuid.New()
	if _, err := superPool.Exec(ctx, `
		WITH i AS (
			INSERT INTO identities (id, display_name, is_platform_admin)
			VALUES ($1, 'Super User', true)
		)
		INSERT INTO identity_emails (identity_id, email, is_primary)
		VALUES ($1, 'super@pk.test', true)`, superIdentID); err != nil {
		t.Fatalf("insert super identity: %v", err)
	}
	superAdm := &auth.Identity{
		IdentityID:      superIdentID,
		Email:           "super@pk.test",
		DisplayName:     "Super User",
		IsPlatformAdmin: true,
	}

	// Mooring field covering around (-70.18, 42.05) -> roughly 1100m x 1100m square.
	fieldPoly := `{"type":"Polygon","coordinates":[[[-70.185,42.045],[-70.175,42.045],[-70.175,42.055],[-70.185,42.055],[-70.185,42.045]]]}`
	if _, err := svc.CreateMooringField(ctx, tidA, "Main Field", fieldPoly, false); err != nil {
		t.Fatalf("CreateMooringField A: %v", err)
	}
	if _, err := svc.CreateMooringField(ctx, tidB, "Town B Field", fieldPoly, false); err != nil {
		t.Fatalf("CreateMooringField B: %v", err)
	}
	// Restricted area in the NE corner of Town A's field.
	restrictedPoly := `{"type":"Polygon","coordinates":[[[-70.177,42.053],[-70.1755,42.053],[-70.1755,42.0545],[-70.177,42.0545],[-70.177,42.053]]]}`
	if _, err := svc.CreateRestrictedArea(ctx, tidA, "Swim Channel", restrictedPoly); err != nil {
		t.Fatalf("CreateRestrictedArea A: %v", err)
	}

	rad := 15.0
	mA, err := svc.CreateMooring(ctx, tidA, `{"type":"Point","coordinates":[-70.180,42.050]}`, &rad, "assigned", &holderUserA, "A-1", spatial.MooringFieldsInput{})
	if err != nil {
		t.Fatalf("CreateMooring A: %v", err)
	}
	mB, err := svc.CreateMooring(ctx, tidB, `{"type":"Point","coordinates":[-70.180,42.050]}`, &rad, "available", nil, "B-1", spatial.MooringFieldsInput{})
	if err != nil {
		t.Fatalf("CreateMooring B: %v", err)
	}

	glID, ptID, permitID := uuid.New(), uuid.New(), uuid.New()
	if _, err := superPool.Exec(ctx, `INSERT INTO gl_codes (id, tenant_id, code, description) VALUES ($1, $2, '4000', 'Mooring fees')`, glID, tidA); err != nil {
		t.Fatalf("insert gl_code: %v", err)
	}
	if _, err := superPool.Exec(ctx, `INSERT INTO permit_types (id, tenant_id, slug, name, price_cents, gl_code_id) VALUES ($1, $2, 'mooring', 'Mooring Permit', 10000, $3)`, ptID, tidA, glID); err != nil {
		t.Fatalf("insert permit_type: %v", err)
	}
	if _, err := superPool.Exec(ctx, `INSERT INTO permits (id, tenant_id, permit_type_id, holder_user_id, mooring_id, status, permit_number) VALUES ($1, $2, $3, $4, $5, 'active', 'P-001')`, permitID, tidA, ptID, holderUserA, mA.ID); err != nil {
		t.Fatalf("insert permit: %v", err)
	}

	return &inspectionHarness{
		superPool: superPool,
		store:     store,
		svc:       svc,
		tidA:      tidA,
		tidB:      tidB,
		adminA:    adminA,
		superAdm:  superAdm,
		holderA:   holderA,
		otherResA: otherResA,
		adminB:    adminB,
		mooringA:  mA.ID,
		mooringB:  mB.ID,
		permitID:  permitID,
	}
}

func TestMooringInspectionRulesAndCorrection(t *testing.T) {
	ctx := context.Background()
	h := setupInspectionHarness(t)

	// Default rules before configuration.
	rules, err := h.svc.GetMooringRulesSettings(ctx, h.tidA)
	if err != nil {
		t.Fatalf("GetMooringRulesSettings: %v", err)
	}
	if rules.MooringInspectionIntervalMonths != 12 || rules.MooringOffPositionToleranceM != 10.0 {
		t.Fatalf("unexpected defaults: %+v", rules)
	}

	// Non-admin rejected; invalid interval/tolerance rejected.
	if _, err := h.svc.UpdateMooringRulesSettings(ctx, h.tidA, h.holderA, 6, 12.0); !errors.Is(err, spatial.ErrForbidden) {
		t.Fatalf("expected ErrForbidden, got %v", err)
	}
	if _, err := h.svc.UpdateMooringRulesSettings(ctx, h.tidA, h.adminA, 0, 12.0); !errors.Is(err, spatial.ErrInvalidMooring) {
		t.Fatalf("expected ErrInvalidMooring for zero interval, got %v", err)
	}
	if _, err := h.svc.UpdateMooringRulesSettings(ctx, h.tidA, h.adminA, 6, -1.0); !errors.Is(err, spatial.ErrInvalidMooring) {
		t.Fatalf("expected ErrInvalidMooring for negative tolerance, got %v", err)
	}

	updatedRules, err := h.svc.UpdateMooringRulesSettings(ctx, h.tidA, h.adminA, 6, 15.0)
	if err != nil {
		t.Fatalf("UpdateMooringRulesSettings: %v", err)
	}
	if updatedRules.MooringInspectionIntervalMonths != 6 || updatedRules.MooringOffPositionToleranceM != 15.0 {
		t.Fatalf("unexpected updated rules: %+v", updatedRules)
	}

	// Uninspected mooring is never shown as passed.
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	sum, err := h.svc.GetMooringInspectionSummary(ctx, h.tidA, h.mooringA, now)
	if err != nil {
		t.Fatalf("GetMooringInspectionSummary: %v", err)
	}
	if sum.Status != spatial.InspectionStatusUninspected || sum.Passed || sum.Compliant || !sum.Overdue || sum.Latest != nil {
		t.Fatalf("expected uninspected/overdue summary, got %+v", sum)
	}

	// Seed report documents: valid doc by admin, valid doc by holder, cross-tenant doc, stranger doc.
	docAdmin, docHolder, docTenantB, docStranger := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	if _, err := h.superPool.Exec(ctx, `
		INSERT INTO documents (id, identity_id, tenant_id, storage_key, original_filename, content_type, size_bytes) VALUES
			($1, $5, $9,  'docs/a.pdf', 'report-a.pdf', 'application/pdf', 1234),
			($2, $6, $9,  'docs/h.pdf', 'report-h.pdf', 'application/pdf', 1234),
			($3, $7, $10, 'docs/b.pdf', 'report-b.pdf', 'application/pdf', 1234),
			($4, $8, $9,  'docs/s.pdf', 'report-s.pdf', 'application/pdf', 1234)`,
		docAdmin, docHolder, docTenantB, docStranger,
		h.adminA.IdentityID, h.holderA.IdentityID, h.adminB.IdentityID, h.otherResA.IdentityID,
		h.tidA, h.tidB,
	); err != nil {
		t.Fatalf("insert docs: %v", err)
	}

	// Incomplete / invalid inspection inputs must fail and never appear as passed.
	badInputs := []struct {
		name string
		in   spatial.CreateInspectionInput
		want error
	}{
		{"zero_time", spatial.CreateInspectionInput{InspectorName: "Diver Pat", Result: "pass"}, spatial.ErrInvalidMooring},
		{"future_time", spatial.CreateInspectionInput{InspectedAt: time.Now().UTC().Add(24 * time.Hour), InspectorName: "Diver Pat", Result: "pass"}, spatial.ErrInvalidMooring},
		{"blank_inspector", spatial.CreateInspectionInput{InspectedAt: now, InspectorName: "  ", Result: "pass"}, spatial.ErrInvalidMooring},
		{"nul_inspector", spatial.CreateInspectionInput{InspectedAt: now, InspectorName: "\x00", Result: "pass"}, spatial.ErrInvalidMooring},
		{"nul_notes", spatial.CreateInspectionInput{InspectedAt: now, InspectorName: "Diver Pat", Result: "pass", Notes: "bad\x00note"}, spatial.ErrInvalidMooring},
		{"long_inspector", spatial.CreateInspectionInput{InspectedAt: now, InspectorName: strings.Repeat("x", 201), Result: "pass"}, spatial.ErrInvalidMooring},
		{"long_notes", spatial.CreateInspectionInput{InspectedAt: now, InspectorName: "Diver Pat", Result: "pass", Notes: strings.Repeat("n", 4001)}, spatial.ErrInvalidMooring},
		{"bad_result", spatial.CreateInspectionInput{InspectedAt: now, InspectorName: "Diver Pat", Result: "draft"}, spatial.ErrInvalidMooring},
		{"missing_doc", spatial.CreateInspectionInput{InspectedAt: now, InspectorName: "Diver Pat", Result: "pass", ReportDocumentID: ptrUUID(uuid.New())}, spatial.ErrBadReportDocument},
		{"other_tenant_doc", spatial.CreateInspectionInput{InspectedAt: now, InspectorName: "Diver Pat", Result: "pass", ReportDocumentID: &docTenantB}, spatial.ErrBadReportDocument},
		{"stranger_doc", spatial.CreateInspectionInput{InspectedAt: now, InspectorName: "Diver Pat", Result: "pass", ReportDocumentID: &docStranger}, spatial.ErrBadReportDocument},
	}
	for _, tc := range badInputs {
		if _, err := h.svc.CreateMooringInspection(ctx, h.tidA, h.mooringA, h.adminA, tc.in); !errors.Is(err, tc.want) {
			t.Fatalf("%s: expected error %v, got %v", tc.name, tc.want, err)
		}
	}
	if _, err := h.svc.CreateMooringInspection(ctx, h.tidA, h.mooringA, h.holderA, spatial.CreateInspectionInput{
		InspectedAt: now, InspectorName: "Diver Pat", Result: "pass",
	}); !errors.Is(err, spatial.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for resident, got %v", err)
	}

	// Record needs_work inspection with admin's report document.
	inspDate := time.Date(2026, 5, 10, 14, 0, 0, 0, time.UTC)
	first, err := h.svc.CreateMooringInspection(ctx, h.tidA, h.mooringA, h.adminA, spatial.CreateInspectionInput{
		InspectedAt:      inspDate,
		InspectorName:    "Diver Pat",
		Result:           spatial.InspectionResultNeedsWork,
		Notes:            "Pennant chafe observed",
		ReportDocumentID: &docAdmin,
	})
	if err != nil {
		t.Fatalf("CreateMooringInspection: %v", err)
	}
	sum, err = h.svc.GetMooringInspectionSummary(ctx, h.tidA, h.mooringA, now)
	if err != nil {
		t.Fatalf("summary after needs_work: %v", err)
	}
	if sum.Status != spatial.InspectionResultNeedsWork || sum.Passed || sum.Compliant || sum.Overdue {
		t.Fatalf("unexpected needs_work summary: %+v", sum)
	}

	// Correct the inspection to pass using holder's uploaded inspection report document.
	correctedDate := time.Date(2026, 5, 20, 10, 0, 0, 0, time.UTC)
	second, err := h.svc.CorrectMooringInspection(ctx, h.tidA, h.mooringA, first.ID, h.adminA, spatial.CreateInspectionInput{
		InspectedAt:      correctedDate,
		InspectorName:    "Diver Pat",
		Result:           spatial.InspectionResultPass,
		Notes:            "New pennant installed",
		ReportDocumentID: &docHolder,
	})
	if err != nil {
		t.Fatalf("CorrectMooringInspection: %v", err)
	}
	if _, err := h.svc.CorrectMooringInspection(ctx, h.tidA, h.mooringA, first.ID, h.adminA, spatial.CreateInspectionInput{
		InspectedAt: correctedDate, InspectorName: "Diver Pat", Result: spatial.InspectionResultPass,
	}); !errors.Is(err, spatial.ErrInspectionSuperseded) {
		t.Fatalf("expected ErrInspectionSuperseded on repeat correction, got %v", err)
	}

	activeList, err := h.svc.ListMooringInspections(ctx, h.tidA, h.mooringA, false)
	if err != nil || len(activeList) != 1 || activeList[0].ID != second.ID {
		t.Fatalf("unexpected active list: len=%d err=%v", len(activeList), err)
	}
	allList, err := h.svc.ListMooringInspections(ctx, h.tidA, h.mooringA, true)
	if err != nil || len(allList) != 2 {
		t.Fatalf("unexpected full history list: len=%d err=%v", len(allList), err)
	}

	sum, err = h.svc.GetMooringInspectionSummary(ctx, h.tidA, h.mooringA, now)
	if err != nil {
		t.Fatalf("summary after pass: %v", err)
	}
	wantDue := correctedDate.AddDate(0, 6, 0)
	if sum.Status != spatial.InspectionResultPass || !sum.Passed || !sum.Compliant || sum.Overdue || sum.NextDueAt == nil || !sum.NextDueAt.Equal(wantDue) {
		t.Fatalf("unexpected pass summary: %+v wantDue=%v", sum, wantDue)
	}

	// Past due date (6 months later) marks overdue=true and compliant=false.
	later, err := h.svc.GetMooringInspectionSummary(ctx, h.tidA, h.mooringA, wantDue.Add(time.Hour))
	if err != nil {
		t.Fatalf("summary overdue: %v", err)
	}
	if !later.Overdue || later.Compliant {
		t.Fatalf("expected overdue=true compliant=false, got %+v", later)
	}

	// Audit + activity feed rows exist for recorded and corrected inspections.
	var feedCount int
	if err := h.superPool.QueryRow(ctx, `
		SELECT count(*) FROM activity_feed
		WHERE tenant_id = $1 AND mooring_id = $2 AND kind IN ('mooring.inspection_recorded', 'mooring.inspection_corrected')`,
		h.tidA, h.mooringA).Scan(&feedCount); err != nil || feedCount != 2 {
		t.Fatalf("expected 2 inspection feed rows, got %d (err=%v)", feedCount, err)
	}
}

func TestMooringPositionCheckAndAdminAdoption(t *testing.T) {
	ctx := context.Background()
	h := setupInspectionHarness(t)

	origMooring, err := h.svc.GetMooring(ctx, h.tidA, h.mooringA)
	if err != nil {
		t.Fatalf("GetMooring: %v", err)
	}

	// Non-admin cannot record or adopt.
	if _, err := h.svc.RecordPositionCheck(ctx, h.tidA, h.mooringA, h.holderA, spatial.PositionCheckInput{
		ObservedGeomJSON: `{"type":"Point","coordinates":[-70.18005,42.05005]}`,
		Source:           spatial.PositionSourceGPS,
	}); !errors.Is(err, spatial.ErrForbidden) {
		t.Fatalf("expected ErrForbidden, got %v", err)
	}

	// Invalid inputs rejected.
	accNeg := -0.5
	if _, err := h.svc.RecordPositionCheck(ctx, h.tidA, h.mooringA, h.adminA, spatial.PositionCheckInput{
		ObservedGeomJSON: `{"type":"Polygon","coordinates":[]}`,
		Source:           spatial.PositionSourceGPS,
	}); !errors.Is(err, spatial.ErrInvalidMooring) {
		t.Fatalf("expected ErrInvalidMooring for non-point, got %v", err)
	}
	if _, err := h.svc.RecordPositionCheck(ctx, h.tidA, h.mooringA, h.adminA, spatial.PositionCheckInput{
		ObservedGeomJSON: `{"type":"Point","coordinates":[-70.18005,42.05005,12.5]}`,
		Source:           spatial.PositionSourceGPS,
	}); !errors.Is(err, spatial.ErrInvalidMooring) {
		t.Fatalf("expected ErrInvalidMooring for 3D point, got %v", err)
	}
	if _, err := h.svc.RecordPositionCheck(ctx, h.tidA, h.mooringA, h.adminA, spatial.PositionCheckInput{
		ObservedGeomJSON: `{"type":"Point","coordinates":[-70.18005,42.05005],"crs":{"type":"name","properties":{"name":"EPSG:3857"}}}`,
		Source:           spatial.PositionSourceGPS,
	}); !errors.Is(err, spatial.ErrInvalidMooring) {
		t.Fatalf("expected ErrInvalidMooring for non-CRS84 crs, got %v", err)
	}
	if _, err := h.svc.RecordPositionCheck(ctx, h.tidA, h.mooringA, h.adminA, spatial.PositionCheckInput{
		ObservedGeomJSON: `{"type":"Point","coordinates":[-70.18005,42.05005]}`,
		Source:           "sonar-guess",
	}); !errors.Is(err, spatial.ErrInvalidMooring) {
		t.Fatalf("expected ErrInvalidMooring for bad source, got %v", err)
	}
	if _, err := h.svc.RecordPositionCheck(ctx, h.tidA, h.mooringA, h.adminA, spatial.PositionCheckInput{
		ObservedGeomJSON: `{"type":"Point","coordinates":[-70.18005,42.05005]}`,
		Source:           spatial.PositionSourceGPS,
		AccuracyM:        &accNeg,
	}); !errors.Is(err, spatial.ErrInvalidMooring) {
		t.Fatalf("expected ErrInvalidMooring for negative accuracy, got %v", err)
	}
	zeroTime := time.Time{}
	if _, err := h.svc.RecordPositionCheck(ctx, h.tidA, h.mooringA, h.adminA, spatial.PositionCheckInput{
		ObservedGeomJSON: `{"type":"Point","coordinates":[-70.18005,42.05005]}`,
		Source:           spatial.PositionSourceGPS,
		ObservedAt:       &zeroTime,
	}); !errors.Is(err, spatial.ErrInvalidMooring) {
		t.Fatalf("expected ErrInvalidMooring for zero observedAt, got %v", err)
	}
	futureObs := time.Now().UTC().Add(24 * time.Hour)
	if _, err := h.svc.RecordPositionCheck(ctx, h.tidA, h.mooringA, h.adminA, spatial.PositionCheckInput{
		ObservedGeomJSON: `{"type":"Point","coordinates":[-70.18005,42.05005]}`,
		Source:           spatial.PositionSourceGPS,
		ObservedAt:       &futureObs,
	}); !errors.Is(err, spatial.ErrInvalidMooring) {
		t.Fatalf("expected ErrInvalidMooring for future observedAt, got %v", err)
	}
	if _, err := h.svc.RecordPositionCheck(ctx, h.tidA, h.mooringA, h.adminA, spatial.PositionCheckInput{
		ObservedGeomJSON: `{"type":"Point","coordinates":[-70.18005,42.05005]}`,
		Source:           spatial.PositionSourceGPS,
		Notes:            strings.Repeat("n", 4001),
	}); !errors.Is(err, spatial.ErrInvalidMooring) {
		t.Fatalf("expected ErrInvalidMooring for oversized notes, got %v", err)
	}

	// Record an off-position observation (~25m away, inside mooring field, tolerance=10m).
	acc := 1.2
	obsAt := time.Date(2026, 6, 2, 9, 30, 0, 0, time.UTC)
	chkValid, err := h.svc.RecordPositionCheck(ctx, h.tidA, h.mooringA, h.adminA, spatial.PositionCheckInput{
		ObservedGeomJSON: `{"type":"Point","coordinates":[-70.1803,42.050]}`,
		AccuracyM:        &acc,
		ObservedAt:       &obsAt,
		Source:           spatial.PositionSourceGPS,
		Notes:            "Anchor dragged slightly west",
	})
	if err != nil {
		t.Fatalf("RecordPositionCheck valid: %v", err)
	}
	if !chkValid.OffPosition || chkValid.DistanceM <= 10.0 || chkValid.AdoptedAt != nil {
		t.Fatalf("unexpected position check: %+v", chkValid)
	}

	// Record an invalid observation inside the restricted swim channel.
	chkRestricted, err := h.svc.RecordPositionCheck(ctx, h.tidA, h.mooringA, h.adminA, spatial.PositionCheckInput{
		ObservedGeomJSON: `{"type":"Point","coordinates":[-70.1762,42.0537]}`,
		Source:           spatial.PositionSourceSurvey,
	})
	if err != nil {
		t.Fatalf("RecordPositionCheck restricted: %v", err)
	}

	// Permitted mooring geometry MUST NOT move automatically when recording observations.
	afterObs, err := h.svc.GetMooring(ctx, h.tidA, h.mooringA)
	if err != nil {
		t.Fatalf("GetMooring after check: %v", err)
	}
	if afterObs.GeomJSON != origMooring.GeomJSON {
		t.Fatalf("recording position check moved permitted point: before=%s after=%s", origMooring.GeomJSON, afterObs.GeomJSON)
	}

	// Non-admin cannot adopt.
	if _, err := h.svc.AdoptObservedPoint(ctx, h.tidA, chkValid.ID, h.holderA); !errors.Is(err, spatial.ErrForbidden) {
		t.Fatalf("expected ErrForbidden on non-admin adopt, got %v", err)
	}

	// Adopting a point in a restricted area fails ValidateMooringPoint and leaves mooring untouched.
	badAdopt, err := h.svc.AdoptObservedPoint(ctx, h.tidA, chkRestricted.ID, h.adminA)
	if !errors.Is(err, spatial.ErrInvalidMooring) {
		t.Fatalf("expected ErrInvalidMooring when adopting restricted point, got %v", err)
	}
	if badAdopt.Validation.Valid || len(badAdopt.Validation.Reasons) == 0 {
		t.Fatalf("expected invalid validation reasons, got %+v", badAdopt.Validation)
	}
	stillOrig, _ := h.svc.GetMooring(ctx, h.tidA, h.mooringA)
	if stillOrig.GeomJSON != origMooring.GeomJSON {
		t.Fatalf("failed adoption altered mooring geom")
	}

	// Platform admin adopts the valid observed point (no tenant users row -> records IdentityID).
	adopted, err := h.svc.AdoptObservedPoint(ctx, h.tidA, chkValid.ID, h.superAdm)
	if err != nil {
		t.Fatalf("AdoptObservedPoint: %v", err)
	}
	if !adopted.Validation.Valid || adopted.Check.AdoptedAt == nil || adopted.Mooring.GeomJSON == origMooring.GeomJSON {
		t.Fatalf("unexpected adopted result: %+v", adopted)
	}
	if adopted.Check.AdoptedByIdentityID == nil || *adopted.Check.AdoptedByIdentityID != h.superAdm.IdentityID {
		t.Fatalf("expected AdoptedByIdentityID=%s, got %+v", h.superAdm.IdentityID, adopted.Check.AdoptedByIdentityID)
	}

	// Double-adoption rejected.
	if _, err := h.svc.AdoptObservedPoint(ctx, h.tidA, chkValid.ID, h.adminA); !errors.Is(err, spatial.ErrPositionCheckAdopted) {
		t.Fatalf("expected ErrPositionCheckAdopted, got %v", err)
	}

	// Verify audit and feed rows.
	var adoptedFeedCount int
	if err := h.superPool.QueryRow(ctx, `
		SELECT count(*) FROM activity_feed WHERE tenant_id = $1 AND mooring_id = $2 AND kind = 'mooring.position_adopted'`,
		h.tidA, h.mooringA).Scan(&adoptedFeedCount); err != nil || adoptedFeedCount != 1 {
		t.Fatalf("expected 1 mooring.position_adopted feed row, got %d (err=%v)", adoptedFeedCount, err)
	}
	var auditCount int
	if err := h.superPool.QueryRow(ctx, `
		SELECT count(*) FROM admin_audit_log WHERE tenant_id = $1 AND action = 'mooring.position.adopted' AND actor_identity_id = $2`,
		h.tidA, h.superAdm.IdentityID).Scan(&auditCount); err != nil || auditCount != 1 {
		t.Fatalf("expected 1 admin_audit_log row for superadmin adopt, got %d (err=%v)", auditCount, err)
	}

	checks, err := h.svc.ListMooringPositionChecks(ctx, h.tidA, h.mooringA)
	if err != nil || len(checks) != 2 {
		t.Fatalf("expected 2 checks, got %d (err=%v)", len(checks), err)
	}
}

func TestMooringDepthSummary(t *testing.T) {
	ctx := context.Background()
	h := setupInspectionHarness(t)

	// 1. Neither survey nor manual depth -> unknown, nil depth, MLLW datum, never invented.
	sum, err := h.svc.GetMooringDepthSummary(ctx, h.tidA, h.mooringA)
	if err != nil {
		t.Fatalf("GetMooringDepthSummary unknown: %v", err)
	}
	if sum.Source != spatial.DepthSourceUnknown || sum.DepthM != nil || sum.SurveyDepthM != nil || sum.MeasuredDepthM != nil || sum.VerticalDatum != spatial.DepthDatumMLLW {
		t.Fatalf("expected unknown/nil depth summary, got %+v", sum)
	}

	// 2. Manual measured_depth_m set -> manual source when no survey exists.
	neg := -2.0
	if err := h.svc.SetMooringMeasuredDepth(ctx, h.tidA, h.mooringA, h.adminA, &neg); !errors.Is(err, spatial.ErrInvalidMooring) {
		t.Fatalf("expected ErrInvalidMooring for negative measured depth, got %v", err)
	}
	manual := 4.25
	if err := h.svc.SetMooringMeasuredDepth(ctx, h.tidA, h.mooringA, h.adminA, &manual); err != nil {
		t.Fatalf("SetMooringMeasuredDepth: %v", err)
	}
	sum, err = h.svc.GetMooringDepthSummary(ctx, h.tidA, h.mooringA)
	if err != nil {
		t.Fatalf("GetMooringDepthSummary manual: %v", err)
	}
	if sum.Source != spatial.DepthSourceManual || sum.DepthM == nil || *sum.DepthM != manual || sum.MeasuredDepthM == nil || *sum.MeasuredDepthM != manual || sum.SurveyDepthM != nil {
		t.Fatalf("expected manual depth summary, got %+v", sum)
	}

	// 3. Ingest a bathymetry raster covering (-70.180, 42.050) -> survey MLLW depth is primary alongside manual depth.
	// Project (-70.180, 42.050) into EPSG:26919 (NAD83 / UTM zone 19N) using PostGIS.
	var cx, cy float64
	if err := h.superPool.QueryRow(ctx, `
		SELECT ST_X(ST_Transform(ST_SetSRID(ST_MakePoint(-70.180, 42.050), 4326), 26919)),
		       ST_Y(ST_Transform(ST_SetSRID(ST_MakePoint(-70.180, 42.050), 4326), 26919))`).Scan(&cx, &cy); err != nil {
		t.Fatalf("project point to 26919: %v", err)
	}
	tif := buildGeoTIFF(t, h.superPool, 20, 20, cx-25, cy+25, 2.5, -6.0, 26919, nil)
	if _, err := h.svc.IngestDepthSurvey(ctx, h.tidA, tif, "Ptown Bathy", "NAVD88", 0.5); err != nil {
		t.Fatalf("IngestDepthSurvey: %v", err)
	}

	sum, err = h.svc.GetMooringDepthSummary(ctx, h.tidA, h.mooringA)
	if err != nil {
		t.Fatalf("GetMooringDepthSummary survey: %v", err)
	}
	// low_water_offset_m (0.5) - elevation (-6.0) = 6.5m MLLW.
	if sum.Source != spatial.DepthSourceSurvey || sum.SurveyDepthM == nil || math.Abs(*sum.SurveyDepthM-6.5) > 0.01 {
		t.Fatalf("expected survey depth ~6.5m, got %+v", sum)
	}
	if sum.DepthM == nil || math.Abs(*sum.DepthM-6.5) > 0.01 || sum.MeasuredDepthM == nil || *sum.MeasuredDepthM != manual || sum.VerticalDatum != spatial.DepthDatumMLLW {
		t.Fatalf("expected survey DepthM alongside manual MeasuredDepthM, got %+v", sum)
	}
}

func TestMooringPhotosVisibilityAndIsolation(t *testing.T) {
	ctx := context.Background()
	h := setupInspectionHarness(t)

	// Validation & admin-only upload checks.
	if _, err := h.svc.AddMooringPhoto(ctx, h.tidA, h.mooringA, h.holderA, spatial.AddMooringPhotoInput{
		Kind: spatial.MooringPhotoKindHardware, StorageKey: "k", ContentType: "image/jpeg", SizeBytes: 100, Width: 10, Height: 10,
	}); !errors.Is(err, spatial.ErrForbidden) {
		t.Fatalf("expected ErrForbidden on resident photo add, got %v", err)
	}
	if _, err := h.svc.AddMooringPhoto(ctx, h.tidA, h.mooringA, h.adminA, spatial.AddMooringPhotoInput{
		Kind: "vessel", StorageKey: "k", ContentType: "image/jpeg", SizeBytes: 100, Width: 10, Height: 10,
	}); !errors.Is(err, spatial.ErrInvalidMooring) {
		t.Fatalf("expected ErrInvalidMooring for bad kind, got %v", err)
	}
	if _, err := h.svc.AddMooringPhoto(ctx, h.tidA, h.mooringA, h.adminA, spatial.AddMooringPhotoInput{
		Kind: spatial.MooringPhotoKindHardware, StorageKey: "k", ContentType: "image/jpeg", SizeBytes: 100, Width: 10, Height: 10, Caption: strings.Repeat("a", 301),
	}); !errors.Is(err, spatial.ErrInvalidMooring) {
		t.Fatalf("expected ErrInvalidMooring for long caption, got %v", err)
	}

	insp, err := h.svc.CreateMooringInspection(ctx, h.tidA, h.mooringA, h.adminA, spatial.CreateInspectionInput{
		InspectedAt: time.Now().UTC(), InspectorName: "Diver Lee", Result: spatial.InspectionResultPass,
	})
	if err != nil {
		t.Fatalf("CreateMooringInspection: %v", err)
	}

	pInsp, err := h.svc.AddMooringPhoto(ctx, h.tidA, h.mooringA, h.adminA, spatial.AddMooringPhotoInput{
		InspectionID: &insp.ID,
		Kind:         spatial.MooringPhotoKindInspection,
		StorageKey:   "moorings/a1/insp.webp",
		ContentType:  "image/webp",
		SizeBytes:    2048,
		Width:        800,
		Height:       600,
		Caption:      "Top chain shackle",
	})
	if err != nil {
		t.Fatalf("AddMooringPhoto inspection: %v", err)
	}
	pHw, err := h.svc.AddMooringPhoto(ctx, h.tidA, h.mooringA, h.adminA, spatial.AddMooringPhotoInput{
		Kind:        spatial.MooringPhotoKindHardware,
		StorageKey:  "moorings/a1/hw.webp",
		ContentType: "image/webp",
		SizeBytes:   1024,
		Width:       640,
		Height:      480,
		Caption:     "Mushroom anchor",
	})
	if err != nil {
		t.Fatalf("AddMooringPhoto hardware: %v", err)
	}

	// Admin sees all photos.
	adminPhotos, err := h.svc.ListMooringPhotosForAdmin(ctx, h.tidA, h.mooringA, h.adminA)
	if err != nil || len(adminPhotos) != 2 {
		t.Fatalf("expected 2 admin photos, got %d (err=%v)", len(adminPhotos), err)
	}

	// Current permit holder sees both inspection and hardware photos.
	holderPhotos, err := h.svc.ListMooringPhotosForHolder(ctx, h.tidA, h.mooringA, h.holderA)
	if err != nil || len(holderPhotos) != 2 {
		t.Fatalf("expected 2 holder photos, got %d (err=%v)", len(holderPhotos), err)
	}
	gotPhoto, err := h.svc.GetMooringPhoto(ctx, h.tidA, h.mooringA, pInsp.ID, h.holderA)
	if err != nil || gotPhoto.ID != pInsp.ID {
		t.Fatalf("GetMooringPhoto holder: got=%+v err=%v", gotPhoto, err)
	}

	// Same-town non-holder is strictly denied.
	if _, err := h.svc.ListMooringPhotosForHolder(ctx, h.tidA, h.mooringA, h.otherResA); !errors.Is(err, spatial.ErrNotMooringHolder) {
		t.Fatalf("expected ErrNotMooringHolder for non-holder list, got %v", err)
	}
	if _, err := h.svc.GetMooringPhoto(ctx, h.tidA, h.mooringA, pHw.ID, h.otherResA); !errors.Is(err, spatial.ErrNotMooringHolder) {
		t.Fatalf("expected ErrNotMooringHolder for non-holder get, got %v", err)
	}

	// Cross-municipality user and cross-municipality mooring ID are strictly denied.
	if _, err := h.svc.ListMooringPhotosForHolder(ctx, h.tidA, h.mooringA, h.adminB); !errors.Is(err, spatial.ErrNotMooringHolder) {
		t.Fatalf("expected ErrNotMooringHolder for Town B admin in Town A, got %v", err)
	}
	if _, err := h.svc.ListMooringPhotosForAdmin(ctx, h.tidB, h.mooringA, h.adminB); !errors.Is(err, spatial.ErrMooringNotFound) {
		t.Fatalf("expected ErrMooringNotFound for cross-tenant mooring, got %v", err)
	}

	// Revoke permit while leaving moorings.status = 'assigned' and owner_user_id set
	// (matching applications.Service.RevokePermit): former holder must immediately lose photo access.
	if _, err := h.superPool.Exec(ctx, `UPDATE permits SET status = 'revoked' WHERE id = $1`, h.permitID); err != nil {
		t.Fatalf("revoke permit: %v", err)
	}
	if _, err := h.svc.ListMooringPhotosForHolder(ctx, h.tidA, h.mooringA, h.holderA); !errors.Is(err, spatial.ErrNotMooringHolder) {
		t.Fatalf("expected ErrNotMooringHolder for revoked holder while mooring stays assigned, got %v", err)
	}
	if _, err := h.svc.GetMooringPhoto(ctx, h.tidA, h.mooringA, pInsp.ID, h.holderA); !errors.Is(err, spatial.ErrNotMooringHolder) {
		t.Fatalf("expected ErrNotMooringHolder on GetMooringPhoto for revoked holder, got %v", err)
	}

	// Expire permit and unassign mooring (keeping owner_user_id for tackle history): former holder must stay denied.
	if _, err := h.superPool.Exec(ctx, `UPDATE permits SET status = 'expired' WHERE id = $1`, h.permitID); err != nil {
		t.Fatalf("expire permit: %v", err)
	}
	if _, err := h.superPool.Exec(ctx, `UPDATE moorings SET status = 'available' WHERE id = $1`, h.mooringA); err != nil {
		t.Fatalf("unassign mooring: %v", err)
	}
	if _, err := h.svc.ListMooringPhotosForHolder(ctx, h.tidA, h.mooringA, h.holderA); !errors.Is(err, spatial.ErrNotMooringHolder) {
		t.Fatalf("expected ErrNotMooringHolder for former holder after permit expiry, got %v", err)
	}

	// Admin can soft-delete a photo (preserving storage keys), list it in archive, and restore it.
	k, tk, err := h.svc.DeleteMooringPhoto(ctx, h.tidA, h.mooringA, pHw.ID, h.adminA)
	if err != nil || k != "moorings/a1/hw.webp" || tk != "moorings/a1/hw.webp" {
		t.Fatalf("DeleteMooringPhoto: k=%q tk=%q err=%v", k, tk, err)
	}
	if _, err := h.svc.GetMooringPhoto(ctx, h.tidA, h.mooringA, pHw.ID, h.adminA); !errors.Is(err, spatial.ErrMooringPhotoNotFound) {
		t.Fatalf("expected ErrMooringPhotoNotFound after delete, got %v", err)
	}
	archived, err := h.svc.ListArchivedMooringPhotosForAdmin(ctx, h.tidA, h.mooringA, h.adminA)
	if err != nil || len(archived) != 1 || archived[0].ID != pHw.ID || archived[0].RemovedAt == nil {
		t.Fatalf("ListArchivedMooringPhotosForAdmin: got=%+v err=%v", archived, err)
	}
	restored, err := h.svc.RestoreMooringPhoto(ctx, h.tidA, h.mooringA, pHw.ID, h.adminA)
	if err != nil || restored.ID != pHw.ID || restored.RemovedAt != nil {
		t.Fatalf("RestoreMooringPhoto: got=%+v err=%v", restored, err)
	}
	if got, err := h.svc.GetMooringPhoto(ctx, h.tidA, h.mooringA, pHw.ID, h.adminA); err != nil || got.ID != pHw.ID {
		t.Fatalf("GetMooringPhoto after restore: got=%+v err=%v", got, err)
	}

	// Verify feed entry for photo_added exists.
	var detail []byte
	if err := h.superPool.QueryRow(ctx, `
		SELECT detail FROM activity_feed WHERE tenant_id = $1 AND mooring_id = $2 AND kind = 'mooring.photo_added' LIMIT 1`,
		h.tidA, h.mooringA).Scan(&detail); err != nil {
		t.Fatalf("query photo feed: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(detail, &parsed); err != nil || parsed["kind"] != "inspection" {
		t.Fatalf("unexpected photo feed detail: %s err=%v", string(detail), err)
	}
}

func TestMooringInspectionEdgeCases(t *testing.T) {
	ctx := context.Background()
	h := setupInspectionHarness(t)

	// CreateMooring / UpdateMooring with MeasuredDepthM + negative rejection.
	badDepth := -0.5
	if _, err := h.svc.CreateMooring(ctx, h.tidA, `{"type":"Point","coordinates":[-70.181,42.051]}`, nil, "available", nil, "A-2", spatial.MooringFieldsInput{
		MeasuredDepthM: &badDepth,
	}); !errors.Is(err, spatial.ErrInvalidMooring) {
		t.Fatalf("expected ErrInvalidMooring for negative CreateMooring MeasuredDepthM, got %v", err)
	}
	goodDepth := 3.75
	m2, err := h.svc.CreateMooring(ctx, h.tidA, `{"type":"Point","coordinates":[-70.181,42.051]}`, nil, "available", nil, "A-2", spatial.MooringFieldsInput{
		MeasuredDepthM: &goodDepth,
	})
	if err != nil || m2.MeasuredDepthM == nil || *m2.MeasuredDepthM != goodDepth {
		t.Fatalf("CreateMooring with MeasuredDepthM: m2=%+v err=%v", m2, err)
	}
	newDepth := 4.0
	if err := h.svc.UpdateMooring(ctx, h.tidA, m2.ID, nil, nil, nil, nil, nil, spatial.MooringFieldsInput{
		MeasuredDepthM: &newDepth,
	}); err != nil {
		t.Fatalf("UpdateMooring MeasuredDepthM: %v", err)
	}
	gotM2, err := h.svc.GetMooring(ctx, h.tidA, m2.ID)
	if err != nil || gotM2.MeasuredDepthM == nil || *gotM2.MeasuredDepthM != newDepth {
		t.Fatalf("GetMooring after UpdateMooring: got=%+v err=%v", gotM2, err)
	}

	missingID := uuid.New()
	if err := h.svc.SetMooringMeasuredDepth(ctx, h.tidA, h.mooringA, h.holderA, &newDepth); !errors.Is(err, spatial.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for resident SetMooringMeasuredDepth, got %v", err)
	}
	if err := h.svc.SetMooringMeasuredDepth(ctx, h.tidA, missingID, h.adminA, &newDepth); !errors.Is(err, spatial.ErrMooringNotFound) {
		t.Fatalf("expected ErrMooringNotFound for missing mooring, got %v", err)
	}
	if _, err := h.svc.ListMooringInspections(ctx, h.tidA, missingID, false); !errors.Is(err, spatial.ErrMooringNotFound) {
		t.Fatalf("expected ErrMooringNotFound for ListMooringInspections, got %v", err)
	}
	if _, err := h.svc.GetMooringInspectionSummary(ctx, h.tidA, missingID, time.Now()); !errors.Is(err, spatial.ErrMooringNotFound) {
		t.Fatalf("expected ErrMooringNotFound for GetMooringInspectionSummary, got %v", err)
	}
	if _, err := h.svc.ListMooringPositionChecks(ctx, h.tidA, missingID); !errors.Is(err, spatial.ErrMooringNotFound) {
		t.Fatalf("expected ErrMooringNotFound for ListMooringPositionChecks, got %v", err)
	}

	// RecordPositionCheck linked to an inspection on same vs different mooring.
	inspM2, err := h.svc.CreateMooringInspection(ctx, h.tidA, m2.ID, h.adminA, spatial.CreateInspectionInput{
		InspectedAt: time.Now().UTC(), InspectorName: "Diver A", Result: spatial.InspectionResultFail,
	})
	if err != nil {
		t.Fatalf("CreateMooringInspection m2: %v", err)
	}
	if _, err := h.svc.RecordPositionCheck(ctx, h.tidA, h.mooringA, h.adminA, spatial.PositionCheckInput{
		ObservedGeomJSON: `{"type":"Point","coordinates":[-70.180,42.050]}`,
		Source:           spatial.PositionSourceDive,
		InspectionID:     &inspM2.ID,
	}); !errors.Is(err, spatial.ErrInvalidMooring) {
		t.Fatalf("expected ErrInvalidMooring when linking another mooring's inspection, got %v", err)
	}
	if _, err := h.svc.RecordPositionCheck(ctx, h.tidA, m2.ID, h.adminA, spatial.PositionCheckInput{
		ObservedGeomJSON: `{"type":"Point","coordinates":[-70.181,42.051]}`,
		Source:           spatial.PositionSourceDive,
		InspectionID:     &inspM2.ID,
	}); err != nil {
		t.Fatalf("RecordPositionCheck linked to m2 inspection: %v", err)
	}

	// CorrectMooringInspection error branches.
	if _, err := h.svc.CorrectMooringInspection(ctx, h.tidA, m2.ID, inspM2.ID, h.holderA, spatial.CreateInspectionInput{
		InspectedAt: time.Now().UTC(), InspectorName: "Diver A", Result: spatial.InspectionResultPass,
	}); !errors.Is(err, spatial.ErrForbidden) {
		t.Fatalf("expected ErrForbidden on resident CorrectMooringInspection, got %v", err)
	}
	if _, err := h.svc.CorrectMooringInspection(ctx, h.tidA, h.mooringA, inspM2.ID, h.adminA, spatial.CreateInspectionInput{
		InspectedAt: time.Now().UTC(), InspectorName: "Diver A", Result: spatial.InspectionResultPass,
	}); !errors.Is(err, spatial.ErrInspectionNotFound) {
		t.Fatalf("expected ErrInspectionNotFound when mooring ID mismatches, got %v", err)
	}

	// Photo auth & error branches.
	if _, err := h.svc.ListMooringPhotosForAdmin(ctx, h.tidA, h.mooringA, h.holderA); !errors.Is(err, spatial.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for ListMooringPhotosForAdmin, got %v", err)
	}
	if _, err := h.svc.ListMooringPhotosForHolder(ctx, h.tidA, h.mooringA, nil); !errors.Is(err, spatial.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for nil actor ListMooringPhotosForHolder, got %v", err)
	}
	if _, err := h.svc.GetMooringPhoto(ctx, h.tidA, h.mooringA, missingID, nil); !errors.Is(err, spatial.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for nil actor GetMooringPhoto, got %v", err)
	}
	if _, err := h.svc.GetMooringPhoto(ctx, h.tidA, h.mooringA, missingID, h.adminA); !errors.Is(err, spatial.ErrMooringPhotoNotFound) {
		t.Fatalf("expected ErrMooringPhotoNotFound for missing photo, got %v", err)
	}
	if _, _, err := h.svc.DeleteMooringPhoto(ctx, h.tidA, h.mooringA, missingID, h.holderA); !errors.Is(err, spatial.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for resident DeleteMooringPhoto, got %v", err)
	}
	if _, _, err := h.svc.DeleteMooringPhoto(ctx, h.tidA, h.mooringA, missingID, h.adminA); !errors.Is(err, spatial.ErrMooringPhotoNotFound) {
		t.Fatalf("expected ErrMooringPhotoNotFound for missing photo delete, got %v", err)
	}

	// Cross-tenant bound superuser and uuid.Nil tenant checks in isAdminForTenant.
	nilTenantAdmin := &auth.Identity{
		IdentityID: h.adminA.IdentityID,
		Email:      "nil-admin@pk.test",
		Role:       "admin",
		TenantID:   uuid.Nil,
	}
	if _, err := h.svc.UpdateMooringRulesSettings(ctx, uuid.Nil, nilTenantAdmin, 12, 10); !errors.Is(err, spatial.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for uuid.Nil tenantID, got %v", err)
	}
	boundSuperOtherTenant := &auth.Identity{
		IdentityID:      h.superAdm.IdentityID,
		Email:           h.superAdm.Email,
		IsPlatformAdmin: true,
		TenantID:        h.tidB,
	}
	if _, err := h.svc.CreateMooringInspection(ctx, h.tidA, h.mooringA, boundSuperOtherTenant, spatial.CreateInspectionInput{
		InspectedAt: time.Now().UTC(), InspectorName: "Diver A", Result: spatial.InspectionResultPass,
	}); !errors.Is(err, spatial.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for superuser bound to tidB acting on tidA, got %v", err)
	}
	if _, err := h.svc.UpdateMooringRulesSettings(ctx, h.tidA, h.superAdm, 12, 10); err != nil {
		t.Fatalf("expected unbound superuser to succeed on tidA, got %v", err)
	}

	// Additional error/validation branches across inspections, position checks, depth, and photos.
	if _, err := h.svc.GetMooringDepthSummary(ctx, h.tidA, missingID); !errors.Is(err, spatial.ErrMooringNotFound) {
		t.Fatalf("expected ErrMooringNotFound for GetMooringDepthSummary, got %v", err)
	}
	if _, err := h.svc.CreateMooringInspection(ctx, h.tidA, missingID, h.adminA, spatial.CreateInspectionInput{
		InspectedAt: time.Now().UTC(), InspectorName: "Diver A", Result: spatial.InspectionResultPass,
	}); !errors.Is(err, spatial.ErrMooringNotFound) {
		t.Fatalf("expected ErrMooringNotFound for CreateMooringInspection, got %v", err)
	}
	if _, err := h.svc.CorrectMooringInspection(ctx, h.tidA, h.mooringA, missingID, h.adminA, spatial.CreateInspectionInput{
		InspectedAt: time.Now().UTC(), InspectorName: "Diver A", Result: spatial.InspectionResultPass,
	}); !errors.Is(err, spatial.ErrInspectionNotFound) {
		t.Fatalf("expected ErrInspectionNotFound for missing prior inspection, got %v", err)
	}
	if _, err := h.svc.CorrectMooringInspection(ctx, h.tidA, m2.ID, inspM2.ID, h.adminA, spatial.CreateInspectionInput{
		InspectedAt: time.Now().UTC(), InspectorName: "", Result: spatial.InspectionResultPass,
	}); !errors.Is(err, spatial.ErrInvalidMooring) {
		t.Fatalf("expected ErrInvalidMooring for invalid CorrectMooringInspection input, got %v", err)
	}

	// GeoJSON point validation edge cases in RecordPositionCheck and AdoptObservedPoint.
	for _, badGeom := range []string{
		"",
		"123",
		"{bad-json",
		`{"type":"Point","coordinates":[181,42.05]}`,
		`{"type":"Point","coordinates":[-70.18,-91]}`,
	} {
		if _, err := h.svc.RecordPositionCheck(ctx, h.tidA, h.mooringA, h.adminA, spatial.PositionCheckInput{
			ObservedGeomJSON: badGeom, Source: spatial.PositionSourceGPS,
		}); !errors.Is(err, spatial.ErrInvalidMooring) {
			t.Fatalf("expected ErrInvalidMooring for geom %q, got %v", badGeom, err)
		}
	}
	if _, err := h.svc.RecordPositionCheck(ctx, h.tidA, missingID, h.adminA, spatial.PositionCheckInput{
		ObservedGeomJSON: `{"type":"Point","coordinates":[-70.18,42.05]}`, Source: spatial.PositionSourceGPS,
	}); !errors.Is(err, spatial.ErrMooringNotFound) {
		t.Fatalf("expected ErrMooringNotFound for RecordPositionCheck, got %v", err)
	}
	if _, err := h.svc.RecordPositionCheck(ctx, h.tidA, h.mooringA, h.adminA, spatial.PositionCheckInput{
		ObservedGeomJSON: `{"type":"Point","coordinates":[-70.18,42.05]}`, Source: spatial.PositionSourceGPS, InspectionID: &missingID,
	}); !errors.Is(err, spatial.ErrInspectionNotFound) {
		t.Fatalf("expected ErrInspectionNotFound for RecordPositionCheck missing inspection, got %v", err)
	}
	if _, err := h.svc.AdoptObservedPoint(ctx, h.tidA, missingID, h.adminA); !errors.Is(err, spatial.ErrPositionCheckNotFound) {
		t.Fatalf("expected ErrPositionCheckNotFound for AdoptObservedPoint, got %v", err)
	}

	// AddMooringPhoto validation and admin/holder Get/List photo paths.
	badPhotos := []struct {
		name string
		in   spatial.AddMooringPhotoInput
		want error
	}{
		{"blank_key", spatial.AddMooringPhotoInput{Kind: spatial.MooringPhotoKindHardware, StorageKey: " ", ContentType: "image/jpeg", SizeBytes: 10, Width: 10, Height: 10}, spatial.ErrInvalidMooring},
		{"blank_ctype", spatial.AddMooringPhotoInput{Kind: spatial.MooringPhotoKindHardware, StorageKey: "k", ContentType: " ", SizeBytes: 10, Width: 10, Height: 10}, spatial.ErrInvalidMooring},
		{"zero_bytes", spatial.AddMooringPhotoInput{Kind: spatial.MooringPhotoKindHardware, StorageKey: "k", ContentType: "image/jpeg", SizeBytes: 0, Width: 10, Height: 10}, spatial.ErrInvalidMooring},
		{"zero_dims", spatial.AddMooringPhotoInput{Kind: spatial.MooringPhotoKindHardware, StorageKey: "k", ContentType: "image/jpeg", SizeBytes: 10, Width: 0, Height: 10}, spatial.ErrInvalidMooring},
		{"missing_insp", spatial.AddMooringPhotoInput{InspectionID: &missingID, Kind: spatial.MooringPhotoKindInspection, StorageKey: "k", ContentType: "image/jpeg", SizeBytes: 10, Width: 10, Height: 10}, spatial.ErrInspectionNotFound},
		{"wrong_mooring_insp", spatial.AddMooringPhotoInput{InspectionID: &inspM2.ID, Kind: spatial.MooringPhotoKindInspection, StorageKey: "k", ContentType: "image/jpeg", SizeBytes: 10, Width: 10, Height: 10}, spatial.ErrInvalidMooring},
	}
	for _, tc := range badPhotos {
		if _, err := h.svc.AddMooringPhoto(ctx, h.tidA, h.mooringA, h.adminA, tc.in); !errors.Is(err, tc.want) {
			t.Fatalf("%s: expected %v, got %v", tc.name, tc.want, err)
		}
	}
	if _, err := h.svc.AddMooringPhoto(ctx, h.tidA, missingID, h.adminA, spatial.AddMooringPhotoInput{
		Kind: spatial.MooringPhotoKindHardware, StorageKey: "k", ContentType: "image/jpeg", SizeBytes: 10, Width: 10, Height: 10,
	}); !errors.Is(err, spatial.ErrMooringNotFound) {
		t.Fatalf("expected ErrMooringNotFound for AddMooringPhoto, got %v", err)
	}

	photo, err := h.svc.AddMooringPhoto(ctx, h.tidA, h.mooringA, h.adminA, spatial.AddMooringPhotoInput{
		Kind: spatial.MooringPhotoKindHardware, StorageKey: "moorings/a1/shackle.webp", ContentType: "image/webp", SizeBytes: 512, Width: 200, Height: 200, Caption: "Shackle",
	})
	if err != nil {
		t.Fatalf("AddMooringPhoto: %v", err)
	}
	if got, err := h.svc.GetMooringPhoto(ctx, h.tidA, h.mooringA, photo.ID, h.adminA); err != nil || got.ID != photo.ID {
		t.Fatalf("GetMooringPhoto admin: got=%+v err=%v", got, err)
	}
	if list, err := h.svc.ListMooringPhotosForHolder(ctx, h.tidA, h.mooringA, h.adminA); err != nil || len(list) != 1 {
		t.Fatalf("ListMooringPhotosForHolder admin delegation: len=%d err=%v", len(list), err)
	}
	if _, err := h.svc.ListMooringPhotosForAdmin(ctx, h.tidA, missingID, h.adminA); !errors.Is(err, spatial.ErrMooringNotFound) {
		t.Fatalf("expected ErrMooringNotFound for ListMooringPhotosForAdmin, got %v", err)
	}
	if _, err := h.svc.ListMooringPhotosForHolder(ctx, h.tidA, missingID, h.holderA); !errors.Is(err, spatial.ErrMooringNotFound) {
		t.Fatalf("expected ErrMooringNotFound for ListMooringPhotosForHolder, got %v", err)
	}
	if _, err := h.svc.GetMooringPhoto(ctx, h.tidA, missingID, photo.ID, h.holderA); !errors.Is(err, spatial.ErrMooringNotFound) {
		t.Fatalf("expected ErrMooringNotFound for GetMooringPhoto, got %v", err)
	}
	if _, err := h.svc.GetMooringPhoto(ctx, h.tidA, h.mooringA, photo.ID, h.adminB); !errors.Is(err, spatial.ErrNotMooringHolder) {
		t.Fatalf("expected ErrNotMooringHolder for cross-tenant GetMooringPhoto, got %v", err)
	}
	if _, err := h.svc.GetMooringPhoto(ctx, h.tidA, h.mooringA, missingID, h.holderA); !errors.Is(err, spatial.ErrMooringPhotoNotFound) {
		t.Fatalf("expected ErrMooringPhotoNotFound for active holder missing photo, got %v", err)
	}
	// Resolve holder user ID by IdentityID when actor.TenantID is zero (unbound identity).
	unboundHolder := &auth.Identity{IdentityID: h.holderA.IdentityID}
	if list, err := h.svc.ListMooringPhotosForHolder(ctx, h.tidA, h.mooringA, unboundHolder); err != nil || len(list) != 1 {
		t.Fatalf("expected 1 photo for unbound holder identity, got len=%d err=%v", len(list), err)
	}
	// GetMooringInspectionSummary with zero time uses current time cleanly.
	if _, err := h.svc.GetMooringInspectionSummary(ctx, h.tidA, h.mooringA, time.Time{}); err != nil {
		t.Fatalf("GetMooringInspectionSummary zero time: %v", err)
	}
	if listRes, err := h.svc.ListMooringInspectionsWithSummary(ctx, h.tidA, m2.ID, false, time.Time{}); err != nil || len(listRes.Inspections) != 1 || listRes.Summary.MooringID != m2.ID {
		t.Fatalf("ListMooringInspectionsWithSummary: res=%+v err=%v", listRes, err)
	}
	// AdoptObservedPoint with a linked permit_application vessel_draft_ft exercises draft check.
	appID := uuid.New()
	var ptID uuid.UUID
	if err := h.superPool.QueryRow(ctx, `SELECT permit_type_id FROM permits WHERE id = $1`, h.permitID).Scan(&ptID); err != nil {
		t.Fatalf("lookup permit_type_id: %v", err)
	}
	var holderUserID uuid.UUID
	if err := h.superPool.QueryRow(ctx, `SELECT holder_user_id FROM permits WHERE id = $1`, h.permitID).Scan(&holderUserID); err != nil {
		t.Fatalf("lookup holder_user_id: %v", err)
	}
	if _, err := h.superPool.Exec(ctx, `
		INSERT INTO permit_applications (id, tenant_id, user_id, permit_type_id, application_number, vessel_draft_ft, status)
		VALUES ($1, $2, $3, $4, 901, 4.5, 'granted')`, appID, h.tidA, holderUserID, ptID); err != nil {
		t.Fatalf("insert permit_application: %v", err)
	}
	if _, err := h.superPool.Exec(ctx, `UPDATE permits SET application_id = $1 WHERE id = $2`, appID, h.permitID); err != nil {
		t.Fatalf("link permit application: %v", err)
	}
	chkDraft, err := h.svc.RecordPositionCheck(ctx, h.tidA, h.mooringA, h.adminA, spatial.PositionCheckInput{
		ObservedGeomJSON: `{"type":"Point","coordinates":[-70.18002,42.05002]}`,
		Source:           spatial.PositionSourceGPS,
	})
	if err != nil {
		t.Fatalf("RecordPositionCheck draft: %v", err)
	}
	if res, err := h.svc.AdoptObservedPoint(ctx, h.tidA, chkDraft.ID, h.adminA); err != nil || !res.Validation.Valid {
		t.Fatalf("AdoptObservedPoint with vessel draft: res=%+v err=%v", res, err)
	}
}

func TestBulkMooringInspections(t *testing.T) {
	ctx := context.Background()
	h := setupInspectionHarness(t)

	// Create additional moorings: in-service, out-of-water, removed, and an unselected control mooring.
	psInService := "set_in_service"
	psOutOfWater := "out_of_water"
	psRemoved := "removed"
	mInService, err := h.svc.CreateMooring(ctx, h.tidA, `{"type":"Point","coordinates":[-70.181,42.050]}`, nil, "available", nil, "A-2", spatial.MooringFieldsInput{
		PhysicalState: &psInService,
	})
	if err != nil {
		t.Fatalf("CreateMooring A-2: %v", err)
	}
	mOutOfWater, err := h.svc.CreateMooring(ctx, h.tidA, `{"type":"Point","coordinates":[-70.182,42.050]}`, nil, "available", nil, "A-3", spatial.MooringFieldsInput{
		PhysicalState: &psOutOfWater,
	})
	if err != nil {
		t.Fatalf("CreateMooring A-3: %v", err)
	}
	mRemoved, err := h.svc.CreateMooring(ctx, h.tidA, `{"type":"Point","coordinates":[-70.183,42.050]}`, nil, "inactive", nil, "A-REM", spatial.MooringFieldsInput{
		PhysicalState: &psRemoved,
	})
	if err != nil {
		t.Fatalf("CreateMooring A-REM: %v", err)
	}
	mLegacyRemoved, err := h.svc.CreateMooring(ctx, h.tidA, `{"type":"Point","coordinates":[-70.1835,42.050]}`, nil, "removed", nil, "A-LREM", spatial.MooringFieldsInput{})
	if err != nil {
		t.Fatalf("CreateMooring A-LREM: %v", err)
	}
	mUntouched, err := h.svc.CreateMooring(ctx, h.tidA, `{"type":"Point","coordinates":[-70.184,42.050]}`, nil, "available", nil, "A-KEEP", spatial.MooringFieldsInput{
		PhysicalState: &psInService,
	})
	if err != nil {
		t.Fatalf("CreateMooring A-KEEP: %v", err)
	}

	// Seed documents: admin, holder, Town B, and stranger.
	docAdmin, docHolder, docTenantB, docStranger := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	if _, err := h.superPool.Exec(ctx, `
		INSERT INTO documents (id, identity_id, tenant_id, storage_key, original_filename, content_type, size_bytes) VALUES
			($1, $5, $9,  'docs/bulk-a.pdf', 'bulk-a.pdf', 'application/pdf', 100),
			($2, $6, $9,  'docs/bulk-h.pdf', 'bulk-h.pdf', 'application/pdf', 100),
			($3, $7, $10, 'docs/bulk-b.pdf', 'bulk-b.pdf', 'application/pdf', 100),
			($4, $8, $9,  'docs/bulk-s.pdf', 'bulk-s.pdf', 'application/pdf', 100)`,
		docAdmin, docHolder, docTenantB, docStranger,
		h.adminA.IdentityID, h.holderA.IdentityID, h.adminB.IdentityID, h.otherResA.IdentityID,
		h.tidA, h.tidB,
	); err != nil {
		t.Fatalf("insert docs: %v", err)
	}

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	defName := "Diver Pat"
	defRes := spatial.InspectionResultPass
	defNotes := "Batch baseline"

	// Auth & batch-envelope errors.
	if _, err := h.svc.BulkCreateMooringInspections(ctx, h.tidA, h.holderA, spatial.BulkInspectionInput{
		Defaults: &spatial.BulkInspectionDefaults{InspectedAt: &now, InspectorName: &defName, Result: &defRes},
		Items:    []spatial.BulkInspectionItem{{MooringID: h.mooringA}},
	}); !errors.Is(err, spatial.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for resident, got %v", err)
	}
	if _, err := h.svc.BulkCreateMooringInspections(ctx, h.tidA, nil, spatial.BulkInspectionInput{
		Items: []spatial.BulkInspectionItem{{MooringID: h.mooringA}},
	}); !errors.Is(err, spatial.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for nil actor, got %v", err)
	}
	if _, err := h.svc.BulkCreateMooringInspections(ctx, h.tidA, h.adminA, spatial.BulkInspectionInput{}); !errors.Is(err, spatial.ErrInvalidMooring) {
		t.Fatalf("expected ErrInvalidMooring for empty items, got %v", err)
	}
	if _, err := h.svc.BulkCreateMooringInspections(ctx, h.tidA, h.adminA, spatial.BulkInspectionInput{
		Items: []spatial.BulkInspectionItem{{MooringID: uuid.Nil}},
	}); !errors.Is(err, spatial.ErrInvalidMooring) {
		t.Fatalf("expected ErrInvalidMooring for uuid.Nil mooringId, got %v", err)
	}
	if _, err := h.svc.BulkCreateMooringInspections(ctx, h.tidA, h.adminA, spatial.BulkInspectionInput{
		Items: []spatial.BulkInspectionItem{{MooringID: h.mooringA}, {MooringID: h.mooringA}},
	}); !errors.Is(err, spatial.ErrInvalidMooring) {
		t.Fatalf("expected ErrInvalidMooring for duplicate mooringId, got %v", err)
	}

	tooMany := make([]spatial.BulkInspectionItem, spatial.MaxBulkInspections+1)
	for i := range tooMany {
		tooMany[i] = spatial.BulkInspectionItem{MooringID: uuid.New()}
	}
	if _, err := h.svc.BulkCreateMooringInspections(ctx, h.tidA, h.adminA, spatial.BulkInspectionInput{Items: tooMany}); !errors.Is(err, spatial.ErrInvalidMooring) {
		t.Fatalf("expected ErrInvalidMooring for oversized batch, got %v", err)
	}

	// Partial success batch: shared defaults + overrides + clearReportDocumentId + invalid/removed/missing/foreign items.
	overrideTime := now.Add(-48 * time.Hour)
	overrideName := "Inspector Lee"
	overrideRes := spatial.InspectionResultNeedsWork
	overrideNotes := "Shackle worn"
	badResult := "draft"
	nulName := "Bad\x00Name"
	future := time.Now().UTC().Add(48 * time.Hour)
	missingID := uuid.New()
	nilUUID := uuid.Nil

	mBadResult, err := h.svc.CreateMooring(ctx, h.tidA, `{"type":"Point","coordinates":[-70.1812,42.050]}`, nil, "available", nil, "A-BADRES", spatial.MooringFieldsInput{})
	if err != nil {
		t.Fatal(err)
	}
	mNulName, err := h.svc.CreateMooring(ctx, h.tidA, `{"type":"Point","coordinates":[-70.1814,42.050]}`, nil, "available", nil, "A-NUL", spatial.MooringFieldsInput{})
	if err != nil {
		t.Fatal(err)
	}
	mFuture, err := h.svc.CreateMooring(ctx, h.tidA, `{"type":"Point","coordinates":[-70.1816,42.050]}`, nil, "available", nil, "A-FUT", spatial.MooringFieldsInput{})
	if err != nil {
		t.Fatal(err)
	}
	mBadDoc, err := h.svc.CreateMooring(ctx, h.tidA, `{"type":"Point","coordinates":[-70.1818,42.050]}`, nil, "available", nil, "A-BDOC", spatial.MooringFieldsInput{})
	if err != nil {
		t.Fatal(err)
	}
	mNilDoc, err := h.svc.CreateMooring(ctx, h.tidA, `{"type":"Point","coordinates":[-70.1822,42.050]}`, nil, "available", nil, "A-NDOC", spatial.MooringFieldsInput{})
	if err != nil {
		t.Fatal(err)
	}

	batchRes, err := h.svc.BulkCreateMooringInspections(ctx, h.tidA, h.adminA, spatial.BulkInspectionInput{
		Defaults: &spatial.BulkInspectionDefaults{
			InspectedAt:      &now,
			InspectorName:    &defName,
			Result:           &defRes,
			Notes:            &defNotes,
			ReportDocumentID: &docAdmin,
		},
		Items: []spatial.BulkInspectionItem{
			{MooringID: h.mooringA, ReportDocumentID: &docHolder},
			{MooringID: mRemoved.ID},
			{MooringID: mLegacyRemoved.ID},
			{MooringID: missingID},
			{MooringID: h.mooringB},
			{MooringID: mInService.ID, InspectedAt: &overrideTime, InspectorName: &overrideName, Result: &overrideRes, Notes: &overrideNotes, ClearReportDocumentID: true},
			{MooringID: mBadResult.ID, Result: &badResult},
			{MooringID: mNulName.ID, InspectorName: &nulName},
			{MooringID: mFuture.ID, InspectedAt: &future},
			{MooringID: mBadDoc.ID, ReportDocumentID: &docTenantB},
			{MooringID: mNilDoc.ID, ReportDocumentID: &nilUUID},
			{MooringID: mOutOfWater.ID},
		},
	})
	if err != nil {
		t.Fatalf("BulkCreateMooringInspections: %v", err)
	}
	if batchRes.SavedCount != 3 || batchRes.ErrorCount != 9 || len(batchRes.Results) != 12 {
		t.Fatalf("unexpected counts: saved=%d err=%d len=%d", batchRes.SavedCount, batchRes.ErrorCount, len(batchRes.Results))
	}

	// Verify saved items (0: mooringA, 5: mInService, 11: mOutOfWater).
	if batchRes.Results[0].Status != spatial.BulkInspectionStatusSaved ||
		batchRes.Results[0].Inspection == nil ||
		batchRes.Results[0].Inspection.ReportDocumentID == nil ||
		*batchRes.Results[0].Inspection.ReportDocumentID != docHolder ||
		batchRes.Results[0].Summary == nil ||
		!batchRes.Results[0].Summary.Passed {
		t.Fatalf("unexpected result[0]: %+v", batchRes.Results[0])
	}
	if batchRes.Results[5].Status != spatial.BulkInspectionStatusSaved ||
		batchRes.Results[5].Inspection == nil ||
		batchRes.Results[5].Inspection.InspectorName != overrideName ||
		batchRes.Results[5].Inspection.Result != overrideRes ||
		batchRes.Results[5].Inspection.Notes != overrideNotes ||
		batchRes.Results[5].Inspection.ReportDocumentID != nil ||
		batchRes.Results[5].Summary == nil ||
		batchRes.Results[5].Summary.Passed {
		t.Fatalf("unexpected result[5]: %+v", batchRes.Results[5])
	}
	if batchRes.Results[11].Status != spatial.BulkInspectionStatusSaved ||
		batchRes.Results[11].Inspection == nil ||
		batchRes.Results[11].Inspection.ReportDocumentID == nil ||
		*batchRes.Results[11].Inspection.ReportDocumentID != docAdmin {
		t.Fatalf("unexpected result[11]: %+v", batchRes.Results[11])
	}

	// Verify missing vs cross-tenant mooring errors do not leak existence.
	if batchRes.Results[3].Status != spatial.BulkInspectionStatusError ||
		batchRes.Results[4].Status != spatial.BulkInspectionStatusError ||
		batchRes.Results[3].Error != batchRes.Results[4].Error ||
		batchRes.Results[3].Field != "mooringId" ||
		batchRes.Results[4].Field != "mooringId" {
		t.Fatalf("cross-tenant mooring error leaked: missing=%+v cross=%+v", batchRes.Results[3], batchRes.Results[4])
	}

	// Verify removed, invalid input, and document error fields.
	expectedErrFields := map[int]string{
		1:  "mooringId",
		2:  "mooringId",
		6:  "result",
		7:  "inspectorName",
		8:  "inspectedAt",
		9:  "reportDocumentId",
		10: "reportDocumentId",
	}
	for idx, wantField := range expectedErrFields {
		r := batchRes.Results[idx]
		if r.Status != spatial.BulkInspectionStatusError || r.Field != wantField || r.Error == "" {
			t.Fatalf("result[%d] got %+v, want error on field %q", idx, r, wantField)
		}
	}

	// Unselected mooring and failed moorings have zero inspections.
	for _, id := range []uuid.UUID{mUntouched.ID, mRemoved.ID, mLegacyRemoved.ID, mBadResult.ID, mNulName.ID, mFuture.ID, mBadDoc.ID, mNilDoc.ID} {
		list, err := h.svc.ListMooringInspections(ctx, h.tidA, id, true)
		if err != nil {
			t.Fatalf("ListMooringInspections(%s): %v", id, err)
		}
		if len(list) != 0 {
			t.Fatalf("expected 0 inspections on %s, got %d", id, len(list))
		}
	}

	// Audit + feed rows match exactly the 3 saved inspections.
	var auditCount, feedCount int
	if err := h.superPool.QueryRow(ctx, `
		SELECT count(*) FROM admin_audit_log WHERE tenant_id = $1 AND action = 'mooring.inspection.recorded'`,
		h.tidA).Scan(&auditCount); err != nil || auditCount != 3 {
		t.Fatalf("expected 3 audit rows, got %d (err=%v)", auditCount, err)
	}
	if err := h.superPool.QueryRow(ctx, `
		SELECT count(*) FROM activity_feed WHERE tenant_id = $1 AND kind = 'mooring.inspection_recorded'`,
		h.tidA).Scan(&feedCount); err != nil || feedCount != 3 {
		t.Fatalf("expected 3 feed rows, got %d (err=%v)", feedCount, err)
	}

	// Mooring Servicer seam (#44): fail-closed when checker is nil, partial success when assigned.
	servicerIdentID := uuid.New()
	if _, err := h.superPool.Exec(ctx, `
		WITH i AS (
			INSERT INTO identities (id, display_name) VALUES ($1, 'Cape Servicer')
		)
		INSERT INTO identity_emails (identity_id, email, is_primary)
		VALUES ($1, 'servicer@towna.test', true)`,
		servicerIdentID); err != nil {
		t.Fatalf("insert servicer identity: %v", err)
	}
	docServicer := uuid.New()
	if _, err := h.superPool.Exec(ctx, `
		INSERT INTO documents (id, identity_id, tenant_id, storage_key, original_filename, content_type, size_bytes)
		VALUES ($1, $2, $3, 'docs/servicer.pdf', 'servicer.pdf', 'application/pdf', 100)`,
		docServicer, servicerIdentID, h.tidA); err != nil {
		t.Fatalf("insert servicer doc: %v", err)
	}
	servicerA := &auth.Identity{
		IdentityID:  servicerIdentID,
		Email:       "servicer@towna.test",
		DisplayName: "Cape Servicer",
		TenantID:    h.tidA,
		Role:        spatial.RoleServicer,
	}
	servicerWrongTenant := &auth.Identity{
		IdentityID:  servicerIdentID,
		Email:       "servicer@towna.test",
		DisplayName: "Cape Servicer",
		TenantID:    h.tidB,
		Role:        spatial.RoleServicer,
	}

	// 1. Fail-closed when ServicerAssignmentChecker == nil.
	if _, err := h.svc.BulkCreateMooringInspections(ctx, h.tidA, servicerA, spatial.BulkInspectionInput{
		Defaults: &spatial.BulkInspectionDefaults{InspectedAt: &now, InspectorName: &defName, Result: &defRes},
		Items:    []spatial.BulkInspectionItem{{MooringID: h.mooringA}},
	}); !errors.Is(err, spatial.ErrForbidden) {
		t.Fatalf("expected ErrForbidden when servicerChecker is nil, got %v", err)
	}

	// 2. Wire checker assigning servicerA to mooringA and mRemoved (mOutOfWater is unassigned).
	h.svc.SetServicerChecker(spatial.ServicerAssignmentFunc(func(_ context.Context, tid uuid.UUID, actor *auth.Identity, mooringID uuid.UUID) (bool, error) {
		if tid != h.tidA || actor == nil || actor.IdentityID != servicerIdentID {
			return false, nil
		}
		return mooringID == h.mooringA || mooringID == mRemoved.ID, nil
	}))
	t.Cleanup(func() { h.svc.SetServicerChecker(nil) })

	// Cross-tenant servicer and unassigned resident are still rejected with ErrForbidden.
	if _, err := h.svc.BulkCreateMooringInspections(ctx, h.tidA, servicerWrongTenant, spatial.BulkInspectionInput{
		Defaults: &spatial.BulkInspectionDefaults{InspectedAt: &now, InspectorName: &defName, Result: &defRes},
		Items:    []spatial.BulkInspectionItem{{MooringID: h.mooringA}},
	}); !errors.Is(err, spatial.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for cross-tenant servicer, got %v", err)
	}
	if _, err := h.svc.BulkCreateMooringInspections(ctx, h.tidA, h.holderA, spatial.BulkInspectionInput{
		Defaults: &spatial.BulkInspectionDefaults{InspectedAt: &now, InspectorName: &defName, Result: &defRes},
		Items:    []spatial.BulkInspectionItem{{MooringID: h.mooringA}},
	}); !errors.Is(err, spatial.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for resident even with checker wired, got %v", err)
	}

	// 3. Assigned servicer cannot attach holder/owner/admin private documents; own document succeeds.
	servRes, err := h.svc.BulkCreateMooringInspections(ctx, h.tidA, servicerA, spatial.BulkInspectionInput{
		Defaults: &spatial.BulkInspectionDefaults{
			InspectedAt:   &now,
			InspectorName: &defName,
			Result:        &defRes,
		},
		Items: []spatial.BulkInspectionItem{
			// Assigned mooring with servicer's own doc -> saved
			{MooringID: h.mooringA, ReportDocumentID: &docServicer},
			// Unassigned mooring -> per-mooring error on mooringId
			{MooringID: mOutOfWater.ID, ReportDocumentID: &docServicer},
			// Assigned removed mooring -> still excluded on mooringId
			{MooringID: mRemoved.ID, ReportDocumentID: &docServicer},
			// Assigned mooring attempting to attach holder's private document -> error on reportDocumentId
			{MooringID: mInService.ID}, // Wait: unassigned; let's check holder doc on assigned mooringA below!
		},
	})
	if err != nil {
		t.Fatalf("servicer BulkCreateMooringInspections: %v", err)
	}
	if servRes.SavedCount != 1 || servRes.ErrorCount != 3 ||
		servRes.Results[0].Status != spatial.BulkInspectionStatusSaved ||
		servRes.Results[1].Field != "mooringId" ||
		servRes.Results[2].Field != "mooringId" ||
		servRes.Results[3].Field != "mooringId" {
		t.Fatalf("unexpected servicer batch outcome: %+v", servRes)
	}
	if servRes.Results[0].Inspection.RecordedByUserID != nil ||
		servRes.Results[0].Inspection.RecordedByIdentityID == nil ||
		*servRes.Results[0].Inspection.RecordedByIdentityID != servicerIdentID {
		t.Fatalf("unexpected servicer attribution: %+v", servRes.Results[0].Inspection)
	}

	// Assigned servicer attempting to attach holder's or admin's document on assigned mooringA must fail identically to missing doc.
	docLeakCheck, err := h.svc.BulkCreateMooringInspections(ctx, h.tidA, servicerA, spatial.BulkInspectionInput{
		Defaults: &spatial.BulkInspectionDefaults{
			InspectedAt:   &now,
			InspectorName: &defName,
			Result:        &defRes,
		},
		Items: []spatial.BulkInspectionItem{
			{MooringID: h.mooringA, ReportDocumentID: &docHolder},
		},
	})
	if err != nil {
		t.Fatalf("servicer doc check: %v", err)
	}
	if docLeakCheck.SavedCount != 0 || docLeakCheck.ErrorCount != 1 ||
		docLeakCheck.Results[0].Status != spatial.BulkInspectionStatusError ||
		docLeakCheck.Results[0].Field != "reportDocumentId" ||
		docLeakCheck.Results[0].Error != "Choose a valid report document for this mooring." {
		t.Fatalf("servicer must be blocked from attaching holder's document, got %+v", docLeakCheck)
	}
}

func ptrUUID(id uuid.UUID) *uuid.UUID {
	return &id
}

type spyMooringBlobStore struct {
	inner     storage.Store
	keys      map[string]bool
	failPutAt int
	puts      int
}

func (s *spyMooringBlobStore) Put(ctx context.Context, key string, r io.Reader, size int64) error {
	s.puts++
	if s.failPutAt > 0 && s.puts == s.failPutAt {
		return errors.New("injected blob put error")
	}
	if err := s.inner.Put(ctx, key, r, size); err != nil {
		return err
	}
	s.keys[key] = true
	return nil
}

func (s *spyMooringBlobStore) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	return s.inner.Get(ctx, key)
}

func (s *spyMooringBlobStore) Delete(ctx context.Context, key string) error {
	delete(s.keys, key)
	return s.inner.Delete(ctx, key)
}

func makeInspectionTestJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	im := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			im.Set(x, y, color.RGBA{uint8(x), uint8(y), 140, 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, im, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestMooringPhotoUploadCaptionAndCleanup(t *testing.T) {
	ctx := context.Background()
	h := setupInspectionHarness(t)
	jpg := makeInspectionTestJPEG(t, 1200, 800)

	// Without a blob store, UploadMooringPhoto and OpenMooringPhotoBlob fail explicitly.
	if _, err := h.svc.UploadMooringPhoto(ctx, h.tidA, h.mooringA, h.adminA, spatial.UploadMooringPhotoInput{
		Kind: spatial.MooringPhotoKindHardware, ContentType: "image/jpeg", Data: jpg,
	}); !errors.Is(err, spatial.ErrMooringNoStore) {
		t.Fatalf("expected ErrMooringNoStore, got %v", err)
	}

	innerBlob, err := storage.New(config.Config{StagingDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	spy := &spyMooringBlobStore{inner: innerBlob, keys: map[string]bool{}}
	h.svc.SetBlob(spy)

	// Thumbnail Put failure cleans up the already-uploaded original blob.
	spy.failPutAt = 2
	if _, err := h.svc.UploadMooringPhoto(ctx, h.tidA, h.mooringA, h.adminA, spatial.UploadMooringPhotoInput{
		Kind: spatial.MooringPhotoKindHardware, ContentType: "image/jpeg", Data: jpg,
	}); err == nil {
		t.Fatal("expected error when thumbnail Put fails")
	}
	if len(spy.keys) != 0 {
		t.Fatalf("expected zero orphaned keys after thumbnail failure, got %v", spy.keys)
	}
	spy.failPutAt = 0

	// Failed DB transaction (missing inspectionId or foreign mooring) deletes both original and thumbnail blobs.
	missingID := uuid.New()
	if _, err := h.svc.UploadMooringPhoto(ctx, h.tidA, h.mooringA, h.adminA, spatial.UploadMooringPhotoInput{
		InspectionID: &missingID,
		Kind:         spatial.MooringPhotoKindInspection,
		ContentType:  "image/jpeg",
		Data:         jpg,
	}); !errors.Is(err, spatial.ErrInspectionNotFound) {
		t.Fatalf("expected ErrInspectionNotFound, got %v", err)
	}
	if len(spy.keys) != 0 {
		t.Fatalf("expected zero orphaned keys after DB tx rollback, got %v", spy.keys)
	}

	// Successful upload creates original + <=480px JPEG thumbnail and persists metadata.
	uploaded, err := h.svc.UploadMooringPhoto(ctx, h.tidA, h.mooringA, h.adminA, spatial.UploadMooringPhotoInput{
		Kind:        spatial.MooringPhotoKindHardware,
		ContentType: "image/jpeg",
		Data:        jpg,
		Caption:     "  Pennant line  ",
	})
	if err != nil {
		t.Fatalf("UploadMooringPhoto: %v", err)
	}
	if uploaded.Width != 1200 || uploaded.Height != 800 || uploaded.Caption != "Pennant line" || len(spy.keys) != 2 {
		t.Fatalf("unexpected uploaded photo: %+v keys=%v", uploaded, spy.keys)
	}
	rc, ct, err := h.svc.OpenMooringPhotoBlob(ctx, uploaded, "thumb")
	if err != nil {
		t.Fatalf("OpenMooringPhotoBlob thumb: %v", err)
	}
	cfg, _, decErr := image.DecodeConfig(rc)
	_ = rc.Close()
	if decErr != nil || ct != "image/jpeg" || cfg.Width != 480 || cfg.Height != 320 {
		t.Fatalf("unexpected thumb: ct=%s cfg=%+v err=%v", ct, cfg, decErr)
	}

	// Caption update validates input, checks authorization/tenant, and writes audit + feed.
	if _, err := h.svc.UpdateMooringPhotoCaption(ctx, h.tidA, h.mooringA, uploaded.ID, h.holderA, "x"); !errors.Is(err, spatial.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for resident caption update, got %v", err)
	}
	if _, err := h.svc.UpdateMooringPhotoCaption(ctx, h.tidA, h.mooringA, uploaded.ID, h.adminA, strings.Repeat("c", 301)); !errors.Is(err, spatial.ErrInvalidMooring) {
		t.Fatalf("expected ErrInvalidMooring for long caption, got %v", err)
	}
	if _, err := h.svc.UpdateMooringPhotoCaption(ctx, h.tidB, h.mooringA, uploaded.ID, h.adminB, "Cross-town"); !errors.Is(err, spatial.ErrMooringNotFound) {
		t.Fatalf("expected ErrMooringNotFound for cross-tenant caption update, got %v", err)
	}
	updated, err := h.svc.UpdateMooringPhotoCaption(ctx, h.tidA, h.mooringA, uploaded.ID, h.adminA, "  New shackle caption  ")
	if err != nil || updated.Caption != "New shackle caption" {
		t.Fatalf("UpdateMooringPhotoCaption: got=%+v err=%v", updated, err)
	}
	var updatedFeedCount int
	if err := h.superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE tenant_id=$1 AND mooring_id=$2 AND kind='mooring.photo_updated'`, h.tidA, h.mooringA).Scan(&updatedFeedCount); err != nil || updatedFeedCount != 1 {
		t.Fatalf("expected 1 mooring.photo_updated feed row, got %d (err=%v)", updatedFeedCount, err)
	}

	// Soft-deleted photo rejects caption update and is only accessible via GetArchivedMooringPhoto.
	if _, _, err := h.svc.DeleteMooringPhoto(ctx, h.tidA, h.mooringA, uploaded.ID, h.adminA); err != nil {
		t.Fatalf("DeleteMooringPhoto: %v", err)
	}
	if _, err := h.svc.UpdateMooringPhotoCaption(ctx, h.tidA, h.mooringA, uploaded.ID, h.adminA, "After delete"); !errors.Is(err, spatial.ErrMooringPhotoNotFound) {
		t.Fatalf("expected ErrMooringPhotoNotFound updating deleted photo, got %v", err)
	}
	if _, err := h.svc.GetArchivedMooringPhoto(ctx, h.tidA, h.mooringA, uploaded.ID, h.holderA); !errors.Is(err, spatial.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for resident GetArchivedMooringPhoto, got %v", err)
	}
	if arch, err := h.svc.GetArchivedMooringPhoto(ctx, h.tidA, h.mooringA, uploaded.ID, h.adminA); err != nil || arch.ID != uploaded.ID || arch.RemovedAt == nil {
		t.Fatalf("GetArchivedMooringPhoto: got=%+v err=%v", arch, err)
	}
}
