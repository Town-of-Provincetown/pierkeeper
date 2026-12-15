package api

import (
	"context"
	"errors"
	"fmt"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	"log/slog"
	"net/http"
)

func photoDraftAuth(ctx context.Context, staff bool) (uuid.UUID, *auth.Identity, int) {
	if staff {
		return adminChat(ctx)
	}
	tenant, ok := tenancy.FromContext(ctx)
	if !ok {
		return uuid.Nil, nil, 404
	}
	identity, ok := auth.IdentityFrom(ctx)
	if !ok {
		return uuid.Nil, nil, 401
	}
	return tenant.ID, identity, 0
}
func photoDraftToAPI(d vessels.PhotoDraft) VesselPhotoDraft {
	status := VesselPhotoDraftStatus("processing")
	if d.Ready {
		status = VesselPhotoDraftStatus("ready")
	}
	return VesselPhotoDraft{Id: d.ID, Status: status, ExpiresAt: d.ExpiresAt}
}
func photoDraftRefusal(err error) (int, string) {
	switch {
	case errors.Is(err, vessels.ErrPhotoDraftNotFound):
		return 404, "The attachment is no longer available."
	case errors.Is(err, vessels.ErrPhotoDraftExpired):
		return 410, "This upload expired or was cancelled. Retry the photo."
	case errors.Is(err, vessels.ErrPhotoDraftConflict):
		return 409, "This upload was already used or belongs to another file. Add the photo again."
	case errors.Is(err, vessels.ErrPhotoDraftQuota):
		return 429, "Too many unfinished photo uploads. Try again later."
	}
	if st, msg, _, ok := photoRefusal(err); ok {
		return st, msg
	}
	if st, msg, _, ok := chatRefusal(err); ok {
		return st, msg
	}
	return 0, ""
}
func (s *Server) handleVesselPhotoDraftUpload(w http.ResponseWriter, r *http.Request) {
	s.handlePhotoDraftUpload(w, r, false)
}
func (s *Server) handleAdminVesselPhotoDraftUpload(w http.ResponseWriter, r *http.Request) {
	s.handlePhotoDraftUpload(w, r, true)
}
func (s *Server) handlePhotoDraftUpload(w http.ResponseWriter, r *http.Request, staff bool) {
	tid, identity, status := photoDraftAuth(r.Context(), staff)
	if status != 0 {
		writeAPIError(w, status, "Sign in with access to this municipality.")
		return
	}
	vesselID, err := uuid.Parse(chi.URLParam(r, "id"))
	draftID, e := uuid.Parse(chi.URLParam(r, "draftId"))
	if err != nil || e != nil {
		writeAPIError(w, 404, "Not found.")
		return
	}
	upload, ok := readPhotoUpload(w, r)
	if !ok {
		return
	}
	var (
		draft vessels.PhotoDraft
	)
	if staff && r.URL.Query().Get("purpose") == "gallery" {
		draft, err = s.vessels.StageGalleryPhotoDraft(r.Context(), tid, identity.RealIdentityID(), vesselID, draftID, vesselActor(identity), upload)
	} else {
		draft, err = s.vessels.StagePhotoDraftWithUploader(r.Context(), tid, identity.IdentityID, identity.RealIdentityID(), vesselID, draftID, staff, vesselActor(identity), upload)
	}
	if err != nil {
		if st, msg := photoDraftRefusal(err); st != 0 {
			writeJSON(w, st, apiError(msg, "file"))
			return
		}
		slog.Error("photo draft upload", "req", middleware.GetReqID(r.Context()), "err", err)
		writeAPIError(w, 500, "The photo could not be uploaded. Try again.")
		return
	}
	writeJSON(w, http.StatusCreated, photoDraftToAPI(draft))
}

