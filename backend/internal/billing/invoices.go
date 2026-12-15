package billing

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
)

var (
	// ErrInvoiceNotFound: unknown invoice id in this tenant (→ 404).
	ErrInvoiceNotFound = errors.New("invoice not found")
	// ErrNoOwedLines: record-payment on an invoice with nothing owed (→ 409).
	ErrNoOwedLines = errors.New("invoice has no owed lines")
	// ErrInvoiceHasPayments: void on an invoice with a paid line (→ 409; refund is slice 3).
	ErrInvoiceHasPayments = errors.New("invoice has paid lines")
	// ErrBadInvoiceInput: manual-invoice validation failure (→ 400).
	ErrBadInvoiceInput = errors.New("invalid invoice input")
	// ErrCheckoutPending: a hosted Checkout has fixed this invoice's amount, so a
	// competing offline payment/void must wait or cancel it first (→ 409).
	ErrCheckoutPending = errors.New("invoice has an active checkout")
)

// Invoice is the presentment grouping of charges. Reference is the display number
// ("2026-0042" — the applicationReference pattern); the UUID stays the routing key.
type Invoice struct {
	ID           uuid.UUID        `json:"id"`
	Number       int              `json:"number"`
	Reference    string           `json:"reference"`
	Status       string           `json:"status"`
	Memo         string           `json:"memo"`
	IssuedAt     time.Time        `json:"issuedAt"`
	PaidAt       *time.Time       `json:"paidAt"`
	HolderUserID uuid.UUID        `json:"holderUserId"`
	HolderEmail  string           `json:"holderEmail"`
	HolderName   *string          `json:"holderName"`
	TotalCents   int              `json:"totalCents"`
	BalanceCents int              `json:"balanceCents"`
	Charges      []Charge         `json:"charges"` // populated on detail reads
	Payments     []InvoicePayment `json:"payments"`
}

// InvoicePayment is a payment-scoped refund summary. Coverage deliberately includes
// every charge/invoice the payment owns, since one payment may span several invoices.
type InvoicePayment struct {
	ID                  uuid.UUID
	AmountCents         int
	Method              string
	Status              string
	Reference           string
	RefundStatus        string
	RefundedAmountCents int
	CardBrand           *string
	CardLast4           *string
	// CreatedAt is when the payment started (a clearing bank payment's "started" date).
	// ACHFailedAt is when the bank returned a bank payment; nil otherwise.
	CreatedAt   time.Time
	ACHFailedAt *time.Time
	Charges     []PaymentCoverageCharge
}

type PaymentCoverageCharge struct {
	ID               uuid.UUID
	InvoiceID        uuid.UUID
	InvoiceReference string
	Description      string
	AmountCents      int
	Status           string
}

// ManualLine is one HM-entered ad-hoc invoice line (becomes a kind='manual' charge).
type ManualLine struct {
	Description string
	AmountCents int
	GLCodeID    uuid.UUID
}

// InvoiceReference renders the human-readable per-tenant invoice number as
// "{issued_year}-{NNNN}". The sequence does NOT reset per year.
func InvoiceReference(issuedAt time.Time, n int) string {
	return fmt.Sprintf("%d-%04d", issuedAt.Year(), n)
}

// invoiceStatusFor derives the stored invoice status from its line statuses:
// all-void → void; any owed → open; otherwise any paid → paid (including a mixed
// paid/refunded invoice); otherwise refunded → refunded. Anything else is open.
// StatusForLines describes a set of charge statuses with the SAME precedence an invoice
// uses. Exported so anything that SHOWS a set of charges — the permit page — cannot
// describe them differently from the ledger. A permit page that called a refunded fee
// "Paid up" is exactly what happens when this rule gets written twice.
//
// It returns "open" for an empty set, because an invoice with no lines is open. A caller
// showing a record that has never been billed should handle empty itself: there, no
// charges means "not billed yet", not "open".
func StatusForLines(lineStatuses []string) string { return invoiceStatusFor(lineStatuses) }

