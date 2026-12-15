package finance

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
)

var (
	ErrPaymentNotFound = errors.New("payment not found")
	ErrNotRefundable   = errors.New("payment is not refundable")
	// ErrRefundFailed means Stripe authoritatively rejected/canceled this attempt.
	// The paid ledger remains intact and another admin request can safely try again.
	ErrRefundFailed                 = errors.New("refund failed")
	ErrRefundReconciliationRequired = errors.New("refund requires reconciliation")
	// ErrPaymentSpansPermits: a payment on this permit also paid for another permit, so a
	// refund "from this permit" would refund the other one too. Refund it from the invoice.
	ErrPaymentSpansPermits = errors.New("payment also paid for another permit")
	// ErrPaymentClearing: a bank payment counts as paid but the bank has not cleared it yet.
	// Stripe cannot refund an uncleared debit, so the refund waits (→ 409).
	ErrPaymentClearing = errors.New("the bank payment has not cleared yet")
)

type preparedRefund struct {
	paymentID, attemptID uuid.UUID
	intent, accountID    string
	amountCents          int
	shouldCall           bool
}

// RefundEvent is a verified Stripe refund snapshot. Tenant identity is deliberately
// absent: it comes only from the signed event's connected-account id.
type RefundEvent struct {
	ID              string
	PaymentIntentID string
	Status          string
	AmountCents     int
	Currency        string
	PaymentID       uuid.UUID
	AttemptID       uuid.UUID
}

