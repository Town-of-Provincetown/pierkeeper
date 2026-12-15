package applications

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/profile"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
)

// raiseWaitlistFee creates the offline waitlist-fee charge (status 'owed') for an application
// joining a permit type's waitlist, if the type charges one (waitlist_fee_cents > 0), and wraps
// it in a fresh system invoice. It runs inside the caller's tx (q is tx-scoped) so charge +
// invoice are atomic with the waitlist flip. The charge references the application; permit_id
// is left null. Returns the invoice id (uuid.Nil when the fee is 0 — no charge, no invoice)
// so the caller emails it post-commit.
func (s *Service) raiseWaitlistFee(ctx context.Context, q *gen.Queries, tid, appID, permitTypeID, holderID uuid.UUID) (uuid.UUID, error) {
	fee, e := q.GetPermitTypeWaitlistFee(ctx, permitTypeID)
	if e != nil {
		return uuid.Nil, e
	}
	if fee.WaitlistFeeCents <= 0 {
		return uuid.Nil, nil
	}
	chargeID, e := q.CreateCharge(ctx, gen.CreateChargeParams{
		TenantID:      tid,
		HolderUserID:  holderID,
		Kind:          "waitlist_fee",
		ApplicationID: pgUUID(&appID),
		Description:   fee.Name + " waitlist fee",
		AmountCents:   fee.WaitlistFeeCents,
		GlCode:        fee.GlCode,
	})
	if e != nil {
		return uuid.Nil, e
	}
	return invoiceForCharge(ctx, q, tid, holderID, chargeID, fee.Name+" waitlist fee")
}

// Waitlist (HM) moves a submitted/under_review application onto the permit type's waitlist
// and opens the type's waitlist flag (so subsequent NEW applications auto-waitlist — B1).
// waitlisted_at is (re)stamped now() so the app joins the back of the line. There is NO
// retroactive sweep of other submitted apps — only this one moves.
// base feeds the waitlist-fee invoice email's view link (Waitlist never grants, so
// there's no permit link).
func (s *Service) Waitlist(ctx context.Context, tenantID, appID, admin uuid.UUID, base, note string) error {
	var toEmail, typeName string
	var feeInvoiceID uuid.UUID // invoice wrapping the waitlist fee (uuid.Nil = no fee)
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		if e := q.LockWaitlistApplication(ctx, appID); e != nil {
			return e
		}
		app, e := q.GetApplicationForAdmin(ctx, appID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrBadRequest
		} else if e != nil {
			return e
		}
		if !CanTransition(app.Status, StatusWaitlisted) {
			return ErrIllegalTransition
		}
		toEmail = app.ApplicantEmail
		typeName = app.PermitTypeName
		if e := q.SetWaitlisted(ctx, appID); e != nil {
			return e
		}
		if e := q.OpenWaitlistForApplication(ctx, appID); e != nil {
			return e
		}
		// First entry onto the waitlist raises the type's waitlist fee (if any), wrapped
		// in an invoice emailed post-commit.
		if feeInvoiceID, e = s.raiseWaitlistFee(ctx, q, tenantID, appID, app.PermitTypeID, app.UserID); e != nil {
			return e
		}
		from := app.Status
		return recordAppEvent(ctx, q, tenantID, gen.InsertApplicationEventParams{
			TenantID: tenantID, ApplicationID: appID, FromStatus: &from, ToStatus: StatusWaitlisted,
			ActorUserID: pgUUID(&admin), ActorKind: "admin", Note: note,
		}, nil)
	})
	if err != nil {
		return checkoutTransitionError(err)
	}
	s.sendStatus(ctx, tenantID, toEmail, StatusWaitlisted, typeName, "", uuid.Nil, emailMeta{ApplicationID: &appID})
	if feeInvoiceID != uuid.Nil {
		_ = s.SendInvoiceEmail(ctx, tenantID, feeInvoiceID, base) // best-effort
	}
	return nil
}

