package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
)

// maxDepthUploadBytes caps an uploaded bathymetry GeoTIFF at 256 MB (parse + Content-Length
// guard) so a giant upload can't exhaust memory before ingest.
const maxDepthUploadBytes = 256 << 20

// depthSurveyToAPI maps the spatial DTO to the generated DepthSurvey response shape (extent
// string → GeoJSON object).
func depthSurveyToAPI(ds spatial.DepthSurvey) DepthSurvey {
	out := DepthSurvey{
		Id:              openapi_types.UUID(ds.ID),
		Name:            ds.Name,
		Srid:            ds.SourceSrid,
		VerticalDatum:   ds.VerticalDatum,
		LowWaterOffsetM: float32(ds.LowWaterOffsetM),
		PixelSizeM:      float32(ds.PixelSizeM),
		MinDepthM:       float32(ds.MinDepthM),
		MaxDepthM:       float32(ds.MaxDepthM),
		CreatedAt:       ds.CreatedAt,
		RemovedAt:       ds.RemovedAt,
	}
	if ds.ExtentGeoJSON != "" {
		var m map[string]any
		if json.Unmarshal([]byte(ds.ExtentGeoJSON), &m) == nil {
			out.Extent = &m
		}
	}
	return out
}

// handleDepthSurveyUpload ingests a bathymetry GeoTIFF as the tenant's depth survey. It is a
// PLAIN chi handler (hand-mounted, NOT the generated strict handler) because oapi-codegen
// models the multipart body as a raw *multipart.Reader — parsing the file + form fields by
// hand is clearer. Mounted under the RequireAdmin group, so auth/CSRF are already enforced.
func (s *Server) handleDepthSurveyUpload(w http.ResponseWriter, r *http.Request) {
	tid, ok := adminTenant(r.Context())
	if !ok {
		http.Error(w, "no tenant", http.StatusNotFound)
		return
	}
	// Reject an oversized upload before buffering it.
	if r.ContentLength > maxDepthUploadBytes {
		http.Error(w, "file too large", http.StatusRequestEntityTooLarge)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxDepthUploadBytes)
	if err := r.ParseMultipartForm(maxDepthUploadBytes); err != nil { // #nosec G120 -- the body is capped by MaxBytesReader above
		// MaxBytesReader trips here when the body exceeds the cap.
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			http.Error(w, "file too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "invalid multipart form", http.StatusBadRequest)
		return
	}

	file, _, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "missing file", http.StatusBadRequest)
		return
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil {
		http.Error(w, "could not read file", http.StatusBadRequest)
		return
	}

	name := r.FormValue("name")
	verticalDatum := r.FormValue("verticalDatum")
	lowWaterOffsetM := 0.0
	if v := r.FormValue("lowWaterOffsetM"); v != "" {
		f, perr := strconv.ParseFloat(v, 64)
		if perr != nil {
			http.Error(w, "invalid lowWaterOffsetM", http.StatusBadRequest)
			return
		}
		lowWaterOffsetM = f
	}

	ds, err := s.spatial.IngestDepthSurvey(r.Context(), tid, data, name, verticalDatum, lowWaterOffsetM)
	if err != nil {
		if errors.Is(err, spatial.ErrBadSurvey) {
			http.Error(w, "unusable raster: needs a projected/metric CRS", http.StatusBadRequest)
			return
		}
		http.Error(w, "ingest failed", http.StatusInternalServerError)
		return
	}

	// A new survey replaces the prior raster — drop any cached tiles so the next request
	// re-renders against the fresh bathymetry.
	s.clearDepthTileCache(tid)

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(depthSurveyToAPI(ds))
}

// GetDepthSurvey (strict) returns the tenant's active survey, or 404 when none.
func (s *Server) GetDepthSurvey(ctx context.Context, _ GetDepthSurveyRequestObject) (GetDepthSurveyResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return GetDepthSurvey404Response{}, nil
	}
	ds, exists, err := s.spatial.GetDepthSurvey(ctx, tid)
	if err != nil {
		return nil, err
	}
	if !exists {
		return GetDepthSurvey404Response{}, nil
	}
	return GetDepthSurvey200JSONResponse(depthSurveyToAPI(ds)), nil
}

// DeleteDepthSurvey (strict) removes the tenant's survey (cascades its raster tiles).
func (s *Server) DeleteDepthSurvey(ctx context.Context, _ DeleteDepthSurveyRequestObject) (DeleteDepthSurveyResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	if err := s.spatial.DeleteDepthSurvey(ctx, tid); err != nil {
		return nil, err
	}
	// Drop the tenant's cached tiles — the survey (and its rasters) are gone.
	s.clearDepthTileCache(tid)
	return DeleteDepthSurvey204Response{}, nil
}

// ListArchivedDepthSurveys (strict) returns archived depth surveys for the tenant.
func (s *Server) ListArchivedDepthSurveys(ctx context.Context, _ ListArchivedDepthSurveysRequestObject) (ListArchivedDepthSurveysResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	rows, err := s.spatial.ListArchivedDepthSurveys(ctx, tid)
	if err != nil {
		slog.ErrorContext(ctx, "api: list archived depth surveys", "err", err)
		return nil, err
	}
	out := make([]DepthSurvey, 0, len(rows))
	for _, ds := range rows {
		out = append(out, depthSurveyToAPI(ds))
	}
	return ListArchivedDepthSurveys200JSONResponse(out), nil
}

// RestoreDepthSurvey (strict) restores an archived depth survey and clears cached depth tiles.
func (s *Server) RestoreDepthSurvey(ctx context.Context, req RestoreDepthSurveyRequestObject) (RestoreDepthSurveyResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	ds, err := s.spatial.RestoreDepthSurvey(ctx, tid, uuid.UUID(req.Id))
	if errors.Is(err, spatial.ErrDepthSurveyNotFound) {
		return RestoreDepthSurvey404JSONResponse{Message: "We did not find that archived depth survey."}, nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: restore depth survey", "err", err)
		return nil, err
	}
	s.clearDepthTileCache(tid)
	return RestoreDepthSurvey200JSONResponse(depthSurveyToAPI(ds)), nil
}

// UploadDepthSurvey satisfies the generated StrictServerInterface, but is NOT mounted — the
// hand-mounted handleDepthSurveyUpload wins on POST /admin/depth-survey (see router.go). The
// strict signature models the body as a raw *multipart.Reader, which we sidestep.
func (s *Server) UploadDepthSurvey(_ context.Context, _ UploadDepthSurveyRequestObject) (UploadDepthSurveyResponseObject, error) {
	return UploadDepthSurvey400Response{}, nil
}
