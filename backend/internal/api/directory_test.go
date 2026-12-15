package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/applications"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/documents"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/finance"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/ingest"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/permits"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/platform"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/profile"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
)

func testDirectorySpec() DirectorySpec {
	return DirectorySpec{
		Views:       []string{"all", "holders", "waiting", "balance_due"},
		DefaultView: "all",
		DefaultSort: "name",
		DefaultDir:  DirectorySortAsc,
		IDColumn:    "u.id",
		SortFields: map[string]DirectorySortSpec{
			"name":    {Expr: "COALESCE(NULLIF(i.display_name, ''), i.email, i.phone)"},
			"balance": {Expr: "balance_cents", DefaultDir: DirectorySortDesc},
			"vessels": {Expr: "vessel_count", IDExpr: "id"},
		},
		FilterKeys: []string{"status", "account"},
		FilterValues: map[string][]string{
			"status": {"active", "deactivated"},
		},
	}
}

func TestParseDirectoryQuery(t *testing.T) {
	t.Parallel()
	spec := testDirectorySpec()

	t.Run("defaults", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/people/directory", nil)
		q, err := ParseDirectoryQuery(req, spec)
		if err != nil {
			t.Fatalf("unexpected error: %+v", err)
		}
		if q.Page != 1 || q.PageSize != 25 || q.Q != "" || q.View != "all" || q.Sort != "name" || q.Dir != DirectorySortAsc {
			t.Fatalf("unexpected defaults: %+v", q)
		}
		if q.Offset() != 0 || q.Limit() != 25 || q.Offset32() != 0 || q.Limit32() != 25 {
			t.Fatalf("unexpected paging math: offset=%d limit=%d", q.Offset(), q.Limit())
		}
		if q.LikePattern() != "" {
			t.Fatalf("want empty LikePattern, got %q", q.LikePattern())
		}
		wantOrder := "COALESCE(NULLIF(i.display_name, ''), i.email, i.phone) ASC, u.id ASC"
		if got := q.OrderByClause(); got != wantOrder {
			t.Fatalf("OrderByClause = %q, want %q", got, wantOrder)
		}
	})

	t.Run("valid custom parameters and escaping", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/people/directory?page=3&pageSize=50&q=%20Harbor_100%25%5CTest%20&view=holders&sort=balance&dir=desc&status=active&account=no_account&ignored=evil", nil)
		q, err := ParseDirectoryQuery(req, spec)
		if err != nil {
			t.Fatalf("unexpected error: %+v", err)
		}
		if q.Page != 3 || q.PageSize != 50 || q.View != "holders" || q.Sort != "balance" || q.Dir != DirectorySortDesc {
			t.Fatalf("unexpected query: %+v", q)
		}
		if q.Q != "Harbor_100%\\Test" {
			t.Fatalf("Q = %q, want trimmed search string", q.Q)
		}
		if q.LikePattern() != `%Harbor\_100\%\\Test%` {
			t.Fatalf("LikePattern = %q", q.LikePattern())
		}
		if q.Offset() != 100 || q.Limit() != 50 {
			t.Fatalf("Offset=%d Limit=%d", q.Offset(), q.Limit())
		}
		if q.Filter("status") != "active" || q.Filter("account") != "no_account" || q.Filter("ignored") != "" {
			t.Fatalf("unexpected filters: %+v", q.Filters)
		}
		if got := q.OrderByClause(); got != "balance_cents DESC, u.id DESC" {
			t.Fatalf("OrderByClause = %q", got)
		}
	})

	t.Run("sort default direction and per-sort id override", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/people/directory?sort=balance", nil)
		q, err := ParseDirectoryQuery(req, spec)
		if err != nil {
			t.Fatalf("unexpected error: %+v", err)
		}
		if q.Dir != DirectorySortDesc || q.OrderByClause() != "balance_cents DESC, u.id DESC" {
			t.Fatalf("expected sort default dir desc, got %+v (%q)", q, q.OrderByClause())
		}

		reqV := httptest.NewRequest(http.MethodGet, "/api/v1/admin/people/directory?sort=vessels&dir=asc", nil)
		qv, err := ParseDirectoryQuery(reqV, spec)
		if err != nil {
			t.Fatalf("unexpected error: %+v", err)
		}
		if got := qv.OrderByClause(); got != "vessel_count ASC, id ASC" {
			t.Fatalf("OrderByClause with IDExpr = %q", got)
		}
	})

	t.Run("nil request falls back to defaults", func(t *testing.T) {
		t.Parallel()
		q, err := ParseDirectoryQuery(nil, spec)
		if err != nil {
			t.Fatalf("unexpected error: %+v", err)
		}
		if q.Page != 1 || q.PageSize != 25 || q.View != "all" || q.Sort != "name" || q.Dir != DirectorySortAsc {
			t.Fatalf("unexpected defaults for nil request: %+v", q)
		}
	})

	t.Run("pageSize bounds 1 and 100 allowed, max page 100000 fits int32, and 200 rune q allowed", func(t *testing.T) {
		t.Parallel()
		q200 := strings.Repeat("⚓", 200)
		req1 := httptest.NewRequest(http.MethodGet, "/api/v1/admin/people/directory?page=1&pageSize=1", nil)
		if q, err := ParseDirectoryQuery(req1, spec); err != nil || q.PageSize != 1 {
			t.Fatalf("pageSize=1 failed: q=%+v err=%+v", q, err)
		}
		req100 := httptest.NewRequest(http.MethodGet, "/api/v1/admin/people/directory?page=1&pageSize=100", nil)
		if q, err := ParseDirectoryQuery(req100, spec); err != nil || q.PageSize != 100 {
			t.Fatalf("pageSize=100 failed: q=%+v err=%+v", q, err)
		}
		reqMax := httptest.NewRequest(http.MethodGet, "/api/v1/admin/people/directory?page=100000&pageSize=100", nil)
		if q, err := ParseDirectoryQuery(reqMax, spec); err != nil || q.Offset32() != 9999900 || q.Limit32() != 100 {
			t.Fatalf("max page/pageSize failed: q=%+v offset32=%d limit32=%d err=%+v", q, q.Offset32(), q.Limit32(), err)
		}
		reqQ := httptest.NewRequest(http.MethodGet, "/api/v1/admin/people/directory", nil)
		qv := reqQ.URL.Query()
		qv.Set("q", "  "+q200+"  ")
		reqQ.URL.RawQuery = qv.Encode()
		if q, err := ParseDirectoryQuery(reqQ, spec); err != nil || len([]rune(q.Q)) != 200 {
			t.Fatalf("200-rune q failed: len=%d err=%+v", len([]rune(q.Q)), err)
		}
	})

	t.Run("deterministic id tie-break with default IDColumn and empty SortFields", func(t *testing.T) {
		t.Parallel()
		plainSpec := DirectorySpec{
			Views:       []string{"all"},
			DefaultView: "all",
			DefaultSort: "label",
			SortFields: map[string]DirectorySortSpec{
				"label": {Expr: "label"},
			},
		}
		req := httptest.NewRequest(http.MethodGet, "/x?dir=desc", nil)
		q, err := ParseDirectoryQuery(req, plainSpec)
		if err != nil {
			t.Fatalf("unexpected error: %+v", err)
		}
		if got := q.OrderByClause(); got != "label DESC, id DESC" {
			t.Fatalf("OrderByClause = %q, want %q", got, "label DESC, id DESC")
		}

		noSortSpec := DirectorySpec{Views: []string{"all"}, DefaultView: "all"}
		qn, err := ParseDirectoryQuery(httptest.NewRequest(http.MethodGet, "/x", nil), noSortSpec)
		if err != nil {
			t.Fatalf("unexpected error: %+v", err)
		}
		if got := qn.OrderByClause(); got != "id ASC" {
			t.Fatalf("empty SortFields OrderByClause = %q, want %q", got, "id ASC")
		}
	})

	invalidCases := []struct {
		name      string
		rawQuery  string
		wantField string
	}{
		{"page zero", "page=0", "page"},
		{"page negative", "page=-2", "page"},
		{"page non-int", "page=abc", "page"},
		{"page float", "page=1.5", "page"},
		{"page empty", "page=", "page"},
		{"page over max", "page=100001", "page"},
		{"pageSize zero", "pageSize=0", "pageSize"},
		{"pageSize negative", "pageSize=-1", "pageSize"},
		{"pageSize over 100", "pageSize=101", "pageSize"},
		{"pageSize non-int", "pageSize=twenty", "pageSize"},
		{"pageSize empty", "pageSize=", "pageSize"},
		{"q too long ascii", "q=" + strings.Repeat("a", 201), "q"},
		{"q too long utf8", "q=" + strings.Repeat("⚓", 201), "q"},
		{"unknown view", "view=organizations_secret", "view"},
		{"unknown sort", "sort=password_hash", "sort"},
		{"invalid dir", "dir=sideways", "dir"},
		{"uppercase dir", "dir=ASC", "dir"},
		{"invalid filter value", "status=deleted", "status"},
	}
	for _, tc := range invalidCases {
		t.Run("invalid_"+tc.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/people/directory?"+tc.rawQuery, nil)
			_, err := ParseDirectoryQuery(req, spec)
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.rawQuery)
			}
			if err.Field != tc.wantField || err.Message == "" {
				t.Fatalf("got field=%q msg=%q, want field=%q", err.Field, err.Message, tc.wantField)
			}
			resp := err.ErrorResponse()
			if resp.Field == nil || *resp.Field != tc.wantField || resp.Message == "" {
				t.Fatalf("unexpected ErrorResponse: %+v", resp)
			}
		})
	}
}

