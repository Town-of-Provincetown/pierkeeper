package api

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/fields"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
)

// ---- service <-> API mapping ----

func adminVesselTypeToAPI(t vessels.AdminVesselType) AdminVesselType {
	out := AdminVesselType{
		Id:                t.ID,
		Name:              t.Name,
		Slug:              t.Slug,
		Position:          t.Position,
		BuiltIn:           t.BuiltIn,
		Active:            t.Active,
		InsuranceShow:     AdminVesselTypeInsuranceShow(t.InsuranceShow),
		InsuranceRequired: AdminVesselTypeInsuranceRequired(t.InsuranceRequired),
		VesselCount:       t.VesselCount,
		Fields:            make([]VesselTypeField, 0, len(t.Fields)),
		RemovedAt:         t.RemovedAt,
	}
	for _, f := range t.Fields {
		builtIn := f.BuiltIn
		rco := f.RequiredCommercialOnly
		cfg := f.Config
		field := VesselTypeField{
			BuiltIn:                &builtIn,
			Key:                    f.Key,
			Label:                  f.Label,
			Type:                   VesselTypeFieldType(f.Type),
			Show:                   VesselTypeFieldShow(f.Show),
			Requirement:            VesselTypeFieldRequirement(f.Requirement),
			RequiredCommercialOnly: &rco,
			Config:                 &cfg,
		}
		if len(f.Options) > 0 {
			opts := f.Options
			field.Options = &opts
		}
		out.Fields = append(out.Fields, field)
	}
	return out
}

func builtInFieldToAPI(f vessels.BuiltInField) BuiltInVesselField {
	out := BuiltInVesselField{
		Key:   f.Key,
		Label: f.Label,
		Type:  BuiltInVesselFieldType(f.Type),
	}
	if len(f.Options) > 0 {
		opts := f.Options
		out.Options = &opts
	}
	return out
}

// buildVesselTypeFieldInputs converts the API field inputs to service field inputs.
func buildVesselTypeFieldInputs(in []VesselTypeFieldInput) []vessels.TypeFieldInput {
	out := make([]vessels.TypeFieldInput, 0, len(in))
	for _, f := range in {
		var key, label string
		if f.Key != nil {
			key = *f.Key
		}
		if f.Label != nil {
			label = *f.Label
		}
		var opts []string
		if f.Options != nil {
			opts = *f.Options
		}
		cfg := map[string]any{}
		if f.Config != nil {
			cfg = *f.Config
		}
		out = append(out, vessels.TypeFieldInput{
			Key:                    key,
			Label:                  label,
			Type:                   string(f.Type),
			Show:                   string(f.Show),
			Requirement:            string(f.Requirement),
			RequiredCommercialOnly: f.RequiredCommercialOnly != nil && *f.RequiredCommercialOnly,
			Options:                opts,
			Config:                 cfg,
			BuiltIn:                f.BuiltIn,
		})
	}
	return out
}

// buildVesselTypeInput converts a VesselTypeInput to a service TypeCreateInput.
func buildVesselTypeInput(b VesselTypeInput) vessels.TypeCreateInput {
	slug := ""
	if b.Slug != nil {
		slug = *b.Slug
	}
	return vessels.TypeCreateInput{
		Name:              b.Name,
		Slug:              slug,
		Active:            b.Active,
		InsuranceShow:     string(b.InsuranceShow),
		InsuranceRequired: string(b.InsuranceRequired),
		Fields:            buildVesselTypeFieldInputs(b.Fields),
	}
}

// buildVesselTypeUpdate converts a VesselTypeInput (the builder sends the whole type) to a
// service TypeUpdateInput — every field as a pointer, Fields non-nil to replace the set.
func buildVesselTypeUpdate(b VesselTypeInput) vessels.TypeUpdateInput {
	name := b.Name
	active := b.Active
	insShow := string(b.InsuranceShow)
	insReq := string(b.InsuranceRequired)
	fields := buildVesselTypeFieldInputs(b.Fields)
	in := vessels.TypeUpdateInput{
		Name:              &name,
		Active:            &active,
		InsuranceShow:     &insShow,
		InsuranceRequired: &insReq,
		Fields:            &fields,
	}
	if b.Slug != nil {
		in.Slug = b.Slug
	}
	if b.Position != nil {
		in.Position = b.Position
	}
	return in
}

// vesselTypeByID re-reads the admin type aggregate by id (mirrors permitByID: ListAllTypes +
// find, small N) so create/update return the full shape.
func (s *Server) vesselTypeByID(ctx context.Context, tid, id uuid.UUID) (AdminVesselType, error) {
	all, err := s.vessels.ListAllTypes(ctx, tid)
	if err != nil {
		return AdminVesselType{}, err
	}
	for _, t := range all {
		if t.ID == id {
			return adminVesselTypeToAPI(t), nil
		}
	}
	return AdminVesselType{}, fmt.Errorf("vessel type %s not found", id)
}

// ---- handlers ----

// ListAdminVesselTypes returns the configurator catalog: every vessel type (active +
// inactive) with its field schema + the built-in field menu. Admin-only.
func (s *Server) ListAdminVesselTypes(ctx context.Context, req ListAdminVesselTypesRequestObject) (ListAdminVesselTypesResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	var (
		types []vessels.AdminVesselType
		err   error
	)
	if req.Params.Archived != nil && *req.Params.Archived {
		types, err = s.vessels.ListArchivedTypes(ctx, tid)
	} else {
		types, err = s.vessels.ListAllTypes(ctx, tid)
	}
	if err != nil {
		return nil, err
	}
	out := AdminVesselTypeCatalog{
		Types:         make([]AdminVesselType, 0, len(types)),
		BuiltInFields: make([]BuiltInVesselField, 0),
	}
	for _, t := range types {
		out.Types = append(out.Types, adminVesselTypeToAPI(t))
	}
	for _, f := range s.vessels.BuiltInFields() {
		out.BuiltInFields = append(out.BuiltInFields, builtInFieldToAPI(f))
	}
	return ListAdminVesselTypes200JSONResponse(out), nil
}

