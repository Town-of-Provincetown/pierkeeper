package finance

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
)

const accountCreationIdempotencyWindow = 30 * 24 * time.Hour

const (
	ReadinessNotConfigured  = "not_configured"
	ReadinessNotConnected   = "not_connected"
	ReadinessActionRequired = "action_required"
	ReadinessPending        = "pending"
	ReadinessReady          = "ready"
	ReadinessRestricted     = "restricted"
	ReadinessUnsupported    = "unsupported"
	ReadinessClosed         = "closed"
	ReadinessUnknown        = "unknown"
)

// ConnectStatus is the Finances page's Accounts v2 state. Readiness describes
// what the administrator should do; CanAcceptPayments remains a separate hard
// gate because Stripe can request information during an active grace period.
type ConnectStatus struct {
	Configured         bool   `json:"configured"`
	Connected          bool   `json:"connected"`
	Readiness          string `json:"readiness"`
	CanAcceptPayments  bool   `json:"canAcceptPayments"`
	CardPaymentsStatus string `json:"cardPaymentsStatus"`
	PayoutsStatus      string `json:"payoutsStatus"`
	// Bank (ACH) payments are an extra. They never change Readiness.
	BankPaymentsStatus string `json:"bankPaymentsStatus"`
	// BankMethodEnabled: bank is ON in the account's own payment method settings. The
	// capability can be active while this is off; then no bank payment can start.
	BankMethodEnabled     bool `json:"bankMethodEnabled"`
	CanAcceptBankPayments bool `json:"canAcceptBankPayments"`
	RequirementsDue       int  `json:"requirementsDue"`
	FutureRequirementsDue int  `json:"futureRequirementsDue"`
	Closed                bool `json:"closed"`
	// Requirements says WHAT Stripe still needs, so an administrator whose embedded form
	// stalls can see the reason instead of a count and a button that does nothing.
	Requirements []Requirement `json:"requirements"`
}