// Offer (HM) offers the open spot to a waitlisted application (waitlisted → offered) and
// emails the applicant to accept or decline.
func (s *Service) Offer(ctx context.Context, tenantID, appID, admin uuid.UUID) error {
	var toEmail, typeName string
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		em, tn, e := s.offerTx(ctx, q, tenantID, appID, &admin, "admin")
		toEmail, typeName = em, tn
		return e
	})
	if err != nil {
		return err
	}
	s.sendStatus(ctx, tenantID, toEmail, StatusOffered, typeName, "", uuid.Nil, emailMeta{ApplicationID: &appID})
	return nil
}

// OfferNext (HM) offers the open spot to the top WAITLISTED application for a permit type
// (optionally scoped to a mooring field). No-op (nil) when the waitlist is empty.
func (s *Service) OfferNext(ctx context.Context, tenantID, permitTypeID uuid.UUID, fieldID *uuid.UUID, admin uuid.UUID) error {
	var toEmail, typeName string
	var offered bool
	var offeredAppID uuid.UUID
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		em, tn, aid, ok, e := s.offerTopWaitlisted(ctx, q, tenantID, permitTypeID, fieldID, &admin, "admin")
		if e != nil {
			return e
		}
		toEmail, typeName, offeredAppID, offered = em, tn, aid, ok
		return nil
	})
	if err != nil {
		return err
	}
	if offered {
		s.sendStatus(ctx, tenantID, toEmail, StatusOffered, typeName, "", uuid.Nil, emailMeta{ApplicationID: &offeredAppID})
	}
	return nil
}

// offerTx flips one waitlisted application to offered inside an existing tx and records the
// event. actor is nil for a system-driven auto-offer (actor_user_id NULL, actorKind
// 'system'); otherwise the admin's id with actorKind 'admin'. Returns the applicant email +
// type name so the caller can email after commit.
func (s *Service) offerTx(ctx context.Context, q *gen.Queries, tenantID, appID uuid.UUID, actor *uuid.UUID, actorKind string) (toEmail, typeName string, err error) {
	app, e := q.GetApplicationForAdmin(ctx, appID)
	if errors.Is(e, pgx.ErrNoRows) {
		return "", "", ErrBadRequest
	} else if e != nil {
		return "", "", e
	}
	if !CanTransition(app.Status, StatusOffered) {
		return "", "", ErrIllegalTransition
	}
	if e := q.SetApplicationStatus(ctx, gen.SetApplicationStatusParams{ID: appID, Status: StatusOffered}); e != nil {
		return "", "", e
	}
	from := app.Status
	if e := recordAppEvent(ctx, q, tenantID, gen.InsertApplicationEventParams{
		TenantID: tenantID, ApplicationID: appID, FromStatus: &from, ToStatus: StatusOffered,
		ActorUserID: pgUUID(actor), ActorKind: actorKind,
	}, nil); e != nil {
		return "", "", e
	}
	return app.ApplicantEmail, app.PermitTypeName, nil
}

// offerTopWaitlisted offers the next WAITLISTED applicant for typeID (optionally scoped to
// fieldID) within the caller's tx. Returns offered=false (no error) when the waitlist is
// empty. actor is nil for a system-driven offer and the admin's id for an HM-driven offer.
func (s *Service) offerTopWaitlisted(ctx context.Context, q *gen.Queries, tenantID, typeID uuid.UUID, fieldID, actor *uuid.UUID, actorKind string) (email, typeName string, appID uuid.UUID, offered bool, err error) {
	var nextID uuid.UUID
	var e error
	if fieldID != nil {
		nextID, e = q.NextWaitlistedForField(ctx, gen.NextWaitlistedForFieldParams{
			PermitTypeID:   typeID,
			MooringFieldID: pgUUID(fieldID),
		})
	} else {
		nextID, e = q.NextWaitlisted(ctx, typeID)
	}
	if errors.Is(e, pgx.ErrNoRows) {
		return "", "", uuid.Nil, false, nil // empty waitlist → no-op
	} else if e != nil {
		return "", "", uuid.Nil, false, e
	}
	em, tn, e := s.offerTx(ctx, q, tenantID, nextID, actor, actorKind)
	if e != nil {
		return "", "", uuid.Nil, false, e
	}
	return em, tn, nextID, true, nil
}

