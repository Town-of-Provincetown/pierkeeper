package api_test

import (
	"context"
	"testing"
)

// TestVesselsE2E exercises the self-service vessels surface end-to-end: the seeded
// vessel-type read (tenant required, auth optional), holder-scoped vessel CRUD with
// conditional/insurance validation, the insurance policy flow, cross-user isolation
// (403/404), the apex 404, and the unauthenticated 401.
func TestVesselsE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	const apex = ""

	// A logged-in tenant user (register logs them in immediately).
	user := e.client(t, ptown)
	user.ensureCSRF()
	if r := user.post("/api/v1/auth/register", obj("email", "boater@ptown.test", "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatalf("register: %d", r.StatusCode)
	}

	// --- GET /vessel-types: the 7 seeded types with their field schemas ---
	type vtField struct {
		Key         string   `json:"key"`
		Label       string   `json:"label"`
		Type        string   `json:"type"`
		Show        string   `json:"show"`
		Requirement string   `json:"requirement"`
		Options     []string `json:"options"`
	}
	type vType struct {
		Id                string    `json:"id"`
		Name              string    `json:"name"`
		Slug              string    `json:"slug"`
		InsuranceShow     string    `json:"insuranceShow"`
		InsuranceRequired string    `json:"insuranceRequired"`
		Fields            []vtField `json:"fields"`
	}
	var types []vType
	decode(t, user.get("/api/v1/vessel-types"), &types)
	if len(types) != 7 {
		t.Fatalf("expected 7 seeded vessel types, got %d", len(types))
	}
	bySlug := map[string]vType{}
	for _, vt := range types {
		bySlug[vt.Slug] = vt
	}
	kayak, ok := bySlug["kayak"]
	if !ok || len(kayak.Fields) == 0 {
		t.Fatalf("kayak type missing or has no fields: %+v", kayak)
	}
	powerboat, ok := bySlug["powerboat"]
	if !ok {
		t.Fatalf("powerboat type missing")
	}
	// Powerboat has the registration number but does not require it, and is insurance required_if_commercial.
	var hasReg bool
	for _, f := range powerboat.Fields {
		if f.Key == "registration_number" && f.Requirement == "optional" {
			hasReg = true
		}
	}
	if !hasReg {
		t.Fatalf("powerboat should have an optional registration_number: %+v", powerboat.Fields)
	}
	if powerboat.InsuranceRequired != "required_if_commercial" {
		t.Fatalf("powerboat insuranceRequired: want required_if_commercial, got %q", powerboat.InsuranceRequired)
	}
	commercial, ok := bySlug["commercial"]
	if !ok || commercial.InsuranceRequired != "required" {
		t.Fatalf("commercial type missing or not insurance-required: %+v", commercial)
	}

	type vessel struct {
		Id                string         `json:"id"`
		VesselTypeId      string         `json:"vesselTypeId"`
		TypeName          string         `json:"typeName"`
		Name              string         `json:"name"`
		LengthFt          float64        `json:"lengthFt"`
		Commercial        bool           `json:"commercial"`
		InsurancePolicyId *string        `json:"insurancePolicyId"`
		FieldValues       map[string]any `json:"fieldValues"`
	}

	// --- POST /vessels: a kayak, length 12 -> 200 ---
	var kayakV vessel
	r := user.post("/api/v1/vessels", obj(
		"vesselTypeId", kayak.Id, "name", "Lil Yak", "lengthFt", 12, "commercial", false,
	))
	if r.StatusCode != 200 {
		t.Fatalf("create kayak expected 200, got %d", r.StatusCode)
	}
	decode(t, r, &kayakV)
	if kayakV.Id == "" || kayakV.LengthFt != 12 || kayakV.TypeName == "" {
		t.Fatalf("kayak vessel: %+v", kayakV)
	}

	// --- POST /vessels: a commercial powerboat with no insurance -> 400 ---
	if r := user.post("/api/v1/vessels", obj(
		"vesselTypeId", powerboat.Id, "name", "Work Boat", "lengthFt", 28, "commercial", true,
		"fieldValues", obj("registration_number", "MA1234AB", "commercial_use", "charter"),
	)); r.StatusCode != 400 {
		t.Fatalf("commercial powerboat without insurance expected 400, got %d", r.StatusCode)
	}

	// --- POST /insurance-policies then link it -> 200 ---
	type policy struct {
		Id          string `json:"id"`
		InsuredName string `json:"insuredName"`
	}
	var pol policy
	pr := user.post("/api/v1/insurance-policies", obj(
		"insuredName", "Acme Fishing LLC", "provider", "Marine Mutual", "policyNumber", "PN-99",
		"effectiveDate", "2026-01-01", "expiryDate", "2026-12-31",
	))
	if pr.StatusCode != 200 {
		t.Fatalf("create insurance expected 200, got %d", pr.StatusCode)
	}
	decode(t, pr, &pol)
	if pol.Id == "" || pol.InsuredName != "Acme Fishing LLC" {
		t.Fatalf("insurance policy: %+v", pol)
	}

	var boatV vessel
	br := user.post("/api/v1/vessels", obj(
		"vesselTypeId", powerboat.Id, "name", "Work Boat", "lengthFt", 28, "commercial", true,
		"insurancePolicyId", pol.Id,
		"fieldValues", obj("registration_number", "MA1234AB", "commercial_use", "charter"),
	))
	if br.StatusCode != 200 {
		t.Fatalf("commercial powerboat with insurance expected 200, got %d", br.StatusCode)
	}
	decode(t, br, &boatV)
	if boatV.InsurancePolicyId == nil || *boatV.InsurancePolicyId != pol.Id {
		t.Fatalf("powerboat should link the policy: %+v", boatV)
	}

	// --- GET /vessels/mine lists both ---
	var mine []vessel
	decode(t, user.get("/api/v1/vessels/mine"), &mine)
	if len(mine) != 2 {
		t.Fatalf("expected 2 vessels for the owner, got %d", len(mine))
	}

	// --- GET /vessels/{id}: owner can read it ---
	if r := user.get("/api/v1/vessels/" + kayakV.Id); r.StatusCode != 200 {
		t.Fatalf("owner GET own vessel expected 200, got %d", r.StatusCode)
	}

	// --- a SECOND user cannot GET/PUT/DELETE the first user's vessel (403) and sees none ---
	other := e.client(t, ptown)
	other.ensureCSRF()
	if r := other.post("/api/v1/auth/register", obj("email", "intruder@ptown.test", "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatalf("register intruder: %d", r.StatusCode)
	}
	if r := other.get("/api/v1/vessels/" + kayakV.Id); r.StatusCode != 403 {
		t.Fatalf("cross-user GET expected 403, got %d", r.StatusCode)
	}
	if r := putJSON(other, "/api/v1/vessels/"+kayakV.Id, obj(
		"vesselTypeId", kayak.Id, "name", "Hijacked", "lengthFt", 10, "commercial", false,
	)); r.StatusCode != 403 {
		t.Fatalf("cross-user PUT expected 403, got %d", r.StatusCode)
	}
	if r := other.del("/api/v1/vessels/" + kayakV.Id); r.StatusCode != 403 {
		t.Fatalf("cross-user DELETE expected 403, got %d", r.StatusCode)
	}
	var otherMine []vessel
	decode(t, other.get("/api/v1/vessels/mine"), &otherMine)
	if len(otherMine) != 0 {
		t.Fatalf("intruder should see no vessels, got %d", len(otherMine))
	}

	// --- a vessel id that isn't the caller's (unknown OR another identity's) -> 403 ---
	// Global vessels are read holder-scoped by identity in a single query, so "doesn't exist"
	// and "exists but not yours" are indistinguishable — both 403, which avoids leaking which
	// vessel ids exist across municipalities.
	if r := user.get("/api/v1/vessels/00000000-0000-0000-0000-000000000000"); r.StatusCode != 403 {
		t.Fatalf("unknown vessel expected 403, got %d", r.StatusCode)
	}

	// --- owner can update + delete their own vessel ---
	if r := putJSON(user, "/api/v1/vessels/"+kayakV.Id, obj(
		"vesselTypeId", kayak.Id, "name", "Renamed Yak", "lengthFt", 13, "commercial", false,
	)); r.StatusCode != 200 {
		t.Fatalf("owner PUT expected 200, got %d", r.StatusCode)
	}
	if r := user.del("/api/v1/vessels/" + kayakV.Id); r.StatusCode != 204 {
		t.Fatalf("owner DELETE expected 204, got %d", r.StatusCode)
	}

	// --- a removed vessel is a 404 for its owner on every route, and gone from the list ---
	if r := user.get("/api/v1/vessels/" + kayakV.Id); r.StatusCode != 404 {
		t.Fatalf("GET removed vessel expected 404, got %d", r.StatusCode)
	}
	if r := user.del("/api/v1/vessels/" + kayakV.Id); r.StatusCode != 404 {
		t.Fatalf("second DELETE expected 404, got %d", r.StatusCode)
	}
	if r := putJSON(user, "/api/v1/vessels/"+kayakV.Id, obj(
		"vesselTypeId", kayak.Id, "name", "Back", "lengthFt", 10, "commercial", false,
	)); r.StatusCode != 404 {
		t.Fatalf("PUT removed vessel expected 404, got %d", r.StatusCode)
	}
	decode(t, user.get("/api/v1/vessels/mine"), &mine)
	if len(mine) != 1 {
		t.Fatalf("expected 1 vessel after the remove, got %d", len(mine))
	}
	// The row still exists (a soft remove): the harbormaster keeps its record.
	var removed bool
	if err := e.superPool.QueryRow(context.Background(), `SELECT removed_at IS NOT NULL FROM vessels WHERE id=$1`, kayakV.Id).Scan(&removed); err != nil || !removed {
		t.Fatalf("vessel must be soft-removed: %v %v", removed, err)
	}

	// --- GET /vessel-types at the apex (no tenant) -> 404 ---
	if r := e.client(t, apex).get("/api/v1/vessel-types"); r.StatusCode != 404 {
		t.Fatalf("apex /vessel-types expected 404, got %d", r.StatusCode)
	}

	// --- unauthenticated POST /vessels -> 401 ---
	anon := e.client(t, ptown)
	anon.ensureCSRF()
	if r := anon.post("/api/v1/vessels", obj("vesselTypeId", kayak.Id, "lengthFt", 12, "commercial", false)); r.StatusCode != 401 {
		t.Fatalf("anonymous POST /vessels expected 401, got %d", r.StatusCode)
	}
}