// RefundPayment records a durable refund attempt for an online payment before it calls
// Stripe. The attempt UUID is its idempotency key, so an ambiguous response retries one refund.
// The paid ledger changes only after an authoritative succeeded provider status.
func (s *Service) RefundPayment(ctx context.Context, tid, paymentID, adminID uuid.UUID) error {
	// online is true when the payment came through Stripe, so its refund goes through
	// Stripe too. An offline refund is record-keeping only.
	var online bool
	var prepared preparedRefund
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		p, err := q.GetPaymentForRefund(ctx, paymentID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPaymentNotFound
		}
		if err != nil {
			return err
		}
		if p.Status == "processing" {
			return ErrPaymentClearing
		}
		if p.Status != "succeeded" {
			return ErrNotRefundable
		}
		// An online checkout in progress on the same invoice would refuse the ledger change
		// AFTER Stripe had refunded. Refuse first, before any money moves.
		if busy, err := q.PaymentHasPendingCheckout(ctx, pgUUIDv(paymentID)); err != nil {
			return err
		} else if busy {
			return billing.ErrCheckoutPending
		}
		online = p.Channel == "online"
		if !online {
			return nil
		}
		if s.provider == nil {
			return ErrNotConfigured
		}
		if p.StripePaymentIntentID == nil || *p.StripePaymentIntentID == "" {
			return ErrNotRefundable
		}
		refunded, err := q.SucceededPaymentRefundTotal(ctx, paymentID)
		if err != nil {
			return err
		}
		if refunded > 0 && refunded < int64(p.AmountCents) {
			return ErrNotRefundable // app supports whole refunds, not a remaining-balance refund
		}
		prepared = preparedRefund{
			paymentID: paymentID, intent: *p.StripePaymentIntentID,
			amountCents: int(p.AmountCents), shouldCall: true,
		}
		if p.CheckoutAccountID != nil {
			prepared.accountID = *p.CheckoutAccountID
		}
		live, err := q.GetLivePaymentRefund(ctx, paymentID)
		switch {
		case err == nil:
			prepared.attemptID = live.ID
			if live.StripeRefundID != nil {
				prepared.shouldCall = false
			} else if time.Since(live.CreatedAt.Time) >= 24*time.Hour {
				return ErrRefundReconciliationRequired
			}
		case errors.Is(err, pgx.ErrNoRows):
			created, createErr := q.CreatePaymentRefundAttempt(ctx, gen.CreatePaymentRefundAttemptParams{
				TenantID: tid, PaymentID: paymentID, AmountCents: p.AmountCents,
				Currency: "usd", RequestedBy: pgUUIDp(&adminID), RequestedByIdentityID: pgUUIDp(feed.CtxIdentityID(ctx)),
			})
			if createErr != nil {
				return createErr
			}
			prepared.attemptID = created.ID
		default:
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	if !online {
		return s.applyRefund(ctx, tid, paymentID, &adminID, feed.CtxIdentityID(ctx))
	}
	if prepared.accountID == "" {
		prepared.accountID, err = s.accountID(ctx, tid)
		if err != nil {
			return err
		}
	}
	if !prepared.shouldCall {
		return nil
	}
	result, err := s.provider.CreateRefund(ctx, RefundRequest{
		AccountID: prepared.accountID, PaymentIntentID: prepared.intent,
		PaymentID: paymentID.String(), AttemptID: prepared.attemptID.String(),
		IdempotencyKey: "hm-refund:" + prepared.attemptID.String(), AmountCents: prepared.amountCents,
	})
	if err != nil {
		if !refundMayExist(err) {
			if failErr := s.failRefundAttempt(ctx, tid, prepared); failErr != nil {
				return failErr
			}
			return fmt.Errorf("%w: %v", ErrRefundFailed, err)
		}
		return err
	}
	status, err := s.recordRefundResult(ctx, tid, prepared, result)
	if err != nil {
		return err
	}
	if status == "failed" || status == "canceled" {
		return ErrRefundFailed
	}
	return nil
}

// HandleRefundEvent ingests refund.created/refund.updated/refund.failed. It resolves by payment
// intent inside the account-derived tenant, verifies the amount/currency, then correlates
// by immutable Stripe refund id or our attempt metadata. A delayed failure for attempt
// A therefore cannot undo a later successful attempt B.
func (s *Service) HandleRefundEvent(ctx context.Context, tid uuid.UUID, event RefundEvent) error {
	if event.ID == "" || event.PaymentIntentID == "" || event.AmountCents <= 0 || event.Currency != "usd" || !validRefundStatus(event.Status) {
		return nil
	}
	var applied bool
	var paymentID uuid.UUID
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		payment, err := q.GetPaymentByIntentForRefund(ctx, new(event.PaymentIntentID))
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		paymentID = payment.ID
		if payment.Channel != "online" || event.AmountCents > int(payment.AmountCents) {
			return nil // malformed or unrelated refund
		}
		if event.PaymentID != uuid.Nil && event.PaymentID != payment.ID {
			event.AttemptID = uuid.Nil // inconsistent hint: do not bind it, still record money
		}

		attemptID, found, err := findRefundAttemptForEvent(ctx, q, payment.ID, event)
		if err != nil {
			return err
		}
		if !found {
			// Metadata is only a correlation hint. Once account, intent, amount, and
			// currency are verified, an unknown hint is recorded as a dashboard row.
			created, createErr := q.CreateDashboardRefundAttempt(ctx, gen.CreateDashboardRefundAttemptParams{
				TenantID: tid, PaymentID: payment.ID, StripeRefundID: new(event.ID),
				AmountCents: int32(event.AmountCents), Currency: event.Currency, Status: event.Status,
			})
			if createErr != nil {
				return createErr
			}
			if err := recordRefundFailedOnce(ctx, q, tid, payment.ID, payment.Status, "", created.Status); err != nil {
				return err
			}
			applied, err = s.reconcileRefundCoverageTx(ctx, q, tid, payment.ID, payment.AmountCents, nullableActor(created.RequestedBy), nullableActor(created.RequestedByIdentityID))
			return err
		}
		if attemptID == uuid.Nil {
			return nil // known conflict/stale event; do not create a dashboard attempt
		}
		prior, err := q.GetPaymentRefundByID(ctx, attemptID)
		if err != nil {
			return err
		}
		updated, err := q.SetPaymentRefundResult(ctx, gen.SetPaymentRefundResultParams{
			ID: attemptID, StripeRefundID: new(event.ID), Status: event.Status,
			AmountCents: int32(event.AmountCents), Currency: event.Currency,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // immutable provider id did not match this attempt
		}
		if err != nil {
			return err
		}
		if err := recordRefundFailedOnce(ctx, q, tid, payment.ID, payment.Status, prior.Status, updated.Status); err != nil {
			return err
		}
		applied, err = s.reconcileRefundCoverageTx(ctx, q, tid, payment.ID, payment.AmountCents, nullableActor(updated.RequestedBy), nullableActor(updated.RequestedByIdentityID))
		return err
	})
	if err != nil {
		return err
	}
	s.notifyRefunded(ctx, tid, paymentID, applied)
	return nil
}

