package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/applications"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/finance"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

func appToAPI(a applications.Application) Application {
	out := Application{Id: a.ID, Kind: a.Kind, Status: a.Status, Reference: &a.Reference, Note: &a.Note, Point: &a.PointJSON, ProposedPoint: &a.ProposedPoint, PermitTypeName: &a.PermitTypeName, FieldValues: &a.FieldValues, WaitlistPosition: a.WaitlistPosition, WaitlistSize: a.WaitlistSize, WaitlistedAt: a.WaitlistedAt}
	if a.MooringID != nil {
		if id, err := uuid.Parse(*a.MooringID); err == nil {
			out.MooringId = &id
		}
	}
	return out
}

func (s *Server) Apply(ctx context.Context, req ApplyRequestObject) (ApplyResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok || req.Body == nil {
		return Apply404Response{}, nil
	}
	if !t.AllowsPermits() {
		return Apply403JSONResponse{Message: "Permits are not enabled for this Authority.", Field: fieldPtr("permits")}, nil
	}
	b := req.Body
	in := applications.SubmitInput{Base: baseFrom(ctx), DisallowWaitlists: !t.AllowsWaitlists()}
	if b.Kind != nil {
		in.Kind = *b.Kind
	}
	in.PermitTypeID = (*uuid.UUID)(b.PermitTypeId)
	in.InventoryUnitID = (*uuid.UUID)(b.InventoryUnitId)
	in.VesselID = (*uuid.UUID)(b.VesselId)
	if b.FieldValues != nil {
		in.FieldValues = *b.FieldValues
	}
	if b.Profile != nil {
		in.Profile = *b.Profile
	}
	if b.Note != nil {
		in.Note = *b.Note
	}
	if b.Point != nil {
		raw, _ := json.Marshal(*b.Point)
		s := string(raw)
		in.Point = &s
	}
	in.MooringID = (*uuid.UUID)(b.MooringId)
	in.MooringFieldID = (*uuid.UUID)(b.MooringFieldId)
	if b.Phone != nil {
		in.Phone = *b.Phone
	}
	if b.Vessel != nil {
		if b.Vessel.Name != nil {
			in.VesselName = *b.Vessel.Name
		}
		if b.Vessel.Type != nil {
			in.VesselType = *b.Vessel.Type
		}
		if b.Vessel.LoaFt != nil {
			v := float64(*b.Vessel.LoaFt)
			in.VesselLoaFt = &v
		}
	}
	// Authenticated → reuse the GLOBAL identity (owns vessels/insurance/profile). The membership
	// at this host may not exist yet — Submit auto-joins (creates one) so a logged-in person
	// applying at a NEW municipality never re-enters anything. Anonymous → seamless via email.
	if id, ok := auth.IdentityFrom(ctx); ok {
		idv := id.IdentityID
		in.AuthedIdentityID = &idv
		if id.HasTownRecord() {
			uid := id.MembershipID
			in.AuthedUserID = &uid
		}
	} else if b.Applicant != nil {
		if b.Applicant.Email != nil {
			in.ApplicantEmail = string(*b.Applicant.Email)
		}
		if b.Applicant.DisplayName != nil {
			in.ApplicantName = *b.Applicant.DisplayName
		}
	}

	appID, appStatus, _, err := s.apps.SubmitWithStatus(ctx, t.ID, in)
	var inv applications.ErrInvalidPlacement
	var verr *applications.ValidationError
	switch {
	case errors.As(err, &inv):
		msg := spatial.PlacementMessage(inv.Reasons)
		return Apply422JSONResponse{Valid: false, Reasons: inv.Reasons, Message: &msg, Field: fieldPtr("point")}, nil
	case errors.Is(err, applications.ErrSpotUnavailable):
		return Apply409JSONResponse{Message: spotTakenMessage, Field: fieldPtr("inventoryUnitId")}, nil
	case errors.Is(err, applications.ErrMooringUnavailable):
		return Apply409JSONResponse{Message: "That mooring is no longer available. Choose another.", Field: fieldPtr("mooringId")}, nil
	case errors.Is(err, applications.ErrSoldOut):
		return Apply409JSONResponse{Message: "This permit is sold out. It has no waitlist.", Field: fieldPtr("permitTypeId")}, nil
	case errors.Is(err, applications.ErrWaitlistsDisabled):
		return Apply403JSONResponse{Message: "Waitlists are not enabled for this Authority.", Field: fieldPtr("waitlists")}, nil
	case errors.Is(err, applications.ErrFieldWaitlistClosed):
		return Apply409JSONResponse{Message: "That mooring field's waitlist is closed.", Field: fieldPtr("mooringFieldId")}, nil
	case errors.Is(err, applications.ErrUnitNotSold):
		return Apply400JSONResponse{Message: unitNotSoldMessage, Field: fieldPtr("inventoryUnitId")}, nil
	case errors.Is(err, applications.ErrInvalidPermitType):
		return Apply400JSONResponse{Message: "Choose an active permit type.", Field: fieldPtr("permitTypeId")}, nil
	case errors.Is(err, auth.ErrRecordDeactivated):
		return Apply409JSONResponse{Message: "This account cannot apply in this town. Contact the harbor office."}, nil
	case errors.As(err, &verr):
		return Apply400JSONResponse{Message: verr.Message, Field: fieldPtr(verr.Field)}, nil
	case errors.Is(err, applications.ErrBadRequest):
		msg := "Check the application: a required detail is missing or not valid."
		if d := badRequestDetail(err); d != "" {
			msg = d
		}
		return Apply400JSONResponse{Message: msg}, nil
	case err != nil:
		return nil, err
	}
	return Apply200JSONResponse{Id: appID, Status: appStatus}, nil
}

func (s *Server) ListMyApplications(ctx context.Context, _ ListMyApplicationsRequestObject) (ListMyApplicationsResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT || !okI {
		return ListMyApplications401Response{}, nil
	}
	if !id.HasTownRecord() {
		return ListMyApplications200JSONResponse([]Application{}), nil
	}
	rows, err := s.apps.ListMine(ctx, t.ID, id.MembershipID)
	if err != nil {
		return nil, err
	}
	out := make([]Application, 0, len(rows))
	for _, a := range rows {
		out = append(out, appToAPI(a))
	}
	return ListMyApplications200JSONResponse(out), nil
}

