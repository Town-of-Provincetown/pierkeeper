package auth

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// PurchaseTokenHeader carries a guest's purchase token (migration 0088): the key the shop
// gives a guest to pay ONE invoice without a sign-in.
const PurchaseTokenHeader = "X-Purchase-Token"

// purchaseExpiredMessage is the 401 body for a missing, wrong or expired token.
const purchaseExpiredMessage = `{"message":"This purchase expired. Start again."}`

// PurchaseGrant is what a purchase token allows: to read and pay ONE invoice as its holder.
// Email is the holder's, which the checkout needs for the Stripe session.
type PurchaseGrant struct {
	InvoiceID uuid.UUID
	HolderID  uuid.UUID
	Email     string
}

type grantCtxKey struct{}

// PurchaseGrantFrom returns the request's purchase grant, if a token opened it.
func PurchaseGrantFrom(ctx context.Context) (PurchaseGrant, bool) {
	g, ok := ctx.Value(grantCtxKey{}).(PurchaseGrant)
	return g, ok
}

// RequireAuthOrPurchaseToken passes a signed-in person as RequireAuth does. Else it accepts a
// live purchase token in X-Purchase-Token: the token is hashed and read under the request's
// tenant (RLS), and its grant goes in the context. Anything else is 401 with an ErrorResponse.
// The handlers behind it check the grant's invoice against the one the request names.
func RequireAuthOrPurchaseToken(store *db.Store) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			if _, ok := IdentityFrom(ctx); ok {
				next.ServeHTTP(w, r)
				return
			}
			raw := r.Header.Get(PurchaseTokenHeader)
			tenant, okT := tenancy.FromContext(ctx)
			if raw == "" || !okT {
				writeExpired(w)
				return
			}
			var row gen.GetPurchaseTokenRow
			err := store.WithTenantTx(ctx, tenant.ID, func(q *gen.Queries) error {
				var e error
				row, e = q.GetPurchaseToken(ctx, HashToken(raw))
				return e
			})
			if errors.Is(err, pgx.ErrNoRows) {
				writeExpired(w)
				return
			}
			if err != nil {
				slog.Error("auth: purchase token", "err", err)
				http.Error(w, "internal error", http.StatusInternalServerError)
				return
			}
			g := PurchaseGrant{InvoiceID: row.InvoiceID, HolderID: row.HolderUserID, Email: row.HolderEmail}
			next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, grantCtxKey{}, g)))
		})
	}
}

func writeExpired(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = w.Write([]byte(purchaseExpiredMessage))
}
