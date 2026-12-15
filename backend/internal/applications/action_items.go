package applications

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// ActionItemHistory is one recent event shown inline next to the Desk action.
type ActionItemHistory struct {
	At      time.Time
	Summary string
}

// ActionItem is one thing a person must act on: the notification bell lists them. Every item
// is DERIVED from the data that records it (an open invoice, a status, an unread message), so it
// clears on its own when the person acts. Nothing is written except "read" for a message thread.
type ActionItem struct {
	Kind    string              // see the ActionItem* kinds
	Title   string              // one plain sentence: what to do
	Detail  string              // which record, in the reader's words
	Href    string              // where the person acts, in their own context (convention #20)
	At      time.Time           // when it became due, for the order (newest first)
	History []ActionItemHistory // recent history shown inline next to the action
}

// The kinds of action item. The resident's and the harbormaster's never mix.
const (
	ActionMessage       = "message"        // an unread message from the other party
	ActionInfoRequested = "info_requested" // the harbormaster asked the applicant for information
	ActionPaymentDue    = "payment_due"    // an open invoice with a balance
	ActionOffer         = "offer"          // a waitlist offer to accept or decline
	ActionProposal      = "proposal"       // a proposed location to accept or decline
	ActionProfile       = "profile"        // a conditional permit: finish the profile
	ActionRenewal       = "renewal"        // a renewable permit near the end of its term
	ActionReview        = "review"         // an application awaiting the harbormaster's decision
	ActionAssignNumber  = "assign_number"  // an active permit with no number
	ActionPaymentFailed = "payment_failed" // a bank payment the bank returned
	ActionAnnouncement   = "announcement"    // an unread message the municipality sent to customers
	ActionVesselMessage  = "vessel_message"  // a vessel conversation: an unread message, or a question awaiting the owner
	ActionOfficeMessage  = "office_message"  // a direct office conversation: an unread message, or a question awaiting the resident
	ActionPatonAlert     = "paton_alert"     // a private aid to navigation in off_station/missing/damaged state
	ActionInvoiceOverdue = "invoice_overdue" // an open invoice issued over 30 days ago with a balance due
)

const invoiceOverdueDays = 30

// renewalLeadDays is how early a renewal item appears before the term ends.
const renewalLeadDays = 30

// maxActionItems keeps the bell's list readable; the count still says how many there are.
const maxActionItems = 50

