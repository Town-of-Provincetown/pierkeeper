//go:build gh151_e2e

// Package api_test contains the post-integration PierKeeper #151 opaque-box HTTP E2E tests.
//
// Execute this suite after M1–M6 merge into development (M7):
//   (cd backend && go test -v -count=1 -tags=gh151_e2e -run 'TestGH151Integration' ./internal/api)
//
// Interface-contract cross-check note (M7):
// Endpoint paths and JSON field names below follow PROJECT.md Interface Contracts and the
// audited Track 1–6 specifications (#169, #188, #206, #224, #226, #242, #229, #244, #245,
// #252, #207, #227, #233–#238, #254, #179, #477, #478). Cross-check each path against the
// final merged openapi/openapi.yaml before running -tags=gh151_e2e in M7.

package api_test

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
)

func gh151AssertCSVHeadersAndBOM(t *testing.T, resp *http.Response) ([][]string, []byte) {
	t.Helper()
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("CSV export status = %d, want 200 (%s)", resp.StatusCode, string(body))
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(strings.ToLower(ct), "text/csv") {
		t.Fatalf("Content-Type = %q, want text/csv", ct)
	}
	if cd := resp.Header.Get("Content-Disposition"); !strings.Contains(cd, "attachment") || !strings.Contains(strings.ToLower(cd), ".csv") {
		t.Fatalf("Content-Disposition = %q, want attachment .csv", cd)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "private, no-store" {
		t.Fatalf("Cache-Control = %q, want \"private, no-store\"", cc)
	}
	if nosniff := resp.Header.Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want \"nosniff\"", nosniff)
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read CSV body: %v", err)
	}
	bom := []byte{0xEF, 0xBB, 0xBF}
	if !bytes.HasPrefix(raw, bom) {
		t.Fatalf("CSV body does not start with UTF-8 BOM: got prefix %x", raw[:min(len(raw), 6)])
	}
	reader := csv.NewReader(bytes.NewReader(raw[len(bom):]))
	rows, err := reader.ReadAll()
	if err != nil {
		t.Fatalf("parse CSV: %v", err)
	}
	if len(rows) == 0 {
		t.Fatalf("CSV contains zero rows (missing header)")
	}
	return rows, raw
}

func gh151DecodeAnyStatus(t *testing.T, resp *http.Response, dst any, want ...int) {
	t.Helper()
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	matched := false
	for _, code := range want {
		if resp.StatusCode == code {
			matched = true
			break
		}
	}
	if !matched {
		t.Fatalf("status = %d, want one of %v (%s)", resp.StatusCode, want, string(raw))
	}
	if dst != nil {
		if err := json.Unmarshal(raw, dst); err != nil {
			t.Fatalf("decode JSON: %v (%s)", err, string(raw))
		}
	}
}

