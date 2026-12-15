package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/images"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
)

// Vessel photos. The JSON routes are strict-gen (OpenAPI); the multipart upload and the
// image stream are hand-mounted (binary), like /documents. Owner routes are identity-scoped
// through vessels.Service.Get; harbormaster routes go through the usage-link in the service.

func photoToAPI(p vessels.Photo) VesselPhoto {
	return VesselPhoto{
		Id: p.ID, VesselId: p.VesselID, Source: VesselPhotoSource(p.Source), SharedWithOwner: p.SharedWithOwner,
		Caption: p.Caption, Width: p.Width, Height: p.Height, SizeBytes: p.SizeBytes, CreatedAt: p.CreatedAt,
		IsHero: p.IsHero, MunicipalityName: p.MunicipalityName, UploadedByName: p.UploadedByName,
		RemovedAt: p.RemovedAt,
	}
}

func photosToAPI(ps []vessels.Photo) []VesselPhoto {
	out := make([]VesselPhoto, 0, len(ps))
	for _, p := range ps {
		out = append(out, photoToAPI(p))
	}
	return out
}

// photoRefusal maps a photo-service error to a status + message (convention #9). ok=false
// means "not a refusal: a 500".
func photoRefusal(err error) (status int, msg, field string, ok bool) {
	switch {
	case errors.Is(err, vessels.ErrNotOwner):
		return 403, "This vessel is not yours.", "", true
	case errors.Is(err, vessels.ErrRemoved), errors.Is(err, vessels.ErrNotFound), errors.Is(err, vessels.ErrPhotoNotFound):
		return 404, "Not found.", "", true
	case errors.Is(err, vessels.ErrOwnerUnknown):
		return 400, err.Error(), "sharedWithOwner", true
	case errors.Is(err, vessels.ErrPhotoNotYours):
		return 403, "Only the person who added this photo can change it.", "", true
	case errors.Is(err, vessels.ErrPhotoTooLarge):
		return 413, "That photo is too large. The limit is 20 MB.", "file", true
	case errors.Is(err, vessels.ErrPhotoUnsupported):
		return 415, "Use a JPEG or PNG photo.", "file", true
	case errors.Is(err, images.ErrTooManyPixels):
		return 400, "That photo is too large. Use a smaller one.", "file", true
	case errors.Is(err, vessels.ErrTooManyBatchPhotos):
		return 400, "Send at most 10 photos at once.", "file", true
	case errors.Is(err, vessels.ErrTooManyPhotos):
		return 400, fmt.Sprintf("This vessel already has %d photos. Delete one first.", vessels.MaxPhotosPerSource), "file", true
	case errors.Is(err, vessels.ErrCaptionTooLong):
		return 400, "A caption can have at most 300 characters.", "caption", true
	case errors.Is(err, vessels.ErrHeroNotVisible):
		return 400, "Choose a photo you can see.", "photoId", true
	case errors.Is(err, vessels.ErrNoPhotoStore):
		return 503, "Photo storage is not configured.", "", true
	}
	return 0, "", "", false
}

func apiError(msg, field string) ErrorResponse {
	return ErrorResponse{Message: msg, Field: fieldPtr(field)}
}

// writePhotoRefusal answers a refusal; false when err is not a refusal.
func writePhotoRefusal(w http.ResponseWriter, err error) bool {
	st, msg, field, ok := photoRefusal(err)
	if !ok {
		return false
	}
	writeAPIErrorField(w, st, msg, field)
	return true
}

