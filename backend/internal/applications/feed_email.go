package applications

import (
	"context"
	"maps"
	"time"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
)

// The live activity feed for email: email.sent where an email_messages row is written, and
// email.delivered / opened / clicked / bounced / spam_complaint from the provider webhook.
// All minor. A message to customers (kind broadcast) is exempt: its deliveries are one per
// recipient, and the broadcast.sent row carries the counts.

// emailFeedKind maps a provider event type to its feed kind.
var emailFeedKind = map[string]string{
	EmailEventDelivered: "email.delivered",
	EmailEventOpened:    "email.opened",
	EmailEventClicked:   "email.clicked",
	EmailEventBounced:   "email.bounced",
	EmailEventSpam:      "email.spam_complaint",
}

// emailSentence is the sentence of an email feed row. Pure.
func emailSentence(kind, recipient, subject string) string {
	quoted := "“" + subject + "”"
	switch kind {
	case "email.sent":
		return "Emailed " + recipient + ": " + quoted
	case "email.delivered":
		return "The email " + quoted + " was delivered to " + recipient
	case "email.opened":
		return recipient + " opened the email " + quoted
	case "email.clicked":
		return recipient + " clicked a link in the email " + quoted
	case "email.bounced":
		return "The email " + quoted + " to " + recipient + " bounced"
	case "email.spam_complaint":
		return recipient + " marked the email " + quoted + " as spam"
	}
	return kind + ": " + quoted
}

// recordEmailFeed writes one email feed row for the email_messages row msgID, in the
// caller's tenant tx.
func recordEmailFeed(ctx context.Context, q *gen.Queries, tid, msgID uuid.UUID, kind string, at *time.Time, detail map[string]any) error {
	return feed.Guard(ctx, q, kind, func() error { return recordEmailFeedRow(ctx, q, tid, msgID, kind, at, detail) })
}

// recordEmailFeedRow is the body of recordEmailFeed; recordEmailFeed runs it inside a feed savepoint.
func recordEmailFeedRow(ctx context.Context, q *gen.Queries, tid, msgID uuid.UUID, kind string, at *time.Time, detail map[string]any) error {
	m, err := q.FeedEmailMessage(ctx, msgID)
	if err != nil {
		return err
	}
	if m.Kind == "broadcast" {
		return nil
	}
	subject, err := feed.MemberHere(ctx, q, pgUUIDPtr(m.RecipientUserID))
	if err != nil {
		return err
	}
	e := feed.Event{
		Kind: kind, ActorKind: feed.ActorSystem, ActorName: feed.SystemName,
		SubjectUserID: subject, SubjectName: m.RecipientName,
		ApplicationID: pgUUIDPtr(m.ApplicationID), PermitID: pgUUIDPtr(m.PermitID), InvoiceID: pgUUIDPtr(m.InvoiceID),
		Summary:    emailSentence(kind, feed.Or(m.RecipientName, m.RecipientEmail), m.Subject),
		OccurredAt: at,
		Detail:     map[string]any{"emailKind": m.Kind, "to": m.RecipientEmail},
	}
	// The recipient acts when they open, click or complain.
	switch kind {
	case "email.opened", "email.clicked", "email.spam_complaint":
		e.ActorKind, e.ActorUserID, e.ActorName = feed.ActorResident, subject, feed.Or(m.RecipientName, m.RecipientEmail)
	}
	maps.Copy(e.Detail, detail)
	switch {
	case m.ApplicationID.Valid:
		e.Link = "/admin/permits/" + uuid.UUID(m.ApplicationID.Bytes).String()
	case m.PermitID.Valid:
		e.Link = "/admin/permits/" + uuid.UUID(m.PermitID.Bytes).String()
	case m.InvoiceID.Valid:
		e.Link = "/admin/invoices/" + uuid.UUID(m.InvoiceID.Bytes).String()
	case subject != nil:
		e.Link = "/admin/users/" + subject.String()
	}
	return feed.Record(ctx, q, tid, e)
}
