package finance

import (
	"context"
	"errors"
	"fmt"
	"log"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

var (
	// ErrPaymentsUnavailable: the municipality hasn't finished Stripe onboarding, so it
	// can't accept cards yet (→ 409). Distinct from ErrNotConfigured (no server keys).
	ErrPaymentsUnavailable = errors.New("online payments unavailable for this municipality")
	// ErrNothingOwed: the invoice has no owed lines to pay (→ 409).
	ErrNothingOwed = errors.New("nothing owed on this invoice")
	// ErrCheckoutUnresolved: a legacy or otherwise incomplete pending attempt must reach
	// a terminal Stripe event before another session can be opened (→ 409).
	ErrCheckoutUnresolved = errors.New("checkout is still pending reconciliation")
	// ErrCheckoutMismatch is an integrity failure between Stripe's event and the locked
	// local amount/invoice. It is intentionally a 5xx so Stripe retries after repair.
	ErrCheckoutMismatch = errors.New("checkout event does not match the pending payment")
	// ErrUnknownMethod: the payer asked for a payment method we do not offer (→ 400).
	ErrUnknownMethod = errors.New("unknown payment method")
	// ErrBankPaymentsUnavailable: the municipality's Stripe account cannot take bank (ACH)
	// payments yet (→ 409). Card payments may still work.
	ErrBankPaymentsUnavailable = errors.New("bank payments unavailable for this municipality")
	// ErrFeeNotBookable: the payer would cover a fee, but the municipality has no GL code to
	// book it to (→ 409). We refuse rather than create a fee line that no account receives.
	ErrFeeNotBookable = errors.New("the processing fee has no GL code")
	// ErrCheckoutRejected: Stripe definitively refused to open the session, and created
	// none (→ 409). The usual cause is a payment method that the municipality's own Stripe
	// settings do not allow. The attempt is already failed and its fee voided. The wrapped
	// error carries Stripe's reason for the server log.
	ErrCheckoutRejected = errors.New("stripe refused to open the checkout session")
)

// NormalizeMethod returns the payment method a request asks for. Empty means card, so
// every caller from before the method choice keeps working.
func NormalizeMethod(method string) (string, error) {
	switch method {
	case "", MethodCard:
		return MethodCard, nil
	case MethodBank:
		return MethodBank, nil
	}
	return "", ErrUnknownMethod
}

// methodAvailable applies the ONE availability rule for each method to the stored account.
func methodAvailable(account gen.GetStripeAccountForTenantRow, method string) error {
	if method == MethodBank {
		if !CanAcceptBankPaymentsWith(account.BankPaymentsStatus, account.BankMethodEnabled, account.Closed) {
			return ErrBankPaymentsUnavailable
		}
		return nil
	}
	if !CanAcceptPaymentsWith(account.CardPaymentsStatus, account.Closed) {
		return ErrPaymentsUnavailable
	}
	return nil
}

// planAmount decides what one payment pays from the owed lines: the whole balance when
// amountCents is 0 (or equals the balance), else a part-payment checked with the same rule
// that settlement allocates by. applied is 0 for the whole balance.
func planAmount(lines []billing.OwedLine, amountCents int) (subtotal, applied int, err error) {
	for _, l := range lines {
		subtotal += l.AmountCents
	}
	if subtotal <= 0 {
		return 0, 0, ErrNothingOwed
	}
	if amountCents > 0 && amountCents != subtotal {
		if _, err := billing.PlanAllocation(lines, amountCents); err != nil {
			return 0, 0, err
		}
		return amountCents, amountCents, nil
	}
	return subtotal, 0, nil
}

// owedAllocationLines are the invoice's owed lines without any processing-fee line: what a
// payment pays. A fee line belongs to the attempt that raised it.
func owedAllocationLines(ctx context.Context, q *gen.Queries, invoiceID uuid.UUID) ([]billing.OwedLine, error) {
	rows, err := q.ListOwedLinesForAllocation(ctx, pgUUIDv(invoiceID))
	if err != nil {
		return nil, err
	}
	out := make([]billing.OwedLine, 0, len(rows))
	for _, r := range rows {
		out = append(out, billing.OwedLine{ID: r.ID, AmountCents: int(r.AmountCents)})
	}
	return out, nil
}

// checkoutFee prices the fee the payer covers for this method and subtotal, and resolves
// the GL code it is booked to. A fee with no GL code is refused, never created unbooked.
func checkoutFee(ctx context.Context, q *gen.Queries, tid uuid.UUID, method string, subtotal int) (int, string, error) {
	settings, err := loadSettingsTx(ctx, q, tid)
	if err != nil {
		return 0, "", err
	}
	fee := PayerFeeCents(method, subtotal, settings.Policy())
	if fee <= 0 {
		return 0, "", nil
	}
	if settings.GLCodeID == nil {
		return 0, "", ErrFeeNotBookable
	}
	gl, err := q.GetGLCode(ctx, *settings.GLCodeID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, "", ErrFeeNotBookable
	}
	if err != nil {
		return 0, "", err
	}
	return fee, gl.Code, nil
}

// Settlement times the payer sees before they choose a method.
const (
	SettlesImmediately = "immediately"
	SettlesBank        = "in up to 4 business days"
)

// PaymentOption is one way to pay an invoice online, priced for this town and amount.
type PaymentOption struct {
	Method            string
	Available         bool
	UnavailableReason string
	FeeCents          int
	TotalCents        int
	Settles           string
}

// PaymentOptions lists card and bank for the holder's invoice, each with the fee the payer
// covers and whether the municipality can take the method now. It is read-only: it creates
// no attempt and no fee line, and it makes no Stripe call (availability is the stored
// account row). It takes no row locks. The fee comes from the same PayerFeeCents rule the
// checkout charges, so the page never states a fee the checkout would not charge. A method
// whose fee has no GL code to book to is unavailable, as the checkout would refuse it.
// Holder-scoped: a non-holder gets the invoice's 404.
func (s *Service) PaymentOptions(ctx context.Context, tid, invoiceID, holderID uuid.UUID, amountCents int) ([]PaymentOption, error) {
	account, accountErr := s.stripeAccount(ctx, tid)
	if accountErr != nil && !errors.Is(accountErr, ErrPaymentsUnavailable) {
		return nil, accountErr
	}
	online := s.provider != nil && accountErr == nil
	var out []PaymentOption
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		inv, e := q.GetInvoiceForPaymentOptions(ctx, invoiceID) // no lock: this read changes nothing
		if errors.Is(e, pgx.ErrNoRows) {
			return billing.ErrInvoiceNotFound
		}
		if e != nil {
			return e
		}
		if inv.HolderUserID != holderID {
			return billing.ErrInvoiceNotFound
		}
		if inv.Status != "open" {
			return ErrNothingOwed
		}
		rows, e := q.ListOwedLinesForAllocationRead(ctx, pgUUIDv(invoiceID))
		if e != nil {
			return e
		}
		lines := make([]billing.OwedLine, 0, len(rows))
		for _, r := range rows {
			lines = append(lines, billing.OwedLine{ID: r.ID, AmountCents: int(r.AmountCents)})
		}
		subtotal, _, e := planAmount(lines, amountCents)
		if e != nil {
			return e
		}
		settings, e := loadSettingsTx(ctx, q, tid)
		if e != nil {
			return e
		}
		// The same rule checkoutFee enforces: a fee needs a GL code that exists.
		feeBookable := settings.GLCodeID != nil
		if feeBookable {
			if _, ge := q.GetGLCode(ctx, *settings.GLCodeID); errors.Is(ge, pgx.ErrNoRows) {
				feeBookable = false
			} else if ge != nil {
				return ge
			}
		}
		for _, method := range []string{MethodCard, MethodBank} {
			opt := PaymentOption{Method: method, Available: true, Settles: SettlesImmediately}
			if method == MethodBank {
				opt.Settles = SettlesBank
			}
			opt.FeeCents = PayerFeeCents(method, subtotal, settings.Policy())
			opt.TotalCents = subtotal + opt.FeeCents
			switch {
			case !online:
				opt.Available, opt.UnavailableReason = false, "This harbor does not take online payments yet."
			case methodAvailable(account, method) != nil && method == MethodBank:
				opt.Available, opt.UnavailableReason = false, "This harbor cannot take bank payments yet."
			case methodAvailable(account, method) != nil:
				opt.Available, opt.UnavailableReason = false, "This harbor cannot take card payments yet."
			case opt.FeeCents > 0 && !feeBookable:
				opt.Available, opt.UnavailableReason = false, "This harbor has not finished setting up its processing fee."
			}
			out = append(out, opt)
		}
		return nil
	})
	return out, err
}

