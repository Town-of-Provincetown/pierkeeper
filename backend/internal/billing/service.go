// Package billing exposes the charges ledger: the per-tenant list of money owed/paid
// (permit fees, waitlist fees). The HM lists charges and records an offline payment
// (cash/check/other) or voids a charge; a boater sees their own charges + balance.
// Offline-only — no Stripe. Charges live in the tenant-scoped, RLS-forced `charges`
// table, so every method runs inside WithTenantTx.
package billing

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
)

var (
	// ErrInvalidMethod is returned when RecordPayment is given a method outside the allowed set.
	ErrInvalidMethod = errors.New("invalid payment method")
	// errChargeSettlementRace rolls back the payment row created before a guarded charge
	// update loses a race. The public per-charge endpoint preserves its historical 204 no-op.
	errChargeSettlementRace = errors.New("charge was settled concurrently")
)

type Service struct{ store *db.Store }

func NewService(store *db.Store) *Service { return &Service{store: store} }

// Charge is one ledger row: an amount owed (or already paid/void) by a holder.
type Charge struct {
	ID            uuid.UUID  `json:"id"`
	Kind          string     `json:"kind"`
	Description   string     `json:"description"`
	AmountCents   int        `json:"amountCents"`
	GLCode        string     `json:"glCode"`
	Status        string     `json:"status"`
	Method        string     `json:"method"`
	Reference     string     `json:"reference"`
	PaidAt        *time.Time `json:"paidAt"`
	PermitID      *uuid.UUID `json:"permitId"`
	ApplicationID *uuid.UUID `json:"applicationId"`
	InvoiceID     *uuid.UUID `json:"invoiceId"`
	// PaymentID is set once a line has been settled — it identifies the payment the
	// HM refunds (a payment has no direct invoice link while it is still pending).
	PaymentID *uuid.UUID `json:"paymentId"`
	// The card that paid this line (brand + last four), when a card paid it.
	CardBrand *string   `json:"cardBrand"`
	CardLast4 *string   `json:"cardLast4"`
	CreatedAt time.Time `json:"createdAt"`
	// OnAccount marks a counter sale put on the customer's account. Read by ListMine only.
	OnAccount bool `json:"onAccount"`
	// Whose charge this is: set on the admin list only, so it can say so.
	HolderUserID *uuid.UUID `json:"holderUserId"`
	HolderEmail  string     `json:"holderEmail"`
	HolderName   *string    `json:"holderName"`
}

// List returns every charge for the tenant, optionally filtered by status (nil = all).
func (s *Service) List(ctx context.Context, tid uuid.UUID, status *string) ([]Charge, error) {
	var out []Charge
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListChargesForTenant(ctx, status)
		if e != nil {
			return e
		}
		out = make([]Charge, 0, len(rows))
		for _, r := range rows {
			holder := r.HolderUserID
			out = append(out, Charge{
				ID: r.ID, Kind: r.Kind, Description: r.Description, AmountCents: int(r.AmountCents),
				GLCode: r.GlCode, Status: r.Status, Method: r.Method, Reference: r.Reference,
				PaidAt: tsPtr(r.PaidAt), PermitID: uuidPtr(r.PermitID), ApplicationID: uuidPtr(r.ApplicationID), InvoiceID: uuidPtr(r.InvoiceID),
				CardBrand: r.CardBrand, CardLast4: r.CardLast4,
				CreatedAt:    r.CreatedAt.Time,
				HolderUserID: &holder, HolderEmail: r.HolderEmail, HolderName: r.HolderName,
			})
		}
		return nil
	})
	return out, err
}

// ListMine returns the charges belonging to a single holder (the authenticated boater).
func (s *Service) ListMine(ctx context.Context, tid, holder uuid.UUID) ([]Charge, error) {
	var out []Charge
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListChargesByHolder(ctx, holder)
		if e != nil {
			return e
		}
		out = make([]Charge, 0, len(rows))
		for _, r := range rows {
			out = append(out, Charge{
				ID: r.ID, Kind: r.Kind, Description: r.Description, AmountCents: int(r.AmountCents),
				GLCode: r.GlCode, Status: r.Status, Method: r.Method, Reference: r.Reference,
				PaidAt: tsPtr(r.PaidAt), PermitID: uuidPtr(r.PermitID), ApplicationID: uuidPtr(r.ApplicationID), InvoiceID: uuidPtr(r.InvoiceID),
				CardBrand: r.CardBrand, CardLast4: r.CardLast4,
				CreatedAt: r.CreatedAt.Time, OnAccount: r.OnAccount,
			})
		}
		return nil
	})
	return out, err
}