// ActionItemsForHolder lists what the person must act on as the holder or applicant at this
// municipality: their messages, requests, payments, offers, proposals, profile and renewals.
// `today` is injected so the renewal window is testable.
func (s *Service) ActionItemsForHolder(ctx context.Context, tenantID, userID uuid.UUID, today time.Time) ([]ActionItem, int, error) {
	var out []ActionItem
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		apps, e := q.ListMyApplications(ctx, userID)
		if e != nil {
			return e
		}
		awaiting := map[uuid.UUID]bool{}
		for _, a := range apps {
			ref := applicationReference(a.CreatedAt.Time, a.ApplicationNumber)
			detail := a.PermitTypeName + " application " + ref
			href := "/permits/" + a.ID.String()
			switch a.Status {
			case StatusAwaitingApplicant:
				awaiting[a.ID] = true
				out = append(out, ActionItem{Kind: ActionInfoRequested, Title: "The harbormaster needs more information", Detail: detail, Href: href, At: a.CreatedAt.Time})
			case StatusOffered:
				out = append(out, ActionItem{Kind: ActionOffer, Title: "A spot is available: accept or decline", Detail: detail, Href: "/applications", At: a.CreatedAt.Time})
			case StatusProposed:
				out = append(out, ActionItem{Kind: ActionProposal, Title: "Review the proposed location", Detail: detail, Href: "/applications", At: a.CreatedAt.Time})
			}
		}

		unread, e := q.ListUnreadThreadsForApplicant(ctx, userID)
		if e != nil {
			return e
		}
		for _, u := range unread {
			if awaiting[u.ApplicationID] {
				continue // the request for information already stands for this message
			}
			key := u.PermitNumber
			if key == "" {
				key = u.ApplicationID.String()
			}
			out = append(out, ActionItem{
				Kind: ActionMessage, Title: messagesTitle("the harbormaster", int(u.Unread)),
				Detail: recordDetail(u.PermitTypeName, u.PermitNumber, u.AppliedAt.Time, u.ApplicationNumber),
				Href:   "/permits/" + key, At: u.LatestAt.Time,
			})
		}

		invoices, e := q.ListInvoicesByHolder(ctx, userID)
		if e != nil {
			return e
		}
		for _, inv := range invoices {
			if inv.Status != "open" || inv.BalanceCents <= 0 {
				continue
			}
			out = append(out, ActionItem{
				Kind: ActionPaymentDue, Title: "Pay " + money(int(inv.BalanceCents)),
				Detail: "Invoice " + billing.InvoiceReference(inv.IssuedAt.Time, int(inv.InvoiceNumber)),
				Href:   "/invoices/" + inv.ID.String(), At: inv.IssuedAt.Time,
			})
		}

		permits, e := q.ListPermitsByHolder(ctx, userID)
		if e != nil {
			return e
		}
		for _, p := range permits {
			if p.Status == "active" && p.Conditional {
				// One item: completing the profile clears every conditional permit at once.
				out = append(out, ActionItem{
					Kind: ActionProfile, Title: "Complete your profile to finalize your permit",
					Detail: p.PermitTypeName + " permit", Href: "/account/profile", At: p.CreatedAt.Time,
				})
				break
			}
		}

		broadcasts, e := q.ListMyBroadcasts(ctx, userID)
		if e != nil {
			return e
		}
		for _, b := range broadcasts {
			if b.ReadAt.Valid {
				continue
			}
			out = append(out, ActionItem{
				Kind: ActionAnnouncement, Title: b.Subject, Detail: "Message from the harbormaster",
				Href: "/account/messages/" + b.ID.String(), At: b.CreatedAt.Time,
			})
		}

		threads, e := q.ListVesselThreadItemsForOwner(ctx, userID)
		if e != nil {
			return e
		}
		for _, th := range threads {
			// A question stays under the bell until the owner replies, even once read.
			if th.Unread == 0 && !th.AwaitingOwner {
				continue
			}
			out = append(out, ActionItem{
				Kind: ActionVesselMessage, Title: vesselItemTitle(th.VesselName, th.AwaitingOwner, int(th.Photos)),
				Detail: "Message from the harbormaster", Href: "/account/vessels/" + th.VesselID.String(), At: th.LatestAt.Time,
			})
		}

		officeThreads, e := q.ListPersonThreadItemsForPerson(ctx, userID)
		if e != nil {
			return e
		}
		for _, th := range officeThreads {
			if th.Unread == 0 && !th.AwaitingPerson {
				continue
			}
			title := "New message from the harbormaster"
			if th.AwaitingPerson {
				title = "The harbormaster asked you to reply"
			}
			out = append(out, ActionItem{
				Kind: ActionOfficeMessage, Title: title,
				Detail: "Harbormaster Office", Href: "/account/messages/office", At: th.LatestAt.Time,
			})
		}

		soon := today.AddDate(0, 0, renewalLeadDays)
		renewals, e := q.ListRenewalsDueForHolder(ctx, gen.ListRenewalsDueForHolderParams{
			HolderUserID: userID, Soon: pgDate(soon), Today: pgDate(today),
		})
		if e != nil {
			return e
		}
		for _, r := range renewals {
			key := r.PermitNumber
			if key == "" {
				key = r.ID.String()
			}
			end := r.PeriodEnd.Time
			detail := "Expires " + end.Format("Jan 2, 2006")
			if end.Before(today) {
				detail = "Expired " + end.Format("Jan 2, 2006") + ". Renew within the grace period to keep it."
			}
			out = append(out, ActionItem{Kind: ActionRenewal, Title: "Renew your " + r.PermitTypeName + " permit", Detail: detail, Href: "/permits/" + key, At: end})
		}
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	return capItems(out)
}

