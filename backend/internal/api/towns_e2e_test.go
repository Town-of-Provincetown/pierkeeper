package api_test

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/towns"
)

// importTowns loads the three-town fixture of internal/towns (Provincetown, Truro and
// Wellfleet) and returns a superuser pool for checks.
func importTowns(t *testing.T, e *env) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, e.superDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := towns.SyncPair(ctx, pool, os.DirFS("../towns/testdata"), "three-towns.geojson.gz", "three-towns-display.geojson.gz"); err != nil {
		t.Fatalf("import the towns: %v", err)
	}
	return pool
}

type townsBody struct {
	Type     string `json:"type"`
	Features []struct {
		ID       string `json:"id"`
		Geometry struct {
			Type string `json:"type"`
		} `json:"geometry"`
		Properties map[string]any `json:"properties"`
	} `json:"features"`
}

// props returns the properties of one town, by geoid.
func (b townsBody) props(t *testing.T, geoid string) map[string]any {
	t.Helper()
	for _, f := range b.Features {
		if f.ID == geoid {
			return f.Properties
		}
	}
	t.Fatalf("town %s is missing", geoid)
	return nil
}

// GET /towns answers at the root and in a town: GeoJSON, gzip when the client accepts it,
// and a five-minute browser cache. A town that no municipality links has no slug.
func TestTownsGeoJSON(t *testing.T) {
	e := setupAPI(t)
	importTowns(t, e)
	for _, town := range []string{"", "ptown"} {
		r := e.client(t, town).get("/api/v1/towns")
		if r.StatusCode != 200 {
			t.Fatalf("%q: GET /towns = %d", town, r.StatusCode)
		}
		if got := r.Header.Get("Cache-Control"); got != "private, max-age=300" {
			t.Fatalf("%q: Cache-Control = %q", town, got)
		}
		if !r.Uncompressed {
			t.Fatalf("%q: the client accepts gzip, so the body must be gzip", town)
		}
		var b townsBody
		decode(t, r, &b)
		if b.Type != "FeatureCollection" || len(b.Features) != 3 {
			t.Fatalf("%q: %s with %d features", town, b.Type, len(b.Features))
		}
		for _, f := range b.Features {
			if f.Geometry.Type != "MultiPolygon" {
				t.Fatalf("%s: geometry %s", f.ID, f.Geometry.Type)
			}
		}
		p := b.props(t, "2500155500")
		if p["name"] != "Provincetown" || p["state"] != "MA" || p["geoid"] != "2500155500" || p["suggestedSlug"] != "provincetown-ma" || p["censusKind"] != "town" {
			t.Fatalf("Provincetown: %v", p)
		}
		center, ok := p["center"].([]any)
		if !ok || len(center) != 2 {
			t.Fatalf("Provincetown center: %v", p["center"])
		}
		if _, linked := p["slug"]; linked {
			t.Fatalf("an unlinked town has a slug: %v", p)
		}
	}

	// The raw response: a client that sets Accept-Encoding by hand sees the headers that the
	// transport otherwise removes.
	raw := e.client(t, "")
	raw.header("Accept-Encoding", "gzip")
	r := raw.get("/api/v1/towns")
	if r.StatusCode != 200 || r.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("gzip: %d, Content-Encoding %q", r.StatusCode, r.Header.Get("Content-Encoding"))
	}
	if v := strings.Join(r.Header.Values("Vary"), ","); !strings.Contains(v, "Accept-Encoding") {
		t.Fatalf("Vary = %q, want Accept-Encoding", v)
	}
	zr, err := gzip.NewReader(r.Body)
	if err != nil {
		t.Fatalf("gzip body: %v", err)
	}
	var gb townsBody
	if err := json.NewDecoder(zr).Decode(&gb); err != nil || len(gb.Features) != 3 {
		t.Fatalf("gzip body: %d features (%v)", len(gb.Features), err)
	}
	_ = r.Body.Close()

	// A client that does not accept gzip gets plain JSON.
	c := e.client(t, "")
	c.header("Accept-Encoding", "identity")
	r = c.get("/api/v1/towns")
	if r.StatusCode != 200 || r.Header.Get("Content-Encoding") != "" {
		t.Fatalf("identity: %d, Content-Encoding %q", r.StatusCode, r.Header.Get("Content-Encoding"))
	}
	var b townsBody
	decode(t, r, &b)
	if len(b.Features) != 3 {
		t.Fatalf("identity: %d features", len(b.Features))
	}
}

type townRef struct {
	Geoid            string  `json:"geoid"`
	Name             string  `json:"name"`
	State            string  `json:"state"`
	SuggestedSlug    string  `json:"suggestedSlug"`
	Website          *string `json:"website"`
	Hidden           *bool   `json:"hidden"`
	MunicipalitySlug *string `json:"municipalitySlug"`
}

