package spatial_test

import (
	"bytes"
	"context"
	"errors"
	pngdec "image/png"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// buildRGBGeoTIFF renders a small 3-band 8BUI RGB GeoTIFF in the DB (as superuser, so the GDAL
// drivers are available) and returns the bytes. w×h cells, square pixel `pixel` (north-up)
// anchored at (originX,originY) in `srid`, the three bands filled (r,g,b) with NODATA 0. An
// optional black block sets a rectangle's three bands to 0 (1-based cells) to exercise the
// no-data/black → transparent path.
func buildRGBGeoTIFF(t *testing.T, pool *pgxpool.Pool, w, h int, originX, originY, pixel float64, srid, r, g, b, blackX0, blackY0, blackNX, blackNY int) []byte {
	t.Helper()
	ctx := context.Background()
	rast := `ST_AddBand(ST_AddBand(ST_AddBand(
	           ST_MakeEmptyRaster($1::int,$2::int,$3::float8,$4::float8,$5::float8,-$5::float8,0,0,$6::int),
	           '8BUI'::text,$7::float8,0),
	           '8BUI'::text,$8::float8,0),
	           '8BUI'::text,$9::float8,0)`
	args := []any{w, h, originX, originY, pixel, srid, float64(r), float64(g), float64(b)}
	for dy := range blackNY {
		for dx := range blackNX {
			cx, cy := itoa(len(args)+1), itoa(len(args)+2)
			rast = "ST_SetValue(ST_SetValue(ST_SetValue(" + rast + ",1,$" + cx + "::int,$" + cy + "::int,0::float8),2,$" + cx + "::int,$" + cy + "::int,0::float8),3,$" + cx + "::int,$" + cy + "::int,0::float8)"
			args = append(args, blackX0+dx, blackY0+dy)
		}
	}
	var out []byte
	if err := pool.QueryRow(ctx, "SELECT ST_AsGDALRaster("+rast+", 'GTiff')", args...).Scan(&out); err != nil {
		t.Fatalf("build RGB GeoTIFF: %v", err)
	}
	if len(out) == 0 {
		t.Fatal("build RGB GeoTIFF: empty bytes")
	}
	return out
}

// TestSonarIngestAndRender drives the full sonar pipeline against a real PostGIS: ingest a 3-band
// RGB GeoTIFF, confirm the survey + tiles, render the covering XYZ tile to a valid RGBA PNG (with
// transparent uncovered area + opaque coverage), a far tile → no content, a no-survey tenant → no
// content, and a delete that cascades the tiles.
func TestSonarIngestAndRender(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)

	tid, superPool := seedDepthTenant(t, superDSN, "sonar", "Sonar Harbor")

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appPool.Close)
	svc := spatial.NewService(db.NewStore(appPool))

	// A 40×40 0.5 m RGB raster at a Provincetown UTM origin (SRID 6348), filled (200,120,60) with
	// a 6×6 black block at cells (2..7) to exercise no-data transparency.
	tif := buildRGBGeoTIFF(t, superPool, 40, 40, 402000, 4655600, 0.5, 6348, 200, 120, 60, 2, 2, 6, 6)

	got, err := svc.IngestSonarSurvey(ctx, tid, tif, "Test sonar")
	if err != nil {
		t.Fatalf("IngestSonarSurvey: %v", err)
	}
	if got.SourceSrid != 6348 {
		t.Errorf("SourceSrid = %d, want 6348", got.SourceSrid)
	}
	if got.Name != "Test sonar" {
		t.Errorf("Name = %q, want %q", got.Name, "Test sonar")
	}
	if got.ExtentGeoJSON == "" {
		t.Error("ExtentGeoJSON is empty, want a polygon")
	}

	tileCount := func() int {
		var n int
		if err := superPool.QueryRow(ctx,
			`SELECT count(*) FROM sonar_raster_tiles WHERE survey_id=$1`, got.ID).Scan(&n); err != nil {
			t.Fatalf("count tiles: %v", err)
		}
		return n
	}
	if n := tileCount(); n < 1 {
		t.Fatalf("sonar_raster_tiles has %d rows, want >=1", n)
	}

	// GetSonarSurvey returns it.
	ss, exists, err := svc.GetSonarSurvey(ctx, tid)
	if err != nil {
		t.Fatalf("GetSonarSurvey: %v", err)
	}
	if !exists || ss.ID != got.ID {
		t.Fatalf("GetSonarSurvey exists=%v id=%v, want true %v", exists, ss.ID, got.ID)
	}

	// Covering tile (z=16, from the raster centroid) → a valid RGBA PNG.
	var clng, clat float64
	if err := superPool.QueryRow(ctx,
		`SELECT ST_X(c), ST_Y(c) FROM (
		   SELECT ST_Transform(ST_Centroid(ST_Envelope(ST_Union(rast))),4326) c
		   FROM sonar_raster_tiles WHERE tenant_id=$1) t`, tid).Scan(&clng, &clat); err != nil {
		t.Fatalf("centroid: %v", err)
	}
	const z = 16
	tx, ty := tileForLngLat(clng, clat, z)

	png, hasContent, err := svc.RenderSonarTile(ctx, tid, z, tx, ty)
	if err != nil {
		t.Fatalf("RenderSonarTile (covering): %v", err)
	}
	if !hasContent {
		t.Fatalf("covering tile z=%d x=%d y=%d hasContent=false, want true", z, tx, ty)
	}
	img, err := pngdec.Decode(bytes.NewReader(png))
	if err != nil {
		t.Fatalf("decode PNG: %v", err)
	}
	if img.Bounds().Dx() != 256 || img.Bounds().Dy() != 256 {
		t.Fatalf("PNG size = %dx%d, want 256x256", img.Bounds().Dx(), img.Bounds().Dy())
	}
	var transparent, opaque int
	for yy := range 256 {
		for xx := range 256 {
			_, _, _, a := img.At(xx, yy).RGBA()
			switch a {
			case 0:
				transparent++
			case 0xffff:
				opaque++
			}
		}
	}
	if transparent < 50000 {
		t.Errorf("transparent pixels = %d, want the uncovered majority transparent", transparent)
	}
	if opaque < 1 {
		t.Errorf("opaque pixels = %d, want the covered area opaque", opaque)
	}

	// Far-away tile → no content.
	if _, far, err := svc.RenderSonarTile(ctx, tid, z, tx+50, ty+50); err != nil {
		t.Fatalf("RenderSonarTile (far): %v", err)
	} else if far {
		t.Fatal("far-away tile hasContent=true, want false")
	}

	// A tenant with NO survey → no content.
	tid2, _ := seedDepthTenant(t, superDSN, "sonar-none", "No Sonar Harbor")
	if _, none, err := svc.RenderSonarTile(ctx, tid2, z, tx, ty); err != nil {
		t.Fatalf("RenderSonarTile (no survey): %v", err)
	} else if none {
		t.Fatal("no-survey tenant hasContent=true, want false")
	}

	// Soft delete hides the survey and tiles from active reads while preserving the tiles.
	if err := svc.DeleteSonarSurvey(ctx, tid); err != nil {
		t.Fatalf("DeleteSonarSurvey: %v", err)
	}
	if _, exists, err := svc.GetSonarSurvey(ctx, tid); err != nil {
		t.Fatalf("GetSonarSurvey after delete: %v", err)
	} else if exists {
		t.Fatal("GetSonarSurvey after delete exists=true, want false")
	}
	if _, has, err := svc.RenderSonarTile(ctx, tid, z, tx, ty); err != nil || has {
		t.Fatalf("RenderSonarTile after delete: has=%v err=%v", has, err)
	}
	if n := tileCount(); n < 1 {
		t.Fatalf("sonar_raster_tiles has %d rows after soft delete, want >=1 preserved", n)
	}
	archived, err := svc.ListArchivedSonarSurveys(ctx, tid)
	if err != nil || len(archived) != 1 || archived[0].ID != got.ID {
		t.Fatalf("ListArchivedSonarSurveys = %+v, err=%v", archived, err)
	}
	restored, err := svc.RestoreSonarSurvey(ctx, tid, got.ID)
	if err != nil || restored.ID != got.ID {
		t.Fatalf("RestoreSonarSurvey = %+v, err=%v", restored, err)
	}
	if _, has, err := svc.RenderSonarTile(ctx, tid, z, tx, ty); err != nil || !has {
		t.Fatalf("RenderSonarTile after restore: has=%v err=%v", has, err)
	}
}

// TestSonarIngestRejectsGeographicCRS confirms a geographic (degrees) raster is rejected.
func TestSonarIngestRejectsGeographicCRS(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	tid, superPool := seedDepthTenant(t, superDSN, "sonar-geo", "Sonar Geo Harbor")
	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appPool.Close)
	svc := spatial.NewService(db.NewStore(appPool))

	tif := buildRGBGeoTIFF(t, superPool, 10, 10, -70.18, 41.05, 0.0001, 4326, 200, 120, 60, 0, 0, 0, 0)
	if _, err := svc.IngestSonarSurvey(ctx, tid, tif, "Bad sonar"); err == nil {
		t.Fatal("IngestSonarSurvey accepted a geographic-CRS raster, want ErrBadSurvey")
	} else if !errors.Is(err, spatial.ErrBadSurvey) {
		t.Fatalf("IngestSonarSurvey err = %v, want ErrBadSurvey", err)
	}
}