// ActionItemsForAdmin lists what the municipality's harbormaster must act on: applications
// awaiting a decision, permits with no number, failed bank payments, and applicant messages this
// admin has not read. Every link is an admin URL (convention #20).
func (s *Service) ActionItemsForAdmin(ctx context.Context, tenantID, adminUserID uuid.UUID) ([]ActionItem, int, error) {
	var out []ActionItem
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		rows, e := q.ListApplicationsForQueue(ctx, pgUUID(nil))
		if e != nil {
			return e
		}
		for _, a := range rows {
			who := a.ApplicantEmail
			if a.ApplicantName != nil && *a.ApplicantName != "" {
				who = *a.ApplicantName
			}
			ref := applicationReference(a.CreatedAt.Time, a.ApplicationNumber)
			key := a.PermitNumber
			if key == "" {
				key = a.ID.String()
			}
			href := "/admin/permits/" + key
			switch {
			case a.Status == StatusSubmitted || a.Status == StatusUnderReview || a.Status == StatusApproved:
				out = append(out, ActionItem{
					Kind: ActionReview, Title: "Review the " + a.PermitTypeName + " application from " + who,
					Detail: "Application " + ref, Href: href, At: a.CreatedAt.Time,
					History: []ActionItemHistory{{
						At:      a.CreatedAt.Time,
						Summary: "Application " + ref + " (" + a.Status + ") submitted by " + who,
					}},
				})
			case a.PermitStatus == "active" && a.PaymentFailed:
				// Checked before the number: a failed payment is the more urgent follow-up.
				out = append(out, ActionItem{
					Kind: ActionPaymentFailed, Title: "A bank payment failed: follow up with " + who,
					Detail: recordDetail(a.PermitTypeName, a.PermitNumber, a.CreatedAt.Time, a.ApplicationNumber), Href: href, At: a.CreatedAt.Time,
					History: []ActionItemHistory{{
						At:      a.CreatedAt.Time,
						Summary: "Bank payment returned for " + who,
					}},
				})
			case a.PermitStatus == "active" && a.PermitNumber == "":
				out = append(out, ActionItem{
					Kind: ActionAssignNumber, Title: "Assign a permit number",
					Detail: a.PermitTypeName + " permit for " + who, Href: href, At: a.CreatedAt.Time,
					History: []ActionItemHistory{{
						At:      a.CreatedAt.Time,
						Summary: "Active " + a.PermitTypeName + " permit has no permit number yet",
					}},
				})
			}
		}

		orphans, e := q.ListNumberlessOrphanPermits(ctx)
		if e != nil {
			return e
		}
		for _, p := range orphans {
			out = append(out, ActionItem{
				Kind: ActionAssignNumber, Title: "Assign a permit number", Detail: p.PermitTypeName + " permit",
				Href: "/admin/permits/" + p.ID.String(), At: p.CreatedAt.Time,
				History: []ActionItemHistory{{
					At:      p.CreatedAt.Time,
					Summary: "Active " + p.PermitTypeName + " permit has no permit number yet",
				}},
			})
		}

		patons, e := q.ListAlertPatonsForAdmin(ctx)
		if e != nil {
			return e
		}
		for _, p := range patons {
			detail := p.AidName
			if p.LlnrOrLocalID != "" {
				detail += " (" + p.LlnrOrLocalID + ")"
			}
			summary := "Latest check: " + patonAlertLabel(p.LatestStatus)
			if p.LatestNotes != "" {
				summary += " — " + p.LatestNotes
			}
			out = append(out, ActionItem{
				Kind:    ActionPatonAlert,
				Title:   "Inspect PATON alert: " + p.AidName,
				Detail:  detail,
				Href:    "/console/patons/" + p.ID.String(),
				At:      p.LatestCheckedAt.Time,
				History: []ActionItemHistory{{At: p.LatestCheckedAt.Time, Summary: summary}},
			})
		}

		cutoff := time.Now().UTC().AddDate(0, 0, -invoiceOverdueDays)
		overdue, e := q.ListOverdueInvoicesForAdmin(ctx, pgtype.Timestamptz{Time: cutoff, Valid: true})
		if e != nil {
			return e
		}
		for _, inv := range overdue {
			ref := billing.InvoiceReference(inv.IssuedAt.Time, int(inv.InvoiceNumber))
			who := inv.HolderName
			if who == "" {
				who = "customer"
			}
			out = append(out, ActionItem{
				Kind:   ActionInvoiceOverdue,
				Title:  "Follow up on overdue invoice " + ref + " (" + money(int(inv.BalanceCents)) + ")",
				Detail: who + " · " + money(int(inv.BalanceCents)) + " due",
				Href:   "/console/invoices/" + inv.ID.String(),
				At:     inv.IssuedAt.Time,
				History: []ActionItemHistory{{
					At:      inv.IssuedAt.Time,
					Summary: "Issued " + inv.IssuedAt.Time.Format("Jan 2, 2006") + " · " + money(int(inv.BalanceCents)) + " unpaid",
				}},
			})
		}

		// A platform super-admin with no membership here has no read record of their own.
		if adminUserID == uuid.Nil {
			return nil
		}
		unread, e := q.ListUnreadThreadsForAdmin(ctx, adminUserID)
		if e != nil {
			return e
		}
		for _, u := range unread {
			key := u.PermitNumber
			if key == "" {
				key = u.ApplicationID.String()
			}
			out = append(out, ActionItem{
				Kind: ActionMessage, Title: messagesTitle(u.ApplicantName, int(u.Unread)),
				Detail: recordDetail(u.PermitTypeName, u.PermitNumber, u.AppliedAt.Time, u.ApplicationNumber),
				Href:   "/admin/permits/" + key, At: u.LatestAt.Time,
				History: []ActionItemHistory{{
					At:      u.LatestAt.Time,
					Summary: messagesTitle(u.ApplicantName, int(u.Unread)),
				}},
			})
		}
		vessels, e := q.ListUnreadVesselThreadsForAdmin(ctx, adminUserID)
		if e != nil {
			return e
		}
		for _, v := range vessels {
			out = append(out, ActionItem{
				Kind: ActionVesselMessage, Title: messagesTitle(v.OwnerName, int(v.Unread)),
				Detail: "About " + v.VesselName, Href: "/admin/vessels/" + v.VesselID.String(), At: v.LatestAt.Time,
				History: []ActionItemHistory{{
					At:      v.LatestAt.Time,
					Summary: messagesTitle(v.OwnerName, int(v.Unread)) + " about " + v.VesselName,
				}},
			})
		}
		personThreads, e := q.ListUnreadPersonThreadsForAdmin(ctx, adminUserID)
		if e != nil {
			return e
		}
		for _, p := range personThreads {
			out = append(out, ActionItem{
				Kind: ActionOfficeMessage, Title: messagesTitle(p.PersonName, int(p.Unread)),
				Detail: "Harbormaster Office", Href: "/console/messages/people/" + p.UserID.String(), At: p.LatestAt.Time,
				History: []ActionItemHistory{{
					At:      p.LatestAt.Time,
					Summary: messagesTitle(p.PersonName, int(p.Unread)) + " in Harbormaster Office",
				}},
			})
		}
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	return capItems(out)
}

