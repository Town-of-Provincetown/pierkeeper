package api_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestInvitePersonE2E verifies POST /api/v1/admin/users/{id}/invite and AdminUser.canInvite
// end-to-end against PostGIS: auth guards, tenant/organization isolation, eligibility rules,
// cross-town unclaimed allowance, 15-minute cooldown, concurrency, token non-exposure,
// Track: false, role immutability, admin_audit_log, and Logbook activity_feed.
func TestInvitePersonE2E(t *testing.T) {
	e := setupAPI(t)
	ctx := context.Background()
	root := e.superAdmin(t)

	// Seed and sign in a town admin in ptown.
	if r := root.post("/api/v1/admin/users", obj("email", "admin@ptown.test", "tenantSlug", "ptown")); r.StatusCode != 200 {
		t.Fatalf("seed admin: %d", r.StatusCode)
	}
	tok := e.mailer.token()
	admin := e.client(t, "ptown")
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/set-password", obj("token", tok, "password", "adminpw12345")); r.StatusCode != 204 {
		t.Fatalf("claim admin: %d", r.StatusCode)
	}
	if r := admin.post("/api/v1/auth/login", obj("email", "admin@ptown.test", "password", "adminpw12345")); r.StatusCode != 200 {
		t.Fatalf("login admin: %d", r.StatusCode)
	}

	pool, err := pgxpool.New(ctx, e.superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	type adminUserResp struct {
		ID                  string  `json:"id"`
		Email               string  `json:"email"`
		Role                string  `json:"role"`
		Status              string  `json:"status"`
		CanInvite           bool    `json:"canInvite"`
		InviteBlockedReason string  `json:"inviteBlockedReason"`
		InviteCooldownUntil *string `json:"inviteCooldownUntil"`
		ContactLockedReason string  `json:"contactLockedReason"`
	}
	type createdPersonResp struct {
		Person          adminUserResp `json:"person"`
		ExistingAccount bool          `json:"existingAccount"`
	}
	type inviteResp struct {
		Sent          bool   `json:"sent"`
		CooldownUntil string `json:"cooldownUntil"`
	}
	type errResp struct {
		Message       string `json:"message"`
		Field         string `json:"field"`
		CooldownUntil string `json:"cooldownUntil"`
	}

	// 1. Create an unclaimed person with an email (no link sent at creation).
	var created createdPersonResp
	r := admin.post("/api/v1/admin/people", obj("displayName", "Maria Costa", "email", "maria@ptown.test"))
	if r.StatusCode != 200 {
		t.Fatalf("create person: %d", r.StatusCode)
	}
	decode(t, r, &created)
	mariaID := created.Person.ID
	if !created.Person.CanInvite || created.Person.InviteBlockedReason != "" {
		t.Fatalf("CreatePerson should return canInvite=true: %+v", created.Person)
	}

	// GET /admin/users/{id} and GET /admin/users both report canInvite=true for Maria.
	var got adminUserResp
	decode(t, admin.get("/api/v1/admin/users/"+mariaID), &got)
	if !got.CanInvite || got.InviteBlockedReason != "" {
		t.Fatalf("GET /admin/users/{id}: want canInvite=true, got %+v", got)
	}
	var list []adminUserResp
	decode(t, admin.get("/api/v1/admin/users"), &list)
	foundInList := false
	for _, u := range list {
		if u.ID == mariaID {
			foundInList = true
			if !u.CanInvite {
				t.Fatalf("GET /admin/users: Maria should have canInvite=true: %+v", u)
			}
		}
	}
	if !foundInList {
		t.Fatal("Maria not found in GET /admin/users")
	}

	// 2. Auth guards: anonymous gets 401, customer gets 403, apex gets 403.
	anon := e.client(t, "ptown")
	anon.ensureCSRF()
	if c := status(t, anon.post("/api/v1/admin/users/"+mariaID+"/invite", nil)); c != http.StatusUnauthorized {
		t.Fatalf("anonymous invite: want 401, got %d", c)
	}
	cust := e.client(t, "ptown")
	cust.ensureCSRF()
	if c := status(t, cust.post("/api/v1/auth/register", obj("email", "cust@ptown.test", "password", "supersecret12"))); c != 200 && c != 201 {
		t.Fatalf("register customer: %d", c)
	}
	e.giveRecord(t, "cust@ptown.test")
	if c := status(t, cust.post("/api/v1/admin/users/"+mariaID+"/invite", nil)); c != http.StatusForbidden {
		t.Fatalf("customer invite: want 403, got %d", c)
	}
	if c := status(t, root.post("/api/v1/admin/users/"+mariaID+"/invite", nil)); c != http.StatusForbidden {
		t.Fatalf("apex invite: want 403, got %d", c)
	}

	// 3. Unknown UUID, foreign-town user ID, and organization town record ID all return 404.
	if c := status(t, admin.post("/api/v1/admin/users/"+uuid.NewString()+"/invite", nil)); c != http.StatusNotFound {
		t.Fatalf("unknown id: want 404, got %d", c)
	}
	var otherTenantID uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('elsewhere', 'Elsewhere') RETURNING id`).Scan(&otherTenantID); err != nil {
		t.Fatal(err)
	}
	var foreignUserID uuid.UUID
	if err := pool.QueryRow(ctx, `
		WITH i AS (INSERT INTO identities (status, display_name) VALUES ('active', 'Foreign Person') RETURNING id),
		     e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'foreign@elsewhere.test', true FROM i)
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		SELECT $1, id, 'foreign@elsewhere.test', 'user', 'active' FROM i
		RETURNING id`, otherTenantID).Scan(&foreignUserID); err != nil {
		t.Fatal(err)
	}
	if c := status(t, admin.post("/api/v1/admin/users/"+foreignUserID.String()+"/invite", nil)); c != http.StatusNotFound {
		t.Fatalf("foreign town user id: want 404, got %d", c)
	}

	// Insert an organization + organization_town_records row in ptown: its ID must return 404.
	var ptownID uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM tenants WHERE slug='ptown'`).Scan(&ptownID); err != nil {
		t.Fatal(err)
	}
	var orgTownRecordID uuid.UUID
	if err := pool.QueryRow(ctx, `
		WITH o AS (INSERT INTO organizations (legal_name, normalized_name, state, entity_kind, source_kind)
		           VALUES ('Flyers Marine LLC', 'flyers marine llc', 'MA', 'llc', 'staff_entry') RETURNING id)
		INSERT INTO organization_town_records (tenant_id, organization_id, local_display_name, source_kind)
		SELECT $1, id, 'Flyers Marine', 'staff_entry' FROM o
		RETURNING id`, ptownID).Scan(&orgTownRecordID); err != nil {
		t.Fatal(err)
	}
	if c := status(t, admin.post("/api/v1/admin/users/"+orgTownRecordID.String()+"/invite", nil)); c != http.StatusNotFound {
		t.Fatalf("organization town record id: want 404, got %d", c)
	}

	// 4. Eligible invite succeeds (200), never leaks token in response, sets Track: false, keeps role unchanged, audits + feeds.
	before := len(e.mailer.to("maria@ptown.test"))
	resp := admin.post("/api/v1/admin/users/"+mariaID+"/invite", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("eligible invite: want 200, got %d", resp.StatusCode)
	}
	rawBody, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	var inv inviteResp
	if err := json.Unmarshal(rawBody, &inv); err != nil {
		t.Fatalf("decode invite response: %v (%s)", err, string(rawBody))
	}
	if !inv.Sent || inv.CooldownUntil == "" {
		t.Fatalf("invite response: %+v", inv)
	}
	mails := e.mailer.to("maria@ptown.test")
	if len(mails)-before != 1 {
		t.Fatalf("want 1 email sent to Maria, got %d", len(mails)-before)
	}
	sentMail := mails[len(mails)-1]
	if sentMail.Track {
		t.Fatal("invitation email must have Track: false")
	}
	_, tokPart, ok := strings.Cut(sentMail.TextBody, "token=")
	if !ok {
		t.Fatal("sent email missing set-password token link")
	}
	rawToken := strings.Fields(tokPart)[0]
	if strings.Contains(string(rawBody), rawToken) || strings.Contains(string(rawBody), "set-password") {
		t.Fatalf("HTTP response must never expose token or reset URL: %s", string(rawBody))
	}

	// Verify admin_audit_log and Logbook entries and unchanged role.
	var auditCount, feedCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM admin_audit_log WHERE action='member.invited' AND target_user_id=$1`, mariaID).Scan(&auditCount); err != nil || auditCount != 1 {
		t.Fatalf("audit count = %d (%v), want 1", auditCount, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE kind='member.invited' AND subject_user_id=$1`, mariaID).Scan(&feedCount); err != nil || feedCount != 1 {
		t.Fatalf("feed count = %d (%v), want 1", feedCount, err)
	}
	decode(t, admin.get("/api/v1/admin/users/"+mariaID), &got)
	if got.Role != "user" || got.CanInvite || got.InviteBlockedReason != "cooldown" || got.InviteCooldownUntil == nil {
		t.Fatalf("after invite GET /admin/users/{id}: %+v", got)
	}

	// 5. Repeat within 15-minute cooldown returns 429 with cooldownUntil.
	r = admin.post("/api/v1/admin/users/"+mariaID+"/invite", nil)
	if r.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("cooldown repeat: want 429, got %d", r.StatusCode)
	}
	var eb errResp
	decode(t, r, &eb)
	if eb.Field != "invite" || eb.CooldownUntil == "" || !strings.Contains(eb.Message, "15 minutes") {
		t.Fatalf("cooldown body: %+v", eb)
	}

	// 6. Claim account via the emailed set-password token -> canInvite=false (already_claimed) and POST /invite returns 409.
	mariaClient := e.client(t, "ptown")
	mariaClient.ensureCSRF()
	if c := status(t, mariaClient.post("/api/v1/auth/set-password", obj("token", rawToken, "password", "mariaSecret123"))); c != http.StatusNoContent {
		t.Fatalf("maria set-password: want 204, got %d", c)
	}
	decode(t, admin.get("/api/v1/admin/users/"+mariaID), &got)
	if got.CanInvite || got.InviteBlockedReason != "already_claimed" {
		t.Fatalf("claimed GET /admin/users/{id}: %+v", got)
	}
	r = admin.post("/api/v1/admin/users/"+mariaID+"/invite", nil)
	if r.StatusCode != http.StatusConflict {
		t.Fatalf("claimed invite: want 409, got %d", r.StatusCode)
	}
	decode(t, r, &eb)
	if !strings.Contains(eb.Message, "already has a password") {
		t.Fatalf("claimed invite body: %+v", eb)
	}

	// 7. Missing email -> canInvite=false (missing_email), POST /invite returns 400 on field="email".
	var phoneOnly createdPersonResp
	decode(t, admin.post("/api/v1/admin/people", obj("displayName", "Pat Phone", "phone", "508-555-0142")), &phoneOnly)
	if phoneOnly.Person.CanInvite || phoneOnly.Person.InviteBlockedReason != "missing_email" {
		t.Fatalf("phone-only create: %+v", phoneOnly.Person)
	}
	r = admin.post("/api/v1/admin/users/"+phoneOnly.Person.ID+"/invite", nil)
	if r.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing email invite: want 400, got %d", r.StatusCode)
	}
	decode(t, r, &eb)
	if eb.Field != "email" {
		t.Fatalf("missing email body: %+v", eb)
	}
	// Adding email via PUT /contact sends a set-password link and returns cooldown state.
	var afterAddEmail adminUserResp
	decode(t, admin.put("/api/v1/admin/users/"+phoneOnly.Person.ID+"/contact", obj("email", "pat.phone@ptown.test")), &afterAddEmail)
	if afterAddEmail.CanInvite || afterAddEmail.InviteBlockedReason != "cooldown" || afterAddEmail.InviteCooldownUntil == nil {
		t.Fatalf("after PUT /contact add email: %+v", afterAddEmail)
	}

	// 8. Blocked in town -> member_deactivated (409).
	var blockedPerson createdPersonResp
	decode(t, admin.post("/api/v1/admin/people", obj("displayName", "Blocked Boater", "email", "blocked@ptown.test")), &blockedPerson)
	if c := status(t, admin.post("/api/v1/admin/users/"+blockedPerson.Person.ID+"/deactivate", nil)); c != http.StatusNoContent {
		t.Fatalf("deactivate: %d", c)
	}
	decode(t, admin.get("/api/v1/admin/users/"+blockedPerson.Person.ID), &got)
	if got.CanInvite || got.InviteBlockedReason != "member_deactivated" {
		t.Fatalf("blocked GET: %+v", got)
	}
	if c := status(t, admin.post("/api/v1/admin/users/"+blockedPerson.Person.ID+"/invite", nil)); c != http.StatusConflict {
		t.Fatalf("blocked invite: want 409, got %d", c)
	}

	// 9. Identity deactivated -> identity_deactivated (409); login-locked -> login_locked (409).
	var deactIdent createdPersonResp
	decode(t, admin.post("/api/v1/admin/people", obj("displayName", "Deact Global", "email", "deact-global@ptown.test")), &deactIdent)
	if _, err := pool.Exec(ctx, `UPDATE identities SET status='deactivated' WHERE id=(SELECT identity_id FROM users WHERE id=$1)`, deactIdent.Person.ID); err != nil {
		t.Fatal(err)
	}
	decode(t, admin.get("/api/v1/admin/users/"+deactIdent.Person.ID), &got)
	if got.CanInvite || got.InviteBlockedReason != "identity_deactivated" {
		t.Fatalf("deactivated identity GET: %+v", got)
	}
	if c := status(t, admin.post("/api/v1/admin/users/"+deactIdent.Person.ID+"/invite", nil)); c != http.StatusConflict {
		t.Fatalf("deactivated identity invite: want 409, got %d", c)
	}

	var lockedIdent createdPersonResp
	decode(t, admin.post("/api/v1/admin/people", obj("displayName", "Locked Global", "email", "locked-global@ptown.test")), &lockedIdent)
	if _, err := pool.Exec(ctx, `UPDATE identities SET login_locked_until=$2 WHERE id=(SELECT identity_id FROM users WHERE id=$1)`, lockedIdent.Person.ID, time.Now().Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	decode(t, admin.get("/api/v1/admin/users/"+lockedIdent.Person.ID), &got)
	if got.CanInvite || got.InviteBlockedReason != "login_locked" {
		t.Fatalf("locked identity GET: %+v", got)
	}
	if c := status(t, admin.post("/api/v1/admin/users/"+lockedIdent.Person.ID+"/invite", nil)); c != http.StatusConflict {
		t.Fatalf("locked identity invite: want 409, got %d", c)
	}

	// 10. Cross-town unclaimed email IS ALLOWED despite contactLockedReason!
	var crossPerson createdPersonResp
	decode(t, admin.post("/api/v1/admin/people", obj("displayName", "Shared Unclaimed", "email", "shared@x.test")), &crossPerson)
	if _, err := pool.Exec(ctx, `INSERT INTO users (tenant_id, identity_id, email, role, status)
		SELECT $1, identity_id, 'shared@x.test', 'user', 'active' FROM users WHERE id=$2`, otherTenantID, crossPerson.Person.ID); err != nil {
		t.Fatal(err)
	}
	decode(t, admin.get("/api/v1/admin/users/"+crossPerson.Person.ID), &got)
	if got.ContactLockedReason == "" || !got.CanInvite {
		t.Fatalf("cross-town unclaimed must have contactLockedReason set AND canInvite=true: %+v", got)
	}
	if c := status(t, admin.post("/api/v1/admin/users/"+crossPerson.Person.ID+"/invite", nil)); c != http.StatusOK {
		t.Fatalf("cross-town unclaimed invite: want 200, got %d", c)
	}

	// 11. Concurrent duplicate HTTP invites: exactly 1 gets 200, the rest get 429.
	var racePerson createdPersonResp
	decode(t, admin.post("/api/v1/admin/people", obj("displayName", "Concurrent User", "email", "concurrent@ptown.test")), &racePerson)
	const nConcurrent = 6
	start := make(chan struct{})
	var wg sync.WaitGroup
	codes := make([]int, nConcurrent)
	for i := range nConcurrent {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			resp := admin.post("/api/v1/admin/users/"+racePerson.Person.ID+"/invite", nil)
			codes[idx] = resp.StatusCode
			resp.Body.Close()
		}(i)
	}
	close(start)
	wg.Wait()
	ok200, cool429 := 0, 0
	for _, c := range codes {
		switch c {
		case http.StatusOK:
			ok200++
		case http.StatusTooManyRequests:
			cool429++
		default:
			t.Fatalf("unexpected status in concurrent invite burst: %d (all=%v)", c, codes)
		}
	}
	if ok200 != 1 || cool429 != nConcurrent-1 {
		t.Fatalf("concurrent HTTP invite burst: 200=%d 429=%d, want 1 and %d", ok200, cool429, nConcurrent-1)
	}
	if gotMails := len(e.mailer.to("concurrent@ptown.test")); gotMails != 1 {
		t.Fatalf("concurrent HTTP burst sent %d emails, want 1", gotMails)
	}
}