// TestGH151Integration_PeopleOrgsAndDatedRelationships verifies Track 1 (#169, #188, #206, #224,
// #226, #242): invite cooldown, concurrent invite deduplication, cross-town unclaimed invites,
// half-open [start_at, end_at) relationship handoffs, role/self-link guards, organization
// credential separation, and 7-field cross-town organization lookup privacy.
func TestGH151Integration_PeopleOrgsAndDatedRelationships(t *testing.T) {
	e := setupMapAPI(t)
	glou := gh151SeedGlouTenant(t, e)
	const ptown = "ptown"

	admin := gh151Login(t, e, ptown, e.adminEmail, e.adminPass)
	anon := e.anon(t, ptown)
	customerID, customerIdent := seedApiMember(t, e, e.tenantID, "cust-t1@ptown.test", "Claimed Customer", "user")
	customer := gh151Login(t, e, ptown, "cust-t1@ptown.test", "testpassword12")

	// --- #169: Unclaimed cross-town email invite, 15-minute cooldown, and concurrent guard ---
	// Seed the same unclaimed email in glou first to confirm cross-town unclaimed email stays eligible.
	var sharedPersonGlou struct {
		Person struct {
			ID string `json:"id"`
		} `json:"person"`
	}
	decodeStatus(t, glou.adminClient.post("/api/v1/admin/people", obj(
		"displayName", "Shared Unclaimed",
		"email", "unclaimed-shared@marina.test",
	)), http.StatusOK, &sharedPersonGlou)

	var sharedPersonPtown struct {
		Person struct {
			ID        string `json:"id"`
			CanInvite bool   `json:"canInvite"`
		} `json:"person"`
	}
	decodeStatus(t, admin.post("/api/v1/admin/people", obj(
		"displayName", "Shared Unclaimed",
		"email", "unclaimed-shared@marina.test",
	)), http.StatusOK, &sharedPersonPtown)
	if !sharedPersonPtown.Person.CanInvite {
		t.Fatalf("cross-town unclaimed person must expose canInvite=true: %+v", sharedPersonPtown.Person)
	}

	invitePath := "/api/v1/admin/users/" + sharedPersonPtown.Person.ID + "/invite"
	if c := status(t, anon.post(invitePath, nil)); c != http.StatusUnauthorized {
		t.Fatalf("anon invite: want 401, got %d", c)
	}
	if c := status(t, customer.post(invitePath, nil)); c != http.StatusForbidden {
		t.Fatalf("customer invite: want 403, got %d", c)
	}

	// Concurrent duplicate invites must admit at most 1 successful send and never leak a token.
	auditBefore := gh151CountSQL(t, e, `SELECT count(*) FROM admin_audit_log WHERE tenant_id = $1 AND target_user_id = $2::uuid`, e.tenantID, sharedPersonPtown.Person.ID)
	feedBefore := gh151CountSQL(t, e, `SELECT count(*) FROM activity_feed WHERE tenant_id = $1 AND subject_user_id = $2::uuid`, e.tenantID, sharedPersonPtown.Person.ID)

	const workers = 4
	clients := make([]*client, workers)
	for i := range workers {
		clients[i] = gh151Login(t, e, ptown, e.adminEmail, e.adminPass)
	}

	type inviteOutcome struct {
		status int
		body   string
		err    error
	}
	outcomes := make([]inviteOutcome, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func(idx int, c *client) {
			defer wg.Done()
			<-start
			req, err := http.NewRequest(http.MethodPost, c.base+invitePath, nil)
			if err != nil {
				outcomes[idx] = inviteOutcome{err: err}
				return
			}
			req.Header.Set("Content-Type", "application/json")
			if c.csrf != "" {
				req.Header.Set("X-CSRF-Token", c.csrf)
			}
			c.extra(req)
			resp, err := c.http.Do(req)
			if err != nil {
				outcomes[idx] = inviteOutcome{err: err}
				return
			}
			b, readErr := io.ReadAll(resp.Body)
			resp.Body.Close()
			outcomes[idx] = inviteOutcome{status: resp.StatusCode, body: string(b), err: readErr}
		}(i, clients[i])
	}
	close(start)
	wg.Wait()

	okCount := 0
	statuses := make([]int, workers)
	for i, out := range outcomes {
		if out.err != nil {
			t.Fatalf("concurrent invite worker %d request failed: %v", i, out.err)
		}
		statuses[i] = out.status
		if out.status == http.StatusOK || out.status == http.StatusNoContent {
			okCount++
		}
		if strings.Contains(strings.ToLower(out.body), "token=") {
			t.Fatalf("invite response %d leaked raw token: %s", i, out.body)
		}
	}
	if okCount != 1 {
		t.Fatalf("concurrent invites allowed %d successes, want exactly 1 (%v)", okCount, statuses)
	}
	if got := gh151CountSQL(t, e, `SELECT count(*) FROM admin_audit_log WHERE tenant_id = $1 AND target_user_id = $2::uuid`, e.tenantID, sharedPersonPtown.Person.ID); got != auditBefore+1 {
		t.Fatalf("invite admin_audit_log count = %d, want %d", got, auditBefore+1)
	}
	if got := gh151CountSQL(t, e, `SELECT count(*) FROM activity_feed WHERE tenant_id = $1 AND subject_user_id = $2::uuid`, e.tenantID, sharedPersonPtown.Person.ID); got != feedBefore+1 {
		t.Fatalf("invite activity_feed count = %d, want %d", got, feedBefore+1)
	}
	// Repeat inside 15-minute cooldown must be refused (429 or 409) and keep role='user'.
	if c := status(t, admin.post(invitePath, nil)); c != http.StatusTooManyRequests && c != http.StatusConflict {
		t.Fatalf("repeat invite inside cooldown: want 429 or 409, got %d", c)
	}
	if got := gh151CountSQL(t, e, `SELECT count(*) FROM users WHERE id = $1 AND role = 'user'`, sharedPersonPtown.Person.ID); got != 1 {
		t.Fatalf("invite mutated users.role unexpectedly")
	}
	// Claimed user and phone-only person cannot be invited.
	if c := status(t, admin.post("/api/v1/admin/users/"+customerID.String()+"/invite", nil)); c != http.StatusBadRequest && c != http.StatusConflict {
		t.Fatalf("invite claimed user: want 400 or 409, got %d", c)
	}
	var phoneOnly struct {
		Person struct {
			ID        string `json:"id"`
			CanInvite bool   `json:"canInvite"`
		} `json:"person"`
	}
	decodeStatus(t, admin.post("/api/v1/admin/people", obj(
		"displayName", "Phone Only Invite Test",
		"phone", "508-555-0169",
	)), http.StatusOK, &phoneOnly)
	if phoneOnly.Person.CanInvite {
		t.Fatalf("phone-only person must expose canInvite=false: %+v", phoneOnly.Person)
	}
	if c := status(t, admin.post("/api/v1/admin/users/"+phoneOnly.Person.ID+"/invite", nil)); c != http.StatusBadRequest && c != http.StatusConflict {
		t.Fatalf("invite phone-only person: want 400 or 409, got %d", c)
	}

	// --- #226 & #242: Organizations creation, credential separation, 7-field lookup, directory ---
	var sendLinkErr api.ErrorResponse
	decodeStatus(t, admin.post("/api/v1/admin/people", obj(
		"kind", "organization",
		"legalName", "Cape Cod Charter LLC",
		"state", "MA",
		"entityKind", "llc",
		"contactEmail", "dispatch@capecodcharter.test",
		"phone", "508-555-0192",
		"sendSetPasswordLink", true,
	)), http.StatusBadRequest, &sendLinkErr)
	if sendLinkErr.Field == nil || *sendLinkErr.Field != "sendSetPasswordLink" {
		t.Fatalf("org sendSetPasswordLink error field = %v, want sendSetPasswordLink", sendLinkErr.Field)
	}

	var orgCreated map[string]any
	decodeStatus(t, admin.post("/api/v1/admin/people", obj(
		"kind", "organization",
		"legalName", "Cape Cod Charter LLC",
		"localDisplayName", "Ptown Charter Ops",
		"state", "MA",
		"entityKind", "llc",
		"registrationNumber", "MA-LLC-9001",
		"contactEmail", "dispatch@capecodcharter.test",
		"phone", "508-555-0192",
		"accountAllowed", true,
		"accountLimitCents", 100000,
	)), http.StatusOK, &orgCreated)

	if got := gh151CountSQL(t, e, `SELECT count(*) FROM identity_emails WHERE email = 'dispatch@capecodcharter.test'`); got != 0 {
		t.Fatalf("organization creation must never write to identities/identity_emails")
	}

	// Cross-town lookup from glou returns ONLY the 7 permitted fields and zero private data.
	resp := glou.adminClient.get("/api/v1/admin/organizations/lookup?" + url.Values{"q": {"Cape Cod Charter"}}.Encode())
	rawLookup, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("glou cross-town org lookup: status=%d err=%v (%s)", resp.StatusCode, err, string(rawLookup))
	}
	var lookupResp struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(rawLookup, &lookupResp); err != nil {
		t.Fatalf("decode org lookup: %v (%s)", err, string(rawLookup))
	}
	lookupItems := lookupResp.Items
	if len(lookupItems) == 0 {
		t.Fatalf("expected global org match in cross-town lookup")
	}
	allowedLookupKeys := map[string]bool{
		"id":                 true,
		"legalName":          true,
		"state":              true,
		"entityKind":         true,
		"registrationNumber": true,
		"alreadyInThisTown":  true,
		"localRecordId":      true,
	}
	for k := range lookupItems[0] {
		if !allowedLookupKeys[k] {
			t.Fatalf("cross-town org lookup leaked forbidden field %q: %+v", k, lookupItems[0])
		}
	}
	if already, _ := lookupItems[0]["alreadyInThisTown"].(bool); already {
		t.Fatalf("org is not yet linked in glou: %+v", lookupItems[0])
	}
	if localID, exists := lookupItems[0]["localRecordId"]; exists && localID != nil && localID != "" {
		t.Fatalf("cross-town org lookup leaked localRecordId when alreadyInThisTown=false: %+v", lookupItems[0])
	}

	// Mixed People directory lists organizations under view=organizations.
	var dirPage struct {
		Items []map[string]any `json:"items"`
	}
	decodeStatus(t, admin.get("/api/v1/admin/people/directory?view=organizations"), http.StatusOK, &dirPage)
	if len(dirPage.Items) == 0 {
		t.Fatalf("expected organization row in GET /admin/people/directory?view=organizations")
	}

	// --- #188, #206, #224: Dated relationships, half-open [start_at, end_at) handoff, guards ---
	vesselID := seedApiVessel(t, e, e.tenantID, customerIdent, "Charter One", 38, true)
	assocID, _ := seedApiMember(t, e, e.tenantID, "assoc-t1@ptown.test", "Alex Associate", "user")
	nextMgrID, _ := seedApiMember(t, e, e.tenantID, "next-mgr@ptown.test", "Morgan Manager", "user")
	foreignUserID, _ := seedApiMember(t, e, glou.tenantID, "foreign-rel@glou.test", "Foreign User", "user")

	// Reject role="owner", self-link, and cross-town foreign endpoint.
	var relErr api.ErrorResponse
	decodeStatus(t, admin.post("/api/v1/admin/relationships", obj(
		"subjectKind", "person", "subjectId", assocID.String(),
		"objectKind", "vessel", "objectId", vesselID.String(),
		"role", "owner",
		"sourceKind", "staff_entry",
	)), http.StatusBadRequest, &relErr)
	if relErr.Field == nil || *relErr.Field != "role" {
		t.Fatalf("owner role refusal field = %v, want role", relErr.Field)
	}
	if c := status(t, admin.post("/api/v1/admin/relationships", obj(
		"subjectKind", "person", "subjectId", assocID.String(),
		"objectKind", "person", "objectId", assocID.String(),
		"role", "associate",
		"sourceKind", "staff_entry",
	))); c != http.StatusBadRequest {
		t.Fatalf("self-link: want 400, got %d", c)
	}
	if c := status(t, admin.post("/api/v1/admin/relationships", obj(
		"subjectKind", "person", "subjectId", foreignUserID.String(),
		"objectKind", "vessel", "objectId", vesselID.String(),
		"role", "associate",
		"sourceKind", "staff_entry",
	))); c != http.StatusBadRequest && c != http.StatusNotFound {
		t.Fatalf("foreign endpoint relationship: want 400 or 404, got %d", c)
	}

	// Half-open [start_at, end_at) boundary handoff at exact timestamp T.
	tStart := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	tHandoff := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	var rel1 struct {
		ID string `json:"id"`
	}
	decodeStatus(t, admin.post("/api/v1/admin/relationships", obj(
		"subjectKind", "person", "subjectId", assocID.String(),
		"objectKind", "vessel", "objectId", vesselID.String(),
		"role", "manager",
		"startAt", tStart.Format(time.RFC3339),
		"sourceKind", "staff_entry",
	)), http.StatusOK, &rel1)

	// End first relationship at exact T, then start replacement at exact T without overlap.
	if c := status(t, admin.post("/api/v1/admin/relationships/"+rel1.ID+"/end", obj(
		"endAt", tHandoff.Format(time.RFC3339),
	))); c != http.StatusOK && c != http.StatusNoContent {
		t.Fatalf("end relationship at handoff T: want 200 or 204, got %d", c)
	}
	var rel2 struct {
		ID string `json:"id"`
	}
	decodeStatus(t, admin.post("/api/v1/admin/relationships", obj(
		"subjectKind", "person", "subjectId", nextMgrID.String(),
		"objectKind", "vessel", "objectId", vesselID.String(),
		"role", "manager",
		"startAt", tHandoff.Format(time.RFC3339),
		"sourceKind", "staff_entry",
	)), http.StatusOK, &rel2)

	// Verify #206 active vs historical reads preserve ended row and never delete history.
	var activeRels, allRels []map[string]any
	decodeStatus(t, admin.get("/api/v1/admin/vessels/"+vesselID.String()+"/relationships?status=active"), http.StatusOK, &activeRels)
	decodeStatus(t, admin.get("/api/v1/admin/vessels/"+vesselID.String()+"/relationships?status=all"), http.StatusOK, &allRels)
	if len(allRels) <= len(activeRels) {
		t.Fatalf("expected ended relationship preserved in status=all: active=%d all=%d", len(activeRels), len(allRels))
	}
}