// Connect creates (once) the tenant's Accounts v2 merchant account and returns
// a fresh embedded Account Session secret. The stable idempotency key protects the
// gap between Stripe creation and inserting the local mapping; a durable intent
// also freezes mutable name/email parameters so every retry is identical.
func (s *Service) Connect(ctx context.Context, tid uuid.UUID, municipalityName, contactEmail string) (string, error) {
	if s.provider == nil {
		return "", ErrNotConfigured
	}
	q := s.store.Queries()
	row, err := q.GetStripeAccountForTenant(ctx, tid)
	accountID := ""
	switch {
	case err == nil:
		accountID = row.StripeAccountID
		_ = s.deleteAccountCreationIntent(ctx, tid) // crash-leftover cleanup
	case errors.Is(err, pgx.ErrNoRows):
		// Creating the account: the contact email is required and must be supplied
		// deliberately by the administrator. It becomes the municipality's Stripe
		// sign-in identity, is frozen onto the intent below, and cannot be changed
		// from PierKeeper afterward — so never infer it from the current admin.
		contactEmail = strings.TrimSpace(contactEmail)
		if !validContactEmail(contactEmail) {
			return "", ErrContactEmailRequired
		}
		var frozenName, frozenEmail string
		var intentCreatedAt time.Time
		// attemptID keys the idempotency of THIS attempt. A retry reads the same intent
		// row and sends the same key, so Stripe replays the first account instead of
		// creating a second one. A new attempt — after a disconnect, or after a success
		// deletes the intent — gets a new key, so Stripe creates a new account. A key
		// fixed per municipality cannot do both: Stripe refuses to reuse a key with
		// different parameters, which made a reconnect impossible.
		var attemptID uuid.UUID
		if err = s.store.WithTenantTx(ctx, tid, func(tq *gen.Queries) error {
			if insertErr := tq.InsertStripeAccountCreationIntent(ctx, gen.InsertStripeAccountCreationIntentParams{
				TenantID: tid, MunicipalityName: municipalityName, ContactEmail: contactEmail,
			}); insertErr != nil {
				return insertErr
			}
			intent, getErr := tq.GetStripeAccountCreationIntent(ctx, tid)
			if getErr != nil {
				return getErr
			}
			frozenName = intent.MunicipalityName
			frozenEmail = intent.ContactEmail
			intentCreatedAt = intent.CreatedAt.Time
			attemptID = intent.AttemptID
			return nil
		}); err != nil {
			return "", err
		}
		if accountCreationIntentExpired(intentCreatedAt, time.Now()) {
			return "", ErrAccountCreationIntentExpired
		}
		accountID, err = s.provider.CreateAccount(ctx, AccountRequest{
			MunicipalityName: frozenName,
			ContactEmail:     frozenEmail,
			TenantID:         tid.String(),
			IdempotencyKey:   "hm-connect-account:" + attemptID.String(),
		})
		if err != nil {
			// A concurrent request might already have recovered the same account
			// and inserted the mapping while this call received an error.
			existing, readErr := q.GetStripeAccountForTenant(ctx, tid)
			switch {
			case readErr == nil:
				accountID = existing.StripeAccountID
				err = nil
			case errors.Is(readErr, pgx.ErrNoRows):
				return "", err
			default:
				return "", readErr
			}
		}
		if _, readErr := q.GetStripeAccountForTenant(ctx, tid); errors.Is(readErr, pgx.ErrNoRows) {
			// The mapping and its feed row commit together (a tenant tx can write the
			// platform table too).
			err = s.store.WithTenantTx(ctx, tid, func(tq *gen.Queries) error {
				if e := tq.InsertStripeAccount(ctx, gen.InsertStripeAccountParams{TenantID: tid, StripeAccountID: accountID}); e != nil {
					return e
				}
				return recordSetup(ctx, tq, tid, "setup.stripe", "/admin/finances",
					map[string]any{"action": "connect", "contactEmail": frozenEmail},
					func(actor string) string { return actor + " connected the municipality to Stripe" })
			})
		} else if readErr != nil {
			return "", readErr
		}
		if err != nil {
			// A concurrent request can win the insert after both received the same
			// idempotent Stripe account. Re-read before treating that as failure.
			existing, readErr := q.GetStripeAccountForTenant(ctx, tid)
			if readErr != nil || existing.StripeAccountID != accountID {
				return "", err
			}
		}
		_ = s.deleteAccountCreationIntent(ctx, tid)
	default:
		return "", err
	}
	return s.provider.CreateAccountSession(ctx, accountID)
}

// validContactEmail is a deliberately plain check: a parseable single address whose
// parsed form is the whole input (net/mail accepts display-name forms like
// `Town <a@b.c>`, which would be wrong as a Stripe sign-in identity).
func validContactEmail(v string) bool {
	if v == "" || len(v) > 254 {
		return false
	}
	addr, err := mail.ParseAddress(v)
	if err != nil || addr.Address != v || strings.Count(v, "@") != 1 {
		return false
	}
	// Require a dotted domain. net/mail accepts "a@b", but a dotless domain is a typo
	// here, and this keeps the server aligned with the client-side check.
	domain := v[strings.IndexByte(v, '@')+1:]
	i := strings.IndexByte(domain, '.')
	return i > 0 && i < len(domain)-1
}

func accountCreationIntentExpired(createdAt, now time.Time) bool {
	return !createdAt.After(now.Add(-accountCreationIdempotencyWindow))
}

func (s *Service) deleteAccountCreationIntent(ctx context.Context, tid uuid.UUID) error {
	return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		return q.DeleteStripeAccountCreationIntent(ctx, tid)
	})
}

// Status reports the connection state, refreshing the stored Accounts v2
// snapshot best-effort. A Stripe outage must not make the settings page vanish.
func (s *Service) Status(ctx context.Context, tid uuid.UUID) (ConnectStatus, error) {
	st := ConnectStatus{
		Configured: s.provider != nil, Readiness: ReadinessNotConfigured,
		CardPaymentsStatus: CapabilityUnknown, PayoutsStatus: CapabilityUnknown,
		BankPaymentsStatus: CapabilityUnknown,
	}
	if s.provider != nil {
		st.Readiness = ReadinessNotConnected
	}
	row, err := s.store.Queries().GetStripeAccountForTenant(ctx, tid)
	if errors.Is(err, pgx.ErrNoRows) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	acct := accountFromRow(row)
	if s.provider != nil {
		if fresh, refreshErr := s.provider.GetAccount(ctx, row.StripeAccountID, AccountLookupOptions{}); refreshErr == nil {
			acct = fresh
			if persistErr := s.persistAccount(ctx, acct); persistErr != nil {
				return ConnectStatus{}, persistErr
			}
		}
	}
	return connectStatus(s.provider != nil, acct), nil
}

