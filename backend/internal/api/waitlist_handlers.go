package api

import (
	"context"
	"errors"
	"slices"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/applications"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// ---------- admin (HM) waitlist actions ----------

// WaitlistApplication moves an application onto its permit type's waitlist (→ waitlisted) and
// opens the type's waitlist flag.
func (s *Server) WaitlistApplication(ctx context.Context, req WaitlistApplicationRequestObject) (WaitlistApplicationResponseObject, error) {
	if t, okT := tenancy.FromContext(ctx); okT && !t.AllowsWaitlists() {
		return WaitlistApplication403JSONResponse{Message: "Waitlists are not enabled for this Authority.", Field: fieldPtr("waitlists")}, nil
	}
	err := s.adminAppTransition(ctx, req.Id, noteOf(req.Body), s.apps.Waitlist)
	if errors.Is(err, applications.ErrIllegalTransition) {
		return WaitlistApplication409Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	return WaitlistApplication204Response{}, nil
}

// OfferApplication offers the open spot to a specific waitlisted application (→ offered).
func (s *Server) OfferApplication(ctx context.Context, req OfferApplicationRequestObject) (OfferApplicationResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT || !okI {
		return nil, errNoTenant
	}
	if !t.AllowsWaitlists() {
		return OfferApplication403JSONResponse{Message: "Waitlists are not enabled for this Authority.", Field: fieldPtr("waitlists")}, nil
	}
	err := s.apps.Offer(ctx, t.ID, req.Id, id.RealUserID())
	if errors.Is(err, applications.ErrIllegalTransition) {
		return OfferApplication409Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	return OfferApplication204Response{}, nil
}

// OfferNextWaitlisted offers the open spot to the top waitlisted application for a permit
// type (no-op when the waitlist is empty). The path id is the permit type id.
func (s *Server) OfferNextWaitlisted(ctx context.Context, req OfferNextWaitlistedRequestObject) (OfferNextWaitlistedResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT || !okI {
		return nil, errNoTenant
	}
	if !t.AllowsWaitlists() {
		return OfferNextWaitlisted403JSONResponse{Message: "Waitlists are not enabled for this Authority.", Field: fieldPtr("waitlists")}, nil
	}
	if err := s.apps.OfferNext(ctx, t.ID, req.Id, (*uuid.UUID)(req.Params.MooringFieldId), id.RealUserID()); err != nil {
		return nil, err
	}
	return OfferNextWaitlisted204Response{}, nil
}

// GetWaitlist returns the ordered waitlist for a permit type.
func (s *Server) GetWaitlist(ctx context.Context, req GetWaitlistRequestObject) (GetWaitlistResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return nil, errNoTenant
	}
	if !t.AllowsWaitlists() {
		return GetWaitlist403JSONResponse{Message: "Waitlists are not enabled for this Authority.", Field: fieldPtr("waitlists")}, nil
	}
	entries, err := s.apps.ListWaitlist(ctx, t.ID, req.Params.PermitTypeId, (*uuid.UUID)(req.Params.MooringFieldId))
	if err != nil {
		return nil, err
	}
	out := make([]WaitlistEntry, 0, len(entries))
	for _, w := range entries {
		at := w.WaitlistedAt
		redacted := make([]WaitlistEntryRedactedFields, 0, len(w.RedactedFields))
		for _, f := range w.RedactedFields {
			redacted = append(redacted, WaitlistEntryRedactedFields(f))
		}
		out = append(out, WaitlistEntry{
			Id: w.ID, Status: w.Status, Position: w.Position,
			Email: w.Email, DisplayName: w.DisplayName,
			VesselName: w.VesselName, VesselLengthFt: w.VesselLengthFt,
			WaitlistedAt: &at, MooringFieldId: (*openapi_types.UUID)(w.MooringFieldID),
			MooringFieldName: w.MooringFieldName,
			Suppressed: w.Suppressed, RedactedFields: redacted,
		})
	}
	return GetWaitlist200JSONResponse(out), nil
}

// ---------- applicant offer responses ----------

// AcceptOffer accepts a waitlist offer → approved (mooring) or granted (other modes).
func (s *Server) AcceptOffer(ctx context.Context, req AcceptOfferRequestObject) (AcceptOfferResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT || !okI {
		return AcceptOffer401Response{}, nil
	}
	if !t.AllowsPermits() {
		return AcceptOffer403JSONResponse{Message: "Permits are not enabled for this Authority.", Field: fieldPtr("permits")}, nil
	}
	if !id.HasTownRecord() {
		return AcceptOffer403JSONResponse{Message: "You do not have an account in this town."}, nil
	}
	err := s.apps.AcceptOffer(ctx, t.ID, req.Id, id.MembershipID, baseFrom(ctx))
	var inv applications.ErrInvalidPlacement
	switch {
	case errors.As(err, &inv):
		msg := spatial.PlacementMessage(inv.Reasons)
		fld := "point"
		if slices.Contains(inv.Reasons, "no_available_spot") {
			fld = "inventoryUnitId"
		}
		return AcceptOffer422JSONResponse{Valid: false, Reasons: inv.Reasons, Message: &msg, Field: fieldPtr(fld)}, nil
	case errors.Is(err, applications.ErrNotOwner):
		return AcceptOffer403JSONResponse{Message: "This offer belongs to another account."}, nil
	case errors.Is(err, applications.ErrSpotUnavailable):
		return AcceptOffer409JSONResponse{Message: spotTakenMessage, Field: fieldPtr("inventoryUnitId")}, nil
	case errors.Is(err, applications.ErrUnitNotSold):
		return AcceptOffer400JSONResponse{Message: unitNotSoldMessage, Field: fieldPtr("inventoryUnitId")}, nil
	case errors.Is(err, applications.ErrIllegalTransition):
		return AcceptOffer409JSONResponse{Message: "This offer can't be accepted now. Reload the page."}, nil
	case err != nil:
		return nil, err
	}
	return AcceptOffer204Response{}, nil
}

// DeclineOffer declines a waitlist offer (stay → keep place; else withdraw) and auto-advances
// the next in line.
func (s *Server) DeclineOffer(ctx context.Context, req DeclineOfferRequestObject) (DeclineOfferResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT || !okI {
		return DeclineOffer401Response{}, nil
	}
	if !t.AllowsWaitlists() {
		return DeclineOffer403JSONResponse{Message: "Waitlists are not enabled for this Authority.", Field: fieldPtr("waitlists")}, nil
	}
	if !id.HasTownRecord() {
		return DeclineOffer403JSONResponse{Message: "You do not have an account in this town."}, nil
	}
	if req.Body == nil {
		return DeclineOffer400JSONResponse{Message: "Choose whether to stay on the waitlist."}, nil
	}
	err := s.apps.DeclineOffer(ctx, t.ID, req.Id, id.MembershipID, req.Body.Stay)
	switch {
	case errors.Is(err, applications.ErrNotOwner):
		return DeclineOffer403JSONResponse{Message: "This offer belongs to another account."}, nil
	case errors.Is(err, applications.ErrIllegalTransition):
		return DeclineOffer409Response{}, nil
	case err != nil:
		return nil, err
	}
	return DeclineOffer204Response{}, nil
}
