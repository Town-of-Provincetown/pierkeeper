package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/compliance"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/config"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/profile"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
)

func extract6Digits(body string) string {
	return regexp.MustCompile(`\b\d{6}\b`).FindString(body)
}

func TestAccountMerge_Auth_Impersonation_RateLimit_E2E(t *testing.T) {
	e := setupAPI(t)
	ctx := context.Background()
	blob, err := storage.New(config.Config{StagingDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	e.server.SetCompliance(compliance.NewService(e.store, blob, e.mailer, "https://harbor.app"))

	superPool, err := pgxpool.New(ctx, e.superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	// 1. Unauthenticated requests return 401.
	anon := e.client(t, "ptown")
	anon.ensureCSRF()
	for _, fn := range []func() *http.Response{
		func() *http.Response { return anon.get("/api/v1/auth/emails") },
		func() *http.Response { return anon.post("/api/v1/auth/merge/start", obj("identifier", "x@y.test")) },
		func() *http.Response {
			return anon.post("/api/v1/auth/merge/verify", obj("challengeToken", "tok", "code", "123456"))
		},
		func() *http.Response { return anon.post("/api/v1/auth/merge/execute", obj("mergeToken", "tok")) },
	} {
		r := fn()
		_ = r.Body.Close()
		if r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 unauthenticated, got %d", r.StatusCode)
		}
	}

	// 2. Register two accounts; impersonating superuser receives 403 on all merge mutations.
	hash, err := auth.Hash("superadminpw12")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `UPDATE identities SET password_hash = $1 WHERE is_platform_admin = true`, hash); err != nil {
		t.Fatal(err)
	}
	pClient := e.client(t, "ptown")
	pClient.ensureCSRF()
	if r := pClient.post("/api/v1/auth/register", obj("email", "imp-primary@x.test", "password", "correcthorse1", "displayName", "Imp Primary")); r.StatusCode != 200 {
		t.Fatalf("register primary: %d", r.StatusCode)
	} else {
		_ = r.Body.Close()
	}
	sClient := e.client(t, "ptown")
	sClient.ensureCSRF()
	if r := sClient.post("/api/v1/auth/register", obj("email", "imp-sec@x.test", "password", "correcthorse1", "displayName", "Imp Sec")); r.StatusCode != 200 {
		t.Fatalf("register secondary: %d", r.StatusCode)
	} else {
		_ = r.Body.Close()
	}

	var pIdentID string
	if err := superPool.QueryRow(ctx, `SELECT identity_id::text FROM identity_emails WHERE email = 'imp-primary@x.test'`).Scan(&pIdentID); err != nil {
		t.Fatal(err)
	}

	ops := e.client(t, "")
	ops.ensureCSRF()
	if r := ops.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("ops login: %d", r.StatusCode)
	} else {
		_ = r.Body.Close()
	}
	if r := ops.post("/api/v1/admin/platform/people/"+pIdentID+"/impersonate", obj()); r.StatusCode != 200 {
		t.Fatalf("impersonate: %d", r.StatusCode)
	} else {
		_ = r.Body.Close()
	}

	for _, path := range []string{"/api/v1/auth/merge/start", "/api/v1/auth/merge/verify", "/api/v1/auth/merge/execute"} {
		body := obj("identifier", "imp-sec@x.test")
		if strings.HasSuffix(path, "verify") {
			body = obj("challengeToken", "t", "code", "123456")
		} else if strings.HasSuffix(path, "execute") {
			body = obj("mergeToken", "t")
		}
		r := ops.post(path, body)
		if r.StatusCode != http.StatusForbidden {
			t.Fatalf("impersonating %s: got %d, want 403", path, r.StatusCode)
		}
		var er api.ErrorResponse
		decode(t, r, &er)
		if !strings.Contains(er.Message, "Stop impersonating") {
			t.Fatalf("unexpected 403 message: %+v", er)
		}
	}

	// 3. Merge start, wrong code, invalid token, and a correct code.
	// Invalid start returns 400.
	if r := pClient.post("/api/v1/auth/merge/start", obj("identifier", "imp-primary@x.test", "channel", "email")); r.StatusCode != 400 {
		t.Fatalf("own email start: got %d, want 400", r.StatusCode)
	} else {
		_ = r.Body.Close()
	}

	r := pClient.post("/api/v1/auth/merge/start", obj("identifier", "imp-sec@x.test", "channel", "email"))
	if r.StatusCode != 200 {
		t.Fatalf("start merge: %d", r.StatusCode)
	}
	var st api.MergeStartResponse
	decode(t, r, &st)
	mergeMails := e.mailer.to("imp-sec@x.test")
	otp := extract6Digits(mergeMails[len(mergeMails)-1].TextBody)

	// Wrong code returns 400.
	r = pClient.post("/api/v1/auth/merge/verify", obj("challengeToken", st.ChallengeToken, "code", "000000"))
	if r.StatusCode != 400 {
		t.Fatalf("wrong code: got %d, want 400", r.StatusCode)
	}
	_ = r.Body.Close()

	// Invalid execute mergeToken returns 400.
	if r := pClient.post("/api/v1/auth/merge/execute", obj("mergeToken", "nonexistent-merge-token")); r.StatusCode != 400 {
		t.Fatalf("invalid mergeToken execute: got %d, want 400", r.StatusCode)
	} else {
		_ = r.Body.Close()
	}

	// Correct code returns 200.
	r = pClient.post("/api/v1/auth/merge/verify", obj("challengeToken", st.ChallengeToken, "code", otp))
	if r.StatusCode != 200 {
		t.Fatalf("secondary verify: got %d, want 200", r.StatusCode)
	}
	_ = r.Body.Close()

	// 4. Rate limit returns 429 after 10 starts in 1 hour.
	for i := 0; i < 9; i++ {
		r := pClient.post("/api/v1/auth/merge/start", obj("identifier", "imp-sec@x.test"))
		_ = r.Body.Close()
		if r.StatusCode != 200 {
			t.Fatalf("start %d: got %d", i+2, r.StatusCode)
		}
	}
	r = pClient.post("/api/v1/auth/merge/start", obj("identifier", "imp-sec@x.test"))
	_ = r.Body.Close()
	if r.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("11th start: got %d, want 429", r.StatusCode)
	}
}

