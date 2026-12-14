package api_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
)

type convMsgJSON struct {
	Id           string      `json:"id"`
	AuthorRole   string      `json:"authorRole"`
	AuthorUserId *string     `json:"authorUserId"`
	AuthorName   string      `json:"authorName"`
	Body         string      `json:"body"`
	AsksReply    bool        `json:"asksReply"`
	Unread       bool        `json:"unread"`
	Photos       []photoJSON `json:"photos"`
}

type convThreadJSON struct {
	Id               *string       `json:"id"`
	VesselName       string        `json:"vesselName"`
	OwnerMemberId    *string       `json:"ownerMemberId"`
	AwaitingOwner    bool          `json:"awaitingOwner"`
	CanSend          bool          `json:"canSend"`
	CannotSendReason *string       `json:"cannotSendReason"`
	Messages         []convMsgJSON `json:"messages"`
}

type conversationJSON struct {
	Kind              string  `json:"kind"`
	Id                string  `json:"id"`
	Title             string  `json:"title"`
	LastAt            string  `json:"lastAt"`
	LastSnippet       string  `json:"lastSnippet"`
	LastFromRole      string  `json:"lastFromRole"`
	LastFromName      string  `json:"lastFromName"`
	Unread            bool    `json:"unread"`
	NeedsReply        bool    `json:"needsReply"`
	Link              string  `json:"link"`
	VesselId          *string `json:"vesselId"`
	ApplicationId     *string `json:"applicationId"`
	CounterpartUserId *string `json:"counterpartUserId"`
	CounterpartName   *string `json:"counterpartName"`
}

type inboxPageJSON struct {
	Items      []conversationJSON `json:"items"`
	NextBefore *string            `json:"nextBefore"`
}

type bellJSON struct {
	Items []struct {
		Kind  string `json:"kind"`
		Title string `json:"title"`
		Href  string `json:"href"`
	} `json:"items"`
	Count int `json:"count"`
}

func (b bellJSON) find(kind, href string) (string, bool) {
	for _, it := range b.Items {
		if it.Kind == kind && it.Href == href {
			return it.Title, true
		}
	}
	return "", false
}

// postRefusal POSTs and reads the ErrorResponse of a refusal (message, field).
func postRefusal(t *testing.T, c *client, path string, body any, status int) (string, string) {
	t.Helper()
	return refusalOf(t, c.post(path, body), status)
}

