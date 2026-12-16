package api

import (
	"context"
	"errors"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/platform"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

func authorityTierToAPI(tier string) AuthorityTier {
	if tenancy.ValidTier(tier) {
		return AuthorityTier(tier)
	}
	return Free
}

func authorityFeaturesToAPI(f tenancy.Features) AuthorityFeatures {
	return AuthorityFeatures{
		Chart:     f.Chart,
		TownSheet: f.TownSheet,
		Messaging: f.Messaging,
		Waitlists: f.Waitlists,
		Permits:   f.Permits,
	}
}

func apiFeaturesToTenancy(f *AuthorityFeatures) *tenancy.Features {
	if f == nil {
		return nil
	}
	return &tenancy.Features{
		Chart:     f.Chart,
		TownSheet: f.TownSheet,
		Messaging: f.Messaging,
		Waitlists: f.Waitlists,
		Permits:   f.Permits,
	}
}

// platformActor extracts the super-admin acting on a platform mutation. The route
// group is already guarded by auth.RequireSuperAdmin; this is defense-in-depth.
func platformActor(ctx context.Context) (platform.Actor, bool) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok || !id.IsPlatformAdmin || id.IsImpersonating() {
		return platform.Actor{}, false
	}
	return platform.Actor{ID: id.IdentityID, Email: id.Email}, true
}

// buildDetail assembles a MunicipalityDetail (tenant + admins + location + town). Admins live in
// the RLS-scoped users table, so they come from the auth service (WithTenantTx).
func (s *Server) buildDetail(ctx context.Context, t gen.Tenant) (MunicipalityDetail, error) {
	adminRows, err := s.auth.ListAdmins(ctx, t.ID)
	if err != nil {
		return MunicipalityDetail{}, err
	}
	admins := make([]AdminUser, 0, len(adminRows))
	for _, r := range adminRows {
		u := AdminUser{
			Id: r.ID, Email: r.Email, Role: r.Role, Status: r.Status,
			DisplayName: r.DisplayName, EmailVerified: r.EmailVerifiedAt.Valid,
		}
		applyInviteState(&u, s.auth.EvaluateInviteState(
			r.Status, r.IdentityStatus, r.HasPassword, r.LoginLockedUntil, r.Email, r.LastInviteSentAt,
		))
		admins = append(admins, u)
	}
	loc, err := s.platform.GetLocation(ctx, t.ID)
	if err != nil {
		return MunicipalityDetail{}, err
	}
	var location *Location
	if loc != nil {
		location = &Location{CenterLat: float32(loc.CenterLat), CenterLng: float32(loc.CenterLng), Zoom: float32(loc.Zoom)}
	}
	var town *TownRef
	if t.TownGeoid != nil {
		row, err := s.platform.Town(ctx, *t.TownGeoid)
		if err != nil {
			return MunicipalityDetail{}, err
		}
		ref := townRef(row.Geoid, row.Name, row.State, row.SuggestedSlug, row.Website, row.Hidden, row.MunicipalitySlug)
		town = &ref
	}
	return MunicipalityDetail{
		Id: t.ID, Slug: t.Slug, Name: t.Name, PrimaryColor: t.PrimaryColor,
		LogoUrl: t.LogoUrl,
		Tier:                authorityTierToAPI(t.Tier),
		TransactionFeeCents: t.TransactionFeeCents,
		Features:            authorityFeaturesToAPI(tenancy.ParseFeatures(t.Features)),
		Admins:              admins, Location: location, Town: town, CreatedAt: t.CreatedAt.Time,
	}, nil
}

func (s *Server) ListTenants(ctx context.Context, _ ListTenantsRequestObject) (ListTenantsResponseObject, error) {
	if _, ok := platformActor(ctx); !ok {
		return ListTenants401Response{}, nil
	}
	rows, err := s.platform.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Municipality, 0, len(rows))
	for _, r := range rows {
		out = append(out, Municipality{
			Id: r.ID, Slug: r.Slug, Name: r.Name, PrimaryColor: r.PrimaryColor,
			LogoUrl:             r.LogoUrl,
			Tier:                authorityTierToAPI(r.Tier),
			TransactionFeeCents: r.TransactionFeeCents,
			Features:            authorityFeaturesToAPI(tenancy.ParseFeatures(r.Features)),
			CreatedAt:           r.CreatedAt.Time,
		})
	}
	return ListTenants200JSONResponse(out), nil
}