type refusalBody struct {
	Message string `json:"message"`
	Field   string `json:"field"`
}

// The console searches the towns, links a municipality to one (audited, in the feed, on the
// map at once), refuses a second municipality, an unknown town and a bad website, and removes
// the link without losing the website.
func TestConsoleLinksATown(t *testing.T) {
	ctx := context.Background()
	e := setupAPI(t)
	pool := importTowns(t, e)
	sa := e.superAdmin(t)
	ptown := "/api/v1/admin/tenants/" + e.tenantA.String() + "/town"
	latestFeed := func() string {
		t.Helper()
		var summary string
		if err := pool.QueryRow(ctx, `SELECT summary FROM activity_feed
			WHERE tenant_id = $1 AND kind = 'setup.municipality' ORDER BY id DESC LIMIT 1`, e.tenantA).Scan(&summary); err != nil {
			t.Fatal(err)
		}
		return summary
	}

	// Search by "name, state". A short query is refused on the field q.
	var found []townRef
	decodeStatus(t, sa.get("/api/v1/admin/towns?q=Provincetown%2C+MA"), 200, &found)
	if len(found) != 1 || found[0].Geoid != "2500155500" || found[0].SuggestedSlug != "provincetown-ma" || found[0].MunicipalitySlug != nil {
		t.Fatalf("search: %+v", found)
	}
	var refusal refusalBody
	decodeStatus(t, sa.get("/api/v1/admin/towns?q=p"), 400, &refusal)
	if refusal.Field != "q" {
		t.Fatalf("short query: %+v", refusal)
	}

	// Link Provincetown with its website.
	var d struct {
		Town *townRef `json:"town"`
	}
	decodeStatus(t, sa.put(ptown, obj("townGeoid", "2500155500", "website", "https://www.provincetown-ma.gov")), 200, &d)
	if d.Town == nil || d.Town.Name != "Provincetown" || d.Town.SuggestedSlug != "provincetown-ma" || d.Town.Website == nil || *d.Town.Website != "https://www.provincetown-ma.gov" {
		t.Fatalf("detail town: %+v", d.Town)
	}
	// lastAudit returns the action and previousTownGeoid of the newest audit row of Provincetown.
	lastAudit := func() (string, *string) {
		t.Helper()
		var action string
		var previous *string
		if err := pool.QueryRow(ctx, `SELECT action, detail->>'previousTownGeoid' FROM platform_audit_log
			WHERE tenant_id = $1 ORDER BY created_at DESC LIMIT 1`, e.tenantA).Scan(&action, &previous); err != nil {
			t.Fatal(err)
		}
		return action, previous
	}
	if action, previous := lastAudit(); action != "tenant.town" || previous != nil {
		t.Fatalf("audit: action %q, previousTownGeoid %v", action, previous)
	}
	if s := latestFeed(); !strings.Contains(s, "linked the municipality to its town on the map") {
		t.Fatalf("feed: %q", s)
	}

	// The map shows the link at once: the console clears the cache.
	var b townsBody
	decodeStatus(t, e.client(t, "").get("/api/v1/towns"), 200, &b)
	p := b.props(t, "2500155500")
	if p["slug"] != "ptown" || p["municipality"] != "Provincetown" || p["color"] != "#0ea5e9" || p["website"] != "https://www.provincetown-ma.gov" {
		t.Fatalf("linked town on the map: %v", p)
	}

	// One town, one municipality. The search shows who uses it.
	var glou uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM tenants WHERE slug = 'glou'`).Scan(&glou); err != nil {
		t.Fatal(err)
	}
	glouTown := "/api/v1/admin/tenants/" + glou.String() + "/town"
	decodeStatus(t, sa.put(glouTown, obj("townGeoid", "2500155500")), 409, &refusal)
	if refusal.Field != "townGeoid" {
		t.Fatalf("taken town: %+v", refusal)
	}
	decodeStatus(t, sa.get("/api/v1/admin/towns?q=provincetown"), 200, &found)
	if len(found) != 1 || found[0].MunicipalitySlug == nil || *found[0].MunicipalitySlug != "ptown" {
		t.Fatalf("search after the link: %+v", found)
	}

	// An unknown town, a bad website and an unknown municipality.
	decodeStatus(t, sa.put(glouTown, obj("townGeoid", "2599999999")), 400, &refusal)
	if refusal.Field != "townGeoid" {
		t.Fatalf("unknown town: %+v", refusal)
	}
	decodeStatus(t, sa.put(glouTown, obj("townGeoid", "2500170605", "website", "ftp://truro.org")), 400, &refusal)
	if refusal.Field != "website" {
		t.Fatalf("bad website: %+v", refusal)
	}
	if r := sa.put("/api/v1/admin/tenants/"+uuid.NewString()+"/town", obj("townGeoid", "2500170605")); r.StatusCode != 404 {
		t.Fatalf("unknown municipality: %d", r.StatusCode)
	}

	// Removing the link via API is refused with 400 on townGeoid, while tenants.town_geoid
	// remains nullable in Postgres for private marinas.
	decodeStatus(t, sa.put(ptown, obj("townGeoid", nil)), 400, &refusal)
	if refusal.Field != "townGeoid" {
		t.Fatalf("nil townGeoid: %+v", refusal)
	}
	decodeStatus(t, sa.put(ptown, obj("townGeoid", "")), 400, &refusal)
	if refusal.Field != "townGeoid" {
		t.Fatalf("empty townGeoid: %+v", refusal)
	}
	var isNullable string
	if err := pool.QueryRow(ctx, `SELECT is_nullable FROM information_schema.columns
		WHERE table_schema = 'public' AND table_name = 'tenants' AND column_name = 'town_geoid'`).Scan(&isNullable); err != nil || isNullable != "YES" {
		t.Fatalf("tenants.town_geoid is_nullable = %q (%v), want YES", isNullable, err)
	}

	// Empty website clears it without losing the town link.
	d.Town = nil
	decodeStatus(t, sa.put(ptown, obj("townGeoid", "2500155500", "website", "")), 200, &d)
	if d.Town == nil || d.Town.Website != nil {
		t.Fatalf("an empty website must clear it: %+v", d.Town)
	}

	// The console's branding save changes the name on the map at once.
	if r := sa.patch("/api/v1/admin/tenants/"+e.tenantA.String(), obj("name", "Provincetown Harbor")); r.StatusCode != 200 {
		t.Fatalf("rename: %d", r.StatusCode)
	}
	decodeStatus(t, e.client(t, "").get("/api/v1/towns"), 200, &b)
	if p := b.props(t, "2500155500"); p["municipality"] != "Provincetown Harbor" {
		t.Fatalf("the map does not show the new name: %v", p)
	}

	// A link that replaces another records the previous town.
	decodeStatus(t, sa.put(ptown, obj("townGeoid", "2500170605")), 200, &d)
	if action, previous := lastAudit(); action != "tenant.town" || previous == nil || *previous != "2500155500" {
		t.Fatalf("replacement audit: action %q, previousTownGeoid %v", action, previous)
	}
}

// TestSuperUserTownCuration verifies hiding/unhiding towns on the map, the super-user GeoJSON
// feed, auth boundaries, and creating a municipality directly linked to a town.
func TestSuperUserTownCuration(t *testing.T) {
	ctx := context.Background()
	e := setupAPI(t)
	pool := importTowns(t, e)
	sa := e.superAdmin(t)

	// 1. Auth checks: anonymous -> 401, town admin -> 403.
	anon := e.client(t, "")
	anon.ensureCSRF()
	if r := anon.get("/api/v1/admin/towns/geojson"); r.StatusCode != 401 {
		t.Fatalf("anon geojson: %d", r.StatusCode)
	}
	if r := anon.put("/api/v1/admin/towns/2500170605/hidden", obj("hidden", true)); r.StatusCode != 401 {
		t.Fatalf("anon hide: %d", r.StatusCode)
	}
	if r := sa.post("/api/v1/admin/users", obj("email", "admin@ptown.test", "tenantSlug", "ptown")); r.StatusCode != 200 {
		t.Fatalf("seed tenant admin: %d", r.StatusCode)
	}
	ct := e.client(t, "ptown")
	ct.ensureCSRF()
	ct.post("/api/v1/auth/request-password-reset", obj("email", "admin@ptown.test"))
	ct.post("/api/v1/auth/set-password", obj("token", e.mailer.token(), "password", "tenantadminpw12"))
	ct.post("/api/v1/auth/login", obj("email", "admin@ptown.test", "password", "tenantadminpw12"))
	if r := ct.get("/api/v1/admin/towns/geojson"); r.StatusCode != 403 {
		t.Fatalf("town admin geojson: %d", r.StatusCode)
	}
	if r := ct.put("/api/v1/admin/towns/2500170605/hidden", obj("hidden", true)); r.StatusCode != 403 {
		t.Fatalf("town admin hide: %d", r.StatusCode)
	}

	// 2. Hide Truro (2500170605) -> 200, audit town.hide, absent from GET /towns, present in admin geojson.
	var ref townRef
	decodeStatus(t, sa.put("/api/v1/admin/towns/2500170605/hidden", obj("hidden", true)), 200, &ref)
	if ref.Hidden == nil || !*ref.Hidden || ref.SuggestedSlug != "truro-ma" {
		t.Fatalf("expected hidden=true and suggestedSlug=truro-ma, got %+v", ref)
	}
	var action string
	if err := pool.QueryRow(ctx, `SELECT action FROM platform_audit_log ORDER BY created_at DESC LIMIT 1`).Scan(&action); err != nil || action != "town.hide" {
		t.Fatalf("audit action = %q (%v), want town.hide", action, err)
	}

	var pub townsBody
	decodeStatus(t, anon.get("/api/v1/towns"), 200, &pub)
	if len(pub.Features) != 2 {
		t.Fatalf("public towns after hide: %d features, want 2", len(pub.Features))
	}
	for _, f := range pub.Features {
		if f.ID == "2500170605" {
			t.Fatal("hidden Truro should not appear in GET /towns")
		}
	}

	// Admin GeoJSON includes Truro with hidden=true, Cache-Control: private, no-store, and gzip works.
	ar := sa.get("/api/v1/admin/towns/geojson")
	if ar.StatusCode != 200 {
		t.Fatalf("admin geojson: %d", ar.StatusCode)
	}
	if got := ar.Header.Get("Cache-Control"); got != "private, no-store" {
		t.Fatalf("admin geojson Cache-Control = %q", got)
	}
	if !ar.Uncompressed {
		t.Fatalf("admin geojson expected gzip response")
	}
	var adminGeo townsBody
	decode(t, ar, &adminGeo)
	if len(adminGeo.Features) != 3 {
		t.Fatalf("admin geojson features = %d, want 3", len(adminGeo.Features))
	}
	if p := adminGeo.props(t, "2500170605"); p["hidden"] != true || p["suggestedSlug"] != "truro-ma" {
		t.Fatalf("admin geojson Truro props: %v, want hidden=true and suggestedSlug=truro-ma", p)
	}

	// 3. Unhide Truro -> 200, audit town.unhide, returns to GET /towns.
	decodeStatus(t, sa.put("/api/v1/admin/towns/2500170605/hidden", obj("hidden", false)), 200, &ref)
	if ref.Hidden == nil || *ref.Hidden {
		t.Fatalf("expected hidden=false, got %+v", ref)
	}
	if err := pool.QueryRow(ctx, `SELECT action FROM platform_audit_log ORDER BY created_at DESC LIMIT 1`).Scan(&action); err != nil || action != "town.unhide" {
		t.Fatalf("audit action = %q (%v), want town.unhide", action, err)
	}
	decodeStatus(t, anon.get("/api/v1/towns"), 200, &pub)
	if len(pub.Features) != 3 {
		t.Fatalf("public towns after unhide: %d features, want 3", len(pub.Features))
	}

	// 4. Error paths on SetTownHidden: bad geoid -> 400, unknown geoid -> 404.
	var refusal refusalBody
	decodeStatus(t, sa.put("/api/v1/admin/towns/not-a-geoid/hidden", obj("hidden", true)), 400, &refusal)
	if refusal.Field != "geoid" {
		t.Fatalf("bad geoid: %+v", refusal)
	}
	decodeStatus(t, sa.put("/api/v1/admin/towns/2599999999/hidden", obj("hidden", true)), 404, &refusal)
	if refusal.Field != "geoid" {
		t.Fatalf("unknown geoid: %+v", refusal)
	}

	// 5. Link Provincetown via PUT /town after hiding it -> unhides automatically, and hiding a linked town -> 409.
	decodeStatus(t, sa.put("/api/v1/admin/towns/2500155500/hidden", obj("hidden", true)), 200, &ref)
	if r := sa.put("/api/v1/admin/tenants/"+e.tenantA.String()+"/town", obj("townGeoid", "2500155500")); r.StatusCode != 200 {
		t.Fatalf("link hidden Provincetown: %d", r.StatusCode)
	}
	var linkedHidden bool
	if err := pool.QueryRow(ctx, `SELECT hidden FROM towns WHERE geoid = '2500155500'`).Scan(&linkedHidden); err != nil || linkedHidden {
		t.Fatalf("linking hidden town must unhide it: hidden=%v err=%v", linkedHidden, err)
	}
	decodeStatus(t, sa.put("/api/v1/admin/towns/2500155500/hidden", obj("hidden", true)), 409, &refusal)
	if refusal.Field != "hidden" {
		t.Fatalf("hide linked town: %+v", refusal)
	}

	// 6. Hide Truro, then POST /admin/tenants with townGeoid -> creates, links, unhides, updates GET /towns, audits detail.
	decodeStatus(t, sa.put("/api/v1/admin/towns/2500170605/hidden", obj("hidden", true)), 200, &ref)
	var created struct {
		Slug string   `json:"slug"`
		Town *townRef `json:"town"`
	}
	decodeStatus(t, sa.post("/api/v1/admin/tenants", obj(
		"name", "Truro",
		"slug", "truro",
		"primaryColor", "#0369a1",
		"townGeoid", "2500170605",
		"location", obj("centerLat", 42.0, "centerLng", -70.05, "zoom", 12),
	)), 200, &created)
	if created.Slug != "truro" || created.Town == nil || created.Town.Geoid != "2500170605" || created.Town.SuggestedSlug != "truro-ma" || created.Town.Hidden == nil || *created.Town.Hidden {
		t.Fatalf("created tenant with town: %+v", created)
	}
	var auditTownGeoid string
	if err := pool.QueryRow(ctx, `SELECT detail->>'townGeoid' FROM platform_audit_log WHERE action = 'tenant.create' ORDER BY created_at DESC LIMIT 1`).Scan(&auditTownGeoid); err != nil || auditTownGeoid != "2500170605" {
		t.Fatalf("tenant.create audit townGeoid = %q (%v)", auditTownGeoid, err)
	}
	decodeStatus(t, anon.get("/api/v1/towns"), 200, &pub)
	if p := pub.props(t, "2500170605"); p["slug"] != "truro" || p["municipality"] != "Truro" {
		t.Fatalf("Truro on public map after create: %v", p)
	}

	// 7. CreateTenant refusals: empty name -> 400, duplicate slug -> 409 (slug), taken town -> 409 (townGeoid), unknown town -> 400 (townGeoid).
	decodeStatus(t, sa.post("/api/v1/admin/tenants", obj("name", "  ", "slug", "wellfleet")), 400, &refusal)
	if refusal.Field != "name" {
		t.Fatalf("empty name: %+v", refusal)
	}
	decodeStatus(t, sa.post("/api/v1/admin/tenants", obj("name", "Truro Dup", "slug", "truro", "townGeoid", "2500174385")), 409, &refusal)
	if refusal.Field != "slug" {
		t.Fatalf("dup slug: %+v", refusal)
	}
	decodeStatus(t, sa.post("/api/v1/admin/tenants", obj("name", "Truro Again", "slug", "truro-2", "townGeoid", "2500170605")), 409, &refusal)
	if refusal.Field != "townGeoid" {
		t.Fatalf("taken townGeoid: %+v", refusal)
	}
	decodeStatus(t, sa.post("/api/v1/admin/tenants", obj("name", "Nowhere", "slug", "nowhere", "townGeoid", "2599999999")), 400, &refusal)
	if refusal.Field != "townGeoid" {
		t.Fatalf("unknown townGeoid: %+v", refusal)
	}
}

type authorityTown struct {
	Geoid         string  `json:"geoid"`
	Name          string  `json:"name"`
	State         string  `json:"state"`
	SuggestedSlug string  `json:"suggestedSlug"`
	Hidden        bool    `json:"hidden"`
	Active        bool    `json:"active"`
	AuthorityId   *string `json:"authorityId"`
	AuthoritySlug *string `json:"authoritySlug"`
	AuthorityName *string `json:"authorityName"`
	PrimaryColor  *string `json:"primaryColor"`
}

// TestListAuthorityTownsAndActivate verifies GET /admin/authorities ordering and non-geometry
// shape, and POST /admin/authorities/activate single-transaction Authority creation.
func TestListAuthorityTownsAndActivate(t *testing.T) {
	ctx := context.Background()
	e := setupAPI(t)
	pool := importTowns(t, e)
	sa := e.superAdmin(t)

	// Auth checks: anonymous -> 401, town admin -> 403.
	anon := e.client(t, "")
	anon.ensureCSRF()
	if r := anon.get("/api/v1/admin/authorities"); r.StatusCode != 401 {
		t.Fatalf("anon list authorities: %d", r.StatusCode)
	}
	if r := anon.post("/api/v1/admin/authorities/activate", obj("townGeoid", "2500170605")); r.StatusCode != 401 {
		t.Fatalf("anon activate authority: %d", r.StatusCode)
	}
	if r := sa.post("/api/v1/admin/users", obj("email", "admin@ptown.test", "tenantSlug", "ptown")); r.StatusCode != 200 {
		t.Fatalf("seed tenant admin: %d", r.StatusCode)
	}
	ct := e.client(t, "ptown")
	ct.ensureCSRF()
	ct.post("/api/v1/auth/request-password-reset", obj("email", "admin@ptown.test"))
	ct.post("/api/v1/auth/set-password", obj("token", e.mailer.token(), "password", "tenantadminpw12"))
	ct.post("/api/v1/auth/login", obj("email", "admin@ptown.test", "password", "tenantadminpw12"))
	if r := ct.get("/api/v1/admin/authorities"); r.StatusCode != 403 {
		t.Fatalf("town admin list authorities: %d", r.StatusCode)
	}
	if r := ct.post("/api/v1/admin/authorities/activate", obj("townGeoid", "2500170605")); r.StatusCode != 403 {
		t.Fatalf("town admin activate authority: %d", r.StatusCode)
	}

	// Link Provincetown to ptown and hide Truro, leaving Wellfleet visible and unlinked.
	if r := sa.put("/api/v1/admin/tenants/"+e.tenantA.String()+"/town", obj("townGeoid", "2500155500")); r.StatusCode != 200 {
		t.Fatalf("link ptown: %d", r.StatusCode)
	}
	if r := sa.put("/api/v1/admin/towns/2500170605/hidden", obj("hidden", true)); r.StatusCode != 200 {
		t.Fatalf("hide truro: %d", r.StatusCode)
	}

	// GET /admin/authorities orders active first (Provincetown), visible next (Wellfleet), hidden last (Truro),
	// and returns no geometry fields.
	r := sa.get("/api/v1/admin/authorities")
	if r.StatusCode != 200 {
		t.Fatalf("list authorities: %d", r.StatusCode)
	}
	var raw []map[string]any
	decode(t, r, &raw)
	if len(raw) != 3 {
		t.Fatalf("got %d towns, want 3", len(raw))
	}
	for _, item := range raw {
		for _, forbidden := range []string{"geometry", "geom", "display_geom", "displayGeom"} {
			if _, ok := item[forbidden]; ok {
				t.Fatalf("authority item unexpectedly contains %q: %v", forbidden, item)
			}
		}
	}
	b, _ := json.Marshal(raw)
	var list []authorityTown
	if err := json.Unmarshal(b, &list); err != nil {
		t.Fatal(err)
	}
	if list[0].Geoid != "2500155500" || !list[0].Active || list[0].AuthoritySlug == nil || *list[0].AuthoritySlug != "ptown" {
		t.Fatalf("first item should be active Provincetown: %+v", list[0])
	}
	if list[1].Geoid != "2500174385" || list[1].Active || list[1].Hidden {
		t.Fatalf("second item should be visible Wellfleet: %+v", list[1])
	}
	if list[2].Geoid != "2500170605" || list[2].Active || !list[2].Hidden {
		t.Fatalf("third item should be hidden Truro: %+v", list[2])
	}

	// Activate hidden Truro with optional color -> creates Authority, sets ST_Envelope start view,
	// unhides Truro, and writes platform_audit_log + activity_feed in the same tx.
	var activated struct {
		Id           string `json:"id"`
		Slug         string `json:"slug"`
		Name         string `json:"name"`
		PrimaryColor string `json:"primaryColor"`
		Location     *struct {
			CenterLat float64 `json:"centerLat"`
			CenterLng float64 `json:"centerLng"`
			Zoom      float64 `json:"zoom"`
		} `json:"location"`
		Town *townRef `json:"town"`
	}
	decodeStatus(t, sa.post("/api/v1/admin/authorities/activate", obj("townGeoid", "2500170605", "primaryColor", "#123456")), 200, &activated)
	if activated.Slug != "truro-ma" || activated.Name != "Truro" || activated.PrimaryColor != "#123456" {
		t.Fatalf("activated detail: %+v", activated)
	}
	if activated.Location == nil || activated.Location.Zoom < 9 || activated.Location.Zoom > 15 {
		t.Fatalf("activated location: %+v", activated.Location)
	}
	if activated.Town == nil || activated.Town.Geoid != "2500170605" || activated.Town.Hidden == nil || *activated.Town.Hidden {
		t.Fatalf("activated town: %+v", activated.Town)
	}

	// Verify Truro is unhidden on the public map.
	var pub townsBody
	decodeStatus(t, anon.get("/api/v1/towns"), 200, &pub)
	if p := pub.props(t, "2500170605"); p["slug"] != "truro-ma" || p["color"] != "#123456" {
		t.Fatalf("Truro on public map after activate: %v", p)
	}

	// Verify platform_audit_log and activity_feed rows.
	var auditAction, auditSlug string
	if err := pool.QueryRow(ctx, `SELECT action, detail->>'slug' FROM platform_audit_log
		WHERE tenant_id = $1 ORDER BY created_at DESC LIMIT 1`, activated.Id).Scan(&auditAction, &auditSlug); err != nil || auditAction != "tenant.activate" || auditSlug != "truro-ma" {
		t.Fatalf("audit row = (%q, %q, %v), want (tenant.activate, truro-ma)", auditAction, auditSlug, err)
	}
	var feedKind, feedLink, feedSummary string
	if err := pool.QueryRow(ctx, `SELECT kind, link, summary FROM activity_feed
		WHERE tenant_id = $1 ORDER BY id DESC LIMIT 1`, activated.Id).Scan(&feedKind, &feedLink, &feedSummary); err != nil {
		t.Fatal(err)
	}
	if feedKind != "setup.municipality" || feedLink != "/console/harbor" || !strings.Contains(feedSummary, "activated the Authority from Truro, MA") {
		t.Fatalf("feed row = (%q, %q, %q)", feedKind, feedLink, feedSummary)
	}

	// Refusing activation when suggested_slug collides with a tenant_slug_aliases row.
	if _, err := pool.Exec(ctx, `INSERT INTO tenant_slug_aliases (slug, tenant_id) VALUES ('wellfleet-ma', $1)`, e.tenantA); err != nil {
		t.Fatal(err)
	}
	var aliasRefusal refusalBody
	decodeStatus(t, sa.post("/api/v1/admin/authorities/activate", obj("townGeoid", "2500174385")), 409, &aliasRefusal)
	if aliasRefusal.Field != "townGeoid" {
		t.Fatalf("alias collision activate: %+v", aliasRefusal)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM tenant_slug_aliases WHERE slug = 'wellfleet-ma'`); err != nil {
		t.Fatal(err)
	}

	// Activate Wellfleet without primaryColor -> defaults to #0ea5e9.
	var wellfleet struct {
		Slug         string `json:"slug"`
		PrimaryColor string `json:"primaryColor"`
	}
	decodeStatus(t, sa.post("/api/v1/admin/authorities/activate", obj("townGeoid", "2500174385")), 200, &wellfleet)
	if wellfleet.Slug != "wellfleet-ma" || wellfleet.PrimaryColor != "#0ea5e9" {
		t.Fatalf("wellfleet default color: %+v", wellfleet)
	}

	// Refusals: empty geoid -> 400, reserved suggested_slug -> 400, duplicate active town -> 409, unknown town -> 400, invalid color -> 400.
	var refusal refusalBody
	decodeStatus(t, sa.post("/api/v1/admin/authorities/activate", obj("townGeoid", "")), 400, &refusal)
	if refusal.Field != "townGeoid" {
		t.Fatalf("empty townGeoid activate: %+v", refusal)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO towns (geoid, name, state, census_kind, suggested_slug, geom, display_geom)
		SELECT '9999999999', 'Admin', 'MA', 'town', 'admin', geom, display_geom FROM towns WHERE geoid = '2500170605'`); err != nil {
		t.Fatal(err)
	}
	decodeStatus(t, sa.post("/api/v1/admin/authorities/activate", obj("townGeoid", "9999999999")), 400, &refusal)
	if refusal.Field != "townGeoid" {
		t.Fatalf("reserved suggestedSlug activate: %+v", refusal)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM towns WHERE geoid = '9999999999'`); err != nil {
		t.Fatal(err)
	}
	decodeStatus(t, sa.post("/api/v1/admin/authorities/activate", obj("townGeoid", "2500170605")), 409, &refusal)
	if refusal.Field != "townGeoid" {
		t.Fatalf("duplicate activate: %+v", refusal)
	}
	decodeStatus(t, sa.post("/api/v1/admin/authorities/activate", obj("townGeoid", "2599999999")), 400, &refusal)
	if refusal.Field != "townGeoid" {
		t.Fatalf("unknown town activate: %+v", refusal)
	}
	decodeStatus(t, sa.post("/api/v1/admin/authorities/activate", obj("townGeoid", "2500155500", "primaryColor", "not-hex")), 400, &refusal)
	if refusal.Field != "primaryColor" {
		t.Fatalf("invalid color activate: %+v", refusal)
	}
}

