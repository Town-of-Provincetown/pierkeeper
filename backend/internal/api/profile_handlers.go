package api

import (
	"context"
	"errors"
	"strings"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/fields"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/phone"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/profile"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// ---- service <-> API mapping ----

func profileFieldToAPI(f profile.ProfileField) ProfileField {
	opts := f.Options
	pos := f.Position
	out := ProfileField{
		Key:         f.Key,
		Label:       f.Label,
		Type:        ProfileFieldType(f.Type),
		Requirement: ProfileFieldRequirement(f.Requirement),
		BuiltIn:     f.BuiltIn,
		Position:    &pos,
	}
	if opts != nil {
		out.Options = &opts
	}
	if len(f.Config) > 0 {
		cfg := f.Config
		out.Config = &cfg
	}
	return out
}

func profileFieldsToAPI(fs []profile.ProfileField) []ProfileField {
	out := make([]ProfileField, 0, len(fs))
	for _, f := range fs {
		out = append(out, profileFieldToAPI(f))
	}
	return out
}

func profileFieldFromInput(b ProfileFieldInput) profile.ProfileField {
	f := profile.ProfileField{
		Key:         b.Key,
		Type:        string(b.Type),
		Requirement: string(b.Requirement),
		BuiltIn:     b.BuiltIn,
	}
	if b.Label != nil {
		f.Label = *b.Label
	}
	if b.Options != nil {
		f.Options = *b.Options
	}
	if b.Config != nil {
		f.Config = *b.Config
	}
	return f
}

// ---- admin: profile-field schema ----

func (s *Server) GetProfileSchema(ctx context.Context, _ GetProfileSchemaRequestObject) (GetProfileSchemaResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return GetProfileSchema401Response{}, nil
	}
	if !id.IsAdminHere() {
		return GetProfileSchema403Response{}, nil
	}
	flds, builtIns, err := s.profile.GetSchema(ctx, id.TenantID)
	if err != nil {
		return nil, err
	}
	return GetProfileSchema200JSONResponse(ProfileSchema{
		Fields:        profileFieldsToAPI(flds),
		BuiltInFields: profileFieldsToAPI(builtIns),
	}), nil
}

func (s *Server) SaveProfileSchema(ctx context.Context, req SaveProfileSchemaRequestObject) (SaveProfileSchemaResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return SaveProfileSchema401Response{}, nil
	}
	if !id.IsAdminHere() {
		return SaveProfileSchema403Response{}, nil
	}
	if req.Body == nil {
		return SaveProfileSchema400JSONResponse{Message: "Send the profile fields."}, nil
	}
	in := make([]profile.ProfileField, 0, len(req.Body.Fields))
	for _, f := range req.Body.Fields {
		in = append(in, profileFieldFromInput(f))
	}
	saved, err := s.profile.SaveSchema(ctx, id.TenantID, in)
	var fe *fields.InputError
	switch {
	case errors.As(err, &fe):
		return SaveProfileSchema400JSONResponse{Message: fe.Message, Field: fieldPtr(fe.FieldPath())}, nil
	case errors.Is(err, profile.ErrBadRequest):
		return SaveProfileSchema400JSONResponse{Message: "Check the profile field labels, types, and options."}, nil
	case err != nil:
		return nil, err
	}
	_, builtIns, err := s.profile.GetSchema(ctx, id.TenantID)
	if err != nil {
		return nil, err
	}
	return SaveProfileSchema200JSONResponse(ProfileSchema{
		Fields:        profileFieldsToAPI(saved),
		BuiltInFields: profileFieldsToAPI(builtIns),
	}), nil
}

// ---- public: profile-field defs (tenant required, auth optional) ----

func (s *Server) GetPublicProfileFields(ctx context.Context, _ GetPublicProfileFieldsRequestObject) (GetPublicProfileFieldsResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return GetPublicProfileFields404Response{}, nil
	}
	flds, _, err := s.profile.GetSchema(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	return GetPublicProfileFields200JSONResponse{Fields: profileFieldsToAPI(flds)}, nil
}

// ---- self-service: my profile ----

