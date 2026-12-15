package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

func marshalGeom(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// marshalGeomPtr marshals an optional GeoJSON object for a partial update: nil in →
// nil out (the column is left unchanged via COALESCE).
func marshalGeomPtr(v *map[string]any) *string {
	if v == nil {
		return nil
	}
	s := marshalGeom(*v)
	return &s
}

func strOrEmpty(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// tenantID returns the resolved tenant for harbor-admin routes (admins act on their
// own tenant at the tenant host). Returns false in platform context.
func adminTenant(ctx context.Context) (uuid.UUID, bool) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return uuid.Nil, false
	}
	return t.ID, true
}

func areaToAPI(a spatial.Area) Area {
	return Area{Id: a.ID, Name: a.Name, Geom: geomToMap(a.GeomJSON), WaitlistOpen: a.WaitlistOpen, RemovedAt: a.RemovedAt}
}

func mooringToAPI(m spatial.Mooring) Mooring {
	fv := m.FieldValues
	if fv == nil {
		fv = map[string]any{}
	}
	tenure := m.Tenure
	if tenure == "" {
		tenure = m.Status
	}
	out := Mooring{
		Id:              m.ID,
		Geom:            geomToMap(m.GeomJSON),
		Status:          m.Status,
		Tenure:          MooringTenureState(tenure),
		PhysicalState:   MooringPhysicalState(m.PhysicalState),
		Label:           &m.Label,
		ReservedRadiusM: f32p(m.ReservedRadiusM),
		UseClass:        m.UseClass,
		Season:          m.Season,
		RatedCapacityFt:       f32p(m.RatedCapacityFt),
		TransientUse:          m.TransientUse,
		MeasuredDepthM:        f32p(m.MeasuredDepthM),
		ShallowestSwingDepthM: f32p(m.ShallowestSwingDepthM),
		FieldValues:           fv,
		RemovedAt:       m.RemovedAt,
	}
	if m.OwnerUserID != nil {
		if id, err := uuid.Parse(*m.OwnerUserID); err == nil {
			out.OwnerUserId = &id
		}
	}
	return out
}

func physicalStatePtr(p *MooringPhysicalState) *string {
	if p == nil {
		return nil
	}
	s := string(*p)
	return &s
}

// ---- settings / boundary / users ----

func (s *Server) PutHarborSettings(ctx context.Context, req PutHarborSettingsRequestObject) (PutHarborSettingsResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok || req.Body == nil {
		return nil, errNoTenant
	}
	b := req.Body
	// The upsert is a full overwrite of a NOT NULL column, so a missing allowance must
	// resolve to the default rather than 0.
	allowance := spatial.DefaultSwingAllowanceM
	if b.MooringSwingAllowanceM != nil {
		allowance = float64(*b.MooringSwingAllowanceM)
	}
	// The upsert is a full overwrite, so an omitted margin must keep the existing tuned value
	// (read it first, mirroring platform.SetLocation) rather than reset to the default.
	margin, err := s.spatial.GetDepthSafetyMargin(ctx, tid)
	if err != nil {
		return nil, err
	}
	if b.DepthSafetyMarginM != nil {
		margin = float64(*b.DepthSafetyMarginM)
	}
	// Depth unit (display only): omitted ⇒ keep the existing tuned value (read-first).
	depthUnit, err := s.spatial.GetDepthUnit(ctx, tid)
	if err != nil {
		return nil, err
	}
	if b.DepthUnit != nil {
		depthUnit = string(*b.DepthUnit)
	}
	details, err := s.spatial.GetPublicDetails(ctx, tid)
	if err != nil {
		return nil, err
	}
	if b.Description != nil {
		v := strings.TrimSpace(*b.Description)
		if utf8.RuneCountInString(v) > 400 {
			return PutHarborSettings400JSONResponse{
				Message: "Keep the description under 400 characters.",
				Field:   fieldPtr("description"),
			}, nil
		}
		details.Description = v
	}
	if b.Season != nil {
		v := strings.TrimSpace(*b.Season)
		if utf8.RuneCountInString(v) > 120 {
			return PutHarborSettings400JSONResponse{
				Message: "Keep the season under 120 characters.",
				Field:   fieldPtr("season"),
			}, nil
		}
		details.Season = v
	}
	if b.VhfChannel != nil {
		v := strings.TrimSpace(*b.VhfChannel)
		if utf8.RuneCountInString(v) > 40 {
			return PutHarborSettings400JSONResponse{
				Message: "Keep the VHF channel under 40 characters.",
				Field:   fieldPtr("vhfChannel"),
			}, nil
		}
		details.VHFChannel = v
	}
	if err := s.spatial.UpsertSettings(ctx, tid, float64(b.DefaultReservedRadiusM), b.OwnershipVisibility, f64p(b.CenterLng), f64p(b.CenterLat), float64(b.DefaultZoom), allowance, margin, depthUnit, details); err != nil {
		return nil, err
	}
	return PutHarborSettings204Response{}, nil
}

