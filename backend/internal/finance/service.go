// Package finance holds the money-configuration side of the platform: the GL-code
// registry (the strict list every charge's accounting code comes from), per-tenant
// finance settings (convenience fee), and Stripe Connect onboarding. Payment
// collection itself (checkout, webhook-driven settlement) builds on this in later
// slices. GL codes + settings are tenant-scoped (RLS → WithTenantTx); the Stripe
// account link table is a non-RLS platform table (webhook resolution — see 0062).
package finance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
)

var (
	// ErrBadRequest covers invalid registry/settings input (empty code, bad enum, …).
	ErrBadRequest = errors.New("invalid finance input")
	// ErrDuplicateCode is a rename collision with another registry entry (→ 409).
	ErrDuplicateCode = errors.New("gl code already in use")
	// ErrNotFound: unknown registry id (→ 404).
	ErrNotFound = errors.New("gl code not found")
	// ErrNotConfigured: the server has no Stripe keys (→ 503 on connect).
	ErrNotConfigured = errors.New("payments not configured")
	// ErrAccountCreationIntentExpired means Stripe may have created an account,
	// but the durable retry is older than the API v2 idempotency window. An
	// operator must reconcile it rather than risk creating a duplicate account.
	ErrAccountCreationIntentExpired = errors.New("stripe account creation is unresolved and its idempotency key has expired")
	// ErrContactEmailRequired means account creation was attempted without a usable
	// municipal contact email. It is deliberately NOT defaulted from the signed-in
	// admin: the value becomes the town's Stripe sign-in identity and is frozen onto
	// the creation intent, and PierKeeper offers no way to change it afterward.
	ErrContactEmailRequired = errors.New("a municipal contact email is required to create the stripe account")
	// ErrAccountInUse means the municipality has already taken money through this Stripe
	// account, or the account is live. The link must stay, because the account holds the
	// record of those payments.
	ErrAccountInUse = errors.New("the stripe account is in use and cannot be disconnected")
	// ErrNotConnected means the municipality has no Stripe connected account yet (→ 409).
	ErrNotConnected = errors.New("the municipality has no stripe account")
)

type Service struct {
	store    *db.Store
	provider PaymentProvider // nil ⇒ online payments not configured
	// The service calls onRefunded after the transaction that flipped a payment to
	// refunded commits. It calls it once per flip. The applications package injects it,
	// because that package owns applicant email (the mirror of SetCardPaymentsAvailable).
	// Nil means no-op. If the notifier fails, nothing re-sends it: the ledger is the record.
	onRefunded func(ctx context.Context, tenantID, paymentID uuid.UUID)
	// The service calls onBankFailed after the transaction that reversed a returned bank
	// debit commits, once per reversal (the holder and harbormaster emails). Nil means no-op.
	onBankFailed func(ctx context.Context, tenantID, paymentID uuid.UUID)
	// The service calls onSettled after a checkout settles (succeeded or processing) and the
	// card details were read, once per flip (the online-purchase receipt). Nil means no-op.
	onSettled func(ctx context.Context, tenantID, paymentID uuid.UUID)
}

func NewService(store *db.Store, provider PaymentProvider) *Service {
	return &Service{store: store, provider: provider}
}

// SetRefundNotifier wires what happens after a payment becomes fully refunded (the refund
// email). It runs post-commit and best-effort: it can never roll money back.
func (s *Service) SetRefundNotifier(fn func(ctx context.Context, tenantID, paymentID uuid.UUID)) {
	s.onRefunded = fn
}

// SetBankFailureNotifier wires what happens after a bank payment that counted as paid is
// returned by the bank (the "bank payment failed" emails). It runs post-commit and
// best-effort, and only for the event that made the change, never for a re-delivery.
func (s *Service) SetBankFailureNotifier(fn func(ctx context.Context, tenantID, paymentID uuid.UUID)) {
	s.onBankFailed = fn
}

// SetPurchaseNotifier wires what happens after a checkout settles: the online-purchase
// receipt, which decides itself whether the payment paid a purchase. It runs post-commit,
// after the card read, and only for the event that flipped the payment.
func (s *Service) SetPurchaseNotifier(fn func(ctx context.Context, tenantID, paymentID uuid.UUID)) {
	s.onSettled = fn
}

