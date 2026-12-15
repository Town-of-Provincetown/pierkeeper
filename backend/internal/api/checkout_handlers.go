package api

import (
	"context"
	"errors"
	"log"

	"github.com/google/uuid"

	"github.com/go-chi/chi/v5/middleware"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/applications"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/finance"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// invoiceHolder is who acts for an invoice on the holder payment routes: the signed-in customer,
// or a purchase token's holder for the token's ONE invoice (a guest who bought online). For a
// token on another invoice, forOther is true and the handler answers 404, the no-leak rule.
func invoiceHolder(ctx context.Context, invoiceID uuid.UUID) (holder uuid.UUID, email string, ok, forOther bool) {
	if id, has := auth.IdentityFrom(ctx); has {
		if !id.HasTownRecord() {
			// Signed in, but nothing here: answered as for an invoice that is not theirs.
			return uuid.Nil, "", false, true
		}
		return id.MembershipID, id.Email, true, false
	}
	if g, has := auth.PurchaseGrantFrom(ctx); has {
		if g.InvoiceID != invoiceID {
			return uuid.Nil, "", false, true
		}
		return g.HolderID, g.Email, true, false
	}
	return uuid.Nil, "", false, false
}

// StartInvoiceCheckout opens an in-app Stripe Elements session for the holder's invoice,
// for the method the payer chose (card when omitted).
func (s *Server) StartInvoiceCheckout(ctx context.Context, req StartInvoiceCheckoutRequestObject) (StartInvoiceCheckoutResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	holder, email, okH, other := invoiceHolder(ctx, req.Id)
	if other {
		return StartInvoiceCheckout404Response{}, nil
	}
	if !okT || !okH {
		return StartInvoiceCheckout401Response{}, nil
	}
	amount, method := 0, ""
	if req.Body != nil && req.Body.AmountCents != nil {
		amount = *req.Body.AmountCents
	}
	if req.Body != nil && req.Body.Method != nil {
		method = string(*req.Body.Method)
	}
	start, err := s.finance.StartInvoiceCheckout(ctx, t.ID, req.Id, holder, email, baseFrom(ctx), method, amount)
	if resp := paymentAmountError(err); resp != nil {
		return StartInvoiceCheckout400JSONResponse(*resp), nil
	}
	if errors.Is(err, finance.ErrUnknownMethod) {
		return StartInvoiceCheckout400JSONResponse{Message: "Choose card or bank.", Field: fieldPtr("method")}, nil
	}
	if errors.Is(err, billing.ErrInvoiceNotFound) {
		return StartInvoiceCheckout404Response{}, nil
	}
	if errors.Is(err, finance.ErrCheckoutRejected) {
		// Stripe refused the session and created none. Keep Stripe's reason in the server
		// log; the payer gets a plain answer and can choose another method.
		log.Printf("api: req=%s checkout refused by stripe (tenant %s, invoice %s, method %q): %v",
			middleware.GetReqID(ctx), t.ID, req.Id, method, err)
		return StartInvoiceCheckout409JSONResponse{Message: "The harbor's Stripe account cannot take this payment method yet. Choose another method or contact the harbor office."}, nil
	}
	if msg := checkoutRefusal(err); msg != "" {
		return StartInvoiceCheckout409JSONResponse{Message: msg}, nil
	}
	if err != nil {
		return nil, err
	}
	return StartInvoiceCheckout200JSONResponse(CheckoutStart{ClientSecret: start.ClientSecret, AccountId: start.AccountID, PublishableKey: s.stripePublishableKey, SessionId: start.SessionID}), nil
}

// GetInvoicePaymentOptions lists card and bank for the holder's invoice, each with its fee.
// Read-only: it creates no payment attempt and makes no Stripe call.
func (s *Server) GetInvoicePaymentOptions(ctx context.Context, req GetInvoicePaymentOptionsRequestObject) (GetInvoicePaymentOptionsResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	holder, _, okH, other := invoiceHolder(ctx, req.Id)
	if other {
		return GetInvoicePaymentOptions404Response{}, nil
	}
	if !okT || !okH {
		return GetInvoicePaymentOptions401Response{}, nil
	}
	amount := 0
	if req.Params.AmountCents != nil {
		amount = *req.Params.AmountCents
	}
	opts, err := s.finance.PaymentOptions(ctx, t.ID, req.Id, holder, amount)
	if resp := paymentAmountError(err); resp != nil {
		return GetInvoicePaymentOptions400JSONResponse(*resp), nil
	}
	if errors.Is(err, billing.ErrInvoiceNotFound) {
		return GetInvoicePaymentOptions404Response{}, nil
	}
	if errors.Is(err, finance.ErrNothingOwed) {
		return GetInvoicePaymentOptions409JSONResponse{Message: "Nothing is owed on this invoice."}, nil
	}
	if err != nil {
		return nil, err
	}
	out := make(GetInvoicePaymentOptions200JSONResponse, 0, len(opts))
	for _, o := range opts {
		opt := PaymentOption{
			Method: PaymentOptionMethod(o.Method), Available: o.Available,
			FeeCents: o.FeeCents, TotalCents: o.TotalCents, Settles: PaymentOptionSettles(o.Settles),
		}
		if o.UnavailableReason != "" {
			reason := o.UnavailableReason
			opt.UnavailableReason = &reason
		}
		out = append(out, opt)
	}
	return out, nil
}

// paymentAmountError maps a refused payment amount to its 400 body, or nil. The checkout
// and the payment options share it, so both say the same thing about the same amount.
func paymentAmountError(err error) *ErrorResponse {
	switch {
	case errors.Is(err, billing.ErrPaymentTooLarge):
		return &ErrorResponse{Message: "That is more than the invoice owes.", Field: fieldPtr("amountCents")}
	case errors.Is(err, billing.ErrPaymentTooSmall):
		return &ErrorResponse{Message: "A part-payment must be at least $1.00.", Field: fieldPtr("amountCents")}
	case errors.Is(err, billing.ErrRemainderTooSmall):
		return &ErrorResponse{Message: "That would leave less than $1.00 owed. Pay the whole balance instead.", Field: fieldPtr("amountCents")}
	}
	return nil
}

// checkoutRefusal is the reason a checkout cannot start now (409), or "".
func checkoutRefusal(err error) string {
	switch {
	case errors.Is(err, finance.ErrNothingOwed):
		return "Nothing is owed on this invoice."
	case errors.Is(err, finance.ErrCheckoutUnresolved):
		return "A payment for this invoice is still in progress. Try again in a few minutes."
	case errors.Is(err, finance.ErrBankPaymentsUnavailable):
		return "This harbor cannot take bank payments yet."
	case errors.Is(err, finance.ErrPaymentsUnavailable):
		return "This harbor cannot take card payments yet."
	case errors.Is(err, finance.ErrFeeNotBookable):
		return "This harbor has not finished setting up its processing fee. Pay by check or cash, or ask the harbormaster."
	case errors.Is(err, finance.ErrNotConfigured):
		return "Online payment is not available."
	}
	return ""
}

// GetCheckoutStatus is the return page's poll (holder-scoped, no PII).
func (s *Server) GetCheckoutStatus(ctx context.Context, req GetCheckoutStatusRequestObject) (GetCheckoutStatusResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	// The invoice is known only after the read, so a grant is checked against the result.
	holder, _, okH, other := invoiceHolder(ctx, uuid.Nil)
	grant, byToken := auth.PurchaseGrantFrom(ctx)
	if byToken {
		holder, okH = grant.HolderID, true
	}
	if !okT || !okH {
		if okT && other && !byToken {
			return GetCheckoutStatus404Response{}, nil
		}
		return GetCheckoutStatus401Response{}, nil
	}
	st, err := s.finance.CheckoutStatusFor(ctx, t.ID, holder, req.Params.Session)
	if errors.Is(err, billing.ErrInvoiceNotFound) {
		return GetCheckoutStatus404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	if byToken && (st.InvoiceID == nil || *st.InvoiceID != grant.InvoiceID) {
		return GetCheckoutStatus404Response{}, nil
	}
	out := CheckoutStatus{Status: CheckoutStatusStatus(st.Status), AmountCents: st.AmountCents}
	if st.InvoiceID != nil {
		invID := *st.InvoiceID
		out.InvoiceId = &invID
	}
	return GetCheckoutStatus200JSONResponse(out), nil
}

// CancelCheckout tears down an abandoned session (Stripe emits no webhook on cancel).
func (s *Server) CancelCheckout(ctx context.Context, req CancelCheckoutRequestObject) (CancelCheckoutResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	if req.Body == nil {
		return CancelCheckout401Response{}, nil
	}
	holder, _, okH, other := invoiceHolder(ctx, req.Body.InvoiceId)
	if other {
		return CancelCheckout404Response{}, nil
	}
	if !okT || !okH {
		return CancelCheckout401Response{}, nil
	}
	err := s.finance.CancelCheckout(ctx, t.ID, holder, req.Body.InvoiceId)
	if errors.Is(err, billing.ErrInvoiceNotFound) {
		return CancelCheckout404Response{}, nil
	}
	if errors.Is(err, finance.ErrCheckoutUnresolved) {
		return CancelCheckout409Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	return CancelCheckout204Response{}, nil
}

// RefundPayment fully refunds a payment (admin). Card reverses at Stripe on the
// connected account; offline payments are record-keeping only.
func (s *Server) RefundPayment(ctx context.Context, req RefundPaymentRequestObject) (RefundPaymentResponseObject, error) {
	tid, ok := adminTenant(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !ok || !okI {
		return nil, errNoTenant
	}
	// "Refund and cancel": check the payment can be refunded, revoke its permits, THEN refund.
	// Revoking first is what keeps the permit's fee refunded: the ledger re-raises a fee
	// only for a permit that is still active when the refund completes.
	if req.Body != nil && req.Body.CancelPermit != nil && *req.Body.CancelPermit {
		permitIDs, perr := s.finance.PermitsForRefund(ctx, tid, req.Id)
		if resp := refundErrorResponse(perr); resp != nil {
			return resp, nil
		}
		if perr != nil {
			return nil, perr
		}
		for _, pid := range permitIDs {
			rerr := s.apps.RevokePermit(ctx, tid, pid, id.RealUserID())
			if rerr != nil && !errors.Is(rerr, applications.ErrIllegalTransition) {
				return nil, rerr // ErrIllegalTransition = already not active; nothing to cancel
			}
		}
	}
	err := s.finance.RefundPayment(ctx, tid, req.Id, id.RealUserID())
	if resp := refundErrorResponse(err); resp != nil {
		return resp, nil
	}
	if err != nil {
		return nil, err
	}
	return RefundPayment204Response{}, nil
}

// refundErrorResponse maps a known refund refusal to its response, or nil.
func refundErrorResponse(err error) RefundPaymentResponseObject {
	switch {
	case errors.Is(err, billing.ErrCheckoutPending):
		return RefundPayment409JSONResponse{Message: "An online payment is in progress on this invoice. Try again when it finishes."}
	case errors.Is(err, finance.ErrPaymentClearing):
		return RefundPayment409JSONResponse{Message: "Wait until the bank payment clears before refunding it."}
	case errors.Is(err, finance.ErrPaymentNotFound):
		return RefundPayment404Response{}
	case errors.Is(err, finance.ErrNotRefundable):
		return RefundPayment409JSONResponse{Message: "This payment cannot be refunded. It may already be refunded, or partly refunded in Stripe."}
	case errors.Is(err, finance.ErrRefundFailed):
		return RefundPayment409JSONResponse{Message: "Stripe did not accept the refund. Try again."}
	case errors.Is(err, finance.ErrRefundReconciliationRequired):
		return RefundPayment409JSONResponse{Message: "An earlier refund of this payment is unresolved. Check it in Stripe."}
	case errors.Is(err, finance.ErrPaymentsUnavailable):
		return RefundPayment409JSONResponse{Message: "This harbor cannot take online payments now."}
	case errors.Is(err, finance.ErrNotConfigured):
		return RefundPayment503Response{}
	}
	return nil
}