func harborToAPI(h spatial.Harbor) Harbor {
	return Harbor{Id: h.ID, Name: h.Name, Geom: geomToMap(h.GeomJSON), RemovedAt: h.RemovedAt}
}

func (s *Server) ListHarbors(ctx context.Context, req ListHarborsRequestObject) (ListHarborsResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	var (
		hs  []spatial.Harbor
		err error
	)
	if req.Params.Archived != nil && *req.Params.Archived {
		hs, err = s.spatial.ListArchivedHarbors(ctx, tid)
	} else {
		hs, err = s.spatial.ListHarbors(ctx, tid)
	}
	if err != nil {
		return nil, err
	}
	out := make([]Harbor, 0, len(hs))
	for _, h := range hs {
		out = append(out, harborToAPI(h))
	}
	return ListHarbors200JSONResponse(out), nil
}

func (s *Server) CreateHarbor(ctx context.Context, req CreateHarborRequestObject) (CreateHarborResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok || req.Body == nil {
		return nil, errNoTenant
	}
	h, err := s.spatial.CreateHarbor(ctx, tid, req.Body.Name, marshalGeom(req.Body.Geom))
	if err != nil {
		return nil, err
	}
	return CreateHarbor200JSONResponse(harborToAPI(h)), nil
}

func (s *Server) UpdateHarbor(ctx context.Context, req UpdateHarborRequestObject) (UpdateHarborResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok || req.Body == nil {
		return nil, errNoTenant
	}
	var geom *string
	if req.Body.Geom != nil {
		g := marshalGeom(*req.Body.Geom)
		geom = &g
	}
	err := s.spatial.UpdateHarbor(ctx, tid, req.Id, req.Body.Name, geom)
	if errors.Is(err, spatial.ErrHarborNotFound) {
		return UpdateHarbor404JSONResponse{Message: "We did not find that harbor."}, nil
	}
	if r, ok := structureFieldError(err); ok {
		return UpdateHarbor400JSONResponse(r), nil
	}
	if err != nil {
		return nil, err
	}
	return UpdateHarbor204Response{}, nil
}

func (s *Server) DeleteHarbor(ctx context.Context, req DeleteHarborRequestObject) (DeleteHarborResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	err := s.spatial.DeleteHarbor(ctx, tid, req.Id)
	if errors.Is(err, spatial.ErrHarborNotFound) {
		return DeleteHarbor404JSONResponse{Message: "We did not find that harbor."}, nil
	}
	if err != nil {
		return nil, err
	}
	return DeleteHarbor204Response{}, nil
}

func (s *Server) RestoreHarbor(ctx context.Context, req RestoreHarborRequestObject) (RestoreHarborResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	var newName *string
	if req.Body != nil {
		newName = req.Body.Name
	}
	h, err := s.spatial.RestoreHarbor(ctx, tid, req.Id, newName)
	if r, ok := structureFieldError(err); ok {
		return RestoreHarbor400JSONResponse(r), nil
	}
	if errors.Is(err, spatial.ErrHarborNotFound) {
		return RestoreHarbor404JSONResponse{Message: "This archived harbor does not exist. Reload the page."}, nil
	}
	if err != nil {
		return nil, err
	}
	return RestoreHarbor200JSONResponse(harborToAPI(h)), nil
}

func (s *Server) ListHarborUsers(ctx context.Context, _ ListHarborUsersRequestObject) (ListHarborUsersResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	users, err := s.spatial.ListUsersForPicker(ctx, tid)
	if err != nil {
		return nil, err
	}
	out := make([]PickerUser, 0, len(users))
	for _, u := range users {
		out = append(out, PickerUser{Id: u.ID, Email: u.Email, DisplayName: u.DisplayName})
	}
	return ListHarborUsers200JSONResponse(out), nil
}