func (s *Server) getPhotoDraft(ctx context.Context, vesselID, draftID uuid.UUID, staff, allowRemoved bool) (VesselPhotoDraft, int, error) {
	tid, identity, status := photoDraftAuth(ctx, staff)
	if status != 0 {
		return VesselPhotoDraft{}, status, nil
	}
	var (
		draft vessels.PhotoDraft
		err   error
	)
	if staff && allowRemoved {
		draft, err = s.vessels.GetGalleryPhotoDraft(ctx, tid, identity.RealIdentityID(), vesselID, draftID)
	} else {
		draft, err = s.vessels.GetPhotoDraftWithUploader(ctx, tid, identity.IdentityID, identity.RealIdentityID(), vesselID, draftID, staff)
	}
	if err != nil {
		st, _ := photoDraftRefusal(err)
		if st == 0 {
			return VesselPhotoDraft{}, 0, err
		}
		if st == 409 {
			st = 410
		}
		return VesselPhotoDraft{}, st, nil
	}
	return photoDraftToAPI(draft), 0, nil
}
func (s *Server) GetVesselPhotoDraft(ctx context.Context, req GetVesselPhotoDraftRequestObject) (GetVesselPhotoDraftResponseObject, error) {
	out, status, err := s.getPhotoDraft(ctx, req.Id, req.DraftId, false, false)
	if err != nil {
		return nil, err
	}
	switch status {
	case 0:
		return GetVesselPhotoDraft200JSONResponse(out), nil
	case 401:
		return GetVesselPhotoDraft401Response{}, nil
	case 403:
		return GetVesselPhotoDraft403Response{}, nil
	case 410:
		return GetVesselPhotoDraft410Response{}, nil
	default:
		return GetVesselPhotoDraft404Response{}, nil
	}
}
func (s *Server) GetAdminVesselPhotoDraft(ctx context.Context, req GetAdminVesselPhotoDraftRequestObject) (GetAdminVesselPhotoDraftResponseObject, error) {
	allowRemoved := req.Params.Purpose != nil && *req.Params.Purpose == GetAdminVesselPhotoDraftParamsPurposeGallery
	out, status, err := s.getPhotoDraft(ctx, req.Id, req.DraftId, true, allowRemoved)
	if err != nil {
		return nil, err
	}
	switch status {
	case 0:
		return GetAdminVesselPhotoDraft200JSONResponse(out), nil
	case 401:
		return GetAdminVesselPhotoDraft401Response{}, nil
	case 403:
		return GetAdminVesselPhotoDraft403Response{}, nil
	case 410:
		return GetAdminVesselPhotoDraft410Response{}, nil
	default:
		return GetAdminVesselPhotoDraft404Response{}, nil
	}
}
func (s *Server) discardPhotoDraft(ctx context.Context, vesselID, draftID uuid.UUID, staff, allowRemoved bool) (int, error) {
	tid, identity, status := photoDraftAuth(ctx, staff)
	if status != 0 {
		return status, nil
	}
	var err error
	if staff && allowRemoved {
		err = s.vessels.DiscardGalleryPhotoDraft(ctx, tid, identity.RealIdentityID(), vesselID, draftID)
	} else {
		err = s.vessels.DiscardPhotoDraftWithUploader(ctx, tid, identity.IdentityID, identity.RealIdentityID(), vesselID, draftID, staff)
	}
	if err != nil {
		return 0, err
	}
	return 0, nil
}
func (s *Server) DiscardVesselPhotoDraft(ctx context.Context, req DiscardVesselPhotoDraftRequestObject) (DiscardVesselPhotoDraftResponseObject, error) {
	status, err := s.discardPhotoDraft(ctx, req.Id, req.DraftId, false, false)
	if err != nil {
		return nil, err
	}
	switch status {
	case 0:
		return DiscardVesselPhotoDraft204Response{}, nil
	case 401:
		return DiscardVesselPhotoDraft401Response{}, nil
	case 403:
		return DiscardVesselPhotoDraft403Response{}, nil
	default:
		return DiscardVesselPhotoDraft404Response{}, nil
	}
}
func (s *Server) DiscardAdminVesselPhotoDraft(ctx context.Context, req DiscardAdminVesselPhotoDraftRequestObject) (DiscardAdminVesselPhotoDraftResponseObject, error) {
	allowRemoved := req.Params.Purpose != nil && *req.Params.Purpose == DiscardAdminVesselPhotoDraftParamsPurposeGallery
	status, err := s.discardPhotoDraft(ctx, req.Id, req.DraftId, true, allowRemoved)
	if err != nil {
		return nil, err
	}
	switch status {
	case 0:
		return DiscardAdminVesselPhotoDraft204Response{}, nil
	case 401:
		return DiscardAdminVesselPhotoDraft401Response{}, nil
	case 403:
		return DiscardAdminVesselPhotoDraft403Response{}, nil
	default:
		return DiscardAdminVesselPhotoDraft404Response{}, nil
	}
}

