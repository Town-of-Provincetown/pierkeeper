package api_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

func TestSelectedInvoicesPreviewAndSendE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	// Create two boaters with emails, one unselected boater, and one phone-only person without email.
	createUser := func(email, name string) string {
		t.Helper()
		c := e.client(t, ptown)
		c.ensureCSRF()
		if r := c.post("/api/v1/auth/register", obj("email", email, "password", "supersecret12", "displayName", name)); r.StatusCode != 200 && r.StatusCode != 201 {
			t.Fatalf("register %s: %d", email, r.StatusCode)
		}
		e.giveRecord(t, email)
		var uid string
		if err := e.superPool.QueryRow(t.Context(), `SELECT id::text FROM users WHERE email = $1`, email).Scan(&uid); err != nil {
			t.Fatalf("user id %s: %v", email, err)
		}
		return uid
	}
	aliceID := createUser("sel-alice@x.test", "Alice Selected")
	bobID := createUser("sel-bob@x.test", "Bob Selected")
	unselectedID := createUser("sel-other@x.test", "Other Unselected")

	var phoneOnly struct {
		Person struct {
			ID string `json:"id"`
		} `json:"person"`
	}
	decodeStatus(t, admin.post("/api/v1/admin/people", obj("displayName", "Pat Phone", "phone", "508-555-0177")), 200, &phoneOnly)
	phoneOnlyID := phoneOnly.Person.ID

	gl := glCodeID(t, admin, "6200-SEL")

	// Create a second municipality ("glou") with an admin, a person, a permit, and an open invoice for RLS/isolation tests.
	var foreignTenantID, foreignUserID, foreignPermitID, foreignInvID uuid.UUID
	var foreignAdminID uuid.UUID
	{
		ctx := t.Context()
		if err := e.superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('glou', 'Gloucester') RETURNING id`).Scan(&foreignTenantID); err != nil {
			t.Fatalf("foreign tenant: %v", err)
		}
		hash, err := auth.Hash("foreignpass12")
		if err != nil {
			t.Fatal(err)
		}
		var foreignIdent uuid.UUID
		if err := e.superPool.QueryRow(ctx,
			`WITH i AS (INSERT INTO identities (password_hash, display_name, status)
			 VALUES ($1, 'Glou Admin', 'active') RETURNING id),
			 e AS (INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'boss@glou.test', true, now() FROM i)
			 SELECT id FROM i`, hash).Scan(&foreignIdent); err != nil {
			t.Fatal(err)
		}
		if err := e.superPool.QueryRow(ctx,
			`INSERT INTO users (tenant_id, identity_id, email, role, status)
			 VALUES ($1, $2, 'boss@glou.test', 'admin', 'active') RETURNING id`, foreignTenantID, foreignIdent).Scan(&foreignAdminID); err != nil {
			t.Fatal(err)
		}
		var foreignHolderIdent uuid.UUID
		if err := e.superPool.QueryRow(ctx,
			`WITH i AS (INSERT INTO identities (display_name, status) VALUES ('Foreign Boater', 'active') RETURNING id), e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'foreign-boater@glou.test', true FROM i) SELECT id FROM i`).Scan(&foreignHolderIdent); err != nil {
			t.Fatal(err)
		}
		if err := e.superPool.QueryRow(ctx,
			`INSERT INTO users (tenant_id, identity_id, email, role, status)
			 VALUES ($1, $2, 'foreign-boater@glou.test', 'user', 'active') RETURNING id`, foreignTenantID, foreignHolderIdent).Scan(&foreignUserID); err != nil {
			t.Fatal(err)
		}
		var foreignGL, foreignPT uuid.UUID
		if err := e.superPool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code) VALUES ($1, '4000-GLOU') RETURNING id`, foreignTenantID).Scan(&foreignGL); err != nil {
			t.Fatal(err)
		}
		if err := e.superPool.QueryRow(ctx,
			`INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, active, billing_period, spatial_mode)
			 VALUES ($1, 'Glou Permit', 'glou-permit', 5000, $2, true, 'annual', 'none') RETURNING id`, foreignTenantID, foreignGL).Scan(&foreignPT); err != nil {
			t.Fatal(err)
		}
		if err := e.superPool.QueryRow(ctx,
			`INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_number, status)
			 VALUES ($1, $2, $3, 'GL-1', 'active') RETURNING id`, foreignTenantID, foreignPT, foreignUserID).Scan(&foreignPermitID); err != nil {
			t.Fatal(err)
		}
		if err := e.superPool.QueryRow(ctx,
			`INSERT INTO invoices (tenant_id, invoice_number, holder_user_id, status)
			 VALUES ($1, 1, $2, 'open') RETURNING id`, foreignTenantID, foreignUserID).Scan(&foreignInvID); err != nil {
			t.Fatal(err)
		}
		if _, err := e.superPool.Exec(ctx,
			`INSERT INTO charges (tenant_id, holder_user_id, kind, permit_id, invoice_id, description, amount_cents, gl_code, status)
			 VALUES ($1, $2, 'permit_fee', $3, $4, 'Foreign fee', 5000, '4000-GLOU', 'owed')`,
			foreignTenantID, foreignUserID, foreignPermitID, foreignInvID); err != nil {
			t.Fatal(err)
		}
	}

	type invDTO struct {
		ID            string  `json:"id"`
		Reference     string  `json:"reference"`
		Status        string  `json:"status"`
		LastEmailedAt *string `json:"lastEmailedAt"`
	}
	createManual := func(holderID string, cents int, send bool) invDTO {
		t.Helper()
		var out invDTO
		decodeStatus(t, admin.post("/api/v1/admin/invoices", obj(
			"holderUserId", holderID,
			"sendEmail", send,
			"lines", []any{obj("description", "Harbor fee", "amountCents", cents, "glCodeId", gl)},
		)), 200, &out)
		return out
	}

	// Seed invoices for Alice:
	// 1. Open unsent ($100)
	// 2. Open recently sent ($50)
	// 3. Paid ($30)
	// 4. Void ($40)
	aliceOpen1 := createManual(aliceID, 10000, false)
	aliceRecent := createManual(aliceID, 5000, true)
	alicePaid := createManual(aliceID, 3000, false)
	if r := admin.post("/api/v1/admin/invoices/"+alicePaid.ID+"/record-payment", obj("method", "check", "reference", "1001")); r.StatusCode != 204 {
		t.Fatalf("pay invoice: %d", r.StatusCode)
	}
	aliceVoid := createManual(aliceID, 4000, false)
	if r := admin.post("/api/v1/admin/invoices/"+aliceVoid.ID+"/void", nil); r.StatusCode != 204 {
		t.Fatalf("void invoice: %d", r.StatusCode)
	}
	// Seed a second open unsent invoice for Alice ($25) to verify uniqueRecipientCount=1 for 2 eligible invoices.
	aliceOpen2 := createManual(aliceID, 2500, false)

	// Seed an open unsent invoice for Phone-only Pat ($75).
	_ = createManual(phoneOnlyID, 7500, false)

	// Seed an open unsent invoice for Unselected ($99).
	unselectedInv := createManual(unselectedID, 9900, false)

	// 1. Auth & permission gates: anonymous -> 401, non-admin -> 403, foreign admin -> 403.
	anon := e.anon(t, ptown)
	if c := anon.post("/api/v1/admin/invoices/send-selected/preview", obj("personIds", []string{aliceID})).StatusCode; c != 401 {
		t.Fatalf("anon preview: want 401, got %d", c)
	}
	if c := anon.post("/api/v1/admin/invoices/send-selected", obj("personIds", []string{aliceID})).StatusCode; c != 401 {
		t.Fatalf("anon send: want 401, got %d", c)
	}
	boater := e.client(t, ptown)
	boater.ensureCSRF()
	if r := boater.post("/api/v1/auth/login", obj("email", "sel-alice@x.test", "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatalf("boater login: %d", r.StatusCode)
	}
	if c := boater.post("/api/v1/admin/invoices/send-selected/preview", obj("personIds", []string{aliceID})).StatusCode; c != 403 {
		t.Fatalf("boater preview: want 403, got %d", c)
	}
	if c := boater.post("/api/v1/admin/invoices/send-selected", obj("personIds", []string{aliceID})).StatusCode; c != 403 {
		t.Fatalf("boater send: want 403, got %d", c)
	}
	glouAdminOnPtown := e.client(t, ptown)
	glouAdminOnPtown.ensureCSRF()
	if r := glouAdminOnPtown.post("/api/v1/auth/login", obj("email", "boss@glou.test", "password", "foreignpass12")); r.StatusCode != 200 {
		t.Fatalf("glou login: %d", r.StatusCode)
	}
	if c := glouAdminOnPtown.post("/api/v1/admin/invoices/send-selected/preview", obj("personIds", []string{aliceID})).StatusCode; c != 403 {
		t.Fatalf("foreign admin preview: want 403, got %d", c)
	}
	if c := glouAdminOnPtown.post("/api/v1/admin/invoices/send-selected", obj("personIds", []string{aliceID})).StatusCode; c != 403 {
		t.Fatalf("foreign admin send: want 403, got %d", c)
	}

	// 2. Input validation (400 ErrorResponse { message, field }).
	var errResp struct {
		Message string  `json:"message"`
		Field   *string `json:"field"`
	}
	decodeStatus(t, admin.post("/api/v1/admin/invoices/send-selected/preview", obj()), 400, &errResp)
	if errResp.Field == nil || *errResp.Field != "personIds" {
		t.Fatalf("empty preview field = %v", errResp.Field)
	}
	decodeStatus(t, admin.post("/api/v1/admin/invoices/send-selected", obj(
		"personIds", []string{aliceID},
		"permitIds", []string{uuid.NewString()},
	)), 400, &errResp)
	if errResp.Field == nil || *errResp.Field != "permitIds" {
		t.Fatalf("conflicting scope field = %v", errResp.Field)
	}
	decodeStatus(t, admin.post("/api/v1/admin/invoices/send-selected/preview", obj(
		"personIds", []string{uuid.Nil.String()},
	)), 400, &errResp)
	if errResp.Field == nil || *errResp.Field != "personIds" {
		t.Fatalf("nil uuid field = %v", errResp.Field)
	}
	decodeStatus(t, admin.post("/api/v1/admin/invoices/send-selected/preview", obj(
		"personIds", []string{aliceID},
		"skipSentWithinDays", -2,
	)), 400, &errResp)
	if errResp.Field == nil || *errResp.Field != "skipSentWithinDays" {
		t.Fatalf("negative days field = %v", errResp.Field)
	}
	decodeStatus(t, admin.post("/api/v1/admin/invoices/send-selected", obj(
		"personIds", []string{aliceID},
		"note", strings.Repeat("n", 2001),
	)), 400, &errResp)
	if errResp.Field == nil || *errResp.Field != "note" {
		t.Fatalf("long note field = %v", errResp.Field)
	}

	// 3. Cross-municipality selection leaks nothing and counts zero.
	type previewResp struct {
		Scope                     string `json:"scope"`
		EligibleCount             int    `json:"eligibleCount"`
		UniqueRecipientCount      int    `json:"uniqueRecipientCount"`
		TotalBalanceCents         int    `json:"totalBalanceCents"`
		ExcludedMissingEmailCount int    `json:"excludedMissingEmailCount"`
		ExcludedZeroBalanceCount  int    `json:"excludedZeroBalanceCount"`
		ExcludedVoidedCount       int    `json:"excludedVoidedCount"`
		SkippedRecentlySentCount  int    `json:"skippedRecentlySentCount"`
		SkipSentWithinDays        int    `json:"skipSentWithinDays"`
		OverrideResendWindow      bool   `json:"overrideResendWindow"`
	}
	type sendResp struct {
		Scope               string `json:"scope"`
		Sent                int    `json:"sent"`
		Skipped             int    `json:"skipped"`
		Failed              int    `json:"failed"`
		NotEmailed          int    `json:"notEmailed"`
		ExcludedZeroBalance int    `json:"excludedZeroBalance"`
		ExcludedVoided      int    `json:"excludedVoided"`
	}
	var foreignPreview previewResp
	decodeStatus(t, admin.post("/api/v1/admin/invoices/send-selected/preview", obj(
		"personIds", []string{foreignUserID.String()},
	)), 200, &foreignPreview)
	if foreignPreview.EligibleCount != 0 || foreignPreview.UniqueRecipientCount != 0 || foreignPreview.TotalBalanceCents != 0 {
		t.Fatalf("foreign person preview leaked data: %+v", foreignPreview)
	}
	decodeStatus(t, admin.post("/api/v1/admin/invoices/send-selected/preview", obj(
		"permitIds", []string{foreignPermitID.String()},
	)), 200, &foreignPreview)
	if foreignPreview.EligibleCount != 0 || foreignPreview.UniqueRecipientCount != 0 || foreignPreview.TotalBalanceCents != 0 {
		t.Fatalf("foreign permit preview leaked data: %+v", foreignPreview)
	}
	var foreignSend sendResp
	decodeStatus(t, admin.post("/api/v1/admin/invoices/send-selected", obj(
		"permitIds", []string{foreignPermitID.String()},
	)), 200, &foreignSend)
	if foreignSend.Sent != 0 || len(e.mail.to("foreign-boater@glou.test")) != 0 {
		t.Fatalf("foreign permit send leaked or sent: %+v", foreignSend)
	}

	// 4. Person-scoped preview (Alice + Pat Phone + duplicate Alice ID):
	// Alice has 2 eligible open invoices (total $125), 1 recent skip, 1 paid, 1 void; Pat has 1 missing email.
	var pRes previewResp
	decodeStatus(t, admin.post("/api/v1/admin/invoices/send-selected/preview", obj(
		"personIds", []string{aliceID, phoneOnlyID, aliceID},
	)), 200, &pRes)
	if pRes.Scope != "people" ||
		pRes.EligibleCount != 2 ||
		pRes.UniqueRecipientCount != 1 ||
		pRes.TotalBalanceCents != 12500 ||
		pRes.ExcludedMissingEmailCount != 1 ||
		pRes.ExcludedZeroBalanceCount != 1 ||
		pRes.ExcludedVoidedCount != 1 ||
		pRes.SkippedRecentlySentCount != 1 ||
		pRes.SkipSentWithinDays != 7 ||
		pRes.OverrideResendWindow {
		t.Fatalf("person preview mismatch: %+v", pRes)
	}

	// Override resend window in preview includes aliceRecent ($50) -> 3 eligible, $175, 0 skipped.
	decodeStatus(t, admin.post("/api/v1/admin/invoices/send-selected/preview", obj(
		"personIds", []string{aliceID, phoneOnlyID},
		"overrideResendWindow", true,
	)), 200, &pRes)
	if pRes.EligibleCount != 3 || pRes.TotalBalanceCents != 17500 || pRes.SkippedRecentlySentCount != 0 || !pRes.OverrideResendWindow {
		t.Fatalf("person preview override mismatch: %+v", pRes)
	}

	// Send for Alice + Pat Phone (default resend window): sends aliceOpen1 and aliceOpen2, skips aliceRecent, ignores unselectedID.
	beforeAliceMails := len(e.mail.to("sel-alice@x.test"))
	beforeUnselectedMails := len(e.mail.to("sel-other@x.test"))
	var sRes sendResp
	decodeStatus(t, admin.post("/api/v1/admin/invoices/send-selected", obj(
		"personIds", []string{aliceID, phoneOnlyID},
		"note", "Please settle before May 1.",
	)), 200, &sRes)
	if sRes.Scope != "people" || sRes.Sent != 2 || sRes.Skipped != 1 || sRes.Failed != 0 ||
		sRes.NotEmailed != 1 || sRes.ExcludedZeroBalance != 1 || sRes.ExcludedVoided != 1 {
		t.Fatalf("person send mismatch: %+v", sRes)
	}
	aliceMails := e.mail.to("sel-alice@x.test")
	if len(aliceMails)-beforeAliceMails != 2 {
		t.Fatalf("expected 2 new emails to Alice, got %d", len(aliceMails)-beforeAliceMails)
	}
	if !strings.Contains(aliceMails[len(aliceMails)-1].TextBody, "A note from the harbormaster: Please settle before May 1.") {
		t.Fatalf("expected note in email body, got: %s", aliceMails[len(aliceMails)-1].TextBody)
	}
	if len(e.mail.to("sel-other@x.test")) != beforeUnselectedMails {
		t.Fatal("unselected person was emailed")
	}

	// Second send within resend window skips all 3 open invoices for Alice.
	decodeStatus(t, admin.post("/api/v1/admin/invoices/send-selected", obj(
		"personIds", []string{aliceID},
	)), 200, &sRes)
	if sRes.Sent != 0 || sRes.Skipped != 3 {
		t.Fatalf("second person send should skip all 3: %+v", sRes)
	}

	// overrideResendWindow: true resends all 3 open invoices for Alice.
	decodeStatus(t, admin.post("/api/v1/admin/invoices/send-selected", obj(
		"personIds", []string{aliceID},
		"overrideResendWindow", true,
	)), 200, &sRes)
	if sRes.Sent != 3 || sRes.Skipped != 0 {
		t.Fatalf("override person send mismatch: %+v", sRes)
	}
	_ = aliceRecent

	// Verify Logbook activity recorded invoice.emailed for Alice's sent invoices.
	var feedResp struct {
		Items []struct {
			Kind      string  `json:"kind"`
			InvoiceID *string `json:"invoiceId"`
		} `json:"items"`
	}
	decodeStatus(t, admin.get("/api/v1/admin/activity?categories=payments&limit=50"), 200, &feedResp)
	var sawOpen1, sawOpen2 bool
	for _, it := range feedResp.Items {
		if it.Kind == "invoice.emailed" && it.InvoiceID != nil {
			if *it.InvoiceID == aliceOpen1.ID {
				sawOpen1 = true
			}
			if *it.InvoiceID == aliceOpen2.ID {
				sawOpen2 = true
			}
		}
	}
	if !sawOpen1 || !sawOpen2 {
		t.Fatalf("expected invoice.emailed feed items for %s and %s", aliceOpen1.ID, aliceOpen2.ID)
	}

	// 5. Permit-scoped preview & send with deduplication across two permits sharing one invoice!
	var pt struct {
		ID string `json:"id"`
	}
	decodeStatus(t, admin.post("/api/v1/admin/permit-types", obj(
		"name", "Kayak Pass", "priceCents", 4500, "glCodeId", gl, "active", true,
		"billingPeriod", "annual", "spatialMode", "none",
	)), 200, &pt)

	// Create two permits for Bob sharing ONE open invoice ($90), plus a third unselected permit ($45) and a manual invoice ($60) for Bob.
	var permit1ID, permit2ID, permit3ID, sharedInvID, unselectedPermitInvID uuid.UUID
	{
		ctx := t.Context()
		if err := e.superPool.QueryRow(ctx,
			`INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_number, status)
			 VALUES ($1, $2, $3, 'KP-1', 'active') RETURNING id`, e.tenantID, pt.ID, bobID).Scan(&permit1ID); err != nil {
			t.Fatal(err)
		}
		if err := e.superPool.QueryRow(ctx,
			`INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_number, status)
			 VALUES ($1, $2, $3, 'KP-2', 'active') RETURNING id`, e.tenantID, pt.ID, bobID).Scan(&permit2ID); err != nil {
			t.Fatal(err)
		}
		if err := e.superPool.QueryRow(ctx,
			`INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_number, status)
			 VALUES ($1, $2, $3, 'KP-3', 'active') RETURNING id`, e.tenantID, pt.ID, bobID).Scan(&permit3ID); err != nil {
			t.Fatal(err)
		}
		if err := e.superPool.QueryRow(ctx,
			`INSERT INTO invoices (tenant_id, invoice_number, holder_user_id, status)
			 VALUES ($1, 9001, $2, 'open') RETURNING id`, e.tenantID, bobID).Scan(&sharedInvID); err != nil {
			t.Fatal(err)
		}
		for _, pid := range []uuid.UUID{permit1ID, permit2ID} {
			if _, err := e.superPool.Exec(ctx,
				`INSERT INTO charges (tenant_id, holder_user_id, kind, permit_id, invoice_id, description, amount_cents, gl_code, status)
				 VALUES ($1, $2, 'permit_fee', $3, $4, 'Kayak fee', 4500, '6200-SEL', 'owed')`,
				e.tenantID, bobID, pid, sharedInvID); err != nil {
				t.Fatal(err)
			}
		}
		if err := e.superPool.QueryRow(ctx,
			`INSERT INTO invoices (tenant_id, invoice_number, holder_user_id, status)
			 VALUES ($1, 9002, $2, 'open') RETURNING id`, e.tenantID, bobID).Scan(&unselectedPermitInvID); err != nil {
			t.Fatal(err)
		}
		if _, err := e.superPool.Exec(ctx,
			`INSERT INTO charges (tenant_id, holder_user_id, kind, permit_id, invoice_id, description, amount_cents, gl_code, status)
			 VALUES ($1, $2, 'permit_fee', $3, $4, 'Unselected permit fee', 4500, '6200-SEL', 'owed')`,
			e.tenantID, bobID, permit3ID, unselectedPermitInvID); err != nil {
			t.Fatal(err)
		}
	}
	bobManual := createManual(bobID, 6000, false)

	// Selecting [permit1ID, permit2ID] previews ONLY the 1 shared invoice ($90), ignoring permit3 and bobManual!
	decodeStatus(t, admin.post("/api/v1/admin/invoices/send-selected/preview", obj(
		"permitIds", []string{permit1ID.String(), permit2ID.String()},
	)), 200, &pRes)
	if pRes.Scope != "permits" || pRes.EligibleCount != 1 || pRes.UniqueRecipientCount != 1 || pRes.TotalBalanceCents != 9000 {
		t.Fatalf("permit preview deduplication mismatch: %+v", pRes)
	}

	beforeBobMails := len(e.mail.to("sel-bob@x.test"))
	decodeStatus(t, admin.post("/api/v1/admin/invoices/send-selected", obj(
		"permitIds", []string{permit1ID.String(), permit2ID.String()},
	)), 200, &sRes)
	if sRes.Scope != "permits" || sRes.Sent != 1 || sRes.Skipped != 0 || sRes.Failed != 0 {
		t.Fatalf("permit send deduplication mismatch: %+v", sRes)
	}
	if len(e.mail.to("sel-bob@x.test"))-beforeBobMails != 1 {
		t.Fatalf("expected exactly 1 email for shared invoice across 2 selected permits")
	}
	// bobManual and unselectedPermitInvID must still have no lastEmailedAt.
	var bobManualDetail invDTO
	decodeStatus(t, admin.get("/api/v1/invoices/"+bobManual.ID), 200, &bobManualDetail)
	if bobManualDetail.LastEmailedAt != nil {
		t.Fatal("manual invoice should not be emailed when selecting permits")
	}

	// 6. Delivery failure vs partial success:
	// Make mailer fail for Bob while succeeding for Unselected, then send to [bobID, unselectedID] with skipSentWithinDays=0.
	// Note: Bob has 2 eligible invoices (bobManual + unselectedPermitInvID, plus sharedInvID if override/skip=0 -> 3 for Bob, 1 for Unselected).
	e.mail.setFailTo("sel-bob@x.test", errors.New("smtp 503"))
	decodeStatus(t, admin.post("/api/v1/admin/invoices/send-selected", obj(
		"personIds", []string{bobID, unselectedID},
		"skipSentWithinDays", 0,
	)), 200, &sRes)
	e.mail.setFailTo("sel-bob@x.test", nil)
	if sRes.Sent != 1 || sRes.Failed != 3 {
		t.Fatalf("partial delivery failure mismatch: want sent=1 failed=3, got %+v", sRes)
	}
	// Verify unselectedInv WAS emailed and bobManual was NOT recorded as emailed.
	var unDetail invDTO
	decodeStatus(t, admin.get("/api/v1/invoices/"+unselectedInv.ID), 200, &unDetail)
	if unDetail.LastEmailedAt == nil {
		t.Fatal("unselectedInv should have been emailed during batch")
	}
	decodeStatus(t, admin.get("/api/v1/invoices/"+bobManual.ID), 200, &bobManualDetail)
	if bobManualDetail.LastEmailedAt != nil {
		t.Fatal("failed delivery must not record lastEmailedAt on bobManual")
	}
	// Retry after mailer recovers: Bob's 3 invoices are still eligible!
	decodeStatus(t, admin.post("/api/v1/admin/invoices/send-selected/preview", obj(
		"personIds", []string{bobID},
	)), 200, &pRes)
	if pRes.EligibleCount != 2 { // bobManual + unselectedPermitInvID (sharedInvID was sent within 7d earlier!)
		t.Fatalf("after failed delivery, expected 2 unsent open invoices for Bob, got %+v", pRes)
	}

	// 7. SendOpenInvoices remains unchanged and still works.
	var openRes struct {
		Sent       int `json:"sent"`
		Skipped    int `json:"skipped"`
		NotEmailed int `json:"notEmailed"`
	}
	decodeStatus(t, admin.post("/api/v1/admin/invoices/send-open", obj("skipSentWithinDays", 7)), 200, &openRes)
	if openRes.Sent < 2 || openRes.NotEmailed < 1 {
		t.Fatalf("send-open regression check: %+v", openRes)
	}
}