// readPhotoUpload reads a multipart `file` (+ `caption`, `shared`) into a PhotoUpload.
// `shared` defaults to true (the owner's photos are always shared).
func readPhotoUpload(w http.ResponseWriter, r *http.Request) (vessels.PhotoUpload, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, vessels.MaxPhotoBytes+(1<<20))
	mr, err := r.MultipartReader()
	if err != nil {
		writeAPIError(w, 400, "Send the photo as a multipart form.")
		return vessels.PhotoUpload{}, false
	}
	u := vessels.PhotoUpload{Shared: true}
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			if tooLarge(err) {
				writeAPIError(w, 413, "That photo is too large. The limit is 20 MB.")
			} else {
				writeAPIError(w, 400, "Send the photo as a multipart form.")
			}
			return vessels.PhotoUpload{}, false
		}
		switch part.FormName() {
		case "caption":
			b, _ := io.ReadAll(io.LimitReader(part, 4<<10))
			u.Caption = string(b)
		case "shared":
			b, _ := io.ReadAll(io.LimitReader(part, 16))
			u.Shared = strings.TrimSpace(string(b)) != "false"
		case "file":
			u.ContentType = part.Header.Get("Content-Type")
			b, e := io.ReadAll(io.LimitReader(part, vessels.MaxPhotoBytes+1))
			if e != nil {
				part.Close()
				if tooLarge(e) {
					writeAPIError(w, 413, "That photo is too large. The limit is 20 MB.")
				} else {
					writeAPIError(w, 400, "The upload stopped before the file was complete.")
				}
				return vessels.PhotoUpload{}, false
			}
			u.Data = b
		}
		part.Close()
	}
	if len(u.Data) == 0 {
		writeAPIError(w, 400, "Choose a photo to upload.")
		return vessels.PhotoUpload{}, false
	}
	return u, true
}

func photoPathIDs(w http.ResponseWriter, r *http.Request) (uuid.UUID, uuid.UUID, bool) {
	vid, err := uuid.Parse(chi.URLParam(r, "id"))
	pid, err2 := uuid.Parse(chi.URLParam(r, "photoId"))
	if err != nil || err2 != nil {
		writeAPIError(w, 404, "Not found.")
		return uuid.Nil, uuid.Nil, false
	}
	return vid, pid, true
}

// streamPhoto writes one photo (?size=thumb|full) with an ETag; a matching If-None-Match
// gets 304. The bytes never change under an id, so the browser keeps them, but it asks every
// time (no-cache), so a photo the harbormaster unshares stops showing at once.
func (s *Server) streamPhoto(w http.ResponseWriter, r *http.Request, p vessels.Photo) {
	size := imageSize(r)
	streamImage(w, r, `"`+p.ID.String()+"-"+size+`"`, func() (io.ReadCloser, string, error) {
		return s.vessels.OpenPhoto(r.Context(), p, size)
	})
}

// imageSize is the ?size= of an image route: thumb, else full.
func imageSize(r *http.Request) string {
	if r.URL.Query().Get("size") == "thumb" {
		return "thumb"
	}
	return "full"
}

// streamImage writes an image with an ETag; a matching If-None-Match gets 304 (the caller
// has already checked the viewer may see it). The bytes never change under an ETag, so the
// browser keeps them, but it asks every time (no-cache), so a photo that stops being visible
// stops showing at once.
func streamImage(w http.ResponseWriter, r *http.Request, etag string, open func() (io.ReadCloser, string, error)) {
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, no-cache")
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	rc, ct, err := open()
	if err != nil {
		slog.Error("image open", "req", middleware.GetReqID(r.Context()), "err", err)
		writeAPIError(w, 500, "The photo could not be read.")
		return
	}
	defer rc.Close()
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", "inline")
	_, _ = io.Copy(w, rc)
}

// ---- owner ----

func (s *Server) ListVesselPhotos(ctx context.Context, req ListVesselPhotosRequestObject) (ListVesselPhotosResponseObject, error) {
	if _, ok := tenancy.FromContext(ctx); !ok {
		return ListVesselPhotos404Response{}, nil
	}
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return ListVesselPhotos401Response{}, nil
	}
	pq := vessels.PhotoPageQuery{
		Limit:  req.Params.Limit,
		Offset: req.Params.Offset,
	}
	var (
		page vessels.PhotoPage
		err  error
	)
	if req.Params.Archived != nil && *req.Params.Archived {
		page, err = s.vessels.ListArchivedPhotosPage(ctx, id.IdentityID, req.Id, pq)
	} else {
		page, err = s.vessels.ListPhotosPage(ctx, id.IdentityID, req.Id, pq)
	}
	var pe *vessels.PhotoPageError
	switch {
	case errors.As(err, &pe):
		return ListVesselPhotos400JSONResponse(apiError(pe.Message, pe.Field)), nil
	case errors.Is(err, vessels.ErrNotOwner):
		return ListVesselPhotos403Response{}, nil
	case errors.Is(err, vessels.ErrRemoved):
		return ListVesselPhotos404Response{}, nil
	case err != nil:
		return nil, err
	}
	total := int(page.Total)
	hasMore := page.HasMore
	return ListVesselPhotos200JSONResponse{
		Body: photosToAPI(page.Photos),
		Headers: ListVesselPhotos200ResponseHeaders{
			XTotalCount: &total,
			XHasMore:    &hasMore,
		},
	}, nil
}

