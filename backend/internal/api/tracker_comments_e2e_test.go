package api_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

type trackerEntryJSON struct {
	Id, Type, ActorName, At string
	Body                    *string
	EditedAt                *string
	Mine                    bool
	Changes                 []struct{ Field, From, To string }
}

// TestTrackerCommentsE2E drives part 2 of the tracker over HTTP (#303): comments, the edit of
// your own comment only, the history of the changes in one list with the comments, the emails
// to the other active super users (not the author, not a super user who turned them off, not a
// deactivated one), the email setting, and the audit rows.
func TestTrackerCommentsE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	hash, err := auth.Hash("superadminpw12")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []struct{ email, status string }{
		{"ops@harbor.app", "active"}, {"ann@harbor.app", "active"}, {"bob@harbor.app", "active"}, {"old@harbor.app", "deactivated"},
	} {
		if _, err := e.superPool.Exec(ctx, `WITH i AS (INSERT INTO identities (password_hash,is_platform_admin,status)
			VALUES ($2,true,$3) RETURNING id) INSERT INTO identity_emails (identity_id,email,is_primary,verified_at) SELECT id,$1,true,now() FROM i`, p.email, hash, p.status); err != nil {
			t.Fatal(err)
		}
	}
	login := func(email string) *client {
		c := e.anon(t, "")
		if r := c.post("/api/v1/auth/login", obj("email", email, "password", "superadminpw12")); r.StatusCode != 200 {
			t.Fatalf("%s login: %d", email, r.StatusCode)
		}
		return c
	}
	ops, ann, bob := login("ops@harbor.app"), login("ann@harbor.app"), login("bob@harbor.app")

	// A town admin reaches none of the new routes.
	boss := e.anon(t, "ptown")
	if r := boss.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	for _, r := range []struct {
		name string
		code int
	}{
		{"timeline", boss.get("/api/v1/admin/tracker/items/1/timeline").StatusCode},
		{"comment", boss.post("/api/v1/admin/tracker/items/1/comments", obj("body", "x")).StatusCode},
		{"settings", boss.get("/api/v1/admin/tracker/email-settings").StatusCode},
		{"settings put", boss.put("/api/v1/admin/tracker/email-settings", obj("emailsEnabled", false)).StatusCode},
	} {
		if r.code != 403 {
			t.Fatalf("town admin %s: %d, want 403", r.name, r.code)
		}
	}

	// Bob turns the emails off. The setting is per account.
	var set struct{ EmailsEnabled bool }
	decodeStatus(t, bob.get("/api/v1/admin/tracker/email-settings"), 200, &set)
	if !set.EmailsEnabled {
		t.Fatal("the emails are on by default")
	}
	decodeStatus(t, bob.put("/api/v1/admin/tracker/email-settings", obj("emailsEnabled", false)), 200, &set)
	decodeStatus(t, bob.get("/api/v1/admin/tracker/email-settings"), 200, &set)
	if set.EmailsEnabled {
		t.Fatal("Bob turned the emails off, but they are on")
	}
	decodeStatus(t, ann.get("/api/v1/admin/tracker/email-settings"), 200, &set)
	if !set.EmailsEnabled {
		t.Fatal("Bob's setting changed Ann's")
	}

	// Ops files a bug: only Ann gets an email (not Ops, not Bob, not the deactivated account).
	var item trackerItemJSON
	decodeStatus(t, ops.post("/api/v1/admin/tracker/items", obj("kind", "bug", "title", "Map is blank",
		"whatHappened", "The map shows nothing.\n\nOnly a grey box.", "stepsToRecreate", "Open the map.")), 201, &item)
	got := e.mail.to("ann@harbor.app")
	if len(got) != 1 {
		t.Fatalf("Ann got %d emails about the new item, want 1", len(got))
	}
	want := fmt.Sprintf("PierKeeper tracker: new bug %d: Map is blank", item.Number)
	if got[0].Subject != want {
		t.Fatalf("subject %q, want %q", got[0].Subject, want)
	}
	for _, s := range []string{"ops@harbor.app filed a new bug", "What happened: The map shows nothing.", "Only a grey box.",
		"Steps to recreate it: Open the map.", fmt.Sprintf("https://harbor.app/admin/tracker/%d", item.Number), "To stop these emails", "Unsubscribe: https://harbor.app/unsubscribe?token="} {
		if !strings.Contains(got[0].TextBody, s) {
			t.Fatalf("the email does not say %q:\n%s", s, got[0].TextBody)
		}
	}
	if !strings.Contains(got[0].HTMLBody, "<p") {
		t.Fatal("the email has no HTML body (the shared design)")
	}
	for _, who := range []string{"ops@harbor.app", "bob@harbor.app", "old@harbor.app"} {
		if n := len(e.mail.to(who)); n != 0 {
			t.Fatalf("%s got %d emails, want none", who, n)
		}
	}

	base := fmt.Sprintf("/api/v1/admin/tracker/items/%d", item.Number)
	// A comment needs text.
	if r := ann.post(base+"/comments", obj("body", "   ")); r.StatusCode != 400 {
		t.Fatalf("empty comment: %d, want 400", r.StatusCode)
	}
	if r := ann.post("/api/v1/admin/tracker/items/9999/comments", obj("body", "x")); r.StatusCode != 404 {
		t.Fatalf("comment on no item: %d, want 404", r.StatusCode)
	}

	// Ann comments: Ops gets an email, Ann and Bob do not.
	var tl []trackerEntryJSON
	decodeStatus(t, ann.post(base+"/comments", obj("body", "  I see it too on my phone.  ")), 201, &tl)
	if len(tl) != 2 || tl[0].Type != "created" || tl[1].Type != "comment" {
		t.Fatalf("timeline after the comment: %+v", tl)
	}
	comment := tl[1]
	if comment.Body == nil || *comment.Body != "I see it too on my phone." || !comment.Mine || comment.ActorName != "ann@harbor.app" || comment.EditedAt != nil {
		t.Fatalf("the comment: %+v", comment)
	}
	opsMail := e.mail.to("ops@harbor.app")
	if len(opsMail) != 1 || !strings.Contains(opsMail[0].Subject, "new comment on") || !strings.Contains(opsMail[0].TextBody, "I see it too on my phone.") {
		t.Fatalf("Ops' email about the comment: %+v", opsMail)
	}
	if n := len(e.mail.to("ann@harbor.app")); n != 1 {
		t.Fatalf("Ann got %d emails, want only the one about the item", n)
	}
	if n := len(e.mail.to("bob@harbor.app")); n != 0 {
		t.Fatalf("Bob turned the emails off but got %d", n)
	}

	// Only the author edits a comment. The page shows that it was edited.
	cpath := base + "/comments/" + comment.Id
	if r := ops.put(cpath, obj("body", "Changed by Ops")); r.StatusCode != 403 {
		t.Fatalf("Ops edits Ann's comment: %d, want 403", r.StatusCode)
	}
	if r := ann.put(base+"/comments/00000000-0000-0000-0000-000000000001", obj("body", "x")); r.StatusCode != 404 {
		t.Fatalf("edit of no comment: %d, want 404", r.StatusCode)
	}
	decodeStatus(t, ann.put(cpath, obj("body", "I see it too on my tablet.")), 200, &tl)
	if *tl[1].Body != "I see it too on my tablet." || tl[1].EditedAt == nil {
		t.Fatalf("the edited comment: %+v", tl[1])
	}
	// Ops sees the comment, but it is not Ops' own.
	decodeStatus(t, ops.get(base+"/timeline"), 200, &tl)
	if tl[1].Mine {
		t.Fatal("Ann's comment is marked as Ops' own")
	}
	// An edit sends no email.
	if n := len(e.mail.to("ops@harbor.app")); n != 1 {
		t.Fatalf("Ops got %d emails, want 1 (an edit sends none)", n)
	}

	// A change of the item goes in the history, with who and what.
	decodeStatus(t, ops.put(base, obj("kind", "bug", "title", "Map is blank on phones", "whatHappened", "The map shows nothing.\n\nOnly a grey box.",
		"stepsToRecreate", "Open the map.", "status", "ready", "priority", "P1", "areas", []string{"maps", "mobile"},
		"verified", false, "partlyBuilt", false)), 200, &item)
	decodeStatus(t, ops.post(base+"/links", obj("url", "https://github.com/arelplane/harbormaster/pull/7")), 200, &item)
	decodeStatus(t, ops.del(base+"/links/"+item.Links[0].Id), 200, &item)
	decodeStatus(t, ann.get(base+"/timeline"), 200, &tl)
	var types []string
	for _, en := range tl {
		types = append(types, en.Type)
	}
	if strings.Join(types, ",") != "created,comment,changed,link_added,link_removed" {
		t.Fatalf("timeline order: %v", types)
	}
	changed := tl[2]
	if changed.ActorName != "ops@harbor.app" {
		t.Fatalf("change by %q", changed.ActorName)
	}
	fields := map[string]string{}
	for _, c := range changed.Changes {
		fields[c.Field] = c.From + ">" + c.To
	}
	wantFields := map[string]string{"status": "backlog>ready", "priority": ">P1", "areas": ">maps, mobile", "title": "Map is blank>Map is blank on phones"}
	if fmt.Sprint(fields) != fmt.Sprint(wantFields) {
		t.Fatalf("changes %v, want %v", fields, wantFields)
	}
	if tl[3].Changes[0].To != "https://github.com/arelplane/harbormaster/pull/7" || tl[4].Changes[0].From != "https://github.com/arelplane/harbormaster/pull/7" {
		t.Fatalf("link events: %+v %+v", tl[3], tl[4])
	}
	// A duplicate shows the number of the other item; a municipality shows its name; the labels
	// show true or false.
	var other trackerItemJSON
	decodeStatus(t, ops.post("/api/v1/admin/tracker/items", obj("kind", "feature", "title", "Other", "whatItDoes", "x")), 201, &other)
	decodeStatus(t, ops.put(base, obj("kind", "bug", "title", "Map is blank on phones", "whatHappened", "The map shows nothing.\n\nOnly a grey box.",
		"stepsToRecreate", "Open the map.", "status", "duplicate", "duplicateOf", other.Number, "priority", "P1", "areas", []string{"maps", "mobile"},
		"verified", true, "partlyBuilt", false, "municipalityId", e.tenantID.String())), 200, &item)
	decodeStatus(t, ops.get(base+"/timeline"), 200, &tl)
	fields = map[string]string{}
	for _, c := range tl[len(tl)-1].Changes {
		fields[c.Field] = c.From + ">" + c.To
	}
	if fields["duplicateOf"] != fmt.Sprintf(">%d", other.Number) || fields["verified"] != "false>true" ||
		!strings.HasPrefix(fields["municipality"], ">") || fields["municipality"] == ">" || fields["status"] != "ready>duplicate" {
		t.Fatalf("changes of the duplicate: %v", fields)
	}
	decodeStatus(t, ops.put(base, obj("kind", "bug", "title", "Map is blank on phones", "whatHappened", "The map shows nothing.\n\nOnly a grey box.",
		"stepsToRecreate", "Open the map.", "status", "ready", "priority", "P1", "areas", []string{"maps", "mobile"},
		"verified", true, "partlyBuilt", false)), 200, &item)
	decodeStatus(t, ops.get(base+"/timeline"), 200, &tl)
	fields = map[string]string{}
	for _, c := range tl[len(tl)-1].Changes {
		fields[c.Field] = c.From + ">" + c.To
	}
	if fields["duplicateOf"] != fmt.Sprintf("%d>", other.Number) || !strings.HasSuffix(fields["municipality"], ">") {
		t.Fatalf("changes when the item opens again: %v", fields)
	}
	if r := ann.get("/api/v1/admin/tracker/items/9999/timeline"); r.StatusCode != 404 {
		t.Fatalf("timeline of no item: %d, want 404", r.StatusCode)
	}

	// The audit log has the comment, the edit and the email setting.
	counts := map[string]int{}
	rows, err := e.superPool.Query(ctx, `SELECT action FROM platform_audit_log WHERE action LIKE 'tracker.comment.%' OR action LIKE 'tracker.emails.%'`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var action string
		if err := rows.Scan(&action); err != nil {
			t.Fatal(err)
		}
		counts[action]++
	}
	rows.Close()
	wantAudit := map[string]int{"tracker.comment.create": 1, "tracker.comment.edit": 1, "tracker.emails.set": 1}
	if fmt.Sprint(counts) != fmt.Sprint(wantAudit) {
		t.Fatalf("audit rows: %v, want %v", counts, wantAudit)
	}

	// Bob turns the emails on again and gets the next comment.
	decodeStatus(t, bob.put("/api/v1/admin/tracker/email-settings", obj("emailsEnabled", true)), 200, &set)
	decodeStatus(t, ann.post(base+"/comments", obj("body", "Fixed on staging?")), 201, &tl)
	if n := len(e.mail.to("bob@harbor.app")); n != 1 {
		t.Fatalf("Bob got %d emails after he turned them on, want 1", n)
	}
}
