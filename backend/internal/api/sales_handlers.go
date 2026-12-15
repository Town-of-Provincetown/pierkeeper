package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/sales"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// salesActor is the staff member making the change, for the admin audit log.
func salesActor(ctx context.Context) sales.Actor {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return sales.Actor{}
	}
	a := sales.Actor{Email: id.RealEmail()}
	if rid := id.RealIdentityID(); rid != uuid.Nil {
		a.IdentityID = &rid
	}
	if uid := id.RealUserID(); uid != uuid.Nil {
		a.UserID = &uid
	}
	return a
}

// salesRefusal unwraps a *sales.Error into its status and the ErrorResponse envelope.
func salesRefusal(err error) (int, ErrorResponse, bool) {
	if se, ok := errors.AsType[*sales.Error](err); ok {
		return se.Status, ErrorResponse{Message: se.Message, Field: fieldPtr(se.Field)}, true
	}
	return 0, ErrorResponse{}, false
}

func productToAPI(p sales.Product) Product {
	return Product{
		Id: p.ID, Name: p.Name, Unit: p.Unit, PriceCents: p.PriceCents,
		GlCodeId: p.GLCodeID, GlCode: p.GLCode, GlCodeUsable: p.GLCodeUsable,
		Active: p.Active, Position: p.Position, SaleCount: p.SaleCount, OnlineSale: OnlineSale(p.OnlineSale),
		RemovedAt: p.RemovedAt,
	}
}

// ListProducts returns the counter-sale catalog (admin).
func (s *Server) ListProducts(ctx context.Context, req ListProductsRequestObject) (ListProductsResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	var (
		rows []sales.Product
		err  error
	)
	if req.Params.Archived != nil && *req.Params.Archived {
		rows, err = s.sales.ListArchivedProducts(ctx, tid)
	} else {
		rows, err = s.sales.ListProducts(ctx, tid)
	}
	if err != nil {
		return nil, err
	}
	out := make([]Product, 0, len(rows))
	for _, p := range rows {
		out = append(out, productToAPI(p))
	}
	return ListProducts200JSONResponse(out), nil
}

// CreateProduct adds a product (admin).
func (s *Server) CreateProduct(ctx context.Context, req CreateProductRequestObject) (CreateProductResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	if req.Body == nil {
		return CreateProduct400JSONResponse(ErrorResponse{Message: "Send the product."}), nil
	}
	b := req.Body
	gl := uuid.UUID(b.GlCodeId)
	name, price := b.Name, b.PriceCents
	in := sales.ProductInput{Name: &name, Unit: b.Unit, PriceCents: &price, Active: b.Active, Position: b.Position, OnlineSale: onlineSalePtr(b.OnlineSale)}
	if gl != uuid.Nil {
		in.GLCodeID = &gl
	}
	p, err := s.sales.CreateProduct(ctx, tid, salesActor(ctx), in)
	if status, body, ok := salesRefusal(err); ok {
		if status == 409 {
			return CreateProduct409JSONResponse(body), nil
		}
		return CreateProduct400JSONResponse(body), nil
	}
	if err != nil {
		return nil, err
	}
	return CreateProduct200JSONResponse(productToAPI(p)), nil
}

// UpdateProduct changes a product; omitted fields are kept (admin).
func (s *Server) UpdateProduct(ctx context.Context, req UpdateProductRequestObject) (UpdateProductResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	if req.Body == nil {
		return UpdateProduct400JSONResponse(ErrorResponse{Message: "Send the changes."}), nil
	}
	b := req.Body
	in := sales.ProductInput{Name: b.Name, Unit: b.Unit, PriceCents: b.PriceCents, Active: b.Active, Position: b.Position, OnlineSale: onlineSalePtr(b.OnlineSale)}
	if b.GlCodeId != nil {
		gl := uuid.UUID(*b.GlCodeId)
		in.GLCodeID = &gl
	}
	p, err := s.sales.UpdateProduct(ctx, tid, req.Id, salesActor(ctx), in)
	if status, body, ok := salesRefusal(err); ok {
		switch status {
		case 404:
			return UpdateProduct404JSONResponse(body), nil
		case 409:
			return UpdateProduct409JSONResponse(body), nil
		}
		return UpdateProduct400JSONResponse(body), nil
	}
	if err != nil {
		return nil, err
	}
	return UpdateProduct200JSONResponse(productToAPI(p)), nil
}

