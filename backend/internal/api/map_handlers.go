package api

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// errNoTenant is returned by harbor-admin handlers reached without a resolved tenant
// (unreachable in practice: admin routes require a tenant host + admin identity).
var errNoTenant = errors.New("no tenant in context")

// geomToMap parses a GeoJSON geometry string into the loosely-typed object the
// generated API structs expect.
func geomToMap(geomJSON string) map[string]any {
	var m map[string]any
	_ = json.Unmarshal([]byte(geomJSON), &m)
	return m
}

func f32p(p *float64) *float32 {
	if p == nil {
		return nil
	}
	v := float32(*p)
	return &v
}

func f64p(p *float32) *float64 {
	if p == nil {
		return nil
	}
	v := float64(*p)
	return &v
}

// callerIsAdmin reports whether the request's identity may see owner details.
func callerIsAdmin(ctx context.Context) bool {
	id, ok := auth.IdentityFrom(ctx)
	return ok && (id.IsAdminHere())
}

func (s *Server) GetMap(ctx context.Context, _ GetMapRequestObject) (GetMapResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return GetMap404Response{}, nil
	}
	if !t.AllowsChart() {
		return GetMap403JSONResponse{Message: "Chart is not enabled for this Authority.", Field: fieldPtr("chart")}, nil
	}
	data, err := s.spatial.GetMap(ctx, t.ID, callerIsAdmin(ctx))
	if err != nil {
		return nil, err
	}
	// Round-trip into the generated MapData (matching json tags); geometry objects
	// and FeatureCollections map cleanly into the loosely-typed fields.
	raw, _ := json.Marshal(data)
	var md MapData
	if err := json.Unmarshal(raw, &md); err != nil {
		return nil, err
	}
	if md.CatalogLayers, err = s.mapCatalogLayers(ctx, t.ID); err != nil {
		return nil, err
	}
	return GetMap200JSONResponse(md), nil
}

func (s *Server) ValidateMooring(ctx context.Context, req ValidateMooringRequestObject) (ValidateMooringResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if ok && !t.AllowsChart() {
		return ValidateMooring403JSONResponse{Message: "Chart is not enabled for this Authority.", Field: fieldPtr("chart")}, nil
	}
	if !ok || req.Body == nil {
		msg := spatial.PlacementMessage([]string{"outside_mooring_field"})
		return ValidateMooring200JSONResponse{Valid: false, Reasons: []string{"outside_mooring_field"}, Message: &msg, Field: fieldPtr("point")}, nil
	}
	pointJSON, _ := json.Marshal(req.Body.Point)
	// The chosen vessel (holder-scoped to the owning identity) or vesselLoaFt drives the
	// swing radius. Vessels are global, so any authenticated identity authorizes reading its
	// OWN vessel. An anonymous or foreign request resolves no vessel radius.
	var vesselID, actingIdentity, excludeMooringID *uuid.UUID
	if req.Body.VesselId != nil {
		v := uuid.UUID(*req.Body.VesselId)
		vesselID = &v
	}
	if req.Body.ExcludeMooringId != nil {
		m := uuid.UUID(*req.Body.ExcludeMooringId)
		excludeMooringID = &m
	}
	if id, ok := auth.IdentityFrom(ctx); ok {
		idv := id.IdentityID
		actingIdentity = &idv
	}
	res, err := s.spatial.ValidatePlacement(ctx, t.ID, string(pointJSON), spatial.ValidateOptions{
		VesselID:         vesselID,
		ActingIdentityID: actingIdentity,
		VesselLoaFt:      f64p(req.Body.VesselLoaFt),
		DraftFt:          f64p(req.Body.DraftFt),
		RadiusM:          f64p(req.Body.RadiusM),
		ExcludeMooringID: excludeMooringID,
	})
	if fe, ok := errors.AsType[*spatial.FieldError](err); ok {
		return ValidateMooring400JSONResponse{Message: fe.Message, Field: fieldPtr(fe.Field)}, nil
	}
	if err != nil {
		return nil, err
	}
	return ValidateMooring200JSONResponse{
		Valid:     res.Valid,
		Reasons:   res.Reasons,
		Message:   res.Message,
		Field:     res.Field,
		RadiusM:   f32p(res.RadiusM),
		MinDepthM: f32p(res.MinDepthM),
	}, nil
}

func (s *Server) GetDepthAt(ctx context.Context, req GetDepthAtRequestObject) (GetDepthAtResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return GetDepthAt404Response{}, nil
	}
	if !t.AllowsChart() {
		return GetDepthAt403JSONResponse{Message: "Chart is not enabled for this Authority.", Field: fieldPtr("chart")}, nil
	}
	d, err := s.spatial.DepthAtPoint(ctx, t.ID, float64(req.Params.Lng), float64(req.Params.Lat))
	if err != nil {
		return nil, err
	}
	return GetDepthAt200JSONResponse{DepthM: f32p(d)}, nil
}

// SearchChart returns matching public harbors and visible moorings across all active Authorities.
func (s *Server) SearchChart(ctx context.Context, req SearchChartRequestObject) (SearchChartResponseObject, error) {
	res, err := s.spatial.SearchPublicChart(ctx, req.Params.Q)
	if err != nil {
		return nil, err
	}
	harbors := make([]ChartSearchHarbor, 0, len(res.Harbors))
	for _, h := range res.Harbors {
		harbors = append(harbors, ChartSearchHarbor{
			Id:         openapi_types.UUID(h.ID),
			Name:       h.Name,
			TenantSlug: h.TenantSlug,
			TenantName: h.TenantName,
			State:      h.State,
			Lng:        h.Lng,
			Lat:        h.Lat,
		})
	}
	moorings := make([]ChartSearchMooring, 0, len(res.Moorings))
	for _, m := range res.Moorings {
		moorings = append(moorings, ChartSearchMooring{
			Id:         openapi_types.UUID(m.ID),
			Label:      m.Label,
			Status:     m.Status,
			TenantSlug: m.TenantSlug,
			TenantName: m.TenantName,
			State:      m.State,
			Lng:        m.Lng,
			Lat:        m.Lat,
		})
	}
	return SearchChart200JSONResponse{Harbors: harbors, Moorings: moorings}, nil
}
