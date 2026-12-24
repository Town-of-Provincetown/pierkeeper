package webui

import (
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

const sampleIndex = `<title>PierKeeper — municipal harbor and mooring management</title>` +
	`<meta name="description" content="Moorings, permits, and payments for the Town of Provincetown." />` +
	`<meta property="og:title" content="PierKeeper — municipal harbor and mooring management" />` +
	`<meta property="og:description" content="Moorings, permits, and payments for the Town of Provincetown." />` +
	`<meta property="og:url" content="https://www.pierkeeper.com/" />` +
	`<meta property="og:image" content="https://www.pierkeeper.com/og-image.png" />` +
	`<meta name="twitter:image" content="https://www.pierkeeper.com/og-image.png">` +
	`<meta name="twitter:title" content="PierKeeper — municipal harbor and mooring management" />` +
	`<meta name="twitter:description" content="Moorings, permits, and payments for the Town of Provincetown." />`

func TestRenderHeadApex(t *testing.T) {
	out := string(renderHead([]byte(sampleIndex), "https://www.pierkeeper.com", "/", nil, ""))
	// no tenant: title/description stay default
	if !strings.Contains(out, "PierKeeper — municipal harbor and mooring management") {
		t.Fatalf("apex title missing: %s", out)
	}
	if !strings.Contains(out, `property="og:url" content="https://www.pierkeeper.com/"`) {
		t.Fatalf("apex og:url changed: %s", out)
	}
	if !strings.Contains(out, `content="https://www.pierkeeper.com/og-image.png"`) {
		t.Fatalf("apex og:image changed: %s", out)
	}
}

func TestRenderHeadTenant(t *testing.T) {
	tn := &tenancy.Tenant{Name: "Provincetown", Slug: "provincetown"}
	out := string(renderHead([]byte(sampleIndex), "https://harbormaster.boats/provincetown", "/", tn, ""))

	if !strings.Contains(out, "Provincetown Harbor — moorings") {
		t.Fatalf("tenant title not injected: %s", out)
	}
	if !strings.Contains(out, "moorings and permits in Provincetown.") {
		t.Fatalf("tenant description not injected: %s", out)
	}
	// og:image/og:url rebased to the tenant origin (absolute, correct host)
	if !strings.Contains(out, `content="https://harbormaster.boats/provincetown/og-image.png"`) {
		t.Fatalf("og:image not rebased to tenant origin: %s", out)
	}
	if n := strings.Count(out, "/provincetown/og-image.png"); n != 2 {
		t.Fatalf("og:image and twitter:image under the town base: got %d: %s", n, out)
	}
	if strings.Contains(out, "pierkeeper.com") {
		t.Fatalf("default base host should have been replaced: %s", out)
	}
}

func TestRenderHeadPerPathTenant(t *testing.T) {
	tn := &tenancy.Tenant{Name: "Provincetown", Slug: "provincetown"}
	out := string(renderHead([]byte(sampleIndex), "https://harbormaster.boats/provincetown", "/account/vessels", tn, ""))
	if !strings.Contains(out, "My vessels · Provincetown") {
		t.Fatalf("per-path title missing: %s", out)
	}
	if !strings.Contains(out, "vessels on your Provincetown account") {
		t.Fatalf("per-path description missing: %s", out)
	}
	// og:url is the actual deep link...
	if !strings.Contains(out, `content="https://harbormaster.boats/provincetown/account/vessels"`) {
		t.Fatalf("og:url not the deep link: %s", out)
	}
	// ...and og:image is STILL rebased to the tenant origin (the og:url change must not break it).
	if !strings.Contains(out, `content="https://harbormaster.boats/provincetown/og-image.png"`) {
		t.Fatalf("og:image rebase broken: %s", out)
	}
	// the title appears in <title> + og:title + twitter:title (3 occurrences).
	if strings.Count(out, "My vessels · Provincetown") < 3 {
		t.Fatalf("title not applied to all tags: %s", out)
	}
}

func TestRenderHeadDynamicAndTrailingSlash(t *testing.T) {
	tn := &tenancy.Tenant{Name: "Provincetown", Slug: "provincetown"}
	// dynamic route: slug NOT resolved → static "Apply for a permit".
	out := string(renderHead([]byte(sampleIndex), "https://harbormaster.boats/provincetown", "/apply/kayak-racks", tn, ""))
	if !strings.Contains(out, "Apply for a permit · Provincetown") {
		t.Fatalf("dynamic route title: %s", out)
	}
	// trailing slash decorates the same as the bare path.
	out2 := string(renderHead([]byte(sampleIndex), "https://harbormaster.boats/provincetown", "/account/vessels/", tn, ""))
	if !strings.Contains(out2, "My vessels · Provincetown") {
		t.Fatalf("trailing slash not trimmed: %s", out2)
	}
}

func TestRenderHeadUnknownAndApexPath(t *testing.T) {
	tn := &tenancy.Tenant{Name: "Provincetown", Slug: "provincetown"}
	// unknown path on a tenant host → host default (marketing title).
	out := string(renderHead([]byte(sampleIndex), "https://harbormaster.boats/provincetown", "/nope", tn, ""))
	if !strings.Contains(out, "Provincetown Harbor — moorings") {
		t.Fatalf("unknown path should fall back to host default: %s", out)
	}
	// per-path on the APEX (no tenant) → "· PierKeeper".
	apex := string(renderHead([]byte(sampleIndex), "https://www.pierkeeper.com", "/account/vessels", nil, ""))
	if !strings.Contains(apex, "My vessels · PierKeeper") {
		t.Fatalf("apex per-path title: %s", apex)
	}
}

func TestRouteMetaMatcher(t *testing.T) {
	cases := []struct {
		path  string
		title string
		ok    bool
	}{
		{"/console", "Console", true},
		{"/admin", "Console", true},
		{"/console/users", "Users", true},
		{"/console/users/abc-123", "Users", true},
		{"/console/users/abc/extra", "", false}, // too many segments
		{"/admin/users", "Users", true},
		{"/admin/users/abc-123", "Users", true},
		{"/admin/users/abc/extra", "", false}, // too many segments
		{"/account/vessels", "My vessels", true},
		{"/account/documents", "My documents", true},
		{"/available", "What's available", true},
		{"/waitlists", "Public waitlists", true},
		{"/console/waitlists", "Waitlists", true},
		{"/console/waitlists/entry-1", "Waitlist entry", true},
		{"/inventory/kayak-racks", "Places", true},
		{"/console/vessel-types", "Vessel types", true},
		{"/console/vessel-types/powerboat", "Vessel types", true},
		{"/console/inventory-records/abc-123", "Location records", true},
		{"/console/inventory-records/abc-123/def-456", "Spot details", true},
		{"/console/inventory", "Locations", true},
		{"/console/inventory/abc-123", "Locations", true},
		{"/console/inventory/kayak-racks", "Locations", true},
		{"/console/inventory/import", "Import spots", true},
		{"/console/invoices/send-selected", "Send selected invoices", true},
		{"/admin/invoices/send-selected", "Send selected invoices", true},
		{"/console/invoices/inv-123", "Invoice", true},
		{"/console/sell", "Sell", true},
		{"/console/activity", "Logbook", true},
		{"/console/incidents", "Incidents", true},
		{"/console/incidents/inc-123", "Incident report", true},
		{"/console/incidents/shared/abc-123", "Shared incident report", true},
		{"/console/incidents/shared/abc-123/extra", "", false},
		{"/console/harbor", "Harbor settings", true},
		{"/console/areas", "Fields & areas", true},
		{"/admin/areas", "Fields & areas", true},
		{"/console/areas/a-123", "", false},
		{"/console/areas/mooring_field/a-123", "Area details", true},
		{"/admin/areas/restricted_area/r-123", "Area details", true},
		{"/console/areas/mooring_field/a-123/extra", "", false},
		{"/console/security", "Sign-in security", true},
		{"/console/schema", "Schema", true},
		{"/console/platform/schema", "Platform schema", true},
		{"/console/platform/two-factor", "Two-factor sign-in", true},
		{"/console/platform/map-catalogs", "Map catalogs", true},
		{"/console/moorings/log-inspections", "Log inspections", true},
		{"/admin/moorings/log-inspections", "Log inspections", true},
		{"/console/moorings", "Moorings", true},
		{"/admin/moorings", "Moorings", true},
		{"/console/moorings/m-123", "Mooring", true},
		{"/admin/moorings/m-123", "Mooring", true},
		{"/console/moorings/m-123/extra", "", false},
		{"/console/products", "Products", true},
		{"/console/authorities", "Authority", true},
		{"/console/authorities/compare", "Compare authorities", true},
		{"/admin/authorities/compare", "Compare authorities", true},
		{"/console/authorities/ptown", "Authority", true},
		{"/console/municipalities", "Authority", true},
		{"/console/tracker", "Tracker", true},
		{"/console/tracker/new", "New tracker item", true},
		{"/console/tracker/progress", "Progress", true},
		{"/admin/tracker/progress", "Progress", true},
		{"/console/tracker/api-keys", "Agent API keys", true},
		{"/console/tracker/42", "Tracker item", true},
		{"/towns", "", false},
		{"/explore", "Map of the harbors", true},
		{"/", "", false},     // root excluded
		{"/nope", "", false}, // unknown
	}
	for _, c := range cases {
		title, _, ok := routeMeta(c.path)
		if ok != c.ok || title != c.title {
			t.Fatalf("routeMeta(%q) = (%q, %v), want (%q, %v)", c.path, title, ok, c.title, c.ok)
		}
	}
}

// A request path is attacker-controlled. Putting it raw into og:url once let a link such as
// /x"><script>… close the attribute and run script on a tenant host (gosec G705).
func TestRenderHeadEscapesPathInOgURL(t *testing.T) {
	out := string(renderHead([]byte(sampleIndex), "https://harbormaster.boats/provincetown", `/x"><b>injected</b>`, nil, ""))
	if strings.Contains(out, "<b>injected</b>") {
		t.Fatalf("raw markup from the path reached the page: %s", out)
	}
	if !strings.Contains(out, `content="https://harbormaster.boats/provincetown/x&#34;&gt;&lt;b&gt;injected&lt;/b&gt;"`) {
		t.Fatalf("og:url is not the escaped deep link: %s", out)
	}
}

func TestEveryRouteTableFirstSegmentIsReserved(t *testing.T) {
	for _, rt := range routeTable {
		if first := rt.pattern[0]; !tenancy.IsReserved(first) {
			t.Errorf("routeTable entry %v: first segment %q is not reserved", rt.pattern, first)
		}
	}
}

func TestHandlerServesTheTownOgImage(t *testing.T) {
	h := Handler("")
	req := httptest.NewRequest("GET", "/og-image.png", nil) // the resolver already stripped "/provincetown"
	req = req.WithContext(tenancy.WithTenant(req.Context(), &tenancy.Tenant{Name: "Provincetown", Slug: "provincetown", PrimaryColor: "#0ea5e9"}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("code %d type %q", rec.Code, rec.Header().Get("Content-Type"))
	}
}

func TestHandlerHeadUsesTheTownBase(t *testing.T) {
	h := handler(fstest.MapFS{"index.html": {Data: []byte(sampleIndex)}}, "")
	req := httptest.NewRequest("GET", "/apply", nil)
	req.Host = "harbormaster.boats"
	req.Header.Set("X-Forwarded-Proto", "https")
	// tenancy.Middleware stores the base. This test gives the handler the same context.
	ctx := tenancy.WithTenant(req.Context(), &tenancy.Tenant{Name: "Provincetown", Slug: "provincetown"})
	req = req.WithContext(tenancy.WithRequest(ctx, req.Host, "https://harbormaster.boats/provincetown", "https://harbormaster.boats/provincetown"))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	body := rec.Body.String()
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("code %d type %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if !strings.Contains(body, `content="https://harbormaster.boats/provincetown/apply"`) {
		t.Fatalf("og:url not under the town base: %s", body)
	}
	if !strings.Contains(body, "Apply for a permit · Provincetown") {
		t.Fatalf("title missing: %s", body)
	}
}

func TestHandlerHeadUsesTheRootBase(t *testing.T) {
	h := handler(fstest.MapFS{"index.html": {Data: []byte(sampleIndex)}}, "")
	req := httptest.NewRequest("GET", "/login", nil)
	req = req.WithContext(tenancy.WithRequest(req.Context(), "localhost:8080", "http://localhost:8080", "http://localhost:8080"))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), `content="http://localhost:8080/login"`) {
		t.Fatalf("og:url not under the root base: %s", rec.Body.String())
	}
}

// The platform host is pierkeeper.com. A town page there names its own address once: the
// default base in index.html is the www host, so the town path is not added twice.
func TestRenderHeadTownOnThePlatformHost(t *testing.T) {
	tn := &tenancy.Tenant{Name: "Provincetown", Slug: "provincetown"}
	out := string(renderHead([]byte(sampleIndex), "https://pierkeeper.com/provincetown", "/", tn, ""))
	if !strings.Contains(out, `property="og:url" content="https://pierkeeper.com/provincetown/"`) {
		t.Fatalf("og:url of a town on the platform host: %s", out)
	}
	if strings.Contains(out, "/provincetown/provincetown") || strings.Contains(out, "www.pierkeeper.com") {
		t.Fatalf("the town path is doubled, or the default base stays: %s", out)
	}
	if defaultBase == "https://pierkeeper.com" {
		t.Fatal("the default base must differ from the platform host")
	}
}