func invoiceStatusFor(lineStatuses []string) string {
	if len(lineStatuses) == 0 {
		return "open"
	}
	owed, paid, refunded, void := 0, 0, 0, 0
	for _, s := range lineStatuses {
		switch s {
		case "owed":
			owed++
		case "paid":
			paid++
		case "refunded":
			refunded++
		case "void":
			void++
		}
	}
	switch {
	case void == len(lineStatuses):
		return "void"
	case owed > 0:
		return "open"
	case paid > 0:
		return "paid"
	case refunded > 0:
		return "refunded"
	default:
		return "open"
	}
}

// CreateInvoiceTx creates one invoice wrapping the given (already-inserted) charges,
// inside the CALLER'S tenant tx — the lifecycle raise sites (grant/renewal/waitlist)
// and the manual-invoice flow both go through here so numbering lives in one place.
// createdBy nil = system-generated. Returns the invoice id + display reference.
func CreateInvoiceTx(ctx context.Context, q *gen.Queries, tenantID, holderID uuid.UUID, chargeIDs []uuid.UUID, memo string, createdBy *uuid.UUID) (uuid.UUID, string, error) {
	return CreateInvoiceWithIdentityTx(ctx, q, tenantID, holderID, chargeIDs, memo, createdBy, nil)
}

// CreateInvoiceWithIdentityTx is CreateInvoiceTx with an optional global identity id for
// staff-initiated invoices (including a Superuser without a town user row).
func CreateInvoiceWithIdentityTx(ctx context.Context, q *gen.Queries, tenantID, holderID uuid.UUID, chargeIDs []uuid.UUID, memo string, createdBy, createdByIdentity *uuid.UUID) (uuid.UUID, string, error) {
	n, err := q.NextInvoiceNumber(ctx)
	if err != nil {
		return uuid.Nil, "", err
	}
	row, err := q.CreateInvoice(ctx, gen.CreateInvoiceParams{
		TenantID: tenantID, InvoiceNumber: n, HolderUserID: holderID,
		Memo: memo, CreatedByUserID: pgUUID(createdBy), CreatedByIdentityID: pgUUID(createdByIdentity),
	})
	if err != nil {
		return uuid.Nil, "", err
	}
	for _, cid := range chargeIDs {
		if err := q.AttachChargeToInvoice(ctx, gen.AttachChargeToInvoiceParams{
			ID: cid, InvoiceID: pgUUID(&row.ID),
		}); err != nil {
			return uuid.Nil, "", err
		}
	}
	if err := recordInvoiceCreated(ctx, q, tenantID, row.ID, createdBy, createdByIdentity); err != nil {
		return uuid.Nil, "", err
	}
	return row.ID, InvoiceReference(row.IssuedAt.Time, int(row.InvoiceNumber)), nil
}

// SyncInvoiceStatusTx recomputes + stores an invoice's status from its lines. Safe to
// call with uuid.Nil (no-op — e.g. a charge that never got an invoice). Runs in the
// caller's tx; exported for the applications lifecycle (void paths).
func SyncInvoiceStatusTx(ctx context.Context, q *gen.Queries, invoiceID uuid.UUID) error {
	if invoiceID == uuid.Nil {
		return nil
	}
	lines, err := q.ListChargesForInvoice(ctx, pgUUID(&invoiceID))
	if err != nil {
		return err
	}
	statuses := make([]string, 0, len(lines))
	for _, l := range lines {
		statuses = append(statuses, l.Status)
	}
	return q.SetInvoiceStatus(ctx, gen.SetInvoiceStatusParams{ID: invoiceID, Status: invoiceStatusFor(statuses)})
}

// --- service reads/mutations ---

// invoiceChargesToDTO maps invoice line rows to the shared Charge DTO.
func invoiceChargesToDTO(rows []gen.ListChargesForInvoiceRow) ([]Charge, int, int) {
	out := make([]Charge, 0, len(rows))
	total, balance := 0, 0
	for _, r := range rows {
		if r.Status != "void" {
			total += int(r.AmountCents)
		}
		if r.Status == "owed" {
			balance += int(r.AmountCents)
		}
		out = append(out, Charge{
			ID: r.ID, Kind: r.Kind, Description: r.Description, AmountCents: int(r.AmountCents),
			GLCode: r.GlCode, Status: r.Status, Method: r.Method, Reference: r.Reference,
			PaidAt: tsPtr(r.PaidAt), PermitID: uuidPtr(r.PermitID), ApplicationID: uuidPtr(r.ApplicationID),
			InvoiceID: uuidPtr(r.InvoiceID), PaymentID: uuidPtr(r.PaymentID), CreatedAt: r.CreatedAt.Time,
			CardBrand: r.CardBrand, CardLast4: r.CardLast4,
		})
	}
	return out, total, balance
}

