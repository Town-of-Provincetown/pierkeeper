package applications

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
)

// Billing periods a permit type can declare (mirrors permit_types.billing_period).
const (
	periodOneTime  = "one_time"
	periodDaily    = "daily"
	periodWeekly   = "weekly"
	periodMonthly  = "monthly"
	periodSeasonal = "seasonal"
	periodAnnual   = "annual"
)

// addPeriod returns the validity end for a permit issued on `today` for the given
// billing period. one_time has no end (the bool is false → NULL period_end).
// Calendar-correct month/year math via AddDate; seasonal ≈ +6 months (kept simple).
func addPeriod(today time.Time, billingPeriod string) (time.Time, bool) {
	switch billingPeriod {
	case periodDaily:
		return today.AddDate(0, 0, 1), true
	case periodWeekly:
		return today.AddDate(0, 0, 7), true
	case periodMonthly:
		return today.AddDate(0, 1, 0), true
	case periodSeasonal:
		return today.AddDate(0, 6, 0), true
	case periodAnnual:
		return today.AddDate(1, 0, 0), true
	case periodOneTime:
		fallthrough
	default:
		return time.Time{}, false
	}
}

// Permit-type expiration modes (mirrors permit_types.expiration_mode).
const (
	expireBillingPeriod = "billing_period"
	expireNone          = "none"
	expireInterval      = "interval"
	expireCalendarYear  = "calendar_year_end"
)

// permitExpiry computes a granted permit's expiry (period_end) on `today` from the permit
// type's expiration policy. It is pure — a function of (today, policy) with no time.Now()
// inside — so it's unit-testable. The bool is false → NULL period_end (no expiry).
//
//	billing_period    → addPeriod(today, billingPeriod) (today's behavior; the default).
//	none              → never expires.
//	interval          → today + intervalMonths (requires intervalMonths >= 1; else NULL).
//	calendar_year_end → Dec 31 of today's year.
func permitExpiry(today time.Time, mode string, intervalMonths int, billingPeriod string) (time.Time, bool) {
	switch mode {
	case expireNone:
		return time.Time{}, false
	case expireInterval:
		if intervalMonths < 1 {
			return time.Time{}, false
		}
		return today.AddDate(0, intervalMonths, 0), true
	case expireCalendarYear:
		return time.Date(today.Year(), time.December, 31, 0, 0, 0, 0, today.Location()), true
	case expireBillingPeriod:
		fallthrough
	default:
		return addPeriod(today, billingPeriod)
	}
}

// pgDate wraps a time.Time as a valid pgtype.Date (date-only).
func pgDate(t time.Time) pgtype.Date {
	return pgtype.Date{Time: t, Valid: true}
}

// MaxConditionsRunes is the maximum length for standard or special permit conditions.
const MaxConditionsRunes = 5000

// ErrSpecialConditionsTooLong is returned when specialConditions exceeds MaxConditionsRunes.
var ErrSpecialConditionsTooLong = errors.New("special conditions must be 5000 characters or fewer")

func validateSpecialConditions(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if utf8.RuneCountInString(trimmed) > MaxConditionsRunes {
		return "", ErrSpecialConditionsTooLong
	}
	return trimmed, nil
}