// ---- restricted areas ----

func (s *Server) ListRestrictedAreas(ctx context.Context, req ListRestrictedAreasRequestObject) (ListRestrictedAreasResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	var (
		rows []spatial.Area
		err  error
	)
	if req.Params.Archived != nil && *req.Params.Archived {
		rows, err = s.spatial.ListArchivedRestrictedAreas(ctx, tid)
	} else {
		rows, err = s.spatial.ListRestrictedAreas(ctx, tid)
	}
	if err != nil {
		return nil, err
	}
	out := make([]Area, 0, len(rows))
	for _, a := range rows {
		out = append(out, areaToAPI(a))
	}
	return ListRestrictedAreas200JSONResponse(out), nil
}

func (s *Server) CreateRestrictedArea(ctx context.Context, req CreateRestrictedAreaRequestObject) (CreateRestrictedAreaResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok || req.Body == nil {
		return nil, errNoTenant
	}
	a, err := s.spatial.CreateRestrictedArea(ctx, tid, strOrEmpty(req.Body.Name), marshalGeom(req.Body.Geom))
	if err != nil {
		return nil, err
	}
	return CreateRestrictedArea200JSONResponse(areaToAPI(a)), nil
}

func (s *Server) UpdateRestrictedArea(ctx context.Context, req UpdateRestrictedAreaRequestObject) (UpdateRestrictedAreaResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok || req.Body == nil {
		return nil, errNoTenant
	}
	err := s.spatial.UpdateRestrictedArea(ctx, tid, req.Id, req.Body.Name, marshalGeomPtr(req.Body.Geom))
	if errors.Is(err, spatial.ErrRestrictedAreaNotFound) {
		return UpdateRestrictedArea404JSONResponse{Message: "We did not find that restricted area."}, nil
	}
	if r, ok := structureFieldError(err); ok {
		return UpdateRestrictedArea400JSONResponse(r), nil
	}
	if err != nil {
		return nil, err
	}
	return UpdateRestrictedArea204Response{}, nil
}

func (s *Server) DeleteRestrictedArea(ctx context.Context, req DeleteRestrictedAreaRequestObject) (DeleteRestrictedAreaResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	err := s.spatial.DeleteRestrictedArea(ctx, tid, req.Id)
	if errors.Is(err, spatial.ErrRestrictedAreaNotFound) {
		return DeleteRestrictedArea404JSONResponse{Message: "We did not find that restricted area."}, nil
	}
	if err != nil {
		return nil, err
	}
	return DeleteRestrictedArea204Response{}, nil
}

func (s *Server) RestoreRestrictedArea(ctx context.Context, req RestoreRestrictedAreaRequestObject) (RestoreRestrictedAreaResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	var newName *string
	if req.Body != nil {
		newName = req.Body.Name
	}
	a, err := s.spatial.RestoreRestrictedArea(ctx, tid, req.Id, newName)
	if r, ok := structureFieldError(err); ok {
		return RestoreRestrictedArea400JSONResponse(r), nil
	}
	if errors.Is(err, spatial.ErrRestrictedAreaNotFound) {
		return RestoreRestrictedArea404JSONResponse{Message: "This archived restricted area does not exist. Reload the page."}, nil
	}
	if err != nil {
		return nil, err
	}
	return RestoreRestrictedArea200JSONResponse(areaToAPI(a)), nil
}

// ---- mooring fields ----

func (s *Server) ListMooringFields(ctx context.Context, req ListMooringFieldsRequestObject) (ListMooringFieldsResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	var (
		rows []spatial.Area
		err  error
	)
	if req.Params.Archived != nil && *req.Params.Archived {
		rows, err = s.spatial.ListArchivedMooringFields(ctx, tid)
	} else {
		rows, err = s.spatial.ListMooringFields(ctx, tid)
	}
	if err != nil {
		return nil, err
	}
	out := make([]Area, 0, len(rows))
	for _, a := range rows {
		out = append(out, areaToAPI(a))
	}
	return ListMooringFields200JSONResponse(out), nil
}

func (s *Server) CreateMooringField(ctx context.Context, req CreateMooringFieldRequestObject) (CreateMooringFieldResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok || req.Body == nil {
		return nil, errNoTenant
	}
	waitlistOpen := req.Body.WaitlistOpen != nil && *req.Body.WaitlistOpen
	a, err := s.spatial.CreateMooringField(ctx, tid, strOrEmpty(req.Body.Name), marshalGeom(req.Body.Geom), waitlistOpen)
	if err != nil {
		return nil, err
	}
	return CreateMooringField200JSONResponse(areaToAPI(a)), nil
}

