package api_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/applications"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/finance"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/permits"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/platform"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/profile"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
)

// stripeSign produces a valid Stripe-Signature header for a payload: Stripe's
// documented scheme is v1 = HMAC-SHA256(secret, "<timestamp>.<payload>").
func stripeSign(secret string, payload []byte) string {
	ts := time.Now().Unix()
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "%d.%s", ts, payload)
	return fmt.Sprintf("t=%d,v1=%s", ts, hex.EncodeToString(mac.Sum(nil)))
}

// TestStripeWebhookE2E proves both Stripe event destinations' signature gates,
// Accounts v2 state refresh/closure, idempotent replay, and ack-and-ignore arms.
func TestStripeWebhookE2E(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()
	var tid string
	if err := superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug,name) VALUES ('hooktown','Hooktown') RETURNING id`).Scan(&tid); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	if _, err := superPool.Exec(ctx,
		`INSERT INTO tenant_stripe_accounts (tenant_id, stripe_account_id) VALUES ($1,'acct_hook1')`, tid); err != nil {
		t.Fatalf("seed stripe account: %v", err)
	}

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatalf("app pool: %v", err)
	}
	defer appPool.Close()
	sqlDB, err := sql.Open("pgx", testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()

	store := db.NewStore(appPool)
	sessions := auth.NewSessionManager(sqlDB, false)
	authsvc := auth.NewService(store, auth.LogMailer{}, func(base, path, raw string) string { return base + path }, func(slug string) string { return "http://harbor.app/" + slug })
	resolver := tenancy.NewPathResolver(api.NewLookup(store), 0)
	const secret = "whsec_e2e_test"
	fakeStripe := finance.NewFakeProvider()
	newHandlerForProvider := func(webhookSecret, v2WebhookSecret string, provider finance.PaymentProvider) http.Handler {
		srv := api.NewServer(store, authsvc, sessions, spatial.NewService(store),
			applications.NewService(store, auth.LogMailer{}, func(slug string) string { return "http://harbor.app/" + slug }, billing.NewService(store)),
			platform.NewService(store, permits.NewService(store), vessels.NewService(store), profile.NewService(store)),
			permits.NewService(store), billing.NewService(store), vessels.NewService(store), profile.NewService(store),
			testIngestService(t, store), testDocumentsService(t, store),
			finance.NewService(store, provider), "postmark-secret", webhookSecret, v2WebhookSecret)
		return api.NewRouter(srv, resolver, sessions, store, nil, "", "")
	}
	newHandler := func(webhookSecret, v2WebhookSecret string) http.Handler {
		return newHandlerForProvider(webhookSecret, v2WebhookSecret, fakeStripe)
	}
	h := newHandler(secret, "")

	deliver := func(handler http.Handler, path string, payload []byte, sig string) int {
		req := httptest.NewRequest("POST", "http://harbor.app"+path, bytes.NewReader(payload))
		if sig != "" {
			req.Header.Set("Stripe-Signature", sig)
		}
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		return rr.Code
	}

	// Unconfigured secret ⇒ 503, even with a "valid" signature.
	p := []byte(`{"id":"evt_1","object":"event","type":"payout.paid","account":"acct_hook1","data":{"object":{}}}`)
	if c := deliver(newHandler("", ""), "/api/v1/webhooks/stripe", p, stripeSign(secret, p)); c != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured expected 503, got %d", c)
	}

	// Bad or missing signature ⇒ 401.
	if c := deliver(h, "/api/v1/webhooks/stripe", p, stripeSign("whsec_wrong", p)); c != http.StatusUnauthorized {
		t.Fatalf("bad signature expected 401, got %d", c)
	}
	if c := deliver(h, "/api/v1/webhooks/stripe", p, ""); c != http.StatusUnauthorized {
		t.Fatalf("missing signature expected 401, got %d", c)
	}
	if c := deliver(h, "/api/v1/webhooks/stripe", p, stripeSign(secret, p)); c != http.StatusOK {
		t.Fatalf("valid delivery expected 200, got %d", c)
	}
	if c := deliver(h, "/api/v1/webhooks/stripe", p, stripeSign(secret, p)); c != http.StatusOK {
		t.Fatalf("replay expected 200, got %d", c)
	}

	// Accounts v2 uses a separately signed thin-event destination.
	const v2Secret = "whsec_v2_e2e_test"
	v2h := newHandler(secret, v2Secret)
	fakeStripe.Accounts["acct_hook1"] = &finance.Account{
		ID: "acct_hook1", CardPaymentsStatus: finance.CapabilityActive,
		PayoutsStatus: finance.CapabilityActive, BankPaymentsStatus: finance.CapabilityActive,
		FutureRequirementsDue: 1,
	}
	v2Updated := []byte(`{"id":"evt_v2_1","object":"v2.core.event","type":"v2.core.account[configuration.merchant].capability_status_updated","context":"org_123/acct_context","related_object":{"id":"acct_hook1","type":"v2.core.account","url":"/v2/core/accounts/acct_hook1"}}`)
	if c := deliver(newHandler(secret, ""), "/api/v1/webhooks/stripe-v2", v2Updated, stripeSign(v2Secret, v2Updated)); c != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured v2 expected 503, got %d", c)
	}
	if c := deliver(v2h, "/api/v1/webhooks/stripe-v2", v2Updated, stripeSign("whsec_wrong", v2Updated)); c != http.StatusUnauthorized {
		t.Fatalf("bad v2 signature expected 401, got %d", c)
	}
	if c := deliver(v2h, "/api/v1/webhooks/stripe-v2", v2Updated, stripeSign(v2Secret, v2Updated)); c != http.StatusOK {
		t.Fatalf("valid v2 delivery expected 200, got %d", c)
	}
	if c := deliver(newHandlerForProvider(secret, v2Secret, nil), "/api/v1/webhooks/stripe-v2", v2Updated, stripeSign(v2Secret, v2Updated)); c != http.StatusInternalServerError {
		t.Fatalf("known v2 account without API provider expected 500 retry, got %d", c)
	}
	var cardStatus, payoutsStatus string
	var futureDue int
	if err := superPool.QueryRow(ctx,
		`SELECT card_payments_status, payouts_status, future_requirements_due FROM tenant_stripe_accounts WHERE stripe_account_id='acct_hook1'`).
		Scan(&cardStatus, &payoutsStatus, &futureDue); err != nil {
		t.Fatalf("read v2 account state: %v", err)
	}
	if cardStatus != "active" || payoutsStatus != "active" || futureDue != 1 {
		t.Fatalf("v2 state not ingested: card=%s payouts=%s future=%d", cardStatus, payoutsStatus, futureDue)
	}
	// The same refresh stores the bank (ACH) capability.
	var bankStatus string
	if err := superPool.QueryRow(ctx,
		`SELECT bank_payments_status FROM tenant_stripe_accounts WHERE stripe_account_id='acct_hook1'`).Scan(&bankStatus); err != nil {
		t.Fatalf("read v2 bank status: %v", err)
	}
	if bankStatus != "active" {
		t.Fatalf("v2 bank status not ingested: %s", bankStatus)
	}
	if lookup := fakeStripe.LastAccountLookup(); lookup.StripeContext != "org_123/acct_context" || lookup.EventID != "evt_v2_1" {
		t.Fatalf("v2 event lookup context not propagated: %+v", lookup)
	}
	if c := deliver(v2h, "/api/v1/webhooks/stripe-v2", v2Updated, stripeSign(v2Secret, v2Updated)); c != http.StatusOK {
		t.Fatalf("v2 replay expected 200, got %d", c)
	}
	fakeStripe.SetGetAccountError(errors.New("temporary Stripe outage"))
	if c := deliver(v2h, "/api/v1/webhooks/stripe-v2", v2Updated, stripeSign(v2Secret, v2Updated)); c != http.StatusInternalServerError {
		t.Fatalf("v2 refresh failure expected 500 retry, got %d", c)
	}
	fakeStripe.SetGetAccountError(nil)
	unknownV2 := []byte(`{"id":"evt_v2_unknown","object":"v2.core.event","type":"v2.core.account.updated","related_object":{"id":"acct_nobody","type":"v2.core.account","url":"/v2/core/accounts/acct_nobody"}}`)
	if c := deliver(v2h, "/api/v1/webhooks/stripe-v2", unknownV2, stripeSign(v2Secret, unknownV2)); c != http.StatusOK {
		t.Fatalf("unknown v2 account expected 200, got %d", c)
	}
	closedV2 := []byte(`{"id":"evt_v2_closed","object":"v2.core.event","type":"v2.core.account.closed","related_object":{"id":"acct_hook1","type":"v2.core.account","url":"/v2/core/accounts/acct_hook1"}}`)
	if c := deliver(v2h, "/api/v1/webhooks/stripe-v2", closedV2, stripeSign(v2Secret, closedV2)); c != http.StatusOK {
		t.Fatalf("closed v2 account expected 200, got %d", c)
	}
	var closed bool
	if err := superPool.QueryRow(ctx, `SELECT closed, bank_payments_status FROM tenant_stripe_accounts WHERE stripe_account_id='acct_hook1'`).Scan(&closed, &bankStatus); err != nil || !closed || bankStatus != "restricted" {
		t.Fatalf("closed v2 account not persisted: closed=%t bank=%s err=%v", closed, bankStatus, err)
	}
	// Account closure is terminal. A stale open snapshot that was retrieved just
	// before the close event must not reopen checkout when it persists afterward.
	fakeStripe.SetAccountState("acct_hook1", finance.CapabilityActive, finance.CapabilityActive, 0, 0, false)
	staleUpdated := []byte(`{"id":"evt_v2_stale","object":"v2.core.event","type":"v2.core.account.updated","related_object":{"id":"acct_hook1","type":"v2.core.account","url":"/v2/core/accounts/acct_hook1"}}`)
	if c := deliver(v2h, "/api/v1/webhooks/stripe-v2", staleUpdated, stripeSign(v2Secret, staleUpdated)); c != http.StatusOK {
		t.Fatalf("stale v2 update expected 200, got %d", c)
	}
	if err := superPool.QueryRow(ctx,
		`SELECT card_payments_status,payouts_status,closed FROM tenant_stripe_accounts WHERE stripe_account_id='acct_hook1'`).
		Scan(&cardStatus, &payoutsStatus, &closed); err != nil || !closed || cardStatus != "restricted" || payoutsStatus != "restricted" {
		t.Fatalf("stale refresh reopened closed account: card=%s payouts=%s closed=%t err=%v", cardStatus, payoutsStatus, closed, err)
	}

	completed := func(acct string) []byte {
		return fmt.Appendf(nil,
			`{"id":"evt_complete","object":"event","type":"checkout.session.completed","account":%q,"data":{"object":{"id":"cs_lookup","payment_intent":"pi_lookup","payment_status":"paid","amount_total":100,"currency":"usd","metadata":{}}}}`,
			acct)
	}
	unknownPayment := completed("acct_nobody")
	if c := deliver(h, "/api/v1/webhooks/stripe", unknownPayment, stripeSign(secret, unknownPayment)); c != http.StatusOK {
		t.Fatalf("unknown payment account expected 200 ack, got %d", c)
	}
	// A database outage is not an unknown account. Return 500 so Stripe retries rather
	// than permanently discarding a money event.
	appPool.Close()
	lookupFailure := completed("acct_hook1")
	if c := deliver(h, "/api/v1/webhooks/stripe", lookupFailure, stripeSign(secret, lookupFailure)); c != http.StatusInternalServerError {
		t.Fatalf("account lookup failure expected 500 retry, got %d", c)
	}
}