// grantPermit inserts the granted permit instance for an application being granted.
// It runs inside the grant transaction (q is the tx-scoped Queries) so the insert is
// atomic with the status flip + mooring/unit side-effects. permitNumber comes from the
// HM's grant decision (opts) and is the same number snapshotted onto the mooring (if any).
// mooringID is non-nil for spatial_mode='mooring'. unitID is the inventory unit to occupy for
// spatial_mode='inventory'; nil → fall back to the application's own inventory_unit_id (the
// unit it picked at submit). A waitlisted inventory application with no chosen unit is
// auto-assigned an open unit at grant, passed here as unitID. conditional marks the permit as granted
// while the holder's required applicant profile was incomplete (it auto-clears on completion).
// fieldValues holds the merged jsonb (applicant values + the HM-assigned values filled at
// grant) to stamp onto the granted permit's field_values. expirationMode +
// expirationIntervalMonths (with billingPeriod) drive the computed expiry (period_end) via
// permitExpiry — the default 'billing_period' reproduces the legacy addPeriod behavior.
func (s *Service) grantPermit(ctx context.Context, q *gen.Queries, tid uuid.UUID, app gen.GetApplicationForAdminRow, billingPeriod, expirationMode string, expirationIntervalMonths int, permitNumber string, mooringID, unitID *uuid.UUID, conditional bool, fieldValues []byte, standardConditions, specialConditions string) (uuid.UUID, time.Time, error) {
	today := time.Now().UTC()
	start := pgDate(today)
	end := pgtype.Date{} // NULL unless the policy defines an expiry
	if e, ok := permitExpiry(today, expirationMode, expirationIntervalMonths, billingPeriod); ok {
		end = pgDate(e)
	}

	// Default the occupied unit to the application's own choice; an auto-assigned unit
	// (unitID) overrides it on the waitlist-grant path.
	unit := app.InventoryUnitID
	if unitID != nil {
		unit = pgUUID(unitID)
	}

	id, err := q.CreatePermit(ctx, gen.CreatePermitParams{
		TenantID:           tid,
		PermitTypeID:       app.PermitTypeID,
		ApplicationID:      pgtype.UUID{Bytes: app.ID, Valid: true},
		HolderUserID:       app.UserID,
		PermitNumber:       permitNumber,
		Status:             "active",
		PeriodStart:        start,
		PeriodEnd:          end,
		FieldValues:        fieldValues,
		MooringID:          pgUUID(mooringID),
		InventoryUnitID:    unit,
		Conditional:        conditional,
		StandardConditions: strings.TrimSpace(standardConditions),
		SpecialConditions:  strings.TrimSpace(specialConditions),
	})
	if err != nil {
		return uuid.Nil, time.Time{}, mapCreatePermitErr(err)
	}
	if mooringID != nil && app.VesselID.Valid {
		if _, err := q.CreatePermitVessel(ctx, gen.CreatePermitVesselParams{
			TenantID:          tid,
			PermitID:          id,
			VesselID:          app.VesselID.Bytes,
			Status:            "approved",
			IsPrimary:         true,
			RequestedByUserID: pgtype.UUID{Bytes: app.UserID, Valid: true},
		}); err != nil {
			return uuid.Nil, time.Time{}, err
		}
	}
	return id, today, nil
}

// mapCreatePermitErr turns a unique violation from CreatePermit into the error a person can
// act on (409 either way):
//   - permits_active_unit_key (one active permit per unit): a race that passed the in-tx
//     check still loses here → ErrSpotUnavailable, the same answer as the check;
//   - the per-tenant unique permit_number (migration 0058) → ErrPermitNumberTaken.
//
// Any other error is returned as it is.
func mapCreatePermitErr(err error) error {
	switch {
	case pgerr.IsConstraint(err, "permits_active_unit_key"):
		return ErrSpotUnavailable
	case pgerr.IsUniqueViolation(err):
		return ErrPermitNumberTaken
	}
	return err
}

// loaFtOrZero unwraps the application's snapshotted LOA. A nil length means "no vessel
// recorded", which billing.PermitFeeCents treats as unknown (minimum, not a guess).
func loaFtOrZero(loaFt *float64) float64 {
	if loaFt == nil {
		return 0
	}
	return *loaFt
}

// permitChargeDescription labels the invoice line. A flat type reads "Dock Box permit";
// a per-foot type shows the arithmetic ("Mooring permit (32 ft @ $8.00/ft)") so the
// holder can check the bill against their own boat without calling the harbormaster.
func permitChargeDescription(typeName, mode string, rateCents int, loaFt *float64) string {
	base := permitNoun(typeName)
	if mode != billing.PricingModePerFoot || loaFt == nil || *loaFt <= 0 {
		return base
	}
	return fmt.Sprintf("%s (%s ft @ %s/ft)", base, trimFloat(*loaFt), money(rateCents))
}

// permitNoun names the thing being charged for. Municipalities name their permit types both
// ways — "Dock Box" and "Mooring permit" — so appending " permit" unconditionally produced
// "Mooring permit permit" on a real invoice and a real invoice email. Append it only when the
// name does not already say it.
func permitNoun(typeName string) string {
	name := strings.TrimSpace(typeName)
	if name == "" {
		return "Permit"
	}
	if strings.HasSuffix(strings.ToLower(name), "permit") {
		return name
	}
	return name + " permit"
}

// trimFloat renders a length without trailing zeros: 32 not 32.00, 32.5 not 32.50.
func trimFloat(v float64) string {
	s := strconv.FormatFloat(v, 'f', -1, 64)
	return s
}

// money renders integer cents as dollars for a human-readable charge description.
func money(cents int) string {
	sign := ""
	if cents < 0 {
		sign, cents = "-", -cents
	}
	return fmt.Sprintf("%s$%d.%02d", sign, cents/100, cents%100)
}
