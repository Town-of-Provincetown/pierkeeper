package api_test

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
)

// expectStatus closes the body and fails when the status is not want.
func expectStatus(t *testing.T, r *http.Response, want int, what string) {
	t.Helper()
	body, _ := io.ReadAll(r.Body)
	_ = r.Body.Close()
	if r.StatusCode != want {
		t.Fatalf("%s: got %d, want %d (%s)", what, r.StatusCode, want, body)
	}
}

func signIn(t *testing.T, e *env, email, password string) *client {
	t.Helper()
	c := e.client(t, "ptown")
	c.ensureCSRF()
	r := c.post("/api/v1/auth/login", obj("email", email, "password", password))
	if r.StatusCode != 200 && r.StatusCode != 202 {
		t.Fatalf("login: %d", r.StatusCode)
	}
	_ = r.Body.Close()
	c.ensureCSRF()
	return c
}

// TestTwoFactorSignInAndChanges walks the whole flow of #632 through the API.
func TestTwoFactorSignInAndChanges(t *testing.T) {
	e := setupAPI(t)
	const email, password = "tf@x.test", "correcthorse12"

	first := e.client(t, "ptown")
	first.ensureCSRF()
	expectStatus(t, first.post("/api/v1/auth/register", obj("email", email, "password", password)), 200, "register")
	first.ensureCSRF()

	// A second browser signs in with the password only. It must be signed out when a factor is added.
	other := signIn(t, e, email, password)
	expectStatus(t, other.get("/api/v1/auth/me"), 200, "other browser before the change")

	// A fresh sign-in counts as the check of a person with no factor.
	var st api.TwoFactorStatus
	decodeStatus(t, first.get("/api/v1/me/two-factor"), 200, &st)
	if len(st.Factors) != 0 || !st.RecentCheck || st.SessionStrength != api.StrengthNone {
		t.Fatalf("status before setup: %+v", st)
	}

	var setup api.TotpSetup
	decodeStatus(t, first.post("/api/v1/me/two-factor/totp/setup", nil), 200, &setup)
	if !strings.HasPrefix(setup.QrCode, "data:image/png;base64,") || !strings.Contains(setup.OtpauthUrl, "PierKeeper") {
		t.Fatalf("setup: %+v", setup)
	}
	expectStatus(t, first.post("/api/v1/me/two-factor/totp", obj("code", "000000")), 400, "wrong setup code")
	code, err := totp.GenerateCode(setup.Secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var added api.FactorAdded
	decodeStatus(t, first.post("/api/v1/me/two-factor/totp", obj("code", code, "label", "My phone")), 200, &added)
	if added.RecoveryCodes == nil || len(*added.RecoveryCodes) != 10 || len(added.Status.Factors) != 1 || added.Status.Factors[0].Label != "My phone" {
		t.Fatalf("added: %+v", added)
	}
	recovery := *added.RecoveryCodes
	expectStatus(t, other.get("/api/v1/auth/me"), 401, "other browser after a factor was added")
	expectStatus(t, first.get("/api/v1/auth/me"), 200, "the browser that made the change")

	// The password alone no longer signs in.
	third := e.client(t, "ptown")
	third.ensureCSRF()
	var challenge api.TwoFactorChallenge
	decodeStatus(t, third.post("/api/v1/auth/login", obj("email", email, "password", password)), 202, &challenge)
	if !challenge.TwoFactorRequired || len(challenge.Methods) != 2 || challenge.Methods[0] != api.TwoFactorMethodTotp || challenge.Methods[1] != api.TwoFactorMethodRecovery {
		t.Fatalf("challenge: %+v", challenge)
	}
	third.ensureCSRF()
	expectStatus(t, third.get("/api/v1/auth/me"), 401, "a pending sign-in is not signed in")
	expectStatus(t, third.get("/api/v1/me/two-factor"), 401, "a pending sign-in cannot read factors")
	expectStatus(t, third.post("/api/v1/me/two-factor/totp/setup", nil), 401, "a pending sign-in cannot add factors")
	expectStatus(t, third.post("/api/v1/auth/two-factor/sign-in", obj("method", "totp", "code", "000000")), 400, "wrong code")
	// The setup code was used: it cannot sign in a second time.
	expectStatus(t, third.post("/api/v1/auth/two-factor/sign-in", obj("method", "totp", "code", code)), 400, "replayed setup code")
	expectStatus(t, third.post("/api/v1/auth/two-factor/sign-in", obj("method", "recovery", "code", recovery[0])), 200, "recovery code")
	third.ensureCSRF()
	decodeStatus(t, third.get("/api/v1/me/two-factor"), 200, &st)
	if st.SessionStrength != api.StrengthStrong || st.RecoveryCodesLeft != 9 || !st.RecentCheck {
		t.Fatalf("after a recovery sign-in: %+v", st)
	}

	// Add email codes in the signed-in session.
	var sent api.EmailCodeSent
	decodeStatus(t, third.post("/api/v1/me/two-factor/email/setup", nil), 200, &sent)
	mails := e.mailer.to(email)
	var emailAdded api.FactorAdded
	decodeStatus(t, third.post("/api/v1/me/two-factor/email", obj("code", extract6Digits(mails[len(mails)-1].TextBody))), 200, &emailAdded)
	if len(emailAdded.Status.Factors) != 2 || emailAdded.RecoveryCodes != nil || !emailAdded.Status.RecentCheck {
		t.Fatalf("after email setup: %+v", emailAdded)
	}

	// A sign-in with an email code is weak: it cannot change factors until a strong check.
	fourth := e.client(t, "ptown")
	fourth.ensureCSRF()
	decodeStatus(t, fourth.post("/api/v1/auth/login", obj("email", email, "password", password)), 202, &challenge)
	fourth.ensureCSRF()
	// The email setup code went out less than a minute ago: a new code must wait.
	expectStatus(t, fourth.post("/api/v1/auth/two-factor/email-code", nil), 429, "a second email code within a minute")
	expectStatus(t, fourth.post("/api/v1/auth/two-factor/sign-in", obj("method", "recovery", "code", recovery[1])), 200, "recovery sign-in")
	fourth.ensureCSRF()
	// A wrong check changes nothing.
	expectStatus(t, fourth.post("/api/v1/me/two-factor/check", obj("method", "totp", "code", "000000")), 400, "wrong check")
	var weak api.TwoFactorStatus
	decodeStatus(t, fourth.get("/api/v1/me/two-factor"), 200, &weak)
	if !weak.RecentCheck || len(weak.CheckMethods) != 2 || weak.CheckMethods[0] != api.TwoFactorMethodTotp {
		t.Fatalf("check methods: %+v", weak)
	}

	// Remove the email factor, then the authenticator; recovery codes go with the last factor.
	var emailID, totpID string
	for _, f := range weak.Factors {
		if f.Kind == api.FactorKindEmail {
			emailID = f.Id.String()
		} else {
			totpID = f.Id.String()
		}
	}
	decodeStatus(t, fourth.del("/api/v1/me/two-factor/factors/"+emailID), 200, &st)
	expectStatus(t, third.get("/api/v1/auth/me"), 401, "another session after a factor was removed")
	decodeStatus(t, fourth.del("/api/v1/me/two-factor/factors/"+totpID), 200, &st)
	if len(st.Factors) != 0 || st.RecoveryCodesLeft != 0 {
		t.Fatalf("after removing every factor: %+v", st)
	}
	expectStatus(t, fourth.del("/api/v1/me/two-factor/factors/"+totpID), 404, "a removed factor")

	// The password signs in again.
	fifth := e.client(t, "ptown")
	fifth.ensureCSRF()
	expectStatus(t, fifth.post("/api/v1/auth/login", obj("email", email, "password", password)), 200, "password only")

	// No pending sign-in: the second step answers 401.
	stranger := e.client(t, "ptown")
	stranger.ensureCSRF()
	expectStatus(t, stranger.post("/api/v1/auth/two-factor/sign-in", obj("method", "recovery", "code", recovery[2])), 401, "no pending sign-in")
	expectStatus(t, stranger.post("/api/v1/auth/two-factor/email-code", nil), 401, "email code without a sign-in")
}

// TestTwoFactorWeakSessionNeedsStrongCheck checks that a session signed in with an email code
// cannot change factors while the person has a strong factor.
func TestTwoFactorWeakSessionNeedsStrongCheck(t *testing.T) {
	e := setupAPI(t)
	const email, password = "weak@x.test", "correcthorse12"
	c := e.client(t, "ptown")
	c.ensureCSRF()
	expectStatus(t, c.post("/api/v1/auth/register", obj("email", email, "password", password)), 200, "register")
	c.ensureCSRF()
	// Email codes first (a weak factor), then an authenticator app (a strong factor).
	decodeStatus(t, c.post("/api/v1/me/two-factor/email/setup", nil), 200, &api.EmailCodeSent{})
	mails := e.mailer.to(email)
	expectStatus(t, c.post("/api/v1/me/two-factor/email", obj("code", extract6Digits(mails[len(mails)-1].TextBody))), 200, "email factor")
	var setup api.TotpSetup
	decodeStatus(t, c.post("/api/v1/me/two-factor/totp/setup", nil), 200, &setup)
	code, _ := totp.GenerateCode(setup.Secret, time.Now())
	var added api.FactorAdded
	decodeStatus(t, c.post("/api/v1/me/two-factor/totp", obj("code", code)), 200, &added)
	if added.RecoveryCodes == nil {
		t.Fatal("the first strong factor made no recovery codes")
	}

	// Sign in again with the email code only: the session is weak.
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

	var st api.TwoFactorStatus
	decodeStatus(t, w.get("/api/v1/me/two-factor"), 200, &st)
	if st.SessionStrength != api.StrengthWeak || st.RecentCheck {
		t.Fatalf("weak session: %+v", st)
	}
	var refusal api.ErrorResponse
	decodeStatus(t, w.post("/api/v1/me/two-factor/totp/setup", nil), 403, &refusal)
	if refusal.Field == nil || *refusal.Field != "recentCheck" {
		t.Fatalf("refusal: %+v", refusal)
	}
	decodeStatus(t, w.del("/api/v1/me/two-factor/factors/"+st.Factors[0].Id.String()), 403, &refusal)
	decodeStatus(t, w.post("/api/v1/me/two-factor/password-check", obj("password", password)), 400, &refusal)
	if refusal.Field == nil || *refusal.Field != "method" {
		t.Fatalf("a person with factors used the password check: %+v", refusal)
	}

	// A strong check opens the changes.
	decodeStatus(t, w.post("/api/v1/me/two-factor/check", obj("method", "recovery", "code", (*added.RecoveryCodes)[0])), 200, &st)
	if !st.RecentCheck || st.SessionStrength != api.StrengthStrong {
		t.Fatalf("after a strong check: %+v", st)
	}
	expectStatus(t, w.post("/api/v1/me/two-factor/totp/setup", nil), 200, "setup after a strong check")
}
