package sales

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
)

// Length limits on a product.
const (
	MaxNameLen = 100
	MaxUnitLen = 30
	// DefaultUnit is the unit when none is given.
	DefaultUnit = "each"
)

// Who may buy a product online (products.online_sale).
const (
	OnlineOff     = "off"     // not sold online
	OnlineMembers = "members" // a signed-in customer may buy it
	OnlineAnyone  = "anyone"  // anyone with an email may buy it
)

func validOnlineSale(s string) bool {
	return s == OnlineOff || s == OnlineMembers || s == OnlineAnyone
}

// Product is one catalog entry: a price per unit and the GL code a sale books to.
type Product struct {
	ID           uuid.UUID
	Name         string
	Unit         string
	PriceCents   int
	GLCodeID     uuid.UUID
	GLCode       string
	GLCodeUsable bool // the GL code is active and real (billing.GLCodeUsable)
	Active       bool
	OnlineSale   string // OnlineOff | OnlineMembers | OnlineAnyone
	Position     int
	SaleCount    int // lines that sold it; a sold product cannot be deleted
	CreatedAt    time.Time
	UpdatedAt    time.Time
	RemovedAt    *time.Time
}

// ProductInput creates or changes a product. A nil field is left unchanged on update; on
// create, Name, PriceCents and GLCodeID are required, Unit defaults to "each" and Active to true.
type ProductInput struct {
	Name       *string
	Unit       *string
	PriceCents *int
	GLCodeID   *uuid.UUID
	Active     *bool
	Position   *int
	OnlineSale *string
}

const msgNeedsGLCode = "Choose a GL code before making this product active."

// ListProducts returns the active (non-archived) catalog in display order.
func (s *Service) ListProducts(ctx context.Context, tid uuid.UUID) ([]Product, error) {
	out := []Product{}
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListProducts(ctx)
		if e != nil {
			return e
		}
		for _, r := range rows {
			out = append(out, productFrom(gen.GetProductRow(r)))
		}
		return nil
	})
	return out, err
}

// ListArchivedProducts returns archived (soft-deleted) products, newest first.
func (s *Service) ListArchivedProducts(ctx context.Context, tid uuid.UUID) ([]Product, error) {
	out := []Product{}
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListArchivedProducts(ctx)
		if e != nil {
			return e
		}
		for _, r := range rows {
			p := productFrom(gen.GetProductRow{
				ID: r.ID, Name: r.Name, Unit: r.Unit, PriceCents: r.PriceCents,
				GlCodeID: r.GlCodeID, GlCode: r.GlCode, GlActive: r.GlActive,
				OnlineSale: r.OnlineSale, Active: r.Active, Position: r.Position,
				CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, SaleCount: r.SaleCount,
			})
			if r.RemovedAt.Valid {
				t := r.RemovedAt.Time
				p.RemovedAt = &t
			}
			out = append(out, p)
		}
		return nil
	})
	return out, err
}

func productFrom(r gen.GetProductRow) Product {
	return Product{
		ID: r.ID, Name: r.Name, Unit: r.Unit, PriceCents: int(r.PriceCents),
		GLCodeID: r.GlCodeID, GLCode: r.GlCode, GLCodeUsable: billing.GLCodeUsable(r.GlCode, r.GlActive),
		Active: r.Active, OnlineSale: r.OnlineSale, Position: int(r.Position), SaleCount: int(r.SaleCount),
		CreatedAt: r.CreatedAt.Time, UpdatedAt: r.UpdatedAt.Time,
	}
}

