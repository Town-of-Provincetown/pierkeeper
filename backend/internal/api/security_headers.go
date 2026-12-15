package api

import (
	"net/http"
	"strings"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// securityHeaders protects token links before redirects, sessions, or CSRF checks run.
// The town prefix is not stripped yet at this point in the chain, so it tests the page path.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Tile providers need a legitimate referrer. Origin-only excludes paths and query tokens,
		// including after the SPA navigates from a token page back to the map.
		w.Header().Set("Referrer-Policy", "strict-origin")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		p := tenancy.PagePath(r.URL.Path)
		authAPI := strings.HasPrefix(p, "/api/v1/auth/")
		if authAPI {
			w.Header().Set("Referrer-Policy", "no-referrer")
		}
		if authAPI || p == "/set-password" || p == "/verify-email" || p == "/reset" || p == "/unsubscribe" {
			w.Header().Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}