// CheckoutStart initializes the in-app payment form. Secrets are never persisted.
type CheckoutStart struct {
	ClientSecret string `json:"clientSecret"`
	AccountID    string `json:"accountId"`
	SessionID    string `json:"sessionId"`
}

// CheckoutStatus is the return page's poll payload (deliberately no PII).
type CheckoutStatus struct {
	Status      string     `json:"status"` // pending | succeeded | failed | refunded
	AmountCents int        `json:"amountCents"`
	InvoiceID   *uuid.UUID `json:"invoiceId"`
}

func (s *Service) stripeAccount(ctx context.Context, tid uuid.UUID) (gen.GetStripeAccountForTenantRow, error) {
	row, err := s.store.Queries().GetStripeAccountForTenant(ctx, tid)
	if errors.Is(err, pgx.ErrNoRows) {
		return gen.GetStripeAccountForTenantRow{}, ErrPaymentsUnavailable
	}
	if err != nil {
		return gen.GetStripeAccountForTenantRow{}, err
	}
	return row, nil
}

// accountID resolves the tenant's Stripe account without requiring charges to remain
// enabled. Cancellation and refunds must still work if onboarding is later restricted.
func (s *Service) accountID(ctx context.Context, tid uuid.UUID) (string, error) {
	row, err := s.stripeAccount(ctx, tid)
	return row.StripeAccountID, err
}

