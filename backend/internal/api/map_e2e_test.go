package api_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/applications"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/compliance"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/config"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/documents"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/finance"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/ingest"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/insurance"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/messaging"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/people"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/permits"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/platform"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/profile"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/sales"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tracker"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
)

type mapEnv struct {
	compliance *compliance.Service // the compliance section (#266): tests run its daily jobs
	addr       string
	adminEmail string
	adminPass  string
	ownerID    uuid.UUID
	tenantID   uuid.UUID
	superPool  *pgxpool.Pool
	store      *db.Store
	mail       *captureMailer
	fakeStripe *finance.FakeProvider // the finance e2e flips its account flags
	finance    *finance.Service      // the finance e2e runs the bank-failure sweep
	messaging  *messaging.Service    // the messages e2e sends deliveries itself
	sales      *sales.Service        // the shop e2e runs the abandoned-purchase sweep
	spatial    *spatial.Service      // the activity feed e2e records mooring evidence
	srv               *api.Server
	certReader        *insurance.FakeReader
	feeSheetExtractor *permits.FakeFeeSheetExtractor
	extraction        *insurance.Service
	vessels    *vessels.Service // the conversation emails run after the commit (WaitChatEmails)
	blob       storage.Store    // the tracker e2e checks that a removed file leaves the bucket
	tracker    *tracker.Service // the tracker e2e wires a fake GitHub client (#353)
}

func setupMapAPI(t *testing.T) *mapEnv {
	t.Helper()
	t.Parallel()
	return setupMapAPISerial(t)
}

// setupMapAPISerial is setupMapAPI for a test that changes state of the whole process, such
// as the output of the log package. The test runs alone, not with the parallel tests.
func setupMapAPISerial(t *testing.T) *mapEnv {
	t.Helper()
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(superPool.Close)

	var tid, ownerID uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('ptown','Provincetown') RETURNING id`).Scan(&tid); err != nil {
		t.Fatal(err)
	}
	// Built-in Mooring permit type for this post-migration test tenant (mirrors platform.Create;
	// mooring applications reference it via the now-NOT-NULL permit_type_id).
	if _, err := superPool.Exec(ctx, `WITH g AS (
		  INSERT INTO gl_codes (tenant_id, code) VALUES ($1,'4000-MOORING')
		  ON CONFLICT (tenant_id, code) WHERE removed_at IS NULL DO UPDATE SET code = EXCLUDED.code RETURNING id
		)
		INSERT INTO permit_types (tenant_id, name, slug, description, price_cents, gl_code_id, active, billing_period, spatial_mode, requires_vessel)
		SELECT $1, 'Mooring permit', 'mooring-permit', '', 0, g.id, true, 'seasonal', 'mooring', true FROM g`, tid); err != nil {
		t.Fatal(err)
	}
	hash, err := auth.Hash("adminpassword12")
	if err != nil {
		t.Fatal(err)
	}
	// Unified identity: the credential lives on the global identity; the admin user is a
	// membership linked to it (login authenticates the identity).
	var adminIdentity uuid.UUID
	if err := superPool.QueryRow(ctx,
		`WITH i AS (INSERT INTO identities (password_hash,display_name,is_platform_admin,status)
		 VALUES ($1,'Boss Admin',false,'active') RETURNING id),
		 e AS (INSERT INTO identity_emails (identity_id,email,is_primary,verified_at) SELECT id,'boss@ptown.test',true,now() FROM i)
		 SELECT id FROM i`, hash).Scan(&adminIdentity); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO users (tenant_id,identity_id,email,role,status)
		 VALUES ($1,$2,'boss@ptown.test','admin','active') RETURNING id`, tid, adminIdentity).Scan(&ownerID); err != nil {
		t.Fatal(err)
	}

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appPool.Close)
	sqlDB, err := sql.Open("pgx", testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	store := db.NewStore(appPool)
	sessions := auth.NewSessionManager(sqlDB, false)
	authsvc := auth.NewService(store, auth.LogMailer{}, func(base, path, raw string) string { return base + path }, func(slug string) string { return "http://harbor.app/" + slug })
	resolver := tenancy.NewPathResolver(api.NewLookup(store), 0)
	vesselsvc := vessels.NewService(store)
	profilesvc := profile.NewService(store)
	var messagingsvc *messaging.Service
	mail := &captureMailer{wait: func() {
		vesselsvc.WaitChatEmails()
		if messagingsvc != nil {
			messagingsvc.WaitThreadEmails()
		}
	}}

	// Async ingest: a shared filesystem-staged ingest service + a real background worker, so the
	// sonar e2e drives the true async path (upload → enqueue → worker windows it → poll job).
	blob, err := storage.New(config.Config{StagingDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	vesselsvc.SetBlob(blob)
	ingestsvc := ingest.NewService(store, blob)
	fakeStripe := finance.NewFakeProvider()
	appsvc := applications.NewService(store, mail, func(slug string) string { return "http://harbor.app/" + slug }, billing.NewService(store))
	financesvc := finance.NewService(store, fakeStripe)
	financesvc.SetRefundNotifier(appsvc.SendRefundEmail)
	financesvc.SetPurchaseNotifier(appsvc.SendPurchaseEmailForPayment)
	appsvc.SetClaimLinker(authsvc.ClaimLink)
	financesvc.SetBankFailureNotifier(appsvc.SendBankPaymentFailedEmails)
	vesselsvc.SetChatNotifier(appsvc)
	spatialsvc := spatial.NewService(store)
	srv := api.NewServer(store, authsvc, sessions, spatialsvc, appsvc, platform.NewService(store, permits.NewService(store), vesselsvc, profilesvc), permits.NewService(store), billing.NewService(store), vesselsvc, profilesvc, ingestsvc, documents.NewService(store, blob), financesvc, "test-webhook-secret", "stripe-test-secret")
	srv.SetStripePublishableKey("pk_test_platform")
	// No messaging worker in tests: a test sends deliveries itself with DeliverPending.
	messagingsvc = messaging.NewService(store, mail, func(slug string) string { return "http://harbor.app/" + slug })
	srv.SetMessaging(messagingsvc)
	srv.SetPeoplePhotos(people.NewPhotoService(store, blob))
	certReader := &insurance.FakeReader{Answer: insurance.RawAnswer{IsProofOfInsurance: true}}
	extraction := insurance.NewService(store, documents.NewService(store, blob), certReader, "claude-test")
	srv.SetInsuranceExtraction(extraction)
	feeSheetExtractor := &permits.FakeFeeSheetExtractor{}
	srv.SetFeeSheetExtractor(feeSheetExtractor)
	compliancesvc := compliance.NewService(store, blob, mail, "https://harbor.app")
	srv.SetCompliance(compliancesvc)
	trackersvc := tracker.NewService(store)
	trackersvc.SetMail(mail, "https://harbor.app")
	trackersvc.SetBlob(blob)
	srv.SetTracker(trackersvc)
	srv.SetAuthorityLogoStorage(blob)
	srv.SetAttachmentsStorage(blob)
	worker := ingest.NewWorker(store, blob)
	worker.OnComplete(srv.ClearSonarTileCache)
	ingestsvc.SetNotifier(worker.Notify)
	wctx, wcancel := context.WithCancel(context.Background())
	t.Cleanup(wcancel)
	go worker.Run(wctx)
	api.SuperUsersSignInStrong(srv)
	handler := api.NewRouter(srv, resolver, sessions, store, nil, "", "")

	// This tenant is inserted directly via SQL (not platform.Create), so seed its built-in
	// vessel types explicitly — mirrors the Mooring permit type seed above.
	if err := vesselsvc.SeedDefaults(ctx, tid); err != nil {
		t.Fatal(err)
	}
	// Likewise seed the built-in applicant profile-field schema.
	if err := profilesvc.SeedDefaults(ctx, tid); err != nil {
		t.Fatal(err)
	}

	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	// Registered last, so it runs first: no email goroutine outlives the server or the pools.
	t.Cleanup(vesselsvc.WaitChatEmails)
	t.Cleanup(messagingsvc.WaitThreadEmails)
	return &mapEnv{compliance: compliancesvc, srv: srv, certReader: certReader, feeSheetExtractor: feeSheetExtractor, extraction: extraction, vessels: vesselsvc, sales: sales.NewService(store), spatial: spatialsvc, addr: ts.Listener.Addr().String(), adminEmail: "boss@ptown.test", adminPass: "adminpassword12", ownerID: ownerID, tenantID: tid, superPool: superPool, store: store, mail: mail, fakeStripe: fakeStripe, finance: financesvc, messaging: messagingsvc, blob: blob, tracker: trackersvc}
}

// anon returns a fresh CSRF-primed (but unauthenticated) client for anonymous apply flows.
func (e *mapEnv) anon(t *testing.T, host string) *client {
	c := e.client(t, host)
	c.ensureCSRF()
	return c
}

// publicMapHasMooring reports whether the public /map FeatureCollection includes the mooring id
// (the public read keeps expired, removed, and derelict moorings visible).
func (e *mapEnv) publicMapHasMooring(t *testing.T, host, mooringID string) bool {
	t.Helper()
	c := e.client(t, host)
	var m struct {
		Moorings struct {
			Features []struct {
				Properties map[string]any `json:"properties"`
			} `json:"features"`
		} `json:"moorings"`
	}
	decode(t, c.get("/api/v1/map"), &m)
	for _, f := range m.Moorings.Features {
		if id, _ := f.Properties["id"].(string); id == mooringID {
			return true
		}
	}
	return false
}

// client routes all requests to the test server. `town` is a municipality's slug ("" for the
// platform root); every request goes to ONE host, http://harbor.app/<town>, as in production.
// Each client has its own cookie jar, so two clients are two browsers.
func (e *mapEnv) client(t *testing.T, town string) *client {
	jar, _ := cookiejar.New(nil)
	addr := e.addr
	hc := &http.Client{
		Jar: jar,
		Transport: &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
		}},
	}
	base := "http://harbor.app"
	if town != "" {
		base += "/" + town
	}
	return &client{t: t, base: base, http: hc}
}

