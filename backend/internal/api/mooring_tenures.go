package api

import (
	"context"
	"log/slog"
	"strings"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// ListMooringTenures reads current and historical holders, permits, and vessels for one
// mooring inside the path-resolved Authority (#232).
func (s *Server) ListMooringTenures(ctx context.Context, req ListMooringTenuresRequestObject) (ListMooringTenuresResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return ListMooringTenures401Response{}, nil
	}
	if !id.IsAdminHere() {
		return ListMooringTenures403Response{}, nil
	}
	if req.Id == uuid.Nil {
		return ListMooringTenures400JSONResponse{
			Message: "Choose a valid mooring.",
			Field:   fieldPtr("id"),
		}, nil
	}

	var (
		exists bool
		rows   []gen.ListMooringTenureHistoryRow
	)
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		ok, err := q.MooringExists(ctx, req.Id)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		exists = true
		list, err := q.ListMooringTenureHistory(ctx, req.Id)
		if err != nil {
			return err
		}
		rows = list
		return nil
	})
	if err != nil {
		slog.ErrorContext(ctx, "api: list mooring tenures", "err", err, "mooringId", req.Id)
		return nil, err
	}
	if !exists {
		return ListMooringTenures404JSONResponse{Message: "We did not find that mooring."}, nil
	}

	history := make([]MooringTenureEntry, 0, len(rows))
	var current *MooringTenureEntry
	for _, r := range rows {
		entry := mooringTenureEntryToAPI(r)
		if entry.Active && current == nil {
			copyEntry := entry
			current = &copyEntry
		}
		history = append(history, entry)
	}
	return ListMooringTenures200JSONResponse{
		MooringId: req.Id,
		Current:   current,
		History:   history,
	}, nil
}

func mooringTenureEntryToAPI(r gen.ListMooringTenureHistoryRow) MooringTenureEntry {
	holderName := strings.TrimSpace(r.HolderName)
	if holderName == "" {
		holderName = strings.TrimSpace(r.HolderEmail)
	}
	if holderName == "" {
		holderName = "Unknown holder"
	}

	sourceKind := MooringTenureSourceKind(strings.TrimSpace(r.SourceKind))
	if !sourceKind.Valid() {
		sourceKind = MooringTenureSourceKindUnknown
	}

	var sourceRef *string
	if r.SourceRef != nil && strings.TrimSpace(*r.SourceRef) != "" {
		v := strings.TrimSpace(*r.SourceRef)
		sourceRef = &v
	}

	var endReason *MooringTenureEndReason
	if r.EndReason != nil && strings.TrimSpace(*r.EndReason) != "" {
		er := MooringTenureEndReason(strings.TrimSpace(*r.EndReason))
		if !er.Valid() {
			er = MooringTenureEndReasonUnknown
		}
		endReason = &er
	}

	var permit *MooringTenurePermit
	if r.PermitID.Valid {
		p := MooringTenurePermit{
			Id:           uuid.UUID(r.PermitID.Bytes),
			PermitNumber: strOrEmpty(r.PermitNumber),
			Status:       strOrEmpty(r.PermitStatus),
		}
		if r.PermitPeriodStart.Valid {
			d := openapi_types.Date{Time: r.PermitPeriodStart.Time}
			p.PeriodStart = &d
		}
		if r.PermitPeriodEnd.Valid {
			d := openapi_types.Date{Time: r.PermitPeriodEnd.Time}
			p.PeriodEnd = &d
		}
		permit = &p
	}

	var vessel *MooringTenureVessel
	if r.VesselID.Valid && r.VesselName != nil {
		v := MooringTenureVessel{
			Id:             uuid.UUID(r.VesselID.Bytes),
			Name:           *r.VesselName,
			VesselTypeName: r.VesselTypeName,
			LengthFt:       f32p(r.VesselLengthFt),
		}
		vessel = &v
	}

	return MooringTenureEntry{
		Id:        r.ID,
		MooringId: r.MooringID,
		Active:    !r.EndedRecordedAt.Valid,
		Holder: MooringTenureHolder{
			UserId: r.HolderUserID,
			Name:   holderName,
			Email:  optStringPtr(r.HolderEmail),
		},
		Permit:          permit,
		ApplicationId:   optUUIDPtr(r.ApplicationID),
		Vessel:          vessel,
		StartedAt:       optTSToPtr(r.StartedAt),
		EndedAt:         optTSToPtr(r.EndedAt),
		RecordedAt:      r.RecordedAt.Time,
		EndedRecordedAt: optTSToPtr(r.EndedRecordedAt),
		SourceKind:      sourceKind,
		SourceRef:       sourceRef,
		EndReason:       endReason,
		Notes:           r.Notes,
	}
}
