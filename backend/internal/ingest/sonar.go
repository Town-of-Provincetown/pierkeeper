// Package ingest runs the async, windowed raster ingest: a background worker claims ingest_jobs,
// pulls the staged upload, and ingests it into Postgres in memory-flat spatial windows via GDAL —
// so neither the server nor the DB ever holds the whole (multi-GB) raster.
package ingest

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/raster"
)

// ErrBadRaster is returned when the uploaded file isn't a usable projected/metric raster.
var ErrBadRaster = errors.New("unusable raster: needs a projected (metric) CRS")

// windowPx is the source-pixel size of each ingest window. A 2048² RGB window is ~12 MB — small
// enough to keep both the gdal_translate read and the per-window ST_Tile flat in memory.
const windowPx = 2048

// sonarOverviewFactors is the overview pyramid the ingest builds: full resolution (1) plus three
// downsampled levels. A low-zoom render reads a coarse level (far fewer native tiles to union), so
// rendering scales to a large mosaic instead of timing out / OOMing on full-res. The render picks
// the level by zoom (spatial.chooseSonarOverview).
var sonarOverviewFactors = []int{1, 4, 16, 64}

// sonarLevel is one pyramid level's source: a local GeoTIFF path + its overview factor + pixel size.
type sonarLevel struct {
	path     string
	overview int
	width    int
	height   int
}

// IngestSonarWindowed ingests a local GeoTIFF as the tenant's sonar survey: it builds an overview
// pyramid (full res + downsampled copies via GDAL) and tiles every level in windows (constant
// memory) into sonar_raster_tiles, tagged by overview factor. The survey is built INACTIVE and
// flipped active only on full success, so the map never shows a partial backdrop. onProgress
// (optional) reports (windowsDone, windowsTotal) across ALL levels for the job's progress bar.
// Returns the new survey id; on failure the partial inactive survey is cleaned up and the prior
// active one stays.
func IngestSonarWindowed(ctx context.Context, store *db.Store, tenantID uuid.UUID, localPath, name string, onProgress func(done, total int)) (uuid.UUID, error) {
	info, err := raster.GDALInfo(ctx, localPath)
	if err != nil {
		return uuid.Nil, err
	}
	if !info.Projected || info.EPSG == 0 || info.Bands < 1 {
		return uuid.Nil, ErrBadRaster
	}

	// Build the pyramid levels: full res + each downsampled overview (to a temp file). Skip a
	// factor that would reduce the raster below one pixel.
	levels := []sonarLevel{{path: localPath, overview: 1, width: info.Width, height: info.Height}}
	var tempFiles []string
	defer func() {
		for _, f := range tempFiles {
			_ = os.Remove(f)
		}
	}()
	for _, f := range sonarOverviewFactors {
		if f == 1 || info.Width/f < 1 || info.Height/f < 1 {
			continue
		}
		tmp, e := os.CreateTemp("", fmt.Sprintf("sonar-ov%d-*.tif", f))
		if e != nil {
			return uuid.Nil, e
		}
		tmp.Close()
		tempFiles = append(tempFiles, tmp.Name())
		if e := raster.Downsample(ctx, localPath, tmp.Name(), f); e != nil {
			return uuid.Nil, fmt.Errorf("overview x%d: %w", f, e)
		}
		oi, e := raster.GDALInfo(ctx, tmp.Name())
		if e != nil {
			return uuid.Nil, e
		}
		levels = append(levels, sonarLevel{path: tmp.Name(), overview: f, width: oi.Width, height: oi.Height})
	}

	// Window grid across all levels (clamped at the right/bottom edges); total drives progress.
	type win struct {
		path       string
		overview   int
		x, y, w, h int
	}
	var wins []win
	for _, lv := range levels {
		for y := 0; y < lv.height; y += windowPx {
			h := windowPx
			if y+h > lv.height {
				h = lv.height - y
			}
			for x := 0; x < lv.width; x += windowPx {
				w := windowPx
				if x+w > lv.width {
					w = lv.width - x
				}
				wins = append(wins, win{lv.path, lv.overview, x, y, w, h})
			}
		}
	}
	total := len(wins)
	if onProgress != nil {
		onProgress(0, total)
	}

	// Create the (inactive) survey row, recording the full-res pixel size for render-time overview
	// selection. Clear any leftover inactive survey from a prior failed run first; the current
	// active survey stays visible during this ingest.
	var surveyID uuid.UUID
	if err := store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		if e := q.DeleteInactiveSonarSurveys(ctx); e != nil {
			return e
		}
		row, e := q.InsertSonarSurveyInactive(ctx, gen.InsertSonarSurveyInactiveParams{
			TenantID: tenantID, Name: name, SourceSrid: int32(info.EPSG),
			Extent: info.WGS84ExtentJSON, BasePixelSizeM: info.PixelSizeM,
		})
		if e != nil {
			return e
		}
		surveyID = row.ID
		return nil
	}); err != nil {
		return uuid.Nil, err
	}

	// Tile each window into the survey at its overview level, one tx per window (flat memory +
	// visible progress).
	if err := func() error {
		for i, wn := range wins {
			blob, e := raster.Window(ctx, wn.path, wn.x, wn.y, wn.w, wn.h)
			if e != nil {
				return fmt.Errorf("window %d/%d: %w", i+1, total, e)
			}
			if e := store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
				return q.TileSonarSurvey(ctx, gen.TileSonarSurveyParams{
					TenantID: tenantID, SurveyID: surveyID, Data: blob, Overview: int32(wn.overview),
				})
			}); e != nil {
				return fmt.Errorf("tile window %d/%d: %w", i+1, total, e)
			}
			if onProgress != nil {
				onProgress(i+1, total)
			}
		}
		// Success: drop every other survey (the prior active one) and flip this one active.
		return store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
			if e := q.DeleteSonarSurveysExcept(ctx, surveyID); e != nil {
				return e
			}
			return q.ActivateSonarSurvey(ctx, surveyID)
		})
	}(); err != nil {
		// Clean up the partial inactive survey; the prior active survey is untouched.
		_ = store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
			return q.DeleteSonarSurveyByID(ctx, surveyID)
		})
		return uuid.Nil, err
	}

	return surveyID, nil
}