// nextWaitlistedForMooring selects the next waitlisted application eligible for a freed mooring.
// Inside a mooring field, it prefers that field's waiters and falls back only to unscoped
// (mooring_field_id IS NULL) waiters. Outside all fields, it never selects field_waitlist
// applications, falling back from unscoped waiters to non-field-waitlist applicants.
func nextWaitlistedForMooring(ctx context.Context, q *gen.Queries, mooringID, typeID uuid.UUID) (uuid.UUID, bool, error) {
	fieldID, fe := q.FieldContainingMooring(ctx, mooringID)
	if fe != nil && !errors.Is(fe, pgx.ErrNoRows) {
		return uuid.Nil, false, fe
	}
	if fe == nil {
		if id, e := q.NextWaitlistedForField(ctx, gen.NextWaitlistedForFieldParams{
			PermitTypeID:   typeID,
			MooringFieldID: pgUUID(&fieldID),
		}); e == nil {
			return id, true, nil
		} else if !errors.Is(e, pgx.ErrNoRows) {
			return uuid.Nil, false, e
		}
		if id, e := q.NextWaitlistedUnscoped(ctx, typeID); e == nil {
			return id, true, nil
		} else if !errors.Is(e, pgx.ErrNoRows) {
			return uuid.Nil, false, e
		}
		return uuid.Nil, false, nil
	}
	if id, e := q.NextWaitlistedUnscoped(ctx, typeID); e == nil {
		return id, true, nil
	} else if !errors.Is(e, pgx.ErrNoRows) {
		return uuid.Nil, false, e
	}
	if id, e := q.NextWaitlistedNonFieldWaitlist(ctx, typeID); e == nil {
		return id, true, nil
	} else if !errors.Is(e, pgx.ErrNoRows) {
		return uuid.Nil, false, e
	}
	return uuid.Nil, false, nil
}

// offerFreedMooring offers the EXACT freed mooring to the next WAITLISTED applicant for that
// mooring's field first, falling back only to unscoped (mooring_field_id IS NULL) waiters
// when inside a field. Never crosses into a different mooring field's queue.
func (s *Service) offerFreedMooring(ctx context.Context, q *gen.Queries, tenantID, mooringID, typeID uuid.UUID) (email, typeName string, appID uuid.UUID, offered bool, err error) {
	nextID, found, e := nextWaitlistedForMooring(ctx, q, mooringID, typeID)
	if e != nil {
		return "", "", uuid.Nil, false, e
	}
	if !found {
		return "", "", uuid.Nil, false, nil
	}

	app, e := q.GetApplicationForAdmin(ctx, nextID)
	if errors.Is(e, pgx.ErrNoRows) {
		return "", "", uuid.Nil, false, ErrBadRequest
	} else if e != nil {
		return "", "", uuid.Nil, false, e
	}
	if !CanTransition(app.Status, StatusOffered) {
		return "", "", uuid.Nil, false, ErrIllegalTransition
	}
	// Stamp the exact freed mooring + flip to offered (one update).
	if e := q.OfferFreedMooring(ctx, gen.OfferFreedMooringParams{ID: nextID, OfferedMooringID: pgUUID(&mooringID)}); e != nil {
		return "", "", uuid.Nil, false, e
	}
	// Reserve the mooring for this offer.
	if e := q.SetMooringStatus(ctx, gen.SetMooringStatusParams{ID: mooringID, Status: mooringAppliedFor}); e != nil {
		return "", "", uuid.Nil, false, e
	}
	// System-driven offer event (actor_user_id NULL, kind 'system'), like auto-advance.
	from := app.Status
	if e := recordAppEvent(ctx, q, tenantID, gen.InsertApplicationEventParams{
		TenantID: tenantID, ApplicationID: nextID, FromStatus: &from, ToStatus: StatusOffered,
		ActorUserID: pgUUID(nil), ActorKind: "system",
	}, nil); e != nil {
		return "", "", uuid.Nil, false, e
	}
	return app.ApplicantEmail, app.PermitTypeName, nextID, true, nil
}

