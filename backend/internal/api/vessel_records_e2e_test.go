package api_test

import (
	"context"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
	"testing"
)

func TestVesselRecordsE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	const host = "ptown"
	admin := e.client(t, host)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatal("admin login", r.StatusCode)
	}
	owner := e.client(t, host)
	owner.ensureCSRF()
	const ownerEmail = "records-owner@ptown.test"
	if r := owner.post("/api/v1/auth/register", obj("email", ownerEmail, "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatal("owner register", r.StatusCode)
	}
	completeProfile(t, owner)
	var types []struct{ Id, Slug string }
	decode(t, owner.get("/api/v1/vessel-types"), &types)
	var typeID string
	for _, typ := range types {
		if typ.Slug == "kayak" {
			typeID = typ.Id
		}
	}
	var vessel struct{ Id string }
	decode(t, owner.post("/api/v1/vessels", obj("vesselTypeId", typeID, "name", "Record history", "lengthFt", 12, "commercial", false)), &vessel)
	var member string
	e.giveRecord(t, ownerEmail)
	if err := e.superPool.QueryRow(ctx, "SELECT id::text FROM users WHERE tenant_id=$1 AND email=$2", e.tenantID, ownerEmail).Scan(&member); err != nil {
		t.Fatal(err)
	}
	var permitType struct{ Id string }
	decode(t, admin.post("/api/v1/admin/permit-types", obj("name", "Vessel access", "priceCents", 4000, "glCodeId", glCodeID(t, admin, "4000-VR"), "active", true, "billingPeriod", "annual", "spatialMode", "none", "requiresVessel", true)), &permitType)
	issued := admin.post("/api/v1/admin/permits/issue", obj("customerUserId", member, "permitTypeId", permitType.Id, "vesselId", vessel.Id, "permitNumber", "VR-1", "payment", "paid", "method", "cash"))
	if issued.StatusCode != 200 {
		t.Fatal("issue", issued.StatusCode)
	}
	var result struct{ PermitId, ApplicationId string }
	decode(t, issued, &result)
	var withdrawn string
	if err := e.superPool.QueryRow(ctx, `INSERT INTO permit_applications(tenant_id,user_id,permit_type_id,application_number,status,vessel_id)
      VALUES($1,$2,$3,900,'withdrawn',$4) RETURNING id::text`, e.tenantID, member, permitType.Id, vessel.Id).Scan(&withdrawn); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `INSERT INTO permit_application_events(tenant_id,application_id,from_status,to_status,actor_kind,actor_user_id)
      VALUES($1,$2,'submitted','withdrawn','applicant',$3)`, e.tenantID, withdrawn, member); err != nil {
		t.Fatal(err)
	}
	for _, reader := range []*client{admin, owner} {
		path := "/api/v1/vessels/" + vessel.Id + "/records"
		if reader == admin {
			path = "/api/v1/admin/vessels/" + vessel.Id + "/records"
		}
		response := reader.get(path)
		if response.StatusCode != 200 {
			t.Fatal("records status", response.StatusCode)
		}
		var records []api.VesselPermitRecord
		decode(t, response, &records)
		if len(records) != 2 {
			t.Fatalf("records=%+v", records)
		}
		var granted, history bool
		for _, record := range records {
			if record.Key.String() == result.PermitId {
				granted = true
				if record.PaymentState != api.VesselPermitRecordPaymentStatePaid || record.Record.BalanceCents != 0 {
					t.Fatalf("ledger=%+v", record)
				}
			}
			if record.Key.String() == withdrawn {
				history = true
				if record.Record.Status != "withdrawn" || record.PaymentState != api.VesselPermitRecordPaymentStateUnbilled {
					t.Fatalf("history=%+v", record)
				}
			}
		}
		if !granted || !history {
			t.Fatal("missing current or historical record")
		}
	}
	var timeline []api.TimelineEntry
	decode(t, owner.get("/api/v1/vessels/"+vessel.Id+"/timeline"), &timeline)
	foundWithdrawal := false
	for _, entry := range timeline {
		if entry.Event != nil && *entry.Event == api.TimelineEntryEventWithdrawn {
			foundWithdrawal = true
		}
	}
	if !foundWithdrawal {
		t.Fatal("withdrawal absent from history")
	}
	stranger := e.client(t, host)
	stranger.ensureCSRF()
	if r := stranger.post("/api/v1/auth/register", obj("email", "records-stranger@ptown.test", "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatal("stranger register", r.StatusCode)
	}
	if r := stranger.get("/api/v1/vessels/" + vessel.Id + "/records"); r.StatusCode != 403 {
		t.Fatal("wrong-owner read", r.StatusCode)
	}
	e.giveRecord(t, "records-stranger@ptown.test")
	var strangerMember string
	if err := e.superPool.QueryRow(ctx, "SELECT id::text FROM users WHERE tenant_id=$1 AND email='records-stranger@ptown.test'", e.tenantID).Scan(&strangerMember); err != nil {
		t.Fatal(err)
	}
	wrong := admin.post("/api/v1/admin/permits/issue", obj("customerUserId", strangerMember, "permitTypeId", permitType.Id, "vesselId", vessel.Id, "permitNumber", "VR-WRONG", "payment", "invoice"))
	if wrong.StatusCode < 400 || wrong.StatusCode >= 500 {
		t.Fatal("wrong-owner issue", wrong.StatusCode)
	}
	var count int
	if err := e.superPool.QueryRow(ctx, "SELECT count(*) FROM permits WHERE permit_number='VR-WRONG'").Scan(&count); err != nil || count != 0 {
		t.Fatal("wrong-owner issue changed data", count, err)
	}
	if r := e.anon(t, host).get("/api/v1/vessels/" + vessel.Id + "/records"); r.StatusCode != 401 {
		t.Fatal("unauthenticated read", r.StatusCode)
	}
	if _, err := e.superPool.Exec(ctx, "INSERT INTO tenants(slug,name) VALUES('gloucester','Gloucester')"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `INSERT INTO users(tenant_id,identity_id,email,role,status)
      SELECT t.id,u.identity_id,u.email,'admin','active' FROM tenants t CROSS JOIN users u
      WHERE t.slug='gloucester' AND u.id=$1`, e.ownerID); err != nil {
		t.Fatal(err)
	}
	otherTown := e.client(t, "gloucester")
	otherTown.ensureCSRF()
	if r := otherTown.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatal("other town login", r.StatusCode)
	}
	if r := otherTown.get("/api/v1/admin/vessels/" + vessel.Id + "/records"); r.StatusCode != 404 {
		t.Fatal("cross-town read", r.StatusCode)
	}
	if r := owner.del("/api/v1/vessels/" + vessel.Id); r.StatusCode != 204 {
		t.Fatal("remove", r.StatusCode)
	}
	if r := owner.get("/api/v1/vessels/" + vessel.Id + "/records"); r.StatusCode != 404 {
		t.Fatal("removed owner read", r.StatusCode)
	}
	if r := admin.get("/api/v1/admin/vessels/" + vessel.Id + "/records"); r.StatusCode != 200 {
		t.Fatal("removed staff history", r.StatusCode)
	}
}
