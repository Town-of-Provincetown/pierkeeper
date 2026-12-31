package api_test

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pquerna/otp/totp"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/compliance"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/config"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
)

// registerWithAuthenticator registers a person in a new browser and adds an authenticator
// app. It returns the browser, which stays signed in, and the secret of the app.
func registerWithAuthenticator(t *testing.T, e *env, email, password string) (*client, string) {
	t.Helper()
	c := e.client(t, "ptown")
	c.ensureCSRF()
	expectStatus(t, c.post("/api/v1/auth/register", obj("email", email, "password", password)), 200, "register "+email)
	c.ensureCSRF()
	var setup api.TotpSetup
	decodeStatus(t, c.post("/api/v1/me/two-factor/totp/setup", nil), 200, &setup)
	code, _ := totp.GenerateCode(setup.Secret, time.Now())
	decodeStatus(t, c.post("/api/v1/me/two-factor/totp", obj("code", code)), 200, &api.FactorAdded{})
	return c, setup.Secret
}

// A sign-in that waits for the second factor signs out the earlier person in the browser,
// and a factor change ends that waiting sign-in (security review of #632, findings 4 and 5).
func TestTwoFactorPendingSignInSessions(t *testing.T) {
	e := setupAPI(t)
	const password = "correcthorse12"
	owner, _ := registerWithAuthenticator(t, e, "pending@x.test", password)

	// A shared browser is signed in as another person.
	shared := e.client(t, "ptown")
	shared.ensureCSRF()
	expectStatus(t, shared.post("/api/v1/auth/register", obj("email", "earlier@x.test", "password", password)), 200, "register earlier")
	shared.ensureCSRF()
	expectStatus(t, shared.get("/api/v1/auth/me"), 200, "earlier person signed in")

	// The password of the person with a factor starts a waiting sign-in in the same browser.
	expectStatus(t, shared.post("/api/v1/auth/login", obj("email", "pending@x.test", "password", password)), 202, "login")
	shared.ensureCSRF()
	expectStatus(t, shared.get("/api/v1/auth/me"), 401, "the earlier person after a waiting sign-in")

	// The owner removes the factor. The waiting sign-in ends with it.
	var st api.TwoFactorStatus
	decodeStatus(t, owner.get("/api/v1/me/two-factor"), 200, &st)
	expectStatus(t, owner.del("/api/v1/me/two-factor/factors/"+st.Factors[0].Id.String()), 200, "remove the factor")
	shared.ensureCSRF()
	expectStatus(t, shared.post("/api/v1/auth/two-factor/sign-in", obj("method", "recovery", "code", "AAAAA-AAAAA")), 401, "the waiting sign-in after a factor change")
}

// A new authenticator does not give a strong session to a person who already had a factor,
// and an email change needs the recent check (security review of #632, findings 2 and 7).
func TestTwoFactorEmailOnlyPersonAddsAuthenticator(t *testing.T) {
	e := setupAPI(t)
	const email, password = "emailonly@x.test", "correcthorse12"
	c := e.client(t, "ptown")
	c.ensureCSRF()
	expectStatus(t, c.post("/api/v1/auth/register", obj("email", email, "password", password)), 200, "register")
	c.ensureCSRF()
	decodeStatus(t, c.post("/api/v1/me/two-factor/email/setup", nil), 200, &api.EmailCodeSent{})
	mails := e.mailer.to(email)
	expectStatus(t, c.post("/api/v1/me/two-factor/email", obj("code", extract6Digits(mails[len(mails)-1].TextBody))), 200, "email factor")

	// Sign in with the email code: a weak session with a recent weak check.
	w := e.client(t, "ptown")
	w.ensureCSRF()
	expectStatus(t, w.post("/api/v1/auth/login", obj("email", email, "password", password)), 202, "login")
	w.ensureCSRF()
	if _, err := e.store.Pool().Exec(t.Context(), `UPDATE identity_email_codes SET created_at = created_at - interval '2 minutes'`); err != nil {
		t.Fatal(err)
	}
	decodeStatus(t, w.post("/api/v1/auth/two-factor/email-code", nil), 200, &api.EmailCodeSent{})
	mails = e.mailer.to(email)
	expectStatus(t, w.post("/api/v1/auth/two-factor/sign-in", obj("method", "email", "code", extract6Digits(mails[len(mails)-1].TextBody))), 200, "email sign-in")
	w.ensureCSRF()

	// The weak check is enough to add an authenticator, the only way to a strong factor.
	var setup api.TotpSetup
	decodeStatus(t, w.post("/api/v1/me/two-factor/totp/setup", nil), 200, &setup)
	code, _ := totp.GenerateCode(setup.Secret, time.Now())
	decodeStatus(t, w.post("/api/v1/me/two-factor/totp", obj("code", code)), 200, &api.FactorAdded{})

	// The new authenticator does not make the session strong.
	var st api.TwoFactorStatus
	decodeStatus(t, w.get("/api/v1/me/two-factor"), 200, &st)
	if st.SessionStrength != api.StrengthWeak || st.RecentCheck {
		t.Fatalf("after the new authenticator: %+v", st)
	}
	var refusal api.ErrorResponse
	decodeStatus(t, w.post("/api/v1/me/two-factor/recovery-codes", nil), 403, &refusal)

	// An email change needs the recent check too, even with the right password.
	decodeStatus(t, w.post("/api/v1/me/email-change", obj("currentPassword", password, "newEmail", "moved@x.test")), 403, &refusal)
	if refusal.Field == nil || *refusal.Field != "recentCheck" {
		t.Fatalf("email change refusal: %+v", refusal)
	}
	// The check offered in place opens the change.
	next, _ := totp.GenerateCode(setup.Secret, time.Now().Add(30*time.Second))
	decodeStatus(t, w.post("/api/v1/me/two-factor/check", obj("method", "totp", "code", next)), 200, &st)
	expectStatus(t, w.post("/api/v1/me/email-change", obj("currentPassword", password, "newEmail", "moved@x.test")), 200, "email change after the check")
}