// invoicePayments groups selected coverage rows twice: first by payment (to retain
// its complete cross-invoice scope), then by every invoice that payment touches.
func invoicePayments(rows []gen.ListPaymentCoverageRow) map[uuid.UUID][]InvoicePayment {
	type grouped struct {
		payment      InvoicePayment
		invoiceOrder []uuid.UUID
		seenInvoice  map[uuid.UUID]bool
	}
	byPayment := map[uuid.UUID]*grouped{}
	order := make([]uuid.UUID, 0)
	for _, r := range rows {
		g := byPayment[r.PaymentID]
		if g == nil {
			g = &grouped{
				payment: InvoicePayment{
					ID: r.PaymentID, AmountCents: int(r.PaymentAmountCents), Method: r.Method,
					Status: r.PaymentStatus, Reference: r.PaymentReference,
					RefundStatus: r.RefundStatus, RefundedAmountCents: int(r.RefundedAmountCents),
					CardBrand: r.CardBrand, CardLast4: r.CardLast4,
					CreatedAt: r.PaymentCreatedAt.Time, ACHFailedAt: tsPtr(r.AchFailedAt),
					Charges: []PaymentCoverageCharge{},
				},
				seenInvoice: map[uuid.UUID]bool{},
			}
			byPayment[r.PaymentID] = g
			order = append(order, r.PaymentID)
		}
		// A failed bank payment whose lines a later payment took has one row with no charge:
		// it still belongs to its checkout invoice, but it covers nothing.
		if r.ChargeID.Valid {
			g.payment.Charges = append(g.payment.Charges, PaymentCoverageCharge{
				ID: uuid.UUID(r.ChargeID.Bytes), InvoiceID: r.InvoiceID,
				InvoiceReference: InvoiceReference(r.IssuedAt.Time, int(r.InvoiceNumber)),
				Description:      derefStr(r.Description), AmountCents: int(derefInt32(r.ChargeAmountCents)), Status: derefStr(r.ChargeStatus),
			})
		}
		if !g.seenInvoice[r.InvoiceID] {
			g.seenInvoice[r.InvoiceID] = true
			g.invoiceOrder = append(g.invoiceOrder, r.InvoiceID)
		}
	}
	byInvoice := map[uuid.UUID][]InvoicePayment{}
	for _, paymentID := range order {
		g := byPayment[paymentID]
		for _, invoiceID := range g.invoiceOrder {
			byInvoice[invoiceID] = append(byInvoice[invoiceID], g.payment)
		}
	}
	return byInvoice
}

func loadInvoicePayments(ctx context.Context, q *gen.Queries, invoiceID, holderID *uuid.UUID) (map[uuid.UUID][]InvoicePayment, error) {
	rows, err := q.ListPaymentCoverage(ctx, gen.ListPaymentCoverageParams{
		InvoiceID: pgUUID(invoiceID), HolderUserID: pgUUID(holderID),
	})
	if err != nil {
		return nil, err
	}
	return invoicePayments(rows), nil
}

// GetInvoiceDetail loads an invoice + its lines (totals computed from the lines).
// Unknown id → ErrInvoiceNotFound. Authorization (holder-or-admin) is the handler's job.
func (s *Service) GetInvoiceDetail(ctx context.Context, tid, id uuid.UUID) (Invoice, error) {
	var out Invoice
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		r, e := q.GetInvoice(ctx, id)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrInvoiceNotFound
		}
		if e != nil {
			return e
		}
		lines, e := q.ListChargesForInvoice(ctx, pgUUID(&id))
		if e != nil {
			return e
		}
		charges, total, balance := invoiceChargesToDTO(lines)
		payments, e := loadInvoicePayments(ctx, q, &id, nil)
		if e != nil {
			return e
		}
		out = Invoice{
			ID: r.ID, Number: int(r.InvoiceNumber), Reference: InvoiceReference(r.IssuedAt.Time, int(r.InvoiceNumber)),
			Status: r.Status, Memo: r.Memo, IssuedAt: r.IssuedAt.Time, PaidAt: tsPtr(r.PaidAt),
			HolderUserID: r.HolderUserID, HolderEmail: r.HolderEmail, HolderName: r.HolderName,
			TotalCents: total, BalanceCents: balance, Charges: charges, Payments: payments[id],
		}
		if out.Payments == nil {
			out.Payments = []InvoicePayment{}
		}
		return nil
	})
	return out, err
}