func decode(t *testing.T, r *http.Response, v any) {
	t.Helper()
	defer r.Body.Close()
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		t.Fatalf("decode: %v", err)
	}
}

func TestHarborMapE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	const apex = ""

	poly := map[string]any{"type": "Polygon", "coordinates": [][][]float64{{{-70.19, 42.04}, {-70.17, 42.04}, {-70.17, 42.06}, {-70.19, 42.06}, {-70.19, 42.04}}}}
	point := func(lng, lat float64) map[string]any {
		return map[string]any{"type": "Point", "coordinates": []float64{lng, lat}}
	}

	// --- admin defines geometry ---
	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	if r := putJSON(admin, "/api/v1/admin/harbor/settings", obj("defaultReservedRadiusM", 15, "ownershipVisibility", "occupancy_only", "defaultZoom", 14, "centerLng", -70.18, "centerLat", 42.05)); r.StatusCode != 204 {
		t.Fatalf("put settings: %d", r.StatusCode)
	}
	if r := admin.post("/api/v1/admin/harbors", obj("name", "Main Harbor", "geom", poly)); r.StatusCode != 200 {
		t.Fatalf("create harbor: %d", r.StatusCode)
	}
	// A mooring field is now the placement gate: enclose the "valid" coords (-70.178,42.046
	// and the mooring at -70.180,42.050) inside it.
	if r := admin.post("/api/v1/admin/mooring-fields", obj("name", "Field A", "geom", fieldPoly)); r.StatusCode != 200 {
		t.Fatalf("create mooring field: %d", r.StatusCode)
	}
	if r := admin.post("/api/v1/admin/moorings", obj("geom", point(-70.180, 42.050), "status", "assigned", "ownerUserId", e.ownerID.String(), "label", "A1")); r.StatusCode != 200 {
		t.Fatalf("create mooring: %d", r.StatusCode)
	}

	// --- admin GET /map sees owner identity ---
	var adminMap struct {
		Moorings struct {
			Features []struct {
				Properties map[string]any `json:"properties"`
			} `json:"features"`
		} `json:"moorings"`
		Harbors struct {
			Features []any `json:"features"`
		} `json:"harbors"`
	}
	decode(t, admin.get("/api/v1/map"), &adminMap)
	if len(adminMap.Harbors.Features) != 1 || len(adminMap.Moorings.Features) != 1 {
		t.Fatalf("admin map: harbors=%d moorings=%d", len(adminMap.Harbors.Features), len(adminMap.Moorings.Features))
	}
	if adminMap.Moorings.Features[0].Properties["ownerName"] != "Boss Admin" {
		t.Fatalf("admin should see ownerName, got %v", adminMap.Moorings.Features[0].Properties)
	}

	// --- anonymous GET /map: occupancy but no identity ---
	anon := e.client(t, ptown)
	var pubMap struct {
		Moorings struct {
			Features []struct {
				Properties map[string]any `json:"properties"`
			} `json:"features"`
		} `json:"moorings"`
	}
	decode(t, anon.get("/api/v1/map"), &pubMap)
	pp := pubMap.Moorings.Features[0].Properties
	if _, has := pp["ownerName"]; has {
		t.Fatalf("anon must not see ownerName, got %v", pp)
	}
	if pp["occupied"] != true {
		t.Fatalf("anon should see occupied, got %v", pp)
	}

	// --- validate preview ---
	var vIn, vOut struct {
		Valid   bool     `json:"valid"`
		Reasons []string `json:"reasons"`
	}
	anon.ensureCSRF()
	decode(t, anon.post("/api/v1/moorings/validate", obj("point", point(-70.178, 42.046))), &vIn)
	if !vIn.Valid {
		t.Fatalf("expected valid point, got %+v", vIn)
	}
	decode(t, anon.post("/api/v1/moorings/validate", obj("point", point(-70.300, 42.050))), &vOut)
	if vOut.Valid || !contains(vOut.Reasons, "outside_mooring_field") {
		t.Fatalf("expected outside_mooring_field, got %+v", vOut)
	}
	// open water INSIDE the harbor boundary but OUTSIDE every mooring field -> still invalid
	// (the field, not the harbor, is the placement gate).
	var vOpenWater struct {
		Valid   bool     `json:"valid"`
		Reasons []string `json:"reasons"`
	}
	decode(t, anon.post("/api/v1/moorings/validate", obj("point", point(-70.188, 42.050))), &vOpenWater)
	if vOpenWater.Valid || !contains(vOpenWater.Reasons, "outside_mooring_field") {
		t.Fatalf("expected outside_mooring_field for in-harbor open water, got %+v", vOpenWater)
	}

	// --- apex /map -> 404 (platform context) ---
	if r := e.client(t, apex).get("/api/v1/map"); r.StatusCode != 404 {
		t.Fatalf("apex /map should 404, got %d", r.StatusCode)
	}
}

// TestValidateMooringWithVesselE2E drives the /moorings/validate endpoint with a chosen
// vessel: the server resolves the holder-scoped vessel's LOA, sizes the swing circle, and
// returns radiusM. A request with no vesselId omits radiusM.
func TestValidateMooringWithVesselE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"

	point := func(lng, lat float64) map[string]any {
		return map[string]any{"type": "Point", "coordinates": []float64{lng, lat}}
	}
	poly := map[string]any{"type": "Polygon", "coordinates": [][][]float64{{{-70.19, 42.04}, {-70.17, 42.04}, {-70.17, 42.06}, {-70.19, 42.06}, {-70.19, 42.04}}}}

	// Admin defines a harbor + a mooring field gate enclosing the valid coord.
	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	if r := admin.post("/api/v1/admin/harbors", obj("name", "Main Harbor", "geom", poly)); r.StatusCode != 200 {
		t.Fatalf("create harbor: %d", r.StatusCode)
	}
	if r := admin.post("/api/v1/admin/mooring-fields", obj("name", "Field A", "geom", fieldPoly)); r.StatusCode != 200 {
		t.Fatalf("create mooring field: %d", r.StatusCode)
	}

	// A logged-in tenant user owning a 40-ft vessel.
	user := e.client(t, ptown)
	user.ensureCSRF()
	if r := user.post("/api/v1/auth/register", obj("email", "skipper@ptown.test", "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatalf("register: %d", r.StatusCode)
	}
	var types []struct {
		Id   string `json:"id"`
		Slug string `json:"slug"`
	}
	decode(t, user.get("/api/v1/vessel-types"), &types)
	var powerboatID string
	for _, vt := range types {
		if vt.Slug == "powerboat" {
			powerboatID = vt.Id
		}
	}
	if powerboatID == "" {
		t.Fatalf("powerboat type not found in %+v", types)
	}
	var v struct {
		Id string `json:"id"`
	}
	cr := user.post("/api/v1/vessels", obj(
		"vesselTypeId", powerboatID, "name", "Big Rig", "lengthFt", 40, "commercial", false,
		"fieldValues", obj("registration_number", "MA9999ZZ"),
	))
	if cr.StatusCode != 200 {
		t.Fatalf("create vessel expected 200, got %d", cr.StatusCode)
	}
	decode(t, cr, &v)
	if v.Id == "" {
		t.Fatalf("vessel id empty")
	}

	// --- validate WITH vesselId -> radiusM set (~ SwingRadiusM(40, 5)) ---
	var withVessel struct {
		Valid   bool     `json:"valid"`
		Reasons []string `json:"reasons"`
		RadiusM *float64 `json:"radiusM"`
	}
	decode(t, user.post("/api/v1/moorings/validate", obj("point", point(-70.178, 42.046), "vesselId", v.Id)), &withVessel)
	if !withVessel.Valid {
		t.Fatalf("expected valid placement, got %+v", withVessel)
	}
	if withVessel.RadiusM == nil {
		t.Fatalf("expected radiusM to be set when vesselId supplied, got nil")
	}
	want := spatial.SwingRadiusM(40, spatial.DefaultSwingAllowanceM)
	if d := *withVessel.RadiusM - want; d > 0.01 || d < -0.01 {
		t.Fatalf("radiusM: want ~%v, got %v", want, *withVessel.RadiusM)
	}

	// --- validate WITHOUT vesselId -> radiusM absent ---
	var noVessel struct {
		Valid   bool     `json:"valid"`
		Reasons []string `json:"reasons"`
		RadiusM *float64 `json:"radiusM"`
	}
	decode(t, user.post("/api/v1/moorings/validate", obj("point", point(-70.178, 42.046))), &noVessel)
	if !noVessel.Valid {
		t.Fatalf("expected valid placement, got %+v", noVessel)
	}
	if noVessel.RadiusM != nil {
		t.Fatalf("expected radiusM absent without vesselId, got %v", *noVessel.RadiusM)
	}
}

