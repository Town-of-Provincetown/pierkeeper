package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

func patonToAPI(p spatial.Paton) Paton {
	return Paton{
		Id:                     p.ID,
		AidName:                p.AidName,
		LlnrOrLocalId:          p.LLNROrLocalID,
		Waterway:               p.Waterway,
		PermittedPoint:         geomToMap(p.PermittedPointJSON),
		PermittedLng:           p.PermittedLng,
		PermittedLat:           p.PermittedLat,
		StructureType:          p.StructureType,
		ColorAndDaymark:        p.ColorAndDaymark,
		CharacteristicOrSignal: p.CharacteristicOrSignal,
		SeasonalDates:          p.SeasonalDates,
		OwnerContact:           p.OwnerContact,
		LatestStatus:           PatonStatus(p.LatestStatus),
		LatestCheckedAt:        p.LatestCheckedAt,
		LatestDistanceM:        p.LatestDistanceM,
		CheckCount:             p.CheckCount,
		CreatedAt:              p.CreatedAt,
		UpdatedAt:              p.UpdatedAt,
		RemovedAt:              p.RemovedAt,
	}
}

func patonPhotoToAPI(p spatial.PatonCheckPhoto) PatonCheckPhoto {
	out := PatonCheckPhoto{
		Id:              p.ID,
		PatonId:         p.PatonID,
		CheckId:         p.CheckID,
		StorageKey:      p.StorageKey,
		ThumbStorageKey: p.ThumbStorageKey,
		ContentType:     p.ContentType,
		SizeBytes:       p.SizeBytes,
		Width:           p.Width,
		Height:          p.Height,
		Caption:         p.Caption,
		CreatedAt:       p.CreatedAt,
		RemovedAt:       p.RemovedAt,
	}
	if p.UploadedByName != "" {
		out.UploadedByName = &p.UploadedByName
	}
	return out
}

func patonCheckToAPI(c spatial.PatonCheck) PatonCheck {
	photos := make([]PatonCheckPhoto, 0, len(c.Photos))
	for _, ph := range c.Photos {
		photos = append(photos, patonPhotoToAPI(ph))
	}
	out := PatonCheck{
		Id:            c.ID,
		PatonId:       c.PatonID,
		ObservedPoint: geomToMap(c.ObservedPointJSON),
		ObservedLng:   c.ObservedLng,
		ObservedLat:   c.ObservedLat,
		DistanceM:     c.DistanceM,
		CheckedAt:     c.CheckedAt,
		Status:        PatonCheckStatus(c.Status),
		Notes:         c.Notes,
		Photos:        photos,
		CreatedAt:     c.CreatedAt,
	}
	if c.CheckedByName != "" {
		out.CheckedByName = &c.CheckedByName
	}
	return out
}

func patonInputFromAPI(b *PatonInput) spatial.PatonInput {
	return spatial.PatonInput{
		AidName:                b.AidName,
		LLNROrLocalID:          strOrEmpty(b.LlnrOrLocalId),
		Waterway:               strOrEmpty(b.Waterway),
		PermittedPointJSON:     marshalGeom(b.PermittedPoint),
		StructureType:          strOrEmpty(b.StructureType),
		ColorAndDaymark:        strOrEmpty(b.ColorAndDaymark),
		CharacteristicOrSignal: strOrEmpty(b.CharacteristicOrSignal),
		SeasonalDates:          strOrEmpty(b.SeasonalDates),
		OwnerContact:           strOrEmpty(b.OwnerContact),
	}
}

func patonActor(ctx context.Context) *auth.Identity {
	id, _ := auth.IdentityFrom(ctx)
	return id
}

func patonFieldError(err error) (ErrorResponse, bool) {
	if fe, ok := errors.AsType[*spatial.FieldError](err); ok {
		return ErrorResponse{Message: fe.Message, Field: fieldPtr(fe.Field)}, true
	}
	return ErrorResponse{}, false
}

