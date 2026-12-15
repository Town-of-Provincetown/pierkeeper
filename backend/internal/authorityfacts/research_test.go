package authorityfacts_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/authorityfacts"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

func TestOfficialDomainAndSourceClassification(t *testing.T) {
	if got := authorityfacts.OfficialDomainFromURL("https://WWW.Wellfleet-MA.gov:8443/harbor"); got != "wellfleet-ma.gov" {
		t.Fatalf("OfficialDomainFromURL = %q, want wellfleet-ma.gov", got)
	}
	if got := authorityfacts.OfficialDomainFromURL("not-a-url"); got != "" {
		t.Fatalf("OfficialDomainFromURL(invalid) = %q, want empty", got)
	}
	for _, badDomainURL := range []string{
		"https://localhost/harbor",
		"https://www.localhost/harbor",
		"https://sub.localhost/harbor",
		"https://www.com/harbor",
		"https://127.0.0.1/harbor",
		"https://a..b.gov/harbor",
	} {
		if got := authorityfacts.OfficialDomainFromURL(badDomainURL); got != "" {
			t.Fatalf("OfficialDomainFromURL(%q) = %q, want empty", badDomainURL, got)
		}
	}

	linkedOfficial := "https://www.wellfleet-ma.gov/harbormaster"
	linkedState := "https://www.mass.gov/orgs/harbors"
	linkedThirdParty := "https://yelp.com/wellfleet"
	badLinked := "ftp://wellfleet-ma.gov/x"
	confOk := 0.9
	confBad := 1.5

	// Valid classifications: official, state, vendor_portal with official/state link.
	okCases := []struct {
		name     string
		official string
		src      string
		linked   *string
		wantKind string
	}{
		{"official exact", "wellfleet-ma.gov", "https://wellfleet-ma.gov/harbor", nil, authorityfacts.SourceOfficial},
		{"official www", "wellfleet-ma.gov", "https://www.wellfleet-ma.gov/harbor", nil, authorityfacts.SourceOfficial},
		{"official subdomain", "wellfleet-ma.gov", "https://harbor.wellfleet-ma.gov/fees", nil, authorityfacts.SourceOfficial},
		{"state mass.gov", "wellfleet-ma.gov", "https://www.mass.gov/guides/moorings", nil, authorityfacts.SourceState},
		{"federal noaa.gov", "", "https://tidesandcurrents.noaa.gov/station", nil, authorityfacts.SourceState},
		{"federal uscg.mil", "", "https://www.navcen.uscg.mil/notices", nil, authorityfacts.SourceState},
		{"vendor with official link", "wellfleet-ma.gov", "https://wellfleet.dockwa.com/slips", &linkedOfficial, authorityfacts.SourceVendorPortal},
		{"vendor with state link", "", "https://onlinemooring.com/wellfleet", &linkedState, authorityfacts.SourceVendorPortal},
		{"vendor unipaygold", "wellfleet-ma.gov", "https://unipaygold.unibank.com/wellfleet", &linkedOfficial, authorityfacts.SourceVendorPortal},
	}
	for _, tc := range okCases {
		t.Run(tc.name, func(t *testing.T) {
			_, kind, _, _, err := authorityfacts.ClassifyAndValidateSource(0, "office.harbor_page", tc.official, tc.src, tc.linked, "Quote", &confOk)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if kind != tc.wantKind {
				t.Fatalf("kind = %q, want %q", kind, tc.wantKind)
			}
		})
	}

	// Refusal cases (including suffix attacks, missing linkedFromUrl, bad linkedFromUrl).
	badCases := []struct {
		name      string
		official  string
		src       string
		linked    *string
		quote     string
		conf      *float64
		wantField string
	}{
		{"third party blog", "wellfleet-ma.gov", "https://boatingblog.com/wellfleet", nil, "", nil, "proposedFacts[0].sourceUrl"},
		{"suffix attack official", "wellfleet-ma.gov", "https://evilwellfleet-ma.gov/harbor", nil, "", nil, "proposedFacts[0].sourceUrl"},
		{"suffix attack state", "wellfleet-ma.gov", "https://fake-mass.gov/harbor", nil, "", nil, "proposedFacts[0].sourceUrl"},
		{"suffix attack vendor", "wellfleet-ma.gov", "https://mydockwa.com/wellfleet", &linkedOfficial, "", nil, "proposedFacts[0].sourceUrl"},
		{"no official domain and non-state", "", "https://www.wellfleet-ma.gov/harbor", nil, "", nil, "proposedFacts[0].sourceUrl"},
		{"vendor missing linkedFromUrl", "wellfleet-ma.gov", "https://dockwa.com/wellfleet", nil, "", nil, "proposedFacts[0].linkedFromUrl"},
		{"vendor third-party linkedFromUrl", "wellfleet-ma.gov", "https://dockwa.com/wellfleet", &linkedThirdParty, "", nil, "proposedFacts[0].linkedFromUrl"},
		{"bad linkedFromUrl scheme", "wellfleet-ma.gov", "https://wellfleet-ma.gov/harbor", &badLinked, "", nil, "proposedFacts[0].linkedFromUrl"},
		{"bad sourceUrl scheme", "wellfleet-ma.gov", "ftp://wellfleet-ma.gov/harbor", nil, "", nil, "proposedFacts[0].sourceUrl"},
		{"long quote", "wellfleet-ma.gov", "https://wellfleet-ma.gov/harbor", nil, strings.Repeat("q", 301), nil, "proposedFacts[0].quote"},
		{"bad confidence", "wellfleet-ma.gov", "https://wellfleet-ma.gov/harbor", nil, "", &confBad, "proposedFacts[0].confidence"},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, _, _, err := authorityfacts.ClassifyAndValidateSource(0, "office.harbor_page", tc.official, tc.src, tc.linked, tc.quote, tc.conf)
			var ref *authorityfacts.Refusal
			if !errors.As(err, &ref) {
				t.Fatalf("expected Refusal, got %v", err)
			}
			if ref.Field != tc.wantField {
				t.Fatalf("field = %q, want %q (msg=%q)", ref.Field, tc.wantField, ref.Message)
			}
		})
	}
}