func TestBuildDirectoryMeta(t *testing.T) {
	t.Parallel()
	spec := testDirectorySpec()
	q, err := ParseDirectoryQuery(httptest.NewRequest(http.MethodGet, "/x?page=1&pageSize=25", nil), spec)
	if err != nil {
		t.Fatal(err)
	}

	empty := BuildDirectoryMeta(q, 0, 0, nil)
	if empty.From != 0 || empty.To != 0 || empty.Total != 0 || empty.ViewCounts == nil || len(empty.ViewCounts) != 0 {
		t.Fatalf("unexpected empty meta: %+v", empty)
	}

	fullFirst := BuildDirectoryMeta(q, 60, 25, map[string]int{"all": 60, "holders": 12})
	if fullFirst.From != 1 || fullFirst.To != 25 || fullFirst.Total != 60 || fullFirst.ViewCounts["holders"] != 12 {
		t.Fatalf("unexpected first page meta: %+v", fullFirst)
	}

	q2, _ := ParseDirectoryQuery(httptest.NewRequest(http.MethodGet, "/x?page=2&pageSize=25", nil), spec)
	page2 := BuildDirectoryMeta(q2, 60, 25, map[string]int{"all": 60})
	if page2.From != 26 || page2.To != 50 {
		t.Fatalf("unexpected page 2 meta: %+v", page2)
	}

	q3, _ := ParseDirectoryQuery(httptest.NewRequest(http.MethodGet, "/x?page=3&pageSize=25", nil), spec)
	page3 := BuildDirectoryMeta(q3, 60, 10, map[string]int{"all": 60})
	if page3.From != 51 || page3.To != 60 {
		t.Fatalf("unexpected last page meta: %+v", page3)
	}

	beyond := BuildDirectoryMeta(q3, 10, 0, map[string]int{"all": 10})
	if beyond.From != 0 || beyond.To != 0 {
		t.Fatalf("unexpected beyond-end meta: %+v", beyond)
	}

	callerCounts := map[string]int{"all": 4}
	negTotal := BuildDirectoryMeta(q, -5, 0, callerCounts)
	callerCounts["all"] = 999
	if negTotal.Total != 0 || negTotal.From != 0 || negTotal.To != 0 || negTotal.ViewCounts["all"] != 4 {
		t.Fatalf("unexpected negative-total / map-isolation meta: %+v", negTotal)
	}
}

