package api_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// TestSelectedDirectoryMessagingE2E exercises #179 end-to-end over HTTP and PostGIS:
// - Auth/permission gates (401 anonymous, 403 missing messages.send, 403 messaging disabled,
//   Superuser Option A 200/202 with zero users rows).
// - Validation refusals (unknown recordKind, empty selectedIds, nil UUID, mutual exclusion
//   with everyone/filters/userIds, zero-deliverable channels for unclaimed email-only).
// - Preview + Send across directories with deduplication, exclusions, unclaimed email-only
//   handling (no account link button; inbox/bell stays empty after later claiming),
//   stale expectedFingerprint -> 409 Conflict with zero broadcast rows, >25 full send, and
//   cross-tenant zero-leak parity.
func TestSelectedDirectoryMessagingE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	const ptown = "ptown"

	// ---- 1. Anonymous & permission gates ----
	anon := e.client(t, ptown)
	anon.ensureCSRF()
	if c := anon.post("/api/v1/admin/messages/preview", obj("audience", obj("recordKind", "people", "selectedIds", []string{uuid.NewString()}))).StatusCode; c != 401 {
		t.Fatalf("anon preview: want 401, got %d", c)
	}
	if c := anon.post("/api/v1/admin/messages", obj(
		"subject", "Hi", "body", "Test", "channels", []string{"email"},
		"audience", obj("recordKind", "people", "selectedIds", []string{uuid.NewString()}),
	)).StatusCode; c != 401 {
		t.Fatalf("anon send: want 401, got %d", c)
	}

	// Direct server call checks defensive handler-level 401/403 (even outside chi middleware).
	resp401, err := e.srv.PreviewMessageAudience(ctx, api.PreviewMessageAudienceRequestObject{})
	if err != nil {
		t.Fatalf("direct anon preview err: %v", err)
	}
	if _, ok := resp401.(api.PreviewMessageAudience401Response); !ok {
		t.Fatalf("direct anon preview: want 401 response, got %T", resp401)
	}
	otherTownCtx := tenancy.WithTenant(auth.WithIdentity(ctx, &auth.Identity{
		IdentityID:  uuid.New(),
		TenantID:    uuid.New(), // different tenant!
		Role:        auth.RoleAdmin,
		Permissions: []string{auth.PermissionSendMessages},
	}), &tenancy.Tenant{ID: e.tenantID, Slug: ptown, Name: "Provincetown"})
	resp403, err := e.srv.PreviewMessageAudience(otherTownCtx, api.PreviewMessageAudienceRequestObject{})
	if err != nil {
		t.Fatalf("cross-tenant admin preview err: %v", err)
	}
	if _, ok := resp403.(api.PreviewMessageAudience403JSONResponse); !ok {
		t.Fatalf("cross-tenant admin preview: want 403 response, got %T", resp403)
	}

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	// Without messages.send -> 403.
	if c := admin.post("/api/v1/admin/messages/preview", obj("audience", obj("recordKind", "people", "selectedIds", []string{uuid.NewString()}))).StatusCode; c != 403 {
		t.Fatalf("admin without messages.send: want 403, got %d", c)
	}
	// Grant messages.send to admin.
	if _, err := e.superPool.Exec(ctx, `UPDATE users SET permissions = '{messages.send}' WHERE id = $1`, e.ownerID); err != nil {
		t.Fatal(err)
	}

	// ---- 2. Seed people (claimed, unclaimed email-only, unclaimed phone-only, deactivated) + Town B ----
	claimedClient := e.client(t, ptown)
	claimedClient.ensureCSRF()
	if r := claimedClient.post("/api/v1/auth/register", obj("email", "claimed-sel@ptown.test", "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("register claimed: %d", r.StatusCode)
	}
	completeProfile(t, claimedClient)
	e.giveRecord(t, "claimed-sel@ptown.test")
	var claimedUserID string
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM users WHERE tenant_id=$1 AND email='claimed-sel@ptown.test'`, e.tenantID).Scan(&claimedUserID); err != nil {
		t.Fatal(err)
	}

	// Resident cannot call preview or send -> 403.
	if c := claimedClient.post("/api/v1/admin/messages/preview", obj("audience", obj("recordKind", "people", "selectedIds", []string{claimedUserID}))).StatusCode; c != 403 {
		t.Fatalf("resident preview: want 403, got %d", c)
	}

	// Unclaimed email-only contact created by admin (no password).
	var unclaimedMade struct {
		Person struct {
			ID string `json:"id"`
		} `json:"person"`
	}
	decodeStatus(t, admin.post("/api/v1/admin/people", obj("displayName", "Unclaimed Email", "email", "unclaimed-sel@ptown.test", "phone", "508-555-0191")), 200, &unclaimedMade)
	unclaimedUserID := unclaimedMade.Person.ID
	if unclaimedUserID == "" {
		t.Fatal("missing unclaimed person.id")
	}

	// Unclaimed phone-only contact (no email -> missingContact).
	var phoneOnlyMade struct {
		Person struct {
			ID string `json:"id"`
		} `json:"person"`
	}
	decodeStatus(t, admin.post("/api/v1/admin/people", obj("displayName", "Phone Only", "phone", "508-555-0192")), 200, &phoneOnlyMade)
	phoneOnlyUserID := phoneOnlyMade.Person.ID
	if phoneOnlyUserID == "" {
		t.Fatal("missing phoneOnly person.id")
	}

	// Deactivated user -> blocked.
	var blockedMade struct {
		Person struct {
			ID string `json:"id"`
		} `json:"person"`
	}
	decodeStatus(t, admin.post("/api/v1/admin/people", obj("displayName", "Blocked Person", "email", "blocked-sel@ptown.test")), 200, &blockedMade)
	blockedUserID := blockedMade.Person.ID
	if blockedUserID == "" {
		t.Fatal("missing blocked person.id")
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE users SET status = 'deactivated' WHERE id = $1`, blockedUserID); err != nil {
		t.Fatal(err)
	}

	// Second town (Town B) with a foreign person + foreign vessel + foreign mooring field.
	var townBID, foreignUserID, foreignVesselID, foreignAreaID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('wellfleet-sel', 'Wellfleet') RETURNING id`).Scan(&townBID); err != nil {
		t.Fatal(err)
	}
	var foreignIdentID, foreignVTID uuid.UUID
	if err := e.superPool.QueryRow(ctx,
		`WITH i AS (INSERT INTO identities (password_hash, display_name, status) VALUES ('$argon2id$x', 'Secret TownB Person', 'active') RETURNING id),
		 e AS (INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'secret-b@wellfleet.test', true, now() FROM i)
		 SELECT id FROM i`,
	).Scan(&foreignIdentID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, email, role, status) VALUES ($1, $2, 'secret-b@wellfleet.test', 'user', 'active') RETURNING id`, townBID, foreignIdentID).Scan(&foreignUserID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `INSERT INTO vessel_types (tenant_id, name, slug) VALUES ($1, 'Sloop', 'sloop') RETURNING id`, townBID).Scan(&foreignVTID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `INSERT INTO vessels (origin_tenant_id, identity_id, vessel_type_id, name, length_ft) VALUES ($1, $2, $3, 'Secret Boat', 25) RETURNING id`, townBID, foreignIdentID, foreignVTID).Scan(&foreignVesselID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `INSERT INTO tenant_vessel_registrations (tenant_id, vessel_id) VALUES ($1, $2)`, townBID, foreignVesselID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx,
		`INSERT INTO mooring_fields (tenant_id, name, geom) VALUES ($1, 'Secret Field',
		   ST_SetSRID(ST_GeomFromText('POLYGON((-70.05 41.90, -70.04 41.90, -70.04 41.91, -70.05 41.91, -70.05 41.90))'), 4326)) RETURNING id`,
		townBID,
	).Scan(&foreignAreaID); err != nil {
		t.Fatal(err)
	}

	// ---- 3. Validation refusals (400) ----
	type errBody struct {
		Message string `json:"message"`
		Field   string `json:"field"`
	}
	expect400 := func(name string, payload any, wantField string) {
		t.Helper()
		r := admin.post("/api/v1/admin/messages/preview", payload)
		var eb errBody
		decodeStatus(t, r, 400, &eb)
		if eb.Field != wantField {
			t.Fatalf("%s: field=%q, want %q (msg=%q)", name, eb.Field, wantField, eb.Message)
		}
	}
	expect400("unknown recordKind", obj("audience", obj("recordKind", "bogus", "selectedIds", []string{claimedUserID})), "recordKind")
	expect400("empty selectedIds", obj("audience", obj("recordKind", "people", "selectedIds", []string{})), "selectedIds")
	expect400("nil uuid", obj("audience", obj("recordKind", "people", "selectedIds", []string{uuid.Nil.String()})), "selectedIds")
	expect400("mix with everyone", obj("audience", obj("recordKind", "people", "selectedIds", []string{claimedUserID}, "everyone", true)), "audience")
	expect400("mix with userIds", obj("audience", obj("recordKind", "people", "selectedIds", []string{claimedUserID}, "userIds", []string{claimedUserID})), "audience")

	// ---- 4. Preview + cross-tenant zero-leak parity ----
	type previewResp struct {
		Count               int    `json:"count"`
		WithPhone           int    `json:"withPhone"`
		WithEmail           *int   `json:"withEmail"`
		WithInApp           *int   `json:"withInApp"`
		EmailOnlyCount      *int   `json:"emailOnlyCount"`
		SelectedCount       *int   `json:"selectedCount"`
		ResolvedFingerprint *string `json:"resolvedFingerprint"`
		Summary             string `json:"summary"`
		Exclusions          *struct {
			UnknownHolder  int `json:"unknownHolder"`
			Blocked        int `json:"blocked"`
			MissingContact int `json:"missingContact"`
			Unavailable    int `json:"unavailable"`
			Total          int `json:"total"`
		} `json:"exclusions"`
		Audience *struct {
			RecordKind  *string  `json:"recordKind"`
			SelectedIds []string `json:"selectedIds"`
		} `json:"audience"`
		Sample []struct {
			UserId    string `json:"userId"`
			Email     string `json:"email"`
			Name      string `json:"name"`
			HasPhone  bool   `json:"hasPhone"`
			EmailOnly *bool  `json:"emailOnly"`
			HasEmail  *bool  `json:"hasEmail"`
			CanInApp  *bool  `json:"canInApp"`
		} `json:"sample"`
	}

	var prev previewResp
	decodeStatus(t, admin.post("/api/v1/admin/messages/preview", obj("audience", obj(
		"recordKind", "people",
		"selectedIds", []string{claimedUserID, unclaimedUserID, phoneOnlyUserID, blockedUserID, foreignUserID.String(), claimedUserID},
	))), 200, &prev)
	if prev.Count != 2 || prev.WithEmail == nil || *prev.WithEmail != 2 || prev.WithInApp == nil || *prev.WithInApp != 1 ||
		prev.EmailOnlyCount == nil || *prev.EmailOnlyCount != 1 || prev.SelectedCount == nil || *prev.SelectedCount != 5 ||
		prev.Exclusions == nil || prev.Exclusions.Blocked != 1 || prev.Exclusions.MissingContact != 1 ||
		prev.Exclusions.Unavailable != 1 || prev.Exclusions.Total != 3 ||
		prev.ResolvedFingerprint == nil || *prev.ResolvedFingerprint == "" ||
		prev.Audience == nil || prev.Audience.RecordKind == nil || *prev.Audience.RecordKind != "people" || len(prev.Audience.SelectedIds) != 5 {
		t.Fatalf("unexpected people preview: %+v", prev)
	}
	// Verify foreign vessel and random UUID return identical unavailable parity with zero leak.
	for _, tc := range []struct {
		kind      string
		foreignID string
	}{
		{"people", foreignUserID.String()},
		{"vessels", foreignVesselID.String()},
		{"areas", foreignAreaID.String()},
	} {
		var pF, pR previewResp
		rF := admin.post("/api/v1/admin/messages/preview", obj("audience", obj("recordKind", tc.kind, "selectedIds", []string{tc.foreignID})))
		decodeStatus(t, rF, 200, &pF)
		rR := admin.post("/api/v1/admin/messages/preview", obj("audience", obj("recordKind", tc.kind, "selectedIds", []string{uuid.NewString()})))
		decodeStatus(t, rR, 200, &pR)
		if pF.Count != 0 || pR.Count != 0 || pF.Exclusions == nil || pR.Exclusions == nil || *pF.Exclusions != *pR.Exclusions || pF.Exclusions.Unavailable != 1 {
			t.Fatalf("%s cross-tenant parity failed: %+v vs %+v", tc.kind, pF.Exclusions, pR.Exclusions)
		}
	}

	// ---- 5. Unclaimed email-only refusal on in_app-only, delivery without button, empty inbox/bell after claim ----
	var chRefusal errBody
	decodeStatus(t, admin.post("/api/v1/admin/messages", obj(
		"subject", "In-app only", "body", "Should be refused",
		"channels", []string{"in_app"},
		"audience", obj("recordKind", "people", "selectedIds", []string{unclaimedUserID}),
	)), 400, &chRefusal)
	if chRefusal.Field != "channels" {
		t.Fatalf("in_app-only refusal field = %q, want channels", chRefusal.Field)
	}

	var sentMixed struct {
		ID             string `json:"id"`
		RecipientCount int    `json:"recipientCount"`
		Pending        int    `json:"pending"`
		Sent           int    `json:"sent"`
		Skipped        int    `json:"skipped"`
	}
	decodeStatus(t, admin.post("/api/v1/admin/messages", obj(
		"subject", "Harbor storm alert",
		"body", "Check your lines tonight.",
		"channels", []string{"email", "in_app"},
		"audience", obj("recordKind", "people", "selectedIds", []string{claimedUserID, unclaimedUserID}),
	)), 202, &sentMixed)
	// Claimed: email pending + in_app sent; Unclaimed: email pending + in_app skipped -> Pending=2, Sent=1, Skipped=1.
	if sentMixed.RecipientCount != 2 || sentMixed.Pending != 2 || sentMixed.Sent != 1 || sentMixed.Skipped != 1 {
		t.Fatalf("mixed send counts: %+v", sentMixed)
	}
	if n, err := e.messaging.DeliverPending(ctx, e.tenantID); err != nil || n != 2 {
		t.Fatalf("DeliverPending: n=%d err=%v", n, err)
	}
	claimedMails := e.mail.to("claimed-sel@ptown.test")
	if len(claimedMails) == 0 || !strings.Contains(claimedMails[len(claimedMails)-1].TextBody, "/account/messages/"+sentMixed.ID) {
		t.Fatalf("claimed recipient email should include account link button: %+v", claimedMails)
	}
	unclaimedMails := e.mail.to("unclaimed-sel@ptown.test")
	if len(unclaimedMails) == 0 || strings.Contains(unclaimedMails[len(unclaimedMails)-1].TextBody, "Read it in your account") ||
		strings.Contains(unclaimedMails[len(unclaimedMails)-1].HTMLBody, "/account/messages/") {
		t.Fatalf("unclaimed email-only recipient must NOT receive account link button: %+v", unclaimedMails)
	}

	// Now claim the unclaimed contact's account and log in: their inbox, unread count, bell, and /read must NOT see the skipped in_app row!
	claimHash, err := auth.Hash("claimedlater12")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx,
		`UPDATE identities SET password_hash = $1 WHERE id = (SELECT identity_id FROM users WHERE id = $2)`,
		claimHash, unclaimedUserID,
	); err != nil {
		t.Fatal(err)
	}
	laterClaimed := e.client(t, ptown)
	laterClaimed.ensureCSRF()
	if r := laterClaimed.post("/api/v1/auth/login", obj("email", "unclaimed-sel@ptown.test", "password", "claimedlater12")); r.StatusCode != 200 {
		t.Fatalf("later-claimed login: %d", r.StatusCode)
	}
	var myMsgs []any
	decodeStatus(t, laterClaimed.get("/api/v1/me/messages"), 200, &myMsgs)
	if len(myMsgs) != 0 {
		t.Fatalf("later-claimed /me/messages want 0, got %d", len(myMsgs))
	}
	if c := laterClaimed.post("/api/v1/me/messages/"+sentMixed.ID+"/read", nil).StatusCode; c != 404 {
		t.Fatalf("later-claimed mark read: want 404, got %d", c)
	}
	var inboxCount struct {
		Unread int `json:"unread"`
	}
	decodeStatus(t, laterClaimed.get("/api/v1/me/inbox/count"), 200, &inboxCount)
	if inboxCount.Unread != 0 {
		t.Fatalf("later-claimed /me/inbox/count want 0, got %d", inboxCount.Unread)
	}
	var actionItems struct {
		Items []struct {
			Kind string `json:"kind"`
		} `json:"items"`
	}
	decodeStatus(t, laterClaimed.get("/api/v1/me/action-items"), 200, &actionItems)
	for _, it := range actionItems.Items {
		if it.Kind == "announcement" {
			t.Fatalf("later-claimed bell must not show skipped announcement: %+v", actionItems.Items)
		}
	}

	// ---- 6. Stale expectedFingerprint -> 409 Conflict with zero broadcast rows written ----
	var prevFresh previewResp
	decodeStatus(t, admin.post("/api/v1/admin/messages/preview", obj("audience", obj(
		"recordKind", "people", "selectedIds", []string{claimedUserID, unclaimedUserID},
	))), 200, &prevFresh)
	if prevFresh.ResolvedFingerprint == nil || *prevFresh.ResolvedFingerprint == "" {
		t.Fatal("missing resolvedFingerprint")
	}
	// Deactivate unclaimedUserID between preview and send to force audience drift.
	if _, err := e.superPool.Exec(ctx, `UPDATE users SET status = 'deactivated' WHERE id = $1`, unclaimedUserID); err != nil {
		t.Fatal(err)
	}
	var beforeBroadcasts int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM broadcasts WHERE tenant_id = $1`, e.tenantID).Scan(&beforeBroadcasts); err != nil {
		t.Fatal(err)
	}
	var conflictErr errBody
	decodeStatus(t, admin.post("/api/v1/admin/messages", obj(
		"subject", "Should conflict",
		"body", "Audience drifted.",
		"channels", []string{"email"},
		"audience", obj("recordKind", "people", "selectedIds", []string{claimedUserID, unclaimedUserID}),
		"expectedFingerprint", *prevFresh.ResolvedFingerprint,
	)), 409, &conflictErr)
	if conflictErr.Field != "audience" {
		t.Fatalf("409 field = %q, want audience", conflictErr.Field)
	}
	var afterBroadcasts int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM broadcasts WHERE tenant_id = $1`, e.tenantID).Scan(&afterBroadcasts); err != nil {
		t.Fatal(err)
	}
	if afterBroadcasts != beforeBroadcasts {
		t.Fatalf("409 Conflict must insert 0 broadcast rows: before=%d after=%d", beforeBroadcasts, afterBroadcasts)
	}

	// Re-preview and send with updated fingerprint -> 202.
	var prevUpdated previewResp
	decodeStatus(t, admin.post("/api/v1/admin/messages/preview", obj("audience", obj(
		"recordKind", "people", "selectedIds", []string{claimedUserID, unclaimedUserID},
	))), 200, &prevUpdated)
	if prevUpdated.Count != 1 || prevUpdated.Exclusions == nil || prevUpdated.Exclusions.Blocked != 1 {
		t.Fatalf("updated preview mismatch: %+v", prevUpdated)
	}
	decodeStatus(t, admin.post("/api/v1/admin/messages", obj(
		"subject", "Updated send",
		"body", "Matches fresh fingerprint.",
		"channels", []string{"in_app"},
		"audience", obj("recordKind", "people", "selectedIds", []string{claimedUserID, unclaimedUserID}),
		"expectedFingerprint", *prevUpdated.ResolvedFingerprint,
	)), 202, &sentMixed)
	if sentMixed.RecipientCount != 1 {
		t.Fatalf("updated send recipientCount = %d, want 1", sentMixed.RecipientCount)
	}

	// ---- 7. >25 recipients: preview caps sample at 25, SendBroadcast delivers to all 28 ----
	batchIDs := make([]string, 0, 28)
	for i := range 28 {
		var uid string
		if err := e.superPool.QueryRow(ctx,
			`WITH i AS (INSERT INTO identities (password_hash, display_name, status) VALUES ('$argon2id$batch', $1, 'active') RETURNING id),
			 e AS (INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, $2, true, now() FROM i)
			 INSERT INTO users (tenant_id, identity_id, email, role, status) SELECT $3, id, $2, 'user', 'active' FROM i RETURNING id::text`,
			fmt.Sprintf("Batch Member %02d", i), fmt.Sprintf("batch-%02d@ptown.test", i), e.tenantID,
		).Scan(&uid); err != nil {
			t.Fatal(err)
		}
		batchIDs = append(batchIDs, uid)
	}
	var batchPrev previewResp
	decodeStatus(t, admin.post("/api/v1/admin/messages/preview", obj("audience", obj("recordKind", "people", "selectedIds", batchIDs))), 200, &batchPrev)
	if batchPrev.Count != 28 || len(batchPrev.Sample) != 25 || batchPrev.SelectedCount == nil || *batchPrev.SelectedCount != 28 {
		t.Fatalf("batch preview: count=%d sample=%d selected=%v", batchPrev.Count, len(batchPrev.Sample), batchPrev.SelectedCount)
	}
	var batchSent struct {
		ID             string `json:"id"`
		RecipientCount int    `json:"recipientCount"`
		Sent           int    `json:"sent"`
	}
	decodeStatus(t, admin.post("/api/v1/admin/messages", obj(
		"subject", "Batch 28",
		"body", "Full delivery.",
		"channels", []string{"in_app"},
		"audience", obj("recordKind", "people", "selectedIds", batchIDs),
		"expectedFingerprint", *batchPrev.ResolvedFingerprint,
	)), 202, &batchSent)
	if batchSent.RecipientCount != 28 || batchSent.Sent != 28 {
		t.Fatalf("batch send: %+v", batchSent)
	}
	var batchDetail struct {
		Recipients []struct {
			UserId string `json:"userId"`
		} `json:"recipients"`
	}
	decodeStatus(t, admin.get("/api/v1/admin/messages/"+batchSent.ID), 200, &batchDetail)
	if len(batchDetail.Recipients) != 28 {
		t.Fatalf("batch detail recipients = %d, want 28", len(batchDetail.Recipients))
	}

	// ---- 8. Superuser Option A (zero local users rows) -> 200 preview & 202 send ----
	saHash, err := auth.Hash("superpw17912")
	if err != nil {
		t.Fatal(err)
	}
	var saIdentID uuid.UUID
	if err := e.superPool.QueryRow(ctx,
		`WITH i AS (INSERT INTO identities (password_hash, display_name, is_platform_admin, status)
		 VALUES ($1, 'Super Ops 179', true, 'active') RETURNING id),
		 e AS (INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'super179@harbor.app', true, now() FROM i)
		 SELECT id FROM i`, saHash,
	).Scan(&saIdentID); err != nil {
		t.Fatal(err)
	}
	sa := e.client(t, ptown)
	sa.ensureCSRF()
	if r := sa.post("/api/v1/auth/login", obj("email", "super179@harbor.app", "password", "superpw17912")); r.StatusCode != 200 {
		t.Fatalf("superuser login: %d", r.StatusCode)
	}
	var saPrev previewResp
	decodeStatus(t, sa.post("/api/v1/admin/messages/preview", obj("audience", obj("recordKind", "people", "selectedIds", []string{claimedUserID}))), 200, &saPrev)
	if saPrev.Count != 1 {
		t.Fatalf("superuser preview count = %d, want 1", saPrev.Count)
	}
	if c := sa.post("/api/v1/admin/messages", obj(
		"subject", "Superuser notice",
		"body", "Sent without a local town record.",
		"channels", []string{"in_app"},
		"audience", obj("recordKind", "people", "selectedIds", []string{claimedUserID}),
		"expectedFingerprint", *saPrev.ResolvedFingerprint,
	)).StatusCode; c != 202 {
		t.Fatalf("superuser send: want 202, got %d", c)
	}
	var saLocalRows int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM users WHERE identity_id = $1`, saIdentID).Scan(&saLocalRows); err != nil || saLocalRows != 0 {
		t.Fatalf("superuser must stay Option A (0 users rows): %d %v", saLocalRows, err)
	}

	// ---- 9. Messaging feature flag disabled -> 403 with field="messaging" ----
	if _, err := e.superPool.Exec(ctx, `UPDATE tenants SET features = jsonb_set(features, '{messaging}', 'false'::jsonb) WHERE id = $1`, e.tenantID); err != nil {
		t.Fatal(err)
	}
	var featRefusal errBody
	decodeStatus(t, admin.post("/api/v1/admin/messages/preview", obj("audience", obj("recordKind", "people", "selectedIds", []string{claimedUserID}))), 403, &featRefusal)
	if featRefusal.Field != "messaging" {
		t.Fatalf("disabled messaging preview field = %q, want messaging", featRefusal.Field)
	}
	decodeStatus(t, admin.post("/api/v1/admin/messages", obj(
		"subject", "Blocked by flag", "body", "x", "channels", []string{"in_app"},
		"audience", obj("recordKind", "people", "selectedIds", []string{claimedUserID}),
	)), 403, &featRefusal)
	if featRefusal.Field != "messaging" {
		t.Fatalf("disabled messaging send field = %q, want messaging", featRefusal.Field)
	}
}