// refundEnded is true for a refund status that means no money went back.
func refundEnded(status string) bool { return status == "failed" || status == "canceled" }

// recordRefundFailedOnce writes refund.failed when this event moved a refund to failed or
// canceled (once per refund id: the status is terminal, so a re-delivered event finds it
// already ended). A refunded payment is skipped: restoreRefundTx writes the row when it
// restores the payment, as failRefundAttempt does.
func recordRefundFailedOnce(ctx context.Context, q *gen.Queries, tid, paymentID uuid.UUID, paymentStatus, from, to string) error {
	if paymentStatus == "refunded" || refundEnded(from) || !refundEnded(to) {
		return nil
	}
	return recordRefundFailed(ctx, q, tid, paymentID)
}

// HandleChargeRefunded accepts identified refund data extracted from a charge snapshot.
// The empty-id compatibility path cannot invent coverage or resurrect a failed attempt.
func (s *Service) HandleChargeRefunded(ctx context.Context, tid uuid.UUID, paymentIntentID, refundID string, amountCents int, currency string) error {
	if refundID != "" {
		return s.HandleRefundEvent(ctx, tid, RefundEvent{
			ID: refundID, PaymentIntentID: paymentIntentID, Status: "succeeded",
			AmountCents: amountCents, Currency: currency,
		})
	}
	// Never invent successful coverage from an ID-less charge snapshot: charge.refunded
	// can arrive before refund.created, and a synthetic full row would hide a later
	// component failure. The subscribed refund events are the durable authority.
	return nil
}

func findRefundAttemptForEvent(ctx context.Context, q *gen.Queries, paymentID uuid.UUID, event RefundEvent) (uuid.UUID, bool, error) {
	byStripe, err := q.GetPaymentRefundByStripeID(ctx, new(event.ID))
	if err == nil {
		if byStripe.PaymentID != paymentID {
			return uuid.Nil, true, nil
		}
		return byStripe.ID, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, false, err
	}
	if event.AttemptID != uuid.Nil {
		byID, lookupErr := q.GetPaymentRefundByID(ctx, event.AttemptID)
		if errors.Is(lookupErr, pgx.ErrNoRows) {
			return uuid.Nil, false, nil
		}
		if lookupErr != nil {
			return uuid.Nil, false, lookupErr
		}
		if byID.PaymentID != paymentID || byID.AmountCents != int32(event.AmountCents) || byID.Currency != event.Currency ||
			(byID.StripeRefundID != nil && *byID.StripeRefundID != event.ID) {
			return uuid.Nil, false, nil
		}
		return byID.ID, true, nil
	}
	return uuid.Nil, false, nil
}

func (s *Service) recordRefundResult(ctx context.Context, tid uuid.UUID, prepared preparedRefund, result Refund) (string, error) {
	if result.ID == "" || !validRefundStatus(result.Status) || result.AmountCents != prepared.amountCents || result.Currency != "usd" {
		return "", fmt.Errorf("invalid refund response: id=%q status=%q amount=%d currency=%q", result.ID, result.Status, result.AmountCents, result.Currency)
	}
	var storedStatus string
	var applied bool
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		payment, err := q.GetPaymentForRefund(ctx, prepared.paymentID)
		if err != nil {
			return err
		}
		if payment.StripePaymentIntentID == nil || *payment.StripePaymentIntentID != prepared.intent {
			return ErrNotRefundable
		}
		attempt, err := q.GetPaymentRefundByID(ctx, prepared.attemptID)
		if err != nil {
			return err
		}
		if attempt.PaymentID != payment.ID {
			return ErrNotRefundable
		}
		updated, err := q.SetPaymentRefundResult(ctx, gen.SetPaymentRefundResultParams{
			ID: attempt.ID, StripeRefundID: new(result.ID), Status: result.Status,
			AmountCents: int32(result.AmountCents), Currency: result.Currency,
		})
		if err != nil {
			return err
		}
		storedStatus = updated.Status
		applied, err = s.reconcileRefundCoverageTx(ctx, q, tid, payment.ID, payment.AmountCents, nullableActor(updated.RequestedBy), nullableActor(updated.RequestedByIdentityID))
		return err
	})
	if err == nil {
		s.notifyRefunded(ctx, tid, prepared.paymentID, applied)
	}
	return storedStatus, err
}

