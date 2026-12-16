package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
)

type gh151GlouSeed struct {
	tenantID     uuid.UUID
	adminUserID  uuid.UUID
	adminIdentID uuid.UUID
	permitTypeID uuid.UUID
	adminClient  *client
}

// gh151Login creates a town-scoped client with CSRF primed and signs in with email and password.
func gh151Login(t *testing.T, e *mapEnv, town, email, password string) *client {
	t.Helper()
	c := e.client(t, town)
	c.ensureCSRF()
	r := c.post("/api/v1/auth/login", obj("email", email, "password", password))
	defer r.Body.Close()
	if r.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(r.Body)
		t.Fatalf("login %s at %q: want 200, got %d (%s)", email, town, r.StatusCode, string(body))
	}
	return c
}

// gh151SeedGlouTenant seeds a second municipality ("glou") with its own admin and permit type
// so opaque-box E2E tests verify forced Postgres RLS and cross-tenant isolation.
func gh151SeedGlouTenant(t *testing.T, e *mapEnv) gh151GlouSeed {
	t.Helper()
	ctx := context.Background()

	var tid uuid.UUID
	if err := e.superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug, name) VALUES ('glou', 'Gloucester') RETURNING id`,
	).Scan(&tid); err != nil {
		t.Fatalf("seed glou tenant: %v", err)
	}

	var ptID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `
		WITH g AS (
			INSERT INTO gl_codes (tenant_id, code) VALUES ($1, '4000-GLOU')
			ON CONFLICT (tenant_id, code) WHERE removed_at IS NULL DO UPDATE SET code = EXCLUDED.code RETURNING id
		)
		INSERT INTO permit_types (tenant_id, name, slug, description, price_cents, gl_code_id, active, billing_period, spatial_mode, requires_vessel)
		SELECT $1, 'Gloucester mooring', 'glou-mooring', '', 5000, g.id, true, 'seasonal', 'mooring', false FROM g
		RETURNING id`, tid).Scan(&ptID); err != nil {
		t.Fatalf("seed glou permit type: %v", err)
	}

	adminUserID, adminIdentID := seedApiMember(t, e, tid, "boss@glou.test", "Glou Admin", "admin")
	adminClient := gh151Login(t, e, "glou", "boss@glou.test", "testpassword12")

	return gh151GlouSeed{
		tenantID:     tid,
		adminUserID:  adminUserID,
		adminIdentID: adminIdentID,
		permitTypeID: ptID,
		adminClient:  adminClient,
	}
}

func gh151CountSQL(t *testing.T, e *mapEnv, query string, args ...any) int {
	t.Helper()
	var n int
	if err := e.superPool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count query %q: %v", query, err)
	}
	return n
}

// TestGH151Baseline_PeopleFoundationAndEmailLessAdminGuard verifies the #168/#169 baseline:
// email-less phone-only creation, refusal of Admin promotion without email, cross-tenant
// isolation against a second municipality, and audit plus Logbook recording.
func TestGH151Baseline_PeopleFoundationAndEmailLessAdminGuard(t *testing.T) {
	e := setupMapAPI(t)
	glou := gh151SeedGlouTenant(t, e)
	const ptown = "ptown"

	admin := gh151Login(t, e, ptown, e.adminEmail, e.adminPass)
	anon := e.anon(t, ptown)

	_, _ = seedApiMember(t, e, e.tenantID, "resident-gh151@ptown.test", "Regular Resident", "user")
	resident := gh151Login(t, e, ptown, "resident-gh151@ptown.test", "testpassword12")

	glouAdminAtPtown := *glou.adminClient
	glouAdminAtPtown.base = "http://harbor.app/" + ptown

	// Auth gates: anonymous gets 401; resident and cross-town admin get 403.
	if c := status(t, anon.post("/api/v1/admin/people", obj("displayName", "Blocked", "phone", "508-555-0190"))); c != http.StatusUnauthorized {
		t.Fatalf("anon POST /admin/people: want 401, got %d", c)
	}
	if c := status(t, resident.post("/api/v1/admin/people", obj("displayName", "Blocked", "phone", "508-555-0190"))); c != http.StatusForbidden {
		t.Fatalf("resident POST /admin/people: want 403, got %d", c)
	}
	if c := status(t, glouAdminAtPtown.post("/api/v1/admin/people", obj("displayName", "Blocked", "phone", "508-555-0190"))); c != http.StatusForbidden {
		t.Fatalf("glou admin on ptown POST /admin/people: want 403, got %d", c)
	}

	// Create an email-less phone-only person with account billing enabled.
	var created struct {
		Person struct {
			ID          string  `json:"id"`
			Email       string  `json:"email"`
			Phone       *string `json:"phone"`
			Role        string  `json:"role"`
			Status      string  `json:"status"`
			DisplayName string  `json:"displayName"`
		} `json:"person"`
		ExistingAccount bool `json:"existingAccount"`
	}
	decodeStatus(t, admin.post("/api/v1/admin/people", obj(
		"displayName", "Pat Dockhand",
		"phone", "508-555-0148",
		"accountAllowed", true,
		"accountLimitCents", 25000,
	)), http.StatusOK, &created)

	if created.Person.ID == "" || created.Person.Email != "" || created.Person.Phone == nil || *created.Person.Phone != "+15085550148" || created.Person.Role != "user" || created.ExistingAccount {
		t.Fatalf("unexpected phone-only person payload: %+v", created)
	}
	if got := gh151CountSQL(t, e, `SELECT count(*) FROM users WHERE id = $1 AND tenant_id = $2 AND email IS NULL AND account_allowed AND account_limit_cents = 25000`, created.Person.ID, e.tenantID); got != 1 {
		t.Fatalf("expected 1 stored email-less users row, got %d", got)
	}
	if got := gh151CountSQL(t, e, `SELECT count(*) FROM admin_audit_log WHERE tenant_id = $1 AND target_user_id = $2 AND action IN ('member.created', 'member.account')`, e.tenantID, created.Person.ID); got != 2 {
		t.Fatalf("expected 2 audit rows (member.created + member.account), got %d", got)
	}
	if got := gh151CountSQL(t, e, `SELECT count(*) FROM activity_feed WHERE tenant_id = $1 AND kind = 'member.created' AND subject_user_id = $2`, e.tenantID, created.Person.ID); got != 1 {
		t.Fatalf("expected 1 Logbook member.created row, got %d", got)
	}

	// Refusal: promoting an email-less person to Admin returns 400 naming field "role".
	var errResp api.ErrorResponse
	decodeStatus(t, admin.put("/api/v1/admin/users/"+created.Person.ID+"/role", obj("role", "admin")), http.StatusBadRequest, &errResp)
	if errResp.Field == nil || *errResp.Field != "role" || errResp.Message != "Add an email address before granting Admin access." {
		t.Fatalf("unexpected promote refusal: %+v", errResp)
	}
	if got := gh151CountSQL(t, e, `SELECT count(*) FROM users WHERE id = $1 AND role = 'user'`, created.Person.ID); got != 1 {
		t.Fatalf("email-less person role mutated unexpectedly")
	}

	// Cross-tenant isolation: glou admin cannot mutate ptown user (403); ptown admin gets 404 on glou user.
	if c := status(t, glouAdminAtPtown.put("/api/v1/admin/users/"+created.Person.ID+"/role", obj("role", "admin"))); c != http.StatusForbidden {
		t.Fatalf("glou admin on ptown PUT role: want 403, got %d", c)
	}
	if c := status(t, admin.put("/api/v1/admin/users/"+glou.adminUserID.String()+"/role", obj("role", "user"))); c != http.StatusNotFound {
		t.Fatalf("ptown admin on glou user PUT role: want 404, got %d", c)
	}

	// A person created in glou never appears in ptown's GET /admin/users list.
	var glouPerson struct {
		Person struct {
			ID string `json:"id"`
		} `json:"person"`
	}
	decodeStatus(t, glou.adminClient.post("/api/v1/admin/people", obj("displayName", "Glou Resident", "phone", "978-555-0133")), http.StatusOK, &glouPerson)
	var ptownUsers []struct {
		ID string `json:"id"`
	}
	decodeStatus(t, admin.get("/api/v1/admin/users"), http.StatusOK, &ptownUsers)
	for _, u := range ptownUsers {
		if u.ID == glouPerson.Person.ID {
			t.Fatalf("ptown /admin/users leaked glou person %s", glouPerson.Person.ID)
		}
	}
}

// TestGH151Baseline_DocumentEvidenceProjectionAndBinaryAuth verifies the #174/#229 baseline:
// deduplicated projections across profile, vessel, and application, exact binary byte delivery,
// plain-text UUID exclusion, and strict auth and cross-tenant isolation.
func TestGH151Baseline_DocumentEvidenceProjectionAndBinaryAuth(t *testing.T) {
	e := setupMapAPI(t)
	glou := gh151SeedGlouTenant(t, e)
	ctx := context.Background()
	const ptown = "ptown"

	admin := gh151Login(t, e, ptown, e.adminEmail, e.adminPass)
	anon := e.anon(t, ptown)

	boater := e.client(t, ptown)
	boater.ensureCSRF()
	if c := status(t, boater.post("/api/v1/auth/register", obj("email", "ev-boater@ptown.test", "password", "supersecret12", "displayName", "Evie Boater"))); c != http.StatusOK && c != http.StatusCreated {
		t.Fatalf("register boater: %d", c)
	}

	// Add document and plain-text fields to profile, kayak vessel type, and a permit type.
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO profile_fields (tenant_id, field_key, label, field_type, requirement, options, position, built_in)
		VALUES
			($1, 'gh151_residency', 'Residency proof', 'document', 'optional', '[]', 20, false),
			($1, 'gh151_note', 'Plain text note', 'text', 'optional', '[]', 21, false)`,
		e.tenantID); err != nil {
		t.Fatalf("seed profile fields: %v", err)
	}

	var kayakTypeID string
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM vessel_types WHERE tenant_id = $1 AND slug = 'kayak'`, e.tenantID).Scan(&kayakTypeID); err != nil {
		t.Fatalf("lookup kayak vessel type: %v", err)
	}
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO vessel_type_fields (tenant_id, vessel_type_id, field_key, label, field_type, show, requirement, options, position, built_in)
		VALUES
			($1, $2::uuid, 'gh151_reg_doc', 'Vessel registration', 'document', 'always', 'optional', '[]', 20, false),
			($1, $2::uuid, 'gh151_text_note', 'Vessel text note', 'text', 'always', 'optional', '[]', 21, false)`,
		e.tenantID, kayakTypeID); err != nil {
		t.Fatalf("seed vessel type fields: %v", err)
	}

	var ptID string
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO permit_types (tenant_id, name, slug, description, price_cents, gl_code_id, active, billing_period, spatial_mode, requires_vessel)
		SELECT $1, 'GH151 Slip', 'gh151-slip', '', 0, g.id, true, 'annual', 'none', true
		FROM gl_codes g WHERE g.tenant_id = $1 LIMIT 1
		RETURNING id::text`, e.tenantID).Scan(&ptID); err != nil {
		t.Fatalf("seed permit type: %v", err)
	}
	var appDocFieldID, appTextFieldID string
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO permit_type_fields (tenant_id, permit_type_id, label, field_type, requirement, options, hm_assigned, position)
		VALUES ($1, $2::uuid, 'App proof', 'document', 'optional', '[]', false, 0)
		RETURNING id::text`, e.tenantID, ptID).Scan(&appDocFieldID); err != nil {
		t.Fatalf("seed app doc field: %v", err)
	}
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO permit_type_fields (tenant_id, permit_type_id, label, field_type, requirement, options, hm_assigned, position)
		VALUES ($1, $2::uuid, 'App note', 'text', 'optional', '[]', false, 1)
		RETURNING id::text`, e.tenantID, ptID).Scan(&appTextFieldID); err != nil {
		t.Fatalf("seed app text field: %v", err)
	}

	sharedBytes := []byte("%PDF-1.4 gh151 shared evidence payload")
	var docShared, docUnref, docTextOnly struct {
		ID string `json:"id"`
	}
	decodeStatus(t, uploadDoc(boater, "application/pdf", "shared-evidence.pdf", sharedBytes, map[string]string{"expiryDate": "2031-06-01"}), http.StatusOK, &docShared)
	decodeStatus(t, uploadDoc(boater, "application/pdf", "unreferenced.pdf", []byte("%PDF-1.4 unref"), nil), http.StatusOK, &docUnref)
	decodeStatus(t, uploadDoc(boater, "application/pdf", "text-uuid-only.pdf", []byte("%PDF-1.4 textonly"), nil), http.StatusOK, &docTextOnly)

	// Attach docShared across profile, vessel, and application; put docTextOnly only in text fields.
	if c := status(t, boater.put("/api/v1/me/profile", obj("values", obj(
		"full_name", "Evie Boater",
		"mailing_address", obj("street", "10 Commercial St", "city", "Provincetown", "state", "MA", "zip", "02657"),
		"gh151_residency", docShared.ID,
		"gh151_note", docTextOnly.ID,
	)))); c != http.StatusOK {
		t.Fatalf("save profile: want 200, got %d", c)
	}

	var vessel struct {
		ID string `json:"id"`
	}
	decodeStatus(t, boater.post("/api/v1/vessels", obj(
		"vesselTypeId", kayakTypeID,
		"name", "Bay Skiff",
		"lengthFt", 16,
		"commercial", false,
		"fieldValues", obj(
			"gh151_reg_doc", docShared.ID,
			"gh151_text_note", docTextOnly.ID,
		),
	)), http.StatusOK, &vessel)

	var appResp struct {
		ID string `json:"id"`
	}
	decodeStatus(t, boater.post("/api/v1/applications", obj(
		"permitTypeId", ptID,
		"vesselId", vessel.ID,
		"fieldValues", obj(
			appDocFieldID, docShared.ID,
			appTextFieldID, docTextOnly.ID,
		),
	)), http.StatusOK, &appResp)

	var boaterMemberID string
	if err := e.superPool.QueryRow(ctx, `
		SELECT u.id::text FROM users u
		JOIN identity_emails ie ON ie.identity_id = u.identity_id
		WHERE u.tenant_id = $1 AND ie.email = 'ev-boater@ptown.test'`, e.tenantID).Scan(&boaterMemberID); err != nil {
		t.Fatalf("lookup boater member id: %v", err)
	}

	// Verify deduplicated user documents projection (1 item with profile + vessel + application sources).
	var userDocs []api.DocumentEvidenceItem
	decodeStatus(t, admin.get("/api/v1/admin/users/"+boaterMemberID+"/documents"), http.StatusOK, &userDocs)
	if len(userDocs) != 1 || userDocs[0].Id.String() != docShared.ID {
		t.Fatalf("expected 1 deduplicated user document (%s), got %+v", docShared.ID, userDocs)
	}
	sourceKinds := map[api.DocumentEvidenceSourceKind]bool{}
	for _, src := range userDocs[0].Sources {
		sourceKinds[src.Kind] = true
	}
	for _, want := range []api.DocumentEvidenceSourceKind{
		api.DocumentEvidenceSourceKindProfile,
		api.DocumentEvidenceSourceKindVessel,
		api.DocumentEvidenceSourceKindApplication,
	} {
		if !sourceKinds[want] {
			t.Fatalf("user document missing source kind %q: %+v", want, userDocs[0].Sources)
		}
	}

	// Verify vessel documents projection returns docShared and valid downloadUrl.
	var vesselDocs []api.DocumentEvidenceItem
	decodeStatus(t, admin.get("/api/v1/admin/vessels/"+vessel.ID+"/documents"), http.StatusOK, &vesselDocs)
	if len(vesselDocs) != 1 || vesselDocs[0].Id.String() != docShared.ID || vesselDocs[0].DownloadUrl == "" {
		t.Fatalf("unexpected vessel documents projection: %+v", vesselDocs)
	}

	// Verify exact binary bytes via both direct /admin/documents/{id} and returned downloadUrl.
	for _, resp := range []*http.Response{
		admin.get("/api/v1/admin/documents/" + docShared.ID),
		getRootPath(admin, vesselDocs[0].DownloadUrl),
	} {
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK || !bytes.Equal(body, sharedBytes) {
			t.Fatalf("binary download mismatch: status=%d err=%v len=%d", resp.StatusCode, err, len(body))
		}
	}

	// Verify auth gates: anon 401, customer 403, unreferenced/text-only 404, foreign glou 404.
	for _, path := range []string{
		"/api/v1/admin/users/" + boaterMemberID + "/documents",
		"/api/v1/admin/vessels/" + vessel.ID + "/documents",
		"/api/v1/admin/documents/" + docShared.ID,
	} {
		if c := status(t, anon.get(path)); c != http.StatusUnauthorized {
			t.Fatalf("anon GET %s: want 401, got %d", path, c)
		}
		if c := status(t, boater.get(path)); c != http.StatusForbidden {
			t.Fatalf("boater GET %s: want 403, got %d", path, c)
		}
		if c := status(t, glou.adminClient.get(path)); c != http.StatusNotFound {
			t.Fatalf("glou admin GET %s: want 404, got %d", path, c)
		}
	}
	if c := status(t, admin.get("/api/v1/admin/documents/"+docUnref.ID)); c != http.StatusNotFound {
		t.Fatalf("admin GET unreferenced doc: want 404, got %d", c)
	}
	if c := status(t, admin.get("/api/v1/admin/documents/"+docTextOnly.ID)); c != http.StatusNotFound {
		t.Fatalf("admin GET plain-text-only doc: want 404, got %d", c)
	}
}

// TestGH151Baseline_SelectedInvoicesPreviewAndSend verifies the #218/#239 baseline:
// preview exclusions send zero emails, dual scope refusal returns 400, send emails only eligible
// ptown recipients, resend window skips unless overridden, and foreign glou IDs leak nothing.
func TestGH151Baseline_SelectedInvoicesPreviewAndSend(t *testing.T) {
	e := setupMapAPI(t)
	glou := gh151SeedGlouTenant(t, e)
	ctx := context.Background()
	const ptown = "ptown"

	admin := gh151Login(t, e, ptown, e.adminEmail, e.adminPass)
	aliceUserID, _ := seedApiMember(t, e, e.tenantID, "inv-alice@ptown.test", "Alice Billing", "user")

	var phoneOnly struct {
		Person struct {
			ID string `json:"id"`
		} `json:"person"`
	}
	decodeStatus(t, admin.post("/api/v1/admin/people", obj("displayName", "No Email Pete", "phone", "508-555-0166")), http.StatusOK, &phoneOnly)

	// Seed a glou member with an open invoice in glou.
	glouHolderID, _ := seedApiMember(t, e, glou.tenantID, "inv-foreign@glou.test", "Glou Holder", "user")
	var glouInvID uuid.UUID
	if err := e.superPool.QueryRow(ctx,
		`INSERT INTO invoices (tenant_id, invoice_number, holder_user_id, status) VALUES ($1, 101, $2, 'open') RETURNING id`,
		glou.tenantID, glouHolderID,
	).Scan(&glouInvID); err != nil {
		t.Fatalf("seed glou invoice: %v", err)
	}
	if _, err := e.superPool.Exec(ctx,
		`INSERT INTO charges (tenant_id, holder_user_id, kind, invoice_id, description, amount_cents, gl_code, status)
		 VALUES ($1, $2, 'permit_fee', $3, 'Glou fee', 8000, '4000-GLOU', 'owed')`,
		glou.tenantID, glouHolderID, glouInvID); err != nil {
		t.Fatalf("seed glou charge: %v", err)
	}

	gl := glCodeID(t, admin, "6210-GH151")
	createInvoice := func(holderID string, cents int, sendNow bool) string {
		t.Helper()
		var inv struct {
			ID string `json:"id"`
		}
		decodeStatus(t, admin.post("/api/v1/admin/invoices", obj(
			"holderUserId", holderID,
			"sendEmail", sendNow,
			"lines", []any{obj("description", "Mooring fee", "amountCents", cents, "glCodeId", gl)},
		)), http.StatusOK, &inv)
		return inv.ID
	}

	_ = createInvoice(aliceUserID.String(), 10000, false)      // eligible unsent
	_ = createInvoice(aliceUserID.String(), 5000, true)        // recently sent
	paidID := createInvoice(aliceUserID.String(), 3000, false) // paid -> zero balance
	if c := status(t, admin.post("/api/v1/admin/invoices/"+paidID+"/record-payment", obj("method", "check", "reference", "CHK-1"))); c != http.StatusNoContent {
		t.Fatalf("record payment: want 204, got %d", c)
	}
	voidID := createInvoice(aliceUserID.String(), 4000, false) // voided
	if c := status(t, admin.post("/api/v1/admin/invoices/"+voidID+"/void", nil)); c != http.StatusNoContent {
		t.Fatalf("void invoice: want 204, got %d", c)
	}
	_ = createInvoice(phoneOnly.Person.ID, 7500, false) // missing email

	// Validation: providing both personIds and permitIds returns 400 on permitIds.
	var errResp api.ErrorResponse
	decodeStatus(t, admin.post("/api/v1/admin/invoices/send-selected/preview", obj(
		"personIds", []string{aliceUserID.String()},
		"permitIds", []string{uuid.NewString()},
	)), http.StatusBadRequest, &errResp)
	if errResp.Field == nil || *errResp.Field != "permitIds" {
		t.Fatalf("dual scope error field = %v, want permitIds", errResp.Field)
	}

	// Preview counts all categories accurately, excludes foreign glou ID, and sends 0 emails.
	aliceEmailsBefore := len(e.mail.to("inv-alice@ptown.test"))
	var preview api.SelectedInvoicesPreview
	decodeStatus(t, admin.post("/api/v1/admin/invoices/send-selected/preview", obj(
		"personIds", []string{aliceUserID.String(), phoneOnly.Person.ID, glouHolderID.String()},
	)), http.StatusOK, &preview)

	if preview.EligibleCount != 1 ||
		preview.UniqueRecipientCount != 1 ||
		preview.TotalBalanceCents != 10000 ||
		preview.ExcludedMissingEmailCount != 1 ||
		preview.ExcludedZeroBalanceCount != 1 ||
		preview.ExcludedVoidedCount != 1 ||
		preview.SkippedRecentlySentCount != 1 {
		t.Fatalf("unexpected invoice preview: %+v", preview)
	}
	if len(e.mail.to("inv-alice@ptown.test")) != aliceEmailsBefore || len(e.mail.to("inv-foreign@glou.test")) != 0 {
		t.Fatalf("preview sent unexpected email")
	}

	// Send delivers only the 1 eligible ptown invoice, skips recently sent, sends 0 to glou.
	var sendRes api.SendSelectedInvoicesResult
	decodeStatus(t, admin.post("/api/v1/admin/invoices/send-selected", obj(
		"personIds", []string{aliceUserID.String(), phoneOnly.Person.ID, glouHolderID.String()},
	)), http.StatusOK, &sendRes)

	if sendRes.Sent != 1 || sendRes.Skipped != 1 || sendRes.Failed != 0 || sendRes.NotEmailed != 1 || sendRes.ExcludedZeroBalance != 1 || sendRes.ExcludedVoided != 1 {
		t.Fatalf("unexpected invoice send result: %+v", sendRes)
	}
	if len(e.mail.to("inv-alice@ptown.test")) != aliceEmailsBefore+1 {
		t.Fatalf("expected +1 email to alice, got delta %d", len(e.mail.to("inv-alice@ptown.test"))-aliceEmailsBefore)
	}
	if len(e.mail.to("inv-foreign@glou.test")) != 0 {
		t.Fatalf("foreign glou boater received email unexpectedly")
	}

	// Immediate retry skips both open invoices; overrideResendWindow sends both.
	decodeStatus(t, admin.post("/api/v1/admin/invoices/send-selected", obj(
		"personIds", []string{aliceUserID.String()},
	)), http.StatusOK, &sendRes)
	if sendRes.Sent != 0 || sendRes.Skipped != 2 {
		t.Fatalf("immediate resend without override: want sent=0 skipped=2, got %+v", sendRes)
	}

	decodeStatus(t, admin.post("/api/v1/admin/invoices/send-selected", obj(
		"personIds", []string{aliceUserID.String()},
		"overrideResendWindow", true,
	)), http.StatusOK, &sendRes)
	if sendRes.Sent != 2 || sendRes.Skipped != 0 {
		t.Fatalf("resend with overrideResendWindow: want sent=2 skipped=0, got %+v", sendRes)
	}
}

// TestGH151Baseline_MooringTenuresAndStatusLock verifies the #232/#246 baseline:
// empty mooring tenures return current:null and history:[], direct status/tenure overrides return
// 400, physicalState updates cleanly, and auth/cross-tenant gates enforce 401/403/404.
func TestGH151Baseline_MooringTenuresAndStatusLock(t *testing.T) {
	e := setupMapAPI(t)
	glou := gh151SeedGlouTenant(t, e)
	const ptown = "ptown"

	admin := gh151Login(t, e, ptown, e.adminEmail, e.adminPass)
	anon := e.anon(t, ptown)
	_, _ = seedApiMember(t, e, e.tenantID, "boater-ten@ptown.test", "Boater Ten", "user")
	boater := gh151Login(t, e, ptown, "boater-ten@ptown.test", "testpassword12")

	var mPtown, mGlou api.Mooring
	decodeStatus(t, admin.post("/api/v1/admin/moorings", obj(
		"geom", geoPoint(-70.181, 42.051), "status", "available", "label", "B-TEN-1",
	)), http.StatusOK, &mPtown)
	decodeStatus(t, glou.adminClient.post("/api/v1/admin/moorings", obj(
		"geom", geoPoint(-70.661, 42.611), "status", "available", "label", "G-TEN-1",
	)), http.StatusOK, &mGlou)

	// Empty mooring returns current:null and non-nil empty history:[].
	resp := admin.get("/api/v1/admin/moorings/" + mPtown.Id.String() + "/tenures")
	rawBody, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET tenures: status=%d err=%v", resp.StatusCode, err)
	}
	var rawMap map[string]any
	if err := json.Unmarshal(rawBody, &rawMap); err != nil {
		t.Fatalf("unmarshal tenures JSON: %v", err)
	}
	if rawMap["current"] != nil {
		t.Fatalf("empty mooring current = %v, want null", rawMap["current"])
	}
	histSlice, ok := rawMap["history"].([]any)
	if !ok || len(histSlice) != 0 {
		t.Fatalf("empty mooring history = %#v, want non-nil empty array []", rawMap["history"])
	}

	// Direct status and tenure overrides are refused with 400 naming the field.
	for _, field := range []string{"status", "tenure"} {
		var errResp api.ErrorResponse
		decodeStatus(t, admin.put("/api/v1/admin/moorings/"+mPtown.Id.String(), obj(field, "assigned")), http.StatusBadRequest, &errResp)
		if errResp.Field == nil || *errResp.Field != field {
			t.Fatalf("PUT %s: want field=%q, got %+v", field, field, errResp)
		}
	}

	// Updating physicalState succeeds without changing derived tenure.
	if c := status(t, admin.put("/api/v1/admin/moorings/"+mPtown.Id.String(), obj("physicalState", "set_in_service"))); c != http.StatusNoContent {
		t.Fatalf("PUT physicalState: want 204, got %d", c)
	}
	var gotMooring api.Mooring
	decodeStatus(t, admin.get("/api/v1/admin/moorings/"+mPtown.Id.String()), http.StatusOK, &gotMooring)
	if gotMooring.PhysicalState != api.MooringPhysicalStateSetInService || gotMooring.Tenure != api.MooringTenureStateAvailable {
		t.Fatalf("unexpected mooring state after physicalState PUT: %+v", gotMooring)
	}

	// Auth and cross-tenant isolation gates.
	if c := status(t, anon.get("/api/v1/admin/moorings/"+mPtown.Id.String()+"/tenures")); c != http.StatusUnauthorized {
		t.Fatalf("anon GET tenures: want 401, got %d", c)
	}
	if c := status(t, boater.get("/api/v1/admin/moorings/"+mPtown.Id.String()+"/tenures")); c != http.StatusForbidden {
		t.Fatalf("boater GET tenures: want 403, got %d", c)
	}
	if c := status(t, admin.get("/api/v1/admin/moorings/"+mGlou.Id.String()+"/tenures")); c != http.StatusNotFound {
		t.Fatalf("ptown admin GET glou mooring tenures: want 404, got %d", c)
	}
	glouAdminAtPtown := *glou.adminClient
	glouAdminAtPtown.base = "http://harbor.app/" + ptown
	if c := status(t, glouAdminAtPtown.get("/api/v1/admin/moorings/"+mPtown.Id.String()+"/tenures")); c != http.StatusForbidden {
		t.Fatalf("glou admin on ptown GET tenures: want 403, got %d", c)
	}
}

// TestGH151Baseline_MooringLogbookCountsAndCursor verifies the #244 baseline:
// mooring-scoped list and counts parity, deduplication across direct column and subject tag,
// live since/sinceKey cursor progression, and zero cross-tenant leakage.
func TestGH151Baseline_MooringLogbookCountsAndCursor(t *testing.T) {
	e := setupMapAPI(t)
	glou := gh151SeedGlouTenant(t, e)
	ctx := context.Background()
	const ptown = "ptown"

	admin := gh151Login(t, e, ptown, e.adminEmail, e.adminPass)
	anon := e.anon(t, ptown)
	_, _ = seedApiMember(t, e, e.tenantID, "boater-log@ptown.test", "Boater Log", "user")
	boater := gh151Login(t, e, ptown, "boater-log@ptown.test", "testpassword12")

	var mPtown, mGlou api.Mooring
	decodeStatus(t, admin.post("/api/v1/admin/moorings", obj(
		"geom", geoPoint(-70.182, 42.052), "status", "available", "label", "B-LOG-1",
	)), http.StatusOK, &mPtown)
	decodeStatus(t, glou.adminClient.post("/api/v1/admin/moorings", obj(
		"geom", geoPoint(-70.662, 42.612), "status", "available", "label", "G-LOG-1",
	)), http.StatusOK, &mGlou)

	if _, err := e.superPool.Exec(ctx, `DELETE FROM activity_feed WHERE tenant_id IN ($1, $2)`, e.tenantID, glou.tenantID); err != nil {
		t.Fatalf("clear activity feed: %v", err)
	}

	record := func(tid uuid.UUID, ev feed.Event) {
		t.Helper()
		if err := e.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
			return feed.Record(ctx, q, tid, ev)
		}); err != nil {
			t.Fatalf("record feed %s: %v", ev.Kind, err)
		}
	}

	// 1) Direct mooring_id plus duplicate mooring tag -> must deduplicate to 1 row.
	record(e.tenantID, feed.Event{
		Kind:        "setup.harbor",
		ActorKind:   feed.ActorStaff,
		ActorUserID: &e.ownerID,
		MooringID:   &mPtown.Id,
		Subjects:    []feed.SubjectTag{{Kind: feed.SubjectMooring, ID: mPtown.Id}},
		Summary:     "Recorded mooring check 1",
	})
	// 2) Subject-tag-only row.
	record(e.tenantID, feed.Event{
		Kind:        "message.from_staff",
		ActorKind:   feed.ActorStaff,
		ActorUserID: &e.ownerID,
		Subjects:    []feed.SubjectTag{{Kind: feed.SubjectMooring, ID: mPtown.Id}},
		Summary:     "Tagged mooring message 2",
	})
	// 3) Cross-tenant glou row.
	record(glou.tenantID, feed.Event{
		Kind:        "setup.harbor",
		ActorKind:   feed.ActorStaff,
		ActorUserID: &glou.adminUserID,
		MooringID:   &mGlou.Id,
		Subjects:    []feed.SubjectTag{{Kind: feed.SubjectMooring, ID: mGlou.Id}},
		Summary:     "Gloucester confidential mooring event",
	})

	type activityPage struct {
		Items []struct {
			ID         int64     `json:"id"`
			Kind       string    `json:"kind"`
			Summary    string    `json:"summary"`
			RecordedAt time.Time `json:"recordedAt"`
		} `json:"items"`
		LatestRecordedAt time.Time `json:"latestRecordedAt"`
		NextSinceKey     *string   `json:"nextSinceKey"`
	}
	type countsResp struct {
		Counts map[string]int `json:"counts"`
	}

	// Verify list and counts parity for ptown mooring.
	var page activityPage
	decodeStatus(t, admin.get("/api/v1/admin/activity?"+url.Values{"mooring": {mPtown.Id.String()}}.Encode()), http.StatusOK, &page)
	if len(page.Items) != 2 {
		t.Fatalf("mooring activity items = %d, want 2: %+v", len(page.Items), page.Items)
	}
	var cnt countsResp
	decodeStatus(t, admin.get("/api/v1/admin/activity/counts?"+url.Values{"mooring": {mPtown.Id.String()}}.Encode()), http.StatusOK, &cnt)
	if cnt.Counts["setup"] != 1 || cnt.Counts["messages"] != 1 {
		t.Fatalf("mooring counts mismatch: %+v", cnt.Counts)
	}

	// Live cursor progression using since + sinceKey advances strictly past prior items.
	windowStart := page.LatestRecordedAt.Add(-5 * time.Minute)
	var liveInitial activityPage
	decodeStatus(t, admin.get("/api/v1/admin/activity?"+url.Values{
		"mooring": {mPtown.Id.String()},
		"since":   {windowStart.Format(time.RFC3339Nano)},
	}.Encode()), http.StatusOK, &liveInitial)
	if len(liveInitial.Items) != 2 {
		t.Fatalf("initial live poll items = %d, want 2", len(liveInitial.Items))
	}
	lastItem := liveInitial.Items[len(liveInitial.Items)-1]
	cursorKey := feed.FormatSinceKey(lastItem.RecordedAt, lastItem.ID)

	record(e.tenantID, feed.Event{
		Kind:        "setup.harbor",
		ActorKind:   feed.ActorStaff,
		ActorUserID: &e.ownerID,
		MooringID:   &mPtown.Id,
		Summary:     "Live mooring update 3",
	})

	var liveNext activityPage
	decodeStatus(t, admin.get("/api/v1/admin/activity?"+url.Values{
		"mooring":  {mPtown.Id.String()},
		"since":    {windowStart.Format(time.RFC3339Nano)},
		"sinceKey": {cursorKey},
	}.Encode()), http.StatusOK, &liveNext)
	if len(liveNext.Items) != 1 || liveNext.Items[0].Summary != "Live mooring update 3" {
		t.Fatalf("sinceKey live poll got %+v, want only Live mooring update 3", liveNext.Items)
	}

	// Cross-tenant isolation and auth gates.
	var foreignPage activityPage
	decodeStatus(t, admin.get("/api/v1/admin/activity?"+url.Values{"mooring": {mGlou.Id.String()}}.Encode()), http.StatusOK, &foreignPage)
	if len(foreignPage.Items) != 0 {
		t.Fatalf("foreign mooring activity leaked %d rows", len(foreignPage.Items))
	}
	var foreignCnt countsResp
	decodeStatus(t, admin.get("/api/v1/admin/activity/counts?"+url.Values{"mooring": {mGlou.Id.String()}}.Encode()), http.StatusOK, &foreignCnt)
	for cat, n := range foreignCnt.Counts {
		if n != 0 {
			t.Fatalf("foreign mooring counts leaked %s=%d", cat, n)
		}
	}
	if c := status(t, anon.get("/api/v1/admin/activity?mooring="+mPtown.Id.String())); c != http.StatusUnauthorized {
		t.Fatalf("anon GET activity: want 401, got %d", c)
	}
	if c := status(t, boater.get("/api/v1/admin/activity?mooring="+mPtown.Id.String())); c != http.StatusForbidden {
		t.Fatalf("boater GET activity: want 403, got %d", c)
	}
}

// TestGH151Baseline_BulkMooringInspectionsPartialSuccess verifies the #249/#255 baseline:
// shared defaults plus per-row overrides, partial success with non-leaking errors for removed,
// missing, and foreign glou moorings, batch 400 validation, and audit plus Logbook recording.
func TestGH151Baseline_BulkMooringInspectionsPartialSuccess(t *testing.T) {
	e := setupMapAPI(t)
	glou := gh151SeedGlouTenant(t, e)
	const ptown = "ptown"
	const bulkPath = "/api/v1/admin/moorings/inspections/bulk"

	admin := gh151Login(t, e, ptown, e.adminEmail, e.adminPass)
	anon := e.anon(t, ptown)
	_, _ = seedApiMember(t, e, e.tenantID, "boater-insp@ptown.test", "Boater Insp", "user")
	boater := gh151Login(t, e, ptown, "boater-insp@ptown.test", "testpassword12")

	var m1, m2, mRemoved, mUntouched, mGlou api.Mooring
	decodeStatus(t, admin.post("/api/v1/admin/moorings", obj("geom", geoPoint(-70.183, 42.053), "status", "available", "label", "INSP-1")), http.StatusOK, &m1)
	decodeStatus(t, admin.post("/api/v1/admin/moorings", obj("geom", geoPoint(-70.184, 42.054), "status", "available", "label", "INSP-2")), http.StatusOK, &m2)
	decodeStatus(t, admin.post("/api/v1/admin/moorings", obj("geom", geoPoint(-70.185, 42.055), "status", "available", "label", "INSP-REM")), http.StatusOK, &mRemoved)
	decodeStatus(t, admin.post("/api/v1/admin/moorings", obj("geom", geoPoint(-70.186, 42.056), "status", "available", "label", "INSP-UN")), http.StatusOK, &mUntouched)
	if c := status(t, admin.put("/api/v1/admin/moorings/"+mRemoved.Id.String(), obj("physicalState", "removed"))); c != http.StatusNoContent {
		t.Fatalf("mark mooring removed: want 204, got %d", c)
	}
	decodeStatus(t, glou.adminClient.post("/api/v1/admin/moorings", obj("geom", geoPoint(-70.663, 42.613), "status", "available", "label", "G-INSP-1")), http.StatusOK, &mGlou)

	// Auth gates.
	sample := obj("defaults", obj("inspectedAt", "2026-12-01", "inspectorName", "Diver Pat", "result", "pass"), "items", []any{obj("mooringId", m1.Id.String())})
	if c := status(t, anon.post(bulkPath, sample)); c != http.StatusUnauthorized {
		t.Fatalf("anon bulk inspect: want 401, got %d", c)
	}
	if c := status(t, boater.post(bulkPath, sample)); c != http.StatusForbidden {
		t.Fatalf("boater bulk inspect: want 403, got %d", c)
	}
	glouAdminAtPtown := *glou.adminClient
	glouAdminAtPtown.base = "http://harbor.app/" + ptown
	if c := status(t, glouAdminAtPtown.post(bulkPath, sample)); c != http.StatusForbidden {
		t.Fatalf("glou admin on ptown bulk inspect: want 403, got %d", c)
	}

	// Batch-level 400 validation: empty, duplicate, nil UUID.
	for name, body := range map[string]map[string]any{
		"empty":     obj("items", []any{}),
		"duplicate": obj("items", []any{obj("mooringId", m1.Id.String()), obj("mooringId", m1.Id.String())}),
		"nilUUID":   obj("items", []any{obj("mooringId", uuid.Nil.String())}),
	} {
		if c := status(t, admin.post(bulkPath, body)); c != http.StatusBadRequest {
			t.Fatalf("batch %s: want 400, got %d", name, c)
		}
	}

	// Partial success batch: 2 valid + 1 removed + 1 missing + 1 foreign glou mooring.
	var res api.BulkMooringInspectionsResponse
	decodeStatus(t, admin.post(bulkPath, obj(
		"defaults", obj(
			"inspectedAt", "2026-11-20",
			"inspectorName", "Diver Pat",
			"result", "pass",
			"notes", "Annual fall check",
		),
		"items", []any{
			obj("mooringId", m1.Id.String()),
			obj("mooringId", m2.Id.String(), "result", "needs_work", "notes", "Replace worn pennant"),
			obj("mooringId", mRemoved.Id.String()),
			obj("mooringId", uuid.NewString()),
			obj("mooringId", mGlou.Id.String()),
		},
	)), http.StatusOK, &res)

	if res.SavedCount != 2 || res.ErrorCount != 3 || len(res.Results) != 5 {
		t.Fatalf("unexpected bulk counts: %+v", res)
	}
	if res.Results[0].Status != api.Saved || res.Results[0].Inspection == nil || res.Results[0].Inspection.Result != api.MooringInspectionResultPass {
		t.Fatalf("result[0] mismatch: %+v", res.Results[0])
	}
	if res.Results[1].Status != api.Saved || res.Results[1].Inspection == nil || res.Results[1].Inspection.Result != api.MooringInspectionResultNeedsWork {
		t.Fatalf("result[1] mismatch: %+v", res.Results[1])
	}
	// Missing and foreign glou moorings must produce identical non-leaking errors.
	if res.Results[3].Status != api.Error || res.Results[4].Status != api.Error ||
		res.Results[3].Error == nil || res.Results[4].Error == nil || *res.Results[3].Error != *res.Results[4].Error {
		t.Fatalf("foreign mooring error leaked existence: missing=%+v foreign=%+v", res.Results[3], res.Results[4])
	}
	if res.Results[2].Status != api.Error {
		t.Fatalf("removed mooring should fail: %+v", res.Results[2])
	}

	// Untouched and removed moorings remain uninspected; saved moorings recorded audit + Logbook.
	for _, id := range []uuid.UUID{mUntouched.Id, mRemoved.Id} {
		var list api.MooringInspectionsResponse
		decodeStatus(t, admin.get("/api/v1/admin/moorings/"+id.String()+"/inspections"), http.StatusOK, &list)
		if len(list.Inspections) != 0 || list.Summary.Status != api.MooringInspectionStatusUninspected {
			t.Fatalf("mooring %s mutated unexpectedly: %+v", id, list)
		}
	}
	if got := gh151CountSQL(t, e, `SELECT count(*) FROM admin_audit_log WHERE tenant_id = $1 AND action = 'mooring.inspection.recorded'`, e.tenantID); got != 2 {
		t.Fatalf("expected 2 inspection audit rows, got %d", got)
	}
	if got := gh151CountSQL(t, e, `SELECT count(*) FROM activity_feed WHERE tenant_id = $1 AND kind = 'mooring.inspection_recorded'`, e.tenantID); got != 2 {
		t.Fatalf("expected 2 inspection Logbook rows, got %d", got)
	}
}

// TestGH151Baseline_WaitlistSeasonalRenewalUnavailableGate verifies the #478 baseline gate:
// GET /admin/waitlist/directory contains zero fabricated seasonal renewal fields on real entries,
// and nonexistent waitlist seasonal renewal routes answer 404 or 405.
func TestGH151Baseline_WaitlistSeasonalRenewalUnavailableGate(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	const ptown = "ptown"

	admin := gh151Login(t, e, ptown, e.adminEmail, e.adminPass)
	holderID, _ := seedApiMember(t, e, e.tenantID, "wl-holder@ptown.test", "Wanda Waiter", "user")

	var ptID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `SELECT id FROM permit_types WHERE tenant_id = $1 AND slug = 'mooring-permit'`, e.tenantID).Scan(&ptID); err != nil {
		t.Fatalf("lookup permit type: %v", err)
	}
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, waitlisted_at)
		VALUES ($1, $2, $3, 47801, 'waitlisted', '2026-01-15T10:00:00Z')`,
		e.tenantID, holderID, ptID); err != nil {
		t.Fatalf("seed waitlisted application: %v", err)
	}

	resp := admin.get("/api/v1/admin/waitlist/directory")
	rawBody, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /admin/waitlist/directory: status=%d err=%v", resp.StatusCode, err)
	}

	var rawPage map[string]any
	if err := json.Unmarshal(rawBody, &rawPage); err != nil {
		t.Fatalf("unmarshal waitlist directory JSON: %v", err)
	}
	items, ok := rawPage["items"].([]any)
	if !ok || len(items) == 0 {
		t.Fatalf("expected at least 1 waitlisted item to inspect, got %#v", rawPage["items"])
	}

	forbiddenKeys := []string{
		"thisSeason",
		"season",
		"seasonId",
		"renewed",
		"renewalStatus",
		"seasonalRenewal",
		"canRequestRenewal",
		"renewalEligible",
	}
	for _, k := range forbiddenKeys {
		if _, exists := rawPage[k]; exists {
			t.Fatalf("waitlist directory top-level payload fabricated forbidden seasonal key %q", k)
		}
	}
	for i, rawItem := range items {
		m, ok := rawItem.(map[string]any)
		if !ok {
			t.Fatalf("item[%d] is not a JSON object", i)
		}
		for _, k := range forbiddenKeys {
			if _, exists := m[k]; exists {
				t.Fatalf("waitlist directory item[%d] fabricated forbidden seasonal key %q: %+v", i, k, m)
			}
		}
	}

	// Nonexistent waitlist seasonal renewal routes must stay unavailable (404 or 405).
	for _, path := range []string{
		"/api/v1/admin/waitlist/request-renewal",
		"/api/v1/admin/waitlist/renewal/preview",
		"/api/v1/admin/waitlist/renewal",
		"/api/v1/admin/waitlists/request-renewal",
	} {
		c := status(t, admin.post(path, obj("applicationIds", []string{uuid.NewString()})))
		if c != http.StatusNotFound && c != http.StatusMethodNotAllowed {
			t.Fatalf("POST %s: want 404 or 405 while #478 is unavailable, got %d", path, c)
		}
	}
}
