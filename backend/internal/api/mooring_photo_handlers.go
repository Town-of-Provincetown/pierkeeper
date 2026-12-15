package api

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

func mooringPhotoToAPI(p spatial.MooringPhoto) MooringPhoto {
	var uploadedBy *string
	if p.UploadedByName != "" {
		n := p.UploadedByName
		uploadedBy = &n
	}
	return MooringPhoto{
		Id:             p.ID,
		MooringId:      p.MooringID,
		InspectionId:   p.InspectionID,
		Kind:           MooringPhotoKind(p.Kind),
		Caption:        p.Caption,
		ContentType:    p.ContentType,
		SizeBytes:      p.SizeBytes,
		Width:          int(p.Width),
		Height:         int(p.Height),
		UploadedByName: uploadedBy,
		CreatedAt:      p.CreatedAt.UTC(),
		RemovedAt:      p.RemovedAt,
	}
}

func mooringPhotosToAPI(ps []spatial.MooringPhoto) []MooringPhoto {
	out := make([]MooringPhoto, 0, len(ps))
	for _, p := range ps {
		out = append(out, mooringPhotoToAPI(p))
	}
	return out
}

func (s *Server) ListAdminMooringPhotos(ctx context.Context, req ListAdminMooringPhotosRequestObject) (ListAdminMooringPhotosResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	if req.Id == uuid.Nil {
		return ListAdminMooringPhotos400JSONResponse{Message: "Choose a valid mooring.", Field: fieldPtr("id")}, nil
	}
	var (
		list []spatial.MooringPhoto
		err  error
	)
	if req.Params.Archived != nil && *req.Params.Archived {
		list, err = s.spatial.ListArchivedMooringPhotosForAdmin(ctx, tid, req.Id, mooringActor(ctx))
	} else {
		list, err = s.spatial.ListMooringPhotosForAdmin(ctx, tid, req.Id, mooringActor(ctx))
	}
	if errors.Is(err, spatial.ErrMooringNotFound) {
		return ListAdminMooringPhotos404JSONResponse{Message: "We did not find that mooring."}, nil
	}
	if errors.Is(err, spatial.ErrForbidden) {
		return ListAdminMooringPhotos403Response{}, nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: list admin mooring photos", "err", err)
		return nil, err
	}
	return ListAdminMooringPhotos200JSONResponse(mooringPhotosToAPI(list)), nil
}

func (s *Server) DeleteAdminMooringPhoto(ctx context.Context, req DeleteAdminMooringPhotoRequestObject) (DeleteAdminMooringPhotoResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	if req.Id == uuid.Nil {
		return DeleteAdminMooringPhoto400JSONResponse{Message: "Choose a valid mooring.", Field: fieldPtr("id")}, nil
	}
	if req.PhotoId == uuid.Nil {
		return DeleteAdminMooringPhoto400JSONResponse{Message: "Choose a valid mooring photo.", Field: fieldPtr("photoId")}, nil
	}
	_, _, err := s.spatial.DeleteMooringPhoto(ctx, tid, req.Id, req.PhotoId, mooringActor(ctx))
	if errors.Is(err, spatial.ErrMooringNotFound) || errors.Is(err, spatial.ErrMooringPhotoNotFound) {
		return DeleteAdminMooringPhoto404JSONResponse{Message: "We did not find that mooring photo."}, nil
	}
	if errors.Is(err, spatial.ErrForbidden) {
		return DeleteAdminMooringPhoto403Response{}, nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: delete admin mooring photo", "err", err)
		return nil, err
	}
	return DeleteAdminMooringPhoto204Response{}, nil
}

func (s *Server) RestoreAdminMooringPhoto(ctx context.Context, req RestoreAdminMooringPhotoRequestObject) (RestoreAdminMooringPhotoResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	if req.Id == uuid.Nil {
		return RestoreAdminMooringPhoto400JSONResponse{Message: "Choose a valid mooring.", Field: fieldPtr("id")}, nil
	}
	if req.PhotoId == uuid.Nil {
		return RestoreAdminMooringPhoto400JSONResponse{Message: "Choose a valid mooring photo.", Field: fieldPtr("photoId")}, nil
	}
	p, err := s.spatial.RestoreMooringPhoto(ctx, tid, req.Id, req.PhotoId, mooringActor(ctx))
	if errors.Is(err, spatial.ErrMooringNotFound) || errors.Is(err, spatial.ErrMooringPhotoNotFound) {
		return RestoreAdminMooringPhoto404JSONResponse{Message: "We did not find that archived mooring photo."}, nil
	}
	if errors.Is(err, spatial.ErrForbidden) {
		return RestoreAdminMooringPhoto403Response{}, nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: restore admin mooring photo", "err", err)
		return nil, err
	}
	return RestoreAdminMooringPhoto200JSONResponse(mooringPhotoToAPI(p)), nil
}

