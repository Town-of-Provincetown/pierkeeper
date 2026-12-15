package applications

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
)

// ErrNotRenewable is returned when a permit can't be renewed by the holder: the type isn't
// renewable, the permit has no expiry, or the renewal window is closed. The handler maps it
// to 409.
var ErrNotRenewable = errors.New("permit not renewable")

// renewExpiry computes the NEXT term's end, chained from the permit's CURRENT period_end
// (so consecutive renewals don't drift). It is pure — a function of (currentEnd, policy) —
// so it's unit-testable. The bool is false → no renewal (a non-expiring 'none' permit isn't
// renewable). Mirrors permitExpiry's mode switch but anchors on currentEnd, not today.
//
//	interval          → currentEnd + intervalMonths (requires intervalMonths >= 1; else false).
//	calendar_year_end → Dec 31 of currentEnd.Year()+1 (the next year-end).
//	billing_period    → addPeriod(currentEnd, billingPeriod).
//	none              → (zero, false).
func renewExpiry(currentEnd time.Time, mode string, intervalMonths int, billingPeriod string) (time.Time, bool) {
	switch mode {
	case expireNone:
		return time.Time{}, false
	case expireInterval:
		if intervalMonths < 1 {
			return time.Time{}, false
		}
		return currentEnd.AddDate(0, intervalMonths, 0), true
	case expireCalendarYear:
		return time.Date(currentEnd.Year()+1, time.December, 31, 0, 0, 0, 0, currentEnd.Location()), true
	case expireBillingPeriod:
		fallthrough
	default:
		return addPeriod(currentEnd, billingPeriod)
	}
}

// renewableNow reports whether the holder may renew right now. It is pure (today is injected).
// True iff the type is renewable, the permit has an expiry (periodEnd != nil), and today is on
// or before the grace end (periodEnd + graceDays) — the holder may renew anytime up through the
// grace end, so early renewal is allowed. A nil periodEnd (no expiry) is never renewable.
func renewableNow(renewable bool, periodEnd *time.Time, graceDays int, today time.Time) bool {
	if !renewable || periodEnd == nil {
		return false
	}
	graceEnd := periodEnd.AddDate(0, 0, graceDays)
	return !today.After(graceEnd)
}

