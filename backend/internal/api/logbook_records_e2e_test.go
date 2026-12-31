package api_test

import (
	"context"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/incidents"
)

func TestLogbookAfterAccountMerge(t *testing.T) {
	e := setupMapAPI(t)
	admin := incidentAdmin(t, e)
	primary, identity := seedApiMember(t, e, e.tenantID, "primary@x.test", "Ash Lee", "user")
	secondary, _ := seedApiMember(t, e, e.tenantID, "second@x.test", "Ash Lee", "user")
	const path = "/api/v1/admin/log-entries"
	var first testLogEntry
	decode(t, admin.post(path, obj("note", "Checked float A.", "subjects", []any{
		obj("kind", "person", "id", secondary, "roleLabel", "Owner"),
	})), &first)
	harbor := url.Values{"categories": {"harbor"}}
	before := admin.feedPage(harbor)
	if len(before.Items) != 1 || before.Items[0].Entry == nil || before.Items[0].Entry.ID != first.ID {
		t.Fatalf("initial entry %s: %+v", first.ID, before.Items)
	}

	var both testLogEntry
	decode(t, admin.post(path, obj("note", "Checked two floats.", "subjects", []any{
		obj("kind", "person", "id", primary),
		obj("kind", "person", "id", secondary, "roleLabel", "Crew"),
	})), &both)
	harbor.Set("q", "Checked float")

	accounts := auth.NewService(e.store, e.mail, nil, nil)
	ctx := t.Context()
	start, err := accounts.StartMerge(ctx, identity, &e.tenantID, "second@x.test", "email")
	if err != nil {
		t.Fatal(err)
	}
	mail := e.mail.to("second@x.test")
	if len(mail) != 1 {
		t.Fatalf("got %d messages", len(mail))
	}
	verified, err := accounts.VerifyMerge(ctx, identity, start.ChallengeToken, extract6Digits(mail[0].TextBody))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := accounts.ExecuteMerge(ctx, identity, verified.MergeToken, nil); err != nil {
		t.Fatal(err)
	}

	harbor.Set("person", primary.String())
	if items := admin.feedPage(harbor).Items; len(items) != 1 || items[0].Entry == nil || items[0].Entry.ID != first.ID {
		t.Errorf("owner's logbook after merge: %+v", items)
	}
	var merged testLogEntry
	decode(t, admin.get(path+"/"+both.ID), &merged)
	if len(merged.Subjects) != 1 || merged.Subjects[0]["id"] != primary.String() || merged.Subjects[0]["roleLabel"] != "Crew" {
		t.Errorf("combined person links: %v", merged.Subjects)
	}
	harbor.Set("person", secondary.String())
	harbor.Del("q")
	if items := admin.feedPage(harbor).Items; len(items) != 0 {
		t.Errorf("unexpected entries for the closed account: %v", items)
	}
	harbor.Del("person")
	harbor.Set("q", "Checked float")
	var current testLogEntry
	decode(t, admin.post(path+"/"+first.ID+"/correct", obj("note", "Checked float B.")), &current)
	if current.ID == "" || current.ID == first.ID {
		t.Fatal("expected a new version")
	}
	var saved testLogEntry
	decode(t, admin.get(path+"/"+current.ID), &saved)
	if saved.Note != "Checked float B." {
		t.Fatalf("saved note %q", saved.Note)
	}
	after := admin.feedPage(harbor)
	if len(after.Items) != 1 || after.Items[0].ID != before.Items[0].ID || after.Items[0].Entry == nil ||
		after.Items[0].Entry.ID != current.ID || after.Items[0].Entry.Note != saved.Note || after.Items[0].Detail["entryId"] != current.ID {
		t.Errorf("want version %s after reload, got %+v", current.ID, after.Items)
	}
	if len(saved.Subjects) != 1 || saved.Subjects[0]["id"] != primary.String() || saved.Subjects[0]["roleLabel"] != "Owner" {
		t.Errorf("want the surviving owner %s, got %v", primary, saved.Subjects)
	}
	harbor.Set("person", primary.String())
	if items := admin.feedPage(harbor).Items; len(items) != 1 || items[0].Entry == nil || items[0].Entry.ID != current.ID {
		t.Errorf("owner's logbook: %+v", items)
	}
}