func accountFromRow(row gen.GetStripeAccountForTenantRow) Account {
	return Account{
		ID: row.StripeAccountID, CardPaymentsStatus: row.CardPaymentsStatus,
		PayoutsStatus: row.PayoutsStatus, BankPaymentsStatus: row.BankPaymentsStatus,
		BankMethodEnabled:     row.BankMethodEnabled,
		RequirementsDue:       int(row.RequirementsDue),
		FutureRequirementsDue: int(row.FutureRequirementsDue), Closed: row.Closed,
	}
}

func connectStatus(configured bool, acct Account) ConnectStatus {
	st := ConnectStatus{
		Configured: configured, Connected: true, CanAcceptPayments: configured && acct.CanAcceptPayments(),
		CardPaymentsStatus: acct.CardPaymentsStatus, PayoutsStatus: acct.PayoutsStatus,
		BankPaymentsStatus:    bankStatusOr(acct.BankPaymentsStatus),
		BankMethodEnabled:     acct.BankMethodEnabled,
		CanAcceptBankPayments: configured && acct.CanAcceptBankPayments(),
		RequirementsDue:       acct.RequirementsDue, FutureRequirementsDue: acct.FutureRequirementsDue,
		Closed: acct.Closed,
		// Only present after a live refresh: the stored snapshot keeps counts, not text.
		Requirements: acct.Requirements,
	}
	switch {
	case !configured:
		st.Readiness = ReadinessNotConfigured
	case acct.Closed:
		st.Readiness = ReadinessClosed
	case acct.CardPaymentsStatus == CapabilityUnsupported || acct.PayoutsStatus == CapabilityUnsupported:
		st.Readiness = ReadinessUnsupported
	case acct.RequirementsDue > 0:
		st.Readiness = ReadinessActionRequired
	// Pending is checked BEFORE restricted, and only reaches here when nothing is due.
	// Stripe restricts a capability while it works, so "card restricted, payouts pending,
	// 0 requirements" means Stripe is still processing — the municipality has nothing to
	// do. Reporting that as `restricted` told an administrator to review next steps that
	// did not exist. CanAcceptPayments stays false either way, so this never lets a town
	// take money early; it only changes what we ask of them.
	case acct.CardPaymentsStatus == CapabilityPending || acct.PayoutsStatus == CapabilityPending:
		st.Readiness = ReadinessPending
	case acct.CardPaymentsStatus == CapabilityRestricted || acct.PayoutsStatus == CapabilityRestricted:
		st.Readiness = ReadinessRestricted
	case acct.CardPaymentsStatus == CapabilityActive && acct.PayoutsStatus == CapabilityActive:
		st.Readiness = ReadinessReady
	default:
		st.Readiness = ReadinessUnknown
	}
	return st
}

// persistAccount stores a fresh snapshot of a Stripe account and, when the stored state
// changed, writes system.stripe_account. It is the ONE place that does both, so the settings
// page refresh (Status) and the webhook (RefreshAccount) never both record a change, and
// never both miss it. The row is locked while the states are compared. An account that is
// not stored (unknown, or disconnected meanwhile) is a no-op.
func (s *Service) persistAccount(ctx context.Context, acct Account) error {
	var (
		tid    uuid.UUID
		change string
		after  gen.GetStripeAccountForTenantRow
	)
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		var err error
		if tid, err = q.LockStripeAccount(ctx, acct.ID); err != nil {
			return err
		}
		before, err := q.GetStripeAccountForTenant(ctx, tid)
		if err != nil {
			return err
		}
		if err := q.UpdateStripeAccountStatus(ctx, gen.UpdateStripeAccountStatusParams{
			StripeAccountID: acct.ID, CardPaymentsStatus: acct.CardPaymentsStatus,
			PayoutsStatus: acct.PayoutsStatus, BankPaymentsStatus: bankStatusOr(acct.BankPaymentsStatus),
			BankMethodEnabled:     acct.BankMethodEnabled,
			RequirementsDue:       int32(acct.RequirementsDue),
			FutureRequirementsDue: int32(acct.FutureRequirementsDue), Closed: acct.Closed,
		}); err != nil {
			return err
		}
		if after, err = q.GetStripeAccountForTenant(ctx, tid); err != nil {
			return err
		}
		change = accountChange(before, accountFromRow(after))
		return nil
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if change != "" {
		s.recordStripeAccount(ctx, tid, change, accountFromRow(after))
	}
	return nil
}

