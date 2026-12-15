package api_test

import (
	"context"
	"strings"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/compliance"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/config"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
)

// withCompliance gives the test server the compliance service that the console routes need.
func withCompliance(t *testing.T, e *env) {
	t.Helper()
	blob, err := storage.New(config.Config{StagingDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	e.server.SetCompliance(compliance.NewService(e.store, blob, e.mailer, "https://harbor.app"))
}

// Issue #635: admins see the kinds of factor, a super user removes every factor of a person who
// lost them, and a super user sets the policy of each town from the console.
func TestTwoFactorVisibilityAndRemoval(t *testing.T) {
	e := setupAPI(t)
	withCompliance(t, e)
	pool := superPoolOf(t, e)
	root := e.superAdmin(t)
	town := e.superAdminAt(t, "ptown")

	customer := e.client(t, "ptown")
	customer.ensureCSRF()
	expectStatus(t, customer.post("/api/v1/auth/register", obj("email", "lost@x.test", "password", "correcthorse12")), 200, "register")
	customer.ensureCSRF()
	addEmailCodes(t, e, customer, "lost@x.test")
	e.giveRecord(t, "lost@x.test") // a record in the town, as after a first application

	// The town people list shows the kinds, and never a label or a secret.
	var people []api.AdminUser
	decodeStatus(t, town.get("/api/v1/admin/users"), 200, &people)
	found := false
	for _, p := range people {
		if p.Email == "lost@x.test" {
			found = true
			if p.TwoFactorKinds == nil || len(*p.TwoFactorKinds) != 1 || (*p.TwoFactorKinds)[0] != api.FactorKindEmail {
				t.Fatalf("town list kinds: %+v", p.TwoFactorKinds)
			}
		} else if p.TwoFactorKinds == nil {
			t.Fatalf("kinds of %s: nil, want []", p.Email)
		}
	}
	if !found {
		t.Fatal("the customer is not in the town list")
	}

	// The console people list shows them too.
	var page api.PlatformPeoplePage
	decodeStatus(t, root.get("/api/v1/admin/platform/people?q=lost@x.test"), 200, &page)
	if len(page.Accounts) != 1 || page.Accounts[0].TwoFactorKinds == nil || len(*page.Accounts[0].TwoFactorKinds) != 1 {
		t.Fatalf("console list: %+v", page.Accounts)
	}
	lost := page.Accounts[0].Id
	removePath := "/api/v1/admin/platform/people/" + lost.String() + "/two-factor/remove"

	// No reason: refused with the field.
	var refusal api.ErrorResponse
	decodeStatus(t, root.post(removePath, obj("reason", " ")), 400, &refusal)
	if refusal.Field == nil || *refusal.Field != "reason" {
		t.Fatalf("no reason: %+v", refusal)
	}
	// Never the own account.
	var self api.PlatformPeoplePage
	decodeStatus(t, root.get("/api/v1/admin/platform/people?q=ops@harbor.app"), 200, &self)
	expectStatus(t, root.post("/api/v1/admin/platform/people/"+self.Accounts[0].Id.String()+"/two-factor/remove",
		obj("reason", "I lost my phone")), 403, "own account")
	// A town admin who is not a super user cannot do it: the console needs a super user.
	expectStatus(t, customer.post(removePath, obj("reason", "Called the person back")), 403, "not a super user")

	const reason = "Called the person back at the number on file"
	var out api.PlatformPerson
	decodeStatus(t, root.post(removePath, obj("reason", reason)), 200, &out)
	if out.TwoFactorKinds == nil || len(*out.TwoFactorKinds) != 0 {
		t.Fatalf("kinds after removal: %+v", out.TwoFactorKinds)
	}
	ctx := context.Background()
	var factors, codes int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM identity_factors WHERE identity_id = $1),
		(SELECT count(*) FROM identity_recovery_codes WHERE identity_id = $1)`, lost).Scan(&factors, &codes); err != nil {
		t.Fatal(err)
	}
	if factors != 0 || codes != 0 {
		t.Fatalf("left behind: %d factors, %d recovery codes", factors, codes)
	}
	// The person is signed out everywhere.
	expectStatus(t, customer.get("/api/v1/me/account"), 401, "session after removal")
	// The platform audit keeps the reason; the Logbook of the town does not.
	var audited string
	if err := pool.QueryRow(ctx, `SELECT detail->>'reason' FROM platform_audit_log WHERE action = 'platform.account.two_factor_removed'`).Scan(&audited); err != nil {
		t.Fatal(err)
	}
	if audited != reason {
		t.Fatalf("audit reason %q", audited)
	}
	var summary, detail string
	if err := pool.QueryRow(ctx, `SELECT summary, coalesce(detail::text, '') FROM activity_feed WHERE tenant_id = $1 AND kind = 'person.two_factor_removed'`, e.tenantA).Scan(&summary, &detail); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(summary, "removed the two-factor sign-in of") || strings.Contains(detail, reason) || strings.Contains(summary, reason) {
		t.Fatalf("feed row: %q %q", summary, detail)
	}
	// The person gets an email.
	mails := e.mailer.to("lost@x.test")
	if last := mails[len(mails)-1]; last.Subject != "Your two-factor sign-in was removed" {
		t.Fatalf("last email: %q", last.Subject)
	}
	// Nothing left to remove.
	expectStatus(t, root.post(removePath, obj("reason", reason)), 409, "second removal")
}

func TestTwoFactorConsolePolicies(t *testing.T) {
	e := setupAPI(t)
	withCompliance(t, e)
	pool := superPoolOf(t, e)
	root := e.superAdmin(t)

	var towns []api.TownTwoFactorPolicy
	decodeStatus(t, root.get("/api/v1/admin/platform/two-factor"), 200, &towns)
	var ptown *api.TownTwoFactorPolicy
	for i := range towns {
		if towns[i].Slug == "ptown" {
			ptown = &towns[i]
		}
	}
	if ptown == nil || ptown.Employees || ptown.Customers {
		t.Fatalf("towns: %+v", towns)
	}

	path := "/api/v1/admin/platform/two-factor/" + ptown.TenantId.String()
	var saved api.TownTwoFactorPolicy
	decodeStatus(t, root.put(path, obj("employees", false, "customers", true)), 200, &saved)
	if saved.Slug != "ptown" || saved.Employees || !saved.Customers {
		t.Fatalf("saved: %+v", saved)
	}
	// A second save of the same value writes no new rows.
	decodeStatus(t, root.put(path, obj("employees", false, "customers", true)), 200, &saved)

	ctx := context.Background()
	var town, platform, feedRows int
	if err := pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM admin_audit_log WHERE tenant_id = $1 AND action = 'two_factor.policy_updated'),
		(SELECT count(*) FROM platform_audit_log WHERE tenant_id = $1 AND action = 'two_factor.policy_updated'),
		(SELECT count(*) FROM activity_feed WHERE tenant_id = $1 AND kind = 'two_factor.policy_updated')`, e.tenantA).Scan(&town, &platform, &feedRows); err != nil {
		t.Fatal(err)
	}
	if town != 1 || platform != 1 || feedRows != 1 {
		t.Fatalf("rows: town audit %d, platform audit %d, feed %d", town, platform, feedRows)
	}

	expectStatus(t, root.put("/api/v1/admin/platform/two-factor/00000000-0000-0000-0000-000000000001",
		obj("employees", true, "customers", true)), 404, "no such town")

	// A person who is not a super user cannot read the console list.
	c := e.client(t, "")
	c.ensureCSRF()
	expectStatus(t, c.post("/api/v1/auth/register", obj("email", "plain@x.test", "password", "correcthorse12")), 200, "register")
	c.ensureCSRF()
	expectStatus(t, c.get("/api/v1/admin/platform/two-factor"), 403, "not a super user")
}