// MarkRecordRead records that the viewer has read a record's thread up to now. The record page
// calls it when it opens, which clears the viewer's unread-message item for that record.
// applicantOnly (the personal endpoint) requires the viewer to be the applicant; an unknown
// application, or one that is not theirs, is ErrNotFound. A viewer with no membership here
// (a platform super-admin) has nothing to record.
func (s *Service) MarkRecordRead(ctx context.Context, tenantID, userID, appID uuid.UUID, applicantOnly bool) error {
	return s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		app, e := q.GetApplication(ctx, appID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrNotFound
		} else if e != nil {
			return e
		}
		if applicantOnly && app.UserID != userID {
			return ErrNotFound
		}
		if userID == uuid.Nil {
			return nil
		}
		return q.MarkApplicationRead(ctx, gen.MarkApplicationReadParams{TenantID: tenantID, UserID: userID, ApplicationID: appID})
	})
}

// capItems sorts newest first and keeps the list readable; the count is the full number.
func capItems(items []ActionItem) ([]ActionItem, int, error) {
	sort.SliceStable(items, func(i, j int) bool { return items[i].At.After(items[j].At) })
	total := len(items)
	if len(items) > maxActionItems {
		items = items[:maxActionItems]
	}
	if items == nil {
		items = []ActionItem{}
	}
	return items, total, nil
}

// messagesTitle is "New message from X" or "3 new messages from X".
func messagesTitle(from string, n int) string {
	if from == "" {
		from = "the applicant"
	}
	if n > 1 {
		return fmt.Sprintf("%d new messages from %s", n, from)
	}
	return "New message from " + from
}

// recordDetail names a record by its permit number once it has one, else its application reference.
func recordDetail(typeName, permitNumber string, appliedAt time.Time, appNumber int32) string {
	if permitNumber != "" {
		return typeName + " permit " + permitNumber
	}
	return typeName + " application " + applicationReference(appliedAt, appNumber)
}

// vesselItemTitle is the owner's bell item for a vessel conversation: "The harbormaster asked
// about Sea Breeze (1 photo)" when a reply is awaited, else "New message about Sea Breeze". Pure.
func vesselItemTitle(vessel string, awaiting bool, photos int) string {
	t := "New message about " + vessel
	if awaiting {
		t = "The harbormaster asked about " + vessel
	}
	switch {
	case photos == 1:
		t += " (1 photo)"
	case photos > 1:
		t += fmt.Sprintf(" (%d photos)", photos)
	}
	return t
}

func patonAlertLabel(status string) string {
	switch status {
	case "off_station":
		return "Off station"
	case "missing":
		return "Missing"
	case "damaged":
		return "Damaged"
	default:
		return status
	}
}
