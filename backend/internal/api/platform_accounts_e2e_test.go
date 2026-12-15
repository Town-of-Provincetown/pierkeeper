package api_test

import (
	"context"
	"strings"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

// TestPlatformAccountsE2E (#315): a super user lists every account and helps a person who cannot
// sign in. The actions: a password email, a password typed two times, unlock, sign out
// everywhere. Each action writes a platform audit row with no password in it.
func TestPlatformAccountsE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	hash, err := auth.Hash("superadminpw12")
	if err != nil {
		t.Fatal(err)
	}
	var opsID, guestID, phoneID string
	if err := e.superPool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (password_hash,display_name,is_platform_admin,status)
		VALUES ($1,'Olive Ops',true,'active') RETURNING id), e AS (INSERT INTO identity_emails (identity_id,email,is_primary,verified_at) SELECT id,'ops@harbor.app',true,now() FROM i) SELECT id::text FROM i`, hash).Scan(&opsID); err != nil {
		t.Fatal(err)
	}
	// A guest account with no password and an email that is not verified, and a phone-only account.
	if err := e.superPool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (display_name) VALUES ('Gus Guest') RETURNING id), e AS (INSERT INTO identity_emails (identity_id,email,is_primary) SELECT id,'guest@x.test',true FROM i) SELECT id::text FROM i`).Scan(&guestID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `INSERT INTO identities (phone,display_name) VALUES ('+15085550199','Pat Phone') RETURNING id::text`).Scan(&phoneID); err != nil {
		t.Fatal(err)
	}

	type person struct {
		Id, Email, Name        string
		SuperUser, HasPassword bool
		EmailVerified, Locked  bool
		LockedUntil            *string
		Municipalities         []struct{ Slug, Name string }
	}
	type page struct {
		Accounts              []person
		Total, Page, PageSize int
	}

	// A municipal admin is refused every account route.
	boss := e.anon(t, "ptown")
	if r := boss.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	var bossID string
	if err := e.superPool.QueryRow(ctx, `SELECT identity_id::text FROM identity_emails WHERE email = $1`, e.adminEmail).Scan(&bossID); err != nil {
		t.Fatal(err)
	}
	for _, r := range []struct{ method, path string }{
		{"GET", "/api/v1/admin/platform/people"},
		{"POST", "/api/v1/admin/platform/people/" + guestID + "/password-email"},
		{"PUT", "/api/v1/admin/platform/people/" + guestID + "/password"},
		{"POST", "/api/v1/admin/platform/people/" + guestID + "/unlock"},
		{"POST", "/api/v1/admin/platform/people/" + guestID + "/sign-out"},
	} {
		var code int
		switch r.method {
		case "GET":
			code = boss.get(r.path).StatusCode
		case "PUT":
			code = boss.put(r.path, obj("password", "anotherpass12", "confirmPassword", "anotherpass12")).StatusCode
		default:
			code = boss.post(r.path, obj()).StatusCode
		}
		if code != 403 {
			t.Fatalf("municipal admin %s %s: %d, want 403", r.method, r.path, code)
		}
	}

	ops := e.anon(t, "")
	if r := ops.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("super user login: %d", r.StatusCode)
	}

	// The list holds every account, with the municipalities and the state of each.
	var all page
	decode(t, ops.get("/api/v1/admin/platform/people"), &all)
	if all.Total < 4 || all.Page != 1 || all.PageSize != 50 {
		t.Fatalf("every account: %+v", all)
	}
	byID := map[string]person{}
	for _, p := range all.Accounts {
		byID[p.Id] = p
	}
	if b := byID[bossID]; len(b.Municipalities) != 1 || b.Municipalities[0].Slug != "ptown" || !b.HasPassword {
		t.Fatalf("the admin's municipalities: %+v", b)
	}
	if g := byID[guestID]; g.HasPassword || g.EmailVerified || g.Locked {
		t.Fatalf("the guest: %+v", g)
	}
	filter := func(f string) page {
		t.Helper()
		var out page
		decode(t, ops.get("/api/v1/admin/platform/people?filter="+f), &out)
		return out
	}
	if p := filter("no_password"); p.Total != 2 {
		t.Fatalf("no password: %+v", p)
	}
	if p := filter("unverified"); p.Total != 1 || p.Accounts[0].Id != guestID {
		t.Fatalf("unverified: %+v", p)
	}
	if p := filter("super_users"); p.Total != 1 || p.Accounts[0].Id != opsID {
		t.Fatalf("super users: %+v", p)
	}
	if r := ops.get("/api/v1/admin/platform/people?filter=nobody"); r.StatusCode != 400 {
		t.Fatalf("an unknown filter: %d, want 400", r.StatusCode)
	}
	if r := ops.get("/api/v1/admin/platform/people?page=0"); r.StatusCode != 400 {
		t.Fatalf("page 0: %d, want 400", r.StatusCode)
	}

	audits := func(action string) []string {
		t.Helper()
		rows, err := e.superPool.Query(ctx, `SELECT detail::text FROM platform_audit_log WHERE action = $1 ORDER BY created_at`, action)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var d string
			if err := rows.Scan(&d); err != nil {
				t.Fatal(err)
			}
			out = append(out, d)
		}
		return out
	}

	// A password email: the guest with no password gets the normal set-password email.
	if r := ops.post("/api/v1/admin/platform/people/"+guestID+"/password-email", obj()); r.StatusCode != 200 {
		t.Fatalf("password email: %d", r.StatusCode)
	}
	// The auth service of this test server logs its emails, so the test reads the token that the
	// normal set-password email carries.
	var tokens int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM identity_auth_tokens WHERE identity_id = $1 AND kind = 'set_password'`, guestID).Scan(&tokens); err != nil || tokens != 1 {
		t.Fatalf("set-password token: %d %v", tokens, err)
	}
	if a := audits("platform.account.password_email"); len(a) != 1 || !strings.Contains(a[0], guestID) {
		t.Fatalf("audit of the password email: %v", a)
	}
	// An account with no email cannot get one.
	var refusal struct{ Message, Field string }
	r := ops.post("/api/v1/admin/platform/people/"+phoneID+"/password-email", obj())
	if r.StatusCode != 409 {
		t.Fatalf("no email: %d, want 409", r.StatusCode)
	}
	decode(t, r, &refusal)
	if !strings.Contains(refusal.Message, "no email") {
		t.Fatalf("no email message: %q", refusal.Message)
	}

	// Set a password: the two entries must be the same, with at least 10 characters.
	setPW := func(id, pw, confirm string) (int, string, string) {
		t.Helper()
		r := ops.put("/api/v1/admin/platform/people/"+id+"/password", obj("password", pw, "confirmPassword", confirm))
		if r.StatusCode == 200 {
			return 200, "", ""
		}
		var bad struct{ Message, Field string }
		decode(t, r, &bad)
		return r.StatusCode, bad.Field, bad.Message
	}
	if code, field, _ := setPW(bossID, "newpassword12", "newpassword13"); code != 400 || field != "confirmPassword" {
		t.Fatalf("different entries: %d %q", code, field)
	}
	if code, field, _ := setPW(bossID, "short", "short"); code != 400 || field != "password" {
		t.Fatalf("short password: %d %q", code, field)
	}
	if mail := e.mail.to(e.adminEmail); len(mail) != 0 {
		t.Fatalf("a refused change sent mail: %+v", mail)
	}
	// The admin's session ends, the new password works, and the admin gets a notice without it.
	if code, _, msg := setPW(bossID, "newpassword12", "newpassword12"); code != 200 {
		t.Fatalf("set the admin's password: %d %s", code, msg)
	}
	if r := boss.get("/api/v1/admin/users"); r.StatusCode != 401 {
		t.Fatalf("the admin's session did not end: %d", r.StatusCode)
	}
	mail := e.mail.to(e.adminEmail)
	if len(mail) != 1 || mail[0].Subject != "Your PierKeeper password changed" || strings.Contains(mail[0].TextBody, "newpassword12") {
		t.Fatalf("password changed notice: %+v", mail)
	}
	if !strings.Contains(mail[0].TextBody, "If you did not expect this change, reset your password now") || strings.Contains(mail[0].TextBody, "contact PierKeeper") {
		t.Fatalf("the notice tells the person what to do: %s", mail[0].TextBody)
	}
	again := e.anon(t, "ptown")
	if r := again.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", "newpassword12")); r.StatusCode != 200 {
		t.Fatalf("sign in with the new password: %d", r.StatusCode)
	}
	for _, d := range audits("platform.account.password_set") {
		if strings.Contains(d, "newpassword12") {
			t.Fatalf("the audit row holds the password: %s", d)
		}
	}
	if a := audits("platform.account.password_set"); len(a) != 1 {
		t.Fatalf("audit of the password: %v", a)
	}

	// A super user sets their own password and keeps this session.
	if code, _, msg := setPW(opsID, "opsnewpass123", "opsnewpass123"); code != 200 {
		t.Fatalf("own password: %d %s", code, msg)
	}
	if r := ops.get("/api/v1/admin/platform/people?filter=super_users"); r.StatusCode != 200 {
		t.Fatalf("the super user's session ended after their own change: %d", r.StatusCode)
	}

	// Unlock: refused when the account is not locked; clears the lock when it is.
	if r := ops.post("/api/v1/admin/platform/people/"+bossID+"/unlock", obj()); r.StatusCode != 409 {
		t.Fatalf("unlock an open account: %d, want 409", r.StatusCode)
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE identities SET failed_login_attempts = 5, login_locked_until = now() + interval '15 minutes' WHERE id = $1`, bossID); err != nil {
		t.Fatal(err)
	}
	if p := filter("locked"); p.Total != 1 || p.Accounts[0].Id != bossID || !p.Accounts[0].Locked || p.Accounts[0].LockedUntil == nil {
		t.Fatalf("locked: %+v", p)
	}
	var unlocked person
	decode(t, ops.post("/api/v1/admin/platform/people/"+bossID+"/unlock", obj()), &unlocked)
	if unlocked.Locked {
		t.Fatalf("unlock: %+v", unlocked)
	}
	if r := e.anon(t, "ptown").post("/api/v1/auth/login", obj("email", e.adminEmail, "password", "newpassword12")); r.StatusCode != 200 {
		t.Fatalf("sign in after unlock: %d", r.StatusCode)
	}
	if a := audits("platform.account.unlock"); len(a) != 1 {
		t.Fatalf("audit of the unlock: %v", a)
	}

	// Sign out everywhere ends the admin's session.
	if r := ops.post("/api/v1/admin/platform/people/"+bossID+"/sign-out", obj()); r.StatusCode != 200 {
		t.Fatalf("sign out: %d", r.StatusCode)
	}
	if r := again.get("/api/v1/admin/users"); r.StatusCode != 401 {
		t.Fatalf("the admin is still signed in after sign out everywhere: %d", r.StatusCode)
	}
	if a := audits("platform.account.sign_out"); len(a) != 1 {
		t.Fatalf("audit of the sign out: %v", a)
	}

	// A blocked account gets no password email and no new password.
	if r := ops.put("/api/v1/admin/platform/people/"+guestID+"/status", obj("status", "deactivated")); r.StatusCode != 200 {
		t.Fatalf("block the guest: %d", r.StatusCode)
	}
	if r := ops.post("/api/v1/admin/platform/people/"+guestID+"/password-email", obj()); r.StatusCode != 409 {
		t.Fatalf("password email to a blocked account: %d, want 409", r.StatusCode)
	}
	if code, _, _ := setPW(guestID, "guestpass123", "guestpass123"); code != 409 {
		t.Fatalf("password of a blocked account: %d, want 409", code)
	}
	if r := ops.post("/api/v1/admin/platform/people/00000000-0000-0000-0000-000000000001/unlock", obj()); r.StatusCode != 404 {
		t.Fatalf("an unknown account: %d, want 404", r.StatusCode)
	}
}
