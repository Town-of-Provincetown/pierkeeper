package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/ingest"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// maxSonarUploadBytes caps an uploaded sonar GeoTIFF at 512 MB (parse + Content-Length guard).
// The HF Provincetown mosaic is ~351 MB at full-res; 512 MB leaves headroom. The upload is
// STREAMED to durable staging (memory flat, disk-backed) and ingested asynchronously in windows,
// so the server no longer holds the whole raster in memory.
const maxSonarUploadBytes = 512 << 20

// sonarSurveyToAPI maps the spatial DTO to the generated SonarSurvey response shape (extent
// string → GeoJSON object).
func sonarSurveyToAPI(ss spatial.SonarSurvey) SonarSurvey {
	out := SonarSurvey{
		Id:         openapi_types.UUID(ss.ID),
		Name:       ss.Name,
		SourceSrid: ss.SourceSrid,
		CreatedAt:  ss.CreatedAt,
		RemovedAt:  ss.RemovedAt,
	}
	if ss.ExtentGeoJSON != "" {
		var m map[string]any
		if json.Unmarshal([]byte(ss.ExtentGeoJSON), &m) == nil {
			out.ExtentGeoJson = &m
		}
	}
	return out
}

// ingestJobToAPI maps the ingest Job DTO to the generated IngestJob response shape.
func ingestJobToAPI(j ingest.Job) IngestJob {
	out := IngestJob{
		Id:           openapi_types.UUID(j.ID),
		Kind:         j.Kind,
		Status:       IngestJobStatus(j.Status),
		WindowsTotal: j.WindowsTotal,
		WindowsDone:  j.WindowsDone,
		Error:        j.Error,
		CreatedAt:    j.CreatedAt,
		UpdatedAt:    j.UpdatedAt,
	}
	if j.SurveyID != nil {
		id := openapi_types.UUID(*j.SurveyID)
		out.SurveyId = &id
	}
	return out
}

// handleSonarSurveyUpload STREAMS a side-scan sonar RGB GeoTIFF straight to durable staging and
// enqueues a background windowed-ingest job, returning the job (202) immediately. A PLAIN chi
// handler (hand-mounted, NOT the generated strict handler). Mounted under RequireAdmin, so
// auth/CSRF are already enforced.
//
// It reads the multipart body with MultipartReader (NOT ParseMultipartForm): the file part is
// piped directly into the Store (→ S3 multipart upload), so a multi-hundred-MB upload never
// buffers to the container's small ephemeral disk OR to server memory. The web sends the `name`
// field BEFORE the file so it's known by the time we stream (a file-first body still uploads, just
// with an empty name).
func (s *Server) handleSonarSurveyUpload(w http.ResponseWriter, r *http.Request) {
	tid, ok := adminTenant(r.Context())
	if !ok {
		http.Error(w, "no tenant", http.StatusNotFound)
		return
	}
	if r.ContentLength > maxSonarUploadBytes {
		http.Error(w, "file too large", http.StatusRequestEntityTooLarge)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxSonarUploadBytes)

	mr, err := r.MultipartReader()
	if err != nil {
		http.Error(w, "invalid multipart form", http.StatusBadRequest)
		return
	}

	name := ""
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
				http.Error(w, "file too large", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "invalid multipart form", http.StatusBadRequest)
			return
		}

		switch part.FormName() {
		case "name":
			buf, _ := io.ReadAll(io.LimitReader(part, 1<<20))
			name = strings.TrimSpace(string(buf))
			part.Close()
		case "file":
			// Stream the part straight into staging (size unknown → S3 streaming multipart).
			jobID, err := s.ingest.EnqueueSonar(r.Context(), tid, name, part, -1)
			part.Close()
			if err != nil {
				if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
					http.Error(w, "file too large", http.StatusRequestEntityTooLarge)
					return
				}
				slog.ErrorContext(r.Context(), "sonar upload: stage failed", "detail", fmt.Sprintf("sonar upload: stage failed (tenant %s)", tid), "err", err)
				http.Error(w, "could not stage upload", http.StatusInternalServerError)
				return
			}
			job, _, err := s.ingest.GetJob(r.Context(), tid, jobID)
			if err != nil {
				http.Error(w, "could not read job", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(ingestJobToAPI(job))
			return
		default:
			part.Close()
		}
	}

	http.Error(w, "missing file", http.StatusBadRequest)
}

// GetSonarJob (strict) returns the tenant's most recent sonar ingest job, or 404 when none — the
// upload panel polls it for progress + completion.
func (s *Server) GetSonarJob(ctx context.Context, _ GetSonarJobRequestObject) (GetSonarJobResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return GetSonarJob404Response{}, nil
	}
	job, exists, err := s.ingest.GetLatestSonarJob(ctx, tid)
	if err != nil {
		return nil, err
	}
	if !exists {
		return GetSonarJob404Response{}, nil
	}
	return GetSonarJob200JSONResponse(ingestJobToAPI(job)), nil
}

