package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/applications"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// ---- service <-> API mapping ----

// invoiceToAPI maps an invoice for the wire. cardsEnabled is the tenant's Stripe
// readiness, threaded in by the caller (the mapper has no service access) so the web can
// decide whether to offer "Pay online" without a second round-trip.
// forAdmin adds what only an admin reads (the lines' GL codes).
func invoiceToAPI(inv billing.Invoice, includeHolder, cardsEnabled, forAdmin bool) Invoice {
	payable := inv.Status == "open" && inv.BalanceCents > 0 && cardsEnabled
	out := Invoice{
		Id: inv.ID, Reference: inv.Reference, Status: InvoiceStatus(inv.Status), Memo: inv.Memo,
		IssuedAt: inv.IssuedAt, PaidAt: inv.PaidAt,
		TotalCents: inv.TotalCents, BalanceCents: inv.BalanceCents,
		Payable: &payable, Payments: []InvoicePayment{},
	}
	for _, p := range inv.Payments {
		coverage := make([]PaymentCoverageCharge, 0, len(p.Charges))
		for _, c := range p.Charges {
			coverage = append(coverage, PaymentCoverageCharge{
				Id: c.ID, InvoiceId: c.InvoiceID, InvoiceReference: c.InvoiceReference,
				Description: c.Description, AmountCents: c.AmountCents,
				Status: PaymentCoverageChargeStatus(c.Status),
			})
		}
		out.Payments = append(out.Payments, InvoicePayment{
			Id: p.ID, AmountCents: p.AmountCents, Method: InvoicePaymentMethod(p.Method),
			Status: InvoicePaymentStatus(p.Status), Reference: p.Reference,
			RefundStatus: InvoicePaymentRefundStatus(p.RefundStatus), RefundedAmountCents: p.RefundedAmountCents,
			CardBrand: p.CardBrand, CardLast4: p.CardLast4,
			CreatedAt: timePtrNonZero(p.CreatedAt), AchFailedAt: p.ACHFailedAt,
			Charges: coverage,
		})
	}
	if includeHolder {
		holderID := inv.HolderUserID
		out.HolderUserId = &holderID
		if inv.HolderEmail != "" {
			email := inv.HolderEmail
			out.HolderEmail = &email
		}
		out.HolderName = inv.HolderName
	}
	if len(inv.Charges) > 0 {
		charges := make([]Charge, 0, len(inv.Charges))
		for _, c := range inv.Charges {
			charges = append(charges, chargeToAPI(c, forAdmin))
		}
		out.Charges = &charges
	}
	return out
}

// ListMyInvoices returns the authenticated holder's invoices.
func (s *Server) ListMyInvoices(ctx context.Context, _ ListMyInvoicesRequestObject) (ListMyInvoicesResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT || !okI {
		return ListMyInvoices401Response{}, nil
	}
	if !id.HasTownRecord() {
		return ListMyInvoices200JSONResponse{Invoices: []Invoice{}}, nil
	}
	rows, err := s.billing.ListMyInvoices(ctx, t.ID, id.MembershipID)
	if err != nil {
		return nil, err
	}
	cards := s.cardsEnabled(ctx, t.ID)
	out := make([]Invoice, 0, len(rows))
	for _, inv := range rows {
		out = append(out, invoiceToAPI(inv, false, cards, false))
	}
	return ListMyInvoices200JSONResponse{Invoices: out}, nil
}

