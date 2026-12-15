package api_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

func seedApiMember(t *testing.T, e *mapEnv, tid uuid.UUID, email, name, role string) (userID, identityID uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	hash, err := auth.Hash("testpassword12")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `
		WITH i AS (
			INSERT INTO identities (password_hash, display_name, is_platform_admin, status)
			VALUES ($1, $2, false, 'active') RETURNING id
		),
		e AS (
			INSERT INTO identity_emails (identity_id, email, is_primary, verified_at)
			SELECT id, $3, true, now() FROM i
		)
		SELECT id FROM i`, hash, name, email).Scan(&identityID); err != nil {
		t.Fatalf("seed identity %s: %v", email, err)
	}
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, $3, $4, 'active') RETURNING id`, tid, identityID, email, role).Scan(&userID); err != nil {
		t.Fatalf("seed user %s: %v", email, err)
	}
	return userID, identityID
}

func seedApiVessel(t *testing.T, e *mapEnv, tenantID, identityID uuid.UUID, name string, loaFt float64, linkUsage bool) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	var vtID uuid.UUID
	slug := "sloop-" + uuid.NewString()[:6]
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO vessel_types (tenant_id, name, slug)
		VALUES ($1, 'Sloop', $2) RETURNING id`, tenantID, slug).Scan(&vtID); err != nil {
		t.Fatalf("seed vessel_type: %v", err)
	}
	var vesselID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		VALUES ($1, $2, $3, 'Sloop', $4, $5, $6) RETURNING id`,
		identityID, tenantID, vtID, slug, name, loaFt).Scan(&vesselID); err != nil {
		t.Fatalf("seed vessel %s: %v", name, err)
	}
	if linkUsage {
		if _, err := e.superPool.Exec(ctx, `
			INSERT INTO tenant_vessel_registrations (tenant_id, vessel_id)
			VALUES ($1, $2)
			ON CONFLICT DO NOTHING`, tenantID, vesselID); err != nil {
			t.Fatalf("seed tenant_vessel_registrations: %v", err)
		}
	}
	return vesselID
}

func geoPoint(lng, lat float64) map[string]any {
	return obj("type", "Point", "coordinates", []float64{lng, lat})
}

func TestMooringTenureLockAndDerivationE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	const ptown = "ptown"

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	anon := e.anon(t, ptown)

	holderUserID, holderIdentID := seedApiMember(t, e, e.tenantID, "holder219@ptown.test", "Hannah Holder", "user")
	applicantUserID, _ := seedApiMember(t, e, e.tenantID, "applicant219@ptown.test", "Alex Applicant", "user")

	var ptID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `SELECT id FROM permit_types WHERE tenant_id = $1 AND slug = 'mooring-permit'`, e.tenantID).Scan(&ptID); err != nil {
		t.Fatalf("lookup permit_type: %v", err)
	}

	// Create 4 moorings for testing derivation and write lock.
	var mAssigned, mApplied, mStaleRevoked, mStaleExpired api.Mooring
	decodeStatus(t, admin.post("/api/v1/admin/moorings", obj(
		"geom", geoPoint(-70.180, 42.050), "status", "available", "label", "D-1",
	)), 200, &mAssigned)
	decodeStatus(t, admin.post("/api/v1/admin/moorings", obj(
		"geom", geoPoint(-70.181, 42.051), "status", "available", "label", "D-2",
	)), 200, &mApplied)
	decodeStatus(t, admin.post("/api/v1/admin/moorings", obj(
		"geom", geoPoint(-70.182, 42.052), "status", "assigned", "label", "D-3",
	)), 200, &mStaleRevoked)
	decodeStatus(t, admin.post("/api/v1/admin/moorings", obj(
		"geom", geoPoint(-70.183, 42.053), "status", "assigned", "label", "D-4",
	)), 200, &mStaleExpired)

	// 1. Direct writes to status or tenure are rejected with 400 ErrorResponse naming the field.
	var errResp api.ErrorResponse
	decodeStatus(t, admin.put("/api/v1/admin/moorings/"+mAssigned.Id.String(), obj(
		"status", "removed",
	)), 400, &errResp)
	if errResp.Field == nil || *errResp.Field != "status" {
		t.Fatalf("PUT status field=%v, want \"status\"", errResp.Field)
	}

	errResp = api.ErrorResponse{}
	decodeStatus(t, admin.put("/api/v1/admin/moorings/"+mAssigned.Id.String(), obj(
		"tenure", "assigned",
	)), 400, &errResp)
	if errResp.Field == nil || *errResp.Field != "tenure" {
		t.Fatalf("PUT tenure field=%v, want \"tenure\"", errResp.Field)
	}

	var storedStatus string
	if err := e.superPool.QueryRow(ctx, `SELECT status FROM moorings WHERE id = $1`, mAssigned.Id).Scan(&storedStatus); err != nil {
		t.Fatal(err)
	}
	if storedStatus != "available" {
		t.Fatalf("rejected PUT mutated moorings.status to %q, want available", storedStatus)
	}

	// 2. Seed permits, applications, and tenure rows so derived tenure differs from static moorings.status.
	// D-1: legacy status='available', but active tenure + active permit -> derived 'assigned'.
	var pActiveID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO permits (tenant_id, holder_user_id, permit_type_id, mooring_id, permit_number, status)
		VALUES ($1, $2, $3, $4, 'P-219-A', 'active') RETURNING id`,
		e.tenantID, holderUserID, ptID, mAssigned.Id).Scan(&pActiveID); err != nil {
		t.Fatalf("insert active permit: %v", err)
	}
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, permit_id, source_kind)
		VALUES ($1, $2, $3, $4, 'grant')`,
		e.tenantID, mAssigned.Id, holderUserID, pActiveID); err != nil {
		t.Fatalf("insert active tenure: %v", err)
	}
	_ = holderIdentID

	// D-2: legacy status='available', but submitted application -> derived 'applied_for'.
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO permit_applications (tenant_id, permit_type_id, user_id, mooring_id, application_number, status)
		VALUES ($1, $2, $3, $4, 21901, 'submitted')`,
		e.tenantID, ptID, applicantUserID, mApplied.Id); err != nil {
		t.Fatalf("insert submitted app: %v", err)
	}

	// D-3: legacy status='assigned', but permit revoked and tenure ended -> derived 'available'.
	var pRevokedID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO permits (tenant_id, holder_user_id, permit_type_id, mooring_id, permit_number, status)
		VALUES ($1, $2, $3, $4, 'P-219-R', 'revoked') RETURNING id`,
		e.tenantID, holderUserID, ptID, mStaleRevoked.Id).Scan(&pRevokedID); err != nil {
		t.Fatalf("insert revoked permit: %v", err)
	}
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, permit_id, ended_recorded_at, end_reason, source_kind)
		VALUES ($1, $2, $3, $4, now(), 'revoked', 'grant')`,
		e.tenantID, mStaleRevoked.Id, holderUserID, pRevokedID); err != nil {
		t.Fatalf("insert ended tenure: %v", err)
	}

	// D-4: legacy status='assigned', but permit expired -> derived 'expired'.
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO permits (tenant_id, holder_user_id, permit_type_id, mooring_id, permit_number, status)
		VALUES ($1, $2, $3, $4, 'P-219-E', 'expired')`,
		e.tenantID, holderUserID, ptID, mStaleExpired.Id); err != nil {
		t.Fatalf("insert expired permit: %v", err)
	}

	// Updating physicalState succeeds (204) without changing derived tenure.
	if r := admin.put("/api/v1/admin/moorings/"+mAssigned.Id.String(), obj(
		"physicalState", "damaged",
	)); r.StatusCode != 204 {
		t.Fatalf("PUT physicalState status=%d, want 204", r.StatusCode)
	}

	var gotD1 api.Mooring
	decodeStatus(t, admin.get("/api/v1/admin/moorings/"+mAssigned.Id.String()), 200, &gotD1)
	if gotD1.Tenure != api.MooringTenureStateAssigned || gotD1.Status != "assigned" || gotD1.PhysicalState != api.MooringPhysicalStateDamaged {
		t.Fatalf("D-1 got tenure=%q status=%q physicalState=%q, want assigned/assigned/damaged",
			gotD1.Tenure, gotD1.Status, gotD1.PhysicalState)
	}

	var all []api.Mooring
	decodeStatus(t, admin.get("/api/v1/admin/moorings"), 200, &all)
	gotTenures := map[uuid.UUID]api.MooringTenureState{}
	for _, m := range all {
		gotTenures[m.Id] = m.Tenure
	}
	wantTenures := map[uuid.UUID]api.MooringTenureState{
		mAssigned.Id:     api.MooringTenureStateAssigned,
		mApplied.Id:      api.MooringTenureStateAppliedFor,
		mStaleRevoked.Id: api.MooringTenureStateAvailable,
		mStaleExpired.Id: api.MooringTenureStateExpired,
	}
	for id, want := range wantTenures {
		if gotTenures[id] != want {
			t.Fatalf("ListMoorings[%s].Tenure = %q, want %q", id, gotTenures[id], want)
		}
	}

	// 3. /map exposes tenure alongside status under occupancy_only and hides both under fully_hidden.
	type mapResp struct {
		Moorings struct {
			Features []struct {
				Properties map[string]any `json:"properties"`
			} `json:"features"`
		} `json:"moorings"`
	}
	var pubMap mapResp
	decodeStatus(t, anon.get("/api/v1/map"), 200, &pubMap)
	if len(pubMap.Moorings.Features) != 4 {
		t.Fatalf("public map features=%d, want 4", len(pubMap.Moorings.Features))
	}
	for _, f := range pubMap.Moorings.Features {
		if f.Properties["tenure"] != f.Properties["status"] {
			t.Fatalf("public map feature %v tenure=%v != status=%v", f.Properties["label"], f.Properties["tenure"], f.Properties["status"])
		}
	}

	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO harbor_settings (tenant_id, ownership_visibility)
		VALUES ($1, 'fully_hidden')
		ON CONFLICT (tenant_id) DO UPDATE SET ownership_visibility = 'fully_hidden'`, e.tenantID); err != nil {
		t.Fatal(err)
	}
	var hiddenMap mapResp
	decodeStatus(t, anon.get("/api/v1/map"), 200, &hiddenMap)
	for _, f := range hiddenMap.Moorings.Features {
		for _, secret := range []string{"status", "tenure", "physicalState", "ownerName", "ownerUserId", "occupied"} {
			if _, ok := f.Properties[secret]; ok {
				t.Fatalf("fully_hidden public /map leaked %q on %v", secret, f.Properties)
			}
		}
	}
}

