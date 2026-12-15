package spatial_test

import (
	"context"
	"math"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// buildGeoTIFF renders a small single-band GeoTIFF entirely in the DB (as superuser, so the
// GDAL drivers are available) and returns the raw bytes. The raster is `w`x`h` cells, pixel
// size `pixel` (square, north-up), band 32BF filled with `fill`, anchored at (originX,originY)
// in SRID `srid`. A shallowBlock {x0,y0,nx,ny,val} optionally overwrites a rectangular patch
// with `val` (1-based cell coordinates), used to seed a known shallow (max-elevation) cell.
type shallowBlock struct {
	x0, y0, nx, ny int
	val            float64
}

func buildGeoTIFF(t *testing.T, pool *pgxpool.Pool, w, h int, originX, originY, pixel, fill float64, srid int, block *shallowBlock) []byte {
	t.Helper()
	ctx := context.Background()
	base := `ST_AddBand(ST_MakeEmptyRaster($1::int, $2::int, $3::float8, $4::float8, $5::float8, -$5::float8, 0, 0, $6::int), '32BF'::text, $7::float8, NULL)`
	rast := base
	args := []any{w, h, originX, originY, pixel, srid, fill}
	if block != nil {
		// ST_SetValue per cell over the block (arg shapes for ST_SetValues are fiddly; a
		// small explicit loop keeps the shallow patch unambiguous).
		for dy := 0; dy < block.ny; dy++ {
			for dx := 0; dx < block.nx; dx++ {
				rast = "ST_SetValue(" + rast + ", 1, $" + itoa(len(args)+1) + "::int, $" + itoa(len(args)+2) + "::int, $" + itoa(len(args)+3) + "::float8)"
				args = append(args, block.x0+dx, block.y0+dy, block.val)
			}
		}
	}
	var out []byte
	q := "SELECT ST_AsGDALRaster(" + rast + ", 'GTiff')"
	if err := pool.QueryRow(ctx, q, args...).Scan(&out); err != nil {
		t.Fatalf("build GeoTIFF: %v", err)
	}
	if len(out) == 0 {
		t.Fatal("build GeoTIFF: empty bytes")
	}
	return out
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

func seedDepthTenant(t *testing.T, superDSN, slug, name string) (uuid.UUID, *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	var tid uuid.UUID
	if err := pool.QueryRow(ctx,
		`INSERT INTO tenants (slug,name) VALUES ($1,$2) RETURNING id`, slug, name).Scan(&tid); err != nil {
		t.Fatal(err)
	}
	return tid, pool
}

func TestDepthIngest(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)

	tid, superPool := seedDepthTenant(t, superDSN, "depth", "Depth Harbor")

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appPool.Close)
	svc := spatial.NewService(db.NewStore(appPool))

	// A 20x20 0.5m raster at a Provincetown UTM origin (SRID 6348, NAVD88 elevations),
	// filled -6.0 (deep), with a 4x4 shallow block at -2.0 (the shallowest = max elevation).
	const offset = -1.45
	tif := buildGeoTIFF(t, superPool, 20, 20, 402000, 4655600, 0.5, -6.0, 6348,
		&shallowBlock{x0: 2, y0: 2, nx: 4, ny: 4, val: -2.0})

	got, err := svc.IngestDepthSurvey(ctx, tid, tif, "Test survey", "NAVD88", offset)
	if err != nil {
		t.Fatalf("IngestDepthSurvey: %v", err)
	}

	if got.SourceSrid != 6348 {
		t.Errorf("SourceSrid = %d, want 6348", got.SourceSrid)
	}
	if got.LowWaterOffsetM != offset {
		t.Errorf("LowWaterOffsetM = %v, want %v", got.LowWaterOffsetM, offset)
	}
	// min_depth_m = offset - max_elev = -1.45 - (-2.0) = 0.55 (shallowest)
	if d := math.Abs(got.MinDepthM - 0.55); d > 1e-6 {
		t.Errorf("MinDepthM = %v, want ~0.55", got.MinDepthM)
	}
	// max_depth_m = offset - min_elev = -1.45 - (-6.0) = 4.55 (deepest)
	if d := math.Abs(got.MaxDepthM - 4.55); d > 1e-6 {
		t.Errorf("MaxDepthM = %v, want ~4.55", got.MaxDepthM)
	}
	if d := math.Abs(got.PixelSizeM - 0.5); d > 1e-6 {
		t.Errorf("PixelSizeM = %v, want ~0.5", got.PixelSizeM)
	}
	if got.ExtentGeoJSON == "" {
		t.Error("ExtentGeoJSON is empty, want a polygon")
	}
	if got.Name != "Test survey" {
		t.Errorf("Name = %q, want %q", got.Name, "Test survey")
	}
	if got.VerticalDatum != "NAVD88" {
		t.Errorf("VerticalDatum = %q, want NAVD88", got.VerticalDatum)
	}

	// Tiles were written for the survey.
	tileCount := func() int {
		var n int
		if err := superPool.QueryRow(ctx,
			`SELECT count(*) FROM depth_raster_tiles WHERE survey_id=$1`, got.ID).Scan(&n); err != nil {
			t.Fatalf("count tiles: %v", err)
		}
		return n
	}
	if n := tileCount(); n < 1 {
		t.Fatalf("depth_raster_tiles has %d rows for survey, want >=1", n)
	}

	// GetDepthSurvey returns it.
	ds, exists, err := svc.GetDepthSurvey(ctx, tid)
	if err != nil {
		t.Fatalf("GetDepthSurvey: %v", err)
	}
	if !exists {
		t.Fatal("GetDepthSurvey exists=false, want true")
	}
	if ds.ID != got.ID {
		t.Errorf("GetDepthSurvey ID = %v, want %v", ds.ID, got.ID)
	}

	// DeleteDepthSurvey soft-deletes the survey while preserving its tiles.
	if err := svc.DeleteDepthSurvey(ctx, tid); err != nil {
		t.Fatalf("DeleteDepthSurvey: %v", err)
	}
	if _, exists, err := svc.GetDepthSurvey(ctx, tid); err != nil {
		t.Fatalf("GetDepthSurvey after delete: %v", err)
	} else if exists {
		t.Fatal("GetDepthSurvey after delete exists=true, want false")
	}
	if n := tileCount(); n < 1 {
		t.Fatalf("depth_raster_tiles has %d rows after soft delete, want >=1 preserved", n)
	}
	archived, err := svc.ListArchivedDepthSurveys(ctx, tid)
	if err != nil || len(archived) != 1 || archived[0].ID != got.ID {
		t.Fatalf("ListArchivedDepthSurveys = %+v, err=%v", archived, err)
	}
	restored, err := svc.RestoreDepthSurvey(ctx, tid, got.ID)
	if err != nil || restored.ID != got.ID {
		t.Fatalf("RestoreDepthSurvey = %+v, err=%v", restored, err)
	}
	if ds2, exists, err := svc.GetDepthSurvey(ctx, tid); err != nil || !exists || ds2.ID != got.ID {
		t.Fatalf("GetDepthSurvey after restore: exists=%v ds=%+v err=%v", exists, ds2, err)
	}
}

