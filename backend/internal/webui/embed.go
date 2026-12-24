// Package webui serves the embedded, pre-built SPA. In development the SPA is served
// by Vite; in production these embedded assets are served by the Go server on the same
// origin as the API, so path-based tenancy works for both.
package webui

import (
	"bytes"
	"embed"
	"html"
	"io/fs"
	"net/http"
	"regexp"
	"strings"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

//go:embed all:public
var assets embed.FS

// Default link-preview strings — these appear verbatim in index.html's <title> + the
// Open Graph / Twitter tags, so a single replace updates them all together.
const (
	defaultTitle = "PierKeeper — municipal harbor and mooring management"
	defaultDesc  = "Moorings, permits, and payments for the Town of Provincetown."
	// defaultBase is never the address of a request: www redirects to the platform host. If it
	// were the platform host, the second replace below would add the town path twice.
	defaultBase = "https://www.pierkeeper.com"
)

// Handler serves embedded static assets, falling back to index.html for client-side
// routes. Register it as chi's NotFound handler so /api/v1 routes always take
// precedence. The index.html head is rewritten per request (renderHead) so link
// previews are absolute and municipality-branded.
// Handler serves the embedded SPA. banner is the environment banner text: when non-empty
// every page gets a fixed red bar naming the environment. It is a VALUE, not a branch on the
// environment's name — production simply leaves it empty (see AGENTS.md, Auth → Email for the
// same pattern). Non-technical reviewers could not tell staging from production otherwise.
func Handler(banner string) http.Handler {
	sub, err := fs.Sub(assets, "public")
	if err != nil {
		panic(err)
	}
	return handler(sub, banner)
}

// handler holds the body of Handler. The tests give it a small file system.
func handler(sub fs.FS, banner string) http.Handler {
	index, err := fs.ReadFile(sub, "index.html")
	if err != nil {
		panic(err)
	}
	ogStatic, _ := fs.ReadFile(sub, "og-image.png") // default card (apex / fallback)
	fileServer := http.FileServer(http.FS(sub))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Link-preview image: branded per municipality in a town, else the
		// static default. The server builds it per request, so og:image={base}/og-image.png works.
		if r.URL.Path == "/og-image.png" {
			tenant, _ := tenancy.FromContext(r.Context())
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Cache-Control", "public, max-age=3600")
			_, _ = w.Write(ogImageFor(tenant, ogStatic))
			return
		}
		if r.URL.Path != "/" {
			if f, err := sub.Open(r.URL.Path[1:]); err == nil {
				_ = f.Close()
				fileServer.ServeHTTP(w, r)
				return
			}
			// Self-hosted map font glyphs (/fonts/{stack}/{range}.pbf): a missing range MUST
			// be a real 404 so MapLibre degrades gracefully (renders the glyphs it has) rather
			// than receiving — and trying to parse — the SPA's index.html as a glyph PBF.
			// A missing build asset (/assets/…) is a 404 for the same reason: the SPA HTML with
			// a 200 hid a missing MapLibre worker file behind a vague MIME-type error.
			if strings.HasPrefix(r.URL.Path, "/fonts/") || strings.HasPrefix(r.URL.Path, "/assets/") {
				http.NotFound(w, r)
				return
			}
		}
		// SPA fallback: serve index.html for client-side routes. The head is rewritten for this
		// request. tenancy.Middleware already resolved the town from the first path segment and
		// stripped it, so r.URL.Path is the page path. It also stored the base, origin + "/<slug>".
		tenant, _ := tenancy.FromContext(r.Context())
		base := tenancy.BaseFromContext(r.Context())
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(renderHead(index, base, r.URL.Path, tenant, banner)) // #nosec G705 -- renderHead HTML-escapes the base and the path (TestRenderHeadEscapesPathInOgURL)
	})
}

// route is one entry in the per-path link-preview table. pattern is the URL split on
// "/"; a ":param" segment matches any non-empty segment. desc uses {M} = municipality
// (in a town) / "PierKeeper" (apex).
type route struct {
	pattern     []string
	title, desc string
}

