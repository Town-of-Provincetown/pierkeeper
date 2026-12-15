package applications

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/email"
)

// The receipt of an online purchase (products bought from the harbor's home page). ONE email
// kind, "purchase": the lines, the total, how it was paid (or that it is on the account), and
// "show this to the staff". Sent at once for an account purchase; for a pay-now purchase when
// its invoice becomes paid (the finance purchase notifier, once per settlement flip).

type purchaseLine struct {
	Description string
	AmountCents int
}

// purchasePaid says how a purchase was paid. The zero value means "on the account".
type purchasePaid struct {
	Method string // card | us_bank_account; "" = on account
	Brand  string
	Last4  string
	Status string // succeeded | processing
}

const purchaseShowLine = "Show this email to the harbormaster's staff to collect your purchase."

// purchaseEmailLines is the receipt's text. Pure, so what it says is checkable.
func purchaseEmailLines(town string, lines []purchaseLine, totalCents int, reference string, paid purchasePaid) []string {
	body := []string{fmt.Sprintf("Your purchase at %s.", town)}
	for _, l := range lines {
		body = append(body, fmt.Sprintf("%s — %s", l.Description, money(l.AmountCents)))
	}
	body = append(body, fmt.Sprintf("Total: %s.", money(totalCents)))
	switch {
	case paid.Method == "":
		body = append(body, "This is on your account. The harbormaster's office bills it later.")
	case paid.Status == "processing":
		body = append(body, fmt.Sprintf("Bank payment started from %s; it clears in up to 4 business days.", CardLabel(paid.Brand, paid.Last4)))
	default:
		body = append(body, fmt.Sprintf("Paid by %s.", CardLabel(paid.Brand, paid.Last4)))
	}
	body = append(body, purchaseShowLine)
	if reference != "" {
		body = append(body, fmt.Sprintf("Invoice %s.", reference))
	}
	return body
}

// SendPurchaseEmail emails the receipt of an ACCOUNT purchase (nothing to pay now). The
// handler calls it after the purchase commits; best-effort.
func (s *Service) SendPurchaseEmail(ctx context.Context, tenantID, saleID uuid.UUID, base string) error {
	var sale gen.GetSaleRow
	var rows []gen.ListChargesForSaleRow
	var to string
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		var e error
		if sale, e = q.GetSale(ctx, saleID); e != nil {
			return e
		}
		if rows, e = q.ListChargesForSale(ctx, pgtype.UUID{Bytes: saleID, Valid: true}); e != nil {
			return e
		}
		m, e := q.GetMemberAccount(ctx, sale.HolderUserID)
		if e != nil {
			return e
		}
		to = m.Email
		return nil
	})
	if err != nil {
		return err
	}
	s.sendPurchaseReceipt(ctx, tenantID, base, to, sale.HolderUserID, nil, "", int(sale.TotalCents), rows, purchasePaid{}, "/account/payments")
	return nil
}

// SendPurchaseEmailForPayment is the finance purchase notifier: after a checkout settles, it
// emails the receipt when the payment paid an online purchase whose invoice is now PAID. Any
// other payment (a permit fee, a part-payment that leaves the invoice open) sends nothing.
// The base is the town's base URL (tenantBase): a webhook has no request base.
func (s *Service) SendPurchaseEmailForPayment(ctx context.Context, tenantID, paymentID uuid.UUID) {
	var sale gen.GetOnlineSaleForPaymentRow
	var rows []gen.ListChargesForSaleRow
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		var e error
		if sale, e = q.GetOnlineSaleForPayment(ctx, paymentID); e != nil {
			return e
		}
		rows, e = q.ListChargesForSale(ctx, pgtype.UUID{Bytes: sale.SaleID, Valid: true})
		return e
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return // not an online purchase, or not paid in full yet
	}
	if err != nil {
		slog.ErrorContext(ctx, "purchase receipt: payment", "detail", fmt.Sprintf("purchase receipt: payment %s", paymentID), "err", err)
		return
	}
	paid := purchasePaid{Method: sale.Method, Status: sale.PaymentStatus}
	if sale.CardBrand != nil {
		paid.Brand = *sale.CardBrand
	}
	if sale.CardLast4 != nil {
		paid.Last4 = *sale.CardLast4
	}
	ref := billing.InvoiceReference(sale.IssuedAt.Time, int(sale.InvoiceNumber))
	invoiceID := sale.InvoiceID
	s.sendPurchaseReceipt(ctx, tenantID, s.tenantBase(ctx, tenantID), sale.HolderEmail, sale.HolderUserID, &invoiceID, ref,
		int(sale.TotalCents), rows, paid, "/invoices/"+invoiceID.String())
}

// sendPurchaseReceipt renders and sends the receipt. A holder with no password gets a claim
// link (untracked, the single-use-token rule); anyone else a tracked link to the page.
func (s *Service) sendPurchaseReceipt(ctx context.Context, tenantID uuid.UUID, base, to string, holder uuid.UUID, invoiceID *uuid.UUID, reference string, totalCents int, rows []gen.ListChargesForSaleRow, paid purchasePaid, path string) {
	if to == "" {
		return
	}
	brand := s.brandForTenant(ctx, tenantID)
	lines := make([]purchaseLine, 0, len(rows))
	for _, r := range rows {
		if r.Status != "void" {
			lines = append(lines, purchaseLine{r.Description, int(r.AmountCents)})
		}
	}
	body := purchaseEmailLines(brand.Name, lines, totalCents, reference, paid)
	subject := "Your purchase at " + brand.Name
	label := "View your purchase"
	if paid.Method == "" {
		subject = "Your purchase on account at " + brand.Name
		label = "View your account"
	}
	btn := &email.Button{Text: label, URL: base + path}
	track := true
	if unclaimed, _ := s.memberUnclaimed(ctx, tenantID, holder); unclaimed && s.claimLink != nil {
		if link, e := s.claimLink(ctx, base, to, path); e == nil && link != "" {
			btn = &email.Button{Text: "Set your password to view it", URL: link}
			track = false
		}
	}
	m := email.Message{Brand: brand, Preheader: subject, Heading: subject, Body: body, Button: btn}
	s.sendMessage(ctx, tenantID, to, subject, m, emailMeta{Kind: "purchase", RecipientUserID: &holder, InvoiceID: invoiceID}, track)
}
