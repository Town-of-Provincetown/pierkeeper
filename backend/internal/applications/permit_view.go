package applications

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/fields"
)

// PermitLocation is where a permit record sits on the map: a mooring or spot (with a label and
// a GeoJSON point) or none.
type PermitLocation struct {
	Kind  string `json:"kind"` // mooring | spot | none
	Label string `json:"label"`
	Point string `json:"point"` // GeoJSON text or ""
}

// OutstandingItem is one applicant-profile requirement the boater still needs to satisfy before the
// permit can be approved (a required_to_approve field — e.g. an insurance document — not yet filled).
// Fixable inline on the application page via PUT /me/profile.
type OutstandingItem struct {
	FieldKey string         `json:"fieldKey"`
	Label    string         `json:"label"`
	Type     string         `json:"type"`
	Config   map[string]any `json:"config,omitempty"`
}

// PermitInsurance is the insurance policy linked to the permit's vessel (read for the show page).
type PermitInsurance struct {
	InsuredName   string `json:"insuredName"`
	Provider      string `json:"provider"`
	PolicyNumber  string `json:"policyNumber"`
	EffectiveDate string `json:"effectiveDate"` // YYYY-MM-DD or ""
	ExpiryDate    string `json:"expiryDate"`    // YYYY-MM-DD or ""
	// The certificate (a document) the policy was read from, nil = none.
	DocumentID          *uuid.UUID `json:"documentId"`
	LiabilityLimitCents *int64     `json:"liabilityLimitCents"`
	VesselName          string     `json:"vesselName"`
	HullID              string     `json:"hullId"`
}

// PermitRecord is the read-only permit-show-page record spanning the application→permit
// lifecycle. Phase is "application" (not yet granted) or "granted" (immutable). Charges +
// balance are composed by the handler from the billing read, keyed on PermitID/ApplicationID.
type PermitRecord struct {
	Phase          string
	PermitID       *uuid.UUID
	ApplicationID  *uuid.UUID
	Reference      string // human-readable application reference (application phase)
	PermitTypeName string
	PermitNumber   string
	Status             string
	Conditional        bool
	StandardConditions string
	SpecialConditions  string
	PeriodStart        string
	PeriodEnd      string
	Location       *PermitLocation
	VesselName        *string
	VesselType        *string
	VesselLoaFt       *float64
	EffectiveMaxLoaFt *float64
	Vessels           []PermitVessel
	HolderName     *string
	HolderEmail    *string
	ApprovedByName *string
	FieldValues    map[string]any
	// AppliedAt is the original application date/time; PriceCents/BillingPeriod are the permit
	// type's expected cost; Insurance is the policy linked to the application's vessel (nil none).
	AppliedAt     *time.Time
	PriceCents    int
	BillingPeriod string
	// PricingMode says how to read PriceCents: "flat" = the whole fee, "per_foot" = the RATE.
	// EstimatedFeeCents is what the fee actually comes to for THIS record's vessel, computed by
	// billing.PermitFeeCents — the same pure function the grant bills from, so the applicant can
	// never be shown a different number from the one they owe. Nil when the type is unknown.
	PricingMode        string
	MinimumChargeCents int
	EstimatedFeeCents  *int
	Insurance          *PermitInsurance
	// Outstanding is the required-to-approve applicant-profile fields not yet satisfied (application
	// phase). Empty when everything's in order or the record is granted.
	Outstanding []OutstandingItem
	// WaitlistPosition and WaitlistSize are populated in the application phase when status is
	// waitlisted or offered; nil otherwise.
	WaitlistPosition *int
	WaitlistSize     *int
	WaitlistedAt     *time.Time
	RejectedOffers   int
	OfferedMooringID *uuid.UUID
	OfferHistory     []WaitlistOfferEvent
	// Renewal state (granted phase): whether the type is renewable, whether the holder may renew
	// right now (window open), and the grace window length. Zero in the application phase.
	Renewable        bool
	RenewableNow     bool
	RenewalGraceDays int
}