func (s *Server) CreateTenant(ctx context.Context, req CreateTenantRequestObject) (CreateTenantResponseObject, error) {
	actor, ok := platformActor(ctx)
	if !ok {
		return CreateTenant401Response{}, nil
	}
	if req.Body == nil {
		return CreateTenant400JSONResponse{Message: "The request has no body."}, nil
	}
	b := req.Body
	color := "#0ea5e9"
	if b.PrimaryColor != nil && *b.PrimaryColor != "" {
		color = *b.PrimaryColor
	}
	t, err := s.platform.Create(ctx, actor, platform.CreateParams{
		Slug: b.Slug, Name: b.Name, PrimaryColor: color, LogoURL: b.LogoUrl, TownGeoid: b.TownGeoid,
	})
	switch {
	case errors.Is(err, platform.ErrInvalidName):
		return CreateTenant400JSONResponse{
			Message: "Name is required.",
			Field:   fieldPtr("name"),
		}, nil
	case errors.Is(err, platform.ErrInvalidSlug):
		return CreateTenant400JSONResponse{
			Message: "Use lowercase letters, digits and hyphens. This slug is reserved or invalid.",
			Field:   fieldPtr("slug"),
		}, nil
	case errors.Is(err, platform.ErrTownNotFound):
		return CreateTenant400JSONResponse{
			Message: "No town has that id. Search for the town again.",
			Field:   fieldPtr("townGeoid"),
		}, nil
	case errors.Is(err, platform.ErrConflict):
		return CreateTenant409JSONResponse{
			Message: "That slug is already in use.",
			Field:   fieldPtr("slug"),
		}, nil
	case errors.Is(err, platform.ErrTownTaken):
		return CreateTenant409JSONResponse{
			Message: "Another municipality is linked to that town.",
			Field:   fieldPtr("townGeoid"),
		}, nil
	case err != nil:
		return nil, err
	}
	if b.Location != nil {
		if err := s.platform.SetLocation(ctx, actor, t.ID, float64(b.Location.CenterLat), float64(b.Location.CenterLng), float64(b.Location.Zoom)); err != nil {
			return nil, err
		}
	}
	s.clearTownsCaches()
	detail, err := s.buildDetail(ctx, t)
	if err != nil {
		return nil, err
	}
	return CreateTenant200JSONResponse(detail), nil
}

func (s *Server) GetTenantDetail(ctx context.Context, req GetTenantDetailRequestObject) (GetTenantDetailResponseObject, error) {
	if _, ok := platformActor(ctx); !ok {
		return GetTenantDetail401Response{}, nil
	}
	t, err := s.platform.Get(ctx, req.Id)
	if errors.Is(err, platform.ErrNotFound) {
		return GetTenantDetail404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	detail, err := s.buildDetail(ctx, t)
	if err != nil {
		return nil, err
	}
	return GetTenantDetail200JSONResponse(detail), nil
}

func (s *Server) GetTenantBySlug(ctx context.Context, req GetTenantBySlugRequestObject) (GetTenantBySlugResponseObject, error) {
	if _, ok := platformActor(ctx); !ok {
		return GetTenantBySlug401Response{}, nil
	}
	t, err := s.platform.GetBySlug(ctx, req.Slug)
	if errors.Is(err, platform.ErrNotFound) {
		return GetTenantBySlug404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	detail, err := s.buildDetail(ctx, t)
	if err != nil {
		return nil, err
	}
	return GetTenantBySlug200JSONResponse(detail), nil
}

func (s *Server) UpdateTenant(ctx context.Context, req UpdateTenantRequestObject) (UpdateTenantResponseObject, error) {
	actor, ok := platformActor(ctx)
	if !ok {
		return UpdateTenant401Response{}, nil
	}
	if req.Body == nil {
		return UpdateTenant400JSONResponse{Message: "The request has no body."}, nil
	}
	var tierPtr *string
	if req.Body.Tier != nil {
		t := string(*req.Body.Tier)
		tierPtr = &t
	}
	var feePtr *int32
	if req.Body.TransactionFeeCents != nil {
		v := int32(*req.Body.TransactionFeeCents)
		feePtr = &v
	}
	t, err := s.platform.Update(ctx, actor, req.Id, platform.UpdateParams{
		Name:                req.Body.Name,
		PrimaryColor:        req.Body.PrimaryColor,
		LogoURL:             req.Body.LogoUrl,
		Tier:                tierPtr,
		TransactionFeeCents: feePtr,
		Features:            apiFeaturesToTenancy(req.Body.Features),
	})
	switch {
	case errors.Is(err, platform.ErrNotFound):
		return UpdateTenant404Response{}, nil
	case errors.Is(err, platform.ErrInvalidName):
		return UpdateTenant400JSONResponse{Message: "Name is required.", Field: fieldPtr("name")}, nil
	case errors.Is(err, platform.ErrInvalidColor):
		return UpdateTenant400JSONResponse{Message: "Choose a valid hex color such as #0ea5e9.", Field: fieldPtr("primaryColor")}, nil
	case errors.Is(err, platform.ErrInvalidTier):
		return UpdateTenant400JSONResponse{Message: "Choose a valid tier: free, standard, or custom.", Field: fieldPtr("tier")}, nil
	case errors.Is(err, platform.ErrInvalidTransactionFee):
		return UpdateTenant400JSONResponse{Message: "Enter a transaction fee of $0.00 or more.", Field: fieldPtr("transactionFeeCents")}, nil
	case err != nil:
		return nil, err
	}
	// The map of the region shows the name, color, and permit status of a linked municipality.
	s.clearTownsCaches()
	detail, err := s.buildDetail(ctx, t)
	if err != nil {
		return nil, err
	}
	return UpdateTenant200JSONResponse(detail), nil
}

func (s *Server) SetTenantLocation(ctx context.Context, req SetTenantLocationRequestObject) (SetTenantLocationResponseObject, error) {
	actor, ok := platformActor(ctx)
	if !ok {
		return SetTenantLocation401Response{}, nil
	}
	if req.Body == nil {
		return SetTenantLocation400JSONResponse{Message: "The request has no body."}, nil
	}
	err := s.platform.SetLocation(ctx, actor, req.Id, float64(req.Body.CenterLat), float64(req.Body.CenterLng), float64(req.Body.Zoom))
	if errors.Is(err, platform.ErrNotFound) {
		return SetTenantLocation404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	return SetTenantLocation204Response{}, nil
}