// utmTo4326GeoJSON transforms a SRID-6348 (UTM, meters) point to a 4326 GeoJSON Point text,
// done in the DB so the transform matches exactly what ValidateMooringPoint reverses.
func utmTo4326GeoJSON(t *testing.T, pool *pgxpool.Pool, x, y float64) string {
	t.Helper()
	ctx := context.Background()
	var gj string
	if err := pool.QueryRow(ctx,
		`SELECT ST_AsGeoJSON(ST_Transform(ST_SetSRID(ST_MakePoint($1,$2),6348),4326))`, x, y).Scan(&gj); err != nil {
		t.Fatalf("utmTo4326GeoJSON: %v", err)
	}
	return gj
}

// TestValidateMooringPointTooShallow exercises the safety-critical too_shallow term of
// ValidateMooringPoint against a real bathymetry raster. The depth model: the raster stores
// NAVD88 elevations (negative-down); conservative low-water depth = low_water_offset_m −
// elevation; the boat sweeps a swing circle of radius candidate_radius, and the SHALLOWEST
// water it sweeps = the MAX elevation over the circle, so
//
//	min_depth_m = low_water_offset_m − max_elev_over_circle
//	too_shallow := (draft_m + depth_safety_margin_m) > min_depth_m.
//
// Raster (SRID 6348 UTM, anchored top-left at (402000,4655600), 20×20 cells of 0.5 m, grows
// right +x / down −y): fill −6.0 (deep ⇒ depth 4.55), with a 4×4 shallow block at cells
// (2..5, 2..5) set to −2.0 (shallow ⇒ depth 0.55). offset (MLLW elevation in NAVD88) = −1.45.
// A mooring field covering the whole transformed extent makes points in-field.
func TestValidateMooringPointTooShallow(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)

	tid, superPool := seedDepthTenant(t, superDSN, "depth-shallow", "Shallow Harbor")

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appPool.Close)
	store := db.NewStore(appPool)
	svc := spatial.NewService(store)

	const offset = -1.45
	const deepElev = -6.0    // depth = -1.45 - (-6.0) = 4.55
	const shallowElev = -2.0 // depth = -1.45 - (-2.0) = 0.55
	tif := buildGeoTIFF(t, superPool, 20, 20, 402000, 4655600, 0.5, deepElev, 6348,
		&shallowBlock{x0: 2, y0: 2, nx: 4, ny: 4, val: shallowElev})
	if _, err := svc.IngestDepthSurvey(ctx, tid, tif, "Survey", "NAVD88", offset); err != nil {
		t.Fatalf("IngestDepthSurvey: %v", err)
	}

	// A mooring field covering the whole raster extent (transformed to 4326), so every test
	// point is in_mooring_field. Built as the 4326 envelope of the raster.
	if _, err := superPool.Exec(ctx,
		`INSERT INTO mooring_fields (tenant_id, name, geom)
		 SELECT $1, 'Field', ST_Transform(ST_Envelope(ST_Union(rast)::geometry), 4326)
		 FROM depth_raster_tiles WHERE tenant_id = $1`, tid); err != nil {
		t.Fatalf("seed mooring field: %v", err)
	}

	check := func(point string, radius, draftM float64) gen.ValidateMooringPointRow {
		t.Helper()
		var row gen.ValidateMooringPointRow
		if err := store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
			var e error
			row, e = q.ValidateMooringPoint(ctx, gen.ValidateMooringPointParams{
				Point: point, CandidateRadius: radius, CandidateDraftM: draftM})
			return e
		}); err != nil {
			t.Fatalf("ValidateMooringPoint(r=%g,draft=%g): %v", radius, draftM, err)
		}
		return row
	}

	// Deep point: raster center (402005, 4655595), far (>3 m) from the shallow block, so a
	// 1 m circle sweeps only −6.0 cells. draft 2 m → NOT too shallow; min_depth ≈ 4.55.
	deepPt := utmTo4326GeoJSON(t, superPool, 402005, 4655595)
	{
		r := check(deepPt, 1.0, 2.0)
		if r.TooShallow {
			t.Errorf("deep point should NOT be too_shallow (draft 2, depth ~4.55), got %+v", r)
		}
		if r.MinDepthM == nil {
			t.Fatalf("deep point min_depth_m is nil, want ~4.55")
		}
		if d := math.Abs(*r.MinDepthM - 4.55); d > 1e-6 {
			t.Errorf("deep point min_depth_m = %v, want 4.55 (= %v - (%v))", *r.MinDepthM, offset, deepElev)
		}
		// Datum formula, EXACT: min_depth == low_water_offset − max_elev (= -6.0 here).
		if d := math.Abs(*r.MinDepthM - (offset - deepElev)); d > 1e-6 {
			t.Errorf("datum formula: min_depth_m = %v, want offset-max_elev = %v", *r.MinDepthM, offset-deepElev)
		}
	}

	// Shallow-reaching point: near the shallow block centroid (cells 2..5 → UTM x∈[402000.5,
	// 402002.5], y∈[4655597.5,4655599.5]; centroid ≈ (402001.5, 4655598.5)). A circle there
	// sweeps the −2.0 cells, so max_elev = −2.0 → min_depth = 0.55. draft 2 m: 2 + 0.5 margin
	// = 2.5 > 0.55 → too_shallow.
	shallowPt := utmTo4326GeoJSON(t, superPool, 402001.5, 4655598.5)
	{
		r := check(shallowPt, 2.0, 2.0)
		if !r.TooShallow {
			t.Errorf("shallow point should be too_shallow (draft 2 > depth 0.55), got %+v", r)
		}
		if r.MinDepthM == nil {
			t.Fatalf("shallow point min_depth_m is nil, want ~0.55")
		}
		// Datum formula, EXACT: min_depth == offset − shallowElev (= -2.0).
		if d := math.Abs(*r.MinDepthM - (offset - shallowElev)); d > 1e-6 {
			t.Errorf("datum formula (shallow): min_depth_m = %v, want offset-max_elev = %v", *r.MinDepthM, offset-shallowElev)
		}
	}

	// Draft 0 gate: even over the shallow block, draft 0 → too_shallow false (the
	// draft<=0 arm short-circuits the CASE to false). min_depth_m IS still computed when
	// radius>0 (the circle sweeps cells), so assert too_shallow only here.
	{
		r := check(shallowPt, 2.0, 0)
		if r.TooShallow {
			t.Errorf("draft 0 should NOT be too_shallow even over a shallow patch, got %+v", r)
		}
	}

	// radius=0 + draft=0 regression: min_depth NULL and the 3 placement booleans are computed
	// with NO raster dependence (bit-identical to pre-change). The deep point is in the field,
	// not restricted, no neighbor moorings → all three false.
	{
		r := check(deepPt, 0, 0)
		if r.MinDepthM != nil {
			t.Errorf("radius 0 min_depth_m = %v, want nil (no raster work)", *r.MinDepthM)
		}
		if r.TooShallow {
			t.Errorf("radius 0 too_shallow = true, want false")
		}
		if !r.InMooringField || r.InRestricted || r.TooClose {
			t.Errorf("radius 0 placement booleans changed: %+v (want in_field=true, others false)", r)
		}
	}

	// Draft 2 but radius>0 sweeping only deep cells → too_shallow false even though a draft is
	// set (depth 4.55 > 2 + 0.5). Confirms the term is depth-driven, not draft-presence-driven.
	{
		r := check(deepPt, 1.0, 2.0)
		if r.TooShallow {
			t.Errorf("deep point with draft 2 should NOT be too_shallow, got %+v", r)
		}
	}
}

