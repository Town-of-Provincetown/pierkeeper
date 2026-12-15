package api_test

import (
	"context"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

// TestAuthorityTiersDefaultsAndListingE2E verifies that:
//   - Non-activated listed towns report the default free tier, $1 transaction fee,
//     and listed chart / TownSheet features while permits remain off.
//   - Superuser activation enables permits directly on the free tier ($1 per
//     transaction, all features on) without requiring a subscription contract.
func TestAuthorityTiersDefaultsAndListingE2E(t *testing.T) {
	e := setupAPI(t)
	importTowns(t, e)
	sa := e.superAdmin(t)

	// 1. Non-activated listed town (Truro) keeps free-tier defaults with permits off.
	var list []api.AuthorityTown
	decodeStatus(t, sa.get("/api/v1/admin/authorities"), 200, &list)
	var truro *api.AuthorityTown
	for i := range list {
		if list[i].Geoid == "2500170605" {
			truro = &list[i]
			break
		}
	}
	if truro == nil {
		t.Fatal("Truro missing from GET /admin/authorities")
	}
	if truro.Active || truro.Tier != api.Free || truro.TransactionFeeCents != 100 {
		t.Fatalf("unexpected non-activated Truro tier/fee: %+v", *truro)
	}
	if !truro.Features.Chart || !truro.Features.TownSheet || truro.Features.Messaging || truro.Features.Waitlists || truro.Features.Permits {
		t.Fatalf("unexpected non-activated Truro features: %+v", truro.Features)
	}

	var ws api.AuthorityResearchWorkspace
	decodeStatus(t, sa.get("/api/v1/admin/authorities/truro-ma/research"), 200, &ws)
	if ws.Authority.Tier != api.Free || ws.Authority.TransactionFeeCents != 100 {
		t.Fatalf("research header tier/fee = %+v", ws.Authority)
	}
	if !ws.Authority.Features.Chart || !ws.Authority.Features.TownSheet || ws.Authority.Features.Permits {
		t.Fatalf("research header features = %+v", ws.Authority.Features)
	}

	// 2. Activate Wellfleet without a subscription contract -> free tier, $1 fee, all features on.
	var activated api.MunicipalityDetail
	decodeStatus(t, sa.post("/api/v1/admin/authorities/activate", obj("townGeoid", "2500174385")), 200, &activated)
	if activated.Tier != api.Free || activated.TransactionFeeCents != 100 {
		t.Fatalf("activated Wellfleet tier/fee = %+v", activated)
	}
	if !activated.Features.Chart || !activated.Features.TownSheet || !activated.Features.Messaging || !activated.Features.Waitlists || !activated.Features.Permits {
		t.Fatalf("activated Wellfleet features = %+v", activated.Features)
	}

	var tenantCfg api.Tenant
	decodeStatus(t, e.client(t, "wellfleet-ma").get("/api/v1/tenant"), 200, &tenantCfg)
	if tenantCfg.Tier == nil || *tenantCfg.Tier != api.Free || tenantCfg.TransactionFeeCents == nil || *tenantCfg.TransactionFeeCents != 100 {
		t.Fatalf("GET /tenant after activation = %+v", tenantCfg)
	}
	if tenantCfg.Features == nil || !tenantCfg.Features.Permits || !tenantCfg.Features.Waitlists {
		t.Fatalf("GET /tenant features = %+v", tenantCfg.Features)
	}
}

// TestAuthorityTiersOverridesAndAuditE2E verifies Superuser tier/fee/feature
// overrides, validation refusals, non-superuser 403, platform audit log rows,
// Logbook activity feed recording, and public towns GeoJSON permitsDisabled flag.
func TestAuthorityTiersOverridesAndAuditE2E(t *testing.T) {
	ctx := context.Background()
	e := setupAPI(t)
	pool := importTowns(t, e)
	sa := e.superAdmin(t)

	// Activate Wellfleet first.
	var wellfleet api.MunicipalityDetail
	decodeStatus(t, sa.post("/api/v1/admin/authorities/activate", obj("townGeoid", "2500174385")), 200, &wellfleet)

	// Non-superuser town admin is refused with 403.
	if r := sa.post("/api/v1/admin/users", obj("email", "admin@ptown.test", "tenantSlug", "ptown")); r.StatusCode != 200 {
		t.Fatalf("seed tenant admin: %d", r.StatusCode)
	}
	townAdmin := e.client(t, "ptown")
	townAdmin.ensureCSRF()
	townAdmin.post("/api/v1/auth/request-password-reset", obj("email", "admin@ptown.test"))
	townAdmin.post("/api/v1/auth/set-password", obj("token", e.mailer.token(), "password", "tenantadminpw12"))
	if r := townAdmin.post("/api/v1/auth/login", obj("email", "admin@ptown.test", "password", "tenantadminpw12")); r.StatusCode != 200 {
		t.Fatalf("town admin login: %d", r.StatusCode)
	}
	if r := townAdmin.patch("/api/v1/admin/tenants/"+e.tenantA.String(), obj("tier", "custom")); r.StatusCode != 403 {
		t.Fatalf("town admin PATCH tenant tier: %d, want 403", r.StatusCode)
	}

	// Validation refusals return 400 ErrorResponse with field.
	var refusal refusalBody
	decodeStatus(t, sa.patch("/api/v1/admin/tenants/"+wellfleet.Id.String(), obj("tier", "enterprise")), 400, &refusal)
	if refusal.Field != "tier" {
		t.Fatalf("invalid tier field = %q, want tier", refusal.Field)
	}
	decodeStatus(t, sa.patch("/api/v1/admin/tenants/"+wellfleet.Id.String(), obj("transactionFeeCents", -1)), 400, &refusal)
	if refusal.Field != "transactionFeeCents" {
		t.Fatalf("negative fee field = %q, want transactionFeeCents", refusal.Field)
	}

	// Superuser updates tier, fee, and disables permits + messaging + townSheet.
	var updated api.MunicipalityDetail
	decodeStatus(t, sa.patch("/api/v1/admin/tenants/"+wellfleet.Id.String(), obj(
		"tier", "custom",
		"transactionFeeCents", 250,
		"features", obj(
			"chart", true,
			"townSheet", false,
			"messaging", false,
			"waitlists", true,
			"permits", false,
		),
	)), 200, &updated)
	if updated.Tier != api.Custom || updated.TransactionFeeCents != 250 {
		t.Fatalf("updated tier/fee = %+v", updated)
	}
	if updated.Features.Permits || updated.Features.Messaging || updated.Features.TownSheet || !updated.Features.Chart || !updated.Features.Waitlists {
		t.Fatalf("updated features = %+v", updated.Features)
	}

	// Verify platform_audit_log and activity_feed recorded the update.
	var auditAction string
	if err := pool.QueryRow(ctx, `SELECT action FROM platform_audit_log WHERE tenant_id = $1 ORDER BY created_at DESC LIMIT 1`, wellfleet.Id).Scan(&auditAction); err != nil {
		t.Fatalf("platform_audit_log query: %v", err)
	}
	if auditAction != "tenant.tier.update" {
		t.Fatalf("audit action = %q, want tenant.tier.update", auditAction)
	}
	var feedCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE tenant_id = $1 AND kind = 'setup.municipality'`, wellfleet.Id).Scan(&feedCount); err != nil || feedCount == 0 {
		t.Fatalf("activity_feed missing setup.municipality row: count=%d err=%v", feedCount, err)
	}

	// Verify public GET /towns and admin GET /admin/towns/geojson report permitsDisabled + townSheetDisabled.
	var pub townsBody
	decodeStatus(t, e.client(t, "").get("/api/v1/towns"), 200, &pub)
	wfProps := pub.props(t, "2500174385")
	if wfProps["permitsDisabled"] != true || wfProps["townSheetDisabled"] != true {
		t.Fatalf("GET /towns Wellfleet properties = %+v, want permitsDisabled=true townSheetDisabled=true", wfProps)
	}
	var adminGeo townsBody
	decodeStatus(t, sa.get("/api/v1/admin/towns/geojson"), 200, &adminGeo)
	wfAdminProps := adminGeo.props(t, "2500174385")
	if wfAdminProps["permitsDisabled"] != true || wfAdminProps["townSheetDisabled"] != true {
		t.Fatalf("GET /admin/towns/geojson Wellfleet properties = %+v, want permitsDisabled=true townSheetDisabled=true", wfAdminProps)
	}
	var factsRefusal refusalBody
	decodeStatus(t, e.client(t, "").get("/api/v1/towns/2500174385/facts"), 403, &factsRefusal)
	if factsRefusal.Field != "townSheet" {
		t.Fatalf("GET /towns/{geoid}/facts townSheet disabled field = %q, want townSheet", factsRefusal.Field)
	}

	// Verify GET /admin/authorities and research workspace reflect overrides.
	var list []api.AuthorityTown
	decodeStatus(t, sa.get("/api/v1/admin/authorities"), 200, &list)
	var found *api.AuthorityTown
	for i := range list {
		if list[i].Geoid == "2500174385" {
			found = &list[i]
			break
		}
	}
	if found == nil || found.Tier != api.Custom || found.TransactionFeeCents != 250 || found.Features.Permits {
		t.Fatalf("GET /admin/authorities override mismatch: %+v", found)
	}
}

// TestAuthorityTierFeatureGatesAndFeesE2E verifies backend feature gates (403
// when disabled) and Stripe Connect per-transaction platform application fees.
func TestAuthorityTierFeatureGatesAndFeesE2E(t *testing.T) {
	ctx := context.Background()
	e := setupMapAPI(t)
	const ptown = "ptown"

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
	sa := e.anon(t, "")
	if r := sa.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("sa login: %d", r.StatusCode)
	}

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	// 1. Seed a priced permit type and grant an invoice on default free tier ($1 fee).
	glID := glCodeID(t, admin, "7600-TIER")
	var pt struct {
		ID     string `json:"id"`
		Fields []struct {
			ID string `json:"id"`
		} `json:"fields"`
	}
	decodeStatus(t, admin.post("/api/v1/admin/permit-types", obj(
		"name", "Mooring Tier Permit",
		"priceCents", 15000,
		"glCodeId", glID,
		"active", true,
		"billingPeriod", "seasonal",
		"spatialMode", "none",
		"fields", []any{obj("label", "Notes", "type", "text", "requirement", "required_to_submit")},
	)), 200, &pt)

	holder := e.client(t, ptown)
	holder.ensureCSRF()
	if r := holder.post("/api/v1/auth/register", obj("email", "tier-boater@example.test", "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("register holder: %d", r.StatusCode)
	}
	completeProfile(t, holder)

	var appRes struct {
		Id string `json:"id"`
	}
	decodeStatus(t, holder.post("/api/v1/applications", obj(
		"permitTypeId", pt.ID,
		"fieldValues", obj(pt.Fields[0].ID, "notes"),
	)), 200, &appRes)
	if r := admin.post("/api/v1/admin/applications/"+appRes.Id+"/grant", obj("permitNumber", "TIER-1")); r.StatusCode != 204 {
		t.Fatalf("grant permit: %d", r.StatusCode)
	}
	var mine struct {
		Invoices []struct {
			ID string `json:"id"`
		} `json:"invoices"`
	}
	decodeStatus(t, holder.get("/api/v1/invoices/mine"), 200, &mine)
	if len(mine.Invoices) == 0 {
		t.Fatal("expected invoice after grant")
	}
	invoiceID := mine.Invoices[0].ID

	// Connect Stripe and verify default 100-cent ApplicationFeeCents on checkout session.
	if r := admin.post("/api/v1/admin/finance/connect", obj("contactEmail", "finance@ptown.example.gov")); r.StatusCode != 200 {
		t.Fatalf("connect stripe: %d", r.StatusCode)
	}
	var acctID string
	if err := e.superPool.QueryRow(ctx, `SELECT stripe_account_id FROM tenant_stripe_accounts WHERE tenant_id=$1`, e.tenantID).Scan(&acctID); err != nil {
		t.Fatalf("stripe account lookup: %v", err)
	}
	e.fakeStripe.SetFlags(acctID, true, true)
	if r := admin.get("/api/v1/admin/finance/status"); r.StatusCode != 200 {
		t.Fatalf("finance status: %d", r.StatusCode)
	}

	var start1 struct {
		SessionId string `json:"sessionId"`
	}
	decodeStatus(t, holder.post("/api/v1/invoices/"+invoiceID+"/checkout", nil), 200, &start1)
	if got := e.fakeStripe.Sessions[start1.SessionId].ApplicationFeeCents; got != 100 {
		t.Fatalf("default free-tier ApplicationFeeCents = %d, want 100", got)
	}
	if r := holder.post("/api/v1/checkout/cancel", obj("invoiceId", invoiceID)); r.StatusCode != 204 {
		t.Fatalf("cancel checkout: %d", r.StatusCode)
	}

	// Override transactionFeeCents to 250 -> next checkout charges 250 cents.
	if r := sa.patch("/api/v1/admin/tenants/"+e.tenantID.String(), obj("tier", "standard", "transactionFeeCents", 250)); r.StatusCode != 200 {
		t.Fatalf("update transactionFeeCents: %d", r.StatusCode)
	}
	var start2 struct {
		SessionId string `json:"sessionId"`
	}
	decodeStatus(t, holder.post("/api/v1/invoices/"+invoiceID+"/checkout", nil), 200, &start2)
	if got := e.fakeStripe.Sessions[start2.SessionId].ApplicationFeeCents; got != 250 {
		t.Fatalf("overridden ApplicationFeeCents = %d, want 250", got)
	}
	if r := holder.post("/api/v1/checkout/cancel", obj("invoiceId", invoiceID)); r.StatusCode != 204 {
		t.Fatalf("cancel second checkout: %d", r.StatusCode)
	}

	// Regression: resumed part-payment checkout caps ApplicationFeeCents at pending.AmountCents
	// when pending.AmountCents < transactionFeeCents <= invoice total.
	if r := sa.patch("/api/v1/admin/tenants/"+e.tenantID.String(), obj("transactionFeeCents", 2500)); r.StatusCode != 200 {
		t.Fatalf("set transactionFeeCents=2500: %d", r.StatusCode)
	}
	var part1 struct {
		SessionId string `json:"sessionId"`
	}
	decodeStatus(t, holder.post("/api/v1/invoices/"+invoiceID+"/checkout", obj("amountCents", 1000)), 200, &part1)
	if got := e.fakeStripe.Sessions[part1.SessionId].ApplicationFeeCents; got != 1000 {
		t.Fatalf("initial part-payment ApplicationFeeCents = %d, want 1000", got)
	}
	// Clear stripe_session_id to force checkout.go's pending-attempt resume rebuild path.
	if _, err := e.superPool.Exec(ctx, `UPDATE payments SET stripe_checkout_session_id = NULL WHERE checkout_invoice_id = $1 AND status = 'pending'`, invoiceID); err != nil {
		t.Fatalf("clear pending stripe_session_id: %v", err)
	}
	var partResume struct {
		SessionId string `json:"sessionId"`
	}
	decodeStatus(t, holder.post("/api/v1/invoices/"+invoiceID+"/checkout", obj("amountCents", 1000)), 200, &partResume)
	if got := e.fakeStripe.Sessions[partResume.SessionId].ApplicationFeeCents; got != 1000 {
		t.Fatalf("resumed part-payment ApplicationFeeCents = %d, want 1000", got)
	}
	if r := holder.post("/api/v1/checkout/cancel", obj("invoiceId", invoiceID)); r.StatusCode != 204 {
		t.Fatalf("cancel part-payment checkout: %d", r.StatusCode)
	}

	// Create a waitlist-only permit type + look up granted permit id before disabling features.
	var waitPt struct {
		ID     string `json:"id"`
		Fields []struct {
			ID string `json:"id"`
		} `json:"fields"`
	}
	decodeStatus(t, admin.post("/api/v1/admin/permit-types", obj(
		"name", "Always Waitlisted Permit",
		"priceCents", 1000,
		"glCodeId", glID,
		"active", true,
		"billingPeriod", "seasonal",
		"spatialMode", "none",
		"waitlistMode", "always",
		"fields", []any{obj("label", "Notes", "type", "text", "requirement", "required_to_submit")},
	)), 200, &waitPt)
	var permitID string
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM permits WHERE tenant_id = $1 AND permit_number = 'TIER-1'`, e.tenantID).Scan(&permitID); err != nil {
		t.Fatalf("lookup permit id: %v", err)
	}

	// 2. Disable all optional/gated features -> endpoints return 403 with field.
	if r := sa.patch("/api/v1/admin/tenants/"+e.tenantID.String(), obj(
		"features", obj(
			"chart", false,
			"townSheet", false,
			"messaging", false,
			"waitlists", false,
			"permits", false,
		),
	)); r.StatusCode != 200 {
		t.Fatalf("disable features: %d", r.StatusCode)
	}

	var gateRefusal refusalBody
	decodeStatus(t, admin.get("/api/v1/map"), 403, &gateRefusal)
	if gateRefusal.Field != "chart" {
		t.Fatalf("GET /map field = %q, want chart", gateRefusal.Field)
	}
	decodeStatus(t, admin.post("/api/v1/moorings/validate", obj("point", obj("type", "Point", "coordinates", []float64{-70.18, 42.05}))), 403, &gateRefusal)
	if gateRefusal.Field != "chart" {
		t.Fatalf("POST /moorings/validate field = %q, want chart", gateRefusal.Field)
	}
	decodeStatus(t, admin.get("/api/v1/map/depth-at?lng=-70.18&lat=42.05"), 403, &gateRefusal)
	if gateRefusal.Field != "chart" {
		t.Fatalf("GET /map/depth-at field = %q, want chart", gateRefusal.Field)
	}
	if r := admin.post("/api/v1/admin/permit-types", obj(
		"name", "Blocked Permit", "priceCents", 1000, "glCodeId", glID,
		"active", true, "billingPeriod", "seasonal", "spatialMode", "none",
	)); r.StatusCode != 403 {
		t.Fatalf("POST /admin/permit-types with permits disabled = %d, want 403", r.StatusCode)
	}
	if r := admin.put("/api/v1/admin/permit-types/"+pt.ID, obj(
		"name", "Blocked Update", "priceCents", 1000, "glCodeId", glID,
		"active", true, "billingPeriod", "seasonal", "spatialMode", "none",
	)); r.StatusCode != 403 {
		t.Fatalf("PUT /admin/permit-types/{id} with permits disabled = %d, want 403", r.StatusCode)
	}
	if r := admin.post("/api/v1/admin/permit-types/fee-sheet/commit", obj("rows", []any{})); r.StatusCode != 403 {
		t.Fatalf("POST /admin/permit-types/fee-sheet/commit with permits disabled = %d, want 403", r.StatusCode)
	}
	if r := admin.post("/api/v1/admin/vessel-types", obj("name", "Sailboat Blocked", "fields", []any{})); r.StatusCode != 403 {
		t.Fatalf("POST /admin/vessel-types with permits disabled = %d, want 403", r.StatusCode)
	}
	if r := holder.post("/api/v1/applications", obj("permitTypeId", pt.ID, "fieldValues", obj())); r.StatusCode != 403 {
		t.Fatalf("POST /applications with permits disabled = %d, want 403", r.StatusCode)
	}
	if r := admin.post("/api/v1/admin/permits/issue", obj("permitTypeId", pt.ID, "email", "someone@example.test")); r.StatusCode != 403 {
		t.Fatalf("POST /admin/permits/issue with permits disabled = %d, want 403", r.StatusCode)
	}
	if r := admin.post("/api/v1/admin/applications/"+appRes.Id+"/approve", obj()); r.StatusCode != 403 {
		t.Fatalf("POST /admin/applications/{id}/approve with permits disabled = %d, want 403", r.StatusCode)
	}
	if r := admin.post("/api/v1/admin/applications/"+appRes.Id+"/propose", obj("point", obj("type", "Point", "coordinates", []float64{-70.18, 42.05}))); r.StatusCode != 403 {
		t.Fatalf("POST /admin/applications/{id}/propose with permits disabled = %d, want 403", r.StatusCode)
	}
	if r := holder.post("/api/v1/applications/"+appRes.Id+"/accept", nil); r.StatusCode != 403 {
		t.Fatalf("POST /applications/{id}/accept with permits disabled = %d, want 403", r.StatusCode)
	}
	if r := holder.post("/api/v1/applications/"+appRes.Id+"/accept-offer", nil); r.StatusCode != 403 {
		t.Fatalf("POST /applications/{id}/accept-offer with permits disabled = %d, want 403", r.StatusCode)
	}
	if r := holder.get("/api/v1/permits/"+permitID); r.StatusCode != 403 {
		t.Fatalf("GET /permits/{id} with permits disabled = %d, want 403", r.StatusCode)
	}
	if r := admin.put("/api/v1/admin/waitlist/settings", obj("enabled", true)); r.StatusCode != 403 {
		t.Fatalf("PUT /admin/waitlist/settings with waitlists disabled = %d, want 403", r.StatusCode)
	}
	if r := admin.get("/api/v1/admin/waitlist?permitTypeId="+pt.ID); r.StatusCode != 403 {
		t.Fatalf("GET /admin/waitlist with waitlists disabled = %d, want 403", r.StatusCode)
	}
	if r := admin.put("/api/v1/admin/applications/"+appRes.Id+"/public-waitlist", obj("suppressed", false)); r.StatusCode != 403 {
		t.Fatalf("PUT /admin/applications/{id}/public-waitlist with waitlists disabled = %d, want 403", r.StatusCode)
	}
	if r := holder.post("/api/v1/applications/"+appRes.Id+"/decline-offer", obj("stay", true)); r.StatusCode != 403 {
		t.Fatalf("POST /applications/{id}/decline-offer with waitlists disabled = %d, want 403", r.StatusCode)
	}
	if r := admin.post("/api/v1/admin/permit-types/"+pt.ID+"/offer-next", nil); r.StatusCode != 403 {
		t.Fatalf("POST /admin/permit-types/{id}/offer-next with waitlists disabled = %d, want 403", r.StatusCode)
	}
	if r := admin.get("/api/v1/public/waitlists"); r.StatusCode != 404 {
		t.Fatalf("GET /public/waitlists with waitlists disabled = %d, want 404", r.StatusCode)
	}
	if r := admin.post("/api/v1/admin/messages/preview", obj("audience", obj("everyone", true))); r.StatusCode != 403 {
		t.Fatalf("POST /admin/messages/preview with messaging disabled = %d, want 403", r.StatusCode)
	}
	if r := admin.post("/api/v1/admin/applications/"+appRes.Id+"/request-info", obj("body", "Need registration")); r.StatusCode != 403 {
		t.Fatalf("POST /admin/applications/{id}/request-info with messaging disabled = %d, want 403", r.StatusCode)
	}

	// With permits enabled and waitlists disabled, applying onto a waitlist-only type returns 403 (field waitlists).
	if r := sa.patch("/api/v1/admin/tenants/"+e.tenantID.String(), obj(
		"features", obj(
			"chart", true,
			"townSheet", true,
			"messaging", true,
			"waitlists", false,
			"permits", true,
		),
	)); r.StatusCode != 200 {
		t.Fatalf("enable permits with waitlists disabled: %d", r.StatusCode)
	}
	var wlApplyRefusal refusalBody
	decodeStatus(t, holder.post("/api/v1/applications", obj(
		"permitTypeId", waitPt.ID,
		"fieldValues", obj(waitPt.Fields[0].ID, "waitlist me"),
	)), 403, &wlApplyRefusal)
	if wlApplyRefusal.Field != "waitlists" {
		t.Fatalf("POST /applications waitlist disabled field = %q, want waitlists", wlApplyRefusal.Field)
	}

	// Re-enable permits -> creating permit types succeeds again.
	if r := sa.patch("/api/v1/admin/tenants/"+e.tenantID.String(), obj(
		"features", obj(
			"chart", true,
			"townSheet", true,
			"messaging", true,
			"waitlists", true,
			"permits", true,
		),
	)); r.StatusCode != 200 {
		t.Fatalf("re-enable features: %d", r.StatusCode)
	}
	if r := admin.post("/api/v1/admin/permit-types", obj(
		"name", "Restored Permit", "priceCents", 2000, "glCodeId", glID,
		"active", true, "billingPeriod", "seasonal", "spatialMode", "none",
		"fields", []any{obj("label", "Notes", "type", "text", "requirement", "required_to_submit")},
	)); r.StatusCode != 200 {
		t.Fatalf("POST /admin/permit-types after re-enable = %d, want 200", r.StatusCode)
	}
}
