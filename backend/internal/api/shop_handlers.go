package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"strings"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/sales"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// The shop: products a person buys online from the harbor's home page (tenant host; sign-in
// optional). See AGENTS.md "Products sold online".

// ListShopProducts lists the products sold online. Never a GL code.
func (s *Server) ListShopProducts(ctx context.Context, _ ListShopProductsRequestObject) (ListShopProductsResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return ListShopProducts404Response{}, nil
	}
	rows, err := s.sales.ListShopProducts(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	out := make(ListShopProducts200JSONResponse, 0, len(rows))
	for _, p := range rows {
		out = append(out, ShopProduct{Id: p.ID, Name: p.Name, Unit: p.Unit, PriceCents: p.PriceCents, Buyers: ShopProductBuyers(p.Buyers)})
	}
	return out, nil
}

// CreatePurchase records an online purchase. A signed-in customer buys as themselves (and is
// auto-joined here when they have no membership yet, the apply rule). A guest gives an email:
// the cheap checks run first, so a refused body makes no account; then an unclaimed account
// is found or made, and the purchase carries a token that opens its one invoice.
func (s *Server) CreatePurchase(ctx context.Context, req CreatePurchaseRequestObject) (CreatePurchaseResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return CreatePurchase404Response{}, nil
	}
	if req.Body == nil {
		return CreatePurchase400JSONResponse(ErrorResponse{Message: "Send the purchase."}), nil
	}
	b := req.Body
	in := sales.PurchaseInput{Settlement: string(b.Settlement)}
	for _, l := range b.Lines {
		in.Lines = append(in.Lines, sales.SaleLine{ProductID: uuid.UUID(l.ProductId), Quantity: l.Quantity})
	}

	id, signedIn := auth.IdentityFrom(ctx)
	switch {
	case signedIn && id.HasTownRecord():
		in.Buyer, in.SignedIn = id.MembershipID, true
	case signedIn:
		// A member of another municipality (including a phone-only account) buying here for the first time joins this one.
		if err := sales.CheckPurchaseLines(in.Lines); err != nil {
			return purchaseRefusal(err), nil
		}
		member, created, err := s.auth.EnsureTownRecord(ctx, t.ID, id.IdentityID)
		if errors.Is(err, auth.ErrRecordDeactivated) {
			return CreatePurchase409JSONResponse(ErrorResponse{Message: "Your account is deactivated in this municipality."}), nil
		}
		if err != nil {
			return nil, err
		}
		if created {
			s.recordShopAccount(ctx, t.ID, member)
		}
		in.Buyer, in.SignedIn = member, true
	default:
		email := strings.TrimSpace(strOrEmpty(b.Email))
		if email == "" {
			return CreatePurchase400JSONResponse(ErrorResponse{Message: "Enter your email for the receipt.", Field: fieldPtr("email")}), nil
		}
		if addr, err := mail.ParseAddress(email); err != nil || addr.Address != email {
			return CreatePurchase400JSONResponse(ErrorResponse{Message: "Enter a valid email address.", Field: fieldPtr("email")}), nil
		}
		if in.Settlement != sales.PurchasePayNow {
			return CreatePurchase400JSONResponse(ErrorResponse{Message: "Sign in to put a purchase on your account.", Field: fieldPtr("settlement")}), nil
		}
		if err := sales.CheckPurchaseLines(in.Lines); err != nil {
			return purchaseRefusal(err), nil
		}
		member, created, err := s.auth.GetOrCreateMembershipCreated(ctx, t.ID, email, "")
		if err != nil {
			return nil, err
		}
		if created {
			s.recordShopAccount(ctx, t.ID, member)
		}
		in.Buyer, in.SignedIn = member, false
	}

	res, err := s.sales.RecordOnlinePurchase(ctx, t.ID, in)
	if err != nil {
		if resp := purchaseRefusal(err); resp != nil {
			return resp, nil
		}
		return nil, err
	}
	out := PurchaseResult{SaleId: res.SaleID, TotalCents: res.TotalCents, Settlement: PurchaseResultSettlement(in.Settlement), Lines: []SoldLine{}}
	for _, l := range res.Lines {
		out.Lines = append(out.Lines, SoldLine{ChargeId: l.ChargeID, ProductId: l.ProductID, Description: l.Description, Quantity: l.Quantity, AmountCents: l.AmountCents})
	}
	if res.InvoiceID != nil {
		invID := openapi_types.UUID(*res.InvoiceID)
		ref := res.InvoiceReference
		out.InvoiceId, out.Reference = &invID, &ref
	}
	if res.Token != "" {
		tok, exp := res.Token, res.TokenExpires
		out.PurchaseToken, out.TokenExpiresAt = &tok, &exp
	}
	// An account purchase is complete now: its receipt goes at once. A pay-now purchase is
	// emailed when its invoice is paid (the finance purchase notifier).
	if in.Settlement == sales.PurchaseAccount {
		if e := s.apps.SendPurchaseEmail(ctx, t.ID, res.SaleID, baseFrom(ctx)); e != nil {
			slog.ErrorContext(ctx, "purchase: receipt email", "detail", fmt.Sprintf("purchase %s: receipt email", res.SaleID), "err", e)
		}
	}
	return CreatePurchase201JSONResponse(out), nil
}

// recordShopAccount writes the feed row for an account the shop made. The row is written in
// its own transaction, after the account's: a purchase refused later keeps the row. A failure
// is logged; the feed never blocks the purchase.
func (s *Server) recordShopAccount(ctx context.Context, tid, member uuid.UUID) {
	if err := s.sales.RecordGuestAccount(ctx, tid, member); err != nil {
		slog.ErrorContext(ctx, "shop: account-created feed row", "detail", fmt.Sprintf("shop: account-created feed row for %s", member), "err", err)
	}
}

// purchaseRefusal maps a *sales.Error to the purchase's 400/409 response; any other error is
// returned as nil so the caller can tell.
func purchaseRefusal(err error) CreatePurchaseResponseObject {
	status, body, ok := salesRefusal(err)
	if !ok {
		return nil
	}
	if status == 409 {
		return CreatePurchase409JSONResponse(body)
	}
	return CreatePurchase400JSONResponse(body)
}
