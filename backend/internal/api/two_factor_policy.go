package api

import (
	"context"
	"log/slog"
	"net/http"
	"strings"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// The field of the refusal when the session is too weak for the place (issue #634).
const fieldTwoFactor = "two_factor"

// twoFactorNeed returns the strength that id needs for this request. The policy of the town is
// read from the database on every call, never from the resolver cache, so a change applies at
// the next request.
func (s *Server) twoFactorNeed(ctx context.Context, id *auth.Identity) (auth.Strength, error) {
	if s.SharedDevAdmin && id.Email == sharedDevEmail && id.IsPlatformAdmin {
		return auth.StrengthNone, nil
	}
	var policy auth.TwoFactorPolicy
	if auth.NeedsTownPolicy(id) {
		row, err := s.store.Queries().GetTenantTwoFactorPolicy(ctx, id.TenantID)
		if err != nil {
			return auth.StrengthNone, err
		}
		policy = auth.TwoFactorPolicy{Employees: row.TwoFactorEmployees, Customers: row.TwoFactorCustomers}
	}
	return auth.NeedFor(id, policy), nil
}

// twoFactorExempt lists the API paths that a session below the need can still use: sign-in,
// sign-out and the rest of /auth (GET /auth/me, the CSRF token, impersonation stop), the
// two-factor routes that the check and the setup use, and the branding of the town.
func twoFactorExempt(r *http.Request) bool {
	p := r.URL.Path
	return strings.HasPrefix(p, "/api/v1/auth/") ||
		p == "/api/v1/me/two-factor" || strings.HasPrefix(p, "/api/v1/me/two-factor/") ||
		(r.Method == http.MethodGet && p == "/api/v1/tenant")
}

// requireTwoFactor refuses an API request of a signed-in person whose session is weaker than the
// need of the place: 403 with field two_factor. The web then shows the check or the setup in
// place. A request without a signed-in person (a visitor, an agent key, a purchase token) is
// never asked. A failed policy read refuses the request: the check fails closed.
func (s *Server) requireTwoFactor(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/v1/") || twoFactorExempt(r) {
			next.ServeHTTP(w, r)
			return
		}
		ctx := r.Context()
		id, ok := auth.IdentityFrom(ctx)
		if !ok {
			next.ServeHTTP(w, r)
			return
		}
		need, err := s.twoFactorNeed(ctx, id)
		if err != nil {
			slog.ErrorContext(ctx, "two-factor: read the policy of the town", "err", err)
			writeJSONError(w, http.StatusInternalServerError, "We could not check the sign-in rules of this town. Try again.", "")
			return
		}
		if auth.SessionStrength(ctx, s.sessions) >= need {
			next.ServeHTTP(w, r)
			return
		}
		writeJSONError(w, http.StatusForbidden, twoFactorNeedMessage(id, need), fieldTwoFactor)
	})
}

// twoFactorNeedMessage says why the request needs a second factor.
func twoFactorNeedMessage(id *auth.Identity, need auth.Strength) string {
	switch {
	case id.IsPlatformAdmin || id.Impersonator != nil:
		return "Super users must confirm it is them with an authenticator app, a passkey or a recovery code."
	case need == auth.StrengthStrong:
		return "This town requires staff to confirm it is them with an authenticator app, a passkey or a recovery code."
	default:
		return "This town requires a second step at sign-in. Confirm it is you to continue."
	}
}

// meTwoFactor is the twoFactor part of Me: what this place needs and what the session has.
// A failed policy read is logged and leaves the part out; requireTwoFactor still refuses.
func (s *Server) meTwoFactor(ctx context.Context, id *auth.Identity) *TwoFactorNeed {
	need, err := s.twoFactorNeed(ctx, id)
	if err != nil {
		slog.ErrorContext(ctx, "two-factor: read the policy of the town for me", "err", err)
		return nil
	}
	return &TwoFactorNeed{Required: strengthOut(need), Session: strengthOut(auth.SessionStrength(ctx, s.sessions))}
}

// ---------- the town settings ----------

func (s *Server) GetTwoFactorPolicy(ctx context.Context, _ GetTwoFactorPolicyRequestObject) (GetTwoFactorPolicyResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return nil, errNoTenant
	}
	row, err := s.store.Queries().GetTenantTwoFactorPolicy(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	return GetTwoFactorPolicy200JSONResponse{Employees: row.TwoFactorEmployees, Customers: row.TwoFactorCustomers}, nil
}

// UpdateTwoFactorPolicy saves both switches of the town. It writes admin_audit_log and a
// Logbook entry in the same transaction. A town admin and a super user can both change it.
func (s *Server) UpdateTwoFactorPolicy(ctx context.Context, req UpdateTwoFactorPolicyRequestObject) (UpdateTwoFactorPolicyResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	actor, authenticated := auth.IdentityFrom(ctx)
	if !ok || !authenticated {
		return nil, errNoTenant
	}
	if req.Body == nil {
		return UpdateTwoFactorPolicy400JSONResponse{Message: "Choose who must use two-factor sign-in."}, nil
	}
	saved, err := s.saveTwoFactorPolicy(ctx, t.ID, actor, *req.Body, nil)
	if err != nil {
		return nil, err
	}
	return UpdateTwoFactorPolicy200JSONResponse{Employees: saved.TwoFactorEmployees, Customers: saved.TwoFactorCustomers}, nil
}

// feedTwoFactorPolicy is the audit action and the Logbook kind of a policy change.
const feedTwoFactorPolicy = "two_factor.policy_updated"

func twoFactorPolicyWords(employees, customers bool) string {
	switch {
	case employees && customers:
		return "required for staff and customers"
	case employees:
		return "required for staff"
	case customers:
		return "required for customers"
	default:
		return "optional"
	}
}