// notifyRefunded is the nil-safe, applied-gated call. Callers pass the `applied` result of
// applyRefundTx so a re-delivered webhook (0 rows updated) never emails twice.
func (s *Service) notifyRefunded(ctx context.Context, tenantID, paymentID uuid.UUID, applied bool) {
	if applied && s.onRefunded != nil {
		s.onRefunded(ctx, tenantID, paymentID)
	}
}

// GLCode is one registry entry, with what uses it.
type GLCode struct {
	ID          uuid.UUID  `json:"id"`
	Code        string     `json:"code"`
	Description string     `json:"description"`
	Active      bool       `json:"active"`
	RemovedAt   *time.Time `json:"removedAt,omitempty"`
	GLCodeUsage
}

// GLCodeUsage says what uses a registry entry. Permit types and the fee setting point at
// it by id; a charge keeps the code text it was billed under, so it counts by code.
type GLCodeUsage struct {
	PermitTypeCount int  `json:"permitTypeCount"`
	UsedByFee       bool `json:"usedByFee"`
	ChargeCount     int  `json:"chargeCount"`
	// ProductCount is the counter-sale products that book to the entry (active or not).
	ProductCount int `json:"productCount"`
}

// InUse is true when anything uses the entry. Only an entry that is not in use can be deleted.
func (u GLCodeUsage) InUse() bool {
	return u.PermitTypeCount > 0 || u.UsedByFee || u.ChargeCount > 0 || u.ProductCount > 0
}

// GLCodeInUseError refuses to delete an entry that something uses (→ 409). Message says what.
type GLCodeInUseError struct{ Message string }

func (e *GLCodeInUseError) Error() string { return e.Message }

// GLCodeInUseMessage tells the admin why a code cannot be deleted and what to do instead.
func GLCodeInUseMessage(code string, u GLCodeUsage) string {
	var uses []string
	if u.PermitTypeCount > 0 {
		uses = append(uses, plural(u.PermitTypeCount, "permit type", "permit types"))
	}
	if u.ProductCount > 0 {
		uses = append(uses, plural(u.ProductCount, "product", "products"))
	}
	if u.UsedByFee {
		uses = append(uses, "the processing fee setting")
	}
	if u.ChargeCount > 0 {
		uses = append(uses, plural(u.ChargeCount, "charge", "charges"))
	}
	list := strings.Join(uses, ", ")
	if i := strings.LastIndex(list, ", "); i >= 0 {
		list = list[:i] + " and " + list[i+2:]
	}
	return fmt.Sprintf("You cannot delete GL code %s. It is in use by %s. Deactivate it instead.", code, list)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func glCodeUsage(ctx context.Context, q *gen.Queries, id uuid.UUID, code string) (GLCodeUsage, error) {
	r, err := q.GLCodeUsage(ctx, gen.GLCodeUsageParams{ID: id, Code: code})
	if err != nil {
		return GLCodeUsage{}, err
	}
	return GLCodeUsage{PermitTypeCount: int(r.PermitTypes), UsedByFee: r.FeeSettings > 0, ChargeCount: int(r.Charges), ProductCount: int(r.Products)}, nil
}

// withUsage fills in what uses the entry.
func withUsage(ctx context.Context, q *gen.Queries, g GLCode) (GLCode, error) {
	u, err := glCodeUsage(ctx, q, g.ID, g.Code)
	g.GLCodeUsage = u
	return g, err
}

// ListGLCodes returns the active (non-archived) registry, ordered by code.
func (s *Service) ListGLCodes(ctx context.Context, tid uuid.UUID) ([]GLCode, error) {
	out := []GLCode{}
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListGLCodes(ctx)
		if e != nil {
			return e
		}
		for _, r := range rows {
			g, e := withUsage(ctx, q, GLCode{ID: r.ID, Code: r.Code, Description: r.Description, Active: r.Active})
			if e != nil {
				return e
			}
			out = append(out, g)
		}
		return nil
	})
	return out, err
}

