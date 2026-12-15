package applications

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/email"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
)

// Mooring lifecycle statuses driven by the expiration sweep (migration 0042). The base set
// (available/applied_for/assigned/inactive) lives in migration 0014; these are the
// expiration additions. removed/derelict are set by HM actions in slice 3b (not the sweep).
const (
	mooringAssigned        = "assigned"
	mooringAppliedFor      = "applied_for"
	mooringExpiredReserved = "expired_reserved" // permit lapsed into its renewal grace window
	mooringExpired         = "expired"          // permit fully lapsed, no waitlist taker (hidden)

	emailKindRenewalNotice  = "renewal_notice"
	emailKindRenewalWarning = "renewal_warning"
	chartMagenta            = "#C8197C"
)

type renewalEmail struct {
	kind         string
	permitID     uuid.UUID
	appID        *uuid.UUID
	holderUserID uuid.UUID
	holderEmail  string
	typeName     string
	permitNumber string
	periodEnd    time.Time
	graceDays    int
}

// ProcessExpirations runs the daily expiration sweep for one tenant, evaluated against
// `today`. It is idempotent (running it twice on the same day is a no-op): permit expiry is
// guarded to status='active' and mooring transitions are set to a target status the second
// run resolves to the same value. Everything happens in ONE WithTenantTx so RLS scopes the
// reads/writes to the tenant and the whole sweep is atomic.
//
// For each active, dated permit the three phases are, by where `today` falls relative to
// period_end and the renewal grace window (graceEnd = period_end + renewal_grace_days, only
// for a renewable type):
//   - today ≤ period_end  : still valid (e.g. just renewed). If its mooring is sitting at
//     expired_reserved from a prior grace phase, restore it to 'assigned'. Else no-op.
//   - period_end < today ≤ graceEnd : in the renewal grace window. An 'assigned' mooring is
//     reserved as 'expired_reserved'; the permit stays 'active'.
//   - today > graceEnd    : lapsed (not renewed). Expire the permit, then free the spot:
//     a mooring permit hands the freed mooring to the next waitlisted applicant (offer it +
//     mooring → applied_for) or, if none, hides the mooring ('expired'); an inventory/none/area
//     permit offers the freed capacity to the top waitlisted applicant (existing
//     offerTopWaitlisted path — the unit is auto-assigned at grant).
//
// Post-commit it emails any applicant who was offered a freed mooring/spot, and sends tracked
// renewal notices (within renewalLeadDays before period_end) and renewal warnings (inside
// renewal_grace_days) once per permit term. It returns the number of dated active permits the
// sweep inspected (the manual-sweep endpoint surfaces this).
func (s *Service) ProcessExpirations(ctx context.Context, tenantID uuid.UUID, today time.Time) (int, error) {
	u := today.UTC()
	today = time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
	// Offers and renewal reminders raised this sweep, emailed after commit (best-effort).
	type offer struct {
		email, typeName string
		appID           uuid.UUID
	}
	var offers []offer
	var renewals []renewalEmail
	var processed int
	var expired, reserved, restored int // what this sweep changed, for the feed

	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		permits, e := q.ListExpiringPermits(ctx)
		if e != nil {
			return e
		}
		processed = len(permits)
		for _, p := range permits {
			if !p.PeriodEnd.Valid {
				continue // defensive; the query already filters NULL period_end
			}
			pe := p.PeriodEnd.Time.UTC()
			periodEnd := time.Date(pe.Year(), pe.Month(), pe.Day(), 0, 0, 0, 0, time.UTC)
			grace := 0
			if p.Renewable {
				grace = int(p.RenewalGraceDays)
			}
			graceEnd := periodEnd.AddDate(0, 0, grace)
			termDate := periodEnd.Format("Jan 2, 2006")

			switch {
			case !today.After(periodEnd):
				// Still valid (today ≤ period_end). A renewed permit whose mooring was reserved
				// during a prior grace phase is restored to 'assigned'.
				if changed, e := s.restoreReservedMooring(ctx, q, p.MooringID); e != nil {
					return e
				} else if changed {
					restored++
				}
				if p.Renewable && !periodEnd.After(today.AddDate(0, 0, renewalLeadDays)) && strings.TrimSpace(p.HolderEmail) != "" {
					sent, e := q.HasPermitEmailForTerm(ctx, gen.HasPermitEmailForTermParams{
						PermitID: p.ID,
						Kind:     emailKindRenewalNotice,
						TermDate: termDate,
					})
					if e != nil {
						return e
					}
					if !sent {
						renewals = append(renewals, renewalEmail{
							kind:         emailKindRenewalNotice,
							permitID:     p.ID,
							appID:        pgUUIDPtr(p.ApplicationID),
							holderUserID: p.HolderUserID,
							holderEmail:  p.HolderEmail,
							typeName:     p.PermitTypeName,
							permitNumber: p.PermitNumber,
							periodEnd:    periodEnd,
							graceDays:    grace,
						})
					}
				}

			case !today.After(graceEnd):
				// In grace (period_end < today ≤ graceEnd): reserve an 'assigned' mooring as
				// expired_reserved; the permit stays active (a renewal restores it above).
				if changed, e := s.reserveExpiringMooring(ctx, q, p.MooringID); e != nil {
					return e
				} else if changed {
					reserved++
				}
				if strings.TrimSpace(p.HolderEmail) != "" {
					sent, e := q.HasPermitEmailForTerm(ctx, gen.HasPermitEmailForTermParams{
						PermitID: p.ID,
						Kind:     emailKindRenewalWarning,
						TermDate: termDate,
					})
					if e != nil {
						return e
					}
					if !sent {
						renewals = append(renewals, renewalEmail{
							kind:         emailKindRenewalWarning,
							permitID:     p.ID,
							appID:        pgUUIDPtr(p.ApplicationID),
							holderUserID: p.HolderUserID,
							holderEmail:  p.HolderEmail,
							typeName:     p.PermitTypeName,
							permitNumber: p.PermitNumber,
							periodEnd:    periodEnd,
							graceDays:    grace,
						})
					}
				}

			default:
				// Lapsed (today > graceEnd): expire the permit + close tenure + free the spot.
				n, e := q.ExpirePermit(ctx, p.ID)
				if e != nil {
					return e
				}
				if n == 0 {
					continue
				}
				if p.MooringID.Valid {
					mid := uuid.UUID(p.MooringID.Bytes)
					if e := closeMooringTenureForPermit(ctx, q, mid, p.ID, periodEnd, time.Now().UTC(), "expired", uuid.Nil); e != nil {
						return e
					}
				}
				if e := recordPermitFeed(ctx, q, tenantID, p.ID, "permit.expired", feed.ActorSystem, nil,
					func(_, holder string, pm feed.Permit) string {
						return "The " + pm.Label() + " of " + holder + " expired"
					}, nil); e != nil {
					return e
				}
				em, tn, aid, offered, e := s.freeSpotForExpiredPermit(ctx, q, tenantID, p)
				if e != nil {
					return e
				}
				expired++
				if offered {
					offers = append(offers, offer{em, tn, aid})
				}
			}
		}
		return recordSweep(ctx, q, tenantID, expired, reserved, restored, len(offers))
	})
	if err != nil {
		return 0, err
	}
	for _, o := range offers {
		s.sendStatus(ctx, tenantID, o.email, StatusOffered, o.typeName, "", uuid.Nil, emailMeta{ApplicationID: &o.appID})
	}
	if len(renewals) > 0 {
		base := s.tenantBase(ctx, tenantID)
		brand := s.brandForTenant(ctx, tenantID)
		for _, r := range renewals {
			s.sendRenewalEmail(ctx, tenantID, brand, base, r)
		}
	}
	return processed, nil
}