// AcceptOffer (applicant) accepts the offered spot. Three paths:
//   - EXACT-SPOT mooring offer (offered_mooring_id set — a freed mooring handed down the line
//     by the expiration sweep / a re-offer): the applicant inherits that exact mooring +
//     coordinates. Grant DIRECTLY at it (acceptFreedMooringOffer) with an empty (pending)
//     permit number — the HM assigns the new number afterward.
//   - other mooring type (no offered_mooring_id): → `approved` (the HM finalizes placement +
//     number in the workspace).
//   - any non-mooring spatial mode: → `granted` (mints the permit; spot auto-assigned at grant).
//
// Position-holding ends in every case.
func (s *Service) AcceptOffer(ctx context.Context, tenantID, appID, userID uuid.UUID, base string) error {
	if err := s.requireOwner(ctx, tenantID, appID, userID); err != nil {
		return err
	}
	// Resolve the path from the application + the type's spatial mode before transitioning.
	var to string
	var exactMooring bool
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		if e := q.LockWaitlistApplication(ctx, appID); e != nil {
			return e
		}
		app, e := q.GetApplicationForAdmin(ctx, appID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrBadRequest
		} else if e != nil {
			return e
		}
		gi, e := q.GetPermitTypeGrantInfo(ctx, app.PermitTypeID)
		if e != nil {
			return e
		}
		if gi.SpatialMode == spatialMooring {
			if app.OfferedMooringID.Valid {
				exactMooring = true
			} else {
				to = StatusApproved
			}
		} else {
			to = StatusGranted
		}
		return nil
	})
	if err != nil {
		return err
	}
	if exactMooring {
		return s.acceptFreedMooringOffer(ctx, tenantID, appID, userID, base)
	}
	// transition handles the granted side-effects (grantPermit) + event + email atomically.
	return s.transition(ctx, tenantID, appID, to, userID, "", "applicant", base, nil)
}

