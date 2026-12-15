package api_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

// A signed-in person with no record in a town is answered as a person who has nothing there:
// an empty list, a zero balance, or the 404/403 that a non-owner gets. 401 means no session.
// A read or an item call never creates a record (account model, issue #263, task 2).

type noRecordRow struct {
	name   string
	method string
	path   string
	body   any
	want   int
}

func noRecordRows() []noRecordRow {
	id := uuid.NewString()
	inv := uuid.NewString()
	return []noRecordRow{
		{"listMyApplications", "GET", "/api/v1/applications/mine", nil, 200},
		{"listMyPermits", "GET", "/api/v1/permits/mine", nil, 200},
		{"listMyInvoices", "GET", "/api/v1/invoices/mine", nil, 200},
		{"getMyCharges", "GET", "/api/v1/charges/mine", nil, 200},
		{"getMyAccount", "GET", "/api/v1/me/account", nil, 200},
		{"getMyPermit", "GET", "/api/v1/permits/" + id, nil, 404},
		{"getPermitView", "GET", "/api/v1/permits/view/" + id, nil, 404},
		{"renewPermit", "POST", "/api/v1/permits/" + id + "/renew", nil, 404},
		{"markApplicationRead", "POST", "/api/v1/applications/" + id + "/read", nil, 404},
		{"listApplicationMessages", "GET", "/api/v1/applications/" + id + "/messages", nil, 404},
		{"postApplicantMessage", "POST", "/api/v1/applications/" + id + "/messages", obj("body", "hello"), 404},
		{"withdrawApplication", "POST", "/api/v1/applications/" + id + "/withdraw", nil, 403},
		{"acceptProposal", "POST", "/api/v1/applications/" + id + "/accept", nil, 403},
		{"declineProposal", "POST", "/api/v1/applications/" + id + "/decline", nil, 403},
		{"acceptOffer", "POST", "/api/v1/applications/" + id + "/accept-offer", nil, 403},
		{"declineOffer", "POST", "/api/v1/applications/" + id + "/decline-offer", obj("stay", true), 403},
		{"startInvoiceCheckout", "POST", "/api/v1/invoices/" + inv + "/checkout", obj(), 404},
		{"getInvoicePaymentOptions", "GET", "/api/v1/invoices/" + inv + "/payment-options", nil, 404},
		{"getCheckoutStatus", "GET", "/api/v1/checkout/status?session=cs_test_none", nil, 404},
		{"cancelCheckout", "POST", "/api/v1/checkout/cancel", obj("invoiceId", inv), 404},
	}
}

func (c *client) call(r noRecordRow) *http.Response {
	if r.method == "GET" {
		return c.get(r.path)
	}
	return c.post(r.path, r.body)
}

// seedPersonNoRecord inserts an identity with a password and NO users row.
func seedPersonNoRecord(t *testing.T, e *mapEnv, email string) {
	t.Helper()
	hash, err := auth.Hash("personpassword12")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(context.Background(),
		`WITH i AS (INSERT INTO identities (password_hash,display_name,is_platform_admin,status)
		 VALUES ($2,'Some Person',false,'active') RETURNING id)
		 INSERT INTO identity_emails (identity_id,email,is_primary,verified_at) SELECT id,$1,true,now() FROM i`, email, hash); err != nil {
		t.Fatal(err)
	}
}