// ListInvoices returns every invoice for the tenant (admin), with an optional status filter and
// an optional holder filter (one customer's invoices, for the admin person page).
func (s *Service) ListInvoices(ctx context.Context, tid uuid.UUID, status *string, holder *uuid.UUID) ([]Invoice, error) {
	out := []Invoice{}
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListInvoicesForTenant(ctx, gen.ListInvoicesForTenantParams{Status: status, HolderUserID: pgUUID(holder)})
		if e != nil {
			return e
		}
		payments, e := loadInvoicePayments(ctx, q, nil, nil)
		if e != nil {
			return e
		}
		for _, r := range rows {
			invPayments := payments[r.ID]
			if invPayments == nil {
				invPayments = []InvoicePayment{}
			}
			out = append(out, Invoice{
				ID: r.ID, Number: int(r.InvoiceNumber), Reference: InvoiceReference(r.IssuedAt.Time, int(r.InvoiceNumber)),
				Status: r.Status, Memo: r.Memo, IssuedAt: r.IssuedAt.Time, PaidAt: tsPtr(r.PaidAt),
				HolderUserID: r.HolderUserID, HolderEmail: r.HolderEmail, HolderName: r.HolderName,
				TotalCents: int(r.TotalCents), BalanceCents: int(r.BalanceCents), Charges: []Charge{}, Payments: invPayments,
			})
		}
		return nil
	})
	return out, err
}

// ListMyInvoices returns the holder's invoices (no holder join — it's the caller).
func (s *Service) ListMyInvoices(ctx context.Context, tid, holder uuid.UUID) ([]Invoice, error) {
	out := []Invoice{}
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListInvoicesByHolder(ctx, holder)
		if e != nil {
			return e
		}
		payments, e := loadInvoicePayments(ctx, q, nil, &holder)
		if e != nil {
			return e
		}
		for _, r := range rows {
			invPayments := payments[r.ID]
			if invPayments == nil {
				invPayments = []InvoicePayment{}
			}
			out = append(out, Invoice{
				ID: r.ID, Number: int(r.InvoiceNumber), Reference: InvoiceReference(r.IssuedAt.Time, int(r.InvoiceNumber)),
				Status: r.Status, Memo: r.Memo, IssuedAt: r.IssuedAt.Time, PaidAt: tsPtr(r.PaidAt),
				HolderUserID: holder,
				TotalCents:   int(r.TotalCents), BalanceCents: int(r.BalanceCents), Charges: []Charge{}, Payments: invPayments,
			})
		}
		return nil
	})
	return out, err
}

// ManualLineError refuses one line of a manual invoice. errors.Is matches it to
// ErrBadInvoiceInput, so callers that only check for bad input still work.
type ManualLineError struct {
	Index   int    // 0-based line index
	Field   string // the line's input, e.g. glCodeId
	Message string
}

func (e *ManualLineError) Error() string        { return e.Message }
func (e *ManualLineError) Is(target error) bool { return target == ErrBadInvoiceInput }