// StartInvoiceCheckout opens an in-app Stripe Elements session for one open invoice, ON
// the municipality's connected account (a direct charge: the town is merchant of record
// and the money settles to its bank). Holder-scoped — a non-holder gets the invoice's
// 404, never a hint that it exists.
//
// method is card (the default when empty) or us_bank_account. The session offers that
// method only (allowedMethodsFor), and the fee the payer covers is priced for it by
// PayerFeeCents. When that fee is above zero, a convenience_fee charge is raised on the
// same invoice so the invoice always states what is actually being charged. A different
// method or amount than the open attempt expires that attempt and starts again. Repeated
// starts are idempotent: the invoice row is locked and the existing live session is
// returned, so Stripe can never have two chargeable sessions for one invoice.
//
// The local attempt + frozen request are committed BEFORE calling Stripe. Its payment UUID
// is the provider idempotency key, so a lost response or failed attach commit is resumed on
// the next request and returns the same external Session rather than creating an orphan.
//
// amountCents 0 pays the whole balance. A smaller amount pays part of it: the session carries
// one "Part payment" line plus the fee priced on that amount, and the payment records the
// amount as applied_cents so settlement allocates exactly that (billing.AllocatePaymentTx).
func (s *Service) StartInvoiceCheckout(ctx context.Context, tid, invoiceID, holderID uuid.UUID, email, origin, method string, amountCents int) (CheckoutStart, error) {
	method, err := NormalizeMethod(method)
	if err != nil {
		return CheckoutStart{}, err
	}
	if s.provider == nil {
		return CheckoutStart{}, ErrNotConfigured
	}
	account, err := s.stripeAccount(ctx, tid)
	if err != nil {
		return CheckoutStart{}, err
	}

	var out CheckoutStart
	var attemptID uuid.UUID
	var request *CheckoutRequest
	restart := false
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		inv, e := q.GetInvoiceForCheckout(ctx, invoiceID)
		if errors.Is(e, pgx.ErrNoRows) {
			return billing.ErrInvoiceNotFound
		}
		if e != nil {
			return e
		}
		if inv.HolderUserID != holderID {
			return billing.ErrInvoiceNotFound // not yours: indistinguishable from unknown
		}

		// Idempotent browser retries/double-clicks return the one already-live session,
		// or resume an attempt whose Stripe response/DB attachment was interrupted.
		pending, e := q.GetPendingCheckoutForInvoice(ctx, gen.GetPendingCheckoutForInvoiceParams{
			CheckoutInvoiceID: pgUUIDv(invoiceID), HolderUserID: holderID,
		})
		if e == nil {
			hasSession := pending.StripeCheckoutSessionID != nil && *pending.StripeCheckoutSessionID != ""
			// A different amount or method than the open attempt: expire it and start the new
			// request, rather than hand back a session the payer did not ask for.
			changed, ce := requestedAmountChanged(ctx, q, pending.ID, pending.AppliedCents, invoiceID, amountCents)
			if ce != nil {
				return ce
			}
			if changed || pending.Method != method {
				if !hasSession {
					return ErrCheckoutUnresolved // an unattached attempt cannot be expired yet
				}
				// Check the NEW request before expiring anything: a request that would be
				// refused must not cost the payer the session they already had open.
				if e := methodAvailable(account, method); e != nil {
					return e
				}
				lines, le := owedAllocationLines(ctx, q, invoiceID)
				if le != nil {
					return le
				}
				subtotal, _, pe := planAmount(lines, amountCents)
				if pe != nil {
					return pe
				}
				if _, _, fe := checkoutFee(ctx, q, tid, method, subtotal); fe != nil {
					return fe
				}
				restart = true
				return nil
			}
			if hasSession {
				out = CheckoutStart{SessionID: *pending.StripeCheckoutSessionID, AccountID: account.StripeAccountID}
				return nil
			}
			if pending.CheckoutSuccessUrl == nil || *pending.CheckoutSuccessUrl == "" ||
				pending.CheckoutCancelUrl == nil || *pending.CheckoutCancelUrl == "" ||
				pending.CheckoutAccountID == nil || *pending.CheckoutAccountID == "" {
				return ErrCheckoutUnresolved
			}
			owed, owedErr := q.ListOwedChargesForInvoice(ctx, pgUUIDv(invoiceID))
			if owedErr != nil {
				return owedErr
			}
			lines, total := checkoutLines(owed)
			if pending.AppliedCents != nil {
				// A part-payment: rebuild the SAME request (same lines, same key) it froze.
				fee, feeErr := q.OwedFeeForPayment(ctx, pgUUIDv(pending.ID))
				if feeErr != nil {
					return feeErr
				}
				applied := int(*pending.AppliedCents)
				if applied+int(fee) != int(pending.AmountCents) || total-int(fee) < applied {
					return ErrCheckoutMismatch
				}
				lines = partialCheckoutLines(applied, int(fee), pending.Method)
			} else if len(lines) == 0 || total != int(pending.AmountCents) {
				return ErrCheckoutMismatch
			}
			attemptID = pending.ID
			tenant, te := q.GetTenantByID(ctx, tid)
			if te != nil {
				return te
			}
			appFee := PlatformFeeCents(int(pending.AmountCents), int(tenant.TransactionFeeCents))
			prepared := checkoutRequest(
				*pending.CheckoutAccountID, attemptID, invoiceID, pending.Method, lines, appFee,
				*pending.CheckoutSuccessUrl, *pending.CheckoutCancelUrl, pending.CheckoutEmail,
			)
			request = &prepared
			return nil
		}
		if !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		// A pre-0064 pending session may have no durable invoice link. Do not guess and
		// accidentally create a second live session; its terminal webhook will reconcile it.
		legacy, e := q.HasLegacyPendingCheckoutForHolder(ctx, holderID)
		if e != nil {
			return e
		}
		if legacy {
			return ErrCheckoutUnresolved
		}
		if inv.Status != "open" {
			return ErrNothingOwed
		}
		if e := methodAvailable(account, method); e != nil {
			return e
		}

		// Restart safety, BEFORE pricing.
		if e := q.VoidOwedFeeChargesForInvoice(ctx, pgUUIDv(invoiceID)); e != nil {
			return e
		}
		owed, e := q.ListOwedChargesForInvoice(ctx, pgUUIDv(invoiceID))
		if e != nil {
			return e
		}
		if len(owed) == 0 {
			return ErrNothingOwed
		}
		// A part-payment is checked the same way settlement will allocate it.
		plan := make([]billing.OwedLine, 0, len(owed))
		for _, l := range owed {
			plan = append(plan, billing.OwedLine{ID: l.ID, AmountCents: int(l.AmountCents)})
		}
		subtotal, applied, e := planAmount(plan, amountCents)
		if e != nil {
			return e
		}
		// The fee the payer covers for THIS method, priced on what this payment pays.
		fee, feeCode, e := checkoutFee(ctx, q, tid, method, subtotal)
		if e != nil {
			return e
		}
		var lines []CheckoutLine
		if applied > 0 {
			lines = partialCheckoutLines(applied, fee, method)
		} else {
			lines, _ = checkoutLines(owed)
			if fee > 0 {
				lines = append(lines, CheckoutLine{Description: feeDescription(method), AmountCents: fee})
			}
		}

		successURL := origin + "/checkout/return?session={CHECKOUT_SESSION_ID}"
		cancelURL := origin + "/checkout/return?cancel=1&invoice=" + invoiceID.String()
		payID, e := q.CreatePendingOnlinePayment(ctx, gen.CreatePendingOnlinePaymentParams{
			TenantID: tid, HolderUserID: holderID, AmountCents: int32(subtotal + fee), Method: method,
			CheckoutInvoiceID: pgUUIDv(invoiceID), CheckoutSuccessUrl: new(successURL),
			CheckoutCancelUrl: new(cancelURL), CheckoutEmail: email,
			CheckoutAccountID: new(account.StripeAccountID),
		})
		if e != nil {
			return e
		}
		if applied > 0 {
			if e := q.SetPaymentAppliedCents(ctx, gen.SetPaymentAppliedCentsParams{ID: payID, AppliedCents: int32Ptr(applied)}); e != nil {
				return e
			}
		}
		// The fee charge is created AFTER the payment so it carries payment_id — the key
		// that makes abandonment teardown precise.
		if fee > 0 {
			if _, e := q.CreateFeeCharge(ctx, gen.CreateFeeChargeParams{
				TenantID: tid, HolderUserID: holderID, InvoiceID: pgUUIDv(invoiceID),
				PaymentID: pgUUIDv(payID), Description: feeDescription(method),
				AmountCents: int32(fee), GlCode: feeCode,
			}); e != nil {
				return e
			}
		}
		if e := recordPaymentStarted(ctx, q, tid, payID); e != nil {
			return e
		}
		attemptID = payID
		tenant, te := q.GetTenantByID(ctx, tid)
		if te != nil {
			return te
		}
		appFee := PlatformFeeCents(subtotal+fee, int(tenant.TransactionFeeCents))
		prepared := checkoutRequest(account.StripeAccountID, payID, invoiceID, method, lines, appFee, successURL, cancelURL, email)
		request = &prepared
		return nil
	})
	if err != nil {
		return out, err
	}
	if restart {
		// Expire the old session at Stripe and fail its attempt (voiding its fee), then start
		// again once. After the cancel there is no open attempt, so this cannot loop.
		if err := s.CancelCheckout(ctx, tid, holderID, invoiceID); err != nil {
			return CheckoutStart{}, err
		}
		return s.StartInvoiceCheckout(ctx, tid, invoiceID, holderID, email, origin, method, amountCents)
	}
	if out.SessionID != "" {
		session, err := s.provider.RetrieveCheckoutSession(ctx, out.AccountID, out.SessionID)
		if err != nil {
			return CheckoutStart{}, err
		}
		if session.ID != out.SessionID || session.ClientSecret == "" {
			return CheckoutStart{}, ErrCheckoutMismatch
		}
		out.ClientSecret = session.ClientSecret
		return out, nil
	}
	if request == nil || attemptID == uuid.Nil {
		return CheckoutStart{}, ErrCheckoutMismatch
	}

	sess, err := s.provider.CreateCheckoutSession(ctx, *request)
	if err != nil {
		if !checkoutSessionMayExist(err) {
			if cleanupErr := s.failUnattachedCheckout(ctx, tid, attemptID, invoiceID); cleanupErr != nil {
				return CheckoutStart{}, errors.Join(err, cleanupErr)
			}
			return CheckoutStart{}, fmt.Errorf("%w: %w", ErrCheckoutRejected, err)
		}
		return CheckoutStart{}, err
	}
	if sess.ID == "" || sess.ClientSecret == "" {
		return CheckoutStart{}, ErrCheckoutMismatch
	}

	// Attach is its own short transaction. If it fails after Stripe succeeded, the durable
	// pending attempt remains and a retry uses the same idempotency key/session.
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if _, e := q.AttachCheckoutSession(ctx, gen.AttachCheckoutSessionParams{
			ID: attemptID, StripeCheckoutSessionID: new(sess.ID),
		}); e != nil {
			return e
		}
		pending, e := q.GetPendingCheckoutForInvoice(ctx, gen.GetPendingCheckoutForInvoiceParams{
			CheckoutInvoiceID: pgUUIDv(invoiceID), HolderUserID: holderID,
		})
		if e != nil {
			return e
		}
		if pending.ID != attemptID || pending.StripeCheckoutSessionID == nil ||
			*pending.StripeCheckoutSessionID != sess.ID {
			return ErrCheckoutMismatch
		}
		out = CheckoutStart{SessionID: *pending.StripeCheckoutSessionID, AccountID: account.StripeAccountID}
		return nil
	})
	out.ClientSecret = sess.ClientSecret
	return out, err
}

