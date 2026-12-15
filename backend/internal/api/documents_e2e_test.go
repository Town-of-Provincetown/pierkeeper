package api_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/documents"
)

// uploadDoc POSTs a multipart document with a chosen content-type (the allowlist key) + filename.
func uploadDoc(c *client, contentType, filename string, data []byte, fields map[string]string) *http.Response {
	return uploadTo(c, "/api/v1/documents", contentType, filename, data, fields)
}

// uploadTo POSTs a multipart `file` (and extra fields) to any path.
func uploadTo(c *client, path, contentType, filename string, data []byte, fields map[string]string) *http.Response {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, filename))
	h.Set("Content-Type", contentType)
	fw, err := mw.CreatePart(h)
	if err != nil {
		c.t.Fatalf("create part: %v", err)
	}
	_, _ = fw.Write(data)
	_ = mw.Close()
	req, _ := http.NewRequest(http.MethodPost, c.base+path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if c.csrf != "" {
		req.Header.Set("X-CSRF-Token", c.csrf)
	}
	c.extra(req)
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatalf("upload: %v", err)
	}
	return resp
}

// TestDocumentsE2E covers the documents core: upload (auth + size/type limits), owner download,
// stranger/unauth rejection, owner delete, and the finalize lock.
func TestDocumentsE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	ctx := context.Background()

	owner := e.client(t, ptown)
	owner.ensureCSRF()
	if r := owner.post("/api/v1/auth/register", obj("email", "owner@x.test", "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("register owner: %d", r.StatusCode)
	}

	pdf := []byte("%PDF-1.4 fake license bytes")

	// --- upload a PDF → 200 + Document JSON ---
	var doc struct {
		Id               string `json:"id"`
		OriginalFilename string `json:"originalFilename"`
		ContentType      string `json:"contentType"`
		SizeBytes        int64  `json:"sizeBytes"`
	}
	r := uploadDoc(owner, "application/pdf", "license.pdf", pdf, map[string]string{"expiryDate": "2030-01-01"})
	if r.StatusCode != 200 {
		t.Fatalf("upload: want 200, got %d", r.StatusCode)
	}
	decode(t, r, &doc)
	if doc.Id == "" || doc.ContentType != "application/pdf" || doc.SizeBytes != int64(len(pdf)) {
		t.Fatalf("upload result: %+v", doc)
	}

	// --- owner downloads → 200, bytes match ---
	dl := owner.get("/api/v1/documents/" + doc.Id)
	if dl.StatusCode != 200 {
		t.Fatalf("download: want 200, got %d", dl.StatusCode)
	}
	got, _ := io.ReadAll(dl.Body)
	dl.Body.Close()
	if !bytes.Equal(got, pdf) {
		t.Fatalf("downloaded bytes mismatch: got %q", got)
	}

	// --- a different boater (stranger) → 403; unauthenticated → 401 ---
	stranger := e.client(t, ptown)
	stranger.ensureCSRF()
	if rr := stranger.post("/api/v1/auth/register", obj("email", "stranger@x.test", "password", "supersecret12")); rr.StatusCode != 200 && rr.StatusCode != 201 {
		t.Fatalf("register stranger: %d", rr.StatusCode)
	}
	if rr := stranger.get("/api/v1/documents/" + doc.Id); rr.StatusCode != 403 {
		t.Fatalf("stranger download: want 403, got %d", rr.StatusCode)
	}
	anon := e.anon(t, ptown)
	if rr := anon.get("/api/v1/documents/" + doc.Id); rr.StatusCode != 401 {
		t.Fatalf("anon download: want 401, got %d", rr.StatusCode)
	}

	// --- stranger delete → 403; owner delete → 204; then download → 404 ---
	if rr := stranger.del("/api/v1/documents/" + doc.Id); rr.StatusCode != 403 {
		t.Fatalf("stranger delete: want 403, got %d", rr.StatusCode)
	}
	if rr := owner.del("/api/v1/documents/" + doc.Id); rr.StatusCode != 204 {
		t.Fatalf("owner delete: want 204, got %d", rr.StatusCode)
	}
	if rr := owner.get("/api/v1/documents/" + doc.Id); rr.StatusCode != 404 {
		t.Fatalf("download after delete: want 404, got %d", rr.StatusCode)
	}

	// --- finalized document can't be deleted (409) ---
	var doc2 struct {
		Id string `json:"id"`
	}
	decode(t, uploadDoc(owner, "image/png", "boat.png", []byte("\x89PNGfake"), nil), &doc2)
	if _, err := e.superPool.Exec(ctx, `UPDATE documents SET finalized_at = now() WHERE id = $1`, doc2.Id); err != nil {
		t.Fatalf("finalize: %v", err)
	}
	if rr := owner.del("/api/v1/documents/" + doc2.Id); rr.StatusCode != 409 {
		t.Fatalf("delete finalized: want 409, got %d", rr.StatusCode)
	}

	// --- disallowed content-type → 415 ---
	if rr := uploadDoc(owner, "text/plain", "notes.txt", []byte("hello"), nil); rr.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("text/plain upload: want 415, got %d", rr.StatusCode)
	}
}