// ListArchivedGLCodes returns archived (soft-deleted) registry entries, newest first.
func (s *Service) ListArchivedGLCodes(ctx context.Context, tid uuid.UUID) ([]GLCode, error) {
	out := []GLCode{}
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListArchivedGLCodes(ctx)
		if e != nil {
			return e
		}
		for _, r := range rows {
			var removed *time.Time
			if r.RemovedAt.Valid {
				t := r.RemovedAt.Time
				removed = &t
			}
			g, e := withUsage(ctx, q, GLCode{ID: r.ID, Code: r.Code, Description: r.Description, Active: r.Active, RemovedAt: removed})
			if e != nil {
				return e
			}
			out = append(out, g)
		}
		return nil
	})
	return out, err
}

// UpsertGLCode find-or-creates an entry: an existing code returns the existing row
// (reactivated; description updated only when non-empty). The find-or-create combobox
// and SeedMooringType both go through this.
func (s *Service) UpsertGLCode(ctx context.Context, tid uuid.UUID, code, description string) (GLCode, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return GLCode{}, &GLCodeInputError{Field: "code", Message: "Enter a code."}
	}
	// The 0061 placeholder means "no GL code". It is reserved: no one may create it.
	if strings.EqualFold(code, billing.PlaceholderGLCode) {
		return GLCode{}, &GLCodeInputError{Field: "code", Message: "UNASSIGNED is reserved."}
	}
	var out GLCode
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		r, e := q.UpsertGLCode(ctx, gen.UpsertGLCodeParams{TenantID: tid, Code: code, Description: strings.TrimSpace(description)})
		if e != nil {
			return e
		}
		if e := recordSetup(ctx, q, tid, "setup.gl_code", "/admin/finances", map[string]any{"code": r.Code, "action": "save"},
			func(actor string) string { return actor + " added the GL code " + r.Code }); e != nil {
			return e
		}
		out, e = withUsage(ctx, q, GLCode{ID: r.ID, Code: r.Code, Description: r.Description, Active: r.Active})
		return e
	})
	return out, err
}

// UpdateGLCode partially edits an entry. Renaming propagates to the permit types that
// reference it (FK); past charges keep their snapshotted text.
func (s *Service) UpdateGLCode(ctx context.Context, tid, id uuid.UUID, code, description *string, active *bool) (GLCode, error) {
	if code != nil {
		c := strings.TrimSpace(*code)
		if c == "" {
			return GLCode{}, &GLCodeInputError{Field: "code", Message: "Enter a code."}
		}
		// The 0061 placeholder means "no GL code". A real code may never take its name.
		if strings.EqualFold(c, billing.PlaceholderGLCode) {
			return GLCode{}, &GLCodeInputError{Field: "code", Message: "UNASSIGNED is reserved."}
		}
		code = &c
	}
	var out GLCode
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if active != nil && !*active {
			if e := checkCanDeactivate(ctx, q, tid, id); errors.Is(e, pgx.ErrNoRows) {
				return ErrNotFound
			} else if e != nil {
				return e
			}
		}
		r, e := q.UpdateGLCode(ctx, gen.UpdateGLCodeParams{ID: id, Code: code, Description: description, Active: active})
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if e != nil {
			return e
		}
		if e := recordSetup(ctx, q, tid, "setup.gl_code", "/admin/finances", map[string]any{"code": r.Code, "action": "update", "active": r.Active},
			func(actor string) string { return actor + " changed the GL code " + r.Code }); e != nil {
			return e
		}
		out, e = withUsage(ctx, q, GLCode{ID: r.ID, Code: r.Code, Description: r.Description, Active: r.Active})
		return e
	})
	if pgerr.IsUniqueViolation(err) {
		return GLCode{}, ErrDuplicateCode
	}
	return out, err
}

// GLCodeInputError refuses one input of a registry edit (→ 400). errors.Is matches it to
// ErrBadRequest, so callers that only check for a bad request still work.
type GLCodeInputError struct {
	Field   string
	Message string
}

func (e *GLCodeInputError) Error() string        { return e.Message }
func (e *GLCodeInputError) Is(target error) bool { return target == ErrBadRequest }

// GLCodeNeededError refuses to deactivate an entry that an active product or service
// still needs (→ 409, field active). Message names what needs it.
type GLCodeNeededError struct{ Message string }