// GetAdminVesselType resolves a slug to its full AdminVesselType. Unknown slug → 404.
func (s *Server) GetAdminVesselType(ctx context.Context, req GetAdminVesselTypeRequestObject) (GetAdminVesselTypeResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	t, err := s.vessels.GetTypeBySlug(ctx, tid, req.Slug)
	if errors.Is(err, vessels.ErrTypeNotFound) {
		return GetAdminVesselType404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	return GetAdminVesselType200JSONResponse(adminVesselTypeToAPI(t)), nil
}

func (s *Server) CreateVesselType(ctx context.Context, req CreateVesselTypeRequestObject) (CreateVesselTypeResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok || req.Body == nil {
		return nil, errNoTenant
	}
	if t, okT := tenancy.FromContext(ctx); okT && !t.AllowsPermits() {
		return CreateVesselType403JSONResponse{Message: "Permits are not enabled for this Authority.", Field: fieldPtr("permits")}, nil
	}
	id, err := s.vessels.CreateType(ctx, tid, buildVesselTypeInput(*req.Body))
	var fe *fields.InputError
	switch {
	case errors.As(err, &fe):
		return CreateVesselType400JSONResponse{
			Message: fe.Message,
			Field:   fieldPtr(fe.FieldPath()),
		}, nil
	case errors.Is(err, vessels.ErrInvalidSlug):
		return CreateVesselType400JSONResponse{
			Message: "That link/slug isn't valid — use lowercase letters, numbers and hyphens.",
			Field:   fieldPtr("slug"),
		}, nil
	case errors.Is(err, vessels.ErrBadRequest):
		return CreateVesselType400JSONResponse{
			Message: "That vessel type isn't valid — check the field labels, types and dropdown choices.",
		}, nil
	case errors.Is(err, vessels.ErrDuplicateSlug):
		return CreateVesselType409Response{}, nil
	case err != nil:
		return nil, err
	}
	vt, err := s.vesselTypeByID(ctx, tid, id)
	if err != nil {
		return nil, err
	}
	return CreateVesselType200JSONResponse(vt), nil
}

func (s *Server) UpdateVesselType(ctx context.Context, req UpdateVesselTypeRequestObject) (UpdateVesselTypeResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok || req.Body == nil {
		return nil, errNoTenant
	}
	err := s.vessels.UpdateType(ctx, tid, req.Id, buildVesselTypeUpdate(*req.Body))
	var fe *fields.InputError
	switch {
	case errors.As(err, &fe):
		return UpdateVesselType400JSONResponse{
			Message: fe.Message,
			Field:   fieldPtr(fe.FieldPath()),
		}, nil
	case errors.Is(err, vessels.ErrInvalidSlug):
		return UpdateVesselType400JSONResponse{
			Message: "That link/slug isn't valid — use lowercase letters, numbers and hyphens.",
			Field:   fieldPtr("slug"),
		}, nil
	case errors.Is(err, vessels.ErrBadRequest):
		return UpdateVesselType400JSONResponse{
			Message: "That vessel type isn't valid — check the field labels, types and dropdown choices.",
		}, nil
	case errors.Is(err, vessels.ErrDuplicateSlug):
		return UpdateVesselType409Response{}, nil
	case errors.Is(err, vessels.ErrTypeNotFound):
		return UpdateVesselType404Response{}, nil
	case err != nil:
		return nil, err
	}
	vt, err := s.vesselTypeByID(ctx, tid, req.Id)
	if err != nil {
		return nil, err
	}
	return UpdateVesselType200JSONResponse(vt), nil
}

func (s *Server) DeleteVesselType(ctx context.Context, req DeleteVesselTypeRequestObject) (DeleteVesselTypeResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	err := s.vessels.DeleteType(ctx, tid, req.Id)
	switch {
	case errors.Is(err, vessels.ErrTypeNotFound):
		return DeleteVesselType404Response{}, nil
	case errors.Is(err, vessels.ErrBuiltInType), errors.Is(err, vessels.ErrTypeInUse):
		return DeleteVesselType409Response{}, nil
	case err != nil:
		return nil, err
	}
	return DeleteVesselType204Response{}, nil
}

// RestoreVesselType restores an archived vessel type (admin), optionally renaming/reslugging on conflict.
func (s *Server) RestoreVesselType(ctx context.Context, req RestoreVesselTypeRequestObject) (RestoreVesselTypeResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	var newName, newSlug *string
	if req.Body != nil {
		newName = req.Body.Name
		newSlug = req.Body.Slug
	}
	vt, err := s.vessels.RestoreType(ctx, tid, req.Id, newName, newSlug)
	var rie *vessels.RestoreInputError
	switch {
	case errors.As(err, &rie):
		return RestoreVesselType400JSONResponse{Message: rie.Message, Field: fieldPtr(rie.Field)}, nil
	case errors.Is(err, vessels.ErrInvalidSlug):
		return RestoreVesselType400JSONResponse{
			Message: "That link/slug isn't valid — use lowercase letters, numbers and hyphens.",
			Field:   fieldPtr("slug"),
		}, nil
	case errors.Is(err, vessels.ErrTypeNotFound):
		return RestoreVesselType404JSONResponse{Message: "This archived vessel type does not exist. Reload the page."}, nil
	case err != nil:
		return nil, err
	}
	return RestoreVesselType200JSONResponse(adminVesselTypeToAPI(vt)), nil
}