// requestedAmountChanged reports whether a start request asks for a different amount than the
// open attempt. 0, or exactly the whole owed balance, means "the whole balance".
func requestedAmountChanged(ctx context.Context, q *gen.Queries, attemptID uuid.UUID, applied *int32, invoiceID uuid.UUID, requested int) (bool, error) {
	owed, err := q.ListOwedChargesForInvoice(ctx, pgUUIDv(invoiceID))
	if err != nil {
		return false, err
	}
	fee, err := q.OwedFeeForPayment(ctx, pgUUIDv(attemptID))
	if err != nil {
		return false, err
	}
	balance := -int(fee)
	for _, l := range owed {
		balance += int(l.AmountCents)
	}
	wantWhole := requested == 0 || requested == balance
	if applied == nil {
		return !wantWhole, nil
	}
	return wantWhole || int(*applied) != requested, nil
}

// partialCheckoutLines is the session for a part-payment: one line for the part paid, and
// the fee line when there is one. Deterministic, so a resumed attempt sends the same request
// (its method comes from the stored attempt, so the fee line reads the same).
func partialCheckoutLines(applied, fee int, method string) []CheckoutLine {
	lines := []CheckoutLine{{Description: partialDescription, AmountCents: applied}}
	if fee > 0 {
		lines = append(lines, CheckoutLine{Description: feeDescription(method), AmountCents: fee})
	}
	return lines
}

// partialDescription labels a part-payment on the Stripe page and the payment form.
const partialDescription = "Part payment toward your balance"

func int32Ptr(v int) *int32 { x := int32(v); return &x }

func checkoutLines(rows []gen.ListOwedChargesForInvoiceRow) ([]CheckoutLine, int) {
	lines := make([]CheckoutLine, 0, len(rows))
	total := 0
	for _, c := range rows {
		total += int(c.AmountCents)
		lines = append(lines, CheckoutLine{Description: c.Description, AmountCents: int(c.AmountCents)})
	}
	return lines, total
}

