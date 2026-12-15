package api_test

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/finance"
)

// TestGLCodeRegistryE2E exercises the GL-code registry: find-or-create semantics,
// listing, renaming (which propagates to permit types via the FK), collisions, and
// the admin guard.
func TestGLCodeRegistryE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	type glResp struct {
		Id          string `json:"id"`
		Code        string `json:"code"`
		Description string `json:"description"`
		Active      bool   `json:"active"`
	}

	// --- create with a description ---
	var kayak glResp
	decode(t, admin.post("/api/v1/admin/gl-codes", obj("code", "4200-KAYAK", "description", "Kayak fees")), &kayak)
	if kayak.Id == "" || kayak.Code != "4200-KAYAK" || kayak.Description != "Kayak fees" || !kayak.Active {
		t.Fatalf("create gl code: %+v", kayak)
	}

	// --- find-or-create: same code again (no description) returns the SAME row,
	// description preserved ---
	var again glResp
	decode(t, admin.post("/api/v1/admin/gl-codes", obj("code", "4200-KAYAK")), &again)
	if again.Id != kayak.Id || again.Description != "Kayak fees" {
		t.Fatalf("find-or-create should return the existing row: %+v vs %+v", again, kayak)
	}

	// --- empty code -> 400 ---
	if c := admin.post("/api/v1/admin/gl-codes", obj("code", "  ")).StatusCode; c != 400 {
		t.Fatalf("empty code expected 400, got %d", c)
	}

	// --- list is ordered by code and includes the seeded mooring code ---
	var list []glResp
	decode(t, admin.get("/api/v1/admin/gl-codes"), &list)
	if len(list) < 2 {
		t.Fatalf("expected at least 2 registry rows, got %d", len(list))
	}
	for i := 1; i < len(list); i++ {
		if list[i-1].Code > list[i].Code {
			t.Fatalf("list not ordered by code: %q > %q", list[i-1].Code, list[i].Code)
		}
	}
	foundMooring := false
	for _, g := range list {
		if g.Code == "4000-MOORING" {
			foundMooring = true
		}
	}
	if !foundMooring {
		t.Fatal("seeded 4000-MOORING registry entry missing from list")
	}

	// --- a permit type referencing the entry resolves its code text ---
	var pt struct {
		Id     string `json:"id"`
		GlCode string `json:"glCode"`
	}
	decode(t, admin.post("/api/v1/admin/permit-types", obj(
		// Inactive, so the code can be deactivated below (an active type would block it).
		"name", "Kayak rack GL", "priceCents", 100, "glCodeId", kayak.Id, "active", false,
		"billingPeriod", "annual", "spatialMode", "none",
	)), &pt)
	if pt.GlCode != "4200-KAYAK" {
		t.Fatalf("permit type should resolve glCode text: %+v", pt)
	}

	// --- rename propagates to the permit type (FK, resolved at read) ---
	var renamed glResp
	r := putJSON(admin, "/api/v1/admin/gl-codes/"+kayak.Id, obj("code", "4210-KAYAK"))
	if r.StatusCode != 200 {
		t.Fatalf("rename gl code: %d", r.StatusCode)
	}
	decode(t, r, &renamed)
	if renamed.Code != "4210-KAYAK" || renamed.Description != "Kayak fees" {
		t.Fatalf("rename: %+v", renamed)
	}
	var types []struct {
		Id     string `json:"id"`
		GlCode string `json:"glCode"`
	}
	decode(t, admin.get("/api/v1/admin/permit-types"), &types)
	found := false
	for _, x := range types {
		if x.Id == pt.Id {
			found = true
			if x.GlCode != "4210-KAYAK" {
				t.Fatalf("rename did not propagate to permit type: %+v", x)
			}
		}
	}
	if !found {
		t.Fatal("created permit type missing from list")
	}

	// --- rename onto another existing code -> 409; unknown id -> 404; deactivate works ---
	if c := putJSON(admin, "/api/v1/admin/gl-codes/"+kayak.Id, obj("code", "4000-MOORING")).StatusCode; c != 409 {
		t.Fatalf("duplicate rename expected 409, got %d", c)
	}
	if c := putJSON(admin, "/api/v1/admin/gl-codes/"+uuid.NewString(), obj("code", "9999-X")).StatusCode; c != 404 {
		t.Fatalf("unknown id expected 404, got %d", c)
	}
	var off glResp
	r = putJSON(admin, "/api/v1/admin/gl-codes/"+kayak.Id, obj("active", false))
	if r.StatusCode != 200 {
		t.Fatalf("deactivate: %d", r.StatusCode)
	}
	decode(t, r, &off)
	if off.Active || off.Code != "4210-KAYAK" {
		t.Fatalf("deactivate should keep code, flip active: %+v", off)
	}
	// Re-creating a deactivated code reactivates it (find-or-create, never a dead end).
	var revived glResp
	decode(t, admin.post("/api/v1/admin/gl-codes", obj("code", "4210-KAYAK")), &revived)
	if revived.Id != kayak.Id || !revived.Active {
		t.Fatalf("find-or-create should reactivate: %+v", revived)
	}

	// --- non-admin -> 403 ---
	user := e.client(t, ptown)
	user.ensureCSRF()
	user.post("/api/v1/auth/register", obj("email", "glplain@x.test", "password", "supersecret12"))
	if r := user.get("/api/v1/admin/gl-codes"); r.StatusCode != 403 {
		t.Fatalf("non-admin list expected 403, got %d", r.StatusCode)
	}
	if r := user.post("/api/v1/admin/gl-codes", obj("code", "HACK")); r.StatusCode != 403 {
		t.Fatalf("non-admin create expected 403, got %d", r.StatusCode)
	}
}

