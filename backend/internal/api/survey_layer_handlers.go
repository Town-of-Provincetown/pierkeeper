package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
)

// Survey display layers (eelgrass / mooring blocks): import a GeoJSON FeatureCollection,
// read it back, or remove it. JSON bodies → strict handlers. ErrBadKind → 400. Mounted under
// the RequireAdmin group (auth/CSRF enforced there).

// ImportSurveyLayer replaces the tenant's survey features of {kind} with the supplied
// FeatureCollection (CRS-safe ingest in the service), returning the inserted feature count.
func (s *Server) ImportSurveyLayer(ctx context.Context, req ImportSurveyLayerRequestObject) (ImportSurveyLayerResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return ImportSurveyLayer400Response{}, nil
	}
	if req.Body == nil {
		return ImportSurveyLayer400Response{}, nil
	}
	fc, err := json.Marshal(*req.Body)
	if err != nil {
		return ImportSurveyLayer400Response{}, nil
	}
	n, err := s.spatial.IngestSurveyLayer(ctx, tid, req.Kind, fc)
	if err != nil {
		if errors.Is(err, spatial.ErrBadKind) {
			return ImportSurveyLayer400Response{}, nil
		}
		return nil, err
	}
	return ImportSurveyLayer200JSONResponse(SurveyLayerResult{Kind: req.Kind, FeatureCount: n}), nil
}

// GetSurveyLayer returns the tenant's survey display layer of {kind} as a FeatureCollection.
func (s *Server) GetSurveyLayer(ctx context.Context, req GetSurveyLayerRequestObject) (GetSurveyLayerResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return GetSurveyLayer400Response{}, nil
	}
	fc, err := s.spatial.GetSurveyLayer(ctx, tid, req.Kind)
	if err != nil {
		if errors.Is(err, spatial.ErrBadKind) {
			return GetSurveyLayer400Response{}, nil
		}
		return nil, err
	}
	return GetSurveyLayer200JSONResponse(fc.AsMap()), nil
}

// DeleteSurveyLayer removes the tenant's survey display layer of {kind}.
func (s *Server) DeleteSurveyLayer(ctx context.Context, req DeleteSurveyLayerRequestObject) (DeleteSurveyLayerResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return DeleteSurveyLayer400Response{}, nil
	}
	if err := s.spatial.DeleteSurveyLayer(ctx, tid, req.Kind); err != nil {
		if errors.Is(err, spatial.ErrBadKind) {
			return DeleteSurveyLayer400Response{}, nil
		}
		return nil, err
	}
	return DeleteSurveyLayer204Response{}, nil
}

// ListArchivedSurveyLayers returns grouped soft-deleted survey display layer snapshots.
func (s *Server) ListArchivedSurveyLayers(ctx context.Context, _ ListArchivedSurveyLayersRequestObject) (ListArchivedSurveyLayersResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	rows, err := s.spatial.ListArchivedSurveyLayers(ctx, tid)
	if err != nil {
		slog.ErrorContext(ctx, "api: list archived survey layers", "err", err)
		return nil, err
	}
	out := make([]ArchivedSurveyLayer, 0, len(rows))
	for _, r := range rows {
		out = append(out, ArchivedSurveyLayer{
			Kind:         r.Kind,
			FeatureCount: r.FeatureCount,
			RemovedAt:    r.RemovedAt,
		})
	}
	return ListArchivedSurveyLayers200JSONResponse(out), nil
}

// RestoreSurveyLayer restores an archived survey display layer snapshot of {kind}.
func (s *Server) RestoreSurveyLayer(ctx context.Context, req RestoreSurveyLayerRequestObject) (RestoreSurveyLayerResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	var removedAt *time.Time
	if req.Body != nil {
		removedAt = req.Body.RemovedAt
	}
	n, err := s.spatial.RestoreSurveyLayer(ctx, tid, req.Kind, removedAt)
	if errors.Is(err, spatial.ErrBadKind) {
		return RestoreSurveyLayer400Response{}, nil
	}
	if errors.Is(err, spatial.ErrSurveyLayerNotFound) {
		return RestoreSurveyLayer404JSONResponse{Message: "We did not find an archived survey layer to restore."}, nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: restore survey layer", "err", err)
		return nil, err
	}
	return RestoreSurveyLayer200JSONResponse(SurveyLayerResult{Kind: req.Kind, FeatureCount: n}), nil
}