func (s *Server) UpdateMooringField(ctx context.Context, req UpdateMooringFieldRequestObject) (UpdateMooringFieldResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok || req.Body == nil {
		return nil, errNoTenant
	}
	err := s.spatial.UpdateMooringField(ctx, tid, req.Id, req.Body.Name, marshalGeomPtr(req.Body.Geom), req.Body.WaitlistOpen)
	if errors.Is(err, spatial.ErrMooringFieldNotFound) {
		return UpdateMooringField404JSONResponse{Message: "We did not find that mooring field."}, nil
	}
	if r, ok := structureFieldError(err); ok {
		return UpdateMooringField400JSONResponse(r), nil
	}
	if err != nil {
		return nil, err
	}
	return UpdateMooringField204Response{}, nil
}

func (s *Server) DeleteMooringField(ctx context.Context, req DeleteMooringFieldRequestObject) (DeleteMooringFieldResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	err := s.spatial.DeleteMooringField(ctx, tid, req.Id)
	if errors.Is(err, spatial.ErrMooringFieldNotFound) {
		return DeleteMooringField404JSONResponse{Message: "We did not find that mooring field."}, nil
	}
	if err != nil {
		return nil, err
	}
	return DeleteMooringField204Response{}, nil
}

func (s *Server) RestoreMooringField(ctx context.Context, req RestoreMooringFieldRequestObject) (RestoreMooringFieldResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	var newName *string
	if req.Body != nil {
		newName = req.Body.Name
	}
	a, err := s.spatial.RestoreMooringField(ctx, tid, req.Id, newName)
	if r, ok := structureFieldError(err); ok {
		return RestoreMooringField400JSONResponse(r), nil
	}
	if errors.Is(err, spatial.ErrMooringFieldNotFound) {
		return RestoreMooringField404JSONResponse{Message: "This archived mooring field does not exist. Reload the page."}, nil
	}
	if err != nil {
		return nil, err
	}
	return RestoreMooringField200JSONResponse(areaToAPI(a)), nil
}

func mooringFieldDefinitionToAPI(d spatial.MooringFieldDefinition) MooringFieldDefinition {
	opts := d.Options
	if opts == nil {
		opts = []string{}
	}
	return MooringFieldDefinition{
		Id:        d.ID,
		TenantId:  d.TenantID,
		Key:       d.Key,
		Label:     d.Label,
		FieldType: MooringFieldType(d.FieldType),
		Required:  d.Required,
		Options:   opts,
		SortOrder: d.SortOrder,
		Archived:  d.Archived,
		CreatedAt: d.CreatedAt,
		UpdatedAt: d.UpdatedAt,
	}
}

// ---- mooring field definitions ----

func (s *Server) ListMooringFieldDefinitions(ctx context.Context, req ListMooringFieldDefinitionsRequestObject) (ListMooringFieldDefinitionsResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	includeArchived := req.Params.IncludeArchived != nil && *req.Params.IncludeArchived
	defs, err := s.spatial.ListMooringFieldDefinitions(ctx, tid, includeArchived)
	if err != nil {
		slog.ErrorContext(ctx, "api: list mooring field definitions", "err", err)
		return nil, err
	}
	out := make([]MooringFieldDefinition, 0, len(defs))
	for _, d := range defs {
		out = append(out, mooringFieldDefinitionToAPI(d))
	}
	return ListMooringFieldDefinitions200JSONResponse(out), nil
}

func (s *Server) CreateMooringFieldDefinition(ctx context.Context, req CreateMooringFieldDefinitionRequestObject) (CreateMooringFieldDefinitionResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok || req.Body == nil {
		return nil, errNoTenant
	}
	b := req.Body
	in := spatial.CreateMooringFieldDefinitionInput{
		Key:       strOrEmpty(b.Key),
		Label:     b.Label,
		FieldType: string(b.FieldType),
		Required:  b.Required != nil && *b.Required,
		Archived:  b.Archived != nil && *b.Archived,
	}
	if b.Options != nil {
		in.Options = *b.Options
	}
	if b.SortOrder != nil {
		in.SortOrder = *b.SortOrder
	}
	def, err := s.spatial.CreateMooringFieldDefinition(ctx, tid, in)
	if errors.Is(err, spatial.ErrMooringFieldDefKeyConflict) {
		return CreateMooringFieldDefinition409JSONResponse{
			Message: "A mooring field with that key already exists.",
			Field:   fieldPtr("key"),
		}, nil
	}
	if r, ok := structureFieldError(err); ok {
		return CreateMooringFieldDefinition400JSONResponse(r), nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: create mooring field definition", "err", err)
		return nil, err
	}
	return CreateMooringFieldDefinition200JSONResponse(mooringFieldDefinitionToAPI(def)), nil
}

