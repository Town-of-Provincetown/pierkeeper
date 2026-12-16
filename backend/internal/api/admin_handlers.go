package api

import (
	"context"
	"errors"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

// targetTenant finds the tenant for an admin operation.
// A tenant admin always works on their own tenant.
// A super-admin works from the root and gives the tenant's slug.
// It also returns the base URL for the invite link.
// For a tenant admin, this is the link base of the request.
// For a super-admin, this is the base URL of the named town.
// It returns ok=false when a super-admin gives no slug or an unknown slug.
func (s *Server) targetTenant(ctx context.Context, id *auth.Identity, slug *string) (uuid.UUID, string, bool) {
	// A Superuser who names another town by slug manages that town (even from inside a
	// different town's /<slug>/console/municipalities/<other> view).
	if id.IsPlatformAdmin && slug != nil && *slug != "" {
		tid, err := s.auth.TenantIDBySlug(ctx, *slug)
		if err != nil {
			return uuid.Nil, "", false
		}
		base, err := s.auth.TenantBase(ctx, tid)
		if err != nil {
			return uuid.Nil, "", false
		}
		return tid, base, true
	}
	if id.IsAdminHere() {
		return id.TenantID, baseFrom(ctx), true
	}
	return uuid.Nil, "", false
}

func (s *Server) ListAdmins(ctx context.Context, req ListAdminsRequestObject) (ListAdminsResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return ListAdmins401Response{}, nil
	}
	tid, _, ok := s.targetTenant(ctx, id, req.Params.TenantSlug)
	if !ok {
		return ListAdmins403Response{}, nil
	}
	role := "all"
	if req.Params.Role != nil && string(*req.Params.Role) != "" {
		role = string(*req.Params.Role)
	}
	// A super user reading another town by slug from the platform console reads admins only,
	// so that town's customer data stays closed to the cross-tenant view.
	if req.Params.TenantSlug != nil && *req.Params.TenantSlug != "" && id.IsPlatformAdmin {
		role = "admin"
	}
	rows, err := s.auth.ListTenantUsers(ctx, tid, role)
	if err != nil {
		return nil, err
	}
	kinds, err := s.townFactorKinds(ctx, tid)
	if err != nil {
		return nil, err
	}
	out := make([]AdminUser, 0, len(rows))
	for _, r := range rows {
		cnt := int(r.VesselCount)
		u := AdminUser{
			Id: r.ID, Email: r.Email, Phone: strPtrIfSet(r.Phone), Role: r.Role, Status: r.Status,
			DisplayName: r.DisplayName, EmailVerified: r.EmailVerifiedAt.Valid,
			VesselCount: &cnt, PhotoUpdatedAt: tsPtr(r.PhotoUpdatedAt),
			TwoFactorKinds: factorKindsOut(kinds[r.ID]),
		}
		applyInviteState(&u, s.auth.EvaluateInviteState(
			r.Status, r.IdentityStatus, r.HasPassword, r.LoginLockedUntil, r.Email, r.LastInviteSentAt,
		))
		out = append(out, u)
	}
	return ListAdmins200JSONResponse(out), nil
}

func (s *Server) CreateAdmin(ctx context.Context, req CreateAdminRequestObject) (CreateAdminResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return CreateAdmin401Response{}, nil
	}
	if req.Body == nil {
		return CreateAdmin403Response{}, nil
	}
	tid, base, ok := s.targetTenant(ctx, id, req.Body.TenantSlug)
	if !ok {
		return CreateAdmin403Response{}, nil
	}
	var dn string
	if req.Body.DisplayName != nil {
		dn = *req.Body.DisplayName
	}
	created, err := s.auth.CreateTenantAdmin(ctx, id, tid, base, string(req.Body.Email), dn)
	if errors.Is(err, auth.ErrEmailTaken) {
		return CreateAdmin409Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	// A super-admin creates a municipality's admin (usually its first): that admin gets every
	// permission, so they can do everything and pass each permission on.
	if id.IsPlatformAdmin {
		if err := s.auth.GrantAllPermissions(ctx, tid, id, created.ID); err != nil {
			slog.Error("api: grant permissions to new admin", "tenant", tid, "member", created.ID, "err", err)
		}
	}
	out := AdminUser{
		Id: created.ID, Email: created.Email, Role: created.Role, Status: created.Status,
		DisplayName: created.DisplayName, EmailVerified: created.EmailVerified,
	}
	applyInviteState(&out, created.Invite)
	return CreateAdmin200JSONResponse(out), nil
}

