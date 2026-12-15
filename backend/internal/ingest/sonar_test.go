package ingest_test

import (
	"context"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/ingest"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/raster"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// makeFilledGeoTIFF creates a w×h 3-band RGB GeoTIFF (EPSG:6348) burned to (200,120,60) via
// gdal_create, or skips if the CLI is missing.
func makeFilledGeoTIFF(t *testing.T, w, h int) string {
	t.Helper()
	if _, err := exec.LookPath("gdal_create"); err != nil {
		t.Skip("gdal_create not on PATH")
	}
	path := filepath.Join(t.TempDir(), "sonar.tif")
	lrx := strconv.FormatFloat(400000+float64(w)*0.5, 'f', -1, 64)
	lry := strconv.FormatFloat(4660000-float64(h)*0.5, 'f', -1, 64)
	cmd := exec.Command("gdal_create", "-q", "-outsize", strconv.Itoa(w), strconv.Itoa(h),
		"-bands", "3", "-a_srs", "EPSG:6348", "-a_ullr", "400000", "4660000", lrx, lry,
		"-burn", "200", "-burn", "120", "-burn", "60", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("gdal_create failed: %v (%s)", err, out)
	}
	return path
}

func TestIngestSonarWindowed(t *testing.T) {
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
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('ingest','Ingest') RETURNING id`).Scan(&tid); err != nil {
		t.Fatal(err)
	}

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appPool.Close)
	store := db.NewStore(appPool)

	// 3000×2400 spans a 2×2 grid of 2048-px windows → exercises the windowing loop.
	path := makeFilledGeoTIFF(t, 3000, 2400)

	var lastDone, lastTotal int
	surveyID, err := ingest.IngestSonarWindowed(ctx, store, tid, path, "Windowed", func(done, total int) {
		lastDone, lastTotal = done, total
	})
	if err != nil {
		t.Fatalf("IngestSonarWindowed: %v", err)
	}
	if surveyID == uuid.Nil {
		t.Fatal("nil survey id")
	}
	// 4 full-res windows (2×2 grid) + 1 window each for the 3 downsampled overview levels
	// (factors 4/16/64 each shrink 3000×2400 below one 2048-px window) = 7.
	if lastTotal != 7 {
		t.Errorf("windows total = %d, want 7 (2×2 full-res + 3 overview levels)", lastTotal)
	}
	if lastDone != lastTotal {
		t.Errorf("progress ended at %d/%d, want done == total", lastDone, lastTotal)
	}

	// The survey is active, with tiles, and is the only one.
	var active bool
	var surveyCount, tileCount int
	if err := superPool.QueryRow(ctx, `SELECT active FROM sonar_surveys WHERE id=$1`, surveyID).Scan(&active); err != nil {
		t.Fatalf("read survey: %v", err)
	}
	if !active {
		t.Error("survey active = false after success, want true")
	}
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM sonar_surveys WHERE tenant_id=$1`, tid).Scan(&surveyCount); err != nil {
		t.Fatal(err)
	}
	if surveyCount != 1 {
		t.Errorf("survey count = %d, want 1", surveyCount)
	}
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM sonar_raster_tiles WHERE survey_id=$1`, surveyID).Scan(&tileCount); err != nil {
		t.Fatal(err)
	}
	if tileCount < 1 {
		t.Errorf("tile count = %d, want >= 1", tileCount)
	}
	// The overview pyramid was built: tiles exist at the full-res level AND coarser levels.
	var overviewLevels int
	if err := superPool.QueryRow(ctx, `SELECT count(DISTINCT overview) FROM sonar_raster_tiles WHERE survey_id=$1`, surveyID).Scan(&overviewLevels); err != nil {
		t.Fatal(err)
	}
	if overviewLevels < 2 {
		t.Errorf("distinct overview levels = %d, want >= 2 (full res + downsampled)", overviewLevels)
	}

	// A re-ingest soft-deletes the prior survey atomically (still exactly one active survey).
	survey2, err := ingest.IngestSonarWindowed(ctx, store, tid, path, "Windowed v2", nil)
	if err != nil {
		t.Fatalf("re-ingest: %v", err)
	}
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM sonar_surveys WHERE tenant_id=$1 AND removed_at IS NULL`, tid).Scan(&surveyCount); err != nil {
		t.Fatal(err)
	}
	if surveyCount != 1 {
		t.Errorf("after re-ingest active survey count = %d, want 1", surveyCount)
	}
	var archivedCount int
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM sonar_surveys WHERE tenant_id=$1 AND removed_at IS NOT NULL`, tid).Scan(&archivedCount); err != nil {
		t.Fatal(err)
	}
	if archivedCount != 1 {
		t.Errorf("after re-ingest archived survey count = %d, want 1", archivedCount)
	}
	if survey2 == surveyID {
		t.Error("re-ingest reused the old survey id, want a new one")
	}

	// A geographic-CRS raster is rejected.
	if _, err := exec.LookPath("gdal_create"); err == nil {
		geo := filepath.Join(t.TempDir(), "geo.tif")
		c := exec.Command("gdal_create", "-q", "-outsize", "100", "100", "-bands", "3",
			"-a_srs", "EPSG:4326", "-a_ullr", "-70.2", "42.1", "-70.1", "42.0", "-burn", "1", geo)
		if out, e := c.CombinedOutput(); e == nil {
			if _, err := ingest.IngestSonarWindowed(ctx, store, tid, geo, "geo", nil); err != ingest.ErrBadRaster {
				t.Errorf("geographic CRS: err = %v, want ErrBadRaster", err)
			}
		} else {
			t.Logf("skip geographic-CRS check: %s", out)
		}
	}
}