// cleanProduct trims and checks the fields that are set. create requires the core fields.
func cleanProduct(in *ProductInput, create bool) error {
	if in.Name != nil {
		n := strings.TrimSpace(*in.Name)
		if n == "" {
			return badRequest("name", "Enter a name.")
		}
		if utf8.RuneCountInString(n) > MaxNameLen {
			return badRequest("name", fmt.Sprintf("Use a name of %d characters or fewer.", MaxNameLen))
		}
		in.Name = &n
	} else if create {
		return badRequest("name", "Enter a name.")
	}
	if in.Unit != nil {
		u := strings.TrimSpace(*in.Unit)
		if u == "" {
			u = DefaultUnit
		}
		if utf8.RuneCountInString(u) > MaxUnitLen {
			return badRequest("unit", fmt.Sprintf("Use a unit of %d characters or fewer.", MaxUnitLen))
		}
		in.Unit = &u
	} else if create {
		u := DefaultUnit
		in.Unit = &u
	}
	if in.PriceCents != nil {
		if *in.PriceCents < 0 {
			return badRequest("priceCents", "The price cannot be negative.")
		}
		if *in.PriceCents > 10_000_000 {
			return badRequest("priceCents", "The price is too high. Use $100,000.00 or less.")
		}
	} else if create {
		return badRequest("priceCents", "Enter a price.")
	}
	if in.GLCodeID == nil && create {
		return badRequest("glCodeId", "Choose a GL code.")
	}
	if in.Position != nil && *in.Position < 0 {
		return badRequest("position", "The position cannot be negative.")
	}
	if create && in.Active == nil {
		t := true
		in.Active = &t
	}
	if in.OnlineSale != nil && !validOnlineSale(*in.OnlineSale) {
		return badRequest("onlineSale", "Choose Not online, Signed-in customers or Anyone with an email.")
	}
	if create && in.OnlineSale == nil {
		off := OnlineOff
		in.OnlineSale = &off
	}
	return nil
}

// checkGLCode reads the chosen GL code FOR SHARE (the locking contract) through RLS, so a code
// of another municipality is unknown here.
func checkGLCode(ctx context.Context, q *gen.Queries, id uuid.UUID) error {
	_, e := q.GetGLCodeForShare(ctx, id)
	if errors.Is(e, pgx.ErrNoRows) {
		return badRequest("glCodeId", "Choose a GL code from the list.")
	}
	return e
}

// requireUsable refuses an active product whose GL code is not usable. It reads the RESULT of
// the write, in the same tx, so a refusal rolls the write back.
func requireUsable(ctx context.Context, q *gen.Queries, id uuid.UUID) error {
	st, e := q.GetProductGLState(ctx, id)
	if e != nil {
		return e
	}
	if st.Active && !billing.GLCodeUsable(st.GlCode, st.GlActive) {
		return badRequest("glCodeId", msgNeedsGLCode)
	}
	return nil
}

func nameTaken(err error, name string) error {
	if pgerr.IsConstraint(err, "products_tenant_name_key") {
		return conflict("name", fmt.Sprintf("A product named %s already exists. Choose another name.", name))
	}
	return err
}

func productDetail(p Product) map[string]any {
	return map[string]any{
		"productId": p.ID, "name": p.Name, "unit": p.Unit, "priceCents": p.PriceCents,
		"glCode": p.GLCode, "active": p.Active, "onlineSale": p.OnlineSale,
	}
}

// CreateProduct adds a product to the catalog.
func (s *Service) CreateProduct(ctx context.Context, tid uuid.UUID, actor Actor, in ProductInput) (Product, error) {
	if err := cleanProduct(&in, true); err != nil {
		return Product{}, err
	}
	var out Product
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if e := checkGLCode(ctx, q, *in.GLCodeID); e != nil {
			return e
		}
		pos := 0
		if in.Position != nil {
			pos = *in.Position
		} else {
			n, e := q.NextProductPosition(ctx)
			if e != nil {
				return e
			}
			pos = int(n)
		}
		id, e := q.CreateProduct(ctx, gen.CreateProductParams{
			TenantID: tid, Name: *in.Name, Unit: *in.Unit, PriceCents: int32(*in.PriceCents),
			GlCodeID: *in.GLCodeID, Active: *in.Active, Position: int32(pos), OnlineSale: *in.OnlineSale,
		})
		if e != nil {
			return e
		}
		if e := requireUsable(ctx, q, id); e != nil {
			return e
		}
		r, e := q.GetProduct(ctx, id)
		if e != nil {
			return e
		}
		out = productFrom(r)
		return audit(ctx, q, tid, actor, "product.create", nil, productDetail(out))
	})
	if err != nil {
		return Product{}, nameTaken(err, deref(in.Name))
	}
	return out, nil
}

