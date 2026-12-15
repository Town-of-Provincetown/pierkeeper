package api

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/images"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/people"
)

// The person's profile photo: multipart + binary, hand-mounted like /documents and the
// vessel photos. The person manages their own (POST/DELETE /me/photo, GET /me/photo/image);
// a harbormaster sees a member's (GET /admin/users/{id}/photo/image).

func tsPtr(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time
	return &v
}

func (s *Server) handleMyPhotoUpload(w http.ResponseWriter, r *http.Request) {
	id, ok := auth.IdentityFrom(r.Context())
	if !ok {
		writeAPIError(w, 401, "Sign in first.")
		return
	}
	if s.people == nil {
		writeAPIError(w, 503, "Photo storage is not configured.")
		return
	}
	u, ok := readPhotoUpload(w, r)
	if !ok {
		return
	}
	at, err := s.people.Set(r.Context(), id.IdentityID, u.ContentType, u.Data)
	switch {
	case errors.Is(err, people.ErrTooLarge):
		writeAPIErrorField(w, 413, "That photo is too large. The limit is 20 MB.", "file")
		return
	case errors.Is(err, people.ErrUnsupported):
		writeAPIErrorField(w, 415, "Use a JPEG or PNG photo.", "file")
		return
	case errors.Is(err, images.ErrTooManyPixels):
		writeAPIErrorField(w, 400, "That photo is too large. Use a smaller one.", "file")
		return
	case err != nil:
		slog.Error("profile photo upload", "req", middleware.GetReqID(r.Context()), "err", err)
		writeAPIError(w, 500, "The upload failed. Try again.")
		return
	}
	s.recordPersonal(r.Context(), "person.photo_updated", nil, "", "updated their profile photo", nil)
	writeJSON(w, http.StatusOK, map[string]any{"photoUpdatedAt": at})
}

func (s *Server) handleMyPhotoDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := auth.IdentityFrom(r.Context())
	if !ok {
		writeAPIError(w, 401, "Sign in first.")
		return
	}
	if s.people == nil {
		writeAPIError(w, 503, "Photo storage is not configured.")
		return
	}
	err := s.people.Clear(r.Context(), id.IdentityID)
	if errors.Is(err, people.ErrNoPhoto) {
		writeAPIError(w, 404, "You have no profile photo.")
		return
	}
	if err != nil {
		slog.Error("profile photo delete", "req", middleware.GetReqID(r.Context()), "err", err)
		writeAPIError(w, 500, "Error.")
		return
	}
	s.recordPersonal(r.Context(), "person.photo_updated", nil, "", "removed their profile photo", nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleMyPhotoImage(w http.ResponseWriter, r *http.Request) {
	id, ok := auth.IdentityFrom(r.Context())
	if !ok {
		writeAPIError(w, 401, "Sign in first.")
		return
	}
	s.streamPersonPhoto(w, r, id.IdentityID)
}

// handleAdminUserPhotoImage (RequireAdmin): a member's profile photo. The member must be at
// this municipality (resolveMemberIdentity, RLS), else 404.
func (s *Server) handleAdminUserPhotoImage(w http.ResponseWriter, r *http.Request) {
	id, ok := auth.IdentityFrom(r.Context())
	if !ok || !id.IsAdminHere() {
		writeAPIError(w, 403, "Forbidden.")
		return
	}
	memberID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeAPIError(w, 404, "Not found.")
		return
	}
	identityID, ok := s.resolveMemberIdentity(r.Context(), id.TenantID, memberID)
	if !ok {
		writeAPIError(w, 404, "Not found.")
		return
	}
	s.streamPersonPhoto(w, r, identityID)
}

func (s *Server) streamPersonPhoto(w http.ResponseWriter, r *http.Request, identityID uuid.UUID) {
	if s.people == nil {
		writeAPIError(w, 503, "Photo storage is not configured.")
		return
	}
	at, err := s.people.Stamp(r.Context(), identityID)
	if errors.Is(err, people.ErrNoPhoto) {
		writeAPIError(w, 404, "No profile photo.")
		return
	}
	if err != nil {
		writeAPIError(w, 500, "Error.")
		return
	}
	size := imageSize(r)
	streamImage(w, r, people.ETag(identityID, at, size), func() (io.ReadCloser, string, error) {
		return s.people.Open(r.Context(), identityID, size)
	})
}
