package api_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/finance"
)

// Option A auditing (#421): a superuser administering any town writes no row to users; every
// audit, feed, message, application, billing, payment, refund, and sale record captures their
// global identity_id and resolves their display name without a local membership.
func TestSuperUserOptionAAuditingE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	const ptown = "ptown"

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	var pt struct {
		ID string `json:"id"`
	}
	decode(t, admin.post("/api/v1/admin/permit-types", obj(
		"name", "Kayak rack", "priceCents", 4000, "glCodeId", glCodeID(t, admin, "7400-KAYAK"),
		"active", true, "billingPeriod", "annual", "spatialMode", "none", "requiresVessel", true, "fields", []any{},
	)), &pt)
	var ice struct {
		ID string `json:"id"`
	}
	decode(t, admin.post("/api/v1/admin/products", obj(
		"name", "Ice", "unit", "bag", "priceCents", 500, "glCodeId", glCodeID(t, admin, "4500-ICE"),
	)), &ice)

	var tempGL struct {
		ID string `json:"id"`
	}
	decodeStatus(t, admin.post("/api/v1/admin/gl-codes", obj("code", "9999-TEMP")), 200, &tempGL)

	// Resident registers, creates a vessel, and submits an application linking that vessel to ptown.
	jane := e.client(t, ptown)
	jane.ensureCSRF()
	if r := jane.post("/api/v1/auth/register", obj("email", "jane-optiona@x.test", "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("jane register: %d", r.StatusCode)
	}
	var types []struct{ Id string }
	decode(t, jane.get("/api/v1/vessel-types"), &types)
	if len(types) == 0 {
		t.Fatal("no vessel types seeded")
	}
	var vessel struct{ Id string }
	decodeStatus(t, jane.post("/api/v1/vessels", obj(
		"vesselTypeId", types[0].Id, "name", "Sea Duck", "lengthFt", 14, "commercial", false,
	)), 200, &vessel)

	prof := reqProfile()
	prof["full_name"] = "Jane Doe"
	var app struct{ Id string }
	decodeStatus(t, jane.post("/api/v1/applications", obj(
		"permitTypeId", pt.ID, "vesselId", vessel.Id, "fieldValues", obj(), "profile", prof,
	)), 200, &app)

	var janeID string
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM users WHERE email='jane-optiona@x.test'`).Scan(&janeID); err != nil {
		t.Fatal(err)
	}

	// Create a superuser with zero local users rows.
	hash, err := auth.Hash("superadminpw12")
	if err != nil {
		t.Fatal(err)
	}
	var saIdentityID uuid.UUID
	if err := e.superPool.QueryRow(ctx,
		`WITH i AS (INSERT INTO identities (password_hash,display_name,is_platform_admin,status)
		 VALUES ($1,'Olive Ops',true,'active') RETURNING id),
		 e AS (INSERT INTO identity_emails (identity_id,email,is_primary,verified_at) SELECT id,'ops-optiona@harbor.app',true,now() FROM i)
		 SELECT id FROM i`, hash,
	).Scan(&saIdentityID); err != nil {
		t.Fatal(err)
	}

	sa := e.client(t, ptown)
	sa.ensureCSRF()
	if r := sa.post("/api/v1/auth/login", obj("email", "ops-optiona@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("superuser login: %d", r.StatusCode)
	}

	// 1. Application read, message, grant + readback of resolved staff names.
	if r := sa.post("/api/v1/admin/applications/"+app.Id+"/read", nil); r.StatusCode != 204 {
		t.Fatalf("read app: %d", r.StatusCode)
	}
	if r := sa.post("/api/v1/admin/applications/"+app.Id+"/messages", obj("body", "Bring your sticker.")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("app message: %d", r.StatusCode)
	}
	if r := sa.post("/api/v1/admin/applications/"+app.Id+"/grant", obj("permitNumber", "OA-1")); r.StatusCode != 204 {
		t.Fatalf("grant app: %d", r.StatusCode)
	}

	var appDetail struct {
		Events []struct {
			ToStatus  string `json:"toStatus"`
			ActorName string `json:"actorName"`
		} `json:"events"`
		Messages []struct {
			Body       string `json:"body"`
			AuthorName string `json:"authorName"`
		} `json:"messages"`
	}
	decode(t, sa.get("/api/v1/admin/applications/"+app.Id), &appDetail)
	sawGrantEvent := false
	for _, ev := range appDetail.Events {
		if ev.ToStatus == "granted" && ev.ActorName == "Olive Ops" {
			sawGrantEvent = true
		}
	}
	if !sawGrantEvent {
		t.Fatalf("expected granted event by Olive Ops, got %+v", appDetail.Events)
	}
	sawAppMsg := false
	for _, m := range appDetail.Messages {
		if m.Body == "Bring your sticker." && m.AuthorName == "Olive Ops" {
			sawAppMsg = true
		}
	}
	if !sawAppMsg {
		t.Fatalf("expected application message by Olive Ops, got %+v", appDetail.Messages)
	}

	// 2. Manual invoice, check payment, refund.
	var inv struct {
		ID string `json:"id"`
	}
	decode(t, sa.post("/api/v1/admin/invoices", obj(
		"holderUserId", janeID, "memo", "Custom fee", "sendEmail", false,
		"lines", []any{obj("description", "Workboat fee", "amountCents", 2500, "glCodeId", glCodeID(t, sa, "7400-KAYAK"))},
	)), &inv)
	if inv.ID == "" {
		t.Fatal("manual invoice missing id")
	}
	if r := sa.post("/api/v1/admin/invoices/"+inv.ID+"/record-payment", obj("method", "check", "reference", "CHK-9")); r.StatusCode != 204 {
		t.Fatalf("record payment: %d", r.StatusCode)
	}
	var paymentID string
	if err := e.superPool.QueryRow(ctx, `SELECT payment_id::text FROM charges WHERE invoice_id=$1`, inv.ID).Scan(&paymentID); err != nil {
		t.Fatal(err)
	}
	if r := sa.post("/api/v1/admin/payments/"+paymentID+"/refund", obj("cancelPermit", false)); r.StatusCode != 200 && r.StatusCode != 204 {
		t.Fatalf("refund offline payment: %d", r.StatusCode)
	}

	// 2b. Online Stripe payment on the granted permit's invoice, refunded by superuser -> writes payment_refunds.requested_by_identity_id.
	if r := sa.post("/api/v1/admin/finance/connect", obj("contactEmail", "finance@provincetown.example.gov")); r.StatusCode != 200 {
		t.Fatalf("connect stripe: %d", r.StatusCode)
	}
	var acctID string
	if err := e.superPool.QueryRow(ctx, `SELECT stripe_account_id FROM tenant_stripe_accounts WHERE tenant_id=$1`, e.tenantID).Scan(&acctID); err != nil {
		t.Fatal(err)
	}
	e.fakeStripe.SetFlags(acctID, true, true)
	if err := e.finance.RefreshAccount(ctx, acctID, finance.AccountLookupOptions{}); err != nil {
		t.Fatal(err)
	}
	var permitInvID string
	if err := e.superPool.QueryRow(ctx, `SELECT invoice_id::text FROM charges WHERE holder_user_id=$1 AND invoice_id IS NOT NULL AND invoice_id <> $2 LIMIT 1`, janeID, inv.ID).Scan(&permitInvID); err != nil {
		t.Fatal(err)
	}
	var start struct {
		SessionId string `json:"sessionId"`
	}
	decodeStatus(t, jane.post("/api/v1/invoices/"+permitInvID+"/checkout", nil), 200, &start)
	evt := fmt.Appendf(nil,
		`{"id":"evt_oa_%s","object":"event","type":"checkout.session.completed","account":%q,"data":{"object":{"id":%q,"payment_intent":"pi_oa_1","payment_status":"paid","amount_total":4000,"currency":"usd","metadata":{"invoiceId":%q}}}}`,
		start.SessionId, acctID, start.SessionId, permitInvID)
	if c := postWebhook(t, e, evt); c != http.StatusOK {
		t.Fatalf("checkout webhook: %d", c)
	}
	var stripePaymentID string
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM payments WHERE stripe_checkout_session_id=$1`, start.SessionId).Scan(&stripePaymentID); err != nil {
		t.Fatal(err)
	}
	if r := sa.post("/api/v1/admin/payments/"+stripePaymentID+"/refund", obj("cancelPermit", false)); r.StatusCode != 200 && r.StatusCode != 204 {
		t.Fatalf("refund stripe payment: %d", r.StatusCode)
	}

	// 3. Cash counter sale.
	if r := sa.post("/api/v1/admin/sales", obj(
		"customerUserId", janeID, "settlement", "paid", "method", "cash",
		"lines", []any{obj("productId", ice.ID, "quantity", 2)},
	)); r.StatusCode != 200 {
		t.Fatalf("counter sale: %d", r.StatusCode)
	}

	// 4. Broadcast, vessel message, GL code delete.
	if r := sa.post("/api/v1/admin/messages", obj(
		"subject", "Harbor notice", "body", "Check lines.",
		"channels", []string{"in_app"}, "audience", obj("everyone", true),
	)); r.StatusCode != 202 {
		t.Fatalf("broadcast: %d", r.StatusCode)
	}
	if r := sa.post("/api/v1/admin/vessels/"+vessel.Id+"/messages", obj("body", "Line looks loose.", "asksReply", false)); r.StatusCode != 201 {
		t.Fatalf("vessel message: %d", r.StatusCode)
	}
	if r := sa.del("/api/v1/admin/gl-codes/" + tempGL.ID); r.StatusCode != 204 {
		t.Fatalf("delete gl code: %d", r.StatusCode)
	}

	// Verify Option A database columns and zero local users rows.
	countOf := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := e.superPool.QueryRow(ctx, query, args...).Scan(&n); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return n
	}
	if n := countOf(`SELECT count(*) FROM users WHERE identity_id = $1`, saIdentityID); n != 0 {
		t.Fatalf("superuser must have 0 users rows, got %d", n)
	}
	checks := []struct {
		name  string
		query string
	}{
		{"permit_application_events.actor_identity_id", `SELECT count(*) FROM permit_application_events WHERE actor_user_id IS NULL AND actor_identity_id = $1`},
		{"application_messages.author_identity_id", `SELECT count(*) FROM application_messages WHERE author_user_id IS NULL AND author_identity_id = $1`},
		{"invoices.created_by_identity_id", `SELECT count(*) FROM invoices WHERE created_by_user_id IS NULL AND created_by_identity_id = $1`},
		{"payments.recorded_by_identity_id", `SELECT count(*) FROM payments WHERE recorded_by IS NULL AND recorded_by_identity_id = $1`},
		{"payments.refunded_by_identity_id", `SELECT count(*) FROM payments WHERE refunded_by IS NULL AND refunded_by_identity_id = $1`},
		{"payment_refunds.requested_by_identity_id", `SELECT count(*) FROM payment_refunds WHERE requested_by IS NULL AND requested_by_identity_id = $1`},
		{"sales.sold_by_identity_id", `SELECT count(*) FROM sales WHERE sold_by_user_id IS NULL AND sold_by_identity_id = $1`},
		{"charges.sold_by_identity_id", `SELECT count(*) FROM charges WHERE sold_by_user_id IS NULL AND sold_by_identity_id = $1`},
		{"charges.recorded_by_identity_id", `SELECT count(*) FROM charges WHERE recorded_by IS NULL AND recorded_by_identity_id = $1`},
		{"broadcasts.sender_identity_id", `SELECT count(*) FROM broadcasts WHERE sender_user_id IS NULL AND sender_identity_id = $1`},
		{"vessel_messages.author_identity_id", `SELECT count(*) FROM vessel_messages WHERE author_user_id IS NULL AND author_identity_id = $1`},
		{"admin_audit_log.actor_identity_id", `SELECT count(*) FROM admin_audit_log WHERE actor_user_id IS NULL AND actor_identity_id = $1`},
		{"activity_feed.actor_identity_id", `SELECT count(*) FROM activity_feed WHERE actor_user_id IS NULL AND actor_identity_id = $1 AND actor_kind = 'staff'`},
	}
	for _, c := range checks {
		if n := countOf(c.query, saIdentityID); n == 0 {
			t.Errorf("expected >= 1 row for %s", c.name)
		}
	}

	// Verify manual invoice activity_feed row was recorded as staff (Olive Ops), not system.
	var invKind, invName, invSummary string
	if err := e.superPool.QueryRow(ctx,
		`SELECT actor_kind, actor_name, summary FROM activity_feed WHERE kind='invoice.created' AND invoice_id=$1`,
		inv.ID,
	).Scan(&invKind, &invName, &invSummary); err != nil {
		t.Fatal(err)
	}
	if invKind != "staff" || invName != "Olive Ops" || !strings.Contains(invSummary, "Olive Ops") {
		t.Fatalf("manual invoice feed row = (%q, %q, %q), want staff Olive Ops", invKind, invName, invSummary)
	}
}