// acceptFreedMooringOffer grants an exact-spot mooring offer (offered_mooring_id set) directly
// at the freed mooring, in ONE tx: assign the mooring to the holder (AssignExistingMooring →
// 'assigned', owner = applicant, EMPTY permit_number ⇒ pending), mint the permit referencing
// that mooring with an empty number, flip the app to 'granted', clear offered_mooring_id, and
// write the event. The empty number is the pending signal — the HM assigns the real number
// afterward (notifyAdminsPermitNeedsNumber, post-commit). The applicant inherits the exact spot.
func (s *Service) acceptFreedMooringOffer(ctx context.Context, tenantID, appID, userID uuid.UUID, base string) error {
	var toEmail, typeName, holderName string
	var grantedPermitID uuid.UUID
	var grantInvoiceID uuid.UUID // invoice wrapping the grant's permit fee (uuid.Nil = $0)
	var grantedConds permitConditions
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		if e := q.LockWaitlistApplication(ctx, appID); e != nil {
			return e
		}
		app, e := q.GetApplicationForAdmin(ctx, appID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrBadRequest
		} else if e != nil {
			return e
		}
		if !CanTransition(app.Status, StatusGranted) {
			return ErrIllegalTransition
		}
		if !app.OfferedMooringID.Valid {
			return ErrBadRequest
		}
		toEmail = app.ApplicantEmail
		typeName = app.PermitTypeName
		if app.ApplicantName != nil {
			holderName = *app.ApplicantName
		}
		gi, e := q.GetPermitTypeGrantInfo(ctx, app.PermitTypeID)
		if e != nil {
			return e
		}
		mid := uuid.UUID(app.OfferedMooringID.Bytes)
		// Size the swing radius from the application's snapshotted vessel LOA (nil → NULL).
		var reservedRadius *float64
		if app.VesselLoaFt != nil {
			r := spatial.SwingRadiusM(*app.VesselLoaFt, tenantAllowanceM(ctx, q, tenantID))
			reservedRadius = &r
		}
		// Assign the freed mooring to the new holder with an EMPTY permit number (pending).
		n, e := q.AssignExistingMooring(ctx, gen.AssignExistingMooringParams{
			ID: mid, OwnerUserID: pgUUID(&userID),
			PermitNumber: "", HolderName: holderName,
			VesselName: app.VesselName, VesselType: app.VesselType, VesselLoaFt: app.VesselLoaFt,
			ReservedRadiusM: reservedRadius,
		})
		if e != nil {
			return e
		}
		if n == 0 {
			return ErrIllegalTransition
		}
		// Point the application at the inherited mooring and clear the offer pointer.
		if e := q.SetApplicationMooring(ctx, gen.SetApplicationMooringParams{ID: appID, MooringID: pgUUID(&mid)}); e != nil {
			return e
		}
		if e := q.ClearOfferedMooring(ctx, appID); e != nil {
			return e
		}
		// Mint the permit at the freed mooring with an empty (pending) number. Conditional
		// follows the holder's profile completeness, mirroring the normal grant arm.
		pschema, e := loadProfileSchema(ctx, q)
		if e != nil {
			return e
		}
		holderIdentity, e := holderIdentityID(ctx, q, app.UserID)
		if e != nil {
			return e
		}
		pvalues, e := loadProfileValues(ctx, q, holderIdentity)
		if e != nil {
			return e
		}
		conditional := !profile.ProfileComplete(pschema, pvalues)
		permitID, issuedAt, e := s.grantPermit(ctx, q, tenantID, app, gi.BillingPeriod, gi.ExpirationMode, int(gi.ExpirationIntervalMonths), "", &mid, nil, conditional, app.FieldValues, gi.StandardConditions, "")
		if e != nil {
			return e
		}
		if e := recordMooringTenureGrant(ctx, q, tenantID, mid, app.UserID, permitID, &appID, app.VesselID, issuedAt, issuedAt, "offer_accept", userID); e != nil {
			return e
		}
		grantedPermitID = permitID
		grantedConds = permitConditions{Standard: strings.TrimSpace(gi.StandardConditions)}
		// Raise the permit-fee charge (offline; status 'owed') for this grant, wrapped in
		// a fresh system invoice (emailed post-commit); skip when free.
		if gi.PriceCents > 0 {
			chargeID, e := q.CreateCharge(ctx, gen.CreateChargeParams{
				TenantID: tenantID, HolderUserID: app.UserID, Kind: "permit_fee",
				PermitID: pgUUID(&permitID), Description: permitNoun(gi.Name),
				AmountCents: gi.PriceCents, GlCode: gi.GlCode,
			})
			if e != nil {
				return e
			}
			if grantInvoiceID, e = invoiceForCharge(ctx, q, tenantID, app.UserID, chargeID, permitNoun(gi.Name)); e != nil {
				return e
			}
		}
		if e := q.SetApplicationStatus(ctx, gen.SetApplicationStatusParams{ID: appID, Status: StatusGranted}); e != nil {
			return e
		}
		from := app.Status
		return recordAppEvent(ctx, q, tenantID, gen.InsertApplicationEventParams{
			TenantID: tenantID, ApplicationID: appID, FromStatus: &from, ToStatus: StatusGranted,
			ActorUserID: pgUUID(&userID), ActorKind: "applicant",
		}, map[string]any{"conditional": conditional})
	})
	if err != nil {
		return err
	}
	// One email for the grant and its fee (best-effort).
	s.sendGrantEmails(ctx, tenantID, toEmail, typeName, base, grantedPermitID, grantInvoiceID, grantedConds, emailMeta{ApplicationID: &appID}, true, true)
	// The exact-spot grant landed with no permit number; the HM assigns one to finalize.
	s.notifyAdminsPermitNeedsNumber(ctx, tenantID, holderName, typeName)
	return nil
}

