package applications

import (
	"context"
	"strings"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
)

// eventPermitNumberAssigned is the audit action recorded on a permit's source application
// when the HM assigns a permit number to a previously-numberless (pending) permit. Like the
// revoke audit it is a permit-level entry (from_status NULL).
const eventPermitNumberAssigned = "permit_number_assigned"

// AssignPermitNumber (HM) fills the permit number on a numberless ("pending") permit,
// finalizing a boater-driven grant (a waitlist-offer accept or a counter-proposal the HM
// left without a number). An empty number → ErrBadRequest (400). The update is guarded to
// permit_number=” so a permit that already has a number (or an unknown id) updates 0 rows;
// the service maps that to ErrIllegalTransition (the handler → 409). When the permit targets
// a mooring, the mooring's permit_number + map label are mirrored to the assigned number (the
// permit number IS the mooring's name on the map). Audited on the source application
// (convention #11). All in one WithTenantTx (RLS).
func (s *Service) AssignPermitNumber(ctx context.Context, tenantID, permitID, admin uuid.UUID, number string) error {
	number = strings.TrimSpace(number)
	if number == "" {
		return ErrBadRequest
	}
	return s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		row, e := q.AssignPermitNumber(ctx, gen.AssignPermitNumberParams{ID: permitID, PermitNumber: number})
		if e != nil {
			// No row updated (already numbered or unknown) → ErrNoRows from a :one query.
			return ErrIllegalTransition
		}
		// Mirror the number onto the mooring's permit_number + label when the permit targets one.
		if row.MooringID.Valid {
			if e := q.SetMooringPermitNumber(ctx, gen.SetMooringPermitNumberParams{
				ID: uuid.UUID(row.MooringID.Bytes), PermitNumber: number,
			}); e != nil {
				return e
			}
		}
		if e := recordPermitFeed(ctx, q, tenantID, permitID, "permit.number_assigned", feed.ActorStaff, feed.Member(admin),
			func(actor, holder string, p feed.Permit) string {
				return actor + " gave the permit number " + number + " to the " + p.TypeName + " permit of " + holder
			}, map[string]any{"permitNumber": number}); e != nil {
			return e
		}
		// Audit the assignment on the source application (convention #11); application_id is
		// null for backfilled permits — those have no application to attach to.
		if row.ApplicationID.Valid {
			if e := q.InsertApplicationEvent(ctx, gen.InsertApplicationEventParams{
				TenantID:      tenantID,
				ApplicationID: uuid.UUID(row.ApplicationID.Bytes),
				FromStatus:    nil,
				ToStatus:      eventPermitNumberAssigned,
				ActorUserID:     pgUUID(&admin),
				ActorIdentityID: pgUUID(feed.CtxIdentityID(ctx)),
				ActorKind:       "admin",
				Note:          "permit number assigned: " + number,
			}); e != nil {
				return e
			}
		}
		return nil
	})
}

// PendingCount returns the number of active permits awaiting an HM permit number (an empty
// permit_number = pending). Drives the admin "Permits" nav badge.
func (s *Service) PendingCount(ctx context.Context, tenantID uuid.UUID) (int, error) {
	var n int64
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		c, e := q.CountPendingPermitNumber(ctx)
		n = c
		return e
	})
	return int(n), err
}