// fieldPoly is the mooring-field gate used across the spatial e2e tests: a sub-rectangle
// inside the standard harbor poly that encloses the canonical "valid" coords
// (-70.178,42.046, the seeded mooring at -70.180,42.050, and the claim-existing target at
// -70.182,42.050) but EXCLUDES open-water coords used for the invalid-placement cases
// (e.g. -70.30,42.05 and -70.18,42.060).
var fieldPoly = map[string]any{"type": "Polygon", "coordinates": [][][]float64{{{-70.186, 42.044}, {-70.174, 42.044}, {-70.174, 42.056}, {-70.186, 42.056}, {-70.186, 42.044}}}}

// reqProfile is a complete applicant profile (full_name + mailing_address) satisfying the
// default seeded REQUIRED profile fields, so an apply passes the Phase-2 tenant-wide required-
// profile gate. Apply tests attach it via obj("profile", reqProfile()). A fresh map per call
// (callers may mutate / the value is shared otherwise).
func reqProfile() map[string]any {
	return obj(
		"full_name", "Test Applicant",
		"mailing_address", obj("street", "1 Main St", "city", "Provincetown", "state", "MA", "zip", "02657"),
	)
}

// completeProfile fills a logged-in client's applicant profile with the required defaults so
// their applies pass the Phase-2 tenant-wide required-profile gate (the analog of attaching
// reqProfile() to an anonymous apply). Used by tests where a registered user applies.
func completeProfile(t *testing.T, c *client) {
	t.Helper()
	if r := c.put("/api/v1/me/profile", obj("values", reqProfile())); r.StatusCode != 200 {
		t.Fatalf("complete profile: %d", r.StatusCode)
	}
}

func contains(xs []string, s string) bool {
	return slices.Contains(xs, s)
}

// putJSON issues a PUT with CSRF (the client helper only has GET/POST).
func putJSON(c *client, path string, body any) *http.Response {
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPut, c.base+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	if c.csrf != "" {
		req.Header.Set("X-CSRF-Token", c.csrf)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatalf("PUT %s: %v", path, err)
	}
	return resp
}

func TestWaterfrontStructuresE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"

	deckPoly := map[string]any{
		"type":        "Polygon",
		"coordinates": [][][]float64{{{-70.184, 42.049}, {-70.183, 42.049}, {-70.183, 42.050}, {-70.184, 42.050}, {-70.184, 42.049}}},
	}
	buildingPoly := map[string]any{
		"type":        "MultiPolygon",
		"coordinates": [][][][]float64{{{{-70.1838, 42.0492}, {-70.1834, 42.0492}, {-70.1834, 42.0496}, {-70.1838, 42.0496}, {-70.1838, 42.0492}}}},
	}

	// Unauthenticated and non-admin callers are rejected on /admin/structures.
	anon := e.anon(t, ptown)
	if r := anon.get("/api/v1/admin/structures"); r.StatusCode != 401 {
		t.Fatalf("anon GET /admin/structures = %d, want 401", r.StatusCode)
	}
	if r := anon.post("/api/v1/admin/structures", obj("name", "Deck", "kind", "pier_deck", "geom", deckPoly, "topElevationM", 2.0)); r.StatusCode != 401 {
		t.Fatalf("anon POST /admin/structures = %d, want 401", r.StatusCode)
	}

	member := e.client(t, ptown)
	member.ensureCSRF()
	if r := member.post("/api/v1/auth/register", obj("email", "boater@ptown.test", "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatalf("register member: %d", r.StatusCode)
	}
	if r := member.get("/api/v1/admin/structures"); r.StatusCode != 403 {
		t.Fatalf("member GET /admin/structures = %d, want 403", r.StatusCode)
	}

	// Admin signs in.
	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	// Validation errors return 400 ErrorResponse with field names.
	checkBad := func(label string, body any, wantField string) {
		t.Helper()
		resp := admin.post("/api/v1/admin/structures", body)
		if resp.StatusCode != 400 {
			t.Fatalf("%s: status = %d, want 400", label, resp.StatusCode)
		}
		var er struct {
			Message string  `json:"message"`
			Field   *string `json:"field"`
		}
		decode(t, resp, &er)
		if er.Message == "" || er.Field == nil || *er.Field != wantField {
			t.Fatalf("%s: got %+v, want field %q", label, er, wantField)
		}
	}
	checkBad("blank name", obj("name", "  ", "kind", "pier_deck", "geom", deckPoly, "topElevationM", 2.0), "name")
	checkBad("bad kind", obj("name", "Deck", "kind", "bridge", "geom", deckPoly, "topElevationM", 2.0), "kind")
	checkBad("base out of range", obj("name", "Deck", "kind", "pier_deck", "geom", deckPoly, "baseElevationM", -60.0, "topElevationM", 2.0), "baseElevationM")
	checkBad("top out of range", obj("name", "Deck", "kind", "pier_deck", "geom", deckPoly, "baseElevationM", 1.0, "topElevationM", 250.0), "topElevationM")
	checkBad("top <= base", obj("name", "Deck", "kind", "pier_deck", "geom", deckPoly, "baseElevationM", 2.0, "topElevationM", 2.0), "topElevationM")
	checkBad("bad color", obj("name", "Deck", "kind", "pier_deck", "geom", deckPoly, "topElevationM", 2.0, "color", "blue"), "color")
	checkBad("point geom", obj("name", "Deck", "kind", "pier_deck", "geom", obj("type", "Point", "coordinates", []float64{-70.18, 42.05}), "topElevationM", 2.0), "geom")
	checkBad("self-intersecting geom", obj("name", "Deck", "kind", "pier_deck", "geom", obj("type", "Polygon", "coordinates", [][][]float64{{{-70.18, 42.05}, {-70.17, 42.06}, {-70.17, 42.05}, {-70.18, 42.06}, {-70.18, 42.05}}}), "topElevationM", 2.0), "geom")
	checkBad("out of bounds geom", obj("name", "Deck", "kind", "pier_deck", "geom", obj("type", "Polygon", "coordinates", [][][]float64{{{-190, 42}, {-189, 42}, {-189, 43}, {-190, 43}, {-190, 42}}}), "topElevationM", 2.0), "geom")
	checkBad("unknown crs", obj("name", "Deck", "kind", "pier_deck", "geom", obj("type", "Polygon", "crs", obj("type", "name", "properties", obj("name", "EPSG:999999")), "coordinates", deckPoly["coordinates"]), "topElevationM", 2.0), "geom")
	checkBad("malformed polygon coords", obj("name", "Deck", "kind", "pier_deck", "geom", obj("type", "Polygon", "coordinates", []any{"bad"}), "topElevationM", 2.0), "geom")

	// Create pier deck and building on top of it.
	var deck struct {
		Id             string  `json:"id"`
		Name           string  `json:"name"`
		StructureGroup string  `json:"structureGroup"`
		Kind           string  `json:"kind"`
		BaseElevationM float64 `json:"baseElevationM"`
		TopElevationM  float64 `json:"topElevationM"`
		Color          string  `json:"color"`
	}
	cr1 := admin.post("/api/v1/admin/structures", obj(
		"name", "Main Deck", "structureGroup", "MacMillan Pier", "kind", "pier_deck",
		"geom", deckPoly, "baseElevationM", 1.5, "topElevationM", 3.0, "color", "#64748b",
	))
	if cr1.StatusCode != 200 {
		t.Fatalf("create deck: %d", cr1.StatusCode)
	}
	decode(t, cr1, &deck)
	if deck.Id == "" || deck.StructureGroup != "MacMillan Pier" || deck.Color != "#64748b" {
		t.Fatalf("unexpected deck: %+v", deck)
	}

	var shed struct {
		Id string `json:"id"`
	}
	cr2 := admin.post("/api/v1/admin/structures", obj(
		"name", "Harbormaster Shack", "structureGroup", "MacMillan Pier", "kind", "building",
		"geom", buildingPoly, "baseElevationM", 3.0, "topElevationM", 7.5,
	))
	if cr2.StatusCode != 200 {
		t.Fatalf("create building: %d", cr2.StatusCode)
	}
	decode(t, cr2, &shed)

	// List returns both structures.
	var listed []struct {
		Id   string `json:"id"`
		Name string `json:"name"`
	}
	decode(t, admin.get("/api/v1/admin/structures"), &listed)
	if len(listed) != 2 {
		t.Fatalf("listed %d structures, want 2", len(listed))
	}

	// Update structure (including CRS84 normalization) + 400 validation + 404 on unknown id.
	if r := admin.put("/api/v1/admin/structures/"+deck.Id, obj(
		"name", "Main Pier Deck", "kind", "pier_deck",
		"geom", deckPoly, "baseElevationM", 3.0, "topElevationM", 2.0,
	)); r.StatusCode != 400 {
		t.Fatalf("invalid update structure = %d, want 400", r.StatusCode)
	} else {
		var er struct {
			Field *string `json:"field"`
		}
		decode(t, r, &er)
		if er.Field == nil || *er.Field != "topElevationM" {
			t.Fatalf("invalid update field = %v, want topElevationM", er.Field)
		}
	}
	var updated struct {
		Name          string  `json:"name"`
		TopElevationM float64 `json:"topElevationM"`
	}
	deckWithCRS84 := obj(
		"type", "Polygon",
		"crs", obj("type", "name", "properties", obj("name", "urn:ogc:def:crs:OGC:1.3:CRS84")),
		"coordinates", deckPoly["coordinates"],
	)
	ur := admin.put("/api/v1/admin/structures/"+deck.Id, obj(
		"name", "Main Pier Deck", "structureGroup", "MacMillan Pier", "kind", "pier_deck",
		"geom", deckWithCRS84, "baseElevationM", 1.5, "topElevationM", 3.5, "color", "#475569",
	))
	if ur.StatusCode != 200 {
		t.Fatalf("update structure: %d", ur.StatusCode)
	}
	decode(t, ur, &updated)
	if updated.Name != "Main Pier Deck" || updated.TopElevationM != 3.5 {
		t.Fatalf("unexpected updated: %+v", updated)
	}
	if r := admin.put("/api/v1/admin/structures/"+uuid.NewString(), obj(
		"name", "Ghost", "kind", "other", "geom", deckPoly, "topElevationM", 1.0,
	)); r.StatusCode != 404 {
		t.Fatalf("update missing structure = %d, want 404", r.StatusCode)
	}

	// Public GET /api/v1/map returns structures FeatureCollection with expected properties.
	var pubMap struct {
		Structures struct {
			Type     string `json:"type"`
			Features []struct {
				Geometry   map[string]any `json:"geometry"`
				Properties map[string]any `json:"properties"`
			} `json:"features"`
		} `json:"structures"`
	}
	decode(t, anon.get("/api/v1/map"), &pubMap)
	if pubMap.Structures.Type != "FeatureCollection" || len(pubMap.Structures.Features) != 2 {
		t.Fatalf("public map structures = %+v, want 2 features", pubMap.Structures)
	}
	var foundDeck bool
	for _, f := range pubMap.Structures.Features {
		if f.Properties["id"] == deck.Id {
			foundDeck = true
			if f.Properties["name"] != "Main Pier Deck" ||
				f.Properties["structureGroup"] != "MacMillan Pier" ||
				f.Properties["kind"] != "pier_deck" ||
				f.Properties["baseElevationM"] != 1.5 ||
				f.Properties["topElevationM"] != 3.5 ||
				f.Properties["color"] != "#475569" {
				t.Fatalf("unexpected deck feature properties: %+v", f.Properties)
			}
		}
	}
	if !foundDeck {
		t.Fatalf("updated deck not found in /api/v1/map")
	}

	// Delete one structure + 404 on missing id.
	if r := admin.del("/api/v1/admin/structures/" + shed.Id); r.StatusCode != 204 {
		t.Fatalf("delete structure: %d", r.StatusCode)
	}
	if r := admin.del("/api/v1/admin/structures/" + shed.Id); r.StatusCode != 404 {
		t.Fatalf("delete missing structure: %d, want 404", r.StatusCode)
	}
	decode(t, anon.get("/api/v1/map"), &pubMap)
	if len(pubMap.Structures.Features) != 1 {
		t.Fatalf("after delete, /api/v1/map structures = %d, want 1", len(pubMap.Structures.Features))
	}

	// Audit log and activity feed recorded all mutations inside the tenant tx.
	ctx := context.Background()
	var auditCount, feedCount int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM admin_audit_log WHERE tenant_id = $1 AND action LIKE 'waterfront_structure.%'`, e.tenantID).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount != 4 {
		t.Fatalf("auditCount = %d, want 4 (2 create, 1 update, 1 delete)", auditCount)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE tenant_id = $1 AND kind = 'setup.harbor'`, e.tenantID).Scan(&feedCount); err != nil {
		t.Fatal(err)
	}
	if feedCount != 4 {
		t.Fatalf("feedCount = %d, want 4", feedCount)
	}
}