func (s *Server) UpdateVesselPhoto(ctx context.Context, req UpdateVesselPhotoRequestObject) (UpdateVesselPhotoResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return UpdateVesselPhoto401Response{}, nil
	}
	if req.Body == nil || req.Body.Caption == nil {
		return UpdateVesselPhoto400JSONResponse(apiError("Give a caption.", "caption")), nil
	}
	p, err := s.vessels.UpdateMyPhoto(ctx, id.IdentityID, req.Id, req.PhotoId, *req.Body.Caption)
	if err != nil {
		st, msg, field, isRefusal := photoRefusal(err)
		switch {
		case !isRefusal:
			return nil, err
		case st == 400:
			return UpdateVesselPhoto400JSONResponse(apiError(msg, field)), nil
		case st == 403:
			return UpdateVesselPhoto403JSONResponse(apiError(msg, field)), nil
		default:
			return UpdateVesselPhoto404Response{}, nil
		}
	}
	v, _ := s.vessels.Get(ctx, id.IdentityID, req.Id)
	vid := req.Id
	s.recordPersonal(ctx, "vessel.photo_updated", &vid, v.Name, "changed the caption of a photo of "+v.Name, map[string]any{"photoId": p.ID})
	return UpdateVesselPhoto200JSONResponse(photoToAPI(p)), nil
}

func (s *Server) DeleteVesselPhoto(ctx context.Context, req DeleteVesselPhotoRequestObject) (DeleteVesselPhotoResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return DeleteVesselPhoto401Response{}, nil
	}
	v, err := s.vessels.Get(ctx, id.IdentityID, req.Id)
	if err == nil {
		err = s.vessels.DeleteMyPhoto(ctx, id.IdentityID, req.Id, req.PhotoId)
	}
	if err != nil {
		st, msg, field, isRefusal := photoRefusal(err)
		switch {
		case !isRefusal:
			return nil, err
		case st == 403:
			return DeleteVesselPhoto403JSONResponse(apiError(msg, field)), nil
		default:
			return DeleteVesselPhoto404Response{}, nil
		}
	}
	vid := req.Id
	s.recordPersonal(ctx, "vessel.photo_removed", &vid, v.Name, "removed a photo of "+v.Name, map[string]any{"photoId": req.PhotoId})
	return DeleteVesselPhoto204Response{}, nil
}

func (s *Server) RestoreVesselPhoto(ctx context.Context, req RestoreVesselPhotoRequestObject) (RestoreVesselPhotoResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return RestoreVesselPhoto401Response{}, nil
	}
	v, err := s.vessels.Get(ctx, id.IdentityID, req.Id)
	var p vessels.Photo
	if err == nil {
		p, err = s.vessels.RestoreMyPhoto(ctx, id.IdentityID, req.Id, req.PhotoId)
	}
	if err != nil {
		st, msg, field, isRefusal := photoRefusal(err)
		switch {
		case !isRefusal:
			return nil, err
		case st == 400:
			return RestoreVesselPhoto400JSONResponse(apiError(msg, field)), nil
		case st == 403:
			return RestoreVesselPhoto403JSONResponse(apiError(msg, field)), nil
		default:
			return RestoreVesselPhoto404Response{}, nil
		}
	}
	vid := req.Id
	s.recordPersonal(ctx, "vessel.photo_restored", &vid, v.Name, "restored a photo of "+v.Name, map[string]any{"photoId": p.ID})
	return RestoreVesselPhoto200JSONResponse(photoToAPI(p)), nil
}

