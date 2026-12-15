package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/applications"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/config"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/documents"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/finance"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/ingest"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/permits"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/platform"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/profile"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
)

// testIngestService builds an ingest service backed by a throwaway filesystem staging dir, for
// the e2e harnesses that construct a full api.Server.
func testIngestService(t *testing.T, store *db.Store) *ingest.Service {
	t.Helper()
	blob, err := storage.New(config.Config{StagingDir: t.TempDir()})
	if err != nil {
		t.Fatalf("storage: %v", err)
	}
	return ingest.NewService(store, blob)
}

func testDocumentsService(t *testing.T, store *db.Store) *documents.Service {
	t.Helper()
	blob, err := storage.New(config.Config{StagingDir: t.TempDir()})
	if err != nil {
		t.Fatalf("storage: %v", err)
	}
	return documents.NewService(store, blob)
}

func TestTenantEndpointResolvesByPath(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()
	if _, err := superPool.Exec(ctx,
		`INSERT INTO tenants (slug,name,primary_color,logo_url) VALUES ('ptown','Provincetown Harbor','#0ea5e9','https://evil.example/unvalidated.png')`); err != nil {
		t.Fatalf("seed: %v", err)
	}

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatalf("app pool: %v", err)
	}
	defer appPool.Close()

	sqlDB, err := sql.Open("pgx", testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()

	store := db.NewStore(appPool)
	sessions := auth.NewSessionManager(sqlDB, false)
	authsvc := auth.NewService(store, auth.LogMailer{}, func(base, path, raw string) string { return base + path }, func(slug string) string { return "http://harbor.app/" + slug })
	resolver := tenancy.NewPathResolver(api.NewLookup(store), 0)
	h := api.NewRouter(api.NewServer(store, authsvc, sessions, spatial.NewService(store), applications.NewService(store, auth.LogMailer{}, func(slug string) string { return "http://harbor.app/" + slug }, billing.NewService(store)), platform.NewService(store, permits.NewService(store), vessels.NewService(store), profile.NewService(store)), permits.NewService(store), billing.NewService(store), vessels.NewService(store), profile.NewService(store), testIngestService(t, store), testDocumentsService(t, store), finance.NewService(store, finance.NewFakeProvider()), "test-webhook-secret", "stripe-test-secret"), resolver, sessions, store, nil, "", "")

	// Health is reachable without a tenant.
	// The check has a deadline of 3 seconds. The first query of a new database can take longer
	// when the test server is under load, so a 503 gets more attempts.
	var healthRR *httptest.ResponseRecorder
	for attempt := 0; attempt < 6; attempt++ {
		healthRR = httptest.NewRecorder()
		h.ServeHTTP(healthRR, httptest.NewRequest("GET", "http://harbor.app/api/v1/health", nil))
		if healthRR.Code != http.StatusServiceUnavailable {
			break
		}
	}
	if healthRR.Code != http.StatusOK {
		t.Fatalf("health: got %d", healthRR.Code)
	}

	// The town path resolves and returns that tenant's theme.
	req := httptest.NewRequest("GET", "http://harbor.app/ptown/api/v1/tenant", nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("town path: got %d", rr.Code)
	}
	var body struct {
		Name  string `json:"name"`
		Theme struct {
			PrimaryColor string  `json:"primaryColor"`
			LogoUrl      *string `json:"logoUrl"`
		} `json:"theme"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Name != "Provincetown Harbor" || body.Theme.PrimaryColor != "#0ea5e9" || body.Theme.LogoUrl != nil {
		t.Fatalf("unexpected tenant body: %+v", body)
	}

	// Platform apex -> 404 on a tenant-only route (RequireTenant).
	req2 := httptest.NewRequest("GET", "http://harbor.app/api/v1/tenant", nil)
	rr2 := httptest.NewRecorder()
	h.ServeHTTP(rr2, req2)
	if rr2.Code != http.StatusNotFound {
		t.Fatalf("apex: expected 404, got %d", rr2.Code)
	}
}
