package applications

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// InvoiceEmail is one email that delivered an invoice, with what the provider reported.
type InvoiceEmail struct {
	ID          uuid.UUID
	Kind        string // invoice | welcome
	To          string
	SentAt      time.Time
	Tracked     bool // the provider reports delivery and opens (false: dev mail, or a claim link)
	DeliveredAt *time.Time
	OpenedAt    *time.Time
	OpenCount   int
	ClickedAt   *time.Time
	BouncedAt   *time.Time
}

// LastInvoiceEmail is when an invoice was last emailed, for the admin invoice list.
type LastInvoiceEmail struct {
	SentAt      time.Time
	DeliveredAt *time.Time
	OpenedAt    *time.Time
	BouncedAt   *time.Time
}

// InvoiceEmails lists every email that delivered one invoice, oldest first.
func (s *Service) InvoiceEmails(ctx context.Context, tenantID, invoiceID uuid.UUID) ([]InvoiceEmail, error) {
	var out []InvoiceEmail
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		rows, e := q.ListEmailMessagesForInvoice(ctx, pgUUID(&invoiceID))
		if e != nil {
			return e
		}
		for _, r := range rows {
			out = append(out, InvoiceEmail{
				ID: r.ID, Kind: r.Kind, To: r.RecipientEmail, SentAt: r.CreatedAt.Time,
				Tracked:     r.ProviderMessageID != nil && *r.ProviderMessageID != "" && r.Kind != "welcome",
				DeliveredAt: tsPtr(r.DeliveredAt), OpenedAt: tsPtr(r.FirstOpenedAt), OpenCount: int(r.OpenCount),
				ClickedAt: tsPtr(r.FirstClickedAt), BouncedAt: tsPtr(r.BouncedAt),
			})
		}
		return nil
	})
	return out, err
}

// LastInvoiceEmails maps each of the tenant's emailed invoices to its newest email.
func (s *Service) LastInvoiceEmails(ctx context.Context, tenantID uuid.UUID) (map[uuid.UUID]LastInvoiceEmail, error) {
	out := map[uuid.UUID]LastInvoiceEmail{}
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		rows, e := q.LastEmailForInvoices(ctx)
		if e != nil {
			return e
		}
		for _, r := range rows {
			out[r.InvoiceID] = LastInvoiceEmail{SentAt: r.CreatedAt.Time, DeliveredAt: tsPtr(r.DeliveredAt), OpenedAt: tsPtr(r.FirstOpenedAt), BouncedAt: tsPtr(r.BouncedAt)}
		}
		return nil
	})
	return out, err
}

// SendOpenInvoicesResult is what a send to every open invoice did.
type SendOpenInvoicesResult struct {
	Sent    int
	Skipped int // emailed within the skip window
	// NotEmailed counts the open invoices of a person with no email address.
	NotEmailed int
}

// SendOpenInvoices emails every open invoice that still has money due, with the same optional
// note on each. An invoice emailed within the last skipWithinDays days is skipped, so pressing
// the button twice does not email a person twice (0 = skip none).
// by is the admin who pressed the button (each email writes an invoice.emailed feed row).
func (s *Service) SendOpenInvoices(ctx context.Context, tenantID, by uuid.UUID, base, note string, skipWithinDays int, now time.Time) (SendOpenInvoicesResult, error) {
	var res SendOpenInvoicesResult
	open := "open"
	invs, err := s.billing.ListInvoices(ctx, tenantID, &open, nil)
	if err != nil {
		return res, err
	}
	last, err := s.LastInvoiceEmails(ctx, tenantID)
	if err != nil {
		return res, err
	}
	cutoff := now.AddDate(0, 0, -skipWithinDays)
	for _, inv := range invs {
		if inv.BalanceCents <= 0 {
			continue
		}
		if l, ok := last[inv.ID]; ok && skipWithinDays > 0 && l.SentAt.After(cutoff) {
			res.Skipped++
			continue
		}
		if err := s.SendInvoice(ctx, tenantID, inv.ID, base, note); errors.Is(err, ErrNoRecipient) {
			res.NotEmailed++
			continue
		} else if err != nil {
			return res, err
		}
		s.RecordInvoiceEmailed(ctx, tenantID, inv.ID, by, note)
		res.Sent++
	}
	return res, nil
}

const (
	selectedScopePeople  = "people"
	selectedScopePermits = "permits"
	maxSelectedNoteRunes = 2000
	defaultSkipSentDays  = 7
)

// SelectedInvoicesInput selects either people or permits for invoice preview or delivery.
type SelectedInvoicesInput struct {
	PersonIDs            []uuid.UUID
	PermitIDs            []uuid.UUID
	Note                 string
	SkipSentWithinDays   *int
	OverrideResendWindow *bool
}

// SelectedInvoicesInputError describes a caller validation error mapped to 400 ErrorResponse.
type SelectedInvoicesInputError struct {
	Message string
	Field   string
}

