package spatial_test

import (
	"bytes"
	"context"
	"fmt"
	"image/png"
	"math"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// assertDepthPNG decodes a rendered depth tile and checks it is 256×256 with ≥1 opaque pixel.
func assertDepthPNG(data []byte) error {
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return err
	}
	b := img.Bounds()
	if b.Dx() != 256 || b.Dy() != 256 {
		return fmt.Errorf("bounds %v, want 256x256", b)
	}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if _, _, _, a := img.At(x, y).RGBA(); a>>8 == 255 {
				return nil // found an opaque (covered) pixel
			}
		}
	}
	return fmt.Errorf("no opaque pixel — tile rendered empty")
}

// tileForLngLat computes the XYZ (web-mercator) tile column/row containing a lng/lat at zoom z.
func tileForLngLat(lng, lat float64, z int) (x, y int) {
	n := math.Exp2(float64(z))
	x = int((lng + 180.0) / 360.0 * n)
	latRad := lat * math.Pi / 180.0
	y = int((1.0 - math.Asinh(math.Tan(latRad))/math.Pi) / 2.0 * n)
	return x, y
}

// TestRenderDepthTile drives the server-rendered depth tiles against a real PostGIS: it ingests
// a fixture bathymetry survey, then renders the XYZ tile covering the survey's centroid (a valid
// 256×256 PNG), a far-away tile (no content), and a no-survey tenant (no content).
func TestRenderDepthTile(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)

	tid, superPool := seedDepthTenant(t, superDSN, "depth-tile", "Depth Tile Harbor")

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appPool.Close)
	svc := spatial.NewService(db.NewStore(appPool))

	// A 20×20 0.5 m raster at a Provincetown UTM origin (SRID 6348, NAVD88 elevations), deep
	// fill with a shallow block — the same fixture the validation tests use.
	const offset = -1.45
	tif := buildGeoTIFF(t, superPool, 20, 20, 402000, 4655600, 0.5, -6.0, 6348,
		&shallowBlock{x0: 2, y0: 2, nx: 4, ny: 4, val: -2.0})
	if _, err := svc.IngestDepthSurvey(ctx, tid, tif, "Survey", "NAVD88", offset); err != nil {
		t.Fatalf("IngestDepthSurvey: %v", err)
	}

	// Centroid of the survey extent in 4326 → the covering XYZ tile at z=16.
	var clng, clat float64
	if err := superPool.QueryRow(ctx,
		`SELECT ST_X(c), ST_Y(c) FROM (
		   SELECT ST_Transform(ST_Centroid(ST_Envelope(ST_Union(rast))),4326) c
		   FROM depth_raster_tiles WHERE tenant_id=$1) t`, tid).Scan(&clng, &clat); err != nil {
		t.Fatalf("centroid: %v", err)
	}
	const z = 16
	tx, ty := tileForLngLat(clng, clat, z)

	// --- covering tile → content, a valid 256×256 PNG ---
	png, hasContent, err := svc.RenderDepthTile(ctx, tid, z, tx, ty)
	if err != nil {
		t.Fatalf("RenderDepthTile (covering): %v", err)
	}
	if !hasContent {
		t.Fatalf("covering tile z=%d x=%d y=%d (centroid %.5f,%.5f) hasContent=false, want true", z, tx, ty, clng, clat)
	}
	if len(png) < 100 {
		t.Fatalf("covering tile PNG length = %d, want > 100", len(png))
	}
	// PNG signature: \x89PNG\r\n\x1a\n
	wantSig := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}
	if len(png) < len(wantSig) {
		t.Fatalf("PNG too short for a signature: %d bytes", len(png))
	}
	for i, b := range wantSig {
		if png[i] != b {
			t.Fatalf("PNG signature byte %d = %#x, want %#x", i, png[i], b)
		}
	}

	// Decode it: a 256×256 image with at least one opaque (data-covered) pixel — the Go
	// compositor (color ramp + hillshade + crosshatch) ran over the resampled elevation grid.
	if err := assertDepthPNG(png); err != nil {
		t.Fatalf("covering tile PNG: %v", err)
	}

	// --- far-away tile → no content ---
	_, far, err := svc.RenderDepthTile(ctx, tid, z, tx+50, ty+50)
	if err != nil {
		t.Fatalf("RenderDepthTile (far): %v", err)
	}
	if far {
		t.Fatalf("far-away tile hasContent=true, want false")
	}

	// --- a tenant with NO survey → no content ---
	tid2, _ := seedDepthTenant(t, superDSN, "depth-tile-none", "No Survey Tile Harbor")
	_, none, err := svc.RenderDepthTile(ctx, tid2, z, tx, ty)
	if err != nil {
		t.Fatalf("RenderDepthTile (no survey): %v", err)
	}
	if none {
		t.Fatalf("no-survey tenant hasContent=true, want false")
	}
}