// allowedMethodsFor is the closed list of payment methods a session of the chosen method
// may offer (allowed_payment_method_types, API 2026-09-30.endive). It replaced an open
// denylist (excluded_payment_method_types), which let any method a municipality turned on
// in its own Stripe Dashboard appear in our sessions. A method must stay out for two
// reasons:
//
//  1. Settlement. The ledger handles card (paid at once) and bank (processing, then
//     cleared or returned). Another delayed method would leave the ledger wrong.
//  2. Cost. The fee line is priced for the chosen method before the session opens, so a
//     method that costs the municipality more or less would make that line a lie.
//
// Card: "card" and "link" (Link pays with a saved card and settles like one). Bank:
// "us_bank_account" only. Checked against staging's connected account on 2026-10-26: Stripe
// offered exactly these lists.
func allowedMethodsFor(method string) []string {
	if method == MethodBank {
		return []string{MethodBank}
	}
	return []string{MethodCard, "link"}
}

// bankVerificationFor is the bank-account verification a session of the chosen method asks
// for. A bank session asks for "instant" only (Financial Connections). Stripe's default
// falls back to microdeposits: that payer completes Checkout "unpaid" with nothing
// authorized, and settlement would count an unverified account as paid. A card session asks
// for nothing. It depends only on the stored method, so a resumed attempt sends the same
// request under the same idempotency key.
func bankVerificationFor(method string) string {
	if method == MethodBank {
		return "instant"
	}
	return ""
}

func checkoutRequest(accountID string, paymentID, invoiceID uuid.UUID, method string, lines []CheckoutLine, applicationFeeCents int, successURL, cancelURL, email string) CheckoutRequest {
	return CheckoutRequest{
		AccountID: accountID, Lines: lines, ApplicationFeeCents: applicationFeeCents,
		AllowedPaymentMethodTypes: allowedMethodsFor(method),
		BankVerificationMethod:    bankVerificationFor(method),
		IdempotencyKey:            "hm-checkout-session:" + paymentID.String(),
		SuccessURL:                successURL, CancelURL: cancelURL, Email: email,
		Metadata: map[string]string{"invoiceId": invoiceID.String(), "paymentId": paymentID.String()},
	}
}

func (s *Service) failUnattachedCheckout(ctx context.Context, tid, paymentID, invoiceID uuid.UUID) error {
	return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		n, err := q.MarkUnattachedCheckoutFailed(ctx, paymentID)
		if err != nil || n == 0 {
			return err
		}
		if err := q.VoidFeeChargeForPayment(ctx, pgUUIDv(paymentID)); err != nil {
			return err
		}
		return billing.SyncInvoiceStatusTx(ctx, q, invoiceID)
	})
}

// feeDescription is the payer-facing label for the processing fee of a method (also the
// charge's description, so it reads the same on the invoice and the Stripe page).
func feeDescription(method string) string {
	if method == MethodBank {
		return "Bank processing fee"
	}
	return "Card processing fee"
}

// CheckoutStatusFor is the return page's poll: holder-scoped, status only.
func (s *Service) CheckoutStatusFor(ctx context.Context, tid, holderID uuid.UUID, sessionID string) (CheckoutStatus, error) {
	var out CheckoutStatus
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		p, e := q.GetPaymentBySession(ctx, new(sessionID))
		if errors.Is(e, pgx.ErrNoRows) {
			return billing.ErrInvoiceNotFound
		}
		if e != nil {
			return e
		}
		if p.HolderUserID != holderID {
			return billing.ErrInvoiceNotFound
		}
		out = CheckoutStatus{Status: p.Status, AmountCents: int(p.AmountCents)}
		if p.CheckoutInvoiceID.Valid {
			id := uuid.UUID(p.CheckoutInvoiceID.Bytes)
			out.InvoiceID = &id
		}
		return nil
	})
	return out, err
}

