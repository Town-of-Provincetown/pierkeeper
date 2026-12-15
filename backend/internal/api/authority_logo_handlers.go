package api

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/authorityfacts"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/images"
)

func authorityLogoOut(rec *authorityfacts.AuthorityLogoRecord) AuthorityLogo {
	var reviewerName *string
	if rec.Row.ReviewerName != "" {
		rn := rec.Row.ReviewerName
		reviewerName = &rn
	}
	var sourceKind *AuthoritySourceKind
	if rec.Row.SourceKind != nil {
		sk := AuthoritySourceKind(*rec.Row.SourceKind)
		sourceKind = &sk
	}
	return AuthorityLogo{
		Id:              openapi_types.UUID(rec.Row.ID),
		TownGeoid:       rec.Row.TownGeoid,
		State:           AuthorityLogoStateKind(rec.Row.State),
		ContentType:     rec.Row.ContentType,
		ByteSize:        rec.Row.ByteSize,
		Sha256:          rec.Row.Sha256,
		Width:           rec.Row.Width,
		Height:          rec.Row.Height,
		Url:             rec.PublicURL,
		PreviewUrl:      rec.PreviewURL,
		SourceUrl:       rec.Row.SourceUrl,
		SourceKind:      sourceKind,
		LinkedFromUrl:   rec.Row.LinkedFromUrl,
		ProposerName:    rec.Row.ProposerName,
		ReviewerName:    reviewerName,
		ReviewedAt:      tsPtr(rec.Row.ReviewedAt),
		RejectionReason: rec.Row.RejectionReason,
		CreatedAt:       rec.Row.CreatedAt.Time.UTC(),
	}
}

func authorityLogoStateOut(st authorityfacts.AuthorityLogoStateResult) AuthorityLogoState {
	var out AuthorityLogoState
	if st.Approved != nil {
		a := authorityLogoOut(st.Approved)
		out.Approved = &a
	}
	if st.Proposed != nil {
		p := authorityLogoOut(st.Proposed)
		out.Proposed = &p
	}
	return out
}

// Strict-interface stubs for hand-mounted multipart and streaming routes.
func (s *Server) GetAuthorityLogo(_ context.Context, _ GetAuthorityLogoRequestObject) (GetAuthorityLogoResponseObject, error) {
	return GetAuthorityLogo404Response{}, nil
}

func (s *Server) GetTownLogo(_ context.Context, _ GetTownLogoRequestObject) (GetTownLogoResponseObject, error) {
	return GetTownLogo404Response{}, nil
}

func (s *Server) UploadResearchAuthorityLogo(_ context.Context, _ UploadResearchAuthorityLogoRequestObject) (UploadResearchAuthorityLogoResponseObject, error) {
	return UploadResearchAuthorityLogo403JSONResponse{Message: "Forbidden."}, nil
}

func (s *Server) UploadAdminAuthorityLogo(_ context.Context, _ UploadAdminAuthorityLogoRequestObject) (UploadAdminAuthorityLogoResponseObject, error) {
	return UploadAdminAuthorityLogo403Response{}, nil
}

func (s *Server) GetAdminAuthorityLogoFile(_ context.Context, _ GetAdminAuthorityLogoFileRequestObject) (GetAdminAuthorityLogoFileResponseObject, error) {
	return GetAdminAuthorityLogoFile404Response{}, nil
}

// GetAdminAuthorityLogo returns approved and proposed logo state for one Authority (super-admin only).
func (s *Server) GetAdminAuthorityLogo(ctx context.Context, req GetAdminAuthorityLogoRequestObject) (GetAdminAuthorityLogoResponseObject, error) {
	if _, ok := platformActor(ctx); !ok {
		return GetAdminAuthorityLogo401Response{}, nil
	}
	st, err := s.authorityFacts.GetAuthorityLogoState(ctx, req.Slug)
	if errors.Is(err, authorityfacts.ErrTownNotFound) {
		return GetAdminAuthorityLogo404JSONResponse{Message: "No Authority has that slug.", Field: fieldPtr("slug")}, nil
	}
	if err != nil {
		return nil, err
	}
	return GetAdminAuthorityLogo200JSONResponse(authorityLogoStateOut(st)), nil
}

// DecideAdminAuthorityLogo approves or rejects a proposed logo, or removes the approved logo.
func (s *Server) DecideAdminAuthorityLogo(ctx context.Context, req DecideAdminAuthorityLogoRequestObject) (DecideAdminAuthorityLogoResponseObject, error) {
	actor, ok := consoleActor(ctx)
	if !ok {
		return DecideAdminAuthorityLogo401Response{}, nil
	}
	if req.Body == nil {
		return DecideAdminAuthorityLogo400JSONResponse{Message: "The request has no body."}, nil
	}
	st, err := s.authorityFacts.DecideAuthorityLogo(ctx, actor, req.Slug, string(req.Body.Decision), req.Body.RejectionReason)
	if errors.Is(err, authorityfacts.ErrTownNotFound) {
		return DecideAdminAuthorityLogo404JSONResponse{Message: "No Authority has that slug.", Field: fieldPtr("slug")}, nil
	}
	if errors.Is(err, authorityfacts.ErrLogoNotFound) {
		return DecideAdminAuthorityLogo404JSONResponse{Message: "This Authority has no approved logo."}, nil
	}
	if status, e, ok := authorityFactsRefusal(err); ok {
		if status == http.StatusConflict {
			return DecideAdminAuthorityLogo409JSONResponse(e), nil
		}
		return DecideAdminAuthorityLogo400JSONResponse(e), nil
	}
	if err != nil {
		return nil, err
	}
	s.clearTownsCaches()
	return DecideAdminAuthorityLogo200JSONResponse(authorityLogoStateOut(st)), nil
}

