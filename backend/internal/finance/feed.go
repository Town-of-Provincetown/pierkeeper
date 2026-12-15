package finance

import (
	"context"
	"fmt"
	"maps"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
)

// The live activity feed (internal/feed): every online payment step, refund and Stripe or
// finance setup change writes one feed row in the SAME transaction as the change.

// payActor is who did a payment step.
type payActor int

const (
	byRequest payActor = iota // the request's actor (feed.Acting); the system in a webhook
	byHolder                  // the payment's holder (a resident paid)
	bySystem                  // the bank, Stripe or a timer
)

// paidHow is "by card", "by bank" or "by <method>".
func paidHow(method string) string {
	switch method {
	case MethodCard:
		return "by card"
	case MethodBank:
		return "by bank"
	}
	return "by " + method
}

// recordPayment writes one feed row about a payment. staffID, when not nil, makes the actor
// that staff member (a refund an admin asked for). summary makes the sentence from the
// actor's name, the holder's name and the payment.
func recordPayment(ctx context.Context, q *gen.Queries, tid, paymentID uuid.UUID, kind string, who payActor, staffID, staffIdentityID *uuid.UUID,
	summary func(actor, holder string, p gen.FeedPaymentRow) string, detail map[string]any) error {
	return feed.Guard(ctx, q, kind, func() error {
		return recordPaymentRow(ctx, q, tid, paymentID, kind, who, staffID, staffIdentityID, summary, detail)
	})
}

// recordPaymentRow is the body of recordPayment; recordPayment runs it inside a feed savepoint.
func recordPaymentRow(ctx context.Context, q *gen.Queries, tid, paymentID uuid.UUID, kind string, who payActor, staffID, staffIdentityID *uuid.UUID,
	summary func(actor, holder string, p gen.FeedPaymentRow) string, detail map[string]any) error {
	p, err := q.FeedPayment(ctx, paymentID)
	if err != nil {
		return fmt.Errorf("feed: payment: %w", err)
	}
	holder := feed.Or(p.HolderName, "a resident")
	var actorKind, actorName string
	var actorID, actorIdentID *uuid.UUID
	switch {
	case (staffID != nil && *staffID != uuid.Nil) || (staffIdentityID != nil && *staffIdentityID != uuid.Nil):
		actorKind = feed.ActorStaff
		actorIdentID = staffIdentityID
		if actorID, actorName, err = feed.MemberAndName(ctx, q, staffID, feed.CtxName(ctx, "Staff")); err != nil {
			return err
		}
	case who == byHolder:
		actorKind, actorID, actorName = feed.ActorResident, feed.Member(p.HolderUserID), holder
	case who == bySystem:
		actorKind, actorName = feed.ActorSystem, feed.SystemName
	default:
		if actorKind, actorID, actorName, err = feed.Acting(ctx, q); err != nil {
			return err
		}
	}
	d := map[string]any{"amountCents": int(p.AmountCents), "method": p.Method, "channel": p.Channel}
	if p.AppliedCents != nil {
		d["partPayment"] = true
		d["appliedCents"] = int(*p.AppliedCents)
	}
	maps.Copy(d, detail)
	e := feed.Event{
		Kind: kind, ActorKind: actorKind, ActorUserID: actorID, ActorIdentityID: actorIdentID, ActorName: actorName,
		SubjectUserID: feed.Member(p.HolderUserID), SubjectName: p.HolderName,
		Summary: summary(actorName, holder, p), Detail: d,
		Link: "/admin/users/" + p.HolderUserID.String(),
	}
	if p.InvoiceID.Valid {
		id := uuid.UUID(p.InvoiceID.Bytes)
		e.InvoiceID = &id
		e.Link = "/admin/invoices/" + id.String()
	}
	return feed.Record(ctx, q, tid, e)
}

func money(c int32) string { return feed.Money(int(c)) }

// recordPaymentStarted writes payment.started (minor): the holder opened an online payment.
func recordPaymentStarted(ctx context.Context, q *gen.Queries, tid, paymentID uuid.UUID) error {
	return recordPayment(ctx, q, tid, paymentID, "payment.started", byHolder, nil, nil,
		func(_, holder string, p gen.FeedPaymentRow) string {
			return fmt.Sprintf("%s started an online payment of %s %s", holder, money(p.AmountCents), paidHow(p.Method))
		}, nil)
}