// SettleCheckout records a completed session after proving Stripe's amount/currency and the
// current locked invoice balance still match the pending payment. Idempotent re-delivery
// sees a terminal payment and no-ops.
//
// paymentStatus is the session's payment_status. A bank (ACH) attempt completes "unpaid":
// the debit is authorized but the bank has not cleared it. The harbormaster's rule is that
// it counts as paid NOW, so the ledger is settled exactly as for a paid session and the
// payment goes to 'processing' (not succeeded). A card attempt that completes unpaid stays
// pending, as before. A later "paid" event on a processing payment means the bank cleared
// it: the payment becomes succeeded and the ledger does not change.
func (s *Service) SettleCheckout(ctx context.Context, tid uuid.UUID, eventAccountID, sessionID, paymentIntentID string, webhookPaymentID, webhookInvoiceID uuid.UUID, amountCents int, currency, paymentStatus string) error {
	var settled, cleared uuid.UUID
	var settledMethod string
	var refunded bool
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		p, e := checkoutPaymentForEvent(ctx, q, eventAccountID, sessionID, webhookPaymentID)
		if errors.Is(e, pgx.ErrNoRows) {
			return nil // unknown session: ack and ignore
		}
		if e != nil {
			return e
		}
		settledMethod = p.Method
		if p.Status == "processing" {
			if paymentStatus != "paid" {
				return nil // a re-delivered completion: the debit is still clearing
			}
			n, e := clearBankPaymentTx(ctx, q, p, paymentIntentID, amountCents, currency)
			if e != nil || n == 0 {
				return e
			}
			// Stripe may have recorded a refund while the debit was clearing. Our ledger could
			// not apply it then (only a cleared payment is refunded), so apply it now.
			cleared = p.ID
			if e := recordBankCleared(ctx, q, tid, p.ID); e != nil {
				return e
			}
			refunded, e = s.reconcileRefundCoverageTx(ctx, q, tid, p.ID, p.AmountCents, nil, nil)
			return e
		}
		if p.Status != "pending" {
			return nil
		}
		processing := false
		switch {
		case paymentStatus == "paid":
		case paymentStatus == "unpaid" && p.Method == MethodBank:
			processing = true
		default:
			log.Printf("checkout %s: payment %s (%s) is not paid (%q); leaving pending", sessionID, p.ID, p.Method, paymentStatus)
			return nil
		}
		invoiceID := webhookInvoiceID // compatibility for a pre-0064 pending session
		if p.CheckoutInvoiceID.Valid {
			invoiceID = uuid.UUID(p.CheckoutInvoiceID.Bytes)
			if webhookInvoiceID != uuid.Nil && webhookInvoiceID != invoiceID {
				return ErrCheckoutMismatch
			}
		}
		if invoiceID == uuid.Nil || paymentIntentID == "" || currency != "usd" || amountCents != int(p.AmountCents) {
			return ErrCheckoutMismatch
		}
		inv, e := q.GetInvoiceForCheckout(ctx, invoiceID)
		if e != nil || inv.HolderUserID != p.HolderUserID {
			if e != nil {
				return e
			}
			return ErrCheckoutMismatch
		}
		owed, e := q.ListOwedChargesForInvoice(ctx, pgUUIDv(invoiceID))
		if e != nil {
			return e
		}
		currentTotal := 0
		for _, line := range owed {
			currentTotal += int(line.AmountCents)
		}
		if p.AppliedCents != nil {
			done, err := s.settlePartialTx(ctx, q, p.ID, invoiceID, p.Method, int(*p.AppliedCents), int(p.AmountCents), currentTotal, paymentIntentID, processing)
			if done && err == nil {
				settled = p.ID
				err = recordOnlinePayment(ctx, q, tid, p.ID, processing)
			}
			return err
		}
		if len(owed) == 0 || currentTotal != int(p.AmountCents) {
			return ErrCheckoutMismatch
		}
		n, e := markSettledTx(ctx, q, p.ID, paymentIntentID, invoiceID, processing)
		if e != nil {
			return e
		}
		if n == 0 {
			return nil // already settled — the idempotency gate
		}
		paid, e := q.MarkPaymentChargesPaid(ctx, gen.MarkPaymentChargesPaidParams{
			PaymentID: pgUUIDv(p.ID), InvoiceID: pgUUIDv(invoiceID), Method: p.Method, Reference: paymentIntentID,
		})
		if e != nil {
			return e
		}
		if paid != int64(len(owed)) {
			return ErrCheckoutMismatch
		}
		settled = p.ID
		if e := recordOnlinePayment(ctx, q, tid, p.ID, processing); e != nil {
			return e
		}
		return billing.SyncInvoiceStatusTx(ctx, q, invoiceID)
	})
	if err == nil && cleared != uuid.Nil {
		s.notifyRefunded(ctx, tid, cleared, refunded)
	}
	if err == nil && settled != uuid.Nil {
		// After the commit, read what paid (card, bank or Link). Best-effort: the payment is
		// already correct, and a failed read is filled on the next server start.
		brand := s.recordPaymentCard(ctx, tid, settled, eventAccountID, paymentIntentID)
		if settledMethod == MethodBank && brand != "" && brand != MethodBank {
			// Link cannot be excluded from a bank session, so a bank attempt can be paid by
			// Link or a card. It settles like a card; this line makes that visible.
			log.Printf("payment %s: a bank attempt was paid by %q, not a bank account", settled, brand)
		}
		if s.onSettled != nil {
			s.onSettled(ctx, tid, settled)
		}
	}
	return err
}

// markSettledTx is the idempotency gate of a settlement: pending → succeeded, or pending →
// processing for an authorized bank debit. 0 rows means someone settled it first.
func markSettledTx(ctx context.Context, q *gen.Queries, paymentID uuid.UUID, paymentIntentID string, invoiceID uuid.UUID, processing bool) (int64, error) {
	if processing {
		return q.MarkPaymentProcessing(ctx, gen.MarkPaymentProcessingParams{
			ID: paymentID, StripePaymentIntentID: new(paymentIntentID), CheckoutInvoiceID: pgUUIDv(invoiceID),
		})
	}
	return q.MarkPaymentSucceeded(ctx, gen.MarkPaymentSucceededParams{
		ID: paymentID, StripePaymentIntentID: new(paymentIntentID), CheckoutInvoiceID: pgUUIDv(invoiceID),
	})
}

// clearBankPaymentTx records that the bank cleared a processing debit. The ledger was
// settled when the debit was authorized, so only the payment changes. The event must name
// the same payment intent and amount; anything else is an integrity failure (5xx, retried).
func clearBankPaymentTx(ctx context.Context, q *gen.Queries, p gen.GetPaymentForCheckoutEventRow, paymentIntentID string, amountCents int, currency string) (int64, error) {
	if currency != "usd" || amountCents != int(p.AmountCents) ||
		(paymentIntentID != "" && p.StripePaymentIntentID != nil && *p.StripePaymentIntentID != paymentIntentID) {
		return 0, ErrCheckoutMismatch
	}
	return q.MarkPaymentCleared(ctx, p.ID) // 0 rows: already cleared, a re-delivery
}

// recordPaymentCard asks Stripe what paid and stores its brand and last four: a card's brand,
// "us_bank_account" with the bank account's last four, or "link". It returns the brand it
// read ("" when it read nothing).
func (s *Service) recordPaymentCard(ctx context.Context, tid, paymentID uuid.UUID, accountID, paymentIntentID string) string {
	if s.provider == nil || accountID == "" || paymentIntentID == "" {
		return ""
	}
	card, err := s.provider.PaymentCard(ctx, accountID, paymentIntentID)
	if err != nil || card.Brand == "" {
		if err != nil {
			slog.ErrorContext(ctx, "payment: read card details", "detail", fmt.Sprintf("payment %s: read card details", paymentID), "err", err)
		}
		return ""
	}
	var last4 *string
	if card.Last4 != "" {
		last4 = &card.Last4
	}
	if err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		return q.SetPaymentCard(ctx, gen.SetPaymentCardParams{ID: paymentID, CardBrand: &card.Brand, CardLast4: last4})
	}); err != nil {
		slog.ErrorContext(ctx, "payment: store card details", "detail", fmt.Sprintf("payment %s: store card details", paymentID), "err", err)
	}
	return card.Brand
}

