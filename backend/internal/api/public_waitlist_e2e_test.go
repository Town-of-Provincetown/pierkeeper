package api_test

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/applications"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/google/uuid"
)

func TestPublicWaitlistE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := e.superPool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	var typeID, residentIdentID, residentUserID, app1ID, app2ID, otherTenant, otherType uuid.UUID
	if err := e.superPool.QueryRow(ctx, `SELECT id FROM permit_types WHERE tenant_id=$1 AND spatial_mode='mooring'`, e.tenantID).Scan(&typeID); err != nil {
		t.Fatal(err)
	}
	resHash, err := auth.Hash("residentpass12")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (password_hash,display_name,phone,status) VALUES ($1,'Ada Mariner','+15085550199','active') RETURNING id), e AS (INSERT INTO identity_emails (identity_id,email,is_primary,verified_at) SELECT id,'ada@example.test',true,now() FROM i) SELECT id FROM i`, resHash).Scan(&residentIdentID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `INSERT INTO users (tenant_id,identity_id,email,role,status) VALUES ($1,$2,'ada@example.test','user','active') RETURNING id`, e.tenantID, residentIdentID).Scan(&residentUserID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `INSERT INTO permit_applications (tenant_id,user_id,permit_type_id,application_number,status,waitlisted_at,vessel_name,vessel_loa_ft,applicant_phone) VALUES ($1,$2,$3,1,'offered','2026-01-01T00:00:00Z','Hidden Dinghy',22,'+15085550111') RETURNING id`, e.tenantID, residentUserID, typeID).Scan(&app1ID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `INSERT INTO permit_applications (tenant_id,user_id,permit_type_id,application_number,status,waitlisted_at,vessel_name,vessel_loa_ft,vessel_draft_ft) VALUES ($1,$2,$3,2,'offered','2026-01-02T00:00:00Z','Sea Breeze',28,4) RETURNING id`, e.tenantID, residentUserID, typeID).Scan(&app2ID); err != nil {
		t.Fatal(err)
	}

	anon := e.client(t, "ptown")
	path := "/api/v1/public/waitlist?permitTypeId=" + typeID.String()
	// By default, municipality publication is off -> 404.
	indexResponse := anon.get("/api/v1/public/waitlists")
	if indexResponse.StatusCode != 404 {
		t.Fatalf("index default gate %d", indexResponse.StatusCode)
	}
	indexResponse.Body.Close()
	response := anon.get(path)
	if response.StatusCode != 404 {
		t.Fatalf("default gate %d", response.StatusCode)
	}
	response.Body.Close()

	// Unauthenticated and non-admin callers cannot read or change waitlist settings.
	anon.ensureCSRF()
	if r := anon.get("/api/v1/admin/waitlist/settings"); r.StatusCode != 401 {
		t.Fatalf("anon settings read %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	if r := anon.put("/api/v1/admin/waitlist/settings", obj("enabled", true)); r.StatusCode != 401 {
		t.Fatalf("anon settings write %d", r.StatusCode)
	} else {
		r.Body.Close()
	}

	resident := e.client(t, "ptown")
	resident.ensureCSRF()
	if r := resident.post("/api/v1/auth/login", obj("email", "ada@example.test", "password", "residentpass12")); r.StatusCode != 200 {
		t.Fatalf("resident login %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	if r := resident.put("/api/v1/admin/waitlist/settings", obj("enabled", true)); r.StatusCode != 403 {
		t.Fatalf("resident settings write %d", r.StatusCode)
	} else {
		r.Body.Close()
	}

	admin := e.client(t, "ptown")
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	var settings struct {
		Enabled bool `json:"enabled"`
	}
	decode(t, admin.get("/api/v1/admin/waitlist/settings"), &settings)
	if settings.Enabled {
		t.Fatal("expected public waitlist disabled by default")
	}

	// Admin enables /waitlists for the municipality.
	decode(t, admin.put("/api/v1/admin/waitlist/settings", obj("enabled", true)), &settings)
	if !settings.Enabled {
		t.Fatal("expected enabled=true after PUT")
	}
	var auditCount int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM admin_audit_log WHERE tenant_id=$1 AND action='waitlist.settings.updated'`, e.tenantID).Scan(&auditCount); err != nil || auditCount != 1 {
		t.Fatalf("expected 1 settings audit row, got %d (%v)", auditCount, err)
	}

	// Both rows publish without opt-in once /waitlists is active for the town.
	indexResponse = anon.get("/api/v1/public/waitlists")
	var lists []map[string]any
	decode(t, indexResponse, &lists)
	if len(lists) != 1 || lists[0]["id"] != typeID.String() {
		t.Fatal("existing queue missing when type waitlist mode is none", lists)
	}

	response = anon.get(path)
	if response.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("public data cacheable")
	}
	if response.Header.Get("Referrer-Policy") != "strict-origin" || response.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("public waitlist lost the shared security headers")
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	var rows []map[string]any
	if err := json.Unmarshal(body, &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("expected 2 published entries without opt-in, got %s", body)
	}
	if rows[0]["position"] != float64(1) || rows[0]["applicantName"] != "Ada Mariner" || rows[0]["vesselName"] != "Hidden Dinghy" || rows[0]["vesselLengthFt"] != float64(22) || rows[0]["waitingSince"] != "2026-01-01T00:00:00Z" {
		t.Fatalf("unexpected row 0: %s", body)
	}
	if rows[1]["position"] != float64(2) || rows[1]["applicantName"] != "Ada Mariner" || rows[1]["vesselName"] != "Sea Breeze" || rows[1]["vesselLengthFt"] != float64(28) || rows[1]["waitingSince"] != "2026-01-02T00:00:00Z" {
		t.Fatalf("unexpected row 1: %s", body)
	}
	for _, secret := range []string{"ada@example.test", "5085550199", "5085550111", "userId", app1ID.String(), app2ID.String()} {
		if strings.Contains(string(body), secret) {
			t.Fatalf("leaked private info %q in %s", secret, body)
		}
	}

	// Admin waitlist read returns vessel details + publication controls.
	var adminRows []struct {
		ID             string   `json:"id"`
		Position       int      `json:"position"`
		VesselName     *string  `json:"vesselName"`
		VesselLengthFt *float64 `json:"vesselLengthFt"`
		Suppressed     bool     `json:"suppressed"`
		RedactedFields []string `json:"redactedFields"`
	}
	decode(t, admin.get("/api/v1/admin/waitlist?permitTypeId="+typeID.String()), &adminRows)
	if len(adminRows) != 2 || adminRows[0].Suppressed || adminRows[1].Suppressed || adminRows[1].VesselName == nil || *adminRows[1].VesselName != "Sea Breeze" {
		t.Fatalf("admin waitlist rows: %+v", adminRows)
	}

	// Admin suppresses row 1 and redacts name + vesselName on row 2 without resetting deferrals.
	if r := admin.put("/api/v1/admin/applications/"+app1ID.String()+"/public-waitlist", obj("suppressed", true, "redactedFields", []string{})); r.StatusCode != 204 {
		t.Fatalf("suppress row 1: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	if r := admin.put("/api/v1/admin/applications/"+app2ID.String()+"/public-waitlist", obj("suppressed", false, "redactedFields", []string{"applicantName", "vesselName"})); r.StatusCode != 204 {
		t.Fatalf("redact row 2: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}

	// Public waitlist omits suppressed row 1, keeps row 2 at position 2, and nulls redacted fields.
	response = anon.get(path)
	body, _ = io.ReadAll(response.Body)
	response.Body.Close()
	rows = nil
	if err := json.Unmarshal(body, &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0]["position"] != float64(2) || rows[0]["applicantName"] != nil || rows[0]["vesselName"] != nil || rows[0]["vesselLengthFt"] != float64(28) || rows[0]["waitingSince"] != "2026-01-02T00:00:00Z" {
		t.Fatalf("unexpected redacted projection: %s", body)
	}
	for _, secret := range []string{"Hidden Dinghy", "Sea Breeze", "Ada Mariner", "ada@example.test"} {
		if strings.Contains(string(body), secret) {
			t.Fatalf("leaked redacted/suppressed value %q in %s", secret, body)
		}
	}

	// A foreign permit type and spoofed tenant parameter cannot select another municipality.
	if err := e.superPool.QueryRow(ctx, `INSERT INTO tenants(slug,name) VALUES ('other-public','Other') RETURNING id`).Scan(&otherTenant); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `WITH g AS (INSERT INTO gl_codes(tenant_id,code) VALUES ($1,'TEST') RETURNING id) INSERT INTO permit_types(tenant_id,name,slug,gl_code_id,price_cents,billing_period,spatial_mode) SELECT $1,'Other','other',id,0,'seasonal','none' FROM g RETURNING id`, otherTenant).Scan(&otherType); err != nil {
		t.Fatal(err)
	}
	var otherApp uuid.UUID
	if err := e.superPool.QueryRow(ctx, `WITH u AS (
 INSERT INTO users(tenant_id,identity_id,email,role,status)
 SELECT $1,identity_id,'foreign@example.test','user','active' FROM users WHERE id=$2 RETURNING id
 ) INSERT INTO permit_applications(tenant_id,user_id,permit_type_id,application_number,status,waitlisted_at,public_waitlist_details)
 SELECT $1,u.id,$3,1,'waitlisted','2026-01-01T00:00:00Z','{"suppressed":false,"redactedFields":[],"firstName":"Foreign Secret"}' FROM u RETURNING id`, otherTenant, e.ownerID, otherType).Scan(&otherApp); err != nil {
		t.Fatal(err)
	}
	otherAnon := e.client(t, "other-public")
	if r := otherAnon.get("/api/v1/public/waitlists"); r.StatusCode != 404 {
		t.Fatalf("other town should remain disabled by default, got %d", r.StatusCode)
	} else {
		r.Body.Close()
	}

	details := obj("suppressed", false, "redactedFields", []string{"lastName"}, "firstName", "Ada", "lastName", "Mariner", "town", "Example Town", "vesselWeightLb", 9000, "deferrals", 0)
	endpoint := "/api/v1/admin/applications/" + app2ID.String() + "/public-waitlist"
	response = admin.put("/api/v1/admin/applications/"+otherApp.String()+"/public-waitlist", details)
	if response.StatusCode != 404 {
		t.Fatalf("foreign publication mutation %d", response.StatusCode)
	}
	response.Body.Close()
	var empty []any
	response = anon.get("/api/v1/public/waitlist?permitTypeId=" + otherType.String() + "&tenantId=" + otherTenant.String())
	decode(t, response, &empty)
	if len(empty) != 0 {
		t.Fatal("cross-tenant read")
	}
	// RLS also blocks direct queries with a foreign explicit tenant scope.
	err = e.store.WithTenantTx(ctx, otherTenant, func(q *gen.Queries) error {
		r, err := q.ListPublicWaitlist(ctx, gen.ListPublicWaitlistParams{TenantID: e.tenantID, PermitTypeID: typeID})
		if len(r) != 0 {
			t.Fatal("RLS leak")
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	// Explicit rejection counts once, keeps the original queue timestamp and rejects retries.
	svc := applications.NewService(e.store, e.mail, func(string) string { return "" }, billing.NewService(e.store))
	if err := svc.DeclineOffer(ctx, e.tenantID, app2ID, residentUserID, true); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeclineOffer(ctx, e.tenantID, app2ID, residentUserID, true); err == nil {
		t.Fatal("duplicate rejection accepted")
	}
	var count int
	var at string
	if err := e.superPool.QueryRow(ctx, `SELECT rejected_mooring_offers,to_char(waitlisted_at AT TIME ZONE 'UTC','YYYY-MM-DD') FROM permit_applications WHERE id=$1`, app2ID).Scan(&count, &at); err != nil || count != 1 || at != "2026-01-02" {
		t.Fatalf("count %d at %s: %v", count, at, err)
	}
	// Redacting via PUT without sending deferrals must preserve rejected_mooring_offers.
	if r := admin.put(endpoint, obj("suppressed", false, "redactedFields", []string{"vesselName"})); r.StatusCode != 204 {
		t.Fatalf("redaction without deferrals %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	if err := e.superPool.QueryRow(ctx, `SELECT rejected_mooring_offers FROM permit_applications WHERE id=$1`, app2ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("expected deferrals preserved (1), got %d (%v)", count, err)
	}

	// Anonymous users cannot change publication settings.
	response = anon.put(endpoint, details)
	if response.StatusCode != 401 {
		t.Fatalf("anonymous write %d", response.StatusCode)
	}
	response.Body.Close()
	response = admin.put(endpoint, obj("redactedFields", []string{}))
	if response.StatusCode != 400 {
		t.Fatalf("missing explicit publication decision accepted: %d", response.StatusCode)
	}
	response.Body.Close()
	exec(`UPDATE permit_applications SET status='offered', rejected_mooring_offers=NULL WHERE id=$1`, app2ID)
	if err := svc.DeclineOffer(ctx, e.tenantID, app2ID, residentUserID, true); err != nil {
		t.Fatal(err)
	}
	var unknown *int
	if err := e.superPool.QueryRow(ctx, `SELECT rejected_mooring_offers FROM permit_applications WHERE id=$1`, app2ID).Scan(&unknown); err != nil || unknown != nil {
		t.Fatal("invented historical count", err)
	}
	// Non-mooring declines are not mooring deferrals.
	exec(`UPDATE permit_types SET spatial_mode='none' WHERE id=$1`, typeID)
	exec(`UPDATE permit_applications SET status='offered', rejected_mooring_offers=0 WHERE id=$1`, app2ID)
	if err := svc.DeclineOffer(ctx, e.tenantID, app2ID, residentUserID, true); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT rejected_mooring_offers FROM permit_applications WHERE id=$1`, app2ID).Scan(&count); err != nil || count != 0 {
		t.Fatal("non-mooring offer counted", err)
	}

	// Disabling at the town level turns /waitlists back to 404.
	decode(t, admin.put("/api/v1/admin/waitlist/settings", obj("enabled", false)), &settings)
	if settings.Enabled {
		t.Fatal("expected enabled=false after disabling")
	}
	if r := anon.get(path); r.StatusCode != 404 {
		t.Fatalf("disabled town gate %d", r.StatusCode)
	} else {
		r.Body.Close()
	}

	// Re-enabling town setting while toggling server kill-switch off also returns 404.
	decode(t, admin.put("/api/v1/admin/waitlist/settings", obj("enabled", true)), &settings)
	e.srv.SetPublicWaitlistsEnabled(false)
	if r := anon.get(path); r.StatusCode != 404 {
		t.Fatalf("server kill-switch %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
}