func (s *Server) SetVesselHero(ctx context.Context, req SetVesselHeroRequestObject) (SetVesselHeroResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return SetVesselHero401Response{}, nil
	}
	if req.Body == nil {
		return SetVesselHero400JSONResponse(apiError("Send the photo id as JSON.", "photoId")), nil
	}
	var photoID *uuid.UUID
	if req.Body.PhotoId != nil {
		p := uuid.UUID(*req.Body.PhotoId)
		photoID = &p
	}
	v, err := s.vessels.Get(ctx, id.IdentityID, req.Id)
	if err == nil {
		err = s.vessels.SetHero(ctx, id.IdentityID, req.Id, photoID)
	}
	if err != nil {
		st, msg, field, isRefusal := photoRefusal(err)
		switch {
		case !isRefusal:
			return nil, err
		case st == 400:
			return SetVesselHero400JSONResponse(apiError(msg, field)), nil
		case st == 403:
			return SetVesselHero403Response{}, nil
		default:
			return SetVesselHero404Response{}, nil
		}
	}
	vid := req.Id
	what := "set the profile photo of " + v.Name
	detail := map[string]any{}
	if photoID == nil {
		what = "cleared the profile photo of " + v.Name
	} else {
		detail["photoId"] = *photoID
	}
	s.recordPersonal(ctx, "vessel.hero_set", &vid, v.Name, what, detail)
	return SetVesselHero204Response{}, nil
}

// handleVesselPhotoUpload (RequireAuth): POST /vessels/{id}/photos, multipart file + caption.
func (s *Server) handleVesselPhotoUpload(w http.ResponseWriter, r *http.Request) {
	id, ok := auth.IdentityFrom(r.Context())
	if !ok {
		writeAPIError(w, 401, "Sign in first.")
		return
	}
	vid, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeAPIError(w, 404, "Not found.")
		return
	}
	u, ok := readPhotoUpload(w, r)
	if !ok {
		return
	}
	p, err := s.vessels.AddPhoto(r.Context(), id.IdentityID, vid, u)
	if err != nil {
		if !writePhotoRefusal(w, err) {
			slog.Error("vessel photo upload", "req", middleware.GetReqID(r.Context()), "err", err)
			writeAPIError(w, 500, "The upload failed. Try again.")
		}
		return
	}
	v, _ := s.vessels.Get(r.Context(), id.IdentityID, vid)
	s.recordPersonal(r.Context(), "vessel.photo_added", &vid, v.Name, "added a photo of "+v.Name, map[string]any{"photoId": p.ID})
	writeJSON(w, http.StatusCreated, photoToAPI(p))
}

// handleVesselPhotoImage (RequireAuth): the bytes of one photo, to its owner.
func (s *Server) handleVesselPhotoImage(w http.ResponseWriter, r *http.Request) {
	id, ok := auth.IdentityFrom(r.Context())
	if !ok {
		writeAPIError(w, 401, "Sign in first.")
		return
	}
	vid, pid, ok := photoPathIDs(w, r)
	if !ok {
		return
	}
	if _, err := s.vessels.Get(r.Context(), id.IdentityID, vid); err != nil {
		if !writePhotoRefusal(w, err) {
			writeAPIError(w, 500, "Error.")
		}
		return
	}
	var (
		p   vessels.Photo
		err error
	)
	if r.URL.Query().Get("archived") == "true" {
		p, err = s.vessels.GetArchivedPhoto(r.Context(), vessels.ViewerOwner(), vid, pid)
	} else {
		p, err = s.vessels.GetPhoto(r.Context(), vessels.ViewerOwner(), vid, pid)
	}
	if err != nil {
		if !writePhotoRefusal(w, err) {
			writeAPIError(w, 500, "Error.")
		}
		return
	}
	s.streamPhoto(w, r, p)
}

