package api_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
	"github.com/google/uuid"
)

// TestMooringFieldWaitlistsE2E verifies per-field waitlist lifecycle, FIFO independence,
// expiration auto-offer isolation, and cross-municipality scoping for issue #4.
func TestMooringFieldWaitlistsE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	const ptown = "ptown"

	harborPoly := map[string]any{
		"type": "Polygon",
		"coordinates": [][][]float64{{
			{-70.20, 42.03}, {-70.16, 42.03}, {-70.16, 42.07}, {-70.20, 42.07}, {-70.20, 42.03},
		}},
	}
	northPoly := map[string]any{
		"type": "Polygon",
		"coordinates": [][][]float64{{
			{-70.19, 42.055}, {-70.17, 42.055}, {-70.17, 42.065}, {-70.19, 42.065}, {-70.19, 42.055},
		}},
	}
	southPoly := map[string]any{
		"type": "Polygon",
		"coordinates": [][][]float64{{
			{-70.19, 42.035}, {-70.17, 42.035}, {-70.17, 42.045}, {-70.19, 42.045}, {-70.19, 42.035},
		}},
	}

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	anon := e.anon(t, ptown)

	if r := admin.post("/api/v1/admin/harbors", obj("name", "Provincetown Harbor", "geom", harborPoly)); r.StatusCode != 200 {
		t.Fatalf("create harbor: %d", r.StatusCode)
	}

	var mooringTypeID string
	if err := e.superPool.QueryRow(ctx,
		`SELECT id::text FROM permit_types WHERE tenant_id = $1 AND slug = 'mooring-permit'`,
		e.tenantID,
	).Scan(&mooringTypeID); err != nil {
		t.Fatalf("lookup mooring-permit type: %v", err)
	}

	// Ensure permits lapse directly without a renewal grace window when backdated.
	if _, err := e.superPool.Exec(ctx,
		`UPDATE permit_types SET renewable = false, renewal_grace_days = 0 WHERE id = $1`,
		mooringTypeID,
	); err != nil {
		t.Fatalf("configure mooring type non-renewable: %v", err)
	}

	// 1. Create Field North (open) and Field South (closed).
	var northField, southField api.Area
	decodeStatus(t, admin.post("/api/v1/admin/mooring-fields", obj(
		"name", "Field North", "geom", northPoly, "waitlistOpen", true,
	)), 200, &northField)
	if northField.WaitlistOpen == nil || !*northField.WaitlistOpen {
		t.Fatalf("Field North waitlistOpen = %v, want true", northField.WaitlistOpen)
	}

	decodeStatus(t, admin.post("/api/v1/admin/mooring-fields", obj(
		"name", "Field South", "geom", southPoly, "waitlistOpen", false,
	)), 200, &southField)
	if southField.WaitlistOpen == nil || *southField.WaitlistOpen {
		t.Fatalf("Field South waitlistOpen = %v, want false", southField.WaitlistOpen)
	}

	// Seed applicants Alice, Bob, Carol, and two berth holders for the expiration tests.
	newMember := func(email, name, vesselName string) (*client, uuid.UUID) {
		_, identID := seedApiMember(t, e, e.tenantID, email, name, "user")
		c := e.client(t, ptown)
		c.ensureCSRF()
		if r := c.post("/api/v1/auth/login", obj("email", email, "password", "testpassword12")); r.StatusCode != 200 {
			t.Fatalf("login %s: %d", email, r.StatusCode)
		}
		completeProfile(t, c)
		vid := seedApiVessel(t, e, e.tenantID, identID, vesselName, 26, false)
		return c, vid
	}
	alice, aliceVessel := newMember("alice@ptown.test", "Alice", "S/V North Wind")
	bob, bobVessel := newMember("bob@ptown.test", "Bob", "S/V Sea Lark")
	carol, carolVessel := newMember("carol@ptown.test", "Carol", "S/V South Star")
	holderS, holderSVessel := newMember("holders@ptown.test", "Holder South", "F/V South")
	holderN, holderNVessel := newMember("holdern@ptown.test", "Holder North", "F/V North")

	// Non-admin cannot create or toggle a field waitlist.
	if r := alice.post("/api/v1/admin/mooring-fields", obj(
		"name", "Unauthorized", "geom", northPoly, "waitlistOpen", true,
	)); r.StatusCode != 403 {
		t.Fatalf("non-admin POST mooring-field status = %d, want 403", r.StatusCode)
	}
	if r := alice.put("/api/v1/admin/mooring-fields/"+southField.Id.String(), obj(
		"waitlistOpen", true,
	)); r.StatusCode != 403 {
		t.Fatalf("non-admin PUT mooring-field status = %d, want 403", r.StatusCode)
	}

	// 2. GET /admin/mooring-fields and GET /map expose waitlistOpen; waitingCount is admin-only.
	var fields []api.Area
	decodeStatus(t, admin.get("/api/v1/admin/mooring-fields"), 200, &fields)
	if len(fields) != 2 {
		t.Fatalf("GET /admin/mooring-fields len = %d, want 2", len(fields))
	}

	type mapFeatureResp struct {
		MooringFields struct {
			Features []struct {
				Properties map[string]any `json:"properties"`
			} `json:"features"`
		} `json:"mooringFields"`
	}
	readMapFields := func(c *client) map[string]map[string]any {
		var resp mapFeatureResp
		decodeStatus(t, c.get("/api/v1/map"), 200, &resp)
		out := map[string]map[string]any{}
		for _, f := range resp.MooringFields.Features {
			if name, ok := f.Properties["name"].(string); ok {
				out[name] = f.Properties
			}
		}
		return out
	}

	adminFields := readMapFields(admin)
	if adminFields["Field North"]["waitlistOpen"] != true {
		t.Fatalf("admin /map Field North waitlistOpen = %v, want true", adminFields["Field North"]["waitlistOpen"])
	}
	if adminFields["Field South"]["waitlistOpen"] != false {
		t.Fatalf("admin /map Field South waitlistOpen = %v, want false", adminFields["Field South"]["waitlistOpen"])
	}
	if _, ok := adminFields["Field North"]["waitingCount"]; !ok {
		t.Fatalf("admin /map missing waitingCount property")
	}

	anonFields := readMapFields(anon)
	if anonFields["Field North"]["waitlistOpen"] != true {
		t.Fatalf("anon /map Field North waitlistOpen = %v, want true", anonFields["Field North"]["waitlistOpen"])
	}
	if _, leaked := anonFields["Field North"]["waitingCount"]; leaked {
		t.Fatalf("anon /map leaked admin waitingCount")
	}

	aliceFields := readMapFields(alice)
	if _, leaked := aliceFields["Field North"]["waitingCount"]; leaked {
		t.Fatalf("member /map leaked admin waitingCount")
	}

	// 3. Joining closed Field South returns 409 with field: mooringFieldId.
	var closedErr api.ErrorResponse
	decodeStatus(t, carol.post("/api/v1/applications", obj(
		"permitTypeId", mooringTypeID,
		"kind", "field_waitlist",
		"mooringFieldId", southField.Id.String(),
		"vesselId", carolVessel.String(),
		"phone", "508-555-0103",
	)), 409, &closedErr)
	if closedErr.Field == nil || *closedErr.Field != "mooringFieldId" {
		t.Fatalf("closed field error field = %v, want mooringFieldId", closedErr.Field)
	}

	// 4. Alice and Bob join open Field North -> real waitlisted status and FIFO #1/#2 of 2.
	var aliceRes, bobRes api.ApplyResult
	decodeStatus(t, alice.post("/api/v1/applications", obj(
		"permitTypeId", mooringTypeID,
		"kind", "field_waitlist",
		"mooringFieldId", northField.Id.String(),
		"vesselId", aliceVessel.String(),
		"phone", "508-555-0101",
	)), 200, &aliceRes)
	if aliceRes.Status != "waitlisted" {
		t.Fatalf("Alice apply status = %q, want waitlisted", aliceRes.Status)
	}

	decodeStatus(t, bob.post("/api/v1/applications", obj(
		"permitTypeId", mooringTypeID,
		"kind", "field_waitlist",
		"mooringFieldId", northField.Id.String(),
		"vesselId", bobVessel.String(),
		"phone", "508-555-0102",
	)), 200, &bobRes)
	if bobRes.Status != "waitlisted" {
		t.Fatalf("Bob apply status = %q, want waitlisted", bobRes.Status)
	}

	// 5. Open Field South and Carol joins -> Carol is #1 of 1; Alice & Bob stay #1 & #2 of 2.
	if r := admin.put("/api/v1/admin/mooring-fields/"+southField.Id.String(), obj(
		"waitlistOpen", true,
	)); r.StatusCode != 204 {
		t.Fatalf("PUT open Field South status = %d, want 204", r.StatusCode)
	}

	var carolRes api.ApplyResult
	decodeStatus(t, carol.post("/api/v1/applications", obj(
		"permitTypeId", mooringTypeID,
		"kind", "field_waitlist",
		"mooringFieldId", southField.Id.String(),
		"vesselId", carolVessel.String(),
		"phone", "508-555-0103",
	)), 200, &carolRes)
	if carolRes.Status != "waitlisted" {
		t.Fatalf("Carol apply status = %q, want waitlisted", carolRes.Status)
	}

	readMine := func(c *client) api.Application {
		var list []api.Application
		decodeStatus(t, c.get("/api/v1/applications/mine"), 200, &list)
		if len(list) != 1 {
			t.Fatalf("/applications/mine len = %d, want 1", len(list))
		}
		return list[0]
	}
	assertRank := func(app api.Application, wantStatus string, wantPos, wantSize int) {
		t.Helper()
		if string(app.Status) != wantStatus {
			t.Fatalf("app %s status = %q, want %q", app.Id, app.Status, wantStatus)
		}
		if app.WaitlistPosition == nil || *app.WaitlistPosition != wantPos {
			t.Fatalf("app %s pos = %v, want %d", app.Id, app.WaitlistPosition, wantPos)
		}
		if app.WaitlistSize == nil || *app.WaitlistSize != wantSize {
			t.Fatalf("app %s size = %v, want %d", app.Id, app.WaitlistSize, wantSize)
		}
	}

	assertRank(readMine(alice), "waitlisted", 1, 2)
	assertRank(readMine(bob), "waitlisted", 2, 2)
	assertRank(readMine(carol), "waitlisted", 1, 1)

	// /map waitingCount reflects per-field counts for admin.
	adminFieldsAfter := readMapFields(admin)
	if got := adminFieldsAfter["Field North"]["waitingCount"]; got != float64(2) {
		t.Fatalf("Field North waitingCount = %v, want 2", got)
	}
	if got := adminFieldsAfter["Field South"]["waitingCount"]; got != float64(1) {
		t.Fatalf("Field South waitingCount = %v, want 1", got)
	}

	// 6. Field-filtered admin waitlist list & paged directory return independent ranks.
	var northList []api.WaitlistEntry
	decodeStatus(t, admin.get("/api/v1/admin/waitlist?permitTypeId="+mooringTypeID+"&mooringFieldId="+northField.Id.String()), 200, &northList)
	if len(northList) != 2 || northList[0].Position != 1 || northList[1].Position != 2 {
		t.Fatalf("Field North waitlist = %+v, want positions 1 and 2", northList)
	}
	if northList[0].MooringFieldId == nil || *northList[0].MooringFieldId != northField.Id {
		t.Fatalf("Field North entry missing mooringFieldId: %+v", northList[0])
	}
	if northList[0].MooringFieldName == nil || *northList[0].MooringFieldName != "Field North" {
		t.Fatalf("Field North entry mooringFieldName = %v, want Field North", northList[0].MooringFieldName)
	}

	var southDir api.WaitlistDirectoryPage
	decodeStatus(t, admin.get("/api/v1/admin/waitlist/directory?mooringFieldId="+southField.Id.String()), 200, &southDir)
	if len(southDir.Items) != 1 || southDir.Items[0].Position != 1 || southDir.Items[0].QueueSize != 1 {
		t.Fatalf("Field South directory = %+v, want 1 item at #1 of 1", southDir.Items)
	}

	// 7. Grant active permit S-1 inside Field South and N-1 inside Field North.
	grantSpot := func(c *client, lng, lat float64, vesselID uuid.UUID, permitNo string) (appID, mooringID string) {
		var res api.ApplyResult
		decodeStatus(t, c.post("/api/v1/applications", obj(
			"permitTypeId", mooringTypeID,
			"kind", "point",
			"point", geoPoint(lng, lat),
			"vesselId", vesselID.String(),
			"phone", "508-555-0199",
		)), 200, &res)
		if r := admin.post("/api/v1/admin/applications/"+res.Id.String()+"/approve", obj("note", "ok")); r.StatusCode != 204 {
			t.Fatalf("approve %s: %d", permitNo, r.StatusCode)
		}
		if r := admin.post("/api/v1/admin/applications/"+res.Id.String()+"/grant", obj("permitNumber", permitNo)); r.StatusCode != 204 {
			t.Fatalf("grant %s: %d", permitNo, r.StatusCode)
		}
		var mid string
		if err := e.superPool.QueryRow(ctx,
			`SELECT mooring_id::text FROM permit_applications WHERE id = $1`, res.Id,
		).Scan(&mid); err != nil {
			t.Fatalf("query mooring_id for %s: %v", permitNo, err)
		}
		return res.Id.String(), mid
	}

	_, southMooringID := grantSpot(holderS, -70.18, 42.04, holderSVessel, "S-1")
	_, northMooringID := grantSpot(holderN, -70.18, 42.06, holderNVessel, "N-1")

	// 8. Lapse S-1 only -> sweep offers freed South mooring to Carol (Field South), NOT Alice.
	if _, err := e.superPool.Exec(ctx,
		`UPDATE permits SET period_end = now() - interval '10 days' WHERE permit_number = 'S-1'`,
	); err != nil {
		t.Fatalf("backdate S-1: %v", err)
	}
	if r := admin.post("/api/v1/admin/permits/run-expiration-sweep", nil); r.StatusCode != 200 {
		t.Fatalf("run-expiration-sweep (South): %d", r.StatusCode)
	}

	carolApp := readMine(carol)
	if carolApp.Status != "offered" {
		t.Fatalf("Carol status after S-1 lapse = %q, want offered", carolApp.Status)
	}
	if aliceApp := readMine(alice); aliceApp.Status != "waitlisted" {
		t.Fatalf("Alice (Field North) status after S-1 lapse = %q, want waitlisted", aliceApp.Status)
	}

	// Carol declines (stay=true): no other Field South waiter -> South mooring becomes expired; Alice stays untouched.
	if r := carol.post("/api/v1/applications/"+carolRes.Id.String()+"/decline-offer", obj("stay", true)); r.StatusCode != 204 {
		t.Fatalf("Carol decline-offer: %d", r.StatusCode)
	}
	assertRank(readMine(carol), "waitlisted", 1, 1)
	assertRank(readMine(alice), "waitlisted", 1, 2)

	var southMooringStatus string
	if err := e.superPool.QueryRow(ctx, `SELECT status FROM moorings WHERE id = $1`, southMooringID).Scan(&southMooringStatus); err != nil {
		t.Fatalf("query South mooring status: %v", err)
	}
	if southMooringStatus != "expired" {
		t.Fatalf("South mooring status after empty decline = %q, want expired", southMooringStatus)
	}

	// 9. Lapse N-1 -> sweep offers North mooring to Alice -> Alice declines (stay=true) -> Bob offered -> Bob accepts.
	if _, err := e.superPool.Exec(ctx,
		`UPDATE permits SET period_end = now() - interval '10 days' WHERE permit_number = 'N-1'`,
	); err != nil {
		t.Fatalf("backdate N-1: %v", err)
	}
	if r := admin.post("/api/v1/admin/permits/run-expiration-sweep", nil); r.StatusCode != 200 {
		t.Fatalf("run-expiration-sweep (North): %d", r.StatusCode)
	}

	if aliceApp := readMine(alice); aliceApp.Status != "offered" {
		t.Fatalf("Alice status after N-1 lapse = %q, want offered", aliceApp.Status)
	}
	if r := alice.post("/api/v1/applications/"+aliceRes.Id.String()+"/decline-offer", obj("stay", true)); r.StatusCode != 204 {
		t.Fatalf("Alice decline-offer: %d", r.StatusCode)
	}
	if bobApp := readMine(bob); bobApp.Status != "offered" {
		t.Fatalf("Bob status after Alice decline = %q, want offered", bobApp.Status)
	}
	if r := bob.post("/api/v1/applications/"+bobRes.Id.String()+"/accept-offer", obj()); r.StatusCode != 204 {
		t.Fatalf("Bob accept-offer: %d", r.StatusCode)
	}
	if bobApp := readMine(bob); bobApp.Status != "granted" {
		t.Fatalf("Bob status after accept-offer = %q, want granted", bobApp.Status)
	}

	var northMooringStatus string
	if err := e.superPool.QueryRow(ctx, `SELECT status FROM moorings WHERE id = $1`, northMooringID).Scan(&northMooringStatus); err != nil {
		t.Fatalf("query North mooring status: %v", err)
	}
	if northMooringStatus != "assigned" {
		t.Fatalf("North mooring status after Bob accept = %q, want assigned", northMooringStatus)
	}

	var activeTenureCount int
	if err := e.superPool.QueryRow(ctx,
		`SELECT count(*) FROM mooring_tenure_history WHERE mooring_id = $1 AND ended_at IS NULL`,
		northMooringID,
	).Scan(&activeTenureCount); err != nil {
		t.Fatalf("query North active tenure: %v", err)
	}
	if activeTenureCount != 1 {
		t.Fatalf("North active tenure count = %d, want 1", activeTenureCount)
	}

	// 10. Cross-municipality isolation: Gloucester applicant & admin cannot touch Provincetown fields.
	var glouID uuid.UUID
	if err := e.superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug, name) VALUES ('glou', 'Gloucester') RETURNING id`,
	).Scan(&glouID); err != nil {
		t.Fatalf("insert glou tenant: %v", err)
	}
	var glouGLID uuid.UUID
	if err := e.superPool.QueryRow(ctx,
		`INSERT INTO gl_codes (tenant_id, code, description) VALUES ($1, '100-01', 'Mooring fees') RETURNING id`,
		glouID,
	).Scan(&glouGLID); err != nil {
		t.Fatalf("insert glou gl_code: %v", err)
	}
	var glouTypeID uuid.UUID
	if err := e.superPool.QueryRow(ctx,
		`INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, active, billing_period, spatial_mode, waitlist_mode, capacity_mode, requires_vessel)
		 VALUES ($1, 'Mooring permit', 'mooring-permit', 0, $2, true, 'seasonal', 'mooring', 'none', 'unlimited', true)
		 RETURNING id`,
		glouID, glouGLID,
	).Scan(&glouTypeID); err != nil {
		t.Fatalf("insert glou permit_type: %v", err)
	}

	seedApiMember(t, e, glouID, "glou-admin@glou.test", "Gloucester HM", "admin")
	_, glouMemberIdent := seedApiMember(t, e, glouID, "glou-boater@glou.test", "Gloucester Boater", "user")
	glouVessel := seedApiVessel(t, e, glouID, glouMemberIdent, "F/V Gloucester", 30, false)

	glouAdmin := e.client(t, "glou")
	glouAdmin.ensureCSRF()
	if r := glouAdmin.post("/api/v1/auth/login", obj("email", "glou-admin@glou.test", "password", "testpassword12")); r.StatusCode != 200 {
		t.Fatalf("glou admin login: %d", r.StatusCode)
	}
	if r := glouAdmin.put("/api/v1/admin/mooring-fields/"+northField.Id.String(), obj("waitlistOpen", false)); r.StatusCode != 404 {
		t.Fatalf("cross-tenant PUT mooring-field status = %d, want 404", r.StatusCode)
	}

	glouUser := e.client(t, "glou")
	glouUser.ensureCSRF()
	if r := glouUser.post("/api/v1/auth/login", obj("email", "glou-boater@glou.test", "password", "testpassword12")); r.StatusCode != 200 {
		t.Fatalf("glou user login: %d", r.StatusCode)
	}
	resp := glouUser.post("/api/v1/applications", obj(
		"permitTypeId", glouTypeID.String(),
		"kind", "field_waitlist",
		"mooringFieldId", northField.Id.String(),
		"vesselId", glouVessel.String(),
		"phone", "978-555-0100",
	))
	if resp.StatusCode != 400 {
		t.Fatalf("cross-tenant field_waitlist apply status = %d, want 400", resp.StatusCode)
	}
	var crossErr api.ErrorResponse
	if err := json.NewDecoder(resp.Body).Decode(&crossErr); err != nil {
		t.Fatalf("decode cross-tenant error: %v", err)
	}
	if crossErr.Field == nil || *crossErr.Field != "mooringFieldId" {
		t.Fatalf("cross-tenant error field = %v, want mooringFieldId", crossErr.Field)
	}
}
