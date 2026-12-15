package auth_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/email"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// fakeMailer captures the last email sent.
type fakeMailer struct {
	mu   sync.Mutex
	last auth.Email
	sent int
}

func (f *fakeMailer) Send(_ context.Context, m auth.Email) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.last = m
	f.sent++
	return "", nil
}
func (f *fakeMailer) Last() auth.Email { f.mu.Lock(); defer f.mu.Unlock(); return f.last }
func (f *fakeMailer) Count() int       { f.mu.Lock(); defer f.mu.Unlock(); return f.sent }

// tokenFromLink extracts ?token=… from the most recent email's text body.
func tokenFromLink(body string) string {
	_, after, ok := strings.Cut(body, "token=")
	if !ok {
		return ""
	}
	rest := after
	if j := strings.IndexAny(rest, " \n\t"); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

type fixture struct {
	store    *db.Store
	svc      *auth.Service
	mailer   *fakeMailer
	superDSN string
	tenantA  uuid.UUID
	tenantB  uuid.UUID
	adminID  uuid.UUID // a platform super-admin identity
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	var a, b, admin uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('ptown','Provincetown') RETURNING id`).Scan(&a); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('glou','Gloucester') RETURNING id`).Scan(&b); err != nil {
		t.Fatal(err)
	}
	// The bootstrapped super-admin is now an identity with is_platform_admin=true (no password
	// yet — claimed via the apex set-password flow), folding the former platform_admins row.
	if err := superPool.QueryRow(ctx,
		`WITH i AS (INSERT INTO identities (is_platform_admin,status) VALUES (true,'active') RETURNING id),
		      e AS (INSERT INTO identity_emails (identity_id,email,is_primary) SELECT id,'ops@harbor.app',true FROM i)
		 SELECT id FROM i`).Scan(&admin); err != nil {
		t.Fatal(err)
	}

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appPool.Close)

	store := db.NewStore(appPool)
	mailer := &fakeMailer{}
	link := func(base, path, raw string) string { return base + path + "?token=" + raw }
	svc := auth.NewService(store, mailer, link, func(slug string) string { return "http://harbor.app/" + slug })
	return &fixture{store: store, svc: svc, mailer: mailer, superDSN: superDSN, tenantA: a, tenantB: b, adminID: admin}
}

