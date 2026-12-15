package auth

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/alexedwards/scs/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// pgUUID wraps a uuid.UUID as a (valid) pgtype.UUID for queries whose param maps to a
// nullable column (e.g. users.identity_id).
func pgUUID(id uuid.UUID) pgtype.UUID { return pgtype.UUID{Bytes: id, Valid: true} }

// LoadIdentity resolves the session principal, binds it to the resolved host, and
// stores the Identity in context. MUST run after scs.LoadAndSave and
// tenancy.Middleware. Any inconsistency fails closed to anonymous (no identity).
func LoadIdentity(store *db.Store, sessions *scs.SessionManager) func(http.Handler) http.Handler {
	return LoadIdentityWithClock(store, sessions, time.Now)
}

// LoadIdentityWithClock is LoadIdentity with an injectable clock for impersonation expiry tests.
func LoadIdentityWithClock(store *db.Store, sessions *scs.SessionManager, now func() time.Time) func(http.Handler) http.Handler {
	if now == nil {
		now = time.Now
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			if id := resolvePrincipal(ctx, store, sessions, now()); id != nil {
				ctx = WithIdentity(ctx, id)
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// resolvePrincipal builds the request principal: the global identity from the session, plus
// the membership resolved for the CURRENT host (zero if the apex or a role-less visitor).
// Cookies are host-scoped, so a session minted at one host is never even presented at another;
// the per-host membership lookup is what makes the same identity an admin at one tenant and a
// role-less visitor at another. Any inconsistency fails closed to anonymous.
func resolvePrincipal(ctx context.Context, store *db.Store, sessions *scs.SessionManager, now time.Time) *Identity {
	identityID, err := uuid.Parse(sessions.GetString(ctx, sessIdentity))
	if err != nil {
		return nil
	}
	impStr := sessions.GetString(ctx, sessImpersonator)
	if impStr == "" {
		return resolveIdentity(ctx, store, identityID)
	}
	impID, err := uuid.Parse(impStr)
	if err != nil || impID == identityID {
		_ = sessions.Destroy(ctx)
		return nil
	}
	untilUnix := sessions.GetInt64(ctx, sessImpersonationUntil)
	if untilUnix <= 0 || now.Unix() >= untilUnix {
		_ = sessions.Destroy(ctx)
		return nil
	}
	impIdent, err := store.Queries().GetIdentityByID(ctx, impID)
	if err != nil || impIdent.Status != "active" || !impIdent.IsPlatformAdmin {
		_ = sessions.Destroy(ctx)
		return nil
	}
	target := resolveIdentityWithOpts(ctx, store, identityID, true)
	if target == nil || target.IsPlatformAdmin {
		_ = sessions.Destroy(ctx)
		return nil
	}
	target.Impersonator = &Impersonator{
		IdentityID:  impIdent.ID,
		Email:       impIdent.Email,
		DisplayName: deref(impIdent.DisplayName),
		Phone:       impIdent.Phone,
		ExpiresAt:   time.Unix(untilUnix, 0).UTC(),
	}
	return target
}

// resolveIdentity builds the principal for identityID at the current host (identity + the
// membership resolved for the resolved tenant, if any). Shared by the request middleware and
// by Service.Resolve (used right after login to return a Me reflecting role-here).
func resolveIdentity(ctx context.Context, store *db.Store, identityID uuid.UUID) *Identity {
	return resolveIdentityWithOpts(ctx, store, identityID, false)
}

func resolveIdentityWithOpts(ctx context.Context, store *db.Store, identityID uuid.UUID, allowDeactivated bool) *Identity {
	ident, err := store.Queries().GetIdentityByID(ctx, identityID)
	if err != nil || (!allowDeactivated && ident.Status != "active") {
		return nil
	}
	id := &Identity{
		AdminNavigationOrder: ident.AdminNavigationOrder,
		IdentityID:           ident.ID, Email: ident.Email, Phone: ident.Phone, DisplayName: deref(ident.DisplayName),
		EmailVerified: ident.EmailVerifiedAt.Valid, IsPlatformAdmin: ident.IsPlatformAdmin,
	}
	if ident.PhotoUpdatedAt.Valid {
		pt := ident.PhotoUpdatedAt.Time
		id.PhotoUpdatedAt = &pt
	}
	if tenant, ok := tenancy.FromContext(ctx); ok {
		// The tenant id is always set in a town, with or without a record. A person with no
		// record has MembershipID zero and no role.
		id.TenantID = tenant.ID
		// Resolve the record for THIS host (RLS-scoped). Absent => no record yet.
		_ = store.WithTenantTx(ctx, tenant.ID, func(q *gen.Queries) error {
			m, e := q.GetMembership(ctx, gen.GetMembershipParams{IdentityID: identityID, TenantID: tenant.ID})
			if e == nil && m.Status == "active" {
				id.MembershipID = m.ID
				if m.Role == RoleAdmin && strings.TrimSpace(ident.Email) == "" {
					id.Role = RoleUser
					id.Permissions = nil
				} else {
					id.Role = m.Role
					id.Permissions = m.Permissions
				}
			}
			return nil
		})
	}
	return id
}

// RequireAuth rejects anonymous requests with 401.
func RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := IdentityFrom(r.Context()); !ok {
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireAdmin allows only an admin grant in the current town; others get 401/403. A platform
// super user passes only where he holds the grant.
func RequireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := IdentityFrom(r.Context())
		if !ok {
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		if !id.IsAdminHere() {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireStaffOrPlatform lets in a town admin or a platform super user. Use it only on the few
// routes the console shares with the town admin. The handler decides the town.
func RequireStaffOrPlatform(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := IdentityFrom(r.Context())
		if !ok {
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		if id.Role != RoleAdmin && !id.IsPlatformAdmin {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireSuperAdmin allows only a platform super-admin (any host) who is not impersonating.
func RequireSuperAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := IdentityFrom(r.Context())
		if !ok {
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		if !id.IsPlatformAdmin || id.IsImpersonating() {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// CSRF requires a matching X-CSRF-Token header (== the session token) on unsafe
// methods. Safe methods pass through. The SPA obtains the token from GET /auth/csrf.
func CSRF(sessions *scs.SessionManager) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodGet, http.MethodHead, http.MethodOptions:
				next.ServeHTTP(w, r)
				return
			}
			// External provider webhooks (e.g. Postmark open/click) are server-to-server and
			// can't carry a session CSRF token; they authenticate with their own shared secret.
			// A browser error report can be sent before the page has a CSRF token. The
			// endpoint only logs and counts, and it is rate-limited per client address.
			// The agent API of the tracker (#305) and the research API (#425) read only the API key
			// in the Authorization header, never the session: a browser cannot send that header from
			// another site.
			if strings.HasPrefix(r.URL.Path, "/api/v1/webhooks/") || r.URL.Path == "/api/v1/client-errors" ||
				strings.HasPrefix(r.URL.Path, "/api/v1/tracker/") ||
				strings.HasPrefix(r.URL.Path, "/api/v1/research/") {
				next.ServeHTTP(w, r)
				return
			}
			want := SessionCSRF(r.Context(), sessions)
			if want == "" || r.Header.Get("X-CSRF-Token") != want {
				http.Error(w, "csrf token invalid", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
