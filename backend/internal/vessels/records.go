package vessels

import (
	"context"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/google/uuid"
	"time"
)

type RecordKey struct {
	ID, ApplicationID uuid.UUID
	PermitID          *uuid.UUID
	CreatedAt         time.Time
}

// RecordKeys authorizes the vessel before reading its municipality-scoped record keys.
func (s *Service) RecordKeys(ctx context.Context, tid uuid.UUID, viewer ChatViewer, vesselID uuid.UUID) ([]RecordKey, error) {
	if !viewer.staff {
		if _, err := s.Get(ctx, viewer.IdentityID, vesselID); err != nil {
			return nil, err
		}
	}
	out := []RecordKey{}
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		vessel, err := s.chatVessel(ctx, q, viewer, vesselID)
		if err != nil {
			return err
		}
		var owner *uuid.UUID
		if !viewer.staff {
			if vessel.OwnerMemberID == nil {
				return nil
			}
			owner = vessel.OwnerMemberID
		}
		rows, err := q.ListVesselRecordKeys(ctx, gen.ListVesselRecordKeysParams{VesselID: pgUUID(vesselID), OwnerUserID: toPgUUID(owner)})
		if err != nil {
			return err
		}
		for _, r := range rows {
			out = append(out, RecordKey{ID: r.ID, ApplicationID: r.ApplicationID, PermitID: fromPgUUID(r.PermitID), CreatedAt: r.CreatedAt.Time})
		}
		return nil
	})
	return out, err
}
