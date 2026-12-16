package api_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func seedTownAdmin(t *testing.T, e *env, root *client, slug, email, password string) *client {
	t.Helper()
	r := root.post("/api/v1/admin/users", obj("email", email, "tenantSlug", slug))
	if r.StatusCode != http.StatusOK {
		t.Fatalf("seed admin %s in %s: %d", email, slug, r.StatusCode)
	}
	r.Body.Close()
	tok := e.mailer.token()
	c := e.client(t, slug)
	c.ensureCSRF()
	if r := c.post("/api/v1/auth/set-password", obj("token", tok, "password", password)); r.StatusCode != http.StatusNoContent {
		t.Fatalf("claim %s: %d", email, r.StatusCode)
	}
	if r := c.post("/api/v1/auth/login", obj("email", email, "password", password)); r.StatusCode != http.StatusOK {
		t.Fatalf("login %s: %d", email, r.StatusCode)
	}
	return c
}

func assertLookupItemPrivacy(t *testing.T, rawBody []byte, items []map[string]any, forbiddenSubstrings ...string) {
	t.Helper()
	allowed := map[string]bool{
		"id":                 true,
		"legalName":          true,
		"state":              true,
		"entityKind":         true,
		"registrationNumber": true,
		"alreadyInThisTown":  true,
		"localRecordId":      true,
	}
	forbiddenKeys := []string{
		"contactEmail", "email", "phone", "mailingAddress", "localDisplayName",
		"accountAllowed", "accountLimitCents", "tenantId", "tenants", "towns",
		"townCount", "people", "managers", "associates", "status", "sourceKind",
		"sourceRef", "createdByIdentityId",
	}
	for i, item := range items {
		for k := range item {
			if !allowed[k] {
				t.Fatalf("lookup item[%d] exposed disallowed key %q: %v", i, k, item)
			}
		}
		for _, fk := range forbiddenKeys {
			if _, exists := item[fk]; exists {
				t.Fatalf("lookup item[%d] leaked forbidden key %q: %v", i, fk, item)
			}
		}
		inTown, _ := item["alreadyInThisTown"].(bool)
		if !inTown {
			if v, exists := item["localRecordId"]; exists && v != nil {
				t.Fatalf("lookup item[%d] populated localRecordId when alreadyInThisTown=false: %v", i, item)
			}
		} else {
			if v, exists := item["localRecordId"]; !exists || v == nil || v == "" {
				t.Fatalf("lookup item[%d] missing localRecordId when alreadyInThisTown=true: %v", i, item)
			}
		}
	}
	rawStr := string(rawBody)
	for _, sub := range forbiddenSubstrings {
		if sub != "" && strings.Contains(rawStr, sub) {
			t.Fatalf("response body leaked forbidden private substring %q: %s", sub, rawStr)
		}
	}
}