func (e *GLCodeNeededError) Error() string { return e.Message }

// GLCodeTypeUse is one permit type that still needs a registry entry: it is active, or it
// has active permits (a renewal charges the code) or open applications (a grant charges it).
type GLCodeTypeUse struct {
	Name string
	// Kind says what the user is: "permit type" or "product". It is shown in the label.
	Kind             string
	ActivePermits    int
	OpenApplications int
}

// label is "Kayak Rack (permit type)", "Kayak Rack (permit type, 12 active permits, 3 open
// applications)" or "Ice (product)".
func (u GLCodeTypeUse) label() string {
	var parts []string
	if u.Kind != "" {
		parts = append(parts, u.Kind)
	}
	if u.ActivePermits > 0 {
		parts = append(parts, plural(u.ActivePermits, "active permit", "active permits"))
	}
	if u.OpenApplications > 0 {
		parts = append(parts, plural(u.OpenApplications, "open application", "open applications"))
	}
	if len(parts) == 0 {
		return u.Name
	}
	return u.Name + " (" + strings.Join(parts, ", ") + ")"
}

// GLCodeNeededMessage says what still needs the entry and what to do first. types are the
// permit types that need it; fee is true when the fee setting needs it.
func GLCodeNeededMessage(types []GLCodeTypeUse, fee bool) string {
	var parts []string
	if len(types) > 0 {
		labels := make([]string, 0, len(types))
		for _, u := range types {
			labels = append(labels, u.label())
		}
		parts = append(parts, "Used by "+joinAnd(labels)+". Give it another GL code first.")
	}
	if fee {
		parts = append(parts, "Used as the processing-fee GL code. Choose another fee GL code first.")
	}
	return strings.Join(parts, " ")
}

func joinAnd(items []string) string {
	if len(items) <= 1 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

// checkCanDeactivate refuses to deactivate an entry that a permit type still needs (the type
// is active, or it has active permits or open applications, which will charge the code), that
// an active product books to (a counter sale charges the code), or
// that the fee setting uses while a payer may pay a fee (the same rule that makes the fee GL
// code required). Locking contract: it locks the entry FOR UPDATE first; every write that
// points at or charges an entry reads it FOR SHARE (GetPermitTypeGLState, GetGLCodeForShare),
// so no such write can slip in between this check and the update.
func checkCanDeactivate(ctx context.Context, q *gen.Queries, tid, id uuid.UUID) error {
	if _, e := q.GetGLCodeForDelete(ctx, id); e != nil {
		return e // pgx.ErrNoRows → the caller maps it to ErrNotFound
	}
	rows, e := q.PermitTypeUsesOfGLCode(ctx, id)
	if e != nil {
		return e
	}
	var uses []GLCodeTypeUse
	for _, r := range rows {
		if r.Active || r.ActivePermits > 0 || r.OpenApplications > 0 {
			uses = append(uses, GLCodeTypeUse{Name: r.Name, Kind: "permit type", ActivePermits: int(r.ActivePermits), OpenApplications: int(r.OpenApplications)})
		}
	}
	// An active product sells under this code. An inactive product does not charge it, so it
	// does not hold the code (and a product cannot be made active again on an inactive code).
	products, e := q.ActiveProductsUsingGLCode(ctx, id)
	if e != nil {
		return e
	}
	for _, name := range products {
		uses = append(uses, GLCodeTypeUse{Name: name, Kind: "product"})
	}
	fs, e := loadSettingsTx(ctx, q, tid)
	if e != nil {
		return e
	}
	fee := fs.GLCodeID != nil && *fs.GLCodeID == id && fs.payerMayPayFee()
	if len(uses) > 0 || fee {
		return &GLCodeNeededError{Message: GLCodeNeededMessage(uses, fee)}
	}
	return nil
}

// DeleteGLCode deletes an entry that nothing uses, and writes the deletion to the admin
// audit log. Unknown id → ErrNotFound; in use → *GLCodeInUseError. The permit-type and
// fee-setting foreign keys are the backstop if one is added between the check and the delete.
func (s *Service) DeleteGLCode(ctx context.Context, tid, id uuid.UUID, actorUserID, actorIdentityID *uuid.UUID, actorEmail string) error {
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		g, e := q.GetGLCodeForDelete(ctx, id)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if e != nil {
			return e
		}
		u, e := glCodeUsage(ctx, q, g.ID, g.Code)
		if e != nil {
			return e
		}
		if u.InUse() {
			return &GLCodeInUseError{Message: GLCodeInUseMessage(g.Code, u)}
		}
		if _, e := q.DeleteGLCode(ctx, id); e != nil {
			return e
		}
		detail, e := json.Marshal(map[string]string{"glCodeId": g.ID.String(), "code": g.Code})
		if e != nil {
			return e
		}
		if actorIdentityID == nil {
			actorIdentityID = feed.CtxIdentityID(ctx)
		}
		if e := q.InsertAdminAudit(ctx, gen.InsertAdminAuditParams{
			TenantID: tid, ActorUserID: pgUUIDp(actorUserID), ActorIdentityID: pgUUIDp(actorIdentityID),
			ActorEmail: actorEmail, Action: "gl_code.delete", Detail: detail,
		}); e != nil {
			return e
		}
		// The audited action's feed row (feed.AuditKind: gl_code.delete → setup.gl_code).
		kind, _ := feed.AuditKind("gl_code.delete")
		return recordSetup(ctx, q, tid, kind, "/admin/finances", map[string]any{"code": g.Code, "action": "gl_code.delete"},
			func(name string) string { return name + " deleted the GL code " + g.Code })
	})
	if pgerr.IsForeignKeyViolation(err) {
		return &GLCodeInUseError{Message: "Something started to use this GL code. Reload the page and try again."}
	}
	return err
}