// GetSonarSurvey (strict) returns the tenant's active sonar survey, or 404 when none.
func (s *Server) GetSonarSurvey(ctx context.Context, _ GetSonarSurveyRequestObject) (GetSonarSurveyResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return GetSonarSurvey404Response{}, nil
	}
	ss, exists, err := s.spatial.GetSonarSurvey(ctx, tid)
	if err != nil {
		return nil, err
	}
	if !exists {
		return GetSonarSurvey404Response{}, nil
	}
	return GetSonarSurvey200JSONResponse(sonarSurveyToAPI(ss)), nil
}

// DeleteSonarSurvey (strict) removes the tenant's sonar survey (cascades its raster tiles).
func (s *Server) DeleteSonarSurvey(ctx context.Context, _ DeleteSonarSurveyRequestObject) (DeleteSonarSurveyResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	if err := s.spatial.DeleteSonarSurvey(ctx, tid); err != nil {
		return nil, err
	}
	s.clearSonarTileCache(tid)
	return DeleteSonarSurvey204Response{}, nil
}

// ListArchivedSonarSurveys (strict) returns archived sonar surveys for the tenant.
func (s *Server) ListArchivedSonarSurveys(ctx context.Context, _ ListArchivedSonarSurveysRequestObject) (ListArchivedSonarSurveysResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	rows, err := s.spatial.ListArchivedSonarSurveys(ctx, tid)
	if err != nil {
		slog.ErrorContext(ctx, "api: list archived sonar surveys", "err", err)
		return nil, err
	}
	out := make([]SonarSurvey, 0, len(rows))
	for _, ss := range rows {
		out = append(out, sonarSurveyToAPI(ss))
	}
	return ListArchivedSonarSurveys200JSONResponse(out), nil
}

// RestoreSonarSurvey (strict) restores an archived sonar survey and clears cached sonar tiles.
func (s *Server) RestoreSonarSurvey(ctx context.Context, req RestoreSonarSurveyRequestObject) (RestoreSonarSurveyResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	ss, err := s.spatial.RestoreSonarSurvey(ctx, tid, uuid.UUID(req.Id))
	if errors.Is(err, spatial.ErrSonarSurveyNotFound) {
		return RestoreSonarSurvey404JSONResponse{Message: "We did not find that archived sonar survey."}, nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: restore sonar survey", "err", err)
		return nil, err
	}
	s.clearSonarTileCache(tid)
	return RestoreSonarSurvey200JSONResponse(sonarSurveyToAPI(ss)), nil
}

// UploadSonarSurvey satisfies the generated StrictServerInterface, but is NOT mounted — the
// hand-mounted handleSonarSurveyUpload wins on POST /admin/sonar-survey (see router.go).
func (s *Server) UploadSonarSurvey(_ context.Context, _ UploadSonarSurveyRequestObject) (UploadSonarSurveyResponseObject, error) {
	return UploadSonarSurvey400Response{}, nil
}

// handleSonarTile serves one RGBA XYZ PNG tile for the resolved tenant's sonar survey. PUBLIC
// (tenant required) and hand-mounted (binary image/png) — the generated strict GetSonarTile is
// intentionally NOT mounted. Mirrors handleDepthTile: 404 when no tenant; 204 when the tile is
// outside coverage (or there is no survey); else 200 image/png with a 1-hour browser cache.
func (s *Server) handleSonarTile(w http.ResponseWriter, r *http.Request) {
	t, ok := tenancy.FromContext(r.Context())
	if !ok {
		http.Error(w, "no tenant", http.StatusNotFound)
		return
	}

	z, zok := atoiParam(chi.URLParam(r, "z"))
	x, xok := atoiParam(chi.URLParam(r, "x"))
	yRaw := strings.TrimSuffix(chi.URLParam(r, "y"), ".png")
	y, yok := atoiParam(yRaw)
	if !zok || !xok || !yok {
		http.Error(w, "bad tile coordinates", http.StatusBadRequest)
		return
	}

	key := tileKey(t.ID, "sonar", z, x, y)
	if cached, hit := s.tileCache.get(key); hit {
		writeTile(w, cached)
		return
	}

	png, hasContent, err := s.spatial.RenderSonarTile(r.Context(), t.ID, z, x, y)
	if err != nil {
		http.Error(w, "tile render failed", http.StatusInternalServerError)
		return
	}
	if !hasContent {
		s.tileCache.put(key, nil) // memoize the 204
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.tileCache.put(key, png)
	writeTile(w, png)
}

// GetSonarTile satisfies the generated StrictServerInterface but is NOT mounted — the hand-mounted
// handleSonarTile wins on GET /map/sonar-tiles/{z}/{x}/{y} (see router.go).
func (s *Server) GetSonarTile(_ context.Context, _ GetSonarTileRequestObject) (GetSonarTileResponseObject, error) {
	return GetSonarTile404Response{}, nil
}
