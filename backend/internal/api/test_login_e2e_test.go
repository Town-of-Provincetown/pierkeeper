package api_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/config"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

const testReviewerCode = "synthetic-reviewer-code-for-integration-tests"

func pickerPolicy() config.TestLogin {
	sum := sha256.Sum256([]byte(testReviewerCode))
	return config.TestLogin{Enabled: true, Branch: "feature/262", PlatformHost: "harbor.app", EnvironmentName: "harbor-master-pr-262", EnvironmentID: "d3755b84-ec66-4f9e-bbf0-a25e81d350d2", ApprovedEnvironmentID: "d3755b84-ec66-4f9e-bbf0-a25e81d350d2", ReviewerKeySHA256: hex.EncodeToString(sum[:])}
}

func TestTestLoginPickerRLSAndSessions(t *testing.T) {
	e := setupAPI(t, func(s *api.Server) { s.SetTestLogin(pickerPolicy()) })
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, e.superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	hash, err := auth.Hash("fixturepassword12")
	if err != nil {
		t.Fatal(err)
	}
	var tenantB uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM tenants WHERE slug='glou'`).Scan(&tenantB); err != nil {
		t.Fatal(err)
	}
	type fixture struct {
		id          uuid.UUID
		email, role string
		platform    bool
	}
	fixtures := []fixture{}
	for _, spec := range []struct {
		label, role, status string
		platform, claimed   bool
		tenant              uuid.UUID
	}{
		{"member", "user", "active", false, true, e.tenantA},
		{"admin", "admin", "active", false, true, e.tenantA},
		{"platform", "admin", "active", true, true, e.tenantA},
		{"inactive", "user", "deactivated", false, true, e.tenantA},
		{"unclaimed", "user", "active", false, false, e.tenantA},
		{"foreign", "admin", "active", false, true, tenantB},
	} {
		email := spec.label + "@example.test"
		var id uuid.UUID
		var password *string
		if spec.claimed {
			password = &hash
		}
		if err := pool.QueryRow(ctx, `WITH i AS (INSERT INTO identities(password_hash,display_name,status,is_platform_admin) VALUES($2,'Duplicate long display name',$3,$4) RETURNING id), e AS (INSERT INTO identity_emails(identity_id,email,is_primary) SELECT id,$1,true FROM i) SELECT id FROM i`, email, password, spec.status, spec.platform).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO users(tenant_id,identity_id,email,role,status,permissions) VALUES($1,$2,$3,$4,'active',ARRAY[]::text[])`, spec.tenant, id, email, spec.role); err != nil {
			t.Fatal(err)
		}
		fixtures = append(fixtures, fixture{id, email, spec.role, spec.platform})
	}
	if _, err := pool.Exec(ctx, `INSERT INTO users(tenant_id,identity_id,email,role,status) VALUES($1,$2,$3,'admin','active')`, tenantB, fixtures[0].id, fixtures[0].email); err != nil {
		t.Fatal(err)
	}
	// People who only signed up: an account with a password and no record in any town (the
	// normal state after sign-up), and a guest account with no password.
	var signedUp, guest uuid.UUID
	if err := pool.QueryRow(ctx, `WITH i AS (INSERT INTO identities(password_hash,display_name) VALUES($1,'Duplicate long display name') RETURNING id), e AS (INSERT INTO identity_emails(identity_id,email,is_primary) SELECT id,'signedup@example.test',true FROM i) SELECT id FROM i`, hash).Scan(&signedUp); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `WITH i AS (INSERT INTO identities(display_name) VALUES('Guest') RETURNING id), e AS (INSERT INTO identity_emails(identity_id,email,is_primary) SELECT id,'guest-only@example.test',true FROM i) SELECT id FROM i`).Scan(&guest); err != nil {
		t.Fatal(err)
	}
	c := e.client(t, "ptown")
	c.ensureCSRF()
	assertStatus := func(r *http.Response, want int) {
		t.Helper()
		defer r.Body.Close()
		if r.StatusCode != want {
			t.Fatalf("status=%d, want %d", r.StatusCode, want)
		}
	}
	assertStatus(c.get("/api/v1/auth/test-login/users"), 403)
	assertStatus(c.post("/api/v1/auth/test-login/select", obj("identityId", fixtures[0].id)), 403)
	oldCSRF := c.csrf
	c.csrf = ""
	assertStatus(c.post("/api/v1/auth/test-login/unlock", obj("accessCode", testReviewerCode)), 403)
	c.csrf = oldCSRF
	assertStatus(c.post("/api/v1/auth/test-login/unlock", obj("accessCode", testReviewerCode)), 204)
	r := c.get("/api/v1/auth/test-login/users")
	var users []api.TestLoginUser
	if err := json.NewDecoder(r.Body).Decode(&users); err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if len(users) != 4 {
		t.Fatalf("got %d eligible users, want 4 (3 records and the person with no record)", len(users))
	}
	seen := map[string]string{}
	for _, u := range users {
		seen[u.Email] = string(u.Group)
	}
	if seen[fixtures[0].email] != "person" || seen[fixtures[1].email] != "admin" || seen[fixtures[2].email] != "admin" || seen["signedup@example.test"] != "person" {
		t.Fatalf("wrong groups: %v", seen)
	}
	for _, f := range fixtures[3:] {
		assertStatus(c.post("/api/v1/auth/test-login/select", obj("identityId", f.id)), 403)
	}
	assertStatus(c.post("/api/v1/auth/test-login/select", obj("identityId", guest)), 403)
	// A person with no record in any town signs in, at a town and at the root, and has no role.
	for _, host := range []string{"ptown", ""} {
		pc := e.client(t, host)
		pc.ensureCSRF()
		assertStatus(pc.post("/api/v1/auth/test-login/unlock", obj("accessCode", testReviewerCode)), 204)
		r := pc.post("/api/v1/auth/test-login/select", obj("identityId", signedUp))
		var picked api.Me
		if err := json.NewDecoder(r.Body).Decode(&picked); err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != 200 || picked.Role != "" || picked.IsPlatformAdmin || picked.Email != "signedup@example.test" {
			t.Fatalf("test sign-in of a person with no record at %q: status=%d %+v", host, r.StatusCode, picked)
		}
		assertStatus(pc.get("/api/v1/auth/me"), 200)
	}

	// Each selected identity has the same effective principal as credential login.
	for _, f := range fixtures[:3] {
		r := c.post("/api/v1/auth/test-login/select", obj("identityId", f.id))
		var selected api.Me
		if err := json.NewDecoder(r.Body).Decode(&selected); err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != 200 || selected.Role != f.role || selected.IsPlatformAdmin != f.platform {
			t.Fatalf("selected principal: %+v", selected)
		}
		credential := e.client(t, "ptown")
		credential.ensureCSRF()
		r = credential.post("/api/v1/auth/login", obj("email", f.email, "password", "fixturepassword12"))
		var ordinary api.Me
		if err := json.NewDecoder(r.Body).Decode(&ordinary); err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		// A test login counts as a strong sign-in (#632); a password sign-in has no factor here.
		// The two-factor part may differ; every other field must be the same.
		selected.TwoFactor, ordinary.TwoFactor = nil, nil
		a, _ := json.Marshal(selected)
		b, _ := json.Marshal(ordinary)
		if string(a) != string(b) {
			t.Fatalf("test principal differs from normal login: %s / %s", a, b)
		}
	}
	// Eligibility changes after enumeration must be rechecked on selection.
	if _, err := pool.Exec(ctx, `UPDATE users SET status='deactivated' WHERE tenant_id=$1 AND identity_id=$2`, e.tenantA, fixtures[0].id); err != nil {
		t.Fatal(err)
	}
	assertStatus(c.post("/api/v1/auth/test-login/select", obj("identityId", fixtures[0].id)), 403)
	if _, err := pool.Exec(ctx, `UPDATE users SET status='active' WHERE tenant_id=$1 AND identity_id=$2`, e.tenantA, fixtures[0].id); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE identities SET login_locked_until=now()+interval '15 minutes' WHERE id=$1`, fixtures[0].id); err != nil {
		t.Fatal(err)
	}
	assertStatus(c.post("/api/v1/auth/test-login/select", obj("identityId", fixtures[0].id)), 403)
	if _, err := pool.Exec(ctx, `UPDATE identities SET login_locked_until=NULL WHERE id=$1`, fixtures[0].id); err != nil {
		t.Fatal(err)
	}
	apex := e.client(t, "")
	apex.ensureCSRF()
	assertStatus(apex.post("/api/v1/auth/test-login/unlock", obj("accessCode", testReviewerCode)), 204)
	r = apex.get("/api/v1/auth/test-login/users")
	var apexUsers []api.TestLoginUser
	if err := json.NewDecoder(r.Body).Decode(&apexUsers); err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if len(apexUsers) != 2 {
		t.Fatalf("apex directory escaped scope: %+v", apexUsers)
	}
	apexGroups := map[uuid.UUID]string{}
	for _, u := range apexUsers {
		apexGroups[u.IdentityId] = string(u.Group)
	}
	if apexGroups[fixtures[2].id] != "platformAdmin" || apexGroups[signedUp] != "person" {
		t.Fatalf("apex directory groups: %+v", apexUsers)
	}
	var emptyTenant uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO tenants(slug,name) VALUES('empty','Empty municipality') RETURNING id`).Scan(&emptyTenant); err != nil {
		t.Fatal(err)
	}
	empty := e.client(t, "empty")
	empty.ensureCSRF()
	assertStatus(empty.post("/api/v1/auth/test-login/unlock", obj("accessCode", testReviewerCode)), 204)
	r = empty.get("/api/v1/auth/test-login/users")
	var emptyUsers []api.TestLoginUser
	if err := json.NewDecoder(r.Body).Decode(&emptyUsers); err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if len(emptyUsers) != 1 || emptyUsers[0].IdentityId != signedUp {
		t.Fatalf("an empty municipality lists only the person with no record: %+v", emptyUsers)
	}
	// Stored permission and role data win over forged fields.
	hostURL, _ := url.Parse(c.base)
	before := c.http.Jar.Cookies(hostURL)[0].Value
	r = c.post("/api/v1/auth/test-login/select", obj("identityId", fixtures[0].id, "role", "admin", "permissions", []string{"messages.send"}))
	var me api.Me
	if err := json.NewDecoder(r.Body).Decode(&me); err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != 200 || me.Role != "user" || me.IsPlatformAdmin || me.Permissions == nil || len(*me.Permissions) != 0 {
		t.Fatalf("forged permissions took effect: %+v", me)
	}
	if before == c.http.Jar.Cookies(hostURL)[0].Value {
		t.Fatal("selection must rotate the session token")
	}
	for _, cookie := range r.Cookies() {
		if cookie.Name == "harbor_session" && (!cookie.HttpOnly || cookie.Domain != "") {
			t.Fatal("session must remain host-scoped and HttpOnly")
		}
	}
	assertStatus(c.get("/api/v1/auth/me"), 200)
	assertStatus(c.get("/api/v1/admin/users"), 403)
	// One host has one session cookie. The same client is signed in at municipality B,
	// and there the identity has its stored role at B.
	b := *c
	b.base = "http://harbor.app/glou"
	r = b.get("/api/v1/auth/me")
	var atB api.Me
	if err := json.NewDecoder(r.Body).Decode(&atB); err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != 200 || atB.Role != "admin" {
		t.Fatalf("municipality B: status=%d role=%s", r.StatusCode, atB.Role)
	}
	// Audit evidence records the method without the reviewer code.
	var detail string
	if err := pool.QueryRow(ctx, `SELECT detail::text FROM platform_audit_log WHERE action='auth.test_login' ORDER BY created_at DESC LIMIT 1`).Scan(&detail); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detail, "test_login") || strings.Contains(detail, testReviewerCode) {
		t.Fatal("unsafe or missing test-sign-in audit")
	}
	normal := e.client(t, "ptown")
	normal.ensureCSRF()
	assertStatus(normal.post("/api/v1/auth/login", obj("email", fixtures[0].email, "password", "fixturepassword12")), 200)
	off := pickerPolicy()
	off.Enabled = false
	e.server.SetTestLogin(off)
	assertStatus(c.get("/api/v1/auth/me"), 401)
	assertStatus(b.get("/api/v1/auth/me"), 401)
	assertStatus(normal.get("/api/v1/auth/me"), 200)
	assertStatus(c.get("/api/v1/auth/test-login/users"), 404)
}
