package api_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

func TestAuthorityConsoleResearchReviewE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()

	hash, err := auth.Hash("superadminpw12")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `
		WITH i AS (
			INSERT INTO identities (password_hash, is_platform_admin, status)
			VALUES ($1, true, 'active')
			RETURNING id
		)
		INSERT INTO identity_emails (identity_id, email, is_primary, verified_at)
		SELECT id, 'ops@harbor.app', true, now() FROM i`, hash); err != nil {
		t.Fatal(err)
	}

	const poly = `ST_Multi(ST_GeomFromText('POLYGON((-70.1 41.9,-70.0 41.9,-70.0 42.0,-70.1 42.0,-70.1 41.9))', 4326))`
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO towns (geoid, name, state, census_kind, suggested_slug, coastal, hidden, website, geom, display_geom) VALUES
		('2500174385', 'Wellfleet', 'MA', 'town', 'wellfleet-ma', true, false, 'https://www.wellfleet-ma.gov', `+poly+`, `+poly+`),
		('2500155500', 'Provincetown', 'MA', 'town', 'provincetown-ma', true, false, 'https://www.provincetown-ma.gov', `+poly+`, `+poly+`),
		('2502782000', 'Worcester', 'MA', 'city', 'worcester-ma', false, false, NULL, `+poly+`, `+poly+`)
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE tenants SET town_geoid = '2500155500' WHERE id = $1`, e.tenantID); err != nil {
		t.Fatal(err)
	}

	ops := e.anon(t, "")
	if r := ops.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("ops login: %d", r.StatusCode)
	}

	// Create research-scoped API key for submissions.
	var researchKey struct {
		Token string
	}
	decodeStatus(t, ops.post("/api/v1/admin/tracker/api-keys", obj("name", "Research bot", "scope", "research")), 201, &researchKey)
	agent := e.client(t, "")
	agent.header("Authorization", "Bearer "+researchKey.Token)

	// 1. Auth guards: anon -> 401, town admin -> 403, unknown slug -> 404.
	anon := e.anon(t, "")
	if r := anon.get("/api/v1/admin/authorities/wellfleet-ma/research"); r.StatusCode != 401 {
		t.Fatalf("anon research workspace: %d, want 401", r.StatusCode)
	}
	if r := anon.get("/api/v1/admin/research/settings"); r.StatusCode != 401 {
		t.Fatalf("anon settings: %d, want 401", r.StatusCode)
	}
	townAdmin := e.anon(t, "ptown")
	if r := townAdmin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("townAdmin login: %d", r.StatusCode)
	}
	if r := townAdmin.get("/api/v1/admin/authorities/wellfleet-ma/research"); r.StatusCode != 403 {
		t.Fatalf("townAdmin research workspace: %d, want 403", r.StatusCode)
	}
	if r := townAdmin.put("/api/v1/admin/research/settings", obj("autoApproveEnabled", true, "autoApproveThreshold", 0.9)); r.StatusCode != 403 {
		t.Fatalf("townAdmin settings: %d, want 403", r.StatusCode)
	}
	if r := ops.get("/api/v1/admin/authorities/no-such-slug/research"); r.StatusCode != 404 {
		t.Fatalf("unknown slug workspace: %d, want 404", r.StatusCode)
	}

	// 2. Research submission creates pending facts + a proposed field on Wellfleet.
	decodeStatus(t, agent.post("/api/v1/research/authorities/wellfleet-ma/submissions", obj(
		"proposedFields", []any{
			obj("key", "moorings.dinghy_permit", "label", "Dinghy permit", "groupKey", "moorings", "valueType", "boolean", "isPublic", true),
		},
		"proposedFacts", []any{
			obj("fieldKey", "office.phone", "value", "(508) 349-0320", "sourceUrl", "https://www.wellfleet-ma.gov/harbor", "confidence", 0.95),
			obj("fieldKey", "office.hours", "value", "8am-4pm", "sourceUrl", "https://www.wellfleet-ma.gov/harbor", "confidence", 0.92),
			obj("fieldKey", "moorings.dinghy_permit", "value", true, "sourceUrl", "https://www.wellfleet-ma.gov/harbor", "confidence", 0.96),
			obj("fieldKey", "transient.booking_link", "value", "https://dockwa.com/wellfleet", "sourceUrl", "https://dockwa.com/wellfleet", "linkedFromUrl", "https://www.wellfleet-ma.gov/harbor", "confidence", 0.99),
		},
	)), 201, &struct{}{})

	// Queue Worcester via research-again so we can test researchStatus priority on GET /admin/authorities.
	decodeStatus(t, ops.post("/api/v1/admin/authorities/worcester-ma/research-again", nil), 200, &struct{}{})

	// 3. GET /admin/authorities includes researchStatus + needsReviewCount and supports ?researchStatus= filter.
	var list []struct {
		Geoid            string `json:"geoid"`
		SuggestedSlug    string `json:"suggestedSlug"`
		Coastal          bool   `json:"coastal"`
		ResearchStatus   string `json:"researchStatus"`
		NeedsReviewCount int32  `json:"needsReviewCount"`
	}
	decodeStatus(t, ops.get("/api/v1/admin/authorities"), 200, &list)
	bySlug := map[string]struct {
		status string
		count  int32
	}{}
	for _, it := range list {
		bySlug[it.SuggestedSlug] = struct {
			status string
			count  int32
		}{it.ResearchStatus, it.NeedsReviewCount}
	}
	if bySlug["wellfleet-ma"].status != "needs_review" || bySlug["wellfleet-ma"].count != 5 {
		t.Fatalf("wellfleet status = %+v, want needs_review/5 (4 facts + 1 proposed field)", bySlug["wellfleet-ma"])
	}
	if bySlug["worcester-ma"].status != "queued" {
		t.Fatalf("worcester status = %+v, want queued", bySlug["worcester-ma"])
	}
	if bySlug["provincetown-ma"].status != "not_researched" {
		t.Fatalf("ptown status = %+v, want not_researched", bySlug["provincetown-ma"])
	}

	var filteredList []map[string]any
	decodeStatus(t, ops.get("/api/v1/admin/authorities?researchStatus=needs_review"), 200, &filteredList)
	if len(filteredList) != 1 || filteredList[0]["suggestedSlug"] != "wellfleet-ma" {
		t.Fatalf("filtered needs_review = %+v", filteredList)
	}
	var badRefusal refusalBody
	decodeStatus(t, ops.get("/api/v1/admin/authorities?researchStatus=bogus"), 400, &badRefusal)
	if badRefusal.Field != "researchStatus" {
		t.Fatalf("bad researchStatus field = %q", badRefusal.Field)
	}

	// 4. GET /admin/authorities/wellfleet-ma/research workspace.
	var ws struct {
		Authority struct {
			Slug             string `json:"slug"`
			Active           bool   `json:"active"`
			Coastal          bool   `json:"coastal"`
			ResearchStatus   string `json:"researchStatus"`
			NeedsReviewCount int32  `json:"needsReviewCount"`
		} `json:"authority"`
		ApprovedFacts []struct {
			ID       string `json:"id"`
			FieldKey string `json:"fieldKey"`
			GroupKey string `json:"groupKey"`
		} `json:"approvedFacts"`
		ProposedFacts []struct {
			ID         string `json:"id"`
			FieldKey   string `json:"fieldKey"`
			FieldState string `json:"fieldState"`
			SourceKind string `json:"sourceKind"`
		} `json:"proposedFacts"`
		ProposedFields []struct {
			Key   string `json:"key"`
			State string `json:"state"`
		} `json:"proposedFields"`
	}
	decodeStatus(t, ops.get("/api/v1/admin/authorities/wellfleet-ma/research"), 200, &ws)
	if ws.Authority.Slug != "wellfleet-ma" || ws.Authority.Active || !ws.Authority.Coastal || len(ws.ProposedFacts) != 4 || len(ws.ProposedFields) != 1 {
		t.Fatalf("wellfleet workspace = %+v", ws)
	}

	// Find proposed fact IDs by fieldKey.
	factIDByKey := map[string]string{}
	for _, f := range ws.ProposedFacts {
		factIDByKey[f.FieldKey] = f.ID
	}

	// 5. Approving fact on unapproved field returns 400 ErrorResponse { field: "fieldKey" }.
	decodeStatus(t, ops.post("/api/v1/admin/authorities/wellfleet-ma/research/facts/"+factIDByKey["moorings.dinghy_permit"]+"/decision", obj("decision", "approve")), 400, &badRefusal)
	if badRefusal.Field != "fieldKey" {
		t.Fatalf("unapproved field refusal = %+v", badRefusal)
	}

	// Approve proposed field, then edit_and_approve the fact.
	decodeStatus(t, ops.post("/api/v1/admin/authorities/wellfleet-ma/research/fields/moorings.dinghy_permit/decision", obj("decision", "approve")), 200, &struct{}{})
	var approvedDinghy struct {
		ID               string `json:"id"`
		EditedByReviewer bool   `json:"editedByReviewer"`
		State            string `json:"state"`
	}
	decodeStatus(t, ops.post("/api/v1/admin/authorities/wellfleet-ma/research/facts/"+factIDByKey["moorings.dinghy_permit"]+"/decision", obj(
		"decision", "edit_and_approve",
		"value", false,
	)), 200, &approvedDinghy)
	if approvedDinghy.State != "approved" || !approvedDinghy.EditedByReviewer {
		t.Fatalf("edit_and_approve result = %+v", approvedDinghy)
	}

	// 6. Bulk approve approves eligible official facts (office.phone, office.hours) and leaves vendor_portal (transient.booking_link).
	var bulkRes struct {
		ApprovedCount int32 `json:"approvedCount"`
	}
	decodeStatus(t, ops.post("/api/v1/admin/authorities/wellfleet-ma/research/facts/bulk-approve", obj("minConfidence", 0.9)), 200, &bulkRes)
	if bulkRes.ApprovedCount != 2 {
		t.Fatalf("bulkRes.ApprovedCount = %d, want 2", bulkRes.ApprovedCount)
	}

	// 7. Manual add + personal-data refusal + edit approved in place + reorder + unpublish.
	decodeStatus(t, ops.post("/api/v1/admin/authorities/wellfleet-ma/research/facts", obj(
		"fieldKey", "office.email",
		"value", "bob@gmail.com",
		"sourceUrl", "https://www.wellfleet-ma.gov/harbor",
	)), 400, &badRefusal)
	if badRefusal.Field != "value" {
		t.Fatalf("personal email refusal = %+v", badRefusal)
	}
	decodeStatus(t, ops.post("/api/v1/admin/authorities/wellfleet-ma/research/facts", obj(
		"fieldKey", "office.hours",
		"value", "9am-5pm",
		"sourceUrl", "ftp://wellfleet-ma.gov/harbor",
	)), 400, &badRefusal)
	if badRefusal.Field != "sourceUrl" {
		t.Fatalf("bad sourceUrl refusal = %+v", badRefusal)
	}

	var addedMooring struct {
		ID    string          `json:"id"`
		Value json.RawMessage `json:"value"`
	}
	decodeStatus(t, ops.post("/api/v1/admin/authorities/wellfleet-ma/research/facts", obj(
		"fieldKey", "moorings.how_to_get",
		"value", "Submit application to harbormaster@wellfleet-ma.gov",
		"sourceUrl", "https://www.wellfleet-ma.gov/harbor",
	)), 201, &addedMooring)

	// Edit approved fact in place (and check personal-data refusal on edit).
	decodeStatus(t, ops.patch("/api/v1/admin/authorities/wellfleet-ma/research/facts/"+addedMooring.ID, obj(
		"value", "Call Capt. Bob",
	)), 400, &badRefusal)
	if badRefusal.Field != "value" {
		t.Fatalf("edit personal data refusal = %+v", badRefusal)
	}
	var editedMooring struct {
		ID               string          `json:"id"`
		Value            json.RawMessage `json:"value"`
		EditedByReviewer bool            `json:"editedByReviewer"`
	}
	decodeStatus(t, ops.patch("/api/v1/admin/authorities/wellfleet-ma/research/facts/"+addedMooring.ID, obj(
		"value", "Apply at Town Hall",
	)), 200, &editedMooring)
	if string(editedMooring.Value) != `"Apply at Town Hall"` || !editedMooring.EditedByReviewer {
		t.Fatalf("editedMooring = %+v", editedMooring)
	}

	// Reorder moorings facts.
	var reordered []struct {
		ID           string `json:"id"`
		DisplayOrder int32  `json:"displayOrder"`
	}
	decodeStatus(t, ops.put("/api/v1/admin/authorities/wellfleet-ma/research/facts/order", obj(
		"groupKey", "moorings",
		"factIds", []string{addedMooring.ID, approvedDinghy.ID},
	)), 200, &reordered)
	if len(reordered) != 2 || reordered[0].ID != addedMooring.ID || reordered[1].ID != approvedDinghy.ID {
		t.Fatalf("reordered = %+v", reordered)
	}

	// Unpublish approved fact (office.hours) without republishing older superseded fact.
	decodeStatus(t, ops.post("/api/v1/admin/authorities/wellfleet-ma/research/facts/"+factIDByKey["office.hours"]+"/decision", obj(
		"decision", "reject",
	)), 200, &struct{}{})

	// Non-customer actions must NOT write authority.* activity_feed rows.
	var feedCount int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE tenant_id = $1 AND kind LIKE 'authority.%'`, e.tenantID).Scan(&feedCount); err != nil || feedCount != 0 {
		t.Fatalf("non-customer mutations unexpectedly wrote activity_feed: %d (%v)", feedCount, err)
	}

	// 8. Settings GET/PUT + auto-approve on new submission.
	decodeStatus(t, ops.put("/api/v1/admin/research/settings", obj("autoApproveEnabled", true, "autoApproveThreshold", 0.85)), 200, &struct{}{})
	var subResp researchSubmissionResp
	decodeStatus(t, agent.post("/api/v1/research/authorities/wellfleet-ma/submissions", obj(
		"proposedFacts", []any{
			obj("fieldKey", "office.vhf_channels", "value", "Ch 9, 16", "sourceUrl", "https://www.wellfleet-ma.gov/harbor", "confidence", 0.90),
			obj("fieldKey", "office.address", "value", "255 Commercial St", "sourceUrl", "https://www.wellfleet-ma.gov/harbor", "confidence", 0.60),
		},
	)), 201, &subResp)
	if subResp.ProposedFacts[0].State != "approved" || subResp.ProposedFacts[1].State != "proposed" {
		t.Fatalf("auto-approve submission states = %+v", subResp.ProposedFacts)
	}

	// Same-slot auto-approve supersede returns valid OpenAPI state "superseded" on earlier fact.
	var subDup researchSubmissionResp
	decodeStatus(t, agent.post("/api/v1/research/authorities/wellfleet-ma/submissions", obj(
		"proposedFacts", []any{
			obj("fieldKey", "office.vhf_channels", "value", "Ch 9", "sourceUrl", "https://www.wellfleet-ma.gov/harbor", "confidence", 0.88),
			obj("fieldKey", "office.vhf_channels", "value", "Ch 9, 16", "sourceUrl", "https://www.wellfleet-ma.gov/harbor", "confidence", 0.91),
		},
	)), 201, &subDup)
	if subDup.ProposedFacts[0].State != string(api.ResearchCreatedFactStateSuperseded) || !api.ResearchCreatedFactState(subDup.ProposedFacts[0].State).Valid() {
		t.Fatalf("in-batch superseded state = %q (valid=%v), want superseded", subDup.ProposedFacts[0].State, api.ResearchCreatedFactState(subDup.ProposedFacts[0].State).Valid())
	}
	if subDup.ProposedFacts[1].State != string(api.ResearchCreatedFactStateApproved) || !api.ResearchCreatedFactState(subDup.ProposedFacts[1].State).Valid() {
		t.Fatalf("in-batch surviving state = %q, want approved", subDup.ProposedFacts[1].State)
	}

	// 9. Active customer Authority mutations write BOTH platform_audit_log AND activity_feed.
	var ptownFact struct {
		ID string `json:"id"`
	}
	decodeStatus(t, ops.post("/api/v1/admin/authorities/ptown/research/facts", obj(
		"fieldKey", "office.vhf_channels",
		"value", "Ch 12, 16",
		"sourceUrl", "https://www.provincetown-ma.gov/harbor",
	)), 201, &ptownFact)

	var ptownFeedCount, ptownAuditCount int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE tenant_id = $1 AND kind = 'authority.fact_approved'`, e.tenantID).Scan(&ptownFeedCount); err != nil || ptownFeedCount != 1 {
		t.Fatalf("ptownFeedCount = %d (%v), want 1", ptownFeedCount, err)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM platform_audit_log WHERE tenant_id = $1 AND action = 'authority_fact.add'`, e.tenantID).Scan(&ptownAuditCount); err != nil || ptownAuditCount != 1 {
		t.Fatalf("ptownAuditCount = %d (%v), want 1", ptownAuditCount, err)
	}

	// 10. OptionalNullableString clearing for linkedFromUrl (both PATCH approved fact & edit_and_approve) + error branches + GET settings.
	var settingsResp struct {
		AutoApproveEnabled   bool    `json:"autoApproveEnabled"`
		AutoApproveThreshold float64 `json:"autoApproveThreshold"`
		UpdatedByEmail       *string `json:"updatedByEmail"`
	}
	decodeStatus(t, ops.get("/api/v1/admin/research/settings"), 200, &settingsResp)
	if !settingsResp.AutoApproveEnabled || settingsResp.UpdatedByEmail == nil || *settingsResp.UpdatedByEmail != "ops@harbor.app" {
		t.Fatalf("GET research settings = %+v", settingsResp)
	}
	decodeStatus(t, ops.put("/api/v1/admin/research/settings", obj("autoApproveEnabled", false, "autoApproveThreshold", 1.5)), 400, &badRefusal)
	if badRefusal.Field != "autoApproveThreshold" {
		t.Fatalf("bad settings field = %q", badRefusal.Field)
	}
	// Reset autoApproveEnabled = false for conflicting bulk-approve / linkedFromUrl test.
	decodeStatus(t, ops.put("/api/v1/admin/research/settings", obj("autoApproveEnabled", false, "autoApproveThreshold", 0.9)), 200, &struct{}{})

	// Manual add with linkedFromUrl -> PATCH omitting linkedFromUrl preserves it -> PATCH with linkedFromUrl: null clears it.
	var officialWithLinked struct {
		ID            string  `json:"id"`
		LinkedFromUrl *string `json:"linkedFromUrl"`
	}
	decodeStatus(t, ops.post("/api/v1/admin/authorities/wellfleet-ma/research/facts", obj(
		"fieldKey", "office.hours",
		"value", "7am-3pm",
		"sourceUrl", "https://www.wellfleet-ma.gov/fees.pdf",
		"sourceKind", "official",
		"linkedFromUrl", "https://www.wellfleet-ma.gov/harbor",
		"qualifiers", obj("residency", "resident"),
		"quote", "7am to 3pm",
	)), 201, &officialWithLinked)
	if officialWithLinked.LinkedFromUrl == nil || *officialWithLinked.LinkedFromUrl != "https://www.wellfleet-ma.gov/harbor" {
		t.Fatalf("created linkedFromUrl = %v", officialWithLinked.LinkedFromUrl)
	}

	var preserved struct {
		LinkedFromUrl *string `json:"linkedFromUrl"`
	}
	decodeStatus(t, ops.patch("/api/v1/admin/authorities/wellfleet-ma/research/facts/"+officialWithLinked.ID, obj(
		"quote", "Updated quote",
	)), 200, &preserved)
	if preserved.LinkedFromUrl == nil || *preserved.LinkedFromUrl != "https://www.wellfleet-ma.gov/harbor" {
		t.Fatalf("PATCH omitting linkedFromUrl must preserve it, got %v", preserved.LinkedFromUrl)
	}

	var cleared struct {
		LinkedFromUrl *string `json:"linkedFromUrl"`
	}
	decodeStatus(t, ops.patch("/api/v1/admin/authorities/wellfleet-ma/research/facts/"+officialWithLinked.ID, map[string]any{
		"linkedFromUrl": nil,
	}), 200, &cleared)
	if cleared.LinkedFromUrl != nil {
		t.Fatalf("PATCH with linkedFromUrl: null must clear it, got %v", *cleared.LinkedFromUrl)
	}

	// Submit two conflicting proposed facts on office.email + a proposed fact with linkedFromUrl -> test bulk-approve slot dedup + edit_and_approve clearing linkedFromUrl with null.
	var subConflict researchSubmissionResp
	decodeStatus(t, agent.post("/api/v1/research/authorities/wellfleet-ma/submissions", obj(
		"proposedFields", []any{
			obj("key", "office.after_hours", "label", "After hours", "groupKey", "office", "valueType", "text", "isPublic", true),
		},
		"proposedFacts", []any{
			obj("fieldKey", "office.email", "value", "harbormaster@wellfleet-ma.gov", "sourceUrl", "https://www.wellfleet-ma.gov/harbor", "confidence", 0.91),
			obj("fieldKey", "office.email", "value", "harbor@wellfleet-ma.gov", "sourceUrl", "https://www.wellfleet-ma.gov/harbor", "confidence", 0.96),
			obj("fieldKey", "links.regulations", "value", "https://www.wellfleet-ma.gov/fees", "sourceUrl", "https://www.wellfleet-ma.gov/fees", "linkedFromUrl", "https://www.wellfleet-ma.gov/harbor", "confidence", 0.80),
		},
	)), 201, &subConflict)

	// DecideField reject + 404 + 409 coverage.
	decodeStatus(t, ops.post("/api/v1/admin/authorities/wellfleet-ma/research/fields/office.after_hours/decision", obj("decision", "reject", "rejectionReason", "Not needed")), 200, &struct{}{})
	if r := ops.post("/api/v1/admin/authorities/wellfleet-ma/research/fields/no.such.field/decision", obj("decision", "approve")); r.StatusCode != 404 {
		t.Fatalf("unknown field decision: %d, want 404", r.StatusCode)
	}
	if r := ops.post("/api/v1/admin/authorities/wellfleet-ma/research/fields/office.after_hours/decision", obj("decision", "approve")); r.StatusCode != 409 {
		t.Fatalf("already-reviewed field decision: %d, want 409", r.StatusCode)
	}

	// edit_and_approve with linkedFromUrl: null clears linked_from_url.
	var editApprovedCleared struct {
		LinkedFromUrl *string `json:"linkedFromUrl"`
	}
	decodeStatus(t, ops.post("/api/v1/admin/authorities/wellfleet-ma/research/facts/"+subConflict.ProposedFacts[2].ID+"/decision", map[string]any{
		"decision":      "edit_and_approve",
		"linkedFromUrl": nil,
	}), 200, &editApprovedCleared)
	if editApprovedCleared.LinkedFromUrl != nil {
		t.Fatalf("edit_and_approve with linkedFromUrl: null must clear it, got %v", *editApprovedCleared.LinkedFromUrl)
	}

	// Bulk approve with empty body uses settings threshold (0.90) and approves ONLY winner on office.email.
	var bulkConflict struct {
		ApprovedCount   int32    `json:"approvedCount"`
		ApprovedFactIds []string `json:"approvedFactIds"`
	}
	decodeStatus(t, ops.post("/api/v1/admin/authorities/wellfleet-ma/research/facts/bulk-approve", nil), 200, &bulkConflict)
	if bulkConflict.ApprovedCount != 1 || len(bulkConflict.ApprovedFactIds) != 1 || bulkConflict.ApprovedFactIds[0] != subConflict.ProposedFacts[1].ID {
		t.Fatalf("bulkConflict = %+v, want winner [%s]", bulkConflict, subConflict.ProposedFacts[1].ID)
	}

	// Auth / 404 / 400 error branches across remaining endpoints.
	if r := anon.post("/api/v1/admin/authorities/wellfleet-ma/research/facts", obj("fieldKey", "office.hours", "value", "9-5", "sourceUrl", "https://example.gov")); r.StatusCode != 401 {
		t.Fatalf("anon add fact: %d", r.StatusCode)
	}
	if r := anon.patch("/api/v1/admin/authorities/wellfleet-ma/research/facts/"+officialWithLinked.ID, obj("quote", "x")); r.StatusCode != 401 {
		t.Fatalf("anon patch fact: %d", r.StatusCode)
	}
	if r := anon.put("/api/v1/admin/authorities/wellfleet-ma/research/facts/order", obj("groupKey", "office", "factIds", []string{officialWithLinked.ID})); r.StatusCode != 401 {
		t.Fatalf("anon order: %d", r.StatusCode)
	}
	if r := anon.post("/api/v1/admin/authorities/wellfleet-ma/research/facts/bulk-approve", nil); r.StatusCode != 401 {
		t.Fatalf("anon bulk: %d", r.StatusCode)
	}
	if r := anon.post("/api/v1/admin/authorities/wellfleet-ma/research/fields/office.hours/decision", obj("decision", "approve")); r.StatusCode != 401 {
		t.Fatalf("anon field decision: %d", r.StatusCode)
	}
	if r := ops.post("/api/v1/admin/authorities/no-such-slug/research/facts", obj("fieldKey", "office.hours", "value", "9-5", "sourceUrl", "https://www.wellfleet-ma.gov/harbor")); r.StatusCode != 404 {
		t.Fatalf("unknown slug add fact: %d", r.StatusCode)
	}
	if r := ops.patch("/api/v1/admin/authorities/wellfleet-ma/research/facts/00000000-0000-0000-0000-000000000000", obj("quote", "x")); r.StatusCode != 404 {
		t.Fatalf("unknown fact patch: %d", r.StatusCode)
	}
	if r := ops.post("/api/v1/admin/authorities/wellfleet-ma/research/facts/00000000-0000-0000-0000-000000000000/decision", obj("decision", "approve")); r.StatusCode != 404 {
		t.Fatalf("unknown fact decision: %d", r.StatusCode)
	}
	if r := ops.put("/api/v1/admin/authorities/wellfleet-ma/research/facts/order", obj("groupKey", "office", "factIds", []string{})); r.StatusCode != 400 {
		t.Fatalf("empty reorder: %d", r.StatusCode)
	}

	// 11. Fetch GET /research for customer town (ptown) and non-customer with ReplacesFact + audit log + source_changed state,
	// plus bad qualifiers/value/conflict branches to exercise full handler mapping.
	decodeStatus(t, ops.post("/api/v1/admin/authorities/wellfleet-ma/research/facts/"+subConflict.ProposedFacts[0].ID+"/decision", obj(
		"decision", "reject",
	)), 200, &struct{}{})
	if r := ops.post("/api/v1/admin/authorities/wellfleet-ma/research/facts/"+subConflict.ProposedFacts[0].ID+"/decision", obj(
		"decision", "approve",
	)); r.StatusCode != 409 {
		t.Fatalf("approve already-rejected fact: %d, want 409", r.StatusCode)
	}
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO authority_research_state (town_geoid, source_changed_at, source_change_reason, updated_at)
		VALUES ('2500174385', now(), 'Harbor page edited', now())
		ON CONFLICT (town_geoid) DO UPDATE SET source_changed_at = now(), source_change_reason = EXCLUDED.source_change_reason`); err != nil {
		t.Fatal(err)
	}
	// Propose a replacement fact on Wellfleet office.hours (residency=resident) so ws.ProposedFacts[0].ReplacesFact != nil.
	decodeStatus(t, agent.post("/api/v1/research/authorities/wellfleet-ma/submissions", obj(
		"proposedFacts", []any{
			obj("fieldKey", "office.hours", "value", "8am-6pm", "qualifiers", obj("residency", "resident"), "sourceUrl", "https://www.wellfleet-ma.gov/harbor", "confidence", 0.70),
		},
	)), 201, &struct{}{})
	var wellfleetAfter struct {
		ProposedFacts []struct {
			ID           string `json:"id"`
			FieldKey     string `json:"fieldKey"`
			ReplacesFact *struct {
				ID string `json:"id"`
			} `json:"replacesFact"`
		} `json:"proposedFacts"`
		AuditLog []struct {
			Action string `json:"action"`
		} `json:"auditLog"`
	}
	decodeStatus(t, ops.get("/api/v1/admin/authorities/wellfleet-ma/research"), 200, &wellfleetAfter)
	hasReplaces := false
	transientFactID := ""
	for _, pf := range wellfleetAfter.ProposedFacts {
		if pf.ReplacesFact != nil {
			hasReplaces = true
		}
		if pf.FieldKey == "transient.booking_link" {
			transientFactID = pf.ID
		}
	}
	if !hasReplaces || len(wellfleetAfter.AuditLog) == 0 || transientFactID == "" {
		t.Fatalf("wellfleetAfter missing ReplacesFact, AuditLog, or transientFactID: %+v", wellfleetAfter)
	}
	var ptownWS struct {
		Authority struct {
			Active bool `json:"active"`
		} `json:"authority"`
		Municipality *struct {
			Slug string `json:"slug"`
		} `json:"municipality"`
	}
	decodeStatus(t, ops.get("/api/v1/admin/authorities/ptown/research"), 200, &ptownWS)
	if !ptownWS.Authority.Active || ptownWS.Municipality == nil || ptownWS.Municipality.Slug != "ptown" {
		t.Fatalf("ptownWS = %+v", ptownWS)
	}
	// Bad PATCH / POST / PUT error branches.
	if r := ops.patch("/api/v1/admin/authorities/no-such-slug/research/facts/"+ptownFact.ID, obj("quote", "x")); r.StatusCode != 404 {
		t.Fatalf("patch unknown slug: %d", r.StatusCode)
	}
	if r := ops.patch("/api/v1/admin/authorities/wellfleet-ma/research/facts/"+ptownFact.ID, obj("quote", "x")); r.StatusCode != 404 {
		t.Fatalf("patch cross-town fact: %d", r.StatusCode)
	}
	if r := ops.put("/api/v1/admin/authorities/no-such-slug/research/facts/order", obj("groupKey", "office", "factIds", []string{ptownFact.ID})); r.StatusCode != 404 {
		t.Fatalf("order unknown slug: %d", r.StatusCode)
	}
	if r := ops.post("/api/v1/admin/authorities/no-such-slug/research/facts/bulk-approve", nil); r.StatusCode != 404 {
		t.Fatalf("bulk unknown slug: %d", r.StatusCode)
	}
	if r := ops.post("/api/v1/admin/authorities/wellfleet-ma/research/facts/bulk-approve", obj("minConfidence", 2.0)); r.StatusCode != 400 {
		t.Fatalf("bulk bad confidence: %d", r.StatusCode)
	}
	if r := ops.post("/api/v1/admin/authorities/no-such-slug/research/fields/office.hours/decision", obj("decision", "approve")); r.StatusCode != 404 {
		t.Fatalf("field decision unknown slug: %d", r.StatusCode)
	}
	// Invalid linkedFromUrl JSON type returns 400.
	if r := ops.patch("/api/v1/admin/authorities/wellfleet-ma/research/facts/"+officialWithLinked.ID, obj("linkedFromUrl", 123)); r.StatusCode != 400 {
		t.Fatalf("non-string linkedFromUrl: %d, want 400", r.StatusCode)
	}
	// PATCH setting linkedFromUrl string + qualifiers + sourceKind + value exercises OptionalNullableString string unmarshal & handler branches.
	var patWithAll struct {
		LinkedFromUrl *string `json:"linkedFromUrl"`
	}
	decodeStatus(t, ops.patch("/api/v1/admin/authorities/wellfleet-ma/research/facts/"+officialWithLinked.ID, obj(
		"value", "7am-4pm",
		"qualifiers", obj("residency", "resident"),
		"sourceUrl", "https://www.wellfleet-ma.gov/harbor",
		"sourceKind", "official",
		"linkedFromUrl", "https://www.wellfleet-ma.gov/docs",
	)), 200, &patWithAll)
	if patWithAll.LinkedFromUrl == nil || *patWithAll.LinkedFromUrl != "https://www.wellfleet-ma.gov/docs" {
		t.Fatalf("PATCH string linkedFromUrl = %v", patWithAll.LinkedFromUrl)
	}
	// DecideAuthorityResearchFact with qualifiers + sourceKind + linkedFromUrl string + quote.
	decodeStatus(t, ops.post("/api/v1/admin/authorities/wellfleet-ma/research/facts/"+transientFactID+"/decision", obj(
		"decision", "edit_and_approve",
		"value", "https://dockwa.com/wellfleet-new",
		"qualifiers", obj("use", "recreational"),
		"sourceUrl", "https://dockwa.com/wellfleet-new",
		"sourceKind", "vendor_portal",
		"linkedFromUrl", "https://www.wellfleet-ma.gov/harbor",
		"quote", "Book transient moorings online.",
	)), 200, &struct{}{})
	// Conflict / 400 / 409 paths for unlinked tenant or bad bodies.
	if r := ops.post("/api/v1/admin/authorities/wellfleet-ma/research/facts", nil); r.StatusCode != 400 {
		t.Fatalf("empty add body: %d", r.StatusCode)
	}
	if r := ops.patch("/api/v1/admin/authorities/wellfleet-ma/research/facts/"+officialWithLinked.ID, nil); r.StatusCode != 400 {
		t.Fatalf("empty patch body: %d", r.StatusCode)
	}
	if r := ops.put("/api/v1/admin/authorities/wellfleet-ma/research/facts/order", nil); r.StatusCode != 400 {
		t.Fatalf("empty order body: %d", r.StatusCode)
	}
	if r := ops.post("/api/v1/admin/authorities/wellfleet-ma/research/facts/"+officialWithLinked.ID+"/decision", nil); r.StatusCode != 400 {
		t.Fatalf("empty decision body: %d", r.StatusCode)
	}
	if r := ops.post("/api/v1/admin/authorities/wellfleet-ma/research/fields/office.hours/decision", nil); r.StatusCode != 400 {
		t.Fatalf("empty field decision body: %d", r.StatusCode)
	}
	if r := ops.put("/api/v1/admin/research/settings", nil); r.StatusCode != 400 {
		t.Fatalf("empty settings body: %d", r.StatusCode)
	}
}