func (e *SelectedInvoicesInputError) Error() string { return e.Message }

// SelectedInvoicesPreview summarizes eligible invoices and exclusions before sending.
type SelectedInvoicesPreview struct {
	Scope                     string
	EligibleCount             int
	UniqueRecipientCount      int
	TotalBalanceCents         int
	ExcludedMissingEmailCount int
	ExcludedZeroBalanceCount  int
	ExcludedVoidedCount       int
	SkippedRecentlySentCount  int
	SkipSentWithinDays        int
	OverrideResendWindow      bool
}

// SendSelectedInvoicesResult summarizes actual delivery results for a selected invoice send.
type SendSelectedInvoicesResult struct {
	Scope               string
	Sent                int
	Skipped             int
	Failed              int
	NotEmailed          int
	ExcludedZeroBalance int
	ExcludedVoided      int
}

type normalizedSelectedInput struct {
	scope    string
	ids      []uuid.UUID
	note     string
	skipDays int
	override bool
}

type selectedInvoiceRow struct {
	ID           uuid.UUID
	Status       string
	HolderEmail  string
	BalanceCents int
	LastSentAt   *time.Time
}

type classifiedSelectedInvoices struct {
	preview     SelectedInvoicesPreview
	eligibleIDs []uuid.UUID
}

func normalizeSelectedInvoicesInput(in SelectedInvoicesInput) (normalizedSelectedInput, error) {
	if len([]rune(in.Note)) > maxSelectedNoteRunes {
		return normalizedSelectedInput{}, &SelectedInvoicesInputError{
			Message: "The note is too long. Use 2000 characters or fewer.",
			Field:   "note",
		}
	}
	skipDays := defaultSkipSentDays
	if in.SkipSentWithinDays != nil {
		skipDays = *in.SkipSentWithinDays
	}
	if skipDays < 0 {
		return normalizedSelectedInput{}, &SelectedInvoicesInputError{
			Message: "The number of days cannot be negative.",
			Field:   "skipSentWithinDays",
		}
	}
	override := in.OverrideResendWindow != nil && *in.OverrideResendWindow

	hasPeople := len(in.PersonIDs) > 0
	hasPermits := len(in.PermitIDs) > 0
	if hasPeople && hasPermits {
		return normalizedSelectedInput{}, &SelectedInvoicesInputError{
			Message: "Choose either people or permits, not both.",
			Field:   "permitIds",
		}
	}
	if !hasPeople && !hasPermits {
		return normalizedSelectedInput{}, &SelectedInvoicesInputError{
			Message: "Select at least one person or permit.",
			Field:   "personIds",
		}
	}

	scope := selectedScopePeople
	rawIDs := in.PersonIDs
	field := "personIds"
	if hasPermits {
		scope = selectedScopePermits
		rawIDs = in.PermitIDs
		field = "permitIds"
	}

	seen := make(map[uuid.UUID]struct{}, len(rawIDs))
	ids := make([]uuid.UUID, 0, len(rawIDs))
	for _, id := range rawIDs {
		if id == uuid.Nil {
			return normalizedSelectedInput{}, &SelectedInvoicesInputError{
				Message: "Every selected identifier must be valid.",
				Field:   field,
			}
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}

	return normalizedSelectedInput{
		scope:    scope,
		ids:      ids,
		note:     in.Note,
		skipDays: skipDays,
		override: override,
	}, nil
}

func classifySelectedInvoices(scope string, rows []selectedInvoiceRow, skipDays int, override bool, now time.Time) classifiedSelectedInvoices {
	preview := SelectedInvoicesPreview{
		Scope:                scope,
		SkipSentWithinDays:   skipDays,
		OverrideResendWindow: override,
	}
	eligibleIDs := make([]uuid.UUID, 0, len(rows))
	seenInvoices := make(map[uuid.UUID]struct{}, len(rows))
	recipients := make(map[string]struct{}, len(rows))
	cutoff := now.AddDate(0, 0, -skipDays)

	for _, r := range rows {
		if _, ok := seenInvoices[r.ID]; ok {
			continue
		}
		seenInvoices[r.ID] = struct{}{}

		switch {
		case r.Status == "void":
			preview.ExcludedVoidedCount++
		case r.Status != "open" || r.BalanceCents <= 0:
			preview.ExcludedZeroBalanceCount++
		case strings.TrimSpace(r.HolderEmail) == "":
			preview.ExcludedMissingEmailCount++
		case !override && skipDays > 0 && r.LastSentAt != nil && r.LastSentAt.After(cutoff):
			preview.SkippedRecentlySentCount++
		default:
			preview.EligibleCount++
			preview.TotalBalanceCents += r.BalanceCents
			recipients[strings.ToLower(strings.TrimSpace(r.HolderEmail))] = struct{}{}
			eligibleIDs = append(eligibleIDs, r.ID)
		}
	}
	preview.UniqueRecipientCount = len(recipients)
	return classifiedSelectedInvoices{preview: preview, eligibleIDs: eligibleIDs}
}

func (s *Service) listSelectedInvoices(ctx context.Context, tenantID uuid.UUID, norm normalizedSelectedInput) ([]selectedInvoiceRow, error) {
	var out []selectedInvoiceRow
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		if norm.scope == selectedScopePeople {
			rows, e := q.ListInvoicesForSelectedPeople(ctx, norm.ids)
			if e != nil {
				return e
			}
			out = make([]selectedInvoiceRow, 0, len(rows))
			for _, r := range rows {
				out = append(out, selectedInvoiceRow{
					ID:           r.ID,
					Status:       r.Status,
					HolderEmail:  r.HolderEmail,
					BalanceCents: int(r.BalanceCents),
					LastSentAt:   tsPtr(r.LastSentAt),
				})
			}
			return nil
		}
		rows, e := q.ListInvoicesForSelectedPermits(ctx, norm.ids)
		if e != nil {
			return e
		}
		out = make([]selectedInvoiceRow, 0, len(rows))
		for _, r := range rows {
			out = append(out, selectedInvoiceRow{
				ID:           r.ID,
				Status:       r.Status,
				HolderEmail:  r.HolderEmail,
				BalanceCents: int(r.BalanceCents),
				LastSentAt:   tsPtr(r.LastSentAt),
			})
		}
		return nil
	})
	return out, err
}

