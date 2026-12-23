package api_test

import (
	"context"
	"io"
	"testing"

	"github.com/google/uuid"
)

func incidentAdmin(t *testing.T, e *mapEnv) *client {
	t.Helper()
	c := e.anon(t, "ptown")
	if r := c.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	return c
}

func (c *client) mustStatus(what string, want int, call func() (int, io.ReadCloser)) {
	c.t.Helper()
	got, body := call()
	defer body.Close()
	if got != want {
		b, _ := io.ReadAll(body)
		c.t.Fatalf("%s: want %d, got %d %s", what, want, got, b)
	}
}

func (c *client) mustPost(what, path string, want int, body any) {
	c.t.Helper()
	c.mustStatus(what, want, func() (int, io.ReadCloser) { r := c.post(path, body); return r.StatusCode, r.Body })
}

func (c *client) mustPatch(what, path string, want int, body any) {
	c.t.Helper()
	c.mustStatus(what, want, func() (int, io.ReadCloser) { r := c.patch(path, body); return r.StatusCode, r.Body })
}

func (c *client) mustGet(what, path string, want int) {
	c.t.Helper()
	c.mustStatus(what, want, func() (int, io.ReadCloser) { r := c.get(path); return r.StatusCode, r.Body })
}

func (c *client) incident(id string) testIncidentDetail {
	c.t.Helper()
	var inc testIncidentDetail
	decode(c.t, c.get("/api/v1/admin/incidents/"+id), &inc)
	return inc
}

// A correction takes the place of the original entry in its incident, with the files and the
// map point. The next filed version uses it. An earlier filed version does not change.
func TestCorrectionReachesIncidentAndNextReport(t *testing.T) {
	e := setupMapAPI(t)
	admin := incidentAdmin(t, e)

	r := uploadIncidentMultipart(admin, "/api/v1/admin/log-entries/with-evidence", map[string]string{
		"note": "Blue panel beside mooring 14.",
	}, []uploadSpec{{Filename: "panel.png", ContentType: "image/png", Data: makeValidTestPNG(32, 24)}})
	if r.StatusCode != 201 {
		t.Fatalf("create entry: %d", r.StatusCode)
	}
	var orig testLogEntry
	decode(t, r, &orig)
	photo := orig.Attachments[0]
	admin.mustPatch("set the map point", "/api/v1/admin/log-entries/"+orig.ID, 200, obj("locationLat", 42.05, "locationLng", -70.18))

	var inc testIncidentDetail
	decode(t, admin.post("/api/v1/admin/incidents", obj(
		"title", "Drifting panel", "narrative", "Staff recovered a panel.", "logEntryIds", []string{orig.ID},
	)), &inc)
	admin.mustPost("custody", "/api/v1/admin/incidents/"+inc.ID+"/custody", 201, obj(
		"attachmentId", photo.ID, "itemLabel", "Panel", "fromCustodian", "A. Reed", "toCustodian", "Harbor office"))
	admin.mustPost("file v1", "/api/v1/admin/incidents/"+inc.ID+"/reports", 201, obj())

	var corr testLogEntry
	r = admin.post("/api/v1/admin/log-entries/"+orig.ID+"/correct", obj("note", "Blue panel beside mooring 41."))
	if r.StatusCode != 201 {
		t.Fatalf("correct: %d", r.StatusCode)
	}
	decode(t, r, &corr)
	if len(corr.Attachments) != 1 || corr.Attachments[0].ID != photo.ID {
		t.Fatalf("the correction must hold the photo with the same id: %+v", corr.Attachments)
	}
	if corr.LocationLat == nil || *corr.LocationLat != 42.05 || corr.LocationLng == nil || *corr.LocationLng != -70.18 {
		t.Fatalf("the correction must keep the map point: %v %v", corr.LocationLat, corr.LocationLng)
	}
	if len(corr.Incidents) != 1 || corr.Incidents[0].ID != inc.ID {
		t.Fatalf("the correction must be in the incident: %+v", corr.Incidents)
	}

	got := admin.incident(inc.ID)
	if len(got.Entries) != 1 || got.Entries[0].ID != corr.ID || got.Entries[0].Note != "Blue panel beside mooring 41." {
		t.Fatalf("the incident must list only the current entry: %+v", got.Entries)
	}
	if len(got.SelectedAttachmentIDs) != 1 || got.SelectedAttachmentIDs[0] != photo.ID {
		t.Fatalf("the photo must stay selected: %v", got.SelectedAttachmentIDs)
	}

	admin.mustPost("file v2", "/api/v1/admin/incidents/"+inc.ID+"/reports", 201, obj())
	got = admin.incident(inc.ID)
	for _, rep := range got.Reports {
		wantNote, wantEntry := "Blue panel beside mooring 14.", orig.ID
		if rep.VersionNumber == 2 {
			wantNote, wantEntry = "Blue panel beside mooring 41.", corr.ID
		}
		if len(rep.Timeline) != 1 || rep.Timeline[0]["note"] != wantNote || rep.Timeline[0]["entryId"] != wantEntry {
			t.Fatalf("v%d timeline: %+v", rep.VersionNumber, rep.Timeline)
		}
		if ids, _ := rep.Timeline[0]["attachmentIds"].([]any); len(ids) != 1 || ids[0] != photo.ID {
			t.Fatalf("v%d must show the photo with its entry: %+v", rep.VersionNumber, rep.Timeline[0])
		}
		if len(rep.Evidence) != 1 || rep.Evidence[0].ID != photo.ID || len(rep.Custody) != 1 {
			t.Fatalf("v%d files or custody: %+v %+v", rep.VersionNumber, rep.Evidence, rep.Custody)
		}
	}
	if len(got.CustodyTransfers) != 1 || got.CustodyTransfers[0].AttachmentID == nil || *got.CustodyTransfers[0].AttachmentID != photo.ID {
		t.Fatalf("custody must still point to the photo: %+v", got.CustodyTransfers)
	}

	// The file opens from the incident, from the current entry and from the old address.
	file := "/evidence/" + photo.ID + "/file"
	admin.mustGet("file from the incident", "/api/v1/admin/incidents/"+inc.ID+file, 200)
	admin.mustGet("file from the current entry", "/api/v1/admin/log-entries/"+corr.ID+file, 200)
	admin.mustGet("file from the original address", "/api/v1/admin/log-entries/"+orig.ID+file, 200)

	// The original stays as history.
	var old testLogEntry
	decode(t, admin.get("/api/v1/admin/log-entries/"+orig.ID), &old)
	if old.Note != "Blue panel beside mooring 14." || old.SupersededByID == nil || *old.SupersededByID != corr.ID {
		t.Fatalf("original entry: %+v", old)
	}
}