// sendRenewalEmail sends one tracked renewal_notice or renewal_warning email to the permit
// holder via email.Render and records it in email_messages with permit_id.
func (s *Service) sendRenewalEmail(ctx context.Context, tenantID uuid.UUID, brand email.Brand, base string, r renewalEmail) {
	subject, preheader, heading, body, btnText := renewalEmailContent(r)
	var btn *email.Button
	if base != "" {
		btn = &email.Button{
			Text:  btnText,
			URL:   permitLink(base, r.permitID),
			Color: chartMagenta,
		}
	}
	meta := emailMeta{
		Kind:            r.kind,
		RecipientUserID: &r.holderUserID,
		PermitID:        &r.permitID,
		ApplicationID:   r.appID,
	}
	s.sendRendered(ctx, tenantID, r.holderEmail, subject, email.Message{
		Brand:     brand,
		Preheader: preheader,
		Heading:   heading,
		Body:      body,
		Button:    btn,
	}, meta)
}

func renewalEmailContent(r renewalEmail) (subject, preheader, heading string, body []string, btnText string) {
	name := typeNameOr(r.typeName)
	label := name
	if num := strings.TrimSpace(r.permitNumber); num != "" {
		label = fmt.Sprintf("%s (#%s)", name, num)
	}
	endStr := r.periodEnd.Format("Jan 2, 2006")
	if r.kind == emailKindRenewalWarning {
		graceEndStr := r.periodEnd.AddDate(0, 0, r.graceDays).Format("Jan 2, 2006")
		subject = fmt.Sprintf("Action needed: your %s expired %s", name, endStr)
		preheader = fmt.Sprintf("Your %s expired on %s. Renew by %s to keep your permit.", name, endStr, graceEndStr)
		heading = "Your permit is in its grace period"
		body = []string{
			fmt.Sprintf("Your %s expired on %s.", label, endStr),
			fmt.Sprintf("Your permit stays in its grace period until %s. Renew by %s, or your permit will expire.", graceEndStr, graceEndStr),
			"Open your permit page to renew now.",
		}
		btnText = "Renew your permit now"
		return
	}
	subject = fmt.Sprintf("Renew your %s (expires %s)", name, endStr)
	preheader = fmt.Sprintf("Your %s expires on %s. Renew it online before it lapses.", name, endStr)
	heading = "Time to renew your permit"
	line2 := fmt.Sprintf("Renew before %s to keep your permit active.", endStr)
	if r.graceDays > 0 {
		line2 = fmt.Sprintf("Renew before %s to keep your permit active. You also have a %d-day grace period after that date.", endStr, r.graceDays)
	}
	body = []string{
		fmt.Sprintf("Your %s expires on %s.", label, endStr),
		line2,
		"Open your permit page to renew online.",
	}
	btnText = "Renew your permit"
	return
}