// recordCheckoutCancelled writes checkout.cancelled (minor): an online payment ended with
// nothing paid (cancelled by the payer, or expired at Stripe).
func recordCheckoutCancelled(ctx context.Context, q *gen.Queries, tid, paymentID uuid.UUID) error {
	return recordPayment(ctx, q, tid, paymentID, "checkout.cancelled", byRequest, nil, nil,
		func(_, holder string, p gen.FeedPaymentRow) string {
			return fmt.Sprintf("The online payment of %s by %s did not complete. Nothing was charged", money(p.AmountCents), holder)
		}, nil)
}

// recordOnlinePayment writes payment.received for a settled online payment. processing is
// true for an authorized bank debit that has not cleared yet.
func recordOnlinePayment(ctx context.Context, q *gen.Queries, tid, paymentID uuid.UUID, processing bool) error {
	return recordPayment(ctx, q, tid, paymentID, "payment.received", byHolder, nil, nil,
		func(_, holder string, p gen.FeedPaymentRow) string {
			s := fmt.Sprintf("%s paid %s online %s", holder, money(p.AmountCents), paidHow(p.Method))
			if p.AppliedCents != nil {
				s = fmt.Sprintf("%s paid %s online %s, part of the balance", holder, money(p.AmountCents), paidHow(p.Method))
			}
			if processing {
				s += " (the bank payment is clearing)"
			}
			return s
		}, map[string]any{"processing": processing})
}

// recordBankCleared writes payment.bank_cleared (the system, minor).
func recordBankCleared(ctx context.Context, q *gen.Queries, tid, paymentID uuid.UUID) error {
	return recordPayment(ctx, q, tid, paymentID, "payment.bank_cleared", bySystem, nil, nil,
		func(_, holder string, p gen.FeedPaymentRow) string {
			return fmt.Sprintf("The bank payment of %s by %s cleared", money(p.AmountCents), holder)
		}, nil)
}

// recordBankFailed writes payment.bank_failed: the bank returned a debit.
func recordBankFailed(ctx context.Context, q *gen.Queries, tid, paymentID uuid.UUID) error {
	return recordPayment(ctx, q, tid, paymentID, "payment.bank_failed", bySystem, nil, nil,
		func(_, holder string, p gen.FeedPaymentRow) string {
			return fmt.Sprintf("The bank payment of %s by %s failed. The fee is due again", money(p.AmountCents), holder)
		}, nil)
}

// recordRefundIssued writes refund.issued at the refund flip. adminID/adminIdentityID is the
// admin who asked for it (both nil: a refund from the Stripe dashboard, recorded as the system).
func recordRefundIssued(ctx context.Context, q *gen.Queries, tid, paymentID uuid.UUID, adminID, adminIdentityID *uuid.UUID) error {
	return recordPayment(ctx, q, tid, paymentID, "refund.issued", bySystem, adminID, adminIdentityID,
		func(actor, holder string, p gen.FeedPaymentRow) string {
			if (adminID != nil && *adminID != uuid.Nil) || (adminIdentityID != nil && *adminIdentityID != uuid.Nil) {
				return fmt.Sprintf("%s refunded %s to %s", actor, money(p.AmountCents), holder)
			}
			return fmt.Sprintf("Refunded %s to %s", money(p.AmountCents), holder)
		}, nil)
}

// recordRefundFailed writes refund.failed (minor).
func recordRefundFailed(ctx context.Context, q *gen.Queries, tid, paymentID uuid.UUID) error {
	return recordPayment(ctx, q, tid, paymentID, "refund.failed", bySystem, nil, nil,
		func(_, holder string, p gen.FeedPaymentRow) string {
			return fmt.Sprintf("The refund of %s to %s failed. The payment stands", money(p.AmountCents), holder)
		}, nil)
}

// recordSetup writes a setup row (Stripe, finance settings, GL codes) with the request's actor.
func recordSetup(ctx context.Context, q *gen.Queries, tid uuid.UUID, kind, link string, detail map[string]any, summary func(actor string) string) error {
	return feed.RecordActing(ctx, q, tid, feed.Event{Kind: kind, Link: link, Detail: detail}, summary)
}
