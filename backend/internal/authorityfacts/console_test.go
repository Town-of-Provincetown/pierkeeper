package authorityfacts_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/authorityfacts"
)

func TestComputeResearchStatusPriority(t *testing.T) {
	now := time.Now().UTC()

	if st, n := authorityfacts.ComputeResearchStatus(2, 1, &now, &now, &now); st != authorityfacts.ResearchStatusNeedsReview || n != 3 {
		t.Fatalf("got (%s, %d), want (needs_review, 3)", st, n)
	}
	if st, n := authorityfacts.ComputeResearchStatus(0, 1, &now, &now, &now); st != authorityfacts.ResearchStatusNeedsReview || n != 1 {
		t.Fatalf("proposed field only: got (%s, %d), want (needs_review, 1)", st, n)
	}
	if st, n := authorityfacts.ComputeResearchStatus(0, 0, &now, &now, &now); st != authorityfacts.ResearchStatusSourceChanged || n != 0 {
		t.Fatalf("source_changed: got (%s, %d), want (source_changed, 0)", st, n)
	}
	if st, n := authorityfacts.ComputeResearchStatus(0, 0, nil, &now, &now); st != authorityfacts.ResearchStatusQueued || n != 0 {
		t.Fatalf("queued: got (%s, %d), want (queued, 0)", st, n)
	}
	if st, n := authorityfacts.ComputeResearchStatus(0, 0, nil, nil, &now); st != authorityfacts.ResearchStatusUpToDate || n != 0 {
		t.Fatalf("up_to_date: got (%s, %d), want (up_to_date, 0)", st, n)
	}
	if st, n := authorityfacts.ComputeResearchStatus(0, 0, nil, nil, nil); st != authorityfacts.ResearchStatusNotResearched || n != 0 {
		t.Fatalf("not_researched: got (%s, %d), want (not_researched, 0)", st, n)
	}
}

