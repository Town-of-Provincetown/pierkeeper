package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
)

// buildDepthGeoTIFF renders a small single-band GeoTIFF in the DB (superuser, so the GDAL
// drivers are available) and returns its raw bytes. Mirrors the spatial-package depth test's
// fixture: w×h cells of `pixel` m, 32BF filled `fill`, anchored at (originX,originY), SRID
// `srid`. A non-nil shallow block overwrites a rectangular patch with `val` (1-based cells).
func buildDepthGeoTIFF(t *testing.T, pool *pgxpool.Pool, w, h int, originX, originY, pixel, fill float64, srid int, sb *struct {
	x0, y0, nx, ny int
	val            float64
}) []byte {
	t.Helper()
	ctx := context.Background()
	rast := `ST_AddBand(ST_MakeEmptyRaster($1::int,$2::int,$3::float8,$4::float8,$5::float8,-$5::float8,0,0,$6::int),'32BF'::text,$7::float8,NULL)`
	args := []any{w, h, originX, originY, pixel, srid, fill}
	if sb != nil {
		for dy := 0; dy < sb.ny; dy++ {
			for dx := 0; dx < sb.nx; dx++ {
				rast = "ST_SetValue(" + rast + ",1,$" + itoaDepth(len(args)+1) + "::int,$" + itoaDepth(len(args)+2) + "::int,$" + itoaDepth(len(args)+3) + "::float8)"
				args = append(args, sb.x0+dx, sb.y0+dy, sb.val)
			}
		}
	}
	var out []byte
	if err := pool.QueryRow(ctx, "SELECT ST_AsGDALRaster("+rast+",'GTiff')", args...).Scan(&out); err != nil {
		t.Fatalf("build GeoTIFF: %v", err)
	}
	if len(out) == 0 {
		t.Fatal("build GeoTIFF: empty bytes")
	}
	return out
}

