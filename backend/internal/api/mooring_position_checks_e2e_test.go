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

func TestMooringPositionChecksE2E(t *testing.T) {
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

	// Create a second town (glou), a resident holder, and a Superuser.
	hash, err := auth.Hash("testpassword12")
	if err != nil {
		t.Fatal(err)
	}
	var tidB uuid.UUID
	if err := e.superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('glou', 'Gloucester') RETURNING id`).Scan(&tidB); err != nil {
		t.Fatalf("insert glou: %v", err)
	}
	var adminBIdentID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `
		WITH i AS (INSERT INTO identities (password_hash, display_name, is_platform_admin, status)
		VALUES ($1, 'Glou Admin', false, 'active') RETURNING id),
		e AS (INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'boss@glou.test', true, now() FROM i)
		SELECT id FROM i`, hash).Scan(&adminBIdentID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, 'boss@glou.test', 'admin', 'active')`, tidB, adminBIdentID); err != nil {
		t.Fatal(err)
	}

	var holderIdentID, holderUserID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `
		WITH i AS (INSERT INTO identities (password_hash, display_name, is_platform_admin, status)
		VALUES ($1, 'Holder Harry', false, 'active') RETURNING id),
		e AS (INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'holder-pos@ptown.test', true, now() FROM i)
		SELECT id FROM i`, hash).Scan(&holderIdentID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, 'holder-pos@ptown.test', 'user', 'active') RETURNING id`, e.tenantID, holderIdentID).Scan(&holderUserID); err != nil {
		t.Fatal(err)
	}

	var superIdentID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `
		WITH i AS (INSERT INTO identities (password_hash, display_name, is_platform_admin, status)
		VALUES ($1, 'Olive Ops', true, 'active') RETURNING id),
		e AS (INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'ops-pos@harbor.app', true, now() FROM i)
		SELECT id FROM i`, hash).Scan(&superIdentID); err != nil {
		t.Fatal(err)
	}

	resident := e.client(t, ptown)
	resident.ensureCSRF()
	if r := resident.post("/api/v1/auth/login", obj("email", "holder-pos@ptown.test", "password", "testpassword12")); r.StatusCode != 200 {
		t.Fatalf("resident login: %d", r.StatusCode)
	}
	adminB := e.client(t, "glou")
	adminB.ensureCSRF()
	if r := adminB.post("/api/v1/auth/login", obj("email", "boss@glou.test", "password", "testpassword12")); r.StatusCode != 200 {
		t.Fatalf("adminB login: %d", r.StatusCode)
	}

	// Seed moorings in ptown (M1, M2) and glou (MB), plus inspections on M1, M2, MB.
	const permLng, permLat = -70.1800, 42.0500
	var m1, m2, mB api.Mooring
	decodeStatus(t, admin.post("/api/v1/admin/moorings", obj(
		"geom", obj("type", "Point", "coordinates", []float64{permLng, permLat}),
		"status", "assigned",
		"ownerUserId", holderUserID.String(),
		"label", "M-1",
	)), 200, &m1)
	decodeStatus(t, admin.post("/api/v1/admin/moorings", obj(
		"geom", obj("type", "Point", "coordinates", []float64{-70.1810, 42.0510}),
		"status", "available",
		"label", "M-2",
	)), 200, &m2)
	decodeStatus(t, adminB.post("/api/v1/admin/moorings", obj(
		"geom", obj("type", "Point", "coordinates", []float64{-70.6600, 42.6100}),
		"status", "available",
		"label", "G-1",
	)), 200, &mB)

	var inspM1, inspM2, inspMB api.MooringInspectionRecordResponse
	decodeStatus(t, admin.post("/api/v1/admin/moorings/"+m1.Id.String()+"/inspections", obj(
		"inspectedAt", "2026-12-01",
		"inspectorName", "Diver Pat",
		"result", "pass",
	)), 200, &inspM1)
	decodeStatus(t, admin.post("/api/v1/admin/moorings/"+m2.Id.String()+"/inspections", obj(
		"inspectedAt", "2026-12-01",
		"inspectorName", "Diver Pat",
		"result", "pass",
	)), 200, &inspM2)
	decodeStatus(t, adminB.post("/api/v1/admin/moorings/"+mB.Id.String()+"/inspections", obj(
		"inspectedAt", "2026-12-01",
		"inspectorName", "Glou Diver",
		"result", "pass",
	)), 200, &inspMB)

	m1Path := "/api/v1/admin/moorings/" + m1.Id.String() + "/position-checks"
	validObsAt := time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Second).Format(time.RFC3339)
	sampleCheck := obj(
		"observedGeom", obj("type", "Point", "coordinates", []float64{-70.18002, 42.05002}),
		"observedAt", validObsAt,
		"source", "gps",
	)

	// 1. Auth gates: unauthenticated (401), resident (403), cross-town admin (403).
	if r := anon.get(m1Path); r.StatusCode != 401 {
		t.Fatalf("anon GET position-checks = %d, want 401", r.StatusCode)
	}
	if r := anon.post(m1Path, sampleCheck); r.StatusCode != 401 {
		t.Fatalf("anon POST position-checks = %d, want 401", r.StatusCode)
	}
	if r := resident.get(m1Path); r.StatusCode != 403 {
		t.Fatalf("resident GET position-checks = %d, want 403", r.StatusCode)
	}
	if r := resident.post(m1Path, sampleCheck); r.StatusCode != 403 {
		t.Fatalf("resident POST position-checks = %d, want 403", r.StatusCode)
	}
	adminBAtPtown := *adminB
	adminBAtPtown.base = "http://harbor.app/ptown"
	if r := adminBAtPtown.get(m1Path); r.StatusCode != 403 {
		t.Fatalf("cross-town admin GET ptown position-checks = %d, want 403", r.StatusCode)
	}
	if r := adminBAtPtown.post(m1Path, sampleCheck); r.StatusCode != 403 {
		t.Fatalf("cross-town admin POST ptown position-checks = %d, want 403", r.StatusCode)
	}

	// 2. Cross-tenant mooring IDs return 404 (never leaking existence), and invalid UUIDs return 400.
	mBPath := "/api/v1/admin/moorings/" + mB.Id.String() + "/position-checks"
	missingPath := "/api/v1/admin/moorings/" + uuid.NewString() + "/position-checks"
	if r := admin.get(mBPath); r.StatusCode != 404 {
		t.Fatalf("cross-tenant GET position-checks = %d, want 404", r.StatusCode)
	}
	if r := admin.post(mBPath, sampleCheck); r.StatusCode != 404 {
		t.Fatalf("cross-tenant POST position-checks = %d, want 404", r.StatusCode)
	}
	if r := admin.get(missingPath); r.StatusCode != 404 {
		t.Fatalf("missing mooring GET position-checks = %d, want 404", r.StatusCode)
	}
	if r := admin.post(missingPath, sampleCheck); r.StatusCode != 404 {
		t.Fatalf("missing mooring POST position-checks = %d, want 404", r.StatusCode)
	}
	for _, badID := range []string{"not-a-uuid", uuid.Nil.String()} {
		if r := admin.get("/api/v1/admin/moorings/" + badID + "/position-checks"); r.StatusCode != 400 {
			t.Fatalf("bad mooring ID %q GET = %d, want 400", badID, r.StatusCode)
		}
		if r := admin.post("/api/v1/admin/moorings/"+badID+"/position-checks", sampleCheck); r.StatusCode != 400 {
			t.Fatalf("bad mooring ID %q POST = %d, want 400", badID, r.StatusCode)
		}
	}

	// 3. Initial list is empty.
	var initial []api.PositionCheck
	decodeStatus(t, admin.get(m1Path), 200, &initial)
	if len(initial) != 0 {
		t.Fatalf("expected 0 initial checks, got %d", len(initial))
	}

	// 4. Input validation returns 400 ErrorResponse { message, field } and does not persist anything.
	futureTime := time.Now().UTC().Add(48 * time.Hour).Format(time.RFC3339)
	badPayloads := []struct {
		name  string
		body  map[string]any
		field string
	}{
		{"missing_geom", obj("observedAt", validObsAt, "source", "gps"), "observedGeom"},
		{"null_geom", obj("observedGeom", nil, "observedAt", validObsAt, "source", "gps"), "observedGeom"},
		{"polygon_geom", obj("observedGeom", obj("type", "Polygon", "coordinates", [][][]float64{{{-70.18, 42.05}, {-70.17, 42.05}, {-70.17, 42.06}, {-70.18, 42.05}}}), "observedAt", validObsAt, "source", "gps"), "observedGeom"},
		{"null_coord", obj("observedGeom", obj("type", "Point", "coordinates", []any{nil, 42.05}), "observedAt", validObsAt, "source", "gps"), "observedGeom"},
		{"lng_too_low", obj("observedGeom", obj("type", "Point", "coordinates", []float64{-180.1, 42.05}), "observedAt", validObsAt, "source", "gps"), "observedGeom"},
		{"lng_too_high", obj("observedGeom", obj("type", "Point", "coordinates", []float64{180.1, 42.05}), "observedAt", validObsAt, "source", "gps"), "observedGeom"},
		{"lat_too_low", obj("observedGeom", obj("type", "Point", "coordinates", []float64{-70.18, -90.1}), "observedAt", validObsAt, "source", "gps"), "observedGeom"},
		{"lat_too_high", obj("observedGeom", obj("type", "Point", "coordinates", []float64{-70.18, 90.1}), "observedAt", validObsAt, "source", "gps"), "observedGeom"},
		{"neg_accuracy", obj("observedGeom", obj("type", "Point", "coordinates", []float64{-70.18, 42.05}), "accuracyM", -0.5, "observedAt", validObsAt, "source", "gps"), "accuracyM"},
		{"missing_observedAt", obj("observedGeom", obj("type", "Point", "coordinates", []float64{-70.18, 42.05}), "source", "gps"), "observedAt"},
		{"blank_observedAt", obj("observedGeom", obj("type", "Point", "coordinates", []float64{-70.18, 42.05}), "observedAt", "  ", "source", "gps"), "observedAt"},
		{"invalid_observedAt", obj("observedGeom", obj("type", "Point", "coordinates", []float64{-70.18, 42.05}), "observedAt", "not-a-date", "source", "gps"), "observedAt"},
		{"zero_observedAt", obj("observedGeom", obj("type", "Point", "coordinates", []float64{-70.18, 42.05}), "observedAt", "0001-01-01T00:00:00Z", "source", "gps"), "observedAt"},
		{"future_observedAt", obj("observedGeom", obj("type", "Point", "coordinates", []float64{-70.18, 42.05}), "observedAt", futureTime, "source", "gps"), "observedAt"},
		{"missing_source", obj("observedGeom", obj("type", "Point", "coordinates", []float64{-70.18, 42.05}), "observedAt", validObsAt), "source"},
		{"bad_source", obj("observedGeom", obj("type", "Point", "coordinates", []float64{-70.18, 42.05}), "observedAt", validObsAt, "source", "sonar"), "source"},
		{"nul_notes", obj("observedGeom", obj("type", "Point", "coordinates", []float64{-70.18, 42.05}), "observedAt", validObsAt, "source", "gps", "notes", "bad\x00note"), "notes"},
		{"long_notes", obj("observedGeom", obj("type", "Point", "coordinates", []float64{-70.18, 42.05}), "observedAt", validObsAt, "source", "gps", "notes", strings.Repeat("n", 4001)), "notes"},
		{"nil_inspectionId", obj("observedGeom", obj("type", "Point", "coordinates", []float64{-70.18, 42.05}), "observedAt", validObsAt, "source", "gps", "inspectionId", uuid.Nil.String()), "inspectionId"},
		{"missing_inspectionId", obj("observedGeom", obj("type", "Point", "coordinates", []float64{-70.18, 42.05}), "observedAt", validObsAt, "source", "gps", "inspectionId", uuid.NewString()), "inspectionId"},
		{"foreign_inspectionId", obj("observedGeom", obj("type", "Point", "coordinates", []float64{-70.18, 42.05}), "observedAt", validObsAt, "source", "gps", "inspectionId", inspMB.Inspection.Id.String()), "inspectionId"},
		{"other_mooring_inspectionId", obj("observedGeom", obj("type", "Point", "coordinates", []float64{-70.18, 42.05}), "observedAt", validObsAt, "source", "gps", "inspectionId", inspM2.Inspection.Id.String()), "inspectionId"},
	}
	var missingInspMsg, foreignInspMsg string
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
		if tc.name == "missing_inspectionId" {
			missingInspMsg = er.Message
		}
		if tc.name == "foreign_inspectionId" {
			foreignInspMsg = er.Message
		}
	}
	if missingInspMsg != foreignInspMsg {
		t.Fatalf("foreign inspectionId leaked existence: missing=%q foreign=%q", missingInspMsg, foreignInspMsg)
	}

	decodeStatus(t, admin.get(m1Path), 200, &initial)
	if len(initial) != 0 {
		t.Fatalf("failed validation polluted position-checks: %+v", initial)
	}

	// 5. Create within-tolerance position check with null accuracyM and separate past observedAt.
	// (-70.18003, 42.05003) is ~4.2m from (-70.1800, 42.0500) -> within default 10m tolerance.
	pastObsAt := time.Now().UTC().Add(-72 * time.Hour).Truncate(time.Second)
	var chk1 api.PositionCheck
	decodeStatus(t, admin.post(m1Path, obj(
		"observedGeom", obj("type", "Point", "coordinates", []float64{-70.18003, 42.05003}),
		"accuracyM", nil,
		"observedAt", pastObsAt.Format(time.RFC3339),
		"source", "gps",
		"notes", "Routine GPS check",
	)), 200, &chk1)
	if chk1.MooringId != m1.Id ||
		chk1.AccuracyM != nil ||
		chk1.OffPosition ||
		chk1.ToleranceM != 10.0 ||
		chk1.DistanceM <= 2.0 || chk1.DistanceM >= 8.0 ||
		chk1.AdoptedAt != nil ||
		!chk1.ObservedAt.Equal(pastObsAt) ||
		chk1.CreatedAt.Sub(pastObsAt) < 48*time.Hour ||
		chk1.Source != api.PositionCheckSourceGps ||
		chk1.Notes != "Routine GPS check" ||
		chk1.RecordedByUserId == nil || *chk1.RecordedByUserId != e.ownerID ||
		chk1.RecordedByIdentityId == nil || *chk1.RecordedByIdentityId != bossIdentID {
		t.Fatalf("unexpected within-tolerance check: %+v", chk1)
	}

	// 6. Create off-position check (~24.8m west) with numeric accuracyM, YYYY-MM-DD date, and linked inspectionId.
	var chk2 api.PositionCheck
	decodeStatus(t, admin.post(m1Path, obj(
		"observedGeom", obj("type", "Point", "coordinates", []float64{-70.1803, 42.0500}),
		"accuracyM", 1.75,
		"observedAt", time.Now().UTC().Add(-24*time.Hour).Format("2006-01-02"),
		"source", "dive",
		"inspectionId", inspM1.Inspection.Id.String(),
		"notes", "Anchor dragged west",
	)), 200, &chk2)
	if !chk2.OffPosition ||
		chk2.ToleranceM != 10.0 ||
		chk2.DistanceM <= 20.0 || chk2.DistanceM >= 30.0 ||
		chk2.AccuracyM == nil || *chk2.AccuracyM != 1.75 ||
		chk2.InspectionId == nil || *chk2.InspectionId != inspM1.Inspection.Id ||
		chk2.Source != api.PositionCheckSourceDive ||
		chk2.AdoptedAt != nil {
		t.Fatalf("unexpected off-position check: %+v", chk2)
	}

	// Verify moorings.geom was NEVER altered by recording observations.
	var m1After api.Mooring
	decodeStatus(t, admin.get("/api/v1/admin/moorings/"+m1.Id.String()), 200, &m1After)
	coords, ok := m1After.Geom["coordinates"].([]any)
	if !ok || len(coords) != 2 || coords[0] != permLng || coords[1] != permLat {
		t.Fatalf("recording position checks altered moorings.geom: got %+v, want [%v, %v]", m1After.Geom, permLng, permLat)
	}

	// 7. List returns both checks ordered by observedAt DESC.
	var checks []api.PositionCheck
	decodeStatus(t, admin.get(m1Path), 200, &checks)
	if len(checks) != 2 || checks[0].Id != chk2.Id || checks[1].Id != chk1.Id {
		t.Fatalf("unexpected list order or count: %+v", checks)
	}
	if checks[0].AccuracyM == nil || *checks[0].AccuracyM != 1.75 || checks[1].AccuracyM != nil {
		t.Fatalf("accuracyM null/numeric mismatch on list: %+v", checks)
	}

	// 8. Standing Superuser (no users row in ptown) + Superuser impersonation real-actor attribution.
	superTown := e.client(t, ptown)
	superTown.ensureCSRF()
	if r := superTown.post("/api/v1/auth/login", obj("email", "ops-pos@harbor.app", "password", "testpassword12")); r.StatusCode != 200 {
		t.Fatalf("super login at town: %d", r.StatusCode)
	}
	var superChk api.PositionCheck
	decodeStatus(t, superTown.post(m1Path, obj(
		"observedGeom", obj("type", "Point", "coordinates", []float64{-70.18001, 42.05001}),
		"accuracyM", 0,
		"observedAt", time.Now().UTC().Add(-6*time.Hour).Format(time.RFC3339),
		"source", "survey",
	)), 200, &superChk)
	if superChk.RecordedByUserId != nil ||
		superChk.RecordedByIdentityId == nil ||
		*superChk.RecordedByIdentityId != superIdentID ||
		superChk.AccuracyM == nil || *superChk.AccuracyM != 0 {
		t.Fatalf("standing superuser attribution/zero-accuracy mismatch: %+v", superChk)
	}

	superRoot := e.client(t, "")
	superRoot.ensureCSRF()
	if r := superRoot.post("/api/v1/auth/login", obj("email", "ops-pos@harbor.app", "password", "testpassword12")); r.StatusCode != 200 {
		t.Fatalf("super login at root: %d", r.StatusCode)
	}
	if r := superRoot.post("/api/v1/admin/platform/people/"+bossIdentID.String()+"/impersonate", obj()); r.StatusCode != 200 {
		t.Fatalf("impersonate boss admin: %d", r.StatusCode)
	}
	impTown := *superRoot
	impTown.base = "http://harbor.app/ptown"

	var impChk api.PositionCheck
	decodeStatus(t, impTown.post("/api/v1/admin/moorings/"+m2.Id.String()+"/position-checks", obj(
		"observedGeom", obj("type", "Point", "coordinates", []float64{-70.1813, 42.0510}),
		"observedAt", time.Now().UTC().Add(-2*time.Hour).Format(time.RFC3339),
		"source", "manual",
	)), 200, &impChk)
	if impChk.RecordedByUserId != nil ||
		impChk.RecordedByIdentityId == nil ||
		*impChk.RecordedByIdentityId != superIdentID ||
		!impChk.OffPosition {
		t.Fatalf("impersonated position check attribution mismatch: %+v", impChk)
	}

	// Verify admin_audit_log rows & impersonation email/identity attribution.
	var totalAudits, impAuditCount int
	if err := e.superPool.QueryRow(ctx, `
		SELECT count(*) FROM admin_audit_log WHERE tenant_id = $1 AND action = 'mooring.position_check.recorded'`,
		e.tenantID).Scan(&totalAudits); err != nil || totalAudits != 4 {
		t.Fatalf("expected 4 position check audit rows, got %d (err=%v)", totalAudits, err)
	}
	if err := e.superPool.QueryRow(ctx, `
		SELECT count(*) FROM admin_audit_log
		WHERE tenant_id = $1 AND action = 'mooring.position_check.recorded'
		  AND actor_user_id IS NULL AND actor_identity_id = $2 AND actor_email = 'ops-pos@harbor.app'
		  AND detail->>'checkId' = $3`,
		e.tenantID, superIdentID, impChk.Id.String()).Scan(&impAuditCount); err != nil || impAuditCount != 1 {
		t.Fatalf("expected 1 impersonated audit row with real actor ops-pos@harbor.app, got %d (err=%v)", impAuditCount, err)
	}

	// Verify Logbook (activity_feed) rows including impersonated "Olive Ops on behalf of Boss Admin".
	var feedPage struct {
		Items []api.ActivityItem `json:"items"`
	}
	decodeStatus(t, admin.get("/api/v1/admin/activity?limit=50"), 200, &feedPage)
	var foundStandard, foundImp bool
	for _, it := range feedPage.Items {
		if it.Kind != "mooring.position_checked" {
			continue
		}
		if it.Detail["check_id"] == chk1.Id.String() {
			foundStandard = true
		}
		if it.Detail["check_id"] == impChk.Id.String() {
			foundImp = true
			if it.ActorUserId != nil || it.ActorName != "Olive Ops" || !strings.Contains(it.Summary, "Olive Ops on behalf of Boss Admin") {
				t.Fatalf("impersonated Logbook entry mismatch: %+v", it)
			}
		}
	}
	if !foundStandard || !foundImp {
		t.Fatalf("missing Logbook rows: standard=%v imp=%v", foundStandard, foundImp)
	}

	if r := superRoot.post("/api/v1/auth/impersonation/stop", obj()); r.StatusCode != http.StatusOK {
		t.Fatalf("stop impersonation = %d, want 200", r.StatusCode)
	}
}
