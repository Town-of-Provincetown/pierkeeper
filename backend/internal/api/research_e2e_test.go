package api_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

type researchQueueResp struct {
	Items []struct {
		Geoid            string  `json:"geoid"`
		Name             string  `json:"name"`
		State            string  `json:"state"`
		Slug             string  `json:"slug"`
		Coastal          bool    `json:"coastal"`
		Website          *string `json:"website"`
		SourceChanged    bool    `json:"sourceChanged"`
		LastResearchedAt *string `json:"lastResearchedAt"`
	} `json:"items"`
}

type researchFactsResp struct {
	Town struct {
		Geoid            string  `json:"geoid"`
		Name             string  `json:"name"`
		State            string  `json:"state"`
		Slug             string  `json:"slug"`
		Coastal          bool    `json:"coastal"`
		IsCustomer       bool    `json:"isCustomer"`
		Website          *string `json:"website"`
		OfficialDomain   *string `json:"officialDomain"`
		LastResearchedAt *string `json:"lastResearchedAt"`
	} `json:"town"`
	Facts []struct {
		ID              string  `json:"id"`
		FieldKey        string  `json:"fieldKey"`
		Value           any     `json:"value"`
		SourceURL       string  `json:"sourceUrl"`
		SourceKind      string  `json:"sourceKind"`
		LinkedFromURL   *string `json:"linkedFromUrl"`
		LastConfirmedAt *string `json:"lastConfirmedAt"`
		State           string  `json:"state"`
	} `json:"facts"`
	Fields []struct {
		Key       string `json:"key"`
		GroupKey  string `json:"groupKey"`
		ValueType string `json:"valueType"`
		State     string `json:"state"`
	} `json:"fields"`
}

type researchSubmissionResp struct {
	SubmissionID     string   `json:"submissionId"`
	TownGeoid        string   `json:"townGeoid"`
	Slug             string   `json:"slug"`
	SubmittedAt      string   `json:"submittedAt"`
	ConfirmedFactIds []string `json:"confirmedFactIds"`
	NotFoundFields   []string `json:"notFoundFields"`
	ProposedFacts    []struct {
		ID           string `json:"id"`
		FieldKey     string `json:"fieldKey"`
		QualifierKey string `json:"qualifierKey"`
		SourceKind   string `json:"sourceKind"`
		State        string `json:"state"`
	} `json:"proposedFacts"`
	ProposedFields []struct {
		Key   string `json:"key"`
		State string `json:"state"`
	} `json:"proposedFields"`
}

