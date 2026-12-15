package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tracker"
)

// The handlers of the tracker API keys (#305, #423) check the super user again, and the agent
// handlers refuse to run without a key (the routes are already behind requireAgentKey). A
// request with no body gets a 400 that says what is missing. A database that fails gives an
// error (a 500), never an answer.
func TestTrackerAgentHandlersGuard(t *testing.T) {
	ctx := context.Background()
	s := &Server{}
	if r, _ := s.ListTrackerApiKeys(ctx, ListTrackerApiKeysRequestObject{}); r != (ListTrackerApiKeys403Response{}) {
		t.Fatalf("list keys with no super user: %T", r)
	}
	if r, _ := s.CreateTrackerApiKey(ctx, CreateTrackerApiKeyRequestObject{}); r != (CreateTrackerApiKey403Response{}) {
		t.Fatalf("create a key with no super user: %T", r)
	}
	if r, _ := s.RevokeTrackerApiKey(ctx, RevokeTrackerApiKeyRequestObject{}); r != (RevokeTrackerApiKey403Response{}) {
		t.Fatalf("revoke a key with no super user: %T", r)
	}
	if _, err := s.AgentListTrackerItems(ctx, AgentListTrackerItemsRequestObject{}); err == nil {
		t.Fatal("agent list without a key: no error")
	}
	if _, err := s.AgentGetTrackerItem(ctx, AgentGetTrackerItemRequestObject{Number: 1}); err == nil {
		t.Fatal("agent read without a key: no error")
	}
	if _, err := s.AgentAddTrackerComment(ctx, AgentAddTrackerCommentRequestObject{Number: 1}); err == nil {
		t.Fatal("agent comment without a key: no error")
	}
	if _, err := s.AgentSetTrackerStatus(ctx, AgentSetTrackerStatusRequestObject{Number: 1}); err == nil {
		t.Fatal("agent status without a key: no error")
	}
	if _, err := s.AgentExportTrackerItems(ctx, AgentExportTrackerItemsRequestObject{}); err == nil {
		t.Fatal("agent export without a key: no error")
	}
	if _, err := s.AgentImportTrackerItems(ctx, AgentImportTrackerItemsRequestObject{}); err == nil {
		t.Fatal("agent import without a key: no error")
	}

	// A database that cannot be reached: nothing listens on port 1.
	pool, err := pgxpool.New(ctx, "postgres://nobody@127.0.0.1:1/none?connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	s.SetTracker(tracker.NewService(db.NewStore(pool)))
	sctx := auth.WithIdentity(ctx, &auth.Identity{IdentityID: uuid.New(), Email: "ops@harbor.app", IsPlatformAdmin: true})
	if r, _ := s.CreateTrackerApiKey(sctx, CreateTrackerApiKeyRequestObject{}); r == nil {
		t.Fatal("create a key with no body: no answer")
	} else if e, ok := r.(CreateTrackerApiKey400JSONResponse); !ok || e.Message == "" {
		t.Fatalf("create a key with no body: %#v", r)
	}
	if _, err := s.ListTrackerApiKeys(sctx, ListTrackerApiKeysRequestObject{}); err == nil {
		t.Fatal("list keys with no database: no error")
	}
	if _, err := s.CreateTrackerApiKey(sctx, CreateTrackerApiKeyRequestObject{Body: &CreateTrackerApiKeyJSONRequestBody{Name: "x"}}); err == nil {
		t.Fatal("create a key with no database: no error")
	}
	badScope := TrackerApiKeyScope("admin")
	if r, _ := s.CreateTrackerApiKey(sctx, CreateTrackerApiKeyRequestObject{Body: &CreateTrackerApiKeyJSONRequestBody{Name: "x", Scope: &badScope}}); r == nil {
		t.Fatal("create a key with invalid scope: no answer")
	} else if e, ok := r.(CreateTrackerApiKey400JSONResponse); !ok || e.Field == nil || *e.Field != "scope" {
		t.Fatalf("create a key with invalid scope: %#v", r)
	}
	if _, err := s.RevokeTrackerApiKey(sctx, RevokeTrackerApiKeyRequestObject{Id: openapi_types.UUID(uuid.New())}); err == nil {
		t.Fatal("revoke a key with no database: no error")
	}

	kctx := context.WithValue(ctx, trackerKeyCtx{}, tracker.Actor{KeyID: uuid.New(), Email: "Builder (API key)"})
	if r, _ := s.AgentAddTrackerComment(kctx, AgentAddTrackerCommentRequestObject{Number: 1}); r == nil {
		t.Fatal("agent comment with no body: no answer")
	} else if e, ok := r.(AgentAddTrackerComment400JSONResponse); !ok || e.Message == "" {
		t.Fatalf("agent comment with no body: %#v", r)
	}
	if r, _ := s.AgentSetTrackerStatus(kctx, AgentSetTrackerStatusRequestObject{Number: 1}); r == nil {
		t.Fatal("agent status with no body: no answer")
	} else if e, ok := r.(AgentSetTrackerStatus400JSONResponse); !ok || e.Message == "" {
		t.Fatalf("agent status with no body: %#v", r)
	}
	if _, err := s.AgentListTrackerItems(kctx, AgentListTrackerItemsRequestObject{}); err == nil {
		t.Fatal("agent list with no database: no error")
	}
	if r, _ := s.AgentImportTrackerItems(kctx, AgentImportTrackerItemsRequestObject{}); r == nil {
		t.Fatal("agent import with no body: no answer")
	} else if e, ok := r.(AgentImportTrackerItems400JSONResponse); !ok || e.Message == "" {
		t.Fatalf("agent import with no body: %#v", r)
	}
	if _, err := s.AgentExportTrackerItems(kctx, AgentExportTrackerItemsRequestObject{}); err == nil {
		t.Fatal("agent export with no database: no error")
	}
	if _, err := s.AgentGetTrackerItem(kctx, AgentGetTrackerItemRequestObject{Number: 1}); err == nil {
		t.Fatal("agent read with no database: no error")
	}
	if _, err := s.AgentAddTrackerComment(kctx, AgentAddTrackerCommentRequestObject{Number: 1, Body: &AgentAddTrackerCommentJSONRequestBody{Body: "x"}}); err == nil {
		t.Fatal("agent comment with no database: no error")
	}
	if _, err := s.AgentSetTrackerStatus(kctx, AgentSetTrackerStatusRequestObject{Number: 1, Body: &AgentSetTrackerStatusJSONRequestBody{Status: "ready"}}); err == nil {
		t.Fatal("agent status with no database: no error")
	}

	// The middleware answers 500 with a generic message when it cannot check the key.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tracker/items", nil)
	req.Header.Set("Authorization", "Bearer pkt_somekey")
	s.requireAgentKey(tracker.KeyScopeTracker)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("the request passed") })).ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "127.0.0.1") {
		t.Fatalf("no database: %d %s", rec.Code, rec.Body.String())
	}
}