func (s *Server) ListHolderMooringPhotos(ctx context.Context, req ListHolderMooringPhotosRequestObject) (ListHolderMooringPhotosResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return ListHolderMooringPhotos404Response{}, nil
	}
	actor, ok := auth.IdentityFrom(ctx)
	if !ok {
		return ListHolderMooringPhotos401Response{}, nil
	}
	if req.Id == uuid.Nil {
		return ListHolderMooringPhotos400JSONResponse{Message: "Choose a valid mooring.", Field: fieldPtr("id")}, nil
	}
	list, err := s.spatial.ListMooringPhotosForHolder(ctx, t.ID, req.Id, actor)
	if errors.Is(err, spatial.ErrMooringNotFound) {
		return ListHolderMooringPhotos404Response{}, nil
	}
	if errors.Is(err, spatial.ErrForbidden) || errors.Is(err, spatial.ErrNotMooringHolder) {
		return ListHolderMooringPhotos403Response{}, nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: list holder mooring photos", "err", err)
		return nil, err
	}
	return ListHolderMooringPhotos200JSONResponse(mooringPhotosToAPI(list)), nil
}

func (s *Server) UpdateAdminMooringPhoto(ctx context.Context, req UpdateAdminMooringPhotoRequestObject) (UpdateAdminMooringPhotoResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	if req.Id == uuid.Nil {
		return UpdateAdminMooringPhoto400JSONResponse{Message: "Choose a valid mooring.", Field: fieldPtr("id")}, nil
	}
	if req.PhotoId == uuid.Nil {
		return UpdateAdminMooringPhoto400JSONResponse{Message: "Choose a valid mooring photo.", Field: fieldPtr("photoId")}, nil
	}
	if req.Body == nil || req.Body.Caption == nil {
		return UpdateAdminMooringPhoto400JSONResponse{Message: "Give a caption.", Field: fieldPtr("caption")}, nil
	}
	p, err := s.spatial.UpdateMooringPhotoCaption(ctx, tid, req.Id, req.PhotoId, mooringActor(ctx), *req.Body.Caption)
	if errors.Is(err, spatial.ErrMooringNotFound) || errors.Is(err, spatial.ErrMooringPhotoNotFound) {
		return UpdateAdminMooringPhoto404JSONResponse{Message: "We did not find that mooring photo."}, nil
	}
	if errors.Is(err, spatial.ErrForbidden) {
		return UpdateAdminMooringPhoto403Response{}, nil
	}
	if r, ok := structureFieldError(err); ok {
		return UpdateAdminMooringPhoto400JSONResponse(r), nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: update admin mooring photo", "err", err)
		return nil, err
	}
	return UpdateAdminMooringPhoto200JSONResponse(mooringPhotoToAPI(p)), nil
}

// UploadAdminMooringPhoto, GetAdminMooringPhotoImage, and GetHolderMooringPhotoImage satisfy
// StrictServerInterface, but are NOT mounted: the hand-mounted multipart and binary handlers
// below win in router.go.
func (s *Server) UploadAdminMooringPhoto(_ context.Context, _ UploadAdminMooringPhotoRequestObject) (UploadAdminMooringPhotoResponseObject, error) {
	return UploadAdminMooringPhoto403Response{}, nil
}

func (s *Server) GetAdminMooringPhotoImage(_ context.Context, _ GetAdminMooringPhotoImageRequestObject) (GetAdminMooringPhotoImageResponseObject, error) {
	return GetAdminMooringPhotoImage404JSONResponse{Message: "Not found."}, nil
}

func (s *Server) GetHolderMooringPhotoImage(_ context.Context, _ GetHolderMooringPhotoImageRequestObject) (GetHolderMooringPhotoImageResponseObject, error) {
	return GetHolderMooringPhotoImage404JSONResponse{Message: "Not found."}, nil
}

