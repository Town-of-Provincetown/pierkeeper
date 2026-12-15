package applications

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/email"
)

// SendRefundEmail tells the holder that a payment came back to them in full. The finance
// service calls it AFTER the transaction that flipped the payment to refunded commits, and
// only for that flip. A pending, failed or partial refund never reaches here, so this email
// never tells a boater their money is back before it is. Best-effort, like every applicant
// email. Kind "refund", tracked, because it is money evidence in the email-activity audit.
//
// The link base is the town's base URL (tenantBase), not a request base. A refund issued from
// the Stripe dashboard arrives through the webhook, which has no request base at all.
func (s *Service) SendRefundEmail(ctx context.Context, tenantID, paymentID uuid.UUID) {
	var p gen.GetPaymentForRefundEmailRow
	var lines []gen.ListChargesForPaymentRow
	var dueAgain int32
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		var e error
		if p, e = q.GetPaymentForRefundEmail(ctx, paymentID); e != nil {
			return e
		}
		if lines, e = q.ListChargesForPayment(ctx, pgUUID(&paymentID)); e != nil {
			return e
		}
		dueAgain, e = q.SumReraisedOwedForPayment(ctx, pgUUID(&paymentID))
		return e
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// The ledger changed before we read it (a refund-failed webhook restored the
		// payment). Saying nothing is the correct outcome, not an error.
		return
	}
	if err != nil {
		slog.ErrorContext(ctx, "refund email: payment", "detail", fmt.Sprintf("refund email: payment %s", paymentID), "err", err)
		return
	}
	if p.HolderEmail == "" {
		return
	}
	brand := s.brandForTenant(ctx, tenantID)

	// The invoice reference and the record linkage come from the first covered line that
	// has them. The invoice email does the same, because email_messages has no invoice FK.
	// A payment settles one invoice today. If a cart payment spans invoices, this names
	// only the first.
	var invoiceRef string
	var invoiceID *uuid.UUID
	meta := emailMeta{Kind: "refund", RecipientUserID: &p.HolderUserID}
	for _, l := range lines {
		if invoiceID == nil && l.InvoiceID.Valid && l.InvoiceNumber > 0 {
			id := uuid.UUID(l.InvoiceID.Bytes)
			invoiceID = &id
			invoiceRef = billing.InvoiceReference(l.IssuedAt.Time, int(l.InvoiceNumber))
		}
		if meta.ApplicationID == nil && l.ApplicationID.Valid {
			id := uuid.UUID(l.ApplicationID.Bytes)
			meta.ApplicationID = &id
		}
		if meta.PermitID == nil && l.PermitID.Valid {
			id := uuid.UUID(l.PermitID.Bytes)
			meta.PermitID = &id
		}
	}

	amount := money(int(p.AmountCents))
	sentences := refundEmailLines(amount, p.Method, invoiceRef, brand.Name)
	// List the lines between the two sentences, so the holder can match the refund to
	// their own record.
	body := []string{sentences[0]}
	for _, l := range lines {
		body = append(body, l.Description+" — "+money(int(l.AmountCents)))
	}
	body = append(body, sentences[1:]...)
	if dueAgain > 0 {
		// A refund without a cancellation leaves the permit active, so its fee is owed again.
		body = append(body, refundDueAgainLine(money(int(dueAgain))))
	}

	var btn *email.Button
	if base := s.tenantBase(ctx, tenantID); base != "" && invoiceID != nil {
		btn = &email.Button{Text: "View invoice", URL: invoiceLink(base, *invoiceID)}
	}
	s.sendRendered(ctx, tenantID, p.HolderEmail, "Refund of "+amount+" — "+brand.Name, email.Message{
		Brand:     brand,
		Preheader: "We refunded " + amount + " to you.",
		Heading:   "Refund issued",
		Body:      body,
		Button:    btn,
	}, meta)
}

// refundEmailBody is the copy for a refund of amountCents. It is pure, so it is checkable
// without a database.
func refundEmailBody(amountCents int, method, invoiceRef, town string) []string {
	return refundEmailLines(money(amountCents), method, invoiceRef, town)
}

// refundEmailLines builds the copy from an already formatted amount, so a caller that
// also needs the amount for the subject formats it once. The first line states the
// amount, the invoice (when known) and the town. The last line says how THIS kind of
// payment comes back. A card refund returns to the card. An offline refund is handled by
// the office, because there is no card for the money to return to.
func refundEmailLines(amount, method, invoiceRef, town string) []string {
	first := "We refunded " + amount + " to you"
	if invoiceRef != "" {
		first += " for invoice " + invoiceRef
	}
	first += " from " + town + "."
	var how string
	switch method {
	case "card":
		how = "The money goes back to the card you paid with. Your bank can take 5 to 10 business days to show it."
	default:
		how = "The harbormaster's office recorded the refund of " + offlinePaymentNoun(method) + ". Contact the office if you have a question about how it is returned."
	}
	return []string{first, how}
}

// offlinePaymentNoun names an offline payment in a sentence: "your check payment",
// "your cash payment", or the plain "your payment" for the catch-all method.
func offlinePaymentNoun(method string) string {
	switch method {
	case "cash", "check":
		return "your " + method + " payment"
	default:
		return "your payment"
	}
}

// refundDueAgainLine tells the holder that the permit continues and its fee is owed again.
// The refund did not cancel the permit, so the fee goes back on the same invoice.
func refundDueAgainLine(amount string) string {
	return "Your permit stays active, so its fee of " + amount + " is due again. Open the invoice to pay it."
}