// DeleteProduct deletes a product that was never sold (admin).
func (s *Server) DeleteProduct(ctx context.Context, req DeleteProductRequestObject) (DeleteProductResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	err := s.sales.DeleteProduct(ctx, tid, req.Id, salesActor(ctx))
	if status, body, ok := salesRefusal(err); ok {
		if status == 404 {
			return DeleteProduct404JSONResponse(body), nil
		}
		return DeleteProduct409JSONResponse(body), nil
	}
	if err != nil {
		return nil, err
	}
	return DeleteProduct204Response{}, nil
}

// RestoreProduct restores an archived product (admin), optionally renaming it on conflict.
func (s *Server) RestoreProduct(ctx context.Context, req RestoreProductRequestObject) (RestoreProductResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	var newName *string
	if req.Body != nil {
		newName = req.Body.Name
	}
	p, err := s.sales.RestoreProduct(ctx, tid, req.Id, salesActor(ctx), newName)
	if status, body, ok := salesRefusal(err); ok {
		if status == 404 {
			return RestoreProduct404JSONResponse(body), nil
		}
		return RestoreProduct400JSONResponse(body), nil
	}
	if err != nil {
		return nil, err
	}
	return RestoreProduct200JSONResponse(productToAPI(p)), nil
}

// RecordSale records a counter sale (permission sales.record). A pay_on_phone invoice is
// emailed after the commit (best-effort: the invoice page can send it again).
func (s *Server) RecordSale(ctx context.Context, req RecordSaleRequestObject) (RecordSaleResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	if req.Body == nil {
		return RecordSale400JSONResponse(ErrorResponse{Message: "Send the sale."}), nil
	}
	b := req.Body
	in := sales.SaleInput{
		CustomerUserID: uuid.UUID(b.CustomerUserId), Settlement: string(b.Settlement),
		Reference: strOrEmpty(b.Reference), Note: strOrEmpty(b.Note),
	}
	if b.Method != nil {
		in.Method = string(*b.Method)
	}
	for _, l := range b.Lines {
		in.Lines = append(in.Lines, sales.SaleLine{ProductID: uuid.UUID(l.ProductId), Quantity: l.Quantity})
	}
	res, err := s.sales.RecordSale(ctx, tid, salesActor(ctx), in)
	if status, body, ok := salesRefusal(err); ok {
		if status == 409 {
			return RecordSale409JSONResponse(body), nil
		}
		return RecordSale400JSONResponse(body), nil
	}
	if err != nil {
		return nil, err
	}
	out := SaleResult{
		SaleId: res.SaleID, TotalCents: res.TotalCents, Settlement: SaleResultSettlement(res.Settlement),
		CustomerUserId: res.CustomerID, CustomerName: res.CustomerName, Lines: []SoldLine{},
	}
	for _, l := range res.Lines {
		out.Lines = append(out.Lines, SoldLine{ChargeId: l.ChargeID, ProductId: l.ProductID, Description: l.Description,
			Quantity: l.Quantity, AmountCents: l.AmountCents})
	}
	if res.Method != "" {
		m := SaleResultMethod(res.Method)
		out.Method = &m
	}
	if res.InvoiceID != nil {
		id := openapi_types.UUID(*res.InvoiceID)
		out.InvoiceId = &id
	}
	if res.Payment != "" {
		p := SaleResultPayment(res.Payment)
		out.Payment = &p
	}
	if res.Settlement == sales.SettleAccount {
		v := res.AccountUnpaidCents
		out.AccountUnpaidCents = &v
	}
	if res.Settlement == sales.SettlePayOnPhone && res.InvoiceID != nil {
		if e := s.apps.SendInvoice(ctx, tid, *res.InvoiceID, baseFrom(ctx), in.Note); e != nil {
			slog.ErrorContext(ctx, "sales: email invoice", "detail", fmt.Sprintf("sales: email invoice %s", res.InvoiceID), "err", e)
			msg := "The sale is recorded, but the invoice email was not sent. Send it from the invoice."
			out.Message = &msg
		}
	}
	return RecordSale200JSONResponse(out), nil
}

