package sales

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
)

// The shop: products a person buys online from the harbor's home page. A purchase is an
// ordinary sale (settlement online, or account) that the person then pays through the invoice.

// How an online purchase is settled (PurchaseRequest.settlement).
const (
	PurchasePayNow  = "pay_now" // an open invoice the person pays in place
	PurchaseAccount = "account" // on the member's account (the counter rules)
)

// PurchaseTokenTTL is how long a guest's purchase token opens its invoice, and how long an
// unpaid online purchase keeps its invoice open before the sweep voids it.
const PurchaseTokenTTL = 2 * time.Hour

// ShopProduct is what a person may buy online. No GL code.
type ShopProduct struct {
	ID         uuid.UUID
	Name       string
	Unit       string
	PriceCents int
	Buyers     string // OnlineMembers | OnlineAnyone
}

// OnlineBuyer says whether a product's online_sale lets this buyer buy it. Pure.
func OnlineBuyer(onlineSale string, signedIn bool) bool {
	switch onlineSale {
	case OnlineAnyone:
		return true
	case OnlineMembers:
		return signedIn
	}
	return false
}

// ListShopProducts returns the products sold online: active, a usable GL code, online_sale
// not off. The caller is a tenant host; no sign-in is needed.
func (s *Service) ListShopProducts(ctx context.Context, tid uuid.UUID) ([]ShopProduct, error) {
	out := []ShopProduct{}
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListShopProducts(ctx)
		if e != nil {
			return e
		}
		for _, r := range rows {
			if !billing.GLCodeUsable(r.GlCode, r.GlActive) {
				continue
			}
			out = append(out, ShopProduct{ID: r.ID, Name: r.Name, Unit: r.Unit, PriceCents: int(r.PriceCents), Buyers: r.OnlineSale})
		}
		return nil
	})
	return out, err
}

// PurchaseInput is one online purchase.
type PurchaseInput struct {
	Buyer      uuid.UUID // the membership (a guest's unclaimed one too)
	SignedIn   bool      // false for a guest: only OnlineAnyone products, pay_now only
	Lines      []SaleLine
	Settlement string // PurchasePayNow | PurchaseAccount
}

// RecordGuestAccount writes the account-created feed row for a membership the shop made for a
// guest. The account is minted in its own transaction (auth.GetOrCreateMembershipCreated), so
// its row has its own too: a purchase refused later must not take the row with it.
func (s *Service) RecordGuestAccount(ctx context.Context, tid, member uuid.UUID) error {
	return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		return recordAccountCreatedOnline(ctx, q, tid, member)
	})
}

// PurchaseResult says what the purchase did. Token is a guest's raw purchase token ("" for a
// member); it is never stored.
type PurchaseResult struct {
	SaleResult
	Token        string
	TokenExpires time.Time
}

// CheckPurchaseLines checks the lines with no database: at least one, at most MaxLines, each
// with a product and a quantity from 1 to MaxQuantity. The handler runs it BEFORE it mints a
// guest's account, so a refused body makes no account.
func CheckPurchaseLines(lines []SaleLine) error {
	if len(lines) == 0 {
		return badRequest("lines", "Choose at least one product.")
	}
	if len(lines) > MaxLines {
		return badRequest("lines", fmt.Sprintf("A purchase can have at most %d lines.", MaxLines))
	}
	for i, l := range lines {
		if l.ProductID == uuid.Nil {
			return badRequest(fmt.Sprintf("lines[%d].productId", i), fmt.Sprintf("Line %d: choose a product.", i+1))
		}
		if l.Quantity < 1 || l.Quantity > MaxQuantity {
			return badRequest(fmt.Sprintf("lines[%d].quantity", i), fmt.Sprintf("Line %d: the quantity must be from 1 to %d.", i+1, MaxQuantity))
		}
	}
	return nil
}

// cleanPurchase checks everything that needs no database.
func cleanPurchase(in *PurchaseInput) error {
	switch in.Settlement {
	case PurchasePayNow, PurchaseAccount:
	default:
		return badRequest("settlement", "Choose to pay now or to put it on your account.")
	}
	if in.Buyer == uuid.Nil {
		return badRequest("customerUserId", "Choose a customer.")
	}
	if !in.SignedIn && in.Settlement == PurchaseAccount {
		return badRequest("settlement", "Sign in to put a purchase on your account.")
	}
	return CheckPurchaseLines(in.Lines)
}