// UpdateProduct changes the fields that are set. Unknown id → 404.
func (s *Service) UpdateProduct(ctx context.Context, tid, id uuid.UUID, actor Actor, in ProductInput) (Product, error) {
	if err := cleanProduct(&in, false); err != nil {
		return Product{}, err
	}
	var out Product
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		before, e := q.GetProduct(ctx, id)
		if errors.Is(e, pgx.ErrNoRows) {
			return notFound("This product does not exist. Reload the page.")
		}
		if e != nil {
			return e
		}
		glID := pgtype.UUID{}
		if in.GLCodeID != nil {
			if e := checkGLCode(ctx, q, *in.GLCodeID); e != nil {
				return e
			}
			glID = pgtype.UUID{Bytes: *in.GLCodeID, Valid: true}
		}
		if _, e := q.UpdateProduct(ctx, gen.UpdateProductParams{
			ID: id, Name: in.Name, Unit: in.Unit, PriceCents: int32Ptr(in.PriceCents),
			GlCodeID: glID, Active: in.Active, Position: int32Ptr(in.Position), OnlineSale: in.OnlineSale,
		}); e != nil {
			return e
		}
		if e := requireUsable(ctx, q, id); e != nil {
			return e
		}
		r, e := q.GetProduct(ctx, id)
		if e != nil {
			return e
		}
		out = productFrom(r)
		return audit(ctx, q, tid, actor, "product.update", nil, map[string]any{
			"productId": id, "from": productDetail(productFrom(before)), "to": productDetail(out),
		})
	})
	if err != nil {
		name := deref(in.Name)
		return Product{}, nameTaken(err, name)
	}
	return out, nil
}

// DeleteProduct removes a product that was never sold. A sold product → 409 (make it inactive
// instead); the charges' RESTRICT foreign key is the backstop.
func (s *Service) DeleteProduct(ctx context.Context, tid, id uuid.UUID, actor Actor) error {
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		p, e := q.LockProduct(ctx, id)
		if errors.Is(e, pgx.ErrNoRows) {
			return notFound("This product does not exist. Reload the page.")
		}
		if e != nil {
			return e
		}
		n, e := q.CountChargesForProduct(ctx, pgtype.UUID{Bytes: id, Valid: true})
		if e != nil {
			return e
		}
		if n > 0 {
			return conflict("", fmt.Sprintf("%s has been sold, so it cannot be deleted. Make it inactive instead.", p.Name))
		}
		if _, e := q.DeleteProduct(ctx, id); e != nil {
			return e
		}
		return audit(ctx, q, tid, actor, "product.delete", nil, map[string]any{"productId": id, "name": p.Name})
	})
	if pgerr.IsForeignKeyViolation(err) {
		return conflict("", "This product has been sold, so it cannot be deleted. Make it inactive instead.")
	}
	return err
}

// RestoreProduct restores an archived product, optionally renaming it when its old name
// conflicts with an active product (→ 400 on field "name"). If the product's GL code is
// no longer usable, Active is cleared so the invariant holds until staff assign a new GL code.
func (s *Service) RestoreProduct(ctx context.Context, tid, id uuid.UUID, actor Actor, newName *string) (Product, error) {
	if newName != nil {
		n := strings.TrimSpace(*newName)
		if n == "" {
			return Product{}, badRequest("name", "Enter a name.")
		}
		if utf8.RuneCountInString(n) > MaxNameLen {
			return Product{}, badRequest("name", fmt.Sprintf("Use a name of %d characters or fewer.", MaxNameLen))
		}
		newName = &n
	}
	var out Product
	var effectiveName string
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		cur, e := q.GetProductForRestore(ctx, id)
		if errors.Is(e, pgx.ErrNoRows) {
			return notFound("This archived product does not exist. Reload the page.")
		}
		if e != nil {
			return e
		}
		effectiveName = cur.Name
		if newName != nil {
			effectiveName = *newName
		}
		var activePtr *bool
		if cur.Active && !billing.GLCodeUsable(cur.GlCode, cur.GlActive) {
			f := false
			activePtr = &f
		}
		if _, e := q.RestoreProduct(ctx, gen.RestoreProductParams{ID: id, Name: newName, Active: activePtr}); e != nil {
			return e
		}
		r, e := q.GetProduct(ctx, id)
		if e != nil {
			return e
		}
		out = productFrom(r)
		return audit(ctx, q, tid, actor, "product.restore", nil, productDetail(out))
	})
	if err != nil {
		if pgerr.IsConstraint(err, "products_tenant_name_key") || pgerr.IsUniqueViolation(err) {
			return Product{}, badRequest("name", fmt.Sprintf("An active product named %q already exists. Enter a new name to restore this one.", effectiveName))
		}
		return Product{}, err
	}
	return out, nil
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
