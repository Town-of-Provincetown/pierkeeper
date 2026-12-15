package applications

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// ActivityEntry is one entry of a permit record's history: a message between the
// harbormaster and the applicant, a status change, an audit action (revoke/renew/number), a
// payment, a refund, or an email. The service composes it at read time from the tables that
// already record these. Nothing is written, and there is no new source of truth.
type ActivityEntry struct {
	Kind      string    // message | status | audit | payment | refund | email
	At        time.Time // UTC
	ActorKind string    // applicant | harbormaster | system
	ActorName string    // display name or email; "" for the system
	Summary   string    // one plain sentence
	Detail    string    // a second line, or ""
	Body      string    // the text of a message; "" for every other kind
	// Email is the email's delivery record, for an admin reader only: on an email entry, and
	// on a message entry the email that delivered it. nil for a holder.
	Email *EmailRecordDTO
}

// WaitlistOfferEvent is one offer or offer-response transition for a waitlisted application.
type WaitlistOfferEvent struct {
	Outcome   string    // offered | declined_stay | declined_leave | accepted
	ActorKind string    // harbormaster | applicant | system
	ActorName string    // display name or "" when omitted
	Summary   string    // plain sentence without raw state tokens
	At        time.Time // UTC
}

// activityPayment and activityRefund are the composer's inputs. They are separate from the
// generated row types so the composition is a pure function a unit test can drive.
type activityPayment struct {
	ID             uuid.UUID
	AmountCents    int
	Method         string // card | us_bank_account | cash | check | other
	Channel        string // online (the payer paid through Stripe) | offline (the harbormaster recorded it)
	Status         string // succeeded | refunded | processing | failed
	Reference      string
	At             time.Time // succeeded_at, falling back to created_at
	RecordedByName string    // the admin who recorded an offline payment ("" for card)
	RefundedAt     time.Time // zero unless Status == refunded
	RefundedByName string
	// The card that paid ("visa" + "4242"), when a card paid and Stripe has been read. A bank
	// payment has brand "us_bank_account" and the account's last four digits.
	CardBrand string
	CardLast4 string
	// ACHFailedAt is when the bank returned a bank payment; zero otherwise.
	ACHFailedAt time.Time
}

type activityRefund struct {
	PaymentID       uuid.UUID
	AmountCents     int
	Status          string // pending | requires_action | succeeded | failed | canceled
	Source          string // admin | dashboard
	At              time.Time
	RequestedByName string
}