// bankStatusOr maps an empty status to unknown. The column CHECK rejects an empty
// string, and "not said" must fail closed.
func bankStatusOr(status string) string {
	if status == "" {
		return CapabilityUnknown
	}
	return status
}

// RequestBankPayments asks Stripe to add bank (ACH Direct Debit) payments to the
// municipality's connected account and turns the bank method ON in the account's own
// payment method settings, then returns the refreshed status. Accounts made before bank
// payments existed need the capability once. Any account needs the method switched on,
// because a full-Dashboard account owns that setting and it can be off. Pressing it again
// is safe: both steps state an end state.
func (s *Service) RequestBankPayments(ctx context.Context, tid uuid.UUID) (ConnectStatus, error) {
	if s.provider == nil {
		return ConnectStatus{}, ErrNotConfigured
	}
	row, err := s.store.Queries().GetStripeAccountForTenant(ctx, tid)
	if errors.Is(err, pgx.ErrNoRows) {
		return ConnectStatus{}, ErrNotConnected
	}
	if err != nil {
		return ConnectStatus{}, err
	}
	if err := s.provider.RequestBankPayments(ctx, row.StripeAccountID); err != nil {
		return ConnectStatus{}, err
	}
	// Stripe has the request; the feed row has its own short tenant tx (best-effort).
	if err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		return recordSetup(ctx, q, tid, "setup.stripe", "/admin/finances", map[string]any{"action": "bank_payments"},
			func(actor string) string { return actor + " turned on bank payments in Stripe" })
	}); err != nil {
		slog.ErrorContext(ctx, "feed: bank payments request", "err", err)
	}
	return s.Status(ctx, tid)
}

// RefreshAccount handles an Accounts v2 thin event by retrieving one
// authoritative snapshot. Unknown account ids are acknowledged without calling
// Stripe, while transient provider/storage failures are returned for retry.
func (s *Service) RefreshAccount(ctx context.Context, accountID string, lookup AccountLookupOptions) error {
	if accountID == "" {
		return nil
	}
	if _, err := s.store.Queries().GetTenantForStripeAccount(ctx, accountID); errors.Is(err, pgx.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	if s.provider == nil {
		return ErrNotConfigured
	}
	acct, err := s.provider.GetAccount(ctx, accountID, lookup)
	if err != nil {
		return err
	}
	// persistAccount records the change; an account disconnected meanwhile is an ack.
	return s.persistAccount(ctx, acct)
}

// accountChange says in words what changed in the stored state of a Stripe account ("" =
// nothing). Pure.
func accountChange(before gen.GetStripeAccountForTenantRow, acct Account) string {
	var parts []string
	if before.CardPaymentsStatus != acct.CardPaymentsStatus {
		parts = append(parts, "card payments "+acct.CardPaymentsStatus)
	}
	if before.PayoutsStatus != acct.PayoutsStatus {
		parts = append(parts, "payouts "+acct.PayoutsStatus)
	}
	if bank := bankStatusOr(acct.BankPaymentsStatus); before.BankPaymentsStatus != bank {
		parts = append(parts, "bank payments "+bank)
	}
	if before.BankMethodEnabled != acct.BankMethodEnabled {
		if acct.BankMethodEnabled {
			parts = append(parts, "bank method on")
		} else {
			parts = append(parts, "bank method off")
		}
	}
	if int(before.RequirementsDue) != acct.RequirementsDue {
		parts = append(parts, fmt.Sprintf("%d requirements due", acct.RequirementsDue))
	}
	if before.Closed != acct.Closed && acct.Closed {
		parts = append(parts, "closed")
	}
	return strings.Join(parts, ", ")
}

// recordStripeAccount writes system.stripe_account (minor) in its own tenant tx. The account
// row is a platform table that the webhook writes with no tenant tx; a failure is logged.
func (s *Service) recordStripeAccount(ctx context.Context, tid uuid.UUID, change string, acct Account) {
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		return feed.Record(ctx, q, tid, feed.Event{
			Kind: "system.stripe_account", ActorKind: feed.ActorSystem,
			Summary: "Stripe updated the municipality's account: " + change, Link: "/admin/finances",
			Detail: map[string]any{"cardPayments": acct.CardPaymentsStatus, "payouts": acct.PayoutsStatus,
				"bankPayments": bankStatusOr(acct.BankPaymentsStatus), "requirementsDue": acct.RequirementsDue, "closed": acct.Closed},
		})
	})
	if err != nil {
		slog.ErrorContext(ctx, "feed: stripe account", "detail", fmt.Sprintf("feed: stripe account %s", acct.ID), "err", err)
	}
}

