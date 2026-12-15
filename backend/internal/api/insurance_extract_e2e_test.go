package api_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/insurance"
)

// extractReaderAnswer is what the fake reader "reads" from any file.
func extractReaderAnswer() insurance.RawAnswer {
	s := func(v string) *string { return &v }
	f := 500000.0
	return insurance.RawAnswer{
		IsProofOfInsurance: true, InsuredName: s("Jane Mariner"), Provider: s("Harbor Mutual Insurance Company"),
		PolicyNumber: s("POL0000001"), EffectiveDate: s("2025-06-21"), ExpiryDate: s("2099-06-21"),
		LiabilityLimitDollars: &f, HullID: s("ABC12345D404"), AgentName: s("Bay State Agency"), AgentPhone: s("555-010-2883"),
	}
}

// The service detects the type from the bytes, so these carry the real magic bytes.
var extractCertJPEG = []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0, 1, 2, 3}
var extractCertPNG = []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 13, 'I', 'H', 'D', 'R'}

type extractResult struct {
	DocumentId string         `json:"documentId"`
	Readable   bool           `json:"readable"`
	Fields     map[string]any `json:"fields"`
	Notes      []string       `json:"notes"`
}

type extractRefusal struct {
	Message string  `json:"message"`
	Field   *string `json:"field"`
}

const extractPath = "/api/v1/insurance-policies/extract"

