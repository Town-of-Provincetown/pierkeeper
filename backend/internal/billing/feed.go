package billing

import (
	"context"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
)

// The live activity feed: invoices, offline payments and voided charges write a feed row in
// the SAME transaction as the change (internal/feed).

// staffOrSystem is the actor of a billing change: staff when an admin's membership or global
// identity is known (a Superuser in CreateManualInvoice passes &uuid.Nil + identity), else
// the system (an invoice raised by a lifecycle event, where both are nil).
func staffOrSystem(ctx context.Context, q *gen.Queries, by, byIdentity *uuid.UUID) (kind string, id *uuid.UUID, name string, err error) {
	if by == nil && byIdentity == nil {
		return feed.ActorSystem, nil, feed.SystemName, nil
	}
	if id, err = feed.MemberHere(ctx, q, by); err != nil {
		return "", nil, "", err
	}
	name, err = feed.Name(ctx, q, by, feed.CtxName(ctx, "Staff"))
	return feed.ActorStaff, id, name, err
}

// staffActor is a change that only staff make (a super-admin with no membership here has no
// id and has the request actor's name, else "Staff").
func staffActor(ctx context.Context, q *gen.Queries, by uuid.UUID) (string, *uuid.UUID, string, error) {
	kind, id, name, err := staffOrSystem(ctx, q, feed.Member(by), feed.CtxIdentityID(ctx))
	if kind == feed.ActorSystem {
		return feed.ActorStaff, nil, feed.CtxName(ctx, "Staff"), err
	}
	return kind, id, name, err
}

// recordInvoiceCreated writes invoice.created.
func recordInvoiceCreated(ctx context.Context, q *gen.Queries, tid, invoiceID uuid.UUID, createdBy, createdByIdentity *uuid.UUID) error {
	return feed.Guard(ctx, q, "invoice.created", func() error {
		return recordInvoiceCreatedRow(ctx, q, tid, invoiceID, createdBy, createdByIdentity)
	})
}

// recordInvoiceCreatedRow is the body of recordInvoiceCreated; recordInvoiceCreated runs it inside a feed savepoint.
func recordInvoiceCreatedRow(ctx context.Context, q *gen.Queries, tid, invoiceID uuid.UUID, createdBy, createdByIdentity *uuid.UUID) error {
	inv, err := feed.LoadInvoice(ctx, q, invoiceID)
	if err != nil {
		return err
	}
	kind, id, name, err := staffOrSystem(ctx, q, createdBy, createdByIdentity)
	if err != nil {
		return err
	}
	holder := feed.Or(inv.HolderName, "a resident")
	summary := "Invoice " + inv.Reference + " for " + feed.Money(inv.TotalCents) + " was created for " + holder
	if kind == feed.ActorStaff {
		summary = name + " created invoice " + inv.Reference + " for " + feed.Money(inv.TotalCents) + " for " + holder
	}
	return feed.Record(ctx, q, tid, feed.Event{
		Kind: "invoice.created", ActorKind: kind, ActorUserID: id, ActorIdentityID: createdByIdentity, ActorName: name,
		SubjectUserID: feed.Member(inv.HolderID), SubjectName: inv.HolderName, InvoiceID: &inv.ID,
		Summary: summary, Link: inv.Link(),
		Detail: map[string]any{"reference": inv.Reference, "totalCents": inv.TotalCents},
	})
}

// recordInvoiceVoided writes invoice.voided. totalCents is the amount that was owed.
func recordInvoiceVoided(ctx context.Context, q *gen.Queries, tid, invoiceID, by uuid.UUID, totalCents int) error {
	return feed.Guard(ctx, q, "invoice.voided", func() error { return recordInvoiceVoidedRow(ctx, q, tid, invoiceID, by, totalCents) })
}