// BillAccounts bills unbilled account purchases, one invoice per customer (admin).
// The cut-off is the end of throughDate in the tz time zone (default UTC, and today there).
// Optional chargeIds and customerUserId narrow which unbilled purchases are included.
func (s *Server) BillAccounts(ctx context.Context, req BillAccountsRequestObject) (BillAccountsResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	loc := time.UTC
	if req.Params.Tz != nil && *req.Params.Tz != "" {
		l, err := time.LoadLocation(*req.Params.Tz)
		if err != nil {
			return BillAccounts400JSONResponse(ErrorResponse{Message: "Choose a known time zone, such as America/New_York.", Field: fieldPtr("tz")}), nil
		}
		loc = l
	}
	through := time.Now().In(loc)
	note := ""
	var chargeIDs *[]uuid.UUID
	var customerUserID *uuid.UUID
	if req.Body != nil {
		if req.Body.ThroughDate != nil {
			through = req.Body.ThroughDate.Time
		}
		note = strOrEmpty(req.Body.Note)
		if req.Body.ChargeIds != nil {
			ids := make([]uuid.UUID, len(*req.Body.ChargeIds))
			for i, id := range *req.Body.ChargeIds {
				ids[i] = uuid.UUID(id)
			}
			chargeIDs = &ids
		}
		if req.Body.CustomerUserId != nil {
			cid := uuid.UUID(*req.Body.CustomerUserId)
			customerUserID = &cid
		}
	}
	if len([]rune(note)) > maxInvoiceNote {
		return BillAccounts400JSONResponse(ErrorResponse{Message: "The note is too long. Use 2000 characters or fewer.", Field: fieldPtr("note")}), nil
	}
	dry := req.Params.DryRun != nil && *req.Params.DryRun
	res, err := s.sales.BillAccounts(ctx, tid, salesActor(ctx), sales.BillAccountsInput{
		ThroughDay:     through,
		Location:       loc,
		DryRun:         dry,
		ChargeIDs:      chargeIDs,
		CustomerUserID: customerUserID,
	})
	if status, body, ok := salesRefusal(err); ok {
		if status == 409 {
			return BillAccounts409JSONResponse(body), nil
		}
		return BillAccounts400JSONResponse(body), nil
	}
	if err != nil {
		return nil, err
	}
	ids := make([]openapi_types.UUID, 0, len(res.InvoiceIDs))
	ids = append(ids, res.InvoiceIDs...)
	items := make([]BillAccountsItem, 0, len(res.Items))
	for _, it := range res.Items {
		items = append(items, BillAccountsItem{
			ChargeId:       it.ChargeID,
			CustomerUserId: it.CustomerUserID,
			CustomerName:   it.CustomerName,
			Description:    it.Description,
			AmountCents:    it.AmountCents,
			CreatedAt:      it.CreatedAt,
		})
	}
	// Email the invoices after the commit, in the background, so the request returns at once.
	// Best-effort: a failure is logged, and the Payments tab can send an invoice again.
	// A customer with no email address gets no email; the result counts them (NotEmailed).
	if len(res.ToEmail) > 0 {
		bg, base := context.WithoutCancel(ctx), baseFrom(ctx)
		invoices := append([]uuid.UUID(nil), res.ToEmail...)
		go func() {
			for _, id := range invoices {
				if e := s.apps.SendInvoice(bg, tid, id, base, note); e != nil {
					slog.ErrorContext(ctx, "sales: email account invoice", "detail", fmt.Sprintf("sales: email account invoice %s", id), "err", e)
				}
			}
		}()
	}
	day := time.Date(through.Year(), through.Month(), through.Day(), 0, 0, 0, 0, time.UTC)
	return BillAccounts200JSONResponse(BillAccountsResult{
		Invoices: res.Invoices, Customers: res.Customers, TotalCents: res.TotalCents, InvoiceIds: ids, Items: items, DryRun: dry, NotEmailed: res.NotEmailed,
		ThroughDate: openapi_types.Date{Time: day}, TimeZone: loc.String(),
	}), nil
}

