package applications

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
)

// eventPermitRevoked is the audit action recorded on a permit's source application when the
// HM revokes the granted permit. It is a permit-level audit entry (not an application status
// transition), so it is written with from_status NULL.
const eventPermitRevoked = "permit_revoked"

// RevokePermit (HM) revokes an active permit, freeing its slot/spot for reuse. When the
// permit's type has waitlist_auto_offer set, the freed spot is immediately offered to the
// top waitlisted applicant (system-driven, in the SAME tx); otherwise nothing further
// happens (the HM offers manually via "Offer to next"). Revoking an unknown permit →
// ErrNotFound (404); a non-active permit → ErrIllegalTransition (409). The destructive
// revoke is audited (convention #11): an event is written on the permit's source application
// recording the admin actor (skipped for backfilled permits that have no source application).
func (s *Service) RevokePermit(ctx context.Context, tenantID, permitID, admin uuid.UUID) error {
	var nextEmail, nextType string
	var nextOffered bool
	var nextAppID uuid.UUID
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		p, e := q.GetPermitForRevoke(ctx, permitID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrNotFound
		} else if e != nil {
			return e
		}
		if p.Status != "active" {
			return ErrIllegalTransition
		}
		if e := q.RevokePermit(ctx, permitID); e != nil {
			return e
		}
		ptc, e := q.GetPermitTenureContext(ctx, permitID)
		if e != nil && !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		if e == nil && ptc.MooringID.Valid {
			now := time.Now().UTC()
			if ce := closeMooringTenureForPermit(ctx, q, uuid.UUID(ptc.MooringID.Bytes), permitID, now, now, "revoked", admin); ce != nil {
				return ce
			}
		}
		if e := recordPermitFeed(ctx, q, tenantID, permitID, "permit.revoked", feed.ActorStaff, feed.Member(admin),
			func(actor, holder string, p feed.Permit) string {
				return actor + " revoked the " + p.Label() + " of " + holder
			}, nil); e != nil {
			return e
		}

		// A revoked permit carries no outstanding balance — void any still-owed charges on it
		// (e.g. its permit_fee) and sync their invoices. Already-paid charges stand
		// (refunds are out of scope).
		voided, e := q.VoidOwedChargesForPermit(ctx, pgUUID(&permitID))
		if e != nil {
			return e
		}
		if e := syncVoidedInvoices(ctx, q, voided); e != nil {
			return e
		}

		// Audit the revoke on the source application (convention #11). application_id is null
		// for backfilled permits (migration 0025) — those have no application to attach to.
		if p.ApplicationID.Valid {
			if e := q.InsertApplicationEvent(ctx, gen.InsertApplicationEventParams{
				TenantID:      tenantID,
				ApplicationID: uuid.UUID(p.ApplicationID.Bytes),
				FromStatus:    nil,
				ToStatus:      eventPermitRevoked,
				ActorUserID:     pgUUID(&admin),
				ActorIdentityID: pgUUID(feed.CtxIdentityID(ctx)),
				ActorKind:       "admin",
				Note:          "permit revoked",
			}); e != nil {
				return e
			}
		}

		// Auto-offer the freed slot to the next waitlisted applicant, if the type opts in.
		auto, e := q.GetPermitTypeWaitlistAutoOffer(ctx, p.PermitTypeID)
		if e != nil {
			return e
		}
		if !auto {
			return nil
		}
		// System-driven offer (actor nil, kind 'system'), atomic with the revoke; no-op when
		// the waitlist is empty. For mooring permits, prefer waiters in the mooring's field
		// first and fall back only to unscoped (mooring_field_id IS NULL) waiters.
		var em, tn string
		var aid uuid.UUID
		var ok bool
		if ptc.MooringID.Valid {
			mid := uuid.UUID(ptc.MooringID.Bytes)
			nextID, found, ne := nextWaitlistedForMooring(ctx, q, mid, p.PermitTypeID)
			if ne != nil {
				return ne
			}
			if found {
				em, tn, e = s.offerTx(ctx, q, tenantID, nextID, nil, "system")
				if e != nil {
					return e
				}
				aid = nextID
				ok = true
			}
		} else {
			em, tn, aid, ok, e = s.offerTopWaitlisted(ctx, q, tenantID, p.PermitTypeID, nil, nil, "system")
			if e != nil {
				return e
			}
		}
		nextEmail, nextType, nextAppID, nextOffered = em, tn, aid, ok
		return nil
	})
	if err != nil {
		return checkoutTransitionError(err)
	}
	if nextOffered {
		s.sendStatus(ctx, tenantID, nextEmail, StatusOffered, nextType, "", uuid.Nil, emailMeta{ApplicationID: &nextAppID})
	}
	return nil
}
