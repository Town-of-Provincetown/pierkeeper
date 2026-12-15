package sales

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
)

// Settlements: how a sale is settled.
const (
	SettleAccount    = "account"      // on the customer's account; billed later
	SettlePaid       = "paid"         // paid at the counter by cash or check
	SettlePayOnPhone = "pay_on_phone" // an open invoice the customer pays online, emailed now
	SettleOnline     = "online"       // the person bought it online themselves (no seller); an open invoice
)

// Limits on one sale.
const (
	MaxLines        = 50
	MaxQuantity     = 999
	MaxReferenceLen = 200
	MaxNoteLen      = 2000
)

// SaleLine is one product and how many.
type SaleLine struct {
	ProductID uuid.UUID
	Quantity  int
}

// SaleInput is one counter sale.
type SaleInput struct {
	CustomerUserID uuid.UUID
	Lines          []SaleLine
	Settlement     string
	Method         string // cash|check; required when Settlement is paid
	Reference      string // the check number, for example
	Note           string // added above the invoice email (pay_on_phone)
}

// SoldLine is one charge the sale created.
type SoldLine struct {
	ChargeID    uuid.UUID
	ProductID   uuid.UUID
	Description string
	Quantity    int
	AmountCents int
}

// SaleResult says what the sale did.
type SaleResult struct {
	SaleID     uuid.UUID
	TotalCents int
	Settlement string
	Method     string
	InvoiceID  *uuid.UUID // paid, pay_on_phone and online
	// InvoiceReference is the invoice's reference ("2026-0042"), set with InvoiceID.
	InvoiceReference string
	Payment          string // "recorded" when paid
	CustomerID       uuid.UUID
	CustomerName     string
	Lines            []SoldLine
	// AccountUnpaidCents is the customer's unpaid account total after the sale (account only).
	AccountUnpaidCents int
}

// LineDescription is a product line's snapshot text: "Ice × 2 (bag @ $5.00)".
func LineDescription(name, unit string, qty, unitPriceCents int) string {
	return fmt.Sprintf("%s × %d (%s @ %s)", name, qty, unit, Money(unitPriceCents))
}

// LimitMessage refuses a sale that takes an account over its limit.
func LimitMessage(name string, unpaid, limit, after int) string {
	return fmt.Sprintf("%s's account is at %s of %s. This sale would make it %s.", name, Money(unpaid), Money(limit), Money(after))
}

// NotAllowedMessage refuses a sale on account for a customer who may not buy on account.
func NotAllowedMessage(name string) string {
	return fmt.Sprintf("%s cannot buy on account. Ask an admin to allow it, or take payment now.", name)
}

// cleanSale checks everything that needs no database.
func cleanSale(in *SaleInput) error {
	switch in.Settlement {
	case SettleAccount, SettlePaid, SettlePayOnPhone:
	default:
		return badRequest("settlement", "Choose how the sale is settled: on account, paid now, or pay on the phone.")
	}
	if in.CustomerUserID == uuid.Nil {
		return badRequest("customerUserId", "Choose a customer.")
	}
	if len(in.Lines) == 0 {
		return badRequest("lines", "Add at least one product.")
	}
	if len(in.Lines) > MaxLines {
		return badRequest("lines", fmt.Sprintf("A sale can have at most %d lines.", MaxLines))
	}
	for i, l := range in.Lines {
		if l.ProductID == uuid.Nil {
			return badRequest(fmt.Sprintf("lines[%d].productId", i), fmt.Sprintf("Line %d: choose a product.", i+1))
		}
		if l.Quantity < 1 || l.Quantity > MaxQuantity {
			return badRequest(fmt.Sprintf("lines[%d].quantity", i), fmt.Sprintf("Line %d: the quantity must be from 1 to %d.", i+1, MaxQuantity))
		}
	}
	in.Method = strings.TrimSpace(in.Method)
	in.Reference = strings.TrimSpace(in.Reference)
	if in.Settlement == SettlePaid {
		if in.Method != "cash" && in.Method != "check" {
			return badRequest("method", "Choose how the customer paid: cash or check.")
		}
	} else {
		in.Method = ""
		in.Reference = ""
	}
	if utf8.RuneCountInString(in.Reference) > MaxReferenceLen {
		return badRequest("reference", fmt.Sprintf("Use a reference of %d characters or fewer.", MaxReferenceLen))
	}
	if utf8.RuneCountInString(in.Note) > MaxNoteLen {
		return badRequest("note", fmt.Sprintf("The note is too long. Use %d characters or fewer.", MaxNoteLen))
	}
	return nil
}

// saleTx is what the counter sale and the online purchase write in one transaction: the
// customer lock, the priced lines, the account checks, the charges, the invoice (and its
// payment when paid at the counter) and the sales row. The feed row and the audit row stay
// with the caller, because each names a different actor.
type saleTx struct {
	customer       uuid.UUID
	lines          []SaleLine
	settlement     string     // SettleAccount | SettlePaid | SettlePayOnPhone | SettleOnline
	method         string     // cash|check, SettlePaid only
	reference      string     // SettlePaid only
	soldBy         *uuid.UUID // the staff member's town user id; nil = Superuser or customer online
	soldByIdentity *uuid.UUID // the staff member's global identity id; nil = customer online
	memo           string     // the invoice memo
	// onlineBuyer is set for an online purchase: only a product whose online_sale admits this
	// buyer (OnlineBuyer) may be sold. nil = the counter, which sells every active product.
	onlineBuyer *bool
}

