package api_test

import (
	"reflect"
	"testing"

	"github.com/google/uuid"
)

// A staff member can save an incident after a person in it merges two accounts. The page sends the
// people that it read, and the server refuses a person that the municipality does not have.
func TestIncidentAfterAccountMerge(t *testing.T) {
	e := setupMapAPI(t)
	admin := incidentAdmin(t, e)
	primary, identity := seedApiMember(t, e, e.tenantID, "primary@x.test", "Ash Lee", "user")
	secondary, _ := seedApiMember(t, e, e.tenantID, "second@x.test", "Ash Lee", "user")
	const path = "/api/v1/admin/incidents"
	type incident struct {
		ID             string           `json:"id"`
		InvolvedPeople []map[string]any `json:"involvedPeople"`
	}
	var created incident
	decode(t, admin.post(path, obj("title", "Loose float", "involvedPeople", []any{
		obj("userId", secondary, "name", "Ash Lee", "role", "Owner"),
	})), &created)
	if created.ID == "" {
		t.Fatal("expected an incident")
	}

	if err := prepareLogbookMerge(t, t.Context(), e, identity)(); err != nil {
		t.Fatal(err)
	}

	var read incident
	decode(t, admin.get(path+"/"+created.ID), &read)
	if len(read.InvolvedPeople) != 1 || read.InvolvedPeople[0]["userId"] != primary.String() || read.InvolvedPeople[0]["role"] != "Owner" {
		t.Errorf("people involved after the merge: %v, want %s", read.InvolvedPeople, primary)
	}
	admin.mustPatch("save the incident after the merge", path+"/"+created.ID, 200,
		obj("narrative", "The float came loose.", "involvedPeople", read.InvolvedPeople))
}

// The mooring page and the page of the person keep the past holder after the person merges two accounts.
func TestMooringHistoryAfterAccountMerge(t *testing.T) {
	e := setupMapAPI(t)
	admin := incidentAdmin(t, e)
	primary, identity := seedApiMember(t, e, e.tenantID, "primary@x.test", "Ash Lee", "user")
	secondary, _ := seedApiMember(t, e, e.tenantID, "second@x.test", "Ash Lee", "user")
	var mooring uuid.UUID
	if err := e.superPool.QueryRow(t.Context(), `INSERT INTO moorings (tenant_id, geom, status, physical_state, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 'available', 'set_in_service', 'M-900') RETURNING id`, e.tenantID).Scan(&mooring); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(t.Context(), `INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, started_at, ended_at, ended_recorded_at, end_reason)
		VALUES ($1, $2, $3, now() - interval '3 years', now() - interval '1 year', now() - interval '1 year', 'released')`, e.tenantID, mooring, secondary); err != nil {
		t.Fatal(err)
	}

	if err := prepareLogbookMerge(t, t.Context(), e, identity)(); err != nil {
		t.Fatal(err)
	}

	var history struct {
		History []struct {
			Holder struct {
				UserID string `json:"userId"`
			} `json:"holder"`
		} `json:"history"`
	}
	decode(t, admin.get("/api/v1/admin/moorings/"+mooring.String()+"/tenures"), &history)
	if len(history.History) != 1 || history.History[0].Holder.UserID != primary.String() {
		t.Errorf("past holders after the merge: %+v, want %s", history.History, primary)
	}
}

// A staff member who filed a report can merge a second account. The filed report keeps every fact,
// also the name that the staff member had on the day.
func TestFiledReportAfterAccountMerge(t *testing.T) {
	e := setupMapAPI(t)
	primary, identity := seedApiMember(t, e, e.tenantID, "primary@x.test", "Ash Lee", "admin")
	_, staff := createIncidentTestAdmin(t, e, "ptown", "Provincetown", "second@x.test", "A. Lee")
	var incident testIncidentDetail
	decode(t, staff.post("/api/v1/admin/incidents", obj("title", "Loose float", "narrative", "The float came loose.")), &incident)
	path := "/api/v1/admin/incidents/" + incident.ID
	staff.mustPost("file the report", path+"/reports", 201, obj())
	type filed struct {
		Reports []map[string]any `json:"reports"`
	}
	var before, after filed
	decode(t, staff.get(path), &before)
	// The staff member uses the full name now, so the two accounts agree on it.
	if _, err := e.superPool.Exec(t.Context(), `UPDATE identities SET display_name = 'Ash Lee' WHERE display_name = 'A. Lee'`); err != nil {
		t.Fatal(err)
	}

	if err := prepareLogbookMerge(t, t.Context(), e, identity)(); err != nil {
		t.Fatalf("merge the account that filed a report: %v", err)
	}

	decode(t, incidentAdmin(t, e).get(path), &after)
	if len(before.Reports) != 1 || len(after.Reports) != 1 {
		t.Fatalf("filed reports: %d before, %d after", len(before.Reports), len(after.Reports))
	}
	if got := after.Reports[0]["filedByUserId"]; got != primary.String() {
		t.Errorf("the report opens person %v, want %s", got, primary)
	}
	for _, r := range []map[string]any{before.Reports[0], after.Reports[0]} {
		delete(r, "filedByUserId")
		delete(r, "filedByIdentityId")
	}
	if before.Reports[0]["filedByName"] != "A. Lee" || !reflect.DeepEqual(before.Reports[0], after.Reports[0]) {
		t.Errorf("the filed report changed:\nbefore %v\nafter  %v", before.Reports[0], after.Reports[0])
	}
}