// ---- harbormaster (RequireAdmin; the usage-link is checked in the service) ----

// vesselActor is the admin who acts, for the audit log.
func vesselActor(id *auth.Identity) vessels.Actor {
	a := vessels.Actor{Email: id.RealEmail()}
	if rid := id.RealIdentityID(); rid != uuid.Nil {
		a.IdentityID = &rid
	}
	if uid := id.RealUserID(); uid != uuid.Nil {
		a.UserID = &uid
	}
	return a
}

func (s *Server) GetAdminVessel(ctx context.Context, req GetAdminVesselRequestObject) (GetAdminVesselResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return GetAdminVessel401Response{}, nil
	}
	if !id.IsAdminHere() {
		return GetAdminVessel403Response{}, nil
	}
	v, err := s.vessels.GetForTenant(ctx, id.TenantID, req.Id)
	if errors.Is(err, vessels.ErrNotFound) {
		return GetAdminVessel404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := adminVesselToAPI(v)
	if v.InsurancePolicyID != nil {
		pol, err := s.vessels.PolicyByID(ctx, *v.InsurancePolicyID)
		if err != nil {
			return nil, err
		}
		if pol != nil {
			api := policyToAPI(*pol)
			out.Insurance = &api
		}
	}
	return GetAdminVessel200JSONResponse(out), nil
}

func (s *Server) ListAdminVesselPhotos(ctx context.Context, req ListAdminVesselPhotosRequestObject) (ListAdminVesselPhotosResponseObject, error) {
	tid, _, st := adminChat(ctx)
	switch st {
	case 404:
		return ListAdminVesselPhotos404Response{}, nil
	case 401:
		return ListAdminVesselPhotos401Response{}, nil
	case 403:
		return ListAdminVesselPhotos403Response{}, nil
	}
	pq := vessels.PhotoPageQuery{
		Limit:  req.Params.Limit,
		Offset: req.Params.Offset,
	}
	var (
		page vessels.PhotoPage
		err  error
	)
	if req.Params.Archived != nil && *req.Params.Archived {
		page, err = s.vessels.ListArchivedPhotosPageForTenant(ctx, tid, req.Id, pq)
	} else {
		page, err = s.vessels.ListPhotosPageForTenant(ctx, tid, req.Id, pq)
	}
	var pe *vessels.PhotoPageError
	if errors.As(err, &pe) {
		return ListAdminVesselPhotos400JSONResponse(apiError(pe.Message, pe.Field)), nil
	}
	if errors.Is(err, vessels.ErrNotFound) {
		return ListAdminVesselPhotos404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	total := int(page.Total)
	hasMore := page.HasMore
	return ListAdminVesselPhotos200JSONResponse{
		Body: photosToAPI(page.Photos),
		Headers: ListAdminVesselPhotos200ResponseHeaders{
			XTotalCount: &total,
			XHasMore:    &hasMore,
		},
	}, nil
}

func (s *Server) UpdateAdminVesselPhoto(ctx context.Context, req UpdateAdminVesselPhotoRequestObject) (UpdateAdminVesselPhotoResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return UpdateAdminVesselPhoto401Response{}, nil
	}
	if !id.IsAdminHere() {
		return UpdateAdminVesselPhoto403JSONResponse(apiError("Only a harbormaster can change this photo.", "")), nil
	}
	if req.Body == nil || (req.Body.Caption == nil && req.Body.SharedWithOwner == nil) {
		return UpdateAdminVesselPhoto400JSONResponse(apiError("Give a caption or a sharing choice.", "")), nil
	}
	p, err := s.vessels.UpdatePhotoForTenant(ctx, id.TenantID, vesselActor(id), req.Id, req.PhotoId, req.Body.Caption, req.Body.SharedWithOwner)
	if err != nil {
		st, msg, field, isRefusal := photoRefusal(err)
		switch {
		case !isRefusal:
			return nil, err
		case st == 400:
			return UpdateAdminVesselPhoto400JSONResponse(apiError(msg, field)), nil
		case st == 403:
			return UpdateAdminVesselPhoto403JSONResponse(apiError(msg, field)), nil
		default:
			return UpdateAdminVesselPhoto404Response{}, nil
		}
	}
	return UpdateAdminVesselPhoto200JSONResponse(photoToAPI(p)), nil
}