func (s *Server) ListPatons(ctx context.Context, req ListPatonsRequestObject) (ListPatonsResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	var (
		rows []spatial.Paton
		err  error
	)
	if req.Params.Archived != nil && *req.Params.Archived {
		rows, err = s.spatial.ListArchivedPatons(ctx, tid)
	} else {
		rows, err = s.spatial.ListPatons(ctx, tid)
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: list patons", "err", err)
		return nil, err
	}
	out := make([]Paton, 0, len(rows))
	for _, p := range rows {
		out = append(out, patonToAPI(p))
	}
	return ListPatons200JSONResponse(out), nil
}

func (s *Server) CreatePaton(ctx context.Context, req CreatePatonRequestObject) (CreatePatonResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok || req.Body == nil {
		return nil, errNoTenant
	}
	p, err := s.spatial.CreatePaton(ctx, tid, patonActor(ctx), patonInputFromAPI(req.Body))
	if r, ok := patonFieldError(err); ok {
		return CreatePaton400JSONResponse(r), nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: create paton", "err", err)
		return nil, err
	}
	return CreatePaton200JSONResponse(patonToAPI(p)), nil
}

func (s *Server) GetPaton(ctx context.Context, req GetPatonRequestObject) (GetPatonResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	if req.Id == uuid.Nil {
		return GetPaton400JSONResponse{Message: "Choose a valid PATON.", Field: fieldPtr("id")}, nil
	}
	detail, err := s.spatial.GetPatonDetail(ctx, tid, req.Id)
	if errors.Is(err, spatial.ErrPatonNotFound) {
		return GetPaton404JSONResponse{Message: "We did not find that PATON."}, nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: get paton", "err", err)
		return nil, err
	}
	checks := make([]PatonCheck, 0, len(detail.Checks))
	for _, c := range detail.Checks {
		checks = append(checks, patonCheckToAPI(c))
	}
	return GetPaton200JSONResponse{
		Paton:  patonToAPI(detail.Paton),
		Checks: checks,
	}, nil
}

func (s *Server) UpdatePaton(ctx context.Context, req UpdatePatonRequestObject) (UpdatePatonResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok || req.Body == nil {
		return nil, errNoTenant
	}
	p, err := s.spatial.UpdatePaton(ctx, tid, req.Id, patonActor(ctx), patonInputFromAPI(req.Body))
	if errors.Is(err, spatial.ErrPatonNotFound) {
		return UpdatePaton404JSONResponse{Message: "We did not find that PATON."}, nil
	}
	if r, ok := patonFieldError(err); ok {
		return UpdatePaton400JSONResponse(r), nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: update paton", "err", err)
		return nil, err
	}
	return UpdatePaton200JSONResponse(patonToAPI(p)), nil
}

func (s *Server) DeletePaton(ctx context.Context, req DeletePatonRequestObject) (DeletePatonResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	err := s.spatial.DeletePaton(ctx, tid, req.Id, patonActor(ctx))
	if errors.Is(err, spatial.ErrPatonNotFound) {
		return DeletePaton404JSONResponse{Message: "We did not find that PATON."}, nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: delete paton", "err", err)
		return nil, err
	}
	return DeletePaton204Response{}, nil
}

func (s *Server) RestorePaton(ctx context.Context, req RestorePatonRequestObject) (RestorePatonResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	p, err := s.spatial.RestorePaton(ctx, tid, req.Id, patonActor(ctx))
	if errors.Is(err, spatial.ErrPatonNotFound) {
		return RestorePaton404JSONResponse{Message: "We did not find that archived PATON."}, nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: restore paton", "err", err)
		return nil, err
	}
	return RestorePaton200JSONResponse(patonToAPI(p)), nil
}