type filingTrace struct {
	readingEntries bool
	afterEntries   func()
}

func (f *filingTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.HasPrefix(data.SQL, "-- name: CreateIncidentReport ") {
		f.afterEntries = nil
	}
	f.readingEntries = strings.Contains(data.SQL, "FROM incident_entries")
	return ctx
}

func (f *filingTrace) TraceQueryEnd(_ context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	if f.readingEntries && data.Err == nil && f.afterEntries != nil {
		f.afterEntries()
		f.afterEntries = nil
	}
}

func TestFilingDuringCorrection(t *testing.T) {
	e := setupMapAPI(t)
	admin := incidentAdmin(t, e)
	var first testLogEntry
	decode(t, uploadIncidentMultipart(admin, "/api/v1/admin/log-entries/with-evidence", map[string]string{
		"note": "Float A.",
	}, []uploadSpec{{Filename: "float.png", ContentType: "image/png", Data: makeValidTestPNG(32, 24)}}), &first)
	var inc testIncidentDetail
	decode(t, admin.post("/api/v1/admin/incidents", obj("title", "Float inspection", "narrative", "Staff checked a float.", "logEntryIds", []string{first.ID})), &inc)
	if len(inc.SelectedAttachmentIDs) != 1 {
		t.Fatal("expected one selected file")
	}
	photo := inc.SelectedAttachmentIDs[0]
	var corrected testLogEntry
	trace := &filingTrace{afterEntries: func() {
		decode(t, admin.post("/api/v1/admin/log-entries/"+first.ID+"/correct", obj("note", "Float B.")), &corrected)
	}}
	cfg := e.store.Pool().Config()
	cfg.ConnConfig.Tracer = trace
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	user, identity := seedApiMember(t, e, e.tenantID, "officer@x.test", "Pat Lee", "admin")
	officer := &auth.Identity{TenantID: e.tenantID, MembershipID: user, IdentityID: identity, Role: auth.RoleAdmin}
	filing := incidents.NewService(db.NewStore(pool), nil)
	if _, err := filing.FileReport(t.Context(), e.tenantID, officer, uuid.MustParse(inc.ID), nil); err != nil {
		t.Fatal(err)
	}
	got := admin.incident(inc.ID)
	if corrected.ID == "" || len(got.Entries) != 1 || got.Entries[0].ID != corrected.ID || len(got.Reports) != 1 {
		t.Fatal("expected a correction and a filed report")
	}
	report := got.Reports[0]
	if len(report.Timeline) != 1 || len(report.Evidence) != 1 {
		t.Fatalf("report: %+v", report)
	}
	entry := report.Timeline[0]
	ids, _ := entry["attachmentIds"].([]any)
	notes := map[string]string{first.ID: first.Note, corrected.ID: corrected.Note}
	file := report.Evidence[0]
	if note, ok := notes[file.EntityID]; !ok || entry["entryId"] != file.EntityID || entry["note"] != note ||
		file.ID != photo || len(ids) != 1 || ids[0] != photo {
		t.Fatalf("timeline %v and evidence %s on entry %s must agree", entry, file.ID, file.EntityID)
	}
}