func TestSelectedInvoiceHandlersDirectContextGuards(t *testing.T) {
	e := setupMapAPI(t)

	// Missing identity -> 401
	reqPreview := api.PreviewSelectedInvoicesRequestObject{Body: &api.SelectedInvoicesRequest{}}
	respP, err := e.srv.PreviewSelectedInvoices(context.Background(), reqPreview)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := respP.(api.PreviewSelectedInvoices401Response); !ok {
		t.Fatalf("want 401, got %T", respP)
	}

	reqSend := api.SendSelectedInvoicesRequestObject{Body: &api.SelectedInvoicesRequest{}}
	respS, err := e.srv.SendSelectedInvoices(context.Background(), reqSend)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := respS.(api.SendSelectedInvoices401Response); !ok {
		t.Fatalf("want 401, got %T", respS)
	}

	// Missing tenant -> 400
	adminCtx := auth.WithIdentity(context.Background(), &auth.Identity{
		IdentityID: uuid.New(),
		Role:       auth.RoleAdmin,
		TenantID:   e.tenantID,
	})
	respP, err = e.srv.PreviewSelectedInvoices(adminCtx, reqPreview)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := respP.(api.PreviewSelectedInvoices400JSONResponse); !ok {
		t.Fatalf("want 400 without tenant, got %T", respP)
	}
	respS, err = e.srv.SendSelectedInvoices(adminCtx, reqSend)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := respS.(api.SendSelectedInvoices400JSONResponse); !ok {
		t.Fatalf("want 400 without tenant, got %T", respS)
	}

	// Non-admin with tenant -> 403
	tenant := &tenancy.Tenant{ID: e.tenantID, Slug: "ptown", Name: "Provincetown"}
	memberCtx := tenancy.WithTenant(auth.WithIdentity(context.Background(), &auth.Identity{
		IdentityID: uuid.New(),
		Role:       auth.RoleUser,
		TenantID:   e.tenantID,
	}), tenant)
	respP, err = e.srv.PreviewSelectedInvoices(memberCtx, reqPreview)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := respP.(api.PreviewSelectedInvoices403Response); !ok {
		t.Fatalf("want 403 for non-admin, got %T", respP)
	}
	respS, err = e.srv.SendSelectedInvoices(memberCtx, reqSend)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := respS.(api.SendSelectedInvoices403Response); !ok {
		t.Fatalf("want 403 for non-admin, got %T", respS)
	}

	// Regression: RoleAdmin with TenantID == uuid.Nil and IsPlatformAdmin == false must get 403.
	unboundAdminCtx := tenancy.WithTenant(auth.WithIdentity(context.Background(), &auth.Identity{
		IdentityID:      uuid.New(),
		Role:            auth.RoleAdmin,
		TenantID:        uuid.Nil,
		IsPlatformAdmin: false,
	}), tenant)
	respP, err = e.srv.PreviewSelectedInvoices(unboundAdminCtx, reqPreview)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := respP.(api.PreviewSelectedInvoices403Response); !ok {
		t.Fatalf("want 403 for RoleAdmin with nil TenantID, got %T", respP)
	}
	respS, err = e.srv.SendSelectedInvoices(unboundAdminCtx, reqSend)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := respS.(api.SendSelectedInvoices403Response); !ok {
		t.Fatalf("want 403 for RoleAdmin with nil TenantID, got %T", respS)
	}

	// Platform superuser without current tenant binding (TenantID == uuid.Nil) -> 403; bound to current tenant -> allowed.
	unboundSuperCtx := tenancy.WithTenant(auth.WithIdentity(context.Background(), &auth.Identity{
		IdentityID:      uuid.New(),
		TenantID:        uuid.Nil,
		IsPlatformAdmin: true,
	}), tenant)
	respP, err = e.srv.PreviewSelectedInvoices(unboundSuperCtx, reqPreview)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := respP.(api.PreviewSelectedInvoices403Response); !ok {
		t.Fatalf("want 403 for superuser with nil TenantID, got %T", respP)
	}
	boundSuperCtx := tenancy.WithTenant(auth.WithIdentity(context.Background(), &auth.Identity{
		IdentityID:      uuid.New(),
		TenantID:        e.tenantID,
		IsPlatformAdmin: true,
	}), tenant)
	respP, err = e.srv.PreviewSelectedInvoices(boundSuperCtx, api.PreviewSelectedInvoicesRequestObject{
		Body: &api.SelectedInvoicesRequest{PersonIds: &[]uuid.UUID{uuid.New()}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := respP.(api.PreviewSelectedInvoices200JSONResponse); !ok {
		t.Fatalf("want 200 for superuser bound to current tenant, got %T", respP)
	}

	// Nil body with authorized admin -> 400
	adminTenantCtx := tenancy.WithTenant(adminCtx, tenant)
	respP, err = e.srv.PreviewSelectedInvoices(adminTenantCtx, api.PreviewSelectedInvoicesRequestObject{Body: nil})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := respP.(api.PreviewSelectedInvoices400JSONResponse); !ok {
		t.Fatalf("want 400 for nil preview body, got %T", respP)
	}
	respS, err = e.srv.SendSelectedInvoices(adminTenantCtx, api.SendSelectedInvoicesRequestObject{Body: nil})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := respS.(api.SendSelectedInvoices400JSONResponse); !ok {
		t.Fatalf("want 400 for nil send body, got %T", respS)
	}

	// Permit linked via application_id (e.g., waitlist fee) is included in permit scope, and zero-balance open invoice is excluded.
	var holderID, ptID, appID, permitID, waitlistInvID, zeroOpenInvID uuid.UUID
	ctx := t.Context()
	if err := e.superPool.QueryRow(ctx, `
		WITH ident AS (
			INSERT INTO identities (display_name, status) VALUES ('Waitlist Sel', 'active') RETURNING id
		), e AS (
			INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'waitlist-sel@x.test', true FROM ident
		)
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		SELECT $1, id, 'waitlist-sel@x.test', 'user', 'active' FROM ident RETURNING id
	`, e.tenantID).Scan(&holderID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT id FROM permit_types WHERE tenant_id = $1 LIMIT 1`, e.tenantID).Scan(&ptID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO permit_applications (tenant_id, permit_type_id, user_id, application_number, status)
		VALUES ($1, $2, $3, 777, 'granted') RETURNING id
	`, e.tenantID, ptID, holderID).Scan(&appID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id, permit_number, status)
		VALUES ($1, $2, $3, $4, 'WL-1', 'active') RETURNING id
	`, e.tenantID, ptID, appID, holderID).Scan(&permitID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO invoices (tenant_id, invoice_number, holder_user_id, status)
		VALUES ($1, 9101, $2, 'open') RETURNING id
	`, e.tenantID, holderID).Scan(&waitlistInvID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO charges (tenant_id, holder_user_id, kind, application_id, invoice_id, description, amount_cents, gl_code, status)
		VALUES ($1, $2, 'waitlist_fee', $3, $4, 'Waitlist fee', 1500, '4000-MOORING', 'owed')
	`, e.tenantID, holderID, appID, waitlistInvID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO invoices (tenant_id, invoice_number, holder_user_id, status)
		VALUES ($1, 9102, $2, 'open') RETURNING id
	`, e.tenantID, holderID).Scan(&zeroOpenInvID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO charges (tenant_id, holder_user_id, kind, permit_id, invoice_id, description, amount_cents, gl_code, status)
		VALUES ($1, $2, 'permit_fee', $3, $4, 'Free permit', 0, '4000-MOORING', 'owed')
	`, e.tenantID, holderID, permitID, zeroOpenInvID); err != nil {
		t.Fatal(err)
	}

	preview, err := e.srv.PreviewSelectedInvoices(adminTenantCtx, api.PreviewSelectedInvoicesRequestObject{
		Body: &api.SelectedInvoicesRequest{PermitIds: &[]uuid.UUID{permitID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	p200, ok := preview.(api.PreviewSelectedInvoices200JSONResponse)
	if !ok {
		t.Fatalf("want 200, got %T", preview)
	}
	if p200.EligibleCount != 1 || p200.TotalBalanceCents != 1500 || p200.ExcludedZeroBalanceCount != 1 {
		t.Fatalf("application-linked waitlist invoice + zero-balance preview mismatch: %+v", p200)
	}

	// Verify SendSelectedInvoices handles a concurrent void cleanly during recheck.
	if _, err := e.superPool.Exec(ctx, `UPDATE charges SET status = 'void' WHERE invoice_id = $1`, waitlistInvID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE invoices SET status = 'void' WHERE id = $1`, waitlistInvID); err != nil {
		t.Fatal(err)
	}
	sent, err := e.srv.SendSelectedInvoices(adminTenantCtx, api.SendSelectedInvoicesRequestObject{
		Body: &api.SelectedInvoicesRequest{PermitIds: &[]uuid.UUID{permitID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	s200, ok := sent.(api.SendSelectedInvoices200JSONResponse)
	if !ok {
		t.Fatalf("want 200, got %T", sent)
	}
	if s200.Sent != 0 || s200.ExcludedVoided != 1 || s200.ExcludedZeroBalance != 1 {
		t.Fatalf("voided recheck mismatch: %+v", s200)
	}

	// Verify SendSelectedInvoices rechecks concurrent void, paid, and recent-send changes mid-batch.
	var batchUserID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `
		WITH ident AS (
			INSERT INTO identities (display_name, status) VALUES ('Batch Recheck', 'active') RETURNING id
		), e AS (
			INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'batch-recheck@x.test', true FROM ident
		)
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		SELECT $1, id, 'batch-recheck@x.test', 'user', 'active' FROM ident RETURNING id
	`, e.tenantID).Scan(&batchUserID); err != nil {
		t.Fatal(err)
	}
	invIDs := make([]uuid.UUID, 4)
	for i := range 4 {
		if err := e.superPool.QueryRow(ctx, `
			INSERT INTO invoices (tenant_id, invoice_number, holder_user_id, status, created_at)
			VALUES ($1, $2, $3, 'open', $4) RETURNING id
		`, e.tenantID, 9200+i, batchUserID, time.Now().Add(-time.Duration(i)*time.Minute)).Scan(&invIDs[i]); err != nil {
			t.Fatal(err)
		}
		if _, err := e.superPool.Exec(ctx, `
			INSERT INTO charges (tenant_id, holder_user_id, kind, invoice_id, description, amount_cents, gl_code, status)
			VALUES ($1, $2, 'manual', $3, 'Batch line', 1000, '4000-MOORING', 'owed')
		`, e.tenantID, batchUserID, invIDs[i]); err != nil {
			t.Fatal(err)
		}
	}
	// When the first invoice (invIDs[0]) is mailed, concurrently void invIDs[1], pay invIDs[2], and mark invIDs[3] emailed.
	var triggered bool
	e.mail.setOnSend(func(msg auth.Email) {
		if triggered || msg.To != "batch-recheck@x.test" {
			return
		}
		triggered = true
		_, _ = e.superPool.Exec(ctx, `UPDATE charges SET status = 'void' WHERE invoice_id = $1`, invIDs[1])
		_, _ = e.superPool.Exec(ctx, `UPDATE invoices SET status = 'void' WHERE id = $1`, invIDs[1])
		_, _ = e.superPool.Exec(ctx, `UPDATE charges SET status = 'paid' WHERE invoice_id = $1`, invIDs[2])
		_, _ = e.superPool.Exec(ctx, `UPDATE invoices SET status = 'paid', paid_at = now() WHERE id = $1`, invIDs[2])
		_, _ = e.superPool.Exec(ctx, `
			INSERT INTO email_messages (tenant_id, kind, subject, recipient_email, recipient_user_id, invoice_id)
			VALUES ($1, 'invoice', 'Concurrent send', 'batch-recheck@x.test', $2, $3)
		`, e.tenantID, batchUserID, invIDs[3])
	})
	defer e.mail.setOnSend(nil)

	sentBatch, err := e.srv.SendSelectedInvoices(adminTenantCtx, api.SendSelectedInvoicesRequestObject{
		Body: &api.SelectedInvoicesRequest{PersonIds: &[]uuid.UUID{batchUserID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	batch200, ok := sentBatch.(api.SendSelectedInvoices200JSONResponse)
	if !ok {
		t.Fatalf("want 200, got %T", sentBatch)
	}
	if batch200.Sent != 1 || batch200.ExcludedVoided != 1 || batch200.ExcludedZeroBalance != 1 || batch200.Skipped != 1 {
		t.Fatalf("mid-batch recheck mismatch: %+v", batch200)
	}
}