// TestFinanceSettingsE2E covers the convenience-fee settings round-trip: defaults
// before any save, pass_through validation (needs a GL code), and the resolved fee
// GL text on reads.
func TestFinanceSettingsE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	type settings struct {
		Mode       string  `json:"convenienceFeeMode"`
		PercentBp  int     `json:"convenienceFeePercentBp"`
		FixedCents int     `json:"convenienceFeeFixedCents"`
		GlCodeId   *string `json:"convenienceFeeGlCodeId"`
		GlCode     *string `json:"convenienceFeeGlCode"`
		AchBp      int     `json:"achFeePercentBp"`
		AchFixed   int     `json:"achFeeFixedCents"`
		AchCap     int     `json:"achFeeCapCents"`
		Cap        *int    `json:"contributionCapCents"`
	}

	// Defaults before any save.
	var got settings
	decode(t, admin.get("/api/v1/admin/finance-settings"), &got)
	if got.Mode != "absorb" || got.PercentBp != 290 || got.FixedCents != 30 || got.GlCodeId != nil ||
		got.AchBp != 80 || got.AchFixed != 0 || got.AchCap != 500 || got.Cap != nil {
		t.Fatalf("defaults: %+v", got)
	}

	// pass_through without a GL code -> 400.
	if c := putJSON(admin, "/api/v1/admin/finance-settings", obj(
		"convenienceFeeMode", "pass_through", "convenienceFeePercentBp", 290, "convenienceFeeFixedCents", 30,
	)).StatusCode; c != 400 {
		t.Fatalf("pass_through without GL expected 400, got %d", c)
	}
	// Bad mode / negative values -> 400.
	if c := putJSON(admin, "/api/v1/admin/finance-settings", obj(
		"convenienceFeeMode", "split", "convenienceFeePercentBp", 290, "convenienceFeeFixedCents", 30,
	)).StatusCode; c != 400 {
		t.Fatalf("bad mode expected 400, got %d", c)
	}
	if c := putJSON(admin, "/api/v1/admin/finance-settings", obj(
		"convenienceFeeMode", "absorb", "convenienceFeePercentBp", -1, "convenienceFeeFixedCents", 30,
	)).StatusCode; c != 400 {
		t.Fatalf("negative percent expected 400, got %d", c)
	}

	// Valid pass_through save echoes the resolved GL code text.
	feeGL := glCodeID(t, admin, "4700-CCFEE")
	var saved settings
	r := putJSON(admin, "/api/v1/admin/finance-settings", obj(
		"convenienceFeeMode", "pass_through", "convenienceFeePercentBp", 300, "convenienceFeeFixedCents", 25,
		"convenienceFeeGlCodeId", feeGL,
	))
	if r.StatusCode != 200 {
		t.Fatalf("save settings: %d", r.StatusCode)
	}
	decode(t, r, &saved)
	if saved.Mode != "pass_through" || saved.PercentBp != 300 || saved.FixedCents != 25 ||
		saved.GlCodeId == nil || *saved.GlCodeId != feeGL || saved.GlCode == nil || *saved.GlCode != "4700-CCFEE" {
		t.Fatalf("saved settings: %+v", saved)
	}

	// GET round-trips the saved row.
	decode(t, admin.get("/api/v1/admin/finance-settings"), &got)
	if got.Mode != "pass_through" || got.PercentBp != 300 || got.FixedCents != 25 {
		t.Fatalf("round-trip: %+v", got)
	}

	// The bank fee and the cap on what the town covers round-trip. A cap of 0 (the town
	// covers nothing) stays 0; it is not the same as null (the town covers everything).
	for _, capVal := range []any{0, 1000} {
		r = putJSON(admin, "/api/v1/admin/finance-settings", obj(
			"convenienceFeeMode", "absorb", "convenienceFeePercentBp", 290, "convenienceFeeFixedCents", 30,
			"convenienceFeeGlCodeId", feeGL,
			"achFeePercentBp", 90, "achFeeFixedCents", 5, "achFeeCapCents", 600, "contributionCapCents", capVal,
		))
		if r.StatusCode != 200 {
			t.Fatalf("save cap %v: %d", capVal, r.StatusCode)
		}
		decode(t, admin.get("/api/v1/admin/finance-settings"), &got)
		if got.AchBp != 90 || got.AchFixed != 5 || got.AchCap != 600 || got.Cap == nil || *got.Cap != capVal.(int) {
			t.Fatalf("cap %v round-trip: %+v", capVal, got)
		}
	}
	// null clears the cap: the town covers the whole fee again, and needs no fee GL code.
	r = putJSON(admin, "/api/v1/admin/finance-settings", obj(
		"convenienceFeeMode", "absorb", "convenienceFeePercentBp", 290, "convenienceFeeFixedCents", 30,
		"achFeePercentBp", 80, "achFeeFixedCents", 0, "achFeeCapCents", 500, "contributionCapCents", nil,
	))
	if r.StatusCode != 200 {
		t.Fatalf("save null cap: %d", r.StatusCode)
	}
	var cleared settings // a fresh value: a null cap is omitted from the response
	decode(t, admin.get("/api/v1/admin/finance-settings"), &cleared)
	if cleared.Cap != nil {
		t.Fatalf("null cap must stay null: %+v", cleared)
	}

	// Validation names the field that is wrong.
	for _, bad := range []struct {
		field string
		body  map[string]any
	}{
		{"achFeePercentBp", obj("achFeePercentBp", -1)},
		{"achFeePercentBp", obj("achFeePercentBp", 10000)},
		{"achFeeFixedCents", obj("achFeeFixedCents", -1)},
		{"achFeeCapCents", obj("achFeeCapCents", -1)},
		{"contributionCapCents", obj("contributionCapCents", -1, "convenienceFeeGlCodeId", feeGL)},
		{"convenienceFeeGlCodeId", obj("contributionCapCents", 1000)},
		{"convenienceFeePercentBp", obj("convenienceFeePercentBp", 10000)},
	} {
		body := obj("convenienceFeeMode", "absorb", "convenienceFeePercentBp", 290, "convenienceFeeFixedCents", 30,
			"achFeePercentBp", 80, "achFeeFixedCents", 0, "achFeeCapCents", 500)
		maps.Copy(body, bad.body)
		r := putJSON(admin, "/api/v1/admin/finance-settings", body)
		if r.StatusCode != 400 {
			t.Fatalf("%v: expected 400, got %d", bad.body, r.StatusCode)
		}
		var er struct {
			Message string  `json:"message"`
			Field   *string `json:"field"`
		}
		decode(t, r, &er)
		if er.Field == nil || *er.Field != bad.field || er.Message == "" {
			t.Fatalf("%v: expected field %s, got %+v", bad.body, bad.field, er)
		}
	}

	// Non-admin -> 403.
	user := e.client(t, ptown)
	user.ensureCSRF()
	user.post("/api/v1/auth/register", obj("email", "finplain@x.test", "password", "supersecret12"))
	if r := user.get("/api/v1/admin/finance-settings"); r.StatusCode != 403 {
		t.Fatalf("non-admin settings expected 403, got %d", r.StatusCode)
	}
}