func readMooringPhotoUpload(w http.ResponseWriter, r *http.Request) (spatial.UploadMooringPhotoInput, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, spatial.MaxMooringPhotoBytes+(1<<20))
	mr, err := r.MultipartReader()
	if err != nil {
		writeAPIErrorField(w, http.StatusBadRequest, "Send the photo as a multipart form.", "file")
		return spatial.UploadMooringPhotoInput{}, false
	}
	var in spatial.UploadMooringPhotoInput
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			if tooLarge(err) {
				writeAPIErrorField(w, http.StatusRequestEntityTooLarge, "That photo is too large. The limit is 20 MB.", "file")
			} else {
				writeAPIErrorField(w, http.StatusBadRequest, "Send the photo as a multipart form.", "file")
			}
			return spatial.UploadMooringPhotoInput{}, false
		}
		switch part.FormName() {
		case "kind":
			b, _ := io.ReadAll(io.LimitReader(part, 64))
			in.Kind = strings.TrimSpace(string(b))
		case "caption":
			b, _ := io.ReadAll(io.LimitReader(part, 4<<10))
			in.Caption = string(b)
		case "inspectionId":
			b, _ := io.ReadAll(io.LimitReader(part, 128))
			raw := strings.TrimSpace(string(b))
			if raw != "" {
				id, perr := uuid.Parse(raw)
				if perr != nil || id == uuid.Nil {
					_ = part.Close()
					writeAPIErrorField(w, http.StatusBadRequest, "Choose a valid inspection for this mooring.", "inspectionId")
					return spatial.UploadMooringPhotoInput{}, false
				}
				in.InspectionID = &id
			}
		case "file":
			in.ContentType = part.Header.Get("Content-Type")
			b, e := io.ReadAll(io.LimitReader(part, spatial.MaxMooringPhotoBytes+1))
			if e != nil {
				_ = part.Close()
				if tooLarge(e) {
					writeAPIErrorField(w, http.StatusRequestEntityTooLarge, "That photo is too large. The limit is 20 MB.", "file")
				} else {
					writeAPIErrorField(w, http.StatusBadRequest, "The upload stopped before the file was complete.", "file")
				}
				return spatial.UploadMooringPhotoInput{}, false
			}
			if int64(len(b)) > spatial.MaxMooringPhotoBytes {
				_ = part.Close()
				writeAPIErrorField(w, http.StatusRequestEntityTooLarge, "That photo is too large. The limit is 20 MB.", "file")
				return spatial.UploadMooringPhotoInput{}, false
			}
			in.Data = b
		}
		_ = part.Close()
	}
	if len(in.Data) == 0 {
		writeAPIErrorField(w, http.StatusBadRequest, "Choose a photo to upload.", "file")
		return spatial.UploadMooringPhotoInput{}, false
	}
	return in, true
}

func mooringPhotoPathIDs(w http.ResponseWriter, r *http.Request) (uuid.UUID, uuid.UUID, bool) {
	mooringID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil || mooringID == uuid.Nil {
		writeAPIErrorField(w, http.StatusBadRequest, "Choose a valid mooring.", "id")
		return uuid.Nil, uuid.Nil, false
	}
	photoID, err := uuid.Parse(chi.URLParam(r, "photoId"))
	if err != nil || photoID == uuid.Nil {
		writeAPIErrorField(w, http.StatusBadRequest, "Choose a valid mooring photo.", "photoId")
		return uuid.Nil, uuid.Nil, false
	}
	return mooringID, photoID, true
}

func (s *Server) streamMooringPhoto(w http.ResponseWriter, r *http.Request, p spatial.MooringPhoto) {
	if !s.spatial.HasBlobStore() {
		writeAPIError(w, http.StatusServiceUnavailable, "Photo storage is not configured.")
		return
	}
	size := imageSize(r)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	streamImage(w, r, `"`+p.ID.String()+"-"+size+`"`, func() (io.ReadCloser, string, error) {
		return s.spatial.OpenMooringPhotoBlob(r.Context(), p, size)
	})
}

