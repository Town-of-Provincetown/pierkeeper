package api_test

import (
	"context"
	"strings"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/email"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Sign-up makes an account and nothing else. It works at the root and in a town. It makes no
// town record and no town feed row, and it starts a session.
func TestRegisterMakesNoTownRecord(t *testing.T) {
	e := setupAPI(t)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, e.superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	count := func(q string, args ...any) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, tc := range []struct{ host, email string }{
		{"", "root-signup@x.test"},
		{"ptown", "town-signup@x.test"},
	} {
		c := e.client(t, tc.host)
		c.ensureCSRF()
		r := c.post("/api/v1/auth/register", obj("email", tc.email, "password", "supersecret12", "displayName", "New Person"))
		if r.StatusCode != 200 {
			t.Fatalf("register at %q: %d", tc.host, r.StatusCode)
		}
		var me struct {
			Email string `json:"email"`
			Role  string `json:"role"`
		}
		decode(t, r, &me)
		if me.Email != tc.email || me.Role != "" {
			t.Fatalf("register at %q answered %+v, want the new person with no role", tc.host, me)
		}
		if got := c.get("/api/v1/auth/me"); got.StatusCode != 200 {
			t.Fatalf("no session after sign-up at %q: %d", tc.host, got.StatusCode)
		}
		if n := count(`SELECT count(*) FROM users WHERE email = $1`, tc.email); n != 0 {
			t.Fatalf("sign-up at %q made %d town record(s)", tc.host, n)
		}
		if n := count(`SELECT count(*) FROM activity_feed WHERE summary LIKE '%New Person%' OR kind IN ('person.signed_up', 'member.created')`); n != 0 {
			t.Fatalf("sign-up at %q wrote %d feed row(s)", tc.host, n)
		}
		if n := count(`SELECT count(*) FROM identities i JOIN identity_emails ie ON ie.identity_id = i.id WHERE ie.email = $1 AND i.password_hash IS NOT NULL`, tc.email); n != 1 {
			t.Fatalf("sign-up at %q made %d identities with a password, want 1", tc.host, n)
		}
	}
}

// The verification email has the brand and the link base of the town of the request. At the root
// it has the default brand.
func TestRegisterEmailBrandFollowsTheTown(t *testing.T) {
	e := setupAPI(t)
	town := e.client(t, "ptown")
	town.ensureCSRF()
	if r := town.post("/api/v1/auth/register", obj("email", "brand-town@x.test", "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatalf("town register: %d", r.StatusCode)
	}
	body := e.mailer.to("brand-town@x.test")[0].TextBody
	if !strings.Contains(body, "Provincetown") || !strings.Contains(body, "http://harbor.app/ptown/verify-email?token=") {
		t.Fatalf("a town sign-up email carries the town brand and base: %s", body)
	}
	root := e.client(t, "")
	root.ensureCSRF()
	if r := root.post("/api/v1/auth/register", obj("email", "brand-root@x.test", "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatalf("root register: %d", r.StatusCode)
	}
	body = e.mailer.to("brand-root@x.test")[0].TextBody
	if strings.Contains(body, "Provincetown") || !strings.Contains(body, email.DefaultBrand.Name) {
		t.Fatalf("a root sign-up email carries the default brand: %s", body)
	}
}

// A root sign-up for an email that already has an account is refused, like in a town.
func TestRegisterAtTheRootRefusesAnExistingEmail(t *testing.T) {
	e := setupAPI(t)
	first := e.client(t, "")
	first.ensureCSRF()
	if r := first.post("/api/v1/auth/register", obj("email", "twice@x.test", "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatalf("first: %d", r.StatusCode)
	}
	second := e.client(t, "")
	second.ensureCSRF()
	if r := second.post("/api/v1/auth/register", obj("email", "twice@x.test", "password", "otherpassword12")); r.StatusCode != 409 {
		t.Fatalf("second: want 409, got %d", r.StatusCode)
	}
	if r := second.get("/api/v1/auth/me"); r.StatusCode != 401 {
		t.Fatalf("the second caller must not be signed in: %d", r.StatusCode)
	}
}