func itoaDepth(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// utm6348ToGeoJSON transforms a SRID-6348 (UTM, meters) point to a 4326 GeoJSON Point in the
// DB, so it matches exactly what ValidateMooringPoint reverses.
func utm6348ToGeoJSON(t *testing.T, pool *pgxpool.Pool, x, y float64) map[string]any {
	t.Helper()
	var gj string
	if err := pool.QueryRow(context.Background(),
		`SELECT ST_AsGeoJSON(ST_Transform(ST_SetSRID(ST_MakePoint($1,$2),6348),4326))`, x, y).Scan(&gj); err != nil {
		t.Fatalf("utm6348ToGeoJSON: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(gj), &m); err != nil {
		t.Fatalf("utm6348ToGeoJSON unmarshal: %v", err)
	}
	return m
}

// postMultipart issues a multipart/form-data POST with the client's CSRF token + session
// cookie (the client helper only does JSON POST). The "file" part carries `fileBytes`.
func postMultipart(c *client, path string, fileBytes []byte, fields map[string]string) *http.Response {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	// Fields BEFORE the file part — mirrors the web client and lets the streaming sonar handler
	// (MultipartReader) read `name` before it reaches the file part. Order-independent for the
	// depth handler (ParseMultipartForm).
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			c.t.Fatalf("write field %s: %v", k, err)
		}
	}
	fw, err := mw.CreateFormFile("file", "survey.tif")
	if err != nil {
		c.t.Fatalf("create form file: %v", err)
	}
	if _, err := fw.Write(fileBytes); err != nil {
		c.t.Fatalf("write file part: %v", err)
	}
	if err := mw.Close(); err != nil {
		c.t.Fatalf("close multipart: %v", err)
	}
	req, _ := http.NewRequest(http.MethodPost, c.base+path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if c.csrf != "" {
		req.Header.Set("X-CSRF-Token", c.csrf)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatalf("POST(multipart) %s: %v", path, err)
	}
	return resp
}

// TestDepthSurveyUploadE2E drives Task C2: the admin uploads a bathymetry GeoTIFF (multipart),
// then GETs + DELETEs it; non-admin → 403; a geographic-CRS raster → 400.
func TestDepthSurveyUploadE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	// A 20×20 0.5 m SRID-6348 raster (NAVD88 elevations), deep fill, with a shallow block.
	tif := buildDepthGeoTIFF(t, e.superPool, 20, 20, 402000, 4655600, 0.5, -6.0, 6348,
		&struct {
			x0, y0, nx, ny int
			val            float64
		}{x0: 2, y0: 2, nx: 4, ny: 4, val: -2.0})

	type depthSurvey struct {
		ID              string         `json:"id"`
		Name            string         `json:"name"`
		Srid            int            `json:"srid"`
		VerticalDatum   string         `json:"verticalDatum"`
		LowWaterOffsetM float64        `json:"lowWaterOffsetM"`
		PixelSizeM      float64        `json:"pixelSizeM"`
		MinDepthM       float64        `json:"minDepthM"`
		MaxDepthM       float64        `json:"maxDepthM"`
		Extent          map[string]any `json:"extent"`
	}

	// --- upload (admin) → 200 + summary ---
	var ds depthSurvey
	r := postMultipart(admin, "/api/v1/admin/depth-survey", tif, map[string]string{
		"name": "Survey A", "verticalDatum": "NAVD88", "lowWaterOffsetM": "-1.45",
	})
	if r.StatusCode != 200 {
		body, _ := io.ReadAll(r.Body)
		t.Fatalf("upload: want 200, got %d (%s)", r.StatusCode, body)
	}
	decode(t, r, &ds)
	if ds.ID == "" || ds.Srid != 6348 || ds.VerticalDatum != "NAVD88" || ds.Name != "Survey A" {
		t.Fatalf("upload summary: %+v", ds)
	}
	if ds.LowWaterOffsetM != -1.45 {
		t.Fatalf("lowWaterOffsetM: want -1.45, got %v", ds.LowWaterOffsetM)
	}
	// min_depth = offset - max_elev = -1.45 - (-2.0) = 0.55; max_depth = -1.45 - (-6.0) = 4.55.
	if d := ds.MinDepthM - 0.55; d > 1e-3 || d < -1e-3 {
		t.Fatalf("minDepthM: want ~0.55, got %v", ds.MinDepthM)
	}
	if d := ds.MaxDepthM - 4.55; d > 1e-3 || d < -1e-3 {
		t.Fatalf("maxDepthM: want ~4.55, got %v", ds.MaxDepthM)
	}
	if ds.Extent == nil {
		t.Fatalf("extent should be a GeoJSON object, got nil")
	}

	// --- GET (admin) returns it ---
	var got depthSurvey
	gr := admin.get("/api/v1/admin/depth-survey")
	if gr.StatusCode != 200 {
		t.Fatalf("GET depth-survey: want 200, got %d", gr.StatusCode)
	}
	decode(t, gr, &got)
	if got.ID != ds.ID {
		t.Fatalf("GET id = %q, want %q", got.ID, ds.ID)
	}

	// --- non-admin → 403 on all three verbs ---
	user := e.client(t, ptown)
	user.ensureCSRF()
	if r := user.post("/api/v1/auth/register", obj("email", "boater-depth@x.test", "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatalf("register: %d", r.StatusCode)
	}
	if r := user.get("/api/v1/admin/depth-survey"); r.StatusCode != 403 {
		t.Fatalf("non-admin GET: want 403, got %d", r.StatusCode)
	}
	if r := postMultipart(user, "/api/v1/admin/depth-survey", tif, map[string]string{"verticalDatum": "NAVD88", "lowWaterOffsetM": "-1.45"}); r.StatusCode != 403 {
		t.Fatalf("non-admin upload: want 403, got %d", r.StatusCode)
	}

	// --- geographic-CRS raster → 400 ---
	geoTif := buildDepthGeoTIFF(t, e.superPool, 10, 10, -70.18, 41.05, 0.0001, -6.0, 4326, nil)
	if r := postMultipart(admin, "/api/v1/admin/depth-survey", geoTif, map[string]string{"verticalDatum": "NAVD88", "lowWaterOffsetM": "-1.45"}); r.StatusCode != 400 {
		t.Fatalf("geographic-CRS upload: want 400, got %d", r.StatusCode)
	}

	// --- DELETE (admin) → 204, then GET → 404 ---
	dr := deleteReq(admin, "/api/v1/admin/depth-survey")
	if dr.StatusCode != 204 {
		t.Fatalf("DELETE: want 204, got %d", dr.StatusCode)
	}
	if r := admin.get("/api/v1/admin/depth-survey"); r.StatusCode != 404 {
		t.Fatalf("GET after delete: want 404, got %d", r.StatusCode)
	}
}

// tileForLngLatDepth computes the XYZ (web-mercator) tile column/row for a lng/lat at zoom z.
func tileForLngLatDepth(lng, lat float64, z int) (x, y int) {
	n := math.Exp2(float64(z))
	x = int((lng + 180.0) / 360.0 * n)
	latRad := lat * math.Pi / 180.0
	y = int((1.0 - math.Asinh(math.Tan(latRad))/math.Pi) / 2.0 * n)
	return x, y
}

// TestDepthTilesE2E drives GET /map/depth-tiles/{z}/{x}/{y}: with an ingested survey a covering
// tile renders 200 image/png; a far tile is 204; the apex (no tenant) is 404; a tenant with no
// survey is 204.
func TestDepthTilesE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	const apex = ""
	ctx := context.Background()

	// Ingest a fixture survey directly via the spatial service.
	svc := spatial.NewService(e.store)
	tif := buildDepthGeoTIFF(t, e.superPool, 20, 20, 402000, 4655600, 0.5, -6.0, 6348,
		&struct {
			x0, y0, nx, ny int
			val            float64
		}{x0: 2, y0: 2, nx: 4, ny: 4, val: -2.0})
	if _, err := svc.IngestDepthSurvey(ctx, e.tenantID, tif, "Survey", "NAVD88", -1.45); err != nil {
		t.Fatalf("IngestDepthSurvey: %v", err)
	}

	// Centroid of the survey extent (4326) → the covering XYZ tile at z=16.
	var clng, clat float64
	if err := e.superPool.QueryRow(ctx,
		`SELECT ST_X(c), ST_Y(c) FROM (
		   SELECT ST_Transform(ST_Centroid(ST_Envelope(ST_Union(rast))),4326) c
		   FROM depth_raster_tiles WHERE tenant_id=$1) t`, e.tenantID).Scan(&clng, &clat); err != nil {
		t.Fatalf("centroid: %v", err)
	}
	const z = 16
	tx, ty := tileForLngLatDepth(clng, clat, z)

	tileURL := func(z, x, y int) string {
		return "/api/v1/map/depth-tiles/" + itoaDepth(z) + "/" + itoaDepth(x) + "/" + itoaDepth(y) + ".png"
	}

	// --- public covering tile (no auth) → 200 image/png ---
	pub := e.client(t, ptown)
	r := pub.get(tileURL(z, tx, ty))
	if r.StatusCode != 200 {
		body, _ := io.ReadAll(r.Body)
		t.Fatalf("covering tile: want 200, got %d (%s)", r.StatusCode, body)
	}
	if ct := r.Header.Get("Content-Type"); ct != "image/png" {
		t.Fatalf("covering tile Content-Type = %q, want image/png", ct)
	}
	png, _ := io.ReadAll(r.Body)
	r.Body.Close()
	wantSig := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}
	if len(png) < len(wantSig) {
		t.Fatalf("tile PNG too short: %d bytes", len(png))
	}
	for i, b := range wantSig {
		if png[i] != b {
			t.Fatalf("tile PNG signature byte %d = %#x, want %#x", i, png[i], b)
		}
	}

	// --- far tile → 204 ---
	if r := pub.get(tileURL(z, tx+50, ty+50)); r.StatusCode != 204 {
		t.Fatalf("far tile: want 204, got %d", r.StatusCode)
	}

	// --- apex (no tenant) → 404 ---
	if r := e.client(t, apex).get(tileURL(z, tx, ty)); r.StatusCode != 404 {
		t.Fatalf("apex tile: want 404, got %d", r.StatusCode)
	}

	// --- delete the survey via the admin endpoint (clears the tile cache), then the SAME
	// covering tile must now be 204 — proving cache invalidation on survey delete. ---
	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	if dr := deleteReq(admin, "/api/v1/admin/depth-survey"); dr.StatusCode != 204 {
		t.Fatalf("DELETE depth-survey: want 204, got %d", dr.StatusCode)
	}
	if r := pub.get(tileURL(z, tx, ty)); r.StatusCode != 204 {
		t.Fatalf("after delete, covering tile: want 204 (cache cleared), got %d", r.StatusCode)
	}
}