func TestAccountMerge_FullOverlapAndTransfer_E2E(t *testing.T) {
	e := setupAPI(t)
	ctx := context.Background()

	superPool, err := pgxpool.New(ctx, e.superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	var glouID, barnstID, salemID uuid.UUID
	if err := superPool.QueryRow(ctx, `SELECT id FROM tenants WHERE slug = 'glou'`).Scan(&glouID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('barnst', 'Barnstable') RETURNING id`).Scan(&barnstID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('salem', 'Salem') RETURNING id`).Scan(&salemID); err != nil {
		t.Fatal(err)
	}

	vesselSvc := vessels.NewService(e.store)
	profileSvc := profile.NewService(e.store)
	for _, tid := range []uuid.UUID{e.tenantA, glouID, barnstID, salemID} {
		if err := vesselSvc.SeedDefaults(ctx, tid); err != nil {
			t.Fatal(err)
		}
		if err := profileSvc.SeedDefaults(ctx, tid); err != nil {
			t.Fatal(err)
		}
	}

	// Register primary and secondary accounts.
	pClient := e.client(t, "ptown")
	pClient.ensureCSRF()
	if r := pClient.post("/api/v1/auth/register", obj("email", "alice.main@x.test", "password", "alicepassword1", "displayName", "Alice Main")); r.StatusCode != 200 {
		t.Fatalf("register primary: %d", r.StatusCode)
	} else {
		_ = r.Body.Close()
	}

	sClient := e.client(t, "ptown")
	sClient.ensureCSRF()
	if r := sClient.post("/api/v1/auth/register", obj("email", "alice.alt@x.test", "password", "altpassword12", "displayName", "Alice Alt")); r.StatusCode != 200 {
		t.Fatalf("register secondary: %d", r.StatusCode)
	} else {
		_ = r.Body.Close()
	}

	var primaryID, secondaryID uuid.UUID
	if err := superPool.QueryRow(ctx, `SELECT identity_id FROM identity_emails WHERE email = 'alice.main@x.test'`).Scan(&primaryID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `SELECT identity_id FROM identity_emails WHERE email = 'alice.alt@x.test'`).Scan(&secondaryID); err != nil {
		t.Fatal(err)
	}

	// Give primary an incomplete profile (missing mailing_address, so conditional permit in glou clears after merge),
	// and give secondary a complete profile + conflicting phone + verified alias email.
	if _, err := superPool.Exec(ctx, `UPDATE identities SET phone = '+15085550111' WHERE id = $1`, primaryID); err != nil {
		t.Fatal(err)
	}
	secProfileJSON, _ := json.Marshal(map[string]any{
		"mailing_address": map[string]any{
			"street": "2 Harbor Way", "city": "Gloucester", "state": "MA", "zip": "01930",
		},
	})
	if _, err := superPool.Exec(ctx, `UPDATE identities SET phone = '+15085550222', profile_values = $1 WHERE id = $2`, secProfileJSON, secondaryID); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) VALUES ($1, 'alice.extra@x.test', false, now())`, secondaryID); err != nil {
		t.Fatal(err)
	}

	// Create town records:
	// - ptown (overlap): primary is user (account_allowed=false), secondary is active admin with messages.send & account_allowed=true ($500 limit).
	// - glou (primary only): primary holds a conditional permit.
	// - barnst (secondary only, Case A): secondary holds a user record.
	var pUserPtown, sUserPtown, pUserGlou, sUserBarnst uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, email, role, status) VALUES ($1, $2, 'alice.main@x.test', 'user', 'active') RETURNING id`, e.tenantA, primaryID).Scan(&pUserPtown); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, email, role, status, permissions, account_allowed, account_limit_cents)
		VALUES ($1, $2, 'alice.alt@x.test', 'admin', 'active', '{messages.send}', true, 50000) RETURNING id`, e.tenantA, secondaryID).Scan(&sUserPtown); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, email, role, status) VALUES ($1, $2, 'alice.main@x.test', 'user', 'active') RETURNING id`, glouID, primaryID).Scan(&pUserGlou); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, email, role, status) VALUES ($1, $2, 'alice.alt@x.test', 'user', 'active') RETURNING id`, barnstID, secondaryID).Scan(&sUserBarnst); err != nil {
		t.Fatal(err)
	}

	// Conditional permit for primary in glou (should auto-clear once secondary's mailing_address merges).
	var glouPTID, condPermitID uuid.UUID
	if err := superPool.QueryRow(ctx, `SELECT id FROM permit_types WHERE tenant_id = $1 LIMIT 1`, glouID).Scan(&glouPTID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_number, status, conditional)
		VALUES ($1, $2, $3, 'GL-COND-1', 'active', true) RETURNING id`, glouID, glouPTID, pUserGlou).Scan(&condPermitID); err != nil {
		t.Fatal(err)
	}

	// Seed global records owned by secondary: vessel, vessel_photos (tenant_id IS NULL), insurance_policies, documents.
	var vesselTypeID, secVesselID, secDocID, secPolicyID, secPhotoID uuid.UUID
	if err := superPool.QueryRow(ctx, `SELECT id FROM vessel_types WHERE tenant_id = $1 LIMIT 1`, e.tenantA).Scan(&vesselTypeID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, name, length_ft)
		VALUES ($1, $2, $3, 'Sea Gull', 22) RETURNING id`, secondaryID, e.tenantA, vesselTypeID).Scan(&secVesselID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO vessel_photos (tenant_id, vessel_id, uploader_identity_id, uploader_user_id, source, storage_key, thumb_storage_key, content_type, size_bytes, width, height)
		VALUES (NULL, $1, $2, $3, 'owner', 'v/full.jpg', 'v/thumb.jpg', 'image/jpeg', 1000, 640, 480) RETURNING id`, secVesselID, secondaryID, sUserPtown).Scan(&secPhotoID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO documents (identity_id, original_filename, content_type, size_bytes, storage_key)
		VALUES ($1, 'coi.pdf', 'application/pdf', 512, 'docs/coi.pdf') RETURNING id`, secondaryID).Scan(&secDocID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO insurance_policies (identity_id, document_id, insured_name, provider)
		VALUES ($1, $2, 'Alice Alt', 'Harbor Insure') RETURNING id`, secondaryID, secDocID).Scan(&secPolicyID); err != nil {
		t.Fatal(err)
	}

	// Seed vessel_photo_drafts in salem where secondary has NO users row!
	var salemDraftID uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO vessel_photo_drafts (id, tenant_id, vessel_id, uploader_identity_id, source, storage_key, thumb_storage_key, content_type, size_bytes, width, height)
		VALUES ($1, $2, $3, $4, 'owner', 'vessel-photo-drafts/full.jpg', 'vessel-photo-drafts/thumb.jpg', 'image/jpeg', 200, 100, 100) RETURNING id`,
		uuid.New(), salemID, secVesselID, secondaryID).Scan(&salemDraftID); err != nil {
		t.Fatal(err)
	}

	// Seed ptown records: permit_applications, permits, application_messages + application_message_reads (overlap & non-overlap),
	// invoices + checkout payment (deferrable FK), broadcasts + broadcast_recipients + broadcast_deliveries (overlap),
	// vessel_threads + vessel_messages + vessel_message_reads (overlap),
	// person_threads + person_messages + person_message_reads (overlap),
	// moorings + mooring_threads + mooring_messages + mooring_message_reads (overlap).
	var ptownPTID, appOverlapID, appSecOnlyID, secPermitPtownID, secInvID, secPayID uuid.UUID
	if err := superPool.QueryRow(ctx, `SELECT id FROM permit_types WHERE tenant_id = $1 LIMIT 1`, e.tenantA).Scan(&ptownPTID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, vessel_id, status)
		VALUES ($1, $2, $3, 501, $4, 'submitted') RETURNING id`, e.tenantA, pUserPtown, ptownPTID, secVesselID).Scan(&appOverlapID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, vessel_id, status)
		VALUES ($1, $2, $3, 502, $4, 'granted') RETURNING id`, e.tenantA, sUserPtown, ptownPTID, secVesselID).Scan(&appSecOnlyID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id, permit_number, status)
		VALUES ($1, $2, $3, $4, 'PT-SEC-1', 'active') RETURNING id`, e.tenantA, ptownPTID, appSecOnlyID, sUserPtown).Scan(&secPermitPtownID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO invoices (tenant_id, holder_user_id, invoice_number, status)
		VALUES ($1, $2, 2001, 'open') RETURNING id`, e.tenantA, sUserPtown).Scan(&secInvID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO payments (tenant_id, holder_user_id, checkout_invoice_id, amount_cents, method, channel, status)
		VALUES ($1, $2, $3, 4500, 'card', 'online', 'pending') RETURNING id`, e.tenantA, sUserPtown, secInvID).Scan(&secPayID); err != nil {
		t.Fatal(err)
	}

	tOld := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	tNew := time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)

	// Application messages + reads (overlap keeps GREATEST = tNew).
	if _, err := superPool.Exec(ctx, `INSERT INTO application_messages (tenant_id, application_id, author_role, author_user_id, author_identity_id, body)
		VALUES ($1, $2, 'applicant', $3, $4, 'Sec note')`, e.tenantA, appSecOnlyID, sUserPtown, secondaryID); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `INSERT INTO application_message_reads (tenant_id, application_id, user_id, read_at) VALUES
		($1, $2, $3, $5), ($1, $2, $4, $6), ($1, $7, $4, $6)`,
		e.tenantA, appOverlapID, pUserPtown, sUserPtown, tOld, tNew, appSecOnlyID); err != nil {
		t.Fatal(err)
	}

	// Broadcasts + recipients + deliveries (overlap preserves read_at = tNew and cascades duplicate delivery).
	var bcastID, pRecipID, sRecipID uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO broadcasts (tenant_id, sender_user_id, sender_identity_id, sender_email, subject, body, channels)
		VALUES ($1, $2, $3, 'alice.alt@x.test', 'Dock notice', 'Body', '{in_app}') RETURNING id`, e.tenantA, sUserPtown, secondaryID).Scan(&bcastID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO broadcast_recipients (tenant_id, broadcast_id, user_id, email, read_at)
		VALUES ($1, $2, $3, 'alice.main@x.test', NULL) RETURNING id`, e.tenantA, bcastID, pUserPtown).Scan(&pRecipID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO broadcast_recipients (tenant_id, broadcast_id, user_id, email, read_at)
		VALUES ($1, $2, $3, 'alice.alt@x.test', $4) RETURNING id`, e.tenantA, bcastID, sUserPtown, tNew).Scan(&sRecipID); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `INSERT INTO broadcast_deliveries (tenant_id, broadcast_id, recipient_id, channel, status) VALUES
		($1, $2, $3, 'in_app', 'sent'), ($1, $2, $4, 'in_app', 'sent')`, e.tenantA, bcastID, pRecipID, sRecipID); err != nil {
		t.Fatal(err)
	}

	// Vessel thread + message + reads (overlap keeps GREATEST = tNew).
	var vThreadID uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO vessel_threads (tenant_id, vessel_id, owner_user_id)
		VALUES ($1, $2, $3) RETURNING id`, e.tenantA, secVesselID, sUserPtown).Scan(&vThreadID); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `INSERT INTO vessel_messages (tenant_id, thread_id, author_role, author_user_id, author_identity_id, body)
		VALUES ($1, $2, 'owner', $3, $4, 'Hull check')`, e.tenantA, vThreadID, sUserPtown, secondaryID); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `INSERT INTO vessel_message_reads (tenant_id, thread_id, user_id, read_at) VALUES
		($1, $2, $3, $5), ($1, $2, $4, $6)`, e.tenantA, vThreadID, pUserPtown, sUserPtown, tOld, tNew); err != nil {
		t.Fatal(err)
	}

	// Overlapping person_threads + person_messages + person_message_reads.
	var pThreadP, pThreadS uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO person_threads (tenant_id, user_id, last_message_at, awaiting_person)
		VALUES ($1, $2, $3, false) RETURNING id`, e.tenantA, pUserPtown, tOld).Scan(&pThreadP); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO person_threads (tenant_id, user_id, last_message_at, awaiting_person)
		VALUES ($1, $2, $3, true) RETURNING id`, e.tenantA, sUserPtown, tNew).Scan(&pThreadS); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `INSERT INTO person_messages (tenant_id, thread_id, author_role, author_user_id, author_identity_id, body)
		VALUES ($1, $2, 'person', $3, $4, 'Secondary person msg')`, e.tenantA, pThreadS, sUserPtown, secondaryID); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `INSERT INTO person_message_reads (tenant_id, thread_id, user_id, read_at) VALUES
		($1, $2, $3, $4), ($1, $5, $6, $7)`, e.tenantA, pThreadP, pUserPtown, tOld, pThreadS, sUserPtown, tNew); err != nil {
		t.Fatal(err)
	}

	// Overlapping mooring_threads + mooring_messages + mooring_message_reads.
	var mooringID, mThreadP, mThreadS uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO moorings (tenant_id, label, geom)
		VALUES ($1, 'M-99', ST_SetSRID(ST_MakePoint(-70.15, 42.02), 4326)) RETURNING id`, e.tenantA).Scan(&mooringID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO mooring_threads (tenant_id, mooring_id, holder_user_id, last_message_at, awaiting_holder)
		VALUES ($1, $2, $3, $4, false) RETURNING id`, e.tenantA, mooringID, pUserPtown, tOld).Scan(&mThreadP); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO mooring_threads (tenant_id, mooring_id, holder_user_id, last_message_at, awaiting_holder)
		VALUES ($1, $2, $3, $4, true) RETURNING id`, e.tenantA, mooringID, sUserPtown, tNew).Scan(&mThreadS); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `INSERT INTO mooring_messages (tenant_id, thread_id, author_role, author_user_id, author_identity_id, body)
		VALUES ($1, $2, 'holder', $3, $4, 'Secondary mooring msg')`, e.tenantA, mThreadS, sUserPtown, secondaryID); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `INSERT INTO mooring_message_reads (tenant_id, thread_id, user_id, read_at) VALUES
		($1, $2, $3, $4), ($1, $5, $6, $7)`, e.tenantA, mThreadP, pUserPtown, tOld, mThreadS, sUserPtown, tNew); err != nil {
		t.Fatal(err)
	}

	// --- Drive HTTP E2E flow ---
	var emailsBefore api.IdentityEmailsResponse
	decode(t, pClient.get("/api/v1/auth/emails"), &emailsBefore)
	if len(emailsBefore.Emails) != 1 || string(emailsBefore.Emails[0].Email) != "alice.main@x.test" || !emailsBefore.Emails[0].IsPrimary {
		t.Fatalf("unexpected initial emails: %+v", emailsBefore)
	}

	var startResp api.MergeStartResponse
	decode(t, pClient.post("/api/v1/auth/merge/start", obj("identifier", "alice.alt@x.test")), &startResp)
	if startResp.Channel != api.MergeChannelEmail || startResp.SmsAvailable || startResp.MaskedDestination == "" {
		t.Fatalf("unexpected start response: %+v", startResp)
	}
	secMails := e.mailer.to("alice.alt@x.test")
	if len(secMails) == 0 {
		t.Fatal("expected merge OTP email to alice.alt@x.test")
	}
	code := extract6Digits(secMails[len(secMails)-1].TextBody)

	var verifyResp api.MergeVerifyResponse
	decode(t, pClient.post("/api/v1/auth/merge/verify", obj("challengeToken", startResp.ChallengeToken, "code", code)), &verifyResp)
	if verifyResp.Secondary.VesselCount != 1 || verifyResp.Secondary.ApplicationCount != 1 || verifyResp.Secondary.PermitCount != 1 {
		t.Fatalf("unexpected secondary counts: %+v", verifyResp.Secondary)
	}
	if len(verifyResp.Conflicts) != 2 {
		t.Fatalf("expected 2 conflicts (full_name, phone), got %+v", verifyResp.Conflicts)
	}

	var execResp api.MergeExecuteResponse
	r := pClient.post("/api/v1/auth/merge/execute", obj(
		"mergeToken", verifyResp.MergeToken,
		"resolutions", obj("full_name", "primary", "phone", "secondary"),
	))
	if r.StatusCode != 200 {
		t.Fatalf("execute merge: %d", r.StatusCode)
	}
	decode(t, r, &execResp)
	if execResp.SurvivingIdentityId != primaryID || execResp.MergedTownCount != 2 || execResp.MovedVesselCount != 1 || len(execResp.Emails) != 3 {
		t.Fatalf("unexpected execute response: %+v", execResp)
	}

	// Secondary session was invalidated post-commit.
	if me := sClient.get("/api/v1/auth/me"); me.StatusCode != 401 {
		_ = me.Body.Close()
		t.Fatalf("expected secondary session 401 after merge, got %d", me.StatusCode)
	} else {
		_ = me.Body.Close()
	}

	// Login with secondary's verified alias email + primary's password works!
	aliasLogin := e.client(t, "ptown")
	aliasLogin.ensureCSRF()
	if lr := aliasLogin.post("/api/v1/auth/login", obj("email", "alice.alt@x.test", "password", "alicepassword1")); lr.StatusCode != 200 {
		t.Fatalf("login with merged alias: %d", lr.StatusCode)
	} else {
		_ = lr.Body.Close()
	}

	// Sign-up with merged alias email is blocked (409).
	regClient := e.client(t, "ptown")
	regClient.ensureCSRF()
	if rr := regClient.post("/api/v1/auth/register", obj("email", "alice.alt@x.test", "password", "anotherpass12")); rr.StatusCode != 409 {
		_ = rr.Body.Close()
		t.Fatalf("expected 409 sign-up with merged alias, got %d", rr.StatusCode)
	} else {
		_ = rr.Body.Close()
	}

	// Password reset via merged alias sends email to alias.
	beforeReset := len(e.mailer.to("alice.alt@x.test"))
	if pr := regClient.post("/api/v1/auth/request-password-reset", obj("email", "alice.alt@x.test")); pr.StatusCode != 204 {
		t.Fatalf("request-password-reset via alias: %d", pr.StatusCode)
	} else {
		_ = pr.Body.Close()
	}
	if len(e.mailer.to("alice.alt@x.test")) != beforeReset+1 {
		t.Fatal("expected password reset email sent to alias alice.alt@x.test")
	}

	// DB assertions: contact sync, conditional permit cleared, admin grant + account limit preserved,
	// deduplicated reads & threads, global/town records, vessel_photo_drafts in salem, audit + feed.
	var gotPhone, gotDisplayName string
	if err := superPool.QueryRow(ctx, `SELECT phone, display_name FROM identities WHERE id = $1`, primaryID).Scan(&gotPhone, &gotDisplayName); err != nil {
		t.Fatal(err)
	}
	if gotPhone != "+15085550222" || gotDisplayName != "Alice Main" {
		t.Fatalf("unexpected synced identity fields: phone=%q display=%q", gotPhone, gotDisplayName)
	}

	var condAfter bool
	if err := superPool.QueryRow(ctx, `SELECT conditional FROM permits WHERE id = $1`, condPermitID).Scan(&condAfter); err != nil || condAfter {
		t.Fatalf("expected conditional permit in glou to clear, got conditional=%v err=%v", condAfter, err)
	}

	var ptRole string
	var ptPerms []string
	var ptAcctAllowed bool
	var ptAcctLimit int32
	if err := superPool.QueryRow(ctx, `SELECT role, permissions, account_allowed, account_limit_cents FROM users WHERE id = $1`, pUserPtown).
		Scan(&ptRole, &ptPerms, &ptAcctAllowed, &ptAcctLimit); err != nil {
		t.Fatal(err)
	}
	if ptRole != "admin" || len(ptPerms) != 1 || ptPerms[0] != "messages.send" || !ptAcctAllowed || ptAcctLimit != 50000 {
		t.Fatalf("unexpected merged town flags: role=%s perms=%v allowed=%v limit=%d", ptRole, ptPerms, ptAcctAllowed, ptAcctLimit)
	}

	// Verify deduplication timestamps & moved rows.
	checkReadAt := func(table, where string, args ...any) {
		t.Helper()
		var got time.Time
		if err := superPool.QueryRow(ctx, `SELECT read_at FROM `+table+` WHERE `+where, args...).Scan(&got); err != nil {
			t.Fatalf("query %s: %v", table, err)
		}
		if !got.Equal(tNew) {
			t.Fatalf("%s read_at = %v, want %v", table, got, tNew)
		}
	}
	checkReadAt("application_message_reads", "application_id = $1 AND user_id = $2", appOverlapID, pUserPtown)
	checkReadAt("broadcast_recipients", "broadcast_id = $1 AND user_id = $2", bcastID, pUserPtown)
	checkReadAt("vessel_message_reads", "thread_id = $1 AND user_id = $2", vThreadID, pUserPtown)
	checkReadAt("person_message_reads", "thread_id = $1 AND user_id = $2", pThreadP, pUserPtown)
	checkReadAt("mooring_message_reads", "thread_id = $1 AND user_id = $2", mThreadP, pUserPtown)

	var movedDraftOwner uuid.UUID
	if err := superPool.QueryRow(ctx, `SELECT uploader_identity_id FROM vessel_photo_drafts WHERE id = $1`, salemDraftID).Scan(&movedDraftOwner); err != nil || movedDraftOwner != primaryID {
		t.Fatalf("salem vessel_photo_drafts owner = %v (err=%v), want %v", movedDraftOwner, err, primaryID)
	}
	var movedPhotoOwner uuid.UUID
	if err := superPool.QueryRow(ctx, `SELECT uploader_identity_id FROM vessel_photos WHERE id = $1`, secPhotoID).Scan(&movedPhotoOwner); err != nil || movedPhotoOwner != primaryID {
		t.Fatalf("vessel_photos owner = %v (err=%v), want %v", movedPhotoOwner, err, primaryID)
	}
	var invHolder, payHolder uuid.UUID
	if err := superPool.QueryRow(ctx, `SELECT holder_user_id FROM invoices WHERE id = $1`, secInvID).Scan(&invHolder); err != nil || invHolder != pUserPtown {
		t.Fatalf("invoice holder = %v (err=%v), want %v", invHolder, err, pUserPtown)
	}
	if err := superPool.QueryRow(ctx, `SELECT holder_user_id FROM payments WHERE id = $1`, secPayID).Scan(&payHolder); err != nil || payHolder != pUserPtown {
		t.Fatalf("payment holder = %v (err=%v), want %v", payHolder, err, pUserPtown)
	}
	var auditCount, feedCount int
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM platform_audit_log WHERE action = 'auth.account_merged' AND actor_admin_id = $1`, primaryID).Scan(&auditCount); err != nil || auditCount != 1 {
		t.Fatalf("platform_audit_log count = %d (err=%v)", auditCount, err)
	}
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE kind = 'person.accounts_merged' AND actor_identity_id = $1`, primaryID).Scan(&feedCount); err != nil || feedCount != 3 {
		t.Fatalf("activity_feed person.accounts_merged count = %d (err=%v), want 3 (ptown, glou, barnst)", feedCount, err)
	}
}

func TestAccountMerge_LastActiveAdminLockout_And_PhoneOnlySurvivor_E2E(t *testing.T) {
	e := setupAPI(t, func(s *api.Server) { s.SetTestLogin(pickerPolicy()) })
	ctx := context.Background()

	superPool, err := pgxpool.New(ctx, e.superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	// Create two accounts for symmetric last-active-admin lockout tests.
	pClient := e.client(t, "ptown")
	pClient.ensureCSRF()
	if r := pClient.post("/api/v1/auth/register", obj("email", "lock-p@x.test", "password", "correcthorse1", "displayName", "Lock P")); r.StatusCode != 200 {
		t.Fatalf("register lock-p: %d", r.StatusCode)
	} else {
		_ = r.Body.Close()
	}
	sClient := e.client(t, "ptown")
	sClient.ensureCSRF()
	if r := sClient.post("/api/v1/auth/register", obj("email", "lock-s@x.test", "password", "correcthorse1", "displayName", "Lock S")); r.StatusCode != 200 {
		t.Fatalf("register lock-s: %d", r.StatusCode)
	} else {
		_ = r.Body.Close()
	}

	var pID, sID, lockTown1, lockTown2 uuid.UUID
	if err := superPool.QueryRow(ctx, `SELECT identity_id FROM identity_emails WHERE email = 'lock-p@x.test'`).Scan(&pID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `SELECT identity_id FROM identity_emails WHERE email = 'lock-s@x.test'`).Scan(&sID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('lock1', 'Lock Town 1') RETURNING id`).Scan(&lockTown1); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('lock2', 'Lock Town 2') RETURNING id`).Scan(&lockTown2); err != nil {
		t.Fatal(err)
	}

	// Case 1: primary is active sole admin in lock1, secondary is deactivated user in lock1 -> 409.
	if _, err := superPool.Exec(ctx, `INSERT INTO users (tenant_id, identity_id, role, status) VALUES
		($1, $2, 'admin', 'active'), ($1, $3, 'user', 'deactivated')`, lockTown1, pID, sID); err != nil {
		t.Fatal(err)
	}
	mergeAttempt := func(targetEmail string) int {
		var st api.MergeStartResponse
		decode(t, pClient.post("/api/v1/auth/merge/start", obj("identifier", targetEmail)), &st)
		mails := e.mailer.to(targetEmail)
		code := extract6Digits(mails[len(mails)-1].TextBody)
		var ver api.MergeVerifyResponse
		decode(t, pClient.post("/api/v1/auth/merge/verify", obj("challengeToken", st.ChallengeToken, "code", code)), &ver)
		resolutions := map[string]string{}
		for _, c := range ver.Conflicts {
			resolutions[c.Key] = "primary"
		}
		r := pClient.post("/api/v1/auth/merge/execute", obj("mergeToken", ver.MergeToken, "resolutions", resolutions))
		_ = r.Body.Close()
		return r.StatusCode
	}
	if status := mergeAttempt("lock-s@x.test"); status != 409 {
		t.Fatalf("case 1 last active admin lockout: got %d, want 409", status)
	}

	// Add a backup admin in lock1, then test symmetric Case 2 in lock2: primary deactivated, secondary active sole admin -> 409.
	var backupID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		WITH i AS (INSERT INTO identities (phone, status) VALUES ('+15085550777', 'active') RETURNING id),
		     e AS (INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'backup-admin@x.test', true, now() FROM i)
		SELECT id FROM i`).Scan(&backupID); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `INSERT INTO users (tenant_id, identity_id, role, status) VALUES ($1, $2, 'admin', 'active')`, lockTown1, backupID); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `INSERT INTO users (tenant_id, identity_id, role, status) VALUES
		($1, $2, 'user', 'deactivated'), ($1, $3, 'admin', 'active')`, lockTown2, pID, sID); err != nil {
		t.Fatal(err)
	}
	if status := mergeAttempt("lock-s@x.test"); status != 409 {
		t.Fatalf("case 2 symmetric last active admin lockout: got %d, want 409", status)
	}

	// Add backup admin in lock2 as well -> merge now succeeds and preserves deactivated status in lock1 & lock2.
	if _, err := superPool.Exec(ctx, `INSERT INTO users (tenant_id, identity_id, role, status) VALUES ($1, $2, 'admin', 'active')`, lockTown2, backupID); err != nil {
		t.Fatal(err)
	}
	if status := mergeAttempt("lock-s@x.test"); status != 200 {
		t.Fatalf("merge with backup admin: got %d, want 200", status)
	}
	var st1, st2 string
	if err := superPool.QueryRow(ctx, `SELECT status FROM users WHERE tenant_id = $1 AND identity_id = $2`, lockTown1, pID).Scan(&st1); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `SELECT status FROM users WHERE tenant_id = $1 AND identity_id = $2`, lockTown2, pID).Scan(&st2); err != nil {
		t.Fatal(err)
	}
	if st1 != "deactivated" || st2 != "deactivated" {
		t.Fatalf("expected preserved deactivated status in both towns, got %q / %q", st1, st2)
	}

	// Phone-only surviving identity absorbing an email identity (preserving is_primary).
	pwHash, err := auth.Hash("phonepass1234")
	if err != nil {
		t.Fatal(err)
	}
	var phoneIdentID uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO identities (phone, password_hash, display_name, status)
		VALUES ('+15085550999', $1, 'Phone Survivor', 'active') RETURNING id`, pwHash).Scan(&phoneIdentID); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `INSERT INTO users (tenant_id, identity_id, role, status) VALUES ($1, $2, 'user', 'active')`, e.tenantA, phoneIdentID); err != nil {
		t.Fatal(err)
	}
	emailVictim := e.client(t, "ptown")
	emailVictim.ensureCSRF()
	if r := emailVictim.post("/api/v1/auth/register", obj("email", "phone.absorbed@x.test", "password", "correcthorse1", "displayName", "Phone Survivor")); r.StatusCode != 200 {
		t.Fatalf("register absorbed email: %d", r.StatusCode)
	} else {
		_ = r.Body.Close()
	}

	phoneClient := e.client(t, "ptown")
	phoneClient.ensureCSRF()
	if r := phoneClient.post("/api/v1/auth/test-login/unlock", obj("accessCode", testReviewerCode)); r.StatusCode != 204 {
		t.Fatalf("unlock test login: %d", r.StatusCode)
	} else {
		_ = r.Body.Close()
	}
	if r := phoneClient.post("/api/v1/auth/test-login/select", obj("identityId", phoneIdentID.String())); r.StatusCode != 200 {
		t.Fatalf("select phone-only identity: %d", r.StatusCode)
	} else {
		_ = r.Body.Close()
	}

	var stPhone api.MergeStartResponse
	decode(t, phoneClient.post("/api/v1/auth/merge/start", obj("identifier", "phone.absorbed@x.test")), &stPhone)
	vMails := e.mailer.to("phone.absorbed@x.test")
	vCode := extract6Digits(vMails[len(vMails)-1].TextBody)
	var verPhone api.MergeVerifyResponse
	decode(t, phoneClient.post("/api/v1/auth/merge/verify", obj("challengeToken", stPhone.ChallengeToken, "code", vCode)), &verPhone)
	var execPhone api.MergeExecuteResponse
	decode(t, phoneClient.post("/api/v1/auth/merge/execute", obj("mergeToken", verPhone.MergeToken)), &execPhone)
	if len(execPhone.Emails) != 1 || string(execPhone.Emails[0].Email) != "phone.absorbed@x.test" || !execPhone.Emails[0].IsPrimary || !execPhone.Emails[0].Verified {
		t.Fatalf("expected absorbed email to preserve isPrimary=true and verified=true: %+v", execPhone.Emails)
	}
}
