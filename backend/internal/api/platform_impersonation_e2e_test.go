package api_test

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

func TestPlatformImpersonationE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()

	now := time.Now().UTC().Truncate(time.Second)
	e.compliance.SetClock(func() time.Time { return now })

	hash, err := auth.Hash("superadminpw12")
	if err != nil {
		t.Fatal(err)
	}
	var opsID, otherSuperID, janeIdentID, janeUserID, blockedIdentID, phoneIdentID string
	if err := e.superPool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (password_hash,display_name,is_platform_admin,status)
		VALUES ($1,'Olive Ops',true,'active') RETURNING id), e AS (INSERT INTO identity_emails (identity_id,email,is_primary,verified_at) SELECT id,'ops@harbor.app',true,now() FROM i) SELECT id::text FROM i`, hash).Scan(&opsID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (password_hash,display_name,is_platform_admin,status)
		VALUES ($1,'Other Super',true,'active') RETURNING id), e AS (INSERT INTO identity_emails (identity_id,email,is_primary,verified_at) SELECT id,'other@harbor.app',true,now() FROM i) SELECT id::text FROM i`, hash).Scan(&otherSuperID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (password_hash,display_name,is_platform_admin,status)
		VALUES ($1,'Jane Doe',false,'active') RETURNING id), e AS (INSERT INTO identity_emails (identity_id,email,is_primary,verified_at) SELECT id,'jane@x.test',true,now() FROM i) SELECT id::text FROM i`, hash).Scan(&janeIdentID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `INSERT INTO users (tenant_id,identity_id,email,role,status)
		VALUES ($1,$2,'jane@x.test','user','active') RETURNING id::text`, e.tenantID, janeIdentID).Scan(&janeUserID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (display_name,is_platform_admin,status)
		VALUES ('Bob Blocked',false,'deactivated') RETURNING id), e AS (INSERT INTO identity_emails (identity_id,email,is_primary) SELECT id,'blocked@x.test',true FROM i) SELECT id::text FROM i`).Scan(&blockedIdentID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `INSERT INTO identities (phone,display_name,is_platform_admin,status)
		VALUES ('+15085550199','Pat Phone',false,'active') RETURNING id::text`).Scan(&phoneIdentID); err != nil {
		t.Fatal(err)
	}

	// Setup a permit type and an admin client to read Logbook later.
	boss := e.anon(t, "ptown")
	if r := boss.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("boss login: %d", r.StatusCode)
	}
	var pt struct {
		ID string `json:"id"`
	}
	decode(t, boss.post("/api/v1/admin/permit-types", obj(
		"name", "Kayak rack", "priceCents", 4000, "glCodeId", glCodeID(t, boss, "7400-KAYAK"),
		"active", true, "billingPeriod", "annual", "spatialMode", "none", "fields", []any{},
	)), &pt)

	// 1. Anonymous and non-Superuser callers are rejected.
	anon := e.anon(t, "")
	if r := anon.post("/api/v1/admin/platform/people/"+janeIdentID+"/impersonate", obj()); r.StatusCode != 401 {
		t.Fatalf("anon impersonate: %d, want 401", r.StatusCode)
	}
	if r := boss.post("/api/v1/admin/platform/people/"+janeIdentID+"/impersonate", obj()); r.StatusCode != 403 {
		t.Fatalf("town admin impersonate: %d, want 403", r.StatusCode)
	}

	// Sign in as Superuser Olive Ops.
	ops := e.anon(t, "")
	if r := ops.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("ops login: %d", r.StatusCode)
	}

	// 2. Superuser cannot impersonate self, another Superuser, or unknown account.
	for _, tc := range []struct {
		name   string
		target string
		want   int
	}{
		{"self", opsID, 403},
		{"other superuser", otherSuperID, 403},
		{"unknown", "00000000-0000-0000-0000-000000000001", 404},
	} {
		r := ops.post("/api/v1/admin/platform/people/"+tc.target+"/impersonate", obj())
		if r.StatusCode != tc.want {
			t.Fatalf("%s: got %d, want %d", tc.name, r.StatusCode, tc.want)
		}
		if tc.want == 403 {
			var er api.ErrorResponse
			decode(t, r, &er)
			if er.Message == "" {
				t.Fatalf("%s: expected structured ErrorResponse message", tc.name)
			}
		}
	}

	// Stopping impersonation when not impersonating fails with 403.
	if r := ops.post("/api/v1/auth/impersonation/stop", obj()); r.StatusCode != 403 {
		t.Fatalf("stop when not impersonating: %d, want 403", r.StatusCode)
	}

	sessionCookie := func(c *client) string {
		u, _ := url.Parse(c.base)
		for _, ck := range c.http.Jar.Cookies(u) {
			if ck.Name == "harbor_session" {
				return ck.Value
			}
		}
		return ""
	}
	beforeTok := sessionCookie(ops)

	// 3. Superuser impersonates active customer Jane Doe.
	var impMe api.Me
	decodeStatus(t, ops.post("/api/v1/admin/platform/people/"+janeIdentID+"/impersonate", obj()), 200, &impMe)
	if impMe.Email != "jane@x.test" || impMe.IsPlatformAdmin || impMe.Impersonation == nil ||
		impMe.Impersonation.ImpersonatorId.String() != opsID ||
		impMe.Impersonation.ImpersonatorName != "Olive Ops" ||
		impMe.Impersonation.TargetName != "Jane Doe" {
		t.Fatalf("impersonated Me mismatch: %+v", impMe)
	}
	if afterTok := sessionCookie(ops); afterTok == "" || afterTok == beforeTok {
		t.Fatalf("impersonation must rotate session token: before=%q after=%q", beforeTok, afterTok)
	}

	// Email notice was sent via email.Render to Jane.
	if mail := e.mail.to("jane@x.test"); len(mail) != 1 ||
		!strings.Contains(mail[0].Subject, "signed in as your account") ||
		!strings.Contains(mail[0].TextBody, "Olive Ops") ||
		!strings.Contains(mail[0].HTMLBody, "<table") ||
		!strings.Contains(mail[0].TextBody, "/reset") {
		t.Fatalf("impersonation notice email: %+v", mail)
	}

	// 4. Permission isolation: Superuser routes and town admin routes must return 403 while impersonating!
	if r := ops.get("/api/v1/admin/platform/people"); r.StatusCode != 403 {
		t.Fatalf("platform people while impersonating: %d, want 403", r.StatusCode)
	}
	if r := ops.post("/api/v1/admin/platform/people/"+blockedIdentID+"/impersonate", obj()); r.StatusCode != 403 {
		t.Fatalf("chaining impersonation must return 403, got %d", r.StatusCode)
	}
	opsTown := *ops
	opsTown.base = ops.base + "/ptown"
	if r := opsTown.get("/api/v1/admin/users"); r.StatusCode != 403 {
		t.Fatalf("town admin users while impersonating customer: %d, want 403", r.StatusCode)
	}
	var townMe api.Me
	decodeStatus(t, opsTown.get("/api/v1/auth/me"), 200, &townMe)
	if townMe.Role != "user" || townMe.IsPlatformAdmin || townMe.Impersonation == nil || townMe.Id.String() != janeUserID {
		t.Fatalf("town Me while impersonating: %+v", townMe)
	}

	// 5. Customer actions during impersonation: profile update, vessel add, application submit, message.
	prof := reqProfile()
	prof["full_name"] = "Jane Doe"
	if r := opsTown.put("/api/v1/me/profile", obj("values", prof)); r.StatusCode != 200 {
		t.Fatalf("impersonated save profile: %d", r.StatusCode)
	}
	var types []struct{ Id string }
	decode(t, opsTown.get("/api/v1/vessel-types"), &types)
	var vessel struct{ Id string }
	decodeStatus(t, opsTown.post("/api/v1/vessels", obj(
		"vesselTypeId", types[0].Id, "name", "Sea Breeze", "lengthFt", 14, "commercial", false,
	)), 200, &vessel)
	var app struct{ Id string }
	decodeStatus(t, opsTown.post("/api/v1/applications", obj(
		"permitTypeId", pt.ID, "vesselId", vessel.Id, "fieldValues", obj(), "profile", prof,
	)), 200, &app)
	if r := opsTown.post("/api/v1/applications/"+app.Id+"/messages", obj("body", "Need help submitting.")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("impersonated message: %d", r.StatusCode)
	}

	// Verify Logbook entries show "Olive Ops on behalf of Jane Doe" and record Olive Ops as actor_identity_id.
	var feedPage struct {
		Items []api.ActivityItem `json:"items"`
	}
	decodeStatus(t, boss.get("/api/v1/admin/activity?limit=50"), 200, &feedPage)
	seenKinds := map[string]api.ActivityItem{}
	for _, it := range feedPage.Items {
		if strings.Contains(it.Summary, "Olive Ops on behalf of Jane Doe") {
			seenKinds[it.Kind] = it
		}
	}
	for _, wantKind := range []string{"person.profile_updated", "vessel.added", "application.submitted", "message.from_resident"} {
		it, ok := seenKinds[wantKind]
		if !ok {
			t.Fatalf("missing impersonated Logbook entry for %s; items=%+v", wantKind, feedPage.Items)
		}
		if it.ActorUserId != nil || it.SubjectUserId == nil || it.SubjectUserId.String() != janeUserID || it.ActorName != "Olive Ops" {
			t.Fatalf("Logbook entry %s attribution mismatch: %+v", wantKind, it)
		}
	}

	// Verify DB actor_identity_id / author_identity_id on activity_feed, permit_application_events, application_messages.
	var feedActorCount, appEventCount, appMsgCount int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE tenant_id = $1 AND actor_identity_id = $2 AND actor_user_id IS NULL`, e.tenantID, opsID).Scan(&feedActorCount); err != nil || feedActorCount < 4 {
		t.Fatalf("activity_feed actor_identity_id count: %d %v", feedActorCount, err)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM permit_application_events WHERE application_id = $1 AND actor_identity_id = $2`, app.Id, opsID).Scan(&appEventCount); err != nil || appEventCount == 0 {
		t.Fatalf("permit_application_events actor_identity_id count: %d %v", appEventCount, err)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM application_messages WHERE application_id = $1 AND author_identity_id = $2`, app.Id, opsID).Scan(&appMsgCount); err != nil || appMsgCount == 0 {
		t.Fatalf("application_messages author_identity_id count: %d %v", appMsgCount, err)
	}

	// 6. Return to my account from a town path restores Superuser cleanly.
	var restored api.Me
	decodeStatus(t, opsTown.post("/api/v1/auth/impersonation/stop", obj()), 200, &restored)
	if !restored.IsPlatformAdmin || restored.Email != "ops@harbor.app" || restored.Impersonation != nil {
		t.Fatalf("restored Me mismatch: %+v", restored)
	}
	if r := ops.get("/api/v1/admin/platform/people"); r.StatusCode != 200 {
		t.Fatalf("platform people after stop: %d, want 200", r.StatusCode)
	}

	// Verify platform_audit_log rows for start and end.
	var startAudits, endAudits int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM platform_audit_log WHERE action = 'platform.account.impersonate_start' AND actor_admin_id = $1`, opsID).Scan(&startAudits); err != nil || startAudits != 1 {
		t.Fatalf("impersonate_start audit count: %d %v", startAudits, err)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM platform_audit_log WHERE action = 'platform.account.impersonate_end' AND actor_admin_id = $1`, opsID).Scan(&endAudits); err != nil || endAudits != 1 {
		t.Fatalf("impersonate_end audit count: %d %v", endAudits, err)
	}

	// 7. Deactivated non-Superuser account can be impersonated without 401/403.
	var blockedMe api.Me
	decodeStatus(t, ops.post("/api/v1/admin/platform/people/"+blockedIdentID+"/impersonate", obj()), 200, &blockedMe)
	if blockedMe.Id.String() != blockedIdentID || blockedMe.Impersonation == nil || blockedMe.Impersonation.TargetName != "Bob Blocked" {
		t.Fatalf("deactivated target Me: %+v", blockedMe)
	}
	if r := opsTown.get("/api/v1/me/profile"); r.StatusCode != 200 {
		t.Fatalf("deactivated target profile read: %d, want 200", r.StatusCode)
	}
	decodeStatus(t, ops.post("/api/v1/auth/impersonation/stop", obj()), 200, &restored)

	// 8. Phone-only account (#15) can be impersonated cleanly with no email sent.
	mailCount := func() int {
		e.mail.settle()
		e.mail.mu.Lock()
		defer e.mail.mu.Unlock()
		return len(e.mail.sent)
	}
	beforeMailCount := mailCount()
	var phoneMe api.Me
	decodeStatus(t, ops.post("/api/v1/admin/platform/people/"+phoneIdentID+"/impersonate", obj()), 200, &phoneMe)
	if phoneMe.Email != "" || phoneMe.Impersonation == nil || phoneMe.Impersonation.TargetName != "Pat Phone" {
		t.Fatalf("phone-only target Me: %+v", phoneMe)
	}
	if gotMail := mailCount(); gotMail != beforeMailCount {
		t.Fatalf("phone-only impersonation sent unexpected email (%d -> %d)", beforeMailCount, gotMail)
	}
	// Phone-only user saves profile in ptown -> Logbook shows "Olive Ops on behalf of Pat Phone".
	phoneProf := reqProfile()
	phoneProf["full_name"] = "Pat Phone"
	if r := opsTown.put("/api/v1/me/profile", obj("values", phoneProf)); r.StatusCode != 200 {
		t.Fatalf("phone-only profile save: %d", r.StatusCode)
	}
	var phoneFeed struct {
		Items []api.ActivityItem `json:"items"`
	}
	decodeStatus(t, boss.get("/api/v1/admin/activity?q=Pat+Phone"), 200, &phoneFeed)
	foundPhoneLog := false
	for _, it := range phoneFeed.Items {
		if it.Kind == "person.profile_updated" && strings.Contains(it.Summary, "Olive Ops on behalf of Pat Phone") {
			foundPhoneLog = true
		}
	}
	if !foundPhoneLog {
		t.Fatalf("missing phone-only Logbook row: %+v", phoneFeed.Items)
	}

	// 9. Session expires after 1 hour.
	now = now.Add(59*time.Minute + 59*time.Second)
	if r := ops.get("/api/v1/auth/me"); r.StatusCode != 200 {
		t.Fatalf("before 1h expiry: %d, want 200", r.StatusCode)
	}
	now = now.Add(2 * time.Second)
	if r := ops.get("/api/v1/auth/me"); r.StatusCode != 401 {
		t.Fatalf("after 1h expiry: %d, want 401", r.StatusCode)
	}

	// 10. Superuser revocation mid-impersonation terminates the impersonation session.
	ops2 := e.anon(t, "")
	if r := ops2.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("ops2 login: %d", r.StatusCode)
	}
	decodeStatus(t, ops2.post("/api/v1/admin/platform/people/"+janeIdentID+"/impersonate", obj()), 200, &impMe)
	if _, err := e.superPool.Exec(ctx, `UPDATE identities SET is_platform_admin = false WHERE id = $1::uuid`, uuid.MustParse(opsID)); err != nil {
		t.Fatal(err)
	}
	if r := ops2.get("/api/v1/auth/me"); r.StatusCode != 401 {
		t.Fatalf("impersonation session after superuser revocation: %d, want 401", r.StatusCode)
	}
}

func TestImpersonationShopAndAdminAttributionE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()

	hash, err := auth.Hash("superadminpw12")
	if err != nil {
		t.Fatal(err)
	}
	var noNameSuperID, phoneIdentID, janeIdentID, janeUserID string
	// Superuser with empty display_name verifies authorName never leaks raw Superuser email.
	if err := e.superPool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (password_hash,is_platform_admin,status)
		VALUES ($1,true,'active') RETURNING id), e AS (INSERT INTO identity_emails (identity_id,email,is_primary,verified_at) SELECT id,'noname@harbor.app',true,now() FROM i) SELECT id::text FROM i`, hash).Scan(&noNameSuperID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `INSERT INTO identities (phone,display_name,is_platform_admin,status)
		VALUES ('+15085550188','Sam SMS',false,'active') RETURNING id::text`).Scan(&phoneIdentID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (password_hash,display_name,is_platform_admin,status)
		VALUES ($1,'Jane Two',false,'active') RETURNING id), e AS (INSERT INTO identity_emails (identity_id,email,is_primary,verified_at) SELECT id,'jane2@x.test',true,now() FROM i) SELECT id::text FROM i`, hash).Scan(&janeIdentID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `INSERT INTO users (tenant_id,identity_id,email,role,status)
		VALUES ($1,$2,'jane2@x.test','user','active') RETURNING id::text`, e.tenantID, janeIdentID).Scan(&janeUserID); err != nil {
		t.Fatal(err)
	}
	var bossIdentID string
	if err := e.superPool.QueryRow(ctx, `SELECT identity_id::text FROM identity_emails WHERE email = $1`, e.adminEmail).Scan(&bossIdentID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE users SET permissions = '{messages.send,sales.record}' WHERE id = $1`, e.ownerID); err != nil {
		t.Fatal(err)
	}

	// Boss sets up an online shop product, a permit type, and Jane submits a vessel + application.
	boss := e.anon(t, "ptown")
	if r := boss.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("boss login: %d", r.StatusCode)
	}
	var prod struct{ ID string }
	decode(t, boss.post("/api/v1/admin/products", obj(
		"name", "Ice", "unit", "bag", "priceCents", 500, "glCodeId", glCodeID(t, boss, "4500-ICE"),
	)), &prod)
	if r := putJSON(boss, "/api/v1/admin/products/"+prod.ID, obj("onlineSale", "anyone")); r.StatusCode != 200 {
		t.Fatalf("onlineSale: %d", r.StatusCode)
	}
	var pt struct{ ID string }
	decode(t, boss.post("/api/v1/admin/permit-types", obj(
		"name", "Dinghy", "priceCents", 2500, "glCodeId", glCodeID(t, boss, "7400-DINGHY"),
		"active", true, "billingPeriod", "annual", "spatialMode", "none", "fields", []any{},
	)), &pt)

	jane := e.anon(t, "ptown")
	if r := jane.post("/api/v1/auth/login", obj("email", "jane2@x.test", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("jane login: %d", r.StatusCode)
	}
	var types []struct{ Id string }
	decode(t, jane.get("/api/v1/vessel-types"), &types)
	var boat struct{ Id string }
	decodeStatus(t, jane.post("/api/v1/vessels", obj(
		"vesselTypeId", types[0].Id, "name", "Little Boat", "lengthFt", 12, "commercial", false,
	)), 200, &boat)
	var app struct{ Id string }
	decodeStatus(t, jane.post("/api/v1/applications", obj(
		"permitTypeId", pt.ID, "profile", reqProfile(), "vesselId", boat.Id, "fieldValues", obj(),
	)), 200, &app)

	// 1. Phone-only account with NO town users row buys online while impersonated (no 500 error).
	ops := e.anon(t, "")
	if r := ops.post("/api/v1/auth/login", obj("email", "noname@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("ops login: %d", r.StatusCode)
	}
	if r := ops.post("/api/v1/admin/platform/people/"+phoneIdentID+"/impersonate", obj()); r.StatusCode != 200 {
		t.Fatalf("impersonate phone-only: %d", r.StatusCode)
	}
	opsTown := *ops
	opsTown.base = ops.base + "/ptown"
	var purchase struct{ SaleId string }
	decodeStatus(t, opsTown.post("/api/v1/shop/purchases", obj(
		"settlement", "pay_now", "lines", []any{obj("productId", prod.ID, "quantity", 1)},
	)), 201, &purchase)
	if purchase.SaleId == "" {
		t.Fatal("expected shop saleId for phone-only impersonated purchase")
	}
	if r := ops.post("/api/v1/auth/impersonation/stop", obj()); r.StatusCode != 200 {
		t.Fatalf("stop impersonation: %d", r.StatusCode)
	}

	// 2. Superuser impersonates Town Admin (boss@ptown.test) and runs admin mutations.
	if r := ops.post("/api/v1/admin/platform/people/"+bossIdentID+"/impersonate", obj()); r.StatusCode != 200 {
		t.Fatalf("impersonate boss: %d", r.StatusCode)
	}

	// 2a. Member admin mutation (add admin + change role) -> admin_audit_log records Superuser identity/email and NULL user_id.
	var carol struct{ Id string }
	decodeStatus(t, opsTown.post("/api/v1/admin/users", obj("email", "carol@x.test", "displayName", "Carol Customer")), 200, &carol)
	if r := putJSON(&opsTown, "/api/v1/admin/users/"+carol.Id+"/role", obj("role", "user")); r.StatusCode != 200 {
		t.Fatalf("admin role change while impersonating: %d", r.StatusCode)
	}
	var auditActorUID, auditActorIdent, auditEmail *string
	if err := e.superPool.QueryRow(ctx, `SELECT actor_user_id::text, actor_identity_id::text, actor_email
		FROM admin_audit_log WHERE tenant_id = $1 AND action = 'member.role' ORDER BY created_at DESC LIMIT 1`, e.tenantID).
		Scan(&auditActorUID, &auditActorIdent, &auditEmail); err != nil {
		t.Fatal(err)
	}
	if auditActorUID != nil || auditActorIdent == nil || *auditActorIdent != noNameSuperID || auditEmail == nil || *auditEmail != "noname@harbor.app" {
		t.Fatalf("member.role audit attribution mismatch: uid=%v ident=%v email=%v", auditActorUID, auditActorIdent, auditEmail)
	}

	// 2b. Spatial / PATON creation -> patons + admin_audit_log record Superuser identity/email and NULL user_id.
	if r := opsTown.post("/api/v1/admin/patons", obj(
		"aidName", "North Buoy", "llnrOrLocalId", "LLNR-9", "waterway", "Harbor",
		"permittedPoint", obj("type", "Point", "coordinates", []float64{-70.18, 42.05}),
	)); r.StatusCode != 200 {
		t.Fatalf("create paton while impersonating: %d", r.StatusCode)
	}
	var patonUID, patonIdent *string
	if err := e.superPool.QueryRow(ctx, `SELECT created_by_user_id::text, created_by_identity_id::text
		FROM patons WHERE tenant_id = $1 AND aid_name = 'North Buoy'`, e.tenantID).
		Scan(&patonUID, &patonIdent); err != nil {
		t.Fatal(err)
	}
	if patonUID != nil || patonIdent == nil || *patonIdent != noNameSuperID {
		t.Fatalf("patons creator mismatch: uid=%v ident=%v", patonUID, patonIdent)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT actor_user_id::text, actor_identity_id::text, actor_email
		FROM admin_audit_log WHERE tenant_id = $1 AND action = 'paton.created' ORDER BY created_at DESC LIMIT 1`, e.tenantID).
		Scan(&auditActorUID, &auditActorIdent, &auditEmail); err != nil {
		t.Fatal(err)
	}
	if auditActorUID != nil || auditActorIdent == nil || *auditActorIdent != noNameSuperID || auditEmail == nil || *auditEmail != "noname@harbor.app" {
		t.Fatalf("paton.created audit attribution mismatch: uid=%v ident=%v email=%v", auditActorUID, auditActorIdent, auditEmail)
	}

	// 2c. Broadcast -> broadcasts records Superuser identity/email and NULL user_id.
	if r := opsTown.post("/api/v1/admin/messages", obj(
		"subject", "Dock notice", "body", "High tide tonight.", "channels", []string{"in_app"}, "audience", obj("everyone", true),
	)); r.StatusCode != 202 {
		t.Fatalf("broadcast while impersonating: %d", r.StatusCode)
	}
	var bcUID, bcIdent, bcEmail *string
	if err := e.superPool.QueryRow(ctx, `SELECT sender_user_id::text, sender_identity_id::text, sender_email
		FROM broadcasts WHERE tenant_id = $1 AND subject = 'Dock notice'`, e.tenantID).
		Scan(&bcUID, &bcIdent, &bcEmail); err != nil {
		t.Fatal(err)
	}
	if bcUID != nil || bcIdent == nil || *bcIdent != noNameSuperID || bcEmail == nil || *bcEmail != "noname@harbor.app" {
		t.Fatalf("broadcast attribution mismatch: uid=%v ident=%v email=%v", bcUID, bcIdent, bcEmail)
	}

	// 2d. Staff vessel photo draft upload, GET, DELETE, + commit -> vessel_photos records Superuser identity and NULL uploader_user_id.
	draftID := uuid.NewString()
	jpeg := testJPEG(t, 1600, 900)
	if r := putPhotoDraft(&opsTown, "/api/v1/admin/vessels/"+boat.Id+"/photo-drafts/"+draftID+"?purpose=gallery", "image/jpeg", jpeg, true); r.StatusCode != 201 {
		t.Fatalf("admin stage photo draft: %d", r.StatusCode)
	}
	if r := opsTown.get("/api/v1/admin/vessels/" + boat.Id + "/photo-drafts/" + draftID + "?purpose=gallery"); r.StatusCode != 200 {
		t.Fatalf("admin get photo draft: %d", r.StatusCode)
	}
	discardAdminDraft := uuid.NewString()
	if r := putPhotoDraft(&opsTown, "/api/v1/admin/vessels/"+boat.Id+"/photo-drafts/"+discardAdminDraft, "image/jpeg", jpeg, true); r.StatusCode != 201 {
		t.Fatalf("admin stage discard photo draft: %d", r.StatusCode)
	}
	if r := opsTown.get("/api/v1/admin/vessels/" + boat.Id + "/photo-drafts/" + discardAdminDraft); r.StatusCode != 200 {
		t.Fatalf("admin get discard photo draft: %d", r.StatusCode)
	}
	if r := opsTown.del("/api/v1/admin/vessels/" + boat.Id + "/photo-drafts/" + discardAdminDraft); r.StatusCode != 204 {
		t.Fatalf("admin discard photo draft: %d", r.StatusCode)
	}
	if r := opsTown.post("/api/v1/admin/vessels/"+boat.Id+"/photos/commit", obj("photoDraftIds", []string{draftID}, "caption", "Imp photo", "sharedWithOwner", true)); r.StatusCode != 201 {
		t.Fatalf("admin commit photo draft: %d", r.StatusCode)
	}
	var vpUID, vpIdent *string
	if err := e.superPool.QueryRow(ctx, `SELECT uploader_user_id::text, uploader_identity_id::text
		FROM vessel_photos WHERE vessel_id = $1::uuid`, boat.Id).
		Scan(&vpUID, &vpIdent); err != nil {
		t.Fatal(err)
	}
	if vpUID != nil || vpIdent == nil || *vpIdent != noNameSuperID {
		t.Fatalf("vessel_photos attribution mismatch: uid=%v ident=%v", vpUID, vpIdent)
	}

	// 2e. Admin application message -> author_identity_id is Superuser, author_user_id is NULL,
	// and customer-visible ApplicationMessage.authorName falls back to "Harbormaster" (not raw email).
	if r := opsTown.post("/api/v1/admin/applications/"+app.Id+"/messages", obj("body", "Please upload insurance.")); r.StatusCode != 200 {
		t.Fatalf("admin app message while impersonating: %d", r.StatusCode)
	}
	var msgUID, msgIdent *string
	if err := e.superPool.QueryRow(ctx, `SELECT author_user_id::text, author_identity_id::text
		FROM application_messages WHERE application_id = $1::uuid AND author_role = 'hm'`, app.Id).
		Scan(&msgUID, &msgIdent); err != nil {
		t.Fatal(err)
	}
	if msgUID != nil || msgIdent == nil || *msgIdent != noNameSuperID {
		t.Fatalf("application_messages attribution mismatch: uid=%v ident=%v", msgUID, msgIdent)
	}
	var msgs []struct {
		AuthorRole string `json:"authorRole"`
		AuthorName string `json:"authorName"`
	}
	decodeStatus(t, jane.get("/api/v1/applications/"+app.Id+"/messages"), 200, &msgs)
	if len(msgs) != 1 || msgs[0].AuthorRole != "hm" || msgs[0].AuthorName != "Harbormaster" {
		t.Fatalf("customer-visible application message leaked raw email or wrong label: %+v", msgs)
	}

	// 3. Superuser impersonates vessel owner (jane2@x.test) -> owner photo draft upload, GET, DELETE,
	// and ReplyFromOwnerWithDrafts check ownership against target (janeIdentID) while storing
	// Superuser (noNameSuperID) as uploader_identity_id and author_identity_id.
	if r := ops.post("/api/v1/auth/impersonation/stop", obj()); r.StatusCode != 200 {
		t.Fatalf("stop boss impersonation: %d", r.StatusCode)
	}
	if r := ops.post("/api/v1/admin/platform/people/"+janeIdentID+"/impersonate", obj()); r.StatusCode != 200 {
		t.Fatalf("impersonate jane2: %d", r.StatusCode)
	}
	ownerDraftID := uuid.NewString()
	if r := putPhotoDraft(&opsTown, "/api/v1/vessels/"+boat.Id+"/photo-drafts/"+ownerDraftID, "image/jpeg", jpeg, true); r.StatusCode != 201 {
		t.Fatalf("owner stage photo draft while impersonating: %d", r.StatusCode)
	}
	if r := opsTown.get("/api/v1/vessels/" + boat.Id + "/photo-drafts/" + ownerDraftID); r.StatusCode != 200 {
		t.Fatalf("owner get photo draft while impersonating: %d", r.StatusCode)
	}
	ownerDiscardDraftID := uuid.NewString()
	if r := putPhotoDraft(&opsTown, "/api/v1/vessels/"+boat.Id+"/photo-drafts/"+ownerDiscardDraftID, "image/jpeg", jpeg, true); r.StatusCode != 201 {
		t.Fatalf("owner stage discard photo draft while impersonating: %d", r.StatusCode)
	}
	if r := opsTown.del("/api/v1/vessels/" + boat.Id + "/photo-drafts/" + ownerDiscardDraftID); r.StatusCode != 204 {
		t.Fatalf("owner discard photo draft while impersonating: %d", r.StatusCode)
	}
	var chatMsg struct {
		ID     string        `json:"id"`
		Photos []struct{ Id string } `json:"photos"`
	}
	decodeStatus(t, opsTown.post("/api/v1/vessels/"+boat.Id+"/messages", obj(
		"body", "Here is the registration photo.", "photoDraftIds", []string{ownerDraftID},
	)), 201, &chatMsg)
	if len(chatMsg.Photos) != 1 {
		t.Fatalf("owner chat reply expected 1 promoted draft photo, got %d", len(chatMsg.Photos))
	}
	var ownerVPIdent, ownerMsgIdent *string
	var ownerVPUID *string
	if err := e.superPool.QueryRow(ctx, `SELECT uploader_user_id::text, uploader_identity_id::text
		FROM vessel_photos WHERE id = $1::uuid`, chatMsg.Photos[0].Id).
		Scan(&ownerVPUID, &ownerVPIdent); err != nil {
		t.Fatal(err)
	}
	if ownerVPUID != nil || ownerVPIdent == nil || *ownerVPIdent != noNameSuperID {
		t.Fatalf("owner draft promoted vessel_photos mismatch: uid=%v ident=%v (want %s)", ownerVPUID, ownerVPIdent, noNameSuperID)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT author_identity_id::text FROM vessel_messages WHERE id = $1::uuid`, chatMsg.ID).
		Scan(&ownerMsgIdent); err != nil {
		t.Fatal(err)
	}
	if ownerMsgIdent == nil || *ownerMsgIdent != noNameSuperID {
		t.Fatalf("owner chat vessel_messages author_identity_id mismatch: got %v, want %s", ownerMsgIdent, noNameSuperID)
	}
}