// recordInvoiceVoidedRow is the body of recordInvoiceVoided; recordInvoiceVoided runs it inside a feed savepoint.
func recordInvoiceVoidedRow(ctx context.Context, q *gen.Queries, tid, invoiceID, by uuid.UUID, totalCents int) error {
	inv, err := feed.LoadInvoice(ctx, q, invoiceID)
	if err != nil {
		return err
	}
	kind, id, name, err := staffActor(ctx, q, by)
	if err != nil {
		return err
	}
	return feed.Record(ctx, q, tid, feed.Event{
		Kind: "invoice.voided", ActorKind: kind, ActorUserID: id, ActorName: name,
		SubjectUserID: feed.Member(inv.HolderID), SubjectName: inv.HolderName, InvoiceID: &inv.ID,
		Summary: name + " voided invoice " + inv.Reference + " (" + feed.Money(totalCents) + ") of " + feed.Or(inv.HolderName, "a resident"),
		Link:    inv.Link(),
		Detail:  map[string]any{"reference": inv.Reference, "amountCents": totalCents},
	})
}

// recordOfflinePayment writes payment.received for a payment staff recorded (channel offline).
// invoiceID may be uuid.Nil (a charge with no invoice).
func recordOfflinePayment(ctx context.Context, q *gen.Queries, tid, holderID, invoiceID, by uuid.UUID, amountCents int, method string, part bool) error {
	return feed.Guard(ctx, q, "payment.received", func() error {
		return recordOfflinePaymentRow(ctx, q, tid, holderID, invoiceID, by, amountCents, method, part)
	})
}

// recordOfflinePaymentRow is the body of recordOfflinePayment; recordOfflinePayment runs it inside a feed savepoint.
func recordOfflinePaymentRow(ctx context.Context, q *gen.Queries, tid, holderID, invoiceID, by uuid.UUID, amountCents int, method string, part bool) error {
	kind, id, name, err := staffActor(ctx, q, by)
	if err != nil {
		return err
	}
	holderName, err := feed.Name(ctx, q, &holderID, "")
	if err != nil {
		return err
	}
	e := feed.Event{
		Kind: "payment.received", ActorKind: kind, ActorUserID: id, ActorName: name,
		SubjectUserID: feed.Member(holderID), SubjectName: holderName,
		Summary: name + " recorded a " + feed.Money(amountCents) + " " + method + " payment from " + feed.Or(holderName, "a resident"),
		Detail:  map[string]any{"amountCents": amountCents, "method": method, "channel": "offline", "partPayment": part},
	}
	if invoiceID != uuid.Nil {
		e.InvoiceID = &invoiceID
		e.Link = "/admin/invoices/" + invoiceID.String()
	} else {
		e.Link = "/admin/users/" + holderID.String()
	}
	return feed.Record(ctx, q, tid, e)
}

// recordChargeVoided writes charge.voided.
func recordChargeVoided(ctx context.Context, q *gen.Queries, tid uuid.UUID, c VoidedCharge, by uuid.UUID) error {
	return feed.Guard(ctx, q, "charge.voided", func() error { return recordChargeVoidedRow(ctx, q, tid, c, by) })
}

// recordChargeVoidedRow is the body of recordChargeVoided; recordChargeVoided runs it inside a feed savepoint.
func recordChargeVoidedRow(ctx context.Context, q *gen.Queries, tid uuid.UUID, c VoidedCharge, by uuid.UUID) error {
	kind, id, name, err := staffActor(ctx, q, by)
	if err != nil {
		return err
	}
	holderName, err := feed.Name(ctx, q, &c.HolderUserID, "")
	if err != nil {
		return err
	}
	e := feed.Event{
		Kind: "charge.voided", ActorKind: kind, ActorUserID: id, ActorName: name,
		SubjectUserID: feed.Member(c.HolderUserID), SubjectName: holderName, InvoiceID: c.InvoiceID,
		Summary: name + " voided the charge “" + c.Description + "” (" + feed.Money(c.AmountCents) + ") of " + feed.Or(holderName, "a resident"),
		Detail:  map[string]any{"amountCents": c.AmountCents, "chargeKind": c.Kind},
		Link:    "/admin/users/" + c.HolderUserID.String(),
	}
	if c.InvoiceID != nil {
		e.Link = "/admin/invoices/" + c.InvoiceID.String()
	}
	return feed.Record(ctx, q, tid, e)
}