func validRefundStatus(status string) bool {
	switch status {
	case "pending", "requires_action", "succeeded", "failed", "canceled":
		return true
	default:
		return false
	}
}

func nullableActor(raw pgtype.UUID) *uuid.UUID {
	if !raw.Valid {
		return nil
	}
	id := uuid.UUID(raw.Bytes)
	return &id
}

func (s *Service) reconcileRefundCoverageTx(ctx context.Context, q *gen.Queries, tid, paymentID uuid.UUID, paymentAmount int32, actor, actorIdentity *uuid.UUID) (bool, error) {
	total, err := q.SucceededPaymentRefundTotal(ctx, paymentID)
	if err != nil {
		return false, err
	}
	if total >= int64(paymentAmount) {
		return s.applyRefundTx(ctx, q, tid, paymentID, actor, actorIdentity)
	}
	return false, s.restoreRefundTx(ctx, q, tid, paymentID)
}

func (s *Service) failRefundAttempt(ctx context.Context, tid uuid.UUID, prepared preparedRefund) error {
	var applied bool
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		payment, err := q.GetPaymentForRefund(ctx, prepared.paymentID)
		if err != nil {
			return err
		}
		attempt, err := q.GetPaymentRefundByID(ctx, prepared.attemptID)
		if err != nil {
			return err
		}
		if attempt.PaymentID != payment.ID {
			return ErrNotRefundable
		}
		updated, err := q.SetPaymentRefundStatus(ctx, gen.SetPaymentRefundStatusParams{ID: attempt.ID, Status: "failed"})
		if err != nil {
			return err
		}
		if payment.Status != "refunded" { // a refunded payment writes refund.failed when it is restored
			if err := recordRefundFailed(ctx, q, tid, payment.ID); err != nil {
				return err
			}
		}
		applied, err = s.reconcileRefundCoverageTx(ctx, q, tid, payment.ID, payment.AmountCents, nullableActor(updated.RequestedBy), nullableActor(updated.RequestedByIdentityID))
		return err
	})
	if err != nil {
		return err
	}
	s.notifyRefunded(ctx, tid, prepared.paymentID, applied)
	return nil
}

func (s *Service) applyRefund(ctx context.Context, tid, paymentID uuid.UUID, adminID, adminIdentityID *uuid.UUID) error {
	var applied bool
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var e error
		applied, e = s.applyRefundTx(ctx, q, tid, paymentID, adminID, adminIdentityID)
		return e
	})
	if err != nil {
		return err
	}
	s.notifyRefunded(ctx, tid, paymentID, applied)
	return nil
}

// applyRefundTx flips the payment and its lines to refunded. It returns true only when
// this call changed the row. MarkPaymentRefunded updates only a succeeded payment, so a
// re-delivered event updates 0 rows and returns false. That is what stops a second
// refund email.
func (s *Service) applyRefundTx(ctx context.Context, q *gen.Queries, tid, paymentID uuid.UUID, adminID, adminIdentityID *uuid.UUID) (bool, error) {
	n, err := q.MarkPaymentRefunded(ctx, gen.MarkPaymentRefundedParams{
		ID: paymentID, RefundedBy: pgUUIDp(adminID), RefundedByIdentityID: pgUUIDp(adminIdentityID),
	})
	if err != nil {
		return false, err
	}
	if n == 0 {
		return false, nil
	}
	invoiceIDs, err := q.MarkPaymentChargesRefunded(ctx, pgUUIDv(paymentID))
	if err != nil {
		return false, err
	}
	// A refund that leaves the permit active puts its fee back on the invoice as owed. The
	// rule lives here, at the flip, so a refund from the Stripe dashboard follows it too.
	// "Refund and cancel" revokes the permit first, so its lines stay refunded.
	reraised, err := q.ReraiseRefundedPermitFees(ctx, pgUUIDv(paymentID))
	if err != nil {
		return false, err
	}
	if err := recordRefundIssued(ctx, q, tid, paymentID, adminID, adminIdentityID); err != nil {
		return false, err
	}
	return true, syncRefundInvoices(ctx, q, append(invoiceIDs, reraised...))
}