func TestLogbookAfterFeedDrop(t *testing.T) {
	e := setupMapAPISerial(t)
	admin := incidentAdmin(t, e)
	const path = "/api/v1/admin/log-entries"
	var first testLogEntry
	person, _ := seedApiMember(t, e, e.tenantID, "marker@x.test", "Sam Bay", "user")
	decode(t, admin.post(path, obj("note", "East marker.", "subjects", []any{
		obj("kind", "person", "id", person),
		obj("kind", "person", "id", e.ownerID),
	})), &first)
	harbor := url.Values{"categories": {"harbor"}}
	before := admin.feedPage(harbor)
	if len(before.Items) != 1 {
		t.Fatal("expected one entry")
	}
	ctx := t.Context()
	correct := func(previous testLogEntry, note string) testLogEntry {
		t.Helper()
		var current testLogEntry
		decode(t, admin.post(path+"/"+previous.ID+"/correct", obj("note", note)), &current)
		if current.ID == "" || current.CorrectsEntryID == nil || *current.CorrectsEntryID != previous.ID || current.Note != note {
			t.Fatalf("expected a saved correction to %s, got %+v", previous.ID, current)
		}
		return current
	}
	withoutFeed := func(previous testLogEntry, notes ...string) testLogEntry {
		t.Helper()
		if _, err := e.superPool.Exec(ctx, `ALTER TABLE activity_feed ADD CONSTRAINT test_activity CHECK (log_entry_id IS NULL) NOT VALID`); err != nil {
			t.Fatal(err)
		}
		var drops atomic.Int32
		restore := feed.OnDrop(func(kind string, err error) {
			if kind != "log_entry.created" || !strings.Contains(err.Error(), "test_activity") {
				t.Errorf("unexpected drop %q: %v", kind, err)
			}
			drops.Add(1)
		})
		func() {
			defer feed.OnDrop(restore)
			for _, note := range notes {
				previous = correct(previous, note)
			}
		}()
		if int(drops.Load()) != len(notes) {
			t.Fatalf("expected %d refused updates, got %d", len(notes), drops.Load())
		}
		admin.mustGet("read while the feed is unavailable", "/api/v1/admin/activity?categories=harbor", 500)
		if _, err := e.superPool.Exec(ctx, `ALTER TABLE activity_feed DROP CONSTRAINT test_activity`); err != nil {
			t.Fatal(err)
		}
		return previous
	}
	check := func(filter url.Values, want testLogEntry) {
		t.Helper()
		rows := admin.feedPage(filter).Items
		if len(rows) != 1 || rows[0].ID != before.Items[0].ID || rows[0].Detail["entryId"] != want.ID ||
			rows[0].Entry == nil || rows[0].Entry.ID != want.ID || rows[0].Entry.Note != want.Note {
			t.Errorf("want %s (%s), got %+v", want.Note, want.ID, rows)
		}
	}
	second := withoutFeed(first, "West marker.")
	if _, err := e.superPool.Exec(ctx, `DELETE FROM users WHERE tenant_id = $1 AND id = $2`, e.tenantID, person); err != nil {
		t.Fatal(err)
	}
	check(harbor, second)
	if rows := admin.feedPage(url.Values{"categories": {"harbor"}, "person": {person.String()}}).Items; len(rows) != 0 {
		t.Fatalf("unexpected rows for the removed record: %+v", rows)
	}
	var saved testLogEntry
	decode(t, admin.get(path+"/"+second.ID), &saved)
	if len(saved.Subjects) != 1 || saved.Subjects[0]["id"] != e.ownerID.String() {
		t.Fatalf("entry links: %+v", saved.Subjects)
	}
	check(url.Values{"since": {before.LatestRecordedAt.Format(time.RFC3339Nano)}, "q": {"West marker"}}, second)

	third := withoutFeed(second, "South marker.")
	fourth := correct(third, "North marker.")
	check(harbor, fourth)

	last := withoutFeed(fourth, "Orange buoy.", "Green buoy.")
	rows := admin.exportCSV("/api/v1/admin/activity/export", obj("filters", obj("q", "Green buoy"), "columns", []string{"note"}))
	if notes := csvColumn(rows, "Note"); len(notes) != 1 || notes[0] != last.Note {
		t.Errorf("exported notes: %q", notes)
	}
	check(harbor, last)
}