func (s *Server) WithdrawApplication(ctx context.Context, req WithdrawApplicationRequestObject) (WithdrawApplicationResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT || !okI {
		return WithdrawApplication401Response{}, nil
	}
	if !id.HasTownRecord() {
		return WithdrawApplication403Response{}, nil
	}
	err := s.apps.Withdraw(ctx, t.ID, req.Id, id.MembershipID)
	switch {
	case errors.Is(err, applications.ErrNotOwner):
		return WithdrawApplication403Response{}, nil
	case errors.Is(err, applications.ErrIllegalTransition):
		return WithdrawApplication409Response{}, nil
	case err != nil:
		return nil, err
	}
	return WithdrawApplication204Response{}, nil
}

func (s *Server) ListApplicationQueue(ctx context.Context, req ListApplicationQueueRequestObject) (ListApplicationQueueResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return nil, errNoTenant
	}
	rows, err := s.apps.Queue(ctx, t.ID, req.Params.UserId)
	if err != nil {
		return nil, err
	}
	out := make([]QueueApplication, 0, len(rows))
	for _, a := range rows {
		out = append(out, toAPIQueueApp(a))
	}
	return ListApplicationQueue200JSONResponse(out), nil
}

func parseUUIDPtr(p *string) *uuid.UUID {
	if p == nil {
		return nil
	}
	if id, err := uuid.Parse(*p); err == nil {
		return &id
	}
	return nil
}

// adminAppTransition is the shared body of the four admin transition handlers. host is
// threaded so the granted status email can link straight to the holder's permit page.
func (s *Server) adminAppTransition(ctx context.Context, appID uuid.UUID, note *string, fn func(ctx context.Context, tenantID, appID, admin uuid.UUID, host, note string) error) error {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT || !okI {
		return errNoTenant
	}
	n := ""
	if note != nil {
		n = *note
	}
	return fn(ctx, t.ID, appID, id.RealUserID(), baseFrom(ctx), n)
}

func noteOf(b *TransitionRequest) *string {
	if b == nil {
		return nil
	}
	return b.Note
}