func (s *Server) GetMyProfile(ctx context.Context, _ GetMyProfileRequestObject) (GetMyProfileResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return GetMyProfile401Response{}, nil
	}
	flds, _, err := s.profile.GetSchema(ctx, id.TenantID)
	if err != nil {
		return nil, err
	}
	values, err := s.profile.GetProfile(ctx, id.IdentityID)
	if err != nil {
		return nil, err
	}
	if values == nil {
		values = map[string]any{}
	}
	return GetMyProfile200JSONResponse(MyProfile{Fields: profileFieldsToAPI(flds), Values: values}), nil
}

func (s *Server) SaveMyProfile(ctx context.Context, req SaveMyProfileRequestObject) (SaveMyProfileResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return SaveMyProfile401Response{}, nil
	}
	if req.Body == nil {
		return SaveMyProfile400Response{}, nil
	}
	merged, err := s.profile.SaveProfile(ctx, id.TenantID, id.IdentityID, req.Body.Values)
	switch {
	case errors.Is(err, profile.ErrBadRequest):
		return SaveMyProfile400Response{}, nil
	case err != nil:
		return nil, err
	}
	flds, _, err := s.profile.GetSchema(ctx, id.TenantID)
	if err != nil {
		return nil, err
	}
	if merged == nil {
		merged = map[string]any{}
	}
	return SaveMyProfile200JSONResponse(MyProfile{Fields: profileFieldsToAPI(flds), Values: merged}), nil
}

// ---- admin: read a user's profile (RLS-scoped to the admin's tenant) ----

func (s *Server) GetAdminUserProfile(ctx context.Context, req GetAdminUserProfileRequestObject) (GetAdminUserProfileResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return GetAdminUserProfile401Response{}, nil
	}
	if !id.IsAdminHere() {
		return GetAdminUserProfile403Response{}, nil
	}
	identityID, ok := s.resolveMemberIdentity(ctx, id.TenantID, req.Id)
	if !ok {
		return GetAdminUserProfile200JSONResponse(MyProfile{Fields: []ProfileField{}, Values: map[string]any{}}), nil
	}
	flds, values, err := s.profile.GetProfileForUser(ctx, id.TenantID, identityID)
	if err != nil {
		return nil, err
	}
	if values == nil {
		values = map[string]any{}
	}
	return GetAdminUserProfile200JSONResponse(MyProfile{Fields: profileFieldsToAPI(flds), Values: values}), nil
}

// ---- admin: write a user's profile (RLS-scoped to the admin's tenant) ----

func (s *Server) SaveAdminUserProfile(ctx context.Context, req SaveAdminUserProfileRequestObject) (SaveAdminUserProfileResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return SaveAdminUserProfile401Response{}, nil
	}
	if !id.IsAdminHere() {
		return SaveAdminUserProfile403Response{}, nil
	}
	if req.Body == nil {
		return SaveAdminUserProfile400Response{}, nil
	}
	identityID, ok := s.resolveMemberIdentity(ctx, id.TenantID, req.Id)
	if !ok {
		return SaveAdminUserProfile400Response{}, nil // unknown target user
	}
	// The profile phone is the phone of the account. A town admin may change it only where the
	// contact details are open to the town (the same rule as PUT /admin/users/{id}/contact).
	if in, ok := req.Body.Values[profile.PhoneKey].(string); ok && strings.TrimSpace(in) != "" {
		row, err := s.auth.GetAdminUser(ctx, id.TenantID, req.Id)
		if err != nil {
			return nil, err
		}
		if e164, err := phone.Normalize(in); err == nil && e164 != row.Phone {
			reason, err := s.auth.ContactLockReason(ctx, id.TenantID, req.Id)
			if err != nil {
				return nil, err
			}
			if reason != "" {
				return SaveAdminUserProfile409JSONResponse(ErrorResponse{Message: reason, Field: fieldPtr(profile.PhoneKey)}), nil
			}
		}
	}
	_, err := s.profile.SaveProfile(ctx, id.TenantID, identityID, req.Body.Values)
	switch {
	case errors.Is(err, profile.ErrBadRequest):
		return SaveAdminUserProfile400Response{}, nil
	case err != nil:
		return nil, err
	}
	return SaveAdminUserProfile204Response{}, nil
}