func accountToAPI(a sales.Account) CustomerAccount {
	out := CustomerAccount{Allowed: a.Allowed, LimitCents: a.LimitCents, UnbilledCents: a.UnbilledCents,
		UnbilledCount: a.UnbilledCount, UnpaidCents: a.UnpaidCents, Lines: []AccountLine{}}
	for _, l := range a.Lines {
		q, p := l.Quantity, l.UnitPriceCents
		line := AccountLine{Id: l.ID, Description: l.Description, AmountCents: l.AmountCents, CreatedAt: l.CreatedAt,
			Quantity: &q, UnitPriceCents: &p}
		if l.ProductID != nil {
			id := openapi_types.UUID(*l.ProductID)
			line.ProductId = &id
		}
		out.Lines = append(out.Lines, line)
	}
	return out
}

// GetCustomerAccount reads a customer's account (admin).
func (s *Server) GetCustomerAccount(ctx context.Context, req GetCustomerAccountRequestObject) (GetCustomerAccountResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	a, err := s.sales.GetAccount(ctx, tid, req.Id)
	if _, body, ok := salesRefusal(err); ok {
		return GetCustomerAccount404JSONResponse(body), nil
	}
	if err != nil {
		return nil, err
	}
	return GetCustomerAccount200JSONResponse(accountToAPI(a)), nil
}

// SetCustomerAccount allows or stops buying on account and sets the limit (admin).
func (s *Server) SetCustomerAccount(ctx context.Context, req SetCustomerAccountRequestObject) (SetCustomerAccountResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	if req.Body == nil {
		return SetCustomerAccount400JSONResponse(ErrorResponse{Message: "Send the account settings."}), nil
	}
	a, err := s.sales.SetAccount(ctx, tid, req.Id, salesActor(ctx), req.Body.Allowed, req.Body.LimitCents)
	if status, body, ok := salesRefusal(err); ok {
		if status == 404 {
			return SetCustomerAccount404JSONResponse(body), nil
		}
		return SetCustomerAccount400JSONResponse(body), nil
	}
	if err != nil {
		return nil, err
	}
	return SetCustomerAccount200JSONResponse(accountToAPI(a)), nil
}

// GetMyAccount returns the signed-in customer's balance due and unbilled account purchases
// (no GL codes). The resident bar reads it for the balance button.
func (s *Server) GetMyAccount(ctx context.Context, _ GetMyAccountRequestObject) (GetMyAccountResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT || !okI {
		return GetMyAccount401Response{}, nil
	}
	if !id.HasTownRecord() {
		return GetMyAccount200JSONResponse(MyAccount{Lines: []MyAccountLine{}}), nil
	}
	a, err := s.sales.MyAccount(ctx, t.ID, id.MembershipID)
	if err != nil {
		return nil, err
	}
	out := MyAccount{DueCents: a.DueCents, OpenInvoiceCount: a.OpenInvoiceCount, UnbilledCents: a.UnbilledCents, UnbilledCount: a.UnbilledCount,
		AccountAllowed: a.Allowed, LimitCents: a.LimitCents, Lines: []MyAccountLine{}}
	for _, l := range a.Lines {
		out.Lines = append(out.Lines, MyAccountLine{Description: l.Description, AmountCents: l.AmountCents, CreatedAt: l.CreatedAt})
	}
	return GetMyAccount200JSONResponse(out), nil
}

// onlineSalePtr turns the generated enum into the service's string, nil when absent.
func onlineSalePtr(v *OnlineSale) *string {
	if v == nil {
		return nil
	}
	s := string(*v)
	return &s
}

// voidProductLine voids a product line through the sales service (which audits it). handled
// is false for any other kind of charge.
func (s *Server) voidProductLine(ctx context.Context, tid, id uuid.UUID) (bool, error) {
	return s.sales.VoidLine(ctx, tid, id, salesActor(ctx))
}
