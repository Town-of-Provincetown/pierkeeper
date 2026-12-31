package api_test

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

type entryFeedPage struct {
	Items []struct {
		ID         int64          `json:"id"`
		Kind       string         `json:"kind"`
		ActorName  string         `json:"actorName"`
		OccurredAt time.Time      `json:"occurredAt"`
		RecordedAt time.Time      `json:"recordedAt"`
		Entry      *testLogEntry  `json:"entry"`
		Detail     map[string]any `json:"detail"`
	} `json:"items"`
	LatestRecordedAt time.Time `json:"latestRecordedAt"`
}

func (c *client) feedPage(q url.Values) entryFeedPage {
	c.t.Helper()
	var p entryFeedPage
	decode(c.t, c.get("/api/v1/admin/activity?"+q.Encode()), &p)
	return p
}

// The feed shows a staff entry once, in full and in its current form. Search reads the full
// note and the place in every query of the feed.
func TestLogbookShowsEachEntryOnceInFull(t *testing.T) {
	e := setupMapAPI(t)
	admin := incidentAdmin(t, e)
	start := time.Now().Add(-time.Minute)

	long := strings.Repeat("Checked the floats on the west side. ", 8) + "Found a loose zincplate"
	var first, second testLogEntry
	decode(t, admin.post("/api/v1/admin/log-entries", obj("entryType", "customer", "note", long)), &first)
	decode(t, admin.post("/api/v1/admin/log-entries", obj("note", "Second entry.")), &second)
	if first.EntryType != "customer" || second.EntryType != "observation" {
		t.Fatalf("types: %q %q", first.EntryType, second.EntryType)
	}
	admin.mustPost("other is not a type", "/api/v1/admin/log-entries", 400, obj("entryType", "other", "note", "x"))

	page := admin.feedPage(url.Values{"categories": {"harbor"}})
	if len(page.Items) != 2 || page.Items[1].Entry == nil || page.Items[1].Entry.Note != long {
		t.Fatalf("the rows must hold the full entries: %+v", page.Items)
	}
	rowID, seen := page.Items[1].ID, page.LatestRecordedAt

	// An edit, a file and a link to an incident change the same row.
	when := time.Now().Add(-3 * time.Hour).UTC().Truncate(time.Second)
	admin.mustPatch("edit", "/api/v1/admin/log-entries/"+first.ID, 200, obj("locationText", "Quonset shed", "occurredAt", when))
	uploadTo(admin, "/api/v1/admin/log-entries/"+first.ID+"/evidence", "image/png", "float.png", makeValidTestPNG(16, 16), nil).Body.Close()
	admin.mustPost("incident", "/api/v1/admin/incidents", 201, obj("title", "Loose plate", "logEntryIds", []string{first.ID}))
	var corr testLogEntry
	decode(t, admin.post("/api/v1/admin/log-entries/"+first.ID+"/correct", obj("note", long+" and a frayed pennant")), &corr)

	live := admin.feedPage(url.Values{"since": {seen.Format(time.RFC3339Nano)}, "categories": {"harbor"}})
	var hits int
	for _, it := range live.Items {
		if it.Entry == nil {
			continue
		}
		hits++
		if it.ID != rowID || it.Entry.ID != corr.ID || it.Detail["entryId"] != corr.ID || !it.OccurredAt.Equal(when) ||
			it.Entry.LocationText != "Quonset shed" || len(it.Entry.Attachments) != 1 || len(it.Entry.Incidents) != 1 ||
			it.Entry.CorrectsEntryID == nil || *it.Entry.CorrectsEntryID != first.ID {
			t.Fatalf("the live row must be the current entry: %+v %+v", it, it.Entry)
		}
	}
	if hits != 1 {
		t.Fatalf("live rows of the entry: %d, want 1", hits)
	}

	// Newest, oldest, live and the counts agree on a search of the full note and the place.
	for _, q := range []string{"ZINCPLATE", "frayed pennant", "quonset"} {
		for name, extra := range map[string]url.Values{
			"newest": {}, "oldest": {"order": {"oldest"}}, "live": {"since": {start.Format(time.RFC3339Nano)}},
		} {
			extra.Set("q", q)
			got := admin.feedPage(extra)
			if len(got.Items) != 1 || got.Items[0].ID != rowID {
				t.Fatalf("%s search %q: %+v", name, q, got.Items)
			}
		}
		var counts struct {
			Counts map[string]int `json:"counts"`
		}
		decode(t, admin.get("/api/v1/admin/activity/counts?q="+url.QueryEscape(q)), &counts)
		if counts.Counts["harbor"] != 1 {
			t.Fatalf("counts for %q: %v", q, counts.Counts)
		}
	}

	// Both orders show each entry once.
	for _, order := range []string{"newest", "oldest"} {
		all := admin.feedPage(url.Values{"order": {order}})
		n := 0
		for _, it := range all.Items {
			if it.Entry != nil {
				n++
			}
		}
		if n != 2 {
			t.Fatalf("%s: %d entry rows, want 2", order, n)
		}
	}
}

// The person filter follows the current links of an entry, not the links of an earlier version.
func TestLogbookFiltersFollowTheCurrentLinks(t *testing.T) {
	e := setupMapAPI(t)
	admin := incidentAdmin(t, e)
	resident := e.anon(t, "ptown")
	resident.mustPost("register", "/api/v1/auth/register", 200, obj("email", "pat@x.test", "password", "rightpassword12", "displayName", "Pat Lee"))
	e.giveRecord(t, "pat@x.test")
	var pat string
	if err := e.superPool.QueryRow(t.Context(), `SELECT u.id FROM users u JOIN identity_emails ie ON ie.identity_id = u.identity_id
		WHERE ie.email = 'pat@x.test' AND u.tenant_id = $1`, e.tenantID).Scan(&pat); err != nil {
		t.Fatal(err)
	}
	rows := func() int {
		n := 0
		for _, it := range admin.feedPage(url.Values{"person": {pat}}).Items {
			if it.Entry != nil {
				n++
			}
		}
		return n
	}
	var entry testLogEntry
	decode(t, admin.post("/api/v1/admin/log-entries", obj("note", "Spoke at the dock.")), &entry)
	if n := rows(); n != 0 {
		t.Fatalf("not linked: %d", n)
	}
	admin.mustPatch("link", "/api/v1/admin/log-entries/"+entry.ID, 200, obj("subjects", []any{obj("kind", "person", "id", pat)}))
	if n := rows(); n != 1 {
		t.Fatalf("linked: %d", n)
	}
	admin.mustPatch("unlink", "/api/v1/admin/log-entries/"+entry.ID, 200, obj("subjects", []any{}))
	if n := rows(); n != 0 {
		t.Fatalf("unlinked: %d", n)
	}
	resident.mustGet("a resident never reads the feed", "/api/v1/admin/activity", 403)
}
