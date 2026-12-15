package api_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pquerna/otp/totp"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
)

func superPoolOf(t *testing.T, e *env) *pgxpool.Pool {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), e.superDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func setTownPolicy(t *testing.T, pool *pgxpool.Pool, employees, customers bool) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `UPDATE tenants SET two_factor_employees = $1, two_factor_customers = $2 WHERE slug = 'ptown'`, employees, customers); err != nil {
		t.Fatal(err)
	}
}

func expectTwoFactorRefusal(t *testing.T, c *client, path, what string) {
	t.Helper()
	var refusal api.ErrorResponse
	decodeStatus(t, c.get(path), 403, &refusal)
	if refusal.Field == nil || *refusal.Field != "two_factor" {
		t.Fatalf("%s: refusal %+v, want field two_factor", what, refusal)
	}
}

// addEmailCodes turns on email codes for the person signed in to c.
func addEmailCodes(t *testing.T, e *env, c *client, email string) {
	t.Helper()
	decodeStatus(t, c.post("/api/v1/me/two-factor/email/setup", nil), 200, &api.EmailCodeSent{})
	mails := e.mailer.to(email)
	expectStatus(t, c.post("/api/v1/me/two-factor/email", obj("code", extract6Digits(mails[len(mails)-1].TextBody))), 200, "email factor")
}

// A super user needs a strong factor everywhere, with no switch (issue #634).
func TestTwoFactorSuperUserRule(t *testing.T) {
	e := setupAPI(t, api.RealSignInStrength)
	root := e.superAdmin(t)

	// The password alone opens only sign-in, /auth/me and the two-factor routes.
	expectTwoFactorRefusal(t, root, "/api/v1/admin/tenants", "the console without a factor")
	var me api.Me
	decodeStatus(t, root.get("/api/v1/auth/me"), 200, &me)
	if me.TwoFactor == nil || me.TwoFactor.Required != api.StrengthStrong || me.TwoFactor.Session != api.StrengthNone {
		t.Fatalf("me: %+v", me.TwoFactor)
	}
	var st api.TwoFactorStatus
	decodeStatus(t, root.get("/api/v1/me/two-factor"), 200, &st)
	if st.RequiredStrength != api.StrengthStrong {
		t.Fatalf("status: %+v", st)
	}
	// Inside a town too.
	town := e.superAdminAt(t, "ptown")
	expectTwoFactorRefusal(t, town, "/api/v1/admin/two-factor/policy", "a town without a factor")

	// Email codes are not enough.
	addEmailCodes(t, e, town, "ops@harbor.app")
	expectTwoFactorRefusal(t, town, "/api/v1/admin/two-factor/policy", "a town with email codes only")

}

// The setup in place makes a super user strong, and the last strong factor cannot go.
func TestTwoFactorSuperUserSetupAndKeep(t *testing.T) {
	e := setupAPI(t, api.RealSignInStrength)
	root := e.superAdmin(t)
	var setup api.TotpSetup
	decodeStatus(t, root.post("/api/v1/me/two-factor/totp/setup", nil), 200, &setup)
	code, _ := totp.GenerateCode(setup.Secret, time.Now())
	decodeStatus(t, root.post("/api/v1/me/two-factor/totp", obj("code", code)), 200, &api.FactorAdded{})
	expectStatus(t, root.get("/api/v1/admin/tenants"), 200, "the console after the setup")

	var st api.TwoFactorStatus
	decodeStatus(t, root.get("/api/v1/me/two-factor"), 200, &st)
	var refusal api.ErrorResponse
	decodeStatus(t, root.del("/api/v1/me/two-factor/factors/"+st.Factors[0].Id.String()), 400, &refusal)
	if refusal.Field == nil || *refusal.Field != "factor" {
		t.Fatalf("removal of the last strong factor: %+v", refusal)
	}
}

