package api

import (
	"context"
	"errors"
	"log/slog"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/applications"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

func permitVesselToAPI(pv applications.PermitVessel) PermitVessel {
	return PermitVessel{
		Id:          pv.ID,
		PermitId:    pv.PermitID,
		VesselId:    pv.VesselID,
		VesselName:  pv.VesselName,
		VesselType:  pv.VesselType,
		VesselLoaFt: f32p(pv.VesselLoaFt),
		Status:      PermitVesselStatus(pv.Status),
		IsPrimary:   pv.IsPrimary,
		ReviewNote:  pv.ReviewNote,
		CreatedAt:   pv.CreatedAt,
		ReviewedAt:  pv.ReviewedAt,
	}
}

func actorFromCtx(ctx context.Context) (uuid.UUID, *uuid.UUID, bool, bool) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return uuid.Nil, nil, false, false
	}
	var iid *uuid.UUID
	if rid := id.RealIdentityID(); rid != uuid.Nil {
		iid = &rid
	}
	return id.RealUserID(), iid, id.IsAdminHere(), true
}

func (s *Server) RequestAddPermitVessel(ctx context.Context, req RequestAddPermitVesselRequestObject) (RequestAddPermitVesselResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return RequestAddPermitVessel404Response{}, nil
	}
	tid := t.ID
	uid, iid, isAdmin, authed := actorFromCtx(ctx)
	if !authed {
		return RequestAddPermitVessel401Response{}, nil
	}
	if req.Body == nil || req.Body.VesselId == uuid.Nil {
		return RequestAddPermitVessel400JSONResponse{Message: "Choose a vessel.", Field: fieldPtr("vesselId")}, nil
	}
	pv, err := s.apps.RequestAddPermitVessel(ctx, tid, req.Id, req.Body.VesselId, uid, iid, isAdmin)
	if errors.Is(err, applications.ErrNotFound) {
		return RequestAddPermitVessel404Response{}, nil
	}
	if errors.Is(err, applications.ErrPermitVesselConflict) {
		return RequestAddPermitVessel409JSONResponse{Message: err.Error()}, nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: request add permit vessel", "err", err)
		return nil, err
	}
	return RequestAddPermitVessel200JSONResponse(permitVesselToAPI(pv)), nil
}

func (s *Server) ApprovePermitVessel(ctx context.Context, req ApprovePermitVesselRequestObject) (ApprovePermitVesselResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return ApprovePermitVessel404Response{}, nil
	}
	uid, iid, _, _ := actorFromCtx(ctx)
	pv, err := s.apps.ApprovePermitVessel(ctx, tid, req.Id, req.LinkId, uid, iid)
	if errors.Is(err, applications.ErrNotFound) {
		return ApprovePermitVessel404Response{}, nil
	}
	if errors.Is(err, applications.ErrPermitVesselNotPending) {
		return ApprovePermitVessel409JSONResponse{Message: err.Error()}, nil
	}
	var sr applications.ErrInvalidPlacement
	if errors.As(err, &sr) {
		return ApprovePermitVessel400JSONResponse{Message: spatial.PlacementMessage(sr.Reasons), Field: fieldPtr("vesselId")}, nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: approve permit vessel", "err", err)
		return nil, err
	}
	return ApprovePermitVessel200JSONResponse(permitVesselToAPI(pv)), nil
}

func (s *Server) RejectPermitVessel(ctx context.Context, req RejectPermitVesselRequestObject) (RejectPermitVesselResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return RejectPermitVessel404Response{}, nil
	}
	uid, iid, _, _ := actorFromCtx(ctx)
	note := ""
	if req.Body != nil && req.Body.ReviewNote != nil {
		note = *req.Body.ReviewNote
	}
	pv, err := s.apps.RejectPermitVessel(ctx, tid, req.Id, req.LinkId, uid, iid, note)
	if errors.Is(err, applications.ErrNotFound) {
		return RejectPermitVessel404Response{}, nil
	}
	if errors.Is(err, applications.ErrPermitVesselNotPending) {
		return RejectPermitVessel409JSONResponse{Message: err.Error()}, nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: reject permit vessel", "err", err)
		return nil, err
	}
	return RejectPermitVessel200JSONResponse(permitVesselToAPI(pv)), nil
}

func (s *Server) RemovePermitVessel(ctx context.Context, req RemovePermitVesselRequestObject) (RemovePermitVesselResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return RemovePermitVessel404Response{}, nil
	}
	uid, iid, _, _ := actorFromCtx(ctx)
	err := s.apps.RemovePermitVessel(ctx, tid, req.Id, req.LinkId, uid, iid)
	if errors.Is(err, applications.ErrNotFound) {
		return RemovePermitVessel404Response{}, nil
	}
	if errors.Is(err, applications.ErrPermitVesselNotApproved) {
		return RemovePermitVessel409JSONResponse{Message: err.Error()}, nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: remove permit vessel", "err", err)
		return nil, err
	}
	return RemovePermitVessel204Response{}, nil
}