func (s *Server) GetAdminUser(ctx context.Context, req GetAdminUserRequestObject) (GetAdminUserResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return GetAdminUser401Response{}, nil
	}
	if !id.IsAdminHere() {
		return GetAdminUser403Response{}, nil
	}
	row, err := s.auth.GetAdminUser(ctx, id.TenantID, req.Id)
	if errors.Is(err, pgx.ErrNoRows) {
		return GetAdminUser404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	locked, err := s.auth.ContactLockReason(ctx, id.TenantID, req.Id)
	if err != nil {
		return nil, err
	}
	out := AdminUser{
		Id: row.ID, Email: row.Email, Phone: strPtrIfSet(row.Phone), Role: row.Role, Status: row.Status,
		DisplayName: row.DisplayName, EmailVerified: row.EmailVerifiedAt.Valid,
		PhotoUpdatedAt: tsPtr(row.PhotoUpdatedAt), ContactLockedReason: strPtrIfSet(locked),
	}
	applyInviteState(&out, s.auth.EvaluateInviteState(
		row.Status, row.IdentityStatus, row.HasPassword, row.LoginLockedUntil, row.Email, row.LastInviteSentAt,
	))
	return GetAdminUser200JSONResponse(out), nil
}

func (s *Server) DeactivateAdmin(ctx context.Context, req DeactivateAdminRequestObject) (DeactivateAdminResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return DeactivateAdmin401Response{}, nil
	}
	// Deactivation is scoped to a tenant admin's own municipality in this deliverable
	// (cross-tenant deactivation belongs to the later platform console).
	if !id.IsAdminHere() {
		return DeactivateAdmin403Response{}, nil
	}
	err := s.auth.BlockPerson(ctx, id, req.Id)
	if errors.Is(err, auth.ErrLastAdmin) {
		return DeactivateAdmin409JSONResponse{Message: "A town needs at least one admin.", Field: fieldPtr("role")}, nil
	}
	if err != nil {
		return nil, err
	}
	return DeactivateAdmin204Response{}, nil
}

func (s *Server) ReactivateAdmin(ctx context.Context, req ReactivateAdminRequestObject) (ReactivateAdminResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return ReactivateAdmin401Response{}, nil
	}
	if !id.IsAdminHere() {
		return ReactivateAdmin403Response{}, nil
	}
	if err := s.auth.UnblockPerson(ctx, id, req.Id); err != nil {
		return nil, err
	}
	return ReactivateAdmin204Response{}, nil
}

// resolveMemberIdentity resolves a tenant membership user-id to its global identity-id (the
// owner key for global vessels/insurance). ok=false when the membership/identity is absent.
func (s *Server) resolveMemberIdentity(ctx context.Context, tid, memberID uuid.UUID) (uuid.UUID, bool) {
	u, err := s.auth.GetAdminUser(ctx, tid, memberID)
	if err != nil {
		return uuid.Nil, false
	}
	return u.IdentityID, true
}

// GetAdminUserVessels lists one tenant user's vessels for the HM (tenant admin only) — scoped to
// vessels used at this tenant (the usage root), keyed by the member's global identity.
func (s *Server) GetAdminUserVessels(ctx context.Context, req GetAdminUserVesselsRequestObject) (GetAdminUserVesselsResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return GetAdminUserVessels401Response{}, nil
	}
	if !id.IsAdminHere() {
		return GetAdminUserVessels403Response{}, nil
	}
	identityID, ok := s.resolveMemberIdentity(ctx, id.TenantID, req.Id)
	if !ok {
		return GetAdminUserVessels200JSONResponse([]Vessel{}), nil
	}
	vs, err := s.vessels.ListForUser(ctx, id.TenantID, identityID)
	if err != nil {
		return nil, err
	}
	out := make([]Vessel, 0, len(vs))
	for _, v := range vs {
		out = append(out, vesselToAPI(v))
	}
	return GetAdminUserVessels200JSONResponse(out), nil
}

// GetAdminUserInsurance lists one tenant user's insurance policies for the HM
// (tenant admin only; read-only).
func (s *Server) GetAdminUserInsurance(ctx context.Context, req GetAdminUserInsuranceRequestObject) (GetAdminUserInsuranceResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return GetAdminUserInsurance401Response{}, nil
	}
	if !id.IsAdminHere() {
		return GetAdminUserInsurance403Response{}, nil
	}
	identityID, ok := s.resolveMemberIdentity(ctx, id.TenantID, req.Id)
	if !ok {
		return GetAdminUserInsurance200JSONResponse([]InsurancePolicy{}), nil
	}
	ps, err := s.vessels.ListPoliciesForUser(ctx, id.TenantID, identityID)
	if err != nil {
		return nil, err
	}
	out := make([]InsurancePolicy, 0, len(ps))
	for _, p := range ps {
		out = append(out, policyToAPI(p))
	}
	return GetAdminUserInsurance200JSONResponse(out), nil
}
