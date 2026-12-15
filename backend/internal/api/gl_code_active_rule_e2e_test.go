package api_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/permits"
)

// The town's rule: every product or service must have a GL code to be active. These tests
// cover each place that enforces it, and that residents never see a GL code.

// refusalOf reads an ErrorResponse and checks the status.
func refusalOf(t *testing.T, r *http.Response, want int) (msg, field string) {
	t.Helper()
	if r.StatusCode != want {
		b, _ := io.ReadAll(r.Body)
		t.Fatalf("want %d, got %d: %s", want, r.StatusCode, b)
	}
	var body struct {
		Message string  `json:"message"`
		Field   *string `json:"field"`
	}
	decode(t, r, &body)
	if body.Field != nil {
		field = *body.Field
	}
	return body.Message, field
}

// inactiveGLCode creates a registry entry and deactivates it (it is not in use yet).
func inactiveGLCode(t *testing.T, admin *client, code string) string {
	t.Helper()
	id := glCodeID(t, admin, code)
	if r := putJSON(admin, "/api/v1/admin/gl-codes/"+id, obj("active", false)); r.StatusCode != 200 {
		t.Fatalf("deactivate %s: %d", code, r.StatusCode)
	}
	return id
}

func TestGLCodeActiveRuleE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	const ptown = "ptown"

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	typeBody := func(name, gl string, active bool) map[string]any {
		return obj("name", name, "priceCents", 1000, "glCodeId", gl, "active", active,
			"billingPeriod", "annual", "spatialMode", "none")
	}
	const wantMsg = "Choose a GL code before making this permit type active."

	// --- 1. permit types: an active type needs an active, real GL code ---
	offGL := inactiveGLCode(t, admin, "9500-OFF")
	if msg, field := refusalOf(t, admin.post("/api/v1/admin/permit-types", typeBody("Kayak Rack", offGL, true)), 400); msg != wantMsg || field != "glCodeId" {
		t.Fatalf("active type with an inactive GL code: %q %q", msg, field)
	}
	// The 0061 placeholder, in any case.
	var placeholder string
	if err := e.superPool.QueryRow(ctx,
		`INSERT INTO gl_codes (tenant_id, code) VALUES ($1, 'Unassigned') RETURNING id::text`, e.tenantID).Scan(&placeholder); err != nil {
		t.Fatalf("placeholder: %v", err)
	}
	if msg, field := refusalOf(t, admin.post("/api/v1/admin/permit-types", typeBody("Kayak Rack", placeholder, true)), 400); msg != wantMsg || field != "glCodeId" {
		t.Fatalf("active type with the placeholder: %q %q", msg, field)
	}
	// An inactive draft may keep any existing GL code.
	if r := admin.post("/api/v1/admin/permit-types", typeBody("Draft", offGL, false)); r.StatusCode != 200 {
		t.Fatalf("inactive draft with an inactive GL code: %d", r.StatusCode)
	}
	// A type saved inactive on an active code, whose code then goes inactive: activating it
	// later is refused, because the RESULTING state has an inactive GL code.
	kayakGL := glCodeID(t, admin, "9510-KAYAK")
	var kayak struct {
		ID string `json:"id"`
	}
	r := admin.post("/api/v1/admin/permit-types", typeBody("Kayak Rack", kayakGL, false))
	if r.StatusCode != 200 {
		t.Fatalf("inactive kayak rack: %d", r.StatusCode)
	}
	decode(t, r, &kayak)
	if r := putJSON(admin, "/api/v1/admin/gl-codes/"+kayakGL, obj("active", false)); r.StatusCode != 200 {
		t.Fatalf("deactivate a code only an inactive type uses: %d", r.StatusCode)
	}
	if msg, field := refusalOf(t, putJSON(admin, "/api/v1/admin/permit-types/"+kayak.ID, typeBody("Kayak Rack", kayakGL, true)), 400); msg != wantMsg || field != "glCodeId" {
		t.Fatalf("activate with a stored inactive GL code: %q %q", msg, field)
	}
	var stillInactive bool
	if err := e.superPool.QueryRow(ctx, `SELECT NOT active FROM permit_types WHERE id=$1`, kayak.ID).Scan(&stillInactive); err != nil || !stillInactive {
		t.Fatalf("a refused activation changes nothing: %v %v", stillInactive, err)
	}
	// Once the code is active again (the find-or-create reactivates it), activation works.
	glCodeID(t, admin, "9510-KAYAK")
	if r := putJSON(admin, "/api/v1/admin/permit-types/"+kayak.ID, typeBody("Kayak Rack", kayakGL, true)); r.StatusCode != 200 {
		t.Fatalf("activate with an active GL code: %d", r.StatusCode)
	}
	// Deactivating is always allowed, even onto an inactive code.
	if r := putJSON(admin, "/api/v1/admin/permit-types/"+kayak.ID, typeBody("Kayak Rack", offGL, false)); r.StatusCode != 200 {
		t.Fatalf("deactivate onto an inactive code: %d", r.StatusCode)
	}
	if r := putJSON(admin, "/api/v1/admin/permit-types/"+kayak.ID, typeBody("Kayak Rack", kayakGL, true)); r.StatusCode != 200 {
		t.Fatalf("reactivate: %d", r.StatusCode)
	}
	// An ALREADY-active type saved onto an unusable code, still active: a different message,
	// because the admin did not ask to activate it.
	const activeMsg = "This active permit type needs a real GL code. Choose one, or turn Active off."
	if msg, field := refusalOf(t, putJSON(admin, "/api/v1/admin/permit-types/"+kayak.ID, typeBody("Kayak Rack", offGL, true)), 400); msg != activeMsg || field != "glCodeId" {
		t.Fatalf("an active type onto an inactive code: %q %q", msg, field)
	}
	// A body with no "active" field keeps the stored value (active here), so a GL swap onto
	// an unusable code is refused the same way.
	noActive := typeBody("Kayak Rack", placeholder, true)
	delete(noActive, "active")
	if msg, _ := refusalOf(t, putJSON(admin, "/api/v1/admin/permit-types/"+kayak.ID, noActive), 400); msg != activeMsg {
		t.Fatalf("a GL swap with no active field: %q", msg)
	}
	// The service's own partial update (only the GL code) is refused too, and changes nothing.
	kayakUUID := uuid.MustParse(kayak.ID)
	offUUID := uuid.MustParse(offGL)
	if err := permits.NewService(e.store).Update(ctx, e.tenantID, kayakUUID, permits.UpdateInput{GLCodeID: &offUUID}); !errors.Is(err, permits.ErrActiveTypeNeedsGLCode) {
		t.Fatalf("partial GL swap on an active type: %v", err)
	}
	var storedGL string
	if err := e.superPool.QueryRow(ctx, `SELECT gl_code_id::text FROM permit_types WHERE id=$1`, kayak.ID).Scan(&storedGL); err != nil || storedGL != kayakGL {
		t.Fatalf("a refused partial update keeps the GL code: %q %v", storedGL, err)
	}

	// The built-in mooring type follows the same rule.
	var types []struct {
		ID          string `json:"id"`
		SpatialMode string `json:"spatialMode"`
	}
	decode(t, admin.get("/api/v1/admin/permit-types"), &types)
	mooringID := ""
	for _, p := range types {
		if p.SpatialMode == "mooring" {
			mooringID = p.ID
		}
	}
	if mooringID == "" {
		t.Fatal("no built-in mooring type")
	}
	if msg, field := refusalOf(t, putJSON(admin, "/api/v1/admin/permit-types/"+mooringID, obj(
		"name", "Mooring permit", "priceCents", 0, "glCodeId", offGL, "active", true,
		"billingPeriod", "seasonal", "spatialMode", "mooring", "requiresVessel", true)), 400); field != "glCodeId" || !strings.HasPrefix(msg, "This active permit type") {
		t.Fatalf("mooring type onto an inactive code: %q %q", msg, field)
	}

	// --- 2. GL codes: deactivating a code an active type uses is refused, naming it ---
	if msg, field := refusalOf(t, putJSON(admin, "/api/v1/admin/gl-codes/"+kayakGL, obj("active", false)), 409); msg != "Used by Kayak Rack (permit type). Give it another GL code first." || field != "active" {
		t.Fatalf("deactivate a code an active type uses: %q %q", msg, field)
	}
	// No code may be renamed to the reserved placeholder, in any case.
	for _, name := range []string{"UNASSIGNED", " unassigned "} {
		if msg, field := refusalOf(t, putJSON(admin, "/api/v1/admin/gl-codes/"+offGL, obj("code", name)), 400); msg != "UNASSIGNED is reserved." || field != "code" {
			t.Fatalf("rename to %q: %q %q", name, msg, field)
		}
	}
	// Nor may the find-or-create make it.
	for _, name := range []string{"UNASSIGNED", "Unassigned"} {
		if msg, field := refusalOf(t, admin.post("/api/v1/admin/gl-codes", obj("code", name)), 400); msg != "UNASSIGNED is reserved." || field != "code" {
			t.Fatalf("create %q: %q %q", name, msg, field)
		}
	}
	// A PUT with no "active" field leaves an inactive type inactive.
	var draftType struct {
		ID string `json:"id"`
	}
	decode(t, admin.post("/api/v1/admin/permit-types", typeBody("Quiet draft", offGL, false)), &draftType)
	noActiveDraft := typeBody("Quiet draft", offGL, false)
	delete(noActiveDraft, "active")
	if r := putJSON(admin, "/api/v1/admin/permit-types/"+draftType.ID, noActiveDraft); r.StatusCode != 200 {
		t.Fatalf("PUT without active on an inactive type: %d", r.StatusCode)
	}
	var draftActive bool
	if err := e.superPool.QueryRow(ctx, `SELECT active FROM permit_types WHERE id=$1`, draftType.ID).Scan(&draftActive); err != nil || draftActive {
		t.Fatalf("a PUT without active must leave the type inactive: active=%v %v", draftActive, err)
	}
	// A rename of a code in use is still fine.
	if r := putJSON(admin, "/api/v1/admin/gl-codes/"+kayakGL, obj("description", "Kayak racks")); r.StatusCode != 200 {
		t.Fatalf("describe a code in use: %d", r.StatusCode)
	}

	// --- 3. the fee GL code ---
	feeGL := glCodeID(t, admin, "9530-FEE")
	settings := func(mode string, gl string, capCents any) map[string]any {
		return obj("convenienceFeeMode", mode, "convenienceFeePercentBp", 290, "convenienceFeeFixedCents", 30,
			"convenienceFeeGlCodeId", gl, "contributionCapCents", capCents)
	}
	// Saving with an inactive fee GL code when one is required → 400.
	if _, field := refusalOf(t, putJSON(admin, "/api/v1/admin/finance-settings", settings("pass_through", offGL, nil)), 400); field != "convenienceFeeGlCodeId" {
		t.Fatalf("pass_through with an inactive fee GL code: field %q", field)
	}
	if r := putJSON(admin, "/api/v1/admin/finance-settings", settings("pass_through", feeGL, nil)); r.StatusCode != 200 {
		t.Fatalf("pass_through with an active fee GL code: %d", r.StatusCode)
	}
	feeMsg := "Used as the processing-fee GL code. Choose another fee GL code first."
	if msg, field := refusalOf(t, putJSON(admin, "/api/v1/admin/gl-codes/"+feeGL, obj("active", false)), 409); msg != feeMsg || field != "active" {
		t.Fatalf("deactivate the pass_through fee code: %q %q", msg, field)
	}
	// absorb with a cap: the payer may still pay a fee.
	if r := putJSON(admin, "/api/v1/admin/finance-settings", settings("absorb", feeGL, 1000)); r.StatusCode != 200 {
		t.Fatalf("absorb with a cap: %d", r.StatusCode)
	}
	if msg, _ := refusalOf(t, putJSON(admin, "/api/v1/admin/gl-codes/"+feeGL, obj("active", false)), 409); msg != feeMsg {
		t.Fatalf("deactivate the capped-absorb fee code: %q", msg)
	}
	// absorb with no cap: the payer never pays a fee, so the code may go.
	if r := putJSON(admin, "/api/v1/admin/finance-settings", settings("absorb", feeGL, nil)); r.StatusCode != 200 {
		t.Fatalf("absorb with no cap: %d", r.StatusCode)
	}
	if r := putJSON(admin, "/api/v1/admin/gl-codes/"+feeGL, obj("active", false)); r.StatusCode != 200 {
		t.Fatalf("deactivate the fee code under full absorb: %d", r.StatusCode)
	}

	// --- 4. manual invoice lines ---
	boater := e.client(t, ptown)
	boater.ensureCSRF()
	boater.post("/api/v1/auth/register", obj("email", "glrule@x.test", "password", "supersecret12"))
	var holderID string
	e.giveRecord(t, "glrule@x.test")
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM users WHERE email='glrule@x.test'`).Scan(&holderID); err != nil {
		t.Fatalf("holder id: %v", err)
	}
	msg, field := refusalOf(t, admin.post("/api/v1/admin/invoices", obj(
		"holderUserId", holderID, "sendEmail", false,
		"lines", []any{
			obj("description", "Cleat", "amountCents", 500, "glCodeId", kayakGL),
			obj("description", "Rope", "amountCents", 300, "glCodeId", offGL),
		},
	)), 400)
	if field != "lines[1].glCodeId" || !strings.Contains(msg, "not an active GL code") {
		t.Fatalf("manual line with an inactive GL code: %q %q", msg, field)
	}
	var charges int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM charges WHERE holder_user_id=$1`, holderID).Scan(&charges); err != nil || charges != 0 {
		t.Fatalf("a refused invoice writes nothing: %d %v", charges, err)
	}
}