// GetPermitRecord resolves a permit show-page record by key — a permit number, or a permit /
// application UUID — and authorizes the viewer: a tenant admin sees any record in the tenant;
// otherwise the viewer must be the holder/applicant. An unknown key OR an unauthorized viewer
// both return ErrNotFound (don't leak existence). Resolution order: by number → by permit id →
// by the granted permit of an application id → the in-progress application itself.
func (s *Service) GetPermitRecord(ctx context.Context, tenantID, viewerUserID uuid.UUID, isAdmin bool, key string) (PermitRecord, error) {
	key = strings.TrimSpace(key)
	var out PermitRecord
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		// 1. A non-blank permit number.
		if key != "" {
			if r, e := q.GetPermitViewByNumber(ctx, key); e == nil {
				return s.fillGranted(ctx, q, grantedFromByNumber(r), viewerUserID, isAdmin, &out)
			} else if !errors.Is(e, pgx.ErrNoRows) {
				return e
			}
		}
		// 2. A UUID: a permit id, a granted permit's application id, or an in-progress application.
		if id, e := uuid.Parse(key); e == nil {
			if r, e := q.GetPermitViewByID(ctx, id); e == nil {
				return s.fillGranted(ctx, q, grantedFromByID(r), viewerUserID, isAdmin, &out)
			} else if !errors.Is(e, pgx.ErrNoRows) {
				return e
			}
			if r, e := q.GetPermitViewByApplicationID(ctx, pgUUID(&id)); e == nil {
				return s.fillGranted(ctx, q, grantedFromByApplication(r), viewerUserID, isAdmin, &out)
			} else if !errors.Is(e, pgx.ErrNoRows) {
				return e
			}
			if a, e := q.GetApplicationForAdmin(ctx, id); e == nil {
				if e := fillApplication(a, viewerUserID, isAdmin, &out); e != nil {
					return e
				}
				return s.enrichApplicationView(ctx, q, a, isAdmin, &out)
			} else if !errors.Is(e, pgx.ErrNoRows) {
				return e
			}
		}
		return ErrNotFound
	})
	setEstimatedFee(&out)
	return out, err
}

// setEstimatedFee fills EstimatedFeeCents from the record's own pricing policy and vessel.
//
// It runs ONCE, on the way out, for BOTH phases. The application phase and the granted phase
// load their pricing from different queries, and computing this in each of them is how the two
// drift apart. The page must never render PriceCents as the cost: on a per-foot type that is the
// RATE, so a 90 ft boat on an $8/ft mooring showed "$8.00" where the real fee is $720.
func setEstimatedFee(out *PermitRecord) {
	if out.BillingPeriod == "" && out.PriceCents == 0 && out.PricingMode == "" {
		return // no permit type resolved; leave it nil rather than assert a cost
	}
	loa := 0.0
	if out.EffectiveMaxLoaFt != nil {
		loa = *out.EffectiveMaxLoaFt
	} else if out.VesselLoaFt != nil {
		loa = *out.VesselLoaFt
	}
	fee := billing.PermitFeeCents(out.PricingMode, out.PriceCents, loa, out.MinimumChargeCents)
	out.EstimatedFeeCents = &fee
}

// grantedRow is the field-identical projection shared by the three GetPermitViewBy* rows, so
// the fill logic lives once.
type grantedRow struct {
	ID                     uuid.UUID
	ApplicationID          pgtype.UUID
	HolderUserID           uuid.UUID
	PermitNumber           string
	Status                 string
	PeriodStart            pgtype.Date
	PeriodEnd              pgtype.Date
	FieldValues            []byte
	MooringID              pgtype.UUID
	InventoryUnitID        pgtype.UUID
	Conditional            bool
	StandardConditions     string
	SpecialConditions      string
	CreatedAt              pgtype.Timestamptz
	PermitTypeName         string
	PriceCents             int32
	BillingPeriod          string
	PricingMode            string
	MinimumChargeCents     int32
	Renewable              bool
	RenewalGraceDays       int32
	HolderEmail            *string
	HolderName             *string
	UnitLabel              string
	MooringLabel           string
	MooringPointJson       string
	UnitPointJson          string
	VesselName             *string
	VesselType             *string
	VesselLoaFt            *float64
	AppliedAt              pgtype.Timestamptz
	InsuranceInsuredName   *string
	InsuranceProvider      *string
	InsurancePolicyNumber  *string
	InsuranceEffectiveDate pgtype.Date
	InsuranceExpiryDate    pgtype.Date

	InsuranceDocumentID          pgtype.UUID
	InsuranceLiabilityLimitCents *int64
	InsuranceVesselName          *string
	InsuranceHullID              *string
}