// Town policies: employees need strong, customers need any factor, and a change applies at the
// next request because the server reads the policy on each request.
func TestTwoFactorTownPolicies(t *testing.T) {
	e := setupAPI(t)
	pool := superPoolOf(t, e)
	const password = "correcthorse12"

	staff := e.client(t, "ptown")
	staff.ensureCSRF()
	expectStatus(t, staff.post("/api/v1/auth/register", obj("email", "staff@x.test", "password", password)), 200, "register staff")
	staff.ensureCSRF()
	if _, err := pool.Exec(context.Background(),
		`INSERT INTO users (tenant_id, identity_id, email, role) SELECT $1, identity_id, email, 'admin' FROM identity_emails WHERE email = 'staff@x.test'`, e.tenantA); err != nil {
		t.Fatal(err)
	}
	customer := e.client(t, "ptown")
	customer.ensureCSRF()
	expectStatus(t, customer.post("/api/v1/auth/register", obj("email", "customer@x.test", "password", password)), 200, "register customer")
	customer.ensureCSRF()

	const adminPath, personalPath = "/api/v1/admin/two-factor/policy", "/api/v1/me/account"
	expectStatus(t, staff.get(adminPath), 200, "staff, no policy")
	expectStatus(t, customer.get(personalPath), 200, "customer, no policy")

	// Employees on: staff are refused, customers are not.
	setTownPolicy(t, pool, true, false)
	expectTwoFactorRefusal(t, staff, adminPath, "staff, employees on")
	expectStatus(t, customer.get(personalPath), 200, "customer, employees on")
	// The exempt routes still work for staff.
	expectStatus(t, staff.get("/api/v1/auth/me"), 200, "me")
	expectStatus(t, staff.get("/api/v1/tenant"), 200, "branding")
	expectStatus(t, staff.get("/api/v1/me/two-factor"), 200, "two-factor status")

	// Customers on: a customer without a factor is refused.
	setTownPolicy(t, pool, false, true)
	expectStatus(t, staff.get(adminPath), 200, "staff, customers only")
	expectTwoFactorRefusal(t, customer, personalPath, "customer without a factor")

	// The first factor counts as a check at its strength: email codes satisfy the customer policy.
	addEmailCodes(t, e, customer, "customer@x.test")
	expectStatus(t, customer.get(personalPath), 200, "customer after the setup")
	// A new sign-in with an email code is weak, and that is enough here.
	customer = e.client(t, "ptown")
	customer.ensureCSRF()
	expectStatus(t, customer.post("/api/v1/auth/login", obj("email", "customer@x.test", "password", password)), 202, "customer login")
	customer.ensureCSRF()
	if _, err := e.store.Pool().Exec(t.Context(), `UPDATE identity_email_codes SET created_at = created_at - interval '2 minutes'`); err != nil {
		t.Fatal(err)
	}
	decodeStatus(t, customer.post("/api/v1/auth/two-factor/email-code", nil), 200, &api.EmailCodeSent{})
	mails := e.mailer.to("customer@x.test")
	expectStatus(t, customer.post("/api/v1/auth/two-factor/sign-in", obj("method", "email", "code", extract6Digits(mails[len(mails)-1].TextBody))), 200, "customer sign-in")
	customer.ensureCSRF()
	expectStatus(t, customer.get(personalPath), 200, "customer after an email sign-in")
	// The last factor that the policy needs cannot go.
	var st api.TwoFactorStatus
	decodeStatus(t, customer.get("/api/v1/me/two-factor"), 200, &st)
	if st.RequiredStrength != api.StrengthWeak {
		t.Fatalf("customer status: %+v", st)
	}
	var refusal api.ErrorResponse
	decodeStatus(t, customer.del("/api/v1/me/two-factor/factors/"+st.Factors[0].Id.String()), 400, &refusal)
	if refusal.Field == nil || *refusal.Field != "factor" {
		t.Fatalf("removal under the policy: %+v", refusal)
	}

	// A weak session does not satisfy the employee policy.
	setTownPolicy(t, pool, true, false)
	addEmailCodes(t, e, staff, "staff@x.test")
	expectTwoFactorRefusal(t, staff, adminPath, "staff with email codes")

	// Off again: the next request passes.
	setTownPolicy(t, pool, false, false)
	expectStatus(t, staff.get(adminPath), 200, "staff, policy off")
}

// A town admin sets the policy. The change is logged in the audit log and in the Logbook.
func TestTwoFactorPolicySettings(t *testing.T) {
	e := setupAPI(t)
	pool := superPoolOf(t, e)
	e.superAdmin(t)
	town := e.superAdminAt(t, "ptown")

	var p api.TwoFactorPolicy
	decodeStatus(t, town.get("/api/v1/admin/two-factor/policy"), 200, &p)
	if p.Employees || p.Customers {
		t.Fatalf("default policy: %+v", p)
	}
	decodeStatus(t, town.put("/api/v1/admin/two-factor/policy", obj("employees", true, "customers", false)), 200, &p)
	if !p.Employees || p.Customers {
		t.Fatalf("saved policy: %+v", p)
	}
	// The same value again writes no second row.
	decodeStatus(t, town.put("/api/v1/admin/two-factor/policy", obj("employees", true, "customers", false)), 200, &p)

	var audits, feeds int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM admin_audit_log WHERE tenant_id = $1 AND action = 'two_factor.policy_updated'`, e.tenantA).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	var summary string
	if err := pool.QueryRow(context.Background(), `SELECT count(*), max(summary) FROM activity_feed WHERE tenant_id = $1 AND kind = 'two_factor.policy_updated'`, e.tenantA).Scan(&feeds, &summary); err != nil {
		t.Fatal(err)
	}
	if audits != 1 || feeds != 1 {
		t.Fatalf("%d audit rows and %d Logbook rows, want 1 and 1", audits, feeds)
	}
	if summary == "" {
		t.Fatal("the Logbook row has no summary")
	}

	// A customer cannot change it.
	c := e.client(t, "ptown")
	c.ensureCSRF()
	expectStatus(t, c.post("/api/v1/auth/register", obj("email", "nosettings@x.test", "password", "correcthorse12")), 200, "register")
	c.ensureCSRF()
	r := c.put("/api/v1/admin/two-factor/policy", obj("employees", false, "customers", false))
	_ = r.Body.Close()
	if r.StatusCode != 401 && r.StatusCode != 403 {
		t.Fatalf("a customer changed the policy: %d", r.StatusCode)
	}
}