// TestValidateMooringPointNoSurvey: a tenant with NO depth survey gets too_shallow=false and
// min_depth_m=NULL for any draft/radius — the depth term is inert without survey data.
func TestValidateMooringPointNoSurvey(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)

	tid, superPool := seedDepthTenant(t, superDSN, "depth-nosurvey", "No Survey Harbor")
	// A mooring field so the point is in-field (placement booleans aside, we only assert depth).
	if _, err := superPool.Exec(ctx,
		`INSERT INTO mooring_fields (tenant_id, name, geom) VALUES ($1, 'Field',
		 ST_GeomFromText('POLYGON((-70.190 41.040,-70.170 41.040,-70.170 41.060,-70.190 41.060,-70.190 41.040))',4326))`, tid); err != nil {
		t.Fatalf("seed field: %v", err)
	}

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appPool.Close)
	store := db.NewStore(appPool)

	pt := `{"type":"Point","coordinates":[-70.180,41.050]}`
	var row gen.ValidateMooringPointRow
	if err := store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var e error
		row, e = q.ValidateMooringPoint(ctx, gen.ValidateMooringPointParams{
			Point: pt, CandidateRadius: 10, CandidateDraftM: 2})
		return e
	}); err != nil {
		t.Fatalf("ValidateMooringPoint: %v", err)
	}
	if row.TooShallow {
		t.Errorf("no-survey tenant too_shallow = true, want false")
	}
	if row.MinDepthM != nil {
		t.Errorf("no-survey tenant min_depth_m = %v, want nil", *row.MinDepthM)
	}
}