func TestRegisterCreatesIdentityOnly(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	id, err := f.svc.Register(ctx, &f.tenantA, "http://harbor.app/ptown", "boater@x.test", "hunter2hunter2", "Bo Ater")
	if err != nil {
		t.Fatal(err)
	}
	if id.Role != "" || id.HasTownRecord() || id.IdentityID == uuid.Nil {
		t.Fatalf("unexpected identity: %+v", id)
	}
	var records int
	pool, perr := pgxpool.New(ctx, f.superDSN)
	if perr != nil {
		t.Fatal(perr)
	}
	defer pool.Close()
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM users WHERE identity_id = $1`, id.IdentityID).Scan(&records); err != nil || records != 0 {
		t.Fatalf("sign-up made %d town records (%v), want 0", records, err)
	}
	if f.mailer.Count() != 1 || tokenFromLink(f.mailer.Last().TextBody) == "" {
		t.Fatalf("expected a verification email with a token link, got %+v", f.mailer.Last())
	}
	// The link is built from the town's base. The email has the town's brand.
	if !strings.Contains(f.mailer.Last().TextBody, "http://harbor.app/ptown/verify-email?token=") {
		t.Fatalf("the link is not under the town base: %s", f.mailer.Last().TextBody)
	}
	if !strings.Contains(f.mailer.Last().TextBody, "Provincetown") {
		t.Fatalf("the email does not carry the town brand: %s", f.mailer.Last().TextBody)
	}
}

func TestTenantBaseUsesTheSlug(t *testing.T) {
	f := newFixture(t)
	got, err := f.svc.TenantBase(context.Background(), f.tenantB)
	if err != nil || got != "http://harbor.app/glou" {
		t.Fatalf("TenantBase = %q, %v", got, err)
	}
	if _, err := f.svc.TenantBase(context.Background(), uuid.New()); err == nil {
		t.Fatal("an unknown tenant must give an error")
	}
}

func TestRegisterDuplicateSameTenantRejected(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.Register(ctx, &f.tenantA, "http://harbor.app/ptown", "dup@x.test", "passwordpassword", ""); err != nil {
		t.Fatal(err)
	}
	_, err := f.svc.Register(ctx, &f.tenantA, "http://harbor.app/ptown", "dup@x.test", "passwordpassword", "")
	if !errors.Is(err, auth.ErrEmailTaken) {
		t.Fatalf("expected ErrEmailTaken, got %v", err)
	}
	// A sign-up in ANOTHER town with the same email is refused too. Sign-up never reuses an
	// existing account: the caller did not prove they own it (the account takeover fix).
	if _, err := f.svc.Register(ctx, &f.tenantB, "http://harbor.app/glou", "dup@x.test", "otherpassword1", ""); !errors.Is(err, auth.ErrEmailTaken) {
		t.Fatalf("a sign-up in another town with an existing email must be refused, got %v", err)
	}
}

func TestLoginIdentityFlows(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.Register(ctx, &f.tenantA, "http://harbor.app/ptown", "li@x.test", "correctpassword1", ""); err != nil {
		t.Fatal(err)
	}
	// One global credential authenticates regardless of host.
	if _, err := f.svc.LoginIdentity(ctx, "li@x.test", "correctpassword1"); err != nil {
		t.Fatalf("valid login failed: %v", err)
	}
	if _, err := f.svc.LoginIdentity(ctx, "li@x.test", "wrong"); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials, got %v", err)
	}
	// Email is case-insensitive (stored lowercased as the global key).
	if _, err := f.svc.LoginIdentity(ctx, "LI@X.test", "correctpassword1"); err != nil {
		t.Fatalf("case-insensitive login failed: %v", err)
	}
}

func TestClaimUnclaimedAccountThenLogin(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// Simulate an action minting an unclaimed identity + membership.
	uid, err := f.svc.GetOrCreateMembership(ctx, f.tenantA, "claim@x.test", "Claimy")
	if err != nil {
		t.Fatal(err)
	}
	if uid == uuid.Nil {
		t.Fatal("no membership id")
	}
	// Unclaimed login fails.
	if _, err := f.svc.LoginIdentity(ctx, "claim@x.test", "whatever"); err == nil {
		t.Fatal("unclaimed account must not log in")
	}
	// Request an identity-wide set-password link (host only drives branding), then set it.
	if err := f.svc.RequestSetPassword(ctx, nil, "http://harbor.app", "claim@x.test"); err != nil {
		t.Fatal(err)
	}
	raw := tokenFromLink(f.mailer.Last().TextBody)
	if raw == "" {
		t.Fatal("no set-password token emailed")
	}
	if err := f.svc.SetPassword(ctx, raw, "freshpassword12"); err != nil {
		t.Fatalf("set password: %v", err)
	}
	if _, err := f.svc.LoginIdentity(ctx, "claim@x.test", "freshpassword12"); err != nil {
		t.Fatalf("login after claim failed: %v", err)
	}
	// Token is single-use.
	if err := f.svc.SetPassword(ctx, raw, "another1234567"); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("expected single-use token, got %v", err)
	}
}

func TestVerifyEmail(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.Register(ctx, &f.tenantA, "http://harbor.app/ptown", "ve@x.test", "passwordpassword", ""); err != nil {
		t.Fatal(err)
	}
	raw := tokenFromLink(f.mailer.Last().TextBody)
	if err := f.svc.VerifyEmail(ctx, raw); err != nil {
		t.Fatalf("verify: %v", err)
	}
	i, err := f.store.Queries().GetIdentityByEmail(ctx, "ve@x.test")
	if err != nil {
		t.Fatal(err)
	}
	if !i.EmailVerifiedAt.Valid {
		t.Fatal("identity email should be verified after VerifyEmail")
	}
}

func TestDeactivatedAccountTokensRejected(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.Register(ctx, &f.tenantA, "http://harbor.app/ptown", "dead@x.test", "passwordpassword", ""); err != nil {
		t.Fatal(err)
	}
	// Deactivate the global IDENTITY (login authenticates the identity, not the membership).
	superPool, err := pgxpool.New(ctx, f.superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()
	if _, err := superPool.Exec(ctx, `UPDATE identities SET status='deactivated' WHERE id = (SELECT identity_id FROM identity_emails WHERE email='dead@x.test')`); err != nil {
		t.Fatal(err)
	}
	// Login is rejected for a deactivated identity.
	if _, err := f.svc.LoginIdentity(ctx, "dead@x.test", "passwordpassword"); !errors.Is(err, auth.ErrDeactivated) {
		t.Fatalf("expected ErrDeactivated, got %v", err)
	}
	// No set-password token is issued for a deactivated identity.
	before := f.mailer.Count()
	if err := f.svc.RequestSetPassword(ctx, nil, "http://harbor.app", "dead@x.test"); err != nil {
		t.Fatal(err)
	}
	if f.mailer.Count() != before {
		t.Fatal("no token should be issued for a deactivated identity")
	}
}

func TestPlatformAdminLoginAndClaim(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// Bootstrapped super-admin identity has no password yet -> claim via the apex.
	if err := f.svc.RequestSetPassword(ctx, nil, "http://harbor.app", "ops@harbor.app"); err != nil {
		t.Fatal(err)
	}
	// A root flow has no town: the link is at the root and the email has the default brand.
	if body := f.mailer.Last().TextBody; !strings.Contains(body, "http://harbor.app/set-password?token=") ||
		!strings.Contains(body, email.DefaultBrand.Name) || strings.Contains(body, "Provincetown") {
		t.Fatalf("root set-password email: %s", body)
	}
	raw := tokenFromLink(f.mailer.Last().TextBody)
	if raw == "" {
		t.Fatal("no set-password token")
	}
	if err := f.svc.SetPassword(ctx, raw, "superadminpass1"); err != nil {
		t.Fatalf("set password: %v", err)
	}
	identityID, err := f.svc.LoginIdentity(ctx, "ops@harbor.app", "superadminpass1")
	if err != nil {
		t.Fatalf("platform login: %v", err)
	}
	// At the apex (no tenant in ctx) the principal is role-less but carries the super-admin flag.
	id := f.svc.Resolve(ctx, identityID)
	if id == nil || !id.IsPlatformAdmin {
		t.Fatalf("unexpected platform identity: %+v", id)
	}
}
