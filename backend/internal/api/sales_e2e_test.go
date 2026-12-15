package api_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

// TestSalesE2E: the counter-sale catalog (GL rule, unique name, delete only when unsold), the
// GL-deactivation guard for an active product, the sales.record permission, a sale on account
// (allowed, refused, over the limit, the limit counting billed lines), paid by cash, pay on the
// phone (an open invoice + email), voiding an unbilled line, billing the accounts (dry run, one
// invoice per customer, emails, a second run finds nothing), the resident's own account read
// (no GL codes), and the audit rows.
func TestSalesE2E(t *testing.T) {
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
	audits := func(action string) int {
		t.Helper()
		var n int
		if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM admin_audit_log WHERE action=$1`, action).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	type product struct {
		ID           string `json:"id"`
		Name         string `json:"name"`
		Unit         string `json:"unit"`
		PriceCents   int    `json:"priceCents"`
		GlCode       string `json:"glCode"`
		GlCodeUsable bool   `json:"glCodeUsable"`
		Active       bool   `json:"active"`
		SaleCount    int    `json:"saleCount"`
	}

	// --- 1. Products: create, the GL rule, unique name, validation, update. ---
	iceGL := glCodeID(t, admin, "4500-ICE")
	var ice product
	decode(t, admin.post("/api/v1/admin/products", obj("name", "Ice", "unit", "bag", "priceCents", 500, "glCodeId", iceGL)), &ice)
	if ice.ID == "" || !ice.Active || ice.Unit != "bag" || ice.GlCode != "4500-ICE" || !ice.GlCodeUsable {
		t.Fatalf("create Ice: %+v", ice)
	}
	wantErr(admin.post("/api/v1/admin/products", obj("name", "ICE", "priceCents", 1, "glCodeId", iceGL)), 409, "name", "already exists")
	wantErr(admin.post("/api/v1/admin/products", obj("name", "Bait", "priceCents", -1, "glCodeId", iceGL)), 400, "priceCents", "negative")
	var placeholder string
	if err := e.superPool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code) VALUES ($1, 'UNASSIGNED') RETURNING id::text`, e.tenantID).Scan(&placeholder); err != nil {
		t.Fatal(err)
	}
	wantErr(admin.post("/api/v1/admin/products", obj("name", "Bait", "priceCents", 300, "glCodeId", placeholder)), 400, "glCodeId",
		"Choose a GL code before making this product active.")
	var bait product
	decode(t, admin.post("/api/v1/admin/products", obj("name", "Bait", "unit", "dozen", "priceCents", 300, "glCodeId", placeholder, "active", false)), &bait)
	if bait.Active || bait.GlCodeUsable {
		t.Fatalf("an inactive product may keep an unusable GL code: %+v", bait)
	}
	wantErr(admin.put("/api/v1/admin/products/"+bait.ID, obj("active", true)), 400, "glCodeId", "Choose a GL code before making this product active.")
	var updated product
	decode(t, admin.put("/api/v1/admin/products/"+ice.ID, obj("priceCents", 500, "unit", "bag")), &updated)
	if updated.PriceCents != 500 || updated.Name != "Ice" {
		t.Fatalf("update Ice: %+v", updated)
	}
	if audits("product.create") != 2 || audits("product.update") != 1 {
		t.Fatalf("product audits: create %d update %d", audits("product.create"), audits("product.update"))
	}

	// --- 2. The GL code of an active product cannot be deactivated; its usage counts it. ---
	wantErr(admin.put("/api/v1/admin/gl-codes/"+iceGL, obj("active", false)), 409, "active", "Used by Ice (product). Give it another GL code first.")
	var codes []struct {
		Code         string `json:"code"`
		ProductCount int    `json:"productCount"`
	}
	decode(t, admin.get("/api/v1/admin/gl-codes"), &codes)
	for _, c := range codes {
		if c.Code == "4500-ICE" && c.ProductCount != 1 {
			t.Fatalf("4500-ICE productCount: %d", c.ProductCount)
		}
	}

	// Customers.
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
	bob := mkCustomer("bob@x.test", "Bob Ray")
	memberID := func(email string) string {
		var id string
		e.giveRecord(t, email)
		if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM users WHERE email=$1`, email).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	janeID, bobID := memberID("jane@x.test"), memberID("bob@x.test")
	if c := jane.get("/api/v1/admin/products").StatusCode; c != 403 {
		t.Fatalf("a resident reads products: want 403, got %d", c)
	}

	// --- 3. The sales.record permission gates selling. ---
	sale := func(body map[string]any) *http.Response { return admin.post("/api/v1/admin/sales", body) }
	iceLine := func(n int) []any { return []any{obj("productId", ice.ID, "quantity", n)} }
	if c := sale(obj("customerUserId", janeID, "lines", iceLine(1), "settlement", "paid", "method", "cash")).StatusCode; c != 403 {
		t.Fatalf("no sales.record: want 403, got %d", c)
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE users SET permissions='{sales.record}' WHERE id=$1`, e.ownerID); err != nil {
		t.Fatal(err)
	}

	type saleResult struct {
		SaleID             string  `json:"saleId"`
		TotalCents         int     `json:"totalCents"`
		Settlement         string  `json:"settlement"`
		InvoiceID          *string `json:"invoiceId"`
		Payment            string  `json:"payment"`
		CustomerName       string  `json:"customerName"`
		AccountUnpaidCents int     `json:"accountUnpaidCents"`
		Lines              []struct {
			ChargeID    string `json:"chargeId"`
			Description string `json:"description"`
			AmountCents int    `json:"amountCents"`
		} `json:"lines"`
	}

	// --- 4. On account: refused until allowed; then allowed within the limit. ---
	wantErr(sale(obj("customerUserId", janeID, "lines", iceLine(2), "settlement", "account")), 409, "settlement",
		"Jane Doe cannot buy on account. Ask an admin to allow it, or take payment now.")
	type account struct {
		Allowed       bool `json:"allowed"`
		LimitCents    *int `json:"limitCents"`
		UnbilledCents int  `json:"unbilledCents"`
		UnbilledCount int  `json:"unbilledCount"`
		UnpaidCents   int  `json:"unpaidCents"`
		Lines         []struct {
			ID          string `json:"id"`
			Description string `json:"description"`
			AmountCents int    `json:"amountCents"`
		} `json:"lines"`
	}
	var acct account
	decode(t, admin.put("/api/v1/admin/users/"+janeID+"/account", obj("allowed", true, "limitCents", 3000)), &acct)
	if !acct.Allowed || acct.LimitCents == nil || *acct.LimitCents != 3000 {
		t.Fatalf("set account: %+v", acct)
	}
	wantErr(admin.put("/api/v1/admin/users/"+janeID+"/account", obj("allowed", true, "limitCents", -5)), 400, "limitCents", "negative")
	if audits("member.account") != 1 {
		t.Fatalf("member.account audits: %d", audits("member.account"))
	}
	var s1 saleResult
	decode(t, sale(obj("customerUserId", janeID, "lines", iceLine(2), "settlement", "account")), &s1)
	if s1.TotalCents != 1000 || s1.InvoiceID != nil || s1.AccountUnpaidCents != 1000 || len(s1.Lines) != 1 ||
		s1.Lines[0].Description != "Ice × 2 (bag @ $5.00)" || s1.CustomerName != "Jane Doe" {
		t.Fatalf("sale on account: %+v", s1)
	}
	wantErr(sale(obj("customerUserId", janeID, "lines", iceLine(5), "settlement", "account")), 409, "settlement",
		"Jane Doe's account is at $10.00 of $30.00. This sale would make it $35.00.")

	// --- 5. Paid now by cash: a paid invoice. Paid without a method is refused. ---
	wantErr(sale(obj("customerUserId", bobID, "lines", iceLine(1), "settlement", "paid")), 400, "method", "cash or check")
	var s2 saleResult
	decode(t, sale(obj("customerUserId", bobID, "lines", iceLine(1), "settlement", "paid", "method", "check", "reference", "1042")), &s2)
	if s2.InvoiceID == nil || s2.Payment != "recorded" || s2.TotalCents != 500 {
		t.Fatalf("paid sale: %+v", s2)
	}
	var inv struct {
		Status       string `json:"status"`
		BalanceCents int    `json:"balanceCents"`
		Charges      []struct {
			Kind   string `json:"kind"`
			Method string `json:"method"`
		} `json:"charges"`
	}
	decode(t, admin.get("/api/v1/invoices/"+*s2.InvoiceID), &inv)
	if inv.Status != "paid" || inv.BalanceCents != 0 || len(inv.Charges) != 1 || inv.Charges[0].Kind != "product" || inv.Charges[0].Method != "check" {
		t.Fatalf("paid sale invoice: %+v", inv)
	}

	// --- 6. Pay on the phone: an open invoice, emailed with the note. ---
	before := len(e.mail.to("bob@x.test"))
	var s3 saleResult
	decode(t, sale(obj("customerUserId", bobID, "lines", iceLine(3), "settlement", "pay_on_phone", "note", "Thanks for stopping by")), &s3)
	if s3.InvoiceID == nil || s3.Payment != "" {
		t.Fatalf("pay on phone: %+v", s3)
	}
	decode(t, admin.get("/api/v1/invoices/"+*s3.InvoiceID), &inv)
	if inv.Status != "open" || inv.BalanceCents != 1500 {
		t.Fatalf("pay on phone invoice: %+v", inv)
	}
	mails := e.mail.to("bob@x.test")
	if len(mails) != before+1 || !strings.HasPrefix(mails[len(mails)-1].Subject, "Invoice ") ||
		!strings.Contains(mails[len(mails)-1].TextBody, "Thanks for stopping by") {
		t.Fatalf("pay on phone email: %d → %d", before, len(mails))
	}

	// An inactive product cannot be sold.
	wantErr(sale(obj("customerUserId", bobID, "lines", []any{obj("productId", bait.ID, "quantity", 1)}, "settlement", "paid", "method", "cash")),
		400, "lines[0].productId", "Bait is not on sale.")

	// --- 7. The resident reads their own account; no GL code anywhere. ---
	raw := func(c *client, path string) string {
		r := c.get(path)
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		if r.StatusCode != 200 {
			t.Fatalf("%s: %d %s", path, r.StatusCode, b)
		}
		return string(b)
	}
	mine := raw(jane, "/api/v1/me/account")
	if !strings.Contains(mine, `"dueCents":0`) || !strings.Contains(mine, `"openInvoiceCount":0`) || !strings.Contains(mine, `"unbilledCents":1000`) || !strings.Contains(mine, "Ice × 2") || strings.Contains(mine, "glCode") || strings.Contains(mine, "4500") {
		t.Fatalf("/me/account: %s", mine)
	}
	if b := raw(bob, "/api/v1/charges/mine"); strings.Contains(b, "glCode") || strings.Contains(b, "4500") {
		t.Fatalf("/charges/mine carries a GL code: %s", b)
	}
	// An unbilled account purchase is not in the balance: it is not due until it is billed.
	var janeCharges struct {
		Charges []struct {
			OnAccount *bool `json:"onAccount"`
		} `json:"charges"`
		BalanceCents int `json:"balanceCents"`
	}
	decode(t, jane.get("/api/v1/charges/mine"), &janeCharges)
	if janeCharges.BalanceCents != 0 || len(janeCharges.Charges) != 1 || janeCharges.Charges[0].OnAccount == nil || !*janeCharges.Charges[0].OnAccount {
		t.Fatalf("/charges/mine with an unbilled account line: %+v", janeCharges)
	}
	if b := raw(bob, "/api/v1/invoices/"+*s3.InvoiceID); strings.Contains(b, "glCode") {
		t.Fatalf("the resident invoice carries a GL code: %s", b)
	}

	// --- 8. Void an unbilled account line. ---
	decode(t, admin.get("/api/v1/admin/users/"+janeID+"/account"), &acct)
	if acct.UnbilledCount != 1 || acct.UnbilledCents != 1000 || acct.UnpaidCents != 1000 || len(acct.Lines) != 1 {
		t.Fatalf("account before void: %+v", acct)
	}
	if r := admin.post("/api/v1/admin/charges/"+acct.Lines[0].ID+"/void", nil); r.StatusCode != 204 {
		t.Fatalf("void line: %d", r.StatusCode)
	}
	if audits("sale.void_line") != 1 {
		t.Fatalf("sale.void_line audits: %d", audits("sale.void_line"))
	}
	decode(t, admin.get("/api/v1/admin/users/"+janeID+"/account"), &acct)
	if acct.UnbilledCount != 0 || acct.UnpaidCents != 0 {
		t.Fatalf("account after void: %+v", acct)
	}

	// --- 9. Bill the accounts: dry run, then one invoice per customer, then nothing. ---
	decode(t, sale(obj("customerUserId", janeID, "lines", iceLine(2), "settlement", "account")), &s1)
	decode(t, sale(obj("customerUserId", janeID, "lines", iceLine(1), "settlement", "account")), &s1)
	if r := admin.put("/api/v1/admin/users/"+bobID+"/account", obj("allowed", true)); r.StatusCode != 200 {
		t.Fatalf("allow bob: %d", r.StatusCode)
	}
	decode(t, sale(obj("customerUserId", bobID, "lines", iceLine(4), "settlement", "account")), &s1)
	if s1.AccountUnpaidCents != 2000 {
		t.Fatalf("bob has no limit: %+v", s1)
	}
	type billItem struct {
		ChargeID       string `json:"chargeId"`
		CustomerUserID string `json:"customerUserId"`
		CustomerName   string `json:"customerName"`
		Description    string `json:"description"`
		AmountCents    int    `json:"amountCents"`
		CreatedAt      string `json:"createdAt"`
	}
	type billResult struct {
		Invoices    int        `json:"invoices"`
		Customers   int        `json:"customers"`
		TotalCents  int        `json:"totalCents"`
		InvoiceIDs  []string   `json:"invoiceIds"`
		Items       []billItem `json:"items"`
		DryRun      bool       `json:"dryRun"`
		ThroughDate string     `json:"throughDate"`
		TimeZone    string     `json:"timeZone"`
	}
	if r := admin.post("/api/v1/admin/sales/bill-accounts?dryRun=true&tz=Mars/Olympus", obj()); r.StatusCode != 400 {
		t.Fatalf("unknown tz: want 400, got %d", r.StatusCode)
	} else {
		wantErr(r, 400, "tz", "time zone")
	}
	var dry billResult
	decode(t, admin.post("/api/v1/admin/sales/bill-accounts?dryRun=true&tz=America/New_York", obj()), &dry)
	if dry.TimeZone != "America/New_York" || dry.ThroughDate != time.Now().In(nyc(t)).Format("2006-01-02") {
		t.Fatalf("dry run time zone: %+v", dry)
	}
	if !dry.DryRun || dry.Invoices != 2 || dry.Customers != 2 || dry.TotalCents != 3500 || len(dry.InvoiceIDs) != 0 || len(dry.Items) != 3 {
		t.Fatalf("dry run: %+v", dry)
	}
	// A cut-off before today bills nothing.
	var early billResult
	yesterday := time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02")
	decode(t, admin.post("/api/v1/admin/sales/bill-accounts?dryRun=true", obj("throughDate", yesterday)), &early)
	if early.Invoices != 0 {
		t.Fatalf("yesterday's cut-off: %+v", early)
	}
	janeMails := len(e.mail.to("jane@x.test"))
	var bill billResult
	decode(t, admin.post("/api/v1/admin/sales/bill-accounts", obj("note", "Your October purchases")), &bill)
	if bill.DryRun || bill.Invoices != 2 || bill.Customers != 2 || bill.TotalCents != 3500 || len(bill.InvoiceIDs) != 2 {
		t.Fatalf("bill accounts: %+v", bill)
	}
	// The emails go out in the background after the response.
	deadline := time.Now().Add(10 * time.Second)
	for len(e.mail.to("jane@x.test")) < janeMails+1 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if m := e.mail.to("jane@x.test"); len(m) != janeMails+1 || !strings.Contains(m[len(m)-1].TextBody, "Your October purchases") {
		t.Fatalf("the account invoice is emailed with the note")
	}
	var janeInvoices struct {
		Invoices []struct {
			TotalCents int    `json:"totalCents"`
			Status     string `json:"status"`
			Memo       string `json:"memo"`
		} `json:"invoices"`
	}
	decode(t, jane.get("/api/v1/invoices/mine"), &janeInvoices)
	if len(janeInvoices.Invoices) != 1 || janeInvoices.Invoices[0].TotalCents != 1500 || janeInvoices.Invoices[0].Status != "open" ||
		!strings.HasPrefix(janeInvoices.Invoices[0].Memo, "Account purchases through ") {
		t.Fatalf("jane's account invoice: %+v", janeInvoices)
	}
	var again billResult
	decode(t, admin.post("/api/v1/admin/sales/bill-accounts", obj()), &again)
	if again.Invoices != 0 || again.TotalCents != 0 {
		t.Fatalf("second run: %+v", again)
	}
	if audits("sale.bill_accounts") != 1 { // a run that bills nothing writes nothing
		t.Fatalf("sale.bill_accounts audits: %d", audits("sale.bill_accounts"))
	}
	// The limit counts billed but unpaid account purchases: $15.00 billed + $20.00 > $30.00.
	decode(t, admin.get("/api/v1/admin/users/"+janeID+"/account"), &acct)
	if acct.UnbilledCents != 0 || acct.UnpaidCents != 1500 {
		t.Fatalf("account after billing: %+v", acct)
	}
	wantErr(sale(obj("customerUserId", janeID, "lines", iceLine(4), "settlement", "account")), 409, "settlement",
		"Jane Doe's account is at $15.00 of $30.00. This sale would make it $35.00.")
	// The billed purchases are due now, on one invoice; nothing is left unbilled.
	if mine := raw(jane, "/api/v1/me/account"); !strings.Contains(mine, `"unbilledCents":0`) ||
		!strings.Contains(mine, `"dueCents":1500`) || !strings.Contains(mine, `"openInvoiceCount":1`) {
		t.Fatalf("/me/account after billing: %s", mine)
	}

	// After billing, the billed (open) invoice is in the balance.
	decode(t, jane.get("/api/v1/charges/mine"), &janeCharges)
	if janeCharges.BalanceCents != 1500 {
		t.Fatalf("/charges/mine after billing: %+v", janeCharges)
	}

	// --- 10. Delete: an unsold product goes; a sold one stays (409). ---
	wantErr(admin.del("/api/v1/admin/products/"+ice.ID), 409, "", "Ice has been sold")
	if r := admin.del("/api/v1/admin/products/" + bait.ID); r.StatusCode != 204 {
		t.Fatalf("delete Bait: %d", r.StatusCode)
	}
	var list []product
	decode(t, admin.get("/api/v1/admin/products"), &list)
	if len(list) != 1 || list[0].ID != ice.ID || list[0].SaleCount < 5 {
		t.Fatalf("products after delete: %+v", list)
	}
	if audits("product.delete") != 1 || audits("sale.record") != 6 {
		t.Fatalf("audits: delete %d record %d", audits("product.delete"), audits("sale.record"))
	}
}