// RestoreGLCode restores an archived GL code, optionally renaming it when the old code
// conflicts with an active entry. Conflicts return *GLCodeInputError on field "code" (→ 400).
func (s *Service) RestoreGLCode(ctx context.Context, tid, id uuid.UUID, newCode *string, actorUserID, actorIdentityID *uuid.UUID, actorEmail string) (GLCode, error) {
	if newCode != nil {
		c := strings.TrimSpace(*newCode)
		if c == "" {
			return GLCode{}, &GLCodeInputError{Field: "code", Message: "Enter a code."}
		}
		if strings.EqualFold(c, billing.PlaceholderGLCode) {
			return GLCode{}, &GLCodeInputError{Field: "code", Message: "UNASSIGNED is reserved."}
		}
		newCode = &c
	}
	var out GLCode
	var effectiveCode string
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		cur, e := q.GetGLCodeForRestore(ctx, id)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if e != nil {
			return e
		}
		effectiveCode = cur.Code
		if newCode != nil {
			effectiveCode = *newCode
		}
		r, e := q.RestoreGLCode(ctx, gen.RestoreGLCodeParams{ID: id, Code: newCode})
		if e != nil {
			return e
		}
		detail, e := json.Marshal(map[string]string{"glCodeId": r.ID.String(), "code": r.Code})
		if e != nil {
			return e
		}
		if actorIdentityID == nil {
			actorIdentityID = feed.CtxIdentityID(ctx)
		}
		if e := q.InsertAdminAudit(ctx, gen.InsertAdminAuditParams{
			TenantID: tid, ActorUserID: pgUUIDp(actorUserID), ActorIdentityID: pgUUIDp(actorIdentityID),
			ActorEmail: actorEmail, Action: "gl_code.restore", Detail: detail,
		}); e != nil {
			return e
		}
		kind, _ := feed.AuditKind("gl_code.restore")
		if e := recordSetup(ctx, q, tid, kind, "/admin/finances", map[string]any{"code": r.Code, "action": "gl_code.restore"},
			func(name string) string { return name + " restored the GL code " + r.Code }); e != nil {
			return e
		}
		out, e = withUsage(ctx, q, GLCode{ID: r.ID, Code: r.Code, Description: r.Description, Active: r.Active})
		return e
	})
	if pgerr.IsUniqueViolation(err) {
		return GLCode{}, &GLCodeInputError{
			Field:   "code",
			Message: fmt.Sprintf("An active GL code %q already exists. Enter a new code to restore this one.", effectiveCode),
		}
	}
	return out, err
}
