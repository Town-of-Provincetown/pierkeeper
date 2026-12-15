package api_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

// glCodeID find-or-creates a GL registry entry via the admin API and returns its id —
// the fixture path for every permit-type-creating e2e test since glCode became an FK
// into the per-tenant gl_codes registry (migration 0061). The client must be a
// logged-in admin at the target tenant's host.
func glCodeID(t *testing.T, c *client, code string) string {
	t.Helper()
	r := c.post("/api/v1/admin/gl-codes", obj("code", code))
	if r.StatusCode != 200 {
		t.Fatalf("create gl code %q: status %d", code, r.StatusCode)
	}
	var out struct {
		Id string `json:"id"`
	}
	decode(t, r, &out)
	return out.Id
}

// TestPermitTypeBuilderE2E exercises the permit-type builder: create with typed fields
// + inventory links, read them back, update (replace) the sets, validation failures, and
// the admin guard.
func TestPermitTypeBuilderE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	// --- create a "Kayak rack" permit type: monthly, two fields, sells one inventory root ---
	root, _ := seedInventory(t, e.superPool, e.tenantID, "Rack A", 2)
	body := obj(
		"name", "Kayak rack", "priceCents", 12000, "glCodeId", glCodeID(t, admin, "4200-KAYAK"), "active", true,
		"billingPeriod", "monthly", "spatialMode", "inventory", "waitlistFeeCents", 5000,
		"waitlistMode", "when_full", "capacityMode", "fixed", "capacity", 10, "waitlistAutoOffer", true,
		"expirationMode", "interval", "expirationIntervalMonths", 24, "renewable", true, "renewalGraceDays", 30,
		"fields", []any{
			obj("label", "Vessel color", "type", "text", "requirement", "required_to_submit"),
			obj("label", "Size", "type", "select", "requirement", "optional", "options", []string{"S", "M", "L"}),
		},
		"inventoryNodeIds", []string{root.String()},
	)
	var created struct {
		Id                       string `json:"id"`
		BillingPeriod            string `json:"billingPeriod"`
		SpatialMode              string `json:"spatialMode"`
		WaitlistFeeCents         int    `json:"waitlistFeeCents"`
		WaitlistMode             string `json:"waitlistMode"`
		CapacityMode             string `json:"capacityMode"`
		Capacity                 int    `json:"capacity"`
		WaitlistAutoOffer        bool   `json:"waitlistAutoOffer"`
		ExpirationMode           string `json:"expirationMode"`
		ExpirationIntervalMonths int    `json:"expirationIntervalMonths"`
		Renewable                bool   `json:"renewable"`
		RenewalGraceDays         int    `json:"renewalGraceDays"`
		Fields                   []struct {
			Label       string   `json:"label"`
			Type        string   `json:"type"`
			Requirement string   `json:"requirement"`
			Options     []string `json:"options"`
		} `json:"fields"`
		InventoryNodeIds []string `json:"inventoryNodeIds"`
	}
	decode(t, admin.post("/api/v1/admin/permit-types", body), &created)
	if created.Id == "" || created.BillingPeriod != "monthly" || created.SpatialMode != "inventory" {
		t.Fatalf("create permit type: %+v", created)
	}
	if created.WaitlistFeeCents != 5000 {
		t.Fatalf("create waitlistFeeCents: want 5000, got %d", created.WaitlistFeeCents)
	}
	// A permit that sells places takes its quantity from them: the fixed 10 of the request is
	// not kept, so the type and its places never give two quantities.
	if created.WaitlistMode != "when_full" || created.CapacityMode != "inventory" || created.Capacity != 0 || !created.WaitlistAutoOffer {
		t.Fatalf("create capacity/waitlist policy not echoed: %+v", created)
	}
	if created.ExpirationMode != "interval" || created.ExpirationIntervalMonths != 24 || !created.Renewable || created.RenewalGraceDays != 30 {
		t.Fatalf("create expiration/renewal policy not echoed: %+v", created)
	}
	if len(created.Fields) != 2 || created.Fields[0].Label != "Vessel color" || created.Fields[0].Requirement != "required_to_submit" {
		t.Fatalf("fields not returned: %+v", created.Fields)
	}
	if created.Fields[1].Type != "select" || len(created.Fields[1].Options) != 3 {
		t.Fatalf("select options not returned: %+v", created.Fields[1])
	}
	if len(created.InventoryNodeIds) != 1 || created.InventoryNodeIds[0] != root.String() {
		t.Fatalf("inventory links not returned: %+v", created.InventoryNodeIds)
	}

	// --- update: switch to a single field, drop the links by changing mode to none ---
	upd := obj(
		"name", "Kayak rack", "priceCents", 15000, "glCodeId", glCodeID(t, admin, "4200-KAYAK"), "active", true,
		"billingPeriod", "seasonal", "spatialMode", "none", "waitlistFeeCents", 7500,
		"waitlistMode", "none", "capacityMode", "unlimited", "capacity", 0, "waitlistAutoOffer", false,
		"expirationMode", "calendar_year_end", "expirationIntervalMonths", 0, "renewable", false, "renewalGraceDays", 0,
		"fields", []any{obj("label", "Notes", "type", "text")},
	)
	if r := putJSON(admin, "/api/v1/admin/permit-types/"+created.Id, upd); r.StatusCode != 200 {
		t.Fatalf("update permit type: %d", r.StatusCode)
	}
	var list []struct {
		Id                       string `json:"id"`
		PriceCents               int    `json:"priceCents"`
		BillingPeriod            string `json:"billingPeriod"`
		SpatialMode              string `json:"spatialMode"`
		WaitlistFeeCents         int    `json:"waitlistFeeCents"`
		WaitlistMode             string `json:"waitlistMode"`
		CapacityMode             string `json:"capacityMode"`
		Capacity                 int    `json:"capacity"`
		WaitlistAutoOffer        bool   `json:"waitlistAutoOffer"`
		ExpirationMode           string `json:"expirationMode"`
		ExpirationIntervalMonths int    `json:"expirationIntervalMonths"`
		Renewable                bool   `json:"renewable"`
		RenewalGraceDays         int    `json:"renewalGraceDays"`
		Fields                   []any  `json:"fields"`
		InventoryNodeIds         []any  `json:"inventoryNodeIds"`
	}
	decode(t, admin.get("/api/v1/admin/permit-types"), &list)
	// Besides the built-in Mooring type (spatial_mode='mooring'), only the Kayak rack we built.
	var built []struct {
		Id                       string `json:"id"`
		PriceCents               int    `json:"priceCents"`
		BillingPeriod            string `json:"billingPeriod"`
		SpatialMode              string `json:"spatialMode"`
		WaitlistFeeCents         int    `json:"waitlistFeeCents"`
		WaitlistMode             string `json:"waitlistMode"`
		CapacityMode             string `json:"capacityMode"`
		Capacity                 int    `json:"capacity"`
		WaitlistAutoOffer        bool   `json:"waitlistAutoOffer"`
		ExpirationMode           string `json:"expirationMode"`
		ExpirationIntervalMonths int    `json:"expirationIntervalMonths"`
		Renewable                bool   `json:"renewable"`
		RenewalGraceDays         int    `json:"renewalGraceDays"`
		Fields                   []any  `json:"fields"`
		InventoryNodeIds         []any  `json:"inventoryNodeIds"`
	}
	for _, p := range list {
		if p.SpatialMode != "mooring" {
			built = append(built, p)
		}
	}
	if len(built) != 1 {
		t.Fatalf("expected 1 non-mooring permit type, got %d", len(built))
	}
	pt := built[0]
	if pt.PriceCents != 15000 || pt.BillingPeriod != "seasonal" || pt.SpatialMode != "none" {
		t.Fatalf("update not applied: %+v", pt)
	}
	if pt.WaitlistFeeCents != 7500 {
		t.Fatalf("update waitlistFeeCents: want 7500, got %d", pt.WaitlistFeeCents)
	}
	if pt.WaitlistMode != "none" || pt.CapacityMode != "unlimited" || pt.Capacity != 0 || pt.WaitlistAutoOffer {
		t.Fatalf("update capacity/waitlist policy not applied: %+v", pt)
	}
	if pt.ExpirationMode != "calendar_year_end" || pt.ExpirationIntervalMonths != 0 || pt.Renewable || pt.RenewalGraceDays != 0 {
		t.Fatalf("update expiration/renewal policy not applied: %+v", pt)
	}
	if len(pt.Fields) != 1 || pt.InventoryNodeIds == nil || len(pt.InventoryNodeIds) != 0 {
		t.Fatalf("field/link replace wrong: fields=%d links=%v", len(pt.Fields), pt.InventoryNodeIds)
	}

	// --- validation failures -> 400 ---
	bad := func(b any) int { return admin.post("/api/v1/admin/permit-types", b).StatusCode }
	if c := bad(obj("name", "X", "priceCents", 100, "billingPeriod", "one_time", "spatialMode", "none")); c != 400 {
		t.Fatalf("missing glCodeId expected 400, got %d", c)
	}
	if c := bad(obj("name", "X", "priceCents", 100, "glCodeId", uuid.NewString(), "billingPeriod", "one_time", "spatialMode", "none")); c != 400 {
		t.Fatalf("unknown glCodeId expected 400, got %d", c)
	}
	if c := bad(obj("name", "X", "priceCents", 100, "glCodeId", glCodeID(t, admin, "G"), "billingPeriod", "one_time", "spatialMode", "area")); c != 400 {
		t.Fatalf("area mode without areaGeom expected 400, got %d", c)
	}
	if c := bad(obj("name", "X", "priceCents", 100, "glCodeId", glCodeID(t, admin, "G"), "billingPeriod", "one_time", "spatialMode", "none",
		"fields", []any{obj("label", "Pick", "type", "select")})); c != 400 {
		t.Fatalf("select without options expected 400, got %d", c)
	}
	if c := bad(obj("name", "X", "priceCents", 100, "glCodeId", glCodeID(t, admin, "G"), "billingPeriod", "one_time", "spatialMode", "none",
		"waitlistFeeCents", -1)); c != 400 {
		t.Fatalf("negative waitlistFeeCents expected 400, got %d", c)
	}
	// when_full requires a real capacity (fixed/inventory), not unlimited.
	if c := bad(obj("name", "X", "priceCents", 100, "glCodeId", glCodeID(t, admin, "G"), "billingPeriod", "one_time", "spatialMode", "none",
		"waitlistMode", "when_full", "capacityMode", "unlimited")); c != 400 {
		t.Fatalf("when_full+unlimited expected 400, got %d", c)
	}
	// inventory capacity only makes sense for an inventory type.
	if c := bad(obj("name", "X", "priceCents", 100, "glCodeId", glCodeID(t, admin, "G"), "billingPeriod", "one_time", "spatialMode", "none",
		"capacityMode", "inventory")); c != 400 {
		t.Fatalf("inventory capacity on a non-inventory type expected 400, got %d", c)
	}
	// fixed capacity must be >= 1.
	if c := bad(obj("name", "X", "priceCents", 100, "glCodeId", glCodeID(t, admin, "G"), "billingPeriod", "one_time", "spatialMode", "none",
		"capacityMode", "fixed", "capacity", 0)); c != 400 {
		t.Fatalf("fixed+capacity:0 expected 400, got %d", c)
	}
	// interval expiration mode requires a positive interval (>= 1 month).
	if c := bad(obj("name", "X", "priceCents", 100, "glCodeId", glCodeID(t, admin, "G"), "billingPeriod", "one_time", "spatialMode", "none",
		"expirationMode", "interval", "expirationIntervalMonths", 0)); c != 400 {
		t.Fatalf("interval mode with 0 months expected 400, got %d", c)
	}
	// negative grace days rejected.
	if c := bad(obj("name", "X", "priceCents", 100, "glCodeId", glCodeID(t, admin, "G"), "billingPeriod", "one_time", "spatialMode", "none",
		"renewalGraceDays", -1)); c != 400 {
		t.Fatalf("negative renewalGraceDays expected 400, got %d", c)
	}

	// --- non-admin -> 403 ---
	user := e.client(t, ptown)
	user.ensureCSRF()
	user.post("/api/v1/auth/register", obj("email", "plainpt@x.test", "password", "supersecret12"))
	if r := user.get("/api/v1/admin/permit-types"); r.StatusCode != 403 {
		t.Fatalf("non-admin permit-types expected 403, got %d", r.StatusCode)
	}

	// --- delete -> 204, list empty ---
	if r := admin.del("/api/v1/admin/permit-types/" + created.Id); r.StatusCode != 204 {
		t.Fatalf("delete: %d", r.StatusCode)
	}
	decode(t, admin.get("/api/v1/admin/permit-types"), &list)
	// Only the built-in Mooring type remains after deleting the Kayak rack.
	remaining := 0
	for _, p := range list {
		if p.SpatialMode != "mooring" {
			remaining++
		}
	}
	if remaining != 0 {
		t.Fatalf("expected 0 non-mooring permit types after delete, got %d", remaining)
	}
}