// TestVesselConversationsE2E is the spec's walk-through: the harbormaster writes with a photo
// and asks for a reply; the owner is emailed (the photo inline), sees the bell item and the
// unread conversation, reads it (the item stays), replies with their own photo (the item
// clears, staff are told); the refusals; the timeline's privacy; a second municipality; a
// non-member owner; a removed vessel.
func TestVesselConversationsE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	const ptown = "ptown"
	const glou = "glou"

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	var types []struct {
		Id   string `json:"id"`
		Slug string `json:"slug"`
	}
	decode(t, admin.get("/api/v1/vessel-types"), &types)
	typeID := types[0].Id
	var mooringType string
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM permit_types WHERE tenant_id=$1 AND spatial_mode='mooring'`, e.tenantID).Scan(&mooringType); err != nil {
		t.Fatal(err)
	}

	const ownerEmail = "seabreeze@ptown.test"
	owner := e.client(t, ptown)
	owner.ensureCSRF()
	if r := owner.post("/api/v1/auth/register", obj("email", ownerEmail, "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatalf("register: %d", r.StatusCode)
	}
	completeProfile(t, owner)
	newVessel := func(c *client, name string) string {
		t.Helper()
		var v struct {
			Id string `json:"id"`
		}
		r := c.post("/api/v1/vessels", obj("vesselTypeId", typeID, "name", name, "lengthFt", 22, "commercial", false))
		if r.StatusCode != 200 {
			t.Fatalf("create vessel: %d", r.StatusCode)
		}
		decode(t, r, &v)
		return v.Id
	}
	boat := newVessel(owner, "Sea Breeze")
	other := newVessel(owner, "Dinghy")
	var ownerMember string
	e.giveRecord(t, ownerEmail)
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM users WHERE email=$1 AND tenant_id=$2`, ownerEmail, e.tenantID).Scan(&ownerMember); err != nil {
		t.Fatal(err)
	}
	appNo := 500
	link := func(tenant, user, ptype, vessel string) {
		t.Helper()
		appNo++
		if _, err := e.superPool.Exec(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, vessel_id, status)
			VALUES ($1, $2, $3, $4, $5, 'submitted')`, tenant, user, ptype, appNo, vessel); err != nil {
			t.Fatal(err)
		}
	}
	link(e.tenantID.String(), ownerMember, mooringType, boat)
	link(e.tenantID.String(), ownerMember, mooringType, other)

	ownerMsgs := "/api/v1/vessels/" + boat + "/messages"
	adminMsgs := "/api/v1/admin/vessels/" + boat + "/messages"
	adminPhotos := "/api/v1/admin/vessels/" + boat + "/photos"
	jpeg := testJPEG(t, 1600, 900)

	// Before any message: an empty thread both sides, the admin can send.
	var th convThreadJSON
	decode(t, admin.get(adminMsgs), &th)
	if th.Id != nil || len(th.Messages) != 0 || !th.CanSend || th.OwnerMemberId == nil || *th.OwnerMemberId != ownerMember {
		t.Fatalf("empty admin thread: %+v", th)
	}

	// The composer uploads photos first as PRIVATE photos (shared=false); no system entry.
	upload := func(c *client, path string, fields map[string]string) photoJSON {
		t.Helper()
		var p photoJSON
		r := uploadPhoto(c, path, "image/jpeg", jpeg, fields)
		if r.StatusCode != 201 {
			t.Fatalf("upload %s: %d", path, r.StatusCode)
		}
		decode(t, r, &p)
		return p
	}
	sent := upload(admin, adminPhotos, map[string]string{"shared": "false", "caption": "Chafe"})
	private := upload(admin, adminPhotos, map[string]string{"shared": "false", "caption": "Internal note"})
	otherPhoto := upload(admin, "/api/v1/admin/vessels/"+other+"/photos", map[string]string{"shared": "false"})

	// Refusals before the send: empty, too long, another vessel's photo, the owner's photo.
	if _, f := postRefusal(t, admin, adminMsgs, obj("body", "  "), 400); f != "body" {
		t.Fatalf("empty: %q", f)
	}
	if _, f := postRefusal(t, admin, adminMsgs, obj("body", strings.Repeat("x", 5001)), 400); f != "body" {
		t.Fatalf("too long: %q", f)
	}
	if _, f := postRefusal(t, admin, adminMsgs, obj("body", "x", "photoIds", []string{otherPhoto.Id}), 400); f != "photoIds" {
		t.Fatalf("another vessel's photo: %q", f)
	}

	// 1. The harbormaster sends text + 1 photo and asks for a reply → the photo is shared.
	var m1 convMsgJSON
	r := admin.post(adminMsgs, obj("body", "Your pennant is chafed.\n\nCan you replace it?", "photoIds", []string{sent.Id}, "asksReply", true))
	if r.StatusCode != 201 {
		t.Fatalf("send: %d", r.StatusCode)
	}
	decode(t, r, &m1)
	if m1.AuthorRole != "staff" || m1.AuthorName != "Boss Admin" || !m1.AsksReply || len(m1.Photos) != 1 || m1.Photos[0].Id != sent.Id || !m1.Photos[0].SharedWithOwner {
		t.Fatalf("sent message: %+v", m1)
	}
	var adminList []photoJSON
	decode(t, admin.get(adminPhotos), &adminList)
	for _, p := range adminList {
		if p.Id == sent.Id && !p.SharedWithOwner {
			t.Fatal("the sent photo must now be shared")
		}
		if p.Id == private.Id && p.SharedWithOwner {
			t.Fatal("the unsent photo must stay private")
		}
	}
	var audit int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM admin_audit_log WHERE action='vessel.message.send' AND target_user_id=$1
		AND detail->>'vesselName'='Sea Breeze' AND (detail->>'asksReply')::bool`, ownerMember).Scan(&audit); err != nil || audit != 1 {
		t.Fatalf("audit: %d %v", audit, err)
	}

	// 2. The owner's email: tracked, the photo inline as a CID attachment the HTML refers to.
	mails := e.mail.to(ownerEmail)
	var got bool
	for _, m := range mails {
		if m.Subject != "Provincetown harbormaster asked about Sea Breeze" {
			continue
		}
		got = true
		if !m.Track || len(m.Inline) != 1 || m.Inline[0].ContentID != "p1" || m.Inline[0].ContentType != "image/jpeg" || len(m.Inline[0].Data) == 0 {
			t.Fatalf("inline: track=%v %+v", m.Track, m.Inline)
		}
		if !strings.Contains(m.HTMLBody, `src="cid:p1"`) || !strings.Contains(m.HTMLBody, "Can you replace it?") ||
			!strings.Contains(m.HTMLBody, "http://harbor.app/ptown/account/vessels/"+boat) || !strings.Contains(m.HTMLBody, "View and reply") {
			t.Fatalf("html: %s", m.HTMLBody)
		}
		if !strings.Contains(m.TextBody, "(1 photo attached)") {
			t.Fatalf("text: %s", m.TextBody)
		}
	}
	if !got {
		t.Fatalf("no owner email: %+v", mails)
	}
	var recorded int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM email_messages WHERE kind='vessel_message' AND recipient_user_id=$1`, ownerMember).Scan(&recorded); err != nil || recorded != 1 {
		t.Fatalf("recorded: %d %v", recorded, err)
	}

	// 3. The owner's bell item and the unread conversation that needs a reply.
	ownerHref := "/account/vessels/" + boat
	var bell bellJSON
	decode(t, owner.get("/api/v1/me/action-items"), &bell)
	if title, ok := bell.find("vessel_message", ownerHref); !ok || title != "The harbormaster asked about Sea Breeze (1 photo)" {
		t.Fatalf("owner bell: %+v", bell)
	}
	var inbox inboxPageJSON
	decode(t, owner.get("/api/v1/me/inbox"), &inbox)
	if len(inbox.Items) != 1 {
		t.Fatalf("owner inbox: %+v", inbox)
	}
	c := inbox.Items[0]
	if c.Kind != "vessel" || c.Id != boat || c.Title != "Sea Breeze" || !c.Unread || !c.NeedsReply || c.Link != ownerHref ||
		c.LastFromRole != "staff" || c.LastFromName != "Boss Admin" || !strings.HasPrefix(c.LastSnippet, "Your pennant is chafed.") || c.CounterpartName != nil {
		t.Fatalf("owner conversation: %+v", c)
	}
	var count struct {
		Unread int   `json:"unread"`
		Capped *bool `json:"capped"`
	}
	decode(t, owner.get("/api/v1/me/inbox/count"), &count)
	if count.Unread != 1 || count.Capped == nil || *count.Capped {
		t.Fatalf("owner count: %d capped %v", count.Unread, count.Capped)
	}

	// 4. The owner reads the thread: unread clears, the question stays under the bell.
	decode(t, owner.get(ownerMsgs), &th)
	if th.Id == nil || !th.AwaitingOwner || len(th.Messages) != 1 || !th.Messages[0].Unread || len(th.Messages[0].Photos) != 1 || !th.CanSend {
		t.Fatalf("owner thread: %+v", th)
	}
	// The owner reads the staff display name and no staff user id; staff see the id.
	if th.Messages[0].AuthorName != "Boss Admin" || th.Messages[0].AuthorUserId != nil {
		t.Fatalf("owner-facing staff message: %+v", th.Messages[0])
	}
	var staffTh convThreadJSON
	decode(t, admin.get(adminMsgs), &staffTh)
	if len(staffTh.Messages) != 1 || staffTh.Messages[0].AuthorUserId == nil {
		t.Fatalf("staff read the author id: %+v", staffTh.Messages)
	}
	if r := owner.post(ownerMsgs+"/read", nil); r.StatusCode != 204 {
		t.Fatalf("read: %d", r.StatusCode)
	}
	decode(t, owner.get("/api/v1/me/inbox"), &inbox)
	if inbox.Items[0].Unread || !inbox.Items[0].NeedsReply {
		t.Fatalf("after read: %+v", inbox.Items[0])
	}
	decode(t, owner.get("/api/v1/me/inbox/count"), &count)
	if count.Unread != 0 {
		t.Fatalf("count after read: %d", count.Unread)
	}
	bell = bellJSON{}
	decode(t, owner.get("/api/v1/me/action-items"), &bell)
	if _, ok := bell.find("vessel_message", ownerHref); !ok {
		t.Fatalf("an awaited reply stays under the bell after the read: %+v", bell)
	}

	// 5. The owner cannot send a private harbormaster photo; then replies with their own photo.
	if _, f := postRefusal(t, owner, ownerMsgs, obj("body", "x", "photoIds", []string{private.Id}), 400); f != "photoIds" {
		t.Fatalf("owner sends a private photo: %q", f)
	}
	mine := upload(owner, "/api/v1/vessels/"+boat+"/photos", nil)
	var reply convMsgJSON
	r = owner.post(ownerMsgs, obj("body", "Replaced it this morning.", "photoIds", []string{mine.Id}))
	if r.StatusCode != 201 {
		t.Fatalf("reply: %d", r.StatusCode)
	}
	decode(t, r, &reply)
	if reply.AuthorRole != "owner" || reply.AuthorName != "Test Applicant" || len(reply.Photos) != 1 {
		t.Fatalf("reply: %+v", reply)
	}
	bell = bellJSON{}
	decode(t, owner.get("/api/v1/me/action-items"), &bell)
	if _, ok := bell.find("vessel_message", ownerHref); ok {
		t.Fatalf("the reply clears the owner's item: %+v", bell)
	}

	// 6. Staff are told: the admin bell, the feed, the admin inbox, an email to the admins.
	adminHref := "/admin/vessels/" + boat
	bell = bellJSON{}
	decode(t, admin.get("/api/v1/admin/action-items"), &bell)
	if title, ok := bell.find("vessel_message", adminHref); !ok || title != "New message from Test Applicant" {
		t.Fatalf("admin bell: %+v", bell)
	}
	var feedRows int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE kind='vessel.message_from_owner' AND vessel_id=$1 AND link=$2`, boat, adminHref).Scan(&feedRows); err != nil || feedRows != 1 {
		t.Fatalf("feed: %d %v", feedRows, err)
	}
	decode(t, admin.get("/api/v1/admin/inbox"), &inbox)
	var ac *conversationJSON
	for i := range inbox.Items {
		if inbox.Items[i].Kind == "vessel" && inbox.Items[i].Id == boat {
			ac = &inbox.Items[i]
		}
	}
	if ac == nil || !ac.Unread || !ac.NeedsReply || ac.Link != adminHref || ac.CounterpartName == nil || *ac.CounterpartName != "Test Applicant" ||
		ac.CounterpartUserId == nil || *ac.CounterpartUserId != ownerMember || ac.LastFromRole != "resident" || ac.LastSnippet != "Replaced it this morning." {
		t.Fatalf("admin inbox: %+v", inbox)
	}
	var adminMail bool
	for _, m := range e.mail.to(e.adminEmail) {
		if m.Subject == "Test Applicant replied about Sea Breeze" {
			adminMail = strings.Contains(m.HTMLBody, "http://harbor.app/ptown"+adminHref) && strings.Contains(m.HTMLBody, "View and reply")
		}
	}
	if !adminMail {
		t.Fatal("no admin reply email with the admin link")
	}
	if r := admin.post(adminMsgs+"/read", nil); r.StatusCode != 204 {
		t.Fatalf("admin read: %d", r.StatusCode)
	}
	bell = bellJSON{}
	decode(t, admin.get("/api/v1/admin/action-items"), &bell)
	if _, ok := bell.find("vessel_message", adminHref); ok {
		t.Fatalf("the admin read clears the admin item: %+v", bell)
	}

	// 7. The timelines: the owner never sees the private photo; the admin does, marked.
	type entryJSON struct {
		Kind    string       `json:"kind"`
		Message *convMsgJSON `json:"message"`
		Photos  []photoJSON  `json:"photos"`
		Title   *string      `json:"title"`
		Link    *string      `json:"link"`
	}
	photoIDs := func(es []entryJSON) map[string]bool {
		out := map[string]bool{}
		for _, en := range es {
			for _, p := range en.Photos {
				out[p.Id] = true
			}
			if en.Message != nil {
				for _, p := range en.Message.Photos {
					out[p.Id] = true
				}
			}
		}
		return out
	}
	var ownerTL, adminTL []entryJSON
	decode(t, owner.get("/api/v1/vessels/"+boat+"/timeline"), &ownerTL)
	decode(t, admin.get("/api/v1/admin/vessels/"+boat+"/timeline"), &adminTL)
	if ids := photoIDs(ownerTL); ids[private.Id] || !ids[sent.Id] || !ids[mine.Id] {
		t.Fatalf("owner timeline photos: %v", ids)
	}
	if ids := photoIDs(adminTL); !ids[private.Id] || !ids[sent.Id] || !ids[mine.Id] {
		t.Fatalf("admin timeline photos: %v", ids)
	}
	var applied, messages int
	for _, en := range ownerTL {
		switch en.Kind {
		case "application":
			applied++
			if en.Link == nil || !strings.HasPrefix(*en.Link, "/permits/") {
				t.Fatalf("owner record link: %+v", en)
			}
		case "message":
			messages++
		}
	}
	if applied != 1 || messages != 2 {
		t.Fatalf("owner timeline: applied=%d messages=%d %+v", applied, messages, ownerTL)
	}

	// 8. A second municipality sees no thread (owner and admin).
	var gtid string
	if err := e.superPool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('glou','Gloucester') RETURNING id::text`).Scan(&gtid); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `INSERT INTO users (tenant_id,identity_id,email,role,status)
		SELECT $1, identity_id, email, 'admin', 'active' FROM users WHERE id=$2`, gtid, e.ownerID); err != nil {
		t.Fatal(err)
	}
	var glouOwner, glouType string
	if err := e.superPool.QueryRow(ctx, `INSERT INTO users (tenant_id,identity_id,email,role,status)
		SELECT $1, identity_id, email, 'user', 'active' FROM users WHERE id=$2 RETURNING id::text`, gtid, ownerMember).Scan(&glouOwner); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `WITH g AS (INSERT INTO gl_codes (tenant_id, code) VALUES ($1,'5000') RETURNING id)
		INSERT INTO permit_types (tenant_id,name,slug,description,price_cents,gl_code_id,active,billing_period,spatial_mode)
		SELECT $1,'Gloucester permit','glou-permit','',0,g.id,'t','annual','none' FROM g RETURNING id::text`, gtid).Scan(&glouType); err != nil {
		t.Fatal(err)
	}
	link(gtid, glouOwner, glouType, boat)
	glouAdmin := e.client(t, glou)
	glouAdmin.ensureCSRF()
	if r := glouAdmin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("gloucester admin login: %d", r.StatusCode)
	}
	glouOwnerC := e.client(t, glou)
	glouOwnerC.ensureCSRF()
	if r := glouOwnerC.post("/api/v1/auth/login", obj("email", ownerEmail, "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatalf("gloucester owner login: %d", r.StatusCode)
	}
	th = convThreadJSON{}
	decode(t, glouAdmin.get(adminMsgs), &th)
	if th.Id != nil || len(th.Messages) != 0 {
		t.Fatalf("gloucester admin thread: %+v", th)
	}
	th = convThreadJSON{}
	decode(t, glouOwnerC.get(ownerMsgs), &th)
	if th.Id != nil || len(th.Messages) != 0 {
		t.Fatalf("gloucester owner thread: %+v", th)
	}
	decode(t, glouAdmin.get("/api/v1/admin/inbox"), &inbox)
	if len(inbox.Items) != 0 {
		t.Fatalf("gloucester admin inbox: %+v", inbox)
	}
	decode(t, glouOwnerC.get("/api/v1/me/inbox"), &inbox)
	if len(inbox.Items) != 0 {
		t.Fatalf("gloucester owner inbox: %+v", inbox)
	}

	// 9. A vessel whose owner has no record here: a staff send creates it; a blocked record → 409.
	const strangerEmail = "stranger@glou.test"
	stranger := e.client(t, glou)
	stranger.ensureCSRF()
	if r := stranger.post("/api/v1/auth/register", obj("email", strangerEmail, "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatalf("register stranger: %d", r.StatusCode)
	}
	// Gloucester has no seeded vessel types here: the vessel is made with ptown's type.
	giveRecord(t, e.superPool, uuid.MustParse(gtid), strangerEmail)
	var strangerBoat string
	if err := e.superPool.QueryRow(ctx, `INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		SELECT identity_id, $2, $3, 'Kayak', 'kayak', 'Far Away', 12 FROM users WHERE email=$1 AND tenant_id=$2 RETURNING id::text`,
		strangerEmail, gtid, typeID).Scan(&strangerBoat); err != nil {
		t.Fatal(err)
	}
	link(e.tenantID.String(), e.ownerID.String(), mooringType, strangerBoat)
	th = convThreadJSON{}
	decode(t, admin.get("/api/v1/admin/vessels/"+strangerBoat+"/messages"), &th)
	if !th.CanSend {
		t.Fatalf("owner without a record can be written to: %+v", th)
	}
	if r := admin.post("/api/v1/admin/vessels/"+strangerBoat+"/messages", obj("body", "Hello")); r.StatusCode >= 300 {
		t.Fatalf("staff send creates the record: %d", r.StatusCode)
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE users SET status='deactivated' WHERE email=$1 AND tenant_id=$2`, strangerEmail, e.tenantID); err != nil {
		t.Fatal(err)
	}
	msg, _ := postRefusal(t, admin, "/api/v1/admin/vessels/"+strangerBoat+"/messages", obj("body", "Hello again"), 409)
	if msg != "The owner of this vessel is blocked in this town." || strings.Contains(strings.ToLower(msg), "member") {
		t.Fatalf("blocked owner: %q", msg)
	}

	// 10. The owner removes the vessel: 404 for the owner, 409 for the admin, kept for staff.
	if r := owner.del("/api/v1/vessels/" + boat); r.StatusCode != 204 {
		t.Fatalf("remove: %d", r.StatusCode)
	}
	for _, path := range []string{ownerMsgs, "/api/v1/vessels/" + boat + "/timeline"} {
		if r := owner.get(path); r.StatusCode != 404 {
			t.Fatalf("GET %s after remove: %d", path, r.StatusCode)
		}
	}
	if r := owner.post(ownerMsgs, obj("body", "x")); r.StatusCode != 404 {
		t.Fatalf("reply after remove: %d", r.StatusCode)
	}
	if msg, _ := postRefusal(t, admin, adminMsgs, obj("body", "Still there?"), 409); msg != "The owner removed this vessel." {
		t.Fatalf("removed: %q", msg)
	}
	th = convThreadJSON{}
	decode(t, admin.get(adminMsgs), &th)
	if th.CanSend || len(th.Messages) != 2 {
		t.Fatalf("admin thread after remove: %+v", th)
	}
	decode(t, owner.get("/api/v1/me/inbox"), &inbox)
	for _, it := range inbox.Items {
		if it.Kind == "vessel" && it.Id == boat {
			t.Fatalf("a removed vessel leaves the owner's inbox: %+v", it)
		}
	}

	// 11. Guards: a resident on the admin routes → 403; anonymous → 401; the apex → 404.
	if r := owner.get(adminMsgs); r.StatusCode != 403 {
		t.Fatalf("resident on admin route: %d", r.StatusCode)
	}
	if r := owner.get("/api/v1/admin/inbox"); r.StatusCode != 403 {
		t.Fatalf("resident on admin inbox: %d", r.StatusCode)
	}
	anon := e.client(t, ptown)
	if r := anon.get("/api/v1/me/inbox"); r.StatusCode != 401 {
		t.Fatalf("anonymous inbox: %d", r.StatusCode)
	}
	if r := e.client(t, "").get("/api/v1/me/inbox"); r.StatusCode != 404 {
		t.Fatalf("apex inbox: %d", r.StatusCode)
	}

	// 12. More than 10 photos (12) on a vessel message via drafts, and 51 rejected.
	boat2 := newVessel(owner, "Dozen Knot")
	link(e.tenantID.String(), ownerMember, mooringType, boat2)
	staffDrafts := make([]string, 12)
	for i := range staffDrafts {
		staffDrafts[i] = uuid.NewString()
		if r := putPhotoDraft(admin, "/api/v1/admin/vessels/"+boat2+"/photo-drafts/"+staffDrafts[i], "image/jpeg", jpeg, true); r.StatusCode != 201 {
			t.Fatalf("stage staff draft %d: %d", i, r.StatusCode)
		}
	}
	var mDozen convMsgJSON
	r = admin.post("/api/v1/admin/vessels/"+boat2+"/messages", obj("body", "Twelve inspection photos", "photoDraftIds", staffDrafts))
	if r.StatusCode != 201 {
		t.Fatalf("staff 12-photo message: %d", r.StatusCode)
	}
	decode(t, r, &mDozen)
	if len(mDozen.Photos) != 12 {
		t.Fatalf("staff message photos = %d, want 12", len(mDozen.Photos))
	}
	var foundDozenMail bool
	for _, m := range e.mail.to(ownerEmail) {
		if m.Subject == "Provincetown harbormaster: a message about Dozen Knot" {
			foundDozenMail = true
			if len(m.Inline) != 5 || !strings.Contains(m.HTMLBody, "There are 7 more photos on your vessel page.") {
				t.Fatalf("dozen mail inline=%d html=%s", len(m.Inline), m.HTMLBody)
			}
		}
	}
	if !foundDozenMail {
		t.Fatal("missing 12-photo message email")
	}
	ownerDrafts := make([]string, 12)
	for i := range ownerDrafts {
		ownerDrafts[i] = uuid.NewString()
		if r := putPhotoDraft(owner, "/api/v1/vessels/"+boat2+"/photo-drafts/"+ownerDrafts[i], "image/jpeg", jpeg, true); r.StatusCode != 201 {
			t.Fatalf("stage owner draft %d: %d", i, r.StatusCode)
		}
	}
	r = owner.post("/api/v1/vessels/"+boat2+"/messages", obj("body", "Twelve owner reply photos", "photoDraftIds", ownerDrafts))
	if r.StatusCode != 201 {
		t.Fatalf("owner 12-photo reply: %d", r.StatusCode)
	}
	decode(t, r, &mDozen)
	if len(mDozen.Photos) != 12 {
		t.Fatalf("owner reply photos = %d, want 12", len(mDozen.Photos))
	}
	tooMany := make([]string, 51)
	for i := range tooMany {
		tooMany[i] = uuid.NewString()
	}
	if msg, f := postRefusal(t, admin, "/api/v1/admin/vessels/"+boat2+"/messages", obj("body", "Too many", "photoDraftIds", tooMany), 400); f != "photoIds" || msg != "Send at most 50 photos in one message." {
		t.Fatalf("51 msg photos: %q %q", msg, f)
	}
}
