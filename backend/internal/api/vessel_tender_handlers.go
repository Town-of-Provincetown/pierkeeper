package api

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
)

func vesselTenderLinkToAPI(l vessels.TenderLink) VesselTenderLink {
	var endAt *time.Time
	if l.EndAt != nil {
		t := l.EndAt.UTC()
		endAt = &t
	}
	var parentRemovedAt *time.Time
	if l.ParentVesselRemovedAt != nil {
		t := l.ParentVesselRemovedAt.UTC()
		parentRemovedAt = &t
	}
	var tenderRemovedAt *time.Time
	if l.TenderVesselRemovedAt != nil {
		t := l.TenderVesselRemovedAt.UTC()
		tenderRemovedAt = &t
	}
	return VesselTenderLink{
		Id:                    l.ID,
		ParentVesselId:        l.ParentVesselID,
		ParentVesselName:      l.ParentVesselName,
		ParentVesselTypeName:  l.ParentVesselTypeName,
		ParentVesselLengthFt:  float32(l.ParentVesselLengthFt),
		ParentVesselRemovedAt: parentRemovedAt,
		TenderVesselId:        l.TenderVesselID,
		TenderVesselName:      l.TenderVesselName,
		TenderVesselTypeName:  l.TenderVesselTypeName,
		TenderVesselLengthFt:  float32(l.TenderVesselLengthFt),
		TenderVesselRemovedAt: tenderRemovedAt,
		StartAt:               l.StartAt.UTC(),
		EndAt:                 endAt,
		Active:                l.Active,
		SourceKind:            VesselTenderLinkSourceKind(l.SourceKind),
		SourceRef:             l.SourceRef,
		RecordedByIdentityId:  l.RecordedByIdentityID,
		RecordedByUserId:      l.RecordedByUserID,
		RecordedAt:            l.RecordedAt.UTC(),
	}
}

func parseOptionalTimestamp(raw *string, field, invalidMsg string) (*time.Time, *ErrorResponse) {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil, nil
	}
	t, errResp := parseRequiredTimestamp(raw, field, invalidMsg, invalidMsg)
	if errResp != nil {
		return nil, errResp
	}
	return &t, nil
}

func (s *Server) ListAdminVesselTenderLinks(ctx context.Context, req ListAdminVesselTenderLinksRequestObject) (ListAdminVesselTenderLinksResponseObject, error) {
	tid, _, st := adminChat(ctx)
	switch st {
	case 404:
		return ListAdminVesselTenderLinks404JSONResponse(ErrorResponse{Message: "Not found."}), nil
	case 401:
		return ListAdminVesselTenderLinks401Response{}, nil
	case 403:
		return ListAdminVesselTenderLinks403Response{}, nil
	}
	if req.Id == uuid.Nil {
		return ListAdminVesselTenderLinks400JSONResponse(apiError("Choose a valid vessel.", "id")), nil
	}
	status := vessels.TenderLinkStatusActive
	if req.Params.Status != nil && strings.TrimSpace(string(*req.Params.Status)) != "" {
		status = strings.TrimSpace(string(*req.Params.Status))
	}
	asOf, errResp := parseOptionalTimestamp(req.Params.AsOf, "asOf", "Enter a valid as-of date.")
	if errResp != nil {
		return ListAdminVesselTenderLinks400JSONResponse(*errResp), nil
	}
	res, err := s.vessels.ListTenderLinks(ctx, tid, req.Id, status, asOf)
	var invalid *vessels.ValidationError
	switch {
	case errors.As(err, &invalid):
		return ListAdminVesselTenderLinks400JSONResponse(apiError(invalid.Message, invalid.Field)), nil
	case errors.Is(err, vessels.ErrNotFound):
		return ListAdminVesselTenderLinks404JSONResponse(ErrorResponse{Message: "Vessel not found."}), nil
	case err != nil:
		return nil, err
	}
	out := VesselTenderLinks{
		VesselId:      res.VesselID,
		Tenders:       make([]VesselTenderLink, 0, len(res.Tenders)),
		ParentVessels: make([]VesselTenderLink, 0, len(res.ParentVessels)),
	}
	for _, l := range res.Tenders {
		out.Tenders = append(out.Tenders, vesselTenderLinkToAPI(l))
	}
	for _, l := range res.ParentVessels {
		out.ParentVessels = append(out.ParentVessels, vesselTenderLinkToAPI(l))
	}
	return ListAdminVesselTenderLinks200JSONResponse(out), nil
}