// TestOrganizationCreateAndLookupE2E exercises POST /api/v1/admin/people (kind=organization)
// and GET /api/v1/admin/organizations/lookup end-to-end against real PostGIS, covering auth
// guards, strict credential separation, validation errors, cross-town lookup privacy, reuse,
// conflicts, nameless-state warnings, explicit linking, concurrency, and audit/Logbook rows.
func TestOrganizationCreateAndLookupE2E(t *testing.T) {
	e := setupAPI(t)
	ctx := context.Background()
	root := e.superAdmin(t)

	adminA := seedTownAdmin(t, e, root, "ptown", "admin@ptown.test", "adminpw12345")
	adminB := seedTownAdmin(t, e, root, "glou", "admin@glou.test", "adminpw12345")

	pool, err := pgxpool.New(ctx, e.superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	countSQL := func(sql string, args ...any) int {
		t.Helper()
		var c int
		if err := pool.QueryRow(ctx, sql, args...).Scan(&c); err != nil {
			t.Fatal(err)
		}
		return c
	}

	// 1. Auth guards: 401 anonymous, 403 customer, 403 foreign-town admin on both endpoints.
	anon := e.client(t, "ptown")
	anon.ensureCSRF()
	if c := status(t, anon.post("/api/v1/admin/people", obj("kind", "organization", "legalName", "Anon LLC", "entityKind", "llc"))); c != http.StatusUnauthorized {
		t.Fatalf("anon create org: want 401, got %d", c)
	}
	if c := status(t, anon.get("/api/v1/admin/organizations/lookup?q=menantic")); c != http.StatusUnauthorized {
		t.Fatalf("anon lookup org: want 401, got %d", c)
	}

	cust := e.client(t, "ptown")
	cust.ensureCSRF()
	if c := status(t, cust.post("/api/v1/auth/register", obj("email", "cust@ptown.test", "password", "supersecret12"))); c != 200 && c != 201 {
		t.Fatalf("register customer: %d", c)
	}
	e.giveRecord(t, "cust@ptown.test")
	if c := status(t, cust.post("/api/v1/admin/people", obj("kind", "organization", "legalName", "Cust LLC", "entityKind", "llc"))); c != http.StatusForbidden {
		t.Fatalf("customer create org: want 403, got %d", c)
	}
	if c := status(t, cust.get("/api/v1/admin/organizations/lookup?q=menantic")); c != http.StatusForbidden {
		t.Fatalf("customer lookup org: want 403, got %d", c)
	}

	// Town B admin calling Town A endpoints must get 403.
	adminBAtPtown := &client{t: t, base: "http://harbor.app/ptown", http: adminB.http, csrf: adminB.csrf}
	if c := status(t, adminBAtPtown.post("/api/v1/admin/people", obj("kind", "organization", "legalName", "Foreign LLC", "entityKind", "llc"))); c != http.StatusForbidden {
		t.Fatalf("foreign admin create org: want 403, got %d", c)
	}
	if c := status(t, adminBAtPtown.get("/api/v1/admin/organizations/lookup?q=menantic")); c != http.StatusForbidden {
		t.Fatalf("foreign admin lookup org: want 403, got %d", c)
	}

	// 2. 400 validation errors on POST /admin/people (org) and GET /admin/organizations/lookup.
	type errBody struct {
		Message          string           `json:"message"`
		Field            string           `json:"field"`
		ExistingId       string           `json:"existingId"`
		ExistingPersonId string           `json:"existingPersonId"`
		Candidates       []map[string]any `json:"candidates"`
	}
	for _, tc := range []struct {
		name  string
		body  map[string]any
		field string
	}{
		{"bad kind", obj("kind", "vessel", "legalName", "X", "entityKind", "llc"), "kind"},
		{"sendSetPasswordLink", obj("kind", "organization", "legalName", "Acme LLC", "entityKind", "llc", "contactEmail", "a@acme.test", "sendSetPasswordLink", true), "sendSetPasswordLink"},
		{"email instead of contactEmail", obj("kind", "organization", "legalName", "Acme LLC", "entityKind", "llc", "email", "a@acme.test"), "email"},
		{"missing legalName", obj("kind", "organization", "entityKind", "llc"), "legalName"},
		{"punctuation legalName", obj("kind", "organization", "legalName", "!!!", "entityKind", "llc"), "legalName"},
		{"bad state", obj("kind", "organization", "legalName", "Acme LLC", "state", "MASS", "entityKind", "llc"), "state"},
		{"bad entityKind", obj("kind", "organization", "legalName", "Acme LLC", "entityKind", "partnership"), "entityKind"},
		{"bad phone", obj("kind", "organization", "legalName", "Acme LLC", "entityKind", "llc", "phone", "555-0100"), "phone"},
		{"bad contactEmail", obj("kind", "organization", "legalName", "Acme LLC", "entityKind", "llc", "contactEmail", "not-an-email"), "contactEmail"},
		{"incomplete mailingAddress", obj("kind", "organization", "legalName", "Acme LLC", "entityKind", "llc", "mailingAddress", obj("street", "1 Pier Way")), "mailingAddress"},
		{"negative accountLimitCents", obj("kind", "organization", "legalName", "Acme LLC", "entityKind", "llc", "accountAllowed", true, "accountLimitCents", -10), "accountLimitCents"},
	} {
		r := adminA.post("/api/v1/admin/people", tc.body)
		if r.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s: want 400, got %d", tc.name, r.StatusCode)
		}
		var eb errBody
		decode(t, r, &eb)
		if eb.Field != tc.field || eb.Message == "" {
			t.Fatalf("%s: got %+v, want field=%q", tc.name, eb, tc.field)
		}
	}
	for _, tc := range []struct {
		name  string
		path  string
		field string
	}{
		{"lookup bad state", "/api/v1/admin/organizations/lookup?q=acme&state=MASS", "state"},
		{"lookup limit zero", "/api/v1/admin/organizations/lookup?q=acme&limit=0", "limit"},
		{"lookup limit over max", "/api/v1/admin/organizations/lookup?q=acme&limit=99", "limit"},
	} {
		r := adminA.get(tc.path)
		if r.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s: want 400, got %d", tc.name, r.StatusCode)
		}
		var eb errBody
		decode(t, r, &eb)
		if eb.Field != tc.field || eb.Message == "" {
			t.Fatalf("%s: got %+v, want field=%q", tc.name, eb, tc.field)
		}
	}

	// 3. Create new organization in Town A and verify strict credential separation.
	identsBefore := countSQL(`SELECT count(*) FROM identities`)
	emailsBefore := countSQL(`SELECT count(*) FROM identity_emails`)
	usersBefore := countSQL(`SELECT count(*) FROM users`)
	tokensBefore := countSQL(`SELECT count(*) FROM identity_auth_tokens`)
	mailCountBefore := len(e.mailer.to("secret-billing@towna.test"))

	r := adminA.post("/api/v1/admin/people", obj(
		"kind", "organization",
		"legalName", "Menantic Marine Services LLC",
		"localDisplayName", "Secret Town A Alias",
		"state", "ma",
		"registrationNumber", "MA-9001",
		"entityKind", "llc",
		"mailingAddress", obj("street", "77 Secret Dock", "city", "Provincetown", "state", "MA", "zip", "02657"),
		"phone", "(508) 555-0191",
		"contactEmail", "Secret-Billing@TownA.test",
		"accountAllowed", true,
		"accountLimitCents", 25000,
	))
	if r.StatusCode != http.StatusOK {
		t.Fatalf("create org A: want 200, got %d", r.StatusCode)
	}
	var createResA struct {
		RecordKind           string `json:"recordKind"`
		ExistingAccount      bool   `json:"existingAccount"`
		ExistingOrganization bool   `json:"existingOrganization"`
		Person               any    `json:"person"`
		Organization         struct {
			Id                 string  `json:"id"`
			OrganizationId     string  `json:"organizationId"`
			LegalName          string  `json:"legalName"`
			LocalDisplayName   *string `json:"localDisplayName"`
			EntityKind         string  `json:"entityKind"`
			State              string  `json:"state"`
			RegistrationNumber string  `json:"registrationNumber"`
			Status             string  `json:"status"`
			AccountAllowed     bool    `json:"accountAllowed"`
			AccountLimitCents  *int    `json:"accountLimitCents"`
		} `json:"organization"`
	}
	decode(t, r, &createResA)
	if createResA.RecordKind != "organization" || createResA.Person != nil || createResA.ExistingAccount || createResA.ExistingOrganization {
		t.Fatalf("create org A envelope: %+v", createResA)
	}
	orgA := createResA.Organization
	if orgA.Id == "" || orgA.OrganizationId == "" || orgA.Id == orgA.OrganizationId ||
		orgA.LegalName != "Menantic Marine Services LLC" || orgA.State != "MA" ||
		orgA.RegistrationNumber != "MA-9001" || orgA.EntityKind != "llc" || orgA.Status != "active" ||
		orgA.LocalDisplayName == nil || *orgA.LocalDisplayName != "Secret Town A Alias" ||
		!orgA.AccountAllowed || orgA.AccountLimitCents == nil || *orgA.AccountLimitCents != 25000 {
		t.Fatalf("create org A payload: %+v", orgA)
	}

	// ZERO rows added to identities, identity_emails, users, identity_auth_tokens; ZERO emails sent.
	if countSQL(`SELECT count(*) FROM identities`) != identsBefore ||
		countSQL(`SELECT count(*) FROM identity_emails`) != emailsBefore ||
		countSQL(`SELECT count(*) FROM users`) != usersBefore ||
		countSQL(`SELECT count(*) FROM identity_auth_tokens`) != tokensBefore {
		t.Fatal("organization creation touched credential or user tables")
	}
	if len(e.mailer.to("secret-billing@towna.test")) != mailCountBefore {
		t.Fatal("organization creation sent an email")
	}
	if countSQL(`SELECT count(*) FROM admin_audit_log WHERE action='organization.created' AND target_user_id IS NULL AND detail->>'organizationRecordId'=$1`, orgA.Id) != 1 {
		t.Fatal("expected organization.created audit row")
	}
	if countSQL(`SELECT count(*) FROM activity_feed WHERE kind='organization.created' AND subject_user_id IS NULL AND link=$1`, "/console/organizations/"+orgA.Id) != 1 {
		t.Fatal("expected organization.created Logbook row")
	}

	// 4. Cross-town lookup privacy: Town B sees ONLY the 7 safe fields (localRecordId omitted when false) and ZERO Town A private data.
	lookupResp := adminB.get("/api/v1/admin/organizations/lookup?q=menantic&state=ma")
	if lookupResp.StatusCode != http.StatusOK {
		t.Fatalf("town B lookup: %d", lookupResp.StatusCode)
	}
	rawLookup, err := io.ReadAll(lookupResp.Body)
	lookupResp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	var lookupPayload struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(rawLookup, &lookupPayload); err != nil {
		t.Fatalf("decode raw lookup: %v (%s)", err, string(rawLookup))
	}
	if len(lookupPayload.Items) != 1 {
		t.Fatalf("town B lookup items = %v, want 1", lookupPayload.Items)
	}
	assertLookupItemPrivacy(t, rawLookup, lookupPayload.Items,
		"Secret Town A Alias", "secret-billing@towna.test", "+15085550191", "77 Secret Dock", "ptown", "Provincetown", orgA.Id)
	if lookupPayload.Items[0]["id"] != orgA.OrganizationId || lookupPayload.Items[0]["alreadyInThisTown"] != false {
		t.Fatalf("town B lookup item = %v", lookupPayload.Items[0])
	}

	// Town A lookup sees alreadyInThisTown=true and its own localRecordId.
	lookupRespA := adminA.get("/api/v1/admin/organizations/lookup?q=menantic")
	if lookupRespA.StatusCode != http.StatusOK {
		t.Fatalf("town A lookup: %d", lookupRespA.StatusCode)
	}
	rawLookupA, _ := io.ReadAll(lookupRespA.Body)
	lookupRespA.Body.Close()
	var lookupPayloadA struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(rawLookupA, &lookupPayloadA); err != nil {
		t.Fatal(err)
	}
	assertLookupItemPrivacy(t, rawLookupA, lookupPayloadA.Items,
		"Secret Town A Alias", "secret-billing@towna.test", "+15085550191", "77 Secret Dock")
	if lookupPayloadA.Items[0]["alreadyInThisTown"] != true || lookupPayloadA.Items[0]["localRecordId"] != orgA.Id {
		t.Fatalf("town A lookup item = %v", lookupPayloadA.Items[0])
	}

	// Blank lookup returns empty list (never enumerates all global orgs).
	var blankLookup struct {
		Items []map[string]any `json:"items"`
	}
	decode(t, adminB.get("/api/v1/admin/organizations/lookup?q=%20%20"), &blankLookup)
	if len(blankLookup.Items) != 0 {
		t.Fatalf("blank lookup returned %d items, want 0", len(blankLookup.Items))
	}

	// 4b. Town B with same (normalized_name, state) and conflicting registrationNumber gets 409 with ONLY safe candidate fields.
	regConflictResp := adminB.post("/api/v1/admin/people", obj(
		"kind", "organization",
		"legalName", "Menantic Marine Services LLC",
		"state", "MA",
		"registrationNumber", "MA-WRONG",
		"entityKind", "llc",
	))
	if regConflictResp.StatusCode != http.StatusConflict {
		t.Fatalf("conflicting registrationNumber: want 409, got %d", regConflictResp.StatusCode)
	}
	rawRegConflict, _ := io.ReadAll(regConflictResp.Body)
	regConflictResp.Body.Close()
	var regConflictBody errBody
	if err := json.Unmarshal(rawRegConflict, &regConflictBody); err != nil {
		t.Fatal(err)
	}
	if regConflictBody.Field != "registrationNumber" || regConflictBody.ExistingId != "" || len(regConflictBody.Candidates) != 1 {
		t.Fatalf("conflicting registrationNumber body: %+v", regConflictBody)
	}
	assertLookupItemPrivacy(t, rawRegConflict, regConflictBody.Candidates,
		"Secret Town A Alias", "secret-billing@towna.test", "+15085550191", "77 Secret Dock", orgA.Id)

	// 5. Town B links the organization by organizationId without seeing Town A's localDisplayName or private data.
	linkResp := adminB.post("/api/v1/admin/people", obj(
		"kind", "organization",
		"organizationId", orgA.OrganizationId,
		"localDisplayName", "Menantic (Gloucester)",
	))
	if linkResp.StatusCode != http.StatusOK {
		t.Fatalf("town B link by organizationId: %d", linkResp.StatusCode)
	}
	rawLinkB, _ := io.ReadAll(linkResp.Body)
	linkResp.Body.Close()
	for _, secret := range []string{"Secret Town A Alias", "secret-billing@towna.test", "+15085550191", "77 Secret Dock", orgA.Id} {
		if strings.Contains(string(rawLinkB), secret) {
			t.Fatalf("town B link response leaked Town A secret %q: %s", secret, string(rawLinkB))
		}
	}
	var createResB struct {
		RecordKind           string `json:"recordKind"`
		ExistingOrganization bool   `json:"existingOrganization"`
		Organization         struct {
			Id               string  `json:"id"`
			OrganizationId   string  `json:"organizationId"`
			LegalName        string  `json:"legalName"`
			LocalDisplayName *string `json:"localDisplayName"`
			AccountAllowed   bool    `json:"accountAllowed"`
		} `json:"organization"`
	}
	if err := json.Unmarshal(rawLinkB, &createResB); err != nil {
		t.Fatal(err)
	}
	if createResB.RecordKind != "organization" || !createResB.ExistingOrganization ||
		createResB.Organization.OrganizationId != orgA.OrganizationId ||
		createResB.Organization.Id == "" || createResB.Organization.Id == orgA.Id ||
		createResB.Organization.LocalDisplayName == nil || *createResB.Organization.LocalDisplayName != "Menantic (Gloucester)" ||
		createResB.Organization.AccountAllowed {
		t.Fatalf("town B link result: %+v", createResB)
	}

	// 6. 409 already-in-this-town conflict returns existingId (NOT existingPersonId) and changes nothing.
	dupResp := adminA.post("/api/v1/admin/people", obj(
		"kind", "organization",
		"legalName", "Menantic Marine Services LLC",
		"state", "MA",
		"entityKind", "llc",
		"accountAllowed", true,
		"accountLimitCents", 999999,
	))
	if dupResp.StatusCode != http.StatusConflict {
		t.Fatalf("already-in-town: want 409, got %d", dupResp.StatusCode)
	}
	var dupBody errBody
	decode(t, dupResp, &dupBody)
	if dupBody.ExistingId != orgA.Id || dupBody.ExistingPersonId != "" || dupBody.Field != "legalName" {
		t.Fatalf("already-in-town conflict body: %+v", dupBody)
	}
	if countSQL(`SELECT count(*) FROM organization_town_records WHERE id=$1 AND account_limit_cents=25000`, orgA.Id) != 1 {
		t.Fatal("409 conflict mutated existing organization_town_records row")
	}

	// 7. 404 on nonexistent and globally deactivated organizationId.
	if c := status(t, adminB.post("/api/v1/admin/people", obj("kind", "organization", "organizationId", uuid.New().String()))); c != http.StatusNotFound {
		t.Fatalf("nonexistent organizationId: want 404, got %d", c)
	}
	var deactID string
	if err := pool.QueryRow(ctx, `INSERT INTO organizations (legal_name, normalized_name, state, entity_kind, status)
		VALUES ('Retired Charter LLC', 'retired charter llc', 'MA', 'llc', 'deactivated') RETURNING id::text`).Scan(&deactID); err != nil {
		t.Fatal(err)
	}
	if c := status(t, adminB.post("/api/v1/admin/people", obj("kind", "organization", "organizationId", deactID))); c != http.StatusNotFound {
		t.Fatalf("deactivated organizationId: want 404, got %d", c)
	}

	// 8. Nameless-state (state == "") duplicate warning returns ONLY safe candidate fields; allowDuplicateName overrides.
	warnResp := adminB.post("/api/v1/admin/people", obj(
		"kind", "organization",
		"legalName", "  Menantic  Marine Services LLC! ",
		"entityKind", "llc",
	))
	if warnResp.StatusCode != http.StatusConflict {
		t.Fatalf("nameless-state warning: want 409, got %d", warnResp.StatusCode)
	}
	rawWarn, _ := io.ReadAll(warnResp.Body)
	warnResp.Body.Close()
	var warnBody errBody
	if err := json.Unmarshal(rawWarn, &warnBody); err != nil {
		t.Fatal(err)
	}
	if warnBody.Field != "legalName" || len(warnBody.Candidates) != 1 {
		t.Fatalf("nameless-state warning body: %+v", warnBody)
	}
	assertLookupItemPrivacy(t, rawWarn, warnBody.Candidates,
		"Secret Town A Alias", "secret-billing@towna.test", "+15085550191", "77 Secret Dock", orgA.Id)

	overrideResp := adminB.post("/api/v1/admin/people", obj(
		"kind", "organization",
		"legalName", "Menantic Marine Services LLC",
		"entityKind", "llc",
		"allowDuplicateName", true,
	))
	if overrideResp.StatusCode != http.StatusOK {
		t.Fatalf("allowDuplicateName override: want 200, got %d", overrideResp.StatusCode)
	}
	var overrideRes struct {
		ExistingOrganization bool `json:"existingOrganization"`
		Organization         struct {
			Id             string `json:"id"`
			OrganizationId string `json:"organizationId"`
			State          string `json:"state"`
		} `json:"organization"`
	}
	decode(t, overrideResp, &overrideRes)
	if overrideRes.ExistingOrganization || overrideRes.Organization.OrganizationId == orgA.OrganizationId || overrideRes.Organization.State != "" {
		t.Fatalf("override result: %+v", overrideRes)
	}

	// 9. Superuser standing town access works on both lookup and create without creating a users row.
	super := e.superAdminAt(t, "ptown")
	if c := status(t, super.get("/api/v1/admin/organizations/lookup?q=menantic")); c != http.StatusOK {
		t.Fatalf("superuser lookup: want 200, got %d", c)
	}
	if c := status(t, super.post("/api/v1/admin/people", obj(
		"kind", "organization",
		"legalName", "Superuser Marine Trust",
		"state", "MA",
		"entityKind", "trust",
	))); c != http.StatusOK {
		t.Fatalf("superuser create org: want 200, got %d", c)
	}
	if countSQL(`SELECT count(*) FROM users u JOIN identity_emails ie ON ie.identity_id = u.identity_id WHERE ie.email='ops@harbor.app'`) != 0 {
		t.Fatal("superuser organization action created a users row for the superuser")
	}

	// 10. Concurrent duplicate HTTP creates (same-town & cross-town) never return 500.
	const nConcurrent = 4
	start := make(chan struct{})
	statuses := make(chan int, nConcurrent)
	for range nConcurrent {
		go func() {
			<-start
			resp := adminA.post("/api/v1/admin/people", obj(
				"kind", "organization",
				"legalName", "HTTP Race Marine LLC",
				"state", "MA",
				"registrationNumber", "MA-HTTP-RACE",
				"entityKind", "llc",
			))
			resp.Body.Close()
			statuses <- resp.StatusCode
		}()
	}
	close(start)
	okCount, conflictCount := 0, 0
	for range nConcurrent {
		code := <-statuses
		switch code {
		case http.StatusOK:
			okCount++
		case http.StatusConflict:
			conflictCount++
		default:
			t.Fatalf("concurrent same-town HTTP status=%d, want 200 or 409", code)
		}
	}
	if okCount != 1 || conflictCount != nConcurrent-1 {
		t.Fatalf("concurrent HTTP same-town: 200=%d 409=%d", okCount, conflictCount)
	}

	// Cross-town concurrent HTTP race: both towns succeed sharing one global organization.
	crossGate := make(chan struct{})
	crossResA := make(chan string, 1)
	crossResB := make(chan string, 1)
	go func() {
		<-crossGate
		resp := adminA.post("/api/v1/admin/people", obj("kind", "organization", "legalName", "Cross HTTP Race LLC", "state", "MA", "entityKind", "llc"))
		if resp.StatusCode != http.StatusOK {
			crossResA <- "STATUS:" + http.StatusText(resp.StatusCode)
			resp.Body.Close()
			return
		}
		var out struct {
			Organization struct {
				OrganizationId string `json:"organizationId"`
			} `json:"organization"`
		}
		decode(t, resp, &out)
		crossResA <- out.Organization.OrganizationId
	}()
	go func() {
		<-crossGate
		resp := adminB.post("/api/v1/admin/people", obj("kind", "organization", "legalName", "Cross HTTP Race LLC", "state", "MA", "entityKind", "llc"))
		if resp.StatusCode != http.StatusOK {
			crossResB <- "STATUS:" + http.StatusText(resp.StatusCode)
			resp.Body.Close()
			return
		}
		var out struct {
			Organization struct {
				OrganizationId string `json:"organizationId"`
			} `json:"organization"`
		}
		decode(t, resp, &out)
		crossResB <- out.Organization.OrganizationId
	}()
	close(crossGate)
	oidA, oidB := <-crossResA, <-crossResB
	if oidA == "" || oidA != oidB || strings.HasPrefix(oidA, "STATUS:") {
		t.Fatalf("cross-town HTTP race failed: oidA=%q oidB=%q", oidA, oidB)
	}
}