// BackfillPaymentCards fills the card or bank of settled online payments that have none (taken before
// migration 0070, or whose read failed). Run once at start, per tenant, best-effort.
func (s *Service) BackfillPaymentCards(ctx context.Context) {
	if s.provider == nil {
		return
	}
	tenants, err := s.store.Queries().ListTenants(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "card backfill: list tenants", "err", err)
		return
	}
	for _, t := range tenants {
		var rows []gen.ListOnlinePaymentsMissingDetailsRow
		if err := s.store.WithTenantTx(ctx, t.ID, func(q *gen.Queries) error {
			var e error
			rows, e = q.ListOnlinePaymentsMissingDetails(ctx)
			return e
		}); err != nil {
			slog.ErrorContext(ctx, "card backfill: tenant", "detail", fmt.Sprintf("card backfill: tenant %s", t.ID), "err", err)
			continue
		}
		for _, r := range rows {
			account := ""
			if r.CheckoutAccountID != nil {
				account = *r.CheckoutAccountID
			}
			if account == "" {
				if account, err = s.accountID(ctx, t.ID); err != nil {
					continue
				}
			}
			s.recordPaymentCard(ctx, t.ID, r.ID, account, *r.StripePaymentIntentID)
		}
	}
}

// settlePartialTx settles a part-payment: the payment is marked succeeded (or processing,
// for an authorized bank debit) FIRST (the
// pending-checkout guard then allows the line changes), exactly applied cents are allocated
// to the owed lines (splitting one if needed), and the fee this payment raised is marked
// paid. Every amount is verified before anything changes: Stripe's total must equal applied
// plus fee, and the invoice must still owe at least the applied amount.
func (s *Service) settlePartialTx(ctx context.Context, q *gen.Queries, paymentID, invoiceID uuid.UUID, method string, applied, amount, owedTotal int, paymentIntentID string, processing bool) (bool, error) {
	fee, err := q.OwedFeeForPayment(ctx, pgUUIDv(paymentID))
	if err != nil {
		return false, err
	}
	if applied+int(fee) != amount || owedTotal-int(fee) < applied {
		return false, ErrCheckoutMismatch
	}
	n, err := markSettledTx(ctx, q, paymentID, paymentIntentID, invoiceID, processing)
	if err != nil {
		return false, err
	}
	if n == 0 {
		return false, nil // already settled — the idempotency gate
	}
	if err := billing.AllocatePaymentTx(ctx, q, invoiceID, paymentID, applied, method, paymentIntentID, nil); err != nil {
		return false, err
	}
	if fee > 0 {
		paid, err := q.MarkPaymentFeePaid(ctx, gen.MarkPaymentFeePaidParams{PaymentID: pgUUIDv(paymentID), Method: method, Reference: paymentIntentID})
		if err != nil {
			return false, err
		}
		if paid != 1 {
			return false, ErrCheckoutMismatch
		}
	}
	return true, billing.SyncInvoiceStatusTx(ctx, q, invoiceID)
}

// FailCheckout marks an abandoned session's payment failed and voids ONLY the fee that
// payment raised — the real lines stay owed, because the invoice is still due. Shared by
// the expired webhook and the cancel-return endpoint, so both do identical ledger work.
func (s *Service) FailCheckout(ctx context.Context, tid uuid.UUID, eventAccountID, sessionID string, webhookPaymentID, webhookInvoiceID uuid.UUID) error {
	return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		p, e := checkoutPaymentForEvent(ctx, q, eventAccountID, sessionID, webhookPaymentID)
		if errors.Is(e, pgx.ErrNoRows) {
			return nil
		}
		if e != nil {
			return e
		}
		if p.Status != "pending" {
			return nil
		}
		return failPendingTx(ctx, q, tid, p, webhookInvoiceID)
	})
}

// failPendingTx fails a pending attempt (nothing was paid) and voids the fee it raised.
func failPendingTx(ctx context.Context, q *gen.Queries, tid uuid.UUID, p gen.GetPaymentForCheckoutEventRow, webhookInvoiceID uuid.UUID) error {
	invoiceID := webhookInvoiceID // compatibility for a pre-0064 pending session
	if p.CheckoutInvoiceID.Valid {
		invoiceID = uuid.UUID(p.CheckoutInvoiceID.Bytes)
		if webhookInvoiceID != uuid.Nil && webhookInvoiceID != invoiceID {
			return ErrCheckoutMismatch
		}
	}
	if invoiceID == uuid.Nil {
		return ErrCheckoutMismatch
	}
	inv, e := q.GetInvoiceForCheckout(ctx, invoiceID)
	if e != nil || inv.HolderUserID != p.HolderUserID {
		if e != nil {
			return e
		}
		return ErrCheckoutMismatch
	}
	n, e := q.MarkPaymentFailed(ctx, gen.MarkPaymentFailedParams{ID: p.ID, CheckoutInvoiceID: pgUUIDv(invoiceID)})
	if e != nil {
		return e
	}
	if n == 0 {
		return nil // already settled or already failed
	}
	if e := q.VoidFeeChargeForPayment(ctx, pgUUIDv(p.ID)); e != nil {
		return e
	}
	if e := recordCheckoutCancelled(ctx, q, tid, p.ID); e != nil {
		return e
	}
	return billing.SyncInvoiceStatusTx(ctx, q, invoiceID)
}