func commitPhotoDraftRefusal(err error) (status int, msg, field string, ok bool) {
	switch {
	case errors.Is(err, vessels.ErrNoBatchPhotos):
		return 400, "Choose at least one photo to upload.", "photoDraftIds", true
	case errors.Is(err, vessels.ErrTooManyDraftBatch):
		return 400, fmt.Sprintf("Send at most %d photos at once.", vessels.MaxDraftBatch), "photoDraftIds", true
	case errors.Is(err, vessels.ErrPhotoDraftNotFound), errors.Is(err, vessels.ErrPhotoDraftExpired), errors.Is(err, vessels.ErrPhotoDraftConflict):
		return 400, "An attachment is no longer available. Remove it and add the photo again.", "photoDraftIds", true
	case errors.Is(err, vessels.ErrTooManyPhotos):
		return 400, fmt.Sprintf("This vessel already has %d photos. Delete one first.", vessels.MaxPhotosPerSource), "photoDraftIds", true
	case errors.Is(err, vessels.ErrCaptionTooLong), errors.Is(err, vessels.ErrOwnerUnknown), errors.Is(err, vessels.ErrNotFound):
		return photoRefusal(err)
	}
	return 0, "", "", false
}

func (s *Server) CommitAdminVesselPhotoDrafts(ctx context.Context, req CommitAdminVesselPhotoDraftsRequestObject) (CommitAdminVesselPhotoDraftsResponseObject, error) {
	tid, id, st := adminChat(ctx)
	switch st {
	case 404:
		return CommitAdminVesselPhotoDrafts404Response{}, nil
	case 401:
		return CommitAdminVesselPhotoDrafts401Response{}, nil
	case 403:
		return CommitAdminVesselPhotoDrafts403Response{}, nil
	}
	if req.Body == nil {
		return CommitAdminVesselPhotoDrafts400JSONResponse(apiError("Send the photo drafts as JSON.", "photoDraftIds")), nil
	}
	shared := req.Body.SharedWithOwner == nil || *req.Body.SharedWithOwner
	ps, err := s.vessels.CommitPhotoDraftsForTenant(ctx, tid, id.RealIdentityID(), vesselActor(id), req.Id, vessels.GalleryDraftCommit{
		DraftIDs: req.Body.PhotoDraftIds,
		Caption:  strOrEmpty(req.Body.Caption),
		Shared:   shared,
	})
	if err != nil {
		st, msg, field, ok := commitPhotoDraftRefusal(err)
		switch {
		case !ok:
			return nil, err
		case st == 400:
			return CommitAdminVesselPhotoDrafts400JSONResponse(apiError(msg, field)), nil
		case st == 409:
			return CommitAdminVesselPhotoDrafts409JSONResponse(apiError(msg, field)), nil
		default:
			return CommitAdminVesselPhotoDrafts404Response{}, nil
		}
	}
	return CommitAdminVesselPhotoDrafts201JSONResponse(AdminVesselPhotoBatch{Photos: photosToAPI(ps)}), nil
}