// routeTable mirrors web/src/App.tsx's <Route> list (KEEP IN SYNC when routes change).
// title = the page's usePageTitle string; dynamic detail routes (:id/:slug) collapse to
// their list title. The root "/" is intentionally absent (keeps the marketing title).
var routeTable = []route{
	{[]string{"explore"}, "Map of the harbors", "Explore the harbors of New England on one map."},
	{[]string{"available"}, "What's available", "See which places are open in {M} and apply for one."},
	{[]string{"waitlists"}, "Public waitlists", "Published waitlist information for {M}."},
	{[]string{"inventory", ":slug"}, "Places", "See which places are open in {M} and apply for one."},
	{[]string{"apply"}, "Apply for a permit", "Apply for a mooring or permit in {M}."},
	{[]string{"apply", ":slug"}, "Apply for a permit", "Apply for a mooring or permit in {M}."},
	{[]string{"login"}, "Sign in", "Sign in to your {M} harbor account."},
	{[]string{"register"}, "Create account", "Create a {M} harbor account."},
	{[]string{"set-password"}, "Set your password", "Set your {M} harbor account password."},
	{[]string{"reset"}, "Reset password", "Reset your {M} harbor account password."},
	{[]string{"verify-email"}, "Verify email", "Verify your {M} harbor account email."},
	{[]string{"verify-email-change"}, "Verify email change", "Confirm your new {M} harbor account email."},
	{[]string{"unsubscribe"}, "Unsubscribe", "Stop the PierKeeper tracker emails of one kind."},
	{[]string{"applications"}, "My permits & applications", "Your moorings, permits, and applications in {M}."},
	{[]string{"account"}, "My account", "Your permits, invoices, profile and vessels in {M}."},
	{[]string{"account", "profile"}, "My profile", "Manage your contact details on your {M} account."},
	{[]string{"account", "vessels"}, "My vessels", "Add and manage the vessels on your {M} account."},
	{[]string{"account", "vessels", ":id"}, "Vessel", "One of the vessels on your {M} account."},
	{[]string{"account", "insurance"}, "My insurance", "Manage your insurance policies in {M}."},
	{[]string{"account", "documents"}, "My documents", "View and restore your uploaded documents in {M}."},
	{[]string{"account", "payments"}, "Payments", "See and pay everything you owe in {M}."},
	{[]string{"permits", ":key"}, "Permit", "Permit details in {M}."},
	{[]string{"account", "permits", ":id"}, "Permit", "Your permit details in {M}."}, // legacy → redirects to /permits/:key
	{[]string{"console"}, "Console", "Harbor administration — {M}."},
	{[]string{"console", "users"}, "Users", "Harbor administration — {M}."},
	{[]string{"console", "users", ":id"}, "Users", "Harbor administration — {M}."},
	{[]string{"console", "vessels"}, "All vessels", "Harbor administration — {M}."},
	{[]string{"console", "vessels", "new"}, "Add vessel", "Add a customer vessel — {M}."},
	{[]string{"console", "vessels", ":id"}, "Vessel", "Harbor administration — {M}."},
	{[]string{"console", "patons"}, "Private aids to navigation", "Harbor administration — {M}."},
	{[]string{"console", "patons", ":id"}, "Private aids to navigation", "Harbor administration — {M}."},
	{[]string{"console", "patons", ":id", "cg-2554"}, "CG-2554 report", "Coast Guard CG-2554 report — {M}."},
	{[]string{"console", "accounting"}, "Accounting", "Harbor administration — {M}."},
	{[]string{"console", "messages"}, "Messages", "Harbor administration — {M}."},
	{[]string{"console", "messages", "new"}, "New message", "Harbor administration — {M}."},
	{[]string{"console", "messages", "people", ":userId"}, "Messages", "Harbor administration — {M}."},
	{[]string{"console", "messages", ":id"}, "Message", "Harbor administration — {M}."},
	{[]string{"account", "messages"}, "Messages", "Your messages from {M}."},
	{[]string{"account", "messages", "office"}, "Harbormaster Office", "Your messages with {M}."},
	{[]string{"account", "messages", ":id"}, "Messages", "Your messages from {M}."},
	{[]string{"console", "permits"}, "Permits & applications", "Harbor administration — {M}."},
	{[]string{"console", "permits", ":key"}, "Permit", "Harbor administration — {M}."},
	{[]string{"console", "waitlists"}, "Waitlists", "Harbor administration — {M}."},
	{[]string{"console", "waitlists", ":id"}, "Waitlist entry", "Harbor administration — {M}."},
	{[]string{"console", "harbor"}, "Harbor settings", "Harbor administration — {M}."},
	{[]string{"console", "areas"}, "Fields & areas", "Harbor administration — {M}."},
	{[]string{"console", "areas", ":kind", ":id"}, "Area details", "Harbor administration — {M}."},
	{[]string{"console", "security"}, "Sign-in security", "Sign-in security — {M}."},
	{[]string{"console", "schema"}, "Schema", "How the parts of PierKeeper work together — {M}."},
	{[]string{"console", "moorings"}, "Moorings", "Harbor administration — {M}."},
	{[]string{"console", "moorings", "log-inspections"}, "Log inspections", "Harbor administration — {M}."},
	{[]string{"console", "moorings", ":id"}, "Mooring", "Harbor administration — {M}."},
	{[]string{"console", "issue"}, "Issue a permit", "Harbor administration — {M}."},
	{[]string{"console", "sell"}, "Sell", "Harbor administration — {M}."},
	{[]string{"console", "activity"}, "Logbook", "Harbor administration — {M}."},
	{[]string{"console", "incidents"}, "Incidents", "Harbor administration — {M}."},
	{[]string{"console", "incidents", "shared", ":shareId"}, "Shared incident report", "Harbor administration — {M}."},
	{[]string{"console", "incidents", ":id"}, "Incident report", "Harbor administration — {M}."},
	{[]string{"console", "desk"}, "Needs you", "Harbor administration desk — {M}."},
	{[]string{"console", "products"}, "Products", "Harbor administration — {M}."},
	{[]string{"console", "permit-types"}, "Permits", "Harbor administration — {M}."},
	{[]string{"console", "permit-types", ":slug"}, "Permits", "Harbor administration — {M}."},
	{[]string{"console", "vessel-types"}, "Vessel types", "Harbor administration — {M}."},
	{[]string{"console", "vessel-types", ":slug"}, "Vessel types", "Harbor administration — {M}."},
	{[]string{"console", "profile-fields"}, "Applicant info", "Harbor administration — {M}."},
	{[]string{"console", "finances"}, "Finances", "Harbor administration — {M}."},
	{[]string{"console", "inventory-records", ":rootId"}, "Location records", "Browse location records in {M}."},
	{[]string{"console", "inventory-records", ":rootId", ":unitId"}, "Spot details", "View spot details in {M}."},
	{[]string{"console", "inventory"}, "Locations", "Harbor administration — {M}."},
	{[]string{"console", "inventory", "import"}, "Import spots", "Harbor administration — {M}."}, // before :slug (first match wins)
	{[]string{"console", "inventory", ":slug"}, "Locations", "Harbor administration — {M}."},
	{[]string{"invoices", ":id"}, "Invoice", "Permits, moorings & payments — {M}."},
	{[]string{"console", "invoices", "send-selected"}, "Send selected invoices", "Harbor administration — {M}."}, // before :id (first match wins)
	{[]string{"console", "invoices", ":id"}, "Invoice", "Harbor administration — {M}."},
	{[]string{"checkout", "return"}, "Payment", "Permits, moorings & payments — {M}."},
	{[]string{"console", "applications"}, "Permits & applications", "Harbor administration — {M}."}, // → redirects to the console
	{[]string{"console", "applications", ":id"}, "Review applications", "Harbor administration — {M}."},
	{[]string{"console", "authorities"}, "Authority", "PierKeeper platform administration."},
	{[]string{"console", "authorities", "compare"}, "Compare authorities", "Compare harbor fees and facts across New England Authorities."},
	{[]string{"console", "authorities", ":slug"}, "Authority", "PierKeeper platform administration."},
	{[]string{"console", "authorities", ":slug", "research"}, "Authority", "PierKeeper platform administration."},
	{[]string{"console", "municipalities"}, "Authority", "PierKeeper platform administration."},
	{[]string{"console", "municipalities", ":slug"}, "Authority", "PierKeeper platform administration."},
	{[]string{"console", "platform", "people"}, "Accounts", "PierKeeper platform administration."},
	{[]string{"console", "platform", "schema"}, "Platform schema", "PierKeeper platform administration."},
	{[]string{"console", "platform", "two-factor"}, "Two-factor sign-in", "PierKeeper platform administration."},
	{[]string{"console", "platform", "map-catalogs"}, "Map catalogs", "PierKeeper platform administration."},
	{[]string{"console", "compliance"}, "Compliance", "PierKeeper platform administration."},
	{[]string{"console", "compliance", "program"}, "Security program", "PierKeeper platform administration."},
	{[]string{"console", "compliance", "evidence"}, "Evidence", "PierKeeper platform administration."},
	{[]string{"console", "compliance", "providers"}, "Providers", "PierKeeper platform administration."},
	{[]string{"console", "compliance", "devices"}, "Devices", "PierKeeper platform administration."},
	{[]string{"console", "compliance", "training"}, "Security training", "PierKeeper platform administration."},
	{[]string{"console", "compliance", "offboarding"}, "Offboarding", "PierKeeper platform administration."},
	{[]string{"console", "compliance", "incidents"}, "Incidents and drills", "PierKeeper platform administration."},
	{[]string{"console", "compliance", "monitoring"}, "Monitoring", "PierKeeper platform administration."},
	{[]string{"console", "tracker"}, "Tracker", "PierKeeper platform administration."},
	{[]string{"console", "tracker", "new"}, "New tracker item", "PierKeeper platform administration."}, // before :number (first match wins)
	{[]string{"console", "tracker", "progress"}, "Progress", "PierKeeper platform administration."},
	{[]string{"console", "tracker", "api-keys"}, "Agent API keys", "PierKeeper platform administration."},
	{[]string{"console", "tracker", ":number"}, "Tracker item", "PierKeeper platform administration."},
}

