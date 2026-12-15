package api_test

import (
	"context"
	"io"
	"math"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
)

// TestPermitVesselsE2E verifies Issue #23 end-to-end:
// - 0-vessel unclaimed mooring, 1-vessel granted per_foot mooring permit
// - Customer/Admin "Add vessel to permit" creates pending_approval (no swing/fee effect)
// - Admin approve updates mooring swing circle & per-foot fee from largest approved vessel
// - Spatial conflict on approve returns 400 and leaves link pending
// - Admin reject and remove recalculate swing circle & fee from remaining approved vessels
func TestPermitVesselsE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	// Seed a mooring field covering (-70.18, 42.05) and an unclaimed (0-vessel) mooring.
	field := obj("type", "Polygon", "coordinates", [][][]float64{{
		{-70.190, 42.045}, {-70.170, 42.045}, {-70.170, 42.055}, {-70.190, 42.055}, {-70.190, 42.045},
	}})
	if r := admin.post("/api/v1/admin/mooring-fields", obj("name", "Field", "geom", field)); r.StatusCode != 200 {
		t.Fatalf("create field: %d", r.StatusCode)
	}
	if r := admin.post("/api/v1/admin/moorings", obj(
		"geom", obj("type", "Point", "coordinates", []float64{-70.180, 42.050}),
		"status", "available",
		"label", "M-UNCLAIMED",
	)); r.StatusCode != 200 {
		t.Fatalf("create unclaimed mooring: %d", r.StatusCode)
	}

	// Use the built-in Mooring permit type and configure it as per_foot ($10/ft).
	var pts []struct {
		ID          string `json:"id"`
		SpatialMode string `json:"spatialMode"`
	}
	decode(t, admin.get("/api/v1/admin/permit-types"), &pts)
	var mooringTypeID string
	for _, p := range pts {
		if p.SpatialMode == "mooring" {
			mooringTypeID = p.ID
			break
		}
	}
	if mooringTypeID == "" {
		t.Fatal("built-in mooring permit type not found")
	}
	if rPT := putJSON(admin, "/api/v1/admin/permit-types/"+mooringTypeID, obj(
		"name", "Mooring",
		"priceCents", 1000,
		"pricingMode", "per_foot",
		"requiresVessel", true,
		"glCodeId", glCodeID(t, admin, "4000-MOORING"),
		"active", true,
		"billingPeriod", "seasonal",
		"spatialMode", "mooring",
	)); rPT.StatusCode != 200 {
		body, _ := io.ReadAll(rPT.Body)
		t.Fatalf("update mooring permit type: %d (%s)", rPT.StatusCode, body)
	}
	pt := struct{ ID string }{ID: mooringTypeID}

	// Register holder and stranger.
	holder := e.client(t, ptown)
	holder.ensureCSRF()
	if r := holder.post("/api/v1/auth/register", obj("email", "holder23@x.test", "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("register holder: %d", r.StatusCode)
	}
	completeProfile(t, holder)

	stranger := e.client(t, ptown)
	stranger.ensureCSRF()
	if r := stranger.post("/api/v1/auth/register", obj("email", "stranger23@x.test", "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("register stranger: %d", r.StatusCode)
	}

	// Fetch active vessel type.
	var vtypes []struct {
		ID string `json:"id"`
	}
	decode(t, holder.get("/api/v1/vessel-types"), &vtypes)
	if len(vtypes) == 0 {
		t.Fatal("expected at least one vessel type")
	}

	createVessel := func(name string, loa float64) string {
		var v struct {
			ID string `json:"id"`
		}
		r := holder.post("/api/v1/vessels", obj(
			"vesselTypeId", vtypes[0].ID,
			"name", name,
			"lengthFt", loa,
			"commercial", false,
		))
		if r.StatusCode != 200 {
			body, _ := io.ReadAll(r.Body)
			t.Fatalf("create vessel %s: %d (%s)", name, r.StatusCode, body)
		}
		decode(t, r, &v)
		return v.ID
	}

	v25 := createVessel("Skiff 25", 25)
	v40 := createVessel("Cruiser 40", 40)
	v18 := createVessel("Dinghy 18", 18)
	v90 := createVessel("Yacht 90", 90)

	// Holder applies for a mooring at (-70.181, 42.050) with v25.
	var app struct {
		ID string `json:"id"`
	}
	rApp := holder.post("/api/v1/applications", obj(
		"permitTypeId", pt.ID,
		"vesselId", v25,
		"kind", "point",
		"point", obj("type", "Point", "coordinates", []float64{-70.181, 42.050}),
	))
	if rApp.StatusCode != 200 {
		body, _ := io.ReadAll(rApp.Body)
		t.Fatalf("apply: %d (%s)", rApp.StatusCode, body)
	}
	decode(t, rApp, &app)

	if r := admin.post("/api/v1/admin/applications/"+app.ID+"/grant", obj("permitNumber", "M-23-1")); r.StatusCode != 204 {
		body, _ := io.ReadAll(r.Body)
		t.Fatalf("grant: %d (%s)", r.StatusCode, body)
	}

	type permitView struct {
		PermitID          string   `json:"permitId"`
		EffectiveMaxLoaFt *float64 `json:"effectiveMaxLoaFt"`
		EstimatedFeeCents *int     `json:"estimatedFeeCents"`
		Vessels           []struct {
			ID          string   `json:"id"`
			VesselID    string   `json:"vesselId"`
			VesselName  string   `json:"vesselName"`
			VesselLoaFt *float64 `json:"vesselLoaFt"`
			Status      string   `json:"status"`
			IsPrimary   bool     `json:"isPrimary"`
		} `json:"vessels"`
	}
	var pv permitView
	decode(t, holder.get("/api/v1/permits/view/M-23-1"), &pv)
	if len(pv.Vessels) != 1 || pv.Vessels[0].Status != "approved" || !pv.Vessels[0].IsPrimary {
		t.Fatalf("expected 1 primary approved vessel, got %+v", pv.Vessels)
	}
	if pv.EffectiveMaxLoaFt == nil || *pv.EffectiveMaxLoaFt != 25 {
		t.Fatalf("effectiveMaxLoaFt = %v, want 25", pv.EffectiveMaxLoaFt)
	}
	if pv.EstimatedFeeCents == nil || *pv.EstimatedFeeCents != 25000 {
		t.Fatalf("estimatedFeeCents = %v, want 25000", pv.EstimatedFeeCents)
	}

	// Stranger cannot request adding a vessel (404).
	if r := stranger.post("/api/v1/permits/"+pv.PermitID+"/vessels", obj("vesselId", v40)); r.StatusCode != 404 {
		t.Fatalf("stranger add vessel status = %d, want 404", r.StatusCode)
	}

	// Holder requests adding v40 -> pending_approval (does not change effectiveMaxLoaFt or fee).
	var link40 struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	rAdd40 := holder.post("/api/v1/permits/"+pv.PermitID+"/vessels", obj("vesselId", v40))
	if rAdd40.StatusCode != 200 {
		body, _ := io.ReadAll(rAdd40.Body)
		t.Fatalf("request add v40: %d (%s)", rAdd40.StatusCode, body)
	}
	decode(t, rAdd40, &link40)
	if link40.Status != "pending_approval" {
		t.Fatalf("link40 status = %q, want pending_approval", link40.Status)
	}
	decode(t, holder.get("/api/v1/permits/view/M-23-1"), &pv)
	if *pv.EffectiveMaxLoaFt != 25 || *pv.EstimatedFeeCents != 25000 {
		t.Fatalf("pending vessel must not alter fee/LOA, got LOA=%v fee=%v", *pv.EffectiveMaxLoaFt, *pv.EstimatedFeeCents)
	}

	// Admin approves v40 -> mooring swing circle and per-foot fee update to 40 ft.
	if r := admin.post("/api/v1/admin/permits/"+pv.PermitID+"/vessels/"+link40.ID+"/approve", obj()); r.StatusCode != 200 {
		body, _ := io.ReadAll(r.Body)
		t.Fatalf("approve v40: %d (%s)", r.StatusCode, body)
	}
	decode(t, holder.get("/api/v1/permits/view/M-23-1"), &pv)
	if *pv.EffectiveMaxLoaFt != 40 || *pv.EstimatedFeeCents != 40000 {
		t.Fatalf("after approve v40: LOA=%v fee=%v, want 40 / 40000", *pv.EffectiveMaxLoaFt, *pv.EstimatedFeeCents)
	}

	// Verify mooring reservedRadiusM updated to SwingRadiusM(40, DefaultSwingAllowanceM).
	checkMooringRadius := func(wantLoa float64) {
		t.Helper()
		var moorings []struct {
			PermitNumber    string   `json:"permitNumber"`
			ReservedRadiusM *float64 `json:"reservedRadiusM"`
			Status          string   `json:"status"`
		}
		var mapRes struct {
			Moorings struct {
				Features []struct {
					Properties struct {
						PermitNumber    string   `json:"permitNumber"`
						ReservedRadiusM *float64 `json:"reservedRadiusM"`
					} `json:"properties"`
				} `json:"features"`
			} `json:"moorings"`
		}
		_ = moorings
		decode(t, admin.get("/api/v1/map"), &mapRes)
		wantR := spatial.SwingRadiusM(wantLoa, spatial.DefaultSwingAllowanceM)
		for _, f := range mapRes.Moorings.Features {
			if f.Properties.PermitNumber == "M-23-1" {
				if f.Properties.ReservedRadiusM == nil || math.Abs(*f.Properties.ReservedRadiusM-wantR) > 0.05 {
					t.Fatalf("mooring reservedRadiusM = %v, want ~%v (LOA %v)", f.Properties.ReservedRadiusM, wantR, wantLoa)
				}
				return
			}
		}
		t.Fatal("mooring M-23-1 not found on /map")
	}
	checkMooringRadius(40)

	// Approve smaller v18 -> largest approved vessel remains 40 ft.
	var link18 struct {
		ID string `json:"id"`
	}
	decode(t, admin.post("/api/v1/permits/"+pv.PermitID+"/vessels", obj("vesselId", v18)), &link18)
	if r := admin.post("/api/v1/admin/permits/"+pv.PermitID+"/vessels/"+link18.ID+"/approve", obj()); r.StatusCode != 200 {
		t.Fatalf("approve v18: %d", r.StatusCode)
	}
	decode(t, holder.get("/api/v1/permits/view/M-23-1"), &pv)
	if *pv.EffectiveMaxLoaFt != 40 || *pv.EstimatedFeeCents != 40000 {
		t.Fatalf("smaller v18 should keep 40 ft, got LOA=%v fee=%v", *pv.EffectiveMaxLoaFt, *pv.EstimatedFeeCents)
	}
	checkMooringRadius(40)

	// Neighbor mooring 25m away blocks approving a 90 ft vessel (400 spatial refusal).
	if r := admin.post("/api/v1/admin/moorings", obj(
		"geom", obj("type", "Point", "coordinates", []float64{-70.1813, 42.050}),
		"status", "available",
		"label", "M-NEIGHBOR",
		"reservedRadiusM", 10,
	)); r.StatusCode != 200 {
		t.Fatalf("create neighbor mooring: %d", r.StatusCode)
	}
	var link90 struct {
		ID string `json:"id"`
	}
	decode(t, holder.post("/api/v1/permits/"+pv.PermitID+"/vessels", obj("vesselId", v90)), &link90)
	if r := admin.post("/api/v1/admin/permits/"+pv.PermitID+"/vessels/"+link90.ID+"/approve", obj()); r.StatusCode != 400 {
		t.Fatalf("approve conflicting v90 status = %d, want 400", r.StatusCode)
	}

	// Admin rejects v90.
	if r := admin.post("/api/v1/admin/permits/"+pv.PermitID+"/vessels/"+link90.ID+"/reject", obj("reviewNote", "Too large for mooring spacing")); r.StatusCode != 200 {
		t.Fatalf("reject v90: %d", r.StatusCode)
	}

	// Admin removes v40 -> recalculates back to 25 ft (between v25 and v18).
	if r := admin.del("/api/v1/admin/permits/"+pv.PermitID+"/vessels/"+link40.ID); r.StatusCode != 204 {
		t.Fatalf("remove v40: %d", r.StatusCode)
	}
	decode(t, holder.get("/api/v1/permits/view/M-23-1"), &pv)
	if *pv.EffectiveMaxLoaFt != 25 || *pv.EstimatedFeeCents != 25000 {
		t.Fatalf("after remove v40: LOA=%v fee=%v, want 25 / 25000", *pv.EffectiveMaxLoaFt, *pv.EstimatedFeeCents)
	}
	checkMooringRadius(25)

	// Error and validation branches.
	unknownID := "00000000-0000-0000-0000-000000000099"
	if r := holder.post("/api/v1/permits/"+pv.PermitID+"/vessels", obj()); r.StatusCode != 400 {
		t.Fatalf("missing vesselId status = %d, want 400", r.StatusCode)
	}
	if r := holder.post("/api/v1/permits/"+unknownID+"/vessels", obj("vesselId", v40)); r.StatusCode != 404 {
		t.Fatalf("unknown permit add status = %d, want 404", r.StatusCode)
	}
	if r := holder.post("/api/v1/permits/"+pv.PermitID+"/vessels", obj("vesselId", unknownID)); r.StatusCode != 404 {
		t.Fatalf("holder unknown vessel status = %d, want 404", r.StatusCode)
	}
	if r := admin.post("/api/v1/permits/"+pv.PermitID+"/vessels", obj("vesselId", unknownID)); r.StatusCode != 404 {
		t.Fatalf("admin unknown vessel status = %d, want 404", r.StatusCode)
	}
	if r := holder.post("/api/v1/permits/"+pv.PermitID+"/vessels", obj("vesselId", v25)); r.StatusCode != 409 {
		t.Fatalf("duplicate approved vessel status = %d, want 409", r.StatusCode)
	}

	// Non-mooring permit refuses additional vessel links (409).
	var kayakPT struct {
		ID string `json:"id"`
	}
	decode(t, admin.post("/api/v1/admin/permit-types", obj(
		"name", "Kayak 23",
		"priceCents", 3000,
		"glCodeId", glCodeID(t, admin, "7400-KAYAK23"),
		"active", true,
		"billingPeriod", "annual",
		"spatialMode", "none",
		"fields", []any{},
	)), &kayakPT)
	var kayakApp struct {
		ID string `json:"id"`
	}
	decode(t, holder.post("/api/v1/applications", obj("permitTypeId", kayakPT.ID, "fieldValues", obj())), &kayakApp)
	if r := admin.post("/api/v1/admin/applications/"+kayakApp.ID+"/grant", obj("permitNumber", "K-23-1")); r.StatusCode != 204 {
		t.Fatalf("grant kayak: %d", r.StatusCode)
	}
	var kayakPV permitView
	decode(t, holder.get("/api/v1/permits/view/K-23-1"), &kayakPV)
	if r := holder.post("/api/v1/permits/"+kayakPV.PermitID+"/vessels", obj("vesselId", v25)); r.StatusCode != 409 {
		t.Fatalf("non-mooring permit add vessel status = %d, want 409", r.StatusCode)
	}

	// Approve, reject, and remove 404/409 paths.
	if r := admin.post("/api/v1/admin/permits/"+unknownID+"/vessels/"+link90.ID+"/approve", obj()); r.StatusCode != 404 {
		t.Fatalf("approve unknown permit = %d, want 404", r.StatusCode)
	}
	if r := admin.post("/api/v1/admin/permits/"+pv.PermitID+"/vessels/"+unknownID+"/approve", obj()); r.StatusCode != 404 {
		t.Fatalf("approve unknown link = %d, want 404", r.StatusCode)
	}
	if r := admin.post("/api/v1/admin/permits/"+pv.PermitID+"/vessels/"+link90.ID+"/approve", obj()); r.StatusCode != 409 {
		t.Fatalf("approve rejected link = %d, want 409", r.StatusCode)
	}
	if r := admin.post("/api/v1/admin/permits/"+unknownID+"/vessels/"+link90.ID+"/reject", obj()); r.StatusCode != 404 {
		t.Fatalf("reject unknown permit = %d, want 404", r.StatusCode)
	}
	if r := admin.post("/api/v1/admin/permits/"+pv.PermitID+"/vessels/"+unknownID+"/reject", obj()); r.StatusCode != 404 {
		t.Fatalf("reject unknown link = %d, want 404", r.StatusCode)
	}
	if r := admin.post("/api/v1/admin/permits/"+pv.PermitID+"/vessels/"+link90.ID+"/reject", obj()); r.StatusCode != 409 {
		t.Fatalf("reject rejected link = %d, want 409", r.StatusCode)
	}
	if r := admin.del("/api/v1/admin/permits/" + unknownID + "/vessels/" + link90.ID); r.StatusCode != 404 {
		t.Fatalf("remove unknown permit = %d, want 404", r.StatusCode)
	}
	if r := admin.del("/api/v1/admin/permits/" + pv.PermitID + "/vessels/" + unknownID); r.StatusCode != 404 {
		t.Fatalf("remove unknown link = %d, want 404", r.StatusCode)
	}
	if r := admin.del("/api/v1/admin/permits/" + pv.PermitID + "/vessels/" + link90.ID); r.StatusCode != 409 {
		t.Fatalf("remove rejected link = %d, want 409", r.StatusCode)
	}

	// Platform superuser with no town membership acts as town admin when managing permit vessels.
	suHash, err := auth.Hash("superpass2312")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(context.Background(), `WITH i AS (INSERT INTO identities (password_hash,display_name,is_platform_admin,status)
		VALUES ($1,'Super Harbor',true,'active') RETURNING id)
		INSERT INTO identity_emails (identity_id,email,is_primary,verified_at) SELECT id,'su23@harbor.app',true,now() FROM i`, suHash); err != nil {
		t.Fatal(err)
	}
	su := e.anon(t, ptown)
	if r := su.post("/api/v1/auth/login", obj("email", "su23@harbor.app", "password", "superpass2312")); r.StatusCode != 200 {
		t.Fatalf("superuser login: %d", r.StatusCode)
	}
	var suLink struct {
		ID string `json:"id"`
	}
	rSUAdd := su.post("/api/v1/permits/"+pv.PermitID+"/vessels", obj("vesselId", v40))
	if rSUAdd.StatusCode != 200 {
		body, _ := io.ReadAll(rSUAdd.Body)
		t.Fatalf("superuser add vessel: %d (%s)", rSUAdd.StatusCode, body)
	}
	decode(t, rSUAdd, &suLink)
	if r := su.post("/api/v1/admin/permits/"+pv.PermitID+"/vessels/"+suLink.ID+"/reject", obj("reviewNote", "Not needed")); r.StatusCode != 200 {
		t.Fatalf("superuser reject vessel: %d", r.StatusCode)
	}

	// Removing all remaining approved vessels brings the mooring down to zero approved vessels.
	for _, v := range pv.Vessels {
		if v.Status != "approved" {
			continue
		}
		if r := admin.del("/api/v1/admin/permits/" + pv.PermitID + "/vessels/" + v.ID); r.StatusCode != 204 {
			t.Fatalf("remove approved vessel %s: %d", v.VesselName, r.StatusCode)
		}
	}
	decode(t, holder.get("/api/v1/permits/view/M-23-1"), &pv)
	approvedCount := 0
	for _, v := range pv.Vessels {
		if v.Status == "approved" {
			approvedCount++
		}
	}
	if approvedCount != 0 {
		t.Fatalf("approved vessel count after removing all = %d, want 0", approvedCount)
	}
}