// recordSaleTx writes one sale. It fills res (the id must be set by the caller).
func recordSaleTx(ctx context.Context, q *gen.Queries, tid uuid.UUID, in saleTx, res *SaleResult) error {
	// Lock the customer first: two sales on account for one customer run one after the
	// other, so the limit check sees the other sale.
	cust, e := q.LockMemberAccount(ctx, in.customer)
	if errors.Is(e, pgx.ErrNoRows) {
		return badRequest("customerUserId", "Choose a customer of this municipality.")
	}
	if e != nil {
		return e
	}
	if cust.Status != "active" {
		if in.onlineBuyer != nil && !*in.onlineBuyer {
			// A guest typed only an email: never show them the name of the account it found.
			return badRequest("email", "We cannot take a purchase for this email. Contact the harbormaster's office.")
		}
		return badRequest("customerUserId", fmt.Sprintf("%s's account is deactivated. Reactivate it first.", cust.Name))
	}
	res.CustomerName = cust.Name
	if in.settlement == SettlePayOnPhone && cust.Email == "" {
		return badRequest("settlement", "This customer has no email address, so the invoice cannot be sent. Put it on account or take payment now.")
	}

	type priced struct {
		line   SaleLine
		name   string
		glCode string
		price  int
		amount int
		desc   string
	}
	lines := make([]priced, 0, len(in.lines))
	total := 0
	for i, l := range in.lines {
		field := fmt.Sprintf("lines[%d].productId", i)
		p, e := q.GetProductGLState(ctx, l.ProductID)
		if errors.Is(e, pgx.ErrNoRows) {
			return badRequest(field, fmt.Sprintf("Line %d: choose a product from the list.", i+1))
		}
		if e != nil {
			return e
		}
		if !p.Active {
			return badRequest(field, fmt.Sprintf("Line %d: %s is not on sale.", i+1, p.Name))
		}
		if !billing.GLCodeUsable(p.GlCode, p.GlActive) {
			return badRequest(field, fmt.Sprintf("Line %d: %s has no active GL code. Ask an admin to choose one.", i+1, p.Name))
		}
		if in.onlineBuyer != nil && !OnlineBuyer(p.OnlineSale, *in.onlineBuyer) {
			if p.OnlineSale == OnlineMembers {
				return badRequest(field, fmt.Sprintf("Line %d: sign in to buy %s.", i+1, p.Name))
			}
			return badRequest(field, fmt.Sprintf("Line %d: %s is not sold online.", i+1, p.Name))
		}
		amount := int(p.PriceCents) * l.Quantity
		total += amount
		if amount > math.MaxInt32 || total > math.MaxInt32 {
			return badRequest("lines", "This sale is too large. Split it into smaller sales.")
		}
		lines = append(lines, priced{line: l, name: p.Name, glCode: p.GlCode, price: int(p.PriceCents), amount: amount,
			desc: LineDescription(p.Name, p.Unit, l.Quantity, int(p.PriceCents))})
	}
	res.TotalCents = total
	if total == 0 {
		return badRequest("lines", "This sale totals $0.00, so there is nothing to record.")
	}

	if in.settlement == SettleAccount {
		if !cust.AccountAllowed {
			return conflict("settlement", NotAllowedMessage(cust.Name))
		}
		t, e := q.AccountTotals(ctx, in.customer)
		if e != nil {
			return e
		}
		after := int(t.UnpaidCents) + total
		if cust.AccountLimitCents != nil && after > int(*cust.AccountLimitCents) {
			return conflict("settlement", LimitMessage(cust.Name, int(t.UnpaidCents), int(*cust.AccountLimitCents), after))
		}
		res.AccountUnpaidCents = after
	}

	var method *string
	if in.method != "" {
		method = &in.method
	}
	if e := q.CreateSale(ctx, gen.CreateSaleParams{
		ID: res.SaleID, TenantID: tid, HolderUserID: in.customer, SoldByUserID: pgUUID(in.soldBy),
		SoldByIdentityID: pgUUID(in.soldByIdentity), Settlement: in.settlement, Method: method,
		Reference: in.reference, TotalCents: int32(total),
	}); e != nil {
		return e
	}
	saleID := pgtype.UUID{Bytes: res.SaleID, Valid: true}
	chargeIDs := make([]uuid.UUID, 0, len(lines))
	for _, l := range lines {
		qty, price := int32(l.line.Quantity), int32(l.price)
		cid, e := q.CreateProductCharge(ctx, gen.CreateProductChargeParams{
			TenantID: tid, HolderUserID: in.customer, Description: l.desc, AmountCents: int32(l.amount),
			GlCode: l.glCode, ProductID: pgtype.UUID{Bytes: l.line.ProductID, Valid: true},
			Quantity: &qty, UnitPriceCents: &price, SaleID: saleID,
			OnAccount: in.settlement == SettleAccount, SoldByUserID: pgUUID(in.soldBy),
			SoldByIdentityID: pgUUID(in.soldByIdentity),
		})
		if e != nil {
			return e
		}
		chargeIDs = append(chargeIDs, cid)
		res.Lines = append(res.Lines, SoldLine{ChargeID: cid, ProductID: l.line.ProductID, Description: l.desc,
			Quantity: l.line.Quantity, AmountCents: l.amount})
	}

	if in.settlement != SettleAccount {
		invID, ref, e := billing.CreateInvoiceWithIdentityTx(ctx, q, tid, in.customer, chargeIDs, in.memo, in.soldBy, in.soldByIdentity)
		if e != nil {
			return e
		}
		res.InvoiceID = &invID
		res.InvoiceReference = ref
		if e := q.SetSaleInvoice(ctx, gen.SetSaleInvoiceParams{ID: res.SaleID, InvoiceID: pgtype.UUID{Bytes: invID, Valid: true}}); e != nil {
			return e
		}
		if in.settlement == SettlePaid {
			recorder := uuid.Nil
			if in.soldBy != nil {
				recorder = *in.soldBy
			}
			if e := billing.RecordInvoicePaymentTx(ctx, q, tid, invID, in.method, in.reference, recorder, 0); e != nil {
				return e
			}
			res.Payment = "recorded"
		}
	}
	return nil
}

