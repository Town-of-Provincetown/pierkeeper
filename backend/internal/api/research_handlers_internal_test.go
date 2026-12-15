package api

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/authorityfacts"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tracker"
)

func TestResearchHandlersGuard(t *testing.T) {
	ctx := context.Background()
	s := &Server{}

	if _, err := s.GetResearchQueue(ctx, GetResearchQueueRequestObject{}); err == nil {
		t.Fatal("GetResearchQueue without key: expected error")
	}
	if _, err := s.GetResearchAuthorityFacts(ctx, GetResearchAuthorityFactsRequestObject{Slug: "wellfleet-ma"}); err == nil {
		t.Fatal("GetResearchAuthorityFacts without key: expected error")
	}
	if _, err := s.SubmitResearchAuthorityFacts(ctx, SubmitResearchAuthorityFactsRequestObject{Slug: "wellfleet-ma"}); err == nil {
		t.Fatal("SubmitResearchAuthorityFacts without key: expected error")
	}
	if r, err := s.RequestAuthorityResearchAgain(ctx, RequestAuthorityResearchAgainRequestObject{Slug: "ptown"}); err != nil {
		t.Fatalf("RequestAuthorityResearchAgain without actor: %v", err)
	} else if _, ok := r.(RequestAuthorityResearchAgain401Response); !ok {
		t.Fatalf("RequestAuthorityResearchAgain without actor = %T, want 401", r)
	}
	if r, err := s.ListAuthorityTrackedSources(ctx, ListAuthorityTrackedSourcesRequestObject{Slug: "ptown"}); err != nil {
		t.Fatalf("ListAuthorityTrackedSources without actor: %v", err)
	} else if _, ok := r.(ListAuthorityTrackedSources401Response); !ok {
		t.Fatalf("ListAuthorityTrackedSources without actor = %T, want 401", r)
	}

	pool, err := pgxpool.New(ctx, "postgres://nobody@127.0.0.1:1/none?connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	store := db.NewStore(pool)
	s.SetTracker(tracker.NewService(store))
	s.authorityFacts = authorityfacts.NewService(store)

	kctx := context.WithValue(ctx, trackerKeyCtx{}, tracker.Actor{KeyID: uuid.New(), Email: "Research bot (API key)"})
	if r, err := s.SubmitResearchAuthorityFacts(kctx, SubmitResearchAuthorityFactsRequestObject{Slug: "wellfleet-ma"}); err != nil {
		t.Fatalf("nil body returned err: %v", err)
	} else if _, ok := r.(SubmitResearchAuthorityFacts400JSONResponse); !ok {
		t.Fatalf("nil body = %T, want 400", r)
	}
	if _, err := s.GetResearchQueue(kctx, GetResearchQueueRequestObject{}); err == nil {
		t.Fatal("GetResearchQueue with unreachable DB: expected error")
	}
	if _, err := s.GetResearchAuthorityFacts(kctx, GetResearchAuthorityFactsRequestObject{Slug: "wellfleet-ma"}); err == nil {
		t.Fatal("GetResearchAuthorityFacts with unreachable DB: expected error")
	}
	if _, err := s.SubmitResearchAuthorityFacts(kctx, SubmitResearchAuthorityFactsRequestObject{
		Slug: "wellfleet-ma",
		Body: &SubmitResearchAuthorityFactsJSONRequestBody{},
	}); err == nil {
		t.Fatal("SubmitResearchAuthorityFacts with unreachable DB: expected error")
	}
}

func TestAuthorityLogoHandlersGuard(t *testing.T) {
	ctx := context.Background()
	s := &Server{}

	if r, err := s.GetAuthorityLogo(ctx, GetAuthorityLogoRequestObject{Slug: "wellfleet-ma"}); err != nil {
		t.Fatalf("GetAuthorityLogo stub: %v", err)
	} else if _, ok := r.(GetAuthorityLogo404Response); !ok {
		t.Fatalf("GetAuthorityLogo stub = %T, want 404", r)
	}
	if r, err := s.GetTownLogo(ctx, GetTownLogoRequestObject{Geoid: "2500174385"}); err != nil {
		t.Fatalf("GetTownLogo stub: %v", err)
	} else if _, ok := r.(GetTownLogo404Response); !ok {
		t.Fatalf("GetTownLogo stub = %T, want 404", r)
	}
	if r, err := s.UploadResearchAuthorityLogo(ctx, UploadResearchAuthorityLogoRequestObject{Slug: "wellfleet-ma"}); err != nil {
		t.Fatalf("UploadResearchAuthorityLogo stub: %v", err)
	} else if _, ok := r.(UploadResearchAuthorityLogo403JSONResponse); !ok {
		t.Fatalf("UploadResearchAuthorityLogo stub = %T, want 403", r)
	}
	if r, err := s.UploadAdminAuthorityLogo(ctx, UploadAdminAuthorityLogoRequestObject{Slug: "wellfleet-ma"}); err != nil {
		t.Fatalf("UploadAdminAuthorityLogo stub: %v", err)
	} else if _, ok := r.(UploadAdminAuthorityLogo403Response); !ok {
		t.Fatalf("UploadAdminAuthorityLogo stub = %T, want 403", r)
	}
	if r, err := s.GetAdminAuthorityLogoFile(ctx, GetAdminAuthorityLogoFileRequestObject{Slug: "wellfleet-ma", Id: uuid.New()}); err != nil {
		t.Fatalf("GetAdminAuthorityLogoFile stub: %v", err)
	} else if _, ok := r.(GetAdminAuthorityLogoFile404Response); !ok {
		t.Fatalf("GetAdminAuthorityLogoFile stub = %T, want 404", r)
	}

	if r, err := s.GetAdminAuthorityLogo(ctx, GetAdminAuthorityLogoRequestObject{Slug: "ptown"}); err != nil {
		t.Fatalf("GetAdminAuthorityLogo unauth: %v", err)
	} else if _, ok := r.(GetAdminAuthorityLogo401Response); !ok {
		t.Fatalf("GetAdminAuthorityLogo unauth = %T, want 401", r)
	}
	if r, err := s.DecideAdminAuthorityLogo(ctx, DecideAdminAuthorityLogoRequestObject{Slug: "ptown"}); err != nil {
		t.Fatalf("DecideAdminAuthorityLogo unauth: %v", err)
	} else if _, ok := r.(DecideAdminAuthorityLogo401Response); !ok {
		t.Fatalf("DecideAdminAuthorityLogo unauth = %T, want 401", r)
	}
	if r, err := s.DeleteAdminAuthorityLogo(ctx, DeleteAdminAuthorityLogoRequestObject{Slug: "ptown"}); err != nil {
		t.Fatalf("DeleteAdminAuthorityLogo unauth: %v", err)
	} else if _, ok := r.(DeleteAdminAuthorityLogo401Response); !ok {
		t.Fatalf("DeleteAdminAuthorityLogo unauth = %T, want 401", r)
	}

	for _, fn := range []func(http.ResponseWriter, *http.Request){
		s.handleAgentUploadAuthorityLogo,
		s.handleAdminUploadAuthorityLogo,
		s.handleAdminAuthorityLogoFile,
	} {
		rec := httptest.NewRecorder()
		fn(rec, httptest.NewRequest(http.MethodPost, "/x", nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauth hand-mounted status = %d, want 401", rec.Code)
		}
	}

	// Unconfigured storage returns 503 for authenticated agent/admin upload and 404 on public logo.
	pool, err := pgxpool.New(ctx, "postgres://nobody@127.0.0.1:1/none?connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	store := db.NewStore(pool)
	s.SetTracker(tracker.NewService(store))
	s.authorityFacts = authorityfacts.NewService(store)

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "logo.png")
	_, _ = fw.Write([]byte("png"))
	_ = mw.WriteField("sourceUrl", "https://www.wellfleet-ma.gov/harbor")
	_ = mw.Close()

	kctx := context.WithValue(ctx, trackerKeyCtx{}, tracker.Actor{KeyID: uuid.New(), Email: "Research bot (API key)"})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/research/authorities/wellfleet-ma/logo", bytes.NewReader(body.Bytes())).WithContext(kctx)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	s.handleAgentUploadAuthorityLogo(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("agent upload without blob = %d, want 503", rec.Code)
	}

	pubRec := httptest.NewRecorder()
	s.handleGetAuthorityLogo(pubRec, httptest.NewRequest(http.MethodGet, "/api/v1/authorities/wellfleet-ma/logo", nil))
	if pubRec.Code != http.StatusNotFound {
		t.Fatalf("public logo without blob = %d, want 404", pubRec.Code)
	}
	geoidRec := httptest.NewRecorder()
	s.handleGetTownLogo(geoidRec, httptest.NewRequest(http.MethodGet, "/api/v1/towns/2500174385/logo", nil))
	if geoidRec.Code != http.StatusNotFound {
		t.Fatalf("public town logo without blob = %d, want 404", geoidRec.Code)
	}
}