// CreateManualInvoice creates an HM ad-hoc invoice: one kind='manual' charge per line
// (gl_code = the registry entry's code text — the snapshot rule), wrapped via
// CreateInvoiceTx (createdBy = the acting admin). Validation → ErrBadInvoiceInput.
func (s *Service) CreateManualInvoice(ctx context.Context, tid, holderID uuid.UUID, lines []ManualLine, memo string, adminID uuid.UUID) (Invoice, error) {
	if len(lines) == 0 {
		return Invoice{}, ErrBadInvoiceInput
	}
	for _, l := range lines {
		if l.Description == "" || l.AmountCents <= 0 || l.GLCodeID == uuid.Nil {
			return Invoice{}, ErrBadInvoiceInput
		}
	}
	var invoiceID uuid.UUID
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		// FK checks bypass RLS, so explicitly prove the membership is visible in this
		// tenant before inserting any money rows.
		if _, e := q.GetUserByID(ctx, holderID); errors.Is(e, pgx.ErrNoRows) {
			return ErrBadInvoiceInput
		} else if e != nil {
			return e
		}
		chargeIDs := make([]uuid.UUID, 0, len(lines))
		for i, l := range lines {
			// Locking contract: read the entry FOR SHARE, so a concurrent deactivation (which
			// locks it FOR UPDATE) waits for this charge, or this charge sees it inactive.
			gl, e := q.GetGLCodeForShare(ctx, l.GLCodeID)
			if errors.Is(e, pgx.ErrNoRows) {
				return ErrBadInvoiceInput
			}
			if e != nil {
				return e
			}
			// A new charge is booked to this code, so it must be a real, active one.
			if !GLCodeUsable(gl.Code, gl.Active) {
				return &ManualLineError{Index: i, Field: "glCodeId",
					Message: fmt.Sprintf("Line %d: %s is not an active GL code. Choose another one.", i+1, gl.Code)}
			}
			cid, e := q.CreateCharge(ctx, gen.CreateChargeParams{
				TenantID: tid, HolderUserID: holderID, Kind: "manual",
				Description: l.Description, AmountCents: int32(l.AmountCents), GlCode: gl.Code,
			})
			if e != nil {
				return e
			}
			chargeIDs = append(chargeIDs, cid)
		}
		id, _, e := CreateInvoiceWithIdentityTx(ctx, q, tid, holderID, chargeIDs, memo, &adminID, feed.CtxIdentityID(ctx))
		if e != nil {
			return e
		}
		invoiceID = id
		return nil
	})
	// The composite tenant+holder FK is defense in depth for any future unchecked path.
	if pgerr.IsForeignKeyViolation(err) {
		return Invoice{}, ErrBadInvoiceInput
	}
	if err != nil {
		return Invoice{}, err
	}
	return s.GetInvoiceDetail(ctx, tid, invoiceID)
}

// VoidInvoice voids an invoice's owed lines; any PAID line blocks it (refund is
// slice 3). Unknown id → ErrInvoiceNotFound.
// by is the admin's membership (uuid.Nil for a platform super-admin with no membership here).
func (s *Service) VoidInvoice(ctx context.Context, tid, id, by uuid.UUID) error {
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if _, e := q.GetInvoice(ctx, id); errors.Is(e, pgx.ErrNoRows) {
			return ErrInvoiceNotFound
		} else if e != nil {
			return e
		}
		lines, e := q.ListChargesForInvoice(ctx, pgUUID(&id))
		if e != nil {
			return e
		}
		owed := 0
		for _, l := range lines {
			if l.Status == "paid" || l.Status == "refunded" {
				return ErrInvoiceHasPayments
			}
			if l.Status == "owed" {
				owed += int(l.AmountCents)
			}
		}
		if e := q.VoidInvoiceCharges(ctx, pgUUID(&id)); e != nil {
			return e
		}
		if e := recordInvoiceVoided(ctx, q, tid, id, by, owed); e != nil {
			return e
		}
		return SyncInvoiceStatusTx(ctx, q, id)
	})
	if pgerr.IsConstraint(err, "charges_no_active_checkout") {
		return ErrCheckoutPending
	}
	return err
}

// RecordInvoicePayment records ONE offline payment settling every owed line of the
// invoice: a payments row (succeeded), lines → paid (+payment_id), invoice → paid.
// amountCents 0 pays the whole balance. A smaller amount pays part of it (AllocatePaymentTx):
// the payment records that amount and applied_cents, and the balance stays open for the rest.
func (s *Service) RecordInvoicePayment(ctx context.Context, tid, id uuid.UUID, method, reference string, adminID uuid.UUID, amountCents int) error {
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		return RecordInvoicePaymentTx(ctx, q, tid, id, method, reference, adminID, amountCents)
	})
	if pgerr.IsConstraint(err, "charges_no_active_checkout") {
		return ErrCheckoutPending
	}
	return err
}

