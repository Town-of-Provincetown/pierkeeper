package api_test

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
	"github.com/google/uuid"
)

func TestAdminVesselTenderLinksE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	const ptown = "ptown"

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}

	boater := e.client(t, ptown)
	boater.ensureCSRF()
	if r := boater.post("/api/v1/auth/register", obj("email", "tender-owner@ptown.test", "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatalf("boater register: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	e.giveRecord(t, "tender-owner@ptown.test")

	var ownerMemberID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `SELECT id FROM users WHERE tenant_id=$1 AND email='tender-owner@ptown.test'`, e.tenantID).Scan(&ownerMemberID); err != nil {
		t.Fatal(err)
	}

	var dinghyTypeID, powerboatTypeID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `SELECT id FROM vessel_types WHERE tenant_id=$1 AND slug='dinghy'`, e.tenantID).Scan(&dinghyTypeID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT id FROM vessel_types WHERE tenant_id=$1 AND slug='powerboat'`, e.tenantID).Scan(&powerboatTypeID); err != nil {
		t.Fatal(err)
	}

	createAdminVessel := func(name string, typeID uuid.UUID, lengthFt float64) uuid.UUID {
		t.Helper()
		r := admin.post("/api/v1/admin/vessels", obj(
			"customerUserId", ownerMemberID,
			"vesselTypeId", typeID,
			"name", name,
			"lengthFt", lengthFt,
			"commercial", false,
			"fieldValues", obj("registration_number", "MA-"+strings.ToUpper(name)),
		))
		if typeID == dinghyTypeID {
			r.Body.Close()
			r = admin.post("/api/v1/admin/vessels", obj(
				"customerUserId", ownerMemberID,
				"vesselTypeId", typeID,
				"name", name,
				"lengthFt", lengthFt,
				"commercial", false,
			))
		}
		if r.StatusCode != 200 {
			raw, _ := io.ReadAll(r.Body)
			r.Body.Close()
			t.Fatalf("createAdminVessel %s: %d %s", name, r.StatusCode, raw)
		}
		var v struct{ Id uuid.UUID }
		decode(t, r, &v)
		return v.Id
	}

	parent1 := createAdminVessel("Heron", powerboatTypeID, 34)
	parent2 := createAdminVessel("Osprey", powerboatTypeID, 38)
	tender1 := createAdminVessel("Pip", dinghyTypeID, 10)
	tender2 := createAdminVessel("Peanut", dinghyTypeID, 8)

	// Unregistered global vessel owned by the boater (not in ptown tenant_vessel_usage).
	var unregisteredID uuid.UUID
	{
		r := boater.post("/api/v1/vessels", obj(
			"vesselTypeId", dinghyTypeID,
			"name", "Private Dinghy",
			"lengthFt", 9,
			"commercial", false,
		))
		if r.StatusCode != 200 {
			raw, _ := io.ReadAll(r.Body)
			r.Body.Close()
			t.Fatalf("boater create unregistered: %d %s", r.StatusCode, raw)
		}
		var v struct{ Id uuid.UUID }
		decode(t, r, &v)
		unregisteredID = v.Id
	}

	expectError := func(rStatus int, rBody io.ReadCloser, wantStatus int, wantField string) {
		t.Helper()
		defer rBody.Close()
		raw, _ := io.ReadAll(rBody)
		if rStatus != wantStatus {
			t.Fatalf("status: want %d got %d: %s", wantStatus, rStatus, raw)
		}
		if wantField != "" {
			var errResp api.ErrorResponse
			if err := json.Unmarshal(raw, &errResp); err != nil || errResp.Field == nil || *errResp.Field != wantField {
				t.Fatalf("field: want %q in %s", wantField, raw)
			}
		}
	}

	// Auth, CSRF, and apex realm checks.
	t.Run("auth_csrf_and_apex", func(t *testing.T) {
		base := "/api/v1/admin/vessels/" + parent1.String() + "/tender-links"
		anon := e.anon(t, ptown)
		if r := anon.get(base); r.StatusCode != 401 {
			t.Fatalf("anon GET: want 401 got %d", r.StatusCode)
		} else {
			r.Body.Close()
		}
		anon.ensureCSRF()
		if r := anon.post(base, obj("tenderVesselId", tender1)); r.StatusCode != 401 {
			t.Fatalf("anon POST: want 401 got %d", r.StatusCode)
		} else {
			r.Body.Close()
		}
		if r := boater.get(base); r.StatusCode != 403 {
			t.Fatalf("boater GET: want 403 got %d", r.StatusCode)
		} else {
			r.Body.Close()
		}
		if r := boater.post(base, obj("tenderVesselId", tender1)); r.StatusCode != 403 {
			t.Fatalf("boater POST: want 403 got %d", r.StatusCode)
		} else {
			r.Body.Close()
		}
		noCSRF := e.client(t, ptown)
		noCSRF.ensureCSRF()
		if r := noCSRF.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
			t.Fatalf("noCSRF login: %d", r.StatusCode)
		} else {
			r.Body.Close()
		}
		noCSRF.csrf = ""
		if r := noCSRF.post(base, obj("tenderVesselId", tender1)); r.StatusCode != 403 {
			t.Fatalf("missing CSRF POST: want 403 got %d", r.StatusCode)
		} else {
			r.Body.Close()
		}
		apexAdmin := e.client(t, "")
		apexAdmin.ensureCSRF()
		if r := apexAdmin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
			t.Fatalf("apex login: %d", r.StatusCode)
		} else {
			r.Body.Close()
		}
		if r := apexAdmin.get(base); r.StatusCode != 403 {
			t.Fatalf("apex GET: want 403 got %d", r.StatusCode)
		} else {
			r.Body.Close()
		}
	})

	// Usage root & validation checks.
	t.Run("validation_and_usage_guards", func(t *testing.T) {
		base := "/api/v1/admin/vessels/" + parent1.String() + "/tender-links"
		r := admin.get("/api/v1/admin/vessels/" + unregisteredID.String() + "/tender-links")
		expectError(r.StatusCode, r.Body, 404, "")

		r = admin.get(base + "?status=bogus")
		expectError(r.StatusCode, r.Body, 400, "status")

		r = admin.get(base + "?asOf=not-a-date")
		expectError(r.StatusCode, r.Body, 400, "asOf")

		r = admin.get("/api/v1/admin/vessels/" + uuid.Nil.String() + "/tender-links")
		expectError(r.StatusCode, r.Body, 400, "id")

		r = admin.post(base, obj())
		expectError(r.StatusCode, r.Body, 400, "tenderVesselId")

		r = admin.post(base, obj("tenderVesselId", parent1))
		expectError(r.StatusCode, r.Body, 400, "tenderVesselId")

		r = admin.post(base, obj("tenderVesselId", unregisteredID))
		expectError(r.StatusCode, r.Body, 404, "tenderVesselId")

		r = admin.post("/api/v1/admin/vessels/"+unregisteredID.String()+"/tender-links", obj("tenderVesselId", tender1))
		expectError(r.StatusCode, r.Body, 404, "")

		r = admin.post(base, obj("tenderVesselId", tender1, "startAt", "invalid-date"))
		expectError(r.StatusCode, r.Body, 400, "startAt")

		r = admin.post(base, obj("tenderVesselId", tender1, "startAt", "2026-06-10T00:00:00Z", "endAt", "2026-06-09T00:00:00Z"))
		expectError(r.StatusCode, r.Body, 400, "endAt")

		r = admin.post(base, obj("tenderVesselId", tender1, "sourceRef", strings.Repeat("a", 201)))
		expectError(r.StatusCode, r.Body, 400, "sourceRef")

		r = admin.post(base, obj("tenderVesselId", tender1, "sourceKind", "bad_kind"))
		expectError(r.StatusCode, r.Body, 400, "sourceKind")

		r = admin.post(base, obj("tenderVesselId", tender1, "endAt", "not-a-date"))
		expectError(r.StatusCode, r.Body, 400, "endAt")

		r = admin.post(base+"/"+uuid.Nil.String()+"/end", obj())
		expectError(r.StatusCode, r.Body, 400, "linkId")

		r = admin.post(base+"/"+uuid.New().String()+"/end", obj())
		expectError(r.StatusCode, r.Body, 404, "")

		r = admin.post(base+"/"+uuid.New().String()+"/end", obj("endAt", "not-a-date"))
		expectError(r.StatusCode, r.Body, 400, "endAt")
	})

	// Multi-parent DAG (D1: B), transitive cycle rejection, end + historical preservation, and no permit side effects.
	var link1, link2 api.VesselTenderLink
	t.Run("dag_cycles_and_history", func(t *testing.T) {
		r := admin.post("/api/v1/admin/vessels/"+parent1.String()+"/tender-links", obj(
			"tenderVesselId", tender1,
			"startAt", "2026-06-01T10:00:00Z",
			"sourceKind", "application",
			"sourceRef", "app-9001",
		))
		if r.StatusCode != 201 {
			raw, _ := io.ReadAll(r.Body)
			r.Body.Close()
			t.Fatalf("create link1: %d %s", r.StatusCode, raw)
		}
		decode(t, r, &link1)
		if link1.ParentVesselId != parent1 || link1.TenderVesselId != tender1 || !link1.Active ||
			link1.ParentVesselName != "Heron" || link1.TenderVesselName != "Pip" ||
			link1.SourceKind != api.VesselTenderLinkSourceKindApplication ||
			link1.SourceRef == nil || *link1.SourceRef != "app-9001" {
			t.Fatalf("unexpected link1: %+v", link1)
		}

		// Same tender serving a second active parent vessel (D1: B).
		r = admin.post("/api/v1/admin/vessels/"+parent2.String()+"/tender-links", obj(
			"tenderVesselId", tender1,
			"startAt", "2026-06-01T11:00:00Z",
		))
		if r.StatusCode != 201 {
			raw, _ := io.ReadAll(r.Body)
			r.Body.Close()
			t.Fatalf("create link2: %d %s", r.StatusCode, raw)
		}
		decode(t, r, &link2)

		// Second level of DAG: tender1 -> tender2.
		r = admin.post("/api/v1/admin/vessels/"+tender1.String()+"/tender-links", obj(
			"tenderVesselId", tender2,
			"startAt", "2026-06-01T12:00:00Z",
		))
		if r.StatusCode != 201 {
			raw, _ := io.ReadAll(r.Body)
			r.Body.Close()
			t.Fatalf("create link3: %d %s", r.StatusCode, raw)
		}
		r.Body.Close()

		// Duplicate active link -> 409.
		r = admin.post("/api/v1/admin/vessels/"+parent1.String()+"/tender-links", obj("tenderVesselId", tender1))
		expectError(r.StatusCode, r.Body, 409, "tenderVesselId")

		// Direct cycle: tender1 -> parent1 -> 409.
		r = admin.post("/api/v1/admin/vessels/"+tender1.String()+"/tender-links", obj("tenderVesselId", parent1))
		expectError(r.StatusCode, r.Body, 409, "tenderVesselId")

		// Transitive cycle: tender2 -> parent2 -> 409.
		r = admin.post("/api/v1/admin/vessels/"+tender2.String()+"/tender-links", obj("tenderVesselId", parent2))
		expectError(r.StatusCode, r.Body, 409, "tenderVesselId")

		// Read both directions on tender1: 2 parentVessels + 1 tender.
		var tender1Links api.VesselTenderLinks
		decode(t, admin.get("/api/v1/admin/vessels/"+tender1.String()+"/tender-links"), &tender1Links)
		if len(tender1Links.ParentVessels) != 2 || len(tender1Links.Tenders) != 1 {
			t.Fatalf("tender1 links: %+v", tender1Links)
		}

		// Adding tender links never created permits, applications, or extra owners.
		var count int
		for _, q := range []string{`SELECT count(*) FROM permit_applications`, `SELECT count(*) FROM permits`, `SELECT count(*) FROM invoices`} {
			if err := e.superPool.QueryRow(ctx, q).Scan(&count); err != nil || count != 0 {
				t.Fatalf("tender link side effect in %s: %d %v", q, count, err)
			}
		}

		// End link1 via mismatched vessel ID -> 404.
		r = admin.post("/api/v1/admin/vessels/"+parent2.String()+"/tender-links/"+link1.Id.String()+"/end", obj())
		expectError(r.StatusCode, r.Body, 404, "")

		// End link1 with invalid endAt before startAt -> 400.
		r = admin.post("/api/v1/admin/vessels/"+parent1.String()+"/tender-links/"+link1.Id.String()+"/end", obj("endAt", "2026-05-01T00:00:00Z"))
		expectError(r.StatusCode, r.Body, 400, "endAt")

		// End link1 cleanly -> 200, active=false, historical row preserved.
		r = admin.post("/api/v1/admin/vessels/"+parent1.String()+"/tender-links/"+link1.Id.String()+"/end", obj("endAt", "2026-06-02T10:00:00Z"))
		if r.StatusCode != 200 {
			raw, _ := io.ReadAll(r.Body)
			r.Body.Close()
			t.Fatalf("end link1: %d %s", r.StatusCode, raw)
		}
		var ended api.VesselTenderLink
		decode(t, r, &ended)
		if ended.Active || ended.EndAt == nil {
			t.Fatalf("ended link1: %+v", ended)
		}

		// Double end -> 409.
		r = admin.post("/api/v1/admin/vessels/"+parent1.String()+"/tender-links/"+link1.Id.String()+"/end", obj())
		expectError(r.StatusCode, r.Body, 409, "endAt")

		// Active view excludes link1; historical view and all view preserve it.
		var activeView, histView, allView, asOfView api.VesselTenderLinks
		decode(t, admin.get("/api/v1/admin/vessels/"+parent1.String()+"/tender-links?status=active"), &activeView)
		if len(activeView.Tenders) != 0 {
			t.Fatalf("activeView tenders: want 0, got %+v", activeView.Tenders)
		}
		decode(t, admin.get("/api/v1/admin/vessels/"+parent1.String()+"/tender-links?status=historical"), &histView)
		if len(histView.Tenders) != 1 || histView.Tenders[0].Id != link1.Id || histView.Tenders[0].Active {
			t.Fatalf("histView tenders: %+v", histView.Tenders)
		}
		decode(t, admin.get("/api/v1/admin/vessels/"+parent1.String()+"/tender-links?status=all"), &allView)
		if len(allView.Tenders) != 1 {
			t.Fatalf("allView tenders: want 1, got %d", len(allView.Tenders))
		}
		decode(t, admin.get("/api/v1/admin/vessels/"+parent1.String()+"/tender-links?status=active&asOf=2026-06-01T15:00:00Z"), &asOfView)
		if len(asOfView.Tenders) != 1 || !asOfView.Tenders[0].Active {
			t.Fatalf("asOfView tenders: %+v", asOfView.Tenders)
		}

		// Audit and Logbook feed recorded both mutations.
		var auditCount int
		if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM admin_audit_log WHERE tenant_id=$1 AND action IN ('vessel.tender_link.add', 'vessel.tender_link.end')`, e.tenantID).Scan(&auditCount); err != nil || auditCount != 4 {
			t.Fatalf("audit count: want 4 got %d (%v)", auditCount, err)
		}
		var feedRes struct {
			Items []struct {
				Kind    string `json:"kind"`
				Summary string `json:"summary"`
				Link    string `json:"link"`
			} `json:"items"`
		}
		decode(t, admin.get("/api/v1/admin/activity?categories=vessels&limit=50"), &feedRes)
		var sawAdded, sawEnded bool
		for _, it := range feedRes.Items {
			if it.Kind == "vessel.tender_link_added" && strings.Contains(it.Summary, "linked Pip as a tender to Heron") && it.Link == "/admin/vessels/"+parent1.String() {
				sawAdded = true
			}
			if it.Kind == "vessel.tender_link_ended" && strings.Contains(it.Summary, "ended the tender link from Pip to Heron") && it.Link == "/admin/vessels/"+parent1.String() {
				sawEnded = true
			}
		}
		if !sawAdded || !sawEnded {
			t.Fatalf("missing feed items: sawAdded=%v sawEnded=%v items=%+v", sawAdded, sawEnded, feedRes.Items)
		}

		// Issuing a permit for parent2 keeps single-vessel permit assignment rules intact (never auto-attaches tender1).
		var pt struct{ Id uuid.UUID }
		decode(t, admin.post("/api/v1/admin/permit-types", obj("name", "Single Vessel Permit", "priceCents", 2500, "glCodeId", glCodeID(t, admin, "4000-SVP"), "active", true, "billingPeriod", "annual", "spatialMode", "none", "requiresVessel", true)), &pt)
		r = admin.post("/api/v1/admin/permits/issue", obj("customerUserId", ownerMemberID, "permitTypeId", pt.Id, "vesselId", parent2, "permitNumber", "SVP-1", "payment", "paid", "method", "cash"))
		if r.StatusCode != 200 {
			raw, _ := io.ReadAll(r.Body)
			r.Body.Close()
			t.Fatalf("issue permit: %d %s", r.StatusCode, raw)
		}
		var issued struct{ PermitId, ApplicationId uuid.UUID }
		decode(t, r, &issued)
		var appVesselID uuid.UUID
		if err := e.superPool.QueryRow(ctx, `SELECT vessel_id FROM permit_applications WHERE id=$1`, issued.ApplicationId).Scan(&appVesselID); err != nil || appVesselID != parent2 {
			t.Fatalf("permit application vessel_id: want %s got %s (%v)", parent2, appVesselID, err)
		}
		var tenderApps int
		if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM permit_applications WHERE vessel_id=$1`, tender1).Scan(&tenderApps); err != nil || tenderApps != 0 {
			t.Fatalf("tender1 unexpectedly attached to permit application: %d %v", tenderApps, err)
		}
	})

	// Cross-town isolation: another town cannot read, create, or end links from ptown.
	t.Run("cross_town_isolation", func(t *testing.T) {
		var otherTid uuid.UUID
		if err := e.superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('wellfleet209', 'Wellfleet') RETURNING id`).Scan(&otherTid); err != nil {
			t.Fatal(err)
		}
		if err := e.vessels.SeedDefaults(ctx, otherTid); err != nil {
			t.Fatal(err)
		}
		if _, err := e.superPool.Exec(ctx, `INSERT INTO users (tenant_id, identity_id, email, role, status)
			SELECT $1, identity_id, email, 'admin', 'active' FROM users WHERE id=$2`, otherTid, e.ownerID); err != nil {
			t.Fatal(err)
		}
		otherAdmin := e.client(t, "wellfleet209")
		otherAdmin.ensureCSRF()
		if r := otherAdmin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
			t.Fatalf("otherAdmin login: %d", r.StatusCode)
		} else {
			r.Body.Close()
		}
		// Before usage in wellfleet209, ptown vessels return 404.
		r := otherAdmin.get("/api/v1/admin/vessels/" + parent2.String() + "/tender-links")
		expectError(r.StatusCode, r.Body, 404, "")

		// Register parent2 and tender1 in wellfleet209: wellfleet209 still sees zero ptown links and cannot end link2.
		if _, err := e.superPool.Exec(ctx, `INSERT INTO tenant_vessel_registrations (tenant_id, vessel_id) VALUES ($1, $2), ($1, $3)`, otherTid, parent2, tender1); err != nil {
			t.Fatal(err)
		}
		var otherLinks api.VesselTenderLinks
		decode(t, otherAdmin.get("/api/v1/admin/vessels/"+parent2.String()+"/tender-links?status=all"), &otherLinks)
		if len(otherLinks.Tenders) != 0 || len(otherLinks.ParentVessels) != 0 {
			t.Fatalf("wellfleet209 leaked ptown links: %+v", otherLinks)
		}
		r = otherAdmin.post("/api/v1/admin/vessels/"+parent2.String()+"/tender-links/"+link2.Id.String()+"/end", obj())
		expectError(r.StatusCode, r.Body, 404, "")
	})
}
