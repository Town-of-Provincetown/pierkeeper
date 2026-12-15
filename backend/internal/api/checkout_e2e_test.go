package api_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/finance"
)

// TestCheckoutE2E drives the whole online-payment loop against the FakeProvider: session
// creation on the connected account, the pass-through convenience fee (including the
// restart case that would otherwise charge a fee on a fee), webhook settlement and its
// idempotency, abandonment teardown, and refunds (card + offline + dashboard-initiated).
func TestCheckoutE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	ctx := context.Background()

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	type permitType struct {
		ID     string `json:"id"`
		Fields []struct {
			ID string `json:"id"`
		} `json:"fields"`
	}
	mkPricedType := func(name, gl string, price int) permitType {
		var pt permitType
		decode(t, admin.post("/api/v1/admin/permit-types", obj(
			"name", name, "priceCents", price, "glCodeId", glCodeID(t, admin, gl), "active", true,
			"billingPeriod", "seasonal", "spatialMode", "none",
			"fields", []any{obj("label", "Notes", "type", "text", "requirement", "required_to_submit")},
		)), &pt)
		if pt.ID == "" {
			t.Fatalf("create type %s: %+v", name, pt)
		}
		return pt
	}
	mkUser := func(email string) *client {
		c := e.client(t, ptown)
		c.ensureCSRF()
		if r := c.post("/api/v1/auth/register", obj("email", email, "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
			t.Fatalf("register %s: %d", email, r.StatusCode)
		}
		completeProfile(t, c)
		return c
	}
	// grantTo applies for pt as c and grants it, returning the resulting open invoice.
	type apiInvoice struct {
		ID           string `json:"id"`
		Reference    string `json:"reference"`
		Status       string `json:"status"`
		TotalCents   int    `json:"totalCents"`
		BalanceCents int    `json:"balanceCents"`
		Payable      bool   `json:"payable"`
		Payments     []struct {
			ID          string  `json:"id"`
			AmountCents int     `json:"amountCents"`
			Method      string  `json:"method"`
			Status      string  `json:"status"`
			Reference   string  `json:"reference"`
			CardBrand   *string `json:"cardBrand"`
			CardLast4   *string `json:"cardLast4"`
			CreatedAt   *string `json:"createdAt"`
			AchFailedAt *string `json:"achFailedAt"`
			Charges     []struct {
				ID               string `json:"id"`
				InvoiceID        string `json:"invoiceId"`
				InvoiceReference string `json:"invoiceReference"`
				Description      string `json:"description"`
				AmountCents      int    `json:"amountCents"`
			} `json:"charges"`
		} `json:"payments"`
		Charges []struct {
			ID          string  `json:"id"`
			Kind        string  `json:"kind"`
			Description string  `json:"description"`
			AmountCents int     `json:"amountCents"`
			GlCode      string  `json:"glCode"`
			Status      string  `json:"status"`
			Method      string  `json:"method"`
			PaymentID   *string `json:"paymentId"`
			CardLast4   *string `json:"cardLast4"`
		} `json:"charges"`
	}
	// reraised counts the owed lines a refund put back on an invoice: owed and not yet tied
	// to a payment. A refund that leaves the permit active re-raises the permit fee this way.
	reraised := func(inv apiInvoice) int {
		n := 0
		for _, c := range inv.Charges {
			if c.Status == "owed" && c.PaymentID == nil {
				n++
			}
		}
		return n
	}
	grantTo := func(c *client, pt permitType, permitNo string) apiInvoice {
		var res struct{ Id string }
		decode(t, c.post("/api/v1/applications", obj(
			"permitTypeId", pt.ID, "fieldValues", obj(pt.Fields[0].ID, "hi"),
		)), &res)
		if r := admin.post("/api/v1/admin/applications/"+res.Id+"/grant", obj("permitNumber", permitNo)); r.StatusCode != 204 {
			t.Fatalf("grant %s: %d", permitNo, r.StatusCode)
		}
		var mine struct {
			Invoices []apiInvoice `json:"invoices"`
		}
		decode(t, c.get("/api/v1/invoices/mine"), &mine)
		if len(mine.Invoices) == 0 {
			t.Fatalf("no invoice after granting %s", permitNo)
		}
		return mine.Invoices[0] // newest first
	}

	priced := mkPricedType("Dock slip pay", "7500-PAY", 35000)
	holder := mkUser("pay-holder@x.test")

	// --- 1. not connected → 409 (no tenant_stripe_accounts row yet) ---
	inv1 := grantTo(holder, priced, "PAY-1")
	if inv1.Payable {
		t.Fatalf("invoice must not be payable before Stripe onboarding: %+v", inv1)
	}
	if c := holder.post("/api/v1/invoices/"+inv1.ID+"/checkout", nil).StatusCode; c != 409 {
		t.Fatalf("checkout before connect: want 409, got %d", c)
	}

	// --- 2. connect + enable (the status read persists v2 capability state) ---
	var conn struct {
		ClientSecret string `json:"clientSecret"`
	}
	// Account creation requires the municipality's own contact email (never the admin's).
	decode(t, admin.post("/api/v1/admin/finance/connect", obj("contactEmail", "finance@provincetown.example.gov")), &conn)
	var acctID string
	if err := e.superPool.QueryRow(ctx,
		`SELECT stripe_account_id FROM tenant_stripe_accounts WHERE tenant_id=$1`, e.tenantID).Scan(&acctID); err != nil {
		t.Fatalf("account row: %v", err)
	}
	e.fakeStripe.SetFlags(acctID, true, true)
	var st struct {
		CanAcceptPayments bool `json:"canAcceptPayments"`
	}
	decode(t, admin.get("/api/v1/admin/finance/status"), &st) // persists the flags
	if !st.CanAcceptPayments {
		t.Fatal("payments should be enabled after onboarding")
	}

	// --- 2b. card payments active, payouts still restricted ---
	// A freshly verified account commonly sits here, and it CAN collect: these are direct
	// charges, so the money lands in the municipality's own Stripe balance and payouts only
	// decide when Stripe sweeps it to the bank. The rule was written twice and drifted —
	// the status read dropped the payouts requirement, the Checkout gate kept it — so the
	// invoice showed a Pay-online button that answered 409 every time. SetFlags sets both
	// capabilities together, which is why nothing caught it.
	e.fakeStripe.SetAccountState(acctID, "active", "restricted", 0, 0, false)
	decode(t, admin.get("/api/v1/admin/finance/status"), &st) // persists the restricted payouts
	if !st.CanAcceptPayments {
		t.Fatal("restricted payouts must not stop a municipality collecting card payments")
	}
	var payableCheck struct {
		Payable bool `json:"payable"`
	}
	decode(t, holder.get("/api/v1/invoices/"+inv1.ID), &payableCheck)
	if !payableCheck.Payable {
		t.Fatal("invoice should read payable while payouts are restricted")
	}
	if r := holder.post("/api/v1/invoices/"+inv1.ID+"/checkout", nil); r.StatusCode != http.StatusOK {
		t.Fatalf("checkout with restricted payouts: got %d, want 200", r.StatusCode)
	}
	// Leave the invoice as it was found: absorb mode is still set, so no fee line exists.
	if r := holder.post("/api/v1/checkout/cancel", obj("invoiceId", inv1.ID)); r.StatusCode != http.StatusNoContent {
		t.Fatalf("cancel the restricted-payouts attempt: got %d, want 204", r.StatusCode)
	}
	e.fakeStripe.SetFlags(acctID, true, true)
	decode(t, admin.get("/api/v1/admin/finance/status"), &st)

	// --- 3. absorb mode: session lines mirror the invoice exactly, no fee ---
	var start struct {
		PublishableKey string `json:"publishableKey"`
		ClientSecret   string `json:"clientSecret"`
		AccountID      string `json:"accountId"`
		SessionId      string `json:"sessionId"`
	}
	response := holder.post("/api/v1/invoices/"+inv1.ID+"/checkout", nil)
	if response.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("checkout credentials must not be cached")
	}
	decode(t, response, &start)
	if start.ClientSecret == "" || start.SessionId == "" || start.AccountID != acctID || start.PublishableKey != "pk_test_platform" {
		t.Fatalf("checkout start: %+v", start)
	}
	sess := e.fakeStripe.Session(start.SessionId)
	if sess == nil || sess.AccountID != acctID {
		t.Fatalf("session should be created ON the connected account: %+v", sess)
	}
	// Stripe returns the person to the town's pages: the URLs start with the town base.
	if !strings.HasPrefix(sess.SuccessURL, "http://harbor.app/ptown/checkout/return?") ||
		sess.CancelURL != "http://harbor.app/ptown/checkout/return?cancel=1&invoice="+inv1.ID {
		t.Fatalf("the return URLs are not under the town base: %q %q", sess.SuccessURL, sess.CancelURL)
	}
	if len(sess.Lines) != 1 || sess.Lines[0].AmountCents != 35000 {
		t.Fatalf("absorb mode should mirror the invoice lines with no fee: %+v", sess.Lines)
	}
	// A card session offers card and Link only (allowed_payment_method_types), so the
	// ledger only ever sees an immediately paid session at a card-priced fee.
	if !slices.Equal(sess.AllowedPaymentMethodTypes, []string{"card", "link"}) {
		t.Fatalf("a card session allows card and link only: %+v", sess.AllowedPaymentMethodTypes)
	}
	if sess.Metadata["invoiceId"] != inv1.ID {
		t.Fatalf("session metadata must carry the invoice id: %+v", sess.Metadata)
	}
	var payStatus string
	var payAmount int
	if err := e.superPool.QueryRow(ctx,
		`SELECT status, amount_cents FROM payments WHERE stripe_checkout_session_id=$1`, start.SessionId).
		Scan(&payStatus, &payAmount); err != nil {
		t.Fatalf("pending payment row: %v", err)
	}
	if payStatus != "pending" || payAmount != 35000 {
		t.Fatalf("pending payment: status=%q amount=%d", payStatus, payAmount)
	}

	// Reopening the invoice recovers credentials for the same attempt, without storing them.
	var reopened struct {
		SessionID    string `json:"sessionId"`
		ClientSecret string `json:"clientSecret"`
	}
	decode(t, holder.post("/api/v1/invoices/"+inv1.ID+"/checkout", nil), &reopened)
	if reopened.SessionID != start.SessionId || reopened.ClientSecret != start.ClientSecret {
		t.Fatal("reopening must resume the existing payment")
	}
	var stored string
	if err := e.superPool.QueryRow(ctx, `SELECT row_to_json(payments)::text FROM payments WHERE stripe_checkout_session_id=$1`, start.SessionId).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, start.ClientSecret) {
		t.Fatal("payment credentials must never be persisted")
	}

	// --- 4. scoping: stranger + unknown → 404 ---
	stranger := mkUser("pay-stranger@x.test")
	if c := stranger.post("/api/v1/invoices/"+inv1.ID+"/checkout", nil).StatusCode; c != 404 {
		t.Fatalf("stranger checkout: want 404, got %d", c)
	}
	if c := holder.post("/api/v1/invoices/"+uuid.NewString()+"/checkout", nil).StatusCode; c != 404 {
		t.Fatalf("unknown invoice checkout: want 404, got %d", c)
	}
	if c := stranger.get("/api/v1/checkout/status?session=" + start.SessionId).StatusCode; c != 404 {
		t.Fatalf("stranger status: want 404, got %d", c)
	}

	// --- 5. settlement + idempotency ---
	completed := func(sessionID, intent, invoiceID string, amount int, paymentStatus string) []byte {
		return fmt.Appendf(nil,
			`{"id":"evt_%s","object":"event","type":"checkout.session.completed","account":%q,"data":{"object":{"id":%q,"payment_intent":%q,"payment_status":%q,"amount_total":%d,"currency":"usd","metadata":{"invoiceId":%q}}}}`,
			sessionID, acctID, sessionID, intent, paymentStatus, amount, invoiceID)
	}
	payload := completed(start.SessionId, "pi_fake_1", inv1.ID, 35000, "paid")
	if c := postWebhook(t, e, payload); c != http.StatusOK {
		t.Fatalf("settlement webhook: want 200, got %d", c)
	}
	var settled apiInvoice
	decode(t, holder.get("/api/v1/invoices/"+inv1.ID), &settled)
	if settled.Status != "paid" || settled.BalanceCents != 0 {
		t.Fatalf("invoice after settlement: %+v", settled)
	}
	for _, c := range settled.Charges {
		if c.Status != "paid" || c.Method != "card" || c.PaymentID == nil {
			t.Fatalf("line not settled by card: %+v", c)
		}
		// Each paid line names the card that paid it.
		if c.CardLast4 == nil || *c.CardLast4 != "4242" {
			t.Fatalf("a card-paid line must carry the card's last four: %+v", c)
		}
	}
	// Settlement read the card from Stripe and stored it on the payment.
	if len(settled.Payments) != 1 || settled.Payments[0].CardBrand == nil || *settled.Payments[0].CardBrand != "visa" ||
		settled.Payments[0].CardLast4 == nil || *settled.Payments[0].CardLast4 != "4242" {
		t.Fatalf("the payment must name its card: %+v", settled.Payments)
	}
	// A payment taken before card details were recorded is filled on the next server start.
	if _, err := e.superPool.Exec(ctx, `UPDATE payments SET card_brand=NULL, card_last4=NULL WHERE stripe_payment_intent_id='pi_fake_1'`); err != nil {
		t.Fatalf("clear card: %v", err)
	}
	e.fakeStripe.SetPaymentCard("pi_fake_1", finance.PaymentCard{Brand: "mastercard", Last4: "4444"})
	finance.NewService(e.store, e.fakeStripe).BackfillPaymentCards(ctx)
	var brand, last4 string
	if err := e.superPool.QueryRow(ctx, `SELECT card_brand, card_last4 FROM payments WHERE stripe_payment_intent_id='pi_fake_1'`).Scan(&brand, &last4); err != nil || brand != "mastercard" || last4 != "4444" {
		t.Fatalf("the startup fill must store the card: %q %q %v", brand, last4, err)
	}
	var chkStatus struct {
		Status      string  `json:"status"`
		AmountCents int     `json:"amountCents"`
		InvoiceId   *string `json:"invoiceId"`
	}
	decode(t, holder.get("/api/v1/checkout/status?session="+start.SessionId), &chkStatus)
	if chkStatus.Status != "succeeded" || chkStatus.InvoiceId == nil || *chkStatus.InvoiceId != inv1.ID {
		t.Fatalf("status poll after settlement: %+v", chkStatus)
	}
	// Re-delivery changes nothing.
	if c := postWebhook(t, e, payload); c != http.StatusOK {
		t.Fatalf("re-delivered settlement: want 200, got %d", c)
	}
	var paidCount int
	if err := e.superPool.QueryRow(ctx,
		`SELECT count(*) FROM payments WHERE stripe_checkout_session_id=$1 AND status='succeeded'`, start.SessionId).Scan(&paidCount); err != nil {
		t.Fatalf("idempotency check: %v", err)
	}
	if paidCount != 1 {
		t.Fatalf("re-delivery must not duplicate settlement, got %d succeeded rows", paidCount)
	}

	// --- 6. pass-through fee ---
	feeGL := glCodeID(t, admin, "4700-CCFEE")
	if r := putJSON(admin, "/api/v1/admin/finance-settings", obj(
		"convenienceFeeMode", "pass_through", "convenienceFeePercentBp", 290,
		"convenienceFeeFixedCents", 30, "convenienceFeeGlCodeId", feeGL,
	)); r.StatusCode != 200 {
		t.Fatalf("set pass-through: %d", r.StatusCode)
	}
	holder2 := mkUser("pay-fee@x.test")
	inv2 := grantTo(holder2, priced, "PAY-2")
	var feeStart struct {
		SessionId string `json:"sessionId"`
	}
	decode(t, holder2.post("/api/v1/invoices/"+inv2.ID+"/checkout", nil), &feeStart)
	// Grossed up so the municipality nets the invoice after Stripe takes its cut of the
	// fee-inclusive total: (35000 + 30) ÷ (1 − 0.029) − 35000, rounded up at the cent.
	wantFee := finance.ConvenienceFeeCents(35000, 290, 30) // 1077
	if wantFee != 1077 {
		t.Fatalf("fee math changed: got %d, want 1077", wantFee)
	}
	feeSess := e.fakeStripe.Session(feeStart.SessionId)
	if len(feeSess.Lines) != 2 || feeSess.Lines[1].AmountCents != wantFee {
		t.Fatalf("pass-through should append one fee line of %d: %+v", wantFee, feeSess.Lines)
	}
	var feeInv apiInvoice
	// Read as the admin: the fee line's GL code is internal, so the holder's read omits it.
	decode(t, admin.get("/api/v1/invoices/"+inv2.ID), &feeInv)
	if feeInv.BalanceCents != 35000+wantFee {
		t.Fatalf("invoice should include the fee: balance=%d want=%d", feeInv.BalanceCents, 35000+wantFee)
	}
	feeLines := 0
	for _, c := range feeInv.Charges {
		if c.Kind == "convenience_fee" && c.Status == "owed" {
			feeLines++
			if c.GlCode != "4700-CCFEE" {
				t.Fatalf("fee line GL: %+v", c)
			}
		}
	}
	if feeLines != 1 {
		t.Fatalf("want exactly 1 owed fee line, got %d", feeLines)
	}

	// --- 6b. RESTART SAFETY: repeated starts return the same live session ---
	var restart struct {
		SessionId string `json:"sessionId"`
	}
	decode(t, holder2.post("/api/v1/invoices/"+inv2.ID+"/checkout", nil), &restart)
	if restart.SessionId != feeStart.SessionId {
		t.Fatalf("restart created a second live session: first=%s second=%s", feeStart.SessionId, restart.SessionId)
	}
	restartSess := e.fakeStripe.Session(restart.SessionId)
	if len(restartSess.Lines) != 2 || restartSess.Lines[1].AmountCents != wantFee {
		t.Fatalf("restarted checkout must re-price the same fee, not a fee-on-fee: %+v", restartSess.Lines)
	}
	decode(t, holder2.get("/api/v1/invoices/"+inv2.ID), &feeInv)
	owedFees := 0
	for _, c := range feeInv.Charges {
		if c.Kind == "convenience_fee" && c.Status == "owed" {
			owedFees++
		}
	}
	if owedFees != 1 || feeInv.BalanceCents != 35000+wantFee {
		t.Fatalf("restart should leave exactly one owed fee: owed=%d balance=%d", owedFees, feeInv.BalanceCents)
	}
	// A completed-but-unpaid event is not fulfillment (defense in depth for delayed methods).
	unpaid := completed(restart.SessionId, "pi_unpaid", inv2.ID, 35000+wantFee, "unpaid")
	if c := postWebhook(t, e, unpaid); c != http.StatusOK {
		t.Fatalf("unpaid completed webhook: want 200, got %d", c)
	}
	if err := e.superPool.QueryRow(ctx,
		`SELECT status FROM payments WHERE stripe_checkout_session_id=$1`, restart.SessionId).Scan(&payStatus); err != nil || payStatus != "pending" {
		t.Fatalf("unpaid completion must remain pending: status=%q err=%v", payStatus, err)
	}
	// A mismatched paid amount is retried and rolls back without claiming success.
	if c := postWebhook(t, e, completed(restart.SessionId, "pi_wrong", inv2.ID, 1, "paid")); c != http.StatusInternalServerError {
		t.Fatalf("mismatched amount: want 500, got %d", c)
	}
	if err := e.superPool.QueryRow(ctx,
		`SELECT status FROM payments WHERE stripe_checkout_session_id=$1`, restart.SessionId).Scan(&payStatus); err != nil || payStatus != "pending" {
		t.Fatalf("amount mismatch must roll back: status=%q err=%v", payStatus, err)
	}
	// Every competing mutation is rejected while Stripe can still collect the fixed amount.
	var guardedChargeID string
	for _, line := range feeInv.Charges {
		if line.Kind == "permit_fee" {
			guardedChargeID = line.ID
		}
	}
	if guardedChargeID == "" {
		t.Fatal("missing permit charge for pending-checkout guard")
	}
	if c := admin.post("/api/v1/admin/invoices/"+inv2.ID+"/record-payment", obj("method", "cash")).StatusCode; c != 409 {
		t.Fatalf("offline invoice payment during Checkout: want 409, got %d", c)
	}
	if c := admin.post("/api/v1/admin/invoices/"+inv2.ID+"/void", nil).StatusCode; c != 409 {
		t.Fatalf("invoice void during Checkout: want 409, got %d", c)
	}
	if c := admin.post("/api/v1/admin/charges/"+guardedChargeID+"/record-payment", obj("method", "cash")).StatusCode; c != 409 {
		t.Fatalf("charge payment during Checkout: want 409, got %d", c)
	}
	if c := admin.post("/api/v1/admin/charges/"+guardedChargeID+"/void", nil).StatusCode; c != 409 {
		t.Fatalf("charge void during Checkout: want 409, got %d", c)
	}
	var guardedPermitID string
	if err := e.superPool.QueryRow(ctx, `SELECT permit_id::text FROM charges WHERE id=$1`, guardedChargeID).Scan(&guardedPermitID); err != nil {
		t.Fatalf("guarded permit: %v", err)
	}
	if c := admin.post("/api/v1/admin/permits/"+guardedPermitID+"/revoke", nil).StatusCode; c != 409 {
		t.Fatalf("permit revoke during Checkout: want 409, got %d", c)
	}

	// --- 7. abandonment: expiry failure preserves pending state; success restores balance ---
	e.fakeStripe.SetExpireError(errors.New("session already completed"))
	if r := holder2.post("/api/v1/checkout/cancel", obj("invoiceId", inv2.ID)); r.StatusCode != 500 {
		t.Fatalf("cancel expiry failure: want 500, got %d", r.StatusCode)
	}
	if err := e.superPool.QueryRow(ctx,
		`SELECT status FROM payments WHERE stripe_checkout_session_id=$1`, restart.SessionId).Scan(&payStatus); err != nil || payStatus != "pending" {
		t.Fatalf("failed expiry must preserve pending state: status=%q err=%v", payStatus, err)
	}
	e.fakeStripe.SetExpireError(nil)
	if r := holder2.post("/api/v1/checkout/cancel", obj("invoiceId", inv2.ID)); r.StatusCode != 204 {
		t.Fatalf("cancel: %d", r.StatusCode)
	}
	decode(t, holder2.get("/api/v1/invoices/"+inv2.ID), &feeInv)
	if feeInv.Status != "open" || feeInv.BalanceCents != 35000 {
		t.Fatalf("after cancel the invoice should be open at its ORIGINAL balance: %+v", feeInv)
	}
	if !e.fakeStripe.Session(restart.SessionId).Expired {
		t.Fatal("cancel should expire the live session at Stripe")
	}
	var failed int
	if err := e.superPool.QueryRow(ctx,
		`SELECT count(*) FROM payments WHERE stripe_checkout_session_id=$1 AND status='failed'`, restart.SessionId).Scan(&failed); err != nil {
		t.Fatalf("cancel payment state: %v", err)
	}
	if failed != 1 {
		t.Fatalf("cancelled payment should be failed, got %d", failed)
	}

	// Cancellation is invoice-specific even when one holder has two live sessions.
	crossA := grantTo(holder2, priced, "PAY-XA")
	crossB := grantTo(holder2, priced, "PAY-XB")
	var crossStartA, crossStartB struct {
		SessionId string `json:"sessionId"`
	}
	decode(t, holder2.post("/api/v1/invoices/"+crossA.ID+"/checkout", nil), &crossStartA)
	decode(t, holder2.post("/api/v1/invoices/"+crossB.ID+"/checkout", nil), &crossStartB)
	if r := holder2.post("/api/v1/checkout/cancel", obj("invoiceId", crossA.ID)); r.StatusCode != 204 {
		t.Fatalf("cross-invoice cancel A: %d", r.StatusCode)
	}
	if !e.fakeStripe.Session(crossStartA.SessionId).Expired || e.fakeStripe.Session(crossStartB.SessionId).Expired {
		t.Fatal("canceling invoice A must not expire invoice B's session")
	}
	if err := e.superPool.QueryRow(ctx,
		`SELECT status FROM payments WHERE stripe_checkout_session_id=$1`, crossStartB.SessionId).Scan(&payStatus); err != nil || payStatus != "pending" {
		t.Fatalf("invoice B should remain pending: status=%q err=%v", payStatus, err)
	}
	if r := holder2.post("/api/v1/checkout/cancel", obj("invoiceId", crossB.ID)); r.StatusCode != 204 {
		t.Fatalf("cross-invoice cleanup B: %d", r.StatusCode)
	}

	// A lost Stripe response leaves a durable, session-less local attempt. Retrying uses
	// its stable idempotency key, receives the same provider Session, and attaches it.
	holderLost := mkUser("pay-lost-response@x.test")
	lostInvoice := grantTo(holderLost, priced, "PAY-LOST")
	sessionsBefore := e.fakeStripe.SessionCount()
	e.fakeStripe.FailNextCheckoutResponse(errors.New("simulated lost Stripe response"))
	if r := holderLost.post("/api/v1/invoices/"+lostInvoice.ID+"/checkout", nil); r.StatusCode != 500 {
		t.Fatalf("lost provider response: want 500, got %d", r.StatusCode)
	}
	var lostAttemptID string
	var lostSession *string
	if err := e.superPool.QueryRow(ctx,
		`SELECT id::text, stripe_checkout_session_id FROM payments
		 WHERE checkout_invoice_id=$1 AND status='pending'`, lostInvoice.ID).Scan(&lostAttemptID, &lostSession); err != nil {
		t.Fatalf("durable attempt after lost response: %v", err)
	}
	if lostAttemptID == "" || lostSession != nil || e.fakeStripe.SessionCount() != sessionsBefore+1 {
		t.Fatalf("lost response should persist one unattached attempt: id=%q session=%v count=%d", lostAttemptID, lostSession, e.fakeStripe.SessionCount())
	}
	if r := holderLost.post("/api/v1/checkout/cancel", obj("invoiceId", lostInvoice.ID)); r.StatusCode != 409 {
		t.Fatalf("session-less attempt cannot claim cancellation: want 409, got %d", r.StatusCode)
	}
	var resumed struct {
		SessionId string `json:"sessionId"`
	}
	decode(t, holderLost.post("/api/v1/invoices/"+lostInvoice.ID+"/checkout", nil), &resumed)
	if resumed.SessionId == "" || e.fakeStripe.SessionCount() != sessionsBefore+1 {
		t.Fatalf("retry must attach the same provider session, got %q count=%d", resumed.SessionId, e.fakeStripe.SessionCount())
	}
	resumedSession := e.fakeStripe.Session(resumed.SessionId)
	if resumedSession == nil || resumedSession.IdempotencyKey != "hm-checkout-session:"+lostAttemptID ||
		resumedSession.Metadata["paymentId"] != lostAttemptID {
		t.Fatalf("resumed session must carry the durable attempt identity: %+v", resumedSession)
	}
	if r := holderLost.post("/api/v1/checkout/cancel", obj("invoiceId", lostInvoice.ID)); r.StatusCode != 204 {
		t.Fatalf("lost-response checkout cleanup: %d", r.StatusCode)
	}

	// If no browser retry occurs, a terminal Stripe event can bind the Session using the
	// signed paymentId metadata and release the durable attempt.
	holderLostEvent := mkUser("pay-lost-event@x.test")
	lostEventInvoice := grantTo(holderLostEvent, priced, "PAY-LOST-EVENT")
	e.fakeStripe.FailNextCheckoutResponse(errors.New("simulated lost Stripe response before expiry"))
	if r := holderLostEvent.post("/api/v1/invoices/"+lostEventInvoice.ID+"/checkout", nil); r.StatusCode != 500 {
		t.Fatalf("lost response before terminal event: want 500, got %d", r.StatusCode)
	}
	var lostEventAttemptID string
	if err := e.superPool.QueryRow(ctx,
		`SELECT id::text FROM payments WHERE checkout_invoice_id=$1 AND status='pending'`, lostEventInvoice.ID).
		Scan(&lostEventAttemptID); err != nil {
		t.Fatalf("lost-event durable attempt: %v", err)
	}
	lostEventSession := e.fakeStripe.SessionForIdempotencyKey("hm-checkout-session:" + lostEventAttemptID)
	if lostEventSession == nil {
		t.Fatal("provider should retain the Session whose response was lost")
	}
	expiredLost := fmt.Appendf(nil,
		`{"id":"evt_lost_expired","object":"event","type":"checkout.session.expired","account":%q,"data":{"object":{"id":%q,"metadata":{"invoiceId":%q,"paymentId":%q}}}}`,
		acctID, lostEventSession.ID, lostEventInvoice.ID, lostEventAttemptID)
	if c := postWebhook(t, e, expiredLost); c != http.StatusOK {
		t.Fatalf("lost-response expiry webhook: want 200, got %d", c)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT status FROM payments WHERE id=$1`, lostEventAttemptID).Scan(&payStatus); err != nil || payStatus != "failed" {
		t.Fatalf("terminal event must reconcile unattached attempt: status=%q err=%v", payStatus, err)
	}
	var lostEventAfter apiInvoice
	decode(t, holderLostEvent.get("/api/v1/invoices/"+lostEventInvoice.ID), &lostEventAfter)
	if lostEventAfter.BalanceCents != 35000 {
		t.Fatalf("terminal event must remove the unattached attempt fee: %+v", lostEventAfter)
	}

	// A definitive provider rejection created no Session. It immediately fails the local
	// attempt and voids its fee so the invoice is not frozen and a fresh attempt can start.
	holderRejected := mkUser("pay-provider-rejected@x.test")
	rejectedInvoice := grantTo(holderRejected, priced, "PAY-REJECTED")
	sessionsBeforeReject := e.fakeStripe.SessionCount()
	e.fakeStripe.RejectNextCheckout(errors.New("definitive invalid request"))
	// The payer gets an honest 409 with a message, not a bare 500.
	if r := holderRejected.post("/api/v1/invoices/"+rejectedInvoice.ID+"/checkout", nil); r.StatusCode != 409 {
		t.Fatalf("definitive provider rejection: want 409, got %d", r.StatusCode)
	} else {
		var body struct {
			Message string `json:"message"`
		}
		decode(t, r, &body)
		if !strings.Contains(body.Message, "cannot take this payment method") {
			t.Fatalf("definitive provider rejection must explain itself: %q", body.Message)
		}
	}
	if e.fakeStripe.SessionCount() != sessionsBeforeReject {
		t.Fatal("definitive provider rejection must not create a Session")
	}
	var rejectedStatus string
	if err := e.superPool.QueryRow(ctx,
		`SELECT status FROM payments WHERE checkout_invoice_id=$1 ORDER BY created_at DESC LIMIT 1`, rejectedInvoice.ID).
		Scan(&rejectedStatus); err != nil || rejectedStatus != "failed" {
		t.Fatalf("definitive rejection must fail the local attempt: status=%q err=%v", rejectedStatus, err)
	}
	var rejectedAfter apiInvoice
	decode(t, holderRejected.get("/api/v1/invoices/"+rejectedInvoice.ID), &rejectedAfter)
	if rejectedAfter.BalanceCents != 35000 {
		t.Fatalf("definitive rejection must restore the original invoice balance: %+v", rejectedAfter)
	}
	var rejectedRetry struct {
		SessionId string `json:"sessionId"`
	}
	decode(t, holderRejected.post("/api/v1/invoices/"+rejectedInvoice.ID+"/checkout", nil), &rejectedRetry)
	if rejectedRetry.SessionId == "" {
		t.Fatal("invoice should allow a fresh attempt after definitive provider rejection")
	}
	if r := holderRejected.post("/api/v1/checkout/cancel", obj("invoiceId", rejectedInvoice.ID)); r.StatusCode != 204 {
		t.Fatalf("definitive-rejection retry cleanup: %d", r.StatusCode)
	}

	// --- 8. refund (card) + idempotent dashboard-initiated refund ---
	decode(t, admin.get("/api/v1/invoices/"+inv1.ID), &settled)
	if len(settled.Payments) != 1 || settled.Payments[0].ID == "" || settled.Payments[0].AmountCents != 35000 ||
		settled.Payments[0].Reference != "pi_fake_1" {
		t.Fatalf("a settled invoice must expose its payment-scoped refund summary: %+v", settled.Payments)
	}
	cardPaymentID := settled.Payments[0].ID
	// Stripe emits charge.refunded for partial refunds too. It must not corrupt the
	// whole-payment ledger while Charge.refunded is false.
	partial := fmt.Appendf(nil,
		`{"id":"evt_partial","object":"event","type":"charge.refunded","account":%q,"data":{"object":{"payment_intent":"pi_fake_1","amount":35000,"amount_refunded":1000,"refunded":false}}}`, acctID)
	if c := postWebhook(t, e, partial); c != http.StatusOK {
		t.Fatalf("partial charge.refunded webhook: want 200, got %d", c)
	}
	decode(t, admin.get("/api/v1/invoices/"+inv1.ID), &settled)
	if settled.Status != "paid" || settled.Payments[0].Status != "succeeded" {
		t.Fatalf("partial refund must leave the whole-payment ledger unchanged: %+v", settled)
	}
	// Stripe may accept an asynchronous refund even when its response is lost. The
	// first request commits a durable attempt; retrying reuses that attempt UUID and
	// provider refund without changing the paid ledger while status remains pending.
	e.fakeStripe.SetNextRefundStatus("pending")
	e.fakeStripe.FailNextRefundResponse(errors.New("lost refund response"))
	if r := admin.post("/api/v1/admin/payments/"+cardPaymentID+"/refund", nil); r.StatusCode != 500 {
		t.Fatalf("lost refund response: want 500, got %d", r.StatusCode)
	}
	var attemptA, refundA, refundStatus string
	if err := e.superPool.QueryRow(ctx,
		`SELECT id::text, COALESCE(stripe_refund_id,''), status FROM payment_refunds WHERE payment_id=$1`, cardPaymentID).
		Scan(&attemptA, &refundA, &refundStatus); err != nil || attemptA == "" || refundA != "" || refundStatus != "pending" {
		t.Fatalf("durable refund attempt after lost response: attempt=%q refund=%q status=%q err=%v", attemptA, refundA, refundStatus, err)
	}
	decode(t, admin.get("/api/v1/invoices/"+inv1.ID), &settled)
	if settled.Status != "paid" || settled.Payments[0].Status != "succeeded" {
		t.Fatalf("ambiguous refund result must not advance the local ledger: %+v", settled)
	}
	// Stripe only guarantees idempotency-key retention for 24 hours. An unresolved
	// attempt older than that must fail closed rather than risk creating another refund.
	if _, err := e.superPool.Exec(ctx, `UPDATE payment_refunds SET created_at=now()-interval '25 hours' WHERE id=$1`, attemptA); err != nil {
		t.Fatalf("age unresolved attempt: %v", err)
	}
	if r := admin.post("/api/v1/admin/payments/"+cardPaymentID+"/refund", nil); r.StatusCode != 409 {
		t.Fatalf("expired idempotency window: want 409, got %d", r.StatusCode)
	}
	if got := e.fakeStripe.RefundedIntents(); len(got) != 1 {
		t.Fatalf("expired unresolved attempt must not call Stripe again: %+v", got)
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE payment_refunds SET created_at=now() WHERE id=$1`, attemptA); err != nil {
		t.Fatalf("restore retryable attempt age: %v", err)
	}
	if r := admin.post("/api/v1/admin/payments/"+cardPaymentID+"/refund", nil); r.StatusCode != 204 {
		t.Fatalf("pending refund retry: %d", r.StatusCode)
	}
	if got := e.fakeStripe.RefundedIntents(); len(got) != 1 || got[0] != "pi_fake_1" {
		t.Fatalf("retry must not create another provider refund: %+v", got)
	}
	if got := e.fakeStripe.RefundForIdempotencyKey("hm-refund:" + attemptA); got != "pi_fake_1" {
		t.Fatalf("card refund should use its stable attempt-scoped key: %q", got)
	}
	if err := e.superPool.QueryRow(ctx,
		`SELECT stripe_refund_id, status FROM payment_refunds WHERE id=$1`, attemptA).
		Scan(&refundA, &refundStatus); err != nil || refundA == "" || refundStatus != "pending" {
		t.Fatalf("retried provider result should attach without settling: refund=%q status=%q err=%v", refundA, refundStatus, err)
	}
	if n := refundEmails(t, e); n != 0 {
		t.Fatalf("a pending refund must not email the holder, got %d", n)
	}
	decode(t, admin.get("/api/v1/invoices/"+inv1.ID), &settled)
	if settled.Status != "paid" || settled.Payments[0].Status != "succeeded" {
		t.Fatalf("pending refund must leave paid ledger intact: %+v", settled)
	}

	// An authoritative succeeded update settles the local refund; a later failed event
	// for that same immutable refund restores the paid ledger and permits a fresh attempt.
	refundSucceeded := fmt.Appendf(nil,
		`{"id":"evt_refund_succeeded","object":"event","type":"refund.updated","account":%q,"data":{"object":{"id":%q,"payment_intent":"pi_fake_1","amount":35000,"currency":"usd","status":"succeeded","metadata":{"paymentId":%q,"refundAttemptId":%q}}}}`,
		acctID, refundA, cardPaymentID, attemptA)
	if c := postWebhook(t, e, refundSucceeded); c != http.StatusOK {
		t.Fatalf("refund.updated succeeded: want 200, got %d", c)
	}
	decode(t, admin.get("/api/v1/invoices/"+inv1.ID), &settled)
	// A refund without "cancel the permit" leaves the permit active, so its fee goes back on
	// the same invoice as owed: the invoice reopens for the full fee.
	if settled.Status != "open" || settled.Payments[0].Status != "refunded" || settled.BalanceCents != 35000 || reraised(settled) != 1 {
		t.Fatalf("succeeded refund-only should refund the payment and re-owe the fee: %+v", settled)
	}
	if n := refundEmails(t, e); n != 1 {
		t.Fatalf("full authoritative coverage must email the holder exactly once, got %d", n)
	}
	// The assembled email: addressed to the holder, the amount in the subject, the covered
	// line in the body, and the link to the refunded invoice.
	if sent := e.mail.to("pay-holder@x.test"); len(sent) == 0 {
		t.Fatal("no email captured for the refunded holder")
	} else if last := sent[len(sent)-1]; last.To != "pay-holder@x.test" ||
		!strings.Contains(last.Subject, "$350.00") ||
		!strings.Contains(last.TextBody, "$350.00") ||
		!strings.Contains(last.TextBody, "/invoices/"+inv1.ID) {
		t.Fatalf("refund email: to=%q subject=%q text=%q", last.To, last.Subject, last.TextBody)
	}
	refundFailedA := fmt.Appendf(nil,
		`{"id":"evt_refund_failed_a","object":"event","type":"refund.failed","account":%q,"data":{"object":{"id":%q,"payment_intent":"pi_fake_1","amount":35000,"currency":"usd","status":"failed","metadata":{"paymentId":%q,"refundAttemptId":%q}}}}`,
		acctID, refundA, cardPaymentID, attemptA)
	if c := postWebhook(t, e, refundFailedA); c != http.StatusOK {
		t.Fatalf("refund.failed A: want 200, got %d", c)
	}
	decode(t, admin.get("/api/v1/invoices/"+inv1.ID), &settled)
	if settled.Status != "paid" || settled.Payments[0].Status != "succeeded" || settled.BalanceCents != 0 || reraised(settled) != 0 {
		t.Fatalf("failed refund must restore the paid ledger and void the re-owed fee: %+v", settled)
	}
	if n := refundEmails(t, e); n != 1 {
		t.Fatalf("a restored ledger sends nothing, got %d", n)
	}
	e.fakeStripe.RejectNextRefund(errors.New("definitive invalid refund request"))
	if r := admin.post("/api/v1/admin/payments/"+cardPaymentID+"/refund", nil); r.StatusCode != 409 {
		t.Fatalf("definitive refund rejection: want 409, got %d", r.StatusCode)
	}
	var failedAttempts int
	if err := e.superPool.QueryRow(ctx,
		`SELECT count(*) FROM payment_refunds WHERE payment_id=$1 AND status='failed'`, cardPaymentID).
		Scan(&failedAttempts); err != nil || failedAttempts != 2 {
		t.Fatalf("definitive rejection should release a failed attempt: count=%d err=%v", failedAttempts, err)
	}
	if got := e.fakeStripe.RefundedIntents(); len(got) != 1 {
		t.Fatalf("definitive rejection must not create a provider refund: %+v", got)
	}
	if r := admin.post("/api/v1/admin/payments/"+cardPaymentID+"/refund", nil); r.StatusCode != 204 {
		t.Fatalf("fresh retry after async failure: %d", r.StatusCode)
	}
	var attemptB, refundB string
	if err := e.superPool.QueryRow(ctx,
		`SELECT id::text, stripe_refund_id FROM payment_refunds WHERE payment_id=$1 AND status='succeeded'`, cardPaymentID).
		Scan(&attemptB, &refundB); err != nil || attemptB == attemptA || refundB == refundA {
		t.Fatalf("failed attempt should produce a distinct retry: A=%s/%s B=%s/%s err=%v", attemptA, refundA, attemptB, refundB, err)
	}
	if n := refundEmails(t, e); n != 2 {
		t.Fatalf("a second full refund is a second email, got %d", n)
	}
	// A delayed replay for failed attempt A is correlated by refund id and cannot undo B.
	if c := postWebhook(t, e, refundFailedA); c != http.StatusOK {
		t.Fatalf("stale refund.failed A replay: want 200, got %d", c)
	}
	decode(t, admin.get("/api/v1/invoices/"+inv1.ID), &settled)
	if settled.Status != "open" || settled.Payments[0].Status != "refunded" || settled.BalanceCents != 35000 || reraised(settled) != 1 {
		t.Fatalf("stale failure A must not undo successful retry B: %+v", settled)
	}
	if n := refundEmails(t, e); n != 2 {
		t.Fatalf("a stale replay must not email again, got %d", n)
	}
	if got := e.fakeStripe.RefundedIntents(); len(got) != 2 {
		t.Fatalf("one failed attempt plus one retry should create exactly two refunds: %+v", got)
	}
	if c := admin.post("/api/v1/admin/payments/"+cardPaymentID+"/refund", nil).StatusCode; c != 409 {
		t.Fatalf("refund after successful B: want 409, got %d", c)
	}
	if c := stranger.post("/api/v1/admin/payments/"+cardPaymentID+"/refund", nil).StatusCode; c != 403 {
		t.Fatalf("non-admin refund: want 403, got %d", c)
	}
	// charge.refunded (e.g. refunded from the Stripe dashboard) is a safe no-op here.
	refunded := fmt.Appendf(nil,
		`{"id":"evt_ref","object":"event","type":"charge.refunded","account":%q,"data":{"object":{"payment_intent":"pi_fake_1","amount":35000,"amount_refunded":35000,"refunded":true,"refunds":{"data":[{"id":%q,"amount":35000,"status":"succeeded"}]}}}}`, acctID, refundB)
	if c := postWebhook(t, e, refunded); c != http.StatusOK {
		t.Fatalf("charge.refunded webhook: want 200, got %d", c)
	}

	// Dashboard partial refunds remain component attempts. Only cumulative succeeded
	// coverage equal to the payment flips the whole-payment ledger; if one component
	// later fails, coverage is recomputed and the paid ledger is restored.
	if r := putJSON(admin, "/api/v1/admin/finance-settings", obj(
		"convenienceFeeMode", "absorb", "convenienceFeePercentBp", 290,
		"convenienceFeeFixedCents", 30, "convenienceFeeGlCodeId", feeGL,
	)); r.StatusCode != 200 {
		t.Fatalf("restore absorb mode for refund fixtures: %d", r.StatusCode)
	}
	holderDashboard := mkUser("pay-dashboard-refund@x.test")
	dashboardInvoice := grantTo(holderDashboard, priced, "PAY-DASHBOARD")
	var dashboardStart struct {
		SessionId string `json:"sessionId"`
	}
	decode(t, holderDashboard.post("/api/v1/invoices/"+dashboardInvoice.ID+"/checkout", nil), &dashboardStart)
	if c := postWebhook(t, e, completed(dashboardStart.SessionId, "pi_dashboard_refund", dashboardInvoice.ID, 35000, "paid")); c != http.StatusOK {
		t.Fatalf("dashboard-refund payment settlement: want 200, got %d", c)
	}
	dashboardRefund := func(eventID, eventType, refundID, status string, amount int) []byte {
		return fmt.Appendf(nil,
			`{"id":%q,"object":"event","type":%q,"account":%q,"data":{"object":{"id":%q,"payment_intent":"pi_dashboard_refund","amount":%d,"currency":"usd","status":%q,"metadata":{}}}}`,
			eventID, eventType, acctID, refundID, amount, status)
	}
	// The refund email follows the whole-payment flip, so partial coverage never sends.
	base := refundEmails(t, e)
	if c := postWebhook(t, e, dashboardRefund("evt_part_1", "refund.created", "re_part_1", "succeeded", 10000)); c != http.StatusOK {
		t.Fatalf("first dashboard partial: want 200, got %d", c)
	}
	var dashboardAfter apiInvoice
	decode(t, admin.get("/api/v1/invoices/"+dashboardInvoice.ID), &dashboardAfter)
	if dashboardAfter.Status != "paid" || dashboardAfter.Payments[0].Status != "succeeded" {
		t.Fatalf("one partial refund must leave whole-payment ledger paid: %+v", dashboardAfter)
	}
	if n := refundEmails(t, e); n != base {
		t.Fatalf("evt_part_1: a partial refund must not email the holder, got %d want %d", n, base)
	}
	if r := admin.post("/api/v1/admin/payments/"+dashboardAfter.Payments[0].ID+"/refund", nil); r.StatusCode != 409 {
		t.Fatalf("app whole refund must reject existing partial coverage: want 409, got %d", r.StatusCode)
	}
	if c := postWebhook(t, e, dashboardRefund("evt_part_2", "refund.created", "re_part_2", "succeeded", 25000)); c != http.StatusOK {
		t.Fatalf("cumulative dashboard partial: want 200, got %d", c)
	}
	decode(t, admin.get("/api/v1/invoices/"+dashboardInvoice.ID), &dashboardAfter)
	if dashboardAfter.Status != "open" || dashboardAfter.Payments[0].Status != "refunded" {
		t.Fatalf("cumulative full coverage should refund ledger: %+v", dashboardAfter)
	}
	if n := refundEmails(t, e); n != base+1 {
		t.Fatalf("evt_part_2: full coverage must email the holder once, got %d want %d", n, base+1)
	}
	if c := postWebhook(t, e, dashboardRefund("evt_part_1_failed", "refund.failed", "re_part_1", "failed", 10000)); c != http.StatusOK {
		t.Fatalf("failed dashboard component: want 200, got %d", c)
	}
	decode(t, admin.get("/api/v1/invoices/"+dashboardInvoice.ID), &dashboardAfter)
	if dashboardAfter.Status != "paid" || dashboardAfter.Payments[0].Status != "succeeded" {
		t.Fatalf("failed component should restore paid ledger below full coverage: %+v", dashboardAfter)
	}
	if n := refundEmails(t, e); n != base+1 {
		t.Fatalf("evt_part_1_failed: a restored ledger sends nothing, got %d want %d", n, base+1)
	}
	if c := postWebhook(t, e, dashboardRefund("evt_part_3", "refund.created", "re_part_3", "succeeded", 10000)); c != http.StatusOK {
		t.Fatalf("replacement dashboard component: want 200, got %d", c)
	}
	decode(t, admin.get("/api/v1/invoices/"+dashboardInvoice.ID), &dashboardAfter)
	if dashboardAfter.Status != "open" || dashboardAfter.Payments[0].Status != "refunded" {
		t.Fatalf("replacement component should restore full refund coverage: %+v", dashboardAfter)
	}
	if n := refundEmails(t, e); n != base+2 {
		t.Fatalf("evt_part_3: a second full coverage is a second email, got %d want %d", n, base+2)
	}
	var dashboardAttempts, dashboardCoverage int
	if err := e.superPool.QueryRow(ctx,
		`SELECT count(*),COALESCE(sum(r.amount_cents) FILTER (WHERE r.status='succeeded'),0)
		 FROM payment_refunds r JOIN payments p ON p.id=r.payment_id
		 WHERE p.stripe_payment_intent_id='pi_dashboard_refund' AND r.source='dashboard'`).
		Scan(&dashboardAttempts, &dashboardCoverage); err != nil || dashboardAttempts != 3 || dashboardCoverage != 35000 {
		t.Fatalf("dashboard component attempts: count=%d coverage=%d err=%v", dashboardAttempts, dashboardCoverage, err)
	}

	// --- 9. offline refund: ledger flips, nothing sent to Stripe ---
	holder3 := mkUser("pay-offline@x.test")
	inv3 := grantTo(holder3, priced, "PAY-3")
	if r := admin.post("/api/v1/admin/invoices/"+inv3.ID+"/record-payment", obj("method", "check", "reference", "#42")); r.StatusCode != 204 {
		t.Fatalf("record offline: %d", r.StatusCode)
	}
	var offline apiInvoice
	decode(t, admin.get("/api/v1/invoices/"+inv3.ID), &offline)
	if len(offline.Payments) != 1 || offline.Payments[0].ID == "" {
		t.Fatalf("offline-paid invoice should expose its payment summary: %+v", offline.Payments)
	}
	offlinePaymentID := offline.Payments[0].ID
	before := len(e.fakeStripe.RefundedIntents())
	emailsBeforeOffline := refundEmails(t, e)
	if r := admin.post("/api/v1/admin/payments/"+offlinePaymentID+"/refund", nil); r.StatusCode != 204 {
		t.Fatalf("offline refund: %d", r.StatusCode)
	}
	if n := refundEmails(t, e); n != emailsBeforeOffline+1 {
		t.Fatalf("offline refund must email the holder once, got %d want %d", n, emailsBeforeOffline+1)
	}
	if after := len(e.fakeStripe.RefundedIntents()); after != before {
		t.Fatal("an offline refund must not call Stripe")
	}
	decode(t, admin.get("/api/v1/invoices/"+inv3.ID), &offline)
	if offline.Status != "open" || offline.BalanceCents != 35000 || reraised(offline) != 1 {
		t.Fatalf("an offline refund-only re-owes the permit fee: %+v", offline)
	}

	// --- 9b. refund AND cancel: the permit is revoked first, so its fee stays refunded ---
	holder4 := mkUser("pay-cancel@x.test")
	inv4 := grantTo(holder4, priced, "PAY-4")
	if r := admin.post("/api/v1/admin/invoices/"+inv4.ID+"/record-payment", obj("method", "cash")); r.StatusCode != 204 {
		t.Fatalf("record cash: %d", r.StatusCode)
	}
	var cancelled apiInvoice
	decode(t, admin.get("/api/v1/invoices/"+inv4.ID), &cancelled)
	if r := admin.post("/api/v1/admin/payments/"+cancelled.Payments[0].ID+"/refund", obj("cancelPermit", true)); r.StatusCode != 204 {
		t.Fatalf("refund and cancel: %d", r.StatusCode)
	}
	decode(t, admin.get("/api/v1/invoices/"+inv4.ID), &cancelled)
	if cancelled.Status != "refunded" || cancelled.BalanceCents != 0 || reraised(cancelled) != 0 {
		t.Fatalf("refund and cancel must leave the fee refunded and nothing owed: %+v", cancelled)
	}
	var permitStatus string
	if err := e.superPool.QueryRow(ctx, `SELECT status FROM permits WHERE permit_number='PAY-4'`).Scan(&permitStatus); err != nil || permitStatus != "revoked" {
		t.Fatalf("refund and cancel must revoke the permit: status=%q err=%v", permitStatus, err)
	}
	// --- 9c. revoke with and without refund, from the permit's side ---
	// Revoke WITHOUT refund: the permit ends, its paid fee stands.
	holder6 := mkUser("pay-revoke-keep@x.test")
	inv6 := grantTo(holder6, priced, "PAY-6")
	if r := admin.post("/api/v1/admin/invoices/"+inv6.ID+"/record-payment", obj("method", "check")); r.StatusCode != 204 {
		t.Fatalf("record check: %d", r.StatusCode)
	}
	var permit6 string
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM permits WHERE permit_number='PAY-6'`).Scan(&permit6); err != nil {
		t.Fatalf("permit PAY-6: %v", err)
	}
	emailsBeforeRevoke := refundEmails(t, e)
	var kept struct{ RefundedCount, RefundedCents int }
	decode(t, admin.post("/api/v1/admin/permits/"+permit6+"/revoke", obj("refund", false)), &kept)
	var inv6After apiInvoice
	decode(t, admin.get("/api/v1/invoices/"+inv6.ID), &inv6After)
	if kept.RefundedCount != 0 || inv6After.Status != "paid" || refundEmails(t, e) != emailsBeforeRevoke {
		t.Fatalf("revoke without refund must leave the payment standing: result=%+v invoice=%+v", kept, inv6After)
	}
	// Revoke AND refund: revoked first, then every payment on it refunded in full; the fee
	// stays refunded (not owed again) because the permit is no longer active.
	holder7 := mkUser("pay-revoke-refund@x.test")
	inv7 := grantTo(holder7, priced, "PAY-7")
	if r := admin.post("/api/v1/admin/invoices/"+inv7.ID+"/record-payment", obj("method", "cash")); r.StatusCode != 204 {
		t.Fatalf("record cash: %d", r.StatusCode)
	}
	var permit7 string
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM permits WHERE permit_number='PAY-7'`).Scan(&permit7); err != nil {
		t.Fatalf("permit PAY-7: %v", err)
	}
	var refunded7 struct{ RefundedCount, RefundedCents int }
	r7 := admin.post("/api/v1/admin/permits/"+permit7+"/revoke", obj("refund", true))
	if r7.StatusCode != 200 {
		t.Fatalf("revoke and refund: %d", r7.StatusCode)
	}
	decode(t, r7, &refunded7)
	var inv7After apiInvoice
	decode(t, admin.get("/api/v1/invoices/"+inv7.ID), &inv7After)
	if refunded7.RefundedCount != 1 || refunded7.RefundedCents != 35000 || inv7After.Status != "refunded" || reraised(inv7After) != 0 {
		t.Fatalf("revoke and refund must refund the fee and owe nothing: result=%+v invoice=%+v", refunded7, inv7After)
	}
	if n := refundEmails(t, e); n != emailsBeforeRevoke+1 {
		t.Fatalf("revoke and refund must send one refund email, got %d want %d", n, emailsBeforeRevoke+1)
	}
	var status7 string
	if err := e.superPool.QueryRow(ctx, `SELECT status FROM permits WHERE id=$1`, permit7).Scan(&status7); err != nil || status7 != "revoked" {
		t.Fatalf("revoke and refund must revoke: status=%q err=%v", status7, err)
	}

	// A payment that cannot be refunded is refused BEFORE anything is revoked: PAY-3's check
	// payment is already refunded, so "refund and cancel" answers 409 and PAY-3 stays active.
	if r := admin.post("/api/v1/admin/payments/"+offlinePaymentID+"/refund", obj("cancelPermit", true)); r.StatusCode != 409 {
		t.Fatalf("refund and cancel of a refunded payment must be refused: %d", r.StatusCode)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT status FROM permits WHERE permit_number='PAY-3'`).Scan(&permitStatus); err != nil || permitStatus != "active" {
		t.Fatalf("a refused refund must not revoke the permit: status=%q err=%v", permitStatus, err)
	}

	// --- 10. multi-payment invoice: list exposes both; status derives after each refund ---
	var holder3ID string
	if err := e.superPool.QueryRow(ctx,
		`SELECT id::text FROM users WHERE tenant_id=$1 AND email='pay-offline@x.test'`, e.tenantID).Scan(&holder3ID); err != nil {
		t.Fatalf("offline holder id: %v", err)
	}
	var split apiInvoice
	decode(t, admin.post("/api/v1/admin/invoices", obj(
		"holderUserId", holder3ID, "memo", "Split payment",
		"lines", []any{
			obj("description", "Line A", "amountCents", 1200, "glCodeId", feeGL),
			obj("description", "Line B", "amountCents", 1800, "glCodeId", feeGL),
		},
	)), &split)
	if len(split.Charges) != 2 {
		t.Fatalf("split invoice lines: %+v", split)
	}
	for _, line := range split.Charges {
		if r := admin.post("/api/v1/admin/charges/"+line.ID+"/record-payment", obj("method", "check")); r.StatusCode != 204 {
			t.Fatalf("split line payment: %d", r.StatusCode)
		}
	}
	// This is the actual list endpoint consumed by AdminInvoices, not a fabricated detail.
	var listed []apiInvoice
	decode(t, admin.get("/api/v1/admin/invoices"), &listed)
	var listedSplit *apiInvoice
	for i := range listed {
		if listed[i].ID == split.ID {
			listedSplit = &listed[i]
		}
	}
	if listedSplit == nil || len(listedSplit.Payments) != 2 {
		t.Fatalf("admin list must expose both refundable payments: %+v", listedSplit)
	}
	firstPayment := listedSplit.Payments[0].ID
	secondPayment := listedSplit.Payments[1].ID
	emailsBeforeSplit := refundEmails(t, e)
	if r := admin.post("/api/v1/admin/payments/"+firstPayment+"/refund", nil); r.StatusCode != 204 {
		t.Fatalf("first split refund: %d", r.StatusCode)
	}
	if n := refundEmails(t, e); n != emailsBeforeSplit+1 {
		t.Fatalf("first split refund must email the holder once, got %d want %d", n, emailsBeforeSplit+1)
	}
	decode(t, admin.get("/api/v1/invoices/"+split.ID), &split)
	if split.Status != "paid" {
		t.Fatalf("mixed paid/refunded invoice must remain paid: %+v", split)
	}
	if r := admin.post("/api/v1/admin/payments/"+secondPayment+"/refund", nil); r.StatusCode != 204 {
		t.Fatalf("second split refund: %d", r.StatusCode)
	}
	if n := refundEmails(t, e); n != emailsBeforeSplit+2 {
		t.Fatalf("second split refund must email the holder once more, got %d want %d", n, emailsBeforeSplit+2)
	}
	decode(t, admin.get("/api/v1/invoices/"+split.ID), &split)
	if split.Status != "refunded" {
		t.Fatalf("all-refunded invoice should derive refunded: %+v", split)
	}

	// --- 11. part-payments by the harbormaster (offline) ---
	// A fisherman gets the permit in January and pays in parts. Each part splits the owed
	// line: the paid part becomes its own line, the rest stays owed.
	holderP := mkUser("pay-parts@x.test")
	invP := grantTo(holderP, priced, "PAY-P")
	sumBy := func(inv apiInvoice, status string) int {
		n := 0
		for _, c := range inv.Charges {
			if c.Status == status && c.Kind != "convenience_fee" {
				n += c.AmountCents
			}
		}
		return n
	}
	for _, bad := range []struct {
		amount int
		why    string
	}{{35001, "more than owed"}, {99, "below the minimum"}} {
		if r := admin.post("/api/v1/admin/invoices/"+invP.ID+"/record-payment", obj("method", "cash", "amountCents", bad.amount)); r.StatusCode != 400 {
			t.Fatalf("part-payment %s: want 400, got %d", bad.why, r.StatusCode)
		}
	}
	if r := admin.post("/api/v1/admin/invoices/"+invP.ID+"/record-payment", obj("method", "cash", "amountCents", 10000)); r.StatusCode != 204 {
		t.Fatalf("first part-payment: %d", r.StatusCode)
	}
	var partInv apiInvoice
	decode(t, admin.get("/api/v1/invoices/"+invP.ID), &partInv)
	if partInv.Status != "open" || partInv.BalanceCents != 25000 || sumBy(partInv, "paid") != 10000 || sumBy(partInv, "owed") != 25000 {
		t.Fatalf("after a $100 part-payment: %+v", partInv)
	}
	var appliedCents *int
	if err := e.superPool.QueryRow(ctx, `SELECT applied_cents FROM payments WHERE holder_user_id=(SELECT id FROM users WHERE email='pay-parts@x.test')`).Scan(&appliedCents); err != nil || appliedCents == nil || *appliedCents != 10000 {
		t.Fatalf("a part-payment records applied_cents: %v %v", appliedCents, err)
	}
	// The rest, as the whole remaining balance.
	if r := admin.post("/api/v1/admin/invoices/"+invP.ID+"/record-payment", obj("method", "check", "reference", "#1")); r.StatusCode != 204 {
		t.Fatalf("remaining balance: %d", r.StatusCode)
	}
	decode(t, admin.get("/api/v1/invoices/"+invP.ID), &partInv)
	if partInv.Status != "paid" || partInv.BalanceCents != 0 || sumBy(partInv, "paid") != 35000 {
		t.Fatalf("after paying the rest: %+v", partInv)
	}

	// --- 12. refund from the permit's side: every payment refunded, the permit back to unpaid ---
	var permitP string
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM permits WHERE permit_number='PAY-P'`).Scan(&permitP); err != nil {
		t.Fatalf("permit PAY-P: %v", err)
	}
	var refundAll struct{ RefundedCount, RefundedCents int }
	rp := admin.post("/api/v1/admin/permits/"+permitP+"/refund", obj("cancelPermit", false))
	if rp.StatusCode != 200 {
		t.Fatalf("permit refund: %d", rp.StatusCode)
	}
	decode(t, rp, &refundAll)
	decode(t, admin.get("/api/v1/invoices/"+invP.ID), &partInv)
	if refundAll.RefundedCount != 2 || refundAll.RefundedCents != 35000 || partInv.Status != "open" || partInv.BalanceCents != 35000 {
		t.Fatalf("a full refund puts the whole fee back as owed: result=%+v invoice=%+v", refundAll, partInv)
	}
	// Nothing paid is standing now, so a second refund is refused with a reason.
	if r := admin.post("/api/v1/admin/permits/"+permitP+"/refund", nil); r.StatusCode != 409 {
		t.Fatalf("refund with nothing paid: want 409, got %d", r.StatusCode)
	}

	// --- 13. a part-payment online, with the pass-through fee priced on the part ---
	if r := putJSON(admin, "/api/v1/admin/finance-settings", obj(
		"convenienceFeeMode", "pass_through", "convenienceFeePercentBp", 290,
		"convenienceFeeFixedCents", 30, "convenienceFeeGlCodeId", feeGL,
	)); r.StatusCode != 200 {
		t.Fatalf("set pass-through: %d", r.StatusCode)
	}
	holderO := mkUser("pay-parts-online@x.test")
	invO := grantTo(holderO, priced, "PAY-O")
	if r := holderO.post("/api/v1/invoices/"+invO.ID+"/checkout", obj("amountCents", 40000)); r.StatusCode != 400 {
		t.Fatalf("online part-payment above the balance: want 400, got %d", r.StatusCode)
	}
	var partStart struct {
		SessionId string `json:"sessionId"`
	}
	decode(t, holderO.post("/api/v1/invoices/"+invO.ID+"/checkout", obj("amountCents", 10000)), &partStart)
	partFee := finance.ConvenienceFeeCents(10000, 290, 30)
	partSess := e.fakeStripe.Session(partStart.SessionId)
	if len(partSess.Lines) != 2 || partSess.Lines[0].AmountCents != 10000 || partSess.Lines[1].AmountCents != partFee {
		t.Fatalf("an online part-payment is one part line plus the fee on the part: %+v", partSess.Lines)
	}
	// Resuming the same attempt (a double click) returns the same session, not a new one.
	var again struct {
		SessionId string `json:"sessionId"`
	}
	decode(t, holderO.post("/api/v1/invoices/"+invO.ID+"/checkout", obj("amountCents", 10000)), &again)
	if again.SessionId != partStart.SessionId {
		t.Fatalf("a repeat start must resume the same session: %s vs %s", again.SessionId, partStart.SessionId)
	}
	if c := postWebhook(t, e, completed(partStart.SessionId, "pi_part_online", invO.ID, 10000+partFee, "paid")); c != http.StatusOK {
		t.Fatalf("part-payment settlement: %d", c)
	}
	var onlineInv apiInvoice
	decode(t, holderO.get("/api/v1/invoices/"+invO.ID), &onlineInv)
	feePaid := 0
	for _, c := range onlineInv.Charges {
		if c.Kind == "convenience_fee" && c.Status == "paid" {
			feePaid += c.AmountCents
		}
	}
	if onlineInv.Status != "open" || onlineInv.BalanceCents != 25000 || sumBy(onlineInv, "paid") != 10000 || feePaid != partFee {
		t.Fatalf("after an online part-payment: fee paid=%d invoice=%+v", feePaid, onlineInv)
	}
	// Re-delivery settles nothing twice.
	if c := postWebhook(t, e, completed(partStart.SessionId, "pi_part_online", invO.ID, 10000+partFee, "paid")); c != http.StatusOK {
		t.Fatalf("re-delivered part settlement: %d", c)
	}
	decode(t, holderO.get("/api/v1/invoices/"+invO.ID), &onlineInv)
	if onlineInv.BalanceCents != 25000 || sumBy(onlineInv, "paid") != 10000 {
		t.Fatalf("re-delivery must not allocate again: %+v", onlineInv)
	}
	if r := putJSON(admin, "/api/v1/admin/finance-settings", obj(
		"convenienceFeeMode", "absorb", "convenienceFeePercentBp", 290,
		"convenienceFeeFixedCents", 30, "convenienceFeeGlCodeId", feeGL,
	)); r.StatusCode != 200 {
		t.Fatalf("restore absorb: %d", r.StatusCode)
	}

	// --- 14. part-payment edge cases ---
	holderQ := mkUser("pay-parts-edges@x.test")
	invQ := grantTo(holderQ, priced, "PAY-Q")
	// A part-payment that would leave a few cents owed is refused: no card can be charged that.
	if r := admin.post("/api/v1/admin/invoices/"+invQ.ID+"/record-payment", obj("method", "cash", "amountCents", 34950)); r.StatusCode != 400 {
		t.Fatalf("part-payment leaving 50 cents: want 400, got %d", r.StatusCode)
	}
	if r := admin.post("/api/v1/admin/invoices/"+invQ.ID+"/record-payment", obj("method", "cash", "amountCents", 10000)); r.StatusCode != 204 {
		t.Fatalf("offline part-payment: %d", r.StatusCode)
	}
	var cashQ string
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM payments WHERE holder_user_id=(SELECT id FROM users WHERE email='pay-parts-edges@x.test') AND status='succeeded'`).Scan(&cashQ); err != nil {
		t.Fatalf("cash payment: %v", err)
	}
	// The boater opens a $50 part-payment, then asks for $80: the first session is expired
	// and a new one priced for $80, never the old amount handed back.
	var s50, s80 struct {
		SessionId string `json:"sessionId"`
	}
	decode(t, holderQ.post("/api/v1/invoices/"+invQ.ID+"/checkout", obj("amountCents", 5000)), &s50)
	// While that card payment is open, refunding the earlier cash part is refused BEFORE any
	// money moves (the ledger could not record it until the checkout finishes).
	if r := admin.post("/api/v1/admin/payments/"+cashQ+"/refund", nil); r.StatusCode != 409 {
		t.Fatalf("refund during an open checkout: want 409, got %d", r.StatusCode)
	}
	var permitQ string
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM permits WHERE permit_number='PAY-Q'`).Scan(&permitQ); err != nil {
		t.Fatalf("permit PAY-Q: %v", err)
	}
	if r := admin.post("/api/v1/admin/permits/"+permitQ+"/revoke", obj("refund", true)); r.StatusCode != 409 {
		t.Fatalf("revoke and refund during an open checkout: want 409, got %d", r.StatusCode)
	}
	var statusQ string
	if err := e.superPool.QueryRow(ctx, `SELECT status FROM permits WHERE id=$1`, permitQ).Scan(&statusQ); err != nil || statusQ != "active" {
		t.Fatalf("a refused revoke-and-refund must not revoke: %q %v", statusQ, err)
	}
	decode(t, holderQ.post("/api/v1/invoices/"+invQ.ID+"/checkout", obj("amountCents", 8000)), &s80)
	if s80.SessionId == "" || s80.SessionId == s50.SessionId {
		t.Fatalf("a new amount must get a new session: %q vs %q", s80.SessionId, s50.SessionId)
	}
	if sess := e.fakeStripe.Session(s80.SessionId); len(sess.Lines) != 1 || sess.Lines[0].AmountCents != 8000 {
		t.Fatalf("the new session is for the new amount: %+v", sess.Lines)
	}
	var s50Status string
	if err := e.superPool.QueryRow(ctx, `SELECT status FROM payments WHERE stripe_checkout_session_id=$1`, s50.SessionId).Scan(&s50Status); err != nil || s50Status != "failed" {
		t.Fatalf("the replaced attempt must be failed: %q %v", s50Status, err)
	}
	// Asking for an amount that would be refused (more than is owed) must NOT expire the
	// session already open: the payer keeps it.
	if r := holderQ.post("/api/v1/invoices/"+invQ.ID+"/checkout", obj("amountCents", 99999)); r.StatusCode != 400 {
		t.Fatalf("an invalid new amount: want 400, got %d", r.StatusCode)
	}
	var s80Status string
	if err := e.superPool.QueryRow(ctx, `SELECT status FROM payments WHERE stripe_checkout_session_id=$1`, s80.SessionId).Scan(&s80Status); err != nil || s80Status != "pending" {
		t.Fatalf("a refused new amount must leave the open session pending: %q %v", s80Status, err)
	}

	// --- 15. choose card or bank: each method's fee first, then a session for that method ---
	type payOption struct {
		Method            string  `json:"method"`
		Available         bool    `json:"available"`
		UnavailableReason *string `json:"unavailableReason"`
		FeeCents          int     `json:"feeCents"`
		TotalCents        int     `json:"totalCents"`
		Settles           string  `json:"settles"`
	}
	options := func(c *client, invID, query string) map[string]payOption {
		t.Helper()
		var list []payOption
		r := c.get("/api/v1/invoices/" + invID + "/payment-options" + query)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("payment options %s%s: %d", invID, query, r.StatusCode)
		}
		decode(t, r, &list)
		if len(list) != 2 || list[0].Method != "card" || list[1].Method != "us_bank_account" {
			t.Fatalf("want card then bank: %+v", list)
		}
		return map[string]payOption{"card": list[0], "bank": list[1]}
	}
	setFees := func(mode string, contributionCap any) {
		t.Helper()
		body := obj(
			"convenienceFeeMode", mode, "convenienceFeePercentBp", 290,
			"convenienceFeeFixedCents", 30, "convenienceFeeGlCodeId", feeGL,
			"achFeePercentBp", 80, "achFeeFixedCents", 0, "achFeeCapCents", 500,
		)
		if contributionCap != nil {
			body["contributionCapCents"] = contributionCap
		}
		if r := putJSON(admin, "/api/v1/admin/finance-settings", body); r.StatusCode != 200 {
			t.Fatalf("set fees %s cap=%v: %d", mode, contributionCap, r.StatusCode)
		}
	}
	policy := func(mode string, contributionCap *int) finance.FeePolicy {
		return finance.FeePolicy{
			Mode: mode, ContributionCap: contributionCap,
			Card: finance.MethodFee{PercentBp: 290, FixedCents: 30},
			Bank: finance.MethodFee{PercentBp: 80, CapCents: 500},
		}
	}
	big := mkPricedType("Big slip pay", "7500-BIG", 100000)
	holderM := mkUser("pay-methods@x.test")
	invM := grantTo(holderM, big, "PAY-M")

	// 15a. absorb with no cap: the town covers every fee. Bank is not active yet.
	setFees("absorb", nil)
	opts := options(holderM, invM.ID, "")
	if opts["card"].FeeCents != 0 || opts["bank"].FeeCents != 0 || opts["card"].TotalCents != 100000 || opts["bank"].TotalCents != 100000 {
		t.Fatalf("absorb with no cap: both fees 0: %+v", opts)
	}
	if !opts["card"].Available || opts["card"].Settles != "immediately" {
		t.Fatalf("card is available and immediate: %+v", opts["card"])
	}
	if opts["bank"].Available || opts["bank"].UnavailableReason == nil || *opts["bank"].UnavailableReason == "" ||
		opts["bank"].Settles != "in up to 4 business days" {
		t.Fatalf("bank is unavailable with a reason until the capability is active: %+v", opts["bank"])
	}
	// A part amount is priced on the part.
	if part := options(holderM, invM.ID, "?amountCents=20000"); part["card"].TotalCents != 20000 || part["bank"].TotalCents != 20000 {
		t.Fatalf("part amount options: %+v", part)
	}
	// A bad amount gets the checkout's own 400; a stranger gets the invoice's 404.
	if r := holderM.get("/api/v1/invoices/" + invM.ID + "/payment-options?amountCents=200000"); r.StatusCode != 400 {
		t.Fatalf("options above the balance: want 400, got %d", r.StatusCode)
	}
	if r := holderM.get("/api/v1/invoices/" + invM.ID + "/payment-options?amountCents=50"); r.StatusCode != 400 {
		t.Fatalf("options below the minimum: want 400, got %d", r.StatusCode)
	}
	if r := stranger.get("/api/v1/invoices/" + invM.ID + "/payment-options"); r.StatusCode != 404 {
		t.Fatalf("stranger options: want 404, got %d", r.StatusCode)
	}
	// Reading the options creates nothing.
	var attempts int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM payments WHERE checkout_invoice_id=$1`, invM.ID).Scan(&attempts); err != nil || attempts != 0 {
		t.Fatalf("options must not create a payment attempt: %d %v", attempts, err)
	}

	// 15b. a bank checkout while the account cannot take bank payments → 409 with a reason.
	r := holderM.post("/api/v1/invoices/"+invM.ID+"/checkout", obj("method", "us_bank_account"))
	if r.StatusCode != http.StatusConflict {
		t.Fatalf("bank checkout before the capability: want 409, got %d", r.StatusCode)
	}
	var refusal struct {
		Message string `json:"message"`
	}
	decode(t, r, &refusal)
	if refusal.Message != "This harbor cannot take bank payments yet." {
		t.Fatalf("bank refusal message: %q", refusal.Message)
	}
	if r := holderM.post("/api/v1/invoices/"+invM.ID+"/checkout", obj("method", "cheque")); r.StatusCode != 400 {
		t.Fatalf("an unknown method: want 400, got %d", r.StatusCode)
	}

	// Activate bank payments on the connected account; the status read persists it.
	e.fakeStripe.SetBankPaymentsStatus(acctID, "active")
	var bankSt struct {
		CanAcceptBankPayments bool `json:"canAcceptBankPayments"`
	}
	decode(t, admin.get("/api/v1/admin/finance/status"), &bankSt)
	if !bankSt.CanAcceptBankPayments {
		t.Fatal("bank payments should be enabled after the capability is active")
	}

	// 15b'. The capability is active, but the town's OWN Stripe settings have bank off (a
	// full-Dashboard account owns its payment method configuration). Stripe would refuse
	// every bank session, so we must not offer bank at all. Enable bank payments turns it on.
	e.fakeStripe.SetBankMethodEnabled(acctID, false)
	var offSt struct {
		BankPaymentsStatus    string `json:"bankPaymentsStatus"`
		BankMethodEnabled     bool   `json:"bankMethodEnabled"`
		CanAcceptBankPayments bool   `json:"canAcceptBankPayments"`
		CanAcceptPayments     bool   `json:"canAcceptPayments"`
	}
	decode(t, admin.get("/api/v1/admin/finance/status"), &offSt)
	if offSt.BankPaymentsStatus != "active" || offSt.BankMethodEnabled || offSt.CanAcceptBankPayments || !offSt.CanAcceptPayments {
		t.Fatalf("capability active, method off: bank must be unavailable, card unchanged: %+v", offSt)
	}
	if off := options(holderM, invM.ID, ""); off["bank"].Available || off["bank"].UnavailableReason == nil ||
		*off["bank"].UnavailableReason == "" || !off["card"].Available {
		t.Fatalf("method off: bank unavailable with a reason, card available: %+v", off)
	}
	if r := holderM.post("/api/v1/invoices/"+invM.ID+"/checkout", obj("method", "us_bank_account")); r.StatusCode != http.StatusConflict {
		t.Fatalf("bank checkout with the method off: want 409, got %d", r.StatusCode)
	}
	requestsBefore := e.fakeStripe.BankRequestCount()
	enable := admin.post("/api/v1/admin/finance/bank-payments", obj())
	if enable.StatusCode != http.StatusOK {
		t.Fatalf("enable bank payments: %d", enable.StatusCode)
	}
	decode(t, enable, &offSt)
	if !offSt.BankMethodEnabled || !offSt.CanAcceptBankPayments || e.fakeStripe.BankRequestCount() != requestsBefore+1 {
		t.Fatalf("Enable bank payments must turn the method on: %+v", offSt)
	}
	var methodOn bool
	if err := e.superPool.QueryRow(ctx, `SELECT bank_method_enabled FROM tenant_stripe_accounts WHERE stripe_account_id=$1`, acctID).
		Scan(&methodOn); err != nil || !methodOn {
		t.Fatalf("the method state must be stored: %v %v", methodOn, err)
	}
	if on := options(holderM, invM.ID, ""); !on["bank"].Available {
		t.Fatalf("method on: bank available: %+v", on["bank"])
	}

	// 15c. pass-through: card is grossed up; bank is the flat $5.00 cap on a large amount.
	setFees("pass_through", nil)
	opts = options(holderM, invM.ID, "")
	wantCard := finance.PayerFeeCents(finance.MethodCard, 100000, policy("pass_through", nil))
	if wantCard != finance.ConvenienceFeeCents(100000, 290, 30) {
		t.Fatalf("pass-through card fee must be the grossed-up fee: %d", wantCard)
	}
	if !opts["bank"].Available || opts["card"].FeeCents != wantCard || opts["bank"].FeeCents != 500 ||
		opts["card"].TotalCents != 100000+wantCard || opts["bank"].TotalCents != 100500 {
		t.Fatalf("pass-through options: %+v (want card %d, bank 500)", opts, wantCard)
	}

	// 15d. absorb with a $10 cap: the payer covers only the card fee above the cap.
	capTen := 1000
	setFees("absorb", 1000)
	opts = options(holderM, invM.ID, "")
	wantCapped := finance.PayerFeeCents(finance.MethodCard, 100000, policy("absorb", &capTen))
	if wantCapped <= 0 || opts["card"].FeeCents != wantCapped || opts["bank"].FeeCents != 0 {
		t.Fatalf("absorb with a cap: card %d (want %d), bank %d (want 0)", opts["card"].FeeCents, wantCapped, opts["bank"].FeeCents)
	}
	// The checkout charges exactly what the options stated (the payer now pays the excess).
	var capStart struct {
		SessionId string `json:"sessionId"`
	}
	decode(t, holderM.post("/api/v1/invoices/"+invM.ID+"/checkout", nil), &capStart)
	capSess := e.fakeStripe.Session(capStart.SessionId)
	if len(capSess.Lines) != 2 || capSess.Lines[1].AmountCents != wantCapped || capSess.Lines[1].Description != "Card processing fee" {
		t.Fatalf("absorb-with-cap card session: %+v", capSess.Lines)
	}

	// 15e. switching method with a session open: the card session is expired and failed,
	// and a new session opens for the bank only.
	setFees("pass_through", nil)
	var bankStart struct {
		SessionId string `json:"sessionId"`
	}
	decode(t, holderM.post("/api/v1/invoices/"+invM.ID+"/checkout", obj("method", "us_bank_account")), &bankStart)
	if bankStart.SessionId == "" || bankStart.SessionId == capStart.SessionId {
		t.Fatalf("a new method must get a new session: %q vs %q", bankStart.SessionId, capStart.SessionId)
	}
	if !e.fakeStripe.Session(capStart.SessionId).Expired {
		t.Fatal("the card session must be expired at Stripe")
	}
	var capStatus string
	if err := e.superPool.QueryRow(ctx, `SELECT status FROM payments WHERE stripe_checkout_session_id=$1`, capStart.SessionId).Scan(&capStatus); err != nil || capStatus != "failed" {
		t.Fatalf("the replaced card attempt must be failed: %q %v", capStatus, err)
	}
	bankSess := e.fakeStripe.Session(bankStart.SessionId)
	if !slices.Equal(bankSess.AllowedPaymentMethodTypes, []string{"us_bank_account"}) {
		t.Fatalf("a bank session allows the bank only: %+v", bankSess.AllowedPaymentMethodTypes)
	}
	var bankMethod, bankChannel string
	var bankAmount int
	if err := e.superPool.QueryRow(ctx,
		`SELECT method, channel, amount_cents FROM payments WHERE stripe_checkout_session_id=$1`, bankStart.SessionId).
		Scan(&bankMethod, &bankChannel, &bankAmount); err != nil {
		t.Fatalf("bank payment row: %v", err)
	}
	wantBank := finance.PayerFeeCents(finance.MethodBank, 100000, policy("pass_through", nil)) // 500
	if bankMethod != "us_bank_account" || bankChannel != "online" || bankAmount != 100000+wantBank {
		t.Fatalf("bank attempt: method=%q channel=%q amount=%d", bankMethod, bankChannel, bankAmount)
	}
	if len(bankSess.Lines) != 2 || bankSess.Lines[1].Description != "Bank processing fee" || bankSess.Lines[1].AmountCents != wantBank {
		t.Fatalf("bank fee line: %+v", bankSess.Lines)
	}
	var bankInv apiInvoice
	decode(t, admin.get("/api/v1/invoices/"+invM.ID), &bankInv)
	owedFeeLines := 0
	for _, c := range bankInv.Charges {
		if c.Kind == "convenience_fee" && c.Status == "owed" {
			owedFeeLines++
			if c.Description != "Bank processing fee" || c.AmountCents != wantBank || c.GlCode != "4700-CCFEE" {
				t.Fatalf("bank fee charge: %+v", c)
			}
		}
	}
	if owedFeeLines != 1 {
		t.Fatalf("only the bank attempt's fee is owed: %d", owedFeeLines)
	}
	// The same method again resumes the same session.
	var bankAgain struct {
		SessionId string `json:"sessionId"`
	}
	decode(t, holderM.post("/api/v1/invoices/"+invM.ID+"/checkout", obj("method", "us_bank_account")), &bankAgain)
	if bankAgain.SessionId != bankStart.SessionId {
		t.Fatalf("a repeat bank start must resume: %s vs %s", bankAgain.SessionId, bankStart.SessionId)
	}
	// Omitting the method means card: that is a change, so it switches back.
	var cardAgain struct {
		SessionId string `json:"sessionId"`
	}
	decode(t, holderM.post("/api/v1/invoices/"+invM.ID+"/checkout", nil), &cardAgain)
	if cardAgain.SessionId == bankStart.SessionId || !e.fakeStripe.Session(bankStart.SessionId).Expired {
		t.Fatal("switching back to card must expire the bank session")
	}
	if l := e.fakeStripe.Session(cardAgain.SessionId).Lines; len(l) != 2 || l[1].Description != "Card processing fee" || l[1].AmountCents != wantCard {
		t.Fatalf("card session after switching back: %+v", l)
	}
	if r := holderM.post("/api/v1/checkout/cancel", obj("invoiceId", invM.ID)); r.StatusCode != http.StatusNoContent {
		t.Fatalf("cancel: %d", r.StatusCode)
	}

	// 15f. RESUME: a lost Stripe response on a bank attempt, whole balance and part. The
	// retry rebuilds the IDENTICAL request (the fake refuses a reused key with different
	// parameters, as Stripe does), so Stripe returns the one session it made.
	for _, amount := range []int{0, 30000} {
		body := obj("method", "us_bank_account")
		if amount > 0 {
			body["amountCents"] = amount
		}
		before := e.fakeStripe.SessionCount()
		e.fakeStripe.FailNextCheckoutResponse(errors.New("connection reset"))
		if r := holderM.post("/api/v1/invoices/"+invM.ID+"/checkout", body); r.StatusCode < 500 {
			t.Fatalf("lost bank response (amount %d): want 5xx, got %d", amount, r.StatusCode)
		}
		var resumed struct {
			SessionId string `json:"sessionId"`
		}
		rr := holderM.post("/api/v1/invoices/"+invM.ID+"/checkout", body)
		if rr.StatusCode != http.StatusOK {
			t.Fatalf("resume bank attempt (amount %d): %d", amount, rr.StatusCode)
		}
		decode(t, rr, &resumed)
		if e.fakeStripe.SessionCount() != before+1 {
			t.Fatalf("resume must not create a second session (amount %d)", amount)
		}
		rs := e.fakeStripe.Session(resumed.SessionId)
		subtotal := 100000
		if amount > 0 {
			subtotal = amount
		}
		fee := finance.PayerFeeCents(finance.MethodBank, subtotal, policy("pass_through", nil))
		if last := rs.Lines[len(rs.Lines)-1]; last.Description != "Bank processing fee" || last.AmountCents != fee {
			t.Fatalf("resumed bank fee line (amount %d): %+v", amount, rs.Lines)
		}
		if !slices.Equal(rs.AllowedPaymentMethodTypes, []string{"us_bank_account"}) {
			t.Fatalf("resumed bank session allows the bank only: %+v", rs.AllowedPaymentMethodTypes)
		}
		if r := holderM.post("/api/v1/checkout/cancel", obj("invoiceId", invM.ID)); r.StatusCode != http.StatusNoContent {
			t.Fatalf("cancel resumed attempt: %d", r.StatusCode)
		}
	}
	setFees("absorb", nil)

	// --- 16. the bank (ACH) lifecycle: paid at authorization, reversed if the bank returns it ---
	// (A CARD attempt that completes unpaid stays pending: section 6 covers that.)
	checkoutEvent := func(typ, sessionID, intent, invoiceID string, amount int, paymentStatus string) []byte {
		return fmt.Appendf(nil,
			`{"id":"evt_%s_%s","object":"event","type":%q,"account":%q,"data":{"object":{"id":%q,"payment_intent":%q,"payment_status":%q,"amount_total":%d,"currency":"usd","metadata":{"invoiceId":%q}}}}`,
			typ, sessionID, typ, acctID, sessionID, intent, paymentStatus, amount, invoiceID)
	}
	type bankPayment struct {
		ID, Status, Brand, Last4 string
		Failed                   bool
	}
	paymentBySession := func(sessionID string) bankPayment {
		t.Helper()
		var p bankPayment
		var brand, last4 *string
		if err := e.superPool.QueryRow(ctx,
			`SELECT id::text, status, card_brand, card_last4, ach_failed_at IS NOT NULL FROM payments WHERE stripe_checkout_session_id=$1`, sessionID).
			Scan(&p.ID, &p.Status, &brand, &last4, &p.Failed); err != nil {
			t.Fatalf("payment for %s: %v", sessionID, err)
		}
		if brand != nil {
			p.Brand = *brand
		}
		if last4 != nil {
			p.Last4 = *last4
		}
		return p
	}
	failedEmails := func() (holderMails, adminMails int) {
		t.Helper()
		if err := e.superPool.QueryRow(ctx,
			`SELECT count(*) FROM email_messages WHERE kind='payment_failed' AND tenant_id=$1`, e.tenantID).Scan(&holderMails); err != nil {
			t.Fatalf("count payment_failed emails: %v", err)
		}
		for _, m := range e.mail.to(e.adminEmail) {
			if m.Subject == "A bank payment failed" {
				adminMails++
			}
		}
		return holderMails, adminMails
	}
	startBank := func(c *client, invID string, amount int) string {
		t.Helper()
		body := obj("method", "us_bank_account")
		if amount > 0 {
			body["amountCents"] = amount
		}
		var st struct {
			SessionId string `json:"sessionId"`
		}
		r := c.post("/api/v1/invoices/"+invID+"/checkout", body)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("bank checkout %s: %d", invID, r.StatusCode)
		}
		decode(t, r, &st)
		return st.SessionId
	}
	// queueFlag reads the console queue's paymentFailed for the record with this permit number.
	queueFlag := func(permitNumber string) bool {
		t.Helper()
		var queue []struct {
			PermitNumber  *string `json:"permitNumber"`
			PaymentFailed *bool   `json:"paymentFailed"`
		}
		decode(t, admin.get("/api/v1/admin/applications"), &queue)
		for _, q := range queue {
			if q.PermitNumber != nil && *q.PermitNumber == permitNumber {
				return q.PaymentFailed != nil && *q.PaymentFailed
			}
		}
		t.Fatalf("no queue record for %s", permitNumber)
		return false
	}
	usd := func(cents int) string { return fmt.Sprintf("$%d.%02d", cents/100, cents%100) } // under $1,000 here
	type activityLine struct {
		Kind, ActorKind, Summary, Detail, At string
	}
	recordActivity := func(permitNumber string) []activityLine {
		t.Helper()
		var v struct {
			Activity []activityLine `json:"activity"`
		}
		decode(t, admin.get("/api/v1/permits/view/"+permitNumber), &v)
		return v.Activity
	}
	hasSummary := func(lines []activityLine, summary string) *activityLine {
		for i := range lines {
			if lines[i].Summary == summary {
				return &lines[i]
			}
		}
		return nil
	}
	setFees("pass_through", nil)
	bankFee := func(subtotal int) int {
		return finance.PayerFeeCents(finance.MethodBank, subtotal, policy("pass_through", nil))
	}

	// 16a. whole balance: completed + unpaid → the ledger is PAID now, the payment processing.
	holderB := mkUser("pay-bank@x.test")
	invB := grantTo(holderB, priced, "PAY-B")
	sessB := startBank(holderB, invB.ID, 0)
	amountB := 35000 + bankFee(35000)
	e.fakeStripe.SetBankPayment("pi_bank_ok", "6789")
	completedB := checkoutEvent("checkout.session.completed", sessB, "pi_bank_ok", invB.ID, amountB, "unpaid")
	if c := postWebhook(t, e, completedB); c != http.StatusOK {
		t.Fatalf("bank completed: want 200, got %d", c)
	}
	var bInv apiInvoice
	decode(t, holderB.get("/api/v1/invoices/"+invB.ID), &bInv)
	if bInv.Status != "paid" || bInv.BalanceCents != 0 {
		t.Fatalf("an authorized bank payment counts as paid: %+v", bInv)
	}
	for _, c := range bInv.Charges {
		if c.Status != "paid" || c.Method != "us_bank_account" || c.PaymentID == nil {
			t.Fatalf("every line is paid by the bank payment: %+v", c)
		}
	}
	pB := paymentBySession(sessB)
	if pB.Status != "processing" || pB.Brand != "us_bank_account" || pB.Last4 != "6789" || pB.Failed {
		t.Fatalf("the bank payment is processing and names its account: %+v", pB)
	}
	// The clearing payment shows on the invoice and the record, and it is not a failure.
	if len(bInv.Payments) != 1 || bInv.Payments[0].Status != "processing" || bInv.Payments[0].CreatedAt == nil ||
		bInv.Payments[0].AchFailedAt != nil || bInv.Payments[0].Method != "us_bank_account" {
		t.Fatalf("the invoice lists the clearing bank payment: %+v", bInv.Payments)
	}
	if hasSummary(recordActivity("PAY-B"), fmt.Sprintf("Paid %s by Bank •••• 6789 (clearing)", usd(amountB))) == nil {
		t.Fatalf("the record says the bank payment is clearing: %+v", recordActivity("PAY-B"))
	}
	if queueFlag("PAY-B") {
		t.Fatal("a clearing payment is not a failed payment")
	}
	var pollB struct {
		Status string `json:"status"`
	}
	decode(t, holderB.get("/api/v1/checkout/status?session="+sessB), &pollB)
	if pollB.Status != "processing" {
		t.Fatalf("status poll while clearing: %q", pollB.Status)
	}
	// Re-delivery changes nothing.
	if c := postWebhook(t, e, completedB); c != http.StatusOK {
		t.Fatalf("re-delivered bank completed: %d", c)
	}
	decode(t, holderB.get("/api/v1/invoices/"+invB.ID), &bInv)
	if bInv.Status != "paid" || len(bInv.Charges) != 2 || paymentBySession(sessB).Status != "processing" {
		t.Fatalf("re-delivery must not change a processing payment: %+v", bInv)
	}
	// Nothing is owed, so no second payment can start while the first is clearing.
	if r := holderB.post("/api/v1/invoices/"+invB.ID+"/checkout", obj("method", "us_bank_account")); r.StatusCode != http.StatusConflict {
		t.Fatalf("a second payment while clearing: want 409, got %d", r.StatusCode)
	}
	// A refund must wait until the bank clears the debit: Stripe cannot refund it yet.
	rr := admin.post("/api/v1/admin/payments/"+pB.ID+"/refund", nil)
	if rr.StatusCode != http.StatusConflict {
		t.Fatalf("refund while clearing: want 409, got %d", rr.StatusCode)
	}
	var clearing struct {
		Message string `json:"message"`
	}
	decode(t, rr, &clearing)
	if clearing.Message != "Wait until the bank payment clears before refunding it." {
		t.Fatalf("refund-while-clearing message: %q", clearing.Message)
	}
	var permitB string
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM permits WHERE permit_number='PAY-B'`).Scan(&permitB); err != nil {
		t.Fatalf("permit PAY-B: %v", err)
	}
	rp = admin.post("/api/v1/admin/permits/"+permitB+"/refund", obj("cancelPermit", true))
	if rp.StatusCode != http.StatusConflict {
		t.Fatalf("permit refund while clearing: want 409, got %d", rp.StatusCode)
	}
	decode(t, rp, &clearing)
	if clearing.Message != "Wait until the bank payment clears before refunding it." {
		t.Fatalf("permit-refund-while-clearing message: %q", clearing.Message)
	}
	var permitBStatus string
	if err := e.superPool.QueryRow(ctx, `SELECT status FROM permits WHERE id=$1`, permitB).Scan(&permitBStatus); err != nil || permitBStatus != "active" {
		t.Fatalf("a refused refund-and-cancel must not revoke: %q %v", permitBStatus, err)
	}
	// The bank clears it: the payment succeeds, the ledger stays as it is.
	succeededB := checkoutEvent("checkout.session.async_payment_succeeded", sessB, "pi_bank_ok", invB.ID, amountB, "paid")
	for i := range 2 { // the second delivery is a re-delivery and changes nothing
		if c := postWebhook(t, e, succeededB); c != http.StatusOK {
			t.Fatalf("async succeeded (delivery %d): %d", i+1, c)
		}
		var clearedAt *string
		if err := e.superPool.QueryRow(ctx, `SELECT succeeded_at::text FROM payments WHERE id=$1`, pB.ID).Scan(&clearedAt); err != nil || clearedAt == nil {
			t.Fatalf("a cleared payment records when: %v %v", clearedAt, err)
		}
		decode(t, holderB.get("/api/v1/invoices/"+invB.ID), &bInv)
		if p := paymentBySession(sessB); p.Status != "succeeded" || bInv.Status != "paid" || len(bInv.Charges) != 2 {
			t.Fatalf("after the bank clears (delivery %d): payment %+v invoice %+v", i+1, p, bInv)
		}
	}
	// A late failure event for a cleared payment changes nothing and emails no one.
	if c := postWebhook(t, e, checkoutEvent("checkout.session.async_payment_failed", sessB, "pi_bank_ok", invB.ID, amountB, "unpaid")); c != http.StatusOK {
		t.Fatalf("stale failure: %d", c)
	}
	if h, a := failedEmails(); h != 0 || a != 0 || paymentBySession(sessB).Status != "succeeded" {
		t.Fatalf("a stale failure must not reverse a cleared payment: holder=%d admin=%d", h, a)
	}

	// 16b. the bank returns the debit AFTER it counted as paid.
	holderF := mkUser("pay-bank-fail@x.test")
	invF := grantTo(holderF, priced, "PAY-BF")
	sessF := startBank(holderF, invF.ID, 0)
	amountF := 35000 + bankFee(35000)
	e.fakeStripe.SetBankPayment("pi_bank_fail", "6789")
	if c := postWebhook(t, e, checkoutEvent("checkout.session.completed", sessF, "pi_bank_fail", invF.ID, amountF, "unpaid")); c != http.StatusOK {
		t.Fatalf("bank completed (to fail): %d", c)
	}
	var fInv apiInvoice
	decode(t, holderF.get("/api/v1/invoices/"+invF.ID), &fInv)
	if fInv.Status != "paid" {
		t.Fatalf("the bank payment first appears paid: %+v", fInv)
	}
	pF := paymentBySession(sessF)
	failedF := checkoutEvent("checkout.session.async_payment_failed", sessF, "pi_bank_fail", invF.ID, amountF, "unpaid")
	for i := range 2 { // the second delivery is a re-delivery: no ledger change, no email
		if c := postWebhook(t, e, failedF); c != http.StatusOK {
			t.Fatalf("async failed (delivery %d): %d", i+1, c)
		}
		decode(t, holderF.get("/api/v1/invoices/"+invF.ID), &fInv)
		if fInv.Status != "open" || fInv.BalanceCents != 35000 {
			t.Fatalf("the fee is owed again on the same invoice (delivery %d): %+v", i+1, fInv)
		}
		owedLines, voidFees := 0, 0
		for _, c := range fInv.Charges {
			switch {
			case c.Kind == "convenience_fee":
				if c.Status != "void" {
					t.Fatalf("the failed payment's fee line is void: %+v", c)
				}
				voidFees++
			case c.Status == "owed":
				owedLines++
				// The owed line keeps the link to the failed payment (the queue reads it).
				if c.PaymentID == nil || *c.PaymentID != pF.ID || c.Method != "" {
					t.Fatalf("the owed line links the failed payment and names no method: %+v", c)
				}
			default:
				t.Fatalf("unexpected line after the failure: %+v", c)
			}
		}
		if owedLines != 1 || voidFees != 1 {
			t.Fatalf("one owed line and one void fee: owed=%d void=%d", owedLines, voidFees)
		}
		if p := paymentBySession(sessF); p.Status != "failed" || !p.Failed {
			t.Fatalf("the payment is failed with ach_failed_at: %+v", p)
		}
		var permitFStatus string
		if err := e.superPool.QueryRow(ctx, `SELECT status FROM permits WHERE permit_number='PAY-BF'`).Scan(&permitFStatus); err != nil || permitFStatus != "active" {
			t.Fatalf("the permit stays issued: %q %v", permitFStatus, err)
		}
		if h, a := failedEmails(); h != 1 || a != 1 {
			t.Fatalf("exactly one holder and one harbormaster email (delivery %d): holder=%d admin=%d", i+1, h, a)
		}
	}
	var failedTo string
	if err := e.superPool.QueryRow(ctx,
		`SELECT recipient_email FROM email_messages WHERE kind='payment_failed' AND tenant_id=$1`, e.tenantID).Scan(&failedTo); err != nil || failedTo != "pay-bank-fail@x.test" {
		t.Fatalf("the holder is emailed: %q %v", failedTo, err)
	}
	holderMail := e.mail.to("pay-bank-fail@x.test")
	last := holderMail[len(holderMail)-1]
	if !strings.Contains(last.TextBody, "did not go through") || !strings.Contains(last.TextBody, "$350.00 is due again") ||
		!strings.Contains(last.TextBody, "/invoices/"+invF.ID) {
		t.Fatalf("holder email body:\n%s", last.TextBody)
	}
	// The harbormasters' copy links to the ADMIN view of the invoice, never the holder's page.
	for _, m := range e.mail.to(e.adminEmail) {
		if m.Subject != "A bank payment failed" {
			continue
		}
		if !strings.Contains(m.TextBody, "/admin/invoices/"+invF.ID) {
			t.Fatalf("admin email must link to the admin invoice view:\n%s", m.TextBody)
		}
	}
	// Nothing is charged again automatically: no new attempt exists for the invoice.
	var liveAttempts int
	if err := e.superPool.QueryRow(ctx,
		`SELECT count(*) FROM payments WHERE checkout_invoice_id=$1 AND status IN ('pending','processing')`, invF.ID).Scan(&liveAttempts); err != nil || liveAttempts != 0 {
		t.Fatalf("no automatic retry: %d %v", liveAttempts, err)
	}
	// The record returns to the harbormaster's queue, and its history shows both lines.
	if !queueFlag("PAY-BF") {
		t.Fatal("a failed bank payment flags the record in the queue")
	}
	actF := recordActivity("PAY-BF")
	paidLine := hasSummary(actF, fmt.Sprintf("Paid %s by Bank •••• 6789", usd(amountF)))
	failLine := hasSummary(actF, fmt.Sprintf("Bank payment of %s failed", usd(amountF)))
	if paidLine == nil || paidLine.ActorKind != "applicant" || failLine == nil || failLine.ActorKind != "system" ||
		failLine.Detail != "The fee is due again. The permit stays active." {
		t.Fatalf("the record shows the payment and its failure: %+v", actF)
	}
	fInv = apiInvoice{} // a fresh value: an omitted field would keep the earlier decode's value
	decode(t, admin.get("/api/v1/invoices/"+invF.ID), &fInv)
	if len(fInv.Payments) != 1 || fInv.Payments[0].Status != "failed" || fInv.Payments[0].AchFailedAt == nil {
		t.Fatalf("the invoice lists the failed bank payment: %+v", fInv.Payments)
	}
	// A re-owed line does not name the failed account as its payer.
	for _, c := range fInv.Charges {
		if c.Status == "owed" && c.CardLast4 != nil {
			t.Fatalf("an owed line names no account: %+v", c)
		}
	}
	// The holder pays again by their own action; the new payment takes over the line.
	var cardF struct {
		SessionId string `json:"sessionId"`
	}
	decode(t, holderF.post("/api/v1/invoices/"+invF.ID+"/checkout", nil), &cardF)
	cardFee := finance.PayerFeeCents(finance.MethodCard, 35000, policy("pass_through", nil))
	if c := postWebhook(t, e, completed(cardF.SessionId, "pi_after_bank_fail", invF.ID, 35000+cardFee, "paid")); c != http.StatusOK {
		t.Fatalf("pay again by card: %d", c)
	}
	decode(t, holderF.get("/api/v1/invoices/"+invF.ID), &fInv)
	if fInv.Status != "paid" {
		t.Fatalf("paid again: %+v", fInv)
	}
	for _, c := range fInv.Charges {
		if c.Status == "paid" && (c.PaymentID == nil || *c.PaymentID == pF.ID) {
			t.Fatalf("the new payment owns the line it paid: %+v", c)
		}
	}

	// Paying again clears the flag; the failed payment stays in the invoice history.
	if queueFlag("PAY-BF") {
		t.Fatal("a later payment clears the failed-payment flag")
	}
	decode(t, admin.get("/api/v1/invoices/"+invF.ID), &fInv)
	statuses := map[string]int{}
	for _, p := range fInv.Payments {
		statuses[p.Status]++
	}
	if statuses["failed"] != 1 || statuses["succeeded"] != 1 {
		t.Fatalf("the invoice keeps the failed payment beside the new one: %+v", fInv.Payments)
	}
	if hasSummary(recordActivity("PAY-BF"), fmt.Sprintf("Bank payment of %s failed", usd(amountF))) == nil {
		t.Fatal("the failure stays in the record's history after a later payment")
	}

	// 16c. a part-payment by bank that fails: only the part is owed again.
	holderPF := mkUser("pay-bank-part@x.test")
	invPF := grantTo(holderPF, priced, "PAY-BP")
	sessPF := startBank(holderPF, invPF.ID, 10000)
	amountPF := 10000 + bankFee(10000)
	if c := postWebhook(t, e, checkoutEvent("checkout.session.completed", sessPF, "pi_bank_part", invPF.ID, amountPF, "unpaid")); c != http.StatusOK {
		t.Fatalf("bank part completed: %d", c)
	}
	var pfInv apiInvoice
	decode(t, holderPF.get("/api/v1/invoices/"+invPF.ID), &pfInv)
	if pfInv.Status != "open" || pfInv.BalanceCents != 25000 || sumBy(pfInv, "paid") != 10000 {
		t.Fatalf("a bank part-payment counts as paid for the part: %+v", pfInv)
	}
	pPF := paymentBySession(sessPF)
	if pPF.Status != "processing" {
		t.Fatalf("the part payment is processing: %+v", pPF)
	}
	if c := postWebhook(t, e, checkoutEvent("checkout.session.async_payment_failed", sessPF, "pi_bank_part", invPF.ID, amountPF, "unpaid")); c != http.StatusOK {
		t.Fatalf("bank part failed: %d", c)
	}
	decode(t, holderPF.get("/api/v1/invoices/"+invPF.ID), &pfInv)
	if pfInv.Status != "open" || pfInv.BalanceCents != 35000 || sumBy(pfInv, "owed") != 35000 || sumBy(pfInv, "paid") != 0 {
		t.Fatalf("only the part is owed again: %+v", pfInv)
	}
	reowedPart, remainder := 0, 0
	for _, c := range pfInv.Charges {
		if c.Kind == "convenience_fee" {
			if c.Status != "void" {
				t.Fatalf("the part payment's fee is void: %+v", c)
			}
			continue
		}
		if c.PaymentID != nil && *c.PaymentID == pPF.ID {
			reowedPart += c.AmountCents
		} else {
			remainder += c.AmountCents
		}
	}
	if reowedPart != 10000 || remainder != 25000 {
		t.Fatalf("the re-owed part links the failed payment, the remainder is unchanged: part=%d rest=%d", reowedPart, remainder)
	}
	if h, a := failedEmails(); h != 2 || a != 2 {
		t.Fatalf("the part failure emails once each: holder=%d admin=%d", h, a)
	}

	// 16d. the failure arrives BEFORE the completion (Stripe does not order events): the
	// pending attempt fails as before, nothing was paid, nobody is emailed, and the late
	// completion changes nothing.
	holderE := mkUser("pay-bank-early@x.test")
	invE := grantTo(holderE, priced, "PAY-BE")
	sessE := startBank(holderE, invE.ID, 0)
	amountE := 35000 + bankFee(35000)
	if c := postWebhook(t, e, checkoutEvent("checkout.session.async_payment_failed", sessE, "pi_bank_early", invE.ID, amountE, "unpaid")); c != http.StatusOK {
		t.Fatalf("early failure: %d", c)
	}
	if c := postWebhook(t, e, checkoutEvent("checkout.session.completed", sessE, "pi_bank_early", invE.ID, amountE, "unpaid")); c != http.StatusOK {
		t.Fatalf("late completion: %d", c)
	}
	var eInv apiInvoice
	decode(t, holderE.get("/api/v1/invoices/"+invE.ID), &eInv)
	if p := paymentBySession(sessE); p.Status != "failed" || p.Failed || eInv.Status != "open" || eInv.BalanceCents != 35000 {
		t.Fatalf("an early failure fails the pending attempt only: payment %+v invoice %+v", p, eInv)
	}
	if h, a := failedEmails(); h != 2 || a != 2 {
		t.Fatalf("a pending failure emails no one: holder=%d admin=%d", h, a)
	}

	// 16e. the bank returns a part-payment while a checkout for the rest is in progress on the
	// same invoice, and Stripe refuses to expire that session (the payer just completed it).
	// The failure is recorded at once and the webhook acks for good. The lines stay paid until
	// the other payment finishes; the sweep then puts the part back as owed and emails once.
	holderX := mkUser("pay-bank-blocked@x.test")
	invX := grantTo(holderX, priced, "PAY-BX")
	sessX1 := startBank(holderX, invX.ID, 10000)
	amountX1 := 10000 + bankFee(10000)
	if c := postWebhook(t, e, checkoutEvent("checkout.session.completed", sessX1, "pi_bank_blocked", invX.ID, amountX1, "unpaid")); c != http.StatusOK {
		t.Fatalf("bank part completed (to block): %d", c)
	}
	pX1 := paymentBySession(sessX1)
	var restX struct {
		SessionId string `json:"sessionId"`
	}
	decode(t, holderX.post("/api/v1/invoices/"+invX.ID+"/checkout", nil), &restX)
	if restX.SessionId == "" {
		t.Fatal("a checkout for the rest of the balance opens")
	}
	e.fakeStripe.SetExpireError(errors.New("session already completed"))
	failedX1 := checkoutEvent("checkout.session.async_payment_failed", sessX1, "pi_bank_blocked", invX.ID, amountX1, "unpaid")
	for i := range 2 { // the second delivery is a re-delivery: still blocked, still no email
		if c := postWebhook(t, e, failedX1); c != http.StatusOK {
			t.Fatalf("blocked failure (delivery %d): want 200, got %d", i+1, c)
		}
		if p := paymentBySession(sessX1); p.Status != "failed" || !p.Failed {
			t.Fatalf("the failure is recorded even while blocked: %+v", p)
		}
		var xInv apiInvoice
		decode(t, holderX.get("/api/v1/invoices/"+invX.ID), &xInv)
		if sumBy(xInv, "paid") != 10000 {
			t.Fatalf("the lines stay paid while another payment holds them: %+v", xInv)
		}
		if h, a := failedEmails(); h != 2 || a != 2 {
			t.Fatalf("no email before the lines change: holder=%d admin=%d", h, a)
		}
	}
	e.fakeStripe.SetExpireError(nil)
	// The other payment finishes (the payer paid the rest by card).
	restFee := finance.PayerFeeCents(finance.MethodCard, 25000, policy("pass_through", nil))
	if c := postWebhook(t, e, completed(restX.SessionId, "pi_rest_after_block", invX.ID, 25000+restFee, "paid")); c != http.StatusOK {
		t.Fatalf("rest paid: %d", c)
	}
	for i := range 2 { // the second sweep and the re-delivery change nothing
		e.finance.SweepBankFailuresForTenant(ctx, e.tenantID)
		if c := postWebhook(t, e, failedX1); c != http.StatusOK {
			t.Fatalf("failure after the sweep (round %d): %d", i+1, c)
		}
		var xInv apiInvoice
		decode(t, holderX.get("/api/v1/invoices/"+invX.ID), &xInv)
		if xInv.Status != "open" || xInv.BalanceCents != 10000 {
			t.Fatalf("the sweep puts the failed part back as owed (round %d): %+v", i+1, xInv)
		}
		for _, c := range xInv.Charges {
			if c.PaymentID != nil && *c.PaymentID == pX1.ID && c.Kind != "convenience_fee" && c.Status != "owed" {
				t.Fatalf("the failed payment's line is owed again: %+v", c)
			}
			if c.PaymentID != nil && *c.PaymentID == pX1.ID && c.Kind == "convenience_fee" && c.Status != "void" {
				t.Fatalf("the failed payment's fee is void: %+v", c)
			}
		}
		if h, a := failedEmails(); h != 3 || a != 3 {
			t.Fatalf("exactly one holder and one harbormaster email (round %d): holder=%d admin=%d", i+1, h, a)
		}
	}

	// 16f. the same, but Stripe expires the blocking session: the webhook completes the
	// reversal at once, and the expired attempt is failed with its fee voided.
	holderY := mkUser("pay-bank-expire@x.test")
	invY := grantTo(holderY, priced, "PAY-BY")
	sessY1 := startBank(holderY, invY.ID, 10000)
	amountY1 := 10000 + bankFee(10000)
	if c := postWebhook(t, e, checkoutEvent("checkout.session.completed", sessY1, "pi_bank_expire", invY.ID, amountY1, "unpaid")); c != http.StatusOK {
		t.Fatalf("bank part completed (to expire): %d", c)
	}
	var restY struct {
		SessionId string `json:"sessionId"`
	}
	decode(t, holderY.post("/api/v1/invoices/"+invY.ID+"/checkout", nil), &restY)
	failedY1 := checkoutEvent("checkout.session.async_payment_failed", sessY1, "pi_bank_expire", invY.ID, amountY1, "unpaid")
	if c := postWebhook(t, e, failedY1); c != http.StatusOK {
		t.Fatalf("failure with an expirable blocker: %d", c)
	}
	if s := e.fakeStripe.Session(restY.SessionId); s == nil || !s.Expired {
		t.Fatal("the blocking session is expired at Stripe")
	}
	if p := paymentBySession(restY.SessionId); p.Status != "failed" || p.Failed {
		t.Fatalf("the expired attempt is failed, not a bank failure: %+v", p)
	}
	var yInv apiInvoice
	decode(t, holderY.get("/api/v1/invoices/"+invY.ID), &yInv)
	if yInv.Status != "open" || yInv.BalanceCents != 35000 || sumBy(yInv, "paid") != 0 {
		t.Fatalf("the whole balance is owed again at once: %+v", yInv)
	}
	if h, a := failedEmails(); h != 4 || a != 4 {
		t.Fatalf("one email each for the expired-blocker reversal: holder=%d admin=%d", h, a)
	}
	if c := postWebhook(t, e, failedY1); c != http.StatusOK {
		t.Fatalf("re-delivered failure: %d", c)
	}
	e.finance.SweepBankFailuresForTenant(ctx, e.tenantID)
	if h, a := failedEmails(); h != 4 || a != 4 {
		t.Fatalf("a re-delivery and a sweep send nothing more: holder=%d admin=%d", h, a)
	}

	// 16g. Stripe records a refund while the debit clears. It cannot apply yet (only a cleared
	// payment is refunded); when the bank clears the debit, the refund is applied.
	holderR := mkUser("pay-bank-refund@x.test")
	invR := grantTo(holderR, priced, "PAY-BR")
	sessR := startBank(holderR, invR.ID, 0)
	amountR := 35000 + bankFee(35000)
	if c := postWebhook(t, e, checkoutEvent("checkout.session.completed", sessR, "pi_bank_refund", invR.ID, amountR, "unpaid")); c != http.StatusOK {
		t.Fatalf("bank completed (to refund): %d", c)
	}
	refundR := fmt.Appendf(nil,
		`{"id":"evt_refund_clearing","object":"event","type":"refund.created","account":%q,"data":{"object":{"id":"re_clearing","payment_intent":"pi_bank_refund","amount":%d,"currency":"usd","status":"succeeded","metadata":{}}}}`,
		acctID, amountR)
	if c := postWebhook(t, e, refundR); c != http.StatusOK {
		t.Fatalf("refund while clearing: %d", c)
	}
	if p := paymentBySession(sessR); p.Status != "processing" {
		t.Fatalf("a refund cannot apply while the debit clears: %+v", p)
	}
	if c := postWebhook(t, e, checkoutEvent("checkout.session.async_payment_succeeded", sessR, "pi_bank_refund", invR.ID, amountR, "paid")); c != http.StatusOK {
		t.Fatalf("bank cleared (with refund): %d", c)
	}
	if p := paymentBySession(sessR); p.Status != "refunded" {
		t.Fatalf("clearing applies the refund Stripe recorded: %+v", p)
	}
	setFees("absorb", nil)
}

// postWebhook delivers a signed Stripe event to the test server's webhook endpoint,
// using the secret setupMapAPI wires into api.NewServer.
func postWebhook(t *testing.T, e *mapEnv, payload []byte) int {
	t.Helper()
	c := e.client(t, "ptown")
	req, _ := http.NewRequest(http.MethodPost, c.base+"/api/v1/webhooks/stripe", bytes.NewReader(payload))
	req.Header.Set("Stripe-Signature", stripeSign("stripe-test-secret", payload))
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		t.Fatalf("webhook post: %v", err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

// refundEmails counts the refund emails recorded for the tenant. This is the signal that
// the holder was told their money is back. Read from the tracked email_messages row rather
// than the mailer, so the count also proves the send was recorded for the activity record.
func refundEmails(t *testing.T, e *mapEnv) int {
	t.Helper()
	var n int
	if err := e.superPool.QueryRow(context.Background(),
		`SELECT count(*) FROM email_messages WHERE kind='refund' AND tenant_id=$1`, e.tenantID).Scan(&n); err != nil {
		t.Fatalf("count refund emails: %v", err)
	}
	return n
}