// handleAdminMooringPhotoUpload (RequireAdmin): POST /admin/moorings/{id}/photos.
func (s *Server) handleAdminMooringPhotoUpload(w http.ResponseWriter, r *http.Request) {
	tid, ok := adminTenant(r.Context())
	if !ok {
		writeAPIError(w, http.StatusNotFound, "Not found.")
		return
	}
	mooringID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil || mooringID == uuid.Nil {
		writeAPIErrorField(w, http.StatusBadRequest, "Choose a valid mooring.", "id")
		return
	}
	in, ok := readMooringPhotoUpload(w, r)
	if !ok {
		return
	}
	p, err := s.spatial.UploadMooringPhoto(r.Context(), tid, mooringID, mooringActor(r.Context()), in)
	if err != nil {
		switch {
		case errors.Is(err, spatial.ErrMooringNotFound):
			writeAPIError(w, http.StatusNotFound, "We did not find that mooring.")
		case errors.Is(err, spatial.ErrForbidden):
			writeAPIError(w, http.StatusForbidden, "Forbidden.")
		case errors.Is(err, spatial.ErrMooringPhotoTooLarge):
			writeAPIErrorField(w, http.StatusRequestEntityTooLarge, "That photo is too large. The limit is 20 MB.", "file")
		case errors.Is(err, spatial.ErrMooringPhotoUnsupported):
			writeAPIErrorField(w, http.StatusUnsupportedMediaType, "Use a JPEG, PNG, or WebP photo.", "file")
		case errors.Is(err, spatial.ErrMooringNoStore):
			writeAPIError(w, http.StatusServiceUnavailable, "Photo storage is not configured.")
		case errors.Is(err, spatial.ErrInspectionNotFound):
			writeAPIErrorField(w, http.StatusBadRequest, "Choose a valid inspection for this mooring.", "inspectionId")
		default:
			if fe, ok := structureFieldError(err); ok {
				writeJSON(w, http.StatusBadRequest, fe)
				return
			}
			slog.ErrorContext(r.Context(), "api: upload admin mooring photo", "req", middleware.GetReqID(r.Context()), "err", err)
			writeAPIError(w, http.StatusInternalServerError, "The upload failed. Try again.")
		}
		return
	}
	writeJSON(w, http.StatusCreated, mooringPhotoToAPI(p))
}

// handleAdminMooringPhotoImage (RequireAdmin): GET /admin/moorings/{id}/photos/{photoId}/image.
func (s *Server) handleAdminMooringPhotoImage(w http.ResponseWriter, r *http.Request) {
	tid, ok := adminTenant(r.Context())
	if !ok {
		writeAPIError(w, http.StatusNotFound, "Not found.")
		return
	}
	mooringID, photoID, ok := mooringPhotoPathIDs(w, r)
	if !ok {
		return
	}
	var (
		p   spatial.MooringPhoto
		err error
	)
	if r.URL.Query().Get("archived") == "true" {
		p, err = s.spatial.GetArchivedMooringPhoto(r.Context(), tid, mooringID, photoID, mooringActor(r.Context()))
	} else {
		p, err = s.spatial.GetMooringPhoto(r.Context(), tid, mooringID, photoID, mooringActor(r.Context()))
	}
	if err != nil {
		switch {
		case errors.Is(err, spatial.ErrMooringNotFound), errors.Is(err, spatial.ErrMooringPhotoNotFound):
			writeAPIError(w, http.StatusNotFound, "We did not find that mooring photo.")
		case errors.Is(err, spatial.ErrForbidden):
			writeAPIError(w, http.StatusForbidden, "Forbidden.")
		default:
			slog.ErrorContext(r.Context(), "api: get admin mooring photo image", "req", middleware.GetReqID(r.Context()), "err", err)
			writeAPIError(w, http.StatusInternalServerError, "The photo could not be read.")
		}
		return
	}
	s.streamMooringPhoto(w, r, p)
}

// handleHolderMooringPhotoImage (RequireAuth): GET /moorings/{id}/photos/{photoId}/image.
func (s *Server) handleHolderMooringPhotoImage(w http.ResponseWriter, r *http.Request) {
	t, ok := tenancy.FromContext(r.Context())
	if !ok {
		writeAPIError(w, http.StatusNotFound, "Not found.")
		return
	}
	actor, ok := auth.IdentityFrom(r.Context())
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "Sign in first.")
		return
	}
	mooringID, photoID, ok := mooringPhotoPathIDs(w, r)
	if !ok {
		return
	}
	p, err := s.spatial.GetMooringPhoto(r.Context(), t.ID, mooringID, photoID, actor)
	if err != nil {
		switch {
		case errors.Is(err, spatial.ErrMooringNotFound), errors.Is(err, spatial.ErrMooringPhotoNotFound):
			writeAPIError(w, http.StatusNotFound, "We did not find that mooring photo.")
		case errors.Is(err, spatial.ErrForbidden), errors.Is(err, spatial.ErrNotMooringHolder):
			writeAPIError(w, http.StatusForbidden, "You do not have permission to view this mooring photo.")
		default:
			slog.ErrorContext(r.Context(), "api: get holder mooring photo image", "req", middleware.GetReqID(r.Context()), "err", err)
			writeAPIError(w, http.StatusInternalServerError, "The photo could not be read.")
		}
		return
	}
	s.streamMooringPhoto(w, r, p)
}