func grantedFromByID(r gen.GetPermitViewByIDRow) grantedRow {
	return grantedRow(r)
}
func grantedFromByNumber(r gen.GetPermitViewByNumberRow) grantedRow {
	return grantedRow(r)
}
func grantedFromByApplication(r gen.GetPermitViewByApplicationIDRow) grantedRow {
	return grantedRow(r)
}

// fillGranted authorizes the viewer against a granted permit and populates the record.
func (s *Service) fillGranted(ctx context.Context, q *gen.Queries, r grantedRow, viewerUserID uuid.UUID, isAdmin bool, out *PermitRecord) error {
	if !isAdmin && r.HolderUserID != viewerUserID {
		return ErrNotFound
	}
	permitID := r.ID
	rec := PermitRecord{
		Phase:              "granted",
		PermitID:           &permitID,
		ApplicationID:      pgUUIDPtr(r.ApplicationID),
		PermitTypeName:     r.PermitTypeName,
		PermitNumber:       r.PermitNumber,
		Status:             r.Status,
		Conditional:        r.Conditional,
		StandardConditions: r.StandardConditions,
		SpecialConditions:  r.SpecialConditions,
		PeriodStart:        dateStr(r.PeriodStart),
		PeriodEnd:          dateStr(r.PeriodEnd),
		Location:           grantedLocation(r),
		VesselName:         emptyToNil(r.VesselName),
		VesselType:         emptyToNil(r.VesselType),
		VesselLoaFt:        r.VesselLoaFt,
		HolderName:         r.HolderName,
		HolderEmail:        r.HolderEmail,
		FieldValues:        decodeFieldValues(r.FieldValues),
		Renewable:          r.Renewable,
		RenewalGraceDays:   int(r.RenewalGraceDays),
		RenewableNow:       r.Status == "active" && renewableNow(r.Renewable, dateToPtr(r.PeriodEnd), int(r.RenewalGraceDays), time.Now().UTC()),
		AppliedAt:          tsStr(r.AppliedAt, r.CreatedAt),
		PriceCents:         int(r.PriceCents),
		BillingPeriod:      r.BillingPeriod,
		PricingMode:        r.PricingMode,
		MinimumChargeCents: int(r.MinimumChargeCents),
		Insurance:          insuranceFrom(r.InsuranceInsuredName, r.InsuranceProvider, r.InsurancePolicyNumber, r.InsuranceEffectiveDate, r.InsuranceExpiryDate, r.InsuranceDocumentID, r.InsuranceLiabilityLimitCents, r.InsuranceVesselName, r.InsuranceHullID),
	}
	// Best-effort "approved by": the admin actor on the grant event.
	if rec.ApplicationID != nil {
		if name, e := q.GetGrantApprover(ctx, *rec.ApplicationID); e == nil {
			rec.ApprovedByName = name
		} else if !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		evs, e := loadEvents(ctx, q, *rec.ApplicationID)
		if e != nil {
			return e
		}
		rec.OfferHistory = ComposeWaitlistOfferHistory(evs, isAdmin)
	}
	vrows, e := q.ListPermitVessels(ctx, r.ID)
	if e != nil {
		return e
	}
	var maxApprovedLoa *float64
	for _, vr := range vrows {
		if vr.Status == "removed" {
			continue
		}
		pv := PermitVessel{
			ID:          vr.ID,
			PermitID:    vr.PermitID,
			VesselID:    vr.VesselID,
			VesselName:  vr.VesselName,
			VesselType:  strPtrIfNonEmpty(vr.VesselType),
			VesselLoaFt: floatPtrIfPositive(vr.VesselLoaFt),
			Status:      vr.Status,
			IsPrimary:   vr.IsPrimary,
			ReviewNote:  vr.ReviewNote,
			CreatedAt:   vr.CreatedAt.Time.UTC(),
		}
		if vr.ReviewedAt.Valid {
			t := vr.ReviewedAt.Time.UTC()
			pv.ReviewedAt = &t
		}
		rec.Vessels = append(rec.Vessels, pv)
		if vr.Status == "approved" && vr.VesselLoaFt > 0 {
			if maxApprovedLoa == nil || vr.VesselLoaFt > *maxApprovedLoa {
				l := vr.VesselLoaFt
				maxApprovedLoa = &l
			}
		}
	}
	if maxApprovedLoa != nil {
		rec.EffectiveMaxLoaFt = maxApprovedLoa
	} else {
		rec.EffectiveMaxLoaFt = r.VesselLoaFt
	}
	*out = rec
	return nil
}