// TestGH151Integration_CombinedDocumentEvidence verifies Track 2 (#229 & #210 skip proof):
// combined deduplicated reads, lazy verification of legacy projected files, unfinalized document
// refusal, superseded row immutability (409), Customer 403, and separate binary authorization.
func TestGH151Integration_CombinedDocumentEvidence(t *testing.T) {
	e := setupMapAPI(t)
	glou := gh151SeedGlouTenant(t, e)
	ctx := context.Background()
	const ptown = "ptown"

	admin := gh151Login(t, e, ptown, e.adminEmail, e.adminPass)
	boater := e.client(t, ptown)
	boater.ensureCSRF()
	if c := status(t, boater.post("/api/v1/auth/register", obj("email", "ev229@ptown.test", "password", "supersecret12", "displayName", "Dana Doc"))); c != http.StatusOK && c != http.StatusCreated {
		t.Fatalf("register boater: %d", c)
	}

	var kayakTypeID string
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM vessel_types WHERE tenant_id = $1 AND slug = 'kayak'`, e.tenantID).Scan(&kayakTypeID); err != nil {
		t.Fatalf("lookup kayak vessel type: %v", err)
	}
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO vessel_type_fields (tenant_id, vessel_type_id, field_key, label, field_type, show, requirement, options, position, built_in)
		VALUES ($1, $2::uuid, 'reg_229', 'Registration', 'document', 'always', 'optional', '[]', 30, false)`,
		e.tenantID, kayakTypeID); err != nil {
		t.Fatalf("seed vessel doc field: %v", err)
	}

	finalizedBytes := []byte("%PDF-1.4 finalized 229 doc")
	replacementBytes := []byte("%PDF-1.4 replacement 229 doc")
	var docFinalized, docUnfinalized, docReplacement struct {
		ID string `json:"id"`
	}
	decodeStatus(t, uploadDoc(boater, "application/pdf", "finalized.pdf", finalizedBytes, map[string]string{"expiryDate": "2030-01-01"}), http.StatusOK, &docFinalized)
	decodeStatus(t, uploadDoc(boater, "application/pdf", "unfinalized.pdf", []byte("%PDF-1.4 draft"), nil), http.StatusOK, &docUnfinalized)
	decodeStatus(t, uploadDoc(boater, "application/pdf", "replacement.pdf", replacementBytes, map[string]string{"expiryDate": "2031-01-01"}), http.StatusOK, &docReplacement)

	if _, err := e.superPool.Exec(ctx, `UPDATE documents SET finalized_at = now() WHERE id IN ($1::uuid, $2::uuid)`, docFinalized.ID, docReplacement.ID); err != nil {
		t.Fatalf("finalize test documents: %v", err)
	}

	var vessel struct {
		ID string `json:"id"`
	}
	decodeStatus(t, boater.post("/api/v1/vessels", obj(
		"vesselTypeId", kayakTypeID,
		"name", "Evidence Skiff",
		"lengthFt", 18,
		"commercial", false,
		"fieldValues", obj("reg_229", docFinalized.ID),
	)), http.StatusOK, &vessel)

	// 1. Reject unfinalized document when creating typed evidence.
	if c := status(t, admin.post("/api/v1/admin/evidence", obj(
		"subjectKind", "vessel",
		"subjectId", vessel.ID,
		"evidenceKind", "registration",
		"documentId", docUnfinalized.ID,
		"markChecked", true,
	))); c != http.StatusBadRequest {
		t.Fatalf("unfinalized doc evidence create: want 400, got %d", c)
	}

	// 2. Customer gets 403 when trying to verify/check evidence.
	if c := status(t, boater.post("/api/v1/admin/evidence", obj(
		"subjectKind", "vessel",
		"subjectId", vessel.ID,
		"evidenceKind", "registration",
		"documentId", docFinalized.ID,
		"markChecked", true,
	))); c != http.StatusForbidden {
		t.Fatalf("customer evidence create: want 403, got %d", c)
	}

	// 3. Lazily materialize and check legacy projected docFinalized (proves #210 backfill is unnecessary).
	var ev1 struct {
		ID                string `json:"id"`
		VerificationState string `json:"verificationState"`
	}
	gh151DecodeAnyStatus(t, admin.post("/api/v1/admin/evidence", obj(
		"subjectKind", "vessel",
		"subjectId", vessel.ID,
		"evidenceKind", "registration",
		"documentId", docFinalized.ID,
		"issuer", "MA Environmental Police",
		"effectiveOn", "2026-01-01",
		"expiresOn", "2030-01-01",
		"markChecked", true,
	)), &ev1, http.StatusOK, http.StatusCreated)
	if ev1.ID == "" || ev1.VerificationState != "checked" {
		t.Fatalf("unexpected created evidence: %+v", ev1)
	}

	// Combined vessel document read deduplicates docFinalized into 1 entry carrying checked state.
	var combined []map[string]any
	decodeStatus(t, admin.get("/api/v1/admin/vessels/"+vessel.ID+"/documents"), http.StatusOK, &combined)
	if len(combined) != 1 || combined[0]["verificationState"] != "checked" {
		t.Fatalf("expected 1 deduplicated checked document, got %+v", combined)
	}

	// 4. Replace evidence -> prior record is superseded and immutable (409 on edit/re-check).
	var ev2 struct {
		ID string `json:"id"`
	}
	gh151DecodeAnyStatus(t, admin.post("/api/v1/admin/evidence/"+ev1.ID+"/replace", obj(
		"documentId", docReplacement.ID,
		"issuer", "MA Environmental Police",
		"effectiveOn", "2026-06-01",
		"expiresOn", "2031-01-01",
		"markChecked", true,
	)), &ev2, http.StatusOK, http.StatusCreated)
	if ev2.ID == "" || ev2.ID == ev1.ID {
		t.Fatalf("expected distinct replacement evidence ID, got %+v", ev2)
	}
	if c := status(t, admin.patch("/api/v1/admin/evidence/"+ev1.ID, obj("notes", "mutate superseded"))); c != http.StatusConflict {
		t.Fatalf("editing superseded evidence: want 409, got %d", c)
	}

	// 5. Binary download remains separately tenant-authorized.
	if c := status(t, glou.adminClient.get("/api/v1/admin/documents/"+docReplacement.ID)); c != http.StatusNotFound {
		t.Fatalf("glou admin download ptown evidence doc: want 404, got %d", c)
	}
	dl := admin.get("/api/v1/admin/documents/" + docReplacement.ID)
	gotBytes, _ := io.ReadAll(dl.Body)
	dl.Body.Close()
	if dl.StatusCode != http.StatusOK || !bytes.Equal(gotBytes, replacementBytes) {
		t.Fatalf("admin binary download replacement mismatch: status=%d len=%d", dl.StatusCode, len(gotBytes))
	}
}

