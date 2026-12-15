package finance

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// Convenience-fee defaults: Stripe's standard card pricing (2.9% + 30¢), prefilled so a
// pass-through town starts at cost recovery. Stored per tenant in finance_settings.
const (
	FeeModeAbsorb      = "absorb"
	FeeModePassThrough = "pass_through"

	DefaultFeePercentBp  = 290
	DefaultFeeFixedCents = 30

	// Stripe's standard US bank (ACH Direct Debit) pricing: 0.8%, capped at $5.00.
	DefaultAchPercentBp  = 80
	DefaultAchFixedCents = 0
	DefaultAchCapCents   = 500
)

// SettingsError is a refusal of one finance-settings field. errors.Is matches it to
// ErrBadRequest, so callers that only check for a bad request still work.
type SettingsError struct {
	Field   string
	Message string
}

func (e *SettingsError) Error() string        { return e.Message }
func (e *SettingsError) Is(target error) bool { return target == ErrBadRequest }

func settingsErr(field, msg string) error { return &SettingsError{Field: field, Message: msg} }

// FinanceSettings is the per-tenant money configuration: the processing-fee rule.
// PercentBp/FixedCents are the card fee; Ach* are the bank fee.
// ContributionCapCents is the most the municipality covers per payment in absorb mode:
// nil = the whole fee, 0 = nothing. Do not treat nil and 0 as the same value.
type FinanceSettings struct {
	Mode                 string     `json:"convenienceFeeMode"`
	PercentBp            int        `json:"convenienceFeePercentBp"`
	FixedCents           int        `json:"convenienceFeeFixedCents"`
	GLCodeID             *uuid.UUID `json:"convenienceFeeGlCodeId"`
	GLCode               *string    `json:"convenienceFeeGlCode"` // resolved text (read-only)
	AchPercentBp         int        `json:"achFeePercentBp"`
	AchFixedCents        int        `json:"achFeeFixedCents"`
	AchCapCents          int        `json:"achFeeCapCents"`
	ContributionCapCents *int       `json:"contributionCapCents"`
}

func defaultSettings() FinanceSettings {
	return FinanceSettings{
		Mode: FeeModeAbsorb, PercentBp: DefaultFeePercentBp, FixedCents: DefaultFeeFixedCents,
		AchPercentBp: DefaultAchPercentBp, AchFixedCents: DefaultAchFixedCents, AchCapCents: DefaultAchCapCents,
	}
}

// Policy is the fee rule these settings describe, for PayerFeeCents.
func (fs FinanceSettings) Policy() FeePolicy {
	return FeePolicy{
		Mode:            fs.Mode,
		ContributionCap: fs.ContributionCapCents,
		Card:            MethodFee{PercentBp: fs.PercentBp, FixedCents: fs.FixedCents},
		Bank:            MethodFee{PercentBp: fs.AchPercentBp, FixedCents: fs.AchFixedCents, CapCents: fs.AchCapCents},
	}
}

// payerMayPayFee is true when a payer can be charged a fee line: in pass_through, or in
// absorb with a cap on what the municipality covers.
func (fs FinanceSettings) payerMayPayFee() bool {
	return fs.Mode == FeeModePassThrough || fs.ContributionCapCents != nil
}

// GetSettings returns the tenant's finance settings, or the documented defaults when
// no row exists yet (a save creates it — the harbor_settings upsert pattern).
func (s *Service) GetSettings(ctx context.Context, tid uuid.UUID) (FinanceSettings, error) {
	var out FinanceSettings
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var e error
		out, e = loadSettingsTx(ctx, q, tid)
		return e
	})
	return out, err
}

// loadSettingsTx reads the tenant's finance settings inside the caller's transaction, or
// the documented defaults when no row exists yet.
func loadSettingsTx(ctx context.Context, q *gen.Queries, tid uuid.UUID) (FinanceSettings, error) {
	r, err := q.GetFinanceSettings(ctx, tid)
	if errors.Is(err, pgx.ErrNoRows) {
		return defaultSettings(), nil
	}
	if err != nil {
		return FinanceSettings{}, err
	}
	out := FinanceSettings{
		Mode: r.ConvenienceFeeMode, PercentBp: int(r.ConvenienceFeePercentBp), FixedCents: int(r.ConvenienceFeeFixedCents), GLCode: r.ConvenienceFeeGlCode,
		AchPercentBp: int(r.AchFeePercentBp), AchFixedCents: int(r.AchFeeFixedCents), AchCapCents: int(r.AchFeeCapCents),
	}
	if r.ContributionCapCents != nil {
		c := int(*r.ContributionCapCents)
		out.ContributionCapCents = &c
	}
	if r.ConvenienceFeeGlCodeID.Valid {
		id := uuid.UUID(r.ConvenienceFeeGlCodeID.Bytes)
		out.GLCodeID = &id
	}
	return out, nil
}