// RecordSale records one counter sale in one transaction: the lines (product charges), the
// invoice and payment when it is paid now, the open invoice when the customer pays on the
// phone, the sales row and the audit row. The caller emails a pay_on_phone invoice after the
// commit (applications.Service.SendInvoice).
func (s *Service) RecordSale(ctx context.Context, tid uuid.UUID, actor Actor, in SaleInput) (SaleResult, error) {
	if err := cleanSale(&in); err != nil {
		return SaleResult{}, err
	}
	res := SaleResult{SaleID: uuid.New(), Settlement: in.Settlement, Method: in.Method, CustomerID: in.CustomerUserID}
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if e := recordSaleTx(ctx, q, tid, saleTx{
			customer: in.CustomerUserID, lines: in.Lines, settlement: in.Settlement, method: in.Method,
			reference: in.Reference, soldBy: actor.UserID, soldByIdentity: actor.IdentityID, memo: "Counter sale",
		}, &res); e != nil {
			return e
		}
		detailLines := make([]map[string]any, 0, len(res.Lines))
		for _, l := range res.Lines {
			detailLines = append(detailLines, map[string]any{
				"chargeId": l.ChargeID, "productId": l.ProductID, "quantity": l.Quantity, "amountCents": l.AmountCents,
			})
		}
		if e := recordSale(ctx, q, tid, actor, res, in.Settlement, in.Method, res.TotalCents); e != nil {
			return e
		}
		return audit(ctx, q, tid, actor, "sale.record", &in.CustomerUserID, map[string]any{
			"saleId": res.SaleID, "settlement": in.Settlement, "method": in.Method, "reference": in.Reference,
			"totalCents": res.TotalCents, "invoiceId": res.InvoiceID, "lines": detailLines,
		})
	})
	if pgerr.IsConstraint(err, "charges_no_active_checkout") {
		return SaleResult{}, conflict("", "The customer has an online payment in progress. Wait for it to finish, then try again.")
	}
	if err != nil {
		return SaleResult{}, err
	}
	return res, nil
}

// VoidLine voids a product line (the existing per-charge void) and audits it as
// sale.void_line. handled is false when the charge is not a product line: the caller then
// voids it the ordinary way. A billed line follows the invoice rules (its invoice is synced).
// billing.VoidChargeTx locks the invoice, then the line; the audit row is written from the
// LOCKED row. If a billing run moved the line onto an invoice in between, the whole tx runs
// again, so the locks are taken in order.
func (s *Service) VoidLine(ctx context.Context, tid, chargeID uuid.UUID, actor Actor) (handled bool, err error) {
	err = billing.RetryOnLockOrder(func() error {
		handled = false
		return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
			c, e := q.GetChargeKind(ctx, chargeID)
			if errors.Is(e, pgx.ErrNoRows) {
				return nil
			}
			if e != nil {
				return e
			}
			if c.Kind != "product" {
				return nil
			}
			handled = true
			row, voided, e := billing.VoidChargeTx(ctx, q, chargeID)
			if e != nil || !voided {
				return e
			}
			return audit(ctx, q, tid, actor, "sale.void_line", &row.HolderUserID, map[string]any{
				"chargeId": row.ID, "description": row.Description, "amountCents": row.AmountCents,
				"onAccount": row.OnAccount, "invoiceId": row.InvoiceID,
			})
		})
	})
	if pgerr.IsConstraint(err, "charges_no_active_checkout") {
		return handled, billing.ErrCheckoutPending
	}
	return handled, err
}