// TestRequireAgentKeyScope checks requireAgentKey(tracker.KeyScopeResearch) against a real
// database (#423): a tracker key is refused with 403 naming both scopes without updating
// last_used_at, and a research key is admitted with 200 and updates last_used_at.
func TestRequireAgentKeyScope(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	dsn := testutil.RequirePostgis(t)
	if err := db.RunMigrations(dsn); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	var actorID uuid.UUID
	if err := pool.QueryRow(ctx, `
		WITH i AS (INSERT INTO identities (is_platform_admin, status)
		VALUES (true, 'active')
		RETURNING id), e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'scope-ops@harbor.app', true FROM i)
		SELECT id FROM i`).Scan(&actorID); err != nil {
		t.Fatal(err)
	}

	s := &Server{}
	s.SetTracker(tracker.NewService(db.NewStore(pool)))
	actor := tracker.Actor{ID: actorID, Email: "scope-ops@harbor.app"}

	trackerKey, trackerToken, err := s.tracker.CreateAPIKey(ctx, actor, "Tracker bot", tracker.KeyScopeTracker)
	if err != nil {
		t.Fatal(err)
	}
	researchKey, researchToken, err := s.tracker.CreateAPIKey(ctx, actor, "Research bot", tracker.KeyScopeResearch)
	if err != nil {
		t.Fatal(err)
	}

	// First use the tracker key on a tracker-scoped middleware so last_used_at is populated.
	trackerGate := s.requireAgentKey(tracker.KeyScopeTracker)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tracker/items", nil)
	req.Header.Set("Authorization", "Bearer "+trackerToken)
	trackerGate.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("tracker key on tracker route: %d %s", rec.Code, rec.Body.String())
	}
	var trackerUsedBefore *time.Time
	if err := pool.QueryRow(ctx, `SELECT last_used_at FROM tracker_api_keys WHERE id = $1`, trackerKey.ID).Scan(&trackerUsedBefore); err != nil || trackerUsedBefore == nil {
		t.Fatalf("tracker last_used_at before mismatch: %v (%v)", trackerUsedBefore, err)
	}

	var seenActor tracker.Actor
	researchGate := s.requireAgentKey(tracker.KeyScopeResearch)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var ok bool
		seenActor, ok = s.trackerKeyActor(r.Context())
		if !ok {
			t.Fatal("missing trackerKeyActor inside research gate")
		}
		w.WriteHeader(http.StatusOK)
	}))

	// Tracker key on research gate -> 403 naming both scopes, last_used_at unchanged.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/research/queue", nil)
	req.Header.Set("Authorization", "Bearer "+trackerToken)
	researchGate.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("tracker key on research gate: %d %s, want 403", rec.Code, rec.Body.String())
	}
	var refused ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &refused); err != nil {
		t.Fatalf("decode 403 body: %v", err)
	}
	if !strings.Contains(refused.Message, tracker.KeyScopeTracker) || !strings.Contains(refused.Message, tracker.KeyScopeResearch) {
		t.Fatalf("403 message %q must name both tracker and research", refused.Message)
	}
	var trackerUsedAfter *time.Time
	if err := pool.QueryRow(ctx, `SELECT last_used_at FROM tracker_api_keys WHERE id = $1`, trackerKey.ID).Scan(&trackerUsedAfter); err != nil || trackerUsedAfter == nil {
		t.Fatalf("tracker last_used_at after mismatch: %v (%v)", trackerUsedAfter, err)
	}
	if !trackerUsedAfter.Equal(*trackerUsedBefore) {
		t.Fatalf("tracker last_used_at changed on 403: before=%v after=%v", *trackerUsedBefore, *trackerUsedAfter)
	}

	// Research key on research gate -> 200, actor set, last_used_at updated.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/research/queue", nil)
	req.Header.Set("Authorization", "Bearer "+researchToken)
	researchGate.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("research key on research gate: %d %s, want 200", rec.Code, rec.Body.String())
	}
	if seenActor.KeyID != researchKey.ID || seenActor.Email != "Research bot (API key)" {
		t.Fatalf("research actor = %+v, want key %s", seenActor, researchKey.ID)
	}
	var researchUsed *time.Time
	if err := pool.QueryRow(ctx, `SELECT last_used_at FROM tracker_api_keys WHERE id = $1`, researchKey.ID).Scan(&researchUsed); err != nil || researchUsed == nil {
		t.Fatalf("research last_used_at not set: %v (%v)", researchUsed, err)
	}
}