// GetInvoice returns one invoice with lines — holder or admin; anything else 404 (no leak).
func (s *Server) GetInvoice(ctx context.Context, req GetInvoiceRequestObject) (GetInvoiceResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	grant, byToken := auth.PurchaseGrantFrom(ctx)
	if !okT || (!okI && !byToken) {
		return GetInvoice401Response{}, nil
	}
	if !okI {
		// A purchase token opens its ONE invoice, as the holder.
		if grant.InvoiceID != req.Id {
			return GetInvoice404Response{}, nil
		}
		inv, err := s.billing.GetInvoiceDetail(ctx, t.ID, req.Id)
		if errors.Is(err, billing.ErrInvoiceNotFound) {
			return GetInvoice404Response{}, nil
		}
		if err != nil {
			return nil, err
		}
		// No holder fields: the guest typed only an email, and the invoice may belong to an
		// existing member with that email. Their name must not reach whoever typed it.
		return GetInvoice200JSONResponse(invoiceToAPI(inv, false, s.cardsEnabled(ctx, t.ID), false)), nil
	}
	inv, err := s.billing.GetInvoiceDetail(ctx, t.ID, req.Id)
	if errors.Is(err, billing.ErrInvoiceNotFound) {
		return GetInvoice404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	if !id.IsAdminHere() && inv.HolderUserID != id.MembershipID {
		return GetInvoice404Response{}, nil // not yours: indistinguishable from unknown
	}
	out := invoiceToAPI(inv, true, s.cardsEnabled(ctx, t.ID), id.IsAdminHere())
	// The delivery record is the harbormaster's: the holder does not see it.
	if id.IsAdminHere() {
		emails, err := s.apps.InvoiceEmails(ctx, t.ID, inv.ID)
		if err != nil {
			return nil, err
		}
		list := invoiceEmailsToAPI(emails)
		out.Emails = &list
		if n := len(emails); n > 0 {
			last := emails[n-1].SentAt
			out.LastEmailedAt = &last
		}
	}
	return GetInvoice200JSONResponse(out), nil
}

// ListInvoices returns every invoice for the municipality (admin).
func (s *Server) ListInvoices(ctx context.Context, req ListInvoicesRequestObject) (ListInvoicesResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	var status *string
	if req.Params.Status != nil {
		v := string(*req.Params.Status)
		status = &v
	}
	rows, err := s.billing.ListInvoices(ctx, tid, status, req.Params.HolderUserId)
	if err != nil {
		return nil, err
	}
	cards := s.cardsEnabled(ctx, tid)
	last, err := s.apps.LastInvoiceEmails(ctx, tid)
	if err != nil {
		return nil, err
	}
	out := make([]Invoice, 0, len(rows))
	for _, inv := range rows {
		a := invoiceToAPI(inv, true, cards, true)
		if l, ok := last[inv.ID]; ok {
			at := l.SentAt
			a.LastEmailedAt = &at
		}
		out = append(out, a)
	}
	return ListInvoices200JSONResponse(out), nil
}

// CreateInvoice creates a manual/ad-hoc invoice and attempts best-effort email delivery.
func (s *Server) CreateInvoice(ctx context.Context, req CreateInvoiceRequestObject) (CreateInvoiceResponseObject, error) {
	tid, ok := adminTenant(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !ok || !okI || req.Body == nil {
		return nil, errNoTenant
	}
	lines := make([]billing.ManualLine, 0, len(req.Body.Lines))
	for _, l := range req.Body.Lines {
		lines = append(lines, billing.ManualLine{
			Description: l.Description, AmountCents: l.AmountCents, GLCodeID: uuid.UUID(l.GlCodeId),
		})
	}
	inv, err := s.billing.CreateManualInvoice(ctx, tid, req.Body.HolderUserId, lines, strOrEmpty(req.Body.Memo), id.RealUserID())
	if lineErr, ok := errors.AsType[*billing.ManualLineError](err); ok {
		return CreateInvoice400JSONResponse{Message: lineErr.Message,
			Field: fieldPtr(fmt.Sprintf("lines[%d].%s", lineErr.Index, lineErr.Field))}, nil
	}
	if errors.Is(err, billing.ErrBadInvoiceInput) {
		return CreateInvoice400JSONResponse{Message: "Check the invoice: each line needs a description, an amount above $0.00 and a GL code, and the customer must belong to this municipality."}, nil
	}
	if err != nil {
		return nil, err
	}
	// Email it now unless the harbormaster chose to send it later (best-effort; the send
	// endpoint covers a failed send).
	out := invoiceToAPI(inv, true, s.cardsEnabled(ctx, tid), true)
	if req.Body.SendEmail == nil || *req.Body.SendEmail {
		if err := s.apps.SendInvoice(ctx, tid, inv.ID, baseFrom(ctx), strOrEmpty(req.Body.Note)); err == nil {
			s.apps.RecordInvoiceEmailed(ctx, tid, inv.ID, id.RealUserID(), strOrEmpty(req.Body.Note))
			now := time.Now()
			out.LastEmailedAt = &now
		} else if !errors.Is(err, applications.ErrNoRecipient) && !errors.Is(err, applications.ErrInvoiceVoid) {
			slog.ErrorContext(ctx, "invoices: email on create failed", "tenant", tid, "invoice", inv.ID, "err", err)
		}
	}
	return CreateInvoice200JSONResponse(out), nil
}

// maxInvoiceNote is the longest note the harbormaster may add above an invoice email.
const maxInvoiceNote = 2000

// ResendInvoice emails the invoice to its holder, with an optional note (admin). The email is
// recorded against the invoice, so the page shows when it was sent and whether it was opened.
func (s *Server) ResendInvoice(ctx context.Context, req ResendInvoiceRequestObject) (ResendInvoiceResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	note := ""
	if req.Body != nil {
		note = strOrEmpty(req.Body.Note)
	}
	if len([]rune(note)) > maxInvoiceNote {
		return ResendInvoice400JSONResponse(ErrorResponse{Message: "The note is too long. Use 2000 characters or fewer.", Field: fieldPtr("note")}), nil
	}
	err := s.apps.SendInvoice(ctx, tid, req.Id, baseFrom(ctx), note)
	if err == nil {
		by := uuid.Nil
		if id, ok := auth.IdentityFrom(ctx); ok {
			by = id.RealUserID()
		}
		s.apps.RecordInvoiceEmailed(ctx, tid, req.Id, by, note)
	}
	switch {
	case errors.Is(err, billing.ErrInvoiceNotFound):
		return ResendInvoice404Response{}, nil
	case errors.Is(err, applications.ErrInvoiceVoid):
		return ResendInvoice409JSONResponse(ErrorResponse{Message: "This invoice is void, so there is nothing to send.", Field: fieldPtr("")}), nil
	case errors.Is(err, applications.ErrNoRecipient):
		return ResendInvoice409JSONResponse(ErrorResponse{Message: "This person has no email address, so the invoice cannot be sent.", Field: fieldPtr("")}), nil
	case err != nil:
		return nil, err
	}
	return ResendInvoice204Response{}, nil
}

// SendOpenInvoices emails every open invoice that has money due (admin), skipping any emailed
// within the window so a second press does not email a person twice.
func (s *Server) SendOpenInvoices(ctx context.Context, req SendOpenInvoicesRequestObject) (SendOpenInvoicesResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	note, skip := "", 7
	if req.Body != nil {
		note = strOrEmpty(req.Body.Note)
		if req.Body.SkipSentWithinDays != nil {
			skip = *req.Body.SkipSentWithinDays
		}
	}
	if len([]rune(note)) > maxInvoiceNote {
		return SendOpenInvoices400JSONResponse(ErrorResponse{Message: "The note is too long. Use 2000 characters or fewer.", Field: fieldPtr("note")}), nil
	}
	if skip < 0 {
		return SendOpenInvoices400JSONResponse(ErrorResponse{Message: "The number of days cannot be negative.", Field: fieldPtr("skipSentWithinDays")}), nil
	}
	by := uuid.Nil
	if id, ok := auth.IdentityFrom(ctx); ok {
		by = id.RealUserID()
	}
	res, err := s.apps.SendOpenInvoices(ctx, tid, by, baseFrom(ctx), note, skip, time.Now())
	if err != nil {
		return nil, err
	}
	return SendOpenInvoices200JSONResponse{Sent: res.Sent, Skipped: res.Skipped, NotEmailed: res.NotEmailed}, nil
}

func selectedInvoicesInputFromAPI(body *SelectedInvoicesRequest) applications.SelectedInvoicesInput {
	if body == nil {
		return applications.SelectedInvoicesInput{}
	}
	var personIDs []uuid.UUID
	if body.PersonIds != nil {
		personIDs = *body.PersonIds
	}
	var permitIDs []uuid.UUID
	if body.PermitIds != nil {
		permitIDs = *body.PermitIds
	}
	return applications.SelectedInvoicesInput{
		PersonIDs:            personIDs,
		PermitIDs:            permitIDs,
		Note:                 strOrEmpty(body.Note),
		SkipSentWithinDays:   body.SkipSentWithinDays,
		OverrideResendWindow: body.OverrideResendWindow,
	}
}

func authorizeSelectedInvoiceAdmin(ctx context.Context) (*tenancy.Tenant, *auth.Identity, int) {
	id, okI := auth.IdentityFrom(ctx)
	if !okI {
		return nil, nil, 401
	}
	t, okT := tenancy.FromContext(ctx)
	if !okT || t == nil {
		return nil, nil, 400
	}
	if !id.IsAdminHere() || id.TenantID != t.ID {
		return nil, nil, 403
	}
	return t, id, 0
}

// PreviewSelectedInvoices resolves selected people or permits into deduplicated open unpaid
// invoices and returns recipient and exclusion counts before sending (admin).
func (s *Server) PreviewSelectedInvoices(ctx context.Context, req PreviewSelectedInvoicesRequestObject) (PreviewSelectedInvoicesResponseObject, error) {
	t, _, status := authorizeSelectedInvoiceAdmin(ctx)
	switch status {
	case 401:
		return PreviewSelectedInvoices401Response{}, nil
	case 403:
		return PreviewSelectedInvoices403Response{}, nil
	case 400:
		return PreviewSelectedInvoices400JSONResponse(ErrorResponse{Message: "Open this page on the municipality's own site."}), nil
	}
	if req.Body == nil {
		return PreviewSelectedInvoices400JSONResponse(ErrorResponse{Message: "Select at least one person or permit.", Field: fieldPtr("personIds")}), nil
	}
	preview, err := s.apps.PreviewSelectedInvoices(ctx, t.ID, selectedInvoicesInputFromAPI(req.Body), time.Now())
	if inputErr, ok := errors.AsType[*applications.SelectedInvoicesInputError](err); ok {
		return PreviewSelectedInvoices400JSONResponse(ErrorResponse{Message: inputErr.Message, Field: fieldPtr(inputErr.Field)}), nil
	}
	if err != nil {
		return nil, err
	}
	return PreviewSelectedInvoices200JSONResponse{
		Scope:                     SelectedInvoicesScope(preview.Scope),
		EligibleCount:             preview.EligibleCount,
		UniqueRecipientCount:      preview.UniqueRecipientCount,
		TotalBalanceCents:         preview.TotalBalanceCents,
		ExcludedMissingEmailCount: preview.ExcludedMissingEmailCount,
		ExcludedZeroBalanceCount:  preview.ExcludedZeroBalanceCount,
		ExcludedVoidedCount:       preview.ExcludedVoidedCount,
		SkippedRecentlySentCount:  preview.SkippedRecentlySentCount,
		SkipSentWithinDays:        preview.SkipSentWithinDays,
		OverrideResendWindow:      preview.OverrideResendWindow,
	}, nil
}

// SendSelectedInvoices rechecks tenant context, staff admin access, invoice state, and resend
// rules before emailing open unpaid invoices for selected people or permits.
func (s *Server) SendSelectedInvoices(ctx context.Context, req SendSelectedInvoicesRequestObject) (SendSelectedInvoicesResponseObject, error) {
	t, id, status := authorizeSelectedInvoiceAdmin(ctx)
	switch status {
	case 401:
		return SendSelectedInvoices401Response{}, nil
	case 403:
		return SendSelectedInvoices403Response{}, nil
	case 400:
		return SendSelectedInvoices400JSONResponse(ErrorResponse{Message: "Open this page on the municipality's own site."}), nil
	}
	if req.Body == nil {
		return SendSelectedInvoices400JSONResponse(ErrorResponse{Message: "Select at least one person or permit.", Field: fieldPtr("personIds")}), nil
	}
	res, err := s.apps.SendSelectedInvoices(ctx, t.ID, id.RealUserID(), baseFrom(ctx), selectedInvoicesInputFromAPI(req.Body), time.Now())
	if inputErr, ok := errors.AsType[*applications.SelectedInvoicesInputError](err); ok {
		return SendSelectedInvoices400JSONResponse(ErrorResponse{Message: inputErr.Message, Field: fieldPtr(inputErr.Field)}), nil
	}
	if err != nil {
		return nil, err
	}
	return SendSelectedInvoices200JSONResponse{
		Scope:               SelectedInvoicesScope(res.Scope),
		Sent:                res.Sent,
		Skipped:             res.Skipped,
		Failed:              res.Failed,
		NotEmailed:          res.NotEmailed,
		ExcludedZeroBalance: res.ExcludedZeroBalance,
		ExcludedVoided:      res.ExcludedVoided,
	}, nil
}

// invoiceEmailsToAPI maps the emails that delivered an invoice.
func invoiceEmailsToAPI(rows []applications.InvoiceEmail) []InvoiceEmail {
	out := make([]InvoiceEmail, 0, len(rows))
	for _, e := range rows {
		out = append(out, InvoiceEmail{
			Id: e.ID, Kind: e.Kind, To: e.To, SentAt: e.SentAt, Tracked: e.Tracked,
			DeliveredAt: e.DeliveredAt, OpenedAt: e.OpenedAt, OpenCount: e.OpenCount,
			ClickedAt: e.ClickedAt, BouncedAt: e.BouncedAt,
		})
	}
	return out
}

// VoidInvoice voids an invoice's owed lines (admin); paid lines block (→ 409).
func (s *Server) VoidInvoice(ctx context.Context, req VoidInvoiceRequestObject) (VoidInvoiceResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	by := uuid.Nil
	if id, ok := auth.IdentityFrom(ctx); ok {
		by = id.RealUserID()
	}
	err := s.billing.VoidInvoice(ctx, tid, req.Id, by)
	switch {
	case errors.Is(err, billing.ErrInvoiceNotFound):
		return VoidInvoice404Response{}, nil
	case errors.Is(err, billing.ErrInvoiceHasPayments):
		return VoidInvoice409Response{}, nil
	case errors.Is(err, billing.ErrCheckoutPending):
		return VoidInvoice409Response{}, nil
	case err != nil:
		return nil, err
	}
	return VoidInvoice204Response{}, nil
}

// RecordInvoicePayment records one offline payment settling every owed line (admin).
func (s *Server) RecordInvoicePayment(ctx context.Context, req RecordInvoicePaymentRequestObject) (RecordInvoicePaymentResponseObject, error) {
	tid, ok := adminTenant(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !ok || !okI || req.Body == nil {
		return nil, errNoTenant
	}
	amount := 0
	if req.Body.AmountCents != nil {
		amount = *req.Body.AmountCents
	}
	err := s.billing.RecordInvoicePayment(ctx, tid, req.Id, string(req.Body.Method), strOrEmpty(req.Body.Reference), id.RealUserID(), amount)
	switch {
	case errors.Is(err, billing.ErrInvalidMethod):
		return RecordInvoicePayment400JSONResponse{Message: "Choose cash, check or other.", Field: fieldPtr("method")}, nil
	case errors.Is(err, billing.ErrPaymentTooLarge):
		return RecordInvoicePayment400JSONResponse{Message: "That is more than the invoice owes.", Field: fieldPtr("amountCents")}, nil
	case errors.Is(err, billing.ErrPaymentTooSmall):
		return RecordInvoicePayment400JSONResponse{Message: "A part-payment must be at least $1.00.", Field: fieldPtr("amountCents")}, nil
	case errors.Is(err, billing.ErrRemainderTooSmall):
		return RecordInvoicePayment400JSONResponse{Message: "That would leave less than $1.00 owed. Pay the whole balance instead.", Field: fieldPtr("amountCents")}, nil
	case errors.Is(err, billing.ErrInvoiceNotFound):
		return RecordInvoicePayment404Response{}, nil
	case errors.Is(err, billing.ErrNoOwedLines), errors.Is(err, billing.ErrCheckoutPending):
		return RecordInvoicePayment409Response{}, nil
	case err != nil:
		return nil, err
	}
	return RecordInvoicePayment204Response{}, nil
}

// cardsEnabled reports whether this municipality can accept cards right now (Stripe keys
// configured AND its connected account finished onboarding). Best-effort: any error reads
// as "no", which only ever hides the Pay-online button.
func (s *Server) cardsEnabled(ctx context.Context, tid uuid.UUID) bool {
	st, err := s.finance.Status(ctx, tid)
	return err == nil && st.Configured && st.CanAcceptPayments
}

// timePtrNonZero returns nil for the zero time, so an unknown date is omitted.
func timePtrNonZero(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}
