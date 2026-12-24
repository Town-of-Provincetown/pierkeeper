package api_test

import (
	"context"
	"net/http"
	"net/url"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
)

// Vessels and people often share a name. The search and the log entries give each one a label
// that no other record of the municipality has.
func TestRecordsWithOneNameGetUniqueLabels(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	admin := e.client(t, "ptown")
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	person := func(name, email string) (identityID, userID string) {
		t.Helper()
		if err := e.superPool.QueryRow(ctx, `INSERT INTO identities (display_name, status) VALUES ($1, 'active') RETURNING id::text`, name).Scan(&identityID); err != nil {
			t.Fatal(err)
		}
		if _, err := e.superPool.Exec(ctx, `INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) VALUES ($1, $2, true, now())`, identityID, email); err != nil {
			t.Fatal(err)
		}
		if err := e.superPool.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, email, role) VALUES ($1, $2, $3, 'user') RETURNING id::text`, e.tenantID, identityID, email).Scan(&userID); err != nil {
			t.Fatal(err)
		}
		return
	}
	jo, joUser := person("Jo Shore", "jo1@ptown.test")
	person("jo shore", "jo2@ptown.test")
	dana, _ := person("Dana Lee", "dana@ptown.test")

	if r := admin.get("/api/v1/vessel-types"); r.StatusCode != http.StatusOK { // seeds the types
		t.Fatalf("vessel types: %d", r.StatusCode)
	}
	vessel := func(owner, name, fields string, here bool) (id string) {
		t.Helper()
		if err := e.superPool.QueryRow(ctx, `
			INSERT INTO vessels (origin_tenant_id, identity_id, vessel_type_id, vessel_type_name, name, length_ft, field_values)
			SELECT $1, $2, id, name, $3, 20, $4::jsonb FROM vessel_types WHERE tenant_id = $1 AND slug = 'powerboat' RETURNING id::text`,
			e.tenantID, owner, name, fields).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if here {
			if _, err := e.superPool.Exec(ctx, `INSERT INTO tenant_vessel_registrations (tenant_id, vessel_id) VALUES ($1, $2)`, e.tenantID, id); err != nil {
				t.Fatal(err)
			}
		}
		return
	}
	registered := vessel(jo, "Sea Breeze", `{"registration_number": " MS1234 "}`, true)
	hull := vessel(jo, "sea breeze", `{"hull_id": "US-ABC12345"}`, true)
	documented := vessel(jo, "Sea Breeze", `{"documentation_number": "1234567", "hull_id": "US-XYZ"}`, true)
	serial := vessel(jo, "Sea Breeze", `{"serial_number": "SN-88"}`, true)
	noNumber := vessel(dana, "Sea Breeze", `{}`, true)
	alone := vessel(dana, "Kestrel", `{"registration_number": "MS777"}`, true)
	notHere := vessel(jo, "Kestrel", `{"registration_number": "MS888"}`, false) // not known here
	unnamed := vessel(dana, "", `{"registration_number": "MS999"}`, true)

	want := map[string]string{
		registered: "Sea Breeze MS1234", hull: "sea breeze US-ABC12345", noNumber: "Sea Breeze Dana Lee",
		documented: "Sea Breeze 1234567", serial: "Sea Breeze SN-88",
		alone: "Kestrel", unnamed: "MS999",
	}
	search := func(q string) api.SearchResult {
		t.Helper()
		var res api.SearchResult
		decodeStatus(t, admin.get("/api/v1/search?q="+url.QueryEscape(q)), 200, &res)
		return res
	}
	for _, q := range []string{"sea breeze", "kestrel", "MS999"} {
		for _, v := range search(q).Vessels {
			if v.Label != want[v.Id.String()] {
				t.Errorf("search %q: vessel label = %q, want %q", q, v.Label, want[v.Id.String()])
			}
		}
	}
	if n := len(search("sea breeze").Vessels); n != 5 {
		t.Errorf("sea breeze found %d vessels, want 5", n)
	}
	// The name and the number together find the one vessel.
	if got := search("Sea Breeze MS12").Vessels; len(got) != 1 || got[0].Id.String() != registered || got[0].Number != "MS1234" {
		t.Errorf("name and number found %+v", got)
	}
	for q, id := range map[string]string{"Sea Breeze 1234": documented, "Sea Breeze SN-": serial, "Sea Breeze US-ABC": hull} {
		if got := search(q).Vessels; len(got) != 1 || got[0].Id.String() != id {
			t.Errorf("search %q found %+v", q, got)
		}
	}
	people := map[string]bool{}
	for _, p := range search("jo shore").People {
		people[p.Label] = true
	}
	if !people["Jo Shore jo1@ptown.test"] || !people["jo shore jo2@ptown.test"] {
		t.Errorf("people labels = %v", people)
	}

	var entry api.LogEntry
	decodeStatus(t, admin.post("/api/v1/admin/log-entries", obj(
		"entryType", "assist", "note", "Towed @Sea Breeze MS1234.",
		"subjects", []map[string]any{{"kind": "vessel", "id": registered}, {"kind": "vessel", "id": alone}, {"kind": "person", "id": joUser}},
	)), http.StatusCreated, &entry)
	got := map[string][2]string{}
	for _, s := range entry.Subjects {
		got[s.Id.String()] = [2]string{s.Name, s.Label}
	}
	for id, w := range map[string][2]string{
		registered: {"Sea Breeze", "Sea Breeze MS1234"}, alone: {"Kestrel", "Kestrel"}, joUser: {"Jo Shore", "Jo Shore jo1@ptown.test"},
	} {
		if got[id] != w {
			t.Errorf("entry subject = %v, want %v", got[id], w)
		}
	}

	// An "@" name in any other staff text: the server keeps the record that the name means.
	save := func(status int, name, kind, id string) {
		t.Helper()
		r := admin.post("/api/v1/admin/record-mentions", obj("name", name, "kind", kind, "id", id))
		_ = r.Body.Close()
		if r.StatusCode != status {
			t.Errorf("save %q %s = %d, want %d", name, kind, r.StatusCode, status)
		}
	}
	find := func(texts ...string) map[string]string {
		t.Helper()
		var found []api.RecordMention
		decodeStatus(t, admin.post("/api/v1/admin/record-mentions/find", obj("texts", texts)), http.StatusOK, &found)
		out := map[string]string{}
		for _, m := range found {
			out[m.Name+"/"+string(m.Kind)] = m.Id.String()
		}
		return out
	}
	save(http.StatusNoContent, "Sea Breeze MS1234", "vessel", registered)
	save(http.StatusNoContent, "Sea Breeze MS1234", "vessel", registered) // again
	save(http.StatusNoContent, "Jo Shore jo1@ptown.test", "person", joUser)
	save(http.StatusBadRequest, "Kestrel", "vessel", registered)
	save(http.StatusBadRequest, "Kestrel", "mooring", alone)
	save(http.StatusNotFound, "Kestrel", "vessel", notHere)
	save(http.StatusNotFound, "Kestrel", "person", alone)
	if _, err := e.superPool.Exec(ctx, `UPDATE vessels SET name = 'Dawn' WHERE id = $1`, registered); err != nil {
		t.Fatal(err)
	}
	mentioned := find("Sea Breeze MS1234 hit the pier.", "Jo Shore jo1@ptown.test", "Kestrel")
	if len(mentioned) != 2 || mentioned["Sea Breeze MS1234/vessel"] != registered || mentioned["Jo Shore jo1@ptown.test/person"] != joUser {
		t.Errorf("found %v", mentioned)
	}
	if none := find("Sea Breeze", "breeze MS1234"); len(none) != 0 {
		t.Errorf("found %v, want nothing", none)
	}
	r := admin.post("/api/v1/admin/record-mentions/find", obj("texts", make([]string, 201)))
	_ = r.Body.Close()
	if r.StatusCode != http.StatusBadRequest {
		t.Errorf("201 texts = %d, want 400", r.StatusCode)
	}
	visitor := e.client(t, "ptown")
	visitor.ensureCSRF()
	r = visitor.post("/api/v1/admin/record-mentions/find", obj("texts", []string{"Sea Breeze MS1234"}))
	_ = r.Body.Close()
	if r.StatusCode != http.StatusUnauthorized {
		t.Errorf("a visitor got %d, want 401", r.StatusCode)
	}
}