// A person with no factor changes the email with the password only, as before.
func TestEmailChangeWithoutFactorNeedsNoCheck(t *testing.T) {
	e := setupAPI(t)
	c := e.client(t, "ptown")
	c.ensureCSRF()
	expectStatus(t, c.post("/api/v1/auth/register", obj("email", "nofactor@x.test", "password", "correcthorse12")), 200, "register")
	c.ensureCSRF()
	expectStatus(t, c.post("/api/v1/me/email-change", obj("currentPassword", "correcthorse12", "newEmail", "nofactor2@x.test")), 200, "email change")
}

// A super user who signs in as the person sees the kinds of factor, not the labels.
func TestTwoFactorStatusHidesLabelsFromImpersonation(t *testing.T) {
	e := setupAPI(t)
	ctx := t.Context()
	blob, err := storage.New(config.Config{StagingDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	e.server.SetCompliance(compliance.NewService(e.store, blob, e.mailer, "https://harbor.app"))
	owner, _ := registerWithAuthenticator(t, e, "labels@x.test", "correcthorse12")
	var mine api.TwoFactorStatus
	decodeStatus(t, owner.get("/api/v1/me/two-factor"), 200, &mine)
	if len(mine.Factors) != 1 || mine.Factors[0].Label == "" {
		t.Fatalf("the person's own status: %+v", mine)
	}

	superPool, err := pgxpool.New(ctx, e.superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()
	hash, err := auth.Hash("superadminpw12")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `UPDATE identities SET password_hash = $1 WHERE is_platform_admin = true`, hash); err != nil {
		t.Fatal(err)
	}
	var identID string
	if err := superPool.QueryRow(ctx, `SELECT identity_id::text FROM identity_emails WHERE email = 'labels@x.test'`).Scan(&identID); err != nil {
		t.Fatal(err)
	}
	ops := e.client(t, "")
	ops.ensureCSRF()
	expectStatus(t, ops.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")), 200, "ops login")
	ops.ensureCSRF()
	expectStatus(t, ops.post("/api/v1/admin/platform/people/"+identID+"/impersonate", obj()), 200, "impersonate")
	ops.ensureCSRF()
	var seen api.TwoFactorStatus
	decodeStatus(t, ops.get("/api/v1/me/two-factor"), 200, &seen)
	if len(seen.Factors) != 1 || seen.Factors[0].Kind != api.FactorKindTotp || seen.Factors[0].Label != "" {
		t.Fatalf("status during impersonation: %+v", seen)
	}
}

// The code route treats an inactive account as the passkey route does.
func TestTwoFactorSignInOfInactiveAccount(t *testing.T) {
	e := setupAPI(t)
	const email, password = "gone@x.test", "correcthorse12"
	_, secret := registerWithAuthenticator(t, e, email, password)

	s := e.client(t, "ptown")
	s.ensureCSRF()
	expectStatus(t, s.post("/api/v1/auth/login", obj("email", email, "password", password)), 202, "password")
	s.ensureCSRF()
	setIdentityStatus(t, e, email, "deactivated")
	// The setup used the code of this time step, so the sign-in uses the next one.
	next, err := totp.GenerateCode(secret, time.Now().Add(30*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	expectStatus(t, s.post("/api/v1/auth/two-factor/sign-in", obj("method", "totp", "code", next)), 401, "an inactive account")
	setIdentityStatus(t, e, email, "active")
	expectStatus(t, s.get("/api/v1/auth/me"), 401, "the session after the refusal")
}

// A sign-in with only a password treats an inactive account in the same way.
func TestPasswordSignInOfInactiveAccount(t *testing.T) {
	e := setupAPI(t, api.DeactivateDuringPasswordSignIn)
	const email, password = "gone@x.test", "correcthorse12"
	registerPerson(t, e, email, password)

	s := e.client(t, "ptown")
	s.ensureCSRF()
	expectStatus(t, s.post("/api/v1/auth/login", obj("email", email, "password", password)), 401, "an inactive account")
	setIdentityStatus(t, e, email, "active")
	expectStatus(t, s.get("/api/v1/auth/me"), 401, "the session after the refusal")
}

func setIdentityStatus(t *testing.T, e *env, email, status string) {
	t.Helper()
	if _, err := e.store.Pool().Exec(t.Context(), `UPDATE identities SET status = $1 WHERE id = $2`, status, identityOf(t, e, email)); err != nil {
		t.Fatal(err)
	}
}
