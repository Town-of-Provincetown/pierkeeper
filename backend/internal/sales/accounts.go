package sales

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
)

// AccountLine is one unbilled account purchase.
type AccountLine struct {
	ID             uuid.UUID
	Description    string
	AmountCents    int
	Quantity       int
	UnitPriceCents int
	ProductID      *uuid.UUID
	SaleID         *uuid.UUID
	CreatedAt      time.Time
}

// Account is a customer's account: whether they may buy on account, the limit, and what they
// owe on it. Unbilled = purchases not on an invoice yet; unpaid = every owed account purchase,
// billed or not (the limit counts this).
type Account struct {
	Allowed       bool
	LimitCents    *int
	UnbilledCents int
	UnbilledCount int
	UnpaidCents   int
	Lines         []AccountLine
	// DueCents and OpenInvoiceCount are set by MyAccount only: what the person owes now, on
	// every kind of charge (permits, products, manual invoices), and on how many invoices.
	DueCents         int
	OpenInvoiceCount int
}

func loadAccount(ctx context.Context, q *gen.Queries, member uuid.UUID) (Account, error) {
	t, err := q.AccountTotals(ctx, member)
	if err != nil {
		return Account{}, err
	}
	rows, err := q.ListUnbilledAccountLines(ctx, member)
	if err != nil {
		return Account{}, err
	}
	a := Account{UnbilledCents: int(t.UnbilledCents), UnbilledCount: int(t.UnbilledCount), UnpaidCents: int(t.UnpaidCents), Lines: []AccountLine{}}
	for _, r := range rows {
		l := AccountLine{ID: r.ID, Description: r.Description, AmountCents: int(r.AmountCents),
			ProductID: uuidPtr(r.ProductID), SaleID: uuidPtr(r.SaleID), CreatedAt: r.CreatedAt.Time}
		if r.Quantity != nil {
			l.Quantity = int(*r.Quantity)
		}
		if r.UnitPriceCents != nil {
			l.UnitPriceCents = int(*r.UnitPriceCents)
		}
		a.Lines = append(a.Lines, l)
	}
	return a, nil
}

// GetAccount reads a member's account (admin). Unknown member → 404.
func (s *Service) GetAccount(ctx context.Context, tid, member uuid.UUID) (Account, error) {
	var out Account
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		m, e := q.GetMemberAccount(ctx, member)
		if errors.Is(e, pgx.ErrNoRows) {
			return notFound("This customer does not exist. Reload the page.")
		}
		if e != nil {
			return e
		}
		out, e = loadAccount(ctx, q, member)
		out.Allowed, out.LimitCents = m.AccountAllowed, intPtr(m.AccountLimitCents)
		return e
	})
	return out, err
}

// MyAccount reads the signed-in customer's own account: what is due now on every invoice, and
// the account purchases not billed yet (no GL codes).
func (s *Service) MyAccount(ctx context.Context, tid, holder uuid.UUID) (Account, error) {
	var out Account
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var e error
		if out, e = loadAccount(ctx, q, holder); e != nil {
			return e
		}
		m, e := q.GetMemberAccount(ctx, holder)
		if e != nil {
			return e
		}
		out.Allowed, out.LimitCents = m.AccountAllowed, intPtr(m.AccountLimitCents)
		d, e := q.HolderDueTotals(ctx, holder)
		out.DueCents, out.OpenInvoiceCount = int(d.DueCents), int(d.OpenInvoiceCount)
		return e
	})
	return out, err
}

// SetAccount allows or stops buying on account and sets the limit (nil = no limit). A lower
// limit does not touch purchases already made; it only refuses the next sale over it.
func (s *Service) SetAccount(ctx context.Context, tid, member uuid.UUID, actor Actor, allowed bool, limitCents *int) (Account, error) {
	if err := checkLimit(limitCents); err != nil {
		return Account{}, err
	}
	var out Account
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if e := SetAccountTx(ctx, q, tid, member, actor, allowed, limitCents); e != nil {
			return e
		}
		var e error
		out, e = loadAccount(ctx, q, member)
		out.Allowed, out.LimitCents = allowed, limitCents
		return e
	})
	return out, err
}

func checkLimit(limitCents *int) error {
	if limitCents != nil && *limitCents < 0 {
		return badRequest("limitCents", "The limit cannot be negative.")
	}
	if limitCents != nil && *limitCents > 100_000_000 {
		return badRequest("limitCents", "The limit is too high. Use $1,000,000.00 or less.")
	}
	return nil
}