// TestStripeConnectE2E covers onboarding against the FakeProvider: a lost create
// response is safe to retry even after mutable tenant details change, connect creates
// the account once, and status refreshes provider state and persists it.
func TestStripeConnectE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	type status struct {
		Configured            bool   `json:"configured"`
		Connected             bool   `json:"connected"`
		CanAcceptPayments     bool   `json:"canAcceptPayments"`
		Readiness             string `json:"readiness"`
		CardPaymentsStatus    string `json:"cardPaymentsStatus"`
		PayoutsStatus         string `json:"payoutsStatus"`
		BankPaymentsStatus    string `json:"bankPaymentsStatus"`
		BankMethodEnabled     bool   `json:"bankMethodEnabled"`
		CanAcceptBankPayments bool   `json:"canAcceptBankPayments"`
		RequirementsDue       int    `json:"requirementsDue"`
		FutureRequirementsDue int    `json:"futureRequirementsDue"`
	}

	// Bank payments need a connected account first: 409 before connecting.
	if r := admin.post("/api/v1/admin/finance/bank-payments", obj()); r.StatusCode != 409 {
		t.Fatalf("bank payments before connect expected 409, got %d", r.StatusCode)
	}

	// Before connecting: configured (the test server has a provider), not connected.
	var st status
	decode(t, admin.get("/api/v1/admin/finance/status"), &st)
	if !st.Configured || st.Connected {
		t.Fatalf("pre-connect status: %+v", st)
	}

	// Creating the account requires an explicit municipal contact email. It is NEVER
	// defaulted from the signed-in admin: it becomes the town's Stripe sign-in identity
	// and PierKeeper cannot change it afterward.
	if r := admin.post("/api/v1/admin/finance/connect", obj()); r.StatusCode != 400 {
		t.Fatalf("connect without a contact email expected 400, got %d", r.StatusCode)
	}
	// NB: a display-name form ("Town <finance@town.gov>") is NOT rejected here — the
	// generated openapi_types.Email unmarshals to the parsed addr-spec, so the service
	// only ever sees the bare address. validContactEmail still rejects that form for
	// any direct (non-HTTP) caller; see its unit test.
	for _, bad := range []string{"", "   ", "not-an-email", "a@b", "a@b.c, d@e.f"} {
		if r := admin.post("/api/v1/admin/finance/connect", obj("contactEmail", bad)); r.StatusCode != 400 {
			t.Fatalf("connect with contactEmail %q expected 400, got %d", bad, r.StatusCode)
		}
	}
	var intents int
	if err := e.superPool.QueryRow(context.Background(),
		`SELECT count(*) FROM tenant_stripe_account_creation_intents WHERE tenant_id=$1`, e.tenantID).Scan(&intents); err != nil {
		t.Fatalf("count intents after refusals: %v", err)
	}
	if intents != 0 {
		t.Fatalf("a refused connect must not freeze an intent, got %d", intents)
	}
	if len(e.fakeStripe.AccountRequests) != 0 {
		t.Fatalf("a refused connect must not call Stripe: %d", len(e.fakeStripe.AccountRequests))
	}

	// The deliberate municipal address — deliberately NOT the admin's own login.
	const townEmail = "finance@provincetown.example.gov"
	if townEmail == e.adminEmail {
		t.Fatal("test must use an address distinct from the admin's login")
	}

	// Simulate Stripe creating the account while its response is lost. The first
	// request must retain a durable creation intent, not a local account mapping.
	e.fakeStripe.FailNextAccountResponse(errors.New("response lost after account creation"))
	if r := admin.post("/api/v1/admin/finance/connect", obj("contactEmail", townEmail)); r.StatusCode != 500 {
		t.Fatalf("lost create response expected 500, got %d", r.StatusCode)
	}
	var frozenName, frozenEmail string
	if err := e.superPool.QueryRow(context.Background(),
		`SELECT municipality_name, contact_email FROM tenant_stripe_account_creation_intents WHERE tenant_id=$1`, e.tenantID).
		Scan(&frozenName, &frozenEmail); err != nil {
		t.Fatalf("durable account creation intent: %v", err)
	}
	if frozenName != "Provincetown" || frozenEmail != townEmail {
		t.Fatalf("frozen creation fields = %q, %q", frozenName, frozenEmail)
	}
	if frozenEmail == e.adminEmail {
		t.Fatal("the contact email must never be inferred from the signed-in admin")
	}
	if _, err := e.superPool.Exec(context.Background(),
		`UPDATE tenants SET name='Renamed after Stripe response loss' WHERE id=$1`, e.tenantID); err != nil {
		t.Fatalf("rename tenant between retries: %v", err)
	}

	// Retrying uses the frozen parameters with the stable idempotency key, recovers
	// the original Accounts v2 merchant, and returns a embedded onboarding secret.
	var conn struct {
		ClientSecret string `json:"clientSecret"`
	}
	// Even if the retry carries a DIFFERENT email, the frozen intent wins — the
	// idempotency key must address an identical request.
	response := admin.post("/api/v1/admin/finance/connect", obj("contactEmail", "someone-else@example.gov"))
	if response.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("onboarding credentials must not be cached")
	}
	decode(t, response, &conn)
	if conn.ClientSecret == "" {
		t.Fatalf("connect returned no client secret")
	}
	var acctID string
	if err := e.superPool.QueryRow(context.Background(),
		`SELECT stripe_account_id FROM tenant_stripe_accounts WHERE tenant_id=$1`, e.tenantID).Scan(&acctID); err != nil {
		t.Fatalf("account row: %v", err)
	}
	if acctID == "" {
		t.Fatal("connect should insert a tenant_stripe_accounts row")
	}
	if len(e.fakeStripe.AccountRequests) != 1 {
		t.Fatalf("account create calls: %d", len(e.fakeStripe.AccountRequests))
	}
	created := e.fakeStripe.AccountRequests[0]
	if created.MunicipalityName != frozenName || created.ContactEmail != frozenEmail ||
		created.TenantID != e.tenantID.String() {
		t.Fatalf("account create identity: %+v", created)
	}
	// The key identifies THIS attempt, not the municipality. What must hold is that a
	// retry of the same attempt sends the SAME key, so Stripe replays the first account
	// instead of creating a second one. (A key fixed per municipality also held that, but
	// then refused a later attempt with a different email — see the disconnect e2e.)
	if !strings.HasPrefix(created.IdempotencyKey, "hm-connect-account:") {
		t.Fatalf("unexpected idempotency key %q", created.IdempotencyKey)
	}
	if attempt := attemptIDFor(t, e); attempt != "" {
		t.Fatalf("a successful create must delete the intent, still had attempt %s", attempt)
	}
	var n int
	if err := e.superPool.QueryRow(context.Background(),
		`SELECT count(*) FROM tenant_stripe_account_creation_intents WHERE tenant_id=$1`, e.tenantID).Scan(&n); err != nil {
		t.Fatalf("count account creation intents: %v", err)
	}
	if n != 0 {
		t.Fatalf("successful recovery must delete the creation intent, got %d", n)
	}

	// A second connect reuses the SAME account. The embedded component's session
	// refresh posts an EMPTY body, which must succeed now that the account exists.
	decode(t, admin.post("/api/v1/admin/finance/connect", obj()), &conn)
	if conn.ClientSecret == "" {
		t.Fatal("session refresh with no body must return a secret once connected")
	}
	if err := e.superPool.QueryRow(context.Background(),
		`SELECT count(*) FROM tenant_stripe_accounts WHERE tenant_id=$1`, e.tenantID).Scan(&n); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	if n != 1 {
		t.Fatalf("second connect must reuse the account, got %d rows", n)
	}
	if len(e.fakeStripe.AccountRequests) != 1 {
		t.Fatalf("second connect should not recreate the Stripe account: %d calls", len(e.fakeStripe.AccountRequests))
	}

	// Simulate Stripe-side onboarding completing; status refreshes AND persists.
	e.fakeStripe.SetFlags(acctID, true, true)
	decode(t, admin.get("/api/v1/admin/finance/status"), &st)
	if !st.Connected || !st.CanAcceptPayments || st.Readiness != finance.ReadinessReady ||
		st.CardPaymentsStatus != finance.CapabilityActive || st.PayoutsStatus != finance.CapabilityActive {
		t.Fatalf("post-onboarding status: %+v", st)
	}
	var cardStatus, payoutsStatus string
	if err := e.superPool.QueryRow(context.Background(),
		`SELECT card_payments_status, payouts_status FROM tenant_stripe_accounts WHERE tenant_id=$1`, e.tenantID).
		Scan(&cardStatus, &payoutsStatus); err != nil {
		t.Fatalf("read persisted flags: %v", err)
	}
	if cardStatus != finance.CapabilityActive || payoutsStatus != finance.CapabilityActive {
		t.Fatal("status refresh should persist the provider flags")
	}

	// Bank (ACH) payments. An account made before bank payments existed reports unknown;
	// the admin asks Stripe for them, and the status is refreshed and stored. Readiness
	// stays about cards the whole time.
	e.fakeStripe.SetBankPaymentsStatus(acctID, finance.CapabilityUnknown)
	decode(t, admin.get("/api/v1/admin/finance/status"), &st)
	if st.BankPaymentsStatus != finance.CapabilityUnknown || st.CanAcceptBankPayments || st.Readiness != finance.ReadinessReady {
		t.Fatalf("bank not requested yet: %+v", st)
	}
	r := admin.post("/api/v1/admin/finance/bank-payments", obj())
	if r.StatusCode != 200 {
		t.Fatalf("request bank payments expected 200, got %d", r.StatusCode)
	}
	decode(t, r, &st)
	if st.BankPaymentsStatus != finance.CapabilityPending || st.CanAcceptBankPayments || st.Readiness != finance.ReadinessReady {
		t.Fatalf("after requesting bank payments: %+v", st)
	}
	var bankStatus string
	if err := e.superPool.QueryRow(context.Background(),
		`SELECT bank_payments_status FROM tenant_stripe_accounts WHERE tenant_id=$1`, e.tenantID).Scan(&bankStatus); err != nil {
		t.Fatalf("read bank status: %v", err)
	}
	if bankStatus != finance.CapabilityPending {
		t.Fatalf("bank status not persisted: %s", bankStatus)
	}
	// Pressing it again is safe (idempotent at Stripe).
	if r := admin.post("/api/v1/admin/finance/bank-payments", obj()); r.StatusCode != 200 {
		t.Fatalf("repeat bank request expected 200, got %d", r.StatusCode)
	}
	e.fakeStripe.SetBankPaymentsStatus(acctID, finance.CapabilityActive)
	decode(t, admin.get("/api/v1/admin/finance/status"), &st)
	if st.BankPaymentsStatus != finance.CapabilityActive || !st.BankMethodEnabled || !st.CanAcceptBankPayments {
		t.Fatalf("active bank payments: %+v", st)
	}

	// The town turns bank off in its own Stripe Dashboard. The next status refresh shows
	// it, and bank payments stop being offered although the capability stays active.
	e.fakeStripe.SetBankMethodEnabled(acctID, false)
	decode(t, admin.get("/api/v1/admin/finance/status"), &st)
	if st.BankPaymentsStatus != finance.CapabilityActive || st.BankMethodEnabled || st.CanAcceptBankPayments || st.Readiness != finance.ReadinessReady {
		t.Fatalf("method turned off in Stripe settings: %+v", st)
	}
	// If Stripe refuses to switch it on, the administrator is told (the handler error).
	e.fakeStripe.SetEnableBankMethodError(errors.New("stripe: configuration update refused"))
	if r := admin.post("/api/v1/admin/finance/bank-payments", obj()); r.StatusCode == 200 {
		t.Fatal("a failed method update must not report success")
	}
	e.fakeStripe.SetEnableBankMethodError(nil)
	r = admin.post("/api/v1/admin/finance/bank-payments", obj())
	if r.StatusCode != 200 {
		t.Fatalf("enable bank payments: %d", r.StatusCode)
	}
	decode(t, r, &st)
	if !st.BankMethodEnabled || !st.CanAcceptBankPayments {
		t.Fatalf("Enable bank payments must turn the method on: %+v", st)
	}

	// Non-admin -> 403.
	user := e.client(t, ptown)
	user.ensureCSRF()
	user.post("/api/v1/auth/register", obj("email", "connplain@x.test", "password", "supersecret12"))
	if r := user.post("/api/v1/admin/finance/connect", obj()); r.StatusCode != 403 {
		t.Fatalf("non-admin connect expected 403, got %d", r.StatusCode)
	}
	if r := user.post("/api/v1/admin/finance/bank-payments", obj()); r.StatusCode != 403 {
		t.Fatalf("non-admin bank payments expected 403, got %d", r.StatusCode)
	}
}