func (s *Server) UpdateMooringFieldDefinition(ctx context.Context, req UpdateMooringFieldDefinitionRequestObject) (UpdateMooringFieldDefinitionResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok || req.Body == nil {
		return nil, errNoTenant
	}
	if req.Id == uuid.Nil {
		return UpdateMooringFieldDefinition400JSONResponse{
			Message: "Choose a valid mooring field definition.",
			Field:   fieldPtr("id"),
		}, nil
	}
	b := req.Body
	var fieldType *string
	if b.FieldType != nil {
		ft := string(*b.FieldType)
		fieldType = &ft
	}
	in := spatial.UpdateMooringFieldDefinitionInput{
		Label:     b.Label,
		FieldType: fieldType,
		Required:  b.Required,
		Options:   b.Options,
		SortOrder: b.SortOrder,
		Archived:  b.Archived,
	}
	def, err := s.spatial.UpdateMooringFieldDefinition(ctx, tid, req.Id, in)
	if errors.Is(err, spatial.ErrMooringFieldDefNotFound) {
		return UpdateMooringFieldDefinition404JSONResponse{Message: "We did not find that mooring field definition."}, nil
	}
	if r, ok := structureFieldError(err); ok {
		return UpdateMooringFieldDefinition400JSONResponse(r), nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: update mooring field definition", "err", err)
		return nil, err
	}
	return UpdateMooringFieldDefinition200JSONResponse(mooringFieldDefinitionToAPI(def)), nil
}

// ---- moorings ----

func (s *Server) ListMoorings(ctx context.Context, req ListMooringsRequestObject) (ListMooringsResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	var (
		rows []spatial.Mooring
		err  error
	)
	if req.Params.Archived != nil && *req.Params.Archived {
		rows, err = s.spatial.ListArchivedMoorings(ctx, tid)
	} else {
		rows, err = s.spatial.ListMoorings(ctx, tid)
	}
	if err != nil {
		return nil, err
	}
	out := make([]Mooring, 0, len(rows))
	for _, m := range rows {
		out = append(out, mooringToAPI(m))
	}
	return ListMoorings200JSONResponse(out), nil
}

func (s *Server) GetMooring(ctx context.Context, req GetMooringRequestObject) (GetMooringResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	if req.Id == uuid.Nil {
		return GetMooring400JSONResponse{Message: "Choose a valid mooring.", Field: fieldPtr("id")}, nil
	}
	m, err := s.spatial.GetMooring(ctx, tid, req.Id)
	if errors.Is(err, spatial.ErrMooringNotFound) {
		return GetMooring404JSONResponse{Message: "We did not find that mooring."}, nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: get mooring", "err", err)
		return nil, err
	}
	return GetMooring200JSONResponse(mooringToAPI(m)), nil
}

func (s *Server) CreateMooring(ctx context.Context, req CreateMooringRequestObject) (CreateMooringResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok || req.Body == nil {
		return nil, errNoTenant
	}
	extra := spatial.MooringFieldsInput{
		PhysicalState:   physicalStatePtr(req.Body.PhysicalState),
		UseClass:        req.Body.UseClass,
		Season:          req.Body.Season,
		RatedCapacityFt:       f64p(req.Body.RatedCapacityFt),
		TransientUse:          req.Body.TransientUse,
		MeasuredDepthM:        f64p(req.Body.MeasuredDepthM),
		ShallowestSwingDepthM: f64p(req.Body.ShallowestSwingDepthM),
		FieldValues:           req.Body.FieldValues,
	}
	m, err := s.spatial.CreateMooring(ctx, tid, marshalGeom(req.Body.Geom), f64p(req.Body.ReservedRadiusM), req.Body.Status, req.Body.OwnerUserId, strOrEmpty(req.Body.Label), extra)
	if r, ok := structureFieldError(err); ok {
		return CreateMooring400JSONResponse(r), nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: create mooring", "err", err)
		return nil, err
	}
	return CreateMooring200JSONResponse(mooringToAPI(m)), nil
}

