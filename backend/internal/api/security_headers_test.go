package api

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/alexedwards/scs/v2"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// noTowns is a lookup with no municipalities, for router tests that have no database lookup.
type noTowns struct{}

func (noTowns) TenantForSlug(context.Context, string) (*tenancy.Tenant, error) { return nil, nil }

func TestSecurityHeadersOnAuthAndPublicResponses(t *testing.T) {
	// Use the real router without a database. These requests never require a stored identity.
	sessions := scs.New()
	s := &Server{sessions: sessions}
	h := NewRouter(s, tenancy.NewPathResolver(noTowns{}, 0), sessions, nil, nil, "", "harbor.example")
	for _, tt := range []struct {
		name, method, target, host string
		status                     int
		policy, cache              string
	}{
		{"map document", "GET", "/", "harbor.example", 200, "strict-origin", ""},
		{"normal page", "GET", "/login", "harbor.example", 200, "strict-origin", ""},
		{"normal redirect", "GET", "/", "www.harbor.example", 301, "strict-origin", ""},
		{"csrf token", "GET", "/api/v1/auth/csrf", "harbor.example", 200, "no-referrer", "no-store"},
		{"anonymous identity", "GET", "/api/v1/auth/me", "harbor.example", 401, "no-referrer", "no-store"},
		{"csrf refusal", "POST", "/api/v1/auth/login", "harbor.example", 403, "no-referrer", "no-store"},
		// Origin-only applies to same-origin requests too, keeping URL paths and tokens private.
		// It survives client-side navigation from a token page back to the map.
		{"password page", "GET", "/set-password?token=secret", "harbor.example", 200, "strict-origin", "no-store"},
		{"reset page", "GET", "/reset?email=synthetic@example.test", "harbor.example", 200, "strict-origin", "no-store"},
		{"verification page", "GET", "/verify-email?token=secret", "harbor.example", 200, "strict-origin", "no-store"},
		{"unsubscribe page", "GET", "/unsubscribe?token=secret", "harbor.example", 200, "strict-origin", "no-store"},
		{"canonical token redirect", "GET", "/set-password?token=secret", "www.harbor.example", 301, "strict-origin", "no-store"},
		{"town csrf token", "GET", "/provincetown/api/v1/auth/csrf", "harbor.example", 404, "no-referrer", "no-store"},
		{"town password page", "GET", "/provincetown/set-password?token=secret", "harbor.example", 200, "strict-origin", "no-store"},
		{"public image", "GET", "/og-image.png", "harbor.example", 200, "strict-origin", "public, max-age=3600"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(tt.method, tt.target, nil)
			r.Host = tt.host
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tt.status {
				t.Fatalf("status = %d, want %d", w.Code, tt.status)
			}
			if got := w.Header().Get("Referrer-Policy"); got != tt.policy {
				t.Fatalf("referrer policy = %q, want %q", got, tt.policy)
			}
			if got := w.Header().Get("X-Content-Type-Options"); got != "nosniff" {
				t.Fatalf("content type options = %q", got)
			}
			if got := w.Header().Get("Cache-Control"); got != tt.cache {
				t.Fatalf("cache control = %q, want %q", got, tt.cache)
			}
		})
	}
}