// tsStr returns the first valid timestamp (the application date, falling back to the permit's
// created_at), or nil when neither is set.
func tsStr(primary, fallback pgtype.Timestamptz) *time.Time {
	if primary.Valid {
		t := primary.Time.UTC()
		return &t
	}
	if fallback.Valid {
		t := fallback.Time.UTC()
		return &t
	}
	return nil
}

// insuranceFrom builds the linked-insurance view from the joined policy columns, or nil when the
// vessel has no linked policy (all identity fields blank/absent).
func insuranceFrom(insured, provider, policyNo *string, effective, expiry pgtype.Date, doc pgtype.UUID, liability *int64, vessel, hull *string) *PermitInsurance {
	s := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	in := PermitInsurance{
		InsuredName:   s(insured),
		Provider:      s(provider),
		PolicyNumber:  s(policyNo),
		EffectiveDate: dateStr(effective),
		ExpiryDate:    dateStr(expiry),

		DocumentID:          pgUUIDPtr(doc),
		LiabilityLimitCents: liability,
		VesselName:          s(vessel),
		HullID:              s(hull),
	}
	if in.InsuredName == "" && in.Provider == "" && in.PolicyNumber == "" && in.EffectiveDate == "" && in.ExpiryDate == "" {
		return nil
	}
	return &in
}

// enrichApplicationView adds the application-phase cost (the permit type's price) + the insurance
// policy linked to the application's vessel — the same enrichments the granted view JOINs in. Both
// are best-effort (a missing type/policy just leaves them unset).
func (s *Service) enrichApplicationView(ctx context.Context, q *gen.Queries, a gen.GetApplicationForAdminRow, isAdmin bool, out *PermitRecord) error {
	if gi, e := q.GetPermitTypeGrantInfo(ctx, a.PermitTypeID); e == nil {
		out.PriceCents = int(gi.PriceCents)
		out.BillingPeriod = gi.BillingPeriod
		out.PricingMode = gi.PricingMode
		out.MinimumChargeCents = int(gi.MinimumChargeCents)
		out.StandardConditions = gi.StandardConditions
	} else if !errors.Is(e, pgx.ErrNoRows) {
		return e
	}
	if vid := pgUUIDPtr(a.VesselID); vid != nil {
		if ins, e := q.GetVesselInsurance(ctx, *vid); e == nil {
			out.Insurance = &PermitInsurance{
				InsuredName:   ins.InsuredName,
				Provider:      ins.Provider,
				PolicyNumber:  ins.PolicyNumber,
				EffectiveDate: dateStr(ins.EffectiveDate),
				ExpiryDate:    dateStr(ins.ExpiryDate),

				DocumentID:          pgUUIDPtr(ins.DocumentID),
				LiabilityLimitCents: ins.LiabilityLimitCents,
				VesselName:          ins.VesselName,
				HullID:              ins.HullID,
			}
		} else if !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
	}
	// Outstanding requirements: required-to-approve applicant-profile fields not yet satisfied
	// (e.g. an insurance document). Fixable inline on the application page via PUT /me/profile.
	ident, e := holderIdentityID(ctx, q, a.UserID)
	if e != nil {
		return e
	}
	pschema, e := loadProfileSchema(ctx, q)
	if e != nil {
		return e
	}
	pvals, e := loadProfileValues(ctx, q, ident)
	if e != nil {
		return e
	}
	for _, f := range pschema {
		if !fields.RequiredAtApprove(f.Requirement) {
			continue
		}
		def := fields.FieldDef{ID: f.Key, Type: f.Type, Required: true, Options: f.Options}
		if fields.ValidateFieldValues([]fields.FieldDef{def}, pvals) != nil {
			out.Outstanding = append(out.Outstanding, OutstandingItem{
				FieldKey: f.Key, Label: f.Label, Type: f.Type, Config: f.Config,
			})
		}
	}
	out.WaitlistPosition, out.WaitlistSize = waitlistInfo(ctx, q, a.ID, a.Status)
	evs, e := loadEvents(ctx, q, a.ID)
	if e != nil {
		return e
	}
	out.OfferHistory = ComposeWaitlistOfferHistory(evs, isAdmin)
	return nil
}

