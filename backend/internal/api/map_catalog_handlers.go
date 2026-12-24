package api

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/mapcatalogs"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// MapCatalogs gives the service of the public data catalogs. The server runs its refresh.
func (s *Server) MapCatalogs() *mapcatalogs.Service { return s.mapCatalogs }

// mapCatalogActor is the signed-in person. During impersonation it is the real one.
func mapCatalogActor(ctx context.Context) mapcatalogs.Actor {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return mapcatalogs.Actor{}
	}
	return mapcatalogs.Actor{UserID: id.RealUserID(), IdentityID: id.RealIdentityID(), Email: id.RealEmail()}
}

func mapCatalogOut(c mapcatalogs.Catalog) MapCatalog {
	titles := make([]string, 0, len(c.Layers))
	for _, l := range c.Layers {
		titles = append(titles, l.Title)
	}
	return MapCatalog{Id: c.ID, Url: c.URL, Title: c.Title, Layers: titles, CheckedAt: c.CheckedAt, CheckError: c.CheckError}
}

// catalogLayerOut converts a layer through its JSON, which has the same names as the API type.
func catalogLayerOut(c mapcatalogs.Choice) (CatalogLayer, error) {
	raw, err := json.Marshal(c.Layer)
	if err != nil {
		return CatalogLayer{}, err
	}
	var out CatalogLayer
	err = json.Unmarshal(raw, &out)
	out.CatalogId, out.CatalogTitle = c.CatalogID, c.CatalogTitle
	return out, err
}

func (s *Server) ListMapCatalogs(ctx context.Context, _ ListMapCatalogsRequestObject) (ListMapCatalogsResponseObject, error) {
	rows, err := s.mapCatalogs.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make(ListMapCatalogs200JSONResponse, 0, len(rows))
	for _, c := range rows {
		out = append(out, mapCatalogOut(c))
	}
	return out, nil
}

func (s *Server) ApproveMapCatalog(ctx context.Context, req ApproveMapCatalogRequestObject) (ApproveMapCatalogResponseObject, error) {
	if req.Body == nil {
		return ApproveMapCatalog400JSONResponse{Message: "Enter the address of a catalog.", Field: fieldPtr("url")}, nil
	}
	c, err := s.mapCatalogs.Approve(ctx, req.Body.Url, mapCatalogActor(ctx))
	var bad *mapcatalogs.ListError
	switch {
	case errors.As(err, &bad):
		return ApproveMapCatalog400JSONResponse{Message: bad.Msg, Field: fieldPtr("url")}, nil
	case errors.Is(err, mapcatalogs.ErrDuplicate):
		return ApproveMapCatalog409JSONResponse{Message: "This catalog is already approved.", Field: fieldPtr("url")}, nil
	case err != nil:
		return nil, err
	}
	return ApproveMapCatalog200JSONResponse(mapCatalogOut(c)), nil
}

func (s *Server) RemoveMapCatalog(ctx context.Context, req RemoveMapCatalogRequestObject) (RemoveMapCatalogResponseObject, error) {
	err := s.mapCatalogs.Remove(ctx, req.Id, mapCatalogActor(ctx))
	if errors.Is(err, mapcatalogs.ErrNotFound) {
		return RemoveMapCatalog404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	return RemoveMapCatalog204Response{}, nil
}

func (s *Server) ListCatalogLayers(ctx context.Context, _ ListCatalogLayersRequestObject) (ListCatalogLayersResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return nil, errNoTenant
	}
	choices, err := s.mapCatalogs.Choices(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	out := make(ListCatalogLayers200JSONResponse, 0, len(choices))
	if len(choices) == 0 {
		return out, nil
	}
	m, err := s.spatial.GetMap(ctx, t.ID, false)
	if err != nil {
		return nil, err
	}
	for _, c := range choices {
		l, err := catalogLayerOut(c)
		if err != nil {
			return nil, err
		}
		covers := m.Settings.CenterLng == nil || m.Settings.CenterLat == nil || c.Layer.Covers(*m.Settings.CenterLng, *m.Settings.CenterLat)
		out = append(out, CatalogLayerChoice{Layer: l, Selected: c.Selected, CoversHarbor: covers})
	}
	return out, nil
}

func (s *Server) ChooseCatalogLayer(ctx context.Context, req ChooseCatalogLayerRequestObject) (ChooseCatalogLayerResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok || req.Body == nil {
		return nil, errNoTenant
	}
	err := s.mapCatalogs.Choose(ctx, t.ID, req.CatalogId, req.LayerId, req.Body.Selected, mapCatalogActor(ctx))
	if errors.Is(err, mapcatalogs.ErrNotFound) {
		return ChooseCatalogLayer404JSONResponse{Message: "The catalog does not have this layer now. Load the page again."}, nil
	}
	if err != nil {
		return nil, err
	}
	return ChooseCatalogLayer204Response{}, nil
}

// mapCatalogLayers gives the chosen layers for GET /map, or nil when there are none.
func (s *Server) mapCatalogLayers(ctx context.Context, tid uuid.UUID) (*[]CatalogLayer, error) {
	choices, err := s.mapCatalogs.Choices(ctx, tid)
	if err != nil {
		return nil, err
	}
	var out []CatalogLayer
	for _, c := range choices {
		if !c.Selected {
			continue
		}
		l, err := catalogLayerOut(c)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	if out == nil {
		return nil, nil
	}
	return &out, nil
}