// RecordOnlinePurchase records one online purchase in one transaction: the lines, the open
// invoice (pay now) or the account lines, the sales row (settlement online or account, no
// seller), a guest's purchase token, and the feed row. The caller pays the invoice next.
func (s *Service) RecordOnlinePurchase(ctx context.Context, tid uuid.UUID, in PurchaseInput) (PurchaseResult, error) {
	if err := cleanPurchase(&in); err != nil {
		return PurchaseResult{}, err
	}
	settlement := SettleOnline
	if in.Settlement == PurchaseAccount {
		settlement = SettleAccount
	}
	res := PurchaseResult{SaleID: uuid.New(), Settlement: settlement, CustomerID: in.Buyer}
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		signedIn := in.SignedIn
		if e := recordSaleTx(ctx, q, tid, saleTx{
			customer: in.Buyer, lines: in.Lines, settlement: settlement, memo: "Online purchase", onlineBuyer: &signedIn,
		}, &res.SaleResult); e != nil {
			return e
		}
		if !in.SignedIn && res.InvoiceID != nil {
			raw, e := auth.NewToken()
			if e != nil {
				return e
			}
			res.Token = raw
			res.TokenExpires = time.Now().UTC().Add(PurchaseTokenTTL)
			if e := q.InsertPurchaseToken(ctx, gen.InsertPurchaseTokenParams{
				TenantID: tid, InvoiceID: *res.InvoiceID, HolderUserID: in.Buyer,
				TokenHash: auth.HashToken(raw), ExpiresAt: pgTime(res.TokenExpires),
			}); e != nil {
				return e
			}
		}
		return recordPurchase(ctx, q, tid, res.SaleResult)
	})
	if pgerr.IsConstraint(err, "charges_no_active_checkout") {
		return PurchaseResult{}, conflict("", "You have an online payment in progress. Wait for it to finish, then try again.")
	}
	if err != nil {
		return PurchaseResult{}, err
	}
	return res, nil
}

// abandonedCutoff is the moment before which an unpaid online purchase counts as abandoned.
func abandonedCutoff(now time.Time) time.Time { return now.Add(-PurchaseTokenTTL) }

// SweepAbandonedPurchases voids every online purchase still open after 2 hours that no payment
// ever touched and that has no checkout pending, and deletes its tokens. A purchase that a
// payment touched (a part-payment, a bank payment the bank returned) owes real money: the
// sweep leaves it to the harbormaster. Idempotent. Returns how
// many it voided. A purchase with a pending checkout is left alone: Stripe expires the
// session, the webhook fails the attempt, and the next sweep voids it.
func (s *Service) SweepAbandonedPurchases(ctx context.Context, tid uuid.UUID, now time.Time) (int, error) {
	var candidates []gen.ListAbandonedOnlinePurchasesRow
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var e error
		candidates, e = q.ListAbandonedOnlinePurchases(ctx, pgTime(abandonedCutoff(now)))
		return e
	})
	if err != nil {
		return 0, err
	}
	voided := 0
	for _, c := range candidates {
		invoiceID := c.InvoiceID
		var done bool
		err := billing.RetryOnLockOrder(func() error {
			done = false
			return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
				// Lock the invoice first (the lock order every payment path takes), then check
				// again: a payment recorded since the list must not be undone by the sweep.
				inv, e := q.GetInvoiceForCheckout(ctx, invoiceID)
				if errors.Is(e, pgx.ErrNoRows) {
					return nil
				}
				if e != nil || inv.Status != "open" {
					return e
				}
				invUUID := pgtype.UUID{Bytes: invoiceID, Valid: true}
				pending, e := q.InvoiceHasPendingCheckout(ctx, invUUID)
				if e != nil || pending {
					return e
				}
				touched, e := q.InvoiceTouchedByPayment(ctx, invUUID)
				if e != nil || touched {
					return e
				}
				lines, e := q.ListChargesForSale(ctx, pgtype.UUID{Bytes: c.SaleID, Valid: true})
				if e != nil {
					return e
				}
				any := false
				for _, l := range lines {
					if l.Status != "owed" {
						continue
					}
					if _, v, e := billing.VoidChargeTx(ctx, q, l.ID); e != nil {
						return e
					} else if v {
						any = true
					}
				}
				if !any {
					return nil
				}
				if e := billing.SyncInvoiceStatusTx(ctx, q, invoiceID); e != nil {
					return e
				}
				if e := q.DeletePurchaseTokensForInvoice(ctx, invoiceID); e != nil {
					return e
				}
				done = true
				return recordPurchaseAbandoned(ctx, q, tid, c.HolderUserID, invoiceID, int(c.TotalCents))
			})
		})
		if err != nil {
			return voided, fmt.Errorf("sweep purchase %s: %w", c.SaleID, err)
		}
		if done {
			voided++
		}
	}
	return voided, nil
}

// SweepAllAbandonedPurchases runs the sweep for every tenant. Best-effort: a failure is logged.
func (s *Service) SweepAllAbandonedPurchases(ctx context.Context) {
	tenants, err := s.store.Queries().ListTenants(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "abandoned-purchase sweep: list tenants", "err", err)
		return
	}
	for _, t := range tenants {
		if _, err := s.SweepAbandonedPurchases(ctx, t.ID, time.Now().UTC()); err != nil && !errors.Is(err, context.Canceled) {
			slog.ErrorContext(ctx, "abandoned-purchase sweep: tenant", "detail", fmt.Sprintf("abandoned-purchase sweep: tenant %s", t.ID), "err", err)
		}
	}
}
