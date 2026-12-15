package api

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/applications"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// IssuePermit issues a permit for a customer in person (the "Issue a permit" admin action):
// find or create the customer, grant the permit, settle the fee — one request. Every refusal
// says what was wrong (convention #9).
func (s *Server) IssuePermit(ctx context.Context, req IssuePermitRequestObject) (IssuePermitResponseObject, error) {
	tid, ok := adminTenant(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !ok || !okI {
		return nil, errNoTenant
	}
	if t, okT := tenancy.FromContext(ctx); okT && !t.AllowsPermits() {
		return IssuePermit403JSONResponse{Message: "Permits are not enabled for this Authority.", Field: fieldPtr("permits")}, nil
	}
	if req.Body == nil {
		return IssuePermit400JSONResponse(ErrorResponse{Message: "Send the permit to issue."}), nil
	}
	b := req.Body
	if b.CustomerUserId == nil && strings.TrimSpace(deref(b.Email)) == "" {
		return IssuePermit400JSONResponse(ErrorResponse{Message: "Choose a customer, or enter the new customer's email.", Field: fieldPtr("email")}), nil
	}
	in := applications.IssueInput{
		CustomerUserID:  b.CustomerUserId,
		Email:           deref(b.Email),
		Name:            deref(b.Name),
		Phone:           deref(b.Phone),
		PermitTypeID:    b.PermitTypeId,
		InventoryUnitID: b.InventoryUnitId,
		MooringID:       b.MooringId,
		VesselID:        b.VesselId,
		VesselName:      deref(b.VesselName),
		VesselType:      deref(b.VesselType),
		VesselLoaFt:       f64(b.VesselLoaFt),
		PermitNumber:      b.PermitNumber,
		SpecialConditions: deref(b.SpecialConditions),
		Payment:           string(b.Payment),
		Reference:       deref(b.Reference),
	}
	if b.FieldValues != nil {
		in.FieldValues = *b.FieldValues
	}
	if b.HmFieldValues != nil {
		in.HMValues = *b.HmFieldValues
	}
	if b.Method != nil {
		in.Method = string(*b.Method)
	}
	if b.Point != nil {
		raw, _ := json.Marshal(*b.Point)
		pt := string(raw)
		in.Point = &pt
	}
	res, err := s.apps.IssueForCustomer(ctx, tid, id.RealUserID(), baseFrom(ctx), in)
	var placement applications.ErrInvalidPlacement
	var verr *applications.ValidationError
	switch {
	case errors.Is(err, applications.ErrPaymentFailed):
		// Issued, but the fee was not settled: say so, and the harbormaster settles it from the invoice.
		out := issueResultToAPI(res)
		out.Payment = IssueResultPaymentFailed
		msg := "The permit was issued, but the payment was not recorded. Settle it from the invoice."
		out.Message = &msg
		return IssuePermit200JSONResponse(out), nil
	case errors.Is(err, applications.ErrPermitNumberRequired):
		return IssuePermit400JSONResponse(ErrorResponse{Message: "Enter the permit number.", Field: fieldPtr("permitNumber")}), nil
	case errors.Is(err, applications.ErrSpecialConditionsTooLong):
		return IssuePermit400JSONResponse(ErrorResponse{Message: "Special conditions must be 5000 characters or fewer.", Field: fieldPtr("specialConditions")}), nil
	case errors.Is(err, applications.ErrPermitNumberTaken):
		return IssuePermit409JSONResponse(ErrorResponse{Message: "That permit number is already used. Enter another.", Field: fieldPtr("permitNumber")}), nil
	case errors.Is(err, applications.ErrInvalidPermitType):
		return IssuePermit400JSONResponse(ErrorResponse{Message: "Choose an active permit type.", Field: fieldPtr("permitTypeId")}), nil
	case errors.Is(err, applications.ErrSoldOut):
		return IssuePermit409JSONResponse(ErrorResponse{Message: "This permit type is full. Revoke a permit or raise its capacity first.", Field: fieldPtr("permitTypeId")}), nil
	case errors.Is(err, applications.ErrSpotUnavailable):
		return IssuePermit409JSONResponse(ErrorResponse{Message: spotTakenMessage, Field: fieldPtr("inventoryUnitId")}), nil
	case errors.Is(err, applications.ErrUnitNotSold):
		return IssuePermit400JSONResponse(ErrorResponse{Message: unitNotSoldMessage, Field: fieldPtr("inventoryUnitId")}), nil
	case errors.Is(err, applications.ErrMooringUnavailable):
		return IssuePermit409JSONResponse(ErrorResponse{Message: "That mooring is no longer available. Choose another.", Field: fieldPtr("mooringId")}), nil
	case errors.As(err, &placement):
		return IssuePermit422JSONResponse(ErrorResponse{Message: spatial.PlacementMessage(placement.Reasons), Field: fieldPtr("point")}), nil
	case errors.As(err, &verr):
		return IssuePermit400JSONResponse(ErrorResponse{Message: verr.Message, Field: fieldPtr(verr.Field)}), nil
	case errors.Is(err, applications.ErrBadRequest):
		return IssuePermit400JSONResponse(ErrorResponse{Message: issueBadRequest(err, in)}), nil
	case err != nil:
		return nil, err
	}
	return IssuePermit200JSONResponse(issueResultToAPI(res)), nil
}

// issueBadRequest names what is missing, most likely first.
func issueBadRequest(err error, in applications.IssueInput) string {
	if d := badRequestDetail(err); d != "" {
		return d
	}
	if in.Payment == "paid" && in.Method == "" {
		return "Choose how the customer paid: cash, check or other."
	}
	if in.VesselID == nil && (in.VesselName == "" || in.VesselType == "" || in.VesselLoaFt == nil) {
		return "This permit needs the boat: choose one of the customer's vessels, or enter its name, type and length."
	}
	return "Check the permit details: a required answer is missing or not valid."
}

// QuoteIssuePermit prices the permit for the issue form and suggests the next permit number.
func (s *Server) QuoteIssuePermit(ctx context.Context, req QuoteIssuePermitRequestObject) (QuoteIssuePermitResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	loa := 0.0
	if req.Params.LoaFt != nil {
		loa = float64(*req.Params.LoaFt)
	}
	q, err := s.apps.QuoteIssue(ctx, tid, req.Params.PermitTypeId, loa)
	if errors.Is(err, applications.ErrInvalidPermitType) {
		return QuoteIssuePermit400Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	return QuoteIssuePermit200JSONResponse(IssueQuote{FeeCents: q.FeeCents, SuggestedPermitNumber: q.SuggestedPermitNumber}), nil
}

func issueResultToAPI(r applications.IssueResult) IssueResult {
	out := IssueResult{
		ApplicationId: r.ApplicationID, PermitId: r.PermitID, PermitNumber: r.PermitNumber,
		CustomerUserId: r.CustomerUserID, NewCustomer: r.NewCustomer, Conditional: r.Conditional,
		FeeCents: r.FeeCents, Payment: IssueResultPayment(r.Payment),
	}
	if r.InvoiceID != nil {
		id := uuid.UUID(*r.InvoiceID)
		out.InvoiceId = &id
	}
	return out
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func f64(p *float32) *float64 {
	if p == nil {
		return nil
	}
	v := float64(*p)
	return &v
}

// QuoteApplyPermitType is the apply form's fee estimate (public, tenant-scoped).
func (s *Server) QuoteApplyPermitType(ctx context.Context, req QuoteApplyPermitTypeRequestObject) (QuoteApplyPermitTypeResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return QuoteApplyPermitType404Response{}, nil
	}
	loa := 0.0
	if req.Params.LoaFt != nil {
		loa = float64(*req.Params.LoaFt)
	}
	fee, err := s.apps.QuoteFee(ctx, t.ID, req.Id, loa)
	if errors.Is(err, applications.ErrInvalidPermitType) {
		return QuoteApplyPermitType404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	return QuoteApplyPermitType200JSONResponse(FeeQuote{FeeCents: fee}), nil
}
