package api_test

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/descope/virtualwebauthn"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/compliance"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/config"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
)

// Passkeys (#633). Each test runs real WebAuthn ceremonies with a virtual authenticator
// against the server, as a browser at https://harbor.app does.

// testRP is the relying party of setupAPI (auth.Service.SetPasskeys("harbor.app", true, ...)).
var testRP = virtualwebauthn.RelyingParty{ID: "harbor.app", Name: "PierKeeper (Test)", Origin: "https://harbor.app"}

// device is one virtual authenticator with one passkey.
type device struct {
	auth virtualwebauthn.Authenticator
	cred virtualwebauthn.Credential
	rp   virtualwebauthn.RelyingParty
}

func newDevice() *device {
	return &device{
		auth: virtualwebauthn.NewAuthenticatorWithOptions(virtualwebauthn.AuthenticatorOptions{BackupEligible: true, BackupState: true}),
		cred: virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeEC2),
		rp:   testRP,
	}
}

// optionsOf reads the options of a ceremony as JSON text.
func optionsOf(t *testing.T, r *http.Response) string {
	t.Helper()
	var opts api.PasskeyOptions
	decodeStatus(t, r, 200, &opts)
	raw, err := json.Marshal(opts.Options)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func asObject(t *testing.T, s string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// create answers the options of a registration, as navigator.credentials.create does.
func (d *device) create(t *testing.T, options string) map[string]any {
	t.Helper()
	ao, err := virtualwebauthn.ParseAttestationOptions(options)
	if err != nil {
		t.Fatal(err)
	}
	d.auth.Options.UserHandle = []byte(ao.UserID)
	return asObject(t, virtualwebauthn.CreateAttestationResponse(d.rp, d.auth, d.cred, *ao))
}

// get answers the options of a sign-in or a check, as navigator.credentials.get does.
func (d *device) get(t *testing.T, options string) map[string]any {
	t.Helper()
	ao, err := virtualwebauthn.ParseAssertionOptions(options)
	if err != nil {
		t.Fatal(err)
	}
	return asObject(t, virtualwebauthn.CreateAssertionResponse(d.rp, d.auth, d.cred, *ao))
}

func (d *device) credentialID() string { return base64.RawURLEncoding.EncodeToString(d.cred.ID) }

// addPasskey adds the passkey of d in the signed-in browser c and returns the answer.
func addPasskey(t *testing.T, c *client, d *device, label string) *http.Response {
	t.Helper()
	cred := d.create(t, optionsOf(t, c.post("/api/v1/me/two-factor/passkey/setup", nil)))
	return c.post("/api/v1/me/two-factor/passkey", obj("credential", cred, "label", label))
}

// passwordlessSignIn signs in a new browser with only the passkey of d and returns the answer.
func passwordlessSignIn(t *testing.T, e *env, d *device) (*client, *http.Response) {
	t.Helper()
	c := e.client(t, "ptown")
	c.ensureCSRF()
	cred := d.get(t, optionsOf(t, c.post("/api/v1/auth/passkey/options", nil)))
	return c, c.post("/api/v1/auth/passkey", obj("credential", cred))
}

func registerPerson(t *testing.T, e *env, email, password string) *client {
	t.Helper()
	c := e.client(t, "ptown")
	c.ensureCSRF()
	expectStatus(t, c.post("/api/v1/auth/register", obj("email", email, "password", password)), 200, "register "+email)
	c.ensureCSRF()
	return c
}

func identityOf(t *testing.T, e *env, email string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := e.store.Pool().QueryRow(t.Context(), `SELECT identity_id FROM identity_emails WHERE email = $1`, email).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func wantField(t *testing.T, r *http.Response, status int, field, what string) {
	t.Helper()
	var refusal api.ErrorResponse
	decodeStatus(t, r, status, &refusal)
	if refusal.Field == nil || *refusal.Field != field || refusal.Message == "" {
		t.Fatalf("%s: refusal %+v, want field %q", what, refusal, field)
	}
}

// TestPasskeyRegisterAndSignIn walks the passkey flow of #633: add a passkey, the second step
// after the password, and a sign-in with only the passkey.
func TestPasskeyRegisterAndSignIn(t *testing.T) {
	e := setupAPI(t)
	const email, password = "pk@x.test", "correcthorse12"
	first := registerPerson(t, e, email, password)
	other := signIn(t, e, email, password)
	d := newDevice()

	var added api.FactorAdded
	decodeStatus(t, addPasskey(t, first, d, "My laptop"), 200, &added)
	if added.RecoveryCodes == nil || len(*added.RecoveryCodes) != 10 || len(added.Status.Factors) != 1 ||
		added.Status.Factors[0].Kind != api.FactorKindPasskey || added.Status.Factors[0].Label != "My laptop" {
		t.Fatalf("added: %+v", added)
	}
	// The first factor is a strong check, as for an authenticator app.
	if !added.Status.RecentCheck || len(added.Status.CheckMethods) == 0 || added.Status.CheckMethods[0] != api.TwoFactorMethodPasskey {
		t.Fatalf("status after the first passkey: %+v", added.Status)
	}
	expectStatus(t, other.get("/api/v1/auth/me"), 401, "another browser after a passkey was added")
	mails := e.mailer.to(email)
	if last := mails[len(mails)-1]; !strings.Contains(last.TextBody, "A passkey was added") {
		t.Fatalf("security email: %q", last.TextBody)
	}

	// The next setup excludes the saved passkey, and the server refuses it a second time.
	again := optionsOf(t, first.post("/api/v1/me/two-factor/passkey/setup", nil))
	if !strings.Contains(again, d.credentialID()) {
		t.Fatalf("the setup options do not exclude the saved passkey: %s", again)
	}
	ao, err := virtualwebauthn.ParseAttestationOptions(again)
	if err != nil {
		t.Fatal(err)
	}
	if !d.cred.IsExcludedForAttestation(*ao) {
		t.Fatal("the saved passkey is not excluded")
	}
	wantField(t, first.post("/api/v1/me/two-factor/passkey", obj("credential", d.create(t, again))), 400, "passkey", "the same passkey two times")

	// The password asks for the second factor. The options list only the passkey of the person.
	second := e.client(t, "ptown")
	second.ensureCSRF()
	var challenge api.TwoFactorChallenge
	decodeStatus(t, second.post("/api/v1/auth/login", obj("email", email, "password", password)), 202, &challenge)
	if len(challenge.Methods) != 2 || challenge.Methods[0] != api.TwoFactorMethodPasskey || challenge.Methods[1] != api.TwoFactorMethodRecovery {
		t.Fatalf("challenge: %+v", challenge)
	}
	second.ensureCSRF()
	expectStatus(t, second.post("/api/v1/me/two-factor/passkey/setup", nil), 401, "a pending sign-in cannot add a passkey")
	// A passkey is not a code for the code route.
	wantField(t, second.post("/api/v1/auth/two-factor/sign-in", obj("method", "passkey", "code", "123456")), 400, "method", "passkey as a code")
	opts := optionsOf(t, second.post("/api/v1/auth/two-factor/passkey/options", nil))
	if !strings.Contains(opts, d.credentialID()) || !strings.Contains(opts, `"userVerification":"required"`) {
		t.Fatalf("second-step options: %s", opts)
	}
	var me api.Me
	decodeStatus(t, second.post("/api/v1/auth/two-factor/passkey", obj("credential", d.get(t, opts))), 200, &me)
	if me.Email != email {
		t.Fatalf("me: %+v", me)
	}
	second.ensureCSRF()
	var st api.TwoFactorStatus
	decodeStatus(t, second.get("/api/v1/me/two-factor"), 200, &st)
	if st.SessionStrength != api.StrengthStrong || st.Factors[0].LastUsedAt == nil {
		t.Fatalf("after the second step: %+v", st)
	}

	// A sign-in with only the passkey: the options name no passkey, and the session is strong.
	third := e.client(t, "ptown")
	third.ensureCSRF()
	opts = optionsOf(t, third.post("/api/v1/auth/passkey/options", nil))
	if strings.Contains(opts, "allowCredentials") || !strings.Contains(opts, `"userVerification":"required"`) {
		t.Fatalf("passwordless options: %s", opts)
	}
	cred := d.get(t, opts)
	decodeStatus(t, third.post("/api/v1/auth/passkey", obj("credential", cred)), 200, &me)
	third.ensureCSRF()
	decodeStatus(t, third.get("/api/v1/me/two-factor"), 200, &st)
	if st.SessionStrength != api.StrengthStrong || !st.RecentCheck {
		t.Fatalf("after a passkey sign-in: %+v", st)
	}
	// The same answer a second time: the ceremony was used.
	wantField(t, third.post("/api/v1/auth/passkey", obj("credential", cred)), 400, "passkey", "a used ceremony")

	// A passkey is removed like any factor.
	decodeStatus(t, third.del("/api/v1/me/two-factor/factors/"+st.Factors[0].Id.String()), 200, &st)
	if len(st.Factors) != 0 {
		t.Fatalf("after the removal: %+v", st)
	}
	_, r := passwordlessSignIn(t, e, d)
	wantField(t, r, 401, "passkey", "a removed passkey")
}

// TestPasskeyRefusals checks the checks that the server must never skip.
func TestPasskeyRefusals(t *testing.T) {
	e := setupAPI(t)
	const password = "correcthorse12"
	alice := registerPerson(t, e, "alice@x.test", password)
	bob := registerPerson(t, e, "bob@x.test", password)

	// A passkey without user verification is not saved.
	noUV := newDevice()
	noUV.auth.Options.UserNotVerified = true
	wantField(t, addPasskey(t, alice, noUV, ""), 400, "passkey", "registration without user verification")
	var st api.TwoFactorStatus
	decodeStatus(t, alice.get("/api/v1/me/two-factor"), 200, &st)
	if len(st.Factors) != 0 {
		t.Fatalf("a passkey without user verification was saved: %+v", st)
	}
	// A passkey made for another origin is not saved.
	wrongOrigin := newDevice()
	wrongOrigin.rp.Origin = "https://staging.harbor.app"
	wantField(t, addPasskey(t, alice, wrongOrigin, ""), 400, "passkey", "another origin")
	// A passkey made for another RP ID is not saved.
	wrongRP := newDevice()
	wrongRP.rp = virtualwebauthn.RelyingParty{ID: "app", Name: "x", Origin: "https://harbor.app"}
	wantField(t, addPasskey(t, alice, wrongRP, ""), 400, "passkey", "another RP ID")
	// A label of more than 80 characters is refused.
	tooLong := newDevice()
	wantField(t, addPasskey(t, alice, tooLong, strings.Repeat("x", 81)), 400, "label", "a long label")

	aliceKey, bobKey := newDevice(), newDevice()
	expectStatus(t, addPasskey(t, alice, aliceKey, "Alice"), 200, "alice passkey")
	expectStatus(t, addPasskey(t, bob, bobKey, "Bob"), 200, "bob passkey")

	// The second step of Alice refuses the passkey of Bob.
	c := e.client(t, "ptown")
	c.ensureCSRF()
	expectStatus(t, c.post("/api/v1/auth/login", obj("email", "alice@x.test", "password", password)), 202, "alice password")
	c.ensureCSRF()
	opts := optionsOf(t, c.post("/api/v1/auth/two-factor/passkey/options", nil))
	if strings.Contains(opts, bobKey.credentialID()) {
		t.Fatal("the options of Alice list the passkey of Bob")
	}
	// Answer as if Bob's authenticator were allowed.
	ao, err := virtualwebauthn.ParseAssertionOptions(opts)
	if err != nil {
		t.Fatal(err)
	}
	forged := asObject(t, virtualwebauthn.CreateAssertionResponse(bobKey.rp, bobKey.auth, bobKey.cred, *ao))
	wantField(t, c.post("/api/v1/auth/two-factor/passkey", obj("credential", forged)), 400, "passkey", "the passkey of another person")
	expectStatus(t, c.get("/api/v1/auth/me"), 401, "not signed in after a refused passkey")

	// A sign-in with only a passkey refuses a user handle that is not the owner of the passkey.
	bobHandle := identityOf(t, e, "bob@x.test")
	swapped := newDevice()
	swapped.cred = aliceKey.cred
	swapped.auth.Options.UserHandle = bobHandle[:]
	_, r := passwordlessSignIn(t, e, swapped)
	wantField(t, r, 400, "passkey", "a user handle of another person")

	// A passkey that no person has is refused, and counts toward no lockout.
	_, r = passwordlessSignIn(t, e, newDevice())
	wantField(t, r, 401, "passkey", "an unknown passkey")

	// A sign-in without user verification is refused.
	aliceHandle := identityOf(t, e, "alice@x.test")
	aliceKey.auth.Options.UserHandle = aliceHandle[:]
	aliceKey.auth.Options.UserNotVerified = true
	_, r = passwordlessSignIn(t, e, aliceKey)
	wantField(t, r, 400, "passkey", "a sign-in without user verification")
	aliceKey.auth.Options.UserNotVerified = false

	// A finish without a started ceremony is refused.
	fresh := e.client(t, "ptown")
	fresh.ensureCSRF()
	wantField(t, fresh.post("/api/v1/auth/passkey", obj("credential", map[string]any{"id": "x"})), 400, "passkey", "no ceremony")

	// A ceremony of one kind does not finish another kind: the passwordless options do not
	// finish a recent check.
	cross := d2(t, e, aliceKey)
	wantField(t, cross.post("/api/v1/me/two-factor/passkey/check", obj("credential", aliceKey.get(t, optionsOf(t, cross.post("/api/v1/auth/passkey/options", nil))))), 400, "passkey", "a sign-in ceremony used as a check")

	// A deactivated account cannot sign in with a passkey, as with a password.
	if _, err := e.store.Pool().Exec(t.Context(), `UPDATE identities SET status = 'deactivated' WHERE id = $1`, aliceHandle); err != nil {
		t.Fatal(err)
	}
	_, r = passwordlessSignIn(t, e, aliceKey)
	wantField(t, r, 401, "passkey", "a deactivated account")
}

// d2 signs in a new browser with only the passkey of d.
func d2(t *testing.T, e *env, d *device) *client {
	t.Helper()
	c, r := passwordlessSignIn(t, e, d)
	expectStatus(t, r, 200, "passkey sign-in")
	c.ensureCSRF()
	return c
}

// Failed passkey checks count toward the shared lockout. After five failures even the right
// passkey is refused, and a code is refused too.
func TestPasskeyLockout(t *testing.T) {
	e := setupAPI(t)
	c := registerPerson(t, e, "lock@x.test", "correcthorse12")
	d := newDevice()
	var added api.FactorAdded
	decodeStatus(t, addPasskey(t, c, d, ""), 200, &added)
	handle := identityOf(t, e, "lock@x.test")
	d.auth.Options.UserHandle = handle[:]

	d.auth.Options.UserNotVerified = true
	for i := range 5 {
		_, r := passwordlessSignIn(t, e, d)
		want := 400
		if i == 4 {
			want = 429
		}
		wantField(t, r, want, "passkey", "failed passkey")
	}
	d.auth.Options.UserNotVerified = false
	_, r := passwordlessSignIn(t, e, d)
	wantField(t, r, 429, "passkey", "the right passkey while locked")

	// The lock is shared with the codes of the second step.
	s := e.client(t, "ptown")
	s.ensureCSRF()
	expectStatus(t, s.post("/api/v1/auth/login", obj("email", "lock@x.test", "password", "correcthorse12")), 202, "password")
	s.ensureCSRF()
	expectStatus(t, s.post("/api/v1/auth/two-factor/sign-in", obj("method", "recovery", "code", (*added.RecoveryCodes)[0])), 429, "a recovery code while locked")

	var failed, locked int
	if err := e.store.Pool().QueryRow(t.Context(), `SELECT count(*) FILTER (WHERE action = $1), count(*) FILTER (WHERE action = $2) FROM platform_audit_log WHERE detail->>'identity' = $3`,
		auth.AuditTwoFactorFailed, auth.AuditTwoFactorLocked, handle.String()).Scan(&failed, &locked); err != nil {
		t.Fatal(err)
	}
	if failed < 5 || locked < 1 {
		t.Fatalf("audit: failed %d, locked %d", failed, locked)
	}
}

// The signature count is saved, and a count that goes back is refused.
func TestPasskeySignCount(t *testing.T) {
	e := setupAPI(t)
	c := registerPerson(t, e, "count@x.test", "correcthorse12")
	d := newDevice()
	d.cred.Counter = 5
	expectStatus(t, addPasskey(t, c, d, ""), 200, "add")
	handle := identityOf(t, e, "count@x.test")
	d.auth.Options.UserHandle = handle[:]

	d.cred.Counter = 6
	_, r := passwordlessSignIn(t, e, d)
	expectStatus(t, r, 200, "a higher count")
	var stored int64
	if err := e.store.Pool().QueryRow(t.Context(), `SELECT sign_count FROM identity_factors WHERE identity_id = $1`, handle).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != 6 {
		t.Fatalf("stored count = %d, want 6", stored)
	}
	// The same count again: a copy of the key can exist.
	_, r = passwordlessSignIn(t, e, d)
	var refusal api.ErrorResponse
	decodeStatus(t, r, 400, &refusal)
	if refusal.Field == nil || *refusal.Field != "passkey" || !strings.Contains(refusal.Message, "copy") {
		t.Fatalf("a count that went back: %+v", refusal)
	}
}

// The passkey ceremony expires after 5 minutes, and a passkey check raises an old session to a
// recent strong check.
func TestPasskeyCheckAndExpiry(t *testing.T) {
	e := setupAPI(t)
	blob, err := storage.New(config.Config{StagingDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	clock := compliance.NewService(e.store, blob, e.mailer, "https://harbor.app")
	e.server.SetCompliance(clock)
	now := time.Now()
	clock.SetClock(func() time.Time { return now })

	c := registerPerson(t, e, "check@x.test", "correcthorse12")
	d := newDevice()
	expectStatus(t, addPasskey(t, c, d, ""), 200, "add")

	// Eleven minutes later the check is old: a change needs a new check.
	now = now.Add(11 * time.Minute)
	var st api.TwoFactorStatus
	decodeStatus(t, c.get("/api/v1/me/two-factor"), 200, &st)
	if st.RecentCheck {
		t.Fatalf("the check is still recent: %+v", st)
	}
	wantField(t, c.post("/api/v1/me/two-factor/passkey/setup", nil), 403, "recentCheck", "setup without a recent check")

	// A ceremony that waits more than 5 minutes expires.
	opts := optionsOf(t, c.post("/api/v1/me/two-factor/passkey/check/options", nil))
	now = now.Add(5*time.Minute + time.Second)
	wantField(t, c.post("/api/v1/me/two-factor/passkey/check", obj("credential", d.get(t, opts))), 400, "passkey", "an expired ceremony")

	// A passkey check in time opens the changes.
	opts = optionsOf(t, c.post("/api/v1/me/two-factor/passkey/check/options", nil))
	decodeStatus(t, c.post("/api/v1/me/two-factor/passkey/check", obj("credential", d.get(t, opts))), 200, &st)
	if !st.RecentCheck || st.SessionStrength != api.StrengthStrong {
		t.Fatalf("after a passkey check: %+v", st)
	}
	expectStatus(t, c.post("/api/v1/me/two-factor/passkey/setup", nil), 200, "setup after a passkey check")

	// A second passkey does not give a strong check to a person who had a factor: the check of
	// the session stays the passkey check above.
	second := newDevice()
	var added api.FactorAdded
	decodeStatus(t, addPasskey(t, c, second, "Key 2"), 200, &added)
	if added.RecoveryCodes != nil || len(added.Status.Factors) != 2 {
		t.Fatalf("second passkey: %+v", added)
	}
}

// A super user who signs in as a person cannot add a passkey or pass a passkey check for them.
func TestPasskeyImpersonationCannotAdd(t *testing.T) {
	e := setupAPI(t)
	ctx := t.Context()
	blob, err := storage.New(config.Config{StagingDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	e.server.SetCompliance(compliance.NewService(e.store, blob, e.mailer, "https://harbor.app"))
	owner := registerPerson(t, e, "imp@x.test", "correcthorse12")
	d := newDevice()
	expectStatus(t, addPasskey(t, owner, d, ""), 200, "owner passkey")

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
	ops := e.client(t, "")
	ops.ensureCSRF()
	expectStatus(t, ops.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")), 200, "ops login")
	ops.ensureCSRF()
	expectStatus(t, ops.post("/api/v1/admin/platform/people/"+identityOf(t, e, "imp@x.test").String()+"/impersonate", obj()), 200, "impersonate")
	ops.ensureCSRF()
	expectStatus(t, ops.post("/api/v1/me/two-factor/passkey/setup", nil), 403, "setup during impersonation")
	expectStatus(t, ops.post("/api/v1/me/two-factor/passkey", obj("credential", map[string]any{"id": "x"})), 403, "add during impersonation")
	expectStatus(t, ops.post("/api/v1/me/two-factor/passkey/check/options", nil), 401, "check during impersonation")
}

// A passkey route refuses a body larger than 64 KB before it reads the answer.
func TestPasskeyBodyLimit(t *testing.T) {
	e := setupAPI(t)
	c := e.client(t, "ptown")
	c.ensureCSRF()
	optionsOf(t, c.post("/api/v1/auth/passkey/options", nil))
	var refusal api.ErrorResponse
	decodeStatus(t, c.post("/api/v1/auth/passkey", obj("credential", map[string]any{"id": strings.Repeat("x", 70<<10)})), 400, &refusal)
	if !strings.Contains(refusal.Message, "too large") {
		t.Fatalf("a large body: %+v", refusal)
	}
}

// resetPassword sets a new password through the emailed reset link, as the person does.
func resetPassword(t *testing.T, e *env, email, password string) {
	t.Helper()
	c := e.client(t, "ptown")
	c.ensureCSRF()
	expectStatus(t, c.post("/api/v1/auth/request-password-reset", obj("email", email)), 204, "request reset")
	expectStatus(t, c.post("/api/v1/auth/set-password", obj("token", e.mailer.token(), "password", password)), 204, "set password")
}

// A person who resets the password through the emailed link loses every passkey: a passkey
// signs in alone, so a passkey that someone added with a stolen password must not survive the
// reset (security review of #633, finding 1). The other factors stay.
func TestPasskeysRemovedOnPasswordReset(t *testing.T) {
	e := setupAPI(t)
	const email = "reset@x.test"
	c, _ := registerWithAuthenticator(t, e, email, "correcthorse12")
	d := newDevice()
	expectStatus(t, addPasskey(t, c, d, "Attacker key"), 200, "add passkey")
	// The security email of a new passkey says what to do when the person did not add it.
	mails := e.mailer.to(email)
	if last := mails[len(mails)-1].TextBody; !strings.Contains(last, "reset your password") || !strings.Contains(last, "removes every passkey") {
		t.Fatalf("security email of a new passkey: %q", last)
	}
	handle := identityOf(t, e, email)
	d.auth.Options.UserHandle = handle[:]

	resetPassword(t, e, email, "anotherhorse34")

	_, r := passwordlessSignIn(t, e, d)
	wantField(t, r, 401, "passkey", "a passkey after a password reset")
	var kinds []string
	rows, err := e.store.Pool().Query(t.Context(), `SELECT kind FROM identity_factors WHERE identity_id = $1`, handle)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var k string
		_ = rows.Scan(&k)
		kinds = append(kinds, k)
	}
	rows.Close()
	if len(kinds) != 1 || kinds[0] != "totp" {
		t.Fatalf("factors after the reset: %v", kinds)
	}
	var left int
	if err := e.store.Pool().QueryRow(t.Context(), `SELECT count(*) FROM identity_recovery_codes WHERE identity_id = $1 AND used_at IS NULL`, handle).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 10 {
		t.Fatalf("recovery codes after the reset: %d, want 10 (the authenticator stays)", left)
	}
	var detail string
	if err := e.store.Pool().QueryRow(t.Context(), `SELECT detail::text FROM platform_audit_log WHERE action = $1 AND detail->>'identity' = $2`,
		auth.AuditPasskeysRemovedOnReset, handle.String()).Scan(&detail); err != nil {
		t.Fatalf("audit row: %v", err)
	}
	if !strings.Contains(detail, `"count": 1`) {
		t.Fatalf("audit detail: %s", detail)
	}
	found := false
	for _, m := range e.mailer.to(email) {
		if strings.Contains(m.TextBody, "passkeys were removed") {
			found = true
		}
	}
	if !found {
		t.Fatal("no email says that the passkeys were removed")
	}
}

// When the passkey was the only factor, the reset removes the recovery codes too, and the
// password signs in alone again.
func TestPasswordResetRemovesLastPasskeyAndRecoveryCodes(t *testing.T) {
	e := setupAPI(t)
	const email = "only@x.test"
	c := registerPerson(t, e, email, "correcthorse12")
	expectStatus(t, addPasskey(t, c, newDevice(), ""), 200, "add passkey")
	resetPassword(t, e, email, "anotherhorse34")
	handle := identityOf(t, e, email)
	var factors, codes int
	if err := e.store.Pool().QueryRow(t.Context(), `SELECT (SELECT count(*) FROM identity_factors WHERE identity_id = $1), (SELECT count(*) FROM identity_recovery_codes WHERE identity_id = $1)`, handle).Scan(&factors, &codes); err != nil {
		t.Fatal(err)
	}
	if factors != 0 || codes != 0 {
		t.Fatalf("after the reset: %d factors, %d recovery codes", factors, codes)
	}
	s := e.client(t, "ptown")
	s.ensureCSRF()
	expectStatus(t, s.post("/api/v1/auth/login", obj("email", email, "password", "anotherhorse34")), 200, "password alone")
}

// A user handle that does not name the owner of the passkey is refused before an attempt
// counts, so a stranger who knows a credential id cannot lock the person out (security
// review of #633, finding 2).
func TestPasskeyWrongUserHandleDoesNotCount(t *testing.T) {
	e := setupAPI(t)
	c := registerPerson(t, e, "own@x.test", "correcthorse12")
	d := newDevice()
	expectStatus(t, addPasskey(t, c, d, ""), 200, "add")
	other := uuid.New()
	stranger := newDevice()
	stranger.cred = d.cred
	stranger.auth.Options.UserHandle = other[:]
	for range 6 {
		_, r := passwordlessSignIn(t, e, stranger)
		wantField(t, r, 400, "passkey", "a user handle of nobody")
	}
	var n int
	if err := e.store.Pool().QueryRow(t.Context(), `SELECT count(*) FROM identity_factor_attempts WHERE identity_id = $1 AND (failures > 0 OR locked_until IS NOT NULL)`, identityOf(t, e, "own@x.test")).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("a wrong user handle counted toward the lockout of the owner")
	}
	handle := identityOf(t, e, "own@x.test")
	d.auth.Options.UserHandle = handle[:]
	_, r := passwordlessSignIn(t, e, d)
	expectStatus(t, r, 200, "the owner signs in")
}

// When the account cannot sign in after the second step, the session ends (security review of
// #633, finding 3).
func TestPasskeySecondStepEndsSessionOfInactiveAccount(t *testing.T) {
	e := setupAPI(t)
	const email = "gone@x.test"
	c := registerPerson(t, e, email, "correcthorse12")
	d := newDevice()
	expectStatus(t, addPasskey(t, c, d, ""), 200, "add")
	handle := identityOf(t, e, email)

	s := e.client(t, "ptown")
	s.ensureCSRF()
	expectStatus(t, s.post("/api/v1/auth/login", obj("email", email, "password", "correcthorse12")), 202, "password")
	s.ensureCSRF()
	opts := optionsOf(t, s.post("/api/v1/auth/two-factor/passkey/options", nil))
	if _, err := e.store.Pool().Exec(t.Context(), `UPDATE identities SET status = 'deactivated' WHERE id = $1`, handle); err != nil {
		t.Fatal(err)
	}
	expectStatus(t, s.post("/api/v1/auth/two-factor/passkey", obj("credential", d.get(t, opts))), 401, "an inactive account")
	if _, err := e.store.Pool().Exec(t.Context(), `UPDATE identities SET status = 'active' WHERE id = $1`, handle); err != nil {
		t.Fatal(err)
	}
	expectStatus(t, s.get("/api/v1/auth/me"), 401, "the session after the refusal")
}