func TestMooringTenureHistoryE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	const ptown = "ptown"

	anon := e.anon(t, ptown)
	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	// Second town and non-admin user in ptown.
	var tidB uuid.UUID
	if err := e.superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('glou', 'Gloucester') RETURNING id`).Scan(&tidB); err != nil {
		t.Fatalf("insert glou: %v", err)
	}
	seedApiMember(t, e, tidB, "boss@glou.test", "Glou Admin", "admin")
	adminB := e.client(t, "glou")
	adminB.ensureCSRF()
	if r := adminB.post("/api/v1/auth/login", obj("email", "boss@glou.test", "password", "testpassword12")); r.StatusCode != 200 {
		t.Fatalf("adminB login: %d", r.StatusCode)
	}

	holderOldID, holderOldIdent := seedApiMember(t, e, e.tenantID, "former@ptown.test", "Former Frank", "user")
	holderCurID, holderCurIdent := seedApiMember(t, e, e.tenantID, "current@ptown.test", "Current Clara", "user")
	seedApiMember(t, e, e.tenantID, "boater@ptown.test", "Regular Boater", "user")
	boater := e.client(t, ptown)
	boater.ensureCSRF()
	if r := boater.post("/api/v1/auth/login", obj("email", "boater@ptown.test", "password", "testpassword12")); r.StatusCode != 200 {
		t.Fatalf("boater login: %d", r.StatusCode)
	}

	_, otherTownIdent := seedApiMember(t, e, tidB, "glou-owner@glou.test", "Glou Owner", "user")
	foreignVesselID := seedApiVessel(t, e, tidB, otherTownIdent, "Glou Only Boat", 44, true)
	oldVesselID := seedApiVessel(t, e, e.tenantID, holderOldIdent, "Sea Gull", 28, true)
	curVesselID := seedApiVessel(t, e, e.tenantID, holderCurIdent, "Morning Star", 34, true)

	var ptID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `SELECT id FROM permit_types WHERE tenant_id = $1 AND slug = 'mooring-permit'`, e.tenantID).Scan(&ptID); err != nil {
		t.Fatal(err)
	}

	var m1, mEmpty, mB api.Mooring
	decodeStatus(t, admin.post("/api/v1/admin/moorings", obj(
		"geom", geoPoint(-70.180, 42.050), "status", "available", "label", "H-1",
	)), 200, &m1)
	decodeStatus(t, admin.post("/api/v1/admin/moorings", obj(
		"geom", geoPoint(-70.181, 42.051), "status", "available", "label", "H-Empty",
	)), 200, &mEmpty)
	decodeStatus(t, adminB.post("/api/v1/admin/moorings", obj(
		"geom", geoPoint(-70.660, 42.610), "status", "available", "label", "GB-1",
	)), 200, &mB)

	// Single-vessel permit applications and permits for successive holders on H-1.
	var appOldID, appCurID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO permit_applications (tenant_id, permit_type_id, user_id, mooring_id, vessel_id, application_number, status, vessel_name, vessel_loa_ft)
		VALUES ($1, $2, $3, $4, $5, 23201, 'granted', 'Sea Gull', 28) RETURNING id`,
		e.tenantID, ptID, holderOldID, m1.Id, oldVesselID).Scan(&appOldID); err != nil {
		t.Fatalf("insert old app: %v", err)
	}
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO permit_applications (tenant_id, permit_type_id, user_id, mooring_id, vessel_id, application_number, status, vessel_name, vessel_loa_ft)
		VALUES ($1, $2, $3, $4, $5, 23202, 'granted', 'Morning Star', 34) RETURNING id`,
		e.tenantID, ptID, holderCurID, m1.Id, curVesselID).Scan(&appCurID); err != nil {
		t.Fatalf("insert cur app: %v", err)
	}

	var pOldID, pCurID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO permits (tenant_id, holder_user_id, permit_type_id, application_id, mooring_id, permit_number, status, period_start, period_end)
		VALUES ($1, $2, $3, $4, $5, 'P-OLD-1', 'expired', '2024-05-01', '2024-11-01') RETURNING id`,
		e.tenantID, holderOldID, ptID, appOldID, m1.Id).Scan(&pOldID); err != nil {
		t.Fatalf("insert old permit: %v", err)
	}
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO permits (tenant_id, holder_user_id, permit_type_id, application_id, mooring_id, permit_number, status, period_start, period_end)
		VALUES ($1, $2, $3, $4, $5, 'P-CUR-1', 'active', '2026-05-01', '2026-11-01') RETURNING id`,
		e.tenantID, holderCurID, ptID, appCurID, m1.Id).Scan(&pCurID); err != nil {
		t.Fatalf("insert cur permit: %v", err)
	}

	// Successive tenure entries:
	// 1) Ended entry with missing started_at and ended_at, missing source_ref, and source_kind='unknown'.
	// 2) Ended entry referencing a vessel belonging only to another Authority (must omit vessel).
	// 3) Active backfilled entry with explicit start date and single vessel Morning Star.
	rec1 := time.Date(2024, 1, 10, 12, 0, 0, 0, time.UTC)
	endRec1 := time.Date(2024, 11, 2, 12, 0, 0, 0, time.UTC)
	rec2 := time.Date(2025, 4, 1, 12, 0, 0, 0, time.UTC)
	endRec2 := time.Date(2025, 11, 1, 12, 0, 0, 0, time.UTC)
	startCur := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	recCur := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)

	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO mooring_tenure_history (
			tenant_id, mooring_id, holder_user_id, permit_id, application_id, vessel_id,
			started_at, ended_at, recorded_at, ended_recorded_at, source_kind, source_ref, end_reason, notes
		) VALUES
			($1, $2, $3, $4, $5, $6, NULL, NULL, $7, $8, 'unknown', NULL, 'expired', 'Prior expired season'),
			($1, $2, $3, NULL, NULL, $9, NULL, NULL, $10, $11, 'backfill', NULL, 'unknown', 'Unlinked vessel check'),
			($1, $2, $12, $13, $14, $15, $16, NULL, $17, NULL, 'backfill', NULL, NULL, 'Current holder')`,
		e.tenantID, m1.Id, holderOldID, pOldID, appOldID, oldVesselID,
		rec1, endRec1,
		foreignVesselID, rec2, endRec2,
		holderCurID, pCurID, appCurID, curVesselID, startCur, recCur,
	); err != nil {
		t.Fatalf("insert mooring_tenure_history rows: %v", err)
	}

	// Auth & cross-tenant gates before reading linked records.
	if r := anon.get("/api/v1/admin/moorings/" + m1.Id.String() + "/tenures"); r.StatusCode != 401 {
		t.Fatalf("anon status=%d, want 401", r.StatusCode)
	}
	if r := boater.get("/api/v1/admin/moorings/" + m1.Id.String() + "/tenures"); r.StatusCode != 403 {
		t.Fatalf("boater status=%d, want 403", r.StatusCode)
	}
	if r := admin.get("/api/v1/admin/moorings/" + uuid.NewString() + "/tenures"); r.StatusCode != 404 {
		t.Fatalf("missing mooring status=%d, want 404", r.StatusCode)
	}
	if r := admin.get("/api/v1/admin/moorings/" + mB.Id.String() + "/tenures"); r.StatusCode != 404 {
		t.Fatalf("cross-tenant Town B mooring read by Town A status=%d, want 404", r.StatusCode)
	}
	if r := adminB.get("/api/v1/admin/moorings/" + m1.Id.String() + "/tenures"); r.StatusCode != 404 {
		t.Fatalf("cross-tenant Town A mooring read by Town B status=%d, want 404", r.StatusCode)
	}

	// Empty mooring returns [] (never nil/null) and current=nil.
	var emptyResp api.MooringTenureHistoryResponse
	decodeStatus(t, admin.get("/api/v1/admin/moorings/"+mEmpty.Id.String()+"/tenures"), 200, &emptyResp)
	if emptyResp.Current != nil || emptyResp.History == nil || len(emptyResp.History) != 0 {
		t.Fatalf("empty mooring tenures=%+v, want nil current and empty non-nil history", emptyResp)
	}

	// Full history assertions for H-1.
	res := admin.get("/api/v1/admin/moorings/" + m1.Id.String() + "/tenures")
	var got api.MooringTenureHistoryResponse
	decodeStatus(t, res, 200, &got)
	if got.MooringId != m1.Id {
		t.Fatalf("mooringId=%s, want %s", got.MooringId, m1.Id)
	}
	if got.Current == nil || got.Current.Holder.UserId != holderCurID || got.Current.Holder.Name != "Current Clara" {
		t.Fatalf("current holder=%+v, want Current Clara (%s)", got.Current, holderCurID)
	}
	if got.Current.Vessel == nil || got.Current.Vessel.Id != curVesselID || got.Current.Vessel.Name != "Morning Star" {
		t.Fatalf("current vessel=%+v, want Morning Star", got.Current.Vessel)
	}
	if got.Current.Permit == nil || got.Current.Permit.Id != pCurID || got.Current.Permit.PermitNumber != "P-CUR-1" {
		t.Fatalf("current permit=%+v, want P-CUR-1", got.Current.Permit)
	}
	if got.Current.SourceKind != api.MooringTenureSourceKindBackfill || got.Current.SourceRef != nil {
		t.Fatalf("current sourceKind=%q sourceRef=%v, want backfill/nil", got.Current.SourceKind, got.Current.SourceRef)
	}

	if len(got.History) != 3 {
		b, _ := json.Marshal(got)
		t.Fatalf("history len=%d, want 3: %s", len(got.History), b)
	}
	// First row: current active holder.
	if !got.History[0].Active || got.History[0].StartedAt == nil {
		t.Fatalf("history[0]=%+v, want active with startedAt", got.History[0])
	}
	// Second row: 2025 backfill with unlinked foreign-town vessel -> vessel must be omitted (nil).
	if got.History[1].Active || got.History[1].Vessel != nil {
		t.Fatalf("history[1] leaked non-authority vessel or active=%v: %+v", got.History[1].Active, got.History[1].Vessel)
	}
	if got.History[1].SourceKind != api.MooringTenureSourceKindBackfill {
		t.Fatalf("history[1] sourceKind=%q, want backfill", got.History[1].SourceKind)
	}
	// Third row: 2024 historical unknown-source expired tenure with single vessel Sea Gull and missing dates.
	old := got.History[2]
	if old.Active || old.StartedAt != nil || old.EndedAt != nil {
		t.Fatalf("history[2] dates=%v/%v active=%v, want nil dates and active=false", old.StartedAt, old.EndedAt, old.Active)
	}
	if old.SourceKind != api.MooringTenureSourceKindUnknown || old.SourceRef != nil {
		t.Fatalf("history[2] sourceKind=%q sourceRef=%v, want unknown/nil", old.SourceKind, old.SourceRef)
	}
	if old.EndReason == nil || *old.EndReason != api.MooringTenureEndReasonExpired {
		t.Fatalf("history[2] endReason=%v, want expired", old.EndReason)
	}
	if old.Permit == nil || old.Permit.Status != "expired" || old.Permit.PermitNumber != "P-OLD-1" {
		t.Fatalf("history[2] permit=%+v, want expired P-OLD-1", old.Permit)
	}
	if old.Vessel == nil || old.Vessel.Id != oldVesselID || old.Vessel.Name != "Sea Gull" {
		t.Fatalf("history[2] vessel=%+v, want Sea Gull", old.Vessel)
	}
}
