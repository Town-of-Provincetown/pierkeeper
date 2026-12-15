package api_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/finance"
)

// TestShopE2E: products sold online from the home page. The Sell online setting and the public
// shop read; a member who pays now (recorded, paid through the fake Stripe, ONE receipt) and
// one who buys on account (the counter rules, the receipt at once); a guest who pays with only
// an email through a purchase token; what the token does and does not open; the sweep that
// voids an unpaid purchase; the feed rows.
func TestShopE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	ctx := context.Background()

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	type apiErr struct {
		Message string `json:"message"`
		Field   string `json:"field"`
	}
	wantErr := func(r *http.Response, status int, field, contains string) {
		t.Helper()
		if r.StatusCode != status {
			b, _ := io.ReadAll(r.Body)
			t.Fatalf("want %d, got %d: %s", status, r.StatusCode, b)
		}
		var er apiErr
		decode(t, r, &er)
		if er.Field != field || !strings.Contains(er.Message, contains) {
			t.Fatalf("want field %q and %q, got %+v", field, contains, er)
		}
	}
	count := func(sql string, args ...any) int {
		t.Helper()
		var n int
		if err := e.superPool.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	feedRow := func(kind string) (actorKind, actorName, summary, link string) {
		t.Helper()
		if err := e.superPool.QueryRow(ctx, `SELECT actor_kind, actor_name, summary, link FROM activity_feed WHERE tenant_id=$1 AND kind=$2 ORDER BY id DESC LIMIT 1`,
			e.tenantID, kind).Scan(&actorKind, &actorName, &summary, &link); err != nil {
			t.Fatalf("feed %s: %v", kind, err)
		}
		return
	}

	// --- Stripe: connect the municipality through the fake provider. ---
	var conn struct {
		ClientSecret string `json:"clientSecret"`
	}
	decode(t, admin.post("/api/v1/admin/finance/connect", obj("contactEmail", "finance@provincetown.example.gov")), &conn)
	var acctID string
	if err := e.superPool.QueryRow(ctx, `SELECT stripe_account_id FROM tenant_stripe_accounts WHERE tenant_id=$1`, e.tenantID).Scan(&acctID); err != nil {
		t.Fatal(err)
	}
	e.fakeStripe.SetFlags(acctID, true, true)
	var st struct {
		CanAcceptPayments bool `json:"canAcceptPayments"`
	}
	decode(t, admin.get("/api/v1/admin/finance/status"), &st)
	if !st.CanAcceptPayments {
		t.Fatal("payments should be enabled after onboarding")
	}
	e.fakeStripe.SetPaymentCard("pi_shop_1", finance.PaymentCard{Brand: "visa", Last4: "4242"})
	completed := func(sessionID, intent, invoiceID string, amount int) []byte {
		return fmt.Appendf(nil,
			`{"id":"evt_%s","object":"event","type":"checkout.session.completed","account":%q,"data":{"object":{"id":%q,"payment_intent":%q,"payment_status":"paid","amount_total":%d,"currency":"usd","metadata":{"invoiceId":%q}}}}`,
			sessionID, acctID, sessionID, intent, amount, invoiceID)
	}

	// --- 1. The setting, and the public shop read. ---
	type product struct {
		ID         string `json:"id"`
		Name       string `json:"name"`
		OnlineSale string `json:"onlineSale"`
	}
	iceGL := glCodeID(t, admin, "4500-ICE")
	var ice, flares, bait, dark product
	decode(t, admin.post("/api/v1/admin/products", obj("name", "Ice", "unit", "bag", "priceCents", 500, "glCodeId", iceGL)), &ice)
	if ice.OnlineSale != "off" {
		t.Fatalf("a new product is not online: %+v", ice)
	}
	wantErr(admin.put("/api/v1/admin/products/"+ice.ID, obj("onlineSale", "later")), 400, "onlineSale", "Choose")
	decode(t, admin.put("/api/v1/admin/products/"+ice.ID, obj("onlineSale", "anyone")), &ice)
	if ice.OnlineSale != "anyone" {
		t.Fatalf("Sell online must round-trip: %+v", ice)
	}
	decode(t, admin.post("/api/v1/admin/products", obj("name", "Flares", "priceCents", 2000, "glCodeId", iceGL, "onlineSale", "members")), &flares)
	decode(t, admin.post("/api/v1/admin/products", obj("name", "Bait", "priceCents", 300, "glCodeId", iceGL)), &bait)
	decode(t, admin.post("/api/v1/admin/products", obj("name", "Dark", "priceCents", 100, "glCodeId", iceGL, "onlineSale", "anyone", "active", false)), &dark)

	visitor := e.client(t, ptown)
	visitor.ensureCSRF()
	shopRaw := func(c *client) string {
		r := c.get("/api/v1/shop/products")
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		if r.StatusCode != 200 {
			t.Fatalf("shop: %d %s", r.StatusCode, b)
		}
		return string(b)
	}
	shop := shopRaw(visitor)
	if !strings.Contains(shop, `"name":"Ice"`) || !strings.Contains(shop, `"buyers":"anyone"`) || !strings.Contains(shop, `"name":"Flares"`) || !strings.Contains(shop, `"buyers":"members"`) {
		t.Fatalf("the shop lists the online products with who may buy: %s", shop)
	}
	if strings.Contains(shop, "Bait") || strings.Contains(shop, "Dark") || strings.Contains(shop, "glCode") {
		t.Fatalf("the shop leaves out an offline or inactive product, and never a GL code: %s", shop)
	}
	if c := e.client(t, "").get("/api/v1/shop/products").StatusCode; c != 404 {
		t.Fatalf("apex shop: want 404, got %d", c)
	}

	// --- 2. A member pays now. ---
	mkCustomer := func(email, name string) *client {
		c := e.client(t, ptown)
		c.ensureCSRF()
		if r := c.post("/api/v1/auth/register", obj("email", email, "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
			t.Fatalf("register %s: %d", email, r.StatusCode)
		}
		p := reqProfile()
		p["full_name"] = name
		if r := c.put("/api/v1/me/profile", obj("values", p)); r.StatusCode != 200 {
			t.Fatalf("profile: %d", r.StatusCode)
		}
		return c
	}
	jane := mkCustomer("jane@x.test", "Jane Doe")
	var janeID string
	e.giveRecord(t, "jane@x.test")
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM users WHERE email='jane@x.test'`).Scan(&janeID); err != nil {
		t.Fatal(err)
	}
	type purchase struct {
		SaleID     string  `json:"saleId"`
		InvoiceID  *string `json:"invoiceId"`
		Reference  *string `json:"reference"`
		TotalCents int     `json:"totalCents"`
		Settlement string  `json:"settlement"`
		Token      *string `json:"purchaseToken"`
		Lines      []struct {
			Description string `json:"description"`
			AmountCents int    `json:"amountCents"`
		} `json:"lines"`
	}
	iceLines := func(n int) []any { return []any{obj("productId", ice.ID, "quantity", n)} }
	buy := func(c *client, body map[string]any) purchase {
		t.Helper()
		r := c.post("/api/v1/shop/purchases", body)
		if r.StatusCode != 201 {
			b, _ := io.ReadAll(r.Body)
			t.Fatalf("purchase: want 201, got %d: %s", r.StatusCode, b)
		}
		var p purchase
		decode(t, r, &p)
		return p
	}
	p1 := buy(jane, obj("lines", iceLines(2), "settlement", "pay_now"))
	if p1.InvoiceID == nil || p1.Reference == nil || p1.Token != nil || p1.TotalCents != 1000 || p1.Settlement != "pay_now" ||
		len(p1.Lines) != 1 || p1.Lines[0].Description != "Ice × 2 (bag @ $5.00)" {
		t.Fatalf("member pay now: %+v", p1)
	}
	var settlement string
	var soldBy *string
	if err := e.superPool.QueryRow(ctx, `SELECT settlement, sold_by_user_id::text FROM sales WHERE id=$1`, p1.SaleID).Scan(&settlement, &soldBy); err != nil {
		t.Fatal(err)
	}
	if settlement != "online" || soldBy != nil {
		t.Fatalf("an online purchase has no seller: %q %v", settlement, soldBy)
	}
	type apiInv struct {
		ID           string `json:"id"`
		Status       string `json:"status"`
		BalanceCents int    `json:"balanceCents"`
		Payable      bool   `json:"payable"`
	}
	var inv apiInv
	decode(t, jane.get("/api/v1/invoices/"+*p1.InvoiceID), &inv)
	if inv.Status != "open" || inv.BalanceCents != 1000 || !inv.Payable {
		t.Fatalf("the purchase invoice: %+v", inv)
	}
	actorKind, actorName, summary, link := feedRow("sale.purchased_online")
	if actorKind != "resident" || actorName != "Jane Doe" || summary != "Jane Doe bought Ice × 2 (bag @ $5.00) online ($10.00, to pay)" || link != "/admin/invoices/"+*p1.InvoiceID {
		t.Fatalf("feed purchased_online: %s %s %q %s", actorKind, actorName, summary, link)
	}
	var start struct {
		SessionId string `json:"sessionId"`
	}
	decode(t, jane.post("/api/v1/invoices/"+*p1.InvoiceID+"/checkout", nil), &start)
	if c := postWebhook(t, e, completed(start.SessionId, "pi_shop_1", *p1.InvoiceID, 1000)); c != 200 {
		t.Fatalf("settlement webhook: %d", c)
	}
	decode(t, jane.get("/api/v1/invoices/"+*p1.InvoiceID), &inv)
	if inv.Status != "paid" {
		t.Fatalf("after payment: %+v", inv)
	}
	receipts := e.mail.to("jane@x.test")
	if len(receipts) != 1 || receipts[0].Subject != "Your purchase at Provincetown" {
		t.Fatalf("ONE receipt after the payment, got %d: %+v", len(receipts), subjects(receipts))
	}
	for _, want := range []string{"Ice × 2 (bag @ $5.00)", "$10.00", "Paid by Visa •••• 4242", "Show this email to the harbormaster's staff", "Invoice " + *p1.Reference, "/invoices/" + *p1.InvoiceID} {
		if !strings.Contains(receipts[0].TextBody, want) {
			t.Fatalf("receipt lacks %q:\n%s", want, receipts[0].TextBody)
		}
	}
	if !receipts[0].Track {
		t.Fatal("a member's receipt is tracked")
	}
	// A re-delivered webhook sends nothing.
	if c := postWebhook(t, e, completed(start.SessionId, "pi_shop_1", *p1.InvoiceID, 1000)); c != 200 {
		t.Fatalf("re-delivery: %d", c)
	}
	if n := count(`SELECT count(*) FROM email_messages WHERE tenant_id=$1 AND kind='purchase'`, e.tenantID); n != 1 {
		t.Fatalf("purchase emails recorded: want 1, got %d", n)
	}

	// --- 3. On account. ---
	wantErr(jane.post("/api/v1/shop/purchases", obj("lines", iceLines(2), "settlement", "account")), 409, "settlement",
		"Jane Doe cannot buy on account. Ask an admin to allow it, or take payment now.")
	if r := admin.put("/api/v1/admin/users/"+janeID+"/account", obj("allowed", true, "limitCents", 1500)); r.StatusCode != 200 {
		t.Fatalf("allow account: %d", r.StatusCode)
	}
	p2 := buy(jane, obj("lines", iceLines(2), "settlement", "account"))
	if p2.InvoiceID != nil || p2.Token != nil || p2.Settlement != "account" {
		t.Fatalf("on account: %+v", p2)
	}
	var mine struct {
		UnbilledCents  int  `json:"unbilledCents"`
		AccountAllowed bool `json:"accountAllowed"`
		LimitCents     *int `json:"limitCents"`
	}
	decode(t, jane.get("/api/v1/me/account"), &mine)
	if mine.UnbilledCents != 1000 || !mine.AccountAllowed || mine.LimitCents == nil || *mine.LimitCents != 1500 {
		t.Fatalf("/me/account after an account purchase: %+v", mine)
	}
	receipts = e.mail.to("jane@x.test")
	if len(receipts) != 2 || receipts[1].Subject != "Your purchase on account at Provincetown" || !strings.Contains(receipts[1].TextBody, "This is on your account") {
		t.Fatalf("the account receipt goes at once: %+v", subjects(receipts))
	}
	wantErr(jane.post("/api/v1/shop/purchases", obj("lines", iceLines(2), "settlement", "account")), 409, "settlement",
		"Jane Doe's account is at $10.00 of $15.00. This sale would make it $20.00.")
	if _, _, summary, _ = feedRow("sale.purchased_online"); !strings.HasSuffix(summary, "($10.00, on account)") {
		t.Fatalf("feed account purchase: %q", summary)
	}

	// --- 4. A guest. ---
	guest := e.client(t, ptown)
	guest.ensureCSRF()
	wantErr(guest.post("/api/v1/shop/purchases", obj("lines", iceLines(1), "settlement", "pay_now")), 400, "email", "Enter your email")
	wantErr(guest.post("/api/v1/shop/purchases", obj("lines", iceLines(1), "settlement", "account", "email", "guest@x.test")), 400, "settlement", "Sign in")
	wantErr(guest.post("/api/v1/shop/purchases", obj("lines", []any{obj("productId", ice.ID, "quantity", 0)}, "settlement", "pay_now", "email", "guest@x.test")), 400, "lines[0].quantity", "from 1 to")
	// A body refused by the cheap checks mints no account.
	if n := count(`SELECT count(*) FROM users WHERE email='guest@x.test'`); n != 0 {
		t.Fatalf("a refused purchase must make no account, got %d", n)
	}
	// A guest may not buy a members-only product, nor one that is off (checked in the tx; the
	// unclaimed account made first is empty and is reused by the next attempt).
	wantErr(guest.post("/api/v1/shop/purchases", obj("lines", []any{obj("productId", flares.ID, "quantity", 1)}, "settlement", "pay_now", "email", "guest@x.test")),
		400, "lines[0].productId", "sign in to buy Flares")
	wantErr(guest.post("/api/v1/shop/purchases", obj("lines", []any{obj("productId", bait.ID, "quantity", 1)}, "settlement", "pay_now", "email", "guest@x.test")),
		400, "lines[0].productId", "Bait is not sold online")
	if n := count(`SELECT count(*) FROM users WHERE email='guest@x.test'`); n != 1 {
		t.Fatalf("one unclaimed account is reused across attempts, got %d", n)
	}
	p3 := buy(guest, obj("lines", iceLines(1), "settlement", "pay_now", "email", "Guest@x.test"))
	if p3.Token == nil || *p3.Token == "" || p3.InvoiceID == nil {
		t.Fatalf("a guest gets a token: %+v", p3)
	}
	var guestID string
	var hasPassword bool
	if err := e.superPool.QueryRow(ctx, `SELECT u.id::text, i.password_hash IS NOT NULL FROM users u JOIN identities i ON i.id=u.identity_id WHERE u.email='guest@x.test'`).Scan(&guestID, &hasPassword); err != nil {
		t.Fatalf("the guest's unclaimed membership: %v", err)
	}
	if hasPassword {
		t.Fatal("the guest's account is unclaimed")
	}
	if n := count(`SELECT count(*) FROM purchase_tokens WHERE invoice_id=$1`, *p3.InvoiceID); n != 1 {
		t.Fatalf("one token row, got %d", n)
	}
	if n := count(`SELECT count(*) FROM purchase_tokens WHERE token_hash=$1`, *p3.Token); n != 0 {
		t.Fatal("the raw token must never be stored")
	}
	if ak, _, s, _ := feedRow("person.account_created"); ak != "resident" || !strings.Contains(s, "bought online") {
		t.Fatalf("feed account_created: %s %q", ak, s)
	}
	// The routes without the header → 401; with it → the guest's one invoice.
	if c := guest.get("/api/v1/invoices/" + *p3.InvoiceID).StatusCode; c != 401 {
		t.Fatalf("guest invoice without a token: want 401, got %d", c)
	}
	guest.header("X-Purchase-Token", *p3.Token)
	decode(t, guest.get("/api/v1/invoices/"+*p3.InvoiceID), &inv)
	if inv.Status != "open" || inv.BalanceCents != 500 || !inv.Payable {
		t.Fatalf("the guest's invoice: %+v", inv)
	}
	if c := guest.get("/api/v1/invoices/" + *p3.InvoiceID + "/payment-options").StatusCode; c != 200 {
		t.Fatalf("guest payment options: want 200, got %d", c)
	}
	// The token opens nothing else.
	if c := guest.get("/api/v1/invoices/" + *p1.InvoiceID).StatusCode; c != 404 {
		t.Fatalf("the token on another invoice: want 404, got %d", c)
	}
	if c := guest.post("/api/v1/invoices/"+*p1.InvoiceID+"/checkout", nil).StatusCode; c != 404 {
		t.Fatalf("the token checking out another invoice: want 404, got %d", c)
	}
	if c := guest.get("/api/v1/invoices/mine").StatusCode; c != 401 {
		t.Fatalf("the token on /invoices/mine: want 401, got %d", c)
	}
	if c := guest.get("/api/v1/me/account").StatusCode; c != 401 {
		t.Fatalf("the token on /me/account: want 401, got %d", c)
	}
	var gstart struct {
		SessionId string `json:"sessionId"`
	}
	decode(t, guest.post("/api/v1/invoices/"+*p3.InvoiceID+"/checkout", nil), &gstart)
	if gstart.SessionId == "" {
		t.Fatal("a guest opens a checkout with the token")
	}
	var status struct {
		Status    string  `json:"status"`
		InvoiceID *string `json:"invoiceId"`
	}
	decode(t, guest.get("/api/v1/checkout/status?session="+gstart.SessionId), &status)
	if status.Status != "pending" {
		t.Fatalf("guest status: %+v", status)
	}
	// Jane's session through the guest's token → 404.
	if c := guest.get("/api/v1/checkout/status?session=" + start.SessionId).StatusCode; c != 404 {
		t.Fatalf("another session through the token: want 404, got %d", c)
	}
	e.fakeStripe.SetPaymentCard("pi_shop_2", finance.PaymentCard{Brand: "mastercard", Last4: "4444"})
	if c := postWebhook(t, e, completed(gstart.SessionId, "pi_shop_2", *p3.InvoiceID, 500)); c != 200 {
		t.Fatalf("guest settlement webhook: %d", c)
	}
	decode(t, guest.get("/api/v1/invoices/"+*p3.InvoiceID), &inv)
	if inv.Status != "paid" {
		t.Fatalf("the guest's invoice after payment: %+v", inv)
	}
	greceipts := e.mail.to("guest@x.test")
	if len(greceipts) != 1 || greceipts[0].Track || !strings.Contains(greceipts[0].TextBody, "/set-password?") || !strings.Contains(greceipts[0].TextBody, "Paid by Mastercard •••• 4444") {
		t.Fatalf("the guest's receipt carries a claim link and is untracked: %+v", greceipts)
	}
	// A wrong token, and an expired one.
	guest.header("X-Purchase-Token", "nope")
	if c := guest.get("/api/v1/invoices/" + *p3.InvoiceID).StatusCode; c != 401 {
		t.Fatalf("a wrong token: want 401, got %d", c)
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE purchase_tokens SET expires_at = now() - interval '1 minute' WHERE invoice_id=$1`, *p3.InvoiceID); err != nil {
		t.Fatal(err)
	}
	guest.header("X-Purchase-Token", *p3.Token)
	r := guest.get("/api/v1/invoices/" + *p3.InvoiceID)
	if r.StatusCode != 401 {
		t.Fatalf("an expired token: want 401, got %d", r.StatusCode)
	}
	var er apiErr
	decode(t, r, &er)
	if er.Message != "This purchase expired. Start again." {
		t.Fatalf("the expired message: %+v", er)
	}
	guest.header("X-Purchase-Token", "")

	// --- 4b. A guest who types a member's email learns nothing about that member. ---
	// The purchase goes on the member's account (the email finds it), but the token's invoice
	// read carries no holder: neither the name, nor the email, nor the id.
	spy := e.client(t, ptown)
	spy.ensureCSRF()
	pSpy := buy(spy, obj("lines", iceLines(1), "settlement", "pay_now", "email", "jane@x.test"))
	if pSpy.Token == nil || pSpy.InvoiceID == nil {
		t.Fatalf("a guest purchase with a member's email: %+v", pSpy)
	}
	spy.header("X-Purchase-Token", *pSpy.Token)
	sr := spy.get("/api/v1/invoices/" + *pSpy.InvoiceID)
	sb, _ := io.ReadAll(sr.Body)
	sr.Body.Close()
	if sr.StatusCode != 200 {
		t.Fatalf("the spy's own invoice: %d %s", sr.StatusCode, sb)
	}
	for _, leak := range []string{"Jane", "jane@x.test", "holderName", "holderEmail", "holderUserId", janeID} {
		if strings.Contains(string(sb), leak) {
			t.Fatalf("the token's invoice read must not carry %q: %s", leak, sb)
		}
	}
	spy.header("X-Purchase-Token", "")
	// A deactivated member's email: a general refusal that does not name them.
	mkCustomer("dana@x.test", "Dana Lee")
	e.giveRecord(t, "dana@x.test")
	var danaID string
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM users WHERE email='dana@x.test'`).Scan(&danaID); err != nil {
		t.Fatal(err)
	}
	if r := admin.post("/api/v1/admin/users/"+danaID+"/deactivate", nil); r.StatusCode != 204 {
		t.Fatalf("deactivate: %d", r.StatusCode)
	}
	dr := spy.post("/api/v1/shop/purchases", obj("lines", iceLines(1), "settlement", "pay_now", "email", "dana@x.test"))
	db, _ := io.ReadAll(dr.Body)
	dr.Body.Close()
	if dr.StatusCode != 400 || !strings.Contains(string(db), `"field":"email"`) || !strings.Contains(string(db), "We cannot take a purchase for this email") || strings.Contains(string(db), "Dana") {
		t.Fatalf("a deactivated member's email: want a general 400 on email, got %d %s", dr.StatusCode, db)
	}

	// --- 5. The sweep voids an unpaid purchase after 2 hours. ---
	bob := mkCustomer("bob@x.test", "Bob Ray")
	p4 := buy(bob, obj("lines", iceLines(3), "settlement", "pay_now"))
	now := time.Now().UTC()
	if n, err := e.sales.SweepAbandonedPurchases(ctx, e.tenantID, now); err != nil || n != 0 {
		t.Fatalf("a fresh purchase is not abandoned: %d %v", n, err)
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE sales SET created_at = now() - interval '3 hours' WHERE id=$1`, p4.SaleID); err != nil {
		t.Fatal(err)
	}
	// A pending checkout holds the sweep off.
	var bstart struct {
		SessionId string `json:"sessionId"`
	}
	decode(t, bob.post("/api/v1/invoices/"+*p4.InvoiceID+"/checkout", nil), &bstart)
	if n, err := e.sales.SweepAbandonedPurchases(ctx, e.tenantID, now); err != nil || n != 0 {
		t.Fatalf("a purchase with a pending checkout is left alone: %d %v", n, err)
	}
	if c := bob.post("/api/v1/checkout/cancel", obj("invoiceId", *p4.InvoiceID)); c.StatusCode != 204 {
		t.Fatalf("cancel: %d", c.StatusCode)
	}
	if n, err := e.sales.SweepAbandonedPurchases(ctx, e.tenantID, now); err != nil || n != 1 {
		t.Fatalf("the sweep voids the abandoned purchase: %d %v", n, err)
	}
	decode(t, bob.get("/api/v1/invoices/"+*p4.InvoiceID), &inv)
	if inv.Status != "void" || inv.BalanceCents != 0 {
		t.Fatalf("after the sweep: %+v", inv)
	}
	if ak, _, s, l := feedRow("sale.purchase_abandoned"); ak != "system" || s != "Bob Ray's online purchase of $15.00 was not paid and was voided" || l != "/admin/invoices/"+*p4.InvoiceID {
		t.Fatalf("feed purchase_abandoned: %s %q %s", ak, s, l)
	}
	if n, err := e.sales.SweepAbandonedPurchases(ctx, e.tenantID, now); err != nil || n != 0 {
		t.Fatalf("a second run finds nothing: %d %v", n, err)
	}
	// Jane's account purchase and her paid one are untouched.
	if n := count(`SELECT count(*) FROM charges WHERE sale_id=$1 AND status='owed'`, p2.SaleID); n != 1 {
		t.Fatalf("the account purchase stands: %d", n)
	}
	// A guest's token row goes with the voided purchase.
	p5 := buy(visitor, obj("lines", iceLines(1), "settlement", "pay_now", "email", "late@x.test"))
	if _, err := e.superPool.Exec(ctx, `UPDATE sales SET created_at = now() - interval '3 hours' WHERE id=$1`, p5.SaleID); err != nil {
		t.Fatal(err)
	}
	if n, err := e.sales.SweepAbandonedPurchases(ctx, e.tenantID, now); err != nil || n != 1 {
		t.Fatalf("sweep the guest's purchase: %d %v", n, err)
	}
	if n := count(`SELECT count(*) FROM purchase_tokens WHERE invoice_id=$1`, *p5.InvoiceID); n != 0 {
		t.Fatalf("the token goes with the voided purchase, got %d", n)
	}

	// --- 5b. The sweep never voids money that a payment touched. ---
	backdate := func(saleID string) {
		t.Helper()
		if _, err := e.superPool.Exec(ctx, `UPDATE sales SET created_at = now() - interval '3 days' WHERE id=$1`, saleID); err != nil {
			t.Fatal(err)
		}
	}
	owedCents := func(invoiceID string) int {
		return count(`SELECT COALESCE(sum(amount_cents),0)::int FROM charges WHERE invoice_id=$1 AND status='owed'`, invoiceID)
	}
	// An offline part-payment: the rest is a real debt.
	carl := mkCustomer("carl@x.test", "Carl Moe")
	p6 := buy(carl, obj("lines", iceLines(3), "settlement", "pay_now"))
	if r := admin.post("/api/v1/admin/invoices/"+*p6.InvoiceID+"/record-payment", obj("method", "cash", "amountCents", 500)); r.StatusCode != 204 {
		b, _ := io.ReadAll(r.Body)
		t.Fatalf("part-payment: %d %s", r.StatusCode, b)
	}
	backdate(p6.SaleID)
	if n, err := e.sales.SweepAbandonedPurchases(ctx, e.tenantID, time.Now().UTC()); err != nil || n != 0 {
		t.Fatalf("a part-paid purchase is not abandoned: %d %v", n, err)
	}
	decode(t, carl.get("/api/v1/invoices/"+*p6.InvoiceID), &inv)
	if inv.Status != "open" || inv.BalanceCents != 1000 {
		t.Fatalf("the rest of a part-paid purchase stays owed: %+v", inv)
	}

	// A bank payment that counted as paid and that the bank then returned: owed again, and the
	// sweep must leave it (the holder was just told to pay again).
	e.fakeStripe.SetBankPaymentsStatus(acctID, "active")
	e.fakeStripe.SetBankMethodEnabled(acctID, true)
	var bst struct {
		CanAcceptBankPayments bool `json:"canAcceptBankPayments"`
	}
	decode(t, admin.get("/api/v1/admin/finance/status"), &bst)
	if !bst.CanAcceptBankPayments {
		t.Fatal("bank payments should be enabled")
	}
	dee := mkCustomer("dee@x.test", "Dee Ash")
	p7 := buy(dee, obj("lines", iceLines(2), "settlement", "pay_now"))
	var dstart struct {
		SessionId string `json:"sessionId"`
	}
	decode(t, dee.post("/api/v1/invoices/"+*p7.InvoiceID+"/checkout", obj("method", "us_bank_account")), &dstart)
	if dstart.SessionId == "" {
		t.Fatal("a bank checkout opens")
	}
	e.fakeStripe.SetBankPayment("pi_shop_bank", "6789")
	bankEvent := func(typ string) []byte {
		return fmt.Appendf(nil,
			`{"id":"evt_%s_%s","object":"event","type":%q,"account":%q,"data":{"object":{"id":%q,"payment_intent":"pi_shop_bank","payment_status":"unpaid","amount_total":1000,"currency":"usd","metadata":{"invoiceId":%q}}}}`,
			typ, dstart.SessionId, typ, acctID, dstart.SessionId, *p7.InvoiceID)
	}
	if c := postWebhook(t, e, bankEvent("checkout.session.completed")); c != 200 {
		t.Fatalf("bank completed: %d", c)
	}
	decode(t, dee.get("/api/v1/invoices/"+*p7.InvoiceID), &inv)
	if inv.Status != "paid" {
		t.Fatalf("the bank payment first counts as paid: %+v", inv)
	}
	if c := postWebhook(t, e, bankEvent("checkout.session.async_payment_failed")); c != 200 {
		t.Fatalf("bank failed: %d", c)
	}
	decode(t, dee.get("/api/v1/invoices/"+*p7.InvoiceID), &inv)
	if inv.Status != "open" || inv.BalanceCents != 1000 {
		t.Fatalf("the returned payment is owed again: %+v", inv)
	}
	backdate(p7.SaleID)
	if n, err := e.sales.SweepAbandonedPurchases(ctx, e.tenantID, time.Now().UTC()); err != nil || n != 0 {
		t.Fatalf("a purchase whose bank payment was returned is not abandoned: %d %v", n, err)
	}
	if got := owedCents(*p7.InvoiceID); got != 1000 {
		t.Fatalf("the returned payment stays owed after the sweep: %d", got)
	}
	decode(t, dee.get("/api/v1/invoices/"+*p7.InvoiceID), &inv)
	if inv.Status != "open" {
		t.Fatalf("the invoice stays open: %+v", inv)
	}

	// --- 6. A product whose GL code is no longer usable is not sold. ---
	if _, err := e.superPool.Exec(ctx, `UPDATE gl_codes SET active=false WHERE id=$1`, iceGL); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(shopRaw(visitor), "Ice") {
		t.Fatal("a product on an inactive GL code leaves the shop")
	}
	wantErr(jane.post("/api/v1/shop/purchases", obj("lines", iceLines(1), "settlement", "pay_now")), 400, "lines[0].productId", "no active GL code")
}
