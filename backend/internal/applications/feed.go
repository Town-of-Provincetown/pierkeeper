package applications

import (
	"context"
	"log/slog"
	"maps"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
)

// The live activity feed (internal/feed): every application event, thread message and
// permit change writes one feed row in the SAME transaction as the action.

// recordAppEvent writes the application event AND its feed row. A permit audit event
// (permit_revoked, permit_renewed, permit_number_assigned) only writes the event: the permit
// code records its own feed row (recordPermitFeed), also for a permit with no application.
// detail adds facts to the row (for example, conditional on a grant).
func recordAppEvent(ctx context.Context, q *gen.Queries, tid uuid.UUID, p gen.InsertApplicationEventParams, detail map[string]any) error {
	if p.ActorKind != authorSystem && !p.ActorIdentityID.Valid {
		p.ActorIdentityID = pgUUID(feed.CtxIdentityID(ctx))
	}
	if err := q.InsertApplicationEvent(ctx, p); err != nil {
		return err
	}
	if strings.HasPrefix(p.ToStatus, "permit_") {
		return nil
	}
	return feed.Guard(ctx, q, "application", func() error { return recordAppEventFeed(ctx, q, tid, p, detail) })
}

// recordAppEventFeed writes the feed row of an application event (inside recordAppEvent's
// savepoint).
func recordAppEventFeed(ctx context.Context, q *gen.Queries, tid uuid.UUID, p gen.InsertApplicationEventParams, detail map[string]any) error {
	app, err := feed.LoadApplication(ctx, q, p.ApplicationID)
	if err != nil {
		return err
	}
	var actorID, actorIdentID *uuid.UUID
	if p.ActorUserID.Valid {
		id := uuid.UUID(p.ActorUserID.Bytes)
		actorID = &id
	}
	if p.ActorIdentityID.Valid {
		id := uuid.UUID(p.ActorIdentityID.Bytes)
		actorIdentID = &id
	}
	kind, actorName, err := eventActor(ctx, q, p.ActorKind, actorID)
	if err != nil {
		return err
	}
	if kind == feed.ActorSystem {
		actorID = nil
		actorIdentID = nil
	} else if actorID, err = feed.MemberHere(ctx, q, actorID); err != nil {
		return err
	}
	subject := feed.Or(app.SubjectName, "a resident")
	fkind, summary := appEventSummary(p.FromStatus, p.ToStatus, p.ActorKind, actorName, subject, app.TypeName, app.PermitNumber)
	d := map[string]any{"to": p.ToStatus}
	if p.FromStatus != nil {
		d["from"] = *p.FromStatus
	}
	maps.Copy(d, detail)
	e := feed.Event{
		Kind: fkind, ActorKind: kind, ActorUserID: actorID, ActorIdentityID: actorIdentID, ActorName: actorName,
		SubjectUserID: feed.Member(app.UserID), SubjectName: app.SubjectName,
		VesselID: app.VesselID, VesselName: app.VesselName,
		ApplicationID: &app.ID, Summary: summary, Link: app.Link(), Detail: d,
	}
	if p.ToStatus == StatusGranted {
		e.PermitID = app.PermitID
	}
	return feed.Record(ctx, q, tid, e)
}

// eventActor maps the events table's actor kind (applicant | admin | system) to the feed's,
// with the actor's name now.
func eventActor(ctx context.Context, q *gen.Queries, actorKind string, id *uuid.UUID) (string, string, error) {
	switch actorKind {
	case "admin":
		n, err := feed.Name(ctx, q, id, feed.CtxName(ctx, "Staff"))
		return feed.ActorStaff, n, err
	case "applicant":
		n, err := feed.Name(ctx, q, id, "A resident")
		return feed.ActorResident, n, err
	default:
		return feed.ActorSystem, feed.SystemName, nil
	}
}