func nyc(t *testing.T) *time.Location {
	t.Helper()
	l, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// TestBillAccountsSelectAndCustomerE2E covers Issue #18:
// - dry run returns item details for selection
// - confirming with chargeIds bills only selected lines and keeps unchecked lines unbilled
// - customerUserId bills a single customer without touching others and writes Logbook/audit targets
// - validation rejects empty chargeIds / nil UUIDs / unknown customerUserId
// - already-billed, voided, and cross-tenant chargeIds are never billed.
func TestBillAccountsSelectAndCustomerE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	ctx := context.Background()

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE users SET permissions='{sales.record}' WHERE id=$1`, e.ownerID); err != nil {
		t.Fatal(err)
	}
	iceGL := glCodeID(t, admin, "4500-ICE")
	var ice, bait struct {
		ID string `json:"id"`
	}
	decode(t, admin.post("/api/v1/admin/products", obj("name", "Ice", "unit", "bag", "priceCents", 500, "glCodeId", iceGL)), &ice)
	decode(t, admin.post("/api/v1/admin/products", obj("name", "Bait", "unit", "box", "priceCents", 700, "glCodeId", iceGL)), &bait)

	mkCustomer := func(email, name string) string {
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
		var id string
		e.giveRecord(t, email)
		if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM users WHERE email=$1`, email).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if r := admin.put("/api/v1/admin/users/"+id+"/account", obj("allowed", true)); r.StatusCode != 200 {
			t.Fatalf("allow account %s: %d", email, r.StatusCode)
		}
		return id
	}
	aliceID := mkCustomer("alice-sel@x.test", "Alice Adams")
	bobID := mkCustomer("bob-sel@x.test", "Bob Baker")

	type saleOut struct {
		Lines []struct {
			ChargeID string `json:"chargeId"`
		} `json:"lines"`
	}
	sellOnAccount := func(customerID, productID string, qty int) string {
		var s saleOut
		decode(t, admin.post("/api/v1/admin/sales", obj(
			"customerUserId", customerID,
			"settlement", "account",
			"lines", []any{obj("productId", productID, "quantity", qty)},
		)), &s)
		return s.Lines[0].ChargeID
	}
	aliceIce := sellOnAccount(aliceID, ice.ID, 2)   // $10.00
	aliceBait := sellOnAccount(aliceID, bait.ID, 1) // $7.00
	aliceVoid := sellOnAccount(aliceID, ice.ID, 1)  // $5.00 -> voided below
	if r := admin.post("/api/v1/admin/charges/"+aliceVoid+"/void", nil); r.StatusCode != 204 {
		t.Fatalf("void charge: %d", r.StatusCode)
	}
	bobIce := sellOnAccount(bobID, ice.ID, 3)   // $15.00
	bobBait := sellOnAccount(bobID, bait.ID, 2) // $14.00

	type billItem struct {
		ChargeID       string `json:"chargeId"`
		CustomerUserID string `json:"customerUserId"`
		CustomerName   string `json:"customerName"`
		Description    string `json:"description"`
		AmountCents    int    `json:"amountCents"`
		CreatedAt      string `json:"createdAt"`
	}
	type billResult struct {
		Invoices    int        `json:"invoices"`
		Customers   int        `json:"customers"`
		TotalCents  int        `json:"totalCents"`
		InvoiceIDs  []string   `json:"invoiceIds"`
		Items       []billItem `json:"items"`
		DryRun      bool       `json:"dryRun"`
		NotEmailed  int        `json:"notEmailed"`
	}

	// 1. Validation checks: empty chargeIds, nil UUIDs, unknown customerUserId.
	wantFieldErr := func(r *http.Response, field string) {
		t.Helper()
		if r.StatusCode != 400 {
			b, _ := io.ReadAll(r.Body)
			t.Fatalf("want 400, got %d: %s", r.StatusCode, b)
		}
		var er struct{ Field string }
		decode(t, r, &er)
		if er.Field != field {
			t.Fatalf("want field %q, got %q", field, er.Field)
		}
	}
	wantFieldErr(admin.post("/api/v1/admin/sales/bill-accounts", obj("chargeIds", []string{})), "chargeIds")
	wantFieldErr(admin.post("/api/v1/admin/sales/bill-accounts?dryRun=true", obj("chargeIds", []string{})), "chargeIds")
	wantFieldErr(admin.post("/api/v1/admin/sales/bill-accounts", obj("chargeIds", []string{uuid.Nil.String()})), "chargeIds")
	wantFieldErr(admin.post("/api/v1/admin/sales/bill-accounts", obj("customerUserId", uuid.Nil.String())), "customerUserId")
	wantFieldErr(admin.post("/api/v1/admin/sales/bill-accounts", obj("customerUserId", uuid.NewString())), "customerUserId")

	// 2. Dry run lists all 4 unbilled items with customer names & descriptions, omitting the voided item.
	var dry billResult
	decode(t, admin.post("/api/v1/admin/sales/bill-accounts?dryRun=true", obj()), &dry)
	if !dry.DryRun || dry.Invoices != 2 || dry.Customers != 2 || dry.TotalCents != 4600 || len(dry.Items) != 4 {
		t.Fatalf("dry run with items: %+v", dry)
	}
	if dry.Items[0].CustomerName != "Alice Adams" || dry.Items[0].ChargeID != aliceIce || dry.Items[0].AmountCents != 1000 {
		t.Fatalf("first dry-run item: %+v", dry.Items[0])
	}

	// 3. Batch select: bill only aliceIce ($10) and bobIce ($15); leave aliceBait and bobBait unbilled.
	aliceMailsBeforeBatch := len(e.mail.to("alice-sel@x.test"))
	bobMailsBeforeBatch := len(e.mail.to("bob-sel@x.test"))
	var batch billResult
	decode(t, admin.post("/api/v1/admin/sales/bill-accounts", obj(
		"chargeIds", []string{aliceIce, bobIce, aliceIce, aliceVoid}, // duplicate + voided ignored cleanly
		"note", "Selected items only",
	)), &batch)
	if batch.Invoices != 2 || batch.Customers != 2 || batch.TotalCents != 2500 || len(batch.InvoiceIDs) != 2 || len(batch.Items) != 0 {
		t.Fatalf("batch selective bill: %+v", batch)
	}
	batchDeadline := time.Now().Add(10 * time.Second)
	for (len(e.mail.to("alice-sel@x.test")) < aliceMailsBeforeBatch+1 || len(e.mail.to("bob-sel@x.test")) < bobMailsBeforeBatch+1) && time.Now().Before(batchDeadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if len(e.mail.to("alice-sel@x.test")) != aliceMailsBeforeBatch+1 || len(e.mail.to("bob-sel@x.test")) != bobMailsBeforeBatch+1 {
		t.Fatalf("batch selective bill emails did not arrive: alice=%d (want %d), bob=%d (want %d)",
			len(e.mail.to("alice-sel@x.test")), aliceMailsBeforeBatch+1, len(e.mail.to("bob-sel@x.test")), bobMailsBeforeBatch+1)
	}

	// Verify unchecked items remain unbilled on both accounts.
	type acctRead struct {
		UnbilledCents int `json:"unbilledCents"`
		UnbilledCount int `json:"unbilledCount"`
		Lines         []struct {
			ID string `json:"id"`
		} `json:"lines"`
	}
	var aliceAcct, bobAcct acctRead
	decode(t, admin.get("/api/v1/admin/users/"+aliceID+"/account"), &aliceAcct)
	decode(t, admin.get("/api/v1/admin/users/"+bobID+"/account"), &bobAcct)
	if aliceAcct.UnbilledCount != 1 || aliceAcct.UnbilledCents != 700 || aliceAcct.Lines[0].ID != aliceBait {
		t.Fatalf("alice remaining unbilled: %+v", aliceAcct)
	}
	if bobAcct.UnbilledCount != 1 || bobAcct.UnbilledCents != 1400 || bobAcct.Lines[0].ID != bobBait {
		t.Fatalf("bob remaining unbilled: %+v", bobAcct)
	}

	// Re-billing already-billed chargeIds finds nothing and creates zero invoices.
	var rebill billResult
	decode(t, admin.post("/api/v1/admin/sales/bill-accounts", obj("chargeIds", []string{aliceIce})), &rebill)
	if rebill.Invoices != 0 || rebill.TotalCents != 0 {
		t.Fatalf("already billed chargeId was re-billed: %+v", rebill)
	}

	// 4. Single-customer billing: bill Alice's remaining line (aliceBait) via customerUserId, leaving Bob's unbilled.
	aliceMailsBefore := len(e.mail.to("alice-sel@x.test"))
	bobMailsBefore := len(e.mail.to("bob-sel@x.test"))

	var aliceDry billResult
	decode(t, admin.post("/api/v1/admin/sales/bill-accounts?dryRun=true", obj("customerUserId", aliceID)), &aliceDry)
	if aliceDry.Invoices != 1 || aliceDry.TotalCents != 700 || len(aliceDry.Items) != 1 || aliceDry.Items[0].ChargeID != aliceBait {
		t.Fatalf("alice-only dry run: %+v", aliceDry)
	}

	// Trying to pass Bob's chargeId under Alice's customerUserId filters it out (bills nothing).
	var wrongCust billResult
	decode(t, admin.post("/api/v1/admin/sales/bill-accounts", obj("customerUserId", aliceID, "chargeIds", []string{bobBait})), &wrongCust)
	if wrongCust.Invoices != 0 {
		t.Fatalf("wrong customer chargeId billed: %+v", wrongCust)
	}

	var aliceOnly billResult
	decode(t, admin.post("/api/v1/admin/sales/bill-accounts", obj(
		"customerUserId", aliceID,
		"chargeIds", []string{aliceBait},
		"note", "Alice single bill",
	)), &aliceOnly)
	if aliceOnly.Invoices != 1 || aliceOnly.Customers != 1 || aliceOnly.TotalCents != 700 || len(aliceOnly.InvoiceIDs) != 1 {
		t.Fatalf("alice single bill: %+v", aliceOnly)
	}

	deadline := time.Now().Add(10 * time.Second)
	for len(e.mail.to("alice-sel@x.test")) < aliceMailsBefore+1 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if len(e.mail.to("alice-sel@x.test")) != aliceMailsBefore+1 {
		t.Fatalf("alice was not emailed")
	}
	if len(e.mail.to("bob-sel@x.test")) != bobMailsBefore {
		t.Fatalf("bob should not be emailed on alice-only billing")
	}
	decode(t, admin.get("/api/v1/admin/users/"+bobID+"/account"), &bobAcct)
	if bobAcct.UnbilledCount != 1 || bobAcct.UnbilledCents != 1400 {
		t.Fatalf("bob's unbilled item should remain after alice-only bill: %+v", bobAcct)
	}
	var subjectUserID, auditTarget string
	if err := e.superPool.QueryRow(ctx,
		`SELECT COALESCE(subject_user_id::text, '') FROM activity_feed WHERE kind='sale.accounts_billed' ORDER BY id DESC LIMIT 1`).Scan(&subjectUserID); err != nil {
		t.Fatal(err)
	}
	if subjectUserID != aliceID {
		t.Fatalf("single-customer feed subject_user_id = %q, want %q", subjectUserID, aliceID)
	}
	var auditCount int
	if err := e.superPool.QueryRow(ctx,
		`SELECT count(*) FROM admin_audit_log WHERE action='sale.bill_accounts'`).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount != 2 {
		t.Fatalf("sale.bill_accounts audit count = %d, want 2", auditCount)
	}
	var batchAuditTarget string
	if err := e.superPool.QueryRow(ctx,
		`SELECT COALESCE(target_user_id::text, '') FROM admin_audit_log WHERE action='sale.bill_accounts' AND detail->'invoiceIds' @> to_jsonb(ARRAY[$1::text])`,
		batch.InvoiceIDs[0]).Scan(&batchAuditTarget); err != nil {
		t.Fatal(err)
	}
	if batchAuditTarget != "" {
		t.Fatalf("batch audit target_user_id = %q, want empty", batchAuditTarget)
	}
	if err := e.superPool.QueryRow(ctx,
		`SELECT COALESCE(target_user_id::text, '') FROM admin_audit_log WHERE action='sale.bill_accounts' AND detail->'invoiceIds' @> to_jsonb(ARRAY[$1::text])`,
		aliceOnly.InvoiceIDs[0]).Scan(&auditTarget); err != nil {
		t.Fatal(err)
	}
	if auditTarget != aliceID {
		t.Fatalf("single-customer audit target_user_id = %q, want %q", auditTarget, aliceID)
	}

	// 5. Cross-tenant isolation: another municipality cannot see or bill Bob's remaining charge.
	var otherTID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('otherbill', 'Other Harbor') RETURNING id`).Scan(&otherTID); err != nil {
		t.Fatal(err)
	}
	otherHash, err := auth.Hash("otherpassword12")
	if err != nil {
		t.Fatal(err)
	}
	var otherIdent uuid.UUID
	if err := e.superPool.QueryRow(ctx,
		`WITH i AS (INSERT INTO identities (password_hash, display_name, status) VALUES ($1, 'Other Admin', 'active') RETURNING id), e AS (INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'other-bill@x.test', true, now() FROM i) SELECT id FROM i`,
		otherHash).Scan(&otherIdent); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx,
		`INSERT INTO users (tenant_id, identity_id, email, role, status) VALUES ($1, $2, 'other-bill@x.test', 'admin', 'active')`,
		otherTID, otherIdent); err != nil {
		t.Fatal(err)
	}
	otherAdmin := e.client(t, "otherbill")
	otherAdmin.ensureCSRF()
	if r := otherAdmin.post("/api/v1/auth/login", obj("email", "other-bill@x.test", "password", "otherpassword12")); r.StatusCode != 200 {
		t.Fatalf("other admin login: %d", r.StatusCode)
	}
	var crossBill billResult
	decode(t, otherAdmin.post("/api/v1/admin/sales/bill-accounts", obj("chargeIds", []string{bobBait})), &crossBill)
	if crossBill.Invoices != 0 || crossBill.TotalCents != 0 {
		t.Fatalf("cross-tenant chargeIds billed: %+v", crossBill)
	}
	wantFieldErr(otherAdmin.post("/api/v1/admin/sales/bill-accounts", obj("customerUserId", bobID)), "customerUserId")
	decode(t, admin.get("/api/v1/admin/users/"+bobID+"/account"), &bobAcct)
	if bobAcct.UnbilledCount != 1 || bobAcct.UnbilledCents != 1400 {
		t.Fatalf("bob's line was touched across tenants: %+v", bobAcct)
	}
}