// DeleteAdminAuthorityLogo removes the current approved logo for an Authority.
func (s *Server) DeleteAdminAuthorityLogo(ctx context.Context, req DeleteAdminAuthorityLogoRequestObject) (DeleteAdminAuthorityLogoResponseObject, error) {
	actor, ok := consoleActor(ctx)
	if !ok {
		return DeleteAdminAuthorityLogo401Response{}, nil
	}
	st, err := s.authorityFacts.DecideAuthorityLogo(ctx, actor, req.Slug, authorityfacts.LogoDecisionRemove, nil)
	if errors.Is(err, authorityfacts.ErrTownNotFound) {
		return DeleteAdminAuthorityLogo404JSONResponse{Message: "No Authority has that slug.", Field: fieldPtr("slug")}, nil
	}
	if errors.Is(err, authorityfacts.ErrLogoNotFound) {
		return DeleteAdminAuthorityLogo404JSONResponse{Message: "This Authority has no approved logo."}, nil
	}
	if _, e, ok := authorityFactsRefusal(err); ok {
		return DeleteAdminAuthorityLogo409JSONResponse(e), nil
	}
	if err != nil {
		return nil, err
	}
	s.clearTownsCaches()
	return DeleteAdminAuthorityLogo200JSONResponse(authorityLogoStateOut(st)), nil
}

func readMultipartLogoFile(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, images.MaxLogoBytes+(1<<20))
	if err := r.ParseMultipartForm(4 << 20); err != nil { // #nosec G120 -- bounded by MaxBytesReader above
		if tooLarge(err) {
			writeAPIErrorField(w, http.StatusRequestEntityTooLarge, "Logo file must be 2 MB or smaller.", "file")
			return nil, false
		}
		writeAPIErrorField(w, http.StatusBadRequest, "The form could not be read. Please try again.", "file")
		return nil, false
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	f, _, err := r.FormFile("file")
	if err != nil {
		writeAPIErrorField(w, http.StatusBadRequest, "Choose a logo file.", "file")
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, images.MaxLogoBytes+1))
	_ = f.Close()
	if err != nil {
		writeAPIErrorField(w, http.StatusBadRequest, "The logo file could not be read. Please try again.", "file")
		return nil, false
	}
	if len(data) > images.MaxLogoBytes {
		writeAPIErrorField(w, http.StatusBadRequest, "Logo file must be 2 MB or smaller.", "file")
		return nil, false
	}
	return data, true
}

// handleAgentUploadAuthorityLogo serves POST /api/v1/research/authorities/{slug}/logo.
func (s *Server) handleAgentUploadAuthorityLogo(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.researchActor(r.Context())
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "Send a valid research API key.")
		return
	}
	data, ok := readMultipartLogoFile(w, r)
	if !ok {
		return
	}
	slug := chi.URLParam(r, "slug")
	sourceURL := strings.TrimSpace(r.FormValue("sourceUrl"))
	var linkedFrom *string
	if v := strings.TrimSpace(r.FormValue("linkedFromUrl")); v != "" {
		linkedFrom = &v
	}

	rec, err := s.authorityFacts.ProposeAuthorityLogo(r.Context(), actor, slug, data, sourceURL, linkedFrom)
	if errors.Is(err, authorityfacts.ErrTownNotFound) {
		writeAPIErrorField(w, http.StatusNotFound, "No Authority has that slug.", "slug")
		return
	}
	if errors.Is(err, authorityfacts.ErrNoLogoStorage) {
		writeAPIError(w, http.StatusServiceUnavailable, "Logo storage is not configured.")
		return
	}
	if status, e, ok := authorityFactsRefusal(err); ok {
		writeJSON(w, status, e)
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "research: upload authority logo", "req", middleware.GetReqID(r.Context()), "slug", slug, "err", err)
		writeAPIError(w, http.StatusInternalServerError, "Something went wrong on our end. The harbormaster's team has been notified.")
		return
	}
	writeJSON(w, http.StatusCreated, authorityLogoOut(rec))
}

