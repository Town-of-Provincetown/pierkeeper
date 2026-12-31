package api

import (
	"net/http/httptest"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
)

func TestHealthResponseRevision(t *testing.T) {
	const sha = "0123456789abcdef0123456789abcdef01234567"
	healthy := db.HealthCheck{DatabaseOK: true, PostGISOK: true}
	for _, tc := range []struct {
		name     string
		health   db.HealthCheck
		revision string
		status   int
	}{
		{"healthy", healthy, sha, 200},
		{"degraded", db.HealthCheck{DatabaseOK: true, Detail: "PostGIS unavailable"}, sha, 503},
		{"local", healthy, "", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			if err := healthResponse(tc.health, tc.revision).VisitGetHealthResponse(w); err != nil {
				t.Fatal(err)
			}
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d", w.Code, tc.status)
			}
			values := w.Header().Values("X-PierKeeper-Revision")
			if tc.revision == "" {
				if len(values) != 0 {
					t.Fatalf("local build reported %q", values)
				}
			} else if len(values) != 1 || values[0] != tc.revision {
				t.Fatalf("revision = %q, want %q", values, tc.revision)
			}
		})
	}
}