// TestResidentReadsHideGLCodeE2E: a GL code is internal. The holder's reads never carry
// it; the same records read by an admin do.
func TestResidentReadsHideGLCodeE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	holder := e.client(t, ptown)
	holder.ensureCSRF()
	if r := holder.post("/api/v1/auth/register", obj("email", "nogl@x.test", "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("register: %d", r.StatusCode)
	}
	completeProfile(t, holder)

	var pt struct {
		ID     string `json:"id"`
		Fields []struct {
			ID string `json:"id"`
		} `json:"fields"`
	}
	decode(t, admin.post("/api/v1/admin/permit-types", obj(
		"name", "Dinghy dock", "priceCents", 5000, "glCodeId", glCodeID(t, admin, "7700-DINGHY"), "active", true,
		"billingPeriod", "annual", "spatialMode", "none",
		"fields", []any{obj("label", "Notes", "type", "text", "requirement", "required_to_submit")},
	)), &pt)
	var app struct{ Id string }
	decode(t, holder.post("/api/v1/applications", obj("permitTypeId", pt.ID, "fieldValues", obj(pt.Fields[0].ID, "hi"))), &app)
	if r := admin.post("/api/v1/admin/applications/"+app.Id+"/grant", obj("permitNumber", "DD-1")); r.StatusCode != 204 {
		t.Fatalf("grant: %d", r.StatusCode)
	}

	raw := func(c *client, path string) string {
		t.Helper()
		r := c.get(path)
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode != 200 {
			t.Fatalf("GET %s: %d %s", path, r.StatusCode, b)
		}
		return string(b)
	}

	var mine struct {
		Invoices []struct {
			ID string `json:"id"`
		} `json:"invoices"`
	}
	body := raw(holder, "/api/v1/invoices/mine")
	if strings.Contains(body, "glCode") || !strings.Contains(body, "Dinghy dock") {
		t.Fatalf("holder /invoices/mine must carry the lines without glCode: %s", body)
	}
	decode(t, holder.get("/api/v1/invoices/mine"), &mine)
	if len(mine.Invoices) != 1 {
		t.Fatalf("holder invoices: %d", len(mine.Invoices))
	}
	invPath := "/api/v1/invoices/" + mine.Invoices[0].ID
	for _, path := range []string{"/api/v1/charges/mine", invPath, "/api/v1/permits/view/DD-1"} {
		if b := raw(holder, path); strings.Contains(b, "glCode") || !strings.Contains(b, "amountCents") {
			t.Fatalf("holder %s must carry charges without glCode: %s", path, b)
		}
	}
	for _, path := range []string{"/api/v1/admin/charges", invPath, "/api/v1/permits/view/DD-1"} {
		if b := raw(admin, path); !strings.Contains(b, `"glCode":"7700-DINGHY"`) {
			t.Fatalf("admin %s must carry the GL code: %s", path, b)
		}
	}
}