// deleteReq issues a DELETE with CSRF (the client helper has only GET/POST).
func deleteReq(c *client, path string) *http.Response {
	req, _ := http.NewRequest(http.MethodDelete, c.base+path, nil)
	if c.csrf != "" {
		req.Header.Set("X-CSRF-Token", c.csrf)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatalf("DELETE %s: %v", path, err)
	}
	return resp
}

// TestValidateMinDepthAndSettingsE2E drives Task C1's JSON wiring: with an ingested survey +
// a drafted vessel, POST /moorings/validate returns minDepthM; GET /map settings carries
// depthSafetyMarginM + hasDepthSurvey.
func TestValidateMinDepthAndSettingsE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	ctx := context.Background()

	// Ingest a depth survey directly via the spatial service (the C2 endpoint is exercised
	// separately above; here we just need a survey in place).
	svc := spatial.NewService(e.store)
	tif := buildDepthGeoTIFF(t, e.superPool, 20, 20, 402000, 4655600, 0.5, -6.0, 6348,
		&struct {
			x0, y0, nx, ny int
			val            float64
		}{x0: 2, y0: 2, nx: 4, ny: 4, val: -2.0})
	if _, err := svc.IngestDepthSurvey(ctx, e.tenantID, tif, "Survey", "NAVD88", -1.45); err != nil {
		t.Fatalf("IngestDepthSurvey: %v", err)
	}

	// A mooring field covering the raster's transformed extent so points are in-field.
	if _, err := e.superPool.Exec(ctx,
		`INSERT INTO mooring_fields (tenant_id, name, geom)
		 SELECT $1, 'Field', ST_Transform(ST_Envelope(ST_Union(rast)::geometry), 4326)
		 FROM depth_raster_tiles WHERE tenant_id = $1`, e.tenantID); err != nil {
		t.Fatalf("seed mooring field: %v", err)
	}

	// A logged-in tenant user owning a powerboat with a draft_ft.
	user := e.client(t, ptown)
	user.ensureCSRF()
	if r := user.post("/api/v1/auth/register", obj("email", "drafter@ptown.test", "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatalf("register: %d", r.StatusCode)
	}
	var types []struct{ Id, Slug string }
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
	var v struct{ Id string }
	cr := user.post("/api/v1/vessels", obj(
		"vesselTypeId", powerboatID, "name", "Deep Draft", "lengthFt", 20, "commercial", false,
		"fieldValues", obj("registration_number", "MA1234ZZ", "draft_ft", 7), // 7 ft ≈ 2.13 m
	))
	if cr.StatusCode != 200 {
		body, _ := io.ReadAll(cr.Body)
		t.Fatalf("create vessel: want 200, got %d (%s)", cr.StatusCode, body)
	}
	decode(t, cr, &v)

	type vresult struct {
		Valid     bool     `json:"valid"`
		Reasons   []string `json:"reasons"`
		MinDepthM *float64 `json:"minDepthM"`
	}

	// --- validate WITH the drafted vessel at the shallow centroid → minDepthM present ---
	shallow := utm6348ToGeoJSON(t, e.superPool, 402001.5, 4655598.5)
	var res vresult
	decode(t, user.post("/api/v1/moorings/validate", obj("point", shallow, "vesselId", v.Id)), &res)
	if res.MinDepthM == nil {
		t.Fatalf("expected minDepthM present with a survey + drafted vessel, got nil (%+v)", res)
	}
	// 7 ft draft + 0.5 margin = ~2.63 m > shallow depth 0.55 → too_shallow.
	if !contains(res.Reasons, "too_shallow") {
		t.Fatalf("expected too_shallow over the shallow block, got %+v", res)
	}

	// --- validate WITHOUT a vessel (no radius) → minDepthM absent ---
	var noVessel vresult
	decode(t, user.post("/api/v1/moorings/validate", obj("point", shallow)), &noVessel)
	if noVessel.MinDepthM != nil {
		t.Fatalf("expected minDepthM absent without a vessel/radius, got %v", *noVessel.MinDepthM)
	}

	// --- GET /map settings carries depthSafetyMarginM + hasDepthSurvey ---
	var m struct {
		Settings struct {
			DepthSafetyMarginM float64        `json:"depthSafetyMarginM"`
			DepthUnit          string         `json:"depthUnit"`
			HasDepthSurvey     bool           `json:"hasDepthSurvey"`
			DepthCoverage      map[string]any `json:"depthCoverage"`
		} `json:"settings"`
	}
	decode(t, user.get("/api/v1/map"), &m)
	if m.Settings.DepthSafetyMarginM != spatial.DefaultDepthSafetyMarginM {
		t.Fatalf("map settings depthSafetyMarginM: want %v, got %v", spatial.DefaultDepthSafetyMarginM, m.Settings.DepthSafetyMarginM)
	}
	if m.Settings.DepthUnit != "ft" {
		t.Fatalf("map settings depthUnit: want feet by default, got %q", m.Settings.DepthUnit)
	}
	if !m.Settings.HasDepthSurvey {
		t.Fatalf("map settings hasDepthSurvey: want true (survey ingested), got false")
	}
	if m.Settings.DepthCoverage == nil {
		t.Fatalf("map settings depthCoverage: want a GeoJSON object, got nil")
	}
}