// HandleAccountClosed is separate because a closed account might no longer be
// retrievable. The update is idempotent and an unknown account is a no-op.
func (s *Service) HandleAccountClosed(ctx context.Context, accountID string) error {
	q := s.store.Queries()
	tid, err := q.GetTenantForStripeAccount(ctx, accountID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	before, err := q.GetStripeAccountForTenant(ctx, tid)
	if err != nil {
		return err
	}
	if err := q.CloseStripeAccount(ctx, accountID); err != nil {
		return err
	}
	if !before.Closed {
		s.recordStripeAccount(ctx, tid, "closed", Account{ID: accountID, CardPaymentsStatus: CapabilityRestricted,
			PayoutsStatus: before.PayoutsStatus, BankPaymentsStatus: CapabilityRestricted, Closed: true})
	}
	return nil
}

// Disconnect removes the link between the municipality and its Stripe account.
//
// An administrator who connects with the wrong contact email has no other way back: the
// email becomes the Stripe sign-in identity, Stripe locks the field once it resolves to
// an existing Stripe user, and PierKeeper creates the account only once. Before this
// action, the only repair was a manual edit of the database.
//
// The Stripe account is NOT deleted. It stays at Stripe, abandoned. The municipality can
// then connect again and Stripe creates a new account.
//
// Two guards protect a real merchant:
//  1. The municipality must not have taken any money through the account. Payments are
//     tenant-scoped (RLS), so this check runs in a tenant transaction.
//  2. The account must not be able to accept payments. An account with an active card
//     capability and active payouts is live, and a live merchant is never detached by a
//     button.
func (s *Service) Disconnect(ctx context.Context, tid uuid.UUID) error {
	q := s.store.Queries()
	row, err := q.GetStripeAccountForTenant(ctx, tid)
	if errors.Is(err, pgx.ErrNoRows) {
		// Nothing is linked. Deleting the intent still helps a retry that failed midway.
		return s.deleteAccountCreationIntent(ctx, tid)
	}
	if err != nil {
		return err
	}
	if row.CardPaymentsStatus == CapabilityActive && row.PayoutsStatus == CapabilityActive && !row.Closed {
		return ErrAccountInUse
	}

	// The check, the delete and the feed row run in one tenant tx (the account table is a
	// platform table that a tenant tx can write too).
	if err := s.store.WithTenantTx(ctx, tid, func(tq *gen.Queries) error {
		n, e := tq.CountPaymentsForTenant(ctx)
		if e != nil {
			return e
		}
		if n > 0 {
			return ErrAccountInUse
		}
		if _, e := tq.DeleteStripeAccountForTenant(ctx, tid); e != nil {
			return e
		}
		return recordSetup(ctx, tq, tid, "setup.stripe", "/admin/finances",
			map[string]any{"action": "disconnect", "stripeAccountId": row.StripeAccountID},
			func(actor string) string { return actor + " disconnected the municipality from its Stripe account" })
	}); err != nil {
		return err
	}
	return s.deleteAccountCreationIntent(ctx, tid)
}