// appEventSummary is the feed kind and the sentence for one application event. Pure.
func appEventSummary(from *string, to, actorKind, actor, subject, typeName, number string) (kind, summary string) {
	permit := typeName + " permit"
	if number != "" {
		permit += " (" + number + ")"
	}
	app := typeName + " application"
	whose := subject + "'s " + app
	if from == nil {
		switch {
		case actorKind == "admin":
			return "application.issued", actor + " issued a " + typeName + " permit in person to " + subject
		case to == StatusWaitlisted:
			return "application.submitted", capitalize(subject) + " applied for a " + typeName + " permit and joined the waitlist"
		default:
			return "application.submitted", capitalize(subject) + " applied for a " + typeName + " permit"
		}
	}
	byResident := actorKind == "applicant"
	byStaff := actorKind == "admin"
	switch to {
	case StatusUnderReview:
		switch {
		case *from == StatusProposed && byResident:
			return "application.status", capitalize(subject) + " declined the change proposed to the " + app
		case *from == StatusAwaitingApplicant && !byStaff:
			return "application.status", capitalize(whose) + " is back under review"
		case byStaff:
			return "application.status", actor + " started reviewing " + whose
		}
	case StatusApproved:
		if byResident {
			return "application.status", capitalize(subject) + " accepted the offer of a " + typeName + " permit"
		}
		return "application.status", actor + " approved " + whose
	case StatusGranted:
		switch {
		case byResident && *from == StatusProposed:
			return "application.status", capitalize(subject) + " accepted the proposed change and got the " + permit
		case byResident:
			return "application.status", capitalize(subject) + " accepted the offer and got the " + permit
		default:
			return "application.status", actor + " approved " + subject + "'s " + permit
		}
	case StatusRejected:
		return "application.status", actor + " rejected " + whose
	case StatusWithdrawn:
		switch {
		case byResident && *from == StatusOffered:
			return "application.status", capitalize(subject) + " declined the offer and left the " + typeName + " waitlist"
		case byResident:
			return "application.status", capitalize(subject) + " withdrew the " + app
		default:
			return "application.status", actor + " withdrew " + whose
		}
	case StatusWaitlisted:
		if byResident && *from == StatusOffered {
			return "application.status", capitalize(subject) + " declined the offer and stays on the " + typeName + " waitlist"
		}
		return "application.status", actor + " put " + whose + " on the waitlist"
	case StatusOffered:
		if actorKind == "system" {
			return "system.waitlist_offer", "Offered " + subject + " a " + typeName + " permit from the waitlist"
		}
		return "application.status", actor + " offered " + subject + " a " + typeName + " permit from the waitlist"
	case StatusProposed:
		return "application.status", actor + " proposed a change to " + whose
	case StatusAwaitingApplicant:
		return "application.status", actor + " asked " + subject + " for more information about the " + app
	}
	return "application.status", actor + " moved " + whose + " to " + strings.ReplaceAll(to, "_", " ")
}

// capitalize makes "a resident" start a sentence; a name keeps its case after its first
// letter. It changes the first RUNE, not the first byte, so "élise" gives "Élise" (a cut byte
// is not valid UTF-8, and Postgres refuses it).
func capitalize(s string) string {
	r, size := utf8.DecodeRuneInString(s)
	if size == 0 || r == utf8.RuneError {
		return s
	}
	return string(unicode.ToUpper(r)) + s[size:]
}

// recordMessageFeed writes the feed row for a thread message. authorRole is hm or applicant.
func recordMessageFeed(ctx context.Context, q *gen.Queries, tid, appID uuid.UUID, authorRole string, authorID uuid.UUID, body string) error {
	return feed.Guard(ctx, q, "message", func() error { return recordMessageFeedRow(ctx, q, tid, appID, authorRole, authorID, body) })
}

// recordMessageFeedRow is the body of recordMessageFeed; recordMessageFeed runs it inside a feed savepoint.
func recordMessageFeedRow(ctx context.Context, q *gen.Queries, tid, appID uuid.UUID, authorRole string, authorID uuid.UUID, body string) error {
	app, err := feed.LoadApplication(ctx, q, appID)
	if err != nil {
		return err
	}
	subject := feed.Or(app.SubjectName, "a resident")
	e := feed.Event{
		SubjectUserID: feed.Member(app.UserID), SubjectName: app.SubjectName,
		VesselID: app.VesselID, VesselName: app.VesselName, ApplicationID: &app.ID,
		Link: app.Link(), Detail: map[string]any{"excerpt": feed.Excerpt(body, 120)},
	}
	if authorRole == authorHM {
		name, err := feed.Name(ctx, q, &authorID, feed.CtxName(ctx, "Staff"))
		if err != nil {
			return err
		}
		id, err := feed.MemberHere(ctx, q, &authorID)
		if err != nil {
			return err
		}
		e.Kind, e.ActorKind, e.ActorUserID, e.ActorName = "message.from_staff", feed.ActorStaff, id, name
		e.Summary = name + " wrote to " + subject + " about the " + app.TypeName + " application: “" + feed.Excerpt(body, 120) + "”"
	} else {
		name, err := feed.Name(ctx, q, &authorID, "A resident")
		if err != nil {
			return err
		}
		e.Kind, e.ActorKind, e.ActorUserID, e.ActorName = "message.from_resident", feed.ActorResident, feed.Member(authorID), name
		e.Summary = name + " wrote about the " + app.TypeName + " application: “" + feed.Excerpt(body, 120) + "”"
	}
	return feed.Record(ctx, q, tid, e)
}