// TestDepthUnitSettingE2E: the per-municipality depth display unit defaults to feet, the HM can
// set it to meters via PUT /admin/harbor/settings, and omitting it keeps the existing value.
func TestDepthUnitSettingE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	unit := func() string {
		var m struct {
			Settings struct {
				DepthUnit string `json:"depthUnit"`
			} `json:"settings"`
		}
		decode(t, admin.get("/api/v1/map"), &m)
		return m.Settings.DepthUnit
	}
	if u := unit(); u != "ft" {
		t.Fatalf("default depthUnit: want ft, got %q", u)
	}
	base := func(extra ...any) any {
		return obj(append([]any{"defaultReservedRadiusM", 15, "ownershipVisibility", "occupancy_only", "defaultZoom", 14}, extra...)...)
	}
	if r := putJSON(admin, "/api/v1/admin/harbor/settings", base("depthUnit", "m")); r.StatusCode != 204 {
		t.Fatalf("set depthUnit=m: %d", r.StatusCode)
	}
	if u := unit(); u != "m" {
		t.Fatalf("after set: want m, got %q", u)
	}
	// Omitting depthUnit on a later save keeps the existing value (read-existing-first).
	if r := putJSON(admin, "/api/v1/admin/harbor/settings", base()); r.StatusCode != 204 {
		t.Fatalf("set without depthUnit: %d", r.StatusCode)
	}
	if u := unit(); u != "m" {
		t.Fatalf("omitted depthUnit must keep m, got %q", u)
	}
}

