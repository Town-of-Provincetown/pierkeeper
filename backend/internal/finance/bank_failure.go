package finance

import (
	"context"
	"errors"
	"fmt"
	"log"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
)

// A returned bank debit is handled in two steps (see FailAsyncPayment). The first step
// records the failure and cannot be blocked. The second step, here, puts the lines back as
// owed. It can be blocked by another online payment in progress on the same invoice, so it
// is written to run any number of times: from the webhook, from a re-delivery, and from
// SweepBankFailures. Only the run that actually changes the lines sends the emails.

// reverseBankFailure puts the lines of a returned bank debit back on their invoices as
// owed, voids its processing fee, and re-derives each invoice, in one transaction. It
// returns billing.ErrCheckoutPending when another online payment holds the lines. It does
// nothing when the payment is not a returned debit, or when its lines are already reversed.
// After the commit, and only when this call re-owed lines, it emails the holder and the
// harbormasters.
func (s *Service) reverseBankFailure(ctx context.Context, tid, paymentID uuid.UUID) error {
	reversed := false
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if _, e := q.LockBankFailureForReversal(ctx, paymentID); errors.Is(e, pgx.ErrNoRows) {
			return nil
		} else if e != nil {
			return e
		}
		if busy, e := q.PaymentHasPendingCheckout(ctx, pgUUIDv(paymentID)); e != nil {
			return e
		} else if busy {
			return billing.ErrCheckoutPending
		}
		reowed, e := q.ReowePaymentCharges(ctx, pgUUIDv(paymentID))
		if e != nil {
			return e
		}
		voided, e := q.VoidPaidFeeChargeForPayment(ctx, pgUUIDv(paymentID))
		if e != nil {
			return e
		}
		// ReowePaymentCharges updates only paid lines. 0 rows: an earlier run reversed them.
		reversed = len(reowed) > 0
		return syncRefundInvoices(ctx, q, append(reowed, voided...))
	})
	if pgerr.IsConstraint(err, "charges_no_active_checkout") {
		// The database guard saw a payment in progress that the check above did not (a
		// legacy attempt with no invoice link). Treat it the same way.
		return billing.ErrCheckoutPending
	}
	if err != nil {
		return err
	}
	if reversed && s.onBankFailed != nil {
		s.onBankFailed(ctx, tid, paymentID)
	}
	return nil
}

// completeBankReversal reverses a returned bank debit. When another online payment in
// progress blocks it, it expires that payment's Stripe session (as the cancel-return does)
// and tries once more. An attempt with no session id cannot be expired: Stripe may have made
// a session we do not know, and failing it here could lose a real payment. That attempt is
// left to finish by itself; the sweep then completes the reversal. Returns
// billing.ErrCheckoutPending while it stays blocked.
func (s *Service) completeBankReversal(ctx context.Context, tid, paymentID uuid.UUID) error {
	err := s.reverseBankFailure(ctx, tid, paymentID)
	if !errors.Is(err, billing.ErrCheckoutPending) {
		return err
	}
	s.expireBlockingCheckouts(ctx, tid, paymentID)
	err = s.reverseBankFailure(ctx, tid, paymentID)
	if errors.Is(err, billing.ErrCheckoutPending) {
		log.Printf("bank payment %s: failed; the lines stay paid until the payment in progress on its invoice finishes", paymentID)
	}
	return err
}

// expireBlockingCheckouts expires, at Stripe, each online payment in progress on the invoices
// the returned debit paid, and fails it locally once Stripe confirms. The invoice balance
// changes with the reversal, so a session opened for the old balance must not stay open.
// Best-effort: a refusal (for example, the payer completed the session a moment ago) is
// logged, and the completion webhook or the sweep finishes the work.
func (s *Service) expireBlockingCheckouts(ctx context.Context, tid, paymentID uuid.UUID) {
	var blockers []gen.ListCheckoutsBlockingPaymentRow
	if err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var e error
		blockers, e = q.ListCheckoutsBlockingPayment(ctx, pgUUIDv(paymentID))
		return e
	}); err != nil {
		slog.ErrorContext(ctx, "bank payment: list blocking checkouts", "detail", fmt.Sprintf("bank payment %s: list blocking checkouts", paymentID), "err", err)
		return
	}
	if s.provider == nil {
		return
	}
	for _, b := range blockers {
		if b.StripeCheckoutSessionID == nil || *b.StripeCheckoutSessionID == "" || !b.CheckoutInvoiceID.Valid {
			log.Printf("bank payment %s: attempt %s has no session yet; waiting for it", paymentID, b.ID)
			continue
		}
		account := ""
		if b.CheckoutAccountID != nil {
			account = *b.CheckoutAccountID
		}
		if account == "" {
			var err error
			if account, err = s.accountID(ctx, tid); err != nil {
				slog.ErrorContext(ctx, "bank payment: account for attempt", "detail", fmt.Sprintf("bank payment %s: account for attempt %s", paymentID, b.ID), "err", err)
				continue
			}
		}
		session := *b.StripeCheckoutSessionID
		if err := s.provider.ExpireCheckoutSession(ctx, account, session); err != nil {
			slog.ErrorContext(ctx, "bank payment: expire session", "detail", fmt.Sprintf("bank payment %s: expire session %s", paymentID, session), "err", err)
			continue
		}
		if err := s.FailCheckout(ctx, tid, account, session, uuid.Nil, uuid.UUID(b.CheckoutInvoiceID.Bytes)); err != nil {
			slog.ErrorContext(ctx, "bank payment: fail expired attempt", "detail", fmt.Sprintf("bank payment %s: fail expired attempt %s", paymentID, b.ID), "err", err)
		}
	}
}

// SweepBankFailures completes every reversal of a returned bank debit that a payment in
// progress blocked when the failure arrived. The server runs it on a short ticker, per
// tenant, best-effort. Each reversal is idempotent and emails only when it changes the lines.
func (s *Service) SweepBankFailures(ctx context.Context) {
	tenants, err := s.store.Queries().ListTenants(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "bank failure sweep: list tenants", "err", err)
		return
	}
	for _, t := range tenants {
		s.SweepBankFailuresForTenant(ctx, t.ID)
	}
}

// SweepBankFailuresForTenant is SweepBankFailures for one tenant.
func (s *Service) SweepBankFailuresForTenant(ctx context.Context, tid uuid.UUID) {
	var ids []uuid.UUID
	if err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var e error
		ids, e = q.ListUnreversedBankFailures(ctx)
		return e
	}); err != nil {
		slog.ErrorContext(ctx, "bank failure sweep: tenant", "detail", fmt.Sprintf("bank failure sweep: tenant %s", tid), "err", err)
		return
	}
	for _, id := range ids {
		if err := s.completeBankReversal(ctx, tid, id); err != nil && !errors.Is(err, billing.ErrCheckoutPending) {
			slog.ErrorContext(ctx, "bank failure sweep: payment", "detail", fmt.Sprintf("bank failure sweep: payment %s", id), "err", err)
		}
	}
}
