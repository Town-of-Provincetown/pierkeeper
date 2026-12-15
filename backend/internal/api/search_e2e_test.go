package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

func TestUniversalSearchE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	const ptown = "ptown"
	const chatham = "chatham"

	// Anonymous callers receive 401 on both town and root paths.
	if r := e.anon(t, ptown).get("/api/v1/search?q=kestrel"); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anon town search: want 401, got %d", r.StatusCode)
	}
	if r := e.anon(t, "").get("/api/v1/search?q=kestrel"); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anon root search: want 401, got %d", r.StatusCode)
	}

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	// Blank query returns empty groups.
	var blank api.SearchResult
	decodeStatus(t, admin.get("/api/v1/search?q=%20"), 200, &blank)
	if len(blank.People) != 0 || len(blank.Vessels) != 0 || len(blank.Moorings) != 0 || len(blank.Slips) != 0 || len(blank.Permits) != 0 {
		t.Fatalf("blank query should return empty groups, got %+v", blank)
	}

	// Seed a second tenant (chatham) with distinct records to verify tenant isolation.
	var chathamID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ($1, $2) RETURNING id`, chatham, "Chatham Harbor").Scan(&chathamID); err != nil {
		t.Fatalf("insert chatham tenant: %v", err)
	}
	const chathamAdminEmail = "admin@chatham.test"
	chathamHash, err := auth.Hash("secretpassword12")
	if err != nil {
		t.Fatal(err)
	}
	var chathamAdminIdentID, chathamAdminID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `
		WITH i AS (
			INSERT INTO identities (password_hash, display_name, is_platform_admin, status)
			VALUES ($1, 'Chatham Admin', false, 'active') RETURNING id
		),
		ie AS (
			INSERT INTO identity_emails (identity_id, email, is_primary, verified_at)
			SELECT id, $2, true, now() FROM i
		)
		SELECT id FROM i
	`, chathamHash, chathamAdminEmail).Scan(&chathamAdminIdentID); err != nil {
		t.Fatalf("insert chatham admin identity: %v", err)
	}
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, $3, 'admin', 'active') RETURNING id
	`, chathamID, chathamAdminIdentID, chathamAdminEmail).Scan(&chathamAdminID); err != nil {
		t.Fatalf("insert chatham admin user: %v", err)
	}
	chathamAdmin := e.client(t, chatham)
	chathamAdmin.ensureCSRF()
	if r := chathamAdmin.post("/api/v1/auth/login", obj("email", chathamAdminEmail, "password", "secretpassword12")); r.StatusCode != 200 {
		t.Fatalf("chatham admin login: %d", r.StatusCode)
	}

	// Seed two customers in ptown: Alice (with emergency contact, authorized contact, vessel, mooring, slip, permit)
	// and Bob (different customer, to test Customer-level record isolation).
	const aliceEmail = "alice@ptown.test"
	const bobEmail = "bob@ptown.test"
	alice := e.client(t, ptown)
	alice.ensureCSRF()
	if r := alice.post("/api/v1/auth/register", obj("email", aliceEmail, "password", "supersecret12", "displayName", "Alice Marina")); r.StatusCode != 200 {
		t.Fatalf("register alice: %d", r.StatusCode)
	}
	e.giveRecord(t, aliceEmail)

	bob := e.client(t, ptown)
	bob.ensureCSRF()
	if r := bob.post("/api/v1/auth/register", obj("email", bobEmail, "password", "supersecret12", "displayName", "Bob Skipper")); r.StatusCode != 200 {
		t.Fatalf("register bob: %d", r.StatusCode)
	}
	e.giveRecord(t, bobEmail)

	// Configure emergency contact profile field and update Alice's + Bob's identity profiles.
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO profile_fields (tenant_id, field_key, label, field_type, requirement, position, built_in)
		VALUES ($1, 'emergency_contact', 'Emergency contact', 'text', 'optional', 10, false)
	`, e.tenantID); err != nil {
		t.Fatalf("insert emergency profile field: %v", err)
	}

	var aliceUserID, aliceIdentityID string
	if err := e.superPool.QueryRow(ctx, `
		SELECT u.id::text, u.identity_id::text FROM users u
		JOIN identity_emails ie ON ie.identity_id = u.identity_id
		WHERE u.tenant_id = $1 AND ie.email = $2
	`, e.tenantID, aliceEmail).Scan(&aliceUserID, &aliceIdentityID); err != nil {
		t.Fatalf("lookup alice ids: %v", err)
	}
	var bobUserID, bobIdentityID string
	if err := e.superPool.QueryRow(ctx, `
		SELECT u.id::text, u.identity_id::text FROM users u
		JOIN identity_emails ie ON ie.identity_id = u.identity_id
		WHERE u.tenant_id = $1 AND ie.email = $2
	`, e.tenantID, bobEmail).Scan(&bobUserID, &bobIdentityID); err != nil {
		t.Fatalf("lookup bob ids: %v", err)
	}

	aliceProfile, _ := json.Marshal(map[string]any{
		"emergency_contact": "Sam Shore 508-555-0199",
		"authorized_contacts": []map[string]any{
			{"name": "Pat Mate", "role": "First Mate", "phone": "+15085550188", "email": "pat@mate.test"},
		},
	})
	if _, err := e.superPool.Exec(ctx, `UPDATE identities SET phone = '+15085550142', profile_values = $1 WHERE id = $2`, aliceProfile, aliceIdentityID); err != nil {
		t.Fatalf("update alice identity: %v", err)
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE identities SET phone = '+15085550222' WHERE id = $1`, bobIdentityID); err != nil {
		t.Fatalf("update bob identity: %v", err)
	}

	// Create insurance policy + vessel for Alice and Bob, plus an unregistered global vessel for Alice.
	var types []struct{ Id, Slug string }
	decode(t, admin.get("/api/v1/vessel-types"), &types)
	if len(types) == 0 {
		t.Fatal("expected seeded vessel types")
	}
	vesselTypeID := types[0].Id

	var alicePol struct{ Id string }
	decodeStatus(t, alice.post("/api/v1/insurance-policies", obj(
		"insuredName", "Alice Marina",
		"provider", "Cape Marine",
		"policyNumber", "CM-100",
		"agentName", "Dana Broker",
		"agentPhone", "+15085550177",
		"agentEmail", "dana@broker.test",
	)), 200, &alicePol)

	var aliceVessel struct{ Id string }
	decodeStatus(t, alice.post("/api/v1/vessels", obj(
		"vesselTypeId", vesselTypeID, "name", "Kestrel", "lengthFt", 24, "commercial", false, "insurancePolicyId", alicePol.Id,
	)), 200, &aliceVessel)

	var alicePrivateVessel struct{ Id string }
	decodeStatus(t, alice.post("/api/v1/vessels", obj(
		"vesselTypeId", vesselTypeID, "name", "Secret Dinghy", "lengthFt", 10, "commercial", false,
	)), 200, &alicePrivateVessel)

	var bobVessel struct{ Id string }
	decodeStatus(t, bob.post("/api/v1/vessels", obj(
		"vesselTypeId", vesselTypeID, "name", "Sea Osprey", "lengthFt", 28, "commercial", false,
	)), 200, &bobVessel)

	// Seed mooring, slip (inventory unit), permit type, and permits in ptown.
	var mooringID string
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO moorings (tenant_id, geom, status, label, owner_user_id, holder_name, vessel_name, permit_number)
		VALUES ($1, ST_GeomFromText('POINT(-70.181 42.049)', 4326), 'assigned', 'A-07', $2, 'Alice Marina', 'Kestrel', 'PT-2026-07')
		RETURNING id::text
	`, e.tenantID, aliceUserID).Scan(&mooringID); err != nil {
		t.Fatalf("insert alice mooring: %v", err)
	}
	var bobMooringID string
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO moorings (tenant_id, geom, status, label, owner_user_id, holder_name, vessel_name, permit_number)
		VALUES ($1, ST_GeomFromText('POINT(-70.182 42.050)', 4326), 'assigned', 'B-12', $2, 'Bob Skipper', 'Sea Osprey', 'PT-2026-12')
		RETURNING id::text
	`, e.tenantID, bobUserID).Scan(&bobMooringID); err != nil {
		t.Fatalf("insert bob mooring: %v", err)
	}

	// Inventory tree + slip unit in ptown.
	var dockRootID, slipUnitID, bobSlipUnitID string
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO inventory_nodes (tenant_id, parent_id, root_id, path, kind, name, slug, position, active)
		VALUES ($1, NULL, gen_random_uuid(), ARRAY[]::uuid[], 'group', 'MacMillan Dock', 'macmillan-dock', 0, true)
		RETURNING id::text
	`, e.tenantID).Scan(&dockRootID); err != nil {
		t.Fatalf("insert dock root: %v", err)
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE inventory_nodes SET root_id = id, path = ARRAY[id] WHERE id = $1`, dockRootID); err != nil {
		t.Fatalf("fix root path: %v", err)
	}
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO inventory_nodes (tenant_id, parent_id, root_id, path, kind, name, code, position, active, capacity)
		VALUES ($1, $2::uuid, $2::uuid, ARRAY[$2::uuid], 'unit', 'Slip 14', 'SL-14', 0, true, 1)
		RETURNING id::text
	`, e.tenantID, dockRootID).Scan(&slipUnitID); err != nil {
		t.Fatalf("insert alice slip: %v", err)
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE inventory_nodes SET path = ARRAY[root_id, id] WHERE id = $1`, slipUnitID); err != nil {
		t.Fatalf("fix slip path: %v", err)
	}
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO inventory_nodes (tenant_id, parent_id, root_id, path, kind, name, code, position, active, capacity)
		VALUES ($1, $2::uuid, $2::uuid, ARRAY[$2::uuid], 'unit', 'Slip 99', 'SL-99', 1, true, 1)
		RETURNING id::text
	`, e.tenantID, dockRootID).Scan(&bobSlipUnitID); err != nil {
		t.Fatalf("insert bob slip: %v", err)
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE inventory_nodes SET path = ARRAY[root_id, id] WHERE id = $1`, bobSlipUnitID); err != nil {
		t.Fatalf("fix bob slip path: %v", err)
	}

	var permitType struct{ Id string }
	decodeStatus(t, admin.post("/api/v1/admin/permit-types", obj(
		"name", "Seasonal Mooring", "priceCents", 12000, "glCodeId", glCodeID(t, admin, "4000-SR"),
		"active", true, "billingPeriod", "annual", "spatialMode", "none", "requiresVessel", true,
	)), 200, &permitType)

	// Issue permit for Alice (links Kestrel -> tenant_vessel_usage + mooring + permit PT-2026-07)
	// and also a slip permit for Alice on SL-14, and a permit for Bob on B-12 / SL-99.
	var aliceAppID string
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, vessel_id, vessel_name)
		VALUES ($1, $2::uuid, $3::uuid, 1001, 'granted', $4::uuid, 'Kestrel')
		RETURNING id::text
	`, e.tenantID, aliceUserID, permitType.Id, aliceVessel.Id).Scan(&aliceAppID); err != nil {
		t.Fatalf("insert alice app: %v", err)
	}
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id, permit_number, status, mooring_id)
		VALUES ($1, $2::uuid, $3::uuid, $4::uuid, 'PT-2026-07', 'active', $5::uuid)
	`, e.tenantID, permitType.Id, aliceAppID, aliceUserID, mooringID); err != nil {
		t.Fatalf("insert alice mooring permit: %v", err)
	}
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_number, status, inventory_unit_id)
		VALUES ($1, $2::uuid, $3::uuid, 'PT-SLIP-14', 'active', $4::uuid)
	`, e.tenantID, permitType.Id, aliceUserID, slipUnitID); err != nil {
		t.Fatalf("insert alice slip permit: %v", err)
	}

	var bobAppID string
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, vessel_id, vessel_name)
		VALUES ($1, $2::uuid, $3::uuid, 1002, 'granted', $4::uuid, 'Sea Osprey')
		RETURNING id::text
	`, e.tenantID, bobUserID, permitType.Id, bobVessel.Id).Scan(&bobAppID); err != nil {
		t.Fatalf("insert bob app: %v", err)
	}
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id, permit_number, status, mooring_id, inventory_unit_id)
		VALUES ($1, $2::uuid, $3::uuid, $4::uuid, 'PT-2026-12', 'active', $5::uuid, $6::uuid)
	`, e.tenantID, permitType.Id, bobAppID, bobUserID, bobMooringID, bobSlipUnitID); err != nil {
		t.Fatalf("insert bob permit: %v", err)
	}

	// Seed an unrelated person + mooring in Chatham to verify cross-tenant isolation.
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO moorings (tenant_id, geom, status, label, holder_name, vessel_name, permit_number)
		VALUES ($1, ST_GeomFromText('POINT(-69.95 41.67)', 4326), 'assigned', 'CH-99', 'Alice Chatham', 'Kestrel Two', 'CH-2026-99')
	`, chathamID); err != nil {
		t.Fatalf("insert chatham mooring: %v", err)
	}
	_ = chathamAdminID

	t.Run("admin matches partial phone, emergency contact, authorized contacts, vessel, mooring, slip, and permit", func(t *testing.T) {
		// Partial phone match on Alice's phone ("555-0142")
		var byPhone api.SearchResult
		decodeStatus(t, admin.get("/api/v1/search?q=555-0142"), 200, &byPhone)
		if len(byPhone.People) != 1 || byPhone.People[0].Name != "Alice Marina" {
			t.Fatalf("partial phone match: want Alice Marina, got %+v", byPhone.People)
		}
		p := byPhone.People[0]
		if p.EmergencyContactName == nil || *p.EmergencyContactName != "Sam Shore" {
			t.Fatalf("expected emergency contact name Sam Shore, got %v", p.EmergencyContactName)
		}
		if p.EmergencyContactPhone == nil || *p.EmergencyContactPhone != "508-555-0199" {
			t.Fatalf("expected emergency contact phone 508-555-0199, got %v", p.EmergencyContactPhone)
		}
		if len(p.AuthorizedContacts) < 2 {
			t.Fatalf("expected authorized contacts (profile + agent), got %+v", p.AuthorizedContacts)
		}
		if p.QuickAction.Label != "Issue a permit" || !strings.Contains(p.QuickAction.To, "/console/issue?customer="+aliceUserID) {
			t.Fatalf("unexpected person quick action: %+v", p.QuickAction)
		}

		// Partial phone match on emergency contact phone ("5550199")
		var byECPhone api.SearchResult
		decodeStatus(t, admin.get("/api/v1/search?q=5550199"), 200, &byECPhone)
		if len(byECPhone.People) != 1 || byECPhone.People[0].Name != "Alice Marina" {
			t.Fatalf("emergency contact phone match: want Alice Marina, got %+v", byECPhone.People)
		}

		// Vessel match (and Secret Dinghy is NOT in tenant_vessel_usage so admin must NOT see it!)
		var byVessel api.SearchResult
		decodeStatus(t, admin.get("/api/v1/search?q=Kestrel"), 200, &byVessel)
		if len(byVessel.Vessels) != 1 || byVessel.Vessels[0].Name != "Kestrel" {
			t.Fatalf("vessel match: want Kestrel, got %+v", byVessel.Vessels)
		}
		if byVessel.Vessels[0].QuickAction.Label != "Issue a permit" {
			t.Fatalf("expected vessel quick action Issue a permit, got %+v", byVessel.Vessels[0].QuickAction)
		}
		// Never leak Chatham mooring or Kestrel Two into ptown search!
		for _, m := range byVessel.Moorings {
			if m.Label == "CH-99" {
				t.Fatalf("cross-tenant leak: chatham mooring returned in ptown")
			}
		}

		var secret api.SearchResult
		decodeStatus(t, admin.get("/api/v1/search?q=Secret%20Dinghy"), 200, &secret)
		if len(secret.Vessels) != 0 {
			t.Fatalf("admin must not see unused global vessel Secret Dinghy, got %+v", secret.Vessels)
		}

		// Mooring match
		var byMooring api.SearchResult
		decodeStatus(t, admin.get("/api/v1/search?q=A-07"), 200, &byMooring)
		if len(byMooring.Moorings) != 1 || byMooring.Moorings[0].Label != "A-07" {
			t.Fatalf("mooring match: want A-07, got %+v", byMooring.Moorings)
		}

		// Slip match
		var bySlip api.SearchResult
		decodeStatus(t, admin.get("/api/v1/search?q=SL-14"), 200, &bySlip)
		if len(bySlip.Slips) != 1 || bySlip.Slips[0].Code == nil || *bySlip.Slips[0].Code != "SL-14" {
			t.Fatalf("slip match: want SL-14, got %+v", bySlip.Slips)
		}

		// Permit match
		var byPermit api.SearchResult
		decodeStatus(t, admin.get("/api/v1/search?q=PT-2026-07"), 200, &byPermit)
		if len(byPermit.Permits) != 1 || byPermit.Permits[0].PermitKey != "PT-2026-07" {
			t.Fatalf("permit match: want PT-2026-07, got %+v", byPermit.Permits)
		}
	})

	t.Run("tenant isolation: chatham admin sees only chatham records", func(t *testing.T) {
		var res api.SearchResult
		decodeStatus(t, chathamAdmin.get("/api/v1/search?q=Alice"), 200, &res)
		if len(res.People) != 0 {
			t.Fatalf("chatham admin must not see ptown Alice, got %+v", res.People)
		}
		if len(res.Moorings) != 1 || res.Moorings[0].Label != "CH-99" {
			t.Fatalf("chatham admin should see CH-99 only, got %+v", res.Moorings)
		}
	})

	t.Run("customer scoping: Alice sees only her own records and never Bob's", func(t *testing.T) {
		// Search for Bob's records as Alice -> empty!
		var bobSearch api.SearchResult
		decodeStatus(t, alice.get("/api/v1/search?q=Bob"), 200, &bobSearch)
		if len(bobSearch.People) != 0 || len(bobSearch.Vessels) != 0 || len(bobSearch.Moorings) != 0 || len(bobSearch.Slips) != 0 || len(bobSearch.Permits) != 0 {
			t.Fatalf("alice should see no records for Bob, got %+v", bobSearch)
		}
		decodeStatus(t, alice.get("/api/v1/search?q=Sea%20Osprey"), 200, &bobSearch)
		if len(bobSearch.Vessels) != 0 || len(bobSearch.Permits) != 0 {
			t.Fatalf("alice should not see Bob's vessel or permit, got %+v", bobSearch)
		}
		decodeStatus(t, alice.get("/api/v1/search?q=B-12"), 200, &bobSearch)
		if len(bobSearch.Moorings) != 0 {
			t.Fatalf("alice should not see Bob's mooring B-12, got %+v", bobSearch)
		}
		decodeStatus(t, alice.get("/api/v1/search?q=SL-99"), 200, &bobSearch)
		if len(bobSearch.Slips) != 0 {
			t.Fatalf("alice should not see Bob's slip SL-99, got %+v", bobSearch)
		}

		// Search for Alice's own records as Alice -> returns her own with customer quick actions!
		var ownVessel api.SearchResult
		decodeStatus(t, alice.get("/api/v1/search?q=Secret%20Dinghy"), 200, &ownVessel)
		if len(ownVessel.Vessels) != 1 || ownVessel.Vessels[0].To != "/account/vessels/"+alicePrivateVessel.Id {
			t.Fatalf("alice should see her own Secret Dinghy, got %+v", ownVessel.Vessels)
		}
		if ownVessel.Vessels[0].QuickAction.Label != "Apply for a permit" {
			t.Fatalf("unexpected customer vessel quick action: %+v", ownVessel.Vessels[0].QuickAction)
		}

		var ownMooring api.SearchResult
		decodeStatus(t, alice.get("/api/v1/search?q=A-07"), 200, &ownMooring)
		if len(ownMooring.Moorings) != 1 || ownMooring.Moorings[0].QuickAction.Label != "Show on map" {
			t.Fatalf("alice should see her own mooring A-07, got %+v", ownMooring.Moorings)
		}

		var ownSlip api.SearchResult
		decodeStatus(t, alice.get("/api/v1/search?q=SL-14"), 200, &ownSlip)
		if len(ownSlip.Slips) != 1 || ownSlip.Slips[0].QuickAction.To != "/permits/PT-SLIP-14" {
			t.Fatalf("alice should see her own slip SL-14, got %+v", ownSlip.Slips)
		}

		var ownPermit api.SearchResult
		decodeStatus(t, alice.get("/api/v1/search?q=PT-2026-07"), 200, &ownPermit)
		if len(ownPermit.Permits) != 1 || ownPermit.Permits[0].To != "/permits/PT-2026-07" {
			t.Fatalf("alice should see her own permit PT-2026-07, got %+v", ownPermit.Permits)
		}
	})

	t.Run("signed-in person without town record gets 200 empty town results", func(t *testing.T) {
		noRecordUser := e.client(t, ptown)
		noRecordUser.ensureCSRF()
		if r := noRecordUser.post("/api/v1/auth/register", obj("email", "visitor@outside.test", "password", "supersecret12", "displayName", "Outside Visitor")); r.StatusCode != 200 {
			t.Fatalf("register outside visitor: %d", r.StatusCode)
		}
		var res api.SearchResult
		decodeStatus(t, noRecordUser.get("/api/v1/search?q=Alice"), 200, &res)
		if len(res.People) != 0 || len(res.Moorings) != 0 {
			t.Fatalf("outside visitor must see 0 ptown records, got %+v", res)
		}
	})

	t.Run("superuser scoping: standing access in town, membership-only at root", func(t *testing.T) {
		suHash, err := auth.Hash("superadminpw12")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.superPool.Exec(ctx, `
			WITH i AS (
				INSERT INTO identities (password_hash, display_name, is_platform_admin, status)
				VALUES ($1, 'Super User', true, 'active')
				RETURNING id
			)
			INSERT INTO identity_emails (identity_id, email, is_primary, verified_at)
			SELECT id, 'ops@harbor.app', true, now() FROM i
		`, suHash); err != nil {
			t.Fatalf("seed superuser: %v", err)
		}

		rootSuper := e.client(t, "")
		rootSuper.ensureCSRF()
		if r := rootSuper.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
			t.Fatalf("root superuser login: %d", r.StatusCode)
		}

		ptownSuper := e.client(t, ptown)
		ptownSuper.ensureCSRF()
		if r := ptownSuper.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
			t.Fatalf("ptown superuser login: %d", r.StatusCode)
		}

		// Inside /ptown/, superuser has standing town-admin access and sees ptown's Alice.
		var inTown api.SearchResult
		decodeStatus(t, ptownSuper.get("/api/v1/search?q=Alice"), 200, &inTown)
		if len(inTown.People) != 1 || inTown.People[0].Name != "Alice Marina" {
			t.Fatalf("superuser inside ptown should see Alice, got %+v", inTown.People)
		}

		// At root without an explicit town admin grant, superuser sees no ptown/chatham customer PII.
		var atRootBefore api.SearchResult
		decodeStatus(t, rootSuper.get("/api/v1/search?q=Alice"), 200, &atRootBefore)
		if len(atRootBefore.People) != 0 {
			t.Fatalf("superuser at root without grant should not see town customer Alice, got %+v", atRootBefore.People)
		}

		// After explicit grant to ptown, root search includes ptown (with tenantSlug) but still NOT chatham.
		if r := rootSuper.post("/api/v1/admin/users", obj("email", "ops@harbor.app", "tenantSlug", ptown)); r.StatusCode != 200 {
			t.Fatalf("grant ptown admin to superuser: %d", r.StatusCode)
		}
		var atRootAfter api.SearchResult
		decodeStatus(t, rootSuper.get("/api/v1/search?q=Alice"), 200, &atRootAfter)
		if len(atRootAfter.People) != 1 || atRootAfter.People[0].TenantSlug == nil || *atRootAfter.People[0].TenantSlug != ptown {
			t.Fatalf("superuser at root with ptown grant should see ptown Alice only, got %+v", atRootAfter)
		}
		for _, m := range atRootAfter.Moorings {
			if m.TenantSlug != nil && *m.TenantSlug == chatham {
				t.Fatalf("superuser at root must not see ungranted chatham mooring, got %+v", m)
			}
		}
	})
}
