package auth_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// TestRequireAuthOrPurchaseToken: a signed-in person passes with no grant; a live purchase
// token passes with a grant that names its invoice, holder and the holder's email; an expired
// token, a wrong token and no token at all are 401 with the "expired" message.
func TestRequireAuthOrPurchaseToken(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, f.superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	// The created flag: a first call mints, a second finds.
	holder, created, err := f.svc.GetOrCreateMembershipCreated(ctx, f.tenantA, "guest@x.test", "")
	if err != nil || !created {
		t.Fatalf("first call must create: %v %v", created, err)
	}
	if again, created2, err := f.svc.GetOrCreateMembershipCreated(ctx, f.tenantA, "guest@x.test", ""); err != nil || created2 || again != holder {
		t.Fatalf("second call must find: %v %v %v", again, created2, err)
	}
	var invoice uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO invoices (tenant_id, holder_user_id, invoice_number, status) VALUES ($1, $2, 1, 'open') RETURNING id`, f.tenantA, holder).Scan(&invoice); err != nil {
		t.Fatal(err)
	}
	live, _ := auth.NewToken()
	expired, _ := auth.NewToken()
	for _, row := range []struct {
		raw string
		ttl string
	}{{live, "+ interval '2 hours'"}, {expired, "- interval '1 minute'"}} {
		if _, err := pool.Exec(ctx, `INSERT INTO purchase_tokens (tenant_id, invoice_id, holder_user_id, token_hash, expires_at) VALUES ($1, $2, $3, $4, now() `+row.ttl+`)`,
			f.tenantA, invoice, holder, auth.HashToken(row.raw)); err != nil {
			t.Fatal(err)
		}
	}

	var got *auth.PurchaseGrant
	var identity bool
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if g, ok := auth.PurchaseGrantFrom(r.Context()); ok {
			got = &g
		}
		_, identity = auth.IdentityFrom(r.Context())
		w.WriteHeader(http.StatusNoContent)
	})
	h := auth.RequireAuthOrPurchaseToken(f.store)(next)
	call := func(token string, signedIn bool) *httptest.ResponseRecorder {
		got, identity = nil, false
		req := httptest.NewRequest(http.MethodGet, "/api/v1/invoices/"+invoice.String(), nil)
		rctx := tenancy.WithTenant(req.Context(), &tenancy.Tenant{ID: f.tenantA})
		if signedIn {
			rctx = auth.WithIdentity(rctx, &auth.Identity{IdentityID: uuid.New(), Email: "m@x.test", TenantID: f.tenantA, MembershipID: uuid.New()})
		}
		if token != "" {
			req.Header.Set(auth.PurchaseTokenHeader, token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req.WithContext(rctx))
		return rec
	}

	if rec := call("", true); rec.Code != 204 || !identity || got != nil {
		t.Fatalf("a session passes with no grant: %d %v %v", rec.Code, identity, got)
	}
	if rec := call(live, false); rec.Code != 204 || got == nil || got.InvoiceID != invoice || got.HolderID != holder || got.Email != "guest@x.test" {
		t.Fatalf("a live token passes with its grant: %d %+v", rec.Code, got)
	}
	for name, token := range map[string]string{"expired": expired, "wrong": "nope", "none": ""} {
		rec := call(token, false)
		if rec.Code != 401 || got != nil {
			t.Fatalf("%s token: want 401, got %d %+v", name, rec.Code, got)
		}
		if rec.Header().Get("Content-Type") != "application/json" || rec.Body.String() == "" {
			t.Fatalf("%s token: want a JSON ErrorResponse, got %q", name, rec.Body.String())
		}
	}
	// Another municipality's token is unknown here (RLS).
	if rec := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/x", nil)
		req.Header.Set(auth.PurchaseTokenHeader, live)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req.WithContext(tenancy.WithTenant(req.Context(), &tenancy.Tenant{ID: f.tenantB})))
		return rec
	}(); rec.Code != 401 {
		t.Fatalf("another tenant: want 401, got %d", rec.Code)
	}
}
