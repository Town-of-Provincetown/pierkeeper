package applications

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// Permit is the read DTO for a granted permit instance (the outcome of a granted
// application). Dates render as ISO YYYY-MM-DD strings or empty; field_values jsonb
// becomes a JSON object.
type Permit struct {
	ID             uuid.UUID      `json:"id"`
	PermitTypeID   uuid.UUID      `json:"permitTypeId"`
	PermitTypeName string         `json:"permitTypeName"`
	PermitNumber   string         `json:"permitNumber"`
	Status         string         `json:"status"`
	PeriodStart    string         `json:"periodStart"`
	PeriodEnd      string         `json:"periodEnd"`
	FieldValues    map[string]any `json:"fieldValues"`
	SpotLabel          *string        `json:"spotLabel"`
	MooringID          *string        `json:"mooringId"`
	Conditional        bool           `json:"conditional"`
	StandardConditions string         `json:"standardConditions"`
	SpecialConditions  string         `json:"specialConditions"`
	// Holder/application identity is populated only by the admin tenant read
	// (ListTenantPermits); the holder-scoped read (ListMyPermits) leaves them zero.
	HolderUserID  uuid.UUID  `json:"holderUserId"`
	HolderEmail   string     `json:"holderEmail"`
	HolderName    *string    `json:"holderName"`
	ApplicationID *uuid.UUID `json:"applicationId"`
}

// PermitDetail is the read DTO for the boater-facing single-permit page: the Permit
// fields plus the permit type's price/billing period and the source application's vessel
// snapshot (nullable when granted from a non-vessel application).
type PermitDetail struct {
	Permit
	PriceCents    int      `json:"priceCents"`
	BillingPeriod string   `json:"billingPeriod"`
	VesselName    *string  `json:"vesselName"`
	VesselType    *string  `json:"vesselType"`
	VesselLoaFt   *float64 `json:"vesselLoaFt"`
	// Renewal state for the boater permit page: whether the type is renewable, whether the
	// holder may renew right now (window open), and the grace window length.
	Renewable        bool `json:"renewable"`
	RenewableNow     bool `json:"renewableNow"`
	RenewalGraceDays int  `json:"renewalGraceDays"`
}

// GetMyPermit returns one granted permit held by userID (holder-scoped: RLS to the tenant
// + holder_user_id = me). ErrNotFound when the id isn't the caller's permit.
func (s *Service) GetMyPermit(ctx context.Context, tenantID, userID, permitID uuid.UUID) (PermitDetail, error) {
	var out PermitDetail
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		r, e := q.GetPermitForHolder(ctx, gen.GetPermitForHolderParams{ID: permitID, HolderUserID: userID})
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrNotFound
		} else if e != nil {
			return e
		}
		out = PermitDetail{
			ID: r.ID, PermitTypeID: r.PermitTypeID, PermitTypeName: r.PermitTypeName,
			PermitNumber: r.PermitNumber, Status: r.Status,
			PeriodStart: dateStr(r.PeriodStart), PeriodEnd: dateStr(r.PeriodEnd),
			FieldValues: decodeFieldValues(r.FieldValues),
			SpotLabel:          spotLabelPtr(r.UnitLabel), MooringID: pgUUIDToStr(r.MooringID),
			Conditional:        r.Conditional,
			StandardConditions: r.StandardConditions,
			SpecialConditions:  r.SpecialConditions,
			PriceCents:         int(r.PriceCents),
			BillingPeriod:    r.BillingPeriod,
			VesselName:       emptyToNil(r.VesselName),
			VesselType:       emptyToNil(r.VesselType),
			VesselLoaFt:      r.VesselLoaFt,
			Renewable:        r.Renewable,
			RenewalGraceDays: int(r.RenewalGraceDays),
			RenewableNow:     r.Status == "active" && renewableNow(r.Renewable, dateToPtr(r.PeriodEnd), int(r.RenewalGraceDays), time.Now().UTC()),
		}
		return e
	})
	return out, err
}

