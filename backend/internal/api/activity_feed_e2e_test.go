package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/finance"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
)

// walkItem is one row of GET /admin/activity, as the walk-through reads it.
type walkItem struct {
	ID            int64          `json:"id"`
	Kind          string         `json:"kind"`
	Category      string         `json:"category"`
	Prominence    string         `json:"prominence"`
	ActorKind     string         `json:"actorKind"`
	ActorUserID   *string        `json:"actorUserId"`
	ActorName     string         `json:"actorName"`
	SubjectUserID *string        `json:"subjectUserId"`
	SubjectName   string         `json:"subjectName"`
	VesselID      *string        `json:"vesselId"`
	VesselName    string         `json:"vesselName"`
	ApplicationID *string        `json:"applicationId"`
	PermitID      *string        `json:"permitId"`
	InvoiceID     *string        `json:"invoiceId"`
	Summary       string         `json:"summary"`
	Link          string         `json:"link"`
	Detail        map[string]any `json:"detail"`
}

// jsonBody encodes v as a request body.
func jsonBody(v any) io.Reader {
	b, _ := json.Marshal(v)
	return bytes.NewReader(b)
}

func strv(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// notCovered lists the catalog kinds that no activity e2e test writes, with the reason. Keep
// it short and honest: a new kind needs a test, or a line here that says why not.
var notCovered = map[string]string{
	"person.signed_up":                 "no code writes it since 2026-11-09: sign-up makes no town record. The kind stays so old rows still render",
	"two_factor.policy_updated":        "TestTwoFactorPolicySettings (two_factor_policy_e2e_test.go) writes it and checks the row and its audit row",
	"person.two_factor_removed":        "TestTwoFactorVisibilityAndRemoval (two_factor_visibility_e2e_test.go) writes it and checks the row has no reason",
	"person.table_preferences_updated": "TestTablePreferencesTenantIsolationAuditAndFeedE2E (table_preferences_test.go) writes and verifies the row until tenant list keys land in M7/M8",
	"person.table_preferences_reset":   "TestTablePreferencesTenantIsolationAuditAndFeedE2E (table_preferences_test.go) writes and verifies the row until tenant list keys land in M7/M8",
	"records.exported":                 "TestServeAuthValidationAndErrorLoggingWithRealPostGIS (internal/csv/export_test.go) and TestExportFinanceAndLogbookCSVE2E write it and check the row",
	"setup.map_layer":                  "TestMapCatalogsE2E (map_catalogs_e2e_test.go) writes it from a catalog server and checks the row",
	"system.survey_ingest":             "needs the GDAL command-line tools and a GeoTIFF; the ingest worker tests cover the job, not the feed row",
}

// TestActivityFeedE2E is the walk-through from the spec. Each step drives the real endpoint
// and checks the feed row it wrote: kind, prominence, actor, subject and the admin link.
// After the walk-through, the rest of the catalog is exercised, and the coverage check fails
// when a kind in feed.Kinds was never written here and is not in notCovered.
func TestActivityFeedE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	ctx := context.Background()
	boss := e.ownerID.String()

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE users SET permissions='{messages.send,sales.record}' WHERE id=$1`, e.ownerID); err != nil {
		t.Fatal(err)
	}

	all := func() []walkItem {
		t.Helper()
		var p struct {
			Items []walkItem `json:"items"`
		}
		decode(t, admin.get("/api/v1/admin/activity?limit=200"), &p)
		return p.Items
	}
	newest := func(kind string) walkItem {
		t.Helper()
		for _, it := range all() {
			if it.Kind == kind {
				return it
			}
		}
		t.Fatalf("no %s row in the feed", kind)
		return walkItem{}
	}
	count := func(kind string) int {
		n := 0
		for _, it := range all() {
			if it.Kind == kind {
				n++
			}
		}
		return n
	}
	check := func(name string, it walkItem, prominence, actorKind, actorName, actorID, subject, link, inSummary string) {
		t.Helper()
		if it.Prominence != prominence || it.ActorKind != actorKind || it.ActorName != actorName ||
			strv(it.ActorUserID) != actorID || it.SubjectName != subject || it.Link != link ||
			!strings.Contains(it.Summary, inSummary) {
			t.Fatalf("%s row: %+v\nwant prominence=%s actor=%s/%q/%s subject=%q link=%s summary~%q",
				name, it, prominence, actorKind, actorName, actorID, subject, link, inSummary)
		}
	}
	userID := func(email string) string {
		t.Helper()
		var id string
		if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM users WHERE email=$1`, email).Scan(&id); err != nil {
			t.Fatalf("user %s: %v", email, err)
		}
		return id
	}

	// The staff signed in: a minor person.signed_in row.
	check("admin sign-in", newest("person.signed_in"), "minor", "staff", "Boss Admin", boss, "Boss Admin",
		"/admin/users/"+boss, "Boss Admin signed in")

	if r := putJSON(admin, "/api/v1/admin/navigation", obj("order", []string{"/admin/activity"})); r.StatusCode != 200 {
		t.Fatalf("save personal menu: %d", r.StatusCode)
	}
	check("admin menu", newest("person.navigation_updated"), "major", "staff", "Boss Admin", boss, "Boss Admin", "", "updated their admin menu order")

	var pt struct {
		ID string `json:"id"`
	}
	decode(t, admin.post("/api/v1/admin/permit-types", obj(
		"name", "Kayak rack", "priceCents", 4000, "glCodeId", glCodeID(t, admin, "7400-KAYAK"), "active", true,
		"billingPeriod", "annual", "spatialMode", "none", "fields", []any{},
	)), &pt)
	if pt.ID == "" {
		t.Fatal("create permit type")
	}
	check("permit type", newest("setup.permit_type"), "major", "staff", "Boss Admin", boss, "", "/admin/permit-types/kayak-rack",
		"Boss Admin created the permit type Kayak rack")
	check("gl code", newest("setup.gl_code"), "major", "staff", "Boss Admin", boss, "", "/admin/finances",
		"Boss Admin added the GL code 7400-KAYAK")

	// --- 1. An anonymous apply. ---
	anon := e.anon(t, ptown)
	profile := reqProfile()
	profile["full_name"] = "Jane Doe"
	var app struct{ Id string }
	decode(t, anon.post("/api/v1/applications", obj("permitTypeId", pt.ID, "fieldValues", obj(), "profile", profile,
		"applicant", obj("email", "jane@x.test"))), &app)
	if app.Id == "" {
		t.Fatal("anonymous apply")
	}
	jane := userID("jane@x.test")
	appLink := "/admin/permits/" + app.Id
	check("submitted", newest("application.submitted"), "major", "resident", "Jane Doe", jane, "Jane Doe", appLink,
		"Jane Doe applied for a Kayak rack permit")
	check("account created", newest("person.account_created"), "major", "resident", "Jane Doe", jane, "Jane Doe",
		"/admin/users/"+jane, "An account was made for Jane Doe")
	sent := newest("email.sent")
	if sent.Prominence != "minor" || sent.ActorKind != "system" || sent.SubjectName != "Jane Doe" || strv(sent.SubjectUserID) != jane ||
		sent.Link != appLink || !strings.HasPrefix(sent.Summary, "Emailed Jane Doe: “") {
		t.Fatalf("email sent row: %+v", sent)
	}

	// --- 2. A staff message. ---
	if r := admin.post("/api/v1/admin/applications/"+app.Id+"/messages", obj("body", "Please bring your registration.")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("staff message: %d", r.StatusCode)
	}
	check("staff message", newest("message.from_staff"), "major", "staff", "Boss Admin", boss, "Jane Doe", appLink,
		"“Please bring your registration.”")

	// --- 3. Jane claims her account (the first password), signs in and replies. ---
	raw := "walkthrough-claim-token"
	if _, err := e.superPool.Exec(ctx, `INSERT INTO identity_auth_tokens (identity_id, kind, token_hash, expires_at)
		SELECT identity_id, 'set_password', $1, now() + interval '1 hour' FROM users WHERE id=$2`, auth.HashToken(raw), jane); err != nil {
		t.Fatal(err)
	}
	res := e.anon(t, ptown)
	if r := res.post("/api/v1/auth/set-password", obj("token", raw, "password", "janepassword12")); r.StatusCode != 204 {
		t.Fatalf("set password: %d", r.StatusCode)
	}
	check("claimed", newest("person.claimed"), "major", "resident", "Jane Doe", jane, "Jane Doe", "/admin/users/"+jane,
		"Jane Doe set a password and claimed their account")
	if r := res.post("/api/v1/auth/login", obj("email", "jane@x.test", "password", "janepassword12")); r.StatusCode != 200 {
		t.Fatalf("resident login: %d", r.StatusCode)
	}
	check("resident sign-in", newest("person.signed_in"), "minor", "resident", "Jane Doe", jane, "Jane Doe",
		"/admin/users/"+jane, "Jane Doe signed in")
	if r := res.post("/api/v1/applications/"+app.Id+"/messages", obj("body", "I will bring it on Monday.")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("resident reply: %d", r.StatusCode)
	}
	check("resident reply", newest("message.from_resident"), "major", "resident", "Jane Doe", jane, "Jane Doe", appLink,
		"I will bring it on Monday.")

	// --- 4. The grant, and the invoice it raises. ---
	if r := admin.post("/api/v1/admin/applications/"+app.Id+"/grant", obj("permitNumber", "K-7")); r.StatusCode != 204 {
		t.Fatalf("grant: %d", r.StatusCode)
	}
	grant := newest("application.status")
	check("grant", grant, "major", "staff", "Boss Admin", boss, "Jane Doe", appLink, "Boss Admin approved Jane Doe's Kayak rack permit (K-7)")
	kayakPermit := strv(grant.PermitID)
	inv := newest("invoice.created")
	invoiceID := strv(inv.InvoiceID)
	check("invoice", inv, "major", "system", "System", "", "Jane Doe", "/admin/invoices/"+invoiceID, "for $40.00 was created for Jane Doe")

	// --- 5. Stripe: connect, the account turns active (v2 webhook refresh), card payment. ---
	decode(t, admin.post("/api/v1/admin/finance/connect", obj("contactEmail", "finance@provincetown.example.gov")), &struct{}{})
	check("connect", newest("setup.stripe"), "major", "staff", "Boss Admin", boss, "", "/admin/finances",
		"Boss Admin connected the municipality to Stripe")
	var acctID string
	if err := e.superPool.QueryRow(ctx, `SELECT stripe_account_id FROM tenant_stripe_accounts WHERE tenant_id=$1`, e.tenantID).Scan(&acctID); err != nil {
		t.Fatal(err)
	}
	e.fakeStripe.SetFlags(acctID, true, true)
	e.fakeStripe.SetBankPaymentsStatus(acctID, "active")
	// The v2 webhook handler calls RefreshAccount for a capability event.
	if err := e.finance.RefreshAccount(ctx, acctID, finance.AccountLookupOptions{}); err != nil {
		t.Fatal(err)
	}
	stripeRow := newest("system.stripe_account")
	check("stripe account", stripeRow, "minor", "system", "System", "", "", "/admin/finances", "card payments active")
	if err := e.finance.RefreshAccount(ctx, acctID, finance.AccountLookupOptions{}); err != nil {
		t.Fatal(err)
	}
	if n := count("system.stripe_account"); n != 1 {
		t.Fatalf("a refresh with no change writes no row: %d rows", n)
	}
	// The settings page refresh (GET /admin/finance/status) records a change too, once: the
	// page and the webhook share one compare-and-record step (persistAccount).
	e.fakeStripe.SetBankMethodEnabled(acctID, false)
	if r := admin.get("/api/v1/admin/finance/status"); r.StatusCode != 200 {
		t.Fatalf("finance status: %d", r.StatusCode)
	}
	check("stripe account (status page)", newest("system.stripe_account"), "minor", "system", "System", "", "", "/admin/finances", "bank method off")
	if r := admin.get("/api/v1/admin/finance/status"); r.StatusCode != 200 {
		t.Fatalf("finance status: %d", r.StatusCode)
	}
	if err := e.finance.RefreshAccount(ctx, acctID, finance.AccountLookupOptions{}); err != nil {
		t.Fatal(err)
	}
	if n := count("system.stripe_account"); n != 2 {
		t.Fatalf("the page and the webhook must record one change once: %d rows", n)
	}
	e.fakeStripe.SetBankMethodEnabled(acctID, true)
	if err := e.finance.RefreshAccount(ctx, acctID, finance.AccountLookupOptions{}); err != nil {
		t.Fatal(err)
	}
	// An account id that is not stored (unknown, or disconnected) is an ack, not an error.
	if err := e.finance.RefreshAccount(ctx, "acct_not_stored", finance.AccountLookupOptions{}); err != nil {
		t.Fatalf("unknown account: %v", err)
	}

	var start struct {
		SessionId string `json:"sessionId"`
	}
	r := res.post("/api/v1/invoices/"+invoiceID+"/checkout", nil)
	if r.StatusCode != 200 {
		t.Fatalf("checkout: %d", r.StatusCode)
	}
	decode(t, r, &start)
	check("payment started", newest("payment.started"), "minor", "resident", "Jane Doe", jane, "Jane Doe",
		"/admin/invoices/"+invoiceID, "Jane Doe started an online payment of $40.00 by card")
	checkoutEvent := func(typ, sessionID, intent, invID string, amount int, paymentStatus string) []byte {
		return fmt.Appendf(nil,
			`{"id":"evt_%s_%s","object":"event","type":%q,"account":%q,"data":{"object":{"id":%q,"payment_intent":%q,"payment_status":%q,"amount_total":%d,"currency":"usd","metadata":{"invoiceId":%q}}}}`,
			typ, sessionID, typ, acctID, sessionID, intent, paymentStatus, amount, invID)
	}
	if c := postWebhook(t, e, checkoutEvent("checkout.session.completed", start.SessionId, "pi_walk_card", invoiceID, 4000, "paid")); c != http.StatusOK {
		t.Fatalf("settlement webhook: %d", c)
	}
	paid := newest("payment.received")
	check("card payment", paid, "major", "resident", "Jane Doe", jane, "Jane Doe", "/admin/invoices/"+invoiceID,
		"Jane Doe paid $40.00 online by card")
	if paid.Detail["channel"] != "online" || paid.Detail["method"] != "card" {
		t.Fatalf("card payment detail: %+v", paid.Detail)
	}

	// --- 6. The refund (staff asked for it). ---
	paymentBySession := func(session string) string {
		t.Helper()
		var id string
		if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM payments WHERE stripe_checkout_session_id=$1`, session).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	if r := admin.post("/api/v1/admin/payments/"+paymentBySession(start.SessionId)+"/refund", nil); r.StatusCode != 204 {
		t.Fatalf("refund: %d", r.StatusCode)
	}
	check("refund", newest("refund.issued"), "major", "staff", "Boss Admin", boss, "Jane Doe", "/admin/invoices/"+invoiceID,
		"Boss Admin refunded $40.00 to Jane Doe")

	// --- 7. A sale on account. ---
	var ice struct {
		ID string `json:"id"`
	}
	decode(t, admin.post("/api/v1/admin/products", obj("name", "Ice", "unit", "bag", "priceCents", 500, "glCodeId", glCodeID(t, admin, "4500-ICE"))), &ice)
	if r := admin.put("/api/v1/admin/users/"+jane+"/account", obj("allowed", true)); r.StatusCode != 200 {
		t.Fatalf("allow account: %d", r.StatusCode)
	}
	if r := admin.post("/api/v1/admin/sales", obj("customerUserId", jane, "settlement", "account",
		"lines", []any{obj("productId", ice.ID, "quantity", 2)})); r.StatusCode != 200 {
		t.Fatalf("sale: %d", r.StatusCode)
	}
	check("sale", newest("sale.recorded"), "major", "staff", "Boss Admin", boss, "Jane Doe", "/admin/users/"+jane,
		"Boss Admin sold Jane Doe Ice × 2")

	// --- 8. Bill the accounts. ---
	if r := admin.post("/api/v1/admin/sales/bill-accounts", obj()); r.StatusCode != 200 {
		t.Fatalf("bill accounts: %d", r.StatusCode)
	}
	check("billed", newest("sale.accounts_billed"), "major", "staff", "Boss Admin", boss, "", "/admin/permits?tab=payments",
		"Boss Admin billed 1 account invoice ($10.00)")

	// --- 9. Jane adds a vessel (a global record: the row goes to this municipality's feed). ---
	var types []struct {
		Id string `json:"id"`
	}
	decode(t, res.get("/api/v1/vessel-types"), &types)
	var boat struct {
		Id string `json:"id"`
	}
	decode(t, res.post("/api/v1/vessels", obj("vesselTypeId", types[0].Id, "name", "Sea Breeze", "lengthFt", 14, "commercial", false)), &boat)
	added := newest("vessel.added")
	check("vessel", added, "major", "resident", "Jane Doe", jane, "Jane Doe", "/admin/users/"+jane, "Jane Doe added the vessel Sea Breeze")
	if strv(added.VesselID) != boat.Id || added.VesselName != "Sea Breeze" {
		t.Fatalf("vessel row names the vessel: %+v", added)
	}

	// --- 10. A sign-in from another device. ---
	phone := e.anon(t, ptown)
	before := count("person.signed_in")
	if r := phone.post("/api/v1/auth/login", obj("email", "jane@x.test", "password", "janepassword12")); r.StatusCode != 200 {
		t.Fatalf("second login: %d", r.StatusCode)
	}
	if count("person.signed_in") != before+1 {
		t.Fatal("each sign-in writes one row")
	}

	// --- 11. Jane opens an email (the Postmark webhook). ---
	var emailID string
	if err := e.superPool.QueryRow(ctx, `UPDATE email_messages SET provider_message_id='pm-walk-1'
		WHERE id=(SELECT id FROM email_messages WHERE recipient_email='jane@x.test' ORDER BY created_at LIMIT 1)
		RETURNING subject`).Scan(&emailID); err != nil {
		t.Fatal(err)
	}
	postmark := func(record string, extra ...any) {
		t.Helper()
		body := obj(append([]any{"RecordType", record, "MessageID", "pm-walk-1", "RecordedAt", "2026-10-09T14:00:00Z"}, extra...)...)
		req, _ := http.NewRequest(http.MethodPost, admin.base+"/api/v1/webhooks/postmark", jsonBody(body))
		req.Header.Set("Content-Type", "application/json")
		req.SetBasicAuth("postmark", "test-webhook-secret")
		resp, err := admin.http.Do(req)
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("postmark %s: %v %v", record, err, resp)
		}
	}
	postmark("Open")
	check("email opened", newest("email.opened"), "minor", "resident", "Jane Doe", jane, "Jane Doe", appLink,
		"Jane Doe opened the email “"+emailID+"”")

	// --- 12. The expiry sweep. ---
	if _, err := e.superPool.Exec(ctx, `UPDATE permits SET period_start=current_date-800, period_end=current_date-400 WHERE id=$1`, kayakPermit); err != nil {
		t.Fatal(err)
	}
	if r := admin.post("/api/v1/admin/permits/run-expiration-sweep", nil); r.StatusCode != 200 {
		t.Fatalf("sweep: %d", r.StatusCode)
	}
	check("expired", newest("permit.expired"), "minor", "system", "System", "", "Jane Doe", appLink, "The Kayak rack permit (K-7) of Jane Doe expired")
	check("sweep", newest("system.expiry_sweep"), "minor", "system", "System", "", "", "/admin/permits?tab=permits",
		"The daily expiry check ran: 1 permit expired")
	if r := admin.post("/api/v1/admin/permits/run-expiration-sweep", nil); r.StatusCode != 200 {
		t.Fatalf("sweep again: %d", r.StatusCode)
	}
	if n := count("system.expiry_sweep"); n != 1 {
		t.Fatalf("a sweep that changes nothing writes no row: %d", n)
	}

	// ===== The rest of the catalog. Each block checks its row, more briefly. =====
	has := func(kind, prominence, actorKind, inSummary string) walkItem {
		t.Helper()
		it := newest(kind)
		if it.Prominence != prominence || it.ActorKind != actorKind || !strings.Contains(it.Summary, inSummary) {
			t.Fatalf("%s row: %+v\nwant prominence=%s actor=%s summary~%q", kind, it, prominence, actorKind, inSummary)
		}
		return it
	}

	// Email delivery states.
	postmark("Delivery", "DeliveredAt", "2026-10-09T13:59:00Z")
	has("email.delivered", "minor", "system", "was delivered to Jane Doe")
	postmark("Click", "OriginalLink", "https://provincetown.localhost/permits")
	has("email.clicked", "minor", "resident", "Jane Doe clicked a link in the email")
	postmark("Bounce", "BouncedAt", "2026-10-09T14:02:00Z")
	has("email.bounced", "minor", "system", "bounced")
	postmark("SpamComplaint", "BouncedAt", "2026-10-09T14:03:00Z")
	has("email.spam_complaint", "minor", "resident", "Jane Doe marked the email")

	// Jane's own records: vessel, insurance, documents, profile.
	if r := res.put("/api/v1/vessels/"+boat.Id, obj("vesselTypeId", types[0].Id, "name", "Sea Breeze II", "lengthFt", 15, "commercial", false)); r.StatusCode != 200 {
		t.Fatalf("update vessel: %d", r.StatusCode)
	}
	has("vessel.updated", "major", "resident", "Jane Doe updated the vessel Sea Breeze II")

	// Photos of the vessel (the five vessel.photo_* / hero kinds). The admin reaches the
	// vessel through a usage-link application for Jane's boat.
	if _, err := e.superPool.Exec(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, vessel_id, status)
		VALUES ($1, $2, $3, 777, $4, 'submitted')`, e.tenantID, jane, pt.ID, boat.Id); err != nil {
		t.Fatal(err)
	}
	photoJPEG := testJPEG(t, 640, 480)
	var ownerPhoto, staffPhoto struct {
		Id string `json:"id"`
	}
	if r := uploadPhoto(res, "/api/v1/vessels/"+boat.Id+"/photos", "image/jpeg", photoJPEG, map[string]string{"caption": "Bow"}); r.StatusCode != 201 {
		t.Fatalf("owner photo: %d", r.StatusCode)
	} else {
		decode(t, r, &ownerPhoto)
	}
	if it := has("vessel.photo_added", "major", "resident", "Jane Doe added a photo of Sea Breeze II"); strv(it.VesselID) != boat.Id {
		t.Fatalf("photo_added row: %+v", it)
	}
	if r := res.patch("/api/v1/vessels/"+boat.Id+"/photos/"+ownerPhoto.Id, obj("caption", "The bow")); r.StatusCode != 200 {
		t.Fatalf("caption: %d", r.StatusCode)
	}
	has("vessel.photo_updated", "minor", "resident", "Jane Doe changed the caption of a photo of Sea Breeze II")
	if r := res.put("/api/v1/vessels/"+boat.Id+"/hero", obj("photoId", ownerPhoto.Id)); r.StatusCode != 204 {
		t.Fatalf("hero: %d", r.StatusCode)
	}
	has("vessel.hero_set", "minor", "resident", "Jane Doe set the profile photo of Sea Breeze II")
	if r := uploadPhoto(admin, "/api/v1/admin/vessels/"+boat.Id+"/photos", "image/jpeg", photoJPEG, map[string]string{"caption": "Chafe on the pennant", "shared": "false"}); r.StatusCode != 201 {
		t.Fatalf("staff photo: %d", r.StatusCode)
	} else {
		decode(t, r, &staffPhoto)
	}
	check("staff photo", newest("vessel.photo_added"), "major", "staff", "Boss Admin", boss, "Jane Doe", "/admin/vessels/"+boat.Id,
		"Boss Admin added a photo of Sea Breeze II (not shared with the owner)")
	if r := admin.patch("/api/v1/admin/vessels/"+boat.Id+"/photos/"+staffPhoto.Id, obj("sharedWithOwner", true)); r.StatusCode != 200 {
		t.Fatalf("share: %d", r.StatusCode)
	}
	check("photo shared", newest("vessel.photo_shared"), "minor", "staff", "Boss Admin", boss, "Jane Doe", "/admin/vessels/"+boat.Id,
		"Boss Admin shared a photo of Sea Breeze II with the owner")
	if r := admin.del("/api/v1/admin/vessels/" + boat.Id + "/photos/" + staffPhoto.Id); r.StatusCode != 204 {
		t.Fatalf("staff delete: %d", r.StatusCode)
	}
	check("photo removed", newest("vessel.photo_removed"), "minor", "staff", "Boss Admin", boss, "Jane Doe", "/admin/vessels/"+boat.Id,
		"Boss Admin removed a photo of Sea Breeze II")
	if r := admin.post("/api/v1/admin/vessels/"+boat.Id+"/photos/"+staffPhoto.Id+"/restore", nil); r.StatusCode != 200 {
		t.Fatalf("staff restore: %d", r.StatusCode)
	}
	check("photo restored", newest("vessel.photo_restored"), "minor", "staff", "Boss Admin", boss, "Jane Doe", "/admin/vessels/"+boat.Id,
		"Boss Admin restored a photo of Sea Breeze II")
	// Vessel tender links (added + ended).
	var tenderBoat struct {
		Id string `json:"id"`
	}
	decode(t, admin.post("/api/v1/admin/vessels", obj(
		"customerUserId", jane, "vesselTypeId", types[0].Id, "name", "Little Breeze", "lengthFt", 9, "commercial", false,
	)), &tenderBoat)
	var tenderLink struct {
		Id string `json:"id"`
	}
	if r := admin.post("/api/v1/admin/vessels/"+boat.Id+"/tender-links", obj("tenderVesselId", tenderBoat.Id)); r.StatusCode != 201 {
		t.Fatalf("create tender link: %d", r.StatusCode)
	} else {
		decode(t, r, &tenderLink)
	}
	check("tender link added", newest("vessel.tender_link_added"), "major", "staff", "Boss Admin", boss, "Jane Doe", "/admin/vessels/"+boat.Id,
		"Boss Admin linked Little Breeze as a tender to Sea Breeze II")
	if r := admin.post("/api/v1/admin/vessels/"+boat.Id+"/tender-links/"+tenderLink.Id+"/end", obj()); r.StatusCode != 200 {
		t.Fatalf("end tender link: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	check("tender link ended", newest("vessel.tender_link_ended"), "major", "staff", "Boss Admin", boss, "Jane Doe", "/admin/vessels/"+boat.Id,
		"Boss Admin ended the tender link from Little Breeze to Sea Breeze II")
	// The vessel conversation (the two vessel.message_* kinds), through the routes.
	if r := admin.post("/api/v1/admin/vessels/"+boat.Id+"/messages", obj("body", "Your pennant is chafed.", "asksReply", true)); r.StatusCode != 201 {
		t.Fatalf("staff message: %d", r.StatusCode)
	}
	check("staff message", newest("vessel.message_from_staff"), "major", "staff", "Boss Admin", boss, "Jane Doe", "/admin/vessels/"+boat.Id,
		"Boss Admin sent a message about Sea Breeze II to Jane Doe and asked for a reply")
	if r := res.post("/api/v1/vessels/"+boat.Id+"/messages", obj("body", "Replaced it.")); r.StatusCode != 201 {
		t.Fatalf("owner message: %d", r.StatusCode)
	}
	check("owner message", newest("vessel.message_from_owner"), "major", "resident", "Jane Doe", jane, "Jane Doe", "/admin/vessels/"+boat.Id,
		"Jane Doe wrote about Sea Breeze II: “Replaced it.”")
	var policy struct {
		Id string `json:"id"`
	}
	decode(t, res.post("/api/v1/insurance-policies", obj("insuredName", "Jane Doe", "provider", "Marine Mutual")), &policy)
	has("insurance.added", "major", "resident", "Jane Doe added an insurance policy for Jane Doe")
	if r := uploadTo(res, "/api/v1/insurance-policies/extract", "application/pdf", "coi.pdf", []byte("%PDF-1.4 fake"), nil); r.StatusCode != 200 {
		t.Fatalf("extract: %d", r.StatusCode)
	}
	has("insurance.certificate_read", "minor", "resident", "uploaded an insurance certificate")
	if r := res.put("/api/v1/insurance-policies/"+policy.Id, obj("insuredName", "Jane Doe", "expiryDate", "2027-12-31")); r.StatusCode != 200 {
		t.Fatalf("update policy: %d", r.StatusCode)
	}
	has("insurance.updated", "major", "resident", "updated the insurance policy")
	if r := res.del("/api/v1/insurance-policies/" + policy.Id); r.StatusCode != 204 {
		t.Fatalf("delete policy: %d", r.StatusCode)
	}
	has("insurance.removed", "major", "resident", "Jane Doe removed an insurance policy")
	if r := res.post("/api/v1/insurance-policies/"+policy.Id+"/restore", nil); r.StatusCode != 200 {
		t.Fatalf("restore policy: %d", r.StatusCode)
	}
	has("insurance.restored", "major", "resident", "Jane Doe restored the insurance policy for Jane Doe")
	if r := res.del("/api/v1/vessels/" + boat.Id); r.StatusCode != 204 {
		t.Fatalf("delete vessel: %d", r.StatusCode)
	}
	if it := has("vessel.removed", "major", "resident", "Jane Doe removed the vessel Sea Breeze II"); strv(it.VesselID) != boat.Id {
		t.Fatalf("vessel removed row: %+v", it)
	}
	up := uploadDoc(res, "application/pdf", "registration.pdf", []byte("%PDF-1.4 walk"), nil)
	if up.StatusCode != 200 {
		t.Fatalf("upload: %d", up.StatusCode)
	}
	var doc struct {
		ID string `json:"id"`
	}
	decode(t, up, &doc)
	has("document.uploaded", "major", "resident", "Jane Doe uploaded the document registration.pdf")
	if r := res.del("/api/v1/documents/" + doc.ID); r.StatusCode != 204 {
		t.Fatalf("delete document: %d", r.StatusCode)
	}
	has("document.removed", "major", "resident", "Jane Doe removed the document registration.pdf")
	if r := res.post("/api/v1/documents/"+doc.ID+"/restore", nil); r.StatusCode != 200 {
		t.Fatalf("restore document: %d", r.StatusCode)
	}
	has("document.restored", "major", "resident", "Jane Doe restored the document registration.pdf")
	if r := res.put("/api/v1/me/profile", obj("values", obj("phone", "508-555-0100"))); r.StatusCode != 200 {
		t.Fatalf("profile: %d", r.StatusCode)
	}
	check("profile", newest("person.profile_updated"), "major", "resident", "Jane Doe", jane, "Jane Doe", "/admin/users/"+jane,
		"Jane Doe updated their profile")
	if r := uploadPhoto(res, "/api/v1/me/photo", "image/jpeg", testJPEG(t, 300, 300), nil); r.StatusCode != 200 {
		t.Fatalf("profile photo: %d", r.StatusCode)
	}
	check("profile photo", newest("person.photo_updated"), "minor", "resident", "Jane Doe", jane, "Jane Doe", "/admin/users/"+jane,
		"Jane Doe updated their profile photo")

	// A sign-up.
	bob := e.anon(t, ptown)
	if r := bob.post("/api/v1/auth/register", obj("email", "bob@x.test", "password", "bobpassword12", "displayName", "Bob Boater")); r.StatusCode != 200 {
		t.Fatalf("register: %d", r.StatusCode)
	}
	// Sign-up makes an account and no town record, so it writes no town feed row.
	var signedUp int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE kind = 'person.signed_up'`).Scan(&signedUp); err != nil || signedUp != 0 {
		t.Fatalf("sign-up wrote %d person.signed_up rows (%v), want 0", signedUp, err)
	}
	e.giveRecord(t, "bob@x.test")
	bobProfile := reqProfile()
	bobProfile["full_name"] = "Bob Boater"
	if r := bob.put("/api/v1/me/profile", obj("values", bobProfile)); r.StatusCode != 200 {
		t.Fatalf("bob profile: %d", r.StatusCode)
	}

	// A waitlist with auto-offer, renewal and an assigned number: Bob holds the one slot.
	var dinghy struct {
		ID string `json:"id"`
	}
	decode(t, admin.post("/api/v1/admin/permit-types", obj(
		"name", "Dinghy dock", "priceCents", 0, "glCodeId", glCodeID(t, admin, "7600-DINGHY"), "active", true,
		"billingPeriod", "annual", "spatialMode", "none", "fields", []any{},
		"capacityMode", "fixed", "capacity", 1, "waitlistMode", "when_full", "waitlistAutoOffer", true,
		"expirationMode", "interval", "expirationIntervalMonths", 12, "renewable", true, "renewalGraceDays", 30,
	)), &dinghy)
	var bobApp struct{ Id string }
	decode(t, bob.post("/api/v1/applications", obj("permitTypeId", dinghy.ID, "fieldValues", obj())), &bobApp)
	if r := admin.post("/api/v1/admin/applications/"+bobApp.Id+"/grant", obj("permitNumber", "D-1")); r.StatusCode != 204 {
		t.Fatalf("grant dinghy: %d", r.StatusCode)
	}
	var janeWait struct{ Id string }
	decode(t, res.post("/api/v1/applications", obj("permitTypeId", dinghy.ID, "fieldValues", obj())), &janeWait)
	has("application.submitted", "major", "resident", "Jane Doe applied for a Dinghy dock permit and joined the waitlist")
	// Saving publication controls records the staff action without publishing the record.
	publicationResponse := admin.put("/api/v1/admin/applications/"+janeWait.Id+"/public-waitlist", obj(
		"suppressed", true, "redactedFields", []string{"firstName", "lastName"},
	))
	if publicationResponse.StatusCode != http.StatusNoContent {
		t.Fatalf("save waitlist publication controls: %d", publicationResponse.StatusCode)
	}
	publicationResponse.Body.Close()
	publication := newest("waitlist.publication.updated")
	check("waitlist publication", publication, "major", "staff", "Boss Admin", boss, "",
		"/admin/permits/"+janeWait.Id, "Boss Admin updated waitlist publication details")
	if strv(publication.ApplicationID) != janeWait.Id {
		t.Fatalf("publication event must link to its application: %+v", publication)
	}
	if r := admin.put("/api/v1/admin/waitlist/settings", obj("enabled", true)); r.StatusCode != http.StatusOK {
		t.Fatalf("enable public waitlist settings: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	check("waitlist settings", newest("waitlist.settings.updated"), "major", "staff", "Boss Admin", boss, "",
		"/console/permits?tab=waitlists", "Boss Admin enabled public waitlists")

	var bobPermit string
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM permits WHERE application_id=$1`, bobApp.Id).Scan(&bobPermit); err != nil {
		t.Fatal(err)
	}
	if r := bob.post("/api/v1/permits/"+bobPermit+"/renew", nil); r.StatusCode != 204 {
		t.Fatalf("renew: %d", r.StatusCode)
	}
	if it := has("permit.renewed", "major", "resident", "Bob Boater"); it.SubjectName != "Bob Boater" || strv(it.PermitID) != bobPermit {
		t.Fatalf("renewed row: %+v", it)
	}
	if r := admin.post("/api/v1/admin/permits/"+bobPermit+"/assign-number", obj("permitNumber", "D-2")); r.StatusCode != 204 {
		t.Fatalf("assign number: %d", r.StatusCode)
	}
	has("permit.number_assigned", "major", "staff", "Boss Admin")
	if r := admin.post("/api/v1/admin/permits/"+bobPermit+"/revoke", obj("refund", false)); r.StatusCode != 200 {
		t.Fatalf("revoke: %d", r.StatusCode)
	}
	has("permit.revoked", "major", "staff", "Boss Admin revoked the Dinghy dock permit (D-2) of Bob Boater")
	if it := has("system.waitlist_offer", "minor", "system", "Offered Jane Doe a Dinghy dock permit from the waitlist"); it.Link != "/admin/permits/"+janeWait.Id {
		t.Fatalf("offer row link: %+v", it)
	}

	// Issue a permit in person to a new customer with an incomplete profile (conditional,
	// fee waived), then the harbormaster completes the profile.
	var issued struct {
		CustomerUserId string `json:"customerUserId"`
		Conditional    bool   `json:"conditional"`
	}
	ir := admin.post("/api/v1/admin/permits/issue", obj("email", "carl@x.test", "name", "Carl Counter",
		"permitTypeId", pt.ID, "permitNumber", "K-8", "payment", "waive"))
	if ir.StatusCode != 200 {
		t.Fatalf("issue: %d", ir.StatusCode)
	}
	decode(t, ir, &issued)
	if !issued.Conditional {
		t.Fatalf("issue: %+v", issued)
	}
	has("application.issued", "major", "staff", "Boss Admin issued a Kayak rack permit in person to Carl Counter")
	has("person.account_created", "major", "staff", "Boss Admin created an account for Carl Counter")
	has("invoice.voided", "major", "staff", "Boss Admin voided invoice")
	if r := admin.put("/api/v1/admin/users/"+issued.CustomerUserId+"/profile", obj("values", reqProfile())); r.StatusCode != 204 {
		t.Fatalf("admin profile: %d", r.StatusCode)
	}
	has("person.profile_updated", "major", "staff", "Boss Admin updated the profile of")
	has("permit.conditional_cleared", "minor", "system", "is no longer conditional")

	// Manual invoices: emailed, a line voided, a cancelled card checkout, then voided.
	miscGL := glCodeID(t, admin, "9000-MISC")
	var manual struct {
		ID      string `json:"id"`
		Charges []struct {
			ID string `json:"id"`
		} `json:"charges"`
	}
	decode(t, admin.post("/api/v1/admin/invoices", obj("holderUserId", jane, "memo", "Dock repair", "lines", []any{
		obj("description", "Cleat", "amountCents", 2500, "glCodeId", miscGL),
		obj("description", "Rope", "amountCents", 1000, "glCodeId", miscGL),
	})), &manual)
	has("invoice.emailed", "major", "staff", "Boss Admin emailed invoice")
	if r := admin.post("/api/v1/admin/charges/"+manual.Charges[1].ID+"/void", nil); r.StatusCode != 204 {
		t.Fatalf("void charge: %d", r.StatusCode)
	}
	has("charge.voided", "major", "staff", "Boss Admin voided the charge")
	if r := res.post("/api/v1/invoices/"+manual.ID+"/checkout", nil); r.StatusCode != 200 {
		t.Fatalf("checkout to cancel: %d", r.StatusCode)
	}
	if r := res.post("/api/v1/checkout/cancel", obj("invoiceId", manual.ID)); r.StatusCode != 204 {
		t.Fatalf("cancel: %d", r.StatusCode)
	}
	has("checkout.cancelled", "minor", "resident", "did not complete")
	if r := admin.post("/api/v1/admin/invoices/"+manual.ID+"/void", nil); r.StatusCode != 204 {
		t.Fatalf("void invoice: %d", r.StatusCode)
	}

	// Bank payments: turn them on, one clears (then a refund of it fails), one is returned.
	if r := admin.post("/api/v1/admin/finance/bank-payments", nil); r.StatusCode != 200 {
		t.Fatalf("bank payments: %d", r.StatusCode)
	}
	has("setup.stripe", "major", "staff", "Boss Admin turned on bank payments")
	bankInvoice := func(desc string) string {
		t.Helper()
		var inv struct {
			ID string `json:"id"`
		}
		decode(t, admin.post("/api/v1/admin/invoices", obj("holderUserId", jane, "sendEmail", false, "lines", []any{
			obj("description", desc, "amountCents", 5000, "glCodeId", miscGL)})), &inv)
		var st struct {
			SessionId string `json:"sessionId"`
		}
		r := res.post("/api/v1/invoices/"+inv.ID+"/checkout", obj("method", "us_bank_account"))
		if r.StatusCode != 200 {
			t.Fatalf("bank checkout: %d", r.StatusCode)
		}
		decode(t, r, &st)
		return inv.ID + "|" + st.SessionId
	}
	ok := strings.Split(bankInvoice("Haul-out"), "|")
	e.fakeStripe.SetBankPayment("pi_walk_bank_ok", "6789")
	if c := postWebhook(t, e, checkoutEvent("checkout.session.completed", ok[1], "pi_walk_bank_ok", ok[0], 5000, "unpaid")); c != 200 {
		t.Fatalf("bank completed: %d", c)
	}
	if it := has("payment.received", "major", "resident", "Jane Doe paid $50.00 online by bank (the bank payment is clearing)"); it.Detail["processing"] != true {
		t.Fatalf("bank payment detail: %+v", it.Detail)
	}
	if c := postWebhook(t, e, checkoutEvent("checkout.session.async_payment_succeeded", ok[1], "pi_walk_bank_ok", ok[0], 5000, "paid")); c != 200 {
		t.Fatalf("bank cleared: %d", c)
	}
	has("payment.bank_cleared", "minor", "system", "The bank payment of $50.00 by Jane Doe cleared")
	e.fakeStripe.RejectNextRefund(fmt.Errorf("definitive refusal"))
	admin.post("/api/v1/admin/payments/"+paymentBySession(ok[1])+"/refund", nil)
	has("refund.failed", "minor", "system", "The refund of $50.00 to Jane Doe failed")
	// A refund.failed webhook (a refund made in the Stripe dashboard) for the still-paid
	// payment writes refund.failed too, once per refund id: a re-delivery writes nothing.
	dashFailed := fmt.Appendf(nil,
		`{"id":"evt_walk_dash_failed","object":"event","type":"refund.failed","account":%q,"data":{"object":{"id":"re_walk_dash","payment_intent":"pi_walk_bank_ok","amount":2000,"currency":"usd","status":"failed","metadata":{}}}}`,
		acctID)
	failedBefore := count("refund.failed")
	for range 2 {
		if c := postWebhook(t, e, dashFailed); c != 200 {
			t.Fatalf("dashboard refund failed: %d", c)
		}
	}
	if n := count("refund.failed"); n != failedBefore+1 {
		t.Fatalf("a failed dashboard refund writes one refund.failed row: %d, want %d", n, failedBefore+1)
	}
	bad := strings.Split(bankInvoice("Launch fee"), "|")
	e.fakeStripe.SetBankPayment("pi_walk_bank_bad", "6789")
	if c := postWebhook(t, e, checkoutEvent("checkout.session.completed", bad[1], "pi_walk_bank_bad", bad[0], 5000, "unpaid")); c != 200 {
		t.Fatalf("bank completed (to fail): %d", c)
	}
	if c := postWebhook(t, e, checkoutEvent("checkout.session.async_payment_failed", bad[1], "pi_walk_bank_bad", bad[0], 5000, "unpaid")); c != 200 {
		t.Fatalf("bank failed: %d", c)
	}
	has("payment.bank_failed", "major", "system", "The bank payment of $50.00 by Jane Doe failed")

	// A sale line voided (an unbilled account purchase), and a message to customers.
	if r := admin.post("/api/v1/admin/sales", obj("customerUserId", jane, "settlement", "account",
		"lines", []any{obj("productId", ice.ID, "quantity", 1)})); r.StatusCode != 200 {
		t.Fatalf("sale 2: %d", r.StatusCode)
	}
	var account struct {
		Lines []struct {
			ID string `json:"id"`
		} `json:"lines"`
	}
	decode(t, admin.get("/api/v1/admin/users/"+jane+"/account"), &account)
	if len(account.Lines) == 0 {
		t.Fatal("no unbilled line")
	}
	if r := admin.post("/api/v1/admin/charges/"+account.Lines[0].ID+"/void", nil); r.StatusCode != 204 {
		t.Fatalf("void sale line: %d", r.StatusCode)
	}
	has("sale.line_voided", "major", "staff", "Boss Admin voided the purchase")
	// Products sold online: Jane buys Ice from the home page, then a purchase nobody paid is
	// voided by the sweep.
	if r := admin.put("/api/v1/admin/products/"+ice.ID, obj("onlineSale", "anyone")); r.StatusCode != 200 {
		t.Fatalf("sell Ice online: %d", r.StatusCode)
	}
	var bought struct {
		SaleId string `json:"saleId"`
	}
	decode(t, res.post("/api/v1/shop/purchases", obj("settlement", "pay_now", "lines", []any{obj("productId", ice.ID, "quantity", 1)})), &bought)
	has("sale.purchased_online", "major", "resident", "Jane Doe bought Ice × 1 (bag @ $5.00) online ($5.00, to pay)")
	if _, err := e.superPool.Exec(ctx, `UPDATE sales SET created_at = now() - interval '3 hours' WHERE id=$1`, bought.SaleId); err != nil {
		t.Fatal(err)
	}
	if n, err := e.sales.SweepAbandonedPurchases(ctx, e.tenantID, time.Now().UTC()); err != nil || n != 1 {
		t.Fatalf("sweep: %d %v", n, err)
	}
	has("sale.purchase_abandoned", "minor", "system", "Jane Doe's online purchase of $5.00 was not paid and was voided")
	if r := admin.post("/api/v1/admin/messages", obj("subject", "Storm warning", "body", "Secure your boat.",
		"channels", []string{"in_app"}, "audience", obj("everyone", true))); r.StatusCode != 202 {
		t.Fatalf("broadcast: %d", r.StatusCode)
	}
	has("broadcast.sent", "major", "staff", "Boss Admin sent the message “Storm warning”")

	// Members: a new admin, permissions, role, deactivate and reactivate.
	var deputy struct {
		Id string `json:"id"`
	}
	decode(t, admin.post("/api/v1/admin/users", obj("email", "deputy@x.test", "displayName", "Dee Deputy")), &deputy)
	has("member.created", "major", "staff", "Boss Admin added Dee Deputy as an admin")
	if r := admin.put("/api/v1/admin/users/"+deputy.Id+"/permissions", obj("permissions", []string{"messages.send"})); r.StatusCode != 200 {
		t.Fatalf("permissions: %d", r.StatusCode)
	}
	if n := count("member.permissions"); n != 1 {
		t.Fatalf("one member.permissions row (no audit double): %d", n)
	}
	has("member.permissions", "major", "staff", "Boss Admin gave Dee Deputy Send messages to customers")
	if r := admin.put("/api/v1/admin/users/"+deputy.Id+"/role", obj("role", "user")); r.StatusCode != 200 {
		t.Fatalf("role: %d", r.StatusCode)
	}
	has("member.role", "major", "staff", "Boss Admin changed the role of Dee Deputy to Customer")
	if r := admin.post("/api/v1/admin/users/"+deputy.Id+"/deactivate", nil); r.StatusCode != 204 {
		t.Fatalf("deactivate: %d", r.StatusCode)
	}
	has("member.deactivated", "major", "staff", "Boss Admin blocked Dee Deputy")
	// A second press changes no row, so it writes no second feed row.
	if r := admin.post("/api/v1/admin/users/"+deputy.Id+"/deactivate", nil); r.StatusCode != 204 {
		t.Fatalf("deactivate again: %d", r.StatusCode)
	}
	if n := count("member.deactivated"); n != 1 {
		t.Fatalf("a deactivate that changes nothing writes no row: %d rows", n)
	}
	if r := admin.post("/api/v1/admin/users/"+deputy.Id+"/reactivate", nil); r.StatusCode != 204 {
		t.Fatalf("reactivate: %d", r.StatusCode)
	}
	has("member.reactivated", "major", "staff", "Boss Admin unblocked Dee Deputy")
	if r := admin.post("/api/v1/admin/users/"+deputy.Id+"/reactivate", nil); r.StatusCode != 204 {
		t.Fatalf("reactivate again: %d", r.StatusCode)
	}
	if n := count("member.reactivated"); n != 1 {
		t.Fatalf("a reactivate that changes nothing writes no row: %d rows", n)
	}

	// A person with a phone only: an email added later, and a phone changed, each in the Logbook.
	var phoneOnly struct {
		Person struct {
			Id string `json:"id"`
		} `json:"person"`
	}
	decode(t, admin.post("/api/v1/admin/people", obj("displayName", "Pat Phone", "phone", "508-555-0142")), &phoneOnly)
	has("member.created", "major", "staff", "Boss Admin added Pat Phone as a customer")
	if r := admin.put("/api/v1/admin/users/"+phoneOnly.Person.Id+"/contact", obj("email", "pat.phone@x.test")); r.StatusCode != 200 {
		t.Fatalf("add email: %d", r.StatusCode)
	}
	has("member.contact", "major", "staff", "Boss Admin added an email for Pat Phone")
	if r := admin.put("/api/v1/admin/users/"+phoneOnly.Person.Id+"/contact", obj("phone", "617-555-0199")); r.StatusCode != 200 {
		t.Fatalf("change phone: %d", r.StatusCode)
	}
	has("member.contact", "major", "staff", "Boss Admin changed the phone of Pat Phone")
	var invitee struct {
		Person struct {
			Id string `json:"id"`
		} `json:"person"`
	}
	decode(t, admin.post("/api/v1/admin/people", obj("displayName", "Ida Invite", "email", "ida.invite@x.test")), &invitee)
	if r := admin.post("/api/v1/admin/users/"+invitee.Person.Id+"/invite", nil); r.StatusCode != 200 {
		t.Fatalf("invite person: %d", r.StatusCode)
	}
	has("member.invited", "major", "staff", "Boss Admin sent an invitation to Ida Invite")

	// An organization added through POST /admin/people writes organization.created to the Logbook.
	var orgCreated struct {
		RecordKind   string `json:"recordKind"`
		Organization struct {
			Id string `json:"id"`
		} `json:"organization"`
	}
	decode(t, admin.post("/api/v1/admin/people", obj(
		"kind", "organization",
		"legalName", "Menantic Marine Services LLC",
		"state", "MA",
		"entityKind", "llc",
	)), &orgCreated)
	if orgCreated.RecordKind != "organization" || orgCreated.Organization.Id == "" {
		t.Fatalf("create org response: %+v", orgCreated)
	}
	check("organization created", newest("organization.created"), "major", "staff", "Boss Admin", boss,
		"Menantic Marine Services LLC", "/console/organizations/"+orgCreated.Organization.Id,
		"Boss Admin added the organization Menantic Marine Services LLC")

	// Setup: finance settings, harbor, survey, inventory, vessel type, applicant fields.
	if r := putJSON(admin, "/api/v1/admin/finance-settings", obj("convenienceFeeMode", "absorb", "convenienceFeePercentBp", 290, "convenienceFeeFixedCents", 30)); r.StatusCode != 200 {
		t.Fatalf("finance settings: %d", r.StatusCode)
	}
	has("setup.finance", "major", "staff", "Boss Admin changed the payment fee settings")
	if r := putJSON(admin, "/api/v1/admin/harbor/settings", obj("defaultReservedRadiusM", 15, "ownershipVisibility", "occupancy_only", "defaultZoom", 14, "centerLng", -70.18, "centerLat", 42.05)); r.StatusCode != 204 {
		t.Fatalf("harbor settings: %d", r.StatusCode)
	}
	has("setup.harbor", "major", "staff", "Boss Admin changed the harbor settings")
	poly := obj("type", "Polygon", "coordinates", [][][]float64{{{-70.19, 42.04}, {-70.17, 42.04}, {-70.17, 42.06}, {-70.19, 42.06}, {-70.19, 42.04}}})
	if r := admin.post("/api/v1/admin/restricted-areas", obj("name", "No-wake zone", "geom", poly)); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("restricted area: %d", r.StatusCode)
	}
	has("setup.harbor", "major", "staff", "Boss Admin added the restricted area No-wake zone")
	fc := obj("type", "FeatureCollection", "features", []any{obj("type", "Feature", "properties", obj(),
		"geometry", obj("type", "LineString", "coordinates", []any{[]any{-70.180, 42.040}, []any{-70.181, 42.041}}))})
	if r := admin.post("/api/v1/admin/survey-layer/eelgrass", fc); r.StatusCode != 200 {
		t.Fatalf("survey layer: %d", r.StatusCode)
	}
	var bossIdentID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `SELECT identity_id FROM users WHERE id=$1`, e.ownerID).Scan(&bossIdentID); err != nil {
		t.Fatalf("boss identity_id: %v", err)
	}
	bossActor := &auth.Identity{
		IdentityID:   bossIdentID,
		Email:        e.adminEmail,
		DisplayName:  "Boss Admin",
		TenantID:     e.tenantID,
		MembershipID: e.ownerID,
		Role:         "admin",
	}
	if _, err := e.spatial.CreateMooringField(ctx, e.tenantID, "Outer Field", `{"type":"Polygon","coordinates":[[[-70.155,42.015],[-70.145,42.015],[-70.145,42.025],[-70.155,42.025],[-70.155,42.015]]]}`, false); err != nil {
		t.Fatalf("CreateMooringField: %v", err)
	}
	mFeed, err := e.spatial.CreateMooring(ctx, e.tenantID, `{"type":"Point","coordinates":[-70.150,42.020]}`, nil, "available", nil, "F-1", spatial.MooringFieldsInput{})
	if err != nil {
		t.Fatalf("CreateMooring: %v", err)
	}
	insp1, err := e.spatial.CreateMooringInspection(ctx, e.tenantID, mFeed.ID, bossActor, spatial.CreateInspectionInput{
		InspectedAt:   time.Now().UTC().Add(-24 * time.Hour),
		InspectorName: "Diver Pat",
		Result:        spatial.InspectionResultNeedsWork,
	})
	if err != nil {
		t.Fatalf("CreateMooringInspection: %v", err)
	}
	has("mooring.inspection_recorded", "major", "staff", "recorded a needs-work inspection on mooring F-1")
	if _, err := e.spatial.CorrectMooringInspection(ctx, e.tenantID, mFeed.ID, insp1.ID, bossActor, spatial.CreateInspectionInput{
		InspectedAt:   time.Now().UTC(),
		InspectorName: "Diver Pat",
		Result:        spatial.InspectionResultPass,
	}); err != nil {
		t.Fatalf("CorrectMooringInspection: %v", err)
	}
	has("mooring.inspection_corrected", "major", "staff", "corrected an inspection on mooring F-1 to pass")
	chkFeed, err := e.spatial.RecordPositionCheck(ctx, e.tenantID, mFeed.ID, bossActor, spatial.PositionCheckInput{
		ObservedGeomJSON: `{"type":"Point","coordinates":[-70.15005,42.02005]}`,
		Source:           spatial.PositionSourceGPS,
	})
	if err != nil {
		t.Fatalf("RecordPositionCheck: %v", err)
	}
	has("mooring.position_checked", "major", "staff", "checked the position of mooring F-1")
	if _, err := e.spatial.AdoptObservedPoint(ctx, e.tenantID, chkFeed.ID, bossActor); err != nil {
		t.Fatalf("AdoptObservedPoint: %v", err)
	}
	has("mooring.position_adopted", "major", "staff", "adopted the observed position for mooring F-1")
	mPhoto, err := e.spatial.AddMooringPhoto(ctx, e.tenantID, mFeed.ID, bossActor, spatial.AddMooringPhotoInput{
		InspectionID: &insp1.ID,
		Kind:         spatial.MooringPhotoKindHardware,
		StorageKey:   "moorings/f1/hw.webp",
		ContentType:  "image/webp",
		SizeBytes:    512,
		Width:        400,
		Height:       300,
	})
	if err != nil {
		t.Fatalf("AddMooringPhoto: %v", err)
	}
	has("mooring.photo_added", "major", "staff", "added a hardware photo to mooring F-1")
	if _, _, err := e.spatial.DeleteMooringPhoto(ctx, e.tenantID, mFeed.ID, mPhoto.ID, bossActor); err != nil {
		t.Fatalf("DeleteMooringPhoto: %v", err)
	}
	has("mooring.photo_removed", "minor", "staff", "Boss Admin removed a photo from mooring F-1")
	if _, err := e.spatial.RestoreMooringPhoto(ctx, e.tenantID, mFeed.ID, mPhoto.ID, bossActor); err != nil {
		t.Fatalf("RestoreMooringPhoto: %v", err)
	}
	has("mooring.photo_restored", "minor", "staff", "Boss Admin restored a hardware photo on mooring F-1")
	if _, err := e.spatial.UpdateMooringPhotoCaption(ctx, e.tenantID, mFeed.ID, mPhoto.ID, bossActor, "Updated shackle caption"); err != nil {
		t.Fatalf("UpdateMooringPhotoCaption: %v", err)
	}
	has("mooring.photo_updated", "minor", "staff", "Boss Admin updated a photo caption on mooring F-1")

	// Multi-vessel mooring permit links: request, approve, remove, and reject.
	var mvTypes []struct {
		ID          string `json:"id"`
		SpatialMode string `json:"spatialMode"`
	}
	decode(t, admin.get("/api/v1/admin/permit-types"), &mvTypes)
	var mvTypeID string
	for _, p := range mvTypes {
		if p.SpatialMode == "mooring" {
			mvTypeID = p.ID
			break
		}
	}
	if mvTypeID == "" {
		t.Fatal("mooring permit type not found")
	}
	makeFeedVessel := func(name string, loa float64) string {
		t.Helper()
		var v struct {
			ID string `json:"id"`
		}
		r := res.post("/api/v1/vessels", obj(
			"vesselTypeId", types[0].Id,
			"name", name,
			"lengthFt", loa,
			"commercial", false,
		))
		if r.StatusCode != 200 {
			t.Fatalf("create feed vessel %s: %d", name, r.StatusCode)
		}
		decode(t, r, &v)
		return v.ID
	}
	mvPrimary := makeFeedVessel("Harbor Skiff", 20)
	mvApprove := makeFeedVessel("Harbor Sloop", 28)
	mvReject := makeFeedVessel("Harbor Cutter", 32)
	var mvApp struct {
		ID string `json:"id"`
	}
	if r := res.post("/api/v1/applications", obj(
		"permitTypeId", mvTypeID,
		"vesselId", mvPrimary,
		"kind", "point",
		"point", obj("type", "Point", "coordinates", []float64{-70.147, 42.022}),
	)); r.StatusCode != 200 {
		t.Fatalf("mooring apply: %d", r.StatusCode)
	} else {
		decode(t, r, &mvApp)
	}
	if r := admin.post("/api/v1/admin/applications/"+mvApp.ID+"/grant", obj("permitNumber", "M-FEED-1")); r.StatusCode != 204 {
		t.Fatalf("grant mooring: %d", r.StatusCode)
	}
	var mvPermit struct {
		PermitID string `json:"permitId"`
	}
	decode(t, res.get("/api/v1/permits/view/M-FEED-1"), &mvPermit)
	var approveLink struct {
		ID string `json:"id"`
	}
	if r := res.post("/api/v1/permits/"+mvPermit.PermitID+"/vessels", obj("vesselId", mvApprove)); r.StatusCode != 200 {
		t.Fatalf("request add permit vessel: %d", r.StatusCode)
	} else {
		decode(t, r, &approveLink)
	}
	has("permit.vessel_requested", "major", "resident", "Jane Doe requested to add vessel Harbor Sloop to the")
	if r := admin.post("/api/v1/admin/permits/"+mvPermit.PermitID+"/vessels/"+approveLink.ID+"/approve", obj()); r.StatusCode != 200 {
		t.Fatalf("approve permit vessel: %d", r.StatusCode)
	}
	has("permit.vessel_approved", "major", "staff", "Boss Admin approved vessel Harbor Sloop on the")
	if r := admin.del("/api/v1/admin/permits/" + mvPermit.PermitID + "/vessels/" + approveLink.ID); r.StatusCode != 204 {
		t.Fatalf("remove permit vessel: %d", r.StatusCode)
	}
	has("permit.vessel_removed", "major", "staff", "Boss Admin removed vessel Harbor Sloop from the")
	var rejectLink struct {
		ID string `json:"id"`
	}
	if r := res.post("/api/v1/permits/"+mvPermit.PermitID+"/vessels", obj("vesselId", mvReject)); r.StatusCode != 200 {
		t.Fatalf("request second permit vessel: %d", r.StatusCode)
	} else {
		decode(t, r, &rejectLink)
	}
	if r := admin.post("/api/v1/admin/permits/"+mvPermit.PermitID+"/vessels/"+rejectLink.ID+"/reject", obj("reviewNote", "Too large for spot")); r.StatusCode != 200 {
		t.Fatalf("reject permit vessel: %d", r.StatusCode)
	}
	has("permit.vessel_rejected", "major", "staff", "Boss Admin rejected vessel Harbor Cutter on the")

	var patonCreated struct {
		ID string `json:"id"`
	}
	pr := admin.post("/api/v1/admin/patons", obj(
		"aidName", "Channel Buoy 1",
		"llnrOrLocalId", "LLNR-1",
		"waterway", "Provincetown Harbor",
		"permittedPoint", obj("type", "Point", "coordinates", []float64{-70.155, 42.025}),
	))
	if pr.StatusCode != 200 {
		t.Fatalf("create paton: %d", pr.StatusCode)
	}
	decode(t, pr, &patonCreated)
	has("paton.created", "major", "staff", "Boss Admin added PATON Channel Buoy 1")
	if r := putJSON(admin, "/api/v1/admin/patons/"+patonCreated.ID, obj(
		"aidName", "Channel Buoy 1A",
		"permittedPoint", obj("type", "Point", "coordinates", []float64{-70.155, 42.025}),
	)); r.StatusCode != 200 {
		t.Fatalf("update paton: %d", r.StatusCode)
	}
	has("paton.updated", "major", "staff", "Boss Admin updated PATON Channel Buoy 1A")
	if r := admin.post("/api/v1/admin/patons/"+patonCreated.ID+"/checks", obj(
		"observedPoint", obj("type", "Point", "coordinates", []float64{-70.155, 42.025}),
		"status", "on_station",
	)); r.StatusCode != 200 {
		t.Fatalf("check paton: %d", r.StatusCode)
	} else {
		var chkRes struct {
			ID string `json:"id"`
		}
		decode(t, r, &chkRes)
		pngBytes := makeTestPNGBytes(t)
		phRes := postMultipartPhoto(t, admin, "/api/v1/admin/patons/"+patonCreated.ID+"/checks/"+chkRes.ID+"/photos", "feed.png", "image/png", "Feed photo", pngBytes)
		if phRes.StatusCode != 200 {
			t.Fatalf("upload paton photo: %d", phRes.StatusCode)
		}
		var phOut struct {
			ID string `json:"id"`
		}
		decode(t, phRes, &phOut)
		if r := admin.del("/api/v1/admin/patons/" + patonCreated.ID + "/checks/" + chkRes.ID + "/photos/" + phOut.ID); r.StatusCode != 204 {
			t.Fatalf("delete paton photo: %d", r.StatusCode)
		}
		has("paton.photo_deleted", "major", "staff", "Boss Admin deleted a PATON verification photo")
		if r := admin.post("/api/v1/admin/patons/"+patonCreated.ID+"/checks/"+chkRes.ID+"/photos/"+phOut.ID+"/restore", nil); r.StatusCode != 200 {
			t.Fatalf("restore paton photo: %d", r.StatusCode)
		}
		has("paton.photo_restored", "major", "staff", "Boss Admin restored a PATON verification photo")
	}
	has("paton.check_recorded", "major", "staff", "Boss Admin checked PATON Channel Buoy 1A (on station)")
	if r := admin.del("/api/v1/admin/patons/" + patonCreated.ID); r.StatusCode != 204 {
		t.Fatalf("delete paton: %d", r.StatusCode)
	}
	has("paton.deleted", "major", "staff", "Boss Admin deleted PATON Channel Buoy 1A")
	if r := admin.post("/api/v1/admin/patons/"+patonCreated.ID+"/restore", nil); r.StatusCode != 200 {
		t.Fatalf("restore paton: %d", r.StatusCode)
	}
	has("paton.restored", "major", "staff", "Boss Admin restored PATON Channel Buoy 1A")
	has("setup.survey", "major", "staff", "Boss Admin imported the eelgrass layer (1 features)")
	if r := admin.post("/api/v1/admin/inventory", obj("name", "Town Beach")); r.StatusCode != 200 {
		t.Fatalf("inventory: %d", r.StatusCode)
	}
	has("setup.inventory", "major", "staff", "Boss Admin created the location Town Beach")
	if r := admin.post("/api/v1/admin/vessel-types", obj("name", "Workboat", "active", true,
		"insuranceShow", "always", "insuranceRequired", "optional", "fields", []any{})); r.StatusCode != 200 {
		t.Fatalf("vessel type: %d", r.StatusCode)
	}
	has("setup.vessel_type", "major", "staff", "Boss Admin created the vessel type Workboat")
	var schema struct {
		Fields []map[string]any `json:"fields"`
	}
	decode(t, admin.get("/api/v1/admin/profile-fields"), &schema)
	if r := admin.put("/api/v1/admin/profile-fields", obj("fields", schema.Fields)); r.StatusCode != 200 {
		t.Fatalf("profile fields: %d", r.StatusCode)
	}
	has("setup.profile_fields", "major", "staff", "Boss Admin changed the applicant information fields")

	// A platform super-admin with no membership here: their real name, no member id. At the
	// tenant host (a GL code) and from the platform console (the municipality's location).
	hash, err := auth.Hash("superadminpw12")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `WITH i AS (INSERT INTO identities (password_hash,display_name,is_platform_admin,status)
		VALUES ($1,'Olive Ops',true,'active') RETURNING id)
		INSERT INTO identity_emails (identity_id,email,is_primary,verified_at) SELECT id,'ops@harbor.app',true,now() FROM i`, hash); err != nil {
		t.Fatal(err)
	}
	sa := e.anon(t, ptown)
	if r := sa.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("super-admin login: %d", r.StatusCode)
	}
	if it := newest("person.signed_in"); it.ActorName != "Olive Ops" || it.ActorUserID != nil || it.ActorKind != "staff" {
		t.Fatalf("a super-admin's sign-in in a town has staff kind, their name, and no member id: %+v", it)
	}
	// Standing Superuser access (#421): town admin routes succeed without a users row.
	if r := sa.get("/api/v1/admin/gl-codes"); r.StatusCode != 200 {
		t.Fatalf("a super user reads the GL codes: %d", r.StatusCode)
	}
	apex := e.anon(t, "")
	if r := apex.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("apex login: %d", r.StatusCode)
	}
	if r := apex.put("/api/v1/admin/tenants/"+e.tenantID.String()+"/location", obj("centerLat", 42.05, "centerLng", -70.18, "zoom", 13)); r.StatusCode != 204 {
		t.Fatalf("set location: %d", r.StatusCode)
	}
	if it := has("setup.municipality", "major", "staff", "Olive Ops moved the start view of the harbor map"); it.ActorUserID != nil {
		t.Fatalf("municipality row: %+v", it)
	}
	const ptownPoly = `ST_Multi(ST_GeomFromText('POLYGON((-70.2 42.0,-70.1 42.0,-70.1 42.1,-70.2 42.1,-70.2 42.0))', 4326))`
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO towns (geoid, name, state, census_kind, suggested_slug, coastal, geom, display_geom)
		VALUES ('2500155500', 'Provincetown', 'MA', 'town', 'provincetown-ma', true, `+ptownPoly+`, `+ptownPoly+`)
		ON CONFLICT (geoid) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE tenants SET town_geoid = '2500155500' WHERE id = $1`, e.tenantID); err != nil {
		t.Fatal(err)
	}
	if r := apex.post("/api/v1/admin/authorities/ptown/research-again", nil); r.StatusCode != 200 {
		t.Fatalf("research again: %d", r.StatusCode)
	}
	if it := has("authority.research_requested", "major", "staff", "Olive Ops queued the Authority for research"); it.ActorUserID != nil {
		t.Fatalf("research requested row: %+v", it)
	}
	var addedFact struct {
		ID string `json:"id"`
	}
	decode(t, apex.post("/api/v1/admin/authorities/ptown/research/facts", obj(
		"fieldKey", "office.hours",
		"value", "8am-4pm",
		"sourceUrl", "https://www.provincetown-ma.gov/harbor",
	)), &addedFact)
	if it := has("authority.fact_approved", "major", "staff", "Olive Ops added Office hours on the town sheet"); it.ActorUserID != nil {
		t.Fatalf("fact approved row: %+v", it)
	}
	if r := apex.patch("/api/v1/admin/authorities/ptown/research/facts/"+addedFact.ID, obj("value", "8am-4:30pm")); r.StatusCode != 200 {
		t.Fatalf("edit fact: %d", r.StatusCode)
	}
	if it := has("authority.fact_edited", "major", "staff", "Olive Ops edited Office hours on the town sheet"); it.ActorUserID != nil {
		t.Fatalf("fact edited row: %+v", it)
	}
	if r := apex.post("/api/v1/admin/authorities/ptown/research/facts/"+addedFact.ID+"/decision", obj("decision", "reject")); r.StatusCode != 200 {
		t.Fatalf("remove fact: %d", r.StatusCode)
	}
	if it := has("authority.fact_removed", "major", "staff", "Olive Ops removed Office hours from the town sheet"); it.ActorUserID != nil {
		t.Fatalf("fact removed row: %+v", it)
	}
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO authority_fields (key, label, group_key, value_type, state)
		VALUES ('office.test_feed_field', 'Feed test field', 'office', 'text', 'proposed')
	`); err != nil {
		t.Fatal(err)
	}
	if r := apex.post("/api/v1/admin/authorities/ptown/research/fields/office.test_feed_field/decision", obj("decision", "approve")); r.StatusCode != 200 {
		t.Fatalf("approve field: %d", r.StatusCode)
	}
	if it := has("authority.field_reviewed", "major", "staff", "Olive Ops approved proposed field Feed test field"); it.ActorUserID != nil {
		t.Fatalf("field reviewed row: %+v", it)
	}
	if r := uploadTo(apex, "/api/v1/admin/authorities/ptown/logo", "image/png", "logo.png", makeValidTestPNG(16, 16), nil); r.StatusCode != 200 {
		t.Fatalf("upload authority logo: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	if it := has("authority.logo_updated", "major", "staff", "Olive Ops uploaded the Authority logo"); it.ActorUserID != nil {
		t.Fatalf("logo updated row: %+v", it)
	}
	if r := apex.del("/api/v1/admin/authorities/ptown/logo"); r.StatusCode != 200 {
		t.Fatalf("delete authority logo: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	if it := has("authority.logo_removed", "major", "staff", "Olive Ops removed the Authority logo"); it.ActorUserID != nil {
		t.Fatalf("logo removed row: %+v", it)
	}

	// ===== Monitoring access to personal information (201 CMR 17.04(4), #10) =====
	// A harbormaster opens a resident's document: one row. The owner opens it: no row.
	up = uploadDoc(res, "application/pdf", "license.pdf", []byte("%PDF-1.4 license"), nil)
	if up.StatusCode != 200 {
		t.Fatalf("upload license: %d", up.StatusCode)
	}
	var license struct {
		ID string `json:"id"`
	}
	decode(t, up, &license)
	if _, err := e.superPool.Exec(ctx, `INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_number, status, field_values)
		VALUES ($1, $2, $3, 'DOC-WALK-1', 'active', jsonb_build_object('license', $4::text))`, e.tenantID, pt.ID, jane, license.ID); err != nil {
		t.Fatalf("reference the license: %v", err)
	}
	if r := admin.get("/api/v1/admin/documents/" + license.ID); r.StatusCode != 200 {
		t.Fatalf("admin opens the license: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	opened := newest("document.downloaded")
	check("staff opened a document", opened, "major", "staff", "Boss Admin", boss, "Jane Doe", "/admin/users/"+jane,
		"Boss Admin opened Jane Doe's document license.pdf")
	if opened.Category != "vessels" || opened.Detail["documentId"] != license.ID {
		t.Fatalf("document.downloaded row: %+v", opened)
	}
	if r := res.get("/api/v1/documents/" + license.ID); r.StatusCode != 200 {
		t.Fatalf("owner opens the license: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	if n := count("document.downloaded"); n != 1 {
		t.Fatalf("the owner's own download was recorded: %d rows", n)
	}

	// Five wrong passwords lock the account: one row, and the same 401 as the others. An
	// attempt during the lock adds no row.
	locked := e.anon(t, ptown)
	if r := locked.post("/api/v1/auth/register", obj("email", "locked@x.test", "password", "rightpassword12", "displayName", "Lou Locked")); r.StatusCode != 200 {
		t.Fatalf("register: %d", r.StatusCode)
	}
	e.giveRecord(t, "locked@x.test")
	lockedID := userID("locked@x.test")
	for attempt := 1; attempt <= 6; attempt++ {
		r := e.anon(t, ptown).post("/api/v1/auth/login", obj("email", "locked@x.test", "password", "wrong"))
		r.Body.Close()
		if r.StatusCode != 401 {
			t.Fatalf("wrong password %d: %d", attempt, r.StatusCode)
		}
	}
	check("lock", newest("person.locked_out"), "major", "system", "System", "", "Lou Locked", "/admin/users/"+lockedID,
		"Lou Locked's account was locked for 15 minutes after 5 wrong passwords")
	if n := count("person.locked_out"); n != 1 {
		t.Fatalf("lock rows: %d, want 1", n)
	}

	// Self-service account merge writes person.accounts_merged to each active surviving town.
	janeAlt := e.anon(t, ptown)
	if r := janeAlt.post("/api/v1/auth/register", obj("email", "jane.alt@x.test", "password", "janealtpass12", "displayName", "Jane Doe")); r.StatusCode != 200 {
		t.Fatalf("register jane alt: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	var mergeStart struct {
		ChallengeToken string `json:"challengeToken"`
	}
	decode(t, res.post("/api/v1/auth/merge/start", obj("identifier", "jane.alt@x.test")), &mergeStart)
	if _, err := e.superPool.Exec(ctx, `UPDATE identity_merge_challenges SET code_hash = $1 WHERE challenge_token_hash = $2`,
		auth.HashToken("123456"), auth.HashToken(mergeStart.ChallengeToken)); err != nil {
		t.Fatal(err)
	}
	var mergeVerify struct {
		MergeToken string `json:"mergeToken"`
	}
	decode(t, res.post("/api/v1/auth/merge/verify", obj("challengeToken", mergeStart.ChallengeToken, "code", "123456")), &mergeVerify)
	if r := res.post("/api/v1/auth/merge/execute", obj("mergeToken", mergeVerify.MergeToken)); r.StatusCode != 200 {
		t.Fatalf("execute merge: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	check("accounts merged", newest("person.accounts_merged"), "major", "resident", "Jane Doe", jane, "Jane Doe",
		"/admin/users/"+jane, "Jane Doe merged another account into theirs")

	// ===== Harbor logbook, incidents, custody, reports & cross-municipality shares (#63) =====
	var logEntryA, logEntryB struct {
		ID          string `json:"id"`
		Attachments []struct {
			ID string `json:"id"`
		} `json:"attachments"`
	}
	decode(t, admin.post("/api/v1/admin/log-entries", obj("entryType", "patrol", "note", "Walk-through channel patrol.")), &logEntryA)
	check("log entry created", newest("log_entry.created"), "major", "staff", "Boss Admin", boss, "", "/console/activity",
		"Boss Admin logged a harbor patrol: Walk-through channel patrol.")

	upEv := uploadTo(admin, "/api/v1/admin/log-entries/"+logEntryA.ID+"/evidence", "image/png", "buoy.png", makeValidTestPNG(16, 16), map[string]string{
		"caption": "Tilted channel marker",
	})
	if upEv.StatusCode != 201 {
		t.Fatalf("upload log entry evidence: %d", upEv.StatusCode)
	}
	upEv.Body.Close()
	if r := admin.patch("/api/v1/admin/log-entries/"+logEntryA.ID, obj("locationText", "Channel Marker 4")); r.StatusCode != 200 {
		t.Fatalf("update log entry: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}

	if r := admin.post("/api/v1/admin/log-entries/"+logEntryA.ID+"/correct", obj("entryType", "patrol", "note", "Correction: Channel Marker 6.")); r.StatusCode != 201 {
		t.Fatalf("correct log entry: %d", r.StatusCode)
	} else {
		decode(t, r, &logEntryB)
	}
	check("log entry corrected", newest("log_entry.created"), "major", "staff", "Boss Admin", boss, "", "/console/activity",
		"Boss Admin logged a harbor patrol: Correction: Channel Marker 6.")
	if n := count("log_entry.created"); n != 1 {
		t.Fatalf("a file, an edit and a correction must keep one row: %d", n)
	}

	var incWalk struct {
		ID             string `json:"id"`
		IncidentNumber string `json:"incidentNumber"`
		Reports        []struct {
			ID string `json:"id"`
		} `json:"reports"`
	}
	decode(t, admin.post("/api/v1/admin/incidents", obj(
		"title", "Marker off station",
		"incidentType", "navigation",
		"narrative", "Secured marker buoy.",
	)), &incWalk)
	if it := newest("incident.created"); it.Category != "incidents" {
		t.Fatalf("incident.created: %+v", it)
	}
	if r := admin.post("/api/v1/admin/incidents/"+incWalk.ID+"/entries", obj("logEntryIds", []string{logEntryB.ID})); r.StatusCode != 200 {
		t.Fatalf("link entry: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	if it := newest("incident.entry_linked"); it.Category != "incidents" {
		t.Fatalf("incident.entry_linked: %+v", it)
	}
	if r := admin.del("/api/v1/admin/incidents/" + incWalk.ID + "/entries/" + logEntryB.ID); r.StatusCode != 200 {
		t.Fatalf("unlink entry: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	if it := newest("incident.entry_unlinked"); it.Category != "incidents" {
		t.Fatalf("incident.entry_unlinked: %+v", it)
	}

	var incAtt struct {
		ID string `json:"id"`
	}
	upIncEv := uploadTo(admin, "/api/v1/admin/incidents/"+incWalk.ID+"/evidence", "application/pdf", "diagram.pdf", []byte("%PDF-1.4 diagram"), nil)
	if upIncEv.StatusCode != 201 {
		t.Fatalf("upload incident evidence: %d", upIncEv.StatusCode)
	}
	decode(t, upIncEv, &incAtt)
	if it := newest("incident.evidence_added"); it.Category != "incidents" {
		t.Fatalf("incident.evidence_added: %+v", it)
	}
	if r := admin.post("/api/v1/admin/incidents/"+incWalk.ID+"/custody", obj(
		"attachmentId", incAtt.ID,
		"itemLabel", "Buoy shackle",
		"fromCustodian", "Boss Admin",
		"toCustodian", "Locker 1",
	)); r.StatusCode != 201 {
		t.Fatalf("custody transfer: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	if it := newest("incident.custody_recorded"); it.Category != "incidents" {
		t.Fatalf("incident.custody_recorded: %+v", it)
	}
	if r := admin.patch("/api/v1/admin/incidents/"+incWalk.ID, obj("selectedAttachmentIds", []string{incAtt.ID}, "weatherText", "Clear 10 kt")); r.StatusCode != 200 {
		t.Fatalf("update incident: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	if it := newest("incident.updated"); it.Category != "incidents" {
		t.Fatalf("incident.updated: %+v", it)
	}
	if r := admin.post("/api/v1/admin/incidents/"+incWalk.ID+"/reports", obj()); r.StatusCode != 201 {
		t.Fatalf("file incident report: %d", r.StatusCode)
	} else {
		decode(t, r, &incWalk)
	}
	if it := newest("incident.report_filed"); it.Category != "incidents" {
		t.Fatalf("incident.report_filed: %+v", it)
	}

	wfID, wfAdmin := createIncidentTestAdmin(t, e, "wellfleet", "Wellfleet", "chief-walk@wellfleet.test", "Chief Brady")
	var walkShare struct {
		ID string `json:"id"`
	}
	decode(t, admin.post("/api/v1/admin/incidents/"+incWalk.ID+"/reports/"+incWalk.Reports[0].ID+"/shares", obj(
		"recipientTenantId", wfID.String(),
		"selectedAttachmentIds", []string{incAtt.ID},
	)), &walkShare)
	if it := newest("incident.share_approved"); it.Category != "incidents" {
		t.Fatalf("incident.share_approved: %+v", it)
	}
	if r := admin.post("/api/v1/admin/incidents/"+incWalk.ID+"/shares/"+walkShare.ID+"/revoke", obj("reason", "Complete")); r.StatusCode != 200 {
		t.Fatalf("revoke walk share: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	if it := newest("incident.share_revoked"); it.Category != "incidents" {
		t.Fatalf("incident.share_revoked: %+v", it)
	}

	// Wellfleet files and shares one evidence item back to Provincetown so ptown records incident.shared_evidence_downloaded.
	var wfInc struct {
		ID      string `json:"id"`
		Reports []struct {
			ID string `json:"id"`
		} `json:"reports"`
	}
	decode(t, wfAdmin.post("/api/v1/admin/incidents", obj(
		"title", "Mutual aid drift check",
		"incidentType", "navigation",
		"narrative", "Checked drift track south of shoal.",
	)), &wfInc)
	var wfAtt struct {
		ID string `json:"id"`
	}
	upWF := uploadTo(wfAdmin, "/api/v1/admin/incidents/"+wfInc.ID+"/evidence", "image/png", "track.png", makeValidTestPNG(16, 16), nil)
	if upWF.StatusCode != 201 {
		t.Fatalf("wf upload evidence: %d", upWF.StatusCode)
	}
	decode(t, upWF, &wfAtt)
	if r := wfAdmin.patch("/api/v1/admin/incidents/"+wfInc.ID, obj("selectedAttachmentIds", []string{wfAtt.ID})); r.StatusCode != 200 {
		t.Fatalf("wf select attachment: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	if r := wfAdmin.post("/api/v1/admin/incidents/"+wfInc.ID+"/reports", obj()); r.StatusCode != 201 {
		t.Fatalf("wf file report: %d", r.StatusCode)
	} else {
		decode(t, r, &wfInc)
	}
	var wfShare struct {
		ID string `json:"id"`
	}
	decode(t, wfAdmin.post("/api/v1/admin/incidents/"+wfInc.ID+"/reports/"+wfInc.Reports[0].ID+"/shares", obj(
		"recipientTenantId", e.tenantID.String(),
		"selectedAttachmentIds", []string{wfAtt.ID},
	)), &wfShare)
	if r := admin.get("/api/v1/admin/incidents/shared/" + wfShare.ID + "/evidence/" + wfAtt.ID + "/file"); r.StatusCode != 200 {
		t.Fatalf("ptown download shared evidence: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	if it := newest("incident.shared_evidence_downloaded"); it.Category != "incidents" {
		t.Fatalf("incident.shared_evidence_downloaded: %+v", it)
	}

	// Typed evidence actions (#229): add, check, update, replace -> evidence.added/checked/updated/replaced.
	var evDoc struct {
		ID string `json:"id"`
	}
	rEvUp := uploadTo(admin, "/api/v1/documents", "application/pdf", "walk-residency.pdf", []byte("%PDF-1.4 residency"), nil)
	if rEvUp.StatusCode != 200 {
		t.Fatalf("upload walk evidence doc: %d", rEvUp.StatusCode)
	}
	decode(t, rEvUp, &evDoc)
	var evWalk struct {
		ID string `json:"id"`
	}
	rEvAdd := admin.post("/api/v1/admin/evidence", obj(
		"evidenceKind", "residency",
		"subjectKind", "person",
		"subjectId", boss,
		"documentId", evDoc.ID,
		"issuer", "Town Clerk",
		"markChecked", false,
	))
	if rEvAdd.StatusCode != 201 {
		t.Fatalf("create walk evidence: %d", rEvAdd.StatusCode)
	}
	decode(t, rEvAdd, &evWalk)
	if it := newest("evidence.added"); it.Category != "vessels" || it.Prominence != "major" {
		t.Fatalf("evidence.added: %+v", it)
	}
	if r := admin.post("/api/v1/admin/evidence/"+evWalk.ID+"/check", nil); r.StatusCode != 200 {
		t.Fatalf("check walk evidence: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	if it := newest("evidence.checked"); it.Category != "vessels" || it.Prominence != "major" {
		t.Fatalf("evidence.checked: %+v", it)
	}
	if r := admin.patch("/api/v1/admin/evidence/"+evWalk.ID, obj("notes", "Confirmed tax bill")); r.StatusCode != 200 {
		t.Fatalf("update walk evidence: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	if it := newest("evidence.updated"); it.Category != "vessels" || it.Prominence != "major" {
		t.Fatalf("evidence.updated: %+v", it)
	}
	if r := admin.post("/api/v1/admin/evidence/"+evWalk.ID+"/replace", obj(
		"documentId", evDoc.ID,
		"issuer", "Town Clerk Renewed",
		"markChecked", true,
	)); r.StatusCode != 201 {
		t.Fatalf("replace walk evidence: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	if it := newest("evidence.replaced"); it.Category != "vessels" || it.Prominence != "major" {
		t.Fatalf("evidence.replaced: %+v", it)
	}

	// ===== Coverage: every catalog kind is written by an activity e2e test, or listed. =====
	var seen []string
	rows, err := e.superPool.Query(ctx, `SELECT DISTINCT kind FROM activity_feed WHERE tenant_id=$1`, e.tenantID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			t.Fatal(err)
		}
		got[k] = true
		seen = append(seen, k)
	}
	rows.Close()
	var missing []string
	for k := range feed.Kinds {
		_, listed := notCovered[k]
		switch {
		case got[k] && listed:
			t.Errorf("%s is written now: remove it from notCovered", k)
		case !got[k] && !listed:
			missing = append(missing, k)
		}
	}
	for k := range notCovered {
		if _, ok := feed.Kinds[k]; !ok {
			t.Errorf("notCovered lists %s, which is not in the catalog", k)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		sort.Strings(seen)
		t.Fatalf("catalog kinds that no activity e2e test writes (add a step, or list them in notCovered with a reason): %v\nseen: %v", missing, seen)
	}
}