// recordPermitFeed writes the feed row for a permit change (see feed.RecordPermit).
var recordPermitFeed = feed.RecordPermit

// RecordInvoiceEmailed writes invoice.emailed for an invoice a harbormaster sent by hand (the
// resend button, a new manual invoice, "Email open invoices"). The email itself runs outside
// a transaction, so the row has its own tenant tx, written after the send. by is the admin's
// membership (uuid.Nil for a platform super-admin with no membership here). The email is
// already sent, so a failure here is logged and never returned: it must not turn a sent email
// into a 500 or stop a batch.
func (s *Service) RecordInvoiceEmailed(ctx context.Context, tid, invoiceID, by uuid.UUID, note string) {
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		return feed.Guard(ctx, q, "invoice.emailed", func() error { return recordInvoiceEmailed(ctx, q, tid, invoiceID, by, note) })
	})
	if err != nil {
		slog.Error("feed: invoice.emailed not recorded", "tenant", tid, "invoice", invoiceID, "err", err)
	}
}

// recordInvoiceEmailed writes the invoice.emailed row (inside RecordInvoiceEmailed's savepoint).
func recordInvoiceEmailed(ctx context.Context, q *gen.Queries, tid, invoiceID, by uuid.UUID, note string) error {
	inv, err := feed.LoadInvoice(ctx, q, invoiceID)
	if err != nil {
		return err
	}
	id, err := feed.MemberHere(ctx, q, feed.Member(by))
	if err != nil {
		return err
	}
	name, err := feed.Name(ctx, q, id, feed.CtxName(ctx, "Staff"))
	if err != nil {
		return err
	}
	d := map[string]any{"reference": inv.Reference}
	if n := strings.TrimSpace(note); n != "" {
		d["note"] = feed.Excerpt(n, 120)
	}
	return feed.Record(ctx, q, tid, feed.Event{
		Kind: "invoice.emailed", ActorKind: feed.ActorStaff, ActorUserID: id, ActorName: name,
		SubjectUserID: feed.Member(inv.HolderID), SubjectName: inv.HolderName, InvoiceID: &inv.ID,
		Summary: name + " emailed invoice " + inv.Reference + " to " + feed.Or(inv.HolderName, "a resident"),
		Link:    inv.Link(), Detail: d,
	})
}

// recordAccountCreated writes person.account_created for a membership that an application
// made: a visitor's apply (an account with no password yet), a signed-in person who applied
// here for the first time (joined), or a customer an admin issued a permit for in person.
func recordAccountCreated(ctx context.Context, q *gen.Queries, tid, userID uuid.UUID, issuedBy *uuid.UUID, joined bool) error {
	return feed.Guard(ctx, q, "person.account_created", func() error { return recordAccountCreatedRow(ctx, q, tid, userID, issuedBy, joined) })
}

// recordAccountCreatedRow is the body of recordAccountCreated; recordAccountCreated runs it inside a feed savepoint.
func recordAccountCreatedRow(ctx context.Context, q *gen.Queries, tid, userID uuid.UUID, issuedBy *uuid.UUID, joined bool) error {
	name, err := feed.Name(ctx, q, &userID, "a resident")
	if err != nil {
		return err
	}
	e := feed.Event{
		Kind: "person.account_created", SubjectUserID: &userID, SubjectName: name,
		Link: "/admin/users/" + userID.String(), Detail: map[string]any{"joined": joined},
	}
	switch {
	case issuedBy != nil:
		e.ActorKind = feed.ActorStaff
		if e.ActorUserID, err = feed.MemberHere(ctx, q, issuedBy); err != nil {
			return err
		}
		if e.ActorName, err = feed.Name(ctx, q, e.ActorUserID, feed.CtxName(ctx, "Staff")); err != nil {
			return err
		}
		e.Summary = e.ActorName + " created an account for " + name + " to issue a permit in person"
	case joined:
		e.ActorKind, e.ActorUserID, e.ActorName = feed.ActorResident, &userID, name
		e.Summary = capitalize(name) + " joined the municipality by applying for a permit"
	default:
		e.ActorKind, e.ActorUserID, e.ActorName = feed.ActorResident, &userID, name
		e.Summary = "An account was made for " + name + " when they applied (no password yet)"
	}
	return feed.Record(ctx, q, tid, e)
}