// restoreReservedMooring flips a mooring that is sitting at expired_reserved back to assigned
// (the holder renewed before grace ran out). No-op when there's no mooring or it isn't
// currently expired_reserved (so a normal 'assigned' mooring is left untouched).
func (s *Service) restoreReservedMooring(ctx context.Context, q *gen.Queries, mooringID pgtype.UUID) (bool, error) {
	if !mooringID.Valid {
		return false, nil
	}
	mid := uuid.UUID(mooringID.Bytes)
	st, e := q.GetMooringStatus(ctx, mid)
	if errors.Is(e, pgx.ErrNoRows) {
		return false, nil
	} else if e != nil {
		return false, e
	}
	if st != mooringExpiredReserved {
		return false, nil
	}
	return true, q.SetMooringStatus(ctx, gen.SetMooringStatusParams{ID: mid, Status: mooringAssigned})
}

// reserveExpiringMooring flips an 'assigned' mooring to expired_reserved while its permit is in
// the renewal grace window. No-op when there's no mooring or it isn't currently 'assigned' (so
// it's idempotent — a second sweep on an already-expired_reserved mooring leaves it alone).
func (s *Service) reserveExpiringMooring(ctx context.Context, q *gen.Queries, mooringID pgtype.UUID) (bool, error) {
	if !mooringID.Valid {
		return false, nil
	}
	mid := uuid.UUID(mooringID.Bytes)
	st, e := q.GetMooringStatus(ctx, mid)
	if errors.Is(e, pgx.ErrNoRows) {
		return false, nil
	} else if e != nil {
		return false, e
	}
	if st != mooringAssigned {
		return false, nil
	}
	return true, q.SetMooringStatus(ctx, gen.SetMooringStatusParams{ID: mid, Status: mooringExpiredReserved})
}

