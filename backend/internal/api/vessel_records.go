package api

import (
	"context"
	"errors"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
	"github.com/google/uuid"
)

func (s *Server) vesselRecords(ctx context.Context, tid uuid.UUID, id *auth.Identity, viewer vessels.ChatViewer, vesselID uuid.UUID) ([]VesselPermitRecord, error) {
	keys, err := s.vessels.RecordKeys(ctx, tid, viewer, vesselID)
	if err != nil {
		return nil, err
	}
	out := make([]VesselPermitRecord, 0, len(keys))
	for _, key := range keys {
		rec, err := s.apps.GetPermitRecord(ctx, tid, id.MembershipID, viewer.IsStaff(), key.ID.String())
		if err != nil {
			return nil, err
		}
		if rec.ApplicationID == nil || *rec.ApplicationID != key.ApplicationID || (key.PermitID != nil && (rec.PermitID == nil || *rec.PermitID != *key.PermitID)) {
			return nil, errors.New("vessel permit record key resolved to a different record")
		}
		charges, balance, err := s.billing.ListForPermitRecord(ctx, tid, rec.PermitID, rec.ApplicationID)
		if err != nil {
			return nil, err
		}
		state := "unbilled"
		if len(charges) > 0 {
			statuses := make([]string, 0, len(charges))
			for _, charge := range charges {
				statuses = append(statuses, charge.Status)
			}
			state = billing.StatusForLines(statuses)
		}
		out = append(out, VesselPermitRecord{Key: key.ID, CreatedAt: key.CreatedAt, Record: permitRecordToAPI(rec, charges, balance, nil, viewer.IsStaff()), PaymentState: VesselPermitRecordPaymentState(state)})
	}
	return out, nil
}

func (s *Server) GetVesselRecords(ctx context.Context, req GetVesselRecordsRequestObject) (GetVesselRecordsResponseObject, error) {
	tenant, ok := tenancy.FromContext(ctx)
	id, authed := auth.IdentityFrom(ctx)
	if !authed {
		return GetVesselRecords401Response{}, nil
	}
	if !ok {
		return GetVesselRecords404Response{}, nil
	}
	out, err := s.vesselRecords(ctx, tenant.ID, id, vessels.ChatOwner(id.IdentityID), req.Id)
	if errors.Is(err, vessels.ErrNotOwner) {
		return GetVesselRecords403Response{}, nil
	}
	if errors.Is(err, vessels.ErrNotFound) || errors.Is(err, vessels.ErrRemoved) {
		return GetVesselRecords404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	return GetVesselRecords200JSONResponse(out), nil
}

func (s *Server) GetAdminVesselRecords(ctx context.Context, req GetAdminVesselRecordsRequestObject) (GetAdminVesselRecordsResponseObject, error) {
	tid, id, status := adminChat(ctx)
	switch status {
	case 401:
		return GetAdminVesselRecords401Response{}, nil
	case 403:
		return GetAdminVesselRecords403Response{}, nil
	case 404:
		return GetAdminVesselRecords404Response{}, nil
	}
	out, err := s.vesselRecords(ctx, tid, id, staffViewer(id), req.Id)
	if errors.Is(err, vessels.ErrNotFound) {
		return GetAdminVesselRecords404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	return GetAdminVesselRecords200JSONResponse(out), nil
}