// SetAccountTx is SetAccount inside the caller's tenant transaction: it validates the limit,
// locks and updates the customer's account settings, and writes the audit row (member.account)
// and its Logbook row. A person created in the same transaction uses it too.
func SetAccountTx(ctx context.Context, q *gen.Queries, tid, member uuid.UUID, actor Actor, allowed bool, limitCents *int) error {
	if err := checkLimit(limitCents); err != nil {
		return err
	}
	m, e := q.LockMemberAccount(ctx, member)
	if errors.Is(e, pgx.ErrNoRows) {
		return notFound("This customer does not exist. Reload the page.")
	}
	if e != nil {
		return e
	}
	if e := q.SetMemberAccount(ctx, gen.SetMemberAccountParams{ID: member, Allowed: allowed, LimitCents: int32Ptr(limitCents)}); e != nil {
		return e
	}
	return audit(ctx, q, tid, actor, "member.account", &member, map[string]any{
		"from": map[string]any{"allowed": m.AccountAllowed, "limitCents": intPtr(m.AccountLimitCents)},
		"to":   map[string]any{"allowed": allowed, "limitCents": limitCents},
	})
}

// BillAccountsInput controls which unbilled account purchases a billing run includes.
type BillAccountsInput struct {
	ThroughDay     time.Time
	Location       *time.Location
	DryRun         bool
	ChargeIDs      *[]uuid.UUID // nil = all matching; non-nil empty = 400
	CustomerUserID *uuid.UUID   // optional filter to one customer
}

// BillItem is one unbilled account purchase included in a dry-run preview.
type BillItem struct {
	ChargeID       uuid.UUID
	CustomerUserID uuid.UUID
	CustomerName   string
	Description    string
	AmountCents    int
	CreatedAt      time.Time
}

// BillResult says what a billing run did (or, for a dry run, would do).
type BillResult struct {
	InvoiceIDs []uuid.UUID // empty on a dry run
	Items      []BillItem  // populated on a dry run; empty on a billing run
	Invoices   int
	Customers  int
	TotalCents int
	// ToEmail lists the invoices whose holder has an email. The caller sends only these.
	ToEmail []uuid.UUID
	// NotEmailed counts the invoices of a customer with no email address.
	NotEmailed int
}