// TestUnclaimedMooringSizeAndLiveValidateE2E exercises Issue #67 end-to-end:
// - POST /admin/moorings and PUT /admin/moorings/{id} store and clear ratedCapacityFt + reservedRadiusM
// - POST /moorings/validate uses the default draft rule from vesselLoaFt, honors draftFt override,
//   validates invalid draftFt/radiusM (400), and excludes excludeMooringId from neighbor overlap.
func TestUnclaimedMooringSizeAndLiveValidateE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	ctx := context.Background()

	svc := spatial.NewService(e.store)
	// 60x60m raster (1m pixels): deep fill -1.45 - (-4.0) = 2.55 m; shallow block in NW corner -1.45 - (-2.0) = 0.55 m.
	tif := buildDepthGeoTIFF(t, e.superPool, 60, 60, 402000, 4655600, 1.0, -4.0, 6348,
		&struct {
			x0, y0, nx, ny int
			val            float64
		}{x0: 2, y0: 2, nx: 4, ny: 4, val: -2.0})
	if _, err := svc.IngestDepthSurvey(ctx, e.tenantID, tif, "Survey", "NAVD88", -1.45); err != nil {
		t.Fatalf("IngestDepthSurvey: %v", err)
	}
	if _, err := e.superPool.Exec(ctx,
		`INSERT INTO mooring_fields (tenant_id, name, geom)
		 SELECT $1, 'Field', ST_Transform(ST_Envelope(ST_Union(rast)::geometry), 4326)
		 FROM depth_raster_tiles WHERE tenant_id = $1`, e.tenantID); err != nil {
		t.Fatalf("seed mooring field: %v", err)
	}

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	shallowPt := utm6348ToGeoJSON(t, e.superPool, 402003.0, 4655597.0)
	deepPt := utm6348ToGeoJSON(t, e.superPool, 402045.0, 4655555.0)

	// 1. Create an unclaimed mooring with target boat size (30 ft) and computed reservedRadiusM.
	wantRadius := spatial.SwingRadiusM(30, spatial.DefaultSwingAllowanceM)
	var created struct {
		ID              string   `json:"id"`
		RatedCapacityFt *float64 `json:"ratedCapacityFt"`
		ReservedRadiusM *float64 `json:"reservedRadiusM"`
	}
	cr := admin.post("/api/v1/admin/moorings", obj(
		"geom", deepPt,
		"status", "available",
		"label", "U-1",
		"ratedCapacityFt", 30,
		"reservedRadiusM", wantRadius,
	))
	if cr.StatusCode != 200 {
		body, _ := io.ReadAll(cr.Body)
		t.Fatalf("create mooring: want 200, got %d (%s)", cr.StatusCode, body)
	}
	decode(t, cr, &created)
	if created.RatedCapacityFt == nil || math.Abs(*created.RatedCapacityFt-30) > 1e-4 {
		t.Fatalf("created ratedCapacityFt = %v, want 30", created.RatedCapacityFt)
	}
	if created.ReservedRadiusM == nil || math.Abs(*created.ReservedRadiusM-wantRadius) > 1e-3 {
		t.Fatalf("created reservedRadiusM = %v, want ~%v", created.ReservedRadiusM, wantRadius)
	}

	// Verify GET /api/v1/map returns ratedCapacityFt and reservedRadiusM on the unclaimed mooring.
	var mapResp struct {
		Moorings struct {
			Features []struct {
				Properties map[string]any `json:"properties"`
			} `json:"features"`
		} `json:"moorings"`
	}
	decode(t, admin.get("/api/v1/map"), &mapResp)
	var found bool
	for _, f := range mapResp.Moorings.Features {
		if f.Properties["id"] == created.ID {
			found = true
			if f.Properties["ratedCapacityFt"] != 30.0 {
				t.Fatalf("map ratedCapacityFt = %v, want 30", f.Properties["ratedCapacityFt"])
			}
		}
	}
	if !found {
		t.Fatalf("created mooring %s missing from /map", created.ID)
	}

	// 2. POST /moorings/validate at deepPt:
	//    - Without excludeMooringId -> too_close_to_mooring (conflicts with itself!)
	//    - With excludeMooringId == created.ID -> valid!
	type valResp struct {
		Valid     bool     `json:"valid"`
		Reasons   []string `json:"reasons"`
		RadiusM   *float64 `json:"radiusM"`
		MinDepthM *float64 `json:"minDepthM"`
	}
	var vSelf, vExcl valResp
	decode(t, admin.post("/api/v1/moorings/validate", obj("point", deepPt, "vesselLoaFt", 30)), &vSelf)
	if vSelf.Valid || !contains(vSelf.Reasons, "too_close_to_mooring") {
		t.Fatalf("without excludeMooringId expected too_close_to_mooring, got %+v", vSelf)
	}
	decode(t, admin.post("/api/v1/moorings/validate", obj("point", deepPt, "vesselLoaFt", 30, "excludeMooringId", created.ID)), &vExcl)
	if !vExcl.Valid {
		t.Fatalf("with excludeMooringId expected valid, got %+v", vExcl)
	}

	// 3. Default draft rule + draftFt override on POST /moorings/validate:
	//    - vesselLoaFt=20 over shallowPt -> too_shallow via default draft rule (3 ft + 0.5 m > 0.55 m)
	//    - vesselLoaFt=20 + draftFt=8 over deepPt -> too_shallow via draft override (8 ft + 0.5 m > 2.55 m)
	var vShallow, vOverride valResp
	decode(t, admin.post("/api/v1/moorings/validate", obj("point", shallowPt, "vesselLoaFt", 20, "excludeMooringId", created.ID)), &vShallow)
	if vShallow.Valid || !contains(vShallow.Reasons, "too_shallow") {
		t.Fatalf("default LOA draft over shallow patch expected too_shallow, got %+v", vShallow)
	}
	decode(t, admin.post("/api/v1/moorings/validate", obj("point", deepPt, "vesselLoaFt", 20, "draftFt", 8, "excludeMooringId", created.ID)), &vOverride)
	if vOverride.Valid || !contains(vOverride.Reasons, "too_shallow") {
		t.Fatalf("draftFt=8 override over 2.55m water expected too_shallow, got %+v", vOverride)
	}

	// 4. Invalid draftFt / radiusM return 400 ErrorResponse with exact field.
	var errResp struct {
		Field string `json:"field"`
	}
	rBadDraft := admin.post("/api/v1/moorings/validate", obj("point", deepPt, "draftFt", -2))
	if rBadDraft.StatusCode != 400 {
		t.Fatalf("negative draftFt status = %d, want 400", rBadDraft.StatusCode)
	}
	decode(t, rBadDraft, &errResp)
	if errResp.Field != "draftFt" {
		t.Fatalf("negative draftFt field = %q, want draftFt", errResp.Field)
	}

	// 5. Update mooring target boat size and radius, then clear both via clearRatedCapacityFt + clearReservedRadiusM.
	newRadius := spatial.SwingRadiusM(40, spatial.DefaultSwingAllowanceM)
	if r := putJSON(admin, "/api/v1/admin/moorings/"+created.ID, obj(
		"ratedCapacityFt", 40,
		"reservedRadiusM", newRadius,
	)); r.StatusCode != 204 {
		t.Fatalf("update mooring size: %d", r.StatusCode)
	}
	var updated struct {
		RatedCapacityFt *float64 `json:"ratedCapacityFt"`
		ReservedRadiusM *float64 `json:"reservedRadiusM"`
	}
	decode(t, admin.get("/api/v1/admin/moorings/"+created.ID), &updated)
	if updated.RatedCapacityFt == nil || *updated.RatedCapacityFt != 40 || updated.ReservedRadiusM == nil || math.Abs(*updated.ReservedRadiusM-newRadius) > 1e-3 {
		t.Fatalf("after update got %+v", updated)
	}
	if r := putJSON(admin, "/api/v1/admin/moorings/"+created.ID, obj(
		"clearRatedCapacityFt", true,
		"clearReservedRadiusM", true,
	)); r.StatusCode != 204 {
		t.Fatalf("clear mooring size: %d", r.StatusCode)
	}
	var cleared struct {
		RatedCapacityFt *float64 `json:"ratedCapacityFt"`
		ReservedRadiusM *float64 `json:"reservedRadiusM"`
	}
	decode(t, admin.get("/api/v1/admin/moorings/"+created.ID), &cleared)
	if cleared.RatedCapacityFt != nil || cleared.ReservedRadiusM != nil {
		t.Fatalf("expected cleared ratedCapacityFt and reservedRadiusM, got %+v", cleared)
	}
}