func TestHarborPublicDetailsAndWaitlistCountE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	// Over-limit public detail fields return 400 with the matching field name.
	for _, tc := range []struct {
		field string
		key   string
		val   string
	}{
		{"description", "description", strings.Repeat("a", 401)},
		{"season", "season", strings.Repeat("b", 121)},
		{"vhfChannel", "vhfChannel", strings.Repeat("c", 41)},
	} {
		r := putJSON(admin, "/api/v1/admin/harbor/settings", obj(
			"defaultReservedRadiusM", 15,
			"ownershipVisibility", "occupancy_only",
			"defaultZoom", 14,
			tc.key, tc.val,
		))
		if r.StatusCode != 400 {
			t.Fatalf("%s > max: got status %d, want 400", tc.field, r.StatusCode)
		}
		var errBody struct {
			Field string `json:"field"`
		}
		decode(t, r, &errBody)
		if errBody.Field != tc.field {
			t.Fatalf("%s > max: got field %q, want %q", tc.field, errBody.Field, tc.field)
		}
	}

	// Save valid public harbor details.
	if r := putJSON(admin, "/api/v1/admin/harbor/settings", obj(
		"defaultReservedRadiusM", 15,
		"ownershipVisibility", "occupancy_only",
		"defaultZoom", 14,
		"description", "  Town moorings behind the breakwater.  ",
		"season", "  Apr 15 – Nov 15  ",
		"vhfChannel", "  12  ",
	)); r.StatusCode != 204 {
		t.Fatalf("put public settings: %d", r.StatusCode)
	}

	// Omitting public detail fields preserves the stored values.
	if r := putJSON(admin, "/api/v1/admin/harbor/settings", obj(
		"defaultReservedRadiusM", 18,
		"ownershipVisibility", "occupancy_only",
		"defaultZoom", 14,
	)); r.StatusCode != 204 {
		t.Fatalf("put settings omitting public details: %d", r.StatusCode)
	}

	// Submit one waitlisted application so GET /map returns a live waitlistCount.
	var pt struct {
		ID     string `json:"id"`
		Fields []struct {
			ID string `json:"id"`
		} `json:"fields"`
	}
	decode(t, admin.post("/api/v1/admin/permit-types", obj(
		"name", "Waitlist permit",
		"priceCents", 5000,
		"glCodeId", glCodeID(t, admin, "4000-MOORING"),
		"active", true,
		"billingPeriod", "seasonal",
		"spatialMode", "none",
		"waitlistMode", "always",
		"capacityMode", "unlimited",
		"fields", []any{obj("label", "Notes", "type", "text", "requirement", "required_to_submit")},
	)), &pt)
	user := e.client(t, ptown)
	user.ensureCSRF()
	if r := user.post("/api/v1/auth/register", obj("email", "waitlister@x.test", "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("register waitlister: %d", r.StatusCode)
	}
	completeProfile(t, user)
	var appRes struct {
		ID string `json:"id"`
	}
	decode(t, user.post("/api/v1/applications", obj(
		"permitTypeId", pt.ID,
		"fieldValues", obj(pt.Fields[0].ID, "waiting"),
	)), &appRes)
	var appStatus string
	if err := e.superPool.QueryRow(context.Background(), `SELECT status FROM permit_applications WHERE id = $1`, appRes.ID).Scan(&appStatus); err != nil {
		t.Fatalf("query persisted application status: %v", err)
	}
	if appStatus != "waitlisted" {
		t.Fatalf("application status = %q, want waitlisted", appStatus)
	}

	anon := e.client(t, ptown)
	var pubMap struct {
		WaitlistCount int `json:"waitlistCount"`
		Settings      struct {
			Description string `json:"description"`
			Season      string `json:"season"`
			VhfChannel  string `json:"vhfChannel"`
		} `json:"settings"`
	}
	decode(t, anon.get("/api/v1/map"), &pubMap)
	if pubMap.Settings.Description != "Town moorings behind the breakwater." ||
		pubMap.Settings.Season != "Apr 15 – Nov 15" ||
		pubMap.Settings.VhfChannel != "12" {
		t.Fatalf("unexpected public details in /map: %+v", pubMap.Settings)
	}
	if pubMap.WaitlistCount != 1 {
		t.Fatalf("waitlistCount = %d, want 1", pubMap.WaitlistCount)
	}
}