// Once the Accounts v2 idempotency window has elapsed, PierKeeper cannot
// know whether Stripe created the account after a lost response. Reusing the
// key could create a duplicate, so an unresolved intent must stop before any
// provider call and remain available for operator reconciliation.
func TestStripeConnectExpiredCreationIntentFailsClosed(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	// One day past the 30-day window. A seed of exactly 30 days sits on the boundary: the
	// database clock writes it and the Go clock checks it, so a database clock that runs
	// ahead by one second made the intent look unexpired.
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO tenant_stripe_account_creation_intents
		    (tenant_id, municipality_name, contact_email, created_at)
		VALUES ($1, 'Provincetown', $2, now() - interval '31 days')`,
		e.tenantID, e.adminEmail); err != nil {
		t.Fatalf("seed expired creation intent: %v", err)
	}

	svc := finance.NewService(e.store, e.fakeStripe)
	_, err := svc.Connect(ctx, e.tenantID, "Changed Town", "changed-admin@example.test")
	if !errors.Is(err, finance.ErrAccountCreationIntentExpired) {
		t.Fatalf("connect error = %v, want ErrAccountCreationIntentExpired", err)
	}
	if len(e.fakeStripe.AccountRequests) != 0 {
		t.Fatalf("expired intent must fail before provider create, got %d calls", len(e.fakeStripe.AccountRequests))
	}
	var intentCount int
	if err := e.superPool.QueryRow(ctx,
		`SELECT count(*) FROM tenant_stripe_account_creation_intents WHERE tenant_id=$1`, e.tenantID).
		Scan(&intentCount); err != nil {
		t.Fatalf("count expired creation intents: %v", err)
	}
	if intentCount != 1 {
		t.Fatalf("expired intent must remain for reconciliation, got %d rows", intentCount)
	}
}

// attemptIDFor returns the municipality's pending account-creation attempt id, or "" when
// no attempt is pending.
func attemptIDFor(t *testing.T, e *mapEnv) string {
	t.Helper()
	var id string
	err := e.superPool.QueryRow(context.Background(),
		`SELECT attempt_id::text FROM tenant_stripe_account_creation_intents WHERE tenant_id=$1`,
		e.tenantID).Scan(&id)
	if err != nil {
		return ""
	}
	return id
}