func (s *Server) UpdateMooring(ctx context.Context, req UpdateMooringRequestObject) (UpdateMooringResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok || req.Body == nil {
		return nil, errNoTenant
	}
	if req.Body.Tenure != nil {
		return UpdateMooring400JSONResponse{
			Message: "Mooring tenure is derived from permits and cannot be edited directly. Update physicalState instead.",
			Field:   fieldPtr("tenure"),
		}, nil
	}
	if req.Body.Status != nil {
		return UpdateMooring400JSONResponse{
			Message: "Mooring status is derived from permits and cannot be edited directly. Update physicalState instead.",
			Field:   fieldPtr("status"),
		}, nil
	}
	extra := spatial.MooringFieldsInput{
		PhysicalState:        physicalStatePtr(req.Body.PhysicalState),
		UseClass:             req.Body.UseClass,
		Season:               req.Body.Season,
		RatedCapacityFt:            f64p(req.Body.RatedCapacityFt),
		TransientUse:               req.Body.TransientUse,
		MeasuredDepthM:             f64p(req.Body.MeasuredDepthM),
		ShallowestSwingDepthM:      f64p(req.Body.ShallowestSwingDepthM),
		FieldValues:                req.Body.FieldValues,
		ClearUseClass:              req.Body.ClearUseClass != nil && *req.Body.ClearUseClass,
		ClearSeason:                req.Body.ClearSeason != nil && *req.Body.ClearSeason,
		ClearRatedCapacityFt:       req.Body.ClearRatedCapacityFt != nil && *req.Body.ClearRatedCapacityFt,
		ClearTransientUse:          req.Body.ClearTransientUse != nil && *req.Body.ClearTransientUse,
		ClearReservedRadiusM:       req.Body.ClearReservedRadiusM != nil && *req.Body.ClearReservedRadiusM,
		ClearMeasuredDepthM:        req.Body.ClearMeasuredDepthM != nil && *req.Body.ClearMeasuredDepthM,
		ClearShallowestSwingDepthM: req.Body.ClearShallowestSwingDepthM != nil && *req.Body.ClearShallowestSwingDepthM,
	}
	err := s.spatial.UpdateMooring(ctx, tid, req.Id, marshalGeomPtr(req.Body.Geom), f64p(req.Body.ReservedRadiusM), nil, req.Body.OwnerUserId, req.Body.Label, extra)
	if errors.Is(err, spatial.ErrMooringNotFound) {
		return UpdateMooring404JSONResponse{Message: "We did not find that mooring."}, nil
	}
	if r, ok := structureFieldError(err); ok {
		return UpdateMooring400JSONResponse(r), nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: update mooring", "err", err)
		return nil, err
	}
	return UpdateMooring204Response{}, nil
}

func (s *Server) DeleteMooring(ctx context.Context, req DeleteMooringRequestObject) (DeleteMooringResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	err := s.spatial.DeleteMooring(ctx, tid, req.Id)
	if errors.Is(err, spatial.ErrMooringNotFound) {
		return DeleteMooring404JSONResponse{Message: "We did not find that mooring."}, nil
	}
	if err != nil {
		return nil, err
	}
	return DeleteMooring204Response{}, nil
}

func (s *Server) RestoreMooring(ctx context.Context, req RestoreMooringRequestObject) (RestoreMooringResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	var newLabel *string
	if req.Body != nil {
		newLabel = req.Body.Label
	}
	m, err := s.spatial.RestoreMooring(ctx, tid, req.Id, newLabel)
	if r, ok := structureFieldError(err); ok {
		return RestoreMooring400JSONResponse(r), nil
	}
	if errors.Is(err, spatial.ErrMooringNotFound) {
		return RestoreMooring404JSONResponse{Message: "This archived mooring does not exist. Reload the page."}, nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: restore mooring", "err", err)
		return nil, err
	}
	return RestoreMooring200JSONResponse(mooringToAPI(m)), nil
}

// ---- 3D waterfront structures ----

func spatialActor(ctx context.Context) spatial.Actor {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return spatial.Actor{}
	}
	a := spatial.Actor{Email: id.RealEmail()}
	if rid := id.RealIdentityID(); rid != uuid.Nil {
		a.IdentityID = &rid
	}
	if uid := id.RealUserID(); uid != uuid.Nil {
		a.UserID = &uid
	}
	return a
}