func (s *Server) DeleteAdminVesselPhoto(ctx context.Context, req DeleteAdminVesselPhotoRequestObject) (DeleteAdminVesselPhotoResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return DeleteAdminVesselPhoto401Response{}, nil
	}
	if !id.IsAdminHere() {
		return DeleteAdminVesselPhoto403JSONResponse(apiError("Only a harbormaster can delete this photo.", "")), nil
	}
	err := s.vessels.DeletePhotoForTenant(ctx, id.TenantID, vesselActor(id), req.Id, req.PhotoId)
	if err != nil {
		st, msg, field, isRefusal := photoRefusal(err)
		switch {
		case !isRefusal:
			return nil, err
		case st == 403:
			return DeleteAdminVesselPhoto403JSONResponse(apiError(msg, field)), nil
		default:
			return DeleteAdminVesselPhoto404Response{}, nil
		}
	}
	return DeleteAdminVesselPhoto204Response{}, nil
}

func (s *Server) RestoreAdminVesselPhoto(ctx context.Context, req RestoreAdminVesselPhotoRequestObject) (RestoreAdminVesselPhotoResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return RestoreAdminVesselPhoto401Response{}, nil
	}
	if !id.IsAdminHere() {
		return RestoreAdminVesselPhoto403JSONResponse(apiError("Only a harbormaster can restore this photo.", "")), nil
	}
	p, err := s.vessels.RestorePhotoForTenant(ctx, id.TenantID, vesselActor(id), req.Id, req.PhotoId)
	if err != nil {
		st, msg, field, isRefusal := photoRefusal(err)
		switch {
		case !isRefusal:
			return nil, err
		case st == 400:
			return RestoreAdminVesselPhoto400JSONResponse(apiError(msg, field)), nil
		case st == 403:
			return RestoreAdminVesselPhoto403JSONResponse(apiError(msg, field)), nil
		default:
			return RestoreAdminVesselPhoto404Response{}, nil
		}
	}
	return RestoreAdminVesselPhoto200JSONResponse(photoToAPI(p)), nil
}

// handleAdminVesselPhotoUpload (RequireAdmin): POST /admin/vessels/{id}/photos, multipart
// file + caption + shared.
func (s *Server) handleAdminVesselPhotoUpload(w http.ResponseWriter, r *http.Request) {
	id, ok := auth.IdentityFrom(r.Context())
	if !ok || !id.IsAdminHere() {
		writeAPIError(w, 403, "Only a harbormaster can add this photo.")
		return
	}
	vid, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeAPIError(w, 404, "Not found.")
		return
	}
	u, ok := readPhotoUpload(w, r)
	if !ok {
		return
	}
	p, err := s.vessels.AddPhotoForTenant(r.Context(), id.TenantID, vesselActor(id), vid, u)
	if err != nil {
		if !writePhotoRefusal(w, err) {
			slog.Error("admin vessel photo upload", "req", middleware.GetReqID(r.Context()), "err", err)
			writeAPIError(w, 500, "The upload failed. Try again.")
		}
		return
	}
	writeJSON(w, http.StatusCreated, photoToAPI(p))
}

// handleAdminVesselPhotoImage (RequireAdmin): the bytes of one photo the municipality may see.
func (s *Server) handleAdminVesselPhotoImage(w http.ResponseWriter, r *http.Request) {
	id, ok := auth.IdentityFrom(r.Context())
	if !ok || !id.IsAdminHere() {
		writeAPIError(w, 403, "Forbidden.")
		return
	}
	vid, pid, ok := photoPathIDs(w, r)
	if !ok {
		return
	}
	var (
		p   vessels.Photo
		err error
	)
	if r.URL.Query().Get("archived") == "true" {
		p, err = s.vessels.GetArchivedPhotoForTenant(r.Context(), id.TenantID, vid, pid)
	} else {
		p, err = s.vessels.GetPhotoForTenant(r.Context(), id.TenantID, vid, pid)
	}
	if err != nil {
		if !writePhotoRefusal(w, err) {
			writeAPIError(w, 500, "Error.")
		}
		return
	}
	s.streamPhoto(w, r, p)
}

