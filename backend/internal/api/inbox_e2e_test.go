package api_test

import (
	"context"
	"net/url"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

// TestInboxE2E: the three kinds of conversation in the resident's inbox, the sort (unread
// first, then the newest), the filters and the paging; the admin inbox (no announcements),
// each admin's own unread state, and the counts.
func TestInboxE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	const ptown = "ptown"

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	// A second admin with reads of their own.
	hash, err := auth.Hash("secondadmin123")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `WITH i AS (
		  INSERT INTO identities (password_hash,display_name,status)
		  VALUES ($2,'Second Admin','active') RETURNING id),
		  e AS (INSERT INTO identity_emails (identity_id,email,is_primary,verified_at) SELECT id,'second@ptown.test',true,now() FROM i)
		INSERT INTO users (tenant_id,identity_id,email,role,status) SELECT $1, i.id, 'second@ptown.test','admin','active' FROM i`, e.tenantID, hash); err != nil {
		t.Fatal(err)
	}
	admin2 := e.client(t, ptown)
	admin2.ensureCSRF()
	if r := admin2.post("/api/v1/auth/login", obj("email", "second@ptown.test", "password", "secondadmin123")); r.StatusCode != 200 {
		t.Fatalf("second admin login: %d", r.StatusCode)
	}

	const janeEmail = "inbox@ptown.test"
	jane := e.client(t, ptown)
	jane.ensureCSRF()
	if r := jane.post("/api/v1/auth/register", obj("email", janeEmail, "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatalf("register: %d", r.StatusCode)
	}
	completeProfile(t, jane)
	var types []struct {
		Id string `json:"id"`
	}
	decode(t, jane.get("/api/v1/vessel-types"), &types)
	var boat struct {
		Id string `json:"id"`
	}
	r := jane.post("/api/v1/vessels", obj("vesselTypeId", types[0].Id, "name", "Sea Breeze", "lengthFt", 22, "commercial", false))
	if r.StatusCode != 200 {
		t.Fatalf("vessel: %d", r.StatusCode)
	}
	decode(t, r, &boat)
	var janeMember, appID, mooringType string
	e.giveRecord(t, janeEmail)
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM users WHERE email=$1 AND tenant_id=$2`, janeEmail, e.tenantID).Scan(&janeMember); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM permit_types WHERE tenant_id=$1 AND spatial_mode='mooring'`, e.tenantID).Scan(&mooringType); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, vessel_id, vessel_name, status)
		VALUES ($1, $2, $3, 4, $4, 'Sea Breeze', 'submitted') RETURNING id::text`, e.tenantID, janeMember, mooringType, boat.Id).Scan(&appID); err != nil {
		t.Fatal(err)
	}
	// A second application with no message: it is not a conversation.
	if _, err := e.superPool.Exec(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status)
		VALUES ($1, $2, $3, 5, 'submitted')`, e.tenantID, janeMember, mooringType); err != nil {
		t.Fatal(err)
	}

	// The three kinds, oldest first: an application message, a vessel message, an announcement.
	if r := admin.post("/api/v1/admin/applications/"+appID+"/messages", obj("body", "Please send your registration.")); r.StatusCode != 200 {
		t.Fatalf("application message: %d", r.StatusCode)
	}
	if r := admin.post("/api/v1/admin/vessels/"+boat.Id+"/messages", obj("body", "Your pennant is chafed.")); r.StatusCode != 201 {
		t.Fatalf("vessel message: %d", r.StatusCode)
	}
	var broadcastID string
	if err := e.superPool.QueryRow(ctx, `WITH b AS (
		  INSERT INTO broadcasts (tenant_id, sender_user_id, sender_email, subject, body, channels, recipient_count)
		  VALUES ($1, $2, $3, 'Storm warning', 'Double your lines tonight.', ARRAY['in_app'], 1) RETURNING id),
		r AS (INSERT INTO broadcast_recipients (tenant_id, broadcast_id, user_id, email) SELECT $1, b.id, $4, $5 FROM b RETURNING id, broadcast_id)
		INSERT INTO broadcast_deliveries (tenant_id, broadcast_id, recipient_id, channel, status)
		SELECT $1, r.broadcast_id, r.id, 'in_app', 'sent' FROM r RETURNING broadcast_id::text`,
		e.tenantID, e.ownerID, e.adminEmail, janeMember, janeEmail).Scan(&broadcastID); err != nil {
		t.Fatal(err)
	}

	type count struct {
		Unread int   `json:"unread"`
		Capped *bool `json:"capped"`
	}
	read := func(c *client, path string) inboxPageJSON {
		t.Helper()
		var p inboxPageJSON
		r := c.get(path)
		if r.StatusCode != 200 {
			t.Fatalf("GET %s: %d", path, r.StatusCode)
		}
		decode(t, r, &p)
		return p
	}
	ids := func(p inboxPageJSON) []string {
		var out []string
		for _, c := range p.Items {
			out = append(out, c.Kind+":"+c.Id)
		}
		return out
	}
	same := func(got, want []string) bool {
		if len(got) != len(want) {
			return false
		}
		for i := range got {
			if got[i] != want[i] {
				return false
			}
		}
		return true
	}
	appKey, vesselKey, annKey := "application:"+appID, "vessel:"+boat.Id, "announcement:"+broadcastID

	// 1. Every kind, all unread: the newest first.
	p := read(jane, "/api/v1/me/inbox")
	if !same(ids(p), []string{annKey, vesselKey, appKey}) {
		t.Fatalf("order: %v", ids(p))
	}
	for _, c := range p.Items {
		if !c.Unread {
			t.Fatalf("unread: %+v", c)
		}
		switch c.Kind {
		case "application":
			if c.Title != "Mooring permit · "+c.LastAt[:4]+"-0004" || c.Link != "/permits/"+appID || c.ApplicationId == nil || c.VesselId == nil || *c.VesselId != boat.Id || c.NeedsReply {
				t.Fatalf("application row: %+v", c)
			}
		case "vessel":
			if c.Title != "Sea Breeze" || c.Link != "/account/vessels/"+boat.Id || c.NeedsReply {
				t.Fatalf("vessel row: %+v", c)
			}
		case "announcement":
			if c.Title != "Storm warning" || c.Link != "/account/messages/"+broadcastID || c.LastSnippet != "Double your lines tonight." || c.LastFromRole != "staff" {
				t.Fatalf("announcement row: %+v", c)
			}
		}
	}
	var n count
	decode(t, jane.get("/api/v1/me/inbox/count"), &n)
	if n.Unread != 3 {
		t.Fatalf("count: %d", n.Unread)
	}

	// 2. Reading the vessel thread moves it after the unread ones.
	if r := jane.post("/api/v1/vessels/"+boat.Id+"/messages/read", nil); r.StatusCode != 204 {
		t.Fatalf("read vessel: %d", r.StatusCode)
	}
	p = read(jane, "/api/v1/me/inbox")
	if !same(ids(p), []string{annKey, appKey, vesselKey}) {
		t.Fatalf("order after read: %v", ids(p))
	}
	decode(t, jane.get("/api/v1/me/inbox/count"), &n)
	if n.Unread != 2 {
		t.Fatalf("count after read: %d", n.Unread)
	}

	// 3. Filters.
	checks := []struct {
		q    string
		want []string
	}{
		{"kind=vessel", []string{vesselKey}},
		{"kind=announcement", []string{annKey}},
		{"kind=application", []string{appKey}},
		{"vessel=" + boat.Id, []string{appKey, vesselKey}},
		{"application=" + appID, []string{appKey}},
		{"unread=true", []string{annKey, appKey}},
		{"q=" + url.QueryEscape("PENNANT"), []string{vesselKey}},
		{"q=" + url.QueryEscape("storm"), []string{annKey}},
		{"q=" + url.QueryEscape("100%"), nil},
	}
	for _, c := range checks {
		if got := ids(read(jane, "/api/v1/me/inbox?"+c.q)); !same(got, c.want) {
			t.Fatalf("%s: %v want %v", c.q, got, c.want)
		}
	}
	for _, bad := range []struct{ q, field string }{{"kind=bogus", "kind"}, {"limit=0", "limit"}, {"before=nope", "before"}} {
		if _, f := refusalOf(t, jane.get("/api/v1/me/inbox?"+bad.q), 400); f != bad.field {
			t.Fatalf("%s: field %q", bad.q, f)
		}
	}

	// 4. Paging: one row a page, in the same order, then no cursor.
	var paged []string
	next := ""
	for range 4 {
		path := "/api/v1/me/inbox?limit=1"
		if next != "" {
			path += "&before=" + url.QueryEscape(next)
		}
		p := read(jane, path)
		paged = append(paged, ids(p)...)
		if p.NextBefore == nil {
			break
		}
		next = *p.NextBefore
	}
	if !same(paged, []string{annKey, appKey, vesselKey}) {
		t.Fatalf("paged: %v", paged)
	}

	// 5. The admin inbox: application + vessel threads (no announcement), unread per admin.
	if r := jane.post("/api/v1/applications/"+appID+"/messages", obj("body", "Attached it.")); r.StatusCode != 200 {
		t.Fatalf("applicant reply: %d", r.StatusCode)
	}
	if r := jane.post("/api/v1/vessels/"+boat.Id+"/messages", obj("body", "Fixed.")); r.StatusCode != 201 {
		t.Fatalf("owner reply: %d", r.StatusCode)
	}
	ap := read(admin, "/api/v1/admin/inbox")
	if !same(ids(ap), []string{vesselKey, appKey}) {
		t.Fatalf("admin order: %v", ids(ap))
	}
	for _, c := range ap.Items {
		if !c.Unread || !c.NeedsReply || c.CounterpartName == nil || *c.CounterpartName != "Test Applicant" || c.CounterpartUserId == nil ||
			*c.CounterpartUserId != janeMember || c.LastFromRole != "resident" {
			t.Fatalf("admin row: %+v", c)
		}
		if c.Kind == "application" && c.Link != "/admin/permits/"+appID {
			t.Fatalf("admin application link: %+v", c)
		}
		if c.Kind == "vessel" && c.Link != "/admin/vessels/"+boat.Id {
			t.Fatalf("admin vessel link: %+v", c)
		}
	}
	decode(t, admin.get("/api/v1/admin/inbox/count"), &n)
	if n.Unread != 2 {
		t.Fatalf("admin count: %d", n.Unread)
	}
	if r := admin.post("/api/v1/admin/vessels/"+boat.Id+"/messages/read", nil); r.StatusCode != 204 {
		t.Fatalf("admin read: %d", r.StatusCode)
	}
	decode(t, admin.get("/api/v1/admin/inbox/count"), &n)
	if n.Unread != 1 {
		t.Fatalf("admin count after read: %d", n.Unread)
	}
	if got := ids(read(admin, "/api/v1/admin/inbox")); !same(got, []string{appKey, vesselKey}) {
		t.Fatalf("admin order after read: %v", got)
	}
	decode(t, admin2.get("/api/v1/admin/inbox/count"), &n)
	if n.Unread != 2 {
		t.Fatalf("the second admin's reads are their own: %d", n.Unread)
	}
	adminChecks := []struct {
		q    string
		want []string
	}{
		{"kind=application", []string{appKey}},
		{"person=" + janeMember, []string{appKey, vesselKey}},
		{"person=" + e.ownerID.String(), nil},
		{"vessel=" + boat.Id, []string{appKey, vesselKey}},
		{"unread=true", []string{appKey}},
		{"q=" + url.QueryEscape("test applicant"), []string{appKey, vesselKey}},
	}
	for _, c := range adminChecks {
		if got := ids(read(admin, "/api/v1/admin/inbox?"+c.q)); !same(got, c.want) {
			t.Fatalf("admin %s: %v want %v", c.q, got, c.want)
		}
	}
	if _, f := refusalOf(t, admin.get("/api/v1/admin/inbox?kind=announcement"), 400); f != "kind" {
		t.Fatalf("admin announcement kind: %q", f)
	}
	// A platform super-admin with no membership here has no read rows: nothing is unread.
	if _, err := e.superPool.Exec(ctx, `WITH i AS (INSERT INTO identities (password_hash,display_name,is_platform_admin,status)
		VALUES ($1,'Root',true,'active') RETURNING id) INSERT INTO identity_emails (identity_id,email,is_primary,verified_at) SELECT id,'root@harbor.test',true,now() FROM i`, hash); err != nil {
		t.Fatal(err)
	}
	root := e.client(t, ptown)
	root.ensureCSRF()
	if r := root.post("/api/v1/auth/login", obj("email", "root@harbor.test", "password", "secondadmin123")); r.StatusCode != 200 {
		t.Fatalf("super-admin login: %d", r.StatusCode)
	}
	// A superuser with no local membership has standing admin inbox access without creating a users row.
	for _, p := range []string{"/api/v1/admin/inbox", "/api/v1/admin/inbox/count"} {
		if r := root.get(p); r.StatusCode != 200 {
			t.Fatalf("superuser standing access %s: %d", p, r.StatusCode)
		}
	}
	if r := root.post("/api/v1/admin/vessels/"+boat.Id+"/messages/read", nil); r.StatusCode != 204 {
		t.Fatalf("superuser marks thread read: %d", r.StatusCode)
	}

	// The resident still sees the admin's latest reply state: their own count is unchanged
	// by the admin reads.
	decode(t, jane.get("/api/v1/me/inbox/count"), &n)
	if n.Unread != 2 || n.Capped == nil || *n.Capped {
		t.Fatalf("resident count: %d capped %v", n.Unread, n.Capped)
	}

	// A staff member with no display name: the resident reads "The harbormaster", never the
	// email address (the application branch, whose name falls back to the email).
	if _, err := e.superPool.Exec(ctx, `UPDATE identities SET display_name='' WHERE id=(SELECT identity_id FROM identity_emails WHERE email=$1)`, e.adminEmail); err != nil {
		t.Fatal(err)
	}
	for _, c := range read(jane, "/api/v1/me/inbox").Items {
		if c.LastFromRole == "staff" && c.LastFromName != "The harbormaster" {
			t.Fatalf("a staff email address reached the resident: %+v", c)
		}
	}

	// The count stops at 1000 and says so: 1000 more unread announcements make 1002.
	if _, err := e.superPool.Exec(ctx, `WITH b AS (
		  INSERT INTO broadcasts (tenant_id, sender_user_id, sender_email, subject, body, channels, recipient_count)
		  SELECT $1, $2, $3, 'Notice ' || g, 'Body', ARRAY['in_app'], 1 FROM generate_series(1, 1000) g RETURNING id),
		r AS (INSERT INTO broadcast_recipients (tenant_id, broadcast_id, user_id, email) SELECT $1, b.id, $4, $5 FROM b RETURNING id, broadcast_id)
		INSERT INTO broadcast_deliveries (tenant_id, broadcast_id, recipient_id, channel, status)
		SELECT $1, r.broadcast_id, r.id, 'in_app', 'sent' FROM r`,
		e.tenantID, e.ownerID, e.adminEmail, janeMember, janeEmail); err != nil {
		t.Fatal(err)
	}
	n = count{}
	decode(t, jane.get("/api/v1/me/inbox/count"), &n)
	if n.Unread != 1000 || n.Capped == nil || !*n.Capped {
		t.Fatalf("capped count: %d capped %v", n.Unread, n.Capped)
	}
}
