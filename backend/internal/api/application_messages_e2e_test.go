package api_test

import (
	"strings"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

// TestApplicationMessagesE2E covers Phase 2: the HM↔applicant message thread + the HM
// "request info" action (→ awaiting_applicant) + the applicant reply that bounces it back
// to under_review.
//
// A boater submits a mooring application. The HM requests more info (→ awaiting_applicant,
// applicant emailed). The boater reads the thread (owner 200, the HM message present),
// a different user is rejected (403). The boater replies (→ under_review, a system-actor
// event, admins emailed). The HM posts a plain message (no status change). Empty body → 400.
func TestApplicationMessagesE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"

	poly := map[string]any{"type": "Polygon", "coordinates": [][][]float64{{{-70.19, 42.04}, {-70.17, 42.04}, {-70.17, 42.06}, {-70.19, 42.06}, {-70.19, 42.04}}}}
	point := func(lng, lat float64) map[string]any {
		return map[string]any{"type": "Point", "coordinates": []float64{lng, lat}}
	}

	// --- admin logs in, sets up a harbor + mooring field ---
	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	if r := admin.post("/api/v1/admin/harbors", obj("name", "Main Harbor", "geom", poly)); r.StatusCode != 200 {
		t.Fatalf("create harbor: %d", r.StatusCode)
	}
	if r := admin.post("/api/v1/admin/mooring-fields", obj("name", "Field A", "geom", fieldPoly)); r.StatusCode != 200 {
		t.Fatalf("create mooring field: %d", r.StatusCode)
	}

	// --- a boater registers + submits a mooring application ---
	const boaterEmail = "skipper@ptown.test"
	boater := e.client(t, ptown)
	boater.ensureCSRF()
	if r := boater.post("/api/v1/auth/register", obj("email", boaterEmail, "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatalf("register boater: %d", r.StatusCode)
	}
	completeProfile(t, boater)
	var app struct{ Id, Status string }
	decode(t, boater.post("/api/v1/applications", obj(
		"kind", "point",
		"point", point(-70.178, 42.046),
		"phone", "555-0100",
		"vessel", obj("name", "Pequod", "type", "powerboat", "loaFt", 28.0),
	)), &app)
	if app.Status != "submitted" || app.Id == "" {
		t.Fatalf("apply: %+v", app)
	}

	type apiMessage struct {
		Id, AuthorRole, AuthorName, Body, CreatedAt string
	}

	// --- HM requests more info -> 204, app becomes awaiting_applicant, applicant emailed ---
	t.Run("request_info", func(t *testing.T) {
		if r := admin.post("/api/v1/admin/applications/"+app.Id+"/request-info", obj("body", "Please send your boat registration.")); r.StatusCode != 204 {
			t.Fatalf("request-info: want 204, got %d", r.StatusCode)
		}
		// the detail now shows awaiting_applicant + the HM message + an event recording the move
		var d struct {
			Status   string       `json:"status"`
			Messages []apiMessage `json:"messages"`
			Events   []struct {
				ToStatus  string `json:"toStatus"`
				ActorKind string `json:"actorKind"`
			} `json:"events"`
		}
		decode(t, admin.get("/api/v1/admin/applications/"+app.Id), &d)
		if d.Status != "awaiting_applicant" {
			t.Fatalf("after request-info, status = %q, want awaiting_applicant", d.Status)
		}
		if len(d.Messages) != 1 || d.Messages[0].AuthorRole != "hm" || !strings.Contains(d.Messages[0].Body, "registration") {
			t.Fatalf("expected 1 hm message, got %+v", d.Messages)
		}
		var sawEvent bool
		for _, ev := range d.Events {
			if ev.ToStatus == "awaiting_applicant" && ev.ActorKind == "admin" {
				sawEvent = true
			}
		}
		if !sawEvent {
			t.Fatalf("expected an admin awaiting_applicant event, got %+v", d.Events)
		}
		// applicant emailed about the request for info
		mails := e.mail.to(boaterEmail)
		var sawInfo bool
		for _, m := range mails {
			if strings.Contains(strings.ToLower(m.Subject), "more information") {
				sawInfo = true
			}
		}
		if !sawInfo {
			t.Fatalf("expected an info-request email to %s, got subjects %v", boaterEmail, subjects(mails))
		}
	})

	// --- owner reads the thread (200, sees the HM message); a different user -> 403 ---
	t.Run("owner_reads_thread_nonowner_403", func(t *testing.T) {
		var msgs []apiMessage
		decode(t, boater.get("/api/v1/applications/"+app.Id+"/messages"), &msgs)
		if len(msgs) != 1 || msgs[0].AuthorRole != "hm" {
			t.Fatalf("owner thread: %+v", msgs)
		}

		other := e.client(t, ptown)
		other.ensureCSRF()
		if r := other.post("/api/v1/auth/register", obj("email", "other@ptown.test", "password", "supersecret12")); r.StatusCode != 200 {
			t.Fatalf("register other: %d", r.StatusCode)
		}
		e.giveRecord(t, "other@ptown.test")
		if r := other.get("/api/v1/applications/" + app.Id + "/messages"); r.StatusCode != 403 {
			t.Fatalf("non-owner read thread: want 403, got %d", r.StatusCode)
			r.Body.Close()
		} else {
			r.Body.Close()
		}
	})

	// --- boater replies -> 200; app bounces back to under_review (system event); admins emailed ---
	t.Run("applicant_reply_bounces_to_under_review", func(t *testing.T) {
		var m apiMessage
		decode(t, boater.post("/api/v1/applications/"+app.Id+"/messages", obj("body", "Here is my registration: MA-1234-AB")), &m)
		if m.AuthorRole != "applicant" || m.Id == "" {
			t.Fatalf("applicant message: %+v", m)
		}
		// admin detail: status under_review, a system-actor event recording the bounce, 2 messages
		var d struct {
			Status   string       `json:"status"`
			Messages []apiMessage `json:"messages"`
			Events   []struct {
				FromStatus *string `json:"fromStatus"`
				ToStatus   string  `json:"toStatus"`
				ActorKind  string  `json:"actorKind"`
			} `json:"events"`
		}
		decode(t, admin.get("/api/v1/admin/applications/"+app.Id), &d)
		if d.Status != "under_review" {
			t.Fatalf("after reply, status = %q, want under_review", d.Status)
		}
		if len(d.Messages) != 2 {
			t.Fatalf("expected 2 messages, got %d: %+v", len(d.Messages), d.Messages)
		}
		var sawSystem bool
		for _, ev := range d.Events {
			if ev.ToStatus == "under_review" && ev.ActorKind == "system" &&
				ev.FromStatus != nil && *ev.FromStatus == "awaiting_applicant" {
				sawSystem = true
			}
		}
		if !sawSystem {
			t.Fatalf("expected a system awaiting_applicant->under_review event, got %+v", d.Events)
		}
		// admins notified of the reply (boss@ptown.test is the active admin)
		mails := e.mail.to(e.adminEmail)
		var sawReply bool
		for _, mm := range mails {
			if strings.Contains(strings.ToLower(mm.Subject), "replied") {
				sawReply = strings.Contains(mm.TextBody, "Here is my registration: MA-1234-AB") &&
					strings.Contains(mm.TextBody, boaterEmail) &&
					strings.Contains(mm.TextBody, "555-0100") &&
					strings.Contains(mm.TextBody, "Pequod · powerboat · 28 ft") &&
					strings.Contains(mm.TextBody, "/admin/permits/"+app.Id) &&
					strings.Contains(mm.HTMLBody, "Here is my registration: MA-1234-AB")
			}
		}
		if !sawReply {
			t.Fatalf("expected an admin reply notification with full details to %s, got subjects %v", e.adminEmail, subjects(mails))
		}
	})

	// --- HM posts a plain message -> 200, stored, status unchanged ---
	t.Run("hm_plain_message_no_status_change", func(t *testing.T) {
		var m apiMessage
		decode(t, admin.post("/api/v1/admin/applications/"+app.Id+"/messages", obj("body", "Thanks, reviewing now.")), &m)
		if m.AuthorRole != "hm" || m.Id == "" {
			t.Fatalf("hm message: %+v", m)
		}
		var d struct {
			Status   string       `json:"status"`
			Messages []apiMessage `json:"messages"`
		}
		decode(t, admin.get("/api/v1/admin/applications/"+app.Id), &d)
		if d.Status != "under_review" {
			t.Fatalf("plain message changed status to %q, want under_review unchanged", d.Status)
		}
		if len(d.Messages) != 3 {
			t.Fatalf("expected 3 messages, got %d", len(d.Messages))
		}
	})

	// --- a PROACTIVE applicant message (app NOT awaiting_applicant) still notifies the HM ---
	t.Run("applicant_proactive_message_notifies_admin", func(t *testing.T) {
		before := len(e.mail.to(e.adminEmail))
		var m apiMessage
		decode(t, boater.post("/api/v1/applications/"+app.Id+"/messages", obj("body", "One more question about my mooring.")), &m)
		if m.AuthorRole != "applicant" || m.Id == "" {
			t.Fatalf("applicant message: %+v", m)
		}
		// status unchanged (was under_review; a proactive message doesn't bounce)
		var d struct {
			Status string `json:"status"`
		}
		decode(t, admin.get("/api/v1/admin/applications/"+app.Id), &d)
		if d.Status != "under_review" {
			t.Fatalf("proactive message changed status to %q, want under_review", d.Status)
		}
		// the HM is notified with a "new message" subject (the gap this fixes: previously only a
		// request-info reply emailed the HM, so an out-of-the-blue message sent nothing).
		mails := e.mail.to(e.adminEmail)
		if len(mails) <= before {
			t.Fatalf("expected a new admin email after the proactive message (had %d, now %d)", before, len(mails))
		}
		var sawMsg bool
		for _, mm := range mails {
			if strings.Contains(strings.ToLower(mm.Subject), "new message") {
				sawMsg = strings.Contains(mm.TextBody, "One more question about my mooring.") &&
					strings.Contains(mm.TextBody, boaterEmail) &&
					strings.Contains(mm.TextBody, "555-0100") &&
					strings.Contains(mm.TextBody, "Pequod · powerboat · 28 ft") &&
					strings.Contains(mm.TextBody, "/admin/permits/"+app.Id) &&
					strings.Contains(mm.HTMLBody, "One more question about my mooring.")
			}
		}
		if !sawMsg {
			t.Fatalf("expected a 'new message' admin notification with full details to %s, got subjects %v", e.adminEmail, subjects(mails))
		}
	})

	// --- empty body -> 400 (both endpoints) ---
	t.Run("empty_body_400", func(t *testing.T) {
		if r := admin.post("/api/v1/admin/applications/"+app.Id+"/messages", obj("body", "   ")); r.StatusCode != 400 {
			t.Fatalf("admin empty body: want 400, got %d", r.StatusCode)
		} else {
			r.Body.Close()
		}
		if r := boater.post("/api/v1/applications/"+app.Id+"/messages", obj("body", "")); r.StatusCode != 400 {
			t.Fatalf("applicant empty body: want 400, got %d", r.StatusCode)
		} else {
			r.Body.Close()
		}
	})
}

func subjects(ms []auth.Email) []string {
	out := make([]string, 0, len(ms))
	for _, m := range ms {
		out = append(out, m.Subject)
	}
	return out
}