func TestMooringStateAndFieldsE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"

	point := func(lng, lat float64) map[string]any {
		return map[string]any{"type": "Point", "coordinates": []float64{lng, lat}}
	}

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	checkBad := func(label string, r *http.Response, wantField string) {
		t.Helper()
		if r.StatusCode != 400 {
			t.Fatalf("%s: status = %d, want 400", label, r.StatusCode)
		}
		var er struct {
			Message string  `json:"message"`
			Field   *string `json:"field"`
		}
		decode(t, r, &er)
		if er.Message == "" || er.Field == nil || *er.Field != wantField {
			t.Fatalf("%s: got %+v, want field %q", label, er, wantField)
		}
	}

	// Create validation errors return 400 ErrorResponse with field name.
	checkBad("invalid physicalState", admin.post("/api/v1/admin/moorings", obj(
		"geom", point(-70.18, 42.05), "status", "available", "physicalState", "broken",
	)), "physicalState")
	checkBad("negative ratedCapacityFt", admin.post("/api/v1/admin/moorings", obj(
		"geom", point(-70.18, 42.05), "status", "available", "ratedCapacityFt", -10,
	)), "ratedCapacityFt")
	checkBad("invalid fieldValues", admin.post("/api/v1/admin/moorings", obj(
		"geom", point(-70.18, 42.05), "status", "available", "fieldValues", obj("   ", "sand"),
	)), "fieldValues")

	// Create a mooring with omitted physicalState -> defaults to 'unknown'.
	var mDefault struct {
		Id            string         `json:"id"`
		PhysicalState string         `json:"physicalState"`
		FieldValues   map[string]any `json:"fieldValues"`
	}
	rDef := admin.post("/api/v1/admin/moorings", obj(
		"geom", point(-70.181, 42.051), "status", "available", "label", "DEF-1",
	))
	if rDef.StatusCode != 200 {
		t.Fatalf("create default mooring: %d", rDef.StatusCode)
	}
	decode(t, rDef, &mDefault)
	if mDefault.PhysicalState != "unknown" {
		t.Fatalf("default physicalState = %q, want unknown", mDefault.PhysicalState)
	}

	// Create a mooring with explicit physicalState, fixed columns, and custom fieldValues.
	var mFull struct {
		Id              string         `json:"id"`
		Status          string         `json:"status"`
		PhysicalState   string         `json:"physicalState"`
		UseClass        *string        `json:"useClass"`
		Season          *string        `json:"season"`
		RatedCapacityFt *float64       `json:"ratedCapacityFt"`
		TransientUse    *bool          `json:"transientUse"`
		FieldValues     map[string]any `json:"fieldValues"`
	}
	rFull := admin.post("/api/v1/admin/moorings", obj(
		"geom", point(-70.182, 42.052),
		"status", "available",
		"physicalState", "set_in_service",
		"label", "FULL-1",
		"useClass", "commercial",
		"season", "2026",
		"ratedCapacityFt", 42.5,
		"transientUse", true,
		"fieldValues", obj("bottom", "sand", "chain_size_in", 0.75),
	))
	if rFull.StatusCode != 200 {
		t.Fatalf("create full mooring: %d", rFull.StatusCode)
	}
	decode(t, rFull, &mFull)
	if mFull.PhysicalState != "set_in_service" ||
		mFull.UseClass == nil || *mFull.UseClass != "commercial" ||
		mFull.Season == nil || *mFull.Season != "2026" ||
		mFull.RatedCapacityFt == nil || *mFull.RatedCapacityFt != 42.5 ||
		mFull.TransientUse == nil || !*mFull.TransientUse ||
		mFull.FieldValues["bottom"] != "sand" {
		t.Fatalf("unexpected created mooring: %+v", mFull)
	}

	// Update validation errors return 400 ErrorResponse with field name.
	checkBad("update invalid physicalState", putJSON(admin, "/api/v1/admin/moorings/"+mFull.Id, obj(
		"physicalState", "sunk",
	)), "physicalState")
	checkBad("update negative ratedCapacityFt", putJSON(admin, "/api/v1/admin/moorings/"+mFull.Id, obj(
		"ratedCapacityFt", -1,
	)), "ratedCapacityFt")
	checkBad("update invalid fieldValues", putJSON(admin, "/api/v1/admin/moorings/"+mFull.Id, obj(
		"fieldValues", obj("", "mud"),
	)), "fieldValues")

	// Partial update changes physicalState and ratedCapacityFt while preserving omitted fields.
	if r := putJSON(admin, "/api/v1/admin/moorings/"+mFull.Id, obj(
		"physicalState", "damaged",
		"ratedCapacityFt", 38.25,
	)); r.StatusCode != 204 {
		t.Fatalf("update mooring: %d", r.StatusCode)
	}

	// Verify via GET /admin/moorings.
	var list []struct {
		Id              string         `json:"id"`
		PhysicalState   string         `json:"physicalState"`
		UseClass        *string        `json:"useClass"`
		Season          *string        `json:"season"`
		RatedCapacityFt *float64       `json:"ratedCapacityFt"`
		TransientUse    *bool          `json:"transientUse"`
		FieldValues     map[string]any `json:"fieldValues"`
	}
	decode(t, admin.get("/api/v1/admin/moorings"), &list)
	var found bool
	for _, item := range list {
		if item.Id == mFull.Id {
			found = true
			if item.PhysicalState != "damaged" ||
				item.RatedCapacityFt == nil || *item.RatedCapacityFt != 38.25 ||
				item.UseClass == nil || *item.UseClass != "commercial" ||
				item.FieldValues["bottom"] != "sand" {
				t.Fatalf("unexpected listed mooring after partial update: %+v", item)
			}
		}
	}
	if !found {
		t.Fatalf("updated mooring %s missing from list", mFull.Id)
	}

	// Create expired, removed, and derelict moorings and verify visitor /map keeps all of them visible.
	for _, tc := range []struct {
		label         string
		status        string
		physicalState string
	}{
		{"EXP-1", "expired", "unknown"},
		{"REM-1", "removed", "removed"},
		{"DER-1", "derelict", "derelict"},
	} {
		resp := admin.post("/api/v1/admin/moorings", obj(
			"geom", point(-70.183, 42.053),
			"status", tc.status,
			"physicalState", tc.physicalState,
			"label", tc.label,
		))
		if resp.StatusCode != 200 {
			t.Fatalf("create %s mooring: %d", tc.status, resp.StatusCode)
		}
		var created struct {
			Id string `json:"id"`
		}
		decode(t, resp, &created)
		if !e.publicMapHasMooring(t, ptown, created.Id) {
			t.Fatalf("visitor /map should keep %s mooring %s visible", tc.status, created.Id)
		}
	}
}