// TestGLCodeNeededByPermitsE2E: a GL code stays active while a permit type that uses it
// still has active permits or open applications, even when the type itself is inactive,
// because a renewal or a grant will charge that code. A renewal on an inactive type still
// raises its charge, on a code that therefore cannot have been deactivated.
func TestGLCodeNeededByPermitsE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	const ptown = "ptown"

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	mkUser := func(email string) *client {
		c := e.client(t, ptown)
		c.ensureCSRF()
		if r := c.post("/api/v1/auth/register", obj("email", email, "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
			t.Fatalf("register %s: %d", email, r.StatusCode)
		}
		completeProfile(t, c)
		return c
	}

	slipGL := glCodeID(t, admin, "7800-SLIP")
	slipBody := func(active bool) map[string]any {
		return obj("name", "Slip", "priceCents", 20000, "glCodeId", slipGL, "active", active,
			"billingPeriod", "annual", "spatialMode", "none",
			"expirationMode", "calendar_year_end", "renewable", true, "renewalGraceDays", 30,
			"fields", []any{obj("label", "Notes", "type", "text", "requirement", "optional")})
	}
	var slip struct {
		ID string `json:"id"`
	}
	decode(t, admin.post("/api/v1/admin/permit-types", slipBody(true)), &slip)
	if slip.ID == "" {
		t.Fatal("create slip type")
	}
	apply := func(c *client) string {
		var res struct{ Id string }
		decode(t, c.post("/api/v1/applications", obj("permitTypeId", slip.ID)), &res)
		if res.Id == "" {
			t.Fatal("apply: empty id")
		}
		return res.Id
	}
	holder := mkUser("slip-holder@x.test")
	if r := admin.post("/api/v1/admin/applications/"+apply(holder)+"/grant", obj("permitNumber", "SL-1")); r.StatusCode != 204 {
		t.Fatalf("grant: %d", r.StatusCode)
	}
	apply(mkUser("slip-applicant@x.test")) // one open application (submitted)

	// Take the type off sale. It still has one active permit and one open application.
	if r := putJSON(admin, "/api/v1/admin/permit-types/"+slip.ID, slipBody(false)); r.StatusCode != 200 {
		t.Fatalf("deactivate the type: %d", r.StatusCode)
	}
	want := "Used by Slip (permit type, 1 active permit, 1 open application). Give it another GL code first."
	if msg, field := refusalOf(t, putJSON(admin, "/api/v1/admin/gl-codes/"+slipGL, obj("active", false)), 409); msg != want || field != "active" {
		t.Fatalf("deactivate a code an inactive type with permits uses: %q %q", msg, field)
	}

	// The holder renews on the inactive type: it still raises its renewal charge on 7800-SLIP.
	var permitID string
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM permits WHERE permit_number='SL-1'`).Scan(&permitID); err != nil {
		t.Fatalf("permit id: %v", err)
	}
	if r := holder.post("/api/v1/permits/"+permitID+"/renew", nil); r.StatusCode != 204 {
		t.Fatalf("renew on an inactive type: %d", r.StatusCode)
	}
	var renewals int
	if err := e.superPool.QueryRow(ctx,
		`SELECT count(*) FROM charges WHERE permit_id=$1 AND kind='permit_fee' AND gl_code='7800-SLIP'`, permitID).Scan(&renewals); err != nil || renewals != 2 {
		t.Fatalf("grant + renewal charges on 7800-SLIP: %d %v", renewals, err)
	}

	// With the type active again AND the permit still active, both reasons are named.
	if r := putJSON(admin, "/api/v1/admin/permit-types/"+slip.ID, slipBody(true)); r.StatusCode != 200 {
		t.Fatalf("reactivate the type: %d", r.StatusCode)
	}
	if msg, _ := refusalOf(t, putJSON(admin, "/api/v1/admin/gl-codes/"+slipGL, obj("active", false)), 409); msg != want {
		t.Fatalf("an active type with permits: %q", msg)
	}
}