func TestDirectoryAuthAndValidationBeforeDB(t *testing.T) {
	t.Parallel()
	spec := testDirectorySpec()
	ptown := &tenancy.Tenant{ID: uuid.New(), Slug: "ptown", Name: "Provincetown"}
	otherTownID := uuid.New()

	// Nil store guarantees that any attempt to run a DB query would hit store==nil;
	// 401, 403, and 400 must all return before touching s.store.
	srv := &Server{}

	cases := []struct {
		name       string
		ctxFn      func(context.Context) context.Context
		target     string
		wantStatus int
		wantField  string
	}{
		{
			name:       "unauthenticated returns 401",
			ctxFn:      func(ctx context.Context) context.Context { return tenancy.WithTenant(ctx, ptown) },
			target:     "/api/v1/admin/people/directory",
			wantStatus: http.StatusUnauthorized,
		},
		{
			name: "platform admin at apex without tenant returns 403",
			ctxFn: func(ctx context.Context) context.Context {
				return auth.WithIdentity(ctx, &auth.Identity{IdentityID: uuid.New(), IsPlatformAdmin: true})
			},
			target:     "/api/v1/admin/people/directory",
			wantStatus: http.StatusForbidden,
		},
		{
			name: "non-admin resident in tenant returns 403",
			ctxFn: func(ctx context.Context) context.Context {
				ctx = tenancy.WithTenant(ctx, ptown)
				return auth.WithIdentity(ctx, &auth.Identity{
					IdentityID: uuid.New(),
					TenantID:   ptown.ID,
					Role:       auth.RoleUser,
				})
			},
			target:     "/api/v1/admin/people/directory",
			wantStatus: http.StatusForbidden,
		},
		{
			name: "admin from another tenant returns 403",
			ctxFn: func(ctx context.Context) context.Context {
				ctx = tenancy.WithTenant(ctx, ptown)
				return auth.WithIdentity(ctx, &auth.Identity{
					IdentityID: uuid.New(),
					TenantID:   otherTownID,
					Role:       auth.RoleAdmin,
				})
			},
			target:     "/api/v1/admin/people/directory",
			wantStatus: http.StatusForbidden,
		},
		{
			name: "admin with unknown view returns 400 with field before DB",
			ctxFn: func(ctx context.Context) context.Context {
				ctx = tenancy.WithTenant(ctx, ptown)
				return auth.WithIdentity(ctx, &auth.Identity{
					IdentityID: uuid.New(),
					TenantID:   ptown.ID,
					Role:       auth.RoleAdmin,
				})
			},
			target:     "/api/v1/admin/people/directory?view=bogus",
			wantStatus: http.StatusBadRequest,
			wantField:  "view",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(http.MethodGet, tc.target, nil)
			req = req.WithContext(tc.ctxFn(req.Context()))
			rec := httptest.NewRecorder()
			var called atomic.Bool
			RunTenantDirectory(rec, req, srv, spec, func(_ context.Context, _ *gen.Queries, _ tenancy.Tenant, _ *auth.Identity, _ DirectoryQuery) (any, error) {
				called.Store(true)
				return map[string]any{"ok": true}, nil
			})
			if called.Load() {
				t.Fatalf("directory callback executed on status %d", tc.wantStatus)
			}
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantField != "" {
				var errResp ErrorResponse
				if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
					t.Fatalf("decode ErrorResponse: %v", err)
				}
				if errResp.Field == nil || *errResp.Field != tc.wantField {
					t.Fatalf("got field %v, want %q", errResp.Field, tc.wantField)
				}
			}

			// Also verify WithTenantDirectoryTx returns the same pre-DB status/field.
			var raw DirectoryRawParams
			if tc.wantField == "view" {
				badView := "bogus"
				raw.View = &badView
			}
			var txCalled atomic.Bool
			st, fErr, err := WithTenantDirectoryTx(req.Context(), srv, spec, raw, func(_ context.Context, _ *gen.Queries, _ tenancy.Tenant, _ *auth.Identity, _ DirectoryQuery) error {
				txCalled.Store(true)
				return nil
			})
			if txCalled.Load() {
				t.Fatalf("WithTenantDirectoryTx callback executed on status %d", tc.wantStatus)
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if st != tc.wantStatus {
				t.Fatalf("WithTenantDirectoryTx status = %d, want %d", st, tc.wantStatus)
			}
			if tc.wantField != "" && (fErr == nil || fErr.Field != tc.wantField) {
				t.Fatalf("WithTenantDirectoryTx fieldErr = %+v, want %q", fErr, tc.wantField)
			}
		})
	}
}