func TestGetMooringE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	const other = "wellfleet"

	point := func(lng, lat float64) map[string]any {
		return map[string]any{"type": "Point", "coordinates": []float64{lng, lat}}
	}

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	var created struct {
		Id              string         `json:"id"`
		ReservedRadiusM *float64       `json:"reservedRadiusM"`
		Status          string         `json:"status"`
		PhysicalState   string         `json:"physicalState"`
		OwnerUserId     *string        `json:"ownerUserId"`
		Label           string         `json:"label"`
		UseClass        *string        `json:"useClass"`
		Season          *string        `json:"season"`
		RatedCapacityFt *float64       `json:"ratedCapacityFt"`
		TransientUse    *bool          `json:"transientUse"`
		FieldValues     map[string]any `json:"fieldValues"`
	}
	cr := admin.post("/api/v1/admin/moorings", obj(
		"geom", point(-70.184, 42.054),
		"reservedRadiusM", 20.5,
		"status", "assigned",
		"physicalState", "set_in_service",
		"ownerUserId", e.ownerID.String(),
		"label", "SINGLE-1",
		"useClass", "commercial",
		"season", "2026",
		"ratedCapacityFt", 44.0,
		"transientUse", false,
		"fieldValues", obj("bottom", "mud"),
	))
	if cr.StatusCode != 200 {
		t.Fatalf("create mooring: %d", cr.StatusCode)
	}
	decode(t, cr, &created)

	// Unauthenticated request returns 401.
	anon := e.client(t, ptown)
	if r := anon.get("/api/v1/admin/moorings/" + created.Id); r.StatusCode != 401 {
		t.Fatalf("unauthenticated GET /admin/moorings/{id} = %d, want 401", r.StatusCode)
	}

	// Non-admin member request returns 403.
	member := e.client(t, ptown)
	member.ensureCSRF()
	if r := member.post("/api/v1/auth/register", obj("email", "resident-m1@ptown.test", "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatalf("register member: %d", r.StatusCode)
	}
	if r := member.get("/api/v1/admin/moorings/" + created.Id); r.StatusCode != 403 {
		t.Fatalf("non-admin GET /admin/moorings/{id} = %d, want 403", r.StatusCode)
	}

	// Admin reads the single mooring record and matches the created fields.
	var got struct {
		Id              string         `json:"id"`
		Geom            map[string]any `json:"geom"`
		ReservedRadiusM *float64       `json:"reservedRadiusM"`
		Status          string         `json:"status"`
		PhysicalState   string         `json:"physicalState"`
		OwnerUserId     *string        `json:"ownerUserId"`
		Label           string         `json:"label"`
		UseClass        *string        `json:"useClass"`
		Season          *string        `json:"season"`
		RatedCapacityFt *float64       `json:"ratedCapacityFt"`
		TransientUse    *bool          `json:"transientUse"`
		FieldValues     map[string]any `json:"fieldValues"`
	}
	rGet := admin.get("/api/v1/admin/moorings/" + created.Id)
	if rGet.StatusCode != 200 {
		t.Fatalf("admin GET /admin/moorings/{id} = %d, want 200", rGet.StatusCode)
	}
	decode(t, rGet, &got)
	if got.Id != created.Id ||
		got.Status != "assigned" ||
		got.PhysicalState != "set_in_service" ||
		got.Label != "SINGLE-1" ||
		got.OwnerUserId == nil || *got.OwnerUserId != e.ownerID.String() ||
		got.ReservedRadiusM == nil || *got.ReservedRadiusM != 20.5 ||
		got.UseClass == nil || *got.UseClass != "commercial" ||
		got.Season == nil || *got.Season != "2026" ||
		got.RatedCapacityFt == nil || *got.RatedCapacityFt != 44.0 ||
		got.TransientUse == nil || *got.TransientUse ||
		got.FieldValues["bottom"] != "mud" {
		t.Fatalf("unexpected GET /admin/moorings/{id} payload: %+v", got)
	}

	// Invalid UUID and nil UUID return 400 ErrorResponse.
	if r := admin.get("/api/v1/admin/moorings/not-a-uuid"); r.StatusCode != 400 {
		t.Fatalf("invalid UUID GET /admin/moorings/{id} = %d, want 400", r.StatusCode)
	}
	rNil := admin.get("/api/v1/admin/moorings/" + uuid.Nil.String())
	if rNil.StatusCode != 400 {
		t.Fatalf("nil UUID GET /admin/moorings/{id} = %d, want 400", rNil.StatusCode)
	} else {
		var er struct {
			Message string  `json:"message"`
			Field   *string `json:"field"`
		}
		decode(t, rNil, &er)
		if er.Message == "" || er.Field == nil || *er.Field != "id" {
			t.Fatalf("nil UUID error body = %+v, want field id", er)
		}
	}

	// Missing UUID returns 404 ErrorResponse.
	rMissing := admin.get("/api/v1/admin/moorings/" + uuid.NewString())
	if rMissing.StatusCode != 404 {
		t.Fatalf("missing ID GET /admin/moorings/{id} = %d, want 404", rMissing.StatusCode)
	} else {
		var er struct {
			Message string `json:"message"`
		}
		decode(t, rMissing, &er)
		if er.Message == "" {
			t.Fatalf("expected non-empty 404 ErrorResponse message")
		}
	}

	// Admin in another town gets 404 for ptown's mooring ID.
	ctx := context.Background()
	var otherTID string
	if err := e.superPool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ($1,'Wellfleet') RETURNING id::text`, other).Scan(&otherTID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `INSERT INTO users (tenant_id,identity_id,email,role,status)
		SELECT $1, identity_id, email, 'admin', 'active' FROM users WHERE id=$2`, otherTID, e.ownerID); err != nil {
		t.Fatal(err)
	}
	otherAdmin := e.client(t, other)
	otherAdmin.ensureCSRF()
	if r := otherAdmin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("other town admin login: %d", r.StatusCode)
	}
	if r := otherAdmin.get("/api/v1/admin/moorings/" + created.Id); r.StatusCode != 404 {
		t.Fatalf("cross-tenant GET /admin/moorings/{id} = %d, want 404", r.StatusCode)
	}

	// Minimal mooring with nullable columns null still reads cleanly.
	var minimal struct {
		Id              string         `json:"id"`
		Status          string         `json:"status"`
		PhysicalState   string         `json:"physicalState"`
		OwnerUserId     *string        `json:"ownerUserId"`
		ReservedRadiusM *float64       `json:"reservedRadiusM"`
		UseClass        *string        `json:"useClass"`
		Season          *string        `json:"season"`
		RatedCapacityFt *float64       `json:"ratedCapacityFt"`
		TransientUse    *bool          `json:"transientUse"`
		FieldValues     map[string]any `json:"fieldValues"`
	}
	rMinCreate := admin.post("/api/v1/admin/moorings", obj(
		"geom", point(-70.185, 42.055),
		"status", "available",
	))
	if rMinCreate.StatusCode != 200 {
		t.Fatalf("create minimal mooring: %d", rMinCreate.StatusCode)
	}
	decode(t, rMinCreate, &minimal)
	rMinGet := admin.get("/api/v1/admin/moorings/" + minimal.Id)
	if rMinGet.StatusCode != 200 {
		t.Fatalf("GET minimal mooring = %d, want 200", rMinGet.StatusCode)
	}
	decode(t, rMinGet, &minimal)
	if minimal.OwnerUserId != nil || minimal.ReservedRadiusM != nil || minimal.UseClass != nil ||
		minimal.Season != nil || minimal.RatedCapacityFt != nil || minimal.TransientUse != nil ||
		minimal.FieldValues == nil || len(minimal.FieldValues) != 0 {
		t.Fatalf("unexpected minimal mooring payload: %+v", minimal)
	}

	// Direct call without a tenant in context fails with an error.
	if _, err := (&api.Server{}).GetMooring(ctx, api.GetMooringRequestObject{Id: uuid.New()}); err == nil {
		t.Fatal("expected error when tenant is missing from context")
	}
}

func TestGetMapPermitAreasE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	const other = "truro"

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	glID := glCodeID(t, admin, "4000-MOORING")

	areaPoly := map[string]any{
		"type":        "Polygon",
		"coordinates": [][][]float64{{{-70.185, 42.045}, {-70.183, 42.045}, {-70.183, 42.047}, {-70.185, 42.047}, {-70.185, 42.045}}},
	}
	areaPt := map[string]any{
		"type":        "Point",
		"coordinates": []float64{-70.182, 42.046},
	}

	var winter struct {
		ID string `json:"id"`
	}
	rWinter := admin.post("/api/v1/admin/permit-types", obj(
		"name", "Winter storage", "priceCents", 12000, "glCodeId", glID,
		"active", true, "billingPeriod", "seasonal", "spatialMode", "area", "areaGeom", areaPoly,
	))
	if rWinter.StatusCode != 200 {
		t.Fatalf("create winter storage: %d", rWinter.StatusCode)
	}
	decode(t, rWinter, &winter)

	var beach struct {
		ID string `json:"id"`
	}
	rBeach := admin.post("/api/v1/admin/permit-types", obj(
		"name", "Beach access", "priceCents", 2500, "glCodeId", glID,
		"active", true, "billingPeriod", "annual", "spatialMode", "area", "areaGeom", areaPt,
	))
	if rBeach.StatusCode != 200 {
		t.Fatalf("create beach access: %d", rBeach.StatusCode)
	}
	decode(t, rBeach, &beach)

	// Inactive area-mode and non-area permit types must not appear in GET /map permitAreas.
	if r := admin.post("/api/v1/admin/permit-types", obj(
		"name", "Closed area", "priceCents", 2500, "glCodeId", glID,
		"active", false, "billingPeriod", "annual", "spatialMode", "area", "areaGeom", areaPt,
	)); r.StatusCode != 200 {
		t.Fatalf("create inactive area: %d", r.StatusCode)
	}
	if r := admin.post("/api/v1/admin/permit-types", obj(
		"name", "Ramp pass", "priceCents", 2500, "glCodeId", glID,
		"active", true, "billingPeriod", "annual", "spatialMode", "none",
	)); r.StatusCode != 200 {
		t.Fatalf("create none mode: %d", r.StatusCode)
	}

	anon := e.client(t, ptown)
	var pubMap struct {
		PermitAreas []struct {
			ID       string         `json:"id"`
			Name     string         `json:"name"`
			Slug     string         `json:"slug"`
			AreaGeom map[string]any `json:"areaGeom"`
		} `json:"permitAreas"`
	}
	decode(t, anon.get("/api/v1/map"), &pubMap)
	if len(pubMap.PermitAreas) != 2 {
		t.Fatalf("public GET /map permitAreas = %d, want 2: %+v", len(pubMap.PermitAreas), pubMap.PermitAreas)
	}
	if pubMap.PermitAreas[0].ID != beach.ID || pubMap.PermitAreas[0].Name != "Beach access" || pubMap.PermitAreas[0].Slug != "beach-access" || pubMap.PermitAreas[0].AreaGeom["type"] != "Point" {
		t.Fatalf("PermitAreas[0] = %+v", pubMap.PermitAreas[0])
	}
	if pubMap.PermitAreas[1].ID != winter.ID || pubMap.PermitAreas[1].Name != "Winter storage" || pubMap.PermitAreas[1].Slug != "winter-storage" || pubMap.PermitAreas[1].AreaGeom["type"] != "Polygon" {
		t.Fatalf("PermitAreas[1] = %+v", pubMap.PermitAreas[1])
	}

	// Another municipality sees none of ptown's permit areas.
	ctx := context.Background()
	if _, err := e.superPool.Exec(ctx, `INSERT INTO tenants (slug,name) VALUES ($1,'Truro')`, other); err != nil {
		t.Fatal(err)
	}
	var otherMap struct {
		PermitAreas []any `json:"permitAreas"`
	}
	decode(t, e.client(t, other).get("/api/v1/map"), &otherMap)
	if len(otherMap.PermitAreas) != 0 {
		t.Fatalf("other tenant permitAreas = %d, want 0", len(otherMap.PermitAreas))
	}

	// Deactivating an area-mode permit type removes it from GET /map.
	if r := putJSON(admin, "/api/v1/admin/permit-types/"+winter.ID, obj(
		"name", "Winter storage", "priceCents", 12000, "glCodeId", glID,
		"active", false, "billingPeriod", "seasonal", "spatialMode", "area", "areaGeom", areaPoly,
	)); r.StatusCode != 200 {
		t.Fatalf("deactivate winter storage: %d", r.StatusCode)
	}
	decode(t, anon.get("/api/v1/map"), &pubMap)
	if len(pubMap.PermitAreas) != 1 || pubMap.PermitAreas[0].ID != beach.ID {
		t.Fatalf("after deactivation permitAreas = %+v, want only beach-access", pubMap.PermitAreas)
	}
}

func TestMooringFieldDefinitionsAndClearFlagsE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	const other = "orleans"

	point := func(lng, lat float64) map[string]any {
		return map[string]any{"type": "Point", "coordinates": []float64{lng, lat}}
	}

	// Unauthenticated visitor receives 401 on field-definition routes.
	anon := e.anon(t, ptown)
	if r := anon.get("/api/v1/admin/mooring-field-definitions"); r.StatusCode != 401 {
		t.Fatalf("anon GET /admin/mooring-field-definitions = %d, want 401", r.StatusCode)
	}
	if r := anon.post("/api/v1/admin/mooring-field-definitions", obj("label", "Bottom", "fieldType", "text")); r.StatusCode != 401 {
		t.Fatalf("anon POST /admin/mooring-field-definitions = %d, want 401", r.StatusCode)
	}
	if r := putJSON(anon, "/api/v1/admin/mooring-field-definitions/"+uuid.NewString(), obj("label", "Bottom")); r.StatusCode != 401 {
		t.Fatalf("anon PUT /admin/mooring-field-definitions/{id} = %d, want 401", r.StatusCode)
	}

	// Signed-in customer receives 403 on field-definition and mooring update routes.
	member := e.client(t, ptown)
	member.ensureCSRF()
	if r := member.post("/api/v1/auth/register", obj("email", "boater-fields@ptown.test", "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatalf("register member: %d", r.StatusCode)
	}
	if r := member.get("/api/v1/admin/mooring-field-definitions"); r.StatusCode != 403 {
		t.Fatalf("member GET /admin/mooring-field-definitions = %d, want 403", r.StatusCode)
	}
	if r := member.post("/api/v1/admin/mooring-field-definitions", obj("label", "Bottom", "fieldType", "text")); r.StatusCode != 403 {
		t.Fatalf("member POST /admin/mooring-field-definitions = %d, want 403", r.StatusCode)
	}
	if r := putJSON(member, "/api/v1/admin/mooring-field-definitions/"+uuid.NewString(), obj("label", "Bottom")); r.StatusCode != 403 {
		t.Fatalf("member PUT /admin/mooring-field-definitions/{id} = %d, want 403", r.StatusCode)
	}
	if r := putJSON(member, "/api/v1/admin/moorings/"+uuid.NewString(), obj("label", "Nope")); r.StatusCode != 403 {
		t.Fatalf("member PUT /admin/moorings/{id} = %d, want 403", r.StatusCode)
	}

	// Admin signs in.
	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	checkErr := func(label string, r *http.Response, wantStatus int, wantField string) {
		t.Helper()
		if r.StatusCode != wantStatus {
			t.Fatalf("%s: status = %d, want %d", label, r.StatusCode, wantStatus)
		}
		var er struct {
			Message string  `json:"message"`
			Field   *string `json:"field"`
		}
		decode(t, r, &er)
		if er.Message == "" || er.Field == nil || *er.Field != wantField {
			t.Fatalf("%s: got %+v, want field %q", label, er, wantField)
		}
	}

	// Invalid definitions return 400 ErrorResponse with field name.
	checkErr("blank label", admin.post("/api/v1/admin/mooring-field-definitions", obj("label", "  ", "fieldType", "text")), 400, "label")
	checkErr("bad key", admin.post("/api/v1/admin/mooring-field-definitions", obj("key", "Bad Key!", "label", "Good", "fieldType", "text")), 400, "key")
	checkErr("bad fieldType", admin.post("/api/v1/admin/mooring-field-definitions", obj("label", "Good", "fieldType", "file")), 400, "fieldType")
	checkErr("empty select options", admin.post("/api/v1/admin/mooring-field-definitions", obj("label", "Bottom", "fieldType", "select")), 400, "options")
	checkErr("sensitive label", admin.post("/api/v1/admin/mooring-field-definitions", obj("label", "Social Security Number", "fieldType", "text")), 400, "label")

	type defPayload struct {
		ID        string   `json:"id"`
		TenantID  string   `json:"tenantId"`
		Key       string   `json:"key"`
		Label     string   `json:"label"`
		FieldType string   `json:"fieldType"`
		Required  bool     `json:"required"`
		Options   []string `json:"options"`
		SortOrder int      `json:"sortOrder"`
		Archived  bool     `json:"archived"`
	}

	// Create definitions across select, boolean, number, and text.
	var dBottom defPayload
	rBottom := admin.post("/api/v1/admin/mooring-field-definitions", obj(
		"label", "Bottom type", "fieldType", "select", "required", true, "options", []string{"sand", "mud"}, "sortOrder", 1,
	))
	if rBottom.StatusCode != 200 {
		t.Fatalf("create bottom_type: %d", rBottom.StatusCode)
	}
	decode(t, rBottom, &dBottom)
	if dBottom.Key != "bottom_type" || dBottom.TenantID != e.tenantID.String() || !dBottom.Required || len(dBottom.Options) != 2 {
		t.Fatalf("unexpected bottom_type def: %+v", dBottom)
	}

	// Duplicate key returns 409 ErrorResponse with field "key".
	checkErr("duplicate key", admin.post("/api/v1/admin/mooring-field-definitions", obj(
		"key", "bottom_type", "label", "Duplicate", "fieldType", "text",
	)), 409, "key")

	var dWinter defPayload
	rWinter := admin.post("/api/v1/admin/mooring-field-definitions", obj(
		"key", "winter_stick", "label", "Winter stick", "fieldType", "boolean", "required", true, "sortOrder", 2,
	))
	if rWinter.StatusCode != 200 {
		t.Fatalf("create winter_stick: %d", rWinter.StatusCode)
	}
	decode(t, rWinter, &dWinter)

	var dChain defPayload
	rChain := admin.post("/api/v1/admin/mooring-field-definitions", obj(
		"key", "chain_size_in", "label", "Chain size (in)", "fieldType", "number", "required", true, "sortOrder", 3,
	))
	if rChain.StatusCode != 200 {
		t.Fatalf("create chain_size_in: %d", rChain.StatusCode)
	}
	decode(t, rChain, &dChain)

	var dNote defPayload
	rNote := admin.post("/api/v1/admin/mooring-field-definitions", obj(
		"key", "legacy_note", "label", "Legacy note", "fieldType", "text", "sortOrder", 4,
	))
	if rNote.StatusCode != 200 {
		t.Fatalf("create legacy_note: %d", rNote.StatusCode)
	}
	decode(t, rNote, &dNote)

	// Update definition: validation errors, missing ID -> 404, valid rename + archive.
	checkErr("nil UUID update", putJSON(admin, "/api/v1/admin/mooring-field-definitions/"+uuid.Nil.String(), obj("label", "X")), 400, "id")
	checkErr("blank label update", putJSON(admin, "/api/v1/admin/mooring-field-definitions/"+dNote.ID, obj("label", "  ")), 400, "label")
	checkErr("bad type update", putJSON(admin, "/api/v1/admin/mooring-field-definitions/"+dNote.ID, obj("fieldType", "select")), 400, "options")
	if r := putJSON(admin, "/api/v1/admin/mooring-field-definitions/"+uuid.NewString(), obj("label", "Missing")); r.StatusCode != 404 {
		t.Fatalf("missing def update = %d, want 404", r.StatusCode)
	}

	rUpdDef := putJSON(admin, "/api/v1/admin/mooring-field-definitions/"+dNote.ID, obj("label", "Retired note", "archived", true))
	if rUpdDef.StatusCode != 200 {
		t.Fatalf("update def = %d, want 200", rUpdDef.StatusCode)
	}
	var updDef defPayload
	decode(t, rUpdDef, &updDef)
	if updDef.Label != "Retired note" || !updDef.Archived {
		t.Fatalf("unexpected updated def: %+v", updDef)
	}

	// List active vs includeArchived=true.
	var activeDefs, allDefs []defPayload
	decode(t, admin.get("/api/v1/admin/mooring-field-definitions"), &activeDefs)
	if len(activeDefs) != 3 {
		t.Fatalf("active defs = %d, want 3", len(activeDefs))
	}
	decode(t, admin.get("/api/v1/admin/mooring-field-definitions?includeArchived=true"), &allDefs)
	if len(allDefs) != 4 {
		t.Fatalf("all defs with includeArchived=true = %d, want 4", len(allDefs))
	}

	// Create a mooring with false/0 values (distinct from unknown) and hybrid columns.
	var created struct {
		ID              string         `json:"id"`
		ReservedRadiusM *float64       `json:"reservedRadiusM"`
		UseClass        *string        `json:"useClass"`
		Season          *string        `json:"season"`
		RatedCapacityFt *float64       `json:"ratedCapacityFt"`
		TransientUse    *bool          `json:"transientUse"`
		FieldValues     map[string]any `json:"fieldValues"`
	}
	rCreate := admin.post("/api/v1/admin/moorings", obj(
		"geom", point(-70.181, 42.051),
		"status", "available",
		"label", "MF-1",
		"reservedRadiusM", 0,
		"useClass", "recreational",
		"season", "May-Oct",
		"ratedCapacityFt", 0,
		"transientUse", false,
		"fieldValues", obj("bottom_type", "sand", "winter_stick", false, "chain_size_in", 0),
	))
	if rCreate.StatusCode != 200 {
		t.Fatalf("create mooring = %d, want 200", rCreate.StatusCode)
	}
	decode(t, rCreate, &created)
	if created.ReservedRadiusM == nil || *created.ReservedRadiusM != 0 ||
		created.RatedCapacityFt == nil || *created.RatedCapacityFt != 0 ||
		created.TransientUse == nil || *created.TransientUse != false ||
		created.FieldValues["winter_stick"] != false ||
		created.FieldValues["chain_size_in"] != float64(0) {
		t.Fatalf("expected 0 and false to persist distinctly, got %+v", created)
	}

	// Update with missing required field or invalid option returns 400 ErrorResponse naming the field.
	checkErr("missing required winter_stick", putJSON(admin, "/api/v1/admin/moorings/"+created.ID, obj(
		"fieldValues", obj("bottom_type", "mud", "chain_size_in", 0.5),
	)), 400, "fieldValues.winter_stick")
	checkErr("invalid select option", putJSON(admin, "/api/v1/admin/moorings/"+created.ID, obj(
		"fieldValues", obj("bottom_type", "coral", "winter_stick", false, "chain_size_in", 0),
	)), 400, "fieldValues.bottom_type")

	// Update fieldValues with valid false/0 values and clear all five nullable hybrid columns.
	if r := putJSON(admin, "/api/v1/admin/moorings/"+created.ID, obj(
		"clearUseClass", true,
		"clearSeason", true,
		"clearRatedCapacityFt", true,
		"clearTransientUse", true,
		"clearReservedRadiusM", true,
		"fieldValues", obj("bottom_type", "mud", "winter_stick", false, "chain_size_in", 0),
	)); r.StatusCode != 204 {
		t.Fatalf("clear hybrid flags update = %d, want 204", r.StatusCode)
	}

	// Decode raw JSON map from GET /admin/moorings/{id} to confirm nullable columns cleared to null
	// while false/0 fieldValues stayed intact.
	var rawMooring map[string]any
	decode(t, admin.get("/api/v1/admin/moorings/"+created.ID), &rawMooring)
	for _, k := range []string{"useClass", "season", "ratedCapacityFt", "transientUse", "reservedRadiusM"} {
		if v, exists := rawMooring[k]; exists && v != nil {
			t.Fatalf("expected %s cleared to null/absent, got %v", k, v)
		}
	}
	fv, ok := rawMooring["fieldValues"].(map[string]any)
	if !ok || fv["bottom_type"] != "mud" || fv["winter_stick"] != false || fv["chain_size_in"] != float64(0) {
		t.Fatalf("unexpected fieldValues after update: %+v", rawMooring["fieldValues"])
	}

	// Verify audit log (mooring.update + definition audit) and Logbook entries were recorded.
	ctx := context.Background()
	var updateAuditCount, defAuditCount, feedCount int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM admin_audit_log WHERE tenant_id = $1 AND action = 'mooring.update'`, e.tenantID).Scan(&updateAuditCount); err != nil {
		t.Fatal(err)
	}
	if updateAuditCount != 1 {
		t.Fatalf("mooring.update audit count = %d, want 1", updateAuditCount)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM admin_audit_log WHERE tenant_id = $1 AND action LIKE 'mooring_field_definition.%'`, e.tenantID).Scan(&defAuditCount); err != nil {
		t.Fatal(err)
	}
	if defAuditCount != 5 {
		t.Fatalf("mooring_field_definition audit count = %d, want 5 (4 creates + 1 update)", defAuditCount)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE tenant_id = $1 AND kind = 'setup.harbor' AND mooring_id = $2`, e.tenantID, created.ID).Scan(&feedCount); err != nil {
		t.Fatal(err)
	}
	if feedCount != 1 {
		t.Fatalf("mooring update feed count = %d, want 1", feedCount)
	}

	// Cross-tenant isolation: an admin in another town sees 0 ptown definitions and gets 404 on
	// ptown's definition or mooring updates.
	var otherTID string
	if err := e.superPool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ($1,'Orleans') RETURNING id::text`, other).Scan(&otherTID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `INSERT INTO users (tenant_id,identity_id,email,role,status)
		SELECT $1, identity_id, email, 'admin', 'active' FROM users WHERE id=$2`, otherTID, e.ownerID); err != nil {
		t.Fatal(err)
	}
	otherAdmin := e.client(t, other)
	otherAdmin.ensureCSRF()
	if r := otherAdmin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("other admin login: %d", r.StatusCode)
	}
	var otherDefs []defPayload
	decode(t, otherAdmin.get("/api/v1/admin/mooring-field-definitions?includeArchived=true"), &otherDefs)
	if len(otherDefs) != 0 {
		t.Fatalf("other tenant saw %d defs, want 0", len(otherDefs))
	}
	if r := putJSON(otherAdmin, "/api/v1/admin/mooring-field-definitions/"+dBottom.ID, obj("label", "Hijack")); r.StatusCode != 404 {
		t.Fatalf("cross-tenant PUT def = %d, want 404", r.StatusCode)
	}
	if r := putJSON(otherAdmin, "/api/v1/admin/moorings/"+created.ID, obj("label", "Hijack")); r.StatusCode != 404 {
		t.Fatalf("cross-tenant PUT mooring = %d, want 404", r.StatusCode)
	}

	// Direct calls without a tenant in context fail with an error.
	if _, err := (&api.Server{}).ListMooringFieldDefinitions(ctx, api.ListMooringFieldDefinitionsRequestObject{}); err == nil {
		t.Fatal("expected error when tenant is missing from ListMooringFieldDefinitions context")
	}
	if _, err := (&api.Server{}).CreateMooringFieldDefinition(ctx, api.CreateMooringFieldDefinitionRequestObject{Body: &api.MooringFieldDefinitionInput{Label: "X", FieldType: "text"}}); err == nil {
		t.Fatal("expected error when tenant is missing from CreateMooringFieldDefinition context")
	}
	if _, err := (&api.Server{}).UpdateMooringFieldDefinition(ctx, api.UpdateMooringFieldDefinitionRequestObject{Id: uuid.New(), Body: &api.MooringFieldDefinitionUpdate{}}); err == nil {
		t.Fatal("expected error when tenant is missing from UpdateMooringFieldDefinition context")
	}
}
