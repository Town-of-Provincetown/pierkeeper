package billing

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// MinPartialPaymentCents is the smallest part-payment accepted. It stops a payment so small
// that the card processing fee would be most of it.
const MinPartialPaymentCents = 100

var (
	// ErrPaymentTooLarge: the amount is more than the invoice owes (→ 400).
	ErrPaymentTooLarge = errors.New("payment is more than the invoice owes")
	// ErrPaymentTooSmall: a part-payment below MinPartialPaymentCents (→ 400).
	ErrPaymentTooSmall = errors.New("payment is below the minimum")
	// ErrRemainderTooSmall: a part-payment that would leave less than the minimum owed (→ 400).
	ErrRemainderTooSmall = errors.New("part-payment leaves a remainder below the minimum")
)

// OwedLine is one owed invoice line, as the allocation planner sees it.
type OwedLine struct {
	ID          uuid.UUID
	AmountCents int
}

// AllocationStep says what one payment does to one owed line. PaidCents equal to the line's
// amount pays the line in full. Less than that splits it: the paid part becomes its own line
// on the payment, and the owed line keeps the rest.
type AllocationStep struct {
	LineID    uuid.UUID
	PaidCents int
	Split     bool
}

// PlanAllocation spreads a payment over the owed lines, oldest first. It is pure, so the
// rule is checkable. Every line stays wholly paid or wholly owed afterwards, which the refund
// and re-owe logic rely on; a line the payment only partly covers is split, never marked paid.
// It refuses an amount above the owed total, and a part-payment below the minimum.
func PlanAllocation(lines []OwedLine, amountCents int) ([]AllocationStep, error) {
	total := 0
	for _, l := range lines {
		total += l.AmountCents
	}
	if amountCents <= 0 || total == 0 {
		return nil, ErrNoOwedLines
	}
	if amountCents > total {
		return nil, ErrPaymentTooLarge
	}
	if amountCents < total && amountCents < MinPartialPaymentCents {
		return nil, ErrPaymentTooSmall
	}
	// Nor may it leave a remainder too small to pay: a card cannot be charged a few cents.
	if rest := total - amountCents; rest > 0 && rest < MinPartialPaymentCents {
		return nil, ErrRemainderTooSmall
	}
	steps := []AllocationStep{}
	remaining := amountCents
	for _, l := range lines {
		if remaining == 0 {
			break
		}
		if l.AmountCents <= 0 {
			continue
		}
		if remaining >= l.AmountCents {
			steps = append(steps, AllocationStep{LineID: l.ID, PaidCents: l.AmountCents})
			remaining -= l.AmountCents
			continue
		}
		steps = append(steps, AllocationStep{LineID: l.ID, PaidCents: remaining, Split: true})
		remaining = 0
	}
	return steps, nil
}

// AllocatePaymentTx applies a payment of amountCents to an invoice's owed lines inside the
// caller's transaction (offline record-payment and card settlement both use it). The card
// processing fee is never allocated here: it belongs to the payment that raised it.
func AllocatePaymentTx(ctx context.Context, q *gen.Queries, invoiceID, paymentID uuid.UUID, amountCents int, method, reference string, recordedBy *uuid.UUID) error {
	return AllocatePaymentWithIdentityTx(ctx, q, invoiceID, paymentID, amountCents, method, reference, recordedBy, nil)
}

// AllocatePaymentWithIdentityTx is AllocatePaymentTx with an optional global identity id for
// staff-recorded payments (including a Superuser without a town user row).
func AllocatePaymentWithIdentityTx(ctx context.Context, q *gen.Queries, invoiceID, paymentID uuid.UUID, amountCents int, method, reference string, recordedBy, recordedByIdentity *uuid.UUID) error {
	rows, err := q.ListOwedLinesForAllocation(ctx, pgUUID(&invoiceID))
	if err != nil {
		return err
	}
	lines := make([]OwedLine, 0, len(rows))
	for _, r := range rows {
		lines = append(lines, OwedLine{ID: r.ID, AmountCents: int(r.AmountCents)})
	}
	steps, err := PlanAllocation(lines, amountCents)
	if err != nil {
		return err
	}
	for _, st := range steps {
		if !st.Split {
			n, err := q.MarkChargePaidByPayment(ctx, gen.MarkChargePaidByPaymentParams{
				ID: st.LineID, Method: method, Reference: reference,
				RecordedBy: pgUUID(recordedBy), RecordedByIdentityID: pgUUID(recordedByIdentity), PaymentID: pgUUID(&paymentID),
			})
			if err != nil {
				return err
			}
			if n != 1 {
				return ErrNoOwedLines // the line changed under the lock: refuse, roll back
			}
			continue
		}
		if err := q.InsertPaidPortion(ctx, gen.InsertPaidPortionParams{
			ID: st.LineID, PaidCents: int32(st.PaidCents), Method: method, Reference: reference,
			RecordedBy: pgUUID(recordedBy), RecordedByIdentityID: pgUUID(recordedByIdentity), PaymentID: pgUUID(&paymentID),
		}); err != nil {
			return err
		}
		n, err := q.ShrinkOwedCharge(ctx, gen.ShrinkOwedChargeParams{ID: st.LineID, PaidCents: int32(st.PaidCents)})
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrNoOwedLines
		}
	}
	return nil
}

// int32Ptr is a set value for a nullable int column.
func int32Ptr(v int) *int32 { x := int32(v); return &x }
