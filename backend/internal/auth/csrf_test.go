package auth_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alexedwards/scs/v2"
	"github.com/alexedwards/scs/v2/memstore"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

func TestCSRFExemptsResearchAgentPaths(t *testing.T) {
	sessions := scs.New()
	sessions.Store = memstore.New()

	mw := sessions.LoadAndSave(auth.CSRF(sessions)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))

	for _, path := range []string{"/api/v1/research/authorities/wellfleet-ma/submissions", "/api/v1/tracker/items/1/comments"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, nil)
		mw.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST %s without CSRF = %d, want 200", path, rec.Code)
		}
	}

	// Non-exempt POST without CSRF token must be rejected with 403.
	for _, path := range []string{"/api/v1/admin/towns/2500174385/website", "/api/v1/research"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, nil)
		mw.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("POST %s without CSRF = %d, want 403", path, rec.Code)
		}
	}
}