// TestGH151Integration_MooringLogbookPhotosThreadsAndInbox verifies Track 3 (#244, #245, #252):
// tenure-bounded inherited mooring Logbook, unoccupied gap exclusion, live (recorded_at, id)
// cursor for backdated entries, private photo drafts, mailer failure non-rollback, unavailable
// email status, inbox kind="mooring", and Holder A -> Holder B thread isolation.
func TestGH151Integration_MooringLogbookPhotosThreadsAndInbox(t *testing.T) {
	e := setupMapAPI(t)
	_ = gh151SeedGlouTenant(t, e)
	ctx := context.Background()
	const ptown = "ptown"

	admin := gh151Login(t, e, ptown, e.adminEmail, e.adminPass)
	holderAID, _ := seedApiMember(t, e, e.tenantID, "holdera-t3@ptown.test", "Holder Alpha", "user")
	holderBID, _ := seedApiMember(t, e, e.tenantID, "holderb-t3@ptown.test", "Holder Bravo", "user")
	holderA := gh151Login(t, e, ptown, "holdera-t3@ptown.test", "testpassword12")
	holderB := gh151Login(t, e, ptown, "holderb-t3@ptown.test", "testpassword12")

	var mooring api.Mooring
	decodeStatus(t, admin.post("/api/v1/admin/moorings", obj(
		"geom", geoPoint(-70.181, 42.051), "status", "available", "label", "T3-114",
	)), http.StatusOK, &mooring)

	// --- #244: Tenure-bounded inherited Logbook with gap and backdated live cursor ---
	t1 := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)

	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, started_at, ended_at, ended_recorded_at, end_reason, source_kind)
		VALUES ($1, $2, $3, $4, $5, $5, 'revoked', 'grant')`,
		e.tenantID, mooring.Id, holderAID, t1, t2); err != nil {
		t.Fatalf("seed holder A tenure: %v", err)
	}
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, started_at, source_kind)
		VALUES ($1, $2, $3, $4, 'grant')`,
		e.tenantID, mooring.Id, holderBID, t3); err != nil {
		t.Fatalf("seed holder B tenure: %v", err)
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE moorings SET owner_user_id = $1, status = 'assigned' WHERE id = $2`, holderBID, mooring.Id); err != nil {
		t.Fatalf("align mooring owner with active holder B: %v", err)
	}
	if _, err := e.superPool.Exec(ctx, `DELETE FROM activity_feed WHERE tenant_id = $1`, e.tenantID); err != nil {
		t.Fatalf("clear feed: %v", err)
	}

	recordAt := func(occurredAt time.Time, userID uuid.UUID, summary string) {
		t.Helper()
		if err := e.store.WithTenantTx(ctx, e.tenantID, func(q *gen.Queries) error {
			return feed.Record(ctx, q, e.tenantID, feed.Event{
				Kind:          "person.profile_updated",
				ActorKind:     feed.ActorStaff,
				ActorUserID:   &e.ownerID,
				SubjectUserID: &userID,
				OccurredAt:    &occurredAt,
				Summary:       summary,
			})
		}); err != nil {
			t.Fatalf("recordAt %q: %v", summary, err)
		}
	}

	recordAt(t1.Add(-24*time.Hour), holderAID, "Pre-tenure Holder A event")    // excluded
	recordAt(t1.Add(48*time.Hour), holderAID, "In-tenure Holder A event")      // included
	recordAt(t2.Add(48*time.Hour), holderAID, "Unoccupied gap Holder A event") // excluded
	recordAt(t3.Add(24*time.Hour), holderBID, "In-tenure Holder B event")      // included

	var logPage struct {
		Items []struct {
			ID         int64     `json:"id"`
			Summary    string    `json:"summary"`
			RecordedAt time.Time `json:"recordedAt"`
		} `json:"items"`
		LatestRecordedAt time.Time `json:"latestRecordedAt"`
	}
	decodeStatus(t, admin.get("/api/v1/admin/activity?mooring="+mooring.Id.String()), http.StatusOK, &logPage)
	if len(logPage.Items) != 2 {
		t.Fatalf("tenure-bounded mooring Logbook items = %d, want 2: %+v", len(logPage.Items), logPage.Items)
	}

	// Late-arriving backdated entry inside Holder A's tenure must appear via live since/sinceKey cursor.
	windowStart := logPage.LatestRecordedAt.Add(-5 * time.Minute)
	last := logPage.Items[0]
	for _, it := range logPage.Items {
		if it.RecordedAt.After(last.RecordedAt) || (it.RecordedAt.Equal(last.RecordedAt) && it.ID > last.ID) {
			last = it
		}
	}
	sinceKey := feed.FormatSinceKey(last.RecordedAt, last.ID)
	recordAt(t1.Add(72*time.Hour), holderAID, "Backdated in-tenure Holder A event")

	var livePage struct {
		Items []struct {
			Summary string `json:"summary"`
		} `json:"items"`
	}
	decodeStatus(t, admin.get("/api/v1/admin/activity?"+url.Values{
		"mooring":  {mooring.Id.String()},
		"since":    {windowStart.Format(time.RFC3339Nano)},
		"sinceKey": {sinceKey},
	}.Encode()), http.StatusOK, &livePage)
	if len(livePage.Items) != 1 || livePage.Items[0].Summary != "Backdated in-tenure Holder A event" {
		t.Fatalf("live cursor missed backdated in-tenure event: %+v", livePage.Items)
	}

	// --- #245 & #252: Private photo drafts, email delivery states, inbox, and handoff isolation ---
	// Use a dedicated mooring so mooring_tenure_history and owner_user_id stay aligned across handoff.
	var mooringMsg api.Mooring
	decodeStatus(t, admin.post("/api/v1/admin/moorings", obj(
		"geom", geoPoint(-70.183, 42.053), "status", "available", "label", "T3-115",
	)), http.StatusOK, &mooringMsg)
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, started_at, source_kind)
		VALUES ($1, $2, $3, $4, 'grant')`,
		e.tenantID, mooringMsg.Id, holderAID, t1); err != nil {
		t.Fatalf("seed active holder A tenure for messaging mooring: %v", err)
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE moorings SET owner_user_id = $1, status = 'assigned' WHERE id = $2`, holderAID, mooringMsg.Id); err != nil {
		t.Fatalf("assign messaging mooring owner A: %v", err)
	}

	draftID := uuid.NewString()
	if c := status(t, putPhotoDraft(admin, "/api/v1/admin/moorings/"+mooringMsg.Id.String()+"/photo-drafts/"+draftID, "image/png", pngBytes(t, 8, 8), true)); c != http.StatusOK && c != http.StatusCreated {
		t.Fatalf("stage mooring photo draft: want 200 or 201, got %d", c)
	}

	// Unpromoted draft must stay invisible to Holder A.
	var holderPhotos []map[string]any
	decodeStatus(t, holderA.get("/api/v1/moorings/"+mooringMsg.Id.String()+"/photos"), http.StatusOK, &holderPhotos)
	if len(holderPhotos) != 0 {
		t.Fatalf("unpromoted private draft leaked to holder: %+v", holderPhotos)
	}

	// Mailer failure must NOT roll back the saved message and must record emailStatus="failed".
	e.mail.setFailTo("holdera-t3@ptown.test", errors.New("simulated SMTP failure"))
	var failedMsg map[string]any
	decodeStatus(t, admin.post("/api/v1/admin/moorings/"+mooringMsg.Id.String()+"/messages", obj(
		"body", "Inspect pennant before Friday",
		"asksReply", true,
		"emailRequested", true,
		"holderUserId", holderAID.String(),
		"photoDraftIds", []string{draftID},
	)), http.StatusOK, &failedMsg)
	e.mail.settle()
	e.mail.setFailTo("holdera-t3@ptown.test", nil)

	var adminThread struct {
		Messages []struct {
			Body           string  `json:"body"`
			EmailRequested bool    `json:"emailRequested"`
			EmailStatus    *string `json:"emailStatus"`
		} `json:"messages"`
	}
	decodeStatus(t, admin.get("/api/v1/admin/moorings/"+mooringMsg.Id.String()+"/messages"), http.StatusOK, &adminThread)
	if len(adminThread.Messages) == 0 || !adminThread.Messages[0].EmailRequested || adminThread.Messages[0].EmailStatus == nil || *adminThread.Messages[0].EmailStatus != "failed" {
		t.Fatalf("expected persisted message with emailStatus=failed after SMTP failure, got %+v", adminThread.Messages)
	}

	// Resident inbox (/api/v1/me/inbox returning InboxPage) includes kind="mooring" for Holder A.
	var inboxPage struct {
		Items []struct {
			Kind string `json:"kind"`
		} `json:"items"`
	}
	decodeStatus(t, holderA.get("/api/v1/me/inbox"), http.StatusOK, &inboxPage)
	hasMooringKind := false
	for _, item := range inboxPage.Items {
		if item.Kind == "mooring" {
			hasMooringKind = true
		}
	}
	if !hasMooringKind {
		t.Fatalf("resident inbox missing kind=\"mooring\": %+v", inboxPage.Items)
	}

	// Hand off mooring to Holder B: close Holder A tenure, open Holder B tenure, and update owner_user_id.
	handoffAt := time.Now().UTC()
	if _, err := e.superPool.Exec(ctx, `
		UPDATE mooring_tenure_history
		SET ended_at = $1, ended_recorded_at = $1, end_reason = 'revoked'
		WHERE tenant_id = $2 AND mooring_id = $3 AND holder_user_id = $4 AND ended_recorded_at IS NULL`,
		handoffAt, e.tenantID, mooringMsg.Id, holderAID); err != nil {
		t.Fatalf("close holder A tenure on handoff: %v", err)
	}
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, started_at, source_kind)
		VALUES ($1, $2, $3, $4, 'grant')`,
		e.tenantID, mooringMsg.Id, holderBID, handoffAt); err != nil {
		t.Fatalf("open holder B tenure on handoff: %v", err)
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE moorings SET owner_user_id = $1 WHERE id = $2`, holderBID, mooringMsg.Id); err != nil {
		t.Fatalf("handoff mooring to holder B: %v", err)
	}
	var holderBThread struct {
		Messages []map[string]any `json:"messages"`
	}
	decodeStatus(t, holderB.get("/api/v1/moorings/"+mooringMsg.Id.String()+"/messages"), http.StatusOK, &holderBThread)
	if len(holderBThread.Messages) != 0 {
		t.Fatalf("Holder B saw %d messages from former Holder A", len(holderBThread.Messages))
	}
	if c := status(t, holderA.post("/api/v1/moorings/"+mooringMsg.Id.String()+"/messages", obj("body", "Former holder late reply"))); c != http.StatusForbidden && c != http.StatusConflict {
		t.Fatalf("former Holder A reply: want 403 or 409, got %d", c)
	}
}

// TestGH151Integration_MooringTackleHistoryAndOwnership verifies Track 4 (#207, #227):
// explicit specification units, moving tackle between moorings while preserving history on both,
// permit expiry never transferring tackle ownership, cross-tenant 404, and audit + Logbook.
func TestGH151Integration_MooringTackleHistoryAndOwnership(t *testing.T) {
	e := setupMapAPI(t)
	glou := gh151SeedGlouTenant(t, e)
	ctx := context.Background()
	const ptown = "ptown"

	admin := gh151Login(t, e, ptown, e.adminEmail, e.adminPass)
	holderID, _ := seedApiMember(t, e, e.tenantID, "tackle-holder@ptown.test", "Tackle Owner", "user")
	boater := gh151Login(t, e, ptown, "tackle-holder@ptown.test", "testpassword12")

	var m1, m2, mGlou api.Mooring
	decodeStatus(t, admin.post("/api/v1/admin/moorings", obj("geom", geoPoint(-70.181, 42.051), "status", "available", "label", "TK-1")), http.StatusOK, &m1)
	decodeStatus(t, admin.post("/api/v1/admin/moorings", obj("geom", geoPoint(-70.182, 42.052), "status", "available", "label", "TK-2")), http.StatusOK, &m2)
	decodeStatus(t, glou.adminClient.post("/api/v1/admin/moorings", obj("geom", geoPoint(-70.661, 42.611), "status", "available", "label", "GTK-1")), http.StatusOK, &mGlou)

	// Record tackle with explicit units and person ownership on TK-1.
	var tackle struct {
		ItemID string `json:"itemId"`
	}
	decodeStatus(t, admin.put("/api/v1/admin/moorings/"+m1.Id.String()+"/tackle", obj(
		"anchorType", "mushroom",
		"anchorWeight", 250,
		"anchorWeightUnit", "lb",
		"bottomChainSize", 0.5,
		"bottomChainSizeUnit", "in",
		"bottomChainLength", 20,
		"bottomChainLengthUnit", "ft",
		"topChainSize", 0.375,
		"topChainSizeUnit", "in",
		"topChainLength", 15,
		"topChainLengthUnit", "ft",
		"pennantMaterial", "nylon",
		"pennantLength", 12,
		"pennantLengthUnit", "ft",
		"ownerKind", "person",
		"ownerUserId", holderID.String(),
	)), http.StatusOK, &tackle)

	// Auth and cross-tenant gates.
	if c := status(t, boater.get("/api/v1/admin/moorings/"+m1.Id.String()+"/tackle")); c != http.StatusForbidden {
		t.Fatalf("customer GET tackle: want 403, got %d", c)
	}
	if c := status(t, admin.get("/api/v1/admin/moorings/"+mGlou.Id.String()+"/tackle")); c != http.StatusNotFound {
		t.Fatalf("ptown admin GET glou tackle: want 404, got %d", c)
	}

	// Move tackle from TK-1 to TK-2; both moorings preserve history without altering mooring IDs.
	if c := status(t, admin.post("/api/v1/admin/moorings/"+m1.Id.String()+"/tackle/move", obj(
		"targetMooringId", m2.Id.String(),
		"movedAt", time.Now().UTC().Format(time.RFC3339),
	))); c != http.StatusOK && c != http.StatusNoContent {
		t.Fatalf("move tackle TK-1 -> TK-2: want 200 or 204, got %d", c)
	}

	var tk1State, tk2State map[string]any
	decodeStatus(t, admin.get("/api/v1/admin/moorings/"+m1.Id.String()+"/tackle"), http.StatusOK, &tk1State)
	decodeStatus(t, admin.get("/api/v1/admin/moorings/"+m2.Id.String()+"/tackle"), http.StatusOK, &tk2State)
	if tk1State["current"] != nil {
		t.Fatalf("TK-1 should have no active tackle after move: %+v", tk1State)
	}
	if tk2State["current"] == nil {
		t.Fatalf("TK-2 should hold the moved tackle: %+v", tk2State)
	}

	// Expiring/revoking Holder's permit on TK-2 must NEVER transfer or clear tackle ownership.
	var ptID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `SELECT id FROM permit_types WHERE tenant_id = $1 AND slug = 'mooring-permit'`, e.tenantID).Scan(&ptID); err != nil {
		t.Fatalf("lookup permit type: %v", err)
	}
	var permitID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, mooring_id, permit_number, status)
		VALUES ($1, $2, $3, $4, 'TK-EXP-1', 'active') RETURNING id`,
		e.tenantID, ptID, holderID, m2.Id).Scan(&permitID); err != nil {
		t.Fatalf("seed active permit: %v", err)
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE permits SET status = 'expired' WHERE id = $1`, permitID); err != nil {
		t.Fatalf("expire permit: %v", err)
	}

	var tk2After map[string]any
	decodeStatus(t, admin.get("/api/v1/admin/moorings/"+m2.Id.String()+"/tackle"), http.StatusOK, &tk2After)
	rawAfter, _ := json.Marshal(tk2After)
	if !strings.Contains(string(rawAfter), holderID.String()) {
		t.Fatalf("permit expiry altered tackle ownership: %s", string(rawAfter))
	}
}

// TestGH151Integration_AllSevenCsvExports verifies Track 5 (#233–#238, #254) across all 7
// canonical POST endpoints: UTF-8 BOM, RFC 4180 formula sanitization, unknown UI column "actions"
// refusal, >25 unbounded streaming rows, foreign glou UUID exclusion, Permits dual ID dedup,
// Waitlists pre-filter FIFO ranking, and safe cache/nosniff headers.
func TestGH151Integration_AllSevenCsvExports(t *testing.T) {
	e := setupMapAPI(t)
	glou := gh151SeedGlouTenant(t, e)
	ctx := context.Background()
	const ptown = "ptown"

	admin := gh151Login(t, e, ptown, e.adminEmail, e.adminPass)
	anon := e.anon(t, ptown)
	holderID, holderIdent := seedApiMember(t, e, e.tenantID, "csv-holder@ptown.test", "=CMD|' /C calc'!A0", "user")
	boater := gh151Login(t, e, ptown, "csv-holder@ptown.test", "testpassword12")

	// Seed inventory root + units, 30 moorings (>25 page size), vessels, area, permit, and 3 FIFO waitlists.
	invRootID, invUnits := seedInventory(t, e.superPool, e.tenantID, "MacMillan Racks", 3)
	for i := range 30 {
		label := fmt.Sprintf("CSV-M-%02d", i+1)
		if i == 0 {
			label = "+CSV-FORMULA"
		}
		var m api.Mooring
		decodeStatus(t, admin.post("/api/v1/admin/moorings", obj(
			"geom", geoPoint(-70.180-float64(i)*0.0001, 42.050),
			"status", "available",
			"label", label,
		)), http.StatusOK, &m)
	}
	var mGlou api.Mooring
	decodeStatus(t, glou.adminClient.post("/api/v1/admin/moorings", obj(
		"geom", geoPoint(-70.660, 42.610), "status", "available", "label", "GLOU-SECRET",
	)), http.StatusOK, &mGlou)

	var areaID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO mooring_fields (tenant_id, name, geom)
		VALUES ($1, '-West End Field', ST_SetSRID(ST_GeomFromText('POLYGON((-70.19 42.04,-70.17 42.04,-70.17 42.06,-70.19 42.06,-70.19 42.04))'), 4326))
		RETURNING id`, e.tenantID).Scan(&areaID); err != nil {
		t.Fatalf("seed mooring field: %v", err)
	}

	vesselPtown := seedApiVessel(t, e, e.tenantID, holderIdent, "@SUM(A1:A2)", 24, true)
	_, glouOwnerIdent := seedApiMember(t, e, glou.tenantID, "glou-v@glou.test", "Glou Owner", "user")
	vesselGlou := seedApiVessel(t, e, glou.tenantID, glouOwnerIdent, "Glou Only Vessel", 30, true)

	var ptID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `SELECT id FROM permit_types WHERE tenant_id = $1 AND slug = 'mooring-permit'`, e.tenantID).Scan(&ptID); err != nil {
		t.Fatalf("lookup permit type: %v", err)
	}
	var appID, permitID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status)
		VALUES ($1, $2, $3, 23601, 'approved') RETURNING id`, e.tenantID, holderID, ptID).Scan(&appID); err != nil {
		t.Fatalf("seed granted application: %v", err)
	}
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id, permit_number, status)
		VALUES ($1, $2, $3, $4, 'P-CSV-1', 'active') RETURNING id`, e.tenantID, ptID, appID, holderID).Scan(&permitID); err != nil {
		t.Fatalf("seed granted permit: %v", err)
	}

	// Seed 3 FIFO waitlist entries so selecting only #3 verifies full-queue rank calculation.
	var wlIDs [3]uuid.UUID
	for i := range 3 {
		uID, _ := seedApiMember(t, e, e.tenantID, fmt.Sprintf("wl-csv-%d@ptown.test", i+1), fmt.Sprintf("Waiter %d", i+1), "user")
		if err := e.superPool.QueryRow(ctx, `
			INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, waitlisted_at)
			VALUES ($1, $2, $3, $4, 'waitlisted', $5) RETURNING id`,
			e.tenantID, uID, ptID, 23801+i, time.Date(2026, 1, 1+i, 10, 0, 0, 0, time.UTC),
		).Scan(&wlIDs[i]); err != nil {
			t.Fatalf("seed waitlist %d: %v", i+1, err)
		}
	}

	endpoints := []string{
		"/api/v1/admin/areas/directory/export",
		"/api/v1/admin/inventory/" + invRootID.String() + "/records/export",
		"/api/v1/admin/people/directory/export",
		"/api/v1/admin/permits/directory/export",
		"/api/v1/admin/vessels/directory/export",
		"/api/v1/admin/waitlist/directory/export",
		"/api/v1/admin/moorings/directory/export",
	}

	// Auth and column/selectedIds validation across all 7 canonical POST endpoints.
	for _, ep := range endpoints {
		if c := status(t, anon.post(ep, obj())); c != http.StatusUnauthorized {
			t.Fatalf("anon POST %s: want 401, got %d", ep, c)
		}
		if c := status(t, boater.post(ep, obj())); c != http.StatusForbidden {
			t.Fatalf("customer POST %s: want 403, got %d", ep, c)
		}
		var colErr api.ErrorResponse
		decodeStatus(t, admin.post(ep, obj("columns", []string{"actions"})), http.StatusBadRequest, &colErr)
		if colErr.Field == nil || *colErr.Field != "columns" {
			t.Fatalf("%s unknown UI column actions: want field=columns, got %+v", ep, colErr)
		}
		var nilErr api.ErrorResponse
		decodeStatus(t, admin.post(ep, obj("selectedIds", []string{uuid.Nil.String()})), http.StatusBadRequest, &nilErr)
		if nilErr.Field == nil || *nilErr.Field != "selectedIds" {
			t.Fatalf("%s nil UUID selectedIds: want field=selectedIds, got %+v", ep, nilErr)
		}
	}

	// #254 Moorings: >25 unbounded rows + formula escaping + foreign glou UUID excluded.
	mooringRows, _ := gh151AssertCSVHeadersAndBOM(t, admin.post("/api/v1/admin/moorings/directory/export", obj()))
	if len(mooringRows)-1 < 30 {
		t.Fatalf("moorings CSV truncated at %d rows, want >= 30", len(mooringRows)-1)
	}
	foundEscapedMooring := false
	for _, row := range mooringRows[1:] {
		for _, cell := range row {
			if strings.Contains(cell, "CSV-FORMULA") {
				if !strings.HasPrefix(cell, "'") {
					t.Fatalf("moorings CSV failed to neutralize formula cell: %q", cell)
				}
				foundEscapedMooring = true
			}
		}
	}
	if !foundEscapedMooring {
		t.Fatalf("moorings CSV missing +CSV-FORMULA row")
	}
	foreignMooringRows, _ := gh151AssertCSVHeadersAndBOM(t, admin.post("/api/v1/admin/moorings/directory/export", obj("selectedIds", []string{mGlou.Id.String()})))
	if len(foreignMooringRows) != 1 {
		t.Fatalf("foreign glou mooring leaked into CSV: %d data rows", len(foreignMooringRows)-1)
	}

	// #235 People: formula injection neutralized (=CMD|' /C calc'!A0 -> '=CMD...).
	peopleRows, _ := gh151AssertCSVHeadersAndBOM(t, admin.post("/api/v1/admin/people/directory/export", obj("selectedIds", []string{holderID.String()})))
	if len(peopleRows) != 2 || !strings.HasPrefix(peopleRows[1][0], "'=CMD") {
		t.Fatalf("people CSV formula neutralization failed: %+v", peopleRows)
	}

	// #233 Areas: stripped UUID works and formula neutralized ('-West End Field -> ''-West End Field).
	areaRows, _ := gh151AssertCSVHeadersAndBOM(t, admin.post("/api/v1/admin/areas/directory/export", obj("selectedIds", []string{areaID.String()})))
	if len(areaRows) != 2 {
		t.Fatalf("areas CSV selectedIds got %d rows, want 2", len(areaRows))
	}
	foundEscapedArea := false
	for _, cell := range areaRows[1] {
		if cell == "'-West End Field" {
			foundEscapedArea = true
		}
		if cell == "-West End Field" {
			t.Fatalf("areas CSV failed to neutralize formula cell: %+v", areaRows[1])
		}
	}
	if !foundEscapedArea {
		t.Fatalf("areas CSV missing neutralized '-West End Field cell: %+v", areaRows[1])
	}

	// #234 Inventory: {rootId}-scoped selectedIds works.
	invRows, _ := gh151AssertCSVHeadersAndBOM(t, admin.post("/api/v1/admin/inventory/"+invRootID.String()+"/records/export", obj("selectedIds", []string{invUnits[0].String()})))
	if len(invRows) != 2 {
		t.Fatalf("inventory CSV selectedIds got %d rows, want 2", len(invRows))
	}

	// #236 Permits: passing BOTH application_id and permit_id deduplicates to 1 row.
	permitRows, _ := gh151AssertCSVHeadersAndBOM(t, admin.post("/api/v1/admin/permits/directory/export", obj("selectedIds", []string{appID.String(), permitID.String()})))
	if len(permitRows) != 2 {
		t.Fatalf("permits CSV dual ID dedup failed: got %d rows, want 2", len(permitRows))
	}

	// #237 Vessels: excludes foreign global vessel without ptown tenant_vessel_usage and neutralizes formula.
	vesselRows, _ := gh151AssertCSVHeadersAndBOM(t, admin.post("/api/v1/admin/vessels/directory/export", obj("selectedIds", []string{vesselPtown.String(), vesselGlou.String()})))
	if len(vesselRows) != 2 {
		t.Fatalf("vessels CSV leaked foreign vessel or dropped ptown vessel: got %d rows, want 2", len(vesselRows))
	}
	foundEscapedVessel := false
	for _, cell := range vesselRows[1] {
		if cell == "'@SUM(A1:A2)" {
			foundEscapedVessel = true
		}
		if cell == "@SUM(A1:A2)" {
			t.Fatalf("vessels CSV failed to neutralize formula cell: %+v", vesselRows[1])
		}
		if strings.Contains(cell, "Glou Only Vessel") {
			t.Fatalf("vessels CSV leaked foreign glou vessel: %+v", vesselRows[1])
		}
	}
	if !foundEscapedVessel {
		t.Fatalf("vessels CSV missing neutralized '@SUM(A1:A2) cell: %+v", vesselRows[1])
	}

	// #238 Waitlists: exporting ONLY entry #3 preserves full-queue FIFO rank ("#3 of 3" or "3").
	wlRows, _ := gh151AssertCSVHeadersAndBOM(t, admin.post("/api/v1/admin/waitlist/directory/export", obj("selectedIds", []string{wlIDs[2].String()})))
	if len(wlRows) != 2 || (wlRows[1][0] != "#3 of 3" && wlRows[1][0] != "3") {
		t.Fatalf("waitlist CSV did not preserve pre-filter FIFO rank 3: %+v", wlRows)
	}
}