// RecordInvoicePaymentTx is RecordInvoicePayment inside the CALLER'S tenant tx, so a flow
// that creates an invoice and takes payment at once (a counter sale paid in cash) does both
// or neither.
func RecordInvoicePaymentTx(ctx context.Context, q *gen.Queries, tid, id uuid.UUID, method, reference string, adminID uuid.UUID, amountCents int) error {
	switch method {
	case "cash", "check", "other":
	default:
		return ErrInvalidMethod
	}
	// A platform super-admin with no membership here records with no recorder.
	var recorder *uuid.UUID
	if adminID != uuid.Nil {
		recorder = &adminID
	}
	// Lock the invoice FIRST. A part-payment changes a line's AMOUNT without changing
	// the number of owed lines, so reading the lines unlocked let a full payment record
	// more money than the lines it settled. Card settlement takes the same lock.
	inv, e := q.GetInvoiceForCheckout(ctx, id)
	if errors.Is(e, pgx.ErrNoRows) {
		return ErrInvoiceNotFound
	}
	if e != nil {
		return e
	}
	lines, e := q.ListChargesForInvoice(ctx, pgUUID(&id))
	if e != nil {
		return e
	}
	owed, owedLines := 0, 0
	for _, l := range lines {
		if l.Status == "owed" {
			owed += int(l.AmountCents)
			owedLines++
		}
	}
	if owed == 0 {
		return ErrNoOwedLines
	}
	recorderIdent := feed.CtxIdentityID(ctx)
	if amountCents > 0 && amountCents != owed {
		// A part-payment. Plan first, so a refused amount writes nothing.
		if _, e := PlanAllocation(ownedLines(lines), amountCents); e != nil {
			return e
		}
		payID, e := q.CreatePayment(ctx, gen.CreatePaymentParams{
			TenantID: tid, HolderUserID: inv.HolderUserID, AmountCents: int32(amountCents),
			Method: method, Reference: reference, RecordedBy: pgUUID(recorder),
			RecordedByIdentityID: pgUUID(recorderIdent),
		})
		if e != nil {
			return e
		}
		if e := q.SetPaymentAppliedCents(ctx, gen.SetPaymentAppliedCentsParams{ID: payID, AppliedCents: int32Ptr(amountCents)}); e != nil {
			return e
		}
		if e := AllocatePaymentWithIdentityTx(ctx, q, id, payID, amountCents, method, reference, recorder, recorderIdent); e != nil {
			return e
		}
		if e := recordOfflinePayment(ctx, q, tid, inv.HolderUserID, id, adminID, amountCents, method, true); e != nil {
			return e
		}
		return SyncInvoiceStatusTx(ctx, q, id)
	}
	payID, e := q.CreatePayment(ctx, gen.CreatePaymentParams{
		TenantID: tid, HolderUserID: inv.HolderUserID, AmountCents: int32(owed),
		Method: method, Reference: reference, RecordedBy: pgUUID(recorder),
		RecordedByIdentityID: pgUUID(recorderIdent),
	})
	if e != nil {
		return e
	}
	updated, e := q.MarkInvoiceChargesPaid(ctx, gen.MarkInvoiceChargesPaidParams{
		InvoiceID: pgUUID(&id), Method: method, Reference: reference,
		PaymentID: pgUUID(&payID), RecordedBy: pgUUID(recorder),
		RecordedByIdentityID: pgUUID(recorderIdent),
	})
	if e != nil {
		return e
	}
	if updated != int64(owedLines) {
		return ErrNoOwedLines
	}
	if e := recordOfflinePayment(ctx, q, tid, inv.HolderUserID, id, adminID, owed, method, false); e != nil {
		return e
	}
	return SyncInvoiceStatusTx(ctx, q, id)
}

// ownedLines lists an invoice's owed lines, excluding a card processing fee, for the planner.
func ownedLines(lines []gen.ListChargesForInvoiceRow) []OwedLine {
	out := []OwedLine{}
	for _, l := range lines {
		if l.Status == "owed" && l.Kind != "convenience_fee" {
			out = append(out, OwedLine{ID: l.ID, AmountCents: int(l.AmountCents)})
		}
	}
	return out
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func derefInt32(p *int32) int32 {
	if p == nil {
		return 0
	}
	return *p
}
