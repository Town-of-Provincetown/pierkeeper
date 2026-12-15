package auth_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

func TestImpersonationSessionLifecycleAndSecurity(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	appDSN := testutil.AppDSN(t, superDSN)
	appPool, err := pgxpool.New(ctx, appDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer appPool.Close()

	store := db.NewStore(appPool)
	sqlDB := stdlib.OpenDBFromPool(superPool)
	defer sqlDB.Close()
	sessions := auth.NewSessionManager(sqlDB, false)

	var superID, activeUserID, deactivatedUserID, otherSuperID uuid.UUID
	if err := superPool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (display_name,is_platform_admin,status)
		VALUES ('Olive Ops',true,'active') RETURNING id), e AS (INSERT INTO identity_emails (identity_id,email,is_primary) SELECT id,'ops@harbor.app',true FROM i) SELECT id FROM i`).Scan(&superID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (display_name,is_platform_admin,status)
		VALUES ('Jane Doe',false,'active') RETURNING id), e AS (INSERT INTO identity_emails (identity_id,email,is_primary) SELECT id,'jane@x.test',true FROM i) SELECT id FROM i`).Scan(&activeUserID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (display_name,is_platform_admin,status)
		VALUES ('Bob Blocked',false,'deactivated') RETURNING id), e AS (INSERT INTO identity_emails (identity_id,email,is_primary) SELECT id,'blocked@x.test',true FROM i) SELECT id FROM i`).Scan(&deactivatedUserID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (display_name,is_platform_admin,status)
		VALUES ('Other Ops',true,'active') RETURNING id), e AS (INSERT INTO identity_emails (identity_id,email,is_primary) SELECT id,'other@harbor.app',true FROM i) SELECT id FROM i`).Scan(&otherSuperID); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	mw := sessions.LoadAndSave(auth.LoadIdentityWithClock(store, sessions, func() time.Time { return now })(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/start-active":
			if err := auth.StartImpersonation(r.Context(), sessions, superID, activeUserID, now.Add(auth.ImpersonationTTL)); err != nil {
				t.Fatal(err)
			}
		case "/start-deactivated":
			if err := auth.StartImpersonation(r.Context(), sessions, superID, deactivatedUserID, now.Add(auth.ImpersonationTTL)); err != nil {
				t.Fatal(err)
			}
		case "/start-super":
			if err := auth.StartImpersonation(r.Context(), sessions, superID, otherSuperID, now.Add(auth.ImpersonationTTL)); err != nil {
				t.Fatal(err)
			}
		case "/stop":
			if err := auth.EndImpersonation(r.Context(), sessions, superID); err != nil {
				t.Fatal(err)
			}
		case "/check":
			id, ok := auth.IdentityFrom(r.Context())
			if !ok {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if id.IsPlatformAdmin && id.IsImpersonating() {
				t.Fatal("impersonated session must not have IsPlatformAdmin")
			}
			w.Header().Set("X-Identity", id.IdentityID.String())
			w.Header().Set("X-Real-Identity", id.RealIdentityID().String())
			if id.IsImpersonating() {
				w.Header().Set("X-Impersonating", "true")
			}
		case "/super":
			auth.RequireSuperAdmin(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			})).ServeHTTP(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
	})))

	do := func(path string, cookies []*http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		mw.ServeHTTP(rec, req)
		return rec
	}

	// Start impersonation as active customer.
	r1 := do("/start-active", nil)
	c1 := r1.Result().Cookies()
	rCheck := do("/check", c1)
	if rCheck.Code != 200 || rCheck.Header().Get("X-Identity") != activeUserID.String() ||
		rCheck.Header().Get("X-Real-Identity") != superID.String() || rCheck.Header().Get("X-Impersonating") != "true" {
		t.Fatalf("impersonated active user check failed: code=%d headers=%v", rCheck.Code, rCheck.Header())
	}
	// RequireSuperAdmin must refuse while impersonating.
	if rSuper := do("/super", c1); rSuper.Code != http.StatusForbidden {
		t.Fatalf("RequireSuperAdmin while impersonating: got %d, want 403", rSuper.Code)
	}

	// Expiry: 59m59s still valid, 60m01s destroys session and fails closed to 401.
	now = now.Add(59*time.Minute + 59*time.Second)
	if r := do("/check", c1); r.Code != 200 {
		t.Fatalf("at 59m59s: got %d, want 200", r.Code)
	}
	now = now.Add(2 * time.Second)
	if r := do("/check", c1); r.Code != http.StatusUnauthorized {
		t.Fatalf("after 1h expiry: got %d, want 401", r.Code)
	}

	// Deactivated non-Superuser can be impersonated and stopped cleanly.
	r2 := do("/start-deactivated", nil)
	c2 := r2.Result().Cookies()
	if r := do("/check", c2); r.Code != 200 || r.Header().Get("X-Identity") != deactivatedUserID.String() {
		t.Fatalf("deactivated user impersonation check: %d %v", r.Code, r.Header())
	}
	rStop := do("/stop", c2)
	cStop := rStop.Result().Cookies()
	if r := do("/super", cStop); r.Code != 200 {
		t.Fatalf("RequireSuperAdmin after stop: got %d, want 200", r.Code)
	}
	if r := do("/check", cStop); r.Code != 200 || r.Header().Get("X-Identity") != superID.String() || r.Header().Get("X-Impersonating") != "" {
		t.Fatalf("restored superuser check: %d %v", r.Code, r.Header())
	}

	// Even if a session cookie somehow targeted a Superuser, resolvePrincipal fails closed.
	rBad := do("/start-super", nil)
	if r := do("/check", rBad.Result().Cookies()); r.Code != http.StatusUnauthorized {
		t.Fatalf("target superuser in session must fail closed: got %d, want 401", r.Code)
	}

	// InvalidateSessions on the Superuser also destroys an active impersonation session.
	r3 := do("/start-active", nil)
	c3 := r3.Result().Cookies()
	if err := auth.InvalidateSessions(ctx, sessions, superID.String()); err != nil {
		t.Fatal(err)
	}
	if r := do("/check", c3); r.Code != http.StatusUnauthorized {
		t.Fatalf("InvalidateSessions for impersonator must end impersonation: got %d, want 401", r.Code)
	}
}
