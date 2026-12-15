package api_test

import (
	"context"
	"crypto/sha256"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

type trackerEmailSettingsJSON struct{ EmailsEnabled, NewItems, NewComments bool }

// TestTrackerEmailUnsubscribeE2E drives the tracker emails kind by kind: the two settings, the
// Unsubscribe link and the List-Unsubscribe headers of each email, the one-click request with
// no session and no CSRF token, a link that does not work, and the audit row.
func TestTrackerEmailUnsubscribeE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	hash, err := auth.Hash("superadminpw12")
	if err != nil {
		t.Fatal(err)
	}
	for _, email := range []string{"ops@harbor.app", "ann@harbor.app"} {
		if _, err := e.superPool.Exec(ctx, `WITH i AS (
				INSERT INTO identities (password_hash,is_platform_admin,status)
				VALUES ($2,true,'active') RETURNING id
			)
			INSERT INTO identity_emails (identity_id, email, is_primary, verified_at)
			SELECT id, lower(trim($1)), true, now() FROM i`, email, hash); err != nil {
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
	ops, ann := login("ops@harbor.app"), login("ann@harbor.app")
	settings := func() trackerEmailSettingsJSON {
		var s trackerEmailSettingsJSON
		decodeStatus(t, ann.get("/api/v1/admin/tracker/email-settings"), 200, &s)
		return s
	}

	// Both kinds are on by default. Ann turns off the comments only.
	if s := settings(); !s.EmailsEnabled || !s.NewItems || !s.NewComments {
		t.Fatalf("default settings: %+v", s)
	}
	var s trackerEmailSettingsJSON
	decodeStatus(t, ann.put("/api/v1/admin/tracker/email-settings", obj("newComments", false)), 200, &s)
	if !s.EmailsEnabled || !s.NewItems || s.NewComments {
		t.Fatalf("after turning off the comments: %+v", s)
	}
	if r := ann.put("/api/v1/admin/tracker/email-settings", map[string]any{}); r.StatusCode != 400 {
		t.Fatalf("a body with no setting: %d, want 400", r.StatusCode)
	}

	// Ops files an item: Ann gets the email, with her own unsubscribe link.
	var item trackerItemJSON
	decodeStatus(t, ops.post("/api/v1/admin/tracker/items", obj("kind", "bug", "title", "Map is blank",
		"whatHappened", "The map shows nothing.", "stepsToRecreate", "Open the map.")), 201, &item)
	got := e.mail.to("ann@harbor.app")
	if len(got) != 1 {
		t.Fatalf("Ann got %d emails about the new item, want 1", len(got))
	}
	m := got[0]
	if m.Headers["List-Unsubscribe-Post"] != "List-Unsubscribe=One-Click" {
		t.Fatalf("List-Unsubscribe-Post = %q", m.Headers["List-Unsubscribe-Post"])
	}
	oneClick := strings.TrimSuffix(strings.TrimPrefix(m.Headers["List-Unsubscribe"], "<"), ">")
	u, err := url.Parse(oneClick)
	if err != nil || u.Host != "harbor.app" || u.Path != "/api/v1/tracker/email-unsubscribe" {
		t.Fatalf("List-Unsubscribe = %q", m.Headers["List-Unsubscribe"])
	}
	token := u.Query().Get("token")
	if len(token) < 40 {
		t.Fatalf("the token %q is too short", token)
	}
	page := "https://harbor.app/unsubscribe?token=" + url.QueryEscape(token)
	if !strings.Contains(m.TextBody, "Unsubscribe: "+page) || !strings.Contains(m.HTMLBody, ">Unsubscribe</a>") {
		t.Fatalf("the email has no unsubscribe link:\n%s", m.TextBody)
	}
	// The server keeps only the hash of the token.
	var stored int
	sum := sha256.Sum256([]byte(token))
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM tracker_email_unsubscribe_tokens
		WHERE token_hash = $1 AND kind = 'new_items'`, sum[:]).Scan(&stored); err != nil || stored != 1 {
		t.Fatalf("the hash of the token: %d rows, %v", stored, err)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM tracker_email_unsubscribe_tokens
		WHERE token_hash = $1`, []byte(token)).Scan(&stored); err != nil || stored != 0 {
		t.Fatalf("the token is stored in the clear: %d rows, %v", stored, err)
	}

	// Ops comments: Ann turned off the comments, so she gets no email.
	base := "/api/v1/admin/tracker/items/"
	if r := ops.post(base+strconv.Itoa(int(item.Number))+"/comments", obj("body", "First look.")); r.StatusCode != 201 {
		t.Fatalf("comment: %d", r.StatusCode)
	}
	if n := len(e.mail.to("ann@harbor.app")); n != 1 {
		t.Fatalf("Ann got %d emails, want only the one about the item", n)
	}
	decodeStatus(t, ann.put("/api/v1/admin/tracker/email-settings", obj("newComments", true)), 200, &s)

	// The mail program's one-click request: a browser with no session and no CSRF token, and
	// the form body of RFC 8058. It turns off the kind of the link only.
	oneClickPost := func(rawQuery string) *http.Response {
		c := e.client(t, "")
		req, _ := http.NewRequest(http.MethodPost, "http://harbor.app/api/v1/tracker/email-unsubscribe"+rawQuery,
			strings.NewReader("List-Unsubscribe=One-Click"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := c.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	var out struct{ Kind string }
	decodeStatus(t, oneClickPost("?"+u.RawQuery), 200, &out)
	if out.Kind != "new_items" {
		t.Fatalf("kind = %q, want new_items", out.Kind)
	}
	if s := settings(); s.NewItems || !s.NewComments || !s.EmailsEnabled {
		t.Fatalf("after the one-click request: %+v", s)
	}
	// The same link again changes nothing and still answers.
	decodeStatus(t, oneClickPost("?"+u.RawQuery), 200, &out)

	// Now Ann gets the comments and not the new items.
	var item2 trackerItemJSON
	decodeStatus(t, ops.post("/api/v1/admin/tracker/items", obj("kind", "bug", "title", "Second",
		"whatHappened", "x", "stepsToRecreate", "y")), 201, &item2)
	if r := ops.post(base+strconv.Itoa(int(item.Number))+"/comments", obj("body", "Second look.")); r.StatusCode != 201 {
		t.Fatalf("comment: %d", r.StatusCode)
	}
	got = e.mail.to("ann@harbor.app")
	if len(got) != 2 || !strings.Contains(got[1].Subject, "new comment on") {
		t.Fatalf("Ann's emails after the unsubscribe: %d", len(got))
	}
	if !strings.Contains(got[1].Headers["List-Unsubscribe"], "/api/v1/tracker/email-unsubscribe?token=") {
		t.Fatalf("the comment email has no List-Unsubscribe header: %v", got[1].Headers)
	}

	// The audit names Ann, the person who unsubscribed.
	var audits int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM platform_audit_log
		WHERE action = 'tracker.emails.set' AND actor_email = 'ann@harbor.app'`).Scan(&audits); err != nil || audits != 3 {
		t.Fatalf("audit rows: %d, %v (want 3: two settings and one unsubscribe)", audits, err)
	}

	// A link that does not work: an unknown token, no token, and a link older than one year.
	if r := oneClickPost("?token=unknown"); r.StatusCode != 404 {
		t.Fatalf("unknown token: %d, want 404", r.StatusCode)
	}
	if r := oneClickPost(""); r.StatusCode != 400 {
		t.Fatalf("no token: %d, want 400", r.StatusCode)
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE tracker_email_unsubscribe_tokens SET created_at = now() - interval '2 years'`); err != nil {
		t.Fatal(err)
	}
	if r := oneClickPost("?" + u.RawQuery); r.StatusCode != 404 {
		t.Fatalf("a link older than one year: %d, want 404", r.StatusCode)
	}
}