// ListForPermitRecord returns the charges for one permit record (the read-only permit show
// page), matched by the permit id OR its source application id, plus the owed balance (Σ of
// 'owed' amounts). Either id may be nil (the application phase passes permitID=nil). Returns
// an empty slice + 0 when both are nil.
func (s *Service) ListForPermitRecord(ctx context.Context, tid uuid.UUID, permitID, applicationID *uuid.UUID) ([]Charge, int, error) {
	if permitID == nil && applicationID == nil {
		return []Charge{}, 0, nil
	}
	var out []Charge
	var balance int
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListChargesForPermitRecord(ctx, gen.ListChargesForPermitRecordParams{
			PermitID: pgUUID(permitID), ApplicationID: pgUUID(applicationID),
		})
		if e != nil {
			return e
		}
		out = make([]Charge, 0, len(rows))
		balance = 0
		for _, r := range rows {
			if r.Status == "owed" {
				balance += int(r.AmountCents)
			}
			out = append(out, Charge{
				ID: r.ID, Kind: r.Kind, Description: r.Description, AmountCents: int(r.AmountCents),
				GLCode: r.GlCode, Status: r.Status, Method: r.Method, Reference: r.Reference,
				PaidAt: tsPtr(r.PaidAt), PermitID: uuidPtr(r.PermitID), ApplicationID: uuidPtr(r.ApplicationID), InvoiceID: uuidPtr(r.InvoiceID),
				CardBrand: r.CardBrand, CardLast4: r.CardLast4,
				CreatedAt: r.CreatedAt.Time,
			})
		}
		return nil
	})
	return out, balance, err
}

// RecordPayment marks an owed charge as paid offline (cash/check/other): a
// single-charge payments row, the stamped charge (+payment_id), and the charge's
// invoice synced. Unknown or already-settled charges stay a silent no-op (the
// endpoint's historical 204 semantics — never a 500 on a stale click).
func (s *Service) RecordPayment(ctx context.Context, tid, id uuid.UUID, method, reference string, adminID uuid.UUID) error {
	switch method {
	case "cash", "check", "other":
	default:
		return ErrInvalidMethod
	}
	err := RetryOnLockOrder(func() error {
		return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
			locked, e := lockChargeInvoice(ctx, q, id)
			if e != nil {
				return e
			}
			c, e := q.GetChargeForPayment(ctx, id)
			if errors.Is(e, pgx.ErrNoRows) {
				return nil // unknown id: preserve the guarded-update no-op
			}
			if e != nil {
				return e
			}
			if uuidOr(c.InvoiceID) != locked {
				return ErrLockOrderChanged
			}
			if c.Status != "owed" {
				return nil
			}
			payID, e := q.CreatePayment(ctx, gen.CreatePaymentParams{
				TenantID: tid, HolderUserID: c.HolderUserID, AmountCents: c.AmountCents,
				Method: method, Reference: reference, RecordedBy: pgUUID(&adminID),
				RecordedByIdentityID: pgUUID(feed.CtxIdentityID(ctx)),
			})
			if e != nil {
				return e
			}
			updated, e := q.RecordChargePayment(ctx, gen.RecordChargePaymentParams{
				ID: id, Method: method, Reference: reference, RecordedBy: pgUUID(&adminID),
				RecordedByIdentityID: pgUUID(feed.CtxIdentityID(ctx)), PaymentID: pgUUID(&payID),
			})
			if e != nil {
				return e
			}
			if updated != 1 {
				return errChargeSettlementRace
			}
			if e := recordOfflinePayment(ctx, q, tid, c.HolderUserID, uuidOr(c.InvoiceID), adminID, int(c.AmountCents), method, false); e != nil {
				return e
			}
			return SyncInvoiceStatusTx(ctx, q, uuidOr(c.InvoiceID))
		})
	})
	if errors.Is(err, errChargeSettlementRace) {
		return nil
	}
	if pgerr.IsConstraint(err, "charges_no_active_checkout") {
		return ErrCheckoutPending
	}
	return err
}

// Void cancels an owed charge (guarded to status='owed') and syncs its invoice. by is the
// admin's membership (uuid.Nil for a platform super-admin with no membership here).
func (s *Service) Void(ctx context.Context, tid, id, by uuid.UUID) error {
	err := RetryOnLockOrder(func() error {
		return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
			row, voided, e := VoidChargeTx(ctx, q, id)
			if e != nil || !voided {
				return e
			}
			return recordChargeVoided(ctx, q, tid, row, by)
		})
	})
	if pgerr.IsConstraint(err, "charges_no_active_checkout") {
		return ErrCheckoutPending
	}
	return err
}