// handleAdminUploadAuthorityLogo serves POST /api/v1/admin/authorities/{slug}/logo.
func (s *Server) handleAdminUploadAuthorityLogo(w http.ResponseWriter, r *http.Request) {
	actor, ok := consoleActor(r.Context())
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "Authentication required.")
		return
	}
	data, ok := readMultipartLogoFile(w, r)
	if !ok {
		return
	}
	slug := chi.URLParam(r, "slug")
	st, err := s.authorityFacts.UploadAuthorityLogo(r.Context(), actor, slug, data)
	if errors.Is(err, authorityfacts.ErrTownNotFound) {
		writeAPIErrorField(w, http.StatusNotFound, "No Authority has that slug.", "slug")
		return
	}
	if errors.Is(err, authorityfacts.ErrNoLogoStorage) {
		writeAPIError(w, http.StatusServiceUnavailable, "Logo storage is not configured.")
		return
	}
	if status, e, ok := authorityFactsRefusal(err); ok {
		writeJSON(w, status, e)
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "console: upload authority logo", "req", middleware.GetReqID(r.Context()), "slug", slug, "err", err)
		writeAPIError(w, http.StatusInternalServerError, "Something went wrong on our end. The harbormaster's team has been notified.")
		return
	}
	s.clearTownsCaches()
	writeJSON(w, http.StatusOK, authorityLogoStateOut(st))
}

// handleGetAuthorityLogo serves GET /api/v1/authorities/{slug}/logo (public; approved only).
func (s *Server) handleGetAuthorityLogo(w http.ResponseWriter, r *http.Request) {
	slug := chi.URLParam(r, "slug")
	row, rc, err := s.authorityFacts.OpenApprovedLogoForPublicBySlug(r.Context(), slug)
	if err != nil {
		handlePublicLogoOpenError(w, r, err)
		return
	}
	defer rc.Close()
	cacheControl := "public, max-age=60"
	if r.URL.Query().Get("v") == authorityfacts.LogoVersionTag(row.Sha256) {
		cacheControl = "public, max-age=31536000, immutable"
	}
	streamAuthorityLogo(w, r, row, rc, cacheControl)
}

// handleGetTownLogo serves GET /api/v1/towns/{geoid}/logo (public; approved only).
func (s *Server) handleGetTownLogo(w http.ResponseWriter, r *http.Request) {
	geoid := chi.URLParam(r, "geoid")
	row, rc, err := s.authorityFacts.OpenApprovedLogoForPublicByGeoid(r.Context(), geoid)
	if err != nil {
		handlePublicLogoOpenError(w, r, err)
		return
	}
	defer rc.Close()
	cacheControl := "public, max-age=60"
	if r.URL.Query().Get("v") == authorityfacts.LogoVersionTag(row.Sha256) {
		cacheControl = "public, max-age=31536000, immutable"
	}
	streamAuthorityLogo(w, r, row, rc, cacheControl)
}

// handleAdminAuthorityLogoFile serves GET /api/v1/admin/authorities/{slug}/logos/{id}/file (super-admin preview).
func (s *Server) handleAdminAuthorityLogoFile(w http.ResponseWriter, r *http.Request) {
	if _, ok := platformActor(r.Context()); !ok {
		writeAPIError(w, http.StatusUnauthorized, "Authentication required.")
		return
	}
	slug := chi.URLParam(r, "slug")
	logoID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	row, rc, err := s.authorityFacts.OpenLogoFileForConsole(r.Context(), slug, logoID)
	if errors.Is(err, authorityfacts.ErrTownNotFound) || errors.Is(err, authorityfacts.ErrLogoNotFound) {
		http.NotFound(w, r)
		return
	}
	if errors.Is(err, authorityfacts.ErrNoLogoStorage) {
		writeAPIError(w, http.StatusServiceUnavailable, "Logo storage is not configured.")
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "console: open authority logo", "req", middleware.GetReqID(r.Context()), "slug", slug, "id", logoID, "err", err)
		http.Error(w, "error", http.StatusInternalServerError)
		return
	}
	defer rc.Close()
	streamAuthorityLogo(w, r, row, rc, "private, no-store")
}

func handlePublicLogoOpenError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, authorityfacts.ErrTownNotFound) || errors.Is(err, authorityfacts.ErrLogoNotFound) {
		http.NotFound(w, r)
		return
	}
	if status, e, ok := authorityFactsRefusal(err); ok {
		writeJSON(w, status, e)
		return
	}
	if errors.Is(err, authorityfacts.ErrNoLogoStorage) {
		http.NotFound(w, r)
		return
	}
	slog.ErrorContext(r.Context(), "api: serve authority logo", "req", middleware.GetReqID(r.Context()), "err", err)
	http.Error(w, "error", http.StatusInternalServerError)
}

func streamAuthorityLogo(w http.ResponseWriter, r *http.Request, row gen.AuthorityLogo, rc io.Reader, cacheControl string) {
	etag := `"` + row.Sha256 + `"`
	h := w.Header()
	h.Set("Content-Type", row.ContentType)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", cacheControl)
	h.Set("ETag", etag)
	if row.ContentType == "image/svg+xml" {
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
		h.Set("Content-Disposition", "inline")
	}
	if ifNoneMatchMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Length", strconv.FormatInt(row.ByteSize, 10))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, rc)
}

func ifNoneMatchMatches(header, etag string) bool {
	if header == "" {
		return false
	}
	for _, part := range strings.Split(header, ",") {
		p := strings.TrimSpace(part)
		if p == "*" || p == etag || strings.TrimPrefix(p, "W/") == etag {
			return true
		}
	}
	return false
}