func TestAutoApproveInSubmitResearchAndConsoleReview(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, superPool, keyID := setupResearchService(t)
	agentActor := authorityfacts.Actor{Name: "Research bot (API key)", KeyID: keyID}

	var reviewerID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		WITH i AS (
			INSERT INTO identities (status, is_platform_admin)
			VALUES ('active', true)
			RETURNING id
		), e AS (
			INSERT INTO identity_emails (identity_id, email, is_primary)
			SELECT id, 'reviewer-console@harbor.app', true FROM i
		)
		SELECT id FROM i`).Scan(&reviewerID); err != nil {
		t.Fatalf("seed reviewer: %v", err)
	}
	reviewer := authorityfacts.Actor{ID: reviewerID, Name: "reviewer-console@harbor.app"}

	// Seed an initial approved office.official_website and office.hours fact on Wellfleet so we can verify auto-approve supersedes office.hours.
	if _, err := svc.ManualAddFact(ctx, reviewer, "wellfleet-ma", authorityfacts.ManualAddFactInput{
		FieldKey:  "office.official_website",
		Value:     json.RawMessage(`"https://www.wellfleet-ma.gov"`),
		SourceURL: "https://www.wellfleet-ma.gov/harbor",
	}); err != nil {
		t.Fatalf("ManualAddFact office.official_website: %v", err)
	}
	if _, err := svc.ManualAddFact(ctx, reviewer, "wellfleet-ma", authorityfacts.ManualAddFactInput{
		FieldKey:  "office.hours",
		Value:     json.RawMessage(`"8am-4pm"`),
		SourceURL: "https://www.wellfleet-ma.gov/harbor",
	}); err != nil {
		t.Fatalf("ManualAddFact office.hours: %v", err)
	}

	// Default settings: auto_approve_enabled is false, threshold is 0.9.
	cfg, err := svc.GetResearchSettings(ctx)
	if err != nil {
		t.Fatalf("GetResearchSettings: %v", err)
	}
	if cfg.AutoApproveEnabled || cfg.AutoApproveThreshold != 0.9 {
		t.Fatalf("unexpected default settings: %+v", cfg)
	}

	// Invalid threshold refused with field = autoApproveThreshold.
	if _, err := svc.UpdateResearchSettings(ctx, reviewer, true, 1.2); err == nil {
		t.Fatal("expected error for threshold > 1")
	} else {
		var ref *authorityfacts.Refusal
		if !errors.As(err, &ref) || ref.Field != "autoApproveThreshold" {
			t.Fatalf("bad threshold refusal = %v", err)
		}
	}

	// Enable auto-approve at 0.90.
	cfg, err = svc.UpdateResearchSettings(ctx, reviewer, true, 0.90)
	if err != nil || !cfg.AutoApproveEnabled || cfg.AutoApproveThreshold != 0.90 {
		t.Fatalf("UpdateResearchSettings: %+v err=%v", cfg, err)
	}

	highConf := 0.95
	lowConf := 0.70
	linked := "https://www.wellfleet-ma.gov/harbor"
	sub, err := svc.SubmitResearch(ctx, agentActor, "wellfleet-ma", authorityfacts.ResearchSubmissionInput{
		ProposedFields: []authorityfacts.ProposeFieldInput{
			{
				Key:       "moorings.dinghy_rack",
				Label:     "Dinghy rack fee",
				GroupKey:  authorityfacts.GroupMoorings,
				ValueType: authorityfacts.TypeText,
				IsPublic:  true,
			},
		},
		ProposedFacts: []authorityfacts.ResearchProposedFactInput{
			// Eligible: official + approved field + confidence >= 0.90 -> auto-approved, supersedes 8am-4pm.
			{
				FieldKey:   "office.hours",
				Value:      json.RawMessage(`"8am-4:30pm"`),
				SourceURL:  "https://www.wellfleet-ma.gov/harbor",
				Confidence: &highConf,
			},
			// Eligible: state source + approved field + confidence >= 0.90 -> auto-approved.
			{
				FieldKey:   "links.regulations",
				Value:      json.RawMessage(`"https://www.mass.gov/wellfleet-regs"`),
				SourceURL:  "https://www.mass.gov/wellfleet-regs",
				Confidence: &highConf,
			},
			// Not eligible: vendor_portal despite high confidence -> stays proposed.
			{
				FieldKey:      "transient.booking_link",
				Value:         json.RawMessage(`"https://dockwa.com/wellfleet"`),
				SourceURL:     "https://dockwa.com/wellfleet",
				LinkedFromURL: &linked,
				Confidence:    &highConf,
			},
			// Not eligible: proposed field despite high confidence & official source -> stays proposed.
			{
				FieldKey:   "moorings.dinghy_rack",
				Value:      json.RawMessage(`"$50/season"`),
				SourceURL:  "https://www.wellfleet-ma.gov/harbor",
				Confidence: &highConf,
			},
			// Not eligible: confidence below threshold -> stays proposed.
			{
				FieldKey:   "office.vhf_channels",
				Value:      json.RawMessage(`"Ch 9, 16"`),
				SourceURL:  "https://www.wellfleet-ma.gov/harbor",
				Confidence: &lowConf,
			},
		},
	})
	if err != nil {
		t.Fatalf("SubmitResearch with auto-approve: %v", err)
	}

	if sub.ProposedFacts[0].State != authorityfacts.FactStateApproved || !sub.ProposedFacts[0].AutoApproved {
		t.Fatalf("office.hours should be auto-approved: %+v", sub.ProposedFacts[0])
	}
	if sub.ProposedFacts[1].State != authorityfacts.FactStateApproved || !sub.ProposedFacts[1].AutoApproved {
		t.Fatalf("links.regulations should be auto-approved: %+v", sub.ProposedFacts[1])
	}
	for idx := 2; idx < 5; idx++ {
		if sub.ProposedFacts[idx].State != authorityfacts.FactStateProposed || sub.ProposedFacts[idx].AutoApproved {
			t.Fatalf("fact %d (%s) should stay proposed: %+v", idx, sub.ProposedFacts[idx].FieldKey, sub.ProposedFacts[idx])
		}
	}

	// Approving the fact on the proposed field must return 400 ErrorResponse { field: "fieldKey" }.
	if _, err := svc.DecideFact(ctx, reviewer, "wellfleet-ma", sub.ProposedFacts[3].ID, authorityfacts.DecideFactInput{
		Decision: "approve",
	}); err == nil {
		t.Fatal("expected 400 when approving fact on proposed field")
	} else {
		var ref *authorityfacts.Refusal
		if !errors.As(err, &ref) || ref.Status != 400 || ref.Field != "fieldKey" {
			t.Fatalf("got refusal %v, want 400 field=fieldKey", err)
		}
	}

	// Approve the proposed field, then edit_and_approve the fact.
	if _, err := svc.DecideField(ctx, reviewer, "wellfleet-ma", "moorings.dinghy_rack", "approve", nil); err != nil {
		t.Fatalf("DecideField approve: %v", err)
	}
	editedFact, err := svc.DecideFact(ctx, reviewer, "wellfleet-ma", sub.ProposedFacts[3].ID, authorityfacts.DecideFactInput{
		Decision: "edit_and_approve",
		Value:    json.RawMessage(`"$60/season"`),
	})
	if err != nil {
		t.Fatalf("DecideFact edit_and_approve: %v", err)
	}
	if !editedFact.EditedByReviewer || string(editedFact.Value) != `"$60/season"` {
		t.Fatalf("editedFact = %+v", editedFact)
	}

	// Unpublishing office.hours (which superseded "8am-4pm") must NOT republish "8am-4pm".
	if _, err := svc.DecideFact(ctx, reviewer, "wellfleet-ma", sub.ProposedFacts[0].ID, authorityfacts.DecideFactInput{
		Decision: "reject",
	}); err != nil {
		t.Fatalf("unpublish office.hours: %v", err)
	}
	ws, err := svc.GetConsoleWorkspace(ctx, "wellfleet-ma")
	if err != nil {
		t.Fatalf("GetConsoleWorkspace: %v", err)
	}
	for _, f := range ws.ApprovedFacts {
		if f.Row.FieldKey == "office.hours" {
			t.Fatalf("office.hours unexpectedly republished: %+v", f.Row)
		}
	}

	// Reorder facts inside moorings group.
	m1, err := svc.ManualAddFact(ctx, reviewer, "wellfleet-ma", authorityfacts.ManualAddFactInput{
		FieldKey:  "moorings.how_to_get",
		Value:     json.RawMessage(`"Apply online"`),
		SourceURL: "https://www.wellfleet-ma.gov/harbor",
	})
	if err != nil {
		t.Fatalf("ManualAddFact moorings.how_to_get: %v", err)
	}
	reordered, err := svc.ReorderApprovedFacts(ctx, reviewer, "wellfleet-ma", "moorings", []uuid.UUID{m1.ID, editedFact.ID})
	if err != nil || len(reordered) != 2 || reordered[0].ID != m1.ID || reordered[1].ID != editedFact.ID {
		t.Fatalf("ReorderApprovedFacts = %+v err=%v", reordered, err)
	}

	// Bulk approve remaining eligible facts at 0.65 -> approves office.vhf_channels (0.70), leaves vendor_portal.
	bulk, err := svc.BulkApproveFacts(ctx, reviewer, "wellfleet-ma", &lowConf)
	if err != nil || bulk.ApprovedCount != 1 || bulk.ApprovedFactIDs[0] != sub.ProposedFacts[4].ID {
		t.Fatalf("BulkApproveFacts = %+v err=%v", bulk, err)
	}
}

func TestSubmitResearchSameSlotAutoApproveAndBulkSlotDedup(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, superPool, keyID := setupResearchService(t)
	agentActor := authorityfacts.Actor{Name: "Research bot (API key)", KeyID: keyID}

	var reviewerID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		WITH i AS (
			INSERT INTO identities (status, is_platform_admin)
			VALUES ('active', true)
			RETURNING id
		), e AS (
			INSERT INTO identity_emails (identity_id, email, is_primary)
			SELECT id, 'reviewer-slots@harbor.app', true FROM i
		)
		SELECT id FROM i`).Scan(&reviewerID); err != nil {
		t.Fatalf("seed reviewer: %v", err)
	}
	reviewer := authorityfacts.Actor{ID: reviewerID, Name: "reviewer-slots@harbor.app"}

	if _, err := svc.ManualAddFact(ctx, reviewer, "wellfleet-ma", authorityfacts.ManualAddFactInput{
		FieldKey:  "office.official_website",
		Value:     json.RawMessage(`"https://www.wellfleet-ma.gov"`),
		SourceURL: "https://www.wellfleet-ma.gov/harbor",
	}); err != nil {
		t.Fatalf("seed official website: %v", err)
	}

	if _, err := svc.UpdateResearchSettings(ctx, reviewer, true, 0.90); err != nil {
		t.Fatalf("enable auto-approve: %v", err)
	}

	confA := 0.92
	confB := 0.97
	sub, err := svc.SubmitResearch(ctx, agentActor, "wellfleet-ma", authorityfacts.ResearchSubmissionInput{
		ProposedFacts: []authorityfacts.ResearchProposedFactInput{
			{
				FieldKey:   "office.hours",
				Value:      json.RawMessage(`"8am-4pm"`),
				SourceURL:  "https://www.wellfleet-ma.gov/harbor",
				Confidence: &confA,
			},
			{
				FieldKey:   "office.hours",
				Value:      json.RawMessage(`"8am-4:30pm"`),
				SourceURL:  "https://www.wellfleet-ma.gov/harbor",
				Confidence: &confB,
			},
		},
	})
	if err != nil {
		t.Fatalf("SubmitResearch: %v", err)
	}
	if sub.ProposedFacts[0].State != authorityfacts.FactStateSuperseded {
		t.Fatalf("first same-slot fact state = %q, want superseded", sub.ProposedFacts[0].State)
	}
	if sub.ProposedFacts[1].State != authorityfacts.FactStateApproved {
		t.Fatalf("second same-slot fact state = %q, want approved", sub.ProposedFacts[1].State)
	}

	// Verify audit row recorded only the surviving auto-approved fact id.
	var autoCount int
	var autoIDsRaw json.RawMessage
	if err := superPool.QueryRow(ctx, `
		SELECT (detail->>'factsAutoApproved')::int, detail->'autoApprovedFactIds'
		FROM platform_audit_log
		WHERE action = 'research.submission.create' AND detail->>'submissionId' = $1`, sub.SubmissionID.String()).Scan(&autoCount, &autoIDsRaw); err != nil {
		t.Fatalf("query audit row: %v", err)
	}
	var autoIDs []string
	if err := json.Unmarshal(autoIDsRaw, &autoIDs); err != nil {
		t.Fatalf("unmarshal autoIDs: %v", err)
	}
	if autoCount != 1 || len(autoIDs) != 1 || autoIDs[0] != sub.ProposedFacts[1].ID.String() {
		t.Fatalf("audit autoCount=%d autoIDs=%v, want 1 [%s]", autoCount, autoIDs, sub.ProposedFacts[1].ID)
	}

	// Turn off auto-approve and submit two conflicting proposed facts on office.vhf_channels; BulkApproveFacts must pick highest confidence and skip duplicate.
	if _, err := svc.UpdateResearchSettings(ctx, reviewer, false, 0.90); err != nil {
		t.Fatalf("disable auto-approve: %v", err)
	}
	sub2, err := svc.SubmitResearch(ctx, agentActor, "wellfleet-ma", authorityfacts.ResearchSubmissionInput{
		ProposedFacts: []authorityfacts.ResearchProposedFactInput{
			{
				FieldKey:   "office.vhf_channels",
				Value:      json.RawMessage(`"Ch 9"`),
				SourceURL:  "https://www.wellfleet-ma.gov/harbor",
				Confidence: &confA,
			},
			{
				FieldKey:   "office.vhf_channels",
				Value:      json.RawMessage(`"Ch 9, 16"`),
				SourceURL:  "https://www.wellfleet-ma.gov/harbor",
				Confidence: &confB,
			},
		},
	})
	if err != nil {
		t.Fatalf("SubmitResearch sub2: %v", err)
	}
	bulk, err := svc.BulkApproveFacts(ctx, reviewer, "wellfleet-ma", nil)
	if err != nil {
		t.Fatalf("BulkApproveFacts: %v", err)
	}
	if bulk.ApprovedCount != 1 || len(bulk.ApprovedFactIDs) != 1 || bulk.ApprovedFactIDs[0] != sub2.ProposedFacts[1].ID {
		t.Fatalf("BulkApproveFacts got %+v, want winner [%s]", bulk, sub2.ProposedFacts[1].ID)
	}
	loser, err := svc.GetFact(ctx, sub2.ProposedFacts[0].ID)
	if err != nil {
		t.Fatalf("GetFact loser: %v", err)
	}
	if loser.State != authorityfacts.FactStateProposed {
		t.Fatalf("conflicting duplicate state = %q, want proposed (skipped, not superseded)", loser.State)
	}
}