func (s *Server) ListPatonPhotos(ctx context.Context, req ListPatonPhotosRequestObject) (ListPatonPhotosResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	archived := req.Params.Archived != nil && *req.Params.Archived
	rows, err := s.spatial.ListPatonPhotos(ctx, tid, req.Id, archived)
	if errors.Is(err, spatial.ErrPatonNotFound) {
		return ListPatonPhotos404JSONResponse{Message: "We did not find that PATON."}, nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: list paton photos", "err", err)
		return nil, err
	}
	out := make([]PatonCheckPhoto, 0, len(rows))
	for _, ph := range rows {
		out = append(out, patonPhotoToAPI(ph))
	}
	return ListPatonPhotos200JSONResponse(out), nil
}

func (s *Server) RecordPatonCheck(ctx context.Context, req RecordPatonCheckRequestObject) (RecordPatonCheckResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok || req.Body == nil {
		return nil, errNoTenant
	}
	in := spatial.PatonCheckInput{
		ObservedPointJSON: marshalGeom(req.Body.ObservedPoint),
		CheckedAt:         req.Body.CheckedAt,
		Status:            string(req.Body.Status),
		Notes:             strOrEmpty(req.Body.Notes),
	}
	chk, err := s.spatial.RecordPatonCheck(ctx, tid, req.Id, patonActor(ctx), in)
	if errors.Is(err, spatial.ErrPatonNotFound) {
		return RecordPatonCheck404JSONResponse{Message: "We did not find that PATON."}, nil
	}
	if r, ok := patonFieldError(err); ok {
		return RecordPatonCheck400JSONResponse(r), nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: record paton check", "err", err)
		return nil, err
	}
	return RecordPatonCheck200JSONResponse(patonCheckToAPI(chk)), nil
}

func (s *Server) DeletePatonCheckPhoto(ctx context.Context, req DeletePatonCheckPhotoRequestObject) (DeletePatonCheckPhotoResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	err := s.spatial.DeletePatonCheckPhoto(ctx, tid, req.Id, req.CheckId, req.PhotoId, patonActor(ctx))
	if errors.Is(err, spatial.ErrPatonPhotoNotFound) {
		return DeletePatonCheckPhoto404JSONResponse{Message: "We did not find that photo."}, nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: delete paton check photo", "err", err)
		return nil, err
	}
	return DeletePatonCheckPhoto204Response{}, nil
}

func (s *Server) RestorePatonCheckPhoto(ctx context.Context, req RestorePatonCheckPhotoRequestObject) (RestorePatonCheckPhotoResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	ph, err := s.spatial.RestorePatonCheckPhoto(ctx, tid, req.Id, req.CheckId, req.PhotoId, patonActor(ctx))
	if errors.Is(err, spatial.ErrPatonPhotoNotFound) {
		return RestorePatonCheckPhoto404JSONResponse{Message: "We did not find that archived photo."}, nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: restore paton check photo", "err", err)
		return nil, err
	}
	return RestorePatonCheckPhoto200JSONResponse(patonPhotoToAPI(ph)), nil
}

func (s *Server) GetPatonCg2554(ctx context.Context, req GetPatonCg2554RequestObject) (GetPatonCg2554ResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return nil, errNoTenant
	}
	rep, err := s.spatial.GetPatonCG2554(ctx, t.ID, req.Id, t.Name)
	if errors.Is(err, spatial.ErrPatonNotFound) {
		return GetPatonCg2554404JSONResponse{Message: "We did not find that PATON."}, nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: get paton cg-2554", "err", err)
		return nil, err
	}
	var latest *PatonCheck
	if rep.LatestCheck != nil {
		c := patonCheckToAPI(*rep.LatestCheck)
		latest = &c
	}
	return GetPatonCg2554200JSONResponse{
		MunicipalityName: rep.MunicipalityName,
		Paton:            patonToAPI(rep.Paton),
		PermittedDms:     rep.PermittedDMS,
		LatestCheck:      latest,
		GeneratedAt:      rep.GeneratedAt,
	}, nil
}