// TestOrganizationInputSanitizationE2E verifies that NUL bytes, invalid UTF-8 query parameters,
// and over-length organization fields return HTTP 400 ErrorResponse on the exact field and never
// reach PostgreSQL or return HTTP 500.
func TestOrganizationInputSanitizationE2E(t *testing.T) {
	e := setupAPI(t)
	ctx := context.Background()
	root := e.superAdmin(t)
	adminA := seedTownAdmin(t, e, root, "ptown", "admin-san@ptown.test", "adminpw12345")
	adminB := seedTownAdmin(t, e, root, "glou", "admin-san@glou.test", "adminpw12345")

	pool, err := pgxpool.New(ctx, e.superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	countSQL := func(sql string) int {
		t.Helper()
		var c int
		if err := pool.QueryRow(ctx, sql).Scan(&c); err != nil {
			t.Fatal(err)
		}
		return c
	}

	// Seed one valid organization so link-by-organizationId sanitization is exercised too.
	seedResp := adminA.post("/api/v1/admin/people", obj(
		"kind", "organization",
		"legalName", "Seed Marine LLC",
		"state", "MA",
		"entityKind", "llc",
	))
	if seedResp.StatusCode != http.StatusOK {
		t.Fatalf("seed org: want 200, got %d", seedResp.StatusCode)
	}
	var seedOut struct {
		Organization struct {
			OrganizationId string `json:"organizationId"`
		} `json:"organization"`
	}
	decode(t, seedResp, &seedOut)

	type errBody struct {
		Message string `json:"message"`
		Field   string `json:"field"`
	}

	validAddr := func(overrides ...any) map[string]any {
		a := obj(
			"street", "1 Pier Way",
			"street2", "Suite 2",
			"city", "Provincetown",
			"state", "MA",
			"zip", "02657",
		)
		for i := 0; i < len(overrides); i += 2 {
			a[overrides[i].(string)] = overrides[i+1]
		}
		return a
	}

	postCases := []struct {
		name   string
		caller *client
		body   map[string]any
		field  string
	}{
		// All POST NUL-byte vectors (including all mailingAddress subfields).
		{"nul legalName", adminA, obj("kind", "organization", "legalName", "Acme\x00LLC", "state", "MA", "entityKind", "llc"), "legalName"},
		{"nul localDisplayName new", adminA, obj("kind", "organization", "legalName", "NulLocalDisplay LLC", "localDisplayName", "Bad\x00Alias", "state", "MA", "entityKind", "llc"), "localDisplayName"},
		{"nul localDisplayName link same town", adminA, obj("kind", "organization", "organizationId", seedOut.Organization.OrganizationId, "localDisplayName", "Bad\x00Alias"), "localDisplayName"},
		{"nul localDisplayName link cross town", adminB, obj("kind", "organization", "organizationId", seedOut.Organization.OrganizationId, "localDisplayName", "Bad\x00Alias"), "localDisplayName"},
		{"nul registrationNumber", adminA, obj("kind", "organization", "legalName", "NulRegNum LLC", "registrationNumber", "MA\x00999", "state", "MA", "entityKind", "llc"), "registrationNumber"},
		{"nul mailingAddress street", adminA, obj("kind", "organization", "legalName", "NulAddrStreet LLC", "state", "MA", "entityKind", "llc", "mailingAddress", validAddr("street", "1\x00Main")), "mailingAddress"},
		{"nul mailingAddress street2", adminA, obj("kind", "organization", "legalName", "NulAddrStreet2 LLC", "state", "MA", "entityKind", "llc", "mailingAddress", validAddr("street2", "Suite\x002")), "mailingAddress"},
		{"nul mailingAddress city", adminA, obj("kind", "organization", "legalName", "NulAddrCity LLC", "state", "MA", "entityKind", "llc", "mailingAddress", validAddr("city", "P\x00town")), "mailingAddress"},
		{"nul mailingAddress state", adminA, obj("kind", "organization", "legalName", "NulAddrState LLC", "state", "MA", "entityKind", "llc", "mailingAddress", validAddr("state", "M\x00")), "mailingAddress"},
		{"nul mailingAddress zip", adminA, obj("kind", "organization", "legalName", "NulAddrZip LLC", "state", "MA", "entityKind", "llc", "mailingAddress", validAddr("zip", "026\x007")), "mailingAddress"},
		{"nul state", adminA, obj("kind", "organization", "legalName", "NulState LLC", "state", "M\x00", "entityKind", "llc"), "state"},
		{"nul entityKind", adminA, obj("kind", "organization", "legalName", "NulKind LLC", "state", "MA", "entityKind", "llc\x00"), "entityKind"},
		{"nul phone", adminA, obj("kind", "organization", "legalName", "NulPhone LLC", "state", "MA", "entityKind", "llc", "phone", "508-555-0199\x00"), "phone"},
		{"nul quoted contactEmail", adminA, obj("kind", "organization", "legalName", "NulEmail LLC", "state", "MA", "entityKind", "llc", "contactEmail", "\"a\x00b\"@example.test"), "contactEmail"},

		// Over-length bounds on create and link.
		{"legalName over 200", adminA, obj("kind", "organization", "legalName", strings.Repeat("a", 201), "state", "MA", "entityKind", "llc"), "legalName"},
		{"legalName 10000 chars", adminA, obj("kind", "organization", "legalName", strings.Repeat("a", 10000), "state", "MA", "entityKind", "llc"), "legalName"},
		{"localDisplayName over 200", adminA, obj("kind", "organization", "legalName", "LongAlias LLC", "localDisplayName", strings.Repeat("b", 201), "state", "MA", "entityKind", "llc"), "localDisplayName"},
		{"localDisplayName over 200 link", adminB, obj("kind", "organization", "organizationId", seedOut.Organization.OrganizationId, "localDisplayName", strings.Repeat("b", 201)), "localDisplayName"},
		{"registrationNumber over 100", adminA, obj("kind", "organization", "legalName", "LongReg LLC", "registrationNumber", strings.Repeat("9", 101), "state", "MA", "entityKind", "llc"), "registrationNumber"},
		{"contactEmail over 254", adminA, obj("kind", "organization", "legalName", "LongEmail LLC", "state", "MA", "entityKind", "llc", "contactEmail", strings.Repeat("a", 245)+"@example.test"), "contactEmail"},
		{"mailingAddress street over 200", adminA, obj("kind", "organization", "legalName", "LongStreet LLC", "state", "MA", "entityKind", "llc", "mailingAddress", validAddr("street", strings.Repeat("s", 201))), "mailingAddress"},
		{"mailingAddress street2 over 200", adminA, obj("kind", "organization", "legalName", "LongStreet2 LLC", "state", "MA", "entityKind", "llc", "mailingAddress", validAddr("street2", strings.Repeat("s", 201))), "mailingAddress"},
		{"mailingAddress city over 100", adminA, obj("kind", "organization", "legalName", "LongCity LLC", "state", "MA", "entityKind", "llc", "mailingAddress", validAddr("city", strings.Repeat("c", 101))), "mailingAddress"},
		{"mailingAddress state over 20", adminA, obj("kind", "organization", "legalName", "LongAddrState LLC", "state", "MA", "entityKind", "llc", "mailingAddress", validAddr("state", strings.Repeat("M", 21))), "mailingAddress"},
		{"mailingAddress zip over 20", adminA, obj("kind", "organization", "legalName", "LongZip LLC", "state", "MA", "entityKind", "llc", "mailingAddress", validAddr("zip", strings.Repeat("0", 21))), "mailingAddress"},
	}
	for _, tc := range postCases {
		t.Run("post/"+tc.name, func(t *testing.T) {
			r := tc.caller.post("/api/v1/admin/people", tc.body)
			if r.StatusCode != http.StatusBadRequest {
				raw, _ := io.ReadAll(r.Body)
				r.Body.Close()
				t.Fatalf("%s: want 400, got %d (%s)", tc.name, r.StatusCode, string(raw))
			}
			var eb errBody
			decode(t, r, &eb)
			if eb.Field != tc.field || eb.Message == "" {
				t.Fatalf("%s: got %+v, want field=%q", tc.name, eb, tc.field)
			}
		})
	}

	lookupCases := []struct {
		name  string
		path  string
		field string
	}{
		{"nul q", "/api/v1/admin/organizations/lookup?q=acme%00llc", "q"},
		{"nul registrationNumber", "/api/v1/admin/organizations/lookup?registrationNumber=ma%001", "registrationNumber"},
		{"invalid utf8 q", "/api/v1/admin/organizations/lookup?q=acme%ffllc", "q"},
		{"invalid utf8 registrationNumber", "/api/v1/admin/organizations/lookup?registrationNumber=ma%ff1", "registrationNumber"},
		{"over-length q", "/api/v1/admin/organizations/lookup?q=" + strings.Repeat("a", 101), "q"},
		{"over-length registrationNumber", "/api/v1/admin/organizations/lookup?registrationNumber=" + strings.Repeat("9", 101), "registrationNumber"},
	}
	for _, tc := range lookupCases {
		t.Run("lookup/"+tc.name, func(t *testing.T) {
			r := adminA.get(tc.path)
			if r.StatusCode != http.StatusBadRequest {
				raw, _ := io.ReadAll(r.Body)
				r.Body.Close()
				t.Fatalf("%s: want 400, got %d (%s)", tc.name, r.StatusCode, string(raw))
			}
			var eb errBody
			decode(t, r, &eb)
			if eb.Field != tc.field || eb.Message == "" {
				t.Fatalf("%s: got %+v, want field=%q", tc.name, eb, tc.field)
			}
		})
	}

	if got := countSQL(`SELECT count(*) FROM organizations`); got != 1 {
		t.Fatalf("rejected sanitization requests created organizations: count=%d, want 1", got)
	}
	if got := countSQL(`SELECT count(*) FROM organization_town_records`); got != 1 {
		t.Fatalf("rejected sanitization requests created town records: count=%d, want 1", got)
	}
}