// RenewPermit (boater, holder-scoped) extends the holder's permit by one term: it sets the
// permit active, advances the period (start = old end, end = renewExpiry(old end, …)), and
// CLEARS the permit number (→ pending — the HM must assign a new one via the existing
// assign-number flow). It raises a renewal permit_fee charge for the new term (snapshotting
// the type price + GL code; $0 → no charge) and best-effort notifies the HM that a number is
// needed. All DB work runs in one WithTenantTx (RLS); the notify is post-commit.
//
// Guards (→ ErrNotRenewable, handler 409): the permit isn't active (revoked or expired),
// the type isn't renewable, the permit has no expiry,
// or the renewal window is closed (today > period_end + renewal_grace_days). An unknown permit
// (or not the caller's) → ErrNotFound (handler 404).
func (s *Service) RenewPermit(ctx context.Context, tenantID, holder, permitID uuid.UUID, base string) error {
	today := time.Now().UTC()
	var (
		holderName string
		typeName   string
		// renewInvoiceID wraps the renewal charge (uuid.Nil for a $0 type) — emailed post-commit.
		renewInvoiceID uuid.UUID
	)
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		p, e := q.GetPermitForRenewal(ctx, gen.GetPermitForRenewalParams{ID: permitID, HolderUserID: holder})
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrNotFound
		} else if e != nil {
			return e
		}

		// Only an active permit renews. A revoked permit must not come back to life, and an
		// expired one is past its grace window (the sweep expires a permit only after the
		// grace end), so it is closed too.
		if p.Status != "active" {
			return ErrNotRenewable
		}

		// The window check needs an expiry; a NULL period_end is never renewable.
		var endPtr *time.Time
		if p.PeriodEnd.Valid {
			t := p.PeriodEnd.Time
			endPtr = &t
		}
		if !renewableNow(p.Renewable, endPtr, int(p.RenewalGraceDays), today) {
			return ErrNotRenewable
		}

		newEnd, ok := renewExpiry(*endPtr, p.ExpirationMode, int(p.ExpirationIntervalMonths), p.BillingPeriod)
		if !ok {
			// The type's policy yields no next term (e.g. 'none' or interval < 1) — not renewable.
			return ErrNotRenewable
		}

		// Extend the term and clear the number (→ pending). period_start = the old period_end so
		// the new term chains cleanly off the prior one.
		if _, e := q.RenewPermit(ctx, gen.RenewPermitParams{
			ID:           permitID,
			HolderUserID: holder,
			PeriodStart:  pgDate(*endPtr),
			PeriodEnd:    pgDate(newEnd),
		}); e != nil {
			return mapRenewPermitErr(e)
		}

		// Record the renewal tenure transition atomically in mooring_tenure_history (closing the
		// prior interval as 'renewed' and opening the new 'renewal' term) without touching
		// moorings.physical_state.
		if p.MooringID.Valid {
			mid := uuid.UUID(p.MooringID.Bytes)
			if _, e := s.restoreReservedMooring(ctx, q, p.MooringID); e != nil {
				return e
			}
			now := time.Now().UTC()
			if e := closeMooringTenureForPermit(ctx, q, mid, permitID, *endPtr, now, "renewed", holder); e != nil {
				return e
			}
			ptc, e := q.GetPermitTenureContext(ctx, permitID)
			if e != nil {
				return e
			}
			if e := recordMooringTenureGrant(ctx, q, tenantID, mid, holder, permitID, pgUUIDPtr(p.ApplicationID), ptc.VesselID, *endPtr, now, "renewal", holder); e != nil {
				return mapRenewPermitErr(e)
			}
		}

		// Raise the renewal permit_fee charge (offline; 'owed') for the new term, snapshotting the
		// type price + GL code — same shape as the grant charge, wrapped in a fresh system
		// invoice (emailed post-commit). Skip a free ($0) type.
		// Per-foot renewals reprice against the holder's CURRENT vessel length (the query
		// re-reads it, falling back to the grant-time snapshot if the boat is gone), so a
		// bigger boat costs more next term without the HM re-issuing the permit.
		var renewLoa *float64
		if p.ChargeLoaFt > 0 {
			l := p.ChargeLoaFt
			renewLoa = &l
		}
		feeCents := billing.PermitFeeCents(p.PricingMode, int(p.PriceCents), p.ChargeLoaFt, int(p.MinimumChargeCents))
		if feeCents > 0 {
			desc := permitChargeDescription(p.PermitTypeName, p.PricingMode, int(p.PriceCents), renewLoa) + " renewal"
			chargeID, e := q.CreateCharge(ctx, gen.CreateChargeParams{
				TenantID:     tenantID,
				HolderUserID: holder,
				Kind:         "permit_fee",
				PermitID:     pgUUID(&permitID),
				Description:  desc,
				AmountCents:  int32(feeCents),
				GlCode:       p.GlCode,
			})
			if e != nil {
				return e
			}
			if renewInvoiceID, e = invoiceForCharge(ctx, q, tenantID, holder, chargeID, desc); e != nil {
				return e
			}
		}

		if e := recordPermitFeed(ctx, q, tenantID, permitID, "permit.renewed", feed.ActorResident, feed.Member(holder),
			func(actor, _ string, p feed.Permit) string {
				return actor + " renewed the " + p.TypeName + " permit until " + newEnd.Format("Jan 2, 2006")
			}, map[string]any{"periodEnd": newEnd.Format("2006-01-02")}); e != nil {
			return e
		}
		// Audit on the source application (convention #11), when there is one (null for backfilled
		// permits). Mirrors AssignPermitNumber's permit-level (from_status NULL) event.
		if p.ApplicationID.Valid {
			if e := q.InsertApplicationEvent(ctx, gen.InsertApplicationEventParams{
				TenantID:      tenantID,
				ApplicationID: uuid.UUID(p.ApplicationID.Bytes),
				FromStatus:    nil,
				ToStatus:      eventPermitRenewed,
				ActorUserID:     pgUUID(&holder),
				ActorIdentityID: pgUUID(feed.CtxIdentityID(ctx)),
				ActorKind:       "applicant",
				Note:          "permit renewed; new term ends " + newEnd.Format("2006-01-02"),
			}); e != nil {
				return e
			}
		}

		holderName = nameOrEmpty(p.HolderName)
		typeName = p.PermitTypeName
		return nil
	})
	if err != nil {
		return err
	}
	// Best-effort, after commit: the renewal invoice email to the holder, then the HM
	// notify — the renewed permit's number is now pending; the HM must assign a new one
	// (reuses the existing pending badge + assign-number flow).
	if renewInvoiceID != uuid.Nil {
		_ = s.SendInvoiceEmail(ctx, tenantID, renewInvoiceID, base)
	}
	s.notifyAdminsPermitNeedsNumber(ctx, tenantID, holderName, typeName)
	return nil
}

// mapRenewPermitErr turns the renewal update's refusals into ErrNotRenewable (409):
//   - 0 rows: the permit stopped being active between the read and the update;
//   - permits_active_unit_key: another active permit holds the same inventory unit. The
//     status guard should make this impossible; this is the backstop, so a person never
//     gets a raw 500.
//
// Any other error is returned as it is.
func mapRenewPermitErr(err error) error {
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return ErrNotRenewable
	case errors.Is(err, ErrIllegalTransition):
		return ErrNotRenewable
	case pgerr.IsConstraint(err, "permits_active_unit_key"):
		return ErrNotRenewable
	case pgerr.IsConstraint(err, constraintActiveMooringTenure):
		return ErrNotRenewable
	}
	return err
}

// eventPermitRenewed is the audit action recorded on a permit's source application when the
// holder renews it. A permit-level entry (from_status NULL), like the assign-number/revoke audits.
const eventPermitRenewed = "permit_renewed"

// nameOrEmpty dereferences a nullable holder-name string ("" when nil).
func nameOrEmpty(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