// TestPermitTypeSlugE2E exercises the permit-type slug: explicit slug round-trips, an omitted
// slug is derived from the name, a duplicate slug in the same tenant → 409, a malformed slug
// → 400, an update sets a new slug (200 + body), renaming WITHOUT a slug leaves it unchanged,
// and two different tenants may each use the same slug (per-tenant uniqueness via RLS).
func TestPermitTypeSlugE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	ctx := context.Background()

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	base := func(extra ...any) map[string]any {
		kv := []any{"priceCents", 0, "glCodeId", glCodeID(t, admin, "G"), "billingPeriod", "one_time", "spatialMode", "none"}
		return obj(append(kv, extra...)...)
	}
	type ptResp struct {
		Id   string `json:"id"`
		Name string `json:"name"`
		Slug string `json:"slug"`
	}

	// --- explicit slug round-trips ---
	var dock ptResp
	decode(t, admin.post("/api/v1/admin/permit-types", base("name", "Dock slip", "slug", "downtown-dock")), &dock)
	if dock.Id == "" || dock.Slug != "downtown-dock" {
		t.Fatalf("explicit slug: %+v", dock)
	}

	// --- omitted slug is derived from the name ---
	var derived ptResp
	decode(t, admin.post("/api/v1/admin/permit-types", base("name", "Kayak Rack #2")), &derived)
	if derived.Slug != "kayak-rack-2" {
		t.Fatalf("derived slug: want kayak-rack-2, got %q", derived.Slug)
	}

	// --- duplicate slug in the same tenant -> 409 ---
	if r := admin.post("/api/v1/admin/permit-types", base("name", "Another dock", "slug", "downtown-dock")); r.StatusCode != 409 {
		t.Fatalf("duplicate slug expected 409, got %d", r.StatusCode)
	}

	// --- malformed slug -> 400 ---
	if r := admin.post("/api/v1/admin/permit-types", base("name", "Bad", "slug", "Bad Slug!")); r.StatusCode != 400 {
		t.Fatalf("malformed slug expected 400, got %d", r.StatusCode)
	}

	// --- update sets a new slug -> 200 + body ---
	var updated ptResp
	r := putJSON(admin, "/api/v1/admin/permit-types/"+dock.Id, base("name", "Dock slip", "slug", "harbor-dock"))
	if r.StatusCode != 200 {
		t.Fatalf("update slug expected 200, got %d", r.StatusCode)
	}
	decode(t, r, &updated)
	if updated.Slug != "harbor-dock" {
		t.Fatalf("update slug: want harbor-dock, got %q", updated.Slug)
	}

	// --- rename WITHOUT a slug leaves it unchanged ---
	var renamed ptResp
	r = putJSON(admin, "/api/v1/admin/permit-types/"+dock.Id, base("name", "Renamed dock"))
	if r.StatusCode != 200 {
		t.Fatalf("rename expected 200, got %d", r.StatusCode)
	}
	decode(t, r, &renamed)
	if renamed.Name != "Renamed dock" || renamed.Slug != "harbor-dock" {
		t.Fatalf("rename without slug should keep slug harbor-dock: %+v", renamed)
	}

	// --- two different tenants may each use the same slug (per-tenant uniqueness) ---
	var gtid uuid.UUID
	if err := e.superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug,name) VALUES ('gloucester','Gloucester') RETURNING id`).Scan(&gtid); err != nil {
		t.Fatalf("seed gloucester tenant: %v", err)
	}
	ghash, err := auth.Hash("adminpassword12")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	// Unified identity: credential on the global identity, admin user is a membership.
	var glIdentity uuid.UUID
	if err := e.superPool.QueryRow(ctx,
		`WITH i AS (INSERT INTO identities (password_hash,display_name,status)
		 VALUES ($1,'GL Admin','active') RETURNING id),
		 e AS (INSERT INTO identity_emails (identity_id,email,is_primary,verified_at) SELECT id,'boss@gloucester.test',true,now() FROM i)
		 SELECT id FROM i`, ghash).Scan(&glIdentity); err != nil {
		t.Fatalf("seed gloucester identity: %v", err)
	}
	if _, err := e.superPool.Exec(ctx,
		`INSERT INTO users (tenant_id,identity_id,email,role,status)
		 VALUES ($1,$2,'boss@gloucester.test','admin','active')`, gtid, glIdentity); err != nil {
		t.Fatalf("seed gloucester admin: %v", err)
	}
	gl := e.client(t, "gloucester")
	gl.ensureCSRF()
	if r := gl.post("/api/v1/auth/login", obj("email", "boss@gloucester.test", "password", "adminpassword12")); r.StatusCode != 200 {
		t.Fatalf("gloucester admin login: %d", r.StatusCode)
	}
	var glDock ptResp
	// 'downtown-dock' is taken in ptown but free in gloucester -> must succeed.
	// Gloucester must reference ITS OWN registry entry — the ptown id baked into base()
	// is RLS-invisible here (obj() lets the later duplicate key win).
	decode(t, gl.post("/api/v1/admin/permit-types", base("name", "Dock slip", "slug", "downtown-dock", "glCodeId", glCodeID(t, gl, "G"))), &glDock)
	if glDock.Id == "" || glDock.Slug != "downtown-dock" {
		t.Fatalf("cross-tenant same slug should succeed: %+v", glDock)
	}
}

// TestPermitTypeBySlugAdminE2E exercises GET /admin/permit-types/by-slug/{slug}: a known slug
// returns the full aggregate (name/slug/fields/inventory links match), an unknown slug → 404, and a
// non-admin (authenticated tenant user) → 403.
func TestPermitTypeBySlugAdminE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	root, _ := seedInventory(t, e.superPool, e.tenantID, "Kayak rack", 2)
	type ptAgg struct {
		Id     string `json:"id"`
		Name   string `json:"name"`
		Slug   string `json:"slug"`
		Fields []struct {
			Label string `json:"label"`
		} `json:"fields"`
		InventoryNodeIds []string `json:"inventoryNodeIds"`
	}

	var created ptAgg
	decode(t, admin.post("/api/v1/admin/permit-types", obj(
		"name", "Kayak rack", "slug", "kayak-rack", "priceCents", 12000, "glCodeId", glCodeID(t, admin, "4200-KAYAK"),
		"active", true, "billingPeriod", "monthly", "spatialMode", "inventory",
		"fields", []any{obj("label", "Vessel color", "type", "text", "requirement", "required_to_submit")},
		"inventoryNodeIds", []string{root.String()},
	)), &created)
	if created.Id == "" {
		t.Fatalf("create: %+v", created)
	}

	// --- known slug → full aggregate matching the create shape ---
	var got ptAgg
	r := admin.get("/api/v1/admin/permit-types/by-slug/kayak-rack")
	if r.StatusCode != 200 {
		t.Fatalf("by-slug expected 200, got %d", r.StatusCode)
	}
	decode(t, r, &got)
	if got.Id != created.Id || got.Name != "Kayak rack" || got.Slug != "kayak-rack" {
		t.Fatalf("by-slug aggregate mismatch: %+v", got)
	}
	if len(got.Fields) != 1 || got.Fields[0].Label != "Vessel color" {
		t.Fatalf("by-slug fields wrong: %+v", got.Fields)
	}
	if len(got.InventoryNodeIds) != 1 || got.InventoryNodeIds[0] != root.String() {
		t.Fatalf("by-slug inventory links wrong: %+v", got.InventoryNodeIds)
	}

	// --- unknown slug → 404 ---
	if r := admin.get("/api/v1/admin/permit-types/by-slug/does-not-exist"); r.StatusCode != 404 {
		t.Fatalf("unknown slug expected 404, got %d", r.StatusCode)
	}

	// --- non-admin (authenticated tenant user) → 403 ---
	user := e.client(t, ptown)
	user.ensureCSRF()
	user.post("/api/v1/auth/register", obj("email", "plainslug@x.test", "password", "supersecret12"))
	if r := user.get("/api/v1/admin/permit-types/by-slug/kayak-rack"); r.StatusCode != 403 {
		t.Fatalf("non-admin by-slug expected 403, got %d", r.StatusCode)
	}
}

// TestMooringTypeBuilderE2E exercises the built-in Mooring permit type in the catalog
// builder: it can be edited (name/price) and round-trips spatialMode='mooring'; creating a
// NEW mooring type → 400; deleting the built-in mooring type → 409.
func TestMooringTypeBuilderE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	type ptResp struct {
		Id          string `json:"id"`
		Name        string `json:"name"`
		PriceCents  int    `json:"priceCents"`
		SpatialMode string `json:"spatialMode"`
		Slug        string `json:"slug"`
	}

	// --- find the tenant's built-in Mooring type (spatialMode='mooring') ---
	var list []ptResp
	decode(t, admin.get("/api/v1/admin/permit-types"), &list)
	var mooring ptResp
	for _, p := range list {
		if p.SpatialMode == "mooring" {
			mooring = p
		}
	}
	if mooring.Id == "" {
		t.Fatalf("built-in mooring type not found in %+v", list)
	}

	// --- edit the built-in mooring type: change name + price, mode stays 'mooring' ---
	upd := obj(
		"name", "Seasonal mooring", "priceCents", 25000,
		"glCodeId", glCodeID(t, admin, "4000-MOORING"), "active", true, "billingPeriod", "seasonal",
		"spatialMode", "mooring",
	)
	var edited ptResp
	r := putJSON(admin, "/api/v1/admin/permit-types/"+mooring.Id, upd)
	if r.StatusCode != 200 {
		t.Fatalf("edit mooring type expected 200, got %d", r.StatusCode)
	}
	decode(t, r, &edited)
	if edited.Name != "Seasonal mooring" || edited.PriceCents != 25000 || edited.SpatialMode != "mooring" {
		t.Fatalf("edit mooring type not applied: %+v", edited)
	}

	// --- creating a NEW mooring type → 400 (only one built-in per tenant) ---
	if c := admin.post("/api/v1/admin/permit-types", obj(
		"name", "Another mooring", "priceCents", 100, "glCodeId", glCodeID(t, admin, "G"), "active", true,
		"billingPeriod", "seasonal", "spatialMode", "mooring",
	)).StatusCode; c != 400 {
		t.Fatalf("create mooring type expected 400, got %d", c)
	}

	// --- deleting the built-in mooring type → 409 ---
	if c := admin.del("/api/v1/admin/permit-types/" + mooring.Id).StatusCode; c != 409 {
		t.Fatalf("delete mooring type expected 409, got %d", c)
	}
}

// TestPermitTypeInventoryLinksE2E covers the links between a permit type and its inventory:
// an inventory type with no node → 400 naming inventoryNodeIds; an unknown node → 400; and
// saving a type twice keeps a granted permit linked to its unit. The old builder deleted and
// recreated the spots on every save, which cut a permit off from its spot.
func TestPermitTypeInventoryLinksE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	gl := glCodeID(t, admin, "4200-KAYAK")
	base := func(extra ...any) map[string]any {
		return obj(append([]any{
			"name", "Kayak rack", "slug", "kayak-rack", "priceCents", 0, "glCodeId", gl, "active", true,
			"billingPeriod", "seasonal", "spatialMode", "inventory", "capacityMode", "inventory",
		}, extra...)...)
	}

	// --- no node ids → 400 with field inventoryNodeIds ---
	for name, body := range map[string]map[string]any{
		"omitted": base(),
		"empty":   base("inventoryNodeIds", []string{}),
	} {
		var er struct{ Message, Field string }
		decodeStatus(t, admin.post("/api/v1/admin/permit-types", body), 400, &er)
		if er.Field != "inventoryNodeIds" || er.Message == "" {
			t.Fatalf("%s node ids: %+v", name, er)
		}
	}
	// --- an unknown node → 400 ---
	{
		var er struct{ Message, Field string }
		decodeStatus(t, admin.post("/api/v1/admin/permit-types", base("inventoryNodeIds", []string{uuid.NewString()})), 400, &er)
		if er.Field != "inventoryNodeIds" {
			t.Fatalf("unknown node: %+v", er)
		}
	}

	// --- grant a permit on unit 1, then save the type twice ---
	root, units := seedInventory(t, e.superPool, e.tenantID, "Town Beach", 2)
	var pt struct {
		Id string `json:"id"`
	}
	decode(t, admin.post("/api/v1/admin/permit-types", base("inventoryNodeIds", []string{root.String()})), &pt)
	if pt.Id == "" {
		t.Fatal("create inventory type failed")
	}
	user := e.client(t, ptown)
	user.ensureCSRF()
	if r := user.post("/api/v1/auth/register", obj("email", "links@x.test", "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("register: %d", r.StatusCode)
	}
	completeProfile(t, user)
	var app struct{ Id string }
	decode(t, user.post("/api/v1/applications", obj("permitTypeId", pt.Id, "inventoryUnitId", units[0].String())), &app)
	if app.Id == "" {
		t.Fatal("apply failed")
	}
	if r := admin.post("/api/v1/admin/applications/"+app.Id+"/grant", obj("permitNumber", "K-1")); r.StatusCode != 204 {
		t.Fatalf("grant: %d", r.StatusCode)
	}
	for i := range 2 {
		if r := putJSON(admin, "/api/v1/admin/permit-types/"+pt.Id, base("inventoryNodeIds", []string{root.String()})); r.StatusCode != 200 {
			t.Fatalf("save #%d: %d", i+1, r.StatusCode)
		}
	}
	// A save that omits the ids keeps the links.
	if r := putJSON(admin, "/api/v1/admin/permit-types/"+pt.Id, base()); r.StatusCode != 200 {
		t.Fatalf("save without ids: %d", r.StatusCode)
	}

	var permits []struct {
		PermitNumber string  `json:"permitNumber"`
		SpotLabel    *string `json:"spotLabel"`
	}
	decode(t, admin.get("/api/v1/admin/permits"), &permits)
	var found bool
	for _, p := range permits {
		if p.PermitNumber == "K-1" {
			found = true
			if p.SpotLabel == nil || *p.SpotLabel != "Town Beach › Spot 1" {
				t.Fatalf("permit lost its unit after saving the type: %+v", p.SpotLabel)
			}
		}
	}
	if !found {
		t.Fatal("permit K-1 missing from /admin/permits")
	}
	var types []struct {
		Id               string   `json:"id"`
		Sold             int      `json:"sold"`
		CapacityTotal    *int     `json:"capacityTotal"`
		InventoryNodeIds []string `json:"inventoryNodeIds"`
	}
	decode(t, admin.get("/api/v1/admin/permit-types"), &types)
	for _, ty := range types {
		if ty.Id == pt.Id {
			if ty.Sold != 1 || ty.CapacityTotal == nil || *ty.CapacityTotal != 2 || len(ty.InventoryNodeIds) != 1 {
				t.Fatalf("after two saves the unit should still count taken: %+v", ty)
			}
		}
	}
	// The unit is still taken: a second application for it → 409.
	if r := user.post("/api/v1/applications", obj("permitTypeId", pt.Id, "inventoryUnitId", units[0].String())); r.StatusCode != 409 {
		t.Fatalf("apply for the taken unit after saves expected 409, got %d", r.StatusCode)
	}
}

// TestPermitTypeSensitiveFieldsE2E verifies that creating or updating permit types rejects SSN
// and credit card field labels with indexed field errors, allows benign harbor terms, and
// preserves unchanged pre-existing sensitive fields already stored in the database.
func TestPermitTypeSensitiveFieldsE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	ctx := context.Background()

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	gl := glCodeID(t, admin, "4200-KAYAK")
	base := func(fields []any) map[string]any {
		return obj(
			"name", "Dock Permit", "priceCents", 5000, "glCodeId", gl, "active", true,
			"billingPeriod", "annual", "spatialMode", "none", "fields", fields,
		)
	}

	// Create rejects SSN at index 1 and credit card at index 0.
	var er struct{ Message, Field string }
	decodeStatus(t, admin.post("/api/v1/admin/permit-types", base([]any{
		obj("label", "Vessel color", "type", "text"),
		obj("label", "Social Security Number", "type", "text"),
	})), 400, &er)
	if er.Field != "field.1.label" || er.Message == "" {
		t.Fatalf("create SSN expected field.1.label, got %+v", er)
	}

	decodeStatus(t, admin.post("/api/v1/admin/permit-types", base([]any{
		obj("label", "Credit Card", "type", "text"),
	})), 400, &er)
	if er.Field != "field.0.label" || er.Message == "" {
		t.Fatalf("create credit card expected field.0.label, got %+v", er)
	}

	// Create allows benign harbor terms.
	var created struct {
		Id string `json:"id"`
	}
	decodeStatus(t, admin.post("/api/v1/admin/permit-types", base([]any{
		obj("label", "Pass number", "type", "text"),
		obj("label", "Driver's license", "type", "text"),
		obj("label", "Harbor card", "type", "text"),
	})), 200, &created)

	// Update rejects adding a sensitive field at index 1.
	decodeStatus(t, putJSON(admin, "/api/v1/admin/permit-types/"+created.Id, base([]any{
		obj("label", "Pass number", "type", "text"),
		obj("label", "Card security code", "type", "text"),
	})), 400, &er)
	if er.Field != "field.1.label" {
		t.Fatalf("update sensitive expected field.1.label, got %+v", er)
	}

	// Seed a legacy SSN field directly in DB; updating other fields keeps it working.
	if _, err := e.superPool.Exec(ctx,
		`INSERT INTO permit_type_fields (tenant_id, permit_type_id, label, field_type, requirement, options, config, hm_assigned, position)
		 VALUES ($1, $2, 'SSN', 'text', 'optional', '[]'::jsonb, '{}'::jsonb, false, 9)`, e.tenantID, created.Id); err != nil {
		t.Fatalf("seed legacy permit field: %v", err)
	}
	if r := putJSON(admin, "/api/v1/admin/permit-types/"+created.Id, base([]any{
		obj("label", "SSN", "type", "text", "requirement", "required_to_submit"),
		obj("label", "Slip number", "type", "text"),
	})); r.StatusCode != 200 {
		t.Fatalf("update keeping legacy field expected 200, got %d", r.StatusCode)
	}

	// Adding a second SSN or renaming the legacy field to credit card is rejected.
	decodeStatus(t, putJSON(admin, "/api/v1/admin/permit-types/"+created.Id, base([]any{
		obj("label", "SSN", "type", "text"),
		obj("label", "SSN", "type", "text"),
	})), 400, &er)
	if er.Field != "field.1.label" {
		t.Fatalf("duplicate newly added SSN expected field.1.label, got %+v", er)
	}
}