func (s *Service) restoreRefundTx(ctx context.Context, q *gen.Queries, tid, paymentID uuid.UUID) error {
	n, err := q.RestorePaymentAfterFailedRefund(ctx, paymentID)
	if err != nil || n == 0 {
		return err
	}
	invoiceIDs, err := q.RestorePaymentChargesAfterFailedRefund(ctx, pgUUIDv(paymentID))
	if err != nil {
		return err
	}
	// The payment is paid again, so the fee the refund re-raised is no longer owed.
	voided, err := q.VoidReraisedChargesForPayment(ctx, pgUUIDv(paymentID))
	if err != nil {
		return err
	}
	if err := recordRefundFailed(ctx, q, tid, paymentID); err != nil {
		return err
	}
	return syncRefundInvoices(ctx, q, append(invoiceIDs, voided...))
}

// PermitsForRefund returns the permits a payment paid for, for "refund and cancel". It
// refuses a payment that cannot be refunded, BEFORE the caller revokes anything, so a
// refused refund never leaves a cancelled permit behind.
func (s *Service) PermitsForRefund(ctx context.Context, tid, paymentID uuid.UUID) ([]uuid.UUID, error) {
	var out []uuid.UUID
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		p, err := q.GetPaymentForRefund(ctx, paymentID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPaymentNotFound
		}
		if err != nil {
			return err
		}
		if p.Status == "processing" {
			return ErrPaymentClearing
		}
		if p.Status != "succeeded" {
			return ErrNotRefundable
		}
		if p.Channel == "online" && s.provider == nil {
			return ErrNotConfigured
		}
		out, err = q.ListPermitsCoveredByPayment(ctx, pgUUIDv(paymentID))
		return err
	})
	return out, err
}

func syncRefundInvoices(ctx context.Context, q *gen.Queries, invoiceIDs []pgtype.UUID) error {
	seen := map[uuid.UUID]bool{}
	for _, raw := range invoiceIDs {
		if !raw.Valid {
			continue
		}
		id := uuid.UUID(raw.Bytes)
		if seen[id] {
			continue
		}
		seen[id] = true
		if err := billing.SyncInvoiceStatusTx(ctx, q, id); err != nil {
			return err
		}
	}
	return nil
}

// RefundablePayment is a succeeded payment that paid for a permit.
type RefundablePayment struct {
	ID          uuid.UUID
	AmountCents int
	Method      string
	Channel     string // "online" (through Stripe) or "offline"
}

// PaymentsForPermitRefund returns the payments that paid for a permit, for "revoke and
// refund". It refuses BEFORE the caller revokes anything: a bank payment still clearing
// cannot be refunded yet (ErrPaymentClearing), an online payment needs a
// configured provider, and an online payment with a partial dashboard refund cannot be
// refunded whole.
func (s *Service) PaymentsForPermitRefund(ctx context.Context, tid, permitID uuid.UUID) ([]RefundablePayment, error) {
	var out []RefundablePayment
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, err := q.ListRefundablePaymentsForPermit(ctx, pgUUIDv(permitID))
		if err != nil {
			return err
		}
		for _, r := range rows {
			if r.Status == "processing" {
				return ErrPaymentClearing
			}
			if busy, err := q.PaymentHasPendingCheckout(ctx, pgUUIDv(r.ID)); err != nil {
				return err
			} else if busy {
				return billing.ErrCheckoutPending
			}
			if other, err := q.PaymentCoversOtherPermit(ctx, gen.PaymentCoversOtherPermitParams{PaymentID: pgUUIDv(r.ID), PermitID: permitID}); err != nil {
				return err
			} else if other {
				return ErrPaymentSpansPermits
			}
			if r.Channel == "online" {
				if s.provider == nil {
					return ErrNotConfigured
				}
				refunded, err := q.SucceededPaymentRefundTotal(ctx, r.ID)
				if err != nil {
					return err
				}
				if refunded > 0 && refunded < int64(r.AmountCents) {
					return ErrNotRefundable
				}
			}
			out = append(out, RefundablePayment{ID: r.ID, AmountCents: int(r.AmountCents), Method: r.Method, Channel: r.Channel})
		}
		return nil
	})
	return out, err
}