// TestAdminDocumentReviewE2E covers the HM usage-link download: a non-admin is refused; an admin
// gets 404 for a document not referenced at their tenant (no leak) and 200 once one of the tenant's
// permits references it in its field_values.
func TestAdminDocumentReviewE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	ctx := context.Background()

	owner := e.client(t, ptown)
	owner.ensureCSRF()
	if r := owner.post("/api/v1/auth/register", obj("email", "docowner@x.test", "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("register owner: %d", r.StatusCode)
	}
	var doc struct {
		Id string `json:"id"`
	}
	decode(t, uploadDoc(owner, "application/pdf", "license.pdf", []byte("%PDF-1.4 cert"), nil), &doc)

	// --- a non-admin boater → 403 (RequireAdmin gate) ---
	if rr := owner.get("/api/v1/admin/documents/" + doc.Id); rr.StatusCode != 403 {
		t.Fatalf("non-admin admin-download: want 403, got %d", rr.StatusCode)
	}

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	// --- admin, document NOT referenced anywhere at the tenant → 404 (no leak) ---
	if rr := admin.get("/api/v1/admin/documents/" + doc.Id); rr.StatusCode != 404 {
		t.Fatalf("admin unreferenced download: want 404, got %d", rr.StatusCode)
	}

	// --- reference the document from one of the tenant's permits → admin download 200 ---
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_number, status, field_values)
		SELECT t.id, pt.id, u.id, 'DOC-TEST-1', 'active', jsonb_build_object('field', $1::text)
		FROM tenants t
		JOIN permit_types pt ON pt.tenant_id = t.id AND pt.spatial_mode = 'mooring'
		JOIN users u ON u.tenant_id = t.id
		WHERE t.slug = 'ptown'
		LIMIT 1`, doc.Id); err != nil {
		t.Fatalf("insert referencing permit: %v", err)
	}
	rr := admin.get("/api/v1/admin/documents/" + doc.Id)
	if rr.StatusCode != 200 {
		t.Fatalf("admin referenced download: want 200, got %d", rr.StatusCode)
	}
	rr.Body.Close()
}

func getRootPath(c *client, rootPath string) *http.Response {
	req, err := http.NewRequest(http.MethodGet, "http://harbor.app"+rootPath, nil)
	if err != nil {
		c.t.Fatalf("new request %s: %v", rootPath, err)
	}
	c.extra(req)
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatalf("GET %s: %v", rootPath, err)
	}
	return resp
}

// TestDocumentProjectionsE2E covers GET /documents/mine, GET /admin/users/{id}/documents,
// GET /admin/vessels/{id}/documents, and DocumentReferencedInTenant for profile documents:
//   - multi-record deduplication with every authorized source label
//   - insurance policy metadata attached only when authorized
//   - plain-text fields (including UUID strings in text fields) ignored
//   - 401/403/400/404 and strict cross-town / unreferenced isolation
func TestDocumentProjectionsE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	const ptown = "ptown"
	const glou = "glou"

	// Seed a second town (gloucester) + admin + permit type + profile fields.
	var glouTenantID string
	if err := e.superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug, name) VALUES ('glou', 'Gloucester') RETURNING id::text`,
	).Scan(&glouTenantID); err != nil {
		t.Fatalf("seed glou tenant: %v", err)
	}
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		SELECT $1::uuid, u.identity_id, u.email, 'admin', 'active'
		FROM users u WHERE u.id = $2`, glouTenantID, e.ownerID); err != nil {
		t.Fatalf("seed glou admin: %v", err)
	}
	var glouPermitTypeID string
	if err := e.superPool.QueryRow(ctx, `
		WITH g AS (
			INSERT INTO gl_codes (tenant_id, code) VALUES ($1::uuid, '5000-GLOU')
			ON CONFLICT (tenant_id, code) WHERE removed_at IS NULL DO UPDATE SET code = EXCLUDED.code RETURNING id
		)
		INSERT INTO permit_types (tenant_id, name, slug, description, price_cents, gl_code_id, active, billing_period, spatial_mode, requires_vessel)
		SELECT $1::uuid, 'Gloucester permit', 'glou-permit', '', 0, g.id, true, 'annual', 'none', false FROM g
		RETURNING id::text`, glouTenantID).Scan(&glouPermitTypeID); err != nil {
		t.Fatalf("seed glou permit type: %v", err)
	}

	adminPtown := e.client(t, ptown)
	adminPtown.ensureCSRF()
	if r := adminPtown.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("ptown admin login: %d", r.StatusCode)
	}
	adminGlou := e.client(t, glou)
	adminGlou.ensureCSRF()
	if r := adminGlou.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("glou admin login: %d", r.StatusCode)
	}

	// Register boater1 at ptown (also receives a membership in ptown and later in glou).
	const boater1Email = "proj-boater1@x.test"
	boater1 := e.client(t, ptown)
	boater1.ensureCSRF()
	if r := boater1.post("/api/v1/auth/register", obj("email", boater1Email, "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("register boater1: %d", r.StatusCode)
	}

	// Register boater2 (stranger) at ptown.
	boater2 := e.client(t, ptown)
	boater2.ensureCSRF()
	if r := boater2.post("/api/v1/auth/register", obj("email", "proj-boater2@x.test", "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("register boater2: %d", r.StatusCode)
	}

	// Add a document profile field + plain-text note field on ptown's profile schema.
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO profile_fields (tenant_id, field_key, label, field_type, requirement, options, position, built_in)
		VALUES
			($1, 'drivers_license', 'Drivers license', 'document', 'optional', '[]', 10, false),
			($1, 'plain_note', 'Plain note', 'text', 'optional', '[]', 11, false)`,
		e.tenantID); err != nil {
		t.Fatalf("insert profile fields: %v", err)
	}

	// Add a document field + text field to ptown's kayak vessel type.
	var kayakTypeID string
	if err := e.superPool.QueryRow(ctx, `
		SELECT id::text FROM vessel_types WHERE tenant_id = $1 AND slug = 'kayak'`, e.tenantID).Scan(&kayakTypeID); err != nil {
		t.Fatalf("lookup kayak vessel type: %v", err)
	}
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO vessel_type_fields (tenant_id, vessel_type_id, field_key, label, field_type, show, requirement, options, position, built_in)
		VALUES
			($1, $2::uuid, 'registration_doc', 'Registration doc', 'document', 'always', 'optional', '[]', 10, false),
			($1, $2::uuid, 'plain_hull_note', 'Plain hull note', 'text', 'always', 'optional', '[]', 11, false)`,
		e.tenantID, kayakTypeID); err != nil {
		t.Fatalf("insert vessel type fields: %v", err)
	}

	// Create a ptown permit type with a document field and a text field.
	var ptownPermitTypeID string
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO permit_types (tenant_id, name, slug, description, price_cents, gl_code_id, active, billing_period, spatial_mode, requires_vessel)
		SELECT $1, 'Harbor slip', 'harbor-slip', '', 0, g.id, true, 'annual', 'none', true
		FROM gl_codes g WHERE g.tenant_id = $1 LIMIT 1
		RETURNING id::text`, e.tenantID).Scan(&ptownPermitTypeID); err != nil {
		t.Fatalf("create ptown permit type: %v", err)
	}
	var appDocFieldID, appTextFieldID, permitDocFieldID string
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO permit_type_fields (tenant_id, permit_type_id, label, field_type, requirement, options, hm_assigned, position)
		VALUES ($1, $2::uuid, 'Application proof', 'document', 'optional', '[]', false, 0)
		RETURNING id::text`, e.tenantID, ptownPermitTypeID).Scan(&appDocFieldID); err != nil {
		t.Fatalf("create app doc field: %v", err)
	}
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO permit_type_fields (tenant_id, permit_type_id, label, field_type, requirement, options, hm_assigned, position)
		VALUES ($1, $2::uuid, 'Applicant text note', 'text', 'optional', '[]', false, 1)
		RETURNING id::text`, e.tenantID, ptownPermitTypeID).Scan(&appTextFieldID); err != nil {
		t.Fatalf("create app text field: %v", err)
	}
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO permit_type_fields (tenant_id, permit_type_id, label, field_type, requirement, options, hm_assigned, position)
		VALUES ($1, $2::uuid, 'Permit inspection', 'document', 'optional', '[]', true, 2)
		RETURNING id::text`, e.tenantID, ptownPermitTypeID).Scan(&permitDocFieldID); err != nil {
		t.Fatalf("create permit doc field: %v", err)
	}

	// Upload documents for boater1:
	// - docShared: referenced across profile, vessel, application, and permit (deduplicated!)
	// - docCert: attached to insurance policy linked to vessel1
	// - docArray: referenced in a multi-file array on vessel1
	// - docUnreferenced: uploaded, NEVER attached to any record
	// - docOtherTownOnly: referenced ONLY in glou (via glou-only vessel/app)
	// - docTextOnly: uploaded, and its UUID is placed ONLY inside a plain-text field (must be ignored by admin!)
	type uploadedDoc struct {
		Id string `json:"id"`
	}
	var docShared, docCert, docArray, docUnreferenced, docOtherTownOnly, docTextOnly uploadedDoc
	decode(t, uploadDoc(boater1, "application/pdf", "shared.pdf", []byte("%PDF-1.4 shared"), map[string]string{"expiryDate": "2031-05-01"}), &docShared)
	decode(t, uploadDoc(boater1, "application/pdf", "coi.pdf", []byte("%PDF-1.4 coi"), nil), &docCert)
	decode(t, uploadDoc(boater1, "image/png", "array-doc.png", []byte("\x89PNGarray"), nil), &docArray)
	decode(t, uploadDoc(boater1, "application/pdf", "unreferenced.pdf", []byte("%PDF-1.4 unref"), nil), &docUnreferenced)
	decode(t, uploadDoc(boater1, "application/pdf", "glou-only.pdf", []byte("%PDF-1.4 glou"), nil), &docOtherTownOnly)
	decode(t, uploadDoc(boater1, "application/pdf", "text-only.pdf", []byte("%PDF-1.4 textonly"), nil), &docTextOnly)

	// Upload a document for boater2 to test isolation.
	var docStranger uploadedDoc
	decode(t, uploadDoc(boater2, "application/pdf", "stranger.pdf", []byte("%PDF-1.4 stranger"), nil), &docStranger)

	// Create insurance policy for boater1 linked to docCert, plus an unlinked policy for docOtherTownOnly.
	var polLinked struct{ Id string }
	if r := boater1.post("/api/v1/insurance-policies", obj(
		"insuredName", "Boater One", "provider", "Harbor Mutual", "policyNumber", "HM-2026",
		"effectiveDate", "2026-01-01", "expiryDate", "2027-01-01", "liabilityLimitCents", 50000000,
		"documentId", docCert.Id,
	)); r.StatusCode != 200 {
		t.Fatalf("create linked policy: %d", r.StatusCode)
	} else {
		decode(t, r, &polLinked)
	}
	if r := boater1.post("/api/v1/insurance-policies", obj(
		"insuredName", "Boater One", "provider", "Gloucester Marine", "policyNumber", "GM-99",
		"expiryDate", "2028-06-01", "documentId", docOtherTownOnly.Id,
	)); r.StatusCode != 200 {
		t.Fatalf("create unlinked policy: %d", r.StatusCode)
	}

	// Save boater1's profile with docShared in drivers_license AND docTextOnly inside plain_note (text field!).
	if r := boater1.put("/api/v1/me/profile", obj("values", obj(
		"full_name", "Boater One",
		"mailing_address", obj("street", "1 Wharf Rd", "city", "Provincetown", "state", "MA", "zip", "02657"),
		"drivers_license", docShared.Id,
		"plain_note", docTextOnly.Id,
	))); r.StatusCode != 200 {
		t.Fatalf("save profile: %d", r.StatusCode)
	}

	// Create vessel1 in ptown referencing docShared, docArray (array!), docTextOnly in plain_hull_note, and polLinked.
	var vessel1 struct{ Id string }
	if r := boater1.post("/api/v1/vessels", obj(
		"vesselTypeId", kayakTypeID,
		"name", "Sea Breeze",
		"lengthFt", 14,
		"commercial", false,
		"insurancePolicyId", polLinked.Id,
		"fieldValues", obj(
			"registration_doc", []string{docShared.Id, docArray.Id},
			"plain_hull_note", docTextOnly.Id,
		),
	)); r.StatusCode != 200 {
		t.Fatalf("create vessel1: %d", r.StatusCode)
	} else {
		decode(t, r, &vessel1)
	}

	// Create vessel2 (registered ONLY at glou, never used at ptown).
	var glouKayakTypeID string
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO vessel_types (tenant_id, name, slug, position, built_in, active, insurance_show, insurance_required)
		VALUES ($1::uuid, 'Kayak', 'kayak', 0, true, true, 'always', 'optional') RETURNING id::text`, glouTenantID).Scan(&glouKayakTypeID); err != nil {
		t.Fatalf("seed glou vessel type: %v", err)
	}
	var boater1IdentityID string
	if err := e.superPool.QueryRow(ctx, `SELECT identity_id::text FROM identity_emails WHERE email = $1`, boater1Email).Scan(&boater1IdentityID); err != nil {
		t.Fatalf("lookup boater1 identity: %v", err)
	}
	var vesselGlouID string
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft, commercial, field_values)
		VALUES ($1::uuid, $2::uuid, $3::uuid, 'Kayak', 'kayak', 'Glou Boat', 12, false, jsonb_build_object('doc', $4::text))
		RETURNING id::text`, boater1IdentityID, glouTenantID, glouKayakTypeID, docOtherTownOnly.Id).Scan(&vesselGlouID); err != nil {
		t.Fatalf("seed glou vessel: %v", err)
	}
	if _, err := e.superPool.Exec(ctx, `INSERT INTO tenant_vessel_registrations (tenant_id, vessel_id) VALUES ($1::uuid, $2::uuid)`, glouTenantID, vesselGlouID); err != nil {
		t.Fatalf("register glou vessel: %v", err)
	}

	// Submit a ptown application with vessel1, docShared, and docTextOnly in appTextFieldID.
	var app1 struct{ Id string }
	if r := boater1.post("/api/v1/applications", obj(
		"permitTypeId", ptownPermitTypeID,
		"vesselId", vessel1.Id,
		"fieldValues", obj(
			appDocFieldID, docShared.Id,
			appTextFieldID, docTextOnly.Id,
		),
	)); r.StatusCode != 200 {
		t.Fatalf("submit ptown application: %d", r.StatusCode)
	} else {
		decode(t, r, &app1)
	}

	var boater1MemberPtown string
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM users WHERE tenant_id = $1 AND identity_id = $2::uuid`, e.tenantID, boater1IdentityID).Scan(&boater1MemberPtown); err != nil {
		t.Fatalf("lookup boater1 ptown member: %v", err)
	}

	// Grant the application -> creates permit1 referencing docShared in permitDocFieldID.
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id, permit_number, status, field_values)
		VALUES ($1, $2::uuid, $3::uuid, $4::uuid, 'M-14', 'active', jsonb_build_object($5::text, $6::text))`,
		e.tenantID, ptownPermitTypeID, app1.Id, boater1MemberPtown, permitDocFieldID, docShared.Id); err != nil {
		t.Fatalf("insert permit1: %v", err)
	}

	// Create a glou membership + application for boater1 using vessel1 at glou, referencing docOtherTownOnly,
	// so we verify glou's records never leak into ptown's /admin/vessels/{vessel1.Id}/documents or /admin/users/{id}/documents!
	var boater1MemberGlou string
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1::uuid, $2::uuid, $3, 'user', 'active') RETURNING id::text`,
		glouTenantID, boater1IdentityID, boater1Email).Scan(&boater1MemberGlou); err != nil {
		t.Fatalf("insert glou member: %v", err)
	}
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, vessel_id, field_values)
		VALUES ($1::uuid, $2::uuid, $3::uuid, 404, 'submitted', $4::uuid, jsonb_build_object('other', $5::text))`,
		glouTenantID, boater1MemberGlou, glouPermitTypeID, vessel1.Id, docOtherTownOnly.Id); err != nil {
		t.Fatalf("insert glou application: %v", err)
	}

	// --- 1. Auth & 404/400/403 gates ---
	anon := e.anon(t, ptown)
	if r := anon.get("/api/v1/documents/mine"); r.StatusCode != 401 {
		t.Fatalf("anon /documents/mine: want 401, got %d", r.StatusCode)
	}
	if r := anon.get("/api/v1/admin/users/" + boater1MemberPtown + "/documents"); r.StatusCode != 401 {
		t.Fatalf("anon /admin/users/{id}/documents: want 401, got %d", r.StatusCode)
	}
	if r := anon.get("/api/v1/admin/vessels/" + vessel1.Id + "/documents"); r.StatusCode != 401 {
		t.Fatalf("anon /admin/vessels/{id}/documents: want 401, got %d", r.StatusCode)
	}
	if r := boater1.get("/api/v1/admin/users/" + boater1MemberPtown + "/documents"); r.StatusCode != 403 {
		t.Fatalf("boater /admin/users/{id}/documents: want 403, got %d", r.StatusCode)
	}
	if r := boater1.get("/api/v1/admin/vessels/" + vessel1.Id + "/documents"); r.StatusCode != 403 {
		t.Fatalf("boater /admin/vessels/{id}/documents: want 403, got %d", r.StatusCode)
	}
	if r := adminPtown.get("/api/v1/admin/users/not-a-uuid/documents"); r.StatusCode != 400 {
		t.Fatalf("invalid user uuid: want 400, got %d", r.StatusCode)
	}
	if r := adminPtown.get("/api/v1/admin/vessels/not-a-uuid/documents"); r.StatusCode != 400 {
		t.Fatalf("invalid vessel uuid: want 400, got %d", r.StatusCode)
	}
	if r := adminPtown.get("/api/v1/admin/users/00000000-0000-0000-0000-000000000000/documents"); r.StatusCode != 400 {
		t.Fatalf("nil user uuid: want 400, got %d", r.StatusCode)
	} else {
		var errResp api.ErrorResponse
		decode(t, r, &errResp)
		if errResp.Field == nil || *errResp.Field != "id" {
			t.Fatalf("nil user uuid: want field=id, got %+v", errResp)
		}
	}
	if r := adminPtown.get("/api/v1/admin/users/11111111-1111-1111-1111-111111111111/documents"); r.StatusCode != 404 {
		t.Fatalf("missing user: want 404, got %d", r.StatusCode)
	}
	if r := adminPtown.get("/api/v1/admin/users/" + boater1MemberGlou + "/documents"); r.StatusCode != 404 {
		t.Fatalf("cross-town user id: want 404, got %d", r.StatusCode)
	}
	if r := adminPtown.get("/api/v1/admin/vessels/00000000-0000-0000-0000-000000000000/documents"); r.StatusCode != 400 {
		t.Fatalf("nil vessel uuid: want 400, got %d", r.StatusCode)
	} else {
		var errResp api.ErrorResponse
		decode(t, r, &errResp)
		if errResp.Field == nil || *errResp.Field != "id" {
			t.Fatalf("nil vessel uuid: want field=id, got %+v", errResp)
		}
	}
	if r := adminPtown.get("/api/v1/admin/vessels/11111111-1111-1111-1111-111111111111/documents"); r.StatusCode != 404 {
		t.Fatalf("missing vessel: want 404, got %d", r.StatusCode)
	}
	if r := adminPtown.get("/api/v1/admin/vessels/" + vesselGlouID + "/documents"); r.StatusCode != 404 {
		t.Fatalf("unused cross-town vessel: want 404, got %d", r.StatusCode)
	}

	// --- 2. GET /documents/mine: deduplication, all owned docs, insurance metadata, downloadUrl ---
	var mine []api.DocumentEvidenceItem
	rMine := boater1.get("/api/v1/documents/mine")
	if rMine.StatusCode != 200 {
		t.Fatalf("GET /documents/mine: want 200, got %d", rMine.StatusCode)
	}
	decode(t, rMine, &mine)

	byID := map[string]api.DocumentEvidenceItem{}
	for _, item := range mine {
		idStr := item.Id.String()
		if _, dup := byID[idStr]; dup {
			t.Fatalf("duplicate document %s in /documents/mine", idStr)
		}
		byID[idStr] = item
	}
	if len(mine) != 6 {
		t.Fatalf("expected 6 owned documents in /documents/mine, got %d", len(mine))
	}
	if _, leaked := byID[docStranger.Id]; leaked {
		t.Fatalf("stranger document leaked into /documents/mine")
	}

	// Verify docShared has all 4 record sources (profile, vessel, application, permit) and NO upload fallback.
	sharedItem := byID[docShared.Id]
	if sharedItem.Filename != "shared.pdf" || sharedItem.ExpiryDate == nil || *sharedItem.ExpiryDate != "2031-05-01" {
		t.Fatalf("unexpected sharedItem metadata: %+v", sharedItem)
	}
	if len(sharedItem.Sources) != 4 {
		t.Fatalf("expected 4 deduplicated sources on docShared, got %d: %+v", len(sharedItem.Sources), sharedItem.Sources)
	}
	wantKinds := map[api.DocumentEvidenceSourceKind]bool{
		api.DocumentEvidenceSourceKindProfile: true, api.DocumentEvidenceSourceKindVessel: true, api.DocumentEvidenceSourceKindApplication: true, api.DocumentEvidenceSourceKindPermit: true,
	}
	for _, s := range sharedItem.Sources {
		if !wantKinds[s.Kind] {
			t.Fatalf("unexpected source kind %q on docShared", s.Kind)
		}
		delete(wantKinds, s.Kind)
	}
	if len(wantKinds) != 0 {
		t.Fatalf("missing source kinds on docShared: %v", wantKinds)
	}
	dlShared := getRootPath(boater1, sharedItem.DownloadUrl)
	if dlShared.StatusCode != 200 {
		t.Fatalf("download via downloadUrl (%s): want 200, got %d", sharedItem.DownloadUrl, dlShared.StatusCode)
	}
	dlShared.Body.Close()

	// Verify docCert carries insurancePolicy metadata.
	certItem := byID[docCert.Id]
	if certItem.InsurancePolicy == nil || certItem.InsurancePolicy.Provider != "Harbor Mutual" ||
		certItem.InsurancePolicy.PolicyNumber != "HM-2026" ||
		certItem.InsurancePolicy.ExpiryDate == nil || *certItem.InsurancePolicy.ExpiryDate != "2027-01-01" ||
		certItem.InsurancePolicy.LiabilityLimitCents == nil || *certItem.InsurancePolicy.LiabilityLimitCents != 50000000 {
		t.Fatalf("unexpected insurance metadata on docCert: %+v", certItem.InsurancePolicy)
	}

	// Verify unreferenced upload has upload source.
	unrefItem := byID[docUnreferenced.Id]
	if len(unrefItem.Sources) != 1 || unrefItem.Sources[0].Kind != api.DocumentEvidenceSourceKindUpload {
		t.Fatalf("expected single upload source for unreferenced doc, got %+v", unrefItem.Sources)
	}

	// --- 3. GET /admin/users/{id}/documents & GET /admin/documents/{id} for profile docs ---
	var adminUserDocs []api.DocumentEvidenceItem
	rAdminUser := adminPtown.get("/api/v1/admin/users/" + boater1MemberPtown + "/documents")
	if rAdminUser.StatusCode != 200 {
		t.Fatalf("GET /admin/users/{id}/documents: want 200, got %d", rAdminUser.StatusCode)
	}
	decode(t, rAdminUser, &adminUserDocs)

	adminByID := map[string]api.DocumentEvidenceItem{}
	for _, item := range adminUserDocs {
		idStr := item.Id.String()
		if _, dup := adminByID[idStr]; dup {
			t.Fatalf("duplicate document %s in /admin/users/{id}/documents", idStr)
		}
		adminByID[idStr] = item
	}
	// Expect ONLY docShared, docCert, docArray (NOT docUnreferenced, NOT docOtherTownOnly, NOT docTextOnly).
	if len(adminUserDocs) != 3 {
		t.Fatalf("expected 3 authorized docs for ptown user, got %d: %+v", len(adminUserDocs), adminUserDocs)
	}
	for _, forbidden := range []string{docUnreferenced.Id, docOtherTownOnly.Id, docTextOnly.Id, docStranger.Id} {
		if _, ok := adminByID[forbidden]; ok {
			t.Fatalf("unauthorized document %s leaked to ptown admin user projection", forbidden)
		}
	}
	if adminByID[docCert.Id].InsurancePolicy == nil || adminByID[docCert.Id].InsurancePolicy.Provider != "Harbor Mutual" {
		t.Fatalf("expected Harbor Mutual insurance metadata in admin user projection: %+v", adminByID[docCert.Id].InsurancePolicy)
	}
	if len(adminByID[docShared.Id].Sources) != 4 {
		t.Fatalf("expected 4 deduplicated sources in admin user projection, got %+v", adminByID[docShared.Id].Sources)
	}
	dlAdmin := getRootPath(adminPtown, adminByID[docShared.Id].DownloadUrl)
	if dlAdmin.StatusCode != 200 {
		t.Fatalf("admin download via downloadUrl (%s): want 200, got %d", adminByID[docShared.Id].DownloadUrl, dlAdmin.StatusCode)
	}
	dlAdmin.Body.Close()

	// --- 4. GET /admin/documents/{id} works for a profile-only document in THIS town, 404 in a non-member town ---
	var docProfileOnly uploadedDoc
	decode(t, uploadDoc(boater1, "application/pdf", "profile-only.pdf", []byte("%PDF-1.4 prof"), nil), &docProfileOnly)
	if r := boater1.put("/api/v1/me/profile", obj("values", obj(
		"drivers_license", docProfileOnly.Id,
	))); r.StatusCode != 200 {
		t.Fatalf("save profile-only doc: %d", r.StatusCode)
	}
	if r := adminPtown.get("/api/v1/admin/documents/" + docProfileOnly.Id); r.StatusCode != 200 {
		t.Fatalf("ptown admin download of member profile doc: want 200, got %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	// Remove boater1's glou membership and create a third town where boater1 is NOT a member: admin there must get 404!
	var thirdTenantID string
	if err := e.superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('wellfleet', 'Wellfleet') RETURNING id::text`).Scan(&thirdTenantID); err != nil {
		t.Fatalf("seed wellfleet: %v", err)
	}
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		SELECT $1::uuid, u.identity_id, u.email, 'admin', 'active' FROM users u WHERE u.id = $2`,
		thirdTenantID, e.ownerID); err != nil {
		t.Fatalf("seed wellfleet admin: %v", err)
	}
	adminWellfleet := e.client(t, "wellfleet")
	adminWellfleet.ensureCSRF()
	if r := adminWellfleet.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("wellfleet admin login: %d", r.StatusCode)
	}
	if r := adminWellfleet.get("/api/v1/admin/documents/" + docProfileOnly.Id); r.StatusCode != 404 {
		t.Fatalf("non-member town admin download of global profile doc: want 404, got %d", r.StatusCode)
	}

	// --- 5. GET /admin/vessels/{id}/documents ---
	var adminVesselDocs []api.DocumentEvidenceItem
	rAdminVessel := adminPtown.get("/api/v1/admin/vessels/" + vessel1.Id + "/documents")
	if rAdminVessel.StatusCode != 200 {
		t.Fatalf("GET /admin/vessels/{id}/documents: want 200, got %d", rAdminVessel.StatusCode)
	}
	decode(t, rAdminVessel, &adminVesselDocs)
	vesselByID := map[string]api.DocumentEvidenceItem{}
	for _, item := range adminVesselDocs {
		idStr := item.Id.String()
		if _, dup := vesselByID[idStr]; dup {
			t.Fatalf("duplicate document %s in /admin/vessels/{id}/documents", idStr)
		}
		vesselByID[idStr] = item
	}
	// Expect docShared (vessel + application + permit), docCert (insurance), docArray (vessel).
	// NEVER docOtherTownOnly (glou application on vessel1), docProfileOnly, docUnreferenced, or docTextOnly.
	if len(adminVesselDocs) != 3 {
		t.Fatalf("expected 3 authorized docs for vessel1 in ptown, got %d: %+v", len(adminVesselDocs), adminVesselDocs)
	}
	if len(vesselByID[docShared.Id].Sources) != 3 {
		t.Fatalf("expected 3 deduplicated sources (vessel, application, permit) on vessel1 docShared, got %+v", vesselByID[docShared.Id].Sources)
	}
	for _, forbidden := range []string{docOtherTownOnly.Id, docProfileOnly.Id, docUnreferenced.Id, docTextOnly.Id} {
		if _, ok := vesselByID[forbidden]; ok {
			t.Fatalf("unauthorized document %s leaked into /admin/vessels/{id}/documents", forbidden)
		}
	}
	if vesselByID[docCert.Id].InsurancePolicy == nil || vesselByID[docCert.Id].InsurancePolicy.Provider != "Harbor Mutual" {
		t.Fatalf("expected insurance metadata in vessel projection: %+v", vesselByID[docCert.Id].InsurancePolicy)
	}

	// --- 6. Removing vessel1 hides it from /documents/mine vessel sources, while admin still sees it ---
	if r := boater1.del("/api/v1/vessels/" + vessel1.Id); r.StatusCode != 204 {
		t.Fatalf("remove vessel1: want 204, got %d", r.StatusCode)
	}
	var mineAfterRemove []api.DocumentEvidenceItem
	decode(t, boater1.get("/api/v1/documents/mine"), &mineAfterRemove)
	for _, item := range mineAfterRemove {
		if item.Id.String() == docArray.Id {
			if len(item.Sources) != 1 || item.Sources[0].Kind != api.DocumentEvidenceSourceKindUpload {
				t.Fatalf("expected docArray to fall back to upload after vessel removal, got %+v", item.Sources)
			}
		}
	}
	if r := adminPtown.get("/api/v1/admin/vessels/" + vessel1.Id + "/documents"); r.StatusCode != 200 {
		t.Fatalf("removed vessel still readable by admin: want 200, got %d", r.StatusCode)
	}

	// --- 7. Challenger security regressions: cross-tenant/deleted plain-text fields and cross-identity application refs ---
	// (a) Town B (glou) admin viewing vessel1 (created in ptown, used in glou) must NOT see ptown's
	// plain_hull_note text field holding docTextOnly.Id (vtf.field_type = 'document' only, never NULL).
	var glouVesselDocs []api.DocumentEvidenceItem
	rGlouVessel := adminGlou.get("/api/v1/admin/vessels/" + vessel1.Id + "/documents")
	if rGlouVessel.StatusCode != 200 {
		t.Fatalf("glou admin vessel1 documents: want 200, got %d", rGlouVessel.StatusCode)
	}
	decode(t, rGlouVessel, &glouVesselDocs)
	for _, it := range glouVesselDocs {
		if it.Id.String() == docTextOnly.Id {
			t.Fatalf("cross-town vessel text field leaked docTextOnly into glou /admin/vessels/{id}/documents")
		}
	}
	var glouUserDocs []api.DocumentEvidenceItem
	rGlouUser := adminGlou.get("/api/v1/admin/users/" + boater1MemberGlou + "/documents")
	if rGlouUser.StatusCode != 200 {
		t.Fatalf("glou admin user documents: want 200, got %d", rGlouUser.StatusCode)
	}
	decode(t, rGlouUser, &glouUserDocs)
	for _, it := range glouUserDocs {
		if it.Id.String() == docTextOnly.Id {
			t.Fatalf("cross-town vessel/profile text field leaked docTextOnly into glou /admin/users/{id}/documents")
		}
	}
	if r := adminGlou.get("/api/v1/admin/documents/" + docTextOnly.Id); r.StatusCode != 404 {
		t.Fatalf("cross-town download of vessel/profile text-field UUID: want 404, got %d", r.StatusCode)
	}

	// (b) Deleted or cross-town profile_fields plain-text field holding a document UUID is NOT exposed.
	if _, err := e.superPool.Exec(ctx, `
		UPDATE identities SET profile_values = profile_values || jsonb_build_object('deleted_text_key', $2::text)
		WHERE id = $1::uuid`, boater1IdentityID, docTextOnly.Id); err != nil {
		t.Fatalf("set deleted_text_key on profile_values: %v", err)
	}
	var ptownUserDocsAfterProfile []api.DocumentEvidenceItem
	decode(t, adminPtown.get("/api/v1/admin/users/"+boater1MemberPtown+"/documents"), &ptownUserDocsAfterProfile)
	for _, it := range ptownUserDocsAfterProfile {
		if it.Id.String() == docTextOnly.Id {
			t.Fatalf("deleted/unknown profile field leaked docTextOnly into /admin/users/{id}/documents")
		}
	}
	if r := adminPtown.get("/api/v1/admin/documents/" + docTextOnly.Id); r.StatusCode != 404 {
		t.Fatalf("deleted/unknown profile field download: want 404, got %d", r.StatusCode)
	}

	// (c) Town A application fieldValues referencing a Town B victim's document UUID (even under
	// a document field or unknown key) does NOT expose it on /admin/users/{id}/documents or /admin/documents/{id}.
	var ptownNonePermitTypeID string
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO permit_types (tenant_id, name, slug, description, price_cents, gl_code_id, active, billing_period, spatial_mode, requires_vessel)
		SELECT $1, 'General pass', 'general-pass', '', 0, g.id, true, 'annual', 'none', false
		FROM gl_codes g WHERE g.tenant_id = $1 LIMIT 1
		RETURNING id::text`, e.tenantID).Scan(&ptownNonePermitTypeID); err != nil {
		t.Fatalf("create ptown none permit type: %v", err)
	}
	var ptownNoneDocFieldID string
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO permit_type_fields (tenant_id, permit_type_id, label, field_type, requirement, options, hm_assigned, position)
		VALUES ($1, $2::uuid, 'Evidence file', 'document', 'optional', '[]', false, 0)
		RETURNING id::text`, e.tenantID, ptownNonePermitTypeID).Scan(&ptownNoneDocFieldID); err != nil {
		t.Fatalf("create ptown none doc field: %v", err)
	}
	if r := boater1.post("/api/v1/applications", obj(
		"permitTypeId", ptownNonePermitTypeID,
		"fieldValues", obj(
			ptownNoneDocFieldID, docStranger.Id,
			"unknown_key", docStranger.Id,
		),
	)); r.StatusCode != 200 {
		t.Fatalf("submit cross-identity doc ref application: %d", r.StatusCode)
	}
	var ptownUserDocsAfterAttack []api.DocumentEvidenceItem
	decode(t, adminPtown.get("/api/v1/admin/users/"+boater1MemberPtown+"/documents"), &ptownUserDocsAfterAttack)
	for _, it := range ptownUserDocsAfterAttack {
		if it.Id.String() == docStranger.Id {
			t.Fatalf("foreign victim docStranger leaked via application fieldValues into /admin/users/{id}/documents")
		}
	}
	if r := adminPtown.get("/api/v1/admin/documents/" + docStranger.Id); r.StatusCode != 404 {
		t.Fatalf("foreign victim docStranger leaked via /admin/documents/{id}: want 404, got %d", r.StatusCode)
	}
}

// TestDocumentCheckE2E covers POST /documents/{id}/check:
//   - 401 unauthenticated, 400 invalid body, 403 foreign customer, 404 missing/cross-tenant
//   - unconfigured checker skips cleanly (200 status="skipped")
//   - owner check ok & warning with fieldLabel + instructions
//   - admin check allowed for staff-uploaded customer docs and tenant-referenced docs, denied (404) cross-tenant
func TestDocumentCheckE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	const ptown = "ptown"
	const glou = "glou"

	// Seed second town + admin.
	var glouTenantID string
	if err := e.superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug, name) VALUES ('glou', 'Gloucester') RETURNING id::text`,
	).Scan(&glouTenantID); err != nil {
		t.Fatalf("seed glou tenant: %v", err)
	}
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		SELECT $1::uuid, u.identity_id, u.email, 'admin', 'active'
		FROM users u WHERE u.id = $2`, glouTenantID, e.ownerID); err != nil {
		t.Fatalf("seed glou admin: %v", err)
	}

	adminPtown := e.client(t, ptown)
	adminPtown.ensureCSRF()
	if r := adminPtown.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("ptown admin login: %d", r.StatusCode)
	}
	adminGlou := e.client(t, glou)
	adminGlou.ensureCSRF()
	if r := adminGlou.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("glou admin login: %d", r.StatusCode)
	}

	owner := e.client(t, ptown)
	owner.ensureCSRF()
	if r := owner.post("/api/v1/auth/register", obj("email", "check-owner@x.test", "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("register owner: %d", r.StatusCode)
	}
	stranger := e.client(t, ptown)
	stranger.ensureCSRF()
	if r := stranger.post("/api/v1/auth/register", obj("email", "check-stranger@x.test", "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("register stranger: %d", r.StatusCode)
	}

	// Ensure owner has an active membership in ptown so admin staff upload can target them.
	var ownerMemberID string
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		SELECT $1, ie.identity_id, ie.email, 'user', 'active' FROM identity_emails ie WHERE ie.email = 'check-owner@x.test'
		RETURNING id::text`, e.tenantID).Scan(&ownerMemberID); err != nil {
		t.Fatalf("create owner member: %v", err)
	}

	// Upload an owner JPEG document.
	var doc struct {
		Id string `json:"id"`
	}
	decode(t, uploadDoc(owner, "image/jpeg", "license.jpg", extractCertJPEG, nil), &doc)

	// 1. Unauthenticated -> 401.
	anon := e.anon(t, ptown)
	anon.ensureCSRF()
	if r := anon.post("/api/v1/documents/"+doc.Id+"/check", obj("fieldLabel", "Driver's license")); r.StatusCode != 401 {
		t.Fatalf("anon check: want 401, got %d", r.StatusCode)
	}

	// 2. Unconfigured checker (nil) -> 200 status="skipped".
	e.srv.SetDocumentChecker(nil)
	rSkip := owner.post("/api/v1/documents/"+doc.Id+"/check", obj("fieldLabel", "Driver's license"))
	if rSkip.StatusCode != 200 {
		t.Fatalf("unconfigured check: want 200, got %d", rSkip.StatusCode)
	}
	var skipRes api.DocumentCheckResult
	decode(t, rSkip, &skipRes)
	if skipRes.Status != api.DocumentCheckResultStatusSkipped || len(skipRes.Warnings) != 0 || len(skipRes.Suggestions) != 0 {
		t.Fatalf("unexpected skipped result: %+v", skipRes)
	}

	// 3. Configure FakeChecker -> owner check ok & warning.
	summary := "Clear driver's license photo."
	fake := &documents.FakeChecker{
		Result: documents.CheckResult{
			Status:  documents.CheckStatusOK,
			Summary: &summary,
		},
	}
	e.srv.SetDocumentChecker(fake)

	rOK := owner.post("/api/v1/documents/"+doc.Id+"/check", obj(
		"fieldLabel", "Driver's license",
		"instructions", "Upload the front of your license.",
	))
	if rOK.StatusCode != 200 {
		t.Fatalf("owner check ok: want 200, got %d", rOK.StatusCode)
	}
	var okRes api.DocumentCheckResult
	decode(t, rOK, &okRes)
	if okRes.Status != api.DocumentCheckResultStatusOk || okRes.Summary == nil || *okRes.Summary != summary {
		t.Fatalf("unexpected ok result: %+v", okRes)
	}
	if fake.Calls != 1 || fake.LastInput.FieldLabel != "Driver's license" || fake.LastInput.Instructions != "Upload the front of your license." {
		t.Fatalf("unexpected checker input: calls=%d input=%+v", fake.Calls, fake.LastInput)
	}

	fake.Result = documents.CheckResult{
		Status:      documents.CheckStatusWarning,
		Warnings:    []string{"The photo is too blurry to read."},
		Suggestions: []string{"Take a clearer photo in brighter light."},
	}
	rWarn := owner.post("/api/v1/documents/"+doc.Id+"/check", obj("fieldLabel", "Driver's license"))
	if rWarn.StatusCode != 200 {
		t.Fatalf("owner check warning: want 200, got %d", rWarn.StatusCode)
	}
	var warnRes api.DocumentCheckResult
	decode(t, rWarn, &warnRes)
	if warnRes.Status != api.DocumentCheckResultStatusWarning || len(warnRes.Warnings) != 1 || len(warnRes.Suggestions) != 1 {
		t.Fatalf("unexpected warning result: %+v", warnRes)
	}

	// 4. Empty fieldLabel -> 400 ErrorResponse { field: "fieldLabel" }; missing doc -> 404.
	rBad := owner.post("/api/v1/documents/"+doc.Id+"/check", obj("fieldLabel", "   "))
	if rBad.StatusCode != 400 {
		t.Fatalf("empty fieldLabel: want 400, got %d", rBad.StatusCode)
	}
	var errResp api.ErrorResponse
	decode(t, rBad, &errResp)
	if errResp.Field == nil || *errResp.Field != "fieldLabel" {
		t.Fatalf("empty fieldLabel field: want fieldLabel, got %+v", errResp)
	}
	if r := owner.post("/api/v1/documents/11111111-1111-1111-1111-111111111111/check", obj("fieldLabel", "License")); r.StatusCode != 404 {
		t.Fatalf("missing doc: want 404, got %d", r.StatusCode)
	}

	// 5. Foreign customer -> 403; unreferenced doc checked by ptown or glou admin -> 404.
	if r := stranger.post("/api/v1/documents/"+doc.Id+"/check", obj("fieldLabel", "License")); r.StatusCode != 403 {
		t.Fatalf("stranger check: want 403, got %d", r.StatusCode)
	}
	if r := adminPtown.post("/api/v1/documents/"+doc.Id+"/check", obj("fieldLabel", "License")); r.StatusCode != 404 {
		t.Fatalf("ptown admin unreferenced doc check: want 404, got %d", r.StatusCode)
	}
	if r := adminGlou.post("/api/v1/documents/"+doc.Id+"/check", obj("fieldLabel", "License")); r.StatusCode != 404 {
		t.Fatalf("glou admin unreferenced doc check: want 404, got %d", r.StatusCode)
	}

	// 6. Staff upload for customer in ptown -> ptown admin can check (200), glou admin gets 404!
	var staffDoc struct {
		Id string `json:"id"`
	}
	rStaffUp := uploadTo(adminPtown, "/api/v1/admin/users/"+ownerMemberID+"/documents", "image/jpeg", "reg.jpg", extractCertJPEG, nil)
	if rStaffUp.StatusCode != 200 {
		t.Fatalf("staff upload: want 200, got %d", rStaffUp.StatusCode)
	}
	decode(t, rStaffUp, &staffDoc)
	fake.Result = documents.CheckResult{Status: documents.CheckStatusOK}
	if r := adminPtown.post("/api/v1/documents/"+staffDoc.Id+"/check", obj("fieldLabel", "Registration")); r.StatusCode != 200 {
		t.Fatalf("ptown admin staff-uploaded doc check: want 200, got %d", r.StatusCode)
	}
	if r := adminGlou.post("/api/v1/documents/"+staffDoc.Id+"/check", obj("fieldLabel", "Registration")); r.StatusCode != 404 {
		t.Fatalf("glou admin cross-tenant doc check: want 404, got %d", r.StatusCode)
	}

	// 7. Referenced document in ptown -> ptown admin can check (200), glou admin still gets 404!
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_number, status, field_values)
		SELECT $1, pt.id, $2::uuid, 'CHK-1', 'active', jsonb_build_object('field', $3::text)
		FROM permit_types pt WHERE pt.tenant_id = $1 AND pt.spatial_mode = 'mooring' LIMIT 1`,
		e.tenantID, ownerMemberID, doc.Id); err != nil {
		t.Fatalf("insert referencing permit: %v", err)
	}
	if r := adminPtown.post("/api/v1/documents/"+doc.Id+"/check", obj("fieldLabel", "Driver's license")); r.StatusCode != 200 {
		t.Fatalf("ptown admin referenced doc check: want 200, got %d", r.StatusCode)
	}
	if r := adminGlou.post("/api/v1/documents/"+doc.Id+"/check", obj("fieldLabel", "Driver's license")); r.StatusCode != 404 {
		t.Fatalf("glou admin cross-tenant referenced doc check: want 404, got %d", r.StatusCode)
	}
}

// TestSoftDeleteAndRestoreDocumentsE2E verifies:
//   - DELETE /documents/{id} sets removed_at and preserves the stored file
//   - active lists, downloads, checks, and attach pickers/validators hide removed documents
//   - historical admin usage-links stay readable
//   - owners view and restore removed documents via GET /documents/mine?archived=true and POST /documents/{id}/restore
//   - other users cannot read or restore another owner's archived documents
func TestSoftDeleteAndRestoreDocumentsE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	const ptown = "ptown"

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	owner := e.client(t, ptown)
	owner.ensureCSRF()
	if r := owner.post("/api/v1/auth/register", obj("email", "softdoc-owner@x.test", "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("register owner: %d", r.StatusCode)
	}
	e.giveRecord(t, "softdoc-owner@x.test")

	stranger := e.client(t, ptown)
	stranger.ensureCSRF()
	if r := stranger.post("/api/v1/auth/register", obj("email", "softdoc-stranger@x.test", "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("register stranger: %d", r.StatusCode)
	}

	// Add a vessel-type document field on kayak to verify removed docs cannot be attached to vessels.
	var kayakTypeID string
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM vessel_types WHERE tenant_id = $1 AND slug = 'kayak'`, e.tenantID).Scan(&kayakTypeID); err != nil {
		t.Fatalf("lookup kayak type: %v", err)
	}
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO vessel_type_fields (tenant_id, vessel_type_id, field_key, label, field_type, show, requirement, options, position, built_in)
		VALUES ($1, $2::uuid, 'reg_proof', 'Registration proof', 'document', 'always', 'optional', '[]', 20, false)`,
		e.tenantID, kayakTypeID); err != nil {
		t.Fatalf("insert vessel doc field: %v", err)
	}

	pdfBytes := []byte("%PDF-1.4 soft-delete-preserved-bytes")
	var doc1, docRef struct {
		Id string `json:"id"`
	}
	decode(t, uploadDoc(owner, "application/pdf", "license.pdf", pdfBytes, map[string]string{"expiryDate": "2031-01-01"}), &doc1)
	decode(t, uploadDoc(owner, "application/pdf", "permit-ref.pdf", []byte("%PDF-1.4 historical"), nil), &docRef)

	// Reference docRef on a permit (unfinalized) to verify historical admin access remains intact.
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_number, status, field_values)
		SELECT $1, pt.id, u.id, 'HIST-DOC-1', 'active', jsonb_build_object('field', $2::text)
		FROM permit_types pt
		JOIN users u ON u.tenant_id = $1 AND u.email = 'softdoc-owner@x.test'
		WHERE pt.tenant_id = $1 AND pt.spatial_mode = 'mooring'
		LIMIT 1`, e.tenantID, docRef.Id); err != nil {
		t.Fatalf("insert permit referencing docRef: %v", err)
	}

	// 1. Delete doc1 -> 204, removed_at is set in DB, and blob remains in storage.
	if r := owner.del("/api/v1/documents/" + doc1.Id); r.StatusCode != 204 {
		t.Fatalf("soft delete doc1: want 204, got %d", r.StatusCode)
	}
	var removedAtNull bool
	var storageKey string
	if err := e.superPool.QueryRow(ctx, `SELECT removed_at IS NULL, storage_key FROM documents WHERE id = $1::uuid`, doc1.Id).Scan(&removedAtNull, &storageKey); err != nil {
		t.Fatalf("query doc1 after soft delete: %v", err)
	}
	if removedAtNull || storageKey == "" {
		t.Fatalf("expected removed_at to be set and storage_key preserved, got removedAtNull=%v key=%q", removedAtNull, storageKey)
	}
	// Deleting an already-removed document returns 404.
	if r := owner.del("/api/v1/documents/" + doc1.Id); r.StatusCode != 404 {
		t.Fatalf("repeat delete: want 404, got %d", r.StatusCode)
	}

	// 2. Active lists, downloads, checks, and attach paths hide/reject removed doc1.
	var activeMine []api.DocumentEvidenceItem
	decode(t, owner.get("/api/v1/documents/mine"), &activeMine)
	for _, it := range activeMine {
		if it.Id.String() == doc1.Id {
			t.Fatalf("soft-deleted doc1 must not appear in active /documents/mine")
		}
	}
	if r := owner.get("/api/v1/documents/" + doc1.Id); r.StatusCode != 404 {
		t.Fatalf("download archived doc1 as owner: want 404, got %d", r.StatusCode)
	}
	if r := stranger.get("/api/v1/documents/" + doc1.Id); r.StatusCode != 403 {
		t.Fatalf("download archived doc1 as stranger: want 403, got %d", r.StatusCode)
	}
	if r := owner.post("/api/v1/documents/"+doc1.Id+"/check", obj("fieldLabel", "License")); r.StatusCode != 404 {
		t.Fatalf("check archived doc1 as owner: want 404, got %d", r.StatusCode)
	}
	if r := stranger.post("/api/v1/documents/"+doc1.Id+"/check", obj("fieldLabel", "License")); r.StatusCode != 403 {
		t.Fatalf("check archived doc1 as stranger: want 403, got %d", r.StatusCode)
	}
	if r := owner.post("/api/v1/insurance-policies", obj("insuredName", "Owner", "documentId", doc1.Id)); r.StatusCode != 400 {
		t.Fatalf("attach archived doc1 to insurance policy: want 400, got %d", r.StatusCode)
	}
	if r := owner.post("/api/v1/vessels", obj(
		"vesselTypeId", kayakTypeID, "name", "Archive Test", "lengthFt", 14, "commercial", false,
		"fieldValues", obj("reg_proof", doc1.Id),
	)); r.StatusCode != 400 {
		t.Fatalf("attach archived doc1 to vessel: want 400, got %d", r.StatusCode)
	}

	// 3. Soft-delete docRef: active list hides it, historical admin download still returns 200.
	if r := owner.del("/api/v1/documents/" + docRef.Id); r.StatusCode != 204 {
		t.Fatalf("soft delete docRef: want 204, got %d", r.StatusCode)
	}
	if r := admin.get("/api/v1/admin/documents/" + docRef.Id); r.StatusCode != 200 {
		t.Fatalf("historical admin download after owner soft-delete: want 200, got %d", r.StatusCode)
	} else {
		r.Body.Close()
	}

	// 4. Archive view lists owner's removed documents and never exposes them to another user.
	var ownerArchived []api.DocumentEvidenceItem
	rArch := owner.get("/api/v1/documents/mine?archived=true")
	if rArch.StatusCode != 200 {
		t.Fatalf("GET /documents/mine?archived=true: want 200, got %d", rArch.StatusCode)
	}
	decode(t, rArch, &ownerArchived)
	if len(ownerArchived) != 2 {
		t.Fatalf("expected 2 archived docs for owner, got %d: %+v", len(ownerArchived), ownerArchived)
	}
	for _, it := range ownerArchived {
		if it.RemovedAt == nil {
			t.Fatalf("expected removedAt on archived document %s", it.Id)
		}
	}
	var strangerArchived []api.DocumentEvidenceItem
	decode(t, stranger.get("/api/v1/documents/mine?archived=true"), &strangerArchived)
	if len(strangerArchived) != 0 {
		t.Fatalf("stranger saw owner's archived docs: %+v", strangerArchived)
	}

	// 5. Restore authorization & validation.
	anon := e.anon(t, ptown)
	anon.ensureCSRF()
	if r := anon.post("/api/v1/documents/"+doc1.Id+"/restore", nil); r.StatusCode != 401 {
		t.Fatalf("anon restore: want 401, got %d", r.StatusCode)
	}
	if r := stranger.post("/api/v1/documents/"+doc1.Id+"/restore", nil); r.StatusCode != 403 {
		t.Fatalf("stranger restore archived doc: want 403, got %d", r.StatusCode)
	}
	if r := owner.post("/api/v1/documents/00000000-0000-0000-0000-000000000000/restore", nil); r.StatusCode != 400 {
		t.Fatalf("nil uuid restore: want 400, got %d", r.StatusCode)
	} else {
		var errResp api.ErrorResponse
		decode(t, r, &errResp)
		if errResp.Field == nil || *errResp.Field != "id" {
			t.Fatalf("nil uuid restore field: want id, got %+v", errResp)
		}
	}
	if r := owner.post("/api/v1/documents/11111111-1111-1111-1111-111111111111/restore", nil); r.StatusCode != 404 {
		t.Fatalf("missing doc restore: want 404, got %d", r.StatusCode)
	}

	// Upload an active document and verify restoring an active doc returns 404 and stranger gets 403.
	var activeDoc struct {
		Id string `json:"id"`
	}
	decode(t, uploadDoc(owner, "application/pdf", "active.pdf", []byte("%PDF-1.4 active"), nil), &activeDoc)
	if r := owner.post("/api/v1/documents/"+activeDoc.Id+"/restore", nil); r.StatusCode != 404 {
		t.Fatalf("restore active doc: want 404, got %d", r.StatusCode)
	}
	if r := stranger.post("/api/v1/documents/"+activeDoc.Id+"/restore", nil); r.StatusCode != 403 {
		t.Fatalf("stranger restore active doc: want 403, got %d", r.StatusCode)
	}

	// 6. Owner restores doc1 -> 200, removedAt cleared, active list + download + attach work again!
	rRestore := owner.post("/api/v1/documents/"+doc1.Id+"/restore", nil)
	if rRestore.StatusCode != 200 {
		t.Fatalf("owner restore doc1: want 200, got %d", rRestore.StatusCode)
	}
	var restored api.Document
	decode(t, rRestore, &restored)
	if restored.Id.String() != doc1.Id || restored.RemovedAt != nil || restored.OriginalFilename != "license.pdf" {
		t.Fatalf("unexpected restored Document payload: %+v", restored)
	}

	dl := owner.get("/api/v1/documents/" + doc1.Id)
	if dl.StatusCode != 200 {
		t.Fatalf("download restored doc1: want 200, got %d", dl.StatusCode)
	}
	gotBytes, _ := io.ReadAll(dl.Body)
	dl.Body.Close()
	if !bytes.Equal(gotBytes, pdfBytes) {
		t.Fatalf("restored bytes mismatch: got %q, want %q", gotBytes, pdfBytes)
	}

	var activeAfterRestore []api.DocumentEvidenceItem
	decode(t, owner.get("/api/v1/documents/mine"), &activeAfterRestore)
	foundRestored := false
	for _, it := range activeAfterRestore {
		if it.Id.String() == doc1.Id {
			foundRestored = true
		}
	}
	if !foundRestored {
		t.Fatalf("restored doc1 missing from active /documents/mine")
	}
	var archivedAfterRestore []api.DocumentEvidenceItem
	decode(t, owner.get("/api/v1/documents/mine?archived=true"), &archivedAfterRestore)
	if len(archivedAfterRestore) != 1 || archivedAfterRestore[0].Id.String() != docRef.Id {
		t.Fatalf("expected only docRef in archive after restoring doc1, got %+v", archivedAfterRestore)
	}

	if r := owner.post("/api/v1/insurance-policies", obj("insuredName", "Owner", "documentId", doc1.Id)); r.StatusCode != 200 {
		t.Fatalf("attach restored doc1 to insurance policy: want 200, got %d", r.StatusCode)
	}
}
