package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/finance"
	"github.com/stripe/stripe-go/v87/webhook"
)

// handleStripeWebhook ingests v1 payment/refund snapshots. Hand-mounted (not in the OpenAPI
// spec) at the /api/v1 top level: resolved by connected-account id, NOT tenant host, and
// CSRF-exempt via the /webhooks/ prefix — the Postmark-webhook pattern. Signature-
// verified with STRIPE_WEBHOOK_SECRET (empty ⇒ 503, never accept unauthenticated
// writes). Always 200-acks verified, well-formed events (even unknown accounts/types)
// so Stripe doesn't retry-storm; 5xx only on our own persistence failure. NB: the
// Stripe endpoint must be configured to listen to events on CONNECTED accounts because
// direct-charge Checkout/refund events fire there. Accounts v2 lifecycle events use the
// separately signed /webhooks/stripe-v2 thin-event destination.
func (s *Server) handleStripeWebhook(w http.ResponseWriter, r *http.Request) {
	if s.stripeWebhookSecret == "" {
		http.Error(w, "payments not configured", http.StatusServiceUnavailable)
		return
	}
	payload, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		http.Error(w, "bad payload", http.StatusBadRequest)
		return
	}
	event, err := webhook.ConstructEventWithOptions(payload, r.Header.Get("Stripe-Signature"),
		s.stripeWebhookSecret, webhook.ConstructEventOptions{IgnoreAPIVersionMismatch: true})
	if err != nil {
		// The cause says whether the secret is wrong (no valid signature), the delivery is
		// stale, or the body did not parse. It never contains the secret.
		log.Printf("stripe webhook: refused: %v", err)
		http.Error(w, "bad signature", http.StatusUnauthorized)
		return
	}

	switch string(event.Type) {
	case "checkout.session.completed", "checkout.session.async_payment_succeeded",
		"checkout.session.async_payment_failed", "checkout.session.expired":
		var sess struct {
			ID            string            `json:"id"`
			PaymentIntent string            `json:"payment_intent"`
			PaymentStatus string            `json:"payment_status"`
			AmountTotal   int               `json:"amount_total"`
			Currency      string            `json:"currency"`
			Metadata      map[string]string `json:"metadata"`
		}
		if err := json.Unmarshal(event.Data.Raw, &sess); err != nil || sess.ID == "" {
			w.WriteHeader(http.StatusOK) // malformed-but-signed: ack and ignore
			return
		}
		tid, ok, lookupErr := s.tenantForAccount(r.Context(), event.Account)
		if lookupErr != nil {
			slog.ErrorContext(r.Context(), "stripe webhook: account lookup", "detail", fmt.Sprintf("stripe webhook: account lookup %s", event.Account), "err", lookupErr)
			http.Error(w, "account lookup failed", http.StatusInternalServerError)
			return
		}
		if !ok {
			w.WriteHeader(http.StatusOK) // an account we don't know: ack and ignore
			return
		}
		// invoiceId is the pre-0064 compatibility path. paymentId lets an event recover a
		// durable two-phase attempt when Stripe's create response was lost before attach.
		invoiceID, paymentID := uuid.Nil, uuid.Nil
		if raw := sess.Metadata["invoiceId"]; raw != "" {
			if parsed, parseErr := uuid.Parse(raw); parseErr == nil {
				invoiceID = parsed
			}
		}
		if raw := sess.Metadata["paymentId"]; raw != "" {
			if parsed, parseErr := uuid.Parse(raw); parseErr == nil {
				paymentID = parsed
			}
		}
		var err error
		switch string(event.Type) {
		case "checkout.session.completed", "checkout.session.async_payment_succeeded":
			// The service decides by payment_status and the attempt's method: "paid" settles
			// (or clears a processing bank debit); a bank attempt completing "unpaid" is an
			// authorized debit that counts as paid (processing); a card attempt completing
			// "unpaid" stays pending.
			err = s.finance.SettleCheckout(r.Context(), tid, event.Account, sess.ID, sess.PaymentIntent, paymentID, invoiceID, sess.AmountTotal, sess.Currency, sess.PaymentStatus)
		case "checkout.session.async_payment_failed":
			// A pending attempt fails as before. A processing bank debit that the bank
			// returned is reversed: its lines are owed again and both parties are emailed.
			err = s.finance.FailAsyncPayment(r.Context(), tid, event.Account, sess.ID, sess.PaymentIntent, paymentID, invoiceID)
		case "checkout.session.expired":
			err = s.finance.FailCheckout(r.Context(), tid, event.Account, sess.ID, paymentID, invoiceID)
		}
		if err != nil {
			slog.ErrorContext(r.Context(), "stripe webhook: record event", "detail", fmt.Sprintf("stripe webhook: %s %s", event.Type, sess.ID), "err", err)
			http.Error(w, "record failed", http.StatusInternalServerError) // let Stripe retry
			return
		}
	case "refund.created", "refund.updated", "refund.failed":
		var refund struct {
			ID            string            `json:"id"`
			PaymentIntent string            `json:"payment_intent"`
			Status        string            `json:"status"`
			Amount        int               `json:"amount"`
			Currency      string            `json:"currency"`
			Metadata      map[string]string `json:"metadata"`
		}
		if err := json.Unmarshal(event.Data.Raw, &refund); err != nil || refund.ID == "" || refund.PaymentIntent == "" {
			w.WriteHeader(http.StatusOK)
			return
		}
		if event.Type == "refund.failed" {
			refund.Status = "failed"
		}
		tid, ok, lookupErr := s.tenantForAccount(r.Context(), event.Account)
		if lookupErr != nil {
			slog.ErrorContext(r.Context(), "stripe webhook: account lookup", "detail", fmt.Sprintf("stripe webhook: account lookup %s", event.Account), "err", lookupErr)
			http.Error(w, "account lookup failed", http.StatusInternalServerError)
			return
		}
		if !ok {
			w.WriteHeader(http.StatusOK)
			return
		}
		paymentID, attemptID := uuid.Nil, uuid.Nil
		if raw := refund.Metadata["paymentId"]; raw != "" {
			parsed, parseErr := uuid.Parse(raw)
			if parseErr == nil {
				paymentID = parsed
			}
		}
		if raw := refund.Metadata["refundAttemptId"]; raw != "" {
			parsed, parseErr := uuid.Parse(raw)
			if parseErr == nil {
				attemptID = parsed
			}
		}
		if err := s.finance.HandleRefundEvent(r.Context(), tid, finance.RefundEvent{
			ID: refund.ID, PaymentIntentID: refund.PaymentIntent, Status: refund.Status,
			AmountCents: refund.Amount, Currency: refund.Currency,
			PaymentID: paymentID, AttemptID: attemptID,
		}); err != nil {
			slog.ErrorContext(r.Context(), "stripe webhook: record event", "detail", fmt.Sprintf("stripe webhook: %s %s", event.Type, refund.ID), "err", err)
			http.Error(w, "record failed", http.StatusInternalServerError)
			return
		}
	case "charge.refunded":
		var ch struct {
			PaymentIntent  string `json:"payment_intent"`
			Refunded       bool   `json:"refunded"`
			Amount         int    `json:"amount"`
			AmountRefunded int    `json:"amount_refunded"`
			Refunds        struct {
				Data []struct {
					ID       string `json:"id"`
					Amount   int    `json:"amount"`
					Status   string `json:"status"`
					Currency string `json:"currency"`
				} `json:"data"`
			} `json:"refunds"`
		}
		if err := json.Unmarshal(event.Data.Raw, &ch); err != nil || ch.PaymentIntent == "" {
			w.WriteHeader(http.StatusOK)
			return
		}
		tid, ok, lookupErr := s.tenantForAccount(r.Context(), event.Account)
		if lookupErr != nil {
			slog.ErrorContext(r.Context(), "stripe webhook: account lookup", "detail", fmt.Sprintf("stripe webhook: account lookup %s", event.Account), "err", lookupErr)
			http.Error(w, "account lookup failed", http.StatusInternalServerError)
			return
		}
		if !ok {
			w.WriteHeader(http.StatusOK)
			return
		}
		// PierKeeper initiates only whole-payment refunds. Stripe emits this event for
		// partial refunds too; refund.* remains authoritative for component coverage.
		if !ch.Refunded {
			log.Printf("stripe webhook: partial refund for %s (%d/%d); ledger unchanged", ch.PaymentIntent, ch.AmountRefunded, ch.Amount)
			w.WriteHeader(http.StatusOK)
			return
		}
		// Catches BOTH our own refunds (idempotent confirmation) and refunds issued
		// straight from the Stripe dashboard, so the town's books follow either way.
		for _, candidate := range ch.Refunds.Data {
			currency := candidate.Currency
			if currency == "" {
				currency = "usd"
			}
			if err := s.finance.HandleRefundEvent(r.Context(), tid, finance.RefundEvent{
				ID: candidate.ID, PaymentIntentID: ch.PaymentIntent, Status: candidate.Status,
				AmountCents: candidate.Amount, Currency: currency,
			}); err != nil {
				slog.ErrorContext(r.Context(), "stripe webhook: charge.refunded component", "detail", fmt.Sprintf("stripe webhook: charge.refunded component %s", candidate.ID), "err", err)
				http.Error(w, "record failed", http.StatusInternalServerError)
				return
			}
		}
		if err := s.finance.HandleChargeRefunded(r.Context(), tid, ch.PaymentIntent, "", 0, ""); err != nil {
			slog.ErrorContext(r.Context(), "stripe webhook: charge.refunded", "detail", fmt.Sprintf("stripe webhook: charge.refunded %s", ch.PaymentIntent), "err", err)
			http.Error(w, "record failed", http.StatusInternalServerError)
			return
		}
	}
	w.WriteHeader(http.StatusOK)
}

// tenantForAccount resolves the connected-account id an event fired on to our tenant.
// tenant_stripe_accounts is the non-RLS platform table (Queries(), never WithTenantTx) —
// the webhook arrives with no tenant host, which is the whole reason that table exists.
func (s *Server) tenantForAccount(ctx context.Context, acct string) (uuid.UUID, bool, error) {
	if acct == "" {
		return uuid.Nil, false, nil
	}
	tid, err := s.store.Queries().GetTenantForStripeAccount(ctx, acct)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, false, nil
	}
	if err != nil {
		return uuid.Nil, false, err
	}
	return tid, true, nil
}
