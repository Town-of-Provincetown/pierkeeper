package api_test

import (
	"context"
	"testing"
)

// TestMemberRoleE2E: an admin changes a member's role from the role catalog. The change
// applies on the member's next request, is audited, and a demoted admin loses their
// permissions. Nobody changes their own role, and the last active admin stays an admin.
func TestMemberRoleE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	ctx := context.Background()

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	memberID := func(email string) string {
		var id string
		e.giveRecord(t, email)
		if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM users WHERE email=$1`, email).Scan(&id); err != nil {
			t.Fatalf("member %s: %v", email, err)
		}
		return id
	}
	roleOf := func(id string) (role string, perms []string) {
		if err := e.superPool.QueryRow(ctx, `SELECT role, permissions FROM users WHERE id=$1`, id).Scan(&role, &perms); err != nil {
			t.Fatal(err)
		}
		return role, perms
	}
	type errBody struct {
		Message string `json:"message"`
		Field   string `json:"field"`
	}

	// --- the catalog: Member then Admin ---
	var roles []struct {
		Key   string `json:"key"`
		Label string `json:"label"`
	}
	decode(t, admin.get("/api/v1/admin/roles"), &roles)
	if len(roles) != 2 || roles[0].Key != "user" || roles[0].Label != "Customer" || roles[1].Key != "admin" || roles[1].Label != "Admin" {
		t.Fatalf("roles: %+v", roles)
	}

	// --- a member cannot open the admin area, or change roles ---
	member := e.client(t, ptown)
	member.ensureCSRF()
	if r := member.post("/api/v1/auth/register", obj("email", "promote@x.test", "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("register: %d", r.StatusCode)
	}
	mID := memberID("promote@x.test")
	if c := member.get("/api/v1/admin/users").StatusCode; c != 403 {
		t.Fatalf("member opens admin users: want 403, got %d", c)
	}
	if c := member.put("/api/v1/admin/users/"+mID+"/role", obj("role", "admin")).StatusCode; c != 403 {
		t.Fatalf("member changes a role: want 403, got %d", c)
	}

	// --- promote: applies on the member's next request (same session) and is audited ---
	var got struct {
		Id   string `json:"id"`
		Role string `json:"role"`
	}
	r := admin.put("/api/v1/admin/users/"+mID+"/role", obj("role", "admin"))
	if r.StatusCode != 200 {
		t.Fatalf("promote: %d", r.StatusCode)
	}
	decode(t, r, &got)
	if got.Id != mID || got.Role != "admin" {
		t.Fatalf("promote result: %+v", got)
	}
	if c := member.get("/api/v1/admin/users").StatusCode; c != 200 {
		t.Fatalf("promoted member opens admin users: want 200, got %d", c)
	}
	var audits int
	if err := e.superPool.QueryRow(ctx,
		`SELECT count(*) FROM admin_audit_log WHERE action='member.role' AND target_user_id=$1 AND detail->>'from'='user' AND detail->>'to'='admin' AND actor_email=$2`,
		mID, e.adminEmail).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("promotion audited: %d %v", audits, err)
	}
	// The same role again changes nothing and writes nothing.
	if c := admin.put("/api/v1/admin/users/"+mID+"/role", obj("role", "admin")).StatusCode; c != 200 {
		t.Fatalf("same role: %d", c)
	}

	// --- refusals: unknown role (400), your own role (409), unknown member (404) ---
	r = admin.put("/api/v1/admin/users/"+mID+"/role", obj("role", "captain"))
	var eb errBody
	if r.StatusCode != 400 {
		t.Fatalf("unknown role: want 400, got %d", r.StatusCode)
	}
	decode(t, r, &eb)
	if eb.Field != "role" || eb.Message == "" {
		t.Fatalf("unknown role body: %+v", eb)
	}
	adminID := memberID(e.adminEmail)
	r = admin.put("/api/v1/admin/users/"+adminID+"/role", obj("role", "user"))
	if r.StatusCode != 409 {
		t.Fatalf("own role: want 409, got %d", r.StatusCode)
	}
	decode(t, r, &eb)
	if eb.Message != "You cannot change your own role. Ask another admin to do it." {
		t.Fatalf("own role message: %q", eb.Message)
	}
	if c := admin.put("/api/v1/admin/users/00000000-0000-0000-0000-000000000000/role", obj("role", "user")).StatusCode; c != 404 {
		t.Fatalf("unknown member: want 404, got %d", c)
	}

	// --- demote: the member loses the admin area and their permissions ---
	if _, err := e.superPool.Exec(ctx, `UPDATE users SET permissions='{messages.send}' WHERE id=$1`, mID); err != nil {
		t.Fatal(err)
	}
	if c := admin.put("/api/v1/admin/users/"+mID+"/role", obj("role", "user")).StatusCode; c != 200 {
		t.Fatalf("demote: %d", c)
	}
	if role, perms := roleOf(mID); role != "user" || len(perms) != 0 {
		t.Fatalf("after demotion: role %q perms %v", role, perms)
	}
	if c := member.get("/api/v1/admin/users").StatusCode; c != 403 {
		t.Fatalf("demoted member opens admin users: want 403, got %d", c)
	}

	// --- the last active admin stays an admin ---
	// Make the promote@ member the ONLY active admin here, and the test admin a platform
	// super user with no admin grant here.
	if c := admin.put("/api/v1/admin/users/"+mID+"/role", obj("role", "admin")).StatusCode; c != 200 {
		t.Fatalf("re-promote: %d", c)
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE identities SET is_platform_admin=true WHERE id=(SELECT identity_id FROM identity_emails WHERE email=$1)`, e.adminEmail); err != nil {
		t.Fatal(err)
	}
	// A super user needs a strong sign-in (#634): sign in again after the promotion.
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("login as a super user: %d", r.StatusCode)
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE users SET role='user' WHERE tenant_id=$1 AND role='admin' AND id<>$2`, e.tenantID, mID); err != nil {
		t.Fatal(err)
	}
	// A superuser has standing town-admin access even without a local admin role row: the role
	// route reaches the last-active-admin guard and returns 409, leaving the last admin intact.
	r = admin.put("/api/v1/admin/users/"+mID+"/role", obj("role", "user"))
	if r.StatusCode != 409 {
		t.Fatalf("super user last-admin guard: want 409, got %d", r.StatusCode)
	}
	r.Body.Close()
	if role, _ := roleOf(mID); role != "admin" {
		t.Fatalf("the last admin was demoted: %q", role)
	}

	// --- deactivating the last active admin is refused; one of two admins can go ---
	if _, err := e.superPool.Exec(ctx, `UPDATE users SET role='admin' WHERE id=$1`, adminID); err != nil {
		t.Fatal(err)
	}
	if c := admin.post("/api/v1/admin/users/"+mID+"/deactivate", nil).StatusCode; c != 204 {
		t.Fatalf("deactivate one of two admins: want 204, got %d", c)
	}
	var status string
	if err := e.superPool.QueryRow(ctx, `SELECT status FROM users WHERE id=$1`, mID).Scan(&status); err != nil || status != "deactivated" {
		t.Fatalf("status %q %v", status, err)
	}
	r = admin.post("/api/v1/admin/users/"+adminID+"/deactivate", nil)
	if r.StatusCode != 409 {
		t.Fatalf("deactivate the last admin: want 409, got %d", r.StatusCode)
	}
	decode(t, r, &eb)
	if eb.Message != "A town needs at least one admin." || eb.Field != "role" {
		t.Fatalf("deactivate last admin body: %+v", eb)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT status FROM users WHERE id=$1`, adminID).Scan(&status); err != nil || status != "active" {
		t.Fatalf("the last admin was deactivated: %q %v", status, err)
	}

	// --- a person without an email cannot be made an admin (400 on field role) ---
	r = admin.post("/api/v1/admin/people", obj("displayName", "Phone Only Sailor", "phone", "508-555-0193"))
	if r.StatusCode != 200 {
		t.Fatalf("create phone-only person: %d", r.StatusCode)
	}
	var phonePerson struct {
		Person struct {
			ID string `json:"id"`
		} `json:"person"`
	}
	decode(t, r, &phonePerson)
	r = admin.put("/api/v1/admin/users/"+phonePerson.Person.ID+"/role", obj("role", "admin"))
	if r.StatusCode != 400 {
		t.Fatalf("promote phone-only person: want 400, got %d", r.StatusCode)
	}
	decode(t, r, &eb)
	if eb.Field != "role" || eb.Message != "Add an email address before granting Admin access." {
		t.Fatalf("promote phone-only body: %+v", eb)
	}
	if role, _ := roleOf(phonePerson.Person.ID); role != "user" {
		t.Fatalf("phone-only person role changed to %q", role)
	}
}
