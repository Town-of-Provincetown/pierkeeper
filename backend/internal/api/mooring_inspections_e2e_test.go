package api_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

func TestMooringInspectionsE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	ctx := context.Background()

	anon := e.anon(t, ptown)
	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	// Lookup Boss Admin's identity_id for document ownership & attribution assertions.
	var bossIdentID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `SELECT identity_id FROM users WHERE id = $1`, e.ownerID).Scan(&bossIdentID); err != nil {
		t.Fatalf("boss identity_id: %v", err)
	}

	// Create a second town (glou), a resident holder, a stranger resident, and a Superuser.
	hash, err := auth.Hash("testpassword12")
	if err != nil {
		t.Fatal(err)
	}
	var tidB uuid.UUID
	if err := e.superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('glou', 'Gloucester') RETURNING id`).Scan(&tidB); err != nil {
		t.Fatalf("insert glou: %v", err)
	}
	var adminBIdentID, adminBUserID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `
		WITH i AS (INSERT INTO identities (password_hash, display_name, is_platform_admin, status)
		VALUES ($1, 'Glou Admin', false, 'active') RETURNING id),
		e AS (INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'boss@glou.test', true, now() FROM i)
		SELECT id FROM i`, hash).Scan(&adminBIdentID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, 'boss@glou.test', 'admin', 'active') RETURNING id`, tidB, adminBIdentID).Scan(&adminBUserID); err != nil {
		t.Fatal(err)
	}

	var holderIdentID, holderUserID, strangerIdentID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `
		WITH i AS (INSERT INTO identities (password_hash, display_name, is_platform_admin, status)
		VALUES ($1, 'Holder Harry', false, 'active') RETURNING id),
		e AS (INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'holder@ptown.test', true, now() FROM i)
		SELECT id FROM i`, hash).Scan(&holderIdentID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, 'holder@ptown.test', 'user', 'active') RETURNING id`, e.tenantID, holderIdentID).Scan(&holderUserID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `
		WITH i AS (INSERT INTO identities (password_hash, display_name, is_platform_admin, status)
		VALUES ($1, 'Stranger Sam', false, 'active') RETURNING id),
		e AS (INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'stranger@ptown.test', true, now() FROM i)
		SELECT id FROM i`, hash).Scan(&strangerIdentID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, 'stranger@ptown.test', 'user', 'active')`, e.tenantID, strangerIdentID); err != nil {
		t.Fatal(err)
	}

	var superIdentID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `
		WITH i AS (INSERT INTO identities (password_hash, display_name, is_platform_admin, status)
		VALUES ($1, 'Olive Ops', true, 'active') RETURNING id),
		e AS (INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'ops@harbor.app', true, now() FROM i)
		SELECT id FROM i`, hash).Scan(&superIdentID); err != nil {
		t.Fatal(err)
	}

	resident := e.client(t, ptown)
	resident.ensureCSRF()
	if r := resident.post("/api/v1/auth/login", obj("email", "holder@ptown.test", "password", "testpassword12")); r.StatusCode != 200 {
		t.Fatalf("resident login: %d", r.StatusCode)
	}
	adminB := e.client(t, "glou")
	adminB.ensureCSRF()
	if r := adminB.post("/api/v1/auth/login", obj("email", "boss@glou.test", "password", "testpassword12")); r.StatusCode != 200 {
		t.Fatalf("adminB login: %d", r.StatusCode)
	}

	// Seed moorings in ptown (M1 assigned to holder, M2 available) and glou (MB).
	var m1, m2 api.Mooring
	decodeStatus(t, admin.post("/api/v1/admin/moorings", obj(
		"geom", obj("type", "Point", "coordinates", []float64{-70.180, 42.050}),
		"status", "assigned",
		"ownerUserId", holderUserID.String(),
		"label", "M-1",
	)), 200, &m1)
	decodeStatus(t, admin.post("/api/v1/admin/moorings", obj(
		"geom", obj("type", "Point", "coordinates", []float64{-70.181, 42.051}),
		"status", "available",
		"label", "M-2",
	)), 200, &m2)
	var mB api.Mooring
	decodeStatus(t, adminB.post("/api/v1/admin/moorings", obj(
		"geom", obj("type", "Point", "coordinates", []float64{-70.660, 42.610}),
		"status", "available",
		"label", "G-1",
	)), 200, &mB)

	// Seed documents: admin-owned, holder-owned, stranger-owned, and Town B document.
	docAdmin, docHolder, docStranger, docTenantB := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO documents (id, identity_id, tenant_id, storage_key, original_filename, content_type, size_bytes) VALUES
			($1, $5, $9,  'docs/admin.pdf', 'admin-report.pdf', 'application/pdf', 1024),
			($2, $6, $9,  'docs/holder.pdf', 'holder-report.pdf', 'application/pdf', 1024),
			($3, $7, $9,  'docs/stranger.pdf', 'stranger-report.pdf', 'application/pdf', 1024),
			($4, $8, $10, 'docs/glou.pdf', 'glou-report.pdf', 'application/pdf', 1024)`,
		docAdmin, docHolder, docStranger, docTenantB,
		bossIdentID, holderIdentID, strangerIdentID, adminBIdentID,
		e.tenantID, tidB,
	); err != nil {
		t.Fatalf("insert documents: %v", err)
	}

	m1Path := "/api/v1/admin/moorings/" + m1.Id.String() + "/inspections"

	// 1. Auth gates: unauthenticated (401), resident (403), cross-town admin (403).
	if r := anon.get(m1Path); r.StatusCode != 401 {
		t.Fatalf("anon GET inspections = %d, want 401", r.StatusCode)
	}
	if r := anon.post(m1Path, obj("inspectedAt", "2026-12-01T12:00:00Z", "inspectorName", "Diver Pat", "result", "pass")); r.StatusCode != 401 {
		t.Fatalf("anon POST inspection = %d, want 401", r.StatusCode)
	}
	if r := resident.get(m1Path); r.StatusCode != 403 {
		t.Fatalf("resident GET inspections = %d, want 403", r.StatusCode)
	}
	if r := resident.post(m1Path, obj("inspectedAt", "2026-12-01T12:00:00Z", "inspectorName", "Diver Pat", "result", "pass")); r.StatusCode != 403 {
		t.Fatalf("resident POST inspection = %d, want 403", r.StatusCode)
	}
	if r := resident.post(m1Path+"/"+uuid.NewString()+"/correct", obj("inspectedAt", "2026-12-01T12:00:00Z", "inspectorName", "Diver Pat", "result", "pass")); r.StatusCode != 403 {
		t.Fatalf("resident POST correct = %d, want 403", r.StatusCode)
	}
	adminBAtPtown := *adminB
	adminBAtPtown.base = "http://harbor.app/ptown"
	if r := adminBAtPtown.get(m1Path); r.StatusCode != 403 {
		t.Fatalf("cross-town admin GET ptown inspections = %d, want 403", r.StatusCode)
	}

	// 2. Cross-tenant mooring IDs return 404 (never leaking existence), and invalid UUIDs return 400.
	mBPath := "/api/v1/admin/moorings/" + mB.Id.String() + "/inspections"
	if r := admin.get(mBPath); r.StatusCode != 404 {
		t.Fatalf("cross-tenant GET inspections = %d, want 404", r.StatusCode)
	}
	if r := admin.post(mBPath, obj("inspectedAt", "2026-12-01T12:00:00Z", "inspectorName", "Diver Pat", "result", "pass")); r.StatusCode != 404 {
		t.Fatalf("cross-tenant POST inspection = %d, want 404", r.StatusCode)
	}
	if r := admin.get("/api/v1/admin/moorings/not-a-uuid/inspections"); r.StatusCode != 400 {
		t.Fatalf("invalid mooring UUID GET = %d, want 400", r.StatusCode)
	}
	if r := admin.post("/api/v1/admin/moorings/"+m1.Id.String()+"/inspections/not-a-uuid/correct", obj("inspectedAt", "2026-12-01T12:00:00Z", "inspectorName", "Diver Pat", "result", "pass")); r.StatusCode != 400 {
		t.Fatalf("invalid inspection UUID correct = %d, want 400", r.StatusCode)
	}

	// 3. Initial uninspected summary.
	var listRes api.MooringInspectionsResponse
	decodeStatus(t, admin.get(m1Path), 200, &listRes)
	if listRes.Summary.Status != api.MooringInspectionStatusUninspected ||
		listRes.Summary.Passed ||
		listRes.Summary.Compliant ||
		!listRes.Summary.Overdue ||
		listRes.Summary.IntervalMonths != 12 ||
		listRes.Summary.NextDueAt != nil ||
		listRes.Summary.Latest != nil ||
		len(listRes.Inspections) != 0 {
		t.Fatalf("unexpected initial summary: %+v", listRes)
	}

	// 4. Incomplete pass attempts, unknown/future dates, and missing/foreign reportDocumentId fail atomically with 400 ErrorResponse.
	futureTime := time.Now().UTC().Add(48 * time.Hour).Format(time.RFC3339)
	badPayloads := []struct {
		name  string
		body  map[string]any
		field string
	}{
		{"missing_date", obj("inspectorName", "Diver Pat", "result", "pass"), "inspectedAt"},
		{"blank_date", obj("inspectedAt", "  ", "inspectorName", "Diver Pat", "result", "pass"), "inspectedAt"},
		{"unknown_date", obj("inspectedAt", "unknown", "inspectorName", "Diver Pat", "result", "pass"), "inspectedAt"},
		{"zero_date", obj("inspectedAt", "0001-01-01T00:00:00Z", "inspectorName", "Diver Pat", "result", "pass"), "inspectedAt"},
		{"future_date", obj("inspectedAt", futureTime, "inspectorName", "Diver Pat", "result", "pass"), "inspectedAt"},
		{"blank_inspector", obj("inspectedAt", "2026-12-01T12:00:00Z", "inspectorName", "   ", "result", "pass"), "inspectorName"},
		{"nul_only_inspector", obj("inspectedAt", "2026-12-01T12:00:00Z", "inspectorName", "\x00", "result", "pass"), "inspectorName"},
		{"nul_in_inspector", obj("inspectedAt", "2026-12-01T12:00:00Z", "inspectorName", "Diver\x00Pat", "result", "pass"), "inspectorName"},
		{"nul_in_notes", obj("inspectedAt", "2026-12-01T12:00:00Z", "inspectorName", "Diver Pat", "result", "pass", "notes", "Chain\x00worn"), "notes"},
		{"invalid_result", obj("inspectedAt", "2026-12-01T12:00:00Z", "inspectorName", "Diver Pat", "result", "draft"), "result"},
		{"missing_doc", obj("inspectedAt", "2026-12-01T12:00:00Z", "inspectorName", "Diver Pat", "result", "pass", "reportDocumentId", uuid.NewString()), "reportDocumentId"},
		{"foreign_doc", obj("inspectedAt", "2026-12-01T12:00:00Z", "inspectorName", "Diver Pat", "result", "pass", "reportDocumentId", docTenantB.String()), "reportDocumentId"},
		{"stranger_doc", obj("inspectedAt", "2026-12-01T12:00:00Z", "inspectorName", "Diver Pat", "result", "pass", "reportDocumentId", docStranger.String()), "reportDocumentId"},
	}
	var missingDocMsg, foreignDocMsg string
	for _, tc := range badPayloads {
		r := admin.post(m1Path, tc.body)
		if r.StatusCode != 400 {
			t.Fatalf("%s status = %d, want 400", tc.name, r.StatusCode)
		}
		var er api.ErrorResponse
		decode(t, r, &er)
		if er.Field == nil || *er.Field != tc.field {
			t.Fatalf("%s field = %v, want %q (msg=%q)", tc.name, er.Field, tc.field, er.Message)
		}
		if tc.name == "missing_doc" {
			missingDocMsg = er.Message
		}
		if tc.name == "foreign_doc" {
			foreignDocMsg = er.Message
		}
	}
	if missingDocMsg != foreignDocMsg {
		t.Fatalf("foreign document error leaked existence: missing=%q foreign=%q", missingDocMsg, foreignDocMsg)
	}

	// Ensure none of the failed attempts were persisted.
	decodeStatus(t, admin.get(m1Path), 200, &listRes)
	if len(listRes.Inspections) != 0 || listRes.Summary.Status != api.MooringInspectionStatusUninspected {
		t.Fatalf("failed validation polluted inspections: %+v", listRes)
	}

	// 5. Record needs_work inspection with admin's reportDocumentId (date-only YYYY-MM-DD format).
	var rec1 api.MooringInspectionRecordResponse
	decodeStatus(t, admin.post(m1Path, obj(
		"inspectedAt", "2026-11-01",
		"inspectorName", "Diver Pat",
		"result", "needs_work",
		"notes", "Top chain worn",
		"reportDocumentId", docAdmin.String(),
	)), 200, &rec1)
	if rec1.Inspection.Result != api.MooringInspectionResultNeedsWork ||
		rec1.Inspection.ReportDocumentId == nil ||
		*rec1.Inspection.ReportDocumentId != docAdmin ||
		rec1.Summary.Status != api.MooringInspectionStatusNeedsWork ||
		rec1.Summary.Passed ||
		rec1.Summary.Compliant ||
		rec1.Summary.Overdue {
		t.Fatalf("unexpected needs_work record/summary: %+v", rec1)
	}

	// 6. Record fail inspection on M2 and confirm fail summary.
	var recFail api.MooringInspectionRecordResponse
	decodeStatus(t, admin.post("/api/v1/admin/moorings/"+m2.Id.String()+"/inspections", obj(
		"inspectedAt", time.Now().UTC().Add(-2*time.Hour).Format(time.RFC3339),
		"inspectorName", "Diver Pat",
		"result", "fail",
		"notes", "Missing swivel",
	)), 200, &recFail)
	if recFail.Summary.Status != api.MooringInspectionStatusFail || recFail.Summary.Passed || recFail.Summary.Compliant {
		t.Fatalf("unexpected fail summary: %+v", recFail.Summary)
	}

	// 7. Correct M1 inspection to pass using holder's reportDocumentId.
	// Cross-mooring correction and cross-tenant correction fail with 404.
	if r := admin.post("/api/v1/admin/moorings/"+m2.Id.String()+"/inspections/"+rec1.Inspection.Id.String()+"/correct", obj(
		"inspectedAt", time.Now().UTC().Add(-time.Hour).Format(time.RFC3339),
		"inspectorName", "Diver Pat",
		"result", "pass",
	)); r.StatusCode != 404 {
		t.Fatalf("cross-mooring correct = %d, want 404", r.StatusCode)
	}

	// Seed an inspection in Town B and confirm Town A admin gets 404 trying to correct it.
	var recB api.MooringInspectionRecordResponse
	decodeStatus(t, adminB.post("/api/v1/admin/moorings/"+mB.Id.String()+"/inspections", obj(
		"inspectedAt", time.Now().UTC().Add(-time.Hour).Format(time.RFC3339),
		"inspectorName", "Glou Diver",
		"result", "needs_work",
	)), 200, &recB)
	if r := admin.post(m1Path+"/"+recB.Inspection.Id.String()+"/correct", obj(
		"inspectedAt", time.Now().UTC().Format(time.RFC3339),
		"inspectorName", "Diver Pat",
		"result", "pass",
	)); r.StatusCode != 404 {
		t.Fatalf("cross-tenant inspectionId correct = %d, want 404", r.StatusCode)
	}

	// Invalid correction body leaves prior inspection active (atomic rollback).
	if r := admin.post(m1Path+"/"+rec1.Inspection.Id.String()+"/correct", obj(
		"inspectedAt", "unknown",
		"inspectorName", "Diver Pat",
		"result", "pass",
	)); r.StatusCode != 400 {
		t.Fatalf("invalid correction date = %d, want 400", r.StatusCode)
	}

	passTime := time.Now().UTC().Add(-30 * time.Minute).Truncate(time.Second)
	var corr1 api.MooringInspectionRecordResponse
	decodeStatus(t, admin.post(m1Path+"/"+rec1.Inspection.Id.String()+"/correct", obj(
		"inspectedAt", passTime.Format(time.RFC3339),
		"inspectorName", "Diver Pat",
		"result", "pass",
		"notes", "Chain replaced",
		"reportDocumentId", docHolder.String(),
	)), 200, &corr1)
	if corr1.Summary.Status != api.MooringInspectionStatusPass ||
		!corr1.Summary.Passed ||
		!corr1.Summary.Compliant ||
		corr1.Summary.Overdue ||
		corr1.Summary.NextDueAt == nil {
		t.Fatalf("unexpected compliant pass summary: %+v", corr1.Summary)
	}

	// Repeat correction on already-superseded inspection returns 409 Conflict.
	if r := admin.post(m1Path+"/"+rec1.Inspection.Id.String()+"/correct", obj(
		"inspectedAt", time.Now().UTC().Format(time.RFC3339),
		"inspectorName", "Diver Pat",
		"result", "pass",
	)); r.StatusCode != 409 {
		t.Fatalf("repeat correction = %d, want 409", r.StatusCode)
	}

	// List active only vs includeSuperseded=true.
	decodeStatus(t, admin.get(m1Path), 200, &listRes)
	if len(listRes.Inspections) != 1 || listRes.Inspections[0].Id != corr1.Inspection.Id {
		t.Fatalf("expected 1 active inspection, got %+v", listRes.Inspections)
	}
	var fullRes api.MooringInspectionsResponse
	decodeStatus(t, admin.get(m1Path+"?includeSuperseded=true"), 200, &fullRes)
	if len(fullRes.Inspections) != 2 {
		t.Fatalf("expected 2 total inspections with includeSuperseded=true, got %d", len(fullRes.Inspections))
	}
	if fullRes.Inspections[1].SupersededAt == nil || fullRes.Inspections[1].SupersededById == nil || *fullRes.Inspections[1].SupersededById != corr1.Inspection.Id {
		t.Fatalf("expected prior inspection superseded by %s, got %+v", corr1.Inspection.Id, fullRes.Inspections[1])
	}

	// 8. Overdue pass state: record a pass inspection 14 months ago on M2 (superseding fail).
	oldPassTime := time.Now().UTC().AddDate(0, -14, 0).Truncate(time.Second)
	var overdueCorr api.MooringInspectionRecordResponse
	decodeStatus(t, admin.post("/api/v1/admin/moorings/"+m2.Id.String()+"/inspections/"+recFail.Inspection.Id.String()+"/correct", obj(
		"inspectedAt", oldPassTime.Format(time.RFC3339),
		"inspectorName", "Diver Pat",
		"result", "pass",
	)), 200, &overdueCorr)
	if overdueCorr.Summary.Status != api.MooringInspectionStatusPass ||
		!overdueCorr.Summary.Passed ||
		!overdueCorr.Summary.Overdue ||
		overdueCorr.Summary.Compliant {
		t.Fatalf("expected passed=true overdue=true compliant=false, got %+v", overdueCorr.Summary)
	}

	// 9. Standing Superuser (no users row in ptown) + Superuser impersonation real-actor attribution!
	superTown := e.client(t, ptown)
	superTown.ensureCSRF()
	if r := superTown.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "testpassword12")); r.StatusCode != 200 {
		t.Fatalf("super login at town: %d", r.StatusCode)
	}
	var superRec api.MooringInspectionRecordResponse
	decodeStatus(t, superTown.post(m1Path, obj(
		"inspectedAt", time.Now().UTC().Add(-10*time.Minute).Format(time.RFC3339),
		"inspectorName", "Super Diver",
		"result", "pass",
	)), 200, &superRec)
	if superRec.Inspection.RecordedByUserId != nil ||
		superRec.Inspection.RecordedByIdentityId == nil ||
		*superRec.Inspection.RecordedByIdentityId != superIdentID {
		t.Fatalf("standing superuser attribution mismatch: %+v", superRec.Inspection)
	}

	// Superuser impersonating Boss Admin records an inspection on M2.
	superRoot := e.client(t, "")
	superRoot.ensureCSRF()
	if r := superRoot.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "testpassword12")); r.StatusCode != 200 {
		t.Fatalf("super login at root: %d", r.StatusCode)
	}
	if r := superRoot.post("/api/v1/admin/platform/people/"+bossIdentID.String()+"/impersonate", obj()); r.StatusCode != 200 {
		t.Fatalf("impersonate boss admin: %d", r.StatusCode)
	}
	impTown := *superRoot
	impTown.base = "http://harbor.app/ptown"
	var impRec api.MooringInspectionRecordResponse
	decodeStatus(t, impTown.post("/api/v1/admin/moorings/"+m2.Id.String()+"/inspections", obj(
		"inspectedAt", time.Now().UTC().Add(-5*time.Minute).Format(time.RFC3339),
		"inspectorName", "Impersonated Diver",
		"result", "pass",
	)), 200, &impRec)
	if impRec.Inspection.RecordedByUserId != nil ||
		impRec.Inspection.RecordedByIdentityId == nil ||
		*impRec.Inspection.RecordedByIdentityId != superIdentID {
		t.Fatalf("impersonated inspection must attribute real superuser identity and nil user_id, got %+v", impRec.Inspection)
	}

	// Verify admin_audit_log rows & impersonation email/identity attribution.
	var auditRecorded, auditCorrected, impAuditCount int
	if err := e.superPool.QueryRow(ctx, `
		SELECT count(*) FROM admin_audit_log WHERE tenant_id = $1 AND action = 'mooring.inspection.recorded'`,
		e.tenantID).Scan(&auditRecorded); err != nil || auditRecorded != 4 {
		t.Fatalf("expected 4 recorded audit rows, got %d (err=%v)", auditRecorded, err)
	}
	if err := e.superPool.QueryRow(ctx, `
		SELECT count(*) FROM admin_audit_log WHERE tenant_id = $1 AND action = 'mooring.inspection.corrected'`,
		e.tenantID).Scan(&auditCorrected); err != nil || auditCorrected != 2 {
		t.Fatalf("expected 2 corrected audit rows, got %d (err=%v)", auditCorrected, err)
	}
	if err := e.superPool.QueryRow(ctx, `
		SELECT count(*) FROM admin_audit_log
		WHERE tenant_id = $1 AND action = 'mooring.inspection.recorded'
		  AND actor_user_id IS NULL AND actor_identity_id = $2 AND actor_email = 'ops@harbor.app'
		  AND detail->>'inspectionId' = $3`,
		e.tenantID, superIdentID, impRec.Inspection.Id.String()).Scan(&impAuditCount); err != nil || impAuditCount != 1 {
		t.Fatalf("expected 1 impersonated audit row with real actor ops@harbor.app, got %d (err=%v)", impAuditCount, err)
	}

	// Verify Logbook (activity_feed) rows including impersonated "Olive Ops on behalf of Boss Admin".
	var feedPage struct {
		Items []api.ActivityItem `json:"items"`
	}
	decodeStatus(t, admin.get("/api/v1/admin/activity?limit=50"), 200, &feedPage)
	var foundRecorded, foundCorrected, foundImp bool
	for _, it := range feedPage.Items {
		if it.Kind == "mooring.inspection_recorded" {
			foundRecorded = true
			if it.Detail["inspection_id"] == impRec.Inspection.Id.String() {
				foundImp = true
				if it.ActorUserId != nil || it.ActorName != "Olive Ops" || !strings.Contains(it.Summary, "Olive Ops on behalf of Boss Admin") {
					t.Fatalf("impersonated Logbook entry mismatch: %+v", it)
				}
			}
		}
		if it.Kind == "mooring.inspection_corrected" {
			foundCorrected = true
		}
	}
	if !foundRecorded || !foundCorrected || !foundImp {
		t.Fatalf("missing Logbook rows: recorded=%v corrected=%v imp=%v", foundRecorded, foundCorrected, foundImp)
	}

	// Verify report download authorization via /api/v1/admin/documents/{id}.
	var uploadedReport struct {
		Id string `json:"id"`
	}
	reportBytes := []byte("%PDF-1.4 mooring inspection report")
	decodeStatus(t, uploadDoc(admin, "application/pdf", "inspection-report.pdf", reportBytes, nil), 200, &uploadedReport)
	var unreferencedDoc struct {
		Id string `json:"id"`
	}
	decodeStatus(t, uploadDoc(admin, "application/pdf", "unreferenced.pdf", []byte("%PDF-1.4 unreferenced"), nil), 200, &unreferencedDoc)
	var recReport api.MooringInspectionRecordResponse
	decodeStatus(t, admin.post(m1Path, obj(
		"inspectedAt", time.Now().UTC().Format(time.RFC3339),
		"inspectorName", "Report Diver",
		"result", "pass",
		"reportDocumentId", uploadedReport.Id,
	)), 200, &recReport)
	if dl := admin.get("/api/v1/admin/documents/" + uploadedReport.Id); dl.StatusCode != 200 {
		t.Fatalf("admin inspection report download = %d, want 200", dl.StatusCode)
	} else {
		dl.Body.Close()
	}
	if dl := anon.get("/api/v1/admin/documents/" + uploadedReport.Id); dl.StatusCode != 401 {
		t.Fatalf("anon inspection report download = %d, want 401", dl.StatusCode)
	}
	if dl := resident.get("/api/v1/admin/documents/" + uploadedReport.Id); dl.StatusCode != 403 {
		t.Fatalf("resident inspection report download = %d, want 403", dl.StatusCode)
	}
	if dl := adminBAtPtown.get("/api/v1/admin/documents/" + uploadedReport.Id); dl.StatusCode != 403 {
		t.Fatalf("cross-town admin at ptown report download = %d, want 403", dl.StatusCode)
	}
	if dl := adminB.get("/api/v1/admin/documents/" + uploadedReport.Id); dl.StatusCode != 404 {
		t.Fatalf("foreign town inspection report download = %d, want 404", dl.StatusCode)
	}
	if dl := admin.get("/api/v1/admin/documents/" + unreferencedDoc.Id); dl.StatusCode != 404 {
		t.Fatalf("unreferenced document download = %d, want 404", dl.StatusCode)
	}

	// Confirm stopping impersonation works cleanly (sanity check).
	if r := superRoot.post("/api/v1/auth/impersonation/stop", obj()); r.StatusCode != http.StatusOK {
		t.Fatalf("stop impersonation = %d, want 200", r.StatusCode)
	}
}

func TestMooringInspectionConcurrentCorrectE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"

	admin1 := e.client(t, ptown)
	admin1.ensureCSRF()
	if r := admin1.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin1 login: %d", r.StatusCode)
	}
	admin2 := e.client(t, ptown)
	admin2.ensureCSRF()
	if r := admin2.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin2 login: %d", r.StatusCode)
	}

	var m api.Mooring
	decodeStatus(t, admin1.post("/api/v1/admin/moorings", obj(
		"geom", obj("type", "Point", "coordinates", []float64{-70.180, 42.050}),
		"status", "available",
		"label", "RACE-1",
	)), 200, &m)

	var base api.MooringInspectionRecordResponse
	decodeStatus(t, admin1.post("/api/v1/admin/moorings/"+m.Id.String()+"/inspections", obj(
		"inspectedAt", time.Now().UTC().Add(-2*time.Hour).Format(time.RFC3339),
		"inspectorName", "Diver Pat",
		"result", "needs_work",
	)), 200, &base)

	correctPath := "/api/v1/admin/moorings/" + m.Id.String() + "/inspections/" + base.Inspection.Id.String() + "/correct"
	payload := obj(
		"inspectedAt", time.Now().UTC().Add(-time.Minute).Format(time.RFC3339),
		"inspectorName", "Diver Pat",
		"result", "pass",
	)

	start := make(chan struct{})
	statuses := make(chan int, 2)
	run := func(c *client) {
		<-start
		r := c.post(correctPath, payload)
		_ = r.Body.Close()
		statuses <- r.StatusCode
	}
	go run(admin1)
	go run(admin2)
	close(start)

	s1, s2 := <-statuses, <-statuses
	if !((s1 == 200 && s2 == 409) || (s1 == 409 && s2 == 200)) {
		t.Fatalf("expected one 200 and one 409 on concurrent correction, got %d and %d", s1, s2)
	}

	var listRes api.MooringInspectionsResponse
	decodeStatus(t, admin1.get("/api/v1/admin/moorings/"+m.Id.String()+"/inspections?includeSuperseded=true"), 200, &listRes)
	if len(listRes.Inspections) != 2 {
		t.Fatalf("expected exactly 2 inspection rows (1 active + 1 superseded), got %d", len(listRes.Inspections))
	}
}

func TestBulkMooringInspectionsE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	ctx := context.Background()

	anon := e.anon(t, ptown)
	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	var bossIdentID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `SELECT identity_id FROM users WHERE id = $1`, e.ownerID).Scan(&bossIdentID); err != nil {
		t.Fatalf("boss identity_id: %v", err)
	}

	hash, err := auth.Hash("testpassword12")
	if err != nil {
		t.Fatal(err)
	}
	var tidB uuid.UUID
	if err := e.superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('glou-bulk', 'Gloucester Bulk') RETURNING id`).Scan(&tidB); err != nil {
		t.Fatalf("insert glou-bulk: %v", err)
	}
	var adminBIdentID, holderIdentID, holderUserID, strangerIdentID, superIdentID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `
		WITH i AS (INSERT INTO identities (password_hash, display_name, is_platform_admin, status)
		VALUES ($1, 'Glou Admin', false, 'active') RETURNING id),
		e AS (INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'boss@glou-bulk.test', true, now() FROM i)
		SELECT id FROM i`, hash).Scan(&adminBIdentID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, 'boss@glou-bulk.test', 'admin', 'active')`, tidB, adminBIdentID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `
		WITH i AS (INSERT INTO identities (password_hash, display_name, is_platform_admin, status)
		VALUES ($1, 'Holder Harry', false, 'active') RETURNING id),
		e AS (INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'holder-bulk@ptown.test', true, now() FROM i)
		SELECT id FROM i`, hash).Scan(&holderIdentID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, 'holder-bulk@ptown.test', 'user', 'active') RETURNING id`, e.tenantID, holderIdentID).Scan(&holderUserID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `
		WITH i AS (INSERT INTO identities (password_hash, display_name, is_platform_admin, status)
		VALUES ($1, 'Stranger Sam', false, 'active') RETURNING id),
		e AS (INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'stranger-bulk@ptown.test', true, now() FROM i)
		SELECT id FROM i`, hash).Scan(&strangerIdentID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, 'stranger-bulk@ptown.test', 'user', 'active')`, e.tenantID, strangerIdentID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `
		WITH i AS (INSERT INTO identities (password_hash, display_name, is_platform_admin, status)
		VALUES ($1, 'Olive Ops', true, 'active') RETURNING id),
		e AS (INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'ops-bulk@harbor.app', true, now() FROM i)
		SELECT id FROM i`, hash).Scan(&superIdentID); err != nil {
		t.Fatal(err)
	}

	resident := e.client(t, ptown)
	resident.ensureCSRF()
	if r := resident.post("/api/v1/auth/login", obj("email", "holder-bulk@ptown.test", "password", "testpassword12")); r.StatusCode != 200 {
		t.Fatalf("resident login: %d", r.StatusCode)
	}
	adminB := e.client(t, "glou-bulk")
	adminB.ensureCSRF()
	if r := adminB.post("/api/v1/auth/login", obj("email", "boss@glou-bulk.test", "password", "testpassword12")); r.StatusCode != 200 {
		t.Fatalf("adminB login: %d", r.StatusCode)
	}

	// Seed moorings in ptown and one foreign mooring in glou-bulk.
	var m1, m2, m3, mRemoved, mBadDoc, mBadDate, mNul, mIncomplete, mUntouched, mB api.Mooring
	decodeStatus(t, admin.post("/api/v1/admin/moorings", obj(
		"geom", obj("type", "Point", "coordinates", []float64{-70.180, 42.050}),
		"status", "assigned", "physicalState", "set_in_service", "ownerUserId", holderUserID.String(), "label", "B-1",
	)), 200, &m1)
	decodeStatus(t, admin.post("/api/v1/admin/moorings", obj(
		"geom", obj("type", "Point", "coordinates", []float64{-70.181, 42.050}),
		"status", "available", "physicalState", "set_in_service", "label", "B-2",
	)), 200, &m2)
	decodeStatus(t, admin.post("/api/v1/admin/moorings", obj(
		"geom", obj("type", "Point", "coordinates", []float64{-70.182, 42.050}),
		"status", "available", "physicalState", "damaged", "label", "B-3",
	)), 200, &m3)
	decodeStatus(t, admin.post("/api/v1/admin/moorings", obj(
		"geom", obj("type", "Point", "coordinates", []float64{-70.183, 42.050}),
		"status", "inactive", "physicalState", "removed", "label", "B-REM",
	)), 200, &mRemoved)
	decodeStatus(t, admin.post("/api/v1/admin/moorings", obj(
		"geom", obj("type", "Point", "coordinates", []float64{-70.184, 42.050}),
		"status", "available", "physicalState", "set_in_service", "label", "B-BDOC",
	)), 200, &mBadDoc)
	decodeStatus(t, admin.post("/api/v1/admin/moorings", obj(
		"geom", obj("type", "Point", "coordinates", []float64{-70.185, 42.050}),
		"status", "available", "physicalState", "set_in_service", "label", "B-BDATE",
	)), 200, &mBadDate)
	decodeStatus(t, admin.post("/api/v1/admin/moorings", obj(
		"geom", obj("type", "Point", "coordinates", []float64{-70.186, 42.050}),
		"status", "available", "physicalState", "set_in_service", "label", "B-NUL",
	)), 200, &mNul)
	decodeStatus(t, admin.post("/api/v1/admin/moorings", obj(
		"geom", obj("type", "Point", "coordinates", []float64{-70.187, 42.050}),
		"status", "available", "physicalState", "set_in_service", "label", "B-INC",
	)), 200, &mIncomplete)
	decodeStatus(t, admin.post("/api/v1/admin/moorings", obj(
		"geom", obj("type", "Point", "coordinates", []float64{-70.188, 42.050}),
		"status", "available", "physicalState", "set_in_service", "label", "B-UNTOUCHED",
	)), 200, &mUntouched)
	decodeStatus(t, adminB.post("/api/v1/admin/moorings", obj(
		"geom", obj("type", "Point", "coordinates", []float64{-70.660, 42.610}),
		"status", "available", "label", "G-BULK",
	)), 200, &mB)

	docAdmin, docHolder, docStranger, docTenantB := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO documents (id, identity_id, tenant_id, storage_key, original_filename, content_type, size_bytes) VALUES
			($1, $5, $9,  'docs/b-admin.pdf', 'b-admin.pdf', 'application/pdf', 1024),
			($2, $6, $9,  'docs/b-holder.pdf', 'b-holder.pdf', 'application/pdf', 1024),
			($3, $7, $9,  'docs/b-stranger.pdf', 'b-stranger.pdf', 'application/pdf', 1024),
			($4, $8, $10, 'docs/b-glou.pdf', 'b-glou.pdf', 'application/pdf', 1024)`,
		docAdmin, docHolder, docStranger, docTenantB,
		bossIdentID, holderIdentID, strangerIdentID, adminBIdentID,
		e.tenantID, tidB,
	); err != nil {
		t.Fatalf("insert documents: %v", err)
	}

	const bulkPath = "/api/v1/admin/moorings/inspections/bulk"

	// 1. Auth gates: anon 401, resident 403, cross-town admin 403.
	sampleBody := obj(
		"defaults", obj("inspectedAt", "2026-12-01", "inspectorName", "Diver Pat", "result", "pass"),
		"items", []any{obj("mooringId", m1.Id.String())},
	)
	if r := anon.post(bulkPath, sampleBody); r.StatusCode != 401 {
		t.Fatalf("anon POST bulk = %d, want 401", r.StatusCode)
	}
	if r := resident.post(bulkPath, sampleBody); r.StatusCode != 403 {
		t.Fatalf("resident POST bulk = %d, want 403", r.StatusCode)
	}
	adminBAtPtown := *adminB
	adminBAtPtown.base = "http://harbor.app/ptown"
	if r := adminBAtPtown.post(bulkPath, sampleBody); r.StatusCode != 403 {
		t.Fatalf("cross-town admin POST bulk = %d, want 403", r.StatusCode)
	}

	// 2. Batch-level 400 validations.
	if r := admin.post(bulkPath, obj("items", []any{})); r.StatusCode != 400 {
		t.Fatalf("empty items = %d, want 400", r.StatusCode)
	}
	if r := admin.post(bulkPath, obj("items", []any{
		obj("mooringId", m1.Id.String()),
		obj("mooringId", m1.Id.String()),
	})); r.StatusCode != 400 {
		t.Fatalf("duplicate mooringId = %d, want 400", r.StatusCode)
	}
	if r := admin.post(bulkPath, obj("items", []any{
		obj("mooringId", uuid.Nil.String()),
	})); r.StatusCode != 400 {
		t.Fatalf("nil mooringId = %d, want 400", r.StatusCode)
	}
	oversized := make([]any, 201)
	for i := range oversized {
		oversized[i] = obj("mooringId", uuid.NewString())
	}
	if r := admin.post(bulkPath, obj("items", oversized)); r.StatusCode != 400 {
		t.Fatalf("oversized items = %d, want 400", r.StatusCode)
	}

	// 3. Partial success: shared defaults + per-mooring overrides + clearReportDocumentId + failures.
	missingMooringID := uuid.New()
	var bulkRes api.BulkMooringInspectionsResponse
	decodeStatus(t, admin.post(bulkPath, obj(
		"defaults", obj(
			"inspectedAt", "2026-11-15",
			"inspectorName", "Diver Pat",
			"result", "pass",
			"notes", "Annual fall check",
			"reportDocumentId", docAdmin.String(),
		),
		"items", []any{
			// 0: valid m1 inheriting defaults + overriding reportDocumentId to holder doc
			obj("mooringId", m1.Id.String(), "reportDocumentId", docHolder.String()),
			// 1: removed mooring -> per-mooring error
			obj("mooringId", mRemoved.Id.String()),
			// 2: missing mooring -> per-mooring error
			obj("mooringId", missingMooringID.String()),
			// 3: foreign Town B mooring -> identical non-leaking per-mooring error
			obj("mooringId", mB.Id.String()),
			// 4: invalid foreign reportDocumentId -> per-mooring error
			obj("mooringId", mBadDoc.Id.String(), "reportDocumentId", docTenantB.String()),
			// 5: invalid date override -> per-mooring error
			obj("mooringId", mBadDate.Id.String(), "inspectedAt", "not-a-date"),
			// 6: NUL byte override in inspectorName -> per-mooring error
			obj("mooringId", mNul.Id.String(), "inspectorName", "Diver\x00Pat"),
			// 7: incomplete pass (blank inspectorName override) -> per-mooring error
			obj("mooringId", mIncomplete.Id.String(), "inspectorName", "   "),
			// 8: valid m2 overriding result/notes and clearing inherited reportDocumentId
			obj("mooringId", m2.Id.String(), "result", "needs_work", "notes", "Replace shackle", "clearReportDocumentId", true),
			// 9: valid m3 overriding everything
			obj("mooringId", m3.Id.String(), "inspectedAt", time.Now().UTC().Add(-2*time.Hour).Format(time.RFC3339), "inspectorName", "Diver Lee", "result", "fail", "notes", "Broken chain"),
		},
	)), 200, &bulkRes)

	if bulkRes.SavedCount != 3 || bulkRes.ErrorCount != 7 || len(bulkRes.Results) != 10 {
		t.Fatalf("unexpected bulk counts: saved=%d err=%d total=%d", bulkRes.SavedCount, bulkRes.ErrorCount, len(bulkRes.Results))
	}
	if bulkRes.Results[0].Status != api.Saved || bulkRes.Results[0].Inspection == nil ||
		bulkRes.Results[0].Inspection.ReportDocumentId == nil || *bulkRes.Results[0].Inspection.ReportDocumentId != docHolder {
		t.Fatalf("unexpected result[0]: %+v", bulkRes.Results[0])
	}
	if bulkRes.Results[8].Status != api.Saved || bulkRes.Results[8].Inspection == nil ||
		bulkRes.Results[8].Inspection.Result != api.MooringInspectionResultNeedsWork ||
		bulkRes.Results[8].Inspection.ReportDocumentId != nil ||
		bulkRes.Results[8].Summary == nil || bulkRes.Results[8].Summary.Passed {
		t.Fatalf("unexpected result[8]: %+v", bulkRes.Results[8])
	}
	if bulkRes.Results[9].Status != api.Saved || bulkRes.Results[9].Inspection == nil ||
		bulkRes.Results[9].Inspection.InspectorName != "Diver Lee" ||
		bulkRes.Results[9].Inspection.Result != api.MooringInspectionResultFail {
		t.Fatalf("unexpected result[9]: %+v", bulkRes.Results[9])
	}

	// Missing vs cross-tenant mooring errors must match exactly.
	if bulkRes.Results[2].Error == nil || bulkRes.Results[3].Error == nil || *bulkRes.Results[2].Error != *bulkRes.Results[3].Error {
		t.Fatalf("cross-tenant mooring error leaked existence: missing=%v cross=%v", bulkRes.Results[2].Error, bulkRes.Results[3].Error)
	}
	for idx, wantField := range map[int]string{
		1: "mooringId",
		2: "mooringId",
		3: "mooringId",
		4: "reportDocumentId",
		5: "inspectedAt",
		6: "inspectorName",
		7: "inspectorName",
	} {
		r := bulkRes.Results[idx]
		if r.Status != api.Error || r.Field == nil || *r.Field != wantField || r.Error == nil || *r.Error == "" {
			t.Fatalf("result[%d] got %+v, want error field %q", idx, r, wantField)
		}
	}

	// Unselected and failed moorings remain uninspected.
	for _, id := range []uuid.UUID{mUntouched.Id, mRemoved.Id, mBadDoc.Id, mBadDate.Id, mNul.Id, mIncomplete.Id} {
		var list api.MooringInspectionsResponse
		decodeStatus(t, admin.get("/api/v1/admin/moorings/"+id.String()+"/inspections"), 200, &list)
		if len(list.Inspections) != 0 || list.Summary.Status != api.MooringInspectionStatusUninspected {
			t.Fatalf("mooring %s should remain uninspected, got %+v", id, list)
		}
	}

	// Verify stranger vs foreign vs missing doc errors are identical in bulk too.
	var docProbeRes api.BulkMooringInspectionsResponse
	decodeStatus(t, admin.post(bulkPath, obj(
		"defaults", obj("inspectedAt", "2026-11-16", "inspectorName", "Diver Pat", "result", "pass"),
		"items", []any{
			obj("mooringId", m1.Id.String(), "reportDocumentId", uuid.NewString()),
			obj("mooringId", m2.Id.String(), "reportDocumentId", docTenantB.String()),
			obj("mooringId", m3.Id.String(), "reportDocumentId", docStranger.String()),
		},
	)), 200, &docProbeRes)
	if docProbeRes.SavedCount != 0 || docProbeRes.ErrorCount != 3 {
		t.Fatalf("expected all 3 bad-doc rows to fail, got %+v", docProbeRes)
	}
	if *docProbeRes.Results[0].Error != *docProbeRes.Results[1].Error || *docProbeRes.Results[0].Error != *docProbeRes.Results[2].Error {
		t.Fatalf("reportDocumentId error leaked document existence across missing/foreign/stranger: %+v", docProbeRes.Results)
	}

	// 4. Superuser impersonating Boss Admin records bulk inspection with real-actor attribution.
	superRoot := e.client(t, "")
	superRoot.ensureCSRF()
	if r := superRoot.post("/api/v1/auth/login", obj("email", "ops-bulk@harbor.app", "password", "testpassword12")); r.StatusCode != 200 {
		t.Fatalf("super login at root: %d", r.StatusCode)
	}
	if r := superRoot.post("/api/v1/admin/platform/people/"+bossIdentID.String()+"/impersonate", obj()); r.StatusCode != 200 {
		t.Fatalf("impersonate boss admin: %d", r.StatusCode)
	}
	impTown := *superRoot
	impTown.base = "http://harbor.app/ptown"

	var impBulkRes api.BulkMooringInspectionsResponse
	decodeStatus(t, impTown.post(bulkPath, obj(
		"defaults", obj(
			"inspectedAt", time.Now().UTC().Add(-10*time.Minute).Format(time.RFC3339),
			"inspectorName", "Super Bulk Diver",
			"result", "pass",
		),
		"items", []any{
			obj("mooringId", m1.Id.String()),
			obj("mooringId", m2.Id.String()),
		},
	)), 200, &impBulkRes)
	if impBulkRes.SavedCount != 2 || impBulkRes.ErrorCount != 0 {
		t.Fatalf("expected 2 saved under impersonation, got %+v", impBulkRes)
	}
	for i, r := range impBulkRes.Results {
		if r.Inspection == nil || r.Inspection.RecordedByUserId != nil ||
			r.Inspection.RecordedByIdentityId == nil || *r.Inspection.RecordedByIdentityId != superIdentID {
			t.Fatalf("result[%d] impersonation attribution mismatch: %+v", i, r.Inspection)
		}
		var auditCount int
		if err := e.superPool.QueryRow(ctx, `
			SELECT count(*) FROM admin_audit_log
			WHERE tenant_id = $1 AND action = 'mooring.inspection.recorded'
			  AND actor_user_id IS NULL AND actor_identity_id = $2 AND actor_email = 'ops-bulk@harbor.app'
			  AND detail->>'inspectionId' = $3 AND detail->>'bulk' = 'true'`,
			e.tenantID, superIdentID, r.Inspection.Id.String()).Scan(&auditCount); err != nil || auditCount != 1 {
			t.Fatalf("expected 1 impersonated bulk audit row for inspection %s, got %d (err=%v)", r.Inspection.Id, auditCount, err)
		}
	}

	var feedPage struct {
		Items []api.ActivityItem `json:"items"`
	}
	decodeStatus(t, admin.get("/api/v1/admin/activity?limit=50"), 200, &feedPage)
	impFeedMatches := 0
	for _, it := range feedPage.Items {
		if it.Kind == "mooring.inspection_recorded" && it.ActorUserId == nil && it.ActorName == "Olive Ops" &&
			strings.Contains(it.Summary, "Olive Ops on behalf of Boss Admin") {
			if it.Detail["inspection_id"] == impBulkRes.Results[0].Inspection.Id.String() ||
				it.Detail["inspection_id"] == impBulkRes.Results[1].Inspection.Id.String() {
				impFeedMatches++
			}
		}
	}
	if impFeedMatches != 2 {
		t.Fatalf("expected 2 impersonated Logbook entries for bulk inspections, got %d", impFeedMatches)
	}

	// 5. Mooring Servicer seam (#44) over /api/v1/moorings/inspections/bulk:
	//    - Anon -> 401, unassigned resident -> 403, fail-closed when checker is nil -> 403.
	//    - Assigned servicer saves assigned moorings, gets per-mooring error on unassigned moorings,
	//      and cannot attach owner/holder's private document.
	const servicerBulkPath = "/api/v1/moorings/inspections/bulk"
	var servIdentID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `
		WITH i AS (INSERT INTO identities (password_hash, display_name, is_platform_admin, status)
		VALUES ($1, 'Cape Servicer', false, 'active') RETURNING id),
		e AS (INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'servicer-bulk@ptown.test', true, now() FROM i)
		SELECT id FROM i`, hash).Scan(&servIdentID); err != nil {
		t.Fatal(err)
	}
	docServicer := uuid.New()
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO documents (id, identity_id, tenant_id, storage_key, original_filename, content_type, size_bytes)
		VALUES ($1, $2, $3, 'docs/b-servicer.pdf', 'b-servicer.pdf', 'application/pdf', 1024)`,
		docServicer, servIdentID, e.tenantID); err != nil {
		t.Fatal(err)
	}
	servicerClient := e.client(t, ptown)
	servicerClient.ensureCSRF()
	if r := servicerClient.post("/api/v1/auth/login", obj("email", "servicer-bulk@ptown.test", "password", "testpassword12")); r.StatusCode != 200 {
		t.Fatalf("servicer login: %d", r.StatusCode)
	}

	if r := anon.post(servicerBulkPath, sampleBody); r.StatusCode != 401 {
		t.Fatalf("anon POST %s = %d, want 401", servicerBulkPath, r.StatusCode)
	}
	if r := resident.post(servicerBulkPath, sampleBody); r.StatusCode != 403 {
		t.Fatalf("resident POST %s = %d, want 403", servicerBulkPath, r.StatusCode)
	}
	if r := servicerClient.post(servicerBulkPath, sampleBody); r.StatusCode != 403 {
		t.Fatalf("servicer with nil checker POST %s = %d, want 403", servicerBulkPath, r.StatusCode)
	}

	// Admin can still call /api/v1/moorings/inspections/bulk even with nil checker.
	var adminNonAdminPathRes api.BulkMooringInspectionsResponse
	decodeStatus(t, admin.post(servicerBulkPath, obj(
		"defaults", obj("inspectedAt", "2026-11-17", "inspectorName", "Admin Diver", "result", "pass"),
		"items", []any{obj("mooringId", m3.Id.String())},
	)), 200, &adminNonAdminPathRes)
	if adminNonAdminPathRes.SavedCount != 1 {
		t.Fatalf("admin on %s saved=%d, want 1", servicerBulkPath, adminNonAdminPathRes.SavedCount)
	}

	// Inject ServicerAssignmentChecker assigning servicer-bulk to m1 only (not m2).
	e.spatial.SetServicerChecker(servicerCheckerFunc(func(_ context.Context, tid uuid.UUID, actor *auth.Identity, mooringID uuid.UUID) (bool, error) {
		return tid == e.tenantID && actor != nil && actor.IdentityID == servIdentID && mooringID == m1.Id, nil
	}))
	t.Cleanup(func() { e.spatial.SetServicerChecker(nil) })

	// Non-servicer resident still gets 403 even with checker active.
	if r := resident.post(servicerBulkPath, sampleBody); r.StatusCode != 403 {
		t.Fatalf("resident with checker active POST %s = %d, want 403", servicerBulkPath, r.StatusCode)
	}
	// Assigned servicer still cannot access the /admin/ endpoint (RequireAdmin).
	if r := servicerClient.post(bulkPath, sampleBody); r.StatusCode != 403 {
		t.Fatalf("servicer POST %s = %d, want 403", bulkPath, r.StatusCode)
	}

	// Assigned servicer saves m1 with own docServicer while unassigned m2 returns per-mooring error.
	var servBulkRes api.BulkMooringInspectionsResponse
	decodeStatus(t, servicerClient.post(servicerBulkPath, obj(
		"defaults", obj(
			"inspectedAt", "2026-11-18",
			"inspectorName", "Cape Servicer",
			"result", "pass",
			"notes", "Serviced pennant",
		),
		"items", []any{
			obj("mooringId", m1.Id.String(), "reportDocumentId", docServicer.String()),
			obj("mooringId", m2.Id.String(), "reportDocumentId", docServicer.String()),
		},
	)), 200, &servBulkRes)
	if servBulkRes.SavedCount != 1 || servBulkRes.ErrorCount != 1 ||
		servBulkRes.Results[0].Status != api.Saved ||
		servBulkRes.Results[0].Inspection == nil ||
		servBulkRes.Results[0].Inspection.RecordedByIdentityId == nil ||
		*servBulkRes.Results[0].Inspection.RecordedByIdentityId != servIdentID ||
		servBulkRes.Results[1].Status != api.Error ||
		servBulkRes.Results[1].Field == nil || *servBulkRes.Results[1].Field != "mooringId" {
		t.Fatalf("unexpected servicer bulk outcome: %+v", servBulkRes)
	}

	// Servicer cannot attach holder's private document on assigned mooring m1.
	var servBadDocRes api.BulkMooringInspectionsResponse
	decodeStatus(t, servicerClient.post(servicerBulkPath, obj(
		"defaults", obj("inspectedAt", "2026-11-18", "inspectorName", "Cape Servicer", "result", "pass"),
		"items", []any{obj("mooringId", m1.Id.String(), "reportDocumentId", docHolder.String())},
	)), 200, &servBadDocRes)
	if servBadDocRes.SavedCount != 0 || servBadDocRes.ErrorCount != 1 ||
		servBadDocRes.Results[0].Status != api.Error ||
		servBadDocRes.Results[0].Field == nil || *servBadDocRes.Results[0].Field != "reportDocumentId" {
		t.Fatalf("servicer must not attach holder doc, got %+v", servBadDocRes)
	}
}

type servicerCheckerFunc func(ctx context.Context, tid uuid.UUID, actor *auth.Identity, mooringID uuid.UUID) (bool, error)

func (f servicerCheckerFunc) IsServicerAssignedToMooring(ctx context.Context, tid uuid.UUID, actor *auth.Identity, mooringID uuid.UUID) (bool, error) {
	return f(ctx, tid, actor, mooringID)
}