// recordSweep writes ONE system.expiry_sweep row (the system, minor) for a sweep that changed
// something; a sweep that changed nothing writes nothing.
func recordSweep(ctx context.Context, q *gen.Queries, tid uuid.UUID, expired, reserved, restored, offered int) error {
	if expired+reserved+restored+offered == 0 {
		return nil
	}
	var parts []string
	add := func(n int, one, many string) {
		if n == 1 {
			parts = append(parts, one)
		} else if n > 1 {
			parts = append(parts, fmt.Sprintf(many, n))
		}
	}
	add(expired, "1 permit expired", "%d permits expired")
	add(reserved, "1 mooring held in its renewal grace period", "%d moorings held in their renewal grace period")
	add(restored, "1 renewed mooring restored", "%d renewed moorings restored")
	add(offered, "1 freed spot offered from the waitlist", "%d freed spots offered from the waitlist")
	return feed.Record(ctx, q, tid, feed.Event{
		Kind: "system.expiry_sweep", ActorKind: feed.ActorSystem,
		Summary: "The daily expiry check ran: " + strings.Join(parts, ", "),
		Link:    "/admin/permits?tab=permits",
		Detail:  map[string]any{"expired": expired, "reserved": reserved, "restored": restored, "offered": offered},
	})
}

// freeSpotForExpiredPermit frees the capacity of a just-expired permit and tries to hand it to
// the next in line. Returns the offered applicant's email + type name (and offered=true) when
// an offer was raised, so the caller can email after commit.
//   - mooring permit (mooring_id set): offerFreedMooring hands the EXACT freed mooring to the
//     next waitlisted applicant (mooring → applied_for, app gets offered_mooring_id); if the
//     waitlist is empty the mooring is hidden ('expired').
//   - inventory/none/area: offer the freed capacity to the top waitlisted applicant via the
//     existing offerTopWaitlisted (the unit is auto-assigned at grant — no mooring change).
func (s *Service) freeSpotForExpiredPermit(ctx context.Context, q *gen.Queries, tenantID uuid.UUID, p gen.ListExpiringPermitsRow) (email, typeName string, appID uuid.UUID, offered bool, err error) {
	if p.SpatialMode == spatialMooring && p.MooringID.Valid {
		mid := uuid.UUID(p.MooringID.Bytes)
		hasActive, e := q.HasActiveMooringTenure(ctx, mid)
		if e != nil {
			return "", "", uuid.Nil, false, e
		}
		if hasActive {
			return "", "", uuid.Nil, false, nil
		}
		em, tn, aid, ok, e := s.offerFreedMooring(ctx, q, tenantID, mid, p.PermitTypeID)
		if e != nil {
			return "", "", uuid.Nil, false, e
		}
		if !ok {
			// No taker: hide the freed mooring until the HM acts (slice 3b).
			if e := q.SetMooringStatus(ctx, gen.SetMooringStatusParams{ID: mid, Status: mooringExpired}); e != nil {
				return "", "", uuid.Nil, false, e
			}
		}
		return em, tn, aid, ok, nil
	}
	// inventory / none / area: offer the freed capacity to the top waitlisted applicant (system).
	return s.offerTopWaitlisted(ctx, q, tenantID, p.PermitTypeID, nil, nil, "system")
}

// SweepAllTenants runs ProcessExpirations for every tenant. Tenant rows live in the non-RLS
// tenants table, read via the plain (non-tenant) Queries(); the per-tenant sweep then runs
// inside WithTenantTx. Best-effort per tenant: a failure for one tenant is logged and the
// sweep continues with the next.
func (s *Service) SweepAllTenants(ctx context.Context, today time.Time) error {
	tenants, err := s.store.Queries().ListTenants(ctx)
	if err != nil {
		return err
	}
	for _, t := range tenants {
		if _, e := s.ProcessExpirations(ctx, t.ID, today); e != nil {
			slog.ErrorContext(ctx, "expiration sweep: tenant failed", "detail", fmt.Sprintf("expiration sweep failed for tenant %s", t.ID), "err", e)
		}
	}
	return nil
}