// SaveSettings validates + upserts the tenant's finance settings. pass_through
// requires a GL code for the fee line (and it must be a registry entry visible under
// this tenant's RLS); check + write run in ONE tenant tx.
func (s *Service) SaveSettings(ctx context.Context, tid uuid.UUID, in FinanceSettings) (FinanceSettings, error) {
	if in.Mode != FeeModeAbsorb && in.Mode != FeeModePassThrough {
		return FinanceSettings{}, settingsErr("convenienceFeeMode", "Choose who covers the processing fee.")
	}
	if in.PercentBp < 0 {
		return FinanceSettings{}, settingsErr("convenienceFeePercentBp", "The card fee percent must be 0 or more.")
	}
	// A rate of 100% or more cannot be passed through: the fee is grossed up so the
	// municipality nets the invoice, and at 100% every cent added is taken again, so no
	// finite total ever nets it. Reject it here rather than let the fee silently fall back.
	if in.PercentBp >= 10000 {
		return FinanceSettings{}, settingsErr("convenienceFeePercentBp", "The card fee percent must be less than 100%.")
	}
	if in.FixedCents < 0 {
		return FinanceSettings{}, settingsErr("convenienceFeeFixedCents", "The card fee fixed part must be 0 or more.")
	}
	if in.AchPercentBp < 0 {
		return FinanceSettings{}, settingsErr("achFeePercentBp", "The bank fee percent must be 0 or more.")
	}
	if in.AchPercentBp >= 10000 {
		return FinanceSettings{}, settingsErr("achFeePercentBp", "The bank fee percent must be less than 100%.")
	}
	if in.AchFixedCents < 0 {
		return FinanceSettings{}, settingsErr("achFeeFixedCents", "The bank fee fixed part must be 0 or more.")
	}
	if in.AchCapCents < 0 {
		return FinanceSettings{}, settingsErr("achFeeCapCents", "The bank fee cap must be 0 or more.")
	}
	// The cap applies to absorb only. PayerFeeCents ignores it in pass_through, but it is
	// kept, so a switch back to absorb does not lose it.
	if in.ContributionCapCents != nil && *in.ContributionCapCents < 0 {
		return FinanceSettings{}, settingsErr("contributionCapCents", "The most the municipality covers must be 0 or more.")
	}
	// A payer who can be charged a fee line needs a GL code to book it to.
	if in.payerMayPayFee() && in.GLCodeID == nil {
		return FinanceSettings{}, settingsErr("convenienceFeeGlCodeId", "Choose a GL code for the fee the payer covers.")
	}
	glID := pgtype.UUID{}
	if in.GLCodeID != nil {
		glID = pgtype.UUID{Bytes: *in.GLCodeID, Valid: true}
	}
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if in.GLCodeID != nil {
			// Locking contract: read the entry FOR SHARE, so a concurrent deactivation
			// (which locks it FOR UPDATE and checks the fee setting) cannot slip through.
			g, e := q.GetGLCodeForShare(ctx, *in.GLCodeID)
			if errors.Is(e, pgx.ErrNoRows) {
				return settingsErr("convenienceFeeGlCodeId", "That GL code does not exist.")
			}
			if e != nil {
				return e
			}
			// A fee the payer may pay is booked to this code, so it must be a real, active one.
			if in.payerMayPayFee() && !billing.GLCodeUsable(g.Code, g.Active) {
				return settingsErr("convenienceFeeGlCodeId", "That GL code is not active. Choose an active GL code for the fee the payer covers.")
			}
		}
		if e := recordSetup(ctx, q, tid, "setup.finance", "/admin/finances",
			map[string]any{"convenienceFeeMode": in.Mode, "percentBp": in.PercentBp, "fixedCents": in.FixedCents},
			func(actor string) string { return actor + " changed the payment fee settings" }); e != nil {
			return e
		}
		return q.UpsertFinanceSettings(ctx, gen.UpsertFinanceSettingsParams{
			TenantID: tid, ConvenienceFeeMode: in.Mode,
			ConvenienceFeePercentBp:  int32(in.PercentBp),
			ConvenienceFeeFixedCents: int32(in.FixedCents),
			ConvenienceFeeGlCodeID:   glID,
			AchFeePercentBp:          int32(in.AchPercentBp),
			AchFeeFixedCents:         int32(in.AchFixedCents),
			AchFeeCapCents:           int32(in.AchCapCents),
			ContributionCapCents:     capToDB(in.ContributionCapCents),
		})
	})
	if err != nil {
		return FinanceSettings{}, err
	}
	return s.GetSettings(ctx, tid)
}

func capToDB(c *int) *int32 {
	if c == nil {
		return nil
	}
	v := int32(*c)
	return &v
}