func TestDirectoryContractAndPickerEndpointsE2E(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	var ptownID uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('ptown', 'Provincetown') RETURNING id`).Scan(&ptownID); err != nil {
		t.Fatal(err)
	}
	var glCodeID uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code) VALUES ($1, '4000-MOORING') RETURNING id`, ptownID).Scan(&glCodeID); err != nil {
		t.Fatal(err)
	}
	var mooringPermitTypeID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO permit_types (tenant_id, name, slug, description, price_cents, gl_code_id, active, billing_period, spatial_mode, requires_vessel)
		VALUES ($1, 'Mooring permit', 'mooring-permit', '', 0, $2, true, 'seasonal', 'mooring', true)
		RETURNING id`, ptownID, glCodeID).Scan(&mooringPermitTypeID); err != nil {
		t.Fatal(err)
	}
	var kayakTypeID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO vessel_types (tenant_id, name, slug, position, built_in, active)
		VALUES ($1, 'Kayak', 'kayak', 1, true, true)
		RETURNING id`, ptownID).Scan(&kayakTypeID); err != nil {
		t.Fatal(err)
	}

	_ = seedIdentityWithPassword(t, superPool, "super@harbor.app", "Super User", true)
	adminIdent := seedIdentityWithPassword(t, superPool, "admin@ptown.test", "Town Admin", false)
	residentIdent := seedIdentityWithPassword(t, superPool, "resident@ptown.test", "Resident Boater", false)

	if _, err := superPool.Exec(ctx, `INSERT INTO users (tenant_id, identity_id, email, role, status) VALUES ($1, $2, 'admin@ptown.test', 'admin', 'active')`, ptownID, adminIdent); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `INSERT INTO users (tenant_id, identity_id, email, role, status) VALUES ($1, $2, 'resident@ptown.test', 'user', 'active')`, ptownID, residentIdent); err != nil {
		t.Fatal(err)
	}

	// Seed 28 members, 28 usage-linked vessels, and 28 moorings (> DefaultDirectoryPageSize 25)
	// to prove existing unpaged picker endpoints stay complete without 25-row truncation.
	const seededCount = 28
	for i := range seededCount {
		email := fmt.Sprintf("boater%02d@ptown.test", i+1)
		name := fmt.Sprintf("Boater %02d", i+1)
		identID := seedIdentityWithPassword(t, superPool, email, name, false)
		var memberID uuid.UUID
		if err := superPool.QueryRow(ctx, `
			INSERT INTO users (tenant_id, identity_id, email, role, status)
			VALUES ($1, $2, $3, 'user', 'active')
			RETURNING id`, ptownID, identID, email).Scan(&memberID); err != nil {
			t.Fatalf("seed user %d: %v", i, err)
		}
		var vesselID uuid.UUID
		if err := superPool.QueryRow(ctx, `
			INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft, commercial, field_values)
			VALUES ($1, $2, $3, 'Kayak', 'kayak', $4, 14, false, '{}'::jsonb)
			RETURNING id`, identID, ptownID, kayakTypeID, fmt.Sprintf("Skiff %02d", i+1)).Scan(&vesselID); err != nil {
			t.Fatalf("seed vessel %d: %v", i, err)
		}
		if _, err := superPool.Exec(ctx, `
			INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, vessel_id, status)
			VALUES ($1, $2, $3, $4, $5, 'submitted')`,
			ptownID, memberID, mooringPermitTypeID, i+1, vesselID); err != nil {
			t.Fatalf("seed usage link %d: %v", i, err)
		}
		lng := -70.18 + float64(i)*0.0005
		lat := 42.05 + float64(i)*0.0005
		if _, err := superPool.Exec(ctx, `
			INSERT INTO moorings (tenant_id, geom, reserved_radius_m, status, physical_state, label, field_values)
			VALUES ($1, ST_SetSRID(ST_MakePoint($2, $3), 4326), 15, 'available', 'unknown', $4, '{}'::jsonb)`,
			ptownID, lng, lat, fmt.Sprintf("M-%03d", i+1)); err != nil {
			t.Fatalf("seed mooring %d: %v", i, err)
		}
	}

	// Seed a second tenant (wellfleet) with 1 mooring and 1 admin to verify WithTenantTx
	// RLS isolation and cross-tenant HTTP 403 refusal end-to-end.
	var wellfleetID uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('wellfleet', 'Wellfleet') RETURNING id`).Scan(&wellfleetID); err != nil {
		t.Fatal(err)
	}
	wellfleetAdminIdent := seedIdentityWithPassword(t, superPool, "admin@wellfleet.test", "Wellfleet Admin", false)
	if _, err := superPool.Exec(ctx, `INSERT INTO users (tenant_id, identity_id, email, role, status) VALUES ($1, $2, 'admin@wellfleet.test', 'admin', 'active')`, wellfleetID, wellfleetAdminIdent); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO moorings (tenant_id, geom, reserved_radius_m, status, physical_state, label, field_values)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.03, 41.93), 4326), 15, 'available', 'unknown', 'WF-001', '{}'::jsonb)`,
		wellfleetID); err != nil {
		t.Fatalf("seed wellfleet mooring: %v", err)
	}

	appDSN := testutil.AppDSN(t, superDSN)
	appPool, err := pgxpool.New(ctx, appDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appPool.Close)
	sqlDB, err := sql.Open("pgx", appDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	store := db.NewStore(appPool)
	sessions := auth.NewSessionManager(sqlDB, false)
	authsvc := auth.NewService(store, auth.LogMailer{}, func(base, path, raw string) string {
		return base + path + "?token=" + raw
	}, func(slug string) string { return "http://harbor.app/" + slug })
	vesselsvc := vessels.NewService(store)
	profilesvc := profile.NewService(store)
	spatialsvc := spatial.NewService(store)
	appsvc := applications.NewService(store, auth.LogMailer{}, func(slug string) string { return "http://harbor.app/" + slug }, billing.NewService(store))
	financesvc := finance.NewService(store, finance.NewFakeProvider())

	server := NewServer(
		store, authsvc, sessions, spatialsvc, appsvc,
		platform.NewService(store, permits.NewService(store), vesselsvc, profilesvc),
		permits.NewService(store), billing.NewService(store), vesselsvc, profilesvc,
		ingest.NewService(store, nil), documents.NewService(store, nil), financesvc, "", "",
	)
	SuperUsersSignInStrong(server)
	resolver := tenancy.NewPathResolver(NewLookup(store), 0)
	baseHandler := NewRouter(server, resolver, sessions, store, nil, "", "")

	// Mount an in-test directory probe using the exact RunTenantDirectory helper +
	// real session/tenancy/identity middleware chain so E2E proves 401/403/400/200 behavior
	// without double-running tenancy.Middleware on baseHandler routes.
	spec := testDirectorySpec()
	var callbackCount atomic.Int32
	probeMux := chi.NewRouter()
	probeMux.Use(sessions.LoadAndSave, tenancy.Middleware(resolver, ""), auth.LoadIdentityWithClock(store, sessions, server.now))
	probeMux.Get("/api/v1/admin/directory-probe", func(w http.ResponseWriter, r *http.Request) {
		RunTenantDirectory(w, r, server, spec, func(txCtx context.Context, q *gen.Queries, _ tenancy.Tenant, _ *auth.Identity, query DirectoryQuery) (any, error) {
			callbackCount.Add(1)
			// Verify the query runs inside WithTenantTx with the tenant GUC active under RLS.
			rows, err := q.ListMoorings(txCtx)
			if err != nil {
				return nil, err
			}
			count := len(rows)
			return struct {
				Meta          DirectoryMeta `json:"meta"`
				OrderByClause string        `json:"orderByClause"`
				MooringCount  int           `json:"mooringCount"`
			}{
				Meta:          BuildDirectoryMeta(query, count, min(count, query.PageSize), map[string]int{"all": count, "holders": 0}),
				OrderByClause: query.OrderByClause(),
				MooringCount:  count,
			}, nil
		})
	})

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/api/v1/admin/directory-probe") {
			probeMux.ServeHTTP(w, r)
			return
		}
		baseHandler.ServeHTTP(w, r)
	})

	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	addr := ts.Listener.Addr().String()

	// 1. Unauthenticated caller -> 401 before callback runs.
	anonTown := newPrefTestClient(t, addr, "ptown")
	r := anonTown.do(http.MethodGet, "/api/v1/admin/directory-probe", nil)
	r.Body.Close()
	if r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anon probe status = %d, want 401", r.StatusCode)
	}
	if callbackCount.Load() != 0 {
		t.Fatalf("expected 0 callbacks for 401, got %d", callbackCount.Load())
	}

	// 2. Non-admin resident -> 403 before callback runs.
	residentTown := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, residentTown, "resident@ptown.test")
	r = residentTown.do(http.MethodGet, "/api/v1/admin/directory-probe", nil)
	r.Body.Close()
	if r.StatusCode != http.StatusForbidden {
		t.Fatalf("resident probe status = %d, want 403", r.StatusCode)
	}
	if callbackCount.Load() != 0 {
		t.Fatalf("expected 0 callbacks for 403 resident, got %d", callbackCount.Load())
	}

	// 3. Superuser at apex (no tenant) -> 403 before callback runs.
	superApex := newPrefTestClient(t, addr, "")
	loginPrefClient(t, superApex, "super@harbor.app")
	r = superApex.do(http.MethodGet, "/api/v1/admin/directory-probe", nil)
	r.Body.Close()
	if r.StatusCode != http.StatusForbidden {
		t.Fatalf("super apex probe status = %d, want 403", r.StatusCode)
	}
	if callbackCount.Load() != 0 {
		t.Fatalf("expected 0 callbacks for 403 apex, got %d", callbackCount.Load())
	}

	// 3b. Admin of another tenant hitting /ptown -> 403 before callback runs.
	otherTownClient := newPrefTestClient(t, addr, "wellfleet")
	loginPrefClient(t, otherTownClient, "admin@wellfleet.test")
	otherTownClient.base = "http://" + addr + "/ptown"
	r = otherTownClient.do(http.MethodGet, "/api/v1/admin/directory-probe", nil)
	r.Body.Close()
	if r.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-tenant admin probe status = %d, want 403", r.StatusCode)
	}
	if callbackCount.Load() != 0 {
		t.Fatalf("expected 0 callbacks for cross-tenant 403, got %d", callbackCount.Load())
	}

	// 4. Town admin with invalid directory parameters -> 400 ErrorResponse { field, message } before callback runs.
	adminTown := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, adminTown, "admin@ptown.test")
	for _, tc := range []struct {
		query     string
		wantField string
	}{
		{"page=0", "page"},
		{"page=notanint", "page"},
		{"pageSize=0", "pageSize"},
		{"pageSize=101", "pageSize"},
		{"view=unknown_tab", "view"},
		{"sort=unknown_col", "sort"},
		{"dir=sideways", "dir"},
		{"status=deleted", "status"},
		{"q=" + strings.Repeat("x", 201), "q"},
	} {
		r = adminTown.do(http.MethodGet, "/api/v1/admin/directory-probe?"+tc.query, nil)
		var errResp ErrorResponse
		if err := json.NewDecoder(r.Body).Decode(&errResp); err != nil {
			r.Body.Close()
			t.Fatalf("decode 400 %s: %v", tc.query, err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusBadRequest || errResp.Field == nil || *errResp.Field != tc.wantField || errResp.Message == "" {
			t.Fatalf("invalid %s: status=%d resp=%+v", tc.query, r.StatusCode, errResp)
		}
	}
	if callbackCount.Load() != 0 {
		t.Fatalf("expected 0 callbacks for invalid 400s, got %d", callbackCount.Load())
	}

	// 5. Valid town-admin directory query -> 200 with deterministic OrderByClause & Meta.
	r = adminTown.do(http.MethodGet, "/api/v1/admin/directory-probe?page=2&pageSize=10&view=holders&sort=balance&dir=asc", nil)
	var probeOut struct {
		Meta          DirectoryMeta `json:"meta"`
		OrderByClause string        `json:"orderByClause"`
		MooringCount  int           `json:"mooringCount"`
	}
	if err := json.NewDecoder(r.Body).Decode(&probeOut); err != nil {
		r.Body.Close()
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("valid probe status = %d", r.StatusCode)
	}
	if probeOut.Meta.Page != 2 || probeOut.Meta.PageSize != 10 || probeOut.Meta.Total != seededCount ||
		probeOut.Meta.From != 11 || probeOut.Meta.To != 20 || probeOut.Meta.View != "holders" ||
		probeOut.Meta.Sort != "balance" || probeOut.Meta.Dir != DirectorySortAsc ||
		probeOut.OrderByClause != "balance_cents ASC, u.id ASC" ||
		probeOut.MooringCount != seededCount {
		t.Fatalf("unexpected probe response: %+v", probeOut)
	}
	if callbackCount.Load() != 1 {
		t.Fatalf("expected 1 callback, got %d", callbackCount.Load())
	}

	// 6. Standing Superuser access at /ptown also passes RunTenantDirectory.
	superTown := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, superTown, "super@harbor.app")
	r = superTown.do(http.MethodGet, "/api/v1/admin/directory-probe", nil)
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("super town probe status = %d, want 200", r.StatusCode)
	}

	// 7. Existing unpaged picker endpoints return complete arrays (>25 rows, zero truncation).
	r = adminTown.do(http.MethodGet, "/api/v1/admin/users", nil)
	var users []AdminUser
	if err := json.NewDecoder(r.Body).Decode(&users); err != nil {
		r.Body.Close()
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusOK || len(users) < seededCount {
		t.Fatalf("GET /admin/users: status=%d count=%d, want >= %d", r.StatusCode, len(users), seededCount)
	}

	r = adminTown.do(http.MethodGet, "/api/v1/admin/vessels", nil)
	var adminVessels []AdminVessel
	if err := json.NewDecoder(r.Body).Decode(&adminVessels); err != nil {
		r.Body.Close()
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusOK || len(adminVessels) != seededCount {
		t.Fatalf("GET /admin/vessels: status=%d count=%d, want %d", r.StatusCode, len(adminVessels), seededCount)
	}

	r = adminTown.do(http.MethodGet, "/api/v1/admin/moorings", nil)
	var moorings []Mooring
	if err := json.NewDecoder(r.Body).Decode(&moorings); err != nil {
		r.Body.Close()
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusOK || len(moorings) != seededCount {
		t.Fatalf("GET /admin/moorings: status=%d count=%d, want %d", r.StatusCode, len(moorings), seededCount)
	}
}
