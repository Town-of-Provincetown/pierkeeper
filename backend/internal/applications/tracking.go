package applications

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// emailMeta carries the linkage stored alongside a sent applicant email so the harbormaster can
// later audit its delivery/open/click history (migration 0057). Kind labels the email; the ids
// are nil when not applicable. ApplicationMessageID links a thread email to its exact message so
// the workspace can render delivery status inline under that message.
type emailMeta struct {
	Kind                 string
	RecipientUserID      *uuid.UUID
	ApplicationID        *uuid.UUID
	PermitID             *uuid.UUID
	ApplicationMessageID *uuid.UUID
	InvoiceID            *uuid.UUID // the invoice the email delivered
}

// recordSentEmail persists an email_messages row for a sent applicant email (best-effort, in its
// own tenant tx — a failure here must never affect the action that sent the mail). providerID is
// Postmark's MessageID (empty for the dev LogMailer → stored null, still a record of the send).
func (s *Service) recordSentEmail(ctx context.Context, tenantID uuid.UUID, providerID, to, subject string, meta emailMeta) {
	var pid *string
	if providerID != "" {
		pid = &providerID
	}
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		id, err := q.InsertEmailMessage(ctx, gen.InsertEmailMessageParams{
			TenantID:             tenantID,
			ProviderMessageID:    pid,
			Kind:                 meta.Kind,
			Subject:              subject,
			RecipientEmail:       to,
			RecipientUserID:      pgUUID(meta.RecipientUserID),
			ApplicationID:        pgUUID(meta.ApplicationID),
			PermitID:             pgUUID(meta.PermitID),
			ApplicationMessageID: pgUUID(meta.ApplicationMessageID),
			InvoiceID:            pgUUID(meta.InvoiceID),
		})
		if err != nil {
			return err
		}
		// A message to customers has no email.sent row (broadcast.sent carries the counts):
		// skip it before the feed reads the message. The feed row runs inside a savepoint, so
		// it can never lose the email_messages row.
		if meta.Kind == "broadcast" {
			return nil
		}
		return recordEmailFeed(ctx, q, tenantID, id, "email.sent", nil, nil)
	})
	if err != nil {
		slog.Error("email: sent email not recorded", "tenant", tenantID, "kind", meta.Kind, "to", to, "err", err)
	}
}

// Event kinds recorded from the provider webhook.
const (
	EmailEventDelivered = "delivered"
	EmailEventOpened    = "opened"
	EmailEventClicked   = "clicked"
	EmailEventBounced   = "bounced"
	EmailEventSpam      = "spam_complaint"
)

// ProviderEmailEvent is a normalized open/click/delivery event from the email provider's webhook
// (Postmark), keyed by the provider MessageID we stored at send time.
type ProviderEmailEvent struct {
	ProviderMessageID string
	Type              string    // one of the EmailEvent* constants
	OccurredAt        time.Time // provider RecordedAt
	ClickedURL        string    // click events only
	ClientInfo        []byte    // jsonb: ip / user-agent / client / os / bounce reason
}

// RecordProviderEmailEvent persists a provider webhook event against the email it belongs to and
// updates that email's rollup (delivered/opened/clicked/bounced). The provider id is resolved to
// its tenant via the SECURITY DEFINER function (the webhook has no tenant context), then the write
// runs inside that tenant's tx under RLS. Returns ok=false (no error) for an unknown MessageID so
// the webhook can 200-ack and ignore it.
func (s *Service) RecordProviderEmailEvent(ctx context.Context, evt ProviderEmailEvent) (ok bool, err error) {
	msgID, tenantID, found, err := s.store.EmailMessageTenant(ctx, evt.ProviderMessageID)
	if err != nil || !found {
		return false, err
	}
	at := pgtype.Timestamptz{Time: evt.OccurredAt, Valid: !evt.OccurredAt.IsZero()}
	if !at.Valid {
		at = pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}
	}
	ci := evt.ClientInfo
	if ci == nil {
		ci = []byte("{}")
	}
	var url *string
	if evt.ClickedURL != "" {
		url = &evt.ClickedURL
	}
	err = s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		if e := q.InsertEmailEvent(ctx, gen.InsertEmailEventParams{
			TenantID: tenantID, EmailMessageID: msgID, Type: evt.Type,
			OccurredAt: at, ClickedUrl: url, ClientInfo: ci,
		}); e != nil {
			return e
		}
		if kind, ok := emailFeedKind[evt.Type]; ok {
			d := map[string]any{}
			if evt.ClickedURL != "" {
				d["url"] = evt.ClickedURL
			}
			when := at.Time
			if e := recordEmailFeed(ctx, q, tenantID, msgID, kind, &when, d); e != nil {
				return e
			}
		}
		switch evt.Type {
		case EmailEventDelivered:
			return q.ApplyDeliveredEvent(ctx, gen.ApplyDeliveredEventParams{At: at, ID: msgID})
		case EmailEventOpened:
			return q.ApplyOpenedEvent(ctx, gen.ApplyOpenedEventParams{At: at, ID: msgID})
		case EmailEventClicked:
			return q.ApplyClickedEvent(ctx, gen.ApplyClickedEventParams{At: at, ID: msgID})
		case EmailEventBounced:
			return q.ApplyBouncedEvent(ctx, gen.ApplyBouncedEventParams{At: at, ID: msgID})
		default: // spam_complaint: recorded as an event, no rollup column
			return nil
		}
	})
	return err == nil, err
}