// A page can still show an entry that a coworker corrected. No action may use the old text.
func TestStaleEntryNeverReachesAnIncident(t *testing.T) {
	e := setupMapAPI(t)
	admin := incidentAdmin(t, e)
	var first, second, third testLogEntry
	decode(t, admin.post("/api/v1/admin/log-entries", obj("note", "First text.")), &first)
	decode(t, admin.post("/api/v1/admin/log-entries/"+first.ID+"/correct", obj("note", "Second text.")), &second)
	decode(t, admin.post("/api/v1/admin/log-entries/"+second.ID+"/correct", obj("note", "Third text.")), &third)

	var created, linked testIncidentDetail
	decode(t, admin.post("/api/v1/admin/incidents", obj("title", "Made from a stale page", "logEntryIds", []string{first.ID, third.ID})), &created)
	decode(t, admin.post("/api/v1/admin/incidents", obj("title", "Linked from a stale page")), &linked)
	decode(t, admin.post("/api/v1/admin/incidents/"+linked.ID+"/entries", obj("logEntryIds", []string{second.ID})), &linked)
	for _, inc := range []testIncidentDetail{created, linked} {
		if len(inc.Entries) != 1 || inc.Entries[0].ID != third.ID {
			t.Fatalf("%s: want only the current entry, got %+v", inc.Title, inc.Entries)
		}
	}
	admin.mustPost("link an unknown entry", "/api/v1/admin/incidents/"+linked.ID+"/entries", 400, obj("logEntryIds", []string{uuid.NewString()}))
	admin.mustPatch("edit a replaced entry", "/api/v1/admin/log-entries/"+first.ID, 409, obj("locationText", "Float C"))
	admin.mustStatus("add a file to a replaced entry", 409, func() (int, io.ReadCloser) {
		r := uploadIncidentMultipart(admin, "/api/v1/admin/log-entries/"+first.ID+"/evidence", nil,
			[]uploadSpec{{FieldName: "file", Filename: "late.png", ContentType: "image/png", Data: makeValidTestPNG(8, 8)}})
		return r.StatusCode, r.Body
	})
	admin.mustGet("unknown file", "/api/v1/admin/log-entries/"+first.ID+"/evidence/"+uuid.NewString()+"/file", 404)
}