// PreviewSelectedInvoices resolves selected people or permits inside WithTenantTx into
// deduplicated open unpaid invoices, unique recipient counts, and exclusions.
func (s *Service) PreviewSelectedInvoices(ctx context.Context, tenantID uuid.UUID, in SelectedInvoicesInput, now time.Time) (SelectedInvoicesPreview, error) {
	norm, err := normalizeSelectedInvoicesInput(in)
	if err != nil {
		return SelectedInvoicesPreview{}, err
	}
	rows, err := s.listSelectedInvoices(ctx, tenantID, norm)
	if err != nil {
		return SelectedInvoicesPreview{}, err
	}
	classified := classifySelectedInvoices(norm.scope, rows, norm.skipDays, norm.override, now)
	return classified.preview, nil
}

// SendSelectedInvoices rechecks invoice state and resend rules inside WithTenantTx before
// delivering each eligible invoice email and recording sent, skipped, and failed counts.
func (s *Service) SendSelectedInvoices(ctx context.Context, tenantID, by uuid.UUID, base string, in SelectedInvoicesInput, now time.Time) (SendSelectedInvoicesResult, error) {
	norm, err := normalizeSelectedInvoicesInput(in)
	if err != nil {
		return SendSelectedInvoicesResult{}, err
	}
	rows, err := s.listSelectedInvoices(ctx, tenantID, norm)
	if err != nil {
		return SendSelectedInvoicesResult{}, err
	}
	classified := classifySelectedInvoices(norm.scope, rows, norm.skipDays, norm.override, now)
	res := SendSelectedInvoicesResult{
		Scope:               norm.scope,
		Skipped:             classified.preview.SkippedRecentlySentCount,
		NotEmailed:          classified.preview.ExcludedMissingEmailCount,
		ExcludedZeroBalance: classified.preview.ExcludedZeroBalanceCount,
		ExcludedVoided:      classified.preview.ExcludedVoidedCount,
	}

	cutoff := now.AddDate(0, 0, -norm.skipDays)
	for _, invID := range classified.eligibleIDs {
		var fresh gen.GetInvoiceSendStateRow
		var found bool
		err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
			row, e := q.GetInvoiceSendState(ctx, invID)
			if errors.Is(e, pgx.ErrNoRows) {
				return nil
			}
			if e != nil {
				return e
			}
			fresh = row
			found = true
			return nil
		})
		if err != nil {
			return res, err
		}
		if !found {
			continue
		}
		switch {
		case fresh.Status == "void":
			res.ExcludedVoided++
			continue
		case fresh.Status != "open" || fresh.BalanceCents <= 0:
			res.ExcludedZeroBalance++
			continue
		case strings.TrimSpace(fresh.HolderEmail) == "":
			res.NotEmailed++
			continue
		case !norm.override && norm.skipDays > 0 && fresh.LastSentAt.Valid && fresh.LastSentAt.Time.After(cutoff):
			res.Skipped++
			continue
		}

		if err := s.SendInvoice(ctx, tenantID, invID, base, norm.note); errors.Is(err, ErrNoRecipient) {
			res.NotEmailed++
			continue
		} else if errors.Is(err, ErrInvoiceVoid) {
			res.ExcludedVoided++
			continue
		} else if err != nil {
			slog.ErrorContext(ctx, "invoices: send selected invoice failed", "tenant", tenantID, "invoice", invID, "err", err)
			res.Failed++
			continue
		}
		s.RecordInvoiceEmailed(ctx, tenantID, invID, by, norm.note)
		res.Sent++
	}
	return res, nil
}