// cleanBillAccountsInput checks and normalizes bill-account filters before opening a transaction.
func cleanBillAccountsInput(in *BillAccountsInput) ([]uuid.UUID, error) {
	if in.Location == nil {
		in.Location = time.UTC
	}
	if in.CustomerUserID != nil && *in.CustomerUserID == uuid.Nil {
		return nil, badRequest("customerUserId", "Choose a valid customer.")
	}
	if in.ChargeIDs == nil {
		return nil, nil
	}
	if len(*in.ChargeIDs) == 0 {
		return nil, badRequest("chargeIds", "Choose at least one purchase to bill.")
	}
	seen := make(map[uuid.UUID]struct{}, len(*in.ChargeIDs))
	ids := make([]uuid.UUID, 0, len(*in.ChargeIDs))
	for _, id := range *in.ChargeIDs {
		if id == uuid.Nil {
			return nil, badRequest("chargeIds", "Every selected purchase id must be valid.")
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids, nil
}

// BillAccounts creates ONE invoice per customer for unbilled account purchases made before the
// end of throughDay (optionally filtered to ChargeIDs and/or CustomerUserID). throughDay is a
// calendar day in Location (its year, month and day are read; nil Location = UTC): lines with
// created_at < the next day's 00:00 in Location are billed. A second run finds nothing new.
// DryRun counts and lists matching items with a read that takes no lock and writes nothing.
// The caller emails each invoice after the commit.
func (s *Service) BillAccounts(ctx context.Context, tid uuid.UUID, actor Actor, in BillAccountsInput) (BillResult, error) {
	chargeIDs, err := cleanBillAccountsInput(&in)
	if err != nil {
		return BillResult{}, err
	}
	loc := in.Location
	day := time.Date(in.ThroughDay.Year(), in.ThroughDay.Month(), in.ThroughDay.Day(), 0, 0, 0, 0, loc)
	before := day.AddDate(0, 0, 1)
	res := BillResult{InvoiceIDs: []uuid.UUID{}, Items: []BillItem{}, ToEmail: []uuid.UUID{}}
	if in.DryRun {
		err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
			if in.CustomerUserID != nil {
				if _, e := q.GetMemberAccount(ctx, *in.CustomerUserID); errors.Is(e, pgx.ErrNoRows) {
					return badRequest("customerUserId", "Choose a customer of this municipality.")
				} else if e != nil {
					return e
				}
			}
			rows, e := q.ListUnbilledAccountLinesThroughForRead(ctx, gen.ListUnbilledAccountLinesThroughForReadParams{
				Before:         pgTime(before),
				CustomerUserID: pgUUID(in.CustomerUserID),
				ChargeIds:      chargeIDs,
			})
			if e != nil {
				return e
			}
			seen := map[uuid.UUID]bool{}
			for _, r := range rows {
				seen[r.HolderUserID] = true
				res.TotalCents += int(r.AmountCents)
				res.Items = append(res.Items, BillItem{
					ChargeID:       r.ID,
					CustomerUserID: r.HolderUserID,
					CustomerName:   r.CustomerName,
					Description:    r.Description,
					AmountCents:    int(r.AmountCents),
					CreatedAt:      r.CreatedAt.Time,
				})
			}
			res.Customers, res.Invoices = len(seen), len(seen)
			return nil
		})
		return res, err
	}
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if in.CustomerUserID != nil {
			if _, e := q.GetMemberAccount(ctx, *in.CustomerUserID); errors.Is(e, pgx.ErrNoRows) {
				return badRequest("customerUserId", "Choose a customer of this municipality.")
			} else if e != nil {
				return e
			}
		}
		rows, e := q.ListUnbilledAccountLinesThrough(ctx, gen.ListUnbilledAccountLinesThroughParams{
			Before:         pgTime(before),
			CustomerUserID: pgUUID(in.CustomerUserID),
			ChargeIds:      chargeIDs,
		})
		if e != nil {
			return e
		}
		order := []uuid.UUID{}
		byHolder := map[uuid.UUID][]uuid.UUID{}
		for _, r := range rows {
			if _, ok := byHolder[r.HolderUserID]; !ok {
				order = append(order, r.HolderUserID)
			}
			byHolder[r.HolderUserID] = append(byHolder[r.HolderUserID], r.ID)
			res.TotalCents += int(r.AmountCents)
		}
		res.Customers, res.Invoices = len(order), len(order)
		if len(order) == 0 {
			return nil
		}
		memo := "Account purchases through " + day.Format("Jan 2, 2006")
		customerName := ""
		for _, holder := range order {
			id, _, e := billing.CreateInvoiceWithIdentityTx(ctx, q, tid, holder, byHolder[holder], memo, actor.UserID, actor.IdentityID)
			if e != nil {
				return e
			}
			res.InvoiceIDs = append(res.InvoiceIDs, id)
			m, e := q.GetMemberAccount(ctx, holder)
			if e != nil {
				return e
			}
			if in.CustomerUserID != nil && holder == *in.CustomerUserID {
				customerName = m.Name
			}
			if m.Email == "" {
				res.NotEmailed++
			} else {
				res.ToEmail = append(res.ToEmail, id)
			}
		}
		if e := recordAccountsBilled(ctx, q, tid, actor, res, day.Format("Jan 2, 2006"), in.CustomerUserID, customerName); e != nil {
			return e
		}
		auditDetail := map[string]any{
			"throughDate": day.Format("2006-01-02"), "timeZone": loc.String(), "invoices": res.Invoices, "customers": res.Customers,
			"totalCents": res.TotalCents, "invoiceIds": res.InvoiceIDs,
		}
		if in.CustomerUserID != nil {
			auditDetail["customerUserId"] = *in.CustomerUserID
		}
		if len(chargeIDs) > 0 {
			auditDetail["chargeIds"] = chargeIDs
		}
		return audit(ctx, q, tid, actor, "sale.bill_accounts", in.CustomerUserID, auditDetail)
	})
	if pgerr.IsConstraint(err, "charges_no_active_checkout") {
		return BillResult{}, conflict("", "A customer has an online payment in progress. Wait for it to finish, then bill the accounts again.")
	}
	if err != nil {
		return BillResult{}, err
	}
	return res, nil
}