// DeclineOffer (applicant) declines the offered spot. If stay is true the application returns
// to `waitlisted` WITHOUT touching waitlisted_at (so its FIFO position is preserved); else it
// is withdrawn. EITHER WAY the spot auto-advances to the next waitlisted applicant (offered +
// emailed) in the SAME transaction.
func (s *Service) DeclineOffer(ctx context.Context, tenantID, appID, userID uuid.UUID, stay bool) error {
	if err := s.requireOwner(ctx, tenantID, appID, userID); err != nil {
		return err
	}
	to := StatusWithdrawn
	if stay {
		to = StatusWaitlisted
	}
	var nextEmail, nextType string
	var nextOffered bool
	var nextAppID uuid.UUID
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		if e := q.LockWaitlistApplication(ctx, appID); e != nil {
			return e
		}
		app, e := q.GetApplicationForAdmin(ctx, appID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrBadRequest
		} else if e != nil {
			return e
		}
		if app.Status != StatusOffered || !CanTransition(app.Status, to) {
			return ErrIllegalTransition
		}
		if e := q.RecordRejectedMooringOffer(ctx, appID); e != nil {
			return e
		}
		permitTypeID := app.PermitTypeID

		// Auto-advance BEFORE flipping this app: offer the open spot to the next waitlisted
		// applicant (system actor). NextWaitlisted only selects status='waitlisted', and this
		// app is still 'offered' here — so even a decline-to-stay (which would make this app
		// waitlisted again) can't re-offer itself.
		//
		// EXACT-SPOT decline (offered_mooring_id set — a freed mooring handed to this app):
		// re-offer that SAME freed mooring to the next in line; if there's no taker, the freed
		// mooring is hidden ('expired'). Then clear THIS app's pointer so it no longer holds it.
		if app.OfferedMooringID.Valid {
			mid := uuid.UUID(app.OfferedMooringID.Bytes)
			var em, tn string
			var aid uuid.UUID
			var ok bool
			em, tn, aid, ok, e = s.offerFreedMooring(ctx, q, tenantID, mid, permitTypeID)
			if e != nil {
				return e
			}
			nextEmail, nextType, nextAppID, nextOffered = em, tn, aid, ok
			if !ok {
				if e := q.SetMooringStatus(ctx, gen.SetMooringStatusParams{ID: mid, Status: mooringExpired}); e != nil {
					return e
				}
			}
			if e := q.ClearOfferedMooring(ctx, appID); e != nil {
				return e
			}
		} else {
			var em, tn string
			var aid uuid.UUID
			var ok bool
			em, tn, aid, ok, e = s.offerTopWaitlisted(ctx, q, tenantID, permitTypeID, pgUUIDPtr(app.MooringFieldID), nil, "system")
			if e != nil {
				return e
			}
			nextEmail, nextType, nextAppID, nextOffered = em, tn, aid, ok
		}

		// Status-only update. For stay this is critical: SetApplicationStatus does NOT touch
		// waitlisted_at, so the original timestamp (and thus FIFO position) is preserved —
		// unlike SetWaitlisted which would restamp it to now().
		if e := q.SetApplicationStatus(ctx, gen.SetApplicationStatusParams{ID: appID, Status: to}); e != nil {
			return e
		}
		// Declining to leave (stay=false → withdrawn) voids any still-owed waitlist fee
		// (+ invoice sync); declining-to-stay keeps the application waitlisted, so its
		// fee stays owed.
		if !stay {
			voided, e := q.VoidOwedWaitlistChargesForApplication(ctx, pgUUID(&appID))
			if e != nil {
				return e
			}
			if e := syncVoidedInvoices(ctx, q, voided); e != nil {
				return e
			}
		}
		from := app.Status
		return recordAppEvent(ctx, q, tenantID, gen.InsertApplicationEventParams{
			TenantID: tenantID, ApplicationID: appID, FromStatus: &from, ToStatus: to,
			ActorUserID: pgUUID(&userID), ActorKind: "applicant",
		}, nil)
	})
	if err != nil {
		return checkoutTransitionError(err)
	}
	if nextOffered {
		s.sendStatus(ctx, tenantID, nextEmail, StatusOffered, nextType, "", uuid.Nil, emailMeta{ApplicationID: &nextAppID})
	}
	return nil
}