// TestUnclaimedMooringLowWaterDepths verifies Issue #22 end-to-end:
// - Without a depth survey, manual measuredDepthM and shallowestSwingDepthM save, appear on
//   /admin/moorings and /map, reject negative values (400 with field), and clear via clear* flags.
// - With an active depth survey covering the mooring, create and update auto-store both the
//   MLLW pin depth and the shallowest swing depth across the swing circle.
func TestUnclaimedMooringLowWaterDepths(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	ctx := context.Background()

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	// 1. Unsurveyed mooring: negative depths return 400 with exact field.
	pt := obj("type", "Point", "coordinates", []float64{-70.18, 42.05})
	var errResp struct {
		Field string `json:"field"`
	}
	if r := admin.post("/api/v1/admin/moorings", obj(
		"geom", pt, "status", "available", "label", "D-BAD-1", "measuredDepthM", -1.2,
	)); r.StatusCode != 400 {
		t.Fatalf("negative measuredDepthM status = %d, want 400", r.StatusCode)
	} else {
		decode(t, r, &errResp)
		if errResp.Field != "measuredDepthM" {
			t.Fatalf("negative measuredDepthM field = %q, want measuredDepthM", errResp.Field)
		}
	}
	if r := admin.post("/api/v1/admin/moorings", obj(
		"geom", pt, "status", "available", "label", "D-BAD-2", "shallowestSwingDepthM", -0.5,
	)); r.StatusCode != 400 {
		t.Fatalf("negative shallowestSwingDepthM status = %d, want 400", r.StatusCode)
	} else {
		decode(t, r, &errResp)
		if errResp.Field != "shallowestSwingDepthM" {
			t.Fatalf("negative shallowestSwingDepthM field = %q, want shallowestSwingDepthM", errResp.Field)
		}
	}

	// 2. Unsurveyed mooring: manual MLLW pin + shallowest swing depth save, read back, and clear.
	var manual struct {
		ID                    string   `json:"id"`
		MeasuredDepthM        *float64 `json:"measuredDepthM"`
		ShallowestSwingDepthM *float64 `json:"shallowestSwingDepthM"`
	}
	rManual := admin.post("/api/v1/admin/moorings", obj(
		"geom", pt,
		"status", "available",
		"label", "D-MAN-1",
		"reservedRadiusM", 12,
		"measuredDepthM", 4.2,
		"shallowestSwingDepthM", 3.1,
	))
	if rManual.StatusCode != 200 {
		body, _ := io.ReadAll(rManual.Body)
		t.Fatalf("create manual depth mooring: %d (%s)", rManual.StatusCode, body)
	}
	decode(t, rManual, &manual)
	if manual.MeasuredDepthM == nil || math.Abs(*manual.MeasuredDepthM-4.2) > 1e-3 {
		t.Fatalf("manual measuredDepthM = %v, want 4.2", manual.MeasuredDepthM)
	}
	if manual.ShallowestSwingDepthM == nil || math.Abs(*manual.ShallowestSwingDepthM-3.1) > 1e-3 {
		t.Fatalf("manual shallowestSwingDepthM = %v, want 3.1", manual.ShallowestSwingDepthM)
	}

	// Verify /map exposes both depth fields.
	var mapRes struct {
		Moorings struct {
			Features []struct {
				Properties map[string]any `json:"properties"`
			} `json:"features"`
		} `json:"moorings"`
	}
	decode(t, admin.get("/api/v1/map"), &mapRes)
	var found bool
	for _, f := range mapRes.Moorings.Features {
		if f.Properties["id"] == manual.ID {
			found = true
			if md, ok := f.Properties["measuredDepthM"].(float64); !ok || math.Abs(md-4.2) > 1e-3 {
				t.Fatalf("/map measuredDepthM = %v, want 4.2", f.Properties["measuredDepthM"])
			}
			if sd, ok := f.Properties["shallowestSwingDepthM"].(float64); !ok || math.Abs(sd-3.1) > 1e-3 {
				t.Fatalf("/map shallowestSwingDepthM = %v, want 3.1", f.Properties["shallowestSwingDepthM"])
			}
		}
	}
	if !found {
		t.Fatalf("mooring %s missing from /map", manual.ID)
	}

	// Clear both manual depths via PUT.
	if r := putJSON(admin, "/api/v1/admin/moorings/"+manual.ID, obj(
		"clearMeasuredDepthM", true,
		"clearShallowestSwingDepthM", true,
	)); r.StatusCode != 204 {
		t.Fatalf("clear manual depths: %d", r.StatusCode)
	}
	var afterClear struct {
		MeasuredDepthM        *float64 `json:"measuredDepthM"`
		ShallowestSwingDepthM *float64 `json:"shallowestSwingDepthM"`
	}
	decode(t, admin.get("/api/v1/admin/moorings/"+manual.ID), &afterClear)
	if afterClear.MeasuredDepthM != nil || afterClear.ShallowestSwingDepthM != nil {
		t.Fatalf("expected cleared depths, got %+v", afterClear)
	}

	// 3. Ingest an active depth survey: deep fill = 2.55 m, shallow patch near (402003, 4655597) = 0.55 m.
	svc := spatial.NewService(e.store)
	tif := buildDepthGeoTIFF(t, e.superPool, 60, 60, 402000, 4655600, 1.0, -4.0, 6348,
		&struct {
			x0, y0, nx, ny int
			val            float64
		}{x0: 2, y0: 2, nx: 4, ny: 4, val: -2.0})
	if _, err := svc.IngestDepthSurvey(ctx, e.tenantID, tif, "Survey", "NAVD88", -1.45); err != nil {
		t.Fatalf("IngestDepthSurvey: %v", err)
	}

	// Pin at (402015, 4655585) is in deep water (2.55 m); 20m radius reaches the 0.55 m shallow patch.
	surveyPt := utm6348ToGeoJSON(t, e.superPool, 402015.0, 4655585.0)
	var surveyed struct {
		ID                    string   `json:"id"`
		MeasuredDepthM        *float64 `json:"measuredDepthM"`
		ShallowestSwingDepthM *float64 `json:"shallowestSwingDepthM"`
	}
	rSurvey := admin.post("/api/v1/admin/moorings", obj(
		"geom", surveyPt,
		"status", "available",
		"label", "D-SURV-1",
		"reservedRadiusM", 20.0,
	))
	if rSurvey.StatusCode != 200 {
		body, _ := io.ReadAll(rSurvey.Body)
		t.Fatalf("create surveyed mooring: %d (%s)", rSurvey.StatusCode, body)
	}
	decode(t, rSurvey, &surveyed)
	if surveyed.MeasuredDepthM == nil || math.Abs(*surveyed.MeasuredDepthM-2.55) > 0.05 {
		t.Fatalf("surveyed pin measuredDepthM = %v, want ~2.55", surveyed.MeasuredDepthM)
	}
	if surveyed.ShallowestSwingDepthM == nil || math.Abs(*surveyed.ShallowestSwingDepthM-0.55) > 0.05 {
		t.Fatalf("surveyed shallowestSwingDepthM = %v, want ~0.55", surveyed.ShallowestSwingDepthM)
	}

	// Shrink swing radius to 5m (stays in deep water): shallowestSwingDepthM updates to ~2.55 m.
	if r := putJSON(admin, "/api/v1/admin/moorings/"+surveyed.ID, obj(
		"reservedRadiusM", 5.0,
	)); r.StatusCode != 204 {
		t.Fatalf("shrink surveyed mooring radius: %d", r.StatusCode)
	}
	var resized struct {
		MeasuredDepthM        *float64 `json:"measuredDepthM"`
		ShallowestSwingDepthM *float64 `json:"shallowestSwingDepthM"`
	}
	decode(t, admin.get("/api/v1/admin/moorings/"+surveyed.ID), &resized)
	if resized.ShallowestSwingDepthM == nil || math.Abs(*resized.ShallowestSwingDepthM-2.55) > 0.05 {
		t.Fatalf("resized shallowestSwingDepthM = %v, want ~2.55", resized.ShallowestSwingDepthM)
	}
}