// handlePatonCheckPhotoUpload handles multipart upload for PATON field check verification photos.
func (s *Server) handlePatonCheckPhotoUpload(w http.ResponseWriter, r *http.Request) {
	tid, ok := adminTenant(r.Context())
	if !ok {
		writeAPIError(w, http.StatusNotFound, "Not found.")
		return
	}
	patonID, err := uuid.Parse(chi.URLParam(r, "id"))
	checkID, err2 := uuid.Parse(chi.URLParam(r, "checkId"))
	if err != nil || err2 != nil {
		writeAPIError(w, http.StatusNotFound, "Not found.")
		return
	}
	u, ok := readPhotoUpload(w, r)
	if !ok {
		return
	}
	ph, err := s.spatial.UploadPatonCheckPhoto(r.Context(), tid, patonID, checkID, patonActor(r.Context()), u.ContentType, u.Data, u.Caption)
	if err != nil {
		switch {
		case errors.Is(err, spatial.ErrPatonCheckNotFound):
			writeAPIError(w, http.StatusNotFound, "We did not find that field check.")
		case errors.Is(err, spatial.ErrPatonPhotoTooLarge):
			writeAPIErrorField(w, http.StatusRequestEntityTooLarge, "That photo is too large. The limit is 20 MB.", "file")
		case errors.Is(err, spatial.ErrPatonPhotoUnsupported):
			writeAPIErrorField(w, http.StatusUnsupportedMediaType, "Use a JPEG, PNG, or WebP photo.", "file")
		case errors.Is(err, spatial.ErrPatonNoStore):
			writeAPIError(w, http.StatusServiceUnavailable, "Photo storage is not configured.")
		default:
			if fe, ok := patonFieldError(err); ok {
				writeAPIErrorField(w, http.StatusBadRequest, fe.Message, strOrEmpty(fe.Field))
				return
			}
			slog.ErrorContext(r.Context(), "api: upload paton check photo", "req", middleware.GetReqID(r.Context()), "err", err)
			writeAPIError(w, http.StatusInternalServerError, "We couldn't save that photo.")
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(patonPhotoToAPI(ph))
}

// handlePatonCheckPhotoImage streams the stored photo or thumbnail (?size=thumb).
func (s *Server) handlePatonCheckPhotoImage(w http.ResponseWriter, r *http.Request) {
	tid, ok := adminTenant(r.Context())
	if !ok {
		writeAPIError(w, http.StatusNotFound, "Not found.")
		return
	}
	patonID, err := uuid.Parse(chi.URLParam(r, "id"))
	checkID, err2 := uuid.Parse(chi.URLParam(r, "checkId"))
	photoID, err3 := uuid.Parse(chi.URLParam(r, "photoId"))
	if err != nil || err2 != nil || err3 != nil {
		writeAPIError(w, http.StatusNotFound, "Not found.")
		return
	}
	thumb := imageSize(r) == "thumb"
	includeArchived := r.URL.Query().Get("archived") == "true"
	rc, ct, err := s.spatial.OpenPatonCheckPhoto(r.Context(), tid, patonID, checkID, photoID, thumb, includeArchived)
	if err != nil {
		if errors.Is(err, spatial.ErrPatonPhotoNotFound) {
			writeAPIError(w, http.StatusNotFound, "We did not find that photo.")
			return
		}
		if errors.Is(err, spatial.ErrPatonNoStore) {
			writeAPIError(w, http.StatusServiceUnavailable, "Photo storage is not configured.")
			return
		}
		slog.ErrorContext(r.Context(), "api: open paton check photo", "req", middleware.GetReqID(r.Context()), "err", err)
		writeAPIError(w, http.StatusInternalServerError, "The photo could not be read.")
		return
	}
	defer rc.Close()

	etag := `"` + photoID.String() + `-` + imageSize(r) + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", "inline")
	_, _ = io.Copy(w, rc)
}