func TestValidateResearchFreeText(t *testing.T) {
	for _, okText := range []string{
		"Submit mooring application to harbormaster@wellfleet-ma.gov.",
		"Personal watercraft (PWC) are restricted inside the inner harbor.",
		"123 Harbor Dr., Suite 2, Wellfleet, MA",
	} {
		if err := authorityfacts.ValidateResearchFreeText("notes", okText); err != nil {
			t.Fatalf("valid text %q rejected: %v", okText, err)
		}
	}

	for _, badText := range []string{
		"Contact Capt. John Smith at 508-349-0320",
		"Email john.smith@wellfleet-ma.gov for permits",
		"Send questions to harbor@gmail.com",
		"508-555-0142 (cell)",
		"mobile: 508-555-0142",
		"Harbormaster <harbor@wellfleet-ma.gov>",
	} {
		if err := authorityfacts.ValidateResearchFreeText("notes", badText); err == nil {
			t.Fatalf("personal data %q was accepted", badText)
		}
	}
}

func setupResearchService(t *testing.T) (*authorityfacts.Service, *pgxpool.Pool, uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("superPool: %v", err)
	}
	t.Cleanup(superPool.Close)

	const poly = `ST_Multi(ST_GeomFromText('POLYGON((-70.1 41.9,-70.0 41.9,-70.0 42.0,-70.1 42.0,-70.1 41.9))', 4326))`
	if _, err := superPool.Exec(ctx, `
		INSERT INTO towns (geoid, name, state, suggested_slug, coastal, hidden, geom, display_geom) VALUES
		('2500174385', 'Wellfleet', 'MA', 'wellfleet-ma', true, false, `+poly+`, `+poly+`),
		('2500155500', 'Provincetown', 'MA', 'provincetown-ma', true, false, `+poly+`, `+poly+`),
		('2300560545', 'Portland', 'ME', 'portland-me', true, false, `+poly+`, `+poly+`),
		('2502782000', 'Worcester', 'MA', 'worcester-ma', false, false, `+poly+`, `+poly+`),
		('2500170605', 'Truro', 'MA', 'truro-ma', true, true, `+poly+`, `+poly+`)
	`); err != nil {
		t.Fatalf("seed towns: %v", err)
	}

	// Link Provincetown as a customer Authority.
	if _, err := superPool.Exec(ctx, `
		INSERT INTO tenants (slug, name, town_geoid) VALUES ('ptown', 'Provincetown', '2500155500')
	`); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}

	var keyID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO tracker_api_keys (name, scope, token_hash, hint, created_by_name)
		VALUES ('Research bot', 'research', $1, '1234', 'ops@harbor.app')
		RETURNING id`, strings.Repeat("e", 64)).Scan(&keyID); err != nil {
		t.Fatalf("seed key: %v", err)
	}

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatalf("appPool: %v", err)
	}
	t.Cleanup(appPool.Close)

	return authorityfacts.NewService(db.NewStore(appPool)), superPool, keyID
}

func TestResearchQueueAndSubmitLifecycle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, superPool, keyID := setupResearchService(t)
	actor := authorityfacts.Actor{Name: "Research bot (API key)", KeyID: keyID}

	// Limit validation.
	for _, badLim := range []int32{0, -1, 101} {
		l := badLim
		if _, err := svc.ListResearchQueue(ctx, &l); err == nil {
			t.Fatalf("accepted bad limit %d", badLim)
		}
	}

	// Queue order: Wellfleet (coastal MA) -> Portland (coastal ME) -> Worcester (inland MA).
	// Customer Provincetown and hidden Truro are excluded.
	queue, err := svc.ListResearchQueue(ctx, nil)
	if err != nil {
		t.Fatalf("ListResearchQueue: %v", err)
	}
	if len(queue) != 3 {
		t.Fatalf("queue len = %d, want 3", len(queue))
	}
	if queue[0].Slug != "wellfleet-ma" || queue[1].Slug != "portland-me" || queue[2].Slug != "worcester-ma" {
		t.Fatalf("unexpected queue order: %+v", queue)
	}

	// Bootstrap submission on Wellfleet: proposes office.official_website, a new field,
	// a fact for that new field, and a vendor portal link with official linkedFromUrl.
	linked := "https://www.wellfleet-ma.gov/harbormaster"
	res, err := svc.SubmitResearch(ctx, actor, "wellfleet-ma", authorityfacts.ResearchSubmissionInput{
		ProposedFields: []authorityfacts.ProposeFieldInput{
			{
				Key:        "moorings.dinghy_permit",
				Label:      "Dinghy permit required",
				GroupKey:   authorityfacts.GroupMoorings,
				ValueType:  authorityfacts.TypeBoolean,
				IsPublic:   true,
				Comparable: true,
				SortOrder:  95,
			},
		},
		ProposedFacts: []authorityfacts.ResearchProposedFactInput{
			{
				FieldKey:  "office.official_website",
				Value:     json.RawMessage(`"https://www.wellfleet-ma.gov"`),
				SourceURL: "https://www.wellfleet-ma.gov/",
			},
			{
				FieldKey:  "moorings.dinghy_permit",
				Value:     json.RawMessage(`true`),
				SourceURL: "https://www.wellfleet-ma.gov/harbormaster",
			},
			{
				FieldKey:      "transient.booking_link",
				Value:         json.RawMessage(`"https://dockwa.com/explore/destination/wellfleet"`),
				SourceURL:     "https://dockwa.com/explore/destination/wellfleet",
				LinkedFromURL: &linked,
			},
		},
		NotFoundFields: []string{"slips.waitlist_link", "slips.waitlist_link"},
		Notes:          "Started from Wellfleet harbor page.",
	})
	if err != nil {
		t.Fatalf("SubmitResearch bootstrap: %v", err)
	}
	if len(res.ProposedFields) != 1 || len(res.ProposedFacts) != 3 || len(res.NotFoundFields) != 1 {
		t.Fatalf("unexpected result counts: %+v", res)
	}
	if res.ProposedFacts[0].SourceKind != authorityfacts.SourceOfficial || res.ProposedFacts[2].SourceKind != authorityfacts.SourceVendorPortal {
		t.Fatalf("unexpected source_kinds: %+v", res.ProposedFacts)
	}

	// Verify customer Authority returns ErrCustomerAuthority (409).
	_, err = svc.SubmitResearch(ctx, actor, "provincetown-ma", authorityfacts.ResearchSubmissionInput{
		Notes: "Should fail",
	})
	var ref *authorityfacts.Refusal
	if !errors.As(err, &ref) || ref.Status != 409 {
		t.Fatalf("customer submission: got %v, want 409 Refusal", err)
	}

	// Verify unknown slug returns ErrTownNotFound.
	if _, err := svc.GetResearchAuthorityFacts(ctx, "no-such-town"); !errors.Is(err, authorityfacts.ErrTownNotFound) {
		t.Fatalf("GetResearchAuthorityFacts unknown: %v", err)
	}

	// Verify personal data in proposedFields.label and invalid proposedFields.key are refused.
	_, err = svc.SubmitResearch(ctx, actor, "portland-me", authorityfacts.ResearchSubmissionInput{
		ProposedFields: []authorityfacts.ProposeFieldInput{
			{Key: "office.custom_contact", Label: "Capt. Bob phone", GroupKey: authorityfacts.GroupOffice, ValueType: authorityfacts.TypeText},
		},
	})
	if !errors.As(err, &ref) || ref.Field != "proposedFields[0].label" {
		t.Fatalf("proposedFields personal data: got %v", err)
	}
	_, err = svc.SubmitResearch(ctx, actor, "portland-me", authorityfacts.ResearchSubmissionInput{
		ProposedFields: []authorityfacts.ProposeFieldInput{
			{Key: "BadKey", Label: "Bad key", GroupKey: authorityfacts.GroupOffice, ValueType: authorityfacts.TypeText},
		},
	})
	if !errors.As(err, &ref) || ref.Field != "proposedFields[0].key" {
		t.Fatalf("proposedFields bad key: got %v", err)
	}
	badUnit := "Capt. Bob"
	_, err = svc.SubmitResearch(ctx, actor, "portland-me", authorityfacts.ResearchSubmissionInput{
		ProposedFields: []authorityfacts.ProposeFieldInput{
			{Key: "moorings.custom_unit", Label: "Custom unit", GroupKey: authorityfacts.GroupMoorings, ValueType: authorityfacts.TypeNumber, Unit: &badUnit},
		},
	})
	if !errors.As(err, &ref) || ref.Field != "proposedFields[0].unit" {
		t.Fatalf("proposedFields bad unit: got %v", err)
	}
	_, err = svc.SubmitResearch(ctx, actor, "portland-me", authorityfacts.ResearchSubmissionInput{
		ProposedFields: []authorityfacts.ProposeFieldInput{
			{Key: "office.hours", Label: "Duplicate key", GroupKey: authorityfacts.GroupOffice, ValueType: authorityfacts.TypeText},
		},
	})
	if !errors.As(err, &ref) || ref.Field != "proposedFields[0].key" {
		t.Fatalf("proposedFields duplicate key: got %v", err)
	}

	// Verify rejected field, unknown field, quote personal data, qualifiers personal data,
	// bad notFoundFields, and oversized notes are refused with exact field names.
	if _, err := superPool.Exec(ctx, `
		INSERT INTO authority_fields (key, label, group_key, value_type, state)
		VALUES ('links.rejected_doc', 'Rejected doc', 'links', 'link', 'rejected')`); err != nil {
		t.Fatal(err)
	}
	_, err = svc.SubmitResearch(ctx, actor, "portland-me", authorityfacts.ResearchSubmissionInput{
		ProposedFacts: []authorityfacts.ResearchProposedFactInput{
			{FieldKey: "links.rejected_doc", Value: json.RawMessage(`"https://www.maine.gov/dmr/doc"`), SourceURL: "https://www.maine.gov/dmr"},
		},
	})
	if !errors.As(err, &ref) || ref.Field != "proposedFacts[0].fieldKey" {
		t.Fatalf("rejected fieldKey: got %v", err)
	}
	_, err = svc.SubmitResearch(ctx, actor, "portland-me", authorityfacts.ResearchSubmissionInput{
		ProposedFacts: []authorityfacts.ResearchProposedFactInput{
			{FieldKey: "office.unknown_field", Value: json.RawMessage(`"x"`), SourceURL: "https://www.maine.gov/dmr"},
		},
	})
	if !errors.As(err, &ref) || ref.Field != "proposedFacts[0].fieldKey" {
		t.Fatalf("unknown fieldKey: got %v", err)
	}
	_, err = svc.SubmitResearch(ctx, actor, "portland-me", authorityfacts.ResearchSubmissionInput{
		ProposedFacts: []authorityfacts.ResearchProposedFactInput{
			{FieldKey: "office.hours", Value: json.RawMessage(`"9-5"`), SourceURL: "https://www.maine.gov/dmr", Quote: "Contact Capt. Smith"},
		},
	})
	if !errors.As(err, &ref) || ref.Field != "proposedFacts[0].quote" {
		t.Fatalf("quote personal data: got %v", err)
	}
	_, err = svc.SubmitResearch(ctx, actor, "portland-me", authorityfacts.ResearchSubmissionInput{
		ProposedFacts: []authorityfacts.ResearchProposedFactInput{
			{FieldKey: "moorings.how_to_get", Value: json.RawMessage(`"Apply online"`), Qualifiers: json.RawMessage(`{"location":"Capt. Smith Dock"}`), SourceURL: "https://www.maine.gov/dmr"},
		},
	})
	if !errors.As(err, &ref) || ref.Field != "proposedFacts[0].qualifiers" {
		t.Fatalf("qualifiers personal data: got %v", err)
	}
	_, err = svc.SubmitResearch(ctx, actor, "portland-me", authorityfacts.ResearchSubmissionInput{
		NotFoundFields: []string{"no.such_field"},
	})
	if !errors.As(err, &ref) || ref.Field != "notFoundFields[0]" {
		t.Fatalf("unknown notFoundFields: got %v", err)
	}
	_, err = svc.SubmitResearch(ctx, actor, "portland-me", authorityfacts.ResearchSubmissionInput{
		NotFoundFields: []string{"links.rejected_doc"},
	})
	if !errors.As(err, &ref) || ref.Field != "notFoundFields[0]" {
		t.Fatalf("rejected notFoundFields: got %v", err)
	}
	_, err = svc.SubmitResearch(ctx, actor, "portland-me", authorityfacts.ResearchSubmissionInput{
		Notes: strings.Repeat("a", authorityfacts.MaxNotesLength+1),
	})
	if !errors.As(err, &ref) || ref.Field != "notes" {
		t.Fatalf("oversized notes: got %v", err)
	}

	// Verify conflicting bootstrap websites refused.
	_, err = svc.SubmitResearch(ctx, actor, "portland-me", authorityfacts.ResearchSubmissionInput{
		ProposedFacts: []authorityfacts.ResearchProposedFactInput{
			{FieldKey: "office.official_website", Value: json.RawMessage(`"https://www.portlandmaine.gov"`), SourceURL: "https://www.portlandmaine.gov"},
			{FieldKey: "office.official_website", Value: json.RawMessage(`"https://www.other.gov"`), SourceURL: "https://www.other.gov"},
		},
	})
	if !errors.As(err, &ref) || ref.Field != "proposedFacts[1].value" {
		t.Fatalf("conflicting bootstrap website: got %v", err)
	}

	// Regression tests for office.official_website / bootstrap domain bypasses:
	// Repro A (vendor portal as official_website), Repro B (webmail / single-label host),
	// Repro C (circular vendor-portal sourceUrl on bootstrap official_website).
	linkedNewport := "https://www.newport-ri.gov/harbor"
	if _, err := superPool.Exec(ctx, `
		INSERT INTO towns (geoid, name, state, suggested_slug, coastal, hidden, website, geom, display_geom) VALUES
		('4400549960', 'Newport', 'RI', 'newport-ri', true, false, NULL,
			ST_Multi(ST_GeomFromText('POLYGON((-71.4 41.4,-71.3 41.4,-71.3 41.5,-71.4 41.5,-71.4 41.4))', 4326)),
			ST_Multi(ST_GeomFromText('POLYGON((-71.4 41.4,-71.3 41.4,-71.3 41.5,-71.4 41.5,-71.4 41.4))', 4326))),
		('2500112995', 'Chatham', 'MA', 'chatham-ma', true, false, 'https://www.chatham-ma.gov',
			ST_Multi(ST_GeomFromText('POLYGON((-70.0 41.6,-69.9 41.6,-69.9 41.7,-70.0 41.7,-70.0 41.6))', 4326)),
			ST_Multi(ST_GeomFromText('POLYGON((-70.0 41.6,-69.9 41.6,-69.9 41.7,-70.0 41.7,-70.0 41.6))', 4326)))
	`); err != nil {
		t.Fatalf("seed regression towns: %v", err)
	}
	bypassCases := []struct {
		name      string
		slug      string
		facts     []authorityfacts.ResearchProposedFactInput
		wantField string
	}{
		{
			name: "repro A bootstrap vendor portal value",
			slug: "newport-ri",
			facts: []authorityfacts.ResearchProposedFactInput{
				{FieldKey: "office.official_website", Value: json.RawMessage(`"https://dockwa.com/explore/newport"`), SourceURL: "https://dockwa.com/explore/newport"},
			},
			wantField: "proposedFacts[0].value",
		},
		{
			name: "repro A non-bootstrap vendor portal value",
			slug: "chatham-ma",
			facts: []authorityfacts.ResearchProposedFactInput{
				{FieldKey: "office.official_website", Value: json.RawMessage(`"https://town.civicplus.com/chatham"`), SourceURL: "https://www.chatham-ma.gov/harbor"},
			},
			wantField: "proposedFacts[0].value",
		},
		{
			name: "repro B bootstrap gmail value",
			slug: "newport-ri",
			facts: []authorityfacts.ResearchProposedFactInput{
				{FieldKey: "office.official_website", Value: json.RawMessage(`"https://gmail.com/newport"`), SourceURL: "https://gmail.com/newport"},
			},
			wantField: "proposedFacts[0].value",
		},
		{
			name: "repro B non-bootstrap webmail subdomain",
			slug: "chatham-ma",
			facts: []authorityfacts.ResearchProposedFactInput{
				{FieldKey: "office.official_website", Value: json.RawMessage(`"https://mail.gmail.com/chatham"`), SourceURL: "https://www.chatham-ma.gov/harbor"},
			},
			wantField: "proposedFacts[0].value",
		},
		{
			name: "repro B bootstrap localhost",
			slug: "newport-ri",
			facts: []authorityfacts.ResearchProposedFactInput{
				{FieldKey: "office.official_website", Value: json.RawMessage(`"https://localhost/newport"`), SourceURL: "https://localhost/newport"},
			},
			wantField: "proposedFacts[0].value",
		},
		{
			name: "repro B bootstrap www.localhost",
			slug: "newport-ri",
			facts: []authorityfacts.ResearchProposedFactInput{
				{FieldKey: "office.official_website", Value: json.RawMessage(`"https://www.localhost/newport"`), SourceURL: "https://www.localhost/newport"},
			},
			wantField: "proposedFacts[0].value",
		},
		{
			name: "repro B non-bootstrap localhost",
			slug: "chatham-ma",
			facts: []authorityfacts.ResearchProposedFactInput{
				{FieldKey: "office.official_website", Value: json.RawMessage(`"https://localhost/chatham"`), SourceURL: "https://www.chatham-ma.gov/harbor"},
			},
			wantField: "proposedFacts[0].value",
		},
		{
			name: "repro C circular vendor portal bootstrap",
			slug: "newport-ri",
			facts: []authorityfacts.ResearchProposedFactInput{
				{FieldKey: "office.official_website", Value: json.RawMessage(`"https://www.newport-ri.gov"`), SourceURL: "https://dockwa.com/explore/newport", LinkedFromURL: &linkedNewport},
			},
			wantField: "proposedFacts[0].sourceUrl",
		},
		{
			name: "repro C third-party sourceUrl bootstrap",
			slug: "newport-ri",
			facts: []authorityfacts.ResearchProposedFactInput{
				{FieldKey: "office.official_website", Value: json.RawMessage(`"https://www.newport-ri.gov"`), SourceURL: "https://yelp.com/newport", LinkedFromURL: &linkedNewport},
			},
			wantField: "proposedFacts[0].sourceUrl",
		},
		{
			name: "conflicting non-bootstrap official_website",
			slug: "chatham-ma",
			facts: []authorityfacts.ResearchProposedFactInput{
				{FieldKey: "office.official_website", Value: json.RawMessage(`"https://www.chatham-ma.gov"`), SourceURL: "https://www.chatham-ma.gov"},
				{FieldKey: "office.official_website", Value: json.RawMessage(`"https://www.other-town.gov"`), SourceURL: "https://www.chatham-ma.gov"},
			},
			wantField: "proposedFacts[1].value",
		},
	}
	for _, tc := range bypassCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.SubmitResearch(ctx, actor, tc.slug, authorityfacts.ResearchSubmissionInput{
				ProposedFacts: tc.facts,
			})
			if !errors.As(err, &ref) || ref.Status != 400 || ref.Field != tc.wantField {
				t.Fatalf("%s: got %v, want 400 Refusal on %q", tc.name, err, tc.wantField)
			}
		})
	}

	// Verify zero activity_feed rows and one research.submission.create audit row.
	var auditCount, feedCount int
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM platform_audit_log WHERE action = 'research.submission.create'`).Scan(&auditCount); err != nil || auditCount != 1 {
		t.Fatalf("auditCount = %d (%v), want 1", auditCount, err)
	}
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed`).Scan(&feedCount); err != nil || feedCount != 0 {
		t.Fatalf("feedCount = %d (%v), want 0", feedCount, err)
	}
}