// emptyToNil normalizes a nullable vessel snapshot string to nil when empty (the columns
// are NOT NULL DEFAULT ” on the application, so a non-vessel grant reads as "").
func emptyToNil(s *string) *string {
	if s == nil || *s == "" {
		return nil
	}
	return s
}

// ListMyPermits returns the granted permits held by userID (RLS scopes to the tenant;
// the holder filter further scopes to this user).
func (s *Service) ListMyPermits(ctx context.Context, tenantID, userID uuid.UUID) ([]Permit, error) {
	var out []Permit
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		rows, e := q.ListPermitsByHolder(ctx, userID)
		for _, r := range rows {
			out = append(out, Permit{
				ID: r.ID, PermitTypeID: r.PermitTypeID, PermitTypeName: r.PermitTypeName,
				PermitNumber: r.PermitNumber, Status: r.Status,
				PeriodStart: dateStr(r.PeriodStart), PeriodEnd: dateStr(r.PeriodEnd),
				FieldValues: decodeFieldValues(r.FieldValues),
				SpotLabel:          spotLabelPtr(r.UnitLabel), MooringID: pgUUIDToStr(r.MooringID),
				Conditional:        r.Conditional,
				StandardConditions: r.StandardConditions,
				SpecialConditions:  r.SpecialConditions,
			})
		}
		return e
	})
	return out, err
}

// ListTenantPermits returns all granted permits for the tenant (admin view; RLS scopes
// to the tenant), or one holder's when `holder` is set (the admin person page).
func (s *Service) ListTenantPermits(ctx context.Context, tenantID uuid.UUID, holder *uuid.UUID) ([]Permit, error) {
	var out []Permit
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		rows, e := q.ListPermitsForTenant(ctx, pgUUID(holder))
		for _, r := range rows {
			email := ""
			if r.HolderEmail != nil {
				email = *r.HolderEmail
			}
			out = append(out, Permit{
				ID: r.ID, PermitTypeID: r.PermitTypeID, PermitTypeName: r.PermitTypeName,
				PermitNumber: r.PermitNumber, Status: r.Status,
				PeriodStart: dateStr(r.PeriodStart), PeriodEnd: dateStr(r.PeriodEnd),
				FieldValues: decodeFieldValues(r.FieldValues),
				SpotLabel:          spotLabelPtr(r.UnitLabel), MooringID: pgUUIDToStr(r.MooringID),
				Conditional:        r.Conditional,
				StandardConditions: r.StandardConditions,
				SpecialConditions:  r.SpecialConditions,
				HolderUserID:       r.HolderUserID, HolderEmail: email, HolderName: r.HolderName,
				ApplicationID: pgUUIDPtr(r.ApplicationID),
			})
		}
		return e
	})
	return out, err
}

// decodeFieldValues unmarshals a jsonb field_values payload to a map. Absent/invalid
// payloads become an empty (non-nil) map so the API always returns a JSON object.
func decodeFieldValues(b []byte) map[string]any {
	out := map[string]any{}
	if len(b) > 0 {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

// dateToPtr maps a nullable pgtype.Date to a *time.Time (nil when NULL) — used to feed
// renewableNow the permit's period_end.
func dateToPtr(d pgtype.Date) *time.Time {
	if !d.Valid {
		return nil
	}
	t := d.Time
	return &t
}

// dateStr formats a nullable date column as YYYY-MM-DD, or "" when NULL.
func dateStr(d pgtype.Date) string {
	if !d.Valid {
		return ""
	}
	return d.Time.Format("2006-01-02")
}

// pgUUIDPtr maps a nullable pgtype.UUID to a *uuid.UUID (nil when NULL).
func pgUUIDPtr(u pgtype.UUID) *uuid.UUID {
	if !u.Valid {
		return nil
	}
	id := uuid.UUID(u.Bytes)
	return &id
}

// spotLabelPtr maps the COALESCE'd spot label ("" when no spot) to a nullable pointer.
func spotLabelPtr(label string) *string {
	if label == "" {
		return nil
	}
	return &label
}