// ListPermitActivity reads everything that happened to a permit record and composes it,
// oldest first, as one conversation. forAdmin adds what only the harbormaster should see: email delivery
// telemetry (opens and clicks are the harbormaster's evidence, not the holder's) and the
// harbormaster's own transition notes (internal today; only the workspace shows them). A
// holder sees neither. permitID and applicationID match the record's charges and emails
// exactly like ListChargesForPermitRecord (the application phase passes permitID=nil).
func (s *Service) ListPermitActivity(ctx context.Context, tenantID uuid.UUID, permitID, applicationID *uuid.UUID, forAdmin bool) ([]ActivityEntry, error) {
	if permitID == nil && applicationID == nil {
		return []ActivityEntry{}, nil
	}
	var events []ApplicationEventDTO
	var payments []activityPayment
	var refunds []activityRefund
	var emails []EmailRecordDTO
	var messages []ApplicationMessageDTO
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		if applicationID != nil {
			evs, e := loadEvents(ctx, q, *applicationID)
			if e != nil {
				return e
			}
			events = evs
			msgs, e := loadMessages(ctx, q, *applicationID)
			if e != nil {
				return e
			}
			messages = msgs
		}
		prs, e := q.ListPaymentsForPermitRecord(ctx, gen.ListPaymentsForPermitRecordParams{PermitID: pgUUID(permitID), ApplicationID: pgUUID(applicationID)})
		if e != nil {
			return e
		}
		for _, r := range prs {
			p := activityPayment{
				ID: r.ID, AmountCents: int(r.AmountCents), Method: r.Method, Channel: r.Channel, Status: r.Status,
				Reference: r.Reference, At: r.CreatedAt.Time,
				RecordedByName: derefStr(r.RecordedByName), RefundedByName: derefStr(r.RefundedByName),
				CardBrand: derefStr(r.CardBrand), CardLast4: derefStr(r.CardLast4),
			}
			if r.SucceededAt.Valid {
				p.At = r.SucceededAt.Time
			}
			if r.RefundedAt.Valid {
				p.RefundedAt = r.RefundedAt.Time
			}
			if r.AchFailedAt.Valid {
				p.ACHFailedAt = r.AchFailedAt.Time
			}
			payments = append(payments, p)
		}
		rrs, e := q.ListRefundsForPermitRecord(ctx, gen.ListRefundsForPermitRecordParams{PermitID: pgUUID(permitID), ApplicationID: pgUUID(applicationID)})
		if e != nil {
			return e
		}
		for _, r := range rrs {
			// created_at, not updated_at: a re-delivered webhook bumps updated_at, so the line would drift.
			refunds = append(refunds, activityRefund{
				PaymentID: r.PaymentID, AmountCents: int(r.AmountCents), Status: r.Status, Source: r.Source,
				At: r.CreatedAt.Time, RequestedByName: derefStr(r.RequestedByName),
			})
		}
		recordParams := gen.ListEmailMessagesForRecordParams{PermitID: pgUUID(permitID), ApplicationID: pgUUID(applicationID)}
		ems, e := q.ListEmailMessagesForRecord(ctx, recordParams)
		if e != nil {
			return e
		}
		evs, e := q.ListEmailEventsForRecord(ctx, gen.ListEmailEventsForRecordParams(recordParams))
		if e != nil {
			return e
		}
		byEmail := make(map[uuid.UUID][]EmailEventDTO, len(ems))
		for _, ev := range evs {
			byEmail[ev.EmailMessageID] = append(byEmail[ev.EmailMessageID], EmailEventDTO{
				Type: ev.Type, OccurredAt: ev.OccurredAt.Time, ClickedURL: ev.ClickedUrl,
			})
		}
		for _, m := range ems {
			emails = append(emails, EmailRecordDTO{
				ID: m.ID, Kind: m.Kind, Subject: m.Subject, RecipientEmail: m.RecipientEmail,
				ApplicationMessageID: pgUUIDPtr(m.ApplicationMessageID), CreatedAt: m.CreatedAt.Time,
				DeliveredAt: tsPtr(m.DeliveredAt), FirstOpenedAt: tsPtr(m.FirstOpenedAt), LastOpenedAt: tsPtr(m.LastOpenedAt),
				OpenCount: int(m.OpenCount), FirstClickedAt: tsPtr(m.FirstClickedAt), LastClickedAt: tsPtr(m.LastClickedAt),
				ClickCount: int(m.ClickCount), BouncedAt: tsPtr(m.BouncedAt), Events: byEmail[m.ID],
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return composeActivity(messages, events, payments, refunds, emails, forAdmin), nil
}

// composeActivity turns the sources into one list, oldest first: the record's history reads
// as one conversation, with the messages and the events in the order they happened. It is
// pure. forAdmin adds email delivery telemetry and the harbormaster's transition notes; a
// holder sees neither.
//
// A message and the email that delivered it are ONE entry: the message entry, which carries
// that email's delivery record for an admin. The email is not listed again on its own.
//
// A refund has two records in the database and must show once. The payment row's
// status='refunded' is the authority for "the money went back", so the composer skips a
// succeeded payment_refunds row on a payment that is already refunded. An in-flight row
// reads "in progress". A succeeded row on a payment that is NOT yet refunded is a partial.
// When several partial refunds add up to a full refund, the record shows one Refunded line
// at refunded_at, not the components. Failed and canceled rows are omitted: they moved no
// money, and the harbormaster sees them in the console. An offline refund has no
// payment_refunds row at all and comes from the payment row alone.
func composeActivity(messages []ApplicationMessageDTO, events []ApplicationEventDTO, payments []activityPayment, refunds []activityRefund, emails []EmailRecordDTO, forAdmin bool) []ActivityEntry {
	out := make([]ActivityEntry, 0, len(messages)+len(events)+2*len(payments)+len(refunds)+len(emails))
	// The email that delivered each message, by message id.
	emailFor := map[uuid.UUID]*EmailRecordDTO{}
	for i := range emails {
		if id := emails[i].ApplicationMessageID; id != nil {
			emailFor[*id] = &emails[i]
		}
	}
	shownMessages := map[uuid.UUID]bool{}
	for _, m := range messages {
		entry := ActivityEntry{
			Kind: "message", At: m.CreatedAt.UTC(), ActorKind: messageActorKind(m.AuthorRole),
			ActorName: messageActorName(m, forAdmin), Summary: messageSentence(m.AuthorRole), Body: m.Body,
		}
		if m.ID != nil {
			shownMessages[*m.ID] = true
			if rec := emailFor[*m.ID]; rec != nil && forAdmin {
				entry.Email = rec
			}
		}
		out = append(out, entry)
	}
	for _, ev := range events {
		kind := "status"
		if isAuditEvent(ev.ToStatus) {
			kind = "audit"
		}
		out = append(out, ActivityEntry{
			Kind: kind, At: ev.CreatedAt.UTC(), ActorKind: readerActorKind(ev.ActorKind), ActorName: eventActorName(ev, forAdmin),
			Summary: eventStatusSentence(ev), Detail: eventDetail(ev, forAdmin),
		})
	}
	refundedPayments := map[uuid.UUID]bool{}
	for _, p := range payments {
		// The amount is the whole payment, which is the ledger fact. A payment settles one
		// invoice today; a future cart payment could span records.
		amount := money(p.AmountCents)
		if p.Channel == "online" {
			// The applicant paid through Stripe. A bank payment still clearing says so; a
			// failed one keeps its original line and adds the failure below, so the history
			// shows both what happened and when.
			summary := "Paid " + amount + " by " + paymentLabel(p.Method, p.CardBrand, p.CardLast4)
			if p.Status == "processing" {
				summary += " (clearing)"
			}
			out = append(out, ActivityEntry{Kind: "payment", At: p.At.UTC(), ActorKind: "applicant", Summary: summary})
			if p.Status == "failed" && !p.ACHFailedAt.IsZero() {
				out = append(out, ActivityEntry{
					Kind: "payment", At: p.ACHFailedAt.UTC(), ActorKind: "system",
					Summary: "Bank payment of " + amount + " failed", Detail: "The fee is due again. The permit stays active.",
				})
			}
		} else {
			detail := ""
			if p.Reference != "" {
				detail = "Reference " + p.Reference
			}
			// "cash payment" / "check payment" name the method; "other payment" reads badly, so
			// that method is left out of the sentence.
			method := ""
			if p.Method == "cash" || p.Method == "check" {
				method = p.Method + " "
			}
			out = append(out, ActivityEntry{
				Kind: "payment", At: p.At.UTC(), ActorKind: "harbormaster", ActorName: p.RecordedByName,
				Summary: "Harbormaster recorded a " + amount + " " + method + "payment", Detail: detail,
			})
		}
		if p.Status == "refunded" {
			refundedPayments[p.ID] = true
			actorKind, actorName := "system", ""
			if p.RefundedByName != "" {
				actorKind, actorName = "harbormaster", p.RefundedByName
			}
			at := p.RefundedAt
			if at.IsZero() {
				at = p.At
			}
			out = append(out, ActivityEntry{
				Kind: "refund", At: at.UTC(), ActorKind: actorKind, ActorName: actorName,
				Summary: "Refunded " + amount, Detail: refundReturnDetail(p.Channel, p.Method, p.CardBrand, p.CardLast4),
			})
		}
	}
	for _, r := range refunds {
		amount := money(r.AmountCents)
		var summary string
		switch r.Status {
		case "pending", "requires_action":
			summary = "Refund of " + amount + " in progress"
		case "succeeded":
			if refundedPayments[r.PaymentID] {
				continue // the payment row already says so
			}
			summary = "Partial refund of " + amount
		default:
			continue // failed / canceled: nothing moved
		}
		actorKind, actorName, detail := "harbormaster", r.RequestedByName, ""
		if r.Source == "dashboard" {
			actorKind, actorName, detail = "system", "", "Issued from the Stripe dashboard"
		}
		out = append(out, ActivityEntry{Kind: "refund", At: r.At.UTC(), ActorKind: actorKind, ActorName: actorName, Summary: summary, Detail: detail})
	}
	for i := range emails {
		m := &emails[i]
		if m.ApplicationMessageID != nil && shownMessages[*m.ApplicationMessageID] {
			continue // the message entry already stands for this email
		}
		entry := ActivityEntry{
			Kind: "email", At: m.CreatedAt.UTC(), ActorKind: "system",
			Summary: m.Subject, Detail: emailDetail(*m, forAdmin),
		}
		if forAdmin {
			entry.Email = m
		}
		out = append(out, entry)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out
}

// messageActorKind maps a message's author role to the record's vocabulary.
func messageActorKind(role string) string {
	switch role {
	case authorHM:
		return "harbormaster"
	case authorApplicant:
		return "applicant"
	default:
		return "system"
	}
}

// messageActorName names a message's author. Like eventActorName, a holder does not see a
// harbormaster name that is only an email address (the page then reads "Harbormaster"),
// and the placeholder names are blanked.
func messageActorName(m ApplicationMessageDTO, forAdmin bool) string {
	name := m.AuthorName
	if name == "Harbormaster" || name == "System" {
		return ""
	}
	if !forAdmin && m.AuthorRole == authorHM && strings.Contains(name, "@") {
		return ""
	}
	return name
}

// messageSentence is the summary line of a message entry; the message text is its Body.
func messageSentence(role string) string {
	switch role {
	case authorHM:
		return "The harbormaster wrote"
	case authorApplicant:
		return "The applicant wrote"
	default:
		return "System message"
	}
}

// statusSentences are the reader's words for each status and audit action.
var statusSentences = map[string]string{
	StatusSubmitted:           "Application submitted",
	StatusUnderReview:         "Application under review",
	StatusAwaitingApplicant:   "The harbormaster requested more information",
	StatusProposed:            "The harbormaster proposed a location",
	StatusApproved:            "Application approved",
	StatusGranted:             "Permit granted",
	StatusRejected:            "Application not approved",
	StatusWithdrawn:           "Application withdrawn",
	StatusWaitlisted:          "Added to the waitlist",
	StatusOffered:             "A spot was offered",
	eventPermitRevoked:        "Permit revoked",
	eventPermitRenewed:        "Permit renewed",
	eventPermitNumberAssigned: "Permit number assigned",
}

// statusSentence returns the sentence for a status or audit action. It turns an unknown
// token into words ("some_new_state" → "Some new state"), so a resident never reads a
// database value.
func statusSentence(toStatus string) string {
	if s, ok := statusSentences[toStatus]; ok {
		return s
	}
	words := strings.ReplaceAll(strings.TrimSpace(toStatus), "_", " ")
	if words == "" {
		return ""
	}
	return capitalize(words)
}

func eventStatusSentence(ev ApplicationEventDTO) string {
	if ev.FromStatus != nil && *ev.FromStatus == StatusOffered {
		switch ev.ToStatus {
		case StatusWaitlisted:
			return "Declined offer and kept place on the waitlist"
		case StatusWithdrawn:
			return "Declined offer and left the waitlist"
		}
	}
	return statusSentence(ev.ToStatus)
}

// ComposeWaitlistOfferHistory extracts chronological waitlist offer and offer-response transitions
// in plain English sentences. Staff email fallbacks are blanked when forAdmin is false.
func ComposeWaitlistOfferHistory(events []ApplicationEventDTO, forAdmin bool) []WaitlistOfferEvent {
	out := make([]WaitlistOfferEvent, 0)
	for _, ev := range events {
		fromOffered := ev.FromStatus != nil && *ev.FromStatus == StatusOffered
		var outcome, summary string
		switch {
		case ev.ToStatus == StatusOffered:
			outcome = "offered"
			summary = "A spot was offered"
		case fromOffered && ev.ToStatus == StatusWaitlisted:
			outcome = "declined_stay"
			summary = "Declined offer and kept place on the waitlist"
		case fromOffered && ev.ToStatus == StatusWithdrawn:
			outcome = "declined_leave"
			summary = "Declined offer and left the waitlist"
		case fromOffered && (ev.ToStatus == StatusApproved || ev.ToStatus == StatusGranted):
			outcome = "accepted"
			summary = "Accepted offer"
		default:
			continue
		}
		out = append(out, WaitlistOfferEvent{
			Outcome:   outcome,
			ActorKind: readerActorKind(ev.ActorKind),
			ActorName: eventActorName(ev, forAdmin),
			Summary:   summary,
			At:        ev.CreatedAt.UTC(),
		})
	}
	return out
}

// readerActorKind maps the events table's actor_kind to the record's vocabulary.
func readerActorKind(actorKind string) string {
	switch actorKind {
	case "admin":
		return "harbormaster"
	case "applicant":
		return "applicant"
	default:
		return "system"
	}
}

// eventActorName blanks the placeholder "system" name, so the entry does not read
// "system · system". For a holder it also blanks a harbormaster name that is only an email
// address (the fallback when the admin has no display name): the resident's page then reads
// "Harbormaster", and staff addresses stay off it.
func eventActorName(ev ApplicationEventDTO, forAdmin bool) string {
	if ev.ActorName == "system" {
		return ""
	}
	if !forAdmin && ev.ActorKind == "admin" && strings.Contains(ev.ActorName, "@") {
		return ""
	}
	return ev.ActorName
}

// isAuditEvent reports whether an event is a permit-level audit action rather than a status
// transition. The three actions write their notes in code (the new term, the assigned number).
func isAuditEvent(toStatus string) bool {
	switch toStatus {
	case eventPermitRevoked, eventPermitRenewed, eventPermitNumberAssigned:
		return true
	}
	return false
}

// eventDetail returns the event's note as the second line, or "". A harbormaster's free-text
// note on a status transition is internal today (only the admin workspace shows it), so a
// holder does not see it. The audit actions write their own notes in code, so those are safe
// for the holder: a renewal shows its new term, an assigned number shows the number. A note
// that only repeats the summary is dropped: the revoke path writes "permit revoked", which
// the summary already says.
func eventDetail(ev ApplicationEventDTO, forAdmin bool) string {
	if !forAdmin && ev.ActorKind == "admin" && !isAuditEvent(ev.ToStatus) {
		return ""
	}
	note := strings.TrimSpace(ev.Note)
	if strings.EqualFold(note, statusSentence(ev.ToStatus)) {
		return ""
	}
	return note
}

// refundReturnDetail says where a refund goes: an online payment goes back to the card or
// bank account that paid it; an offline refund is only a record.
func refundReturnDetail(channel, method, brand, last4 string) string {
	if channel == "online" {
		if brand == "" {
			if method == "us_bank_account" {
				return "Returned to the original bank account"
			}
			return "Returned to the original card"
		}
		return "Returned to " + CardLabel(brand, last4)
	}
	return "Recorded by the harbormaster's office"
}

// paymentLabel names what paid an online payment. It falls back to "bank" for a bank
// payment whose details Stripe has not given yet, and to CardLabel otherwise.
func paymentLabel(method, brand, last4 string) string {
	if brand == "" && method == "us_bank_account" {
		return "bank"
	}
	return CardLabel(brand, last4)
}

// cardBrandNames are the names a payer recognizes, for Stripe's brand codes.
var cardBrandNames = map[string]string{
	"visa": "Visa", "mastercard": "Mastercard", "amex": "American Express", "discover": "Discover",
	"diners": "Diners Club", "jcb": "JCB", "unionpay": "UnionPay", "cartes_bancaires": "Cartes Bancaires",
	"eftpos_au": "eftpos", "interac": "Interac", "link": "Link",
	"us_bank_account": "Bank",
}

// CardLabel names the card that paid: "Visa •••• 4242", "Bank •••• 6789", "Link", or plain "card" when Stripe
// has not been read yet. The web mirrors this in lib/format.ts cardLabel.
func CardLabel(brand, last4 string) string {
	if brand == "" {
		return "card"
	}
	name, ok := cardBrandNames[brand]
	if !ok {
		name = capitalize(strings.ReplaceAll(brand, "_", " "))
	}
	if last4 == "" {
		return name
	}
	return name + " •••• " + last4
}

// emailDetail is "Sent to <address>", plus delivery telemetry for an admin viewer only.
func emailDetail(m EmailRecordDTO, forAdmin bool) string {
	parts := []string{"Sent to " + m.RecipientEmail}
	if !forAdmin {
		return parts[0]
	}
	if m.BouncedAt != nil {
		return parts[0] + " · Bounced"
	}
	if m.DeliveredAt != nil {
		parts = append(parts, "Delivered")
	}
	if m.OpenCount > 1 {
		parts = append(parts, fmt.Sprintf("Opened ×%d", m.OpenCount))
	} else if m.OpenCount == 1 {
		parts = append(parts, "Opened")
	}
	if m.ClickCount > 0 {
		parts = append(parts, "Link clicked")
	}
	return strings.Join(parts, " · ")
}