func (s *Server) CreateAdminVesselTenderLink(ctx context.Context, req CreateAdminVesselTenderLinkRequestObject) (CreateAdminVesselTenderLinkResponseObject, error) {
	tid, id, st := adminChat(ctx)
	switch st {
	case 404:
		return CreateAdminVesselTenderLink404JSONResponse(ErrorResponse{Message: "Not found."}), nil
	case 401:
		return CreateAdminVesselTenderLink401Response{}, nil
	case 403:
		return CreateAdminVesselTenderLink403Response{}, nil
	}
	if req.Id == uuid.Nil {
		return CreateAdminVesselTenderLink400JSONResponse(apiError("Choose a valid parent vessel.", "id")), nil
	}
	if req.Body == nil || req.Body.TenderVesselId == nil || *req.Body.TenderVesselId == uuid.Nil {
		return CreateAdminVesselTenderLink400JSONResponse(apiError("Choose a tender vessel.", "tenderVesselId")), nil
	}
	startAt, errResp := parseOptionalTimestamp(req.Body.StartAt, "startAt", "Enter a valid start date.")
	if errResp != nil {
		return CreateAdminVesselTenderLink400JSONResponse(*errResp), nil
	}
	endAt, errResp := parseOptionalTimestamp(req.Body.EndAt, "endAt", "Enter a valid end date.")
	if errResp != nil {
		return CreateAdminVesselTenderLink400JSONResponse(*errResp), nil
	}
	sourceKind := ""
	if req.Body.SourceKind != nil {
		sourceKind = string(*req.Body.SourceKind)
	}
	link, err := s.vessels.CreateTenderLink(ctx, tid, vesselActor(id), vessels.CreateTenderLinkInput{
		ParentVesselID: req.Id,
		TenderVesselID: *req.Body.TenderVesselId,
		StartAt:        startAt,
		EndAt:          endAt,
		SourceKind:     sourceKind,
		SourceRef:      req.Body.SourceRef,
	})
	var invalid *vessels.ValidationError
	switch {
	case errors.Is(err, vessels.ErrTenderSelfLink):
		return CreateAdminVesselTenderLink400JSONResponse(apiError("A vessel cannot be its own tender.", "tenderVesselId")), nil
	case errors.As(err, &invalid):
		return CreateAdminVesselTenderLink400JSONResponse(apiError(invalid.Message, invalid.Field)), nil
	case errors.Is(err, vessels.ErrNotFound):
		return CreateAdminVesselTenderLink404JSONResponse(ErrorResponse{Message: "Parent vessel not found."}), nil
	case errors.Is(err, vessels.ErrTenderVesselNotFound):
		return CreateAdminVesselTenderLink404JSONResponse(apiError("Tender vessel not found.", "tenderVesselId")), nil
	case errors.Is(err, vessels.ErrTenderLinkDuplicate):
		return CreateAdminVesselTenderLink409JSONResponse(apiError("This vessel is already linked as an active tender.", "tenderVesselId")), nil
	case errors.Is(err, vessels.ErrTenderCycle):
		return CreateAdminVesselTenderLink409JSONResponse(apiError("This tender link would create a cycle.", "tenderVesselId")), nil
	case err != nil:
		return nil, err
	}
	return CreateAdminVesselTenderLink201JSONResponse(vesselTenderLinkToAPI(link)), nil
}

func (s *Server) EndAdminVesselTenderLink(ctx context.Context, req EndAdminVesselTenderLinkRequestObject) (EndAdminVesselTenderLinkResponseObject, error) {
	tid, id, st := adminChat(ctx)
	switch st {
	case 404:
		return EndAdminVesselTenderLink404JSONResponse(ErrorResponse{Message: "Not found."}), nil
	case 401:
		return EndAdminVesselTenderLink401Response{}, nil
	case 403:
		return EndAdminVesselTenderLink403Response{}, nil
	}
	if req.Id == uuid.Nil {
		return EndAdminVesselTenderLink400JSONResponse(apiError("Choose a valid vessel.", "id")), nil
	}
	if req.LinkId == uuid.Nil {
		return EndAdminVesselTenderLink400JSONResponse(apiError("Choose a valid tender link.", "linkId")), nil
	}
	var endAt *time.Time
	if req.Body != nil {
		var errResp *ErrorResponse
		endAt, errResp = parseOptionalTimestamp(req.Body.EndAt, "endAt", "Enter a valid end date.")
		if errResp != nil {
			return EndAdminVesselTenderLink400JSONResponse(*errResp), nil
		}
	}
	link, err := s.vessels.EndTenderLink(ctx, tid, vesselActor(id), req.Id, req.LinkId, endAt)
	var invalid *vessels.ValidationError
	switch {
	case errors.As(err, &invalid):
		return EndAdminVesselTenderLink400JSONResponse(apiError(invalid.Message, invalid.Field)), nil
	case errors.Is(err, vessels.ErrNotFound), errors.Is(err, vessels.ErrTenderLinkNotFound):
		return EndAdminVesselTenderLink404JSONResponse(ErrorResponse{Message: "Tender link not found."}), nil
	case errors.Is(err, vessels.ErrTenderLinkAlreadyEnded):
		return EndAdminVesselTenderLink409JSONResponse(apiError("This tender link has already ended.", "endAt")), nil
	case err != nil:
		return nil, err
	}
	return EndAdminVesselTenderLink200JSONResponse(vesselTenderLinkToAPI(link)), nil
}