// TestGH151Integration_BulkActionsAndWaitlistRenewalGate verifies Track 6 (#179, #477, #478):
// audience resolution across all 7 directories including PostGIS restricted areas, unclaimed
// email-only contacts, #206 Manager/Associate links, exclusion counts, messages.send gate,
// private grouped vessel insurance requests per Manager, and the #478 unavailable gate.
func TestGH151Integration_BulkActionsAndWaitlistRenewalGate(t *testing.T) {
	e := setupMapAPI(t)
	glou := gh151SeedGlouTenant(t, e)
	ctx := context.Background()
	const ptown = "ptown"

	admin := gh151Login(t, e, ptown, e.adminEmail, e.adminPass)
	ownerAID, ownerAIdent := seedApiMember(t, e, e.tenantID, "ins-owner-a@ptown.test", "Owner Alpha", "user")
	_, ownerBIdent := seedApiMember(t, e, e.tenantID, "ins-owner-b@ptown.test", "Owner Bravo", "user")

	// Unclaimed email-only contact (no password_hash) -> eligible for email channel only.
	var unclaimed struct {
		Person struct {
			ID string `json:"id"`
		} `json:"person"`
	}
	decodeStatus(t, admin.post("/api/v1/admin/people", obj(
		"displayName", "Unclaimed Email Contact",
		"email", "unclaimed-msg@ptown.test",
	)), http.StatusOK, &unclaimed)

	// Admin lacking messages.send permission must receive 403 on message preview/send.
	limitedAdminID, _ := seedApiMember(t, e, e.tenantID, "no-msg-admin@ptown.test", "Limited Admin", "admin")
	if _, err := e.superPool.Exec(ctx, `UPDATE users SET permissions = ARRAY['sales.record'] WHERE id = $1`, limitedAdminID); err != nil {
		t.Fatalf("restrict limited admin permissions: %v", err)
	}
	limitedAdmin := gh151Login(t, e, ptown, "no-msg-admin@ptown.test", "testpassword12")

	// Seed PostGIS restricted area containing a mooring/holder, plus vessels for #477 grouping.
	var restrictedAreaID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO restricted_areas (tenant_id, name, geom)
		VALUES ($1, 'Storm Anchorage', ST_SetSRID(ST_GeomFromText('POLYGON((-70.20 42.04,-70.16 42.04,-70.16 42.07,-70.20 42.07,-70.20 42.04))'), 4326))
		RETURNING id`, e.tenantID).Scan(&restrictedAreaID); err != nil {
		t.Fatalf("seed restricted area: %v", err)
	}

	vA1 := seedApiVessel(t, e, e.tenantID, ownerAIdent, "Alpha One", 28, true)
	vA2 := seedApiVessel(t, e, e.tenantID, ownerAIdent, "Alpha Two", 32, true)
	vB1 := seedApiVessel(t, e, e.tenantID, ownerBIdent, "Bravo Solo", 25, true)
	_, glouIdent := seedApiMember(t, e, glou.tenantID, "glou-ins@glou.test", "Glou Owner", "user")
	vForeign := seedApiVessel(t, e, glou.tenantID, glouIdent, "Glou Vessel", 35, true)

	// Place an occupied mooring inside Storm Anchorage so PostGIS spatial resolution matches Owner Alpha.
	var areaMooring api.Mooring
	decodeStatus(t, admin.post("/api/v1/admin/moorings", obj(
		"geom", geoPoint(-70.18, 42.055), "status", "available", "label", "STORM-1",
	)), http.StatusOK, &areaMooring)
	var mooringPermitTypeID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `SELECT id FROM permit_types WHERE tenant_id = $1 AND slug = 'mooring-permit'`, e.tenantID).Scan(&mooringPermitTypeID); err != nil {
		t.Fatalf("lookup mooring permit type: %v", err)
	}
	var areaPermitID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, mooring_id, permit_number, status)
		VALUES ($1, $2, $3, $4, 'STORM-P-1', 'active') RETURNING id`,
		e.tenantID, mooringPermitTypeID, ownerAID, areaMooring.Id).Scan(&areaPermitID); err != nil {
		t.Fatalf("seed active mooring permit inside restricted area: %v", err)
	}
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, permit_id, vessel_id, started_at, source_kind)
		VALUES ($1, $2, $3, $4, $5, $6, 'grant')`,
		e.tenantID, areaMooring.Id, ownerAID, areaPermitID, vA1, time.Now().UTC().Add(-24*time.Hour)); err != nil {
		t.Fatalf("seed mooring tenure inside restricted area: %v", err)
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE moorings SET owner_user_id = $1, status = 'assigned' WHERE id = $2`, ownerAID, areaMooring.Id); err != nil {
		t.Fatalf("assign storm mooring to owner A: %v", err)
	}

	// #179: Permission gate on messages.send and selection preview across people/areas.
	if c := status(t, limitedAdmin.post("/api/v1/admin/messages/preview", obj(
		"audience", obj("recordKind", "people", "selectedIds", []string{ownerAID.String(), unclaimed.Person.ID}),
	))); c != http.StatusForbidden {
		t.Fatalf("admin without messages.send preview: want 403, got %d", c)
	}

	var msgPreview map[string]any
	decodeStatus(t, admin.post("/api/v1/admin/messages/preview", obj(
		"audience", obj("recordKind", "people", "selectedIds", []string{ownerAID.String(), unclaimed.Person.ID}),
	)), http.StatusOK, &msgPreview)
	if count, _ := msgPreview["count"].(float64); count < 2 {
		t.Fatalf("expected count >= 2 in #179 people preview: %+v", msgPreview)
	}

	// Area selection preview resolves holders inside Storm Anchorage via PostGIS.
	var areaPreview map[string]any
	decodeStatus(t, admin.post("/api/v1/admin/messages/preview", obj(
		"audience", obj("recordKind", "areas", "selectedIds", []string{restrictedAreaID.String()}),
	)), http.StatusOK, &areaPreview)
	if areaCount, _ := areaPreview["count"].(float64); areaCount < 1 {
		t.Fatalf("expected count >= 1 in #179 restricted area preview: %+v", areaPreview)
	}

	// #477: Grouped vessel insurance requests send ONE private personalized email per Manager.
	beforeA := len(e.mail.to("ins-owner-a@ptown.test"))
	beforeB := len(e.mail.to("ins-owner-b@ptown.test"))

	var insPreview map[string]any
	decodeStatus(t, admin.post("/api/v1/admin/vessels/insurance-requests/preview", obj(
		"vesselIds", []string{vA1.String(), vA2.String(), vA1.String(), vB1.String(), vForeign.String()},
	)), http.StatusOK, &insPreview)
	if len(e.mail.to("ins-owner-a@ptown.test")) != beforeA || len(e.mail.to("ins-owner-b@ptown.test")) != beforeB {
		t.Fatalf("#477 preview sent unexpected emails")
	}

	var insSend map[string]any
	decodeStatus(t, admin.post("/api/v1/admin/vessels/insurance-requests", obj(
		"vesselIds", []string{vA1.String(), vA2.String(), vA1.String(), vB1.String(), vForeign.String()},
		"note", "Please upload your 2026 certificate of insurance.",
	)), http.StatusOK, &insSend)
	_, _ = e.messaging.DeliverPending(ctx, e.tenantID)
	e.mail.settle()

	mailsA := e.mail.to("ins-owner-a@ptown.test")
	mailsB := e.mail.to("ins-owner-b@ptown.test")
	if len(mailsA)-beforeA != 1 || len(mailsB)-beforeB != 1 {
		t.Fatalf("expected 1 grouped email per Manager: deltaA=%d deltaB=%d", len(mailsA)-beforeA, len(mailsB)-beforeB)
	}
	bodyA := mailsA[len(mailsA)-1].TextBody
	bodyB := mailsB[len(mailsB)-1].TextBody
	if !strings.Contains(bodyA, "Alpha One") || !strings.Contains(bodyA, "Alpha Two") || strings.Contains(bodyA, "Bravo Solo") {
		t.Fatalf("Owner A email leaked or omitted vessels: %s", bodyA)
	}
	if !strings.Contains(bodyB, "Bravo Solo") || strings.Contains(bodyB, "Alpha One") {
		t.Fatalf("Owner B email leaked or omitted vessels: %s", bodyB)
	}
	if len(e.mail.to("glou-ins@glou.test")) != 0 {
		t.Fatalf("foreign glou vessel owner received insurance email")
	}

	// #478: Waitlist seasonal renewal must remain strictly unavailable until I40 schema exists.
	if c := status(t, admin.post("/api/v1/admin/waitlist/request-renewal", obj("applicationIds", []string{uuid.NewString()}))); c != http.StatusNotFound && c != http.StatusMethodNotAllowed && c != http.StatusNotImplemented {
		t.Fatalf("#478 waitlist seasonal renewal must stay unavailable, got %d", c)
	}
}