func TestDepthIngestRejectsGeographicCRS(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)

	tid, superPool := seedDepthTenant(t, superDSN, "depth-geo", "Geo Harbor")

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appPool.Close)
	svc := spatial.NewService(db.NewStore(appPool))

	// A raster in a GEOGRAPHIC CRS (4326, degrees) must be rejected.
	tif := buildGeoTIFF(t, superPool, 10, 10, -70.18, 41.05, 0.0001, -6.0, 4326, nil)

	if _, err := svc.IngestDepthSurvey(ctx, tid, tif, "Bad survey", "NAVD88", -1.45); err == nil {
		t.Fatal("IngestDepthSurvey accepted a geographic-CRS raster, want ErrBadSurvey")
	} else if err != spatial.ErrBadSurvey {
		t.Fatalf("IngestDepthSurvey err = %v, want ErrBadSurvey", err)
	}
}

func TestValidatePlacementDefaultDraftAndOverride(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	tid, superPool := seedDepthTenant(t, superDSN, "depth-loa", "LOA Draft Harbor")

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appPool.Close)
	svc := spatial.NewService(db.NewStore(appPool))

	// 60x60m raster (1m pixels): deep fill -1.45 - (-4.0) = 2.55 m; shallow patch in NW corner: -1.45 - (-2.0) = 0.55 m.
	tif := buildGeoTIFF(t, superPool, 60, 60, 402000, 4655600, 1.0, -4.0, 6348,
		&shallowBlock{x0: 2, y0: 2, nx: 4, ny: 4, val: -2.0})
	if _, err := svc.IngestDepthSurvey(ctx, tid, tif, "Survey", "NAVD88", -1.45); err != nil {
		t.Fatalf("IngestDepthSurvey: %v", err)
	}
	if _, err := superPool.Exec(ctx,
		`INSERT INTO mooring_fields (tenant_id, name, geom)
		 SELECT $1, 'Field', ST_Transform(ST_Envelope(ST_Union(rast)::geometry), 4326)
		 FROM depth_raster_tiles WHERE tenant_id = $1`, tid); err != nil {
		t.Fatalf("seed mooring field: %v", err)
	}

	shallowPt := utmTo4326GeoJSON(t, superPool, 402003.0, 4655597.0)
	deepPt := utmTo4326GeoJSON(t, superPool, 402045.0, 4655555.0)

	// 1. Target LOA 20 ft -> default draft = 3.0 ft (~0.914 m) + 0.5 m margin = 1.414 m.
	//    Over shallow patch (0.55 m) -> too_shallow; over 2.55 m water -> valid.
	loa20 := 20.0
	resShallow, err := svc.ValidatePlacement(ctx, tid, shallowPt, spatial.ValidateOptions{VesselLoaFt: &loa20})
	if err != nil {
		t.Fatalf("ValidatePlacement shallow: %v", err)
	}
	if resShallow.Valid || !containsReason(resShallow.Reasons, "too_shallow") {
		t.Fatalf("20ft LOA over 0.55m shallow patch should be too_shallow, got %+v", resShallow)
	}
	resDeep, err := svc.ValidatePlacement(ctx, tid, deepPt, spatial.ValidateOptions{VesselLoaFt: &loa20})
	if err != nil {
		t.Fatalf("ValidatePlacement deep: %v", err)
	}
	if !resDeep.Valid {
		t.Fatalf("20ft LOA over 2.55m deep water should be valid, got %+v", resDeep)
	}

	// 2. Draft override = 8 ft (~2.44 m) + 0.5 m margin = 2.94 m > 2.55 m -> too_shallow even over 2.55m water!
	deepDraft := 8.0
	resDeepOverride, err := svc.ValidatePlacement(ctx, tid, deepPt, spatial.ValidateOptions{
		VesselLoaFt: &loa20,
		DraftFt:     &deepDraft,
	})
	if err != nil {
		t.Fatalf("ValidatePlacement draft override deep: %v", err)
	}
	if resDeepOverride.Valid || !containsReason(resDeepOverride.Reasons, "too_shallow") {
		t.Fatalf("8ft draft override over 2.55m water should be too_shallow, got %+v", resDeepOverride)
	}

	// 3. Draft override = 0 disables the draft check even over the shallow patch.
	zeroDraft := 0.0
	resZeroDraft, err := svc.ValidatePlacement(ctx, tid, shallowPt, spatial.ValidateOptions{
		VesselLoaFt: &loa20,
		DraftFt:     &zeroDraft,
	})
	if err != nil {
		t.Fatalf("ValidatePlacement zero draft: %v", err)
	}
	if containsReason(resZeroDraft.Reasons, "too_shallow") {
		t.Fatalf("draft=0 override should skip too_shallow, got %+v", resZeroDraft)
	}
}

func containsReason(xs []string, target string) bool {
	for _, x := range xs {
		if x == target {
			return true
		}
	}
	return false
}