func (e *mapEnv) recordCount(t *testing.T, email string) int {
	t.Helper()
	var n int
	if err := e.superPool.QueryRow(context.Background(),
		`SELECT count(*) FROM users u JOIN identity_emails ie ON ie.identity_id=u.identity_id WHERE ie.email=$1`, email).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func loginAt(t *testing.T, e *mapEnv, town, email string) *client {
	t.Helper()
	c := e.client(t, town)
	c.ensureCSRF()
	if r := c.post("/api/v1/auth/login", obj("email", email, "password", "personpassword12")); r.StatusCode != 200 {
		t.Fatalf("login %s: %d", email, r.StatusCode)
	}
	return c
}

func seedGeneralType(t *testing.T, e *mapEnv) string {
	t.Helper()
	var typeID string
	if err := e.superPool.QueryRow(context.Background(),
		`WITH g AS (
		   INSERT INTO gl_codes (tenant_id, code) VALUES ($1,'5000')
		   ON CONFLICT (tenant_id, code) WHERE removed_at IS NULL DO UPDATE SET code = EXCLUDED.code RETURNING id
		 )
		 INSERT INTO permit_types (tenant_id,name,slug,description,price_cents,gl_code_id,active,billing_period,spatial_mode)
		 SELECT $1,'General permit','general','',0,g.id,'t','annual','none' FROM g RETURNING id`, e.tenantID).Scan(&typeID); err != nil {
		t.Fatal(err)
	}
	return typeID
}

func applyBody(typeID string) map[string]any {
	addr := obj("street", "1 Commercial St", "city", "Provincetown", "state", "MA", "zip", "02657")
	return obj("permitTypeId", typeID, "fieldValues", obj(),
		"profile", obj("full_name", "Some Person", "mailing_address", addr))
}

func TestSignedInWithoutRecord(t *testing.T) {
	e := setupMapAPI(t)
	typeID := seedGeneralType(t, e)

	// Someone else has data in the town, so an empty answer is not an empty town.
	seedPersonNoRecord(t, e, "other@x.test")
	other := loginAt(t, e, "ptown", "other@x.test")
	if r := other.post("/api/v1/applications", applyBody(typeID)); r.StatusCode != 200 {
		t.Fatalf("other apply: %d", r.StatusCode)
	}

	seedPersonNoRecord(t, e, "nobody@x.test")
	c := loginAt(t, e, "ptown", "nobody@x.test")

	for _, row := range noRecordRows() {
		t.Run(row.name, func(t *testing.T) {
			r := c.call(row)
			if r.StatusCode != row.want {
				t.Fatalf("%s %s: got %d, want %d", row.method, row.path, r.StatusCode, row.want)
			}
			if n := e.recordCount(t, "nobody@x.test"); n != 0 {
				t.Fatalf("the call created %d record(s)", n)
			}
		})
	}

	var apps []map[string]any
	decode(t, c.get("/api/v1/applications/mine"), &apps)
	if apps == nil || len(apps) != 0 {
		t.Fatalf("applications/mine: want an empty list, got %v", apps)
	}
	var acct struct {
		DueCents         int  `json:"dueCents"`
		OpenInvoiceCount int  `json:"openInvoiceCount"`
		AccountAllowed   bool `json:"accountAllowed"`
	}
	decode(t, c.get("/api/v1/me/account"), &acct)
	if acct.DueCents != 0 || acct.OpenInvoiceCount != 0 || acct.AccountAllowed {
		t.Fatalf("me/account: want the zero account, got %+v", acct)
	}

	// An action that needs a record creates it: apply makes exactly one, and the list shows it.
	if r := c.post("/api/v1/applications", applyBody(typeID)); r.StatusCode != 200 {
		t.Fatalf("apply: %d", r.StatusCode)
	}
	if n := e.recordCount(t, "nobody@x.test"); n != 1 {
		t.Fatalf("after apply: want 1 record, got %d", n)
	}
	decode(t, c.get("/api/v1/applications/mine"), &apps)
	if len(apps) != 1 {
		t.Fatalf("after apply: want 1 application, got %d", len(apps))
	}
}

func TestPersonWithRecordStillGetsData(t *testing.T) {
	e := setupMapAPI(t)
	typeID := seedGeneralType(t, e)
	seedPersonNoRecord(t, e, "has@x.test")
	c := loginAt(t, e, "ptown", "has@x.test")
	if r := c.post("/api/v1/applications", applyBody(typeID)); r.StatusCode != 200 {
		t.Fatalf("apply: %d", r.StatusCode)
	}
	var apps []map[string]any
	decode(t, c.get("/api/v1/applications/mine"), &apps)
	if len(apps) != 1 {
		t.Fatalf("want 1 application, got %d", len(apps))
	}
	for _, row := range noRecordRows() {
		if r := c.call(row); r.StatusCode == 401 {
			t.Fatalf("%s: a person with a record got 401", row.name)
		}
	}
}

func TestDeactivatedRecordReadsEmptyAndApplyRefused(t *testing.T) {
	e := setupMapAPI(t)
	typeID := seedGeneralType(t, e)
	seedPersonNoRecord(t, e, "gone@x.test")
	c := loginAt(t, e, "ptown", "gone@x.test")
	if _, err := e.superPool.Exec(context.Background(),
		`INSERT INTO users (tenant_id,identity_id,email,role,status)
		 SELECT $1,ie.identity_id,ie.email,'user','deactivated' FROM identity_emails ie WHERE ie.email='gone@x.test'`, e.tenantID); err != nil {
		t.Fatal(err)
	}
	var apps []map[string]any
	decode(t, c.get("/api/v1/applications/mine"), &apps)
	if apps == nil || len(apps) != 0 {
		t.Fatalf("want an empty list, got %v", apps)
	}
	if r := c.get("/api/v1/me/account"); r.StatusCode != 200 {
		t.Fatalf("me/account: %d", r.StatusCode)
	}
	if r := c.post("/api/v1/applications", applyBody(typeID)); r.StatusCode != 409 {
		t.Fatalf("apply: got %d, want 409", r.StatusCode)
	}
	if n := e.recordCount(t, "gone@x.test"); n != 1 {
		t.Fatalf("want the one deactivated record, got %d", n)
	}
}

func TestNoSessionStill401(t *testing.T) {
	e := setupMapAPI(t)
	c := e.anon(t, "ptown")
	for _, row := range noRecordRows() {
		t.Run(row.name, func(t *testing.T) {
			if r := c.call(row); r.StatusCode != 401 {
				t.Fatalf("%s %s: got %d, want 401", row.method, row.path, r.StatusCode)
			}
		})
	}
}