func (s *Server) StartReviewApplication(ctx context.Context, req StartReviewApplicationRequestObject) (StartReviewApplicationResponseObject, error) {
	err := s.adminAppTransition(ctx, req.Id, noteOf(req.Body), s.apps.StartReview)
	if errors.Is(err, applications.ErrIllegalTransition) {
		return StartReviewApplication409Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	return StartReviewApplication204Response{}, nil
}

func (s *Server) ApproveApplication(ctx context.Context, req ApproveApplicationRequestObject) (ApproveApplicationResponseObject, error) {
	if t, okT := tenancy.FromContext(ctx); okT && !t.AllowsPermits() {
		return ApproveApplication403JSONResponse{Message: "Permits are not enabled for this Authority.", Field: fieldPtr("permits")}, nil
	}
	err := s.adminAppTransition(ctx, req.Id, noteOf(req.Body), s.apps.Approve)
	if errors.Is(err, applications.ErrIllegalTransition) {
		return ApproveApplication409Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	return ApproveApplication204Response{}, nil
}

func (s *Server) RejectApplication(ctx context.Context, req RejectApplicationRequestObject) (RejectApplicationResponseObject, error) {
	err := s.adminAppTransition(ctx, req.Id, noteOf(req.Body), s.apps.Reject)
	if errors.Is(err, applications.ErrIllegalTransition) {
		return RejectApplication409Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	return RejectApplication204Response{}, nil
}

// toAPIQueueApp maps a service QueueApplication to the generated API model.
func toAPIQueueApp(a applications.QueueApplication) QueueApplication {
	var loa *float32
	if a.VesselLoaFt != nil {
		v := float32(*a.VesselLoaFt)
		loa = &v
	}
	return QueueApplication{
		Id: a.ID, Kind: a.Kind, Status: a.Status, Reference: &a.Reference, Note: &a.Note, Point: &a.PointJSON,
		ApplicantEmail: a.ApplicantEmail, ApplicantName: a.ApplicantName,
		MooringId:      parseUUIDPtr(a.MooringID),
		PermitTypeName: &a.PermitTypeName, FieldValues: &a.FieldValues,
		Phone:            &a.Phone,
		Vessel:           &VesselIntake{Name: &a.VesselName, Type: &a.VesselType, LoaFt: loa},
		WaitlistPosition: a.WaitlistPosition, WaitlistSize: a.WaitlistSize, WaitlistedAt: a.WaitlistedAt,
		PermitNumber: a.PermitNumber, PermitStatus: a.PermitStatus,
		PaymentState: queuePaymentState(a.PaymentState), BalanceCents: &a.BalanceCents,
		PaidCents: &a.PaidCents, FeeCents: a.FeeCents, FeeEstimated: &a.FeeEstimated, PaymentFailed: &a.PaymentFailed,
	}
}

func queuePaymentState(s string) *QueueApplicationPaymentState {
	v := QueueApplicationPaymentState(s)
	return &v
}

// permitToAPI maps a service Permit to the generated API model. Empty dates become a
// nil pointer (JSON null); a non-empty spot label / mooring id round-trips through.
func permitToAPI(p applications.Permit) Permit {
	stdCond := p.StandardConditions
	specCond := p.SpecialConditions
	out := Permit{
		Id: p.ID, PermitTypeId: p.PermitTypeID, PermitTypeName: p.PermitTypeName,
		PermitNumber: &p.PermitNumber, Status: p.Status,
		FieldValues: &p.FieldValues, SpotLabel: p.SpotLabel,
		Conditional: &p.Conditional,
		StandardConditions: &stdCond, SpecialConditions: &specCond,
	}
	if p.PeriodStart != "" {
		out.PeriodStart = &p.PeriodStart
	}
	if p.PeriodEnd != "" {
		out.PeriodEnd = &p.PeriodEnd
	}
	out.MooringId = parseUUIDPtr(p.MooringID)
	// Holder/application identity is populated only by the admin tenant read; the
	// holder-scoped /permits/mine read leaves them zero, so they're omitted there.
	if p.HolderUserID != uuid.Nil {
		hid := p.HolderUserID
		out.HolderUserId = &hid
	}
	if p.HolderEmail != "" {
		out.HolderEmail = &p.HolderEmail
	}
	out.HolderName = p.HolderName
	out.ApplicationId = p.ApplicationID
	return out
}

func (s *Server) ListMyPermits(ctx context.Context, _ ListMyPermitsRequestObject) (ListMyPermitsResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT || !okI {
		return ListMyPermits401Response{}, nil
	}
	if !id.HasTownRecord() {
		return ListMyPermits200JSONResponse([]Permit{}), nil
	}
	rows, err := s.apps.ListMyPermits(ctx, t.ID, id.MembershipID)
	if err != nil {
		return nil, err
	}
	out := make([]Permit, 0, len(rows))
	for _, p := range rows {
		out = append(out, permitToAPI(p))
	}
	return ListMyPermits200JSONResponse(out), nil
}

func (s *Server) GetMyPermit(ctx context.Context, req GetMyPermitRequestObject) (GetMyPermitResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT || !okI {
		return GetMyPermit401Response{}, nil
	}
	if !t.AllowsPermits() {
		return GetMyPermit403JSONResponse{Message: "Permits are not enabled for this Authority.", Field: fieldPtr("permits")}, nil
	}
	if !id.HasTownRecord() {
		return GetMyPermit404Response{}, nil
	}
	p, err := s.apps.GetMyPermit(ctx, t.ID, id.MembershipID, req.Id)
	if errors.Is(err, applications.ErrNotFound) {
		return GetMyPermit404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	return GetMyPermit200JSONResponse(permitDetailToAPI(p)), nil
}

// permitDetailToAPI maps a service PermitDetail to the generated API model — the Permit
// fields plus the type price/period and the nullable vessel snapshot.
func permitDetailToAPI(p applications.PermitDetail) PermitDetail {
	base := permitToAPI(p.Permit)
	out := PermitDetail{
		Id: base.Id, PermitTypeId: base.PermitTypeId, PermitTypeName: base.PermitTypeName,
		PermitNumber: base.PermitNumber, Status: base.Status,
		PeriodStart: base.PeriodStart, PeriodEnd: base.PeriodEnd,
		FieldValues: base.FieldValues, SpotLabel: base.SpotLabel,
		MooringId: base.MooringId, Conditional: base.Conditional,
		StandardConditions: base.StandardConditions, SpecialConditions: base.SpecialConditions,
		PriceCents: &p.PriceCents, BillingPeriod: &p.BillingPeriod,
		VesselName: p.VesselName, VesselType: p.VesselType,
		Renewable: &p.Renewable, RenewableNow: &p.RenewableNow, RenewalGraceDays: &p.RenewalGraceDays,
	}
	if p.VesselLoaFt != nil {
		v := float32(*p.VesselLoaFt)
		out.VesselLoaFt = &v
	}
	return out
}

// GetPermitView returns the read-only permit show-page record (application or granted phase),
// resolved by permit number or UUID and holder-or-admin scoped (tenant from context,
// convention #4). Unknown key OR an unauthorized viewer → 404 (don't leak existence). Charges
// + balance are composed from the billing read.
func (s *Server) GetPermitView(ctx context.Context, req GetPermitViewRequestObject) (GetPermitViewResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT || !okI {
		return GetPermitView401Response{}, nil
	}
	if !id.HasTownRecord() && !id.IsAdminHere() {
		return GetPermitView404Response{}, nil
	}
	isAdmin := id.IsAdminHere()
	rec, err := s.apps.GetPermitRecord(ctx, t.ID, id.MembershipID, isAdmin, req.Key)
	if errors.Is(err, applications.ErrNotFound) {
		return GetPermitView404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	charges, balance, err := s.billing.ListForPermitRecord(ctx, t.ID, rec.PermitID, rec.ApplicationID)
	if err != nil {
		return nil, err
	}
	// forAdmin: the record adds email delivery telemetry and the harbormaster's notes for an admin.
	activity, err := s.apps.ListPermitActivity(ctx, t.ID, rec.PermitID, rec.ApplicationID, isAdmin)
	if err != nil {
		return nil, err
	}
	return GetPermitView200JSONResponse(permitRecordToAPI(rec, charges, balance, activity, isAdmin)), nil
}

// permitRecordToAPI maps a service PermitRecord (+ the composed charges/balance/activity) to the
// generated PermitView model. The activity list is always present in the response, possibly empty.
// forAdmin adds what only an admin reads (the charges' GL codes).
func permitRecordToAPI(rec applications.PermitRecord, charges []billing.Charge, balance int, activity []applications.ActivityEntry, forAdmin bool) PermitView {
	out := PermitView{
		Phase:            rec.Phase,
		PermitTypeName:   rec.PermitTypeName,
		Status:           rec.Status,
		FieldValues:      rec.FieldValues,
		BalanceCents:     balance,
		Charges:          make([]Charge, 0, len(charges)),
		HolderName:       rec.HolderName,
		HolderEmail:      rec.HolderEmail,
		ApprovedByName:   rec.ApprovedByName,
		VesselName:        rec.VesselName,
		VesselType:        rec.VesselType,
		EffectiveMaxLoaFt: f32p(rec.EffectiveMaxLoaFt),
		WaitlistPosition:  rec.WaitlistPosition,
		WaitlistSize:      rec.WaitlistSize,
		WaitlistedAt:      rec.WaitlistedAt,
		RejectedOffers:    &rec.RejectedOffers,
	}
	if forAdmin && rec.OfferedMooringID != nil {
		u := openapi_types.UUID(*rec.OfferedMooringID)
		out.OfferedMooringId = &u
	}
	if len(rec.OfferHistory) > 0 {
		oh := make([]WaitlistOfferEvent, 0, len(rec.OfferHistory))
		for _, ev := range rec.OfferHistory {
			item := WaitlistOfferEvent{
				Outcome:   WaitlistOfferEventOutcome(ev.Outcome),
				ActorKind: WaitlistOfferEventActorKind(ev.ActorKind),
				Summary:   ev.Summary,
				At:        ev.At,
			}
			if ev.ActorName != "" {
				name := ev.ActorName
				item.ActorName = &name
			}
			oh = append(oh, item)
		}
		out.OfferHistory = &oh
	}
	if len(rec.Vessels) > 0 {
		vs := make([]PermitVessel, 0, len(rec.Vessels))
		for _, pv := range rec.Vessels {
			vs = append(vs, permitVesselToAPI(pv))
		}
		out.Vessels = &vs
	}
	if rec.Phase == "granted" {
		out.Renewable = &rec.Renewable
		out.RenewableNow = &rec.RenewableNow
		grace := rec.RenewalGraceDays
		out.RenewalGraceDays = &grace
	}
	out.AppliedAt = rec.AppliedAt
	price := rec.PriceCents
	out.PriceCents = &price
	// PriceCents is the RATE on a per-foot type, so the page must never render it as the
	// cost. EstimatedFeeCents is what this record's vessel actually comes to.
	if rec.PricingMode != "" {
		pm := PermitViewPricingMode(rec.PricingMode)
		out.PricingMode = &pm
	}
	minCharge := rec.MinimumChargeCents
	out.MinimumChargeCents = &minCharge
	out.EstimatedFeeCents = rec.EstimatedFeeCents
	// What the charges amount to, by the same precedence the invoice uses. The page must not
	// infer this from balanceCents: refunded charges leave a zero balance and have not been
	// paid, and a record with no charges has not been paid either.
	state := PermitViewPaymentStateUnbilled
	if len(charges) > 0 {
		statuses := make([]string, 0, len(charges))
		for _, c := range charges {
			statuses = append(statuses, c.Status)
		}
		state = PermitViewPaymentState(billing.StatusForLines(statuses))
	}
	out.PaymentState = &state
	if rec.BillingPeriod != "" {
		bp := rec.BillingPeriod
		out.BillingPeriod = &bp
	}
	if rec.Insurance != nil {
		out.Insurance = &PermitInsurance{
			InsuredName:   rec.Insurance.InsuredName,
			Provider:      rec.Insurance.Provider,
			PolicyNumber:  rec.Insurance.PolicyNumber,
			EffectiveDate: rec.Insurance.EffectiveDate,
			ExpiryDate:    rec.Insurance.ExpiryDate,

			DocumentId:          rec.Insurance.DocumentID,
			LiabilityLimitCents: rec.Insurance.LiabilityLimitCents,
			VesselName:          strPtrIfSet(rec.Insurance.VesselName),
			HullId:              strPtrIfSet(rec.Insurance.HullID),
		}
	}
	if len(rec.Outstanding) > 0 {
		items := make([]OutstandingItem, 0, len(rec.Outstanding))
		for _, o := range rec.Outstanding {
			it := OutstandingItem{FieldKey: o.FieldKey, Label: o.Label, Type: o.Type}
			if len(o.Config) > 0 {
				cfg := o.Config
				it.Config = &cfg
			}
			items = append(items, it)
		}
		out.Outstanding = &items
	}
	for _, c := range charges {
		out.Charges = append(out.Charges, chargeToAPI(c, forAdmin))
	}
	if rec.PermitID != nil {
		u := openapi_types.UUID(*rec.PermitID)
		out.PermitId = &u
	}
	if rec.ApplicationID != nil {
		u := openapi_types.UUID(*rec.ApplicationID)
		out.ApplicationId = &u
	}
	if rec.Reference != "" {
		out.Reference = &rec.Reference
	}
	if rec.PermitNumber != "" {
		out.PermitNumber = &rec.PermitNumber
	}
	cond := rec.Conditional
	out.Conditional = &cond
	stdCond := rec.StandardConditions
	out.StandardConditions = &stdCond
	specCond := rec.SpecialConditions
	out.SpecialConditions = &specCond
	if rec.PeriodStart != "" {
		out.PeriodStart = &rec.PeriodStart
	}
	if rec.PeriodEnd != "" {
		out.PeriodEnd = &rec.PeriodEnd
	}
	if rec.VesselLoaFt != nil {
		v := float32(*rec.VesselLoaFt)
		out.VesselLoaFt = &v
	}
	if rec.Location != nil {
		loc := PermitLocation{Kind: rec.Location.Kind}
		if rec.Location.Label != "" {
			l := rec.Location.Label
			loc.Label = &l
		}
		if rec.Location.Point != "" {
			p := rec.Location.Point
			loc.Point = &p
		}
		out.Location = &loc
	}
	entries := make([]ActivityEntry, 0, len(activity))
	for _, a := range activity {
		entry := ActivityEntry{
			Kind: ActivityEntryKind(a.Kind), At: a.At, ActorKind: ActivityEntryActorKind(a.ActorKind),
			ActorName: a.ActorName, Summary: a.Summary, Detail: a.Detail,
		}
		if a.Body != "" {
			body := a.Body
			entry.Body = &body
		}
		if a.Email != nil {
			rec := toAPIEmailActivity([]applications.EmailRecordDTO{*a.Email})[0]
			entry.Email = &rec
		}
		entries = append(entries, entry)
	}
	out.Activity = &entries
	return out
}

// RenewPermit lets a boater self-renew their permit (holder-scoped): it extends the term and
// clears the permit number (→ pending; the HM assigns a new one). The tenant comes from context
// (convention #4); ErrNotRenewable → 409 (window closed / non-renewable), ErrNotFound → 404.
func (s *Server) RenewPermit(ctx context.Context, req RenewPermitRequestObject) (RenewPermitResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT || !okI {
		return RenewPermit401Response{}, nil
	}
	if !id.HasTownRecord() {
		return RenewPermit404Response{}, nil
	}
	if !t.AllowsPermits() {
		return RenewPermit403JSONResponse{Message: "Permits are not enabled for this Authority.", Field: fieldPtr("permits")}, nil
	}
	err := s.apps.RenewPermit(ctx, t.ID, id.MembershipID, req.Id, baseFrom(ctx))
	switch {
	case errors.Is(err, applications.ErrNotFound):
		return RenewPermit404Response{}, nil
	case errors.Is(err, applications.ErrNotRenewable):
		return RenewPermit409Response{}, nil
	case err != nil:
		return nil, err
	}
	return RenewPermit204Response{}, nil
}

func (s *Server) ListPermits(ctx context.Context, req ListPermitsRequestObject) (ListPermitsResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return nil, errNoTenant
	}
	rows, err := s.apps.ListTenantPermits(ctx, t.ID, req.Params.HolderUserId)
	if err != nil {
		return nil, err
	}
	out := make([]Permit, 0, len(rows))
	for _, p := range rows {
		out = append(out, permitToAPI(p))
	}
	return ListPermits200JSONResponse(out), nil
}

// RevokePermit revokes an active permit, freeing its slot (and auto-offering the next
// waitlisted applicant when the type opts in). The tenant comes from context (convention #4).
func (s *Server) RevokePermit(ctx context.Context, req RevokePermitRequestObject) (RevokePermitResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT || !okI {
		return nil, errNoTenant
	}
	refund := req.Body != nil && req.Body.Refund != nil && *req.Body.Refund
	res, status, msg, err := s.revokeOrRefundPermit(ctx, t.ID, req.Id, id.RealUserID(), true, refund)
	switch {
	case err != nil:
		return nil, err
	case status == 404:
		return RevokePermit404Response{}, nil
	case status == 409:
		return RevokePermit409JSONResponse{Message: msg}, nil
	case status == 503:
		return RevokePermit503JSONResponse{Message: msg}, nil
	}
	return RevokePermit200JSONResponse(res), nil
}

// RefundPermit refunds every payment on a permit in full, from the permit's side. Without
// cancelPermit the permit stays active and goes back to unpaid; with it, it is revoked first.
func (s *Server) RefundPermit(ctx context.Context, req RefundPermitRequestObject) (RefundPermitResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT || !okI {
		return nil, errNoTenant
	}
	cancel := req.Body != nil && req.Body.CancelPermit != nil && *req.Body.CancelPermit
	res, status, msg, err := s.revokeOrRefundPermit(ctx, t.ID, req.Id, id.RealUserID(), cancel, true)
	switch {
	case err != nil:
		return nil, err
	case status == 404:
		return RefundPermit404Response{}, nil
	case status == 409:
		return RefundPermit409JSONResponse{Message: msg}, nil
	case status == 503:
		return RefundPermit503JSONResponse{Message: msg}, nil
	}
	return RefundPermit200JSONResponse(res), nil
}

// revokeOrRefundPermit is the one sequence behind "revoke", "revoke and refund", "refund"
// and "refund and cancel". It checks every payment can be refunded BEFORE changing anything,
// revokes (when asked) BEFORE refunding, then refunds each payment in full. Revoking first
// keeps the fee refunded; refunding a permit that stays active puts its fee back as owed.
// It returns the result, or a status (404/409/503) with a message the harbormaster can act on.
func (s *Server) revokeOrRefundPermit(ctx context.Context, tid, permitID, admin uuid.UUID, revoke, refund bool) (RevokeResult, int, string, error) {
	var payments []finance.RefundablePayment
	if refund {
		var err error
		payments, err = s.finance.PaymentsForPermitRefund(ctx, tid, permitID)
		switch {
		case errors.Is(err, finance.ErrNotConfigured):
			return RevokeResult{}, 503, "A card payment needs refunding, but online payments are not configured.", nil
		case errors.Is(err, finance.ErrPaymentClearing):
			return RevokeResult{}, 409, "Wait until the bank payment clears before refunding it.", nil
		case errors.Is(err, finance.ErrNotRefundable):
			return RevokeResult{}, 409, "A payment on this permit was partly refunded in Stripe. Finish that refund in Stripe first.", nil
		case errors.Is(err, billing.ErrCheckoutPending):
			return RevokeResult{}, 409, "An online payment is in progress on this permit's invoice. Try again when it finishes.", nil
		case errors.Is(err, finance.ErrPaymentSpansPermits):
			return RevokeResult{}, 409, "A payment on this permit also paid for another permit. Refund it from the invoice, where you can see everything it covered.", nil
		case err != nil:
			return RevokeResult{}, 0, "", err
		}
		if !revoke && len(payments) == 0 {
			return RevokeResult{}, 409, "Nothing paid on this permit is standing, so there is nothing to refund.", nil
		}
	}
	if revoke {
		err := s.apps.RevokePermit(ctx, tid, permitID, admin)
		switch {
		case errors.Is(err, applications.ErrNotFound):
			return RevokeResult{}, 404, "", nil
		case errors.Is(err, applications.ErrIllegalTransition):
			return RevokeResult{}, 409, "This permit is not active, so it cannot be revoked.", nil
		case err != nil:
			return RevokeResult{}, 0, "", err
		}
	}
	out := RevokeResult{}
	failed := 0
	for _, p := range payments {
		if rerr := s.finance.RefundPayment(ctx, tid, p.ID, admin); rerr != nil {
			slog.ErrorContext(ctx, "permit: refund of payment", "detail", fmt.Sprintf("permit %s: refund of payment %s", permitID, p.ID), "err", rerr)
			failed++
			continue
		}
		out.RefundedCount++
		out.RefundedCents += p.AmountCents
	}
	if failed > 0 {
		lead := "The refund"
		if revoke {
			lead = "The permit is revoked, but the refund"
		}
		return RevokeResult{}, 409, fmt.Sprintf("%s of %d of %d payments failed. Retry the refund from the invoice.", lead, failed, len(payments)), nil
	}
	return out, 0, "", nil
}

// RunExpirationSweep manually runs the permit expiration sweep for the current tenant (the
// daily ticker runs it for all tenants automatically). The tenant comes from context.
func (s *Server) RunExpirationSweep(ctx context.Context, _ RunExpirationSweepRequestObject) (RunExpirationSweepResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return nil, errNoTenant
	}
	processed, err := s.apps.ProcessExpirations(ctx, t.ID, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	return RunExpirationSweep200JSONResponse{Processed: processed}, nil
}

// AssignPermitNumber assigns a permit number to a numberless ("pending") permit, finalizing
// a boater-driven grant. The tenant comes from context (convention #4).
func (s *Server) AssignPermitNumber(ctx context.Context, req AssignPermitNumberRequestObject) (AssignPermitNumberResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT || !okI {
		return nil, errNoTenant
	}
	if req.Body == nil || strings.TrimSpace(req.Body.PermitNumber) == "" {
		return AssignPermitNumber400Response{}, nil
	}
	err := s.apps.AssignPermitNumber(ctx, t.ID, req.Id, id.RealUserID(), req.Body.PermitNumber)
	switch {
	case errors.Is(err, applications.ErrBadRequest):
		return AssignPermitNumber400Response{}, nil
	case errors.Is(err, applications.ErrIllegalTransition):
		// Guarded update affected 0 rows: the permit already has a number, or is unknown.
		return AssignPermitNumber409Response{}, nil
	case err != nil:
		return nil, err
	}
	return AssignPermitNumber204Response{}, nil
}

// GetPendingPermitNumberCount returns the count of active permits awaiting an HM permit
// number (the "Permits" nav badge).
func (s *Server) GetPendingPermitNumberCount(ctx context.Context, _ GetPendingPermitNumberCountRequestObject) (GetPendingPermitNumberCountResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return nil, errNoTenant
	}
	n, err := s.apps.PendingCount(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	return GetPendingPermitNumberCount200JSONResponse{Count: n}, nil
}

func (s *Server) GetOpenApplicationCount(ctx context.Context, _ GetOpenApplicationCountRequestObject) (GetOpenApplicationCountResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return nil, errNoTenant
	}
	n, err := s.apps.OpenCount(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	return GetOpenApplicationCount200JSONResponse{Count: n}, nil
}

func (s *Server) GetApplicationDetail(ctx context.Context, req GetApplicationDetailRequestObject) (GetApplicationDetailResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return nil, errNoTenant
	}
	d, err := s.apps.GetDetail(ctx, t.ID, req.Id)
	if errors.Is(err, pgx.ErrNoRows) {
		return GetApplicationDetail404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	return GetApplicationDetail200JSONResponse(toAPIApplicationDetail(d)), nil
}

// toAPIApplicationDetail maps the service AdminApplicationDetail to the generated API model.
func toAPIApplicationDetail(d applications.AdminApplicationDetail) AdminApplicationDetail {
	created := d.CreatedAt.Format(time.RFC3339)
	suppressed := d.PublicWaitlistSuppressed
	redacted := make([]AdminApplicationDetailPublicWaitlistRedactedFields, 0, len(d.PublicWaitlistRedactedFields))
	for _, f := range d.PublicWaitlistRedactedFields {
		redacted = append(redacted, AdminApplicationDetailPublicWaitlistRedactedFields(f))
	}
	rejectedOffers := d.RejectedOffers
	out := AdminApplicationDetail{
		Id: d.ID, Kind: d.Kind, Status: d.Status, Reference: &d.Reference, Note: &d.Note,
		CreatedAt: &created, Point: &d.PointJSON, ProposedPoint: &d.ProposedPoint,
		MooringId:                    parseUUIDPtr(d.MooringID),
		OfferedMooringId:             d.OfferedMooringID,
		PermitTypeName:               &d.PermitTypeName,
		FieldValues:                  &d.FieldValues,
		WaitlistPosition:             d.WaitlistPosition,
		WaitlistSize:                 d.WaitlistSize,
		WaitlistedAt:                 d.WaitlistedAt,
		RejectedOffers:               &rejectedOffers,
		PublicWaitlistSuppressed:     &suppressed,
		PublicWaitlistRedactedFields: &redacted,
		Applicant:                    toAPIApplicant(d.Applicant),
		VesselSnapshot:               toAPIVesselSnapshot(d.VesselSnapshot),
		Events:                       toAPIEvents(d.Events),
		Messages:                     toAPIMessages(d.Messages),
	}
	if ea := toAPIEmailActivity(d.EmailActivity); len(ea) > 0 {
		out.EmailActivity = &ea
	}
	if d.PermitNumber != "" {
		out.PermitNumber = &d.PermitNumber
	}
	if d.Vessel != nil {
		out.Vessel = toAPIVesselDetail(*d.Vessel)
	}
	return out
}

func toAPIApplicant(a applications.ApplicantSummary) ApplicantSummary {
	complete := a.ProfileComplete
	out := ApplicantSummary{
		UserId: a.UserID, DisplayName: a.DisplayName, Email: a.Email,
		AccountStatus: a.AccountStatus, EmailVerified: a.EmailVerified,
		ProfileComplete: &complete,
	}
	if a.ProfileValues != nil {
		pv := a.ProfileValues
		out.ProfileValues = &pv
	}
	if a.Phone != "" {
		out.Phone = &a.Phone
	}
	if !a.CreatedAt.IsZero() {
		c := a.CreatedAt.Format(time.RFC3339)
		out.CreatedAt = &c
	}
	return out
}

func toAPIVesselSnapshot(v applications.VesselSnapshot) VesselSnapshot {
	out := VesselSnapshot{}
	if v.Name != "" {
		out.Name = &v.Name
	}
	if v.Type != "" {
		out.Type = &v.Type
	}
	if v.LoaFt != nil {
		f := float32(*v.LoaFt)
		out.LoaFt = &f
	}
	if v.DraftFt != nil {
		f := float32(*v.DraftFt)
		out.DraftFt = &f
	}
	return out
}

func toAPIVesselDetail(v applications.VesselDetail) *VesselDetail {
	out := &VesselDetail{
		Id: v.ID, Name: v.Name, TypeName: v.TypeName, LengthFt: float32(v.LengthFt),
		Commercial: v.Commercial, FieldValues: v.FieldValues,
		HeroPhotoId: v.HeroPhotoID, RemovedAt: v.RemovedAt,
	}
	if v.Insurance != nil {
		ins := v.Insurance
		api := &InsuranceDetail{
			Id: ins.ID, InsuredName: ins.InsuredName,
			EffectiveDate: ins.EffectiveDate, ExpiryDate: ins.ExpiryDate,
		}
		if ins.Provider != "" {
			api.Provider = &ins.Provider
		}
		if ins.PolicyNumber != "" {
			api.PolicyNumber = &ins.PolicyNumber
		}
		out.Insurance = api
	}
	return out
}

func toAPIEmailActivity(recs []applications.EmailRecordDTO) []EmailRecord {
	out := make([]EmailRecord, 0, len(recs))
	for _, r := range recs {
		rec := EmailRecord{
			Id: r.ID, Kind: r.Kind, Subject: r.Subject, RecipientEmail: r.RecipientEmail,
			CreatedAt:      r.CreatedAt.Format(time.RFC3339),
			OpenCount:      r.OpenCount,
			ClickCount:     r.ClickCount,
			DeliveredAt:    rfc3339Ptr(r.DeliveredAt),
			FirstOpenedAt:  rfc3339Ptr(r.FirstOpenedAt),
			LastOpenedAt:   rfc3339Ptr(r.LastOpenedAt),
			FirstClickedAt: rfc3339Ptr(r.FirstClickedAt),
			LastClickedAt:  rfc3339Ptr(r.LastClickedAt),
			BouncedAt:      rfc3339Ptr(r.BouncedAt),
			Events:         make([]EmailEventEntry, 0, len(r.Events)),
		}
		if r.ApplicationMessageID != nil {
			rec.ApplicationMessageId = r.ApplicationMessageID
		}
		for _, ev := range r.Events {
			rec.Events = append(rec.Events, EmailEventEntry{
				Type: ev.Type, OccurredAt: ev.OccurredAt.Format(time.RFC3339), ClickedUrl: ev.ClickedURL,
			})
		}
		out = append(out, rec)
	}
	return out
}

// rfc3339Ptr formats a nullable time as an RFC3339 string pointer (nil when nil).
func rfc3339Ptr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.Format(time.RFC3339)
	return &s
}

func toAPIEvents(evs []applications.ApplicationEventDTO) []ApplicationEvent {
	out := make([]ApplicationEvent, 0, len(evs))
	for _, e := range evs {
		ev := ApplicationEvent{
			FromStatus: e.FromStatus, ToStatus: e.ToStatus, ActorKind: e.ActorKind,
			CreatedAt: e.CreatedAt.Format(time.RFC3339),
		}
		if e.ActorName != "" {
			ev.ActorName = &e.ActorName
		}
		if e.Note != "" {
			ev.Note = &e.Note
		}
		out = append(out, ev)
	}
	return out
}

func toAPIMessages(msgs []applications.ApplicationMessageDTO) []ApplicationMessage {
	out := make([]ApplicationMessage, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, ApplicationMessage{
			Id: m.ID, AuthorRole: m.AuthorRole, AuthorName: m.AuthorName,
			Body: m.Body, CreatedAt: m.CreatedAt.Format(time.RFC3339),
		})
	}
	return out
}

// messageToAPI maps a service Message (a single thread entry) to the generated API model.
func messageToAPI(m applications.Message) ApplicationMessage {
	id := m.ID
	return ApplicationMessage{
		Id: &id, AuthorRole: m.AuthorRole, AuthorName: m.AuthorName,
		Body: m.Body, CreatedAt: m.CreatedAt.Format(time.RFC3339),
	}
}

// PostAdminMessage records a plain HM message on the application thread (no status change).
func (s *Server) PostAdminMessage(ctx context.Context, req PostAdminMessageRequestObject) (PostAdminMessageResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT || !okI {
		return nil, errNoTenant
	}
	if !t.AllowsMessaging() {
		return PostAdminMessage403JSONResponse{Message: "Messaging is not enabled for this Authority.", Field: fieldPtr("messaging")}, nil
	}
	if req.Body == nil {
		return PostAdminMessage400Response{}, nil
	}
	m, err := s.apps.PostAdminMessage(ctx, t.ID, req.Id, id.RealUserID(), req.Body.Body, baseFrom(ctx))
	switch {
	case errors.Is(err, applications.ErrBadRequest):
		return PostAdminMessage400Response{}, nil
	case errors.Is(err, applications.ErrNotFound):
		return PostAdminMessage404Response{}, nil
	case err != nil:
		return nil, err
	}
	return PostAdminMessage200JSONResponse(messageToAPI(m)), nil
}

// RequestApplicationInfo records an HM message + moves the application to awaiting_applicant.
func (s *Server) RequestApplicationInfo(ctx context.Context, req RequestApplicationInfoRequestObject) (RequestApplicationInfoResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT || !okI {
		return nil, errNoTenant
	}
	if !t.AllowsMessaging() {
		return RequestApplicationInfo403JSONResponse{Message: "Messaging is not enabled for this Authority.", Field: fieldPtr("messaging")}, nil
	}
	if req.Body == nil {
		return RequestApplicationInfo400Response{}, nil
	}
	err := s.apps.RequestInfo(ctx, t.ID, req.Id, id.RealUserID(), req.Body.Body, baseFrom(ctx))
	switch {
	case errors.Is(err, applications.ErrBadRequest):
		return RequestApplicationInfo400Response{}, nil
	case errors.Is(err, applications.ErrNotFound):
		return RequestApplicationInfo404Response{}, nil
	case errors.Is(err, applications.ErrIllegalTransition):
		return RequestApplicationInfo409Response{}, nil
	case err != nil:
		return nil, err
	}
	return RequestApplicationInfo204Response{}, nil
}

// ListApplicationMessages returns the applicant's own application thread.
func (s *Server) ListApplicationMessages(ctx context.Context, req ListApplicationMessagesRequestObject) (ListApplicationMessagesResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT || !okI {
		return ListApplicationMessages401Response{}, nil
	}
	if !id.HasTownRecord() {
		return ListApplicationMessages404Response{}, nil
	}
	msgs, err := s.apps.ListMessagesForOwner(ctx, t.ID, req.Id, id.MembershipID)
	switch {
	case errors.Is(err, applications.ErrNotOwner):
		return ListApplicationMessages403Response{}, nil
	case errors.Is(err, applications.ErrNotFound):
		return ListApplicationMessages404Response{}, nil
	case err != nil:
		return nil, err
	}
	out := make([]ApplicationMessage, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, messageToAPI(m))
	}
	return ListApplicationMessages200JSONResponse(out), nil
}

// PostApplicantMessage records the applicant's reply (bouncing an awaiting_applicant app back
// to under_review).
func (s *Server) PostApplicantMessage(ctx context.Context, req PostApplicantMessageRequestObject) (PostApplicantMessageResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT || !okI {
		return PostApplicantMessage401Response{}, nil
	}
	if !id.HasTownRecord() {
		return PostApplicantMessage404Response{}, nil
	}
	if !t.AllowsMessaging() {
		return PostApplicantMessage403JSONResponse{Message: "Messaging is not enabled for this Authority.", Field: fieldPtr("messaging")}, nil
	}
	if req.Body == nil {
		return PostApplicantMessage400Response{}, nil
	}
	m, err := s.apps.PostApplicantMessage(ctx, t.ID, req.Id, id.MembershipID, req.Body.Body)
	switch {
	case errors.Is(err, applications.ErrBadRequest):
		return PostApplicantMessage400Response{}, nil
	case errors.Is(err, applications.ErrNotOwner):
		return PostApplicantMessage403JSONResponse{Message: "You cannot post to this application."}, nil
	case errors.Is(err, applications.ErrNotFound):
		return PostApplicantMessage404Response{}, nil
	case err != nil:
		return nil, err
	}
	return PostApplicantMessage200JSONResponse(messageToAPI(m)), nil
}

func (s *Server) ProposeApplication(ctx context.Context, req ProposeApplicationRequestObject) (ProposeApplicationResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT || !okI {
		return nil, errNoTenant
	}
	if !t.AllowsPermits() {
		return ProposeApplication403JSONResponse{Message: "Permits are not enabled for this Authority.", Field: fieldPtr("permits")}, nil
	}
	if req.Body == nil {
		return ProposeApplication400JSONResponse{Message: "The request has no body."}, nil
	}
	raw, _ := json.Marshal(req.Body.Point)
	permit := ""
	if req.Body.PermitNumber != nil {
		permit = *req.Body.PermitNumber
	}
	note := ""
	if req.Body.Note != nil {
		note = *req.Body.Note
	}
	err := s.apps.Propose(ctx, t.ID, req.Id, id.RealUserID(), string(raw), permit, note)
	var inv applications.ErrInvalidPlacement
	switch {
	case errors.As(err, &inv):
		msg := spatial.PlacementMessage(inv.Reasons)
		return ProposeApplication422JSONResponse{Valid: false, Reasons: inv.Reasons, Message: &msg, Field: fieldPtr("point")}, nil
	case errors.Is(err, applications.ErrBadRequest):
		return ProposeApplication400JSONResponse{Message: "Check the proposed location."}, nil
	case errors.Is(err, applications.ErrIllegalTransition):
		return ProposeApplication409Response{}, nil
	case err != nil:
		return nil, err
	}
	return ProposeApplication204Response{}, nil
}

func (s *Server) AcceptProposal(ctx context.Context, req AcceptProposalRequestObject) (AcceptProposalResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT || !okI {
		return AcceptProposal401Response{}, nil
	}
	if !t.AllowsPermits() {
		return AcceptProposal403JSONResponse{Message: "Permits are not enabled for this Authority.", Field: fieldPtr("permits")}, nil
	}
	if !id.HasTownRecord() {
		return AcceptProposal403JSONResponse{Message: "You do not have an account in this town."}, nil
	}
	err := s.apps.Accept(ctx, t.ID, req.Id, id.MembershipID, baseFrom(ctx))
	var inv applications.ErrInvalidPlacement
	switch {
	case errors.As(err, &inv):
		msg := spatial.PlacementMessage(inv.Reasons)
		return AcceptProposal422JSONResponse{Valid: false, Reasons: inv.Reasons, Message: &msg, Field: fieldPtr("point")}, nil
	case errors.Is(err, applications.ErrNotOwner):
		return AcceptProposal403JSONResponse{Message: "This application belongs to another account."}, nil
	case errors.Is(err, applications.ErrSpotUnavailable):
		return AcceptProposal409JSONResponse{Message: spotTakenMessage, Field: fieldPtr("inventoryUnitId")}, nil
	case errors.Is(err, applications.ErrUnitNotSold):
		return AcceptProposal400JSONResponse{Message: unitNotSoldMessage, Field: fieldPtr("inventoryUnitId")}, nil
	case errors.Is(err, applications.ErrIllegalTransition):
		return AcceptProposal409JSONResponse{Message: "This proposal can't be accepted now. Reload the page."}, nil
	case err != nil:
		return nil, err
	}
	return AcceptProposal204Response{}, nil
}

func (s *Server) DeclineProposal(ctx context.Context, req DeclineProposalRequestObject) (DeclineProposalResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT || !okI {
		return DeclineProposal401Response{}, nil
	}
	if !id.HasTownRecord() {
		return DeclineProposal403Response{}, nil
	}
	err := s.apps.Decline(ctx, t.ID, req.Id, id.MembershipID, baseFrom(ctx))
	switch {
	case errors.Is(err, applications.ErrNotOwner):
		return DeclineProposal403Response{}, nil
	case errors.Is(err, applications.ErrIllegalTransition):
		return DeclineProposal409Response{}, nil
	case err != nil:
		return nil, err
	}
	return DeclineProposal204Response{}, nil
}

func (s *Server) GrantApplication(ctx context.Context, req GrantApplicationRequestObject) (GrantApplicationResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT || !okI {
		return nil, errNoTenant
	}
	if !t.AllowsPermits() {
		return GrantApplication403JSONResponse{Message: "Permits are not enabled for this Authority.", Field: fieldPtr("permits")}, nil
	}
	note := ""
	opts := applications.AssignOpts{}
	if req.Body != nil {
		if req.Body.Note != nil {
			note = *req.Body.Note
		}
		if req.Body.PermitNumber != nil {
			opts.PermitNumber = *req.Body.PermitNumber
		}
		if req.Body.Point != nil {
			raw, _ := json.Marshal(*req.Body.Point)
			p := string(raw)
			opts.Point = &p
		}
		if req.Body.Conditional != nil {
			opts.Conditional = *req.Body.Conditional
		}
		if req.Body.FieldValues != nil {
			opts.FieldValues = *req.Body.FieldValues
		}
		if req.Body.SpecialConditions != nil {
			opts.SpecialConditions = *req.Body.SpecialConditions
		}
	}
	err := s.apps.Assign(ctx, t.ID, req.Id, id.RealUserID(), baseFrom(ctx), note, opts)
	var inv applications.ErrInvalidPlacement
	var verr *applications.ValidationError
	switch {
	case errors.As(err, &inv):
		msg := spatial.PlacementMessage(inv.Reasons)
		fld := "point"
		if slices.Contains(inv.Reasons, "no_available_spot") {
			fld = "inventoryUnitId"
		}
		return GrantApplication422JSONResponse{Valid: false, Reasons: inv.Reasons, Message: &msg, Field: fieldPtr(fld)}, nil
	case errors.Is(err, applications.ErrSpecialConditionsTooLong):
		return GrantApplication400JSONResponse{Message: "Special conditions must be 5000 characters or fewer.", Field: fieldPtr("specialConditions")}, nil
	case errors.Is(err, applications.ErrUnitNotSold):
		return GrantApplication400JSONResponse{Message: unitNotSoldMessage, Field: fieldPtr("inventoryUnitId")}, nil
	case errors.Is(err, applications.ErrPermitNumberRequired):
		return GrantApplication400JSONResponse{Message: "Enter the permit number.", Field: fieldPtr("permitNumber")}, nil
	case errors.As(err, &verr):
		return GrantApplication400JSONResponse{Message: verr.Message, Field: fieldPtr(verr.Field)}, nil
	case errors.Is(err, applications.ErrBadRequest):
		msg := "Check the harbormaster's fields: a required value is missing or not valid."
		if d := badRequestDetail(err); d != "" {
			msg = d
		}
		return GrantApplication400JSONResponse{Message: msg}, nil
	// Four different refusals land on 409. Name the one that happened: a bare status forced
	// the web to guess, and it guessed "incomplete profile" for a permit-number collision,
	// which sent a harbormaster to check a profile that was already complete.
	case errors.Is(err, applications.ErrPermitNumberTaken):
		return GrantApplication409JSONResponse{
			Message: "That permit number is already used by another permit in this municipality. Choose a different one.",
			Field:   fieldPtr("permitNumber"),
		}, nil
	case errors.Is(err, applications.ErrProfileIncomplete):
		return GrantApplication409JSONResponse{
			Message: "The applicant's profile is missing something required before this permit can be approved. Open the application to fill it in, or grant conditionally.",
		}, nil
	case errors.Is(err, applications.ErrSpotUnavailable):
		return GrantApplication409JSONResponse{Message: spotTakenMessage, Field: fieldPtr("inventoryUnitId")}, nil
	case errors.Is(err, applications.ErrIllegalTransition):
		return GrantApplication409JSONResponse{
			Message: "This application can't be granted from its current status — it may have been decided already. Reload the queue.",
		}, nil
	case err != nil:
		return nil, err
	}
	return GrantApplication204Response{}, nil
}

// spotTakenMessage is the one refusal for a unit that already holds an active permit. Apply,
// grant and issue all return it with field inventoryUnitId.
const spotTakenMessage = "That spot was just taken. Choose another."

// unitNotSoldMessage is the refusal for a unit the permit type does not sell (or no longer
// sells: the unit or a group above it was retired, or unlinked from the type).
const unitNotSoldMessage = "Choose an open spot that this permit sells."

// badRequestDetail returns the detail that the service wraps around ErrBadRequest, in words
// for a person, or "" when there is none (for example, the missing profile labels).
func badRequestDetail(err error) string {
	if msg := err.Error(); strings.Contains(msg, "missing required") {
		return "Some required details are missing: " + msg[strings.Index(msg, "missing required"):] + "."
	}
	return ""
}

// strPtrIfSet returns a pointer to s, or nil when s is empty (an optional string field).
func strPtrIfSet(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