// WaitlistEntry is one row of a permit type's ordered waitlist (admin view).
type WaitlistEntry struct {
	ID               uuid.UUID  `json:"id"`
	Status           string     `json:"status"`
	Position         int        `json:"position"`
	Email            string     `json:"email"`
	DisplayName      *string    `json:"displayName"`
	VesselName       *string    `json:"vesselName"`
	VesselLengthFt   *float64   `json:"vesselLengthFt"`
	WaitlistedAt     string     `json:"waitlistedAt"` // RFC3339, or "" if unset
	MooringFieldID   *uuid.UUID `json:"mooringFieldId,omitempty"`
	MooringFieldName *string    `json:"mooringFieldName,omitempty"`
	Suppressed       bool       `json:"suppressed"`
	RedactedFields   []string   `json:"redactedFields"`
}

// ListWaitlist returns the FIFO-ordered waitlist for a permit type (optionally scoped to one mooring field).
func (s *Service) ListWaitlist(ctx context.Context, tenantID, permitTypeID uuid.UUID, fieldID *uuid.UUID) ([]WaitlistEntry, error) {
	var out []WaitlistEntry
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		rows, e := q.ListWaitlistForType(ctx, gen.ListWaitlistForTypeParams{
			PermitTypeID:   permitTypeID,
			MooringFieldID: pgUUID(fieldID),
		})
		if e != nil {
			return e
		}
		for _, r := range rows {
			at := ""
			if r.WaitlistedAt.Valid {
				at = r.WaitlistedAt.Time.UTC().Format("2006-01-02T15:04:05Z07:00")
			}
			var dn *string
			if r.DisplayName != "" {
				s := r.DisplayName
				dn = &s
			}
			var vn *string
			if r.VesselName != "" {
				s := r.VesselName
				vn = &s
			}
			var vl *float64
			if r.VesselLoaFt > 0 {
				l := r.VesselLoaFt
				vl = &l
			}
			var mfName *string
			if r.MooringFieldName != "" {
				s := r.MooringFieldName
				mfName = &s
			}
			var pub struct {
				Suppressed     *bool    `json:"suppressed"`
				RedactedFields []string `json:"redactedFields"`
			}
			suppressed := true
			redacted := []string{}
			if json.Unmarshal(r.PublicWaitlistDetails, &pub) == nil && pub.Suppressed != nil {
				suppressed = *pub.Suppressed
				if pub.RedactedFields != nil {
					redacted = pub.RedactedFields
				}
			}
			out = append(out, WaitlistEntry{
				ID: r.ID, Status: r.Status, Position: int(r.Position),
				Email: r.Email, DisplayName: dn,
				VesselName: vn, VesselLengthFt: vl,
				WaitlistedAt: at, MooringFieldID: pgUUIDPtr(r.MooringFieldID),
				MooringFieldName: mfName,
				Suppressed: suppressed, RedactedFields: redacted,
			})
		}
		return nil
	})
	return out, err
}

// waitlistInfo returns the FIFO position + size for an application, but only when its status
// places it on the waitlist (waitlisted/offered); otherwise both are nil. Callers populate
// the DTO's WaitlistPosition/WaitlistSize from this.
func waitlistInfo(ctx context.Context, q *gen.Queries, appID uuid.UUID, status string) (*int, *int) {
	if status != StatusWaitlisted && status != StatusOffered {
		return nil, nil
	}
	row, err := q.WaitlistPosition(ctx, appID)
	if err != nil {
		return nil, nil
	}
	pos := int(row.Pos)
	sz := int(row.Sz)
	return &pos, &sz
}