// ErrLockOrderChanged: a charge moved onto an invoice (a billing run) between the unlocked
// read of its invoice and the line lock. The line must be locked AFTER its invoice (every
// payment path takes invoice, then lines), so the caller rolls the tx back and runs it again
// (RetryOnLockOrder); the next run locks the new invoice first.
var ErrLockOrderChanged = errors.New("the charge moved onto an invoice; run again")

// RetryOnLockOrder runs a whole transaction again (up to 3 times) when it ended with
// ErrLockOrderChanged.
func RetryOnLockOrder(run func() error) error {
	var err error
	for range 3 {
		if err = run(); !errors.Is(err, ErrLockOrderChanged) {
			return err
		}
	}
	return err
}

// VoidedCharge is the locked row a void acted on, for the caller's audit record.
type VoidedCharge struct {
	ID           uuid.UUID
	Kind         string
	Description  string
	AmountCents  int
	HolderUserID uuid.UUID
	InvoiceID    *uuid.UUID
	OnAccount    bool
}

// VoidChargeTx voids one owed charge inside the CALLER'S tenant tx and syncs its invoice. It
// locks the charge's invoice, then the charge, and returns the locked row and whether it voided
// it (false for an unknown or already-settled charge). When the charge moved onto another
// invoice between the two, it returns ErrLockOrderChanged: run the tx again (RetryOnLockOrder).
// The caller maps the charges_no_active_checkout violation (pgerr) to ErrCheckoutPending.
func VoidChargeTx(ctx context.Context, q *gen.Queries, id uuid.UUID) (VoidedCharge, bool, error) {
	locked, e := lockChargeInvoice(ctx, q, id)
	if e != nil {
		return VoidedCharge{}, false, e
	}
	c, e := q.GetChargeForPayment(ctx, id)
	if errors.Is(e, pgx.ErrNoRows) {
		return VoidedCharge{}, false, nil
	}
	if e != nil {
		return VoidedCharge{}, false, e
	}
	if uuidOr(c.InvoiceID) != locked {
		return VoidedCharge{}, false, ErrLockOrderChanged
	}
	row := VoidedCharge{ID: c.ID, Kind: c.Kind, Description: c.Description, AmountCents: int(c.AmountCents),
		HolderUserID: c.HolderUserID, InvoiceID: uuidPtr(c.InvoiceID), OnAccount: c.OnAccount}
	if c.Status != "owed" {
		return row, false, nil
	}
	if e := q.VoidCharge(ctx, id); e != nil {
		return row, false, e
	}
	return row, true, SyncInvoiceStatusTx(ctx, q, uuidOr(c.InvoiceID))
}

// lockChargeInvoice locks the invoice a charge is on, BEFORE the charge. Every payment path
// takes invoice then lines (settlement, invoice-level payment); a per-charge path that took
// the line first could deadlock against them. An unknown charge or one with no invoice locks
// nothing, and the caller's own read decides what to do. It returns the invoice it locked
// (uuid.Nil for none), so the caller can check the locked line is still on it.
func lockChargeInvoice(ctx context.Context, q *gen.Queries, chargeID uuid.UUID) (uuid.UUID, error) {
	inv, e := q.GetChargeInvoice(ctx, chargeID)
	if errors.Is(e, pgx.ErrNoRows) || (e == nil && !inv.Valid) {
		return uuid.Nil, nil
	}
	if e != nil {
		return uuid.Nil, e
	}
	id := uuid.UUID(inv.Bytes)
	_, e = q.GetInvoiceForCheckout(ctx, id)
	if errors.Is(e, pgx.ErrNoRows) {
		return uuid.Nil, nil
	}
	return id, e
}

// uuidOr unwraps a nullable pg uuid to uuid.Nil when absent.
func uuidOr(u pgtype.UUID) uuid.UUID {
	if !u.Valid {
		return uuid.Nil
	}
	return uuid.UUID(u.Bytes)
}

// --- helpers ---

func pgUUID(p *uuid.UUID) pgtype.UUID {
	if p == nil || *p == uuid.Nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: *p, Valid: true}
}

func uuidPtr(u pgtype.UUID) *uuid.UUID {
	if !u.Valid {
		return nil
	}
	id := uuid.UUID(u.Bytes)
	return &id
}

func tsPtr(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time
	return &v
}