// readPhotoUploads reads a multipart batch: repeated `file` parts (at most
// vessels.MaxBatchPhotos), one `caption` for every photo, and `shared` (default true).
func readPhotoUploads(w http.ResponseWriter, r *http.Request) ([]vessels.PhotoUpload, bool, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, vessels.MaxBatchPhotos*vessels.MaxPhotoBytes+(1<<20))
	mr, err := r.MultipartReader()
	if err != nil {
		writeAPIError(w, 400, "Send the photos as a multipart form.")
		return nil, false, false
	}
	var ups []vessels.PhotoUpload
	caption, shared := "", true
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			if tooLarge(err) {
				writeAPIErrorField(w, 413, "These photos are too large together. Send fewer at once.", "file")
			} else {
				writeAPIError(w, 400, "Send the photos as a multipart form.")
			}
			return nil, false, false
		}
		switch part.FormName() {
		case "caption":
			b, _ := io.ReadAll(io.LimitReader(part, 4<<10))
			caption = string(b)
		case "shared":
			b, _ := io.ReadAll(io.LimitReader(part, 16))
			shared = strings.TrimSpace(string(b)) != "false"
		case "file":
			if len(ups) >= vessels.MaxBatchPhotos {
				part.Close()
				writeAPIErrorField(w, 400, "Send at most 10 photos at once.", "file")
				return nil, false, false
			}
			u := vessels.PhotoUpload{ContentType: part.Header.Get("Content-Type")}
			b, e := io.ReadAll(io.LimitReader(part, vessels.MaxPhotoBytes+1))
			if e != nil {
				part.Close()
				if tooLarge(e) {
					writeAPIErrorField(w, 413, "These photos are too large together. Send fewer at once.", "file")
				} else {
					writeAPIError(w, 400, "The upload stopped before the files were complete.")
				}
				return nil, false, false
			}
			u.Data = b
			ups = append(ups, u)
		}
		part.Close()
	}
	if len(ups) == 0 {
		writeAPIErrorField(w, 400, "Choose at least one photo to upload.", "file")
		return nil, false, false
	}
	for i := range ups {
		ups[i].Caption = caption
		ups[i].Shared = shared
	}
	return ups, shared, true
}

// handleAdminVesselPhotoBatch (RequireAdmin): POST /admin/vessels/{id}/photos/batch. A
// hand-mounted multipart route (like the single upload): repeated `file` parts (1 to 10),
// `caption` (applies to every photo) and `shared` (default true). Every photo is added in ONE
// tenant tx; shared photos make ONE system entry in the owner's thread ("The harbormaster
// shared N photos.") and ONE owner email with them inline. Answers 201 {photos: [VesselPhoto]}
// in the order of the files; any refusal adds none (ErrorResponse: 400/413/415 field `file`,
// 404 not used here, 403 not an admin).
func (s *Server) handleAdminVesselPhotoBatch(w http.ResponseWriter, r *http.Request) {
	id, ok := auth.IdentityFrom(r.Context())
	if !ok || !id.IsAdminHere() {
		writeAPIError(w, 403, "Only a harbormaster can add these photos.")
		return
	}
	vid, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeAPIError(w, 404, "Not found.")
		return
	}
	ups, shared, ok := readPhotoUploads(w, r)
	if !ok {
		return
	}
	ps, err := s.vessels.AddPhotosForTenant(r.Context(), id.TenantID, vesselActor(id), vid, ups, shared)
	if err != nil {
		if !writePhotoRefusal(w, err) {
			slog.Error("admin vessel photo batch upload", "req", middleware.GetReqID(r.Context()), "err", err)
			writeAPIError(w, 500, "The upload failed. Try again.")
		}
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"photos": photosToAPI(ps)})
}