// routeMeta returns the per-path title + description template for a known route, or
// ok=false for the root / an unknown path (which keep the per-town default decoration).
func routeMeta(path string) (title, desc string, ok bool) {
	if path != "/" {
		path = strings.TrimSuffix(path, "/")
	}
	segs := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if len(segs) > 0 && segs[0] == "admin" {
		segs[0] = "console"
	}
	for _, rt := range routeTable {
		if segMatch(rt.pattern, segs) {
			return rt.title, rt.desc, true
		}
	}
	return "", "", false
}

func segMatch(pattern, segs []string) bool {
	if len(pattern) != len(segs) {
		return false
	}
	for i, ps := range pattern {
		if strings.HasPrefix(ps, ":") {
			if segs[i] == "" {
				return false
			}
			continue
		}
		if ps != segs[i] {
			return false
		}
	}
	return true
}

// renderHead rewrites the embedded index.html head for this request. The base is the origin,
// plus "/<slug>" in a town. og:url → base+path. og:image → base/og-image.png.
// The title and description are page-specific (known route) or the town default (root or unknown path).
func renderHead(index []byte, base, path string, tenant *tenancy.Tenant, banner string) []byte {
	// 1. og:url → the actual deep link. MUST precede the default-base→base pass (pass 2, which would
	//    otherwise consume this anchor and leave og:url at the bare origin). `path` already
	//    has a leading slash, so it's base+path (base has no trailing slash).
	out := bytes.ReplaceAll(index,
		[]byte(`content="`+defaultBase+`/"`),
		[]byte(`content="`+html.EscapeString(base+path)+`"`))
	// 2. default base → base (now only rebases og:image).
	out = bytes.ReplaceAll(out, []byte(defaultBase), []byte(html.EscapeString(base)))
	// 3+4. title + description.
	brand := "PierKeeper"
	if tenant != nil && tenant.Name != "" {
		brand = tenant.Name
	}
	if title, descTpl, ok := routeMeta(path); ok {
		fullTitle := html.EscapeString(title + " · " + brand)
		fullDesc := html.EscapeString(strings.ReplaceAll(descTpl, "{M}", brand))
		out = bytes.ReplaceAll(out, []byte(defaultTitle), []byte(fullTitle))
		out = bytes.ReplaceAll(out, []byte(defaultDesc), []byte(fullDesc))
	} else if tenant != nil && tenant.Name != "" {
		// Root or unknown path in a town: the existing marketing decoration.
		title := html.EscapeString(tenant.Name + " Harbor — moorings & permits")
		desc := html.EscapeString("Find, apply for, and manage moorings and permits in " + tenant.Name + ".")
		out = bytes.ReplaceAll(out, []byte(defaultTitle), []byte(title))
		out = bytes.ReplaceAll(out, []byte(defaultDesc), []byte(desc))
	}
	// Root / unknown on the apex: leave the index.html defaults (marketing).
	return injectBanner(out, banner)
}

