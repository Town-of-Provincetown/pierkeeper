package api_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/documents"
)

// TestEvidenceCombinedReadsAndVerificationE2E proves #229 end to end:
//   - Combined deduplicated reads across #174 projections and evidence_records
//   - Lazy verification and correction of legacy projected docs/policies (proving #210 unnecessary)
//   - Atomic document finalization on check and 409 refusal on removed source files
//   - Full role matrix: Admin, Superuser without users row, Assigned vs Unassigned Servicer, Customer, Anonymous
//   - Validation errors (400 with field), supersession history (409 immutability), separate binary auth
//   - Compliance separation (permits/applications unchanged), audit log, Logbook subject tags, cross-tenant isolation
func TestEvidenceCombinedReadsAndVerificationE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	const ptown = "ptown"
	const glou = "gloucester"

	// Create second municipality and admin grant for cross-tenant isolation assertions.
	var glouTenantID string
	if err := e.superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug, name) VALUES ($1, 'Gloucester') RETURNING id::text`, glou,
	).Scan(&glouTenantID); err != nil {
		t.Fatalf("seed gloucester tenant: %v", err)
	}
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		SELECT $1::uuid, u.identity_id, u.email, 'admin', 'active'
		FROM users u WHERE u.id = $2`, glouTenantID, e.ownerID); err != nil {
		t.Fatalf("seed gloucester admin: %v", err)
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

	// Seed and sign in a Superuser in ptown (with NO users row in any town).
	superHash, err := auth.Hash("superadminpw12")
	if err != nil {
		t.Fatalf("hash superuser password: %v", err)
	}
	var superIdentID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `
		WITH i AS (INSERT INTO identities (password_hash, display_name, is_platform_admin, status)
		VALUES ($1, 'Ops Super', true, 'active') RETURNING id),
		e AS (INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'ev-super@harbor.app', true, now() FROM i)
		SELECT id FROM i`, superHash).Scan(&superIdentID); err != nil {
		t.Fatalf("seed superuser identity: %v", err)
	}
	superPtown := e.client(t, ptown)
	superPtown.ensureCSRF()
	if r := superPtown.post("/api/v1/auth/login", obj("email", "ev-super@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("ptown superuser login: %d", r.StatusCode)
	}

	// Register customer1 (owner) and customer2 (stranger) in ptown.
	owner := e.client(t, ptown)
	owner.ensureCSRF()
	if r := owner.post("/api/v1/auth/register", obj("email", "ev-owner@x.test", "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("register owner: %d", r.StatusCode)
	}
	stranger := e.client(t, ptown)
	stranger.ensureCSRF()
	if r := stranger.post("/api/v1/auth/register", obj("email", "ev-stranger@x.test", "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("register stranger: %d", r.StatusCode)
	}
	// Register a Mooring Servicer identity (no users row required; authorized via #44 ServicerAssignmentChecker).
	servicer := e.client(t, ptown)
	servicer.ensureCSRF()
	if r := servicer.post("/api/v1/auth/register", obj("email", "ev-servicer@x.test", "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("register servicer: %d", r.StatusCode)
	}

	var ownerIdentID, servicerIdentID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `SELECT identity_id FROM identity_emails WHERE email = 'ev-owner@x.test'`).Scan(&ownerIdentID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT identity_id FROM identity_emails WHERE email = 'ev-servicer@x.test'`).Scan(&servicerIdentID); err != nil {
		t.Fatal(err)
	}

	// Ensure owner has an active town member record in ptown and a separate member record in glou.
	var ownerMemberID, ownerGlouMemberID string
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, 'ev-owner@x.test', 'user', 'active')
		RETURNING id::text`, e.tenantID, ownerIdentID).Scan(&ownerMemberID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1::uuid, $2, 'ev-owner@x.test', 'user', 'active')
		RETURNING id::text`, glouTenantID, ownerIdentID).Scan(&ownerGlouMemberID); err != nil {
		t.Fatal(err)
	}

	// Configure a profile document field, a vessel document field, and a permit document field in ptown.
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO profile_fields (tenant_id, field_key, label, field_type, requirement, options, position, built_in)
		VALUES ($1, 'residency_proof', 'Residency proof', 'document', 'optional', '[]', 90, false)`, e.tenantID); err != nil {
		t.Fatal(err)
	}
	var kayakTypeID string
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM vessel_types WHERE tenant_id = $1 AND slug = 'kayak'`, e.tenantID).Scan(&kayakTypeID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO vessel_type_fields (tenant_id, vessel_type_id, field_key, label, field_type, show, requirement, options, position, built_in)
		VALUES ($1, $2::uuid, 'reg_doc', 'Registration', 'document', 'always', 'optional', '[]', 50, false)`, e.tenantID, kayakTypeID); err != nil {
		t.Fatal(err)
	}
	var ptID, appDocFieldID string
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM permit_types WHERE tenant_id = $1 AND spatial_mode = 'mooring' LIMIT 1`, e.tenantID).Scan(&ptID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO permit_type_fields (tenant_id, permit_type_id, label, field_type, requirement, options, position)
		VALUES ($1, $2::uuid, 'Supporting doc', 'document', 'optional', '[]', 20)
		RETURNING id::text`, e.tenantID, ptID).Scan(&appDocFieldID); err != nil {
		t.Fatal(err)
	}

	// Upload documents for owner, stranger, servicer, and a Gloucester-scoped document.
	uploadSimple := func(c *client, name string) string {
		t.Helper()
		var d struct {
			Id string `json:"id"`
		}
		r := uploadDoc(c, "application/pdf", name, []byte("%PDF-1.4 "+name), nil)
		if r.StatusCode != 200 {
			t.Fatalf("upload %s: want 200, got %d", name, r.StatusCode)
		}
		decode(t, r, &d)
		return d.Id
	}
	docLegacyShared := uploadSimple(owner, "legacy-shared.pdf")
	docPolicyCert := uploadSimple(owner, "coi-cert.pdf")
	docEvidenceOnly := uploadSimple(owner, "evidence-only.pdf")
	docCustUnv := uploadSimple(owner, "cust-unverified.pdf")
	docToRemove := uploadSimple(owner, "removable.pdf")
	docRepl := uploadSimple(owner, "replacement.pdf")
	docSuperCheck := uploadSimple(owner, "super-check.pdf")
	docStranger := uploadSimple(stranger, "stranger.pdf")
	docServicer := uploadSimple(servicer, "servicer-insp.pdf")
	docServicerRepl := uploadSimple(servicer, "servicer-insp-2.pdf")

	// Upload a Gloucester-scoped staff document for owner (must be rejected in ptown).
	var docGlouScoped struct {
		Id string `json:"id"`
	}
	rGlouUp := uploadTo(adminGlou, "/api/v1/admin/users/"+ownerGlouMemberID+"/documents", "application/pdf", "glou-only.pdf", []byte("%PDF-1.4 glou"), nil)
	if rGlouUp.StatusCode != 200 {
		t.Fatalf("glou staff upload: want 200, got %d", rGlouUp.StatusCode)
	}
	decode(t, rGlouUp, &docGlouScoped)

	// Create two insurance policies: polWithDoc (has certificate doc) and polNoDoc (policy-only, no file).
	var polWithDoc, polNoDoc struct {
		Id string `json:"id"`
	}
	decodeStatus(t, owner.post("/api/v1/insurance-policies", obj(
		"insuredName", "Owner One",
		"provider", "Harbor Mutual",
		"policyNumber", "HM-100",
		"effectiveDate", "2026-01-01",
		"expiryDate", "2027-01-01",
		"documentId", docPolicyCert,
	)), 200, &polWithDoc)
	decodeStatus(t, owner.post("/api/v1/insurance-policies", obj(
		"insuredName", "Owner One",
		"provider", "Policy Only Ins",
		"policyNumber", "PO-200",
	)), 200, &polNoDoc)

	// Reference docLegacyShared in profile_values, vessel field_values, permit_applications, and permits!
	if _, err := e.superPool.Exec(ctx, `UPDATE identities SET profile_values = jsonb_build_object('residency_proof', $1::text) WHERE id = $2`, docLegacyShared, ownerIdentID); err != nil {
		t.Fatal(err)
	}
	var vessel1 struct {
		Id string `json:"id"`
	}
	decodeStatus(t, owner.post("/api/v1/vessels", obj(
		"vesselTypeId", kayakTypeID,
		"name", "Sea Breeze",
		"lengthFt", 18,
		"commercial", false,
		"insurancePolicyId", polWithDoc.Id,
		"fieldValues", obj("reg_doc", docLegacyShared),
	)), 200, &vessel1)
	if _, err := e.superPool.Exec(ctx, `INSERT INTO tenant_vessel_registrations (tenant_id, vessel_id) VALUES ($1, $2::uuid)`, e.tenantID, vessel1.Id); err != nil {
		t.Fatal(err)
	}

	// Create two moorings (m1 owned by owner & assigned to servicer, m2 unassigned) + application + permit.
	var mooring1ID, mooring2ID, app1ID, permit1ID string
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO moorings (tenant_id, geom, status, owner_user_id, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 'assigned', $2::uuid, 'M-E2E-1')
		RETURNING id::text`, e.tenantID, ownerMemberID).Scan(&mooring1ID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO moorings (tenant_id, geom, status, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.19, 42.05), 4326), 'available', 'M-E2E-2')
		RETURNING id::text`, e.tenantID).Scan(&mooring2ID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, vessel_id, field_values)
		VALUES ($1, $2::uuid, $3::uuid, 77, 'submitted', $4::uuid, jsonb_build_object($5::text, $6::text))
		RETURNING id::text`, e.tenantID, ownerMemberID, ptID, vessel1.Id, appDocFieldID, docLegacyShared).Scan(&app1ID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id, permit_number, status, conditional, mooring_id, field_values)
		VALUES ($1, $2::uuid, $3::uuid, $4::uuid, 'EV-001', 'active', true, $5::uuid, jsonb_build_object($6::text, $7::text))
		RETURNING id::text`, e.tenantID, ptID, app1ID, ownerMemberID, mooring1ID, appDocFieldID, docLegacyShared).Scan(&permit1ID); err != nil {
		t.Fatal(err)
	}

	// =========================================================================
	// 1. Lazy verification of legacy projected doc (proving #210 backfill unneeded)
	// =========================================================================
	findDoc := func(items []api.DocumentEvidenceItem, id string) (api.DocumentEvidenceItem, bool) {
		count := 0
		var match api.DocumentEvidenceItem
		for _, it := range items {
			if it.Id.String() == id {
				count++
				match = it
			}
		}
		if count > 1 {
			t.Fatalf("duplicate DocumentEvidenceItem for doc %s: count=%d", id, count)
		}
		return match, count == 1
	}

	// Before any evidence_records exist, legacy docLegacyShared projects with verificationState=unverified, evidence=[].
	var beforeAdminUser []api.DocumentEvidenceItem
	decodeStatus(t, adminPtown.get("/api/v1/admin/users/"+ownerMemberID+"/documents"), 200, &beforeAdminUser)
	legacyBefore, ok := findDoc(beforeAdminUser, docLegacyShared)
	if !ok {
		t.Fatalf("legacy doc missing from /admin/users/{id}/documents")
	}
	if legacyBefore.VerificationState == nil || *legacyBefore.VerificationState != api.EvidenceVerificationState("unverified") {
		t.Fatalf("unbacked legacy doc should default to unverified, got %+v", legacyBefore.VerificationState)
	}
	if legacyBefore.Evidence == nil || len(*legacyBefore.Evidence) != 0 {
		t.Fatalf("unbacked legacy doc should have empty evidence slice, got %+v", legacyBefore.Evidence)
	}
	if legacyBefore.FinalizedAt != nil {
		t.Fatalf("unbacked legacy doc should start unfinalized")
	}

	// Admin lazily materializes & checks docLegacyShared via POST /admin/evidence (no #210 backfill needed!).
	var lazyEv api.EvidenceRecord
	decodeStatus(t, adminPtown.post("/api/v1/admin/evidence", obj(
		"evidenceKind", "residency",
		"subjectKind", "person",
		"subjectId", ownerMemberID,
		"documentId", docLegacyShared,
		"issuer", "Provincetown Assessor",
		"effectiveOn", "2026-01-01",
		"expiresOn", "2027-01-01",
		"notes", "Verified tax bill",
		"markChecked", true,
	)), 201, &lazyEv)
	if lazyEv.VerificationState != api.EvidenceVerificationState("checked") || lazyEv.CheckedByName == nil || *lazyEv.CheckedByName == "" {
		t.Fatalf("expected checked evidence with checkedByName, got %+v", lazyEv)
	}
	if lazyEv.DownloadUrl == nil || *lazyEv.DownloadUrl != "/"+ptown+"/api/v1/admin/documents/"+docLegacyShared {
		t.Fatalf("unexpected admin downloadUrl: %+v", lazyEv.DownloadUrl)
	}

	// Checking atomically finalized docLegacyShared: owner DELETE must now return 409 Conflict!
	if r := owner.del("/api/v1/documents/" + docLegacyShared); r.StatusCode != 409 {
		t.Fatalf("owner delete after lazy check: want 409, got %d", r.StatusCode)
	}

	// Partial PATCH corrects expiresOn while preserving omitted issuer & notes!
	var patchedLazy api.EvidenceRecord
	decodeStatus(t, adminPtown.patch("/api/v1/admin/evidence/"+lazyEv.Id.String(), obj(
		"expiresOn", "2027-06-30",
	)), 200, &patchedLazy)
	if patchedLazy.Issuer != "Provincetown Assessor" || patchedLazy.Notes != "Verified tax bill" || patchedLazy.ExpiresOn == nil || *patchedLazy.ExpiresOn != "2027-06-30" {
		t.Fatalf("partial PATCH did not preserve issuer/notes: %+v", patchedLazy)
	}

	// =========================================================================
	// 2. Combined deduplication across ALL sources + policy-only + evidence-only
	// =========================================================================
	// Add insurance evidence referencing ONLY insurancePolicyId (no documentId) -> merges onto docPolicyCert!
	var polEv api.EvidenceRecord
	decodeStatus(t, adminPtown.post("/api/v1/admin/evidence", obj(
		"evidenceKind", "insurance",
		"subjectKind", "vessel",
		"subjectId", vessel1.Id,
		"insurancePolicyId", polWithDoc.Id,
		"issuer", "Harbor Mutual",
		"markChecked", true,
	)), 201, &polEv)
	// Checking polEv atomically finalized polWithDoc's certificate docPolicyCert!
	if r := owner.del("/api/v1/documents/" + docPolicyCert); r.StatusCode != 409 {
		t.Fatalf("owner delete policy cert after check: want 409, got %d", r.StatusCode)
	}

	// Add evidence-only document (NOT in any JSONB field) on vessel1.
	var evOnly api.EvidenceRecord
	decodeStatus(t, adminPtown.post("/api/v1/admin/evidence", obj(
		"evidenceKind", "registration",
		"subjectKind", "vessel",
		"subjectId", vessel1.Id,
		"documentId", docEvidenceOnly,
		"issuer", "USCG",
		"markChecked", true,
	)), 201, &evOnly)

	// Add policy-only evidence (documentId=null AND polNoDoc.document_id=null) on vessel1.
	var polOnlyEv api.EvidenceRecord
	decodeStatus(t, adminPtown.post("/api/v1/admin/evidence", obj(
		"evidenceKind", "insurance",
		"subjectKind", "vessel",
		"subjectId", vessel1.Id,
		"insurancePolicyId", polNoDoc.Id,
		"issuer", "Policy Only Ins",
		"markChecked", true,
	)), 201, &polOnlyEv)
	if polOnlyEv.DownloadUrl != nil || polOnlyEv.DocumentId != nil {
		t.Fatalf("policy-only evidence should have nil documentId and downloadUrl: %+v", polOnlyEv)
	}

	// Check GET /admin/users/{id}/documents: docLegacyShared appears ONCE with profile+vessel+application+permit+evidence sources and checked state!
	var afterAdminUser []api.DocumentEvidenceItem
	decodeStatus(t, adminPtown.get("/api/v1/admin/users/"+ownerMemberID+"/documents"), 200, &afterAdminUser)
	sharedAdmin, ok := findDoc(afterAdminUser, docLegacyShared)
	if !ok {
		t.Fatalf("docLegacyShared missing after check")
	}
	sourceKinds := map[string]bool{}
	for _, src := range sharedAdmin.Sources {
		sourceKinds[string(src.Kind)] = true
	}
	for _, wantKind := range []string{"profile", "vessel", "application", "permit", "evidence"} {
		if !sourceKinds[wantKind] {
			t.Fatalf("docLegacyShared missing source kind %q in /admin/users/{id}/documents: %+v", wantKind, sharedAdmin.Sources)
		}
	}
	if sharedAdmin.VerificationState == nil || *sharedAdmin.VerificationState != api.EvidenceVerificationState("checked") ||
		sharedAdmin.Evidence == nil || len(*sharedAdmin.Evidence) != 1 || (*sharedAdmin.Evidence)[0].Id != lazyEv.Id {
		t.Fatalf("docLegacyShared combined metadata mismatch: %+v", sharedAdmin)
	}
	// Policy-backed evidence merged onto docPolicyCert without creating duplicates!
	polItem, ok := findDoc(afterAdminUser, docPolicyCert)
	if !ok || polItem.VerificationState == nil || *polItem.VerificationState != api.EvidenceVerificationState("checked") ||
		polItem.Evidence == nil || len(*polItem.Evidence) != 1 || (*polItem.Evidence)[0].Id != polEv.Id {
		t.Fatalf("docPolicyCert merged evidence mismatch: ok=%v item=%+v", ok, polItem)
	}
	// Evidence-only doc appears in admin user & vessel projections and has non-empty filename on every row!
	for _, it := range afterAdminUser {
		if it.Filename == "" {
			t.Fatalf("DocumentEvidenceItem must never emit empty filename (policy-only must stay on /evidence): %+v", it)
		}
	}
	if evOnlyItem, ok := findDoc(afterAdminUser, docEvidenceOnly); !ok || evOnlyItem.VerificationState == nil || *evOnlyItem.VerificationState != api.EvidenceVerificationState("checked") {
		t.Fatalf("docEvidenceOnly missing in admin user projection: ok=%v item=%+v", ok, evOnlyItem)
	}

	// Check GET /admin/vessels/{id}/documents and GET /documents/mine too!
	var adminVesselDocs, myDocs []api.DocumentEvidenceItem
	decodeStatus(t, adminPtown.get("/api/v1/admin/vessels/"+vessel1.Id+"/documents"), 200, &adminVesselDocs)
	if vPol, ok := findDoc(adminVesselDocs, docPolicyCert); !ok || vPol.VerificationState == nil || *vPol.VerificationState != api.EvidenceVerificationState("checked") {
		t.Fatalf("vessel projection missing checked policy cert: ok=%v item=%+v", ok, vPol)
	}
	if vEvOnly, ok := findDoc(adminVesselDocs, docEvidenceOnly); !ok || vEvOnly.VerificationState == nil || *vEvOnly.VerificationState != api.EvidenceVerificationState("checked") {
		t.Fatalf("vessel projection missing evidence-only doc: ok=%v item=%+v", ok, vEvOnly)
	}
	decodeStatus(t, owner.get("/api/v1/documents/mine"), 200, &myDocs)
	if myShared, ok := findDoc(myDocs, docLegacyShared); !ok || myShared.VerificationState == nil || *myShared.VerificationState != api.EvidenceVerificationState("checked") ||
		myShared.Evidence == nil || len(*myShared.Evidence) != 1 || (*myShared.Evidence)[0].DownloadUrl == nil || *(*myShared.Evidence)[0].DownloadUrl != "/"+ptown+"/api/v1/documents/"+docLegacyShared {
		t.Fatalf("/documents/mine combined item mismatch: ok=%v item=%+v", ok, myShared)
	}

	// Policy-only evidence IS returned by GET /admin/evidence and GET /evidence!
	var vesselAdminEvList, vesselOwnerEvList []api.EvidenceRecord
	decodeStatus(t, adminPtown.get("/api/v1/admin/evidence?subjectKind=vessel&subjectId="+vessel1.Id), 200, &vesselAdminEvList)
	foundPolOnly := false
	for _, rec := range vesselAdminEvList {
		if rec.Id == polOnlyEv.Id {
			foundPolOnly = true
		}
	}
	if !foundPolOnly {
		t.Fatalf("policy-only evidence missing from GET /admin/evidence: %+v", vesselAdminEvList)
	}
	decodeStatus(t, owner.get("/api/v1/evidence?subjectKind=vessel&subjectId="+vessel1.Id), 200, &vesselOwnerEvList)
	if len(vesselOwnerEvList) != len(vesselAdminEvList) {
		t.Fatalf("owner GET /evidence count=%d, want %d", len(vesselOwnerEvList), len(vesselAdminEvList))
	}

	// Evidence-only doc is downloadable via /admin/documents/{id} in ptown (200), 404 in glou!
	if r := adminPtown.get("/api/v1/admin/documents/" + docEvidenceOnly); r.StatusCode != 200 {
		t.Fatalf("ptown admin download evidence-only doc: want 200, got %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	if r := adminGlou.get("/api/v1/admin/documents/" + docEvidenceOnly); r.StatusCode != 404 {
		t.Fatalf("glou admin cross-town download: want 404, got %d", r.StatusCode)
	}

	// =========================================================================
	// 3. Superuser without users row in town (Option A)
	// =========================================================================
	var superEv api.EvidenceRecord
	decodeStatus(t, superPtown.post("/api/v1/admin/evidence", obj(
		"evidenceKind", "registration",
		"subjectKind", "vessel",
		"subjectId", vessel1.Id,
		"documentId", docSuperCheck,
		"issuer", "Super Check",
		"markChecked", true,
	)), 201, &superEv)
	if superEv.CheckedByUserId != nil || superEv.CheckedByIdentityId == nil || *superEv.CheckedByIdentityId != superIdentID {
		t.Fatalf("superuser checkedBy attribution mismatch: %+v", superEv)
	}
	var superUserRowCount int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM users WHERE identity_id = $1`, superIdentID).Scan(&superUserRowCount); err != nil {
		t.Fatal(err)
	}
	if superUserRowCount != 0 {
		t.Fatalf("superuser evidence write created %d users rows, want 0", superUserRowCount)
	}
	var superAuditUserNull bool
	var superAuditIdent uuid.UUID
	if err := e.superPool.QueryRow(ctx, `SELECT actor_user_id IS NULL, actor_identity_id FROM admin_audit_log WHERE tenant_id = $1 AND action = 'evidence.create' AND detail->>'evidenceId' = $2`, e.tenantID, superEv.Id.String()).Scan(&superAuditUserNull, &superAuditIdent); err != nil {
		t.Fatal(err)
	}
	if !superAuditUserNull || superAuditIdent != superIdentID {
		t.Fatalf("superuser audit attribution mismatch: null=%v ident=%s", superAuditUserNull, superAuditIdent)
	}

	// =========================================================================
	// 4. Assigned vs Unassigned Mooring Servicer (#44 seam)
	// =========================================================================
	// Also put an insurance record on mooring1 so we prove Servicer cannot see it.
	var mooringInsEv api.EvidenceRecord
	decodeStatus(t, adminPtown.post("/api/v1/admin/evidence", obj(
		"evidenceKind", "insurance",
		"subjectKind", "mooring",
		"subjectId", mooring1ID,
		"insurancePolicyId", polWithDoc.Id,
		"markChecked", true,
	)), 201, &mooringInsEv)

	// Without checker injected -> fail closed (403).
	if r := servicer.post("/api/v1/evidence", obj(
		"evidenceKind", "inspection_report",
		"subjectKind", "mooring",
		"subjectId", mooring1ID,
		"documentId", docServicer,
		"markChecked", true,
	)); r.StatusCode != 403 {
		t.Fatalf("servicer with nil checker: want 403, got %d", r.StatusCode)
	}

	// Inject ServicerAssignmentChecker assigning servicer to mooring1 ONLY (not mooring2).
	m1UUID := uuid.MustParse(mooring1ID)
	e.srv.SetEvidenceServicerChecker(documents.ServicerAssignmentFunc(func(_ context.Context, tid uuid.UUID, actor *auth.Identity, mooringID uuid.UUID) (bool, error) {
		return tid == e.tenantID && actor != nil && actor.IdentityID == servicerIdentID && mooringID == m1UUID, nil
	}))
	t.Cleanup(func() { e.srv.SetEvidenceServicerChecker(nil) })

	// Servicer cannot hit /admin/evidence* (RequireAdmin -> 403).
	if r := servicer.get("/api/v1/admin/evidence?subjectKind=mooring&subjectId=" + mooring1ID); r.StatusCode != 403 {
		t.Fatalf("servicer /admin/evidence: want 403, got %d", r.StatusCode)
	}
	// Servicer denied on unassigned mooring2 (403) and on non-inspection kinds (403) and on customer private doc (403).
	if r := servicer.post("/api/v1/evidence", obj(
		"evidenceKind", "inspection_report",
		"subjectKind", "mooring",
		"subjectId", mooring2ID,
		"documentId", docServicer,
		"markChecked", true,
	)); r.StatusCode != 403 {
		t.Fatalf("servicer unassigned mooring2: want 403, got %d", r.StatusCode)
	}
	if r := servicer.post("/api/v1/evidence", obj(
		"evidenceKind", "residency",
		"subjectKind", "mooring",
		"subjectId", mooring1ID,
		"documentId", docServicer,
		"markChecked", true,
	)); r.StatusCode != 403 {
		t.Fatalf("servicer non-inspection kind: want 403, got %d", r.StatusCode)
	}
	if r := servicer.post("/api/v1/evidence", obj(
		"evidenceKind", "inspection_report",
		"subjectKind", "mooring",
		"subjectId", mooring1ID,
		"documentId", docLegacyShared,
		"markChecked", true,
	)); r.StatusCode != 403 {
		t.Fatalf("servicer attaching customer doc: want 403, got %d", r.StatusCode)
	}

	// Assigned servicer creates, checks, updates, lists, and replaces inspection_report on mooring1!
	var servEv api.EvidenceRecord
	decodeStatus(t, servicer.post("/api/v1/evidence", obj(
		"evidenceKind", "inspection_report",
		"subjectKind", "mooring",
		"subjectId", mooring1ID,
		"documentId", docServicer,
		"issuer", "Cape Mooring Co",
		"markChecked", false,
	)), 201, &servEv)
	decodeStatus(t, servicer.post("/api/v1/evidence/"+servEv.Id.String()+"/check", nil), 200, &servEv)
	if servEv.VerificationState != api.EvidenceVerificationState("checked") {
		t.Fatalf("servicer check failed: %+v", servEv)
	}
	decodeStatus(t, servicer.patch("/api/v1/evidence/"+servEv.Id.String(), obj("notes", "Bottom chain inspected")), 200, &servEv)
	if servEv.Issuer != "Cape Mooring Co" || servEv.Notes != "Bottom chain inspected" {
		t.Fatalf("servicer partial patch failed: %+v", servEv)
	}
	var servList []api.EvidenceRecord
	decodeStatus(t, servicer.get("/api/v1/evidence?subjectKind=mooring&subjectId="+mooring1ID), 200, &servList)
	for _, it := range servList {
		if it.EvidenceKind != api.EvidenceKind("inspection_report") {
			t.Fatalf("servicer GET /evidence leaked non-inspection kind: %+v", it)
		}
	}
	if r := servicer.get("/api/v1/evidence/" + mooringInsEv.Id.String()); r.StatusCode != 403 {
		t.Fatalf("servicer GET insurance row: want 403, got %d", r.StatusCode)
	}
	var servRepl api.EvidenceRecord
	decodeStatus(t, servicer.post("/api/v1/evidence/"+servEv.Id.String()+"/replace", obj(
		"documentId", docServicerRepl,
		"issuer", "Cape Mooring Co",
		"markChecked", true,
	)), 201, &servRepl)
	if servRepl.VerificationState != api.EvidenceVerificationState("checked") {
		t.Fatalf("servicer replace failed: %+v", servRepl)
	}

	// =========================================================================
	// 5. Customer permissions & unauthenticated 401
	// =========================================================================
	anon := e.anon(t, ptown)
	anon.ensureCSRF()
	if r := anon.get("/api/v1/evidence?subjectKind=vessel&subjectId=" + vessel1.Id); r.StatusCode != 401 {
		t.Fatalf("anon GET /evidence: want 401, got %d", r.StatusCode)
	}
	if r := anon.post("/api/v1/admin/evidence", obj("evidenceKind", "residency", "subjectKind", "person", "subjectId", ownerMemberID, "documentId", docCustUnv)); r.StatusCode != 401 {
		t.Fatalf("anon POST /admin/evidence: want 401, got %d", r.StatusCode)
	}
	if r := owner.get("/api/v1/admin/evidence?subjectKind=person&subjectId=" + ownerMemberID); r.StatusCode != 403 {
		t.Fatalf("customer GET /admin/evidence: want 403, got %d", r.StatusCode)
	}
	// Customer cannot submit with markChecked=true (403).
	if r := owner.post("/api/v1/evidence", obj(
		"evidenceKind", "residency",
		"subjectKind", "person",
		"subjectId", ownerMemberID,
		"documentId", docCustUnv,
		"markChecked", true,
	)); r.StatusCode != 403 {
		t.Fatalf("customer markChecked=true: want 403, got %d", r.StatusCode)
	}
	// Customer creates unverified evidence, updates it, fails to check it (403), fails to edit checked evidence (403), and replaces it as unverified.
	var custEv api.EvidenceRecord
	decodeStatus(t, owner.post("/api/v1/evidence", obj(
		"evidenceKind", "residency",
		"subjectKind", "person",
		"subjectId", ownerMemberID,
		"documentId", docCustUnv,
		"issuer", "Utility",
		"markChecked", false,
	)), 201, &custEv)
	if custEv.VerificationState != api.EvidenceVerificationState("unverified") {
		t.Fatalf("customer create must be unverified: %+v", custEv)
	}
	decodeStatus(t, owner.patch("/api/v1/evidence/"+custEv.Id.String(), obj("notes", "Electric bill")), 200, &custEv)
	if r := owner.post("/api/v1/evidence/"+custEv.Id.String()+"/check", nil); r.StatusCode != 403 {
		t.Fatalf("customer check: want 403, got %d", r.StatusCode)
	}
	if r := owner.patch("/api/v1/evidence/"+lazyEv.Id.String(), obj("notes", "Tamper checked")); r.StatusCode != 403 {
		t.Fatalf("customer edit checked evidence: want 403, got %d", r.StatusCode)
	}
	// Stranger cannot read or submit against owner's records (403).
	if r := stranger.get("/api/v1/evidence/" + custEv.Id.String()); r.StatusCode != 403 {
		t.Fatalf("stranger GET owner evidence: want 403, got %d", r.StatusCode)
	}
	if r := stranger.post("/api/v1/evidence", obj(
		"evidenceKind", "residency",
		"subjectKind", "person",
		"subjectId", ownerMemberID,
		"documentId", docStranger,
	)); r.StatusCode != 403 {
		t.Fatalf("stranger POST to owner person: want 403, got %d", r.StatusCode)
	}

	// =========================================================================
	// 6. Validation (400 with field), removed source (409 on check + 404 binary),
	//    supersession history & 409 immutability, separate binary auth, cross-tenant
	// =========================================================================
	// Inverted date range -> 400 with field="expiresOn".
	var errResp api.ErrorResponse
	decodeStatus(t, adminPtown.post("/api/v1/admin/evidence", obj(
		"evidenceKind", "residency",
		"subjectKind", "person",
		"subjectId", ownerMemberID,
		"documentId", docCustUnv,
		"effectiveOn", "2027-02-01",
		"expiresOn", "2027-01-01",
	)), 400, &errResp)
	if errResp.Field == nil || *errResp.Field != "expiresOn" {
		t.Fatalf("inverted date field: want expiresOn, got %+v", errResp)
	}
	// Nonexistent doc -> 400 with field="documentId".
	decodeStatus(t, adminPtown.post("/api/v1/admin/evidence", obj(
		"evidenceKind", "residency",
		"subjectKind", "person",
		"subjectId", ownerMemberID,
		"documentId", uuid.New().String(),
	)), 400, &errResp)
	if errResp.Field == nil || *errResp.Field != "documentId" {
		t.Fatalf("missing doc field: want documentId, got %+v", errResp)
	}
	// Foreign-tenant document (Gloucester-scoped) -> 403.
	if r := adminPtown.post("/api/v1/admin/evidence", obj(
		"evidenceKind", "residency",
		"subjectKind", "person",
		"subjectId", ownerMemberID,
		"documentId", docGlouScoped.Id,
	)); r.StatusCode != 403 {
		t.Fatalf("foreign-tenant document: want 403, got %d", r.StatusCode)
	}
	// Stranger document -> 403.
	if r := adminPtown.post("/api/v1/admin/evidence", obj(
		"evidenceKind", "residency",
		"subjectKind", "person",
		"subjectId", ownerMemberID,
		"documentId", docStranger,
	)); r.StatusCode != 403 {
		t.Fatalf("stranger document: want 403, got %d", r.StatusCode)
	}

	// Unverified doc soft-deleted -> check returns 409 (field="documentId") and admin binary download returns 404!
	var remEv api.EvidenceRecord
	decodeStatus(t, owner.post("/api/v1/evidence", obj(
		"evidenceKind", "residency",
		"subjectKind", "person",
		"subjectId", ownerMemberID,
		"documentId", docToRemove,
	)), 201, &remEv)
	if r := owner.del("/api/v1/documents/" + docToRemove); r.StatusCode != 204 {
		t.Fatalf("owner delete unverified docToRemove: want 204, got %d", r.StatusCode)
	}
	decodeStatus(t, adminPtown.post("/api/v1/admin/evidence/"+remEv.Id.String()+"/check", nil), 409, &errResp)
	if errResp.Field == nil || *errResp.Field != "documentId" {
		t.Fatalf("check removed doc field: want documentId, got %+v", errResp)
	}
	if r := adminPtown.get("/api/v1/admin/documents/" + docToRemove); r.StatusCode != 404 {
		t.Fatalf("admin download soft-deleted evidence doc: want 404, got %d", r.StatusCode)
	}
	// Separate binary download auth: stranger cannot download owner's checked doc via /documents/{id}.
	if r := stranger.get("/api/v1/documents/" + docLegacyShared); r.StatusCode != 403 {
		t.Fatalf("stranger binary download: want 403, got %d", r.StatusCode)
	}

	// Supersession history + 409 immutability + ?includeSuperseded=true on both /admin/evidence and /admin/users/{id}/documents!
	var replacedLazy api.EvidenceRecord
	decodeStatus(t, adminPtown.post("/api/v1/admin/evidence/"+lazyEv.Id.String()+"/replace", obj(
		"documentId", docRepl,
		"issuer", "Provincetown Assessor 2027",
		"markChecked", true,
	)), 201, &replacedLazy)
	if r := adminPtown.post("/api/v1/admin/evidence/"+lazyEv.Id.String()+"/check", nil); r.StatusCode != 409 {
		t.Fatalf("check superseded: want 409, got %d", r.StatusCode)
	}
	if r := adminPtown.patch("/api/v1/admin/evidence/"+lazyEv.Id.String(), obj("notes", "edit superseded")); r.StatusCode != 409 {
		t.Fatalf("patch superseded: want 409, got %d", r.StatusCode)
	}
	if r := adminPtown.post("/api/v1/admin/evidence/"+lazyEv.Id.String()+"/replace", obj("documentId", docRepl)); r.StatusCode != 409 {
		t.Fatalf("replace superseded: want 409, got %d", r.StatusCode)
	}
	var personActiveEv, personAllEv []api.EvidenceRecord
	decodeStatus(t, adminPtown.get("/api/v1/admin/evidence?subjectKind=person&subjectId="+ownerMemberID), 200, &personActiveEv)
	decodeStatus(t, adminPtown.get("/api/v1/admin/evidence?subjectKind=person&subjectId="+ownerMemberID+"&includeSuperseded=true"), 200, &personAllEv)
	if len(personAllEv) <= len(personActiveEv) {
		t.Fatalf("includeSuperseded=true must include superseded history: active=%d all=%d", len(personActiveEv), len(personAllEv))
	}
	foundSuperseded := false
	for _, rec := range personAllEv {
		if rec.Id == lazyEv.Id && rec.SupersededAt != nil && rec.SupersededById != nil && *rec.SupersededById == replacedLazy.Id {
			foundSuperseded = true
		}
	}
	if !foundSuperseded {
		t.Fatalf("superseded lazyEv link missing: %+v", personAllEv)
	}
	// Combined document projection with ?includeSuperseded=true attaches superseded lazyEv onto docLegacyShared (still projected via profile/vessel/app/permit) with verificationState=unverified!
	var userDocsWithHistory []api.DocumentEvidenceItem
	decodeStatus(t, adminPtown.get("/api/v1/admin/users/"+ownerMemberID+"/documents?includeSuperseded=true"), 200, &userDocsWithHistory)
	if histShared, ok := findDoc(userDocsWithHistory, docLegacyShared); !ok ||
		histShared.VerificationState == nil || *histShared.VerificationState != api.EvidenceVerificationState("unverified") ||
		histShared.Evidence == nil || len(*histShared.Evidence) != 1 || (*histShared.Evidence)[0].Id != lazyEv.Id {
		t.Fatalf("combined doc projection with includeSuperseded=true mismatch: ok=%v item=%+v", ok, histShared)
	}

	// =========================================================================
	// 7. Compliance separation + Cross-tenant isolation + Logbook subject visibility
	// =========================================================================
	// Checking evidence on permit1 and app1 must NOT mutate permit status/conditional or application status.
	var permitEv, appEv api.EvidenceRecord
	decodeStatus(t, adminPtown.post("/api/v1/admin/evidence", obj(
		"evidenceKind", "residency",
		"subjectKind", "permit",
		"subjectId", permit1ID,
		"documentId", docRepl,
		"markChecked", true,
	)), 201, &permitEv)
	decodeStatus(t, adminPtown.post("/api/v1/admin/evidence", obj(
		"evidenceKind", "residency",
		"subjectKind", "application",
		"subjectId", app1ID,
		"documentId", docRepl,
		"markChecked", true,
	)), 201, &appEv)
	var permStatus string
	var permConditional bool
	if err := e.superPool.QueryRow(ctx, `SELECT status, conditional FROM permits WHERE id = $1::uuid`, permit1ID).Scan(&permStatus, &permConditional); err != nil {
		t.Fatal(err)
	}
	if permStatus != "active" || !permConditional {
		t.Fatalf("evidence check must not mutate permit compliance state: status=%q conditional=%v", permStatus, permConditional)
	}
	var appStatus string
	if err := e.superPool.QueryRow(ctx, `SELECT status FROM permit_applications WHERE id = $1::uuid`, app1ID).Scan(&appStatus); err != nil {
		t.Fatal(err)
	}
	if appStatus != "submitted" {
		t.Fatalf("evidence check must not mutate application status: status=%q", appStatus)
	}

	// Cross-tenant admin (Gloucester) gets 404 on Provincetown evidence & subjects.
	if r := adminGlou.get("/api/v1/admin/evidence/" + replacedLazy.Id.String()); r.StatusCode != 404 {
		t.Fatalf("cross-town GET evidence: want 404, got %d", r.StatusCode)
	}
	if r := adminGlou.get("/api/v1/admin/evidence?subjectKind=person&subjectId=" + ownerMemberID); r.StatusCode != 404 {
		t.Fatalf("cross-town LIST evidence: want 404, got %d", r.StatusCode)
	}

	// Verify Logbook subject-scoped reads see the evidence events via activity_subject_tags!
	checkFeedHasKind := func(query, wantKind string) {
		t.Helper()
		var feedRes struct {
			Items []walkItem `json:"items"`
		}
		decodeStatus(t, adminPtown.get("/api/v1/admin/activity?"+query), 200, &feedRes)
		for _, it := range feedRes.Items {
			if it.Kind == wantKind {
				return
			}
		}
		t.Fatalf("GET /admin/activity?%s missing kind %q (got %d items)", query, wantKind, len(feedRes.Items))
	}
	checkFeedHasKind("person="+ownerMemberID+"&limit=50", "evidence.replaced")
	checkFeedHasKind("vessel="+vessel1.Id+"&limit=50", "evidence.added")
	checkFeedHasKind("mooring="+mooring1ID+"&limit=50", "evidence.checked")
	checkFeedHasKind("permit="+permit1ID+"&limit=50", "evidence.added")

	// =========================================================================
	// 8. Complete HTTP status-code contract across all 12 admin + member routes
	// =========================================================================
	nilUUID := uuid.Nil.String()
	missingUUID := uuid.New().String()

	// Admin GET /admin/evidence/{id} (200, 400, 404) & Member GET /evidence/{id} (200, 400, 404).
	var gotAdminEv, gotOwnerEv api.EvidenceRecord
	decodeStatus(t, adminPtown.get("/api/v1/admin/evidence/"+replacedLazy.Id.String()), 200, &gotAdminEv)
	if gotAdminEv.Id != replacedLazy.Id {
		t.Fatalf("GET /admin/evidence/{id}: got %s, want %s", gotAdminEv.Id, replacedLazy.Id)
	}
	decodeStatus(t, owner.get("/api/v1/evidence/"+replacedLazy.Id.String()), 200, &gotOwnerEv)
	if gotOwnerEv.Id != replacedLazy.Id {
		t.Fatalf("GET /evidence/{id}: got %s, want %s", gotOwnerEv.Id, replacedLazy.Id)
	}
	if r := adminPtown.get("/api/v1/admin/evidence/" + nilUUID); r.StatusCode != 400 {
		t.Fatalf("admin GET nil id: want 400, got %d", r.StatusCode)
	}
	if r := owner.get("/api/v1/evidence/" + nilUUID); r.StatusCode != 400 {
		t.Fatalf("owner GET nil id: want 400, got %d", r.StatusCode)
	}
	if r := owner.get("/api/v1/evidence/" + missingUUID); r.StatusCode != 404 {
		t.Fatalf("owner GET missing id: want 404, got %d", r.StatusCode)
	}

	// List query validation & error paths (400, 403, 404).
	if r := adminPtown.get("/api/v1/admin/evidence?subjectKind=person&subjectId=" + nilUUID); r.StatusCode != 400 {
		t.Fatalf("admin LIST nil subjectId: want 400, got %d", r.StatusCode)
	}
	if r := owner.get("/api/v1/evidence?subjectKind=person&subjectId=" + nilUUID); r.StatusCode != 400 {
		t.Fatalf("owner LIST nil subjectId: want 400, got %d", r.StatusCode)
	}
	if r := owner.get("/api/v1/evidence?subjectKind=person&subjectId=" + ownerMemberID + "&evidenceKind=residency"); r.StatusCode != 200 {
		t.Fatalf("owner LIST filtered by evidenceKind: want 200, got %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	if r := stranger.get("/api/v1/evidence?subjectKind=person&subjectId=" + ownerMemberID); r.StatusCode != 403 {
		t.Fatalf("stranger LIST owner evidence: want 403, got %d", r.StatusCode)
	}
	if r := owner.get("/api/v1/evidence?subjectKind=person&subjectId=" + missingUUID); r.StatusCode != 404 {
		t.Fatalf("owner LIST missing subject: want 404, got %d", r.StatusCode)
	}

	// Create 400 / 404 on admin & member routes.
	if r := adminPtown.post("/api/v1/admin/evidence", obj("evidenceKind", "residency", "subjectKind", "person", "subjectId", missingUUID, "documentId", docRepl)); r.StatusCode != 404 {
		t.Fatalf("admin CREATE missing subject: want 404, got %d", r.StatusCode)
	}
	if r := owner.post("/api/v1/evidence", obj("evidenceKind", "residency", "subjectKind", "person", "subjectId", ownerMemberID)); r.StatusCode != 400 {
		t.Fatalf("owner CREATE missing source: want 400, got %d", r.StatusCode)
	}
	if r := owner.post("/api/v1/evidence", obj("evidenceKind", "residency", "subjectKind", "person", "subjectId", missingUUID, "documentId", docCustUnv)); r.StatusCode != 404 {
		t.Fatalf("owner CREATE missing subject: want 404, got %d", r.StatusCode)
	}

	// Check 400 / 404 / 409 on admin & member routes.
	if r := adminPtown.post("/api/v1/admin/evidence/"+nilUUID+"/check", nil); r.StatusCode != 400 {
		t.Fatalf("admin CHECK nil id: want 400, got %d", r.StatusCode)
	}
	if r := adminPtown.post("/api/v1/admin/evidence/"+missingUUID+"/check", nil); r.StatusCode != 404 {
		t.Fatalf("admin CHECK missing id: want 404, got %d", r.StatusCode)
	}
	if r := owner.post("/api/v1/evidence/"+nilUUID+"/check", nil); r.StatusCode != 400 {
		t.Fatalf("owner CHECK nil id: want 400, got %d", r.StatusCode)
	}
	if r := owner.post("/api/v1/evidence/"+missingUUID+"/check", nil); r.StatusCode != 404 {
		t.Fatalf("owner CHECK missing id: want 404, got %d", r.StatusCode)
	}
	if r := servicer.post("/api/v1/evidence/"+servEv.Id.String()+"/check", nil); r.StatusCode != 409 {
		t.Fatalf("servicer CHECK superseded: want 409, got %d", r.StatusCode)
	}

	// Update 400 / 404 / 409 on admin & member routes.
	if r := adminPtown.patch("/api/v1/admin/evidence/"+replacedLazy.Id.String(), obj("effectiveOn", "not-a-date")); r.StatusCode != 400 {
		t.Fatalf("admin PATCH bad date: want 400, got %d", r.StatusCode)
	}
	if r := adminPtown.patch("/api/v1/admin/evidence/"+missingUUID, obj("notes", "x")); r.StatusCode != 404 {
		t.Fatalf("admin PATCH missing id: want 404, got %d", r.StatusCode)
	}
	if r := owner.patch("/api/v1/evidence/"+custEv.Id.String(), obj("effectiveOn", "not-a-date")); r.StatusCode != 400 {
		t.Fatalf("owner PATCH bad date: want 400, got %d", r.StatusCode)
	}
	if r := owner.patch("/api/v1/evidence/"+missingUUID, obj("notes", "x")); r.StatusCode != 404 {
		t.Fatalf("owner PATCH missing id: want 404, got %d", r.StatusCode)
	}
	if r := owner.patch("/api/v1/evidence/"+lazyEv.Id.String(), obj("notes", "superseded")); r.StatusCode != 409 {
		t.Fatalf("owner PATCH superseded: want 409, got %d", r.StatusCode)
	}

	// Replace 400 / 403 / 404 / 409 on admin & member routes.
	if r := adminPtown.post("/api/v1/admin/evidence/"+replacedLazy.Id.String()+"/replace", obj()); r.StatusCode != 400 {
		t.Fatalf("admin REPLACE missing source: want 400, got %d", r.StatusCode)
	}
	if r := adminPtown.post("/api/v1/admin/evidence/"+replacedLazy.Id.String()+"/replace", obj("documentId", docStranger)); r.StatusCode != 403 {
		t.Fatalf("admin REPLACE stranger doc: want 403, got %d", r.StatusCode)
	}
	if r := adminPtown.post("/api/v1/admin/evidence/"+missingUUID+"/replace", obj("documentId", docRepl)); r.StatusCode != 404 {
		t.Fatalf("admin REPLACE missing id: want 404, got %d", r.StatusCode)
	}
	if r := owner.post("/api/v1/evidence/"+custEv.Id.String()+"/replace", obj()); r.StatusCode != 400 {
		t.Fatalf("owner REPLACE missing source: want 400, got %d", r.StatusCode)
	}
	if r := owner.post("/api/v1/evidence/"+custEv.Id.String()+"/replace", obj("documentId", docCustUnv, "markChecked", true)); r.StatusCode != 403 {
		t.Fatalf("owner REPLACE markChecked=true: want 403, got %d", r.StatusCode)
	}
	if r := owner.post("/api/v1/evidence/"+missingUUID+"/replace", obj("documentId", docCustUnv)); r.StatusCode != 404 {
		t.Fatalf("owner REPLACE missing id: want 404, got %d", r.StatusCode)
	}
	if r := owner.post("/api/v1/evidence/"+lazyEv.Id.String()+"/replace", obj("documentId", docCustUnv)); r.StatusCode != 409 {
		t.Fatalf("owner REPLACE superseded: want 409, got %d", r.StatusCode)
	}
}
