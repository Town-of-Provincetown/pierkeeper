package api

import (
	"context"
	"errors"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// ---- service <-> API mapping ----

// chargeToAPI maps a charge for the wire. withGLCode is true only for an admin read: a GL
// code is internal, so a resident's read omits it (the field is absent, not "").
func chargeToAPI(c billing.Charge, withGLCode bool) Charge {
	method, reference := c.Method, c.Reference
	out := Charge{
		Id: c.ID, Kind: ChargeKind(c.Kind), Description: c.Description, AmountCents: c.AmountCents,
		Status: ChargeStatus(c.Status), Method: &method, Reference: &reference,
		PaidAt: c.PaidAt, CreatedAt: c.CreatedAt,
		CardBrand: c.CardBrand, CardLast4: c.CardLast4,
	}
	if c.OnAccount {
		on := true
		out.OnAccount = &on
	}
	if withGLCode {
		gl := c.GLCode
		out.GlCode = &gl
	}
	if c.PermitID != nil {
		id := openapi_types.UUID(*c.PermitID)
		out.PermitId = &id
	}
	if c.ApplicationID != nil {
		id := openapi_types.UUID(*c.ApplicationID)
		out.ApplicationId = &id
	}
	if c.InvoiceID != nil {
		id := openapi_types.UUID(*c.InvoiceID)
		out.InvoiceId = &id
	}
	if c.PaymentID != nil {
		id := openapi_types.UUID(*c.PaymentID)
		out.PaymentId = &id
	}
	if c.HolderUserID != nil {
		id := openapi_types.UUID(*c.HolderUserID)
		out.HolderUserId = &id
		email := c.HolderEmail
		out.HolderEmail = &email
		out.HolderName = c.HolderName
	}
	return out
}

// ---- handlers ----

// ListCharges returns every charge for the tenant (admin), optionally filtered by status.
func (s *Server) ListCharges(ctx context.Context, req ListChargesRequestObject) (ListChargesResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	rows, err := s.billing.List(ctx, tid, req.Params.Status)
	if err != nil {
		return nil, err
	}
	out := make([]Charge, 0, len(rows))
	for _, c := range rows {
		out = append(out, chargeToAPI(c, true))
	}
	return ListCharges200JSONResponse(out), nil
}

// RecordChargePayment records an offline payment (cash/check/other) against an owed charge.
// The recording admin's id is taken from the session (recorded_by). A bad method → 400.
func (s *Server) RecordChargePayment(ctx context.Context, req RecordChargePaymentRequestObject) (RecordChargePaymentResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok || req.Body == nil {
		return RecordChargePayment400Response{}, nil
	}
	id, okI := auth.IdentityFrom(ctx)
	if !okI {
		return RecordChargePayment401Response{}, nil
	}
	reference := ""
	if req.Body.Reference != nil {
		reference = *req.Body.Reference
	}
	err := s.billing.RecordPayment(ctx, tid, req.Id, req.Body.Method, reference, id.RealUserID())
	if errors.Is(err, billing.ErrInvalidMethod) {
		return RecordChargePayment400Response{}, nil
	}
	if errors.Is(err, billing.ErrCheckoutPending) {
		return RecordChargePayment409Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	return RecordChargePayment204Response{}, nil
}

// VoidCharge cancels an owed charge (admin).
func (s *Server) VoidCharge(ctx context.Context, req VoidChargeRequestObject) (VoidChargeResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	// A counter-sale line is voided by the sales service, which writes sale.void_line.
	if handled, err := s.voidProductLine(ctx, tid, req.Id); handled {
		if errors.Is(err, billing.ErrCheckoutPending) {
			return VoidCharge409Response{}, nil
		} else if err != nil {
			return nil, err
		}
		return VoidCharge204Response{}, nil
	} else if err != nil {
		return nil, err
	}
	by := uuid.Nil
	if id, ok := auth.IdentityFrom(ctx); ok {
		by = id.RealUserID()
	}
	if err := s.billing.Void(ctx, tid, req.Id, by); errors.Is(err, billing.ErrCheckoutPending) {
		return VoidCharge409Response{}, nil
	} else if err != nil {
		return nil, err
	}
	return VoidCharge204Response{}, nil
}

// GetMyCharges returns the authenticated user's charges + their outstanding balance
// (sum of amountCents across owed charges). Holder-scoped to the current user.
func (s *Server) GetMyCharges(ctx context.Context, _ GetMyChargesRequestObject) (GetMyChargesResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT || !okI {
		return GetMyCharges401Response{}, nil
	}
	if !id.HasTownRecord() {
		return GetMyCharges200JSONResponse{Charges: []Charge{}}, nil
	}
	rows, err := s.billing.ListMine(ctx, t.ID, id.MembershipID)
	if err != nil {
		return nil, err
	}
	out := make([]Charge, 0, len(rows))
	balance := 0
	for _, c := range rows {
		// An unbilled account purchase is not due yet: it is billed later and listed by
		// GET /me/account, so it is left out of the balance.
		if c.Status == "owed" && !(c.OnAccount && c.InvoiceID == nil) {
			balance += c.AmountCents
		}
		out = append(out, chargeToAPI(c, false))
	}
	return GetMyCharges200JSONResponse{Charges: out, BalanceCents: balance}, nil
}