// previewBanner starts the banner of a pull request preview (previewdb.Banner).
const previewBanner = "Preview · "

// injectBanner puts a bar naming this environment at the top of the page, as the first
// element in <body>. It is rendered by the SERVER, ahead of the React bundle, so it is on
// screen from the first paint and cannot be missed while a page loads. It is a normal block,
// not fixed, so it pushes all of the app down instead of covering the top of it. It also sets
// --env-banner-h, which the app layout subtracts from the screen height, so a full-screen page
// (the harbor map) does not scroll by the banner's height. Empty banner = nothing injected,
// which is production.
func injectBanner(out []byte, banner string) []byte {
	if strings.TrimSpace(banner) == "" {
		return out
	}
	color, name := "#dc2626", "Preview"
	switch {
	case strings.HasPrefix(banner, "Development —"):
		color, name = "#b45309", "Dev"
	case strings.HasPrefix(banner, "Staging —"):
		color, name = "#1d4ed8", "Staging"
	}
	// Only fixed labels and colors enter the document head.
	icon := `<meta name="site" content="` + name + `"><link rel="icon" type="image/svg+xml" href="data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 32 32'%3E%3Crect width='32' height='32' rx='7' fill='%23` + color[1:] + `'/%3E%3Ctext x='16' y='24' text-anchor='middle' font-size='24' fill='white'%3E` + name[:1] + `%3C/text%3E%3C/svg%3E"></head>`
	out = bytes.Replace(out, []byte("</head>"), []byte(icon), 1)
	out = bytes.Replace(out, []byte("<title>"), []byte("<title>["+name+"] "), 1)
	text := html.EscapeString(strings.ToUpper(strings.TrimSpace(banner)))
	if strings.HasPrefix(banner, previewBanner) {
		// A preview has a sign-in page with no password (docs/architecture/auth.md).
		text += ` · <a href="/login" style="color:#fff;text-decoration:underline">Switch user</a>`
	}
	bar := `<style>:root{--env-banner-h:22px}</style>` +
		`<div role="note" style="display:block;position:relative;z-index:2147483647;` +
		`background:` + color + `;color:#fff;font:700 clamp(9px,2.2vw,12px)/22px system-ui,sans-serif;` +
		`height:22px;text-align:center;letter-spacing:.01em">` +
		text + `</div>`
	if loc := bodyOpenRe.FindIndex(out); loc != nil {
		res := make([]byte, 0, len(out)+len(bar))
		res = append(res, out[:loc[1]]...)
		res = append(res, bar...)
		return append(res, out[loc[1]:]...)
	}
	return bytes.Replace(out, []byte(`<div id="root">`), []byte(bar+`<div id="root">`), 1)
}

// bodyOpenRe finds the opening <body> tag (with or without attributes).
var bodyOpenRe = regexp.MustCompile(`(?i)<body[^>]*>`)
