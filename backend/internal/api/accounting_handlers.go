package api

import (
	"context"
	"errors"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
)

// GetEarnedReport returns the money received and refunded between two days (admin).
func (s *Server) GetEarnedReport(ctx context.Context, req GetEarnedReportRequestObject) (GetEarnedReportResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	tz := ""
	if req.Params.Tz != nil {
		tz = *req.Params.Tz
	}
	r, err := s.billing.EarnedReport(ctx, tid, req.Params.From.String(), req.Params.To.String(), tz)
	if errors.Is(err, billing.ErrBadRange) {
		return GetEarnedReport400JSONResponse{
			Message: "Choose a start day on or before the end day, in a known time zone.",
			Field:   fieldPtr("from"),
		}, nil
	}
	if err != nil {
		return nil, err
	}
	from, _ := time.Parse("2006-01-02", r.From)
	to, _ := time.Parse("2006-01-02", r.To)
	out := GetEarnedReport200JSONResponse{
		From: openapi_types.Date{Time: from}, To: openapi_types.Date{Time: to}, TimeZone: r.TimeZone,
		CollectedCents: r.CollectedCents, RefundedCents: r.RefundedCents, NetCents: r.NetCents,
		ClearingCents: r.ClearingCents,
		ByGlCode:      glTotalsToAPI(r.ByGLCode),
		ByMethod:      make([]MethodTotal, 0, len(r.ByMethod)),
		Collected:     reportLinesToAPI(r.Collected),
		Refunded:      reportLinesToAPI(r.Refunded),
	}
	for _, m := range r.ByMethod {
		out.ByMethod = append(out.ByMethod, MethodTotal{
			Method: m.Method, CollectedCents: m.CollectedCents, RefundedCents: m.RefundedCents, NetCents: m.NetCents,
		})
	}
	return out, nil
}

// GetOwedReport returns every line still owed, aged today (admin).
func (s *Server) GetOwedReport(ctx context.Context, _ GetOwedReportRequestObject) (GetOwedReportResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	r, err := s.billing.OwedReport(ctx, tid, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	out := GetOwedReport200JSONResponse{
		AsOf: r.AsOf, TotalCents: r.TotalCents,
		ByGlCode: glTotalsToAPI(r.ByGLCode),
		ByHolder: make([]HolderOwed, 0, len(r.ByHolder)),
		Lines:    reportLinesToAPI(r.Lines),
	}
	out.Aging.CurrentCents = r.Aging.CurrentCents
	out.Aging.Days31To60Cents = r.Aging.Days31To60Cents
	out.Aging.Days61To90Cents = r.Aging.Days61To90Cents
	out.Aging.Over90Cents = r.Aging.Over90Cents
	for _, h := range r.ByHolder {
		out.ByHolder = append(out.ByHolder, HolderOwed{
			HolderUserId: h.HolderUserID, Name: h.Name, Email: h.Email,
			OwedCents: h.OwedCents, OldestAt: h.OldestAt, Lines: h.Lines,
		})
	}
	return out, nil
}

func glTotalsToAPI(in []billing.GLTotal) []GLTotal {
	out := make([]GLTotal, 0, len(in))
	for _, t := range in {
		out = append(out, GLTotal{
			GlCode: t.GLCode, Description: t.Description, CollectedCents: t.CollectedCents,
			RefundedCents: t.RefundedCents, NetCents: t.NetCents, OwedCents: t.OwedCents,
		})
	}
	return out
}

func reportLinesToAPI(in []billing.ReportLine) []ReportLine {
	out := make([]ReportLine, 0, len(in))
	for _, l := range in {
		out = append(out, ReportLine{
			ChargeId: l.ChargeID, Kind: l.Kind, Description: l.Description, AmountCents: l.AmountCents,
			GlCode: l.GLCode, Method: l.Method, Reference: l.Reference, At: l.At,
			InvoiceId: l.InvoiceID, InvoiceReference: l.InvoiceReference, HolderUserId: l.HolderUserID,
			HolderName: l.HolderName, HolderEmail: l.HolderEmail, Clearing: l.Clearing, AgeDays: l.AgeDays,
		})
	}
	return out
}