func structureToAPI(st spatial.WaterfrontStructure) WaterfrontStructure {
	return WaterfrontStructure{
		Id:             st.ID,
		Name:           st.Name,
		StructureGroup: st.StructureGroup,
		Kind:           WaterfrontStructureKind(st.Kind),
		Geom:           geomToMap(st.GeomJSON),
		BaseElevationM: float32(st.BaseElevationM),
		TopElevationM:  float32(st.TopElevationM),
		Color:          st.Color,
		RemovedAt:      st.RemovedAt,
	}
}

func structureInputFromAPI(b *WaterfrontStructureInput) spatial.StructureInput {
	base := 0.0
	if b.BaseElevationM != nil {
		base = float64(*b.BaseElevationM)
	}
	return spatial.StructureInput{
		Name:           b.Name,
		StructureGroup: strOrEmpty(b.StructureGroup),
		Kind:           string(b.Kind),
		GeomJSON:       marshalGeom(b.Geom),
		BaseElevationM: base,
		TopElevationM:  float64(b.TopElevationM),
		Color:          strOrEmpty(b.Color),
	}
}

func structureFieldError(err error) (ErrorResponse, bool) {
	if fe, ok := errors.AsType[*spatial.FieldError](err); ok {
		return ErrorResponse{Message: fe.Message, Field: fieldPtr(fe.Field)}, true
	}
	return ErrorResponse{}, false
}

func (s *Server) ListStructures(ctx context.Context, req ListStructuresRequestObject) (ListStructuresResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	var (
		rows []spatial.WaterfrontStructure
		err  error
	)
	if req.Params.Archived != nil && *req.Params.Archived {
		rows, err = s.spatial.ListArchivedStructures(ctx, tid)
	} else {
		rows, err = s.spatial.ListStructures(ctx, tid)
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: list structures", "err", err)
		return nil, err
	}
	out := make([]WaterfrontStructure, 0, len(rows))
	for _, st := range rows {
		out = append(out, structureToAPI(st))
	}
	return ListStructures200JSONResponse(out), nil
}

func (s *Server) CreateStructure(ctx context.Context, req CreateStructureRequestObject) (CreateStructureResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok || req.Body == nil {
		return nil, errNoTenant
	}
	st, err := s.spatial.CreateStructure(ctx, tid, spatialActor(ctx), structureInputFromAPI(req.Body))
	if r, ok := structureFieldError(err); ok {
		return CreateStructure400JSONResponse(r), nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: create structure", "err", err)
		return nil, err
	}
	return CreateStructure200JSONResponse(structureToAPI(st)), nil
}

func (s *Server) UpdateStructure(ctx context.Context, req UpdateStructureRequestObject) (UpdateStructureResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok || req.Body == nil {
		return nil, errNoTenant
	}
	st, err := s.spatial.UpdateStructure(ctx, tid, req.Id, spatialActor(ctx), structureInputFromAPI(req.Body))
	if errors.Is(err, spatial.ErrStructureNotFound) {
		return UpdateStructure404Response{}, nil
	}
	if r, ok := structureFieldError(err); ok {
		return UpdateStructure400JSONResponse(r), nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: update structure", "err", err)
		return nil, err
	}
	return UpdateStructure200JSONResponse(structureToAPI(st)), nil
}

func (s *Server) DeleteStructure(ctx context.Context, req DeleteStructureRequestObject) (DeleteStructureResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	err := s.spatial.DeleteStructure(ctx, tid, req.Id, spatialActor(ctx))
	if errors.Is(err, spatial.ErrStructureNotFound) {
		return DeleteStructure404Response{}, nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: delete structure", "err", err)
		return nil, err
	}
	return DeleteStructure204Response{}, nil
}

func (s *Server) RestoreStructure(ctx context.Context, req RestoreStructureRequestObject) (RestoreStructureResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	st, err := s.spatial.RestoreStructure(ctx, tid, req.Id, spatialActor(ctx))
	if errors.Is(err, spatial.ErrStructureNotFound) {
		return RestoreStructure404JSONResponse{Message: "We did not find that archived structure."}, nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: restore structure", "err", err)
		return nil, err
	}
	return RestoreStructure200JSONResponse(structureToAPI(st)), nil
}