// FailAsyncPayment handles checkout.session.async_payment_failed.
//
// A pending attempt (the completion event has not arrived, or never will) failed before
// anything was paid: it is failed and its fee voided, exactly as FailCheckout does.
//
// A processing payment is a bank debit the ledger already counted as paid, and the bank
// returned it. This is done in two steps, so the failure can never be lost:
//
//  1. Record the failure. In its own transaction, the payment becomes failed with
//     ach_failed_at. Nothing can block this step, so the webhook is acknowledged for good.
//  2. Reverse the ledger (reverseBankFailure): every line the payment paid is owed again on
//     the same invoice, its processing fee is void, and each invoice is re-derived. If
//     another online payment is in progress on the invoice, its amount is fixed and the
//     lines cannot change. The blocking session is then expired at Stripe and the reversal
//     tried again. If it is still blocked, SweepBankFailures completes it later.
//
// The permit is NOT touched: it stays issued (only the harbormaster cancels). Nothing is
// charged again automatically. The holder and the harbormasters are emailed once, by the
// step that actually put lines back as owed.
func (s *Service) FailAsyncPayment(ctx context.Context, tid uuid.UUID, eventAccountID, sessionID, paymentIntentID string, webhookPaymentID, webhookInvoiceID uuid.UUID) error {
	var failed uuid.UUID
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		p, e := checkoutPaymentForEvent(ctx, q, eventAccountID, sessionID, webhookPaymentID)
		if errors.Is(e, pgx.ErrNoRows) {
			return nil
		}
		if e != nil {
			return e
		}
		switch p.Status {
		case "pending":
			return failPendingTx(ctx, q, tid, p, webhookInvoiceID)
		case "processing":
		case "failed":
			// A re-delivery. The reversal is idempotent, so try it again: this also completes
			// a reversal that an earlier delivery left blocked.
			failed = p.ID
			return nil
		default:
			return nil // already cleared or refunded: a stale event
		}
		if paymentIntentID != "" && p.StripePaymentIntentID != nil && *p.StripePaymentIntentID != paymentIntentID {
			return ErrCheckoutMismatch
		}
		if webhookInvoiceID != uuid.Nil && p.CheckoutInvoiceID.Valid && uuid.UUID(p.CheckoutInvoiceID.Bytes) != webhookInvoiceID {
			return ErrCheckoutMismatch
		}
		if n, e := q.MarkBankPaymentFailed(ctx, p.ID); e != nil {
			return e
		} else if n > 0 {
			if e := recordBankFailed(ctx, q, tid, p.ID); e != nil {
				return e
			}
		}
		failed = p.ID
		return nil
	})
	if err != nil || failed == uuid.Nil {
		return err
	}
	// The failure is durable now. A blocked reversal is left to the sweep, so it does not
	// make Stripe retry the event; any other error does, and the retry is harmless.
	if err := s.completeBankReversal(ctx, tid, failed); err != nil && !errors.Is(err, billing.ErrCheckoutPending) {
		return err
	}
	return nil
}

func checkoutPaymentForEvent(ctx context.Context, q *gen.Queries, eventAccountID, sessionID string, webhookPaymentID uuid.UUID) (gen.GetPaymentForCheckoutEventRow, error) {
	p, err := q.GetPaymentForCheckoutEvent(ctx, gen.GetPaymentForCheckoutEventParams{
		StripeCheckoutSessionID: new(sessionID), ID: webhookPaymentID,
	})
	if err != nil {
		return p, err
	}
	if webhookPaymentID != uuid.Nil && webhookPaymentID != p.ID {
		return p, ErrCheckoutMismatch
	}
	if p.CheckoutAccountID != nil && eventAccountID != "" && *p.CheckoutAccountID != eventAccountID {
		return p, ErrCheckoutMismatch
	}
	if p.StripeCheckoutSessionID == nil {
		if webhookPaymentID == uuid.Nil {
			return p, ErrCheckoutMismatch
		}
		n, attachErr := q.AttachObservedCheckoutSession(ctx, gen.AttachObservedCheckoutSessionParams{
			ID: p.ID, StripeCheckoutSessionID: new(sessionID),
		})
		if attachErr != nil {
			return p, attachErr
		}
		if n != 1 {
			return p, ErrCheckoutMismatch
		}
	} else if *p.StripeCheckoutSessionID != sessionID {
		return p, ErrCheckoutMismatch
	}
	return p, nil
}

// CancelCheckout is the cancel-return teardown. It resolves the exact invoice's pending
// attempt, and only records failure after Stripe confirms the session was expired. If
// Stripe rejects expiry (including a completion race), local state remains pending so
// the authoritative webhook can settle it.
func (s *Service) CancelCheckout(ctx context.Context, tid, holderID, invoiceID uuid.UUID) error {
	var sessionID string
	var checkoutAccountID string
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		inv, e := q.GetInvoiceForCheckout(ctx, invoiceID)
		if errors.Is(e, pgx.ErrNoRows) || (e == nil && inv.HolderUserID != holderID) {
			return billing.ErrInvoiceNotFound
		}
		if e != nil {
			return e
		}
		p, e := q.GetPendingCheckoutForInvoice(ctx, gen.GetPendingCheckoutForInvoiceParams{
			CheckoutInvoiceID: pgUUIDv(invoiceID), HolderUserID: holderID,
		})
		if errors.Is(e, pgx.ErrNoRows) {
			legacy, legacyErr := q.HasLegacyPendingCheckoutForHolder(ctx, holderID)
			if legacyErr != nil {
				return legacyErr
			}
			if legacy {
				return ErrCheckoutUnresolved
			}
			return nil
		}
		if e != nil {
			return e
		}
		if p.StripeCheckoutSessionID == nil || *p.StripeCheckoutSessionID == "" {
			return ErrCheckoutUnresolved
		}
		sessionID = *p.StripeCheckoutSessionID
		if p.CheckoutAccountID != nil {
			checkoutAccountID = *p.CheckoutAccountID
		}
		return nil
	})
	if err != nil || sessionID == "" {
		return err
	}
	if s.provider == nil {
		return ErrNotConfigured
	}
	if checkoutAccountID == "" {
		checkoutAccountID, err = s.accountID(ctx, tid)
		if err != nil {
			return err
		}
	}
	if err := s.provider.ExpireCheckoutSession(ctx, checkoutAccountID, sessionID); err != nil {
		return err
	}
	return s.FailCheckout(ctx, tid, checkoutAccountID, sessionID, uuid.Nil, invoiceID)
}

// --- helpers ---

func pgUUIDv(id uuid.UUID) pgtype.UUID { return pgtype.UUID{Bytes: id, Valid: true} }

//go:fix inline
func strPtr(s string) *string { return new(s) }

// pgUUIDp maps an optional actor id to a nullable pg uuid (nil or uuid.Nil = system/no actor).
func pgUUIDp(id *uuid.UUID) pgtype.UUID {
	if id == nil || *id == uuid.Nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: *id, Valid: true}
}