// extractRegistered returns a signed-in client for a new person at the host.
func extractRegistered(t *testing.T, e *mapEnv, host, email string) *client {
	t.Helper()
	c := e.client(t, host)
	c.ensureCSRF()
	if r := c.post("/api/v1/auth/register", obj("email", email, "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatalf("register %s: %d", email, r.StatusCode)
	}
	return c
}

func extractCount(t *testing.T, e *mapEnv, q string, args ...any) int {
	t.Helper()
	var n int
	if err := e.superPool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func extractWantRefusal(t *testing.T, r *http.Response, status int, field, contains string) {
	t.Helper()
	var f extractRefusal
	if r.StatusCode != status {
		t.Fatalf("want %d, got %d", status, r.StatusCode)
	}
	decode(t, r, &f)
	if field != "" && (f.Field == nil || *f.Field != field) {
		t.Fatalf("want field %q, got %+v", field, f)
	}
	if !strings.Contains(f.Message, contains) {
		t.Fatalf("want message containing %q, got %q", contains, f.Message)
	}
}

// extractRowStatus returns the status of the extraction row for one document.
func extractRowStatus(t *testing.T, e *mapEnv, docID string) string {
	t.Helper()
	var status string
	if err := e.superPool.QueryRow(context.Background(),
		`SELECT status FROM insurance_extractions WHERE document_id = $1`, docID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	return status
}

func TestInsuranceExtractE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	const ptown = "ptown"

	boater := extractRegistered(t, e, ptown, "boater@x.test")
	other := extractRegistered(t, e, ptown, "other@x.test")

	// 1. The feature flag is on.
	var me struct {
		Features struct {
			InsuranceExtraction bool `json:"insuranceExtraction"`
		} `json:"features"`
	}
	decode(t, boater.get("/api/v1/auth/me"), &me)
	if !me.Features.InsuranceExtraction {
		t.Fatal("features.insuranceExtraction should be true")
	}

	// 2. Refusals store nothing.
	extractWantRefusal(t, uploadTo(boater, extractPath, "image/gif", "a.gif", []byte("GIF89a\x01\x00\x01\x00"), nil),
		415, "file", "Use a PDF, JPEG or PNG.")
	extractWantRefusal(t, uploadTo(boater, extractPath, "application/pdf", "a.pdf", []byte("just plain text, not a pdf"), nil),
		415, "file", "Use a PDF, JPEG or PNG.")
	big := append([]byte("%PDF-1.4 "), bytes.Repeat([]byte("x"), int(insurance.MaxUploadBytes)+1)...)
	extractWantRefusal(t, uploadTo(boater, extractPath, "application/pdf", "big.pdf", big, nil), 413, "file", "too large")
	// A multipart with no file part.
	extractWantRefusal(t, uploadTo(boater, extractPath, "image/png", "x.png", nil, nil), 400, "file", "Choose a file.")
	if r := boater.post(extractPath, obj("a", "b")); r.StatusCode != 400 {
		t.Fatalf("JSON body: want 400, got %d", r.StatusCode)
	}
	if n := extractCount(t, e, `SELECT count(*) FROM documents`); n != 0 {
		t.Fatalf("documents after refusals = %d", n)
	}
	if n := extractCount(t, e, `SELECT count(*) FROM insurance_extractions`); n != 0 {
		t.Fatalf("extractions after refusals = %d", n)
	}

	// 3. A broken PDF is a 200 with an unreadable draft; the document is kept.
	var ex extractResult
	decode(t, uploadTo(boater, extractPath, "application/pdf", "c.pdf", []byte("%PDF-1.4 fake certificate"), nil), &ex)
	if ex.Readable || ex.DocumentId == "" || len(ex.Notes) != 1 || !strings.Contains(ex.Notes[0], "could not read") {
		t.Fatalf("broken pdf: %+v", ex)
	}
	if st := extractRowStatus(t, e, ex.DocumentId); st != "failed" {
		t.Fatalf("row after broken pdf: %s", st)
	}
	// The failed read is in the feed with readable=false and the document id.
	brokenDoc := ex.DocumentId
	var brokenReadable bool
	if err := e.superPool.QueryRow(ctx,
		`SELECT (detail->>'readable')::bool FROM activity_feed WHERE kind='insurance.certificate_read' AND detail->>'documentId' = $1`,
		brokenDoc).Scan(&brokenReadable); err != nil || brokenReadable {
		t.Fatalf("feed row for the broken pdf: readable=%v err=%v", brokenReadable, err)
	}

	// 4. A readable JPEG.
	e.certReader.Answer = extractReaderAnswer()
	ex = extractResult{}
	r := uploadTo(boater, extractPath, "image/jpeg", "c.jpg", extractCertJPEG, nil)
	if r.StatusCode != 200 {
		t.Fatalf("jpeg: %d", r.StatusCode)
	}
	decode(t, r, &ex)
	if !ex.Readable || ex.Fields["policyNumber"] != "POL0000001" || ex.Fields["liabilityLimitCents"] != float64(50000000) {
		t.Fatalf("jpeg draft: %+v", ex)
	}
	if _, has := ex.Fields["vesselName"]; has {
		t.Fatal("vesselName should be absent from the JSON")
	}
	if ex.Notes == nil || len(ex.Notes) != 0 {
		t.Fatalf("notes should be an empty array, got %#v", ex.Notes)
	}
	if st := extractRowStatus(t, e, ex.DocumentId); st != "ok" {
		t.Fatalf("row after jpeg: %s", st)
	}
	var readable bool
	if err := e.superPool.QueryRow(ctx,
		`SELECT (detail->>'readable')::bool FROM activity_feed WHERE kind='insurance.certificate_read' AND detail->>'documentId' = $1`, ex.DocumentId).Scan(&readable); err != nil || !readable {
		t.Fatalf("feed row: readable=%v err=%v", readable, err)
	}
	docID := ex.DocumentId

	// 5. A reader error is still a 200 with readable=false.
	// (A 500 needs a store failure, which this test cannot cause, so it is not covered here.)
	e.certReader.Err = errors.New("timeout")
	ex = extractResult{}
	decode(t, uploadTo(boater, extractPath, "image/png", "c.png", extractCertPNG, nil), &ex)
	if ex.Readable {
		t.Fatalf("reader error should give readable=false: %+v", ex)
	}
	if st := extractRowStatus(t, e, ex.DocumentId); st != "failed" {
		t.Fatalf("row after reader error: %s", st)
	}
	e.certReader.Err = nil

	// 6. Save the policy with the certificate.
	policyBody := func(doc any) map[string]any {
		return obj("insuredName", "Jane Mariner", "provider", "Harbor Mutual Insurance Company",
			"policyNumber", "POL0000001", "effectiveDate", "2025-06-21", "expiryDate", "2099-06-21",
			"liabilityLimitCents", 50000000, "hullId", "ABC12345D404", "documentId", doc)
	}
	var pol struct {
		Id                  string  `json:"id"`
		DocumentId          *string `json:"documentId"`
		HullId              string  `json:"hullId"`
		LiabilityLimitCents int64   `json:"liabilityLimitCents"`
	}
	decode(t, boater.post("/api/v1/insurance-policies", policyBody(docID)), &pol)
	if pol.Id == "" || pol.DocumentId == nil || *pol.DocumentId != docID || pol.HullId != "ABC12345D404" || pol.LiabilityLimitCents != 50000000 {
		t.Fatalf("policy: %+v", pol)
	}
	// Another person cannot attach it.
	extractWantRefusal(t, other.post("/api/v1/insurance-policies", policyBody(docID)), 400, "documentId", "")
	// The other person uploads a document; the boater cannot attach it either.
	var ex2 extractResult
	decode(t, uploadTo(other, extractPath, "image/jpeg", "o.jpg", extractCertJPEG, nil), &ex2)
	if ex2.DocumentId == "" {
		t.Fatal("other upload gave no document")
	}
	extractWantRefusal(t, boater.put("/api/v1/insurance-policies/"+pol.Id, policyBody(ex2.DocumentId)), 400, "documentId", "")
	extractWantRefusal(t, boater.put("/api/v1/insurance-policies/"+pol.Id, policyBody(uuid.NewString())), 400, "documentId", "")
	// Remove the certificate from the policy: the document stays.
	if r := boater.put("/api/v1/insurance-policies/"+pol.Id, policyBody(nil)); r.StatusCode != 200 {
		t.Fatalf("put null: %d", r.StatusCode)
	} else {
		var back struct {
			DocumentId *string `json:"documentId"`
		}
		decode(t, r, &back)
		if back.DocumentId != nil {
			t.Fatalf("documentId should be null, got %v", *back.DocumentId)
		}
	}
	if r := boater.get("/api/v1/documents/" + docID); r.StatusCode != 200 {
		t.Fatalf("document should still exist: %d", r.StatusCode)
	}
	if r := boater.put("/api/v1/insurance-policies/"+pol.Id, policyBody(docID)); r.StatusCode != 200 {
		t.Fatalf("put back: %d", r.StatusCode)
	}

	// 7. Who may open the certificate.
	if r := boater.get("/api/v1/documents/" + docID); r.StatusCode != 200 {
		t.Fatalf("owner: %d", r.StatusCode)
	}
	if r := other.get("/api/v1/documents/" + docID); r.StatusCode != 403 {
		t.Fatalf("other person: want 403, got %d", r.StatusCode)
	}
	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	if r := admin.get("/api/v1/admin/documents/" + docID); r.StatusCode != 404 {
		t.Fatalf("admin before any usage: want 404, got %d", r.StatusCode)
	}
	// Link the policy to a vessel, and use the vessel in an application
	// (a plain apply to a permit type with no place, through the API).
	var types []struct{ Id, Slug string }
	decode(t, boater.get("/api/v1/vessel-types"), &types)
	var boatType string
	for _, vt := range types {
		if vt.Slug == "powerboat" {
			boatType = vt.Id
		}
	}
	if boatType == "" {
		t.Fatal("no powerboat vessel type")
	}
	var vessel struct{ Id string }
	decode(t, boater.post("/api/v1/vessels", obj("vesselTypeId", boatType, "name", "Pequod", "lengthFt", 28.0,
		"commercial", false, "insurancePolicyId", pol.Id, "fieldValues", obj("registration_number", "MA-1234-AB"))), &vessel)
	if vessel.Id == "" {
		t.Fatal("vessel not created")
	}
	var typeID string
	if err := e.superPool.QueryRow(ctx,
		`WITH g AS (
		   INSERT INTO gl_codes (tenant_id, code) VALUES ($1,'5000')
		   ON CONFLICT (tenant_id, code) WHERE removed_at IS NULL DO UPDATE SET code = EXCLUDED.code RETURNING id
		 )
		 INSERT INTO permit_types (tenant_id,name,slug,description,price_cents,gl_code_id,active,billing_period,spatial_mode)
		 SELECT $1,'General permit','general','',0,g.id,'t','annual','none' FROM g RETURNING id`, e.tenantID).Scan(&typeID); err != nil {
		t.Fatal(err)
	}
	addr := obj("street", "1 Commercial St", "city", "Provincetown", "state", "MA", "zip", "02657")
	if r := boater.post("/api/v1/applications", obj("permitTypeId", typeID, "fieldValues", obj(), "vesselId", vessel.Id,
		"profile", obj("full_name", "Jane Mariner", "mailing_address", addr))); r.StatusCode != 200 {
		t.Fatalf("apply with vessel: %d", r.StatusCode)
	}
	if r := admin.get("/api/v1/admin/documents/" + docID); r.StatusCode != 200 {
		t.Fatalf("admin after usage: want 200, got %d", r.StatusCode)
	}
	var memberID string
	if err := e.superPool.QueryRow(ctx,
		`SELECT u.id::text FROM users u JOIN identity_emails ie ON ie.identity_id=u.identity_id WHERE ie.email=$1 AND u.tenant_id=$2`,
		"boater@x.test", e.tenantID).Scan(&memberID); err != nil {
		t.Fatal(err)
	}
	var pols []struct {
		Id         string  `json:"id"`
		DocumentId *string `json:"documentId"`
	}
	decode(t, admin.get("/api/v1/admin/users/"+memberID+"/insurance"), &pols)
	if len(pols) != 1 || pols[0].Id != pol.Id || pols[0].DocumentId == nil || *pols[0].DocumentId != docID {
		t.Fatalf("admin insurance list: %+v", pols)
	}

	// Second municipality (mirrors setupMapAPI): the vessel is not used there, so the admin there gets 404.
	var gtid uuid.UUID
	if err := e.superPool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('glouc','Gloucester') RETURNING id`).Scan(&gtid); err != nil {
		t.Fatal(err)
	}
	hash, err := auth.Hash("adminpassword12")
	if err != nil {
		t.Fatal(err)
	}
	var gident uuid.UUID
	if err := e.superPool.QueryRow(ctx,
		`WITH i AS (INSERT INTO identities (password_hash,display_name,is_platform_admin,status)
		 VALUES ($1,'Glouc Admin',false,'active') RETURNING id),
		 e AS (INSERT INTO identity_emails (identity_id,email,is_primary,verified_at) SELECT id,'boss@glouc.test',true,now() FROM i)
		 SELECT id FROM i`, hash).Scan(&gident); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx,
		`INSERT INTO users (tenant_id,identity_id,email,role,status) VALUES ($1,$2,'boss@glouc.test','admin','active')`, gtid, gident); err != nil {
		t.Fatal(err)
	}
	gadmin := e.client(t, "glouc")
	gadmin.ensureCSRF()
	if r := gadmin.post("/api/v1/auth/login", obj("email", "boss@glouc.test", "password", "adminpassword12")); r.StatusCode != 200 {
		t.Fatalf("gloucester admin login: %d", r.StatusCode)
	}
	if r := gadmin.get("/api/v1/admin/documents/" + docID); r.StatusCode != 404 {
		t.Fatalf("other municipality admin: want 404, got %d", r.StatusCode)
	}
}

func TestInsuranceExtractLimitsE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	boater := extractRegistered(t, e, ptown, "boater@x.test")
	other := extractRegistered(t, e, ptown, "other@x.test")
	e.certReader.Answer = extractReaderAnswer()
	t.Cleanup(func() { e.extraction.Limits = insurance.DefaultLimits })

	// 8. The per-person daily limit.
	e.extraction.Limits = insurance.Limits{PerPersonPerDay: 5, PerPersonPer30Days: 100, PerDeploymentPerDay: 0} // 0 = off
	for i := range 5 {
		if r := uploadTo(boater, extractPath, "image/jpeg", "c.jpg", extractCertJPEG, nil); r.StatusCode != 200 {
			t.Fatalf("read %d: %d", i+1, r.StatusCode)
		}
	}
	rows := extractCount(t, e, `SELECT count(*) FROM insurance_extractions`)
	extractWantRefusal(t, uploadTo(boater, extractPath, "image/jpeg", "c.jpg", extractCertJPEG, nil), 429, "file", "today's limit")
	if n := extractCount(t, e, `SELECT count(*) FROM insurance_extractions`); n != rows {
		t.Fatalf("rows moved after a refusal: %d -> %d", rows, n)
	}

	// The deployment limit refuses another person.
	e.extraction.Limits = insurance.Limits{PerPersonPerDay: 0, PerPersonPer30Days: 0, PerDeploymentPerDay: rows}
	extractWantRefusal(t, uploadTo(other, extractPath, "image/jpeg", "c.jpg", extractCertJPEG, nil), 429, "file", "busy today")
}

func TestInsuranceExtractAuthE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"

	// 9. Anonymous (with a CSRF token) gets 401.
	anon := e.anon(t, ptown)
	if r := uploadTo(anon, extractPath, "image/jpeg", "c.jpg", extractCertJPEG, nil); r.StatusCode != 401 {
		t.Fatalf("anonymous: want 401, got %d", r.StatusCode)
	}
	// A signed-in client without the CSRF token gets 403.
	c := extractRegistered(t, e, ptown, "boater@x.test")
	c.csrf = ""
	if r := uploadTo(c, extractPath, "image/jpeg", "c.jpg", extractCertJPEG, nil); r.StatusCode != 403 {
		t.Fatalf("missing CSRF: want 403, got %d", r.StatusCode)
	}
}

func TestInsuranceExtractOff(t *testing.T) {
	e := setupMapAPI(t)
	e.srv.SetInsuranceExtraction(nil)
	c := extractRegistered(t, e, "ptown", "boater@x.test")

	// 10. Reading is off: 503 and the flag is false.
	extractWantRefusal(t, uploadTo(c, extractPath, "image/jpeg", "c.jpg", extractCertJPEG, nil), 503, "file", "not set up")
	var me struct {
		Features struct {
			InsuranceExtraction bool `json:"insuranceExtraction"`
		} `json:"features"`
	}
	decode(t, c.get("/api/v1/auth/me"), &me)
	if me.Features.InsuranceExtraction {
		t.Fatal("features.insuranceExtraction should be false")
	}
	// A visitor who is not signed in gets 401, not 503: the session check comes first.
	anon := e.anon(t, "ptown")
	if r := uploadTo(anon, extractPath, "image/jpeg", "c.jpg", extractCertJPEG, nil); r.StatusCode != 401 {
		t.Fatalf("anonymous with the feature off: want 401, got %d", r.StatusCode)
	}
}