func TestResearchAPIE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()

	hash, err := auth.Hash("superadminpw12")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `
		WITH i AS (INSERT INTO identities (password_hash, is_platform_admin, status)
		VALUES ($1, true, 'active') RETURNING id)
		INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'ops@harbor.app', true, now() FROM i`, hash); err != nil {
		t.Fatal(err)
	}

	// Seed towns across coastal MA, other coastal NE, inland NE, hidden, and customer Authority.
	const poly = `ST_Multi(ST_GeomFromText('POLYGON((-70.1 41.9,-70.0 41.9,-70.0 42.0,-70.1 42.0,-70.1 41.9))', 4326))`
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO towns (geoid, name, state, census_kind, suggested_slug, coastal, hidden, website, geom, display_geom) VALUES
		('2500174385', 'Wellfleet', 'MA', 'town', 'wellfleet-ma', true, false, NULL, `+poly+`, `+poly+`),
		('2500112995', 'Chatham', 'MA', 'town', 'chatham-ma', true, false, 'https://www.chatham-ma.gov', `+poly+`, `+poly+`),
		('2500155500', 'Provincetown', 'MA', 'town', 'provincetown-ma', true, false, 'https://www.provincetown-ma.gov', `+poly+`, `+poly+`),
		('2300560545', 'Portland', 'ME', 'city', 'portland-me', true, false, 'https://www.portlandmaine.gov', `+poly+`, `+poly+`),
		('4400549960', 'Newport', 'RI', 'city', 'newport-ri', true, false, NULL, `+poly+`, `+poly+`),
		('2502782000', 'Worcester', 'MA', 'city', 'worcester-ma', false, false, NULL, `+poly+`, `+poly+`),
		('2500170605', 'Truro', 'MA', 'town', 'truro-ma', true, true, NULL, `+poly+`, `+poly+`)
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE tenants SET town_geoid = '2500155500' WHERE id = $1`, e.tenantID); err != nil {
		t.Fatal(err)
	}

	// Super user creates a tracker-scoped key and a research-scoped key.
	ops := e.anon(t, "")
	if r := ops.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("ops login: %d", r.StatusCode)
	}
	var trackerCreated, researchCreated struct {
		Key   trackerKeyJSON
		Token string
	}
	decodeStatus(t, ops.post("/api/v1/admin/tracker/api-keys", obj("name", "Tracker bot", "scope", "tracker")), 201, &trackerCreated)
	decodeStatus(t, ops.post("/api/v1/admin/tracker/api-keys", obj("name", "Research bot", "scope", "research")), 201, &researchCreated)

	// 1. Auth boundaries: missing key -> 401, revoked key -> 401, tracker key -> 403, session without key -> 401, town path -> 404.
	noAuth := e.client(t, "")
	if r := noAuth.get("/api/v1/research/queue"); r.StatusCode != 401 || r.Header.Get("WWW-Authenticate") == "" {
		t.Fatalf("missing key: %d", r.StatusCode)
	}
	if r := ops.get("/api/v1/research/queue"); r.StatusCode != 401 {
		t.Fatalf("session without key: %d, want 401", r.StatusCode)
	}
	trackerClient := e.client(t, "")
	trackerClient.header("Authorization", "Bearer "+trackerCreated.Token)
	var refused refusalBody
	decodeStatus(t, trackerClient.get("/api/v1/research/queue"), 403, &refused)
	if !strings.Contains(refused.Message, "tracker") || !strings.Contains(refused.Message, "research") {
		t.Fatalf("403 message %q must name both scopes", refused.Message)
	}

	// Calling /<slug>/api/v1/research/* (both GET and POST without CSRF) returns 404.
	inTown := e.client(t, "ptown")
	inTown.header("Authorization", "Bearer "+researchCreated.Token)
	if r := inTown.get("/api/v1/research/queue"); r.StatusCode != 404 {
		t.Fatalf("GET in town path: %d, want 404", r.StatusCode)
	}
	if r := inTown.post("/api/v1/research/authorities/wellfleet-ma/submissions", obj("notes", "x")); r.StatusCode != 404 {
		t.Fatalf("POST in town path: %d, want 404", r.StatusCode)
	}

	// Create and revoke a second research key to confirm revoked keys get 401.
	var tempResearch struct {
		Key   trackerKeyJSON
		Token string
	}
	decodeStatus(t, ops.post("/api/v1/admin/tracker/api-keys", obj("name", "Temp research", "scope", "research")), 201, &tempResearch)
	decodeStatus(t, ops.post("/api/v1/admin/tracker/api-keys/"+tempResearch.Key.Id+"/revoke", nil), 200, &tempResearch.Key)
	revokedClient := e.client(t, "")
	revokedClient.header("Authorization", "Bearer "+tempResearch.Token)
	if r := revokedClient.get("/api/v1/research/queue"); r.StatusCode != 401 {
		t.Fatalf("revoked key: %d, want 401", r.StatusCode)
	}

	// Agent client: NO session, NO CSRF token, only Authorization header.
	agent := e.client(t, "")
	agent.header("Authorization", "Bearer "+researchCreated.Token)

	// 2. Queue ordering + limit validation.
	for _, badQuery := range []string{"?limit=0", "?limit=101", "?limit=abc"} {
		decodeStatus(t, agent.get("/api/v1/research/queue"+badQuery), 400, &refused)
		if refused.Field != "limit" {
			t.Fatalf("bad query %s: field=%q, want limit", badQuery, refused.Field)
		}
	}

	var queue researchQueueResp
	decodeStatus(t, agent.get("/api/v1/research/queue"), 200, &queue)
	// Expected order: coastal MA (Chatham, Wellfleet), other coastal NE (Newport, Portland), inland NE (Worcester).
	// Customer Provincetown and hidden Truro are excluded.
	wantSlugs := []string{"chatham-ma", "wellfleet-ma", "newport-ri", "portland-me", "worcester-ma"}
	if len(queue.Items) != len(wantSlugs) {
		t.Fatalf("queue len = %d, want %d (%+v)", len(queue.Items), len(wantSlugs), queue.Items)
	}
	for i, want := range wantSlugs {
		if queue.Items[i].Slug != want {
			t.Fatalf("queue[%d] = %q, want %q", i, queue.Items[i].Slug, want)
		}
	}

	var limited researchQueueResp
	decodeStatus(t, agent.get("/api/v1/research/queue?limit=2"), 200, &limited)
	if len(limited.Items) != 2 {
		t.Fatalf("limit=2 returned %d items, want 2", len(limited.Items))
	}

	// 3. Facts read: unknown slug -> 404; known slug -> town metadata, approved facts, field registry.
	if r := agent.get("/api/v1/research/authorities/unknown-town-ma/facts"); r.StatusCode != 404 {
		t.Fatalf("unknown slug facts: %d, want 404", r.StatusCode)
	}

	// Seed one approved fact (with qualifiers) and one proposed fact on Chatham.
	var chathamApprovedID, chathamProposedID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO authority_facts (
			town_geoid, field_key, value, qualifiers, qualifier_key,
			source_url, source_kind, quote, state
		) VALUES (
			'2500112995', 'office.phone', '"+15089455185"'::jsonb,
			'{"residency":"resident","vessel_type":"sailboat","use":"recreational","min_length_ft":15,"max_length_ft":40,"location":"Town Pier"}'::jsonb,
			'residency=resident&vessel_type=sailboat&use=recreational&min_length_ft=15&max_length_ft=40&location=town+pier',
			'https://www.chatham-ma.gov/harbormaster', 'official', 'Office phone', 'approved'
		) RETURNING id`).Scan(&chathamApprovedID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO authority_facts (
			town_geoid, field_key, value, qualifiers, qualifier_key,
			source_url, source_kind, quote, state
		) VALUES (
			'2500112995', 'office.hours', '"8am-4pm"'::jsonb, '{}'::jsonb, '',
			'https://www.chatham-ma.gov/harbormaster', 'official', 'Hours', 'proposed'
		) RETURNING id`).Scan(&chathamProposedID); err != nil {
		t.Fatal(err)
	}

	var chathamFacts researchFactsResp
	decodeStatus(t, agent.get("/api/v1/research/authorities/chatham-ma/facts"), 200, &chathamFacts)
	if chathamFacts.Town.Geoid != "2500112995" || !chathamFacts.Town.Coastal || chathamFacts.Town.IsCustomer ||
		chathamFacts.Town.OfficialDomain == nil || *chathamFacts.Town.OfficialDomain != "chatham-ma.gov" {
		t.Fatalf("chatham metadata: %+v", chathamFacts.Town)
	}
	if len(chathamFacts.Facts) != 1 || chathamFacts.Facts[0].ID != chathamApprovedID.String() {
		t.Fatalf("chatham facts = %+v, want only approved fact %s", chathamFacts.Facts, chathamApprovedID)
	}
	if len(chathamFacts.Fields) != 31 {
		t.Fatalf("field registry len = %d, want 31", len(chathamFacts.Fields))
	}

	// 4. Bootstrap submission using the Wellfleet example fixture (Wellfleet has no website yet).
	fixtureBytes, err := os.ReadFile(filepath.Join("..", "authorityfacts", "testdata", "wellfleet-submission-v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var wellfleetPayload map[string]any
	if err := json.Unmarshal(fixtureBytes, &wellfleetPayload); err != nil {
		t.Fatal(err)
	}
	var wellfleetRes researchSubmissionResp
	decodeStatus(t, agent.post("/api/v1/research/authorities/wellfleet-ma/submissions", wellfleetPayload), 201, &wellfleetRes)
	if wellfleetRes.TownGeoid != "2500174385" || len(wellfleetRes.ProposedFacts) != 20 || len(wellfleetRes.NotFoundFields) != 1 {
		t.Fatalf("wellfleet submission result: %+v", wellfleetRes)
	}
	for _, f := range wellfleetRes.ProposedFacts {
		if f.State != "proposed" {
			t.Fatalf("fact %s state = %q, want proposed", f.FieldKey, f.State)
		}
		if f.FieldKey == "transient.booking_link" || f.FieldKey == "transient.night_rate" {
			if f.SourceKind != "vendor_portal" {
				t.Fatalf("fact %s sourceKind = %q, want vendor_portal", f.FieldKey, f.SourceKind)
			}
		} else if f.SourceKind != "official" {
			t.Fatalf("fact %s sourceKind = %q, want official", f.FieldKey, f.SourceKind)
		}
	}

	// Verify Wellfleet now ranks AFTER never-researched coastal MA town Chatham in queue.
	decodeStatus(t, agent.get("/api/v1/research/queue"), 200, &queue)
	if queue.Items[0].Slug != "chatham-ma" || queue.Items[1].Slug != "wellfleet-ma" || queue.Items[1].LastResearchedAt == nil {
		t.Fatalf("queue after wellfleet submission: %+v", queue.Items)
	}

	// 5. Confirm Chatham's approved fact (and propose a new field + fact + state source), verify last_confirmed_at updates and value stays unchanged.
	var chathamRes researchSubmissionResp
	decodeStatus(t, agent.post("/api/v1/research/authorities/chatham-ma/submissions", obj(
		"confirmedFactIds", []string{chathamApprovedID.String()},
		"proposedFields", []any{
			obj("key", "moorings.dinghy_tieup", "label", "Dinghy tie-up available", "groupKey", "moorings", "valueType", "boolean", "isPublic", true, "comparable", true, "sortOrder", 95),
		},
		"proposedFacts", []any{
			obj("fieldKey", "moorings.dinghy_tieup", "value", true, "sourceUrl", "https://www.chatham-ma.gov/harbormaster"),
			obj("fieldKey", "links.regulations", "value", "https://www.mass.gov/orgs/chatham-harbor", "sourceUrl", "https://www.mass.gov/orgs/chatham-harbor"),
		},
		"notFoundFields", []string{"slips.waitlist_link"},
		"notes", "Confirmed office phone and checked state directory.",
	)), 201, &chathamRes)
	if len(chathamRes.ConfirmedFactIds) != 1 || len(chathamRes.ProposedFields) != 1 || chathamRes.ProposedFacts[1].SourceKind != "state" {
		t.Fatalf("chatham submission result: %+v", chathamRes)
	}
	decodeStatus(t, agent.get("/api/v1/research/authorities/chatham-ma/facts"), 200, &chathamFacts)
	if chathamFacts.Facts[0].LastConfirmedAt == nil || chathamFacts.Facts[0].Value != "+15089455185" {
		t.Fatalf("confirmed fact not updated cleanly: %+v", chathamFacts.Facts[0])
	}

	// 6. Customer Authority returns 409.
	decodeStatus(t, agent.post("/api/v1/research/authorities/provincetown-ma/submissions", obj("notes", "Customer")), 409, &refused)

	// 7. Refusals (400 naming exact fact/field in `field`).
	badPayloads := []struct {
		name      string
		slug      string
		body      map[string]any
		wantField string
	}{
		{
			name: "third party source",
			slug: "chatham-ma",
			body: obj("proposedFacts", []any{
				obj("fieldKey", "office.hours", "value", "9-5", "sourceUrl", "https://yelp.com/biz/chatham-harbor"),
			}),
			wantField: "proposedFacts[0].sourceUrl",
		},
		{
			name: "vendor portal missing linkedFromUrl",
			slug: "chatham-ma",
			body: obj("proposedFacts", []any{
				obj("fieldKey", "transient.booking_link", "value", "https://dockwa.com/chatham", "sourceUrl", "https://dockwa.com/chatham"),
			}),
			wantField: "proposedFacts[0].linkedFromUrl",
		},
		{
			name: "vendor portal third-party linkedFromUrl",
			slug: "chatham-ma",
			body: obj("proposedFacts", []any{
				obj("fieldKey", "transient.booking_link", "value", "https://dockwa.com/chatham", "sourceUrl", "https://dockwa.com/chatham", "linkedFromUrl", "https://google.com/search?q=chatham"),
			}),
			wantField: "proposedFacts[0].linkedFromUrl",
		},
		{
			name: "personal staff email",
			slug: "chatham-ma",
			body: obj("proposedFacts", []any{
				obj("fieldKey", "office.email", "value", "jsmith@chatham-ma.gov", "sourceUrl", "https://www.chatham-ma.gov/harbormaster"),
			}),
			wantField: "proposedFacts[0].value",
		},
		{
			name: "mobile phone label",
			slug: "chatham-ma",
			body: obj("proposedFacts", []any{
				obj("fieldKey", "office.phone", "value", "508-555-0199 (mobile)", "sourceUrl", "https://www.chatham-ma.gov/harbormaster"),
			}),
			wantField: "proposedFacts[0].value",
		},
		{
			name: "personal data in notes",
			slug: "chatham-ma",
			body: obj("notes", "Call Capt. Bob at bob@gmail.com"),
			wantField: "notes",
		},
		{
			name: "unknown confirmedFactId",
			slug: "chatham-ma",
			body: obj("confirmedFactIds", []string{uuid.NewString()}),
			wantField: "confirmedFactIds[0]",
		},
		{
			name: "unapproved confirmedFactId",
			slug: "chatham-ma",
			body: obj("confirmedFactIds", []string{chathamProposedID.String()}),
			wantField: "confirmedFactIds[0]",
		},
		{
			name: "foreign confirmedFactId",
			slug: "portland-me",
			body: obj("confirmedFactIds", []string{chathamApprovedID.String()}),
			wantField: "confirmedFactIds[0]",
		},
		{
			name: "repro A bootstrap vendor portal official_website",
			slug: "newport-ri",
			body: obj("proposedFacts", []any{
				obj("fieldKey", "office.official_website", "value", "https://dockwa.com/explore/newport", "sourceUrl", "https://dockwa.com/explore/newport"),
			}),
			wantField: "proposedFacts[0].value",
		},
		{
			name: "repro A non-bootstrap vendor portal official_website",
			slug: "chatham-ma",
			body: obj("proposedFacts", []any{
				obj("fieldKey", "office.official_website", "value", "https://town.civicplus.com/chatham", "sourceUrl", "https://www.chatham-ma.gov/harbor"),
			}),
			wantField: "proposedFacts[0].value",
		},
		{
			name: "repro B bootstrap gmail official_website",
			slug: "newport-ri",
			body: obj("proposedFacts", []any{
				obj("fieldKey", "office.official_website", "value", "https://gmail.com/newport", "sourceUrl", "https://gmail.com/newport"),
			}),
			wantField: "proposedFacts[0].value",
		},
		{
			name: "repro B bootstrap localhost official_website",
			slug: "newport-ri",
			body: obj("proposedFacts", []any{
				obj("fieldKey", "office.official_website", "value", "https://localhost/newport", "sourceUrl", "https://localhost/newport"),
			}),
			wantField: "proposedFacts[0].value",
		},
		{
			name: "repro B bootstrap www.localhost official_website",
			slug: "newport-ri",
			body: obj("proposedFacts", []any{
				obj("fieldKey", "office.official_website", "value", "https://www.localhost/newport", "sourceUrl", "https://www.localhost/newport"),
			}),
			wantField: "proposedFacts[0].value",
		},
		{
			name: "repro B non-bootstrap gmail official_website",
			slug: "chatham-ma",
			body: obj("proposedFacts", []any{
				obj("fieldKey", "office.official_website", "value", "https://mail.gmail.com/chatham", "sourceUrl", "https://www.chatham-ma.gov/harbor"),
			}),
			wantField: "proposedFacts[0].value",
		},
		{
			name: "repro C circular vendor portal bootstrap",
			slug: "newport-ri",
			body: obj("proposedFacts", []any{
				obj("fieldKey", "office.official_website", "value", "https://www.newport-ri.gov", "sourceUrl", "https://dockwa.com/explore/newport", "linkedFromUrl", "https://www.newport-ri.gov/harbor"),
			}),
			wantField: "proposedFacts[0].sourceUrl",
		},
		{
			name: "conflicting official_website entries",
			slug: "newport-ri",
			body: obj("proposedFacts", []any{
				obj("fieldKey", "office.official_website", "value", "https://www.newport-ri.gov", "sourceUrl", "https://www.newport-ri.gov/"),
				obj("fieldKey", "office.official_website", "value", "https://www.other-ri.gov", "sourceUrl", "https://www.other-ri.gov/"),
			}),
			wantField: "proposedFacts[1].value",
		},
	}
	for _, tc := range badPayloads {
		t.Run(tc.name, func(t *testing.T) {
			decodeStatus(t, agent.post("/api/v1/research/authorities/"+tc.slug+"/submissions", tc.body), 400, &refused)
			if refused.Field != tc.wantField {
				t.Fatalf("field = %q, want %q (msg=%q)", refused.Field, tc.wantField, refused.Message)
			}
		})
	}

	// 8. Verify authority_research_submissions, platform_audit_log (research.submission.create), and zero activity_feed rows.
	var subCount, auditCount, feedCount int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM authority_research_submissions`).Scan(&subCount); err != nil || subCount != 2 {
		t.Fatalf("subCount = %d (%v), want 2", subCount, err)
	}
	if err := e.superPool.QueryRow(ctx, `
		SELECT count(*) FROM platform_audit_log
		WHERE action = 'research.submission.create' AND detail->>'apiKey' = $1 AND actor_email = 'Research bot (API key)'`,
		researchCreated.Key.Id).Scan(&auditCount); err != nil || auditCount != 2 {
		t.Fatalf("auditCount = %d (%v), want 2", auditCount, err)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed`).Scan(&feedCount); err != nil || feedCount != 0 {
		t.Fatalf("feedCount = %d (%v), want 0", feedCount, err)
	}

	// 9. Admin console endpoints (#426): POST /admin/authorities/{slug}/research-again and GET /admin/authorities/{slug}/sources.
	// Unauthenticated -> 401; town admin (non-super-user) -> 403; unknown slug -> 404.
	anonAdmin := e.anon(t, "")
	if r := anonAdmin.post("/api/v1/admin/authorities/ptown/research-again", nil); r.StatusCode != 401 {
		t.Fatalf("anon research-again: %d, want 401", r.StatusCode)
	}
	if r := anonAdmin.get("/api/v1/admin/authorities/ptown/sources"); r.StatusCode != 401 {
		t.Fatalf("anon sources: %d, want 401", r.StatusCode)
	}
	townAdmin := e.anon(t, "ptown")
	if r := townAdmin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("townAdmin login: %d", r.StatusCode)
	}
	if r := townAdmin.post("/api/v1/admin/authorities/ptown/research-again", nil); r.StatusCode != 403 {
		t.Fatalf("townAdmin research-again: %d, want 403", r.StatusCode)
	}
	if r := townAdmin.get("/api/v1/admin/authorities/ptown/sources"); r.StatusCode != 403 {
		t.Fatalf("townAdmin sources: %d, want 403", r.StatusCode)
	}
	if r := ops.post("/api/v1/admin/authorities/no-such-slug/research-again", nil); r.StatusCode != 404 {
		t.Fatalf("unknown slug research-again: %d, want 404", r.StatusCode)
	}
	if r := ops.get("/api/v1/admin/authorities/no-such-slug/sources"); r.StatusCode != 404 {
		t.Fatalf("unknown slug sources: %d, want 404", r.StatusCode)
	}

	// Unlinked tenant -> 409 on research-again and empty sources list on GET sources.
	if _, err := e.superPool.Exec(ctx, `INSERT INTO tenants (slug, name) VALUES ('marina-x', 'Private Marina')`); err != nil {
		t.Fatal(err)
	}
	decodeStatus(t, ops.post("/api/v1/admin/authorities/marina-x/research-again", nil), 409, &refused)
	var emptySources struct {
		TownGeoid *string `json:"townGeoid"`
		Sources   []any   `json:"sources"`
	}
	decodeStatus(t, ops.get("/api/v1/admin/authorities/marina-x/sources"), 200, &emptySources)
	if emptySources.TownGeoid != nil || len(emptySources.Sources) != 0 {
		t.Fatalf("unlinked tenant sources = %+v, want nil townGeoid and empty sources", emptySources)
	}

	// Super user queues customer Authority ptown -> writes platform_audit_log + activity_feed.
	var ptownState struct {
		TownGeoid           *string `json:"townGeoid"`
		Slug                string  `json:"slug"`
		ResearchRequestedAt *string `json:"researchRequestedAt"`
	}
	decodeStatus(t, ops.post("/api/v1/admin/authorities/ptown/research-again", nil), 200, &ptownState)
	if ptownState.TownGeoid == nil || *ptownState.TownGeoid != "2500155500" || ptownState.ResearchRequestedAt == nil {
		t.Fatalf("ptown research-again state = %+v", ptownState)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM platform_audit_log WHERE action = 'authority.research_again' AND tenant_id = $1`, e.tenantID).Scan(&auditCount); err != nil || auditCount != 1 {
		t.Fatalf("ptown auditCount = %d (%v), want 1", auditCount, err)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE tenant_id = $1 AND kind = 'authority.research_requested'`, e.tenantID).Scan(&feedCount); err != nil || feedCount != 1 {
		t.Fatalf("ptown feedCount = %d (%v), want 1", feedCount, err)
	}

	// Super user queues inland non-customer Authority worcester-ma -> writes platform_audit_log (no feed),
	// jumps worcester-ma to #1 in /research/queue with sourceChanged = true, and submission clears it.
	var worcState struct {
		TownGeoid           *string `json:"townGeoid"`
		Slug                string  `json:"slug"`
		ResearchRequestedAt *string `json:"researchRequestedAt"`
	}
	decodeStatus(t, ops.post("/api/v1/admin/authorities/worcester-ma/research-again", nil), 200, &worcState)
	if worcState.ResearchRequestedAt == nil {
		t.Fatalf("worcester research-again missing timestamp: %+v", worcState)
	}
	decodeStatus(t, agent.get("/api/v1/research/queue"), 200, &queue)
	if queue.Items[0].Slug != "worcester-ma" || !queue.Items[0].SourceChanged {
		t.Fatalf("worcester-ma should be first in queue after research-again, got %+v", queue.Items[0])
	}
	var worcSub researchSubmissionResp
	decodeStatus(t, agent.post("/api/v1/research/authorities/worcester-ma/submissions", obj("notes", "Re-checked Worcester.")), 201, &worcSub)
	decodeStatus(t, agent.get("/api/v1/research/queue"), 200, &queue)
	if queue.Items[0].Slug == "worcester-ma" || queue.Items[0].SourceChanged {
		t.Fatalf("worcester-ma should no longer be queued first after submission, got %+v", queue.Items[0])
	}

	// Seed an authority_sources row for Chatham's approved source URL and verify GET /admin/authorities/chatham-ma/sources.
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO authority_sources (url, content_hash, content_type, format, last_status, last_checked_at, error_count)
		VALUES ('https://www.chatham-ma.gov/harbormaster', 'hash123', 'text/html', 'html', 200, now(), 0)`); err != nil {
		t.Fatal(err)
	}
	var chathamSources struct {
		TownGeoid *string `json:"townGeoid"`
		Sources   []struct {
			URL           string  `json:"url"`
			Format        string  `json:"format"`
			LastStatus    *int32  `json:"lastStatus"`
			LastCheckedAt *string `json:"lastCheckedAt"`
			ErrorCount    int32   `json:"errorCount"`
			FactCount     int64   `json:"factCount"`
		} `json:"sources"`
	}
	decodeStatus(t, ops.get("/api/v1/admin/authorities/chatham-ma/sources"), 200, &chathamSources)
	if chathamSources.TownGeoid == nil || *chathamSources.TownGeoid != "2500112995" || len(chathamSources.Sources) != 1 {
		t.Fatalf("chatham sources = %+v", chathamSources)
	}
	src := chathamSources.Sources[0]
	if src.URL != "https://www.chatham-ma.gov/harbormaster" || src.Format != "html" || src.LastStatus == nil || *src.LastStatus != 200 || src.LastCheckedAt == nil || src.ErrorCount != 0 || src.FactCount != 1 {
		t.Fatalf("unexpected chatham source item: %+v", src)
	}
}
