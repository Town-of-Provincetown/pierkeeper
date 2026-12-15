package applications

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/email"
)

// SendBankPaymentFailedEmails tells the holder and the harbormasters that a bank payment
// failed after it counted as paid. The finance service calls it AFTER the transaction that
// reversed the payment commits, and only for the event that made the change, so a
// re-delivered webhook never emails twice. Best-effort, like every notice.
//
// The holder email is tracked (kind "payment_failed"): it is money evidence in the
// email-activity audit, and it is the notice that the fee is owed again. The harbormaster
// email is untracked, like every other notice to the office.
//
// The link base is the town's base URL (tenantBase): the webhook that brings the failure has
// no request base.
func (s *Service) SendBankPaymentFailedEmails(ctx context.Context, tenantID, paymentID uuid.UUID) {
	var p gen.GetFailedBankPaymentForEmailRow
	var lines []gen.ListChargesForPaymentRow
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		var e error
		if p, e = q.GetFailedBankPaymentForEmail(ctx, paymentID); e != nil {
			return e
		}
		lines, e = q.ListChargesForPayment(ctx, pgUUID(&paymentID))
		return e
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return // not a returned bank debit: nothing to say
	}
	if err != nil {
		slog.ErrorContext(ctx, "bank failure email: payment", "detail", fmt.Sprintf("bank failure email: payment %s", paymentID), "err", err)
		return
	}
	brand := s.brandForTenant(ctx, tenantID)

	// The invoice reference and the record linkage come from the first line that has them,
	// like the refund email (email_messages has no invoice FK).
	var invoiceRef string
	var invoiceID *uuid.UUID
	meta := emailMeta{Kind: "payment_failed", RecipientUserID: &p.HolderUserID}
	dueAgain := 0
	var owed []string
	forPermit := false // a manual or waitlist invoice has no permit to call active
	for _, l := range lines {
		if l.PermitID.Valid && l.Kind != "convenience_fee" {
			forPermit = true
		}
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
		// Only the lines owed again. The processing fee is void: the next payment prices its own.
		if l.Status == "owed" && l.Kind != "convenience_fee" {
			dueAgain += int(l.AmountCents)
			owed = append(owed, l.Description+" — "+money(int(l.AmountCents)))
		}
	}

	// The holder's button opens their own invoice; the harbormasters' opens the admin view
	// of it. Each reader lands in their own context.
	var btn, adminBtn *email.Button
	if base := s.tenantBase(ctx, tenantID); base != "" && invoiceID != nil {
		btn = &email.Button{Text: "View invoice", URL: invoiceLink(base, *invoiceID)}
		adminBtn = &email.Button{Text: "View invoice", URL: adminInvoiceLink(base, *invoiceID)}
	}

	if p.HolderEmail != "" {
		s.sendRendered(ctx, tenantID, p.HolderEmail, bankFailedHolderSubject(brand.Name), email.Message{
			Brand:     brand,
			Preheader: "Your bank payment of " + money(int(p.AmountCents)) + " did not go through.",
			Heading:   "Your bank payment did not go through",
			Body:      bankFailedHolderBody(int(p.AmountCents), dueAgain, invoiceRef, owed, forPermit),
			Button:    btn,
		}, meta)
	}

	holder := p.HolderEmail
	if p.HolderName != nil && strings.TrimSpace(*p.HolderName) != "" {
		holder = strings.TrimSpace(*p.HolderName)
	}
	s.emailActiveAdmins(ctx, tenantID, bankFailedAdminSubject, email.Message{
		Brand:     brand,
		Preheader: "A bank payment failed.",
		Heading:   bankFailedAdminSubject,
		Body:      []string{bankFailedAdminLine(holder, int(p.AmountCents), dueAgain, invoiceRef, forPermit)},
		Button:    adminBtn,
	})
}

// bankFailedAdminSubject is the subject (and heading) of the harbormaster notice.
const bankFailedAdminSubject = "A bank payment failed"

// bankFailedHolderSubject is the holder email's subject.
func bankFailedHolderSubject(town string) string {
	return "Your bank payment did not go through — " + town
}

// bankFailedHolderBody is the holder email's copy. It is pure, so it is checkable without a
// database. amountCents is what the bank debit was for (the fee included); dueAgainCents is
// what is owed again (the fee is not). lines are the owed-again lines, already formatted.
// When nothing is owed again, the harbormaster cancelled the permit before the bank returned
// the payment, so the copy does not say the permit stays active. forPermit is false for an
// invoice with no permit (a manual or waitlist invoice): the copy then names no permit.
func bankFailedHolderBody(amountCents, dueAgainCents int, invoiceRef string, lines []string, forPermit bool) []string {
	first := "Your bank payment of " + money(amountCents)
	if invoiceRef != "" {
		first += " for invoice " + invoiceRef
	}
	first += " did not go through."
	if dueAgainCents <= 0 {
		return []string{first, "The harbormaster cancelled the permit, so nothing is due again."}
	}
	if forPermit {
		first += " Your permit stays active."
	}
	first += " " + money(dueAgainCents) + " is due again."
	body := []string{first}
	body = append(body, lines...)
	return append(body, "Pay online by card or bank, or by check or cash at the harbormaster's office.")
}

// bankFailedAdminLine is the harbormaster notice's copy. Pure, like bankFailedHolderBody.
func bankFailedAdminLine(holder string, amountCents, dueAgainCents int, invoiceRef string, forPermit bool) string {
	if holder == "" {
		holder = "A holder"
	}
	line := holder + "'s bank payment of " + money(amountCents)
	if invoiceRef != "" {
		line += " for invoice " + invoiceRef
	}
	line += " failed."
	if dueAgainCents <= 0 {
		return line + " The permit was already cancelled, so nothing is owed again."
	}
	if !forPermit {
		return line + " " + money(dueAgainCents) + " is owed again on the invoice."
	}
	return line + " The permit stays active and is back in your queue."
}