func TestSuperUserSetTownWebsiteAndLocationPreservesPublicDetails(t *testing.T) {
	ctx := context.Background()
	e := setupAPI(t)
	pool := importTowns(t, e)
	sa := e.superAdmin(t)

	anon := e.client(t, "")
	anon.ensureCSRF()
	if r := anon.put("/api/v1/admin/towns/2500170605/website", obj("website", "https://www.truro-ma.gov")); r.StatusCode != 401 {
		t.Fatalf("anon set town website: %d", r.StatusCode)
	}

	if r := sa.post("/api/v1/admin/users", obj("email", "admin@ptown.test", "tenantSlug", "ptown")); r.StatusCode != 200 {
		t.Fatalf("seed tenant admin: %d", r.StatusCode)
	}
	ct := e.client(t, "ptown")
	ct.ensureCSRF()
	ct.post("/api/v1/auth/request-password-reset", obj("email", "admin@ptown.test"))
	ct.post("/api/v1/auth/set-password", obj("token", e.mailer.token(), "password", "tenantadminpw12"))
	ct.post("/api/v1/auth/login", obj("email", "admin@ptown.test", "password", "tenantadminpw12"))
	if r := ct.put("/api/v1/admin/towns/2500170605/website", obj("website", "https://www.truro-ma.gov")); r.StatusCode != 403 {
		t.Fatalf("town admin set town website: %d", r.StatusCode)
	}

	var refusal refusalBody
	decodeStatus(t, sa.put("/api/v1/admin/towns/bad-id/website", obj("website", "https://www.truro-ma.gov")), 400, &refusal)
	if refusal.Field != "geoid" {
		t.Fatalf("bad geoid field = %q", refusal.Field)
	}
	decodeStatus(t, sa.put("/api/v1/admin/towns/2500170605/website", obj("website", "javascript:alert(1)")), 400, &refusal)
	if refusal.Field != "website" {
		t.Fatalf("bad website field = %q", refusal.Field)
	}
	decodeStatus(t, sa.put("/api/v1/admin/towns/2599999999/website", obj("website", "https://www.truro-ma.gov")), 404, &refusal)
	if refusal.Field != "geoid" {
		t.Fatalf("unknown geoid field = %q", refusal.Field)
	}

	// Set website on an unlinked town, verify GET /towns and platform_audit_log.
	var ref townRef
	decodeStatus(t, sa.put("/api/v1/admin/towns/2500170605/website", obj("website", "https://www.truro-ma.gov")), 200, &ref)
	if ref.Website == nil || *ref.Website != "https://www.truro-ma.gov" {
		t.Fatalf("updated website = %v", ref.Website)
	}
	var action string
	if err := pool.QueryRow(ctx, `SELECT action FROM platform_audit_log ORDER BY created_at DESC LIMIT 1`).Scan(&action); err != nil || action != "town.website" {
		t.Fatalf("audit action = %q (%v), want town.website", action, err)
	}
	var pub townsBody
	decodeStatus(t, anon.get("/api/v1/towns"), 200, &pub)
	if p := pub.props(t, "2500170605"); p["website"] != "https://www.truro-ma.gov" {
		t.Fatalf("GET /towns website = %v", p["website"])
	}

	// Clear website with an empty string.
	var cleared townRef
	decodeStatus(t, sa.put("/api/v1/admin/towns/2500170605/website", obj("website", "")), 200, &cleared)
	if cleared.Website != nil {
		t.Fatalf("cleared website = %v, want nil", *cleared.Website)
	}
	var clearedPub townsBody
	decodeStatus(t, anon.get("/api/v1/towns"), 200, &clearedPub)
	if _, has := clearedPub.props(t, "2500170605")["website"]; has {
		t.Fatalf("cleared website still present in GET /towns")
	}

	// Saving public harbor details, then updating tenant location, preserves description/season/vhfChannel.
	if r := putJSON(ct, "/api/v1/admin/harbor/settings", obj(
		"defaultReservedRadiusM", 15,
		"ownershipVisibility", "occupancy_only",
		"defaultZoom", 14,
		"description", "Protected outer harbor.",
		"season", "May 1 – Oct 15",
		"vhfChannel", "12",
	)); r.StatusCode != 204 {
		t.Fatalf("put harbor settings: %d", r.StatusCode)
	}
	if r := sa.put("/api/v1/admin/tenants/"+e.tenantA.String()+"/location", obj(
		"centerLat", 42.05, "centerLng", -70.18, "zoom", 13,
	)); r.StatusCode != 204 {
		t.Fatalf("set tenant location: %d", r.StatusCode)
	}
	var gotMap struct {
		Settings struct {
			Description string `json:"description"`
			Season      string `json:"season"`
			VhfChannel  string `json:"vhfChannel"`
		} `json:"settings"`
	}
	decode(t, ct.get("/api/v1/map"), &gotMap)
	if gotMap.Settings.Description != "Protected outer harbor." ||
		gotMap.Settings.Season != "May 1 – Oct 15" ||
		gotMap.Settings.VhfChannel != "12" {
		t.Fatalf("SetLocation overwrote public details: %+v", gotMap.Settings)
	}
}
