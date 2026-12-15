package api

import (
	"net/http"
	"strings"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

const sharedDevEmail = "shared-dev@example.invalid"

// Use only the dedicated passwordless seed. No browser gets an admin session
// that could survive disabling demo mode. Tenant resolution and CSRF still apply.
func (s *Server) sharedDevIdentity(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/v1/") || r.URL.Path == "/api/v1/health" {
			next.ServeHTTP(w, r)
			return
		}
		ctx := r.Context()
		demo, err := s.store.Queries().GetIdentityByEmail(ctx, sharedDevEmail)
		if err != nil || demo.PasswordHash != nil || demo.Email != sharedDevEmail || !demo.IsPlatformAdmin || demo.Status != "active" {
			http.Error(w, "Dev demo account unavailable", http.StatusServiceUnavailable)
			return
		}
		id := s.auth.Resolve(ctx, demo.ID)
		if id == nil || !id.IsPlatformAdmin || id.Email != sharedDevEmail {
			http.Error(w, "Dev demo account unavailable", http.StatusServiceUnavailable)
			return
		}
		next.ServeHTTP(w, r.WithContext(auth.WithIdentity(ctx, id)))
	})
}