// Ten autosaves leave one Logbook line and ten audit rows. Another person, a pause or a filed
// report starts a new line.
func TestIncidentEditRunWritesOneFeedLine(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	admin := incidentAdmin(t, e)
	_, officer := createIncidentTestAdmin(t, e, "ptown", "Provincetown", "run-officer@ptown.test", "Deputy Dana")
	var inc, other testIncidentDetail
	decode(t, admin.post("/api/v1/admin/incidents", obj("title", "Loose float")), &inc)
	decode(t, admin.post("/api/v1/admin/incidents", obj("title", "Second incident")), &other)

	counts := func(wantFeed, wantAudit int) {
		t.Helper()
		var feedRows, auditRows int
		if err := e.superPool.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM activity_feed WHERE kind = 'incident.updated' AND detail->>'incidentId' = $1),
			(SELECT count(*) FROM admin_audit_log WHERE action = 'incident.update' AND detail->>'incidentId' = $1)`,
			inc.ID).Scan(&feedRows, &auditRows); err != nil {
			t.Fatal(err)
		}
		if feedRows != wantFeed || auditRows != wantAudit {
			t.Fatalf("want %d feed and %d audit rows, got %d and %d", wantFeed, wantAudit, feedRows, auditRows)
		}
	}
	save := func(c *client, id, text string) {
		t.Helper()
		c.mustPatch("autosave", "/api/v1/admin/incidents/"+id, 200, obj("narrative", text))
	}

	for i := range 10 {
		save(admin, inc.ID, "The float came loose."+string(rune('a'+i)))
	}
	counts(1, 10)
	save(officer, inc.ID, "Another person adds a line.")
	counts(2, 11)
	save(admin, other.ID, "A different incident.")
	save(admin, inc.ID, "Still the same run.")
	counts(2, 12)

	if _, err := e.superPool.Exec(ctx, `UPDATE admin_audit_log SET created_at = created_at - interval '31 minutes'
		WHERE action = 'incident.update'`); err != nil {
		t.Fatal(err)
	}
	save(admin, inc.ID, "Back after a pause.")
	counts(3, 13)
	admin.mustPost("file", "/api/v1/admin/incidents/"+inc.ID+"/reports", 201, obj())
	save(admin, inc.ID, "A change after filing.")
	counts(4, 14)
}

func TestOnlyFilingMakesAnIncidentFiled(t *testing.T) {
	e := setupMapAPI(t)
	admin := incidentAdmin(t, e)
	var inc testIncidentDetail
	decode(t, admin.post("/api/v1/admin/incidents", obj("title", "Loose float", "narrative", "A float came loose.", "status", "filed")), &inc)
	for _, status := range []string{"filed", "open", "closed"} {
		admin.mustPatch("patch with a status", "/api/v1/admin/incidents/"+inc.ID, 200, obj("status", status))
		if got := admin.incident(inc.ID); got.Status != "draft" {
			t.Fatalf("a request set the status to %q", got.Status)
		}
	}
	admin.mustGet("removed status filter", "/api/v1/admin/incidents?status=open", 400)
	admin.mustPost("file", "/api/v1/admin/incidents/"+inc.ID+"/reports", 201, obj())
	admin.mustPatch("edit after filing", "/api/v1/admin/incidents/"+inc.ID, 200, obj("status", "draft", "title", "Loose float C"))
	if got := admin.incident(inc.ID); got.Status != "filed" || got.Title != "Loose float C" {
		t.Fatalf("after filing: %q %q", got.Status, got.Title)
	}
}