// grantedLocation resolves a granted permit's location: its mooring, else its inventory unit, else
// none. A spot's point is on the unit's own shape, else on the nearest group above it with a shape
// ("" when no node on its path has one), so the permit page can draw its locator map.
func grantedLocation(r grantedRow) *PermitLocation {
	if r.MooringID.Valid {
		return &PermitLocation{Kind: "mooring", Label: r.MooringLabel, Point: r.MooringPointJson}
	}
	if r.InventoryUnitID.Valid {
		return &PermitLocation{Kind: "spot", Label: r.UnitLabel, Point: r.UnitPointJson}
	}
	return &PermitLocation{Kind: "none"}
}

// fillApplication authorizes the viewer against an in-progress application and populates the
// record (application phase). The applicant is users.id = a.UserID.
func fillApplication(a gen.GetApplicationForAdminRow, viewerUserID uuid.UUID, isAdmin bool, out *PermitRecord) error {
	if !isAdmin && a.UserID != viewerUserID {
		return ErrNotFound
	}
	appID := a.ID
	point := a.ProposedPointJson
	if point == "" {
		point = a.PointJson
	}
	var loc *PermitLocation
	var offeredMooringID *uuid.UUID
	if a.OfferedMooringID.Valid {
		mid := uuid.UUID(a.OfferedMooringID.Bytes)
		offeredMooringID = &mid
		loc = &PermitLocation{Kind: "mooring", Label: a.OfferedMooringLabel, Point: a.OfferedMooringPointJson}
	} else if point != "" {
		loc = &PermitLocation{Kind: "mooring", Point: point}
	} else if a.InventoryUnitID.Valid {
		loc = &PermitLocation{Kind: "spot"}
	} else {
		loc = &PermitLocation{Kind: "none"}
	}
	*out = PermitRecord{
		Phase:            "application",
		ApplicationID:    &appID,
		Reference:        applicationReference(a.CreatedAt.Time, a.ApplicationNumber),
		PermitTypeName:   a.PermitTypeName,
		Status:           a.Status,
		Location:         loc,
		VesselName:       emptyToNil(&a.VesselName),
		VesselType:       emptyToNil(&a.VesselType),
		VesselLoaFt:      a.VesselLoaFt,
		HolderName:       a.ApplicantName,
		HolderEmail:      emptyToNil(&a.ApplicantEmail),
		FieldValues:      decodeFieldValues(a.FieldValues),
		AppliedAt:        tsStr(a.CreatedAt, pgtype.Timestamptz{}),
		WaitlistedAt:     waitlistedAtPtr(a.Status, a.WaitlistedAt),
		RejectedOffers:   int(a.RejectedOffers),
		OfferedMooringID: offeredMooringID,
	}
	return nil
}