func TestConsoleServiceValidationAndCustomerBranches(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, superPool, keyID := setupResearchService(t)
	agentActor := authorityfacts.Actor{Name: "Research bot (API key)", KeyID: keyID}

	var reviewerID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		WITH i AS (
			INSERT INTO identities (status, is_platform_admin)
			VALUES ('active', true)
			RETURNING id
		), e AS (
			INSERT INTO identity_emails (identity_id, email, is_primary)
			SELECT id, 'reviewer-branches@harbor.app', true FROM i
		)
		SELECT id FROM i`).Scan(&reviewerID); err != nil {
		t.Fatalf("seed reviewer: %v", err)
	}
	reviewer := authorityfacts.Actor{ID: reviewerID, Name: "reviewer-branches@harbor.app"}

	// Create an unlinked customer tenant + an active customer tenant linked to Provincetown (2500155500 from seed).
	var unlinkedSlug = "unlinked-co"
	if _, err := superPool.Exec(ctx, `
		INSERT INTO tenants (slug, name, primary_color) VALUES ($1, 'Unlinked Authority', '#0ea5e9')`, unlinkedSlug); err != nil {
		t.Fatalf("insert unlinked tenant: %v", err)
	}
	const poly = `ST_Multi(ST_GeomFromText('POLYGON((-70.1 42.0,-70.0 42.0,-70.0 42.1,-70.1 42.1,-70.1 42.0))', 4326))`
	if _, err := superPool.Exec(ctx, `
		INSERT INTO towns (geoid, name, state, census_kind, suggested_slug, coastal, hidden, website, geom, display_geom)
		VALUES ('2500155599', 'Provincetown Test', 'MA', 'town', 'ptown-console-ma', true, false, 'https://www.provincetown-ma.gov', `+poly+`, `+poly+`)`); err != nil {
		t.Fatalf("insert ptown: %v", err)
	}
	var ptownTenantID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO tenants (slug, name, primary_color, town_geoid)
		VALUES ('ptown-console', 'Provincetown Harbor', '#0ea5e9', NULL)
		RETURNING id`,
	).Scan(&ptownTenantID); err != nil {
		t.Fatalf("insert ptown tenant: %v", err)
	}

	// Proposed field + fact submitted before activation so later customer review tests ReplacesFact + activity_feed.
	subPtown, err := svc.SubmitResearch(ctx, agentActor, "ptown-console-ma", authorityfacts.ResearchSubmissionInput{
		ProposedFields: []authorityfacts.ProposeFieldInput{
			{Key: "moorings.extra_field", Label: "Extra field", GroupKey: authorityfacts.GroupMoorings, ValueType: authorityfacts.TypeText, IsPublic: true},
		},
		ProposedFacts: []authorityfacts.ResearchProposedFactInput{
			{
				FieldKey:   "office.hours",
				Value:      json.RawMessage(`"10am-6pm"`),
				Qualifiers: json.RawMessage(`{"residency":"resident","location":"MacMillan Pier"}`),
				SourceURL:  "https://www.provincetown-ma.gov/harbor",
			},
		},
	})
	if err != nil {
		t.Fatalf("SubmitResearch ptown-console-ma: %v", err)
	}
	if _, err := superPool.Exec(ctx, `UPDATE tenants SET town_geoid = '2500155599' WHERE id = $1`, ptownTenantID); err != nil {
		t.Fatalf("link ptown tenant: %v", err)
	}

	// Unlinked tenant workspace + conflict branches.
	wsUnlinked, err := svc.GetConsoleWorkspace(ctx, unlinkedSlug)
	if err != nil || wsUnlinked.Authority.TownGeoid != nil {
		t.Fatalf("GetConsoleWorkspace unlinked = %+v err=%v", wsUnlinked.Authority, err)
	}
	if _, err := svc.ManualAddFact(ctx, reviewer, unlinkedSlug, authorityfacts.ManualAddFactInput{
		FieldKey:  "office.hours",
		Value:     json.RawMessage(`"9am-5pm"`),
		SourceURL: "https://example.gov",
	}); err == nil {
		t.Fatal("expected conflict on unlinked ManualAddFact")
	}
	if _, err := svc.BulkApproveFacts(ctx, reviewer, unlinkedSlug, nil); err == nil {
		t.Fatal("expected conflict on unlinked BulkApproveFacts")
	}
	if _, err := svc.ReorderApprovedFacts(ctx, reviewer, unlinkedSlug, "office", []uuid.UUID{uuid.New()}); err == nil {
		t.Fatal("expected conflict on unlinked ReorderApprovedFacts")
	}

	// Validation error paths.
	if _, err := svc.GetConsoleWorkspace(ctx, "   "); !errors.Is(err, authorityfacts.ErrTownNotFound) {
		t.Fatalf("empty slug err = %v", err)
	}
	if _, err := svc.ManualAddFact(ctx, reviewer, "wellfleet-ma", authorityfacts.ManualAddFactInput{
		FieldKey: "",
	}); err == nil {
		t.Fatal("expected error for empty fieldKey")
	}
	if _, err := svc.ManualAddFact(ctx, reviewer, "wellfleet-ma", authorityfacts.ManualAddFactInput{
		FieldKey:  "no.such.field",
		Value:     json.RawMessage(`"x"`),
		SourceURL: "https://www.wellfleet-ma.gov/harbor",
	}); err == nil {
		t.Fatal("expected error for unknown fieldKey")
	}
	if _, err := svc.ManualAddFact(ctx, reviewer, "wellfleet-ma", authorityfacts.ManualAddFactInput{
		FieldKey:  "office.hours",
		Value:     json.RawMessage(`"9-5"`),
		SourceURL: "https://www.wellfleet-ma.gov/harbor",
		Quote:     "Call Capt. John",
	}); err == nil {
		t.Fatal("expected personal-data refusal on quote")
	}
	badKind := "bogus"
	if _, err := svc.ManualAddFact(ctx, reviewer, "wellfleet-ma", authorityfacts.ManualAddFactInput{
		FieldKey:   "office.hours",
		Value:      json.RawMessage(`"9-5"`),
		SourceURL:  "https://www.wellfleet-ma.gov/harbor",
		SourceKind: &badKind,
	}); err == nil {
		t.Fatal("expected refusal on invalid sourceKind")
	}
	if _, err := svc.ManualAddFact(ctx, reviewer, "wellfleet-ma", authorityfacts.ManualAddFactInput{
		FieldKey:   "office.hours",
		Value:      json.RawMessage(`"9-5"`),
		SourceURL:  "https://www.wellfleet-ma.gov/harbor",
		Qualifiers: json.RawMessage(`{"location":"Capt. Smith dock"}`),
	}); err == nil {
		t.Fatal("expected personal-data refusal on qualifier location")
	}
	badConf := -0.1
	if _, err := svc.BulkApproveFacts(ctx, reviewer, "wellfleet-ma", &badConf); err == nil {
		t.Fatal("expected refusal on negative minConfidence")
	}

	// Reorder validation errors.
	if _, err := svc.ReorderApprovedFacts(ctx, reviewer, "wellfleet-ma", "bogus", []uuid.UUID{uuid.New()}); err == nil {
		t.Fatal("expected refusal on bogus group")
	}
	if _, err := svc.ReorderApprovedFacts(ctx, reviewer, "wellfleet-ma", "office", nil); err == nil {
		t.Fatal("expected refusal on empty factIds")
	}
	dupID := uuid.New()
	if _, err := svc.ReorderApprovedFacts(ctx, reviewer, "wellfleet-ma", "office", []uuid.UUID{dupID, dupID}); err == nil {
		t.Fatal("expected refusal on duplicate factIds")
	}
	if _, err := svc.ReorderApprovedFacts(ctx, reviewer, "wellfleet-ma", "office", []uuid.UUID{uuid.New()}); err == nil {
		t.Fatal("expected refusal on missing factId")
	}

	// Active customer Authority edits write activity_feed and exercise EditApprovedFact qualifier collision & linkedFromUrl clearing.
	linkedURL := "https://www.provincetown-ma.gov/harbor"
	stateKind := authorityfacts.SourceState
	fA, err := svc.ManualAddFact(ctx, reviewer, "ptown-console", authorityfacts.ManualAddFactInput{
		FieldKey:      "office.hours",
		Value:         json.RawMessage(`"8am-4pm"`),
		Qualifiers:    json.RawMessage(`{"residency":"resident","location":"MacMillan Pier"}`),
		SourceURL:     "https://www.provincetown-ma.gov/harbor",
		LinkedFromURL: &linkedURL,
	})
	if err != nil {
		t.Fatalf("ManualAddFact ptown A: %v", err)
	}
	fB, err := svc.ManualAddFact(ctx, reviewer, "ptown-console", authorityfacts.ManualAddFactInput{
		FieldKey:   "office.hours",
		Value:      json.RawMessage(`"9am-5pm"`),
		Qualifiers: json.RawMessage(`{"residency":"non_resident"}`),
		SourceURL:  "https://www.provincetown-ma.gov/harbor",
	})
	if err != nil {
		t.Fatalf("ManualAddFact ptown B: %v", err)
	}
	// Editing fB into fA's slot supersedes fA, clears linkedFromUrl, and updates sourceKind + quote.
	newURL := "https://www.mass.gov/ptown-harbor"
	newQuote := "Pier hours 9-5"
	editedB, err := svc.EditApprovedFact(ctx, reviewer, "ptown-console", fB.ID, authorityfacts.EditApprovedFactInput{
		Value:         json.RawMessage(`"9am-5pm revised"`),
		Qualifiers:    json.RawMessage(`{"residency":"resident","location":"MacMillan Pier"}`),
		SourceURL:     &newURL,
		SourceKind:    &stateKind,
		HasLinkedFrom: true,
		LinkedFromURL: nil,
		Quote:         &newQuote,
	})
	if err != nil {
		t.Fatalf("EditApprovedFact slot move: %v", err)
	}
	if editedB.LinkedFromUrl != nil || editedB.SourceKind != authorityfacts.SourceState {
		t.Fatalf("editedB = %+v", editedB)
	}
	supA, err := svc.GetFact(ctx, fA.ID)
	if err != nil || supA.State != authorityfacts.FactStateSuperseded {
		t.Fatalf("fA state after EditApprovedFact collision = %q (%v)", supA.State, err)
	}

	// Proposed field reject + conflict on re-review; proposed fact ReplacesFact in GetConsoleWorkspace.
	reason := "Duplicate field"
	if _, err := svc.DecideField(ctx, reviewer, "ptown-console", "moorings.extra_field", "reject", &reason); err != nil {
		t.Fatalf("DecideField reject: %v", err)
	}
	if _, err := svc.DecideField(ctx, reviewer, "ptown-console", "moorings.extra_field", "approve", nil); err == nil {
		t.Fatal("expected conflict on already-rejected field")
	}
	wsPtown, err := svc.GetConsoleWorkspace(ctx, "ptown-console")
	if err != nil {
		t.Fatalf("GetConsoleWorkspace ptown: %v", err)
	}
	if len(wsPtown.ProposedFacts) != 1 || wsPtown.ProposedFacts[0].ReplacesFact == nil || wsPtown.ProposedFacts[0].ReplacesFact.ID != fB.ID {
		t.Fatalf("wsPtown.ProposedFacts ReplacesFact mismatch: %+v", wsPtown.ProposedFacts)
	}
	// edit_and_approve on subPtown fact with full field updates.
	if _, err := svc.DecideFact(ctx, reviewer, "ptown-console", subPtown.ProposedFacts[0].ID, authorityfacts.DecideFactInput{
		Decision:      "edit_and_approve",
		Value:         json.RawMessage(`"10am-5pm"`),
		Qualifiers:    json.RawMessage(`{"residency":"resident","location":"MacMillan Pier"}`),
		SourceURL:     &newURL,
		SourceKind:    &stateKind,
		HasLinkedFrom: true,
		LinkedFromURL: nil,
		Quote:         &newQuote,
	}); err != nil {
		t.Fatalf("DecideFact edit_and_approve full: %v", err)
	}

	var ptownFeedCount int
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE tenant_id = $1 AND kind LIKE 'authority.%'`, ptownTenantID).Scan(&ptownFeedCount); err != nil || ptownFeedCount < 4 {
		t.Fatalf("ptownFeedCount = %d (%v), want >= 4", ptownFeedCount, err)
	}

	// Additional error branches on DecideFact, EditApprovedFact, ReorderApprovedFacts, DecideField, ManualAddFact.
	if _, err := svc.DecideFact(ctx, reviewer, "ptown-console", subPtown.ProposedFacts[0].ID, authorityfacts.DecideFactInput{
		Decision: "bogus",
	}); err == nil {
		t.Fatal("expected bad decision refusal")
	}
	if _, err := svc.DecideFact(ctx, reviewer, "no-such-slug", subPtown.ProposedFacts[0].ID, authorityfacts.DecideFactInput{
		Decision: "approve",
	}); !errors.Is(err, authorityfacts.ErrTownNotFound) {
		t.Fatalf("DecideFact unknown slug = %v", err)
	}
	if _, err := svc.DecideFact(ctx, reviewer, unlinkedSlug, subPtown.ProposedFacts[0].ID, authorityfacts.DecideFactInput{
		Decision: "approve",
	}); err == nil {
		t.Fatal("expected unlinked conflict on DecideFact")
	}
	if _, err := svc.DecideFact(ctx, reviewer, "ptown-console", uuid.New(), authorityfacts.DecideFactInput{
		Decision: "approve",
	}); !errors.Is(err, authorityfacts.ErrFactNotFound) {
		t.Fatalf("DecideFact unknown fact = %v", err)
	}
	if _, err := svc.DecideFact(ctx, reviewer, "ptown-console", subPtown.ProposedFacts[0].ID, authorityfacts.DecideFactInput{
		Decision: "approve",
	}); err == nil {
		t.Fatal("expected conflict re-approving approved fact")
	}
	if _, err := svc.DecideFact(ctx, reviewer, "ptown-console", fA.ID, authorityfacts.DecideFactInput{
		Decision: "reject",
	}); err == nil {
		t.Fatal("expected conflict rejecting superseded fact")
	}
	if _, err := svc.EditApprovedFact(ctx, reviewer, "no-such-slug", fB.ID, authorityfacts.EditApprovedFactInput{}); !errors.Is(err, authorityfacts.ErrTownNotFound) {
		t.Fatalf("EditApprovedFact unknown slug = %v", err)
	}
	if _, err := svc.EditApprovedFact(ctx, reviewer, unlinkedSlug, fB.ID, authorityfacts.EditApprovedFactInput{}); err == nil {
		t.Fatal("expected conflict EditApprovedFact unlinked")
	}
	if _, err := svc.EditApprovedFact(ctx, reviewer, "ptown-console", uuid.New(), authorityfacts.EditApprovedFactInput{}); !errors.Is(err, authorityfacts.ErrFactNotFound) {
		t.Fatalf("EditApprovedFact unknown fact = %v", err)
	}
	if _, err := svc.EditApprovedFact(ctx, reviewer, "ptown-console", fA.ID, authorityfacts.EditApprovedFactInput{}); err == nil {
		t.Fatal("expected conflict editing superseded fact")
	}
	badURL := "ftp://bad.gov"
	if _, err := svc.EditApprovedFact(ctx, reviewer, "ptown-console", fB.ID, authorityfacts.EditApprovedFactInput{
		SourceURL: &badURL,
	}); err == nil {
		t.Fatal("expected refusal editing with bad URL")
	}
	if _, err := svc.EditApprovedFact(ctx, reviewer, "ptown-console", fB.ID, authorityfacts.EditApprovedFactInput{
		Qualifiers: json.RawMessage(`{"location":"Capt. Bob"}`),
	}); err == nil {
		t.Fatal("expected personal-data refusal on EditApprovedFact qualifiers")
	}
	if _, err := svc.ReorderApprovedFacts(ctx, reviewer, "ptown-console", "office", []uuid.UUID{fA.ID}); err == nil {
		t.Fatal("expected refusal reordering non-approved fact")
	}
	mFact, err := svc.ManualAddFact(ctx, reviewer, "ptown-console", authorityfacts.ManualAddFactInput{
		FieldKey:  "moorings.how_to_get",
		Value:     json.RawMessage(`"Apply online"`),
		SourceURL: "https://www.provincetown-ma.gov/harbor",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ReorderApprovedFacts(ctx, reviewer, "ptown-console", "office", []uuid.UUID{mFact.ID}); err == nil {
		t.Fatal("expected refusal reordering wrong-group fact")
	}
	if _, err := svc.DecideField(ctx, reviewer, "ptown-console", "moorings.extra_field", "bogus", nil); err == nil {
		t.Fatal("expected refusal invalid DecideField decision")
	}
	if _, err := svc.DecideField(ctx, reviewer, "no-such-slug", "moorings.extra_field", "approve", nil); !errors.Is(err, authorityfacts.ErrTownNotFound) {
		t.Fatalf("DecideField unknown slug = %v", err)
	}
	if _, err := svc.DecideField(ctx, reviewer, "ptown-console", "no.such.field", "approve", nil); !errors.Is(err, authorityfacts.ErrFieldNotFound) {
		t.Fatalf("DecideField unknown field = %v", err)
	}
	if _, err := svc.ManualAddFact(ctx, reviewer, "wellfleet-ma", authorityfacts.ManualAddFactInput{
		FieldKey:   "moorings.how_to_get",
		Value:      json.RawMessage(`"Apply"`),
		SourceURL:  "https://www.wellfleet-ma.gov/harbor",
		Qualifiers: json.RawMessage(`{"bogus":1}`),
	}); err == nil {
		t.Fatal("expected bad qualifiers refusal")
	}
}
