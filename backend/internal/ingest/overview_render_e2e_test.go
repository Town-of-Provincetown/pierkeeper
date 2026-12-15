package ingest_test

import (
	"context"
	"math"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/ingest"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/raster"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

func tileForLngLat(lng, lat float64, z int) (x, y int) {
	n := math.Exp2(float64(z))
	x = int((lng + 180) / 360 * n)
	latRad := lat * math.Pi / 180
	y = int((1 - math.Log(math.Tan(latRad)+1/math.Cos(latRad))/math.Pi) / 2 * n)
	return x, y
}

// TestOverviewRenderE2E proves the overview pyramid works end-to-end: ingest a raster big enough
// that a low-zoom render would otherwise union many full-res tiles, then render at a LOW zoom and
// confirm it returns content by reading a COARSE overview level (the render picks it from the
// stored base pixel size) — the fix for the prod 500s.
func TestOverviewRenderE2E(t *testing.T) {
	if !raster.Available() {
		t.Skip("GDAL CLI not available")
	}
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(superPool.Close)
	var tid uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('ovr','Ovr') RETURNING id`).Scan(&tid); err != nil {
		t.Fatal(err)
	}
	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appPool.Close)
	store := db.NewStore(appPool)

	// 6000×6000 @ 0.5 m → ~12×12 full-res windows; overviews shrink it sharply.
	path := makeFilledGeoTIFF(t, 6000, 6000)
	surveyID, err := ingest.IngestSonarWindowed(ctx, store, tid, path, "Ovr", nil)
	if err != nil {
		t.Fatalf("IngestSonarWindowed: %v", err)
	}

	// Tile counts per overview level: coarser levels must have far fewer tiles than full res.
	var fullRes, coarsest int
	_ = superPool.QueryRow(ctx, `SELECT count(*) FROM sonar_raster_tiles WHERE survey_id=$1 AND overview=1`, surveyID).Scan(&fullRes)
	_ = superPool.QueryRow(ctx, `SELECT count(*) FROM sonar_raster_tiles WHERE survey_id=$1 AND overview=64`, surveyID).Scan(&coarsest)
	t.Logf("tiles: overview1=%d overview64=%d", fullRes, coarsest)
	if coarsest == 0 || coarsest >= fullRes {
		t.Fatalf("overview pyramid not coarsening: full=%d coarsest=%d", fullRes, coarsest)
	}

	// Render at a LOW zoom over the raster centroid → must return content (via a coarse level).
	var clng, clat float64
	// The centroid comes from the outlines of the tiles. ST_Union(rast) gives the same point,
	// but it builds the whole 6000×6000 raster in memory: that took minutes, and the system
	// killed the database process for it when other packages ran at the same time.
	if err := superPool.QueryRow(ctx,
		`SELECT ST_X(c), ST_Y(c) FROM (SELECT ST_Transform(ST_Centroid(ST_Envelope(ST_Collect(ST_Envelope(rast)))),4326) c
		   FROM sonar_raster_tiles WHERE tenant_id=$1 AND overview=1) t`, tid).Scan(&clng, &clat); err != nil {
		t.Fatalf("centroid: %v", err)
	}
	svc := spatial.NewService(store)
	for _, z := range []int{14, 16, 18} {
		tx, ty := tileForLngLat(clng, clat, z)
		png, has, err := svc.RenderSonarTile(ctx, tid, z, tx, ty)
		if err != nil {
			t.Fatalf("z%d render error: %v", z, err)
		}
		if !has || len(png) == 0 {
			t.Errorf("z%d: expected content over the raster centroid, got has=%v bytes=%d", z, has, len(png))
		}
	}
}
