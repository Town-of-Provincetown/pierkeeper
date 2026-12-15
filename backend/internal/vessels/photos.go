package vessels

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/images"
)

// Photos of a vessel. An owner photo is global; a harbormaster photo belongs to one
// municipality and is shared with the owner or not. ONE visibility rule: photoVisibleTo.
// The owner reaches a vessel through Get (identity-scoped, not removed); a harbormaster
// through the usage-link (tenantVessel). Bytes live in the object store, rows in the DB.

const (
	SourceOwner           = "owner"
	SourceHarbormaster    = "harbormaster"
	MaxPhotoBytes         = 20 << 20
	MaxPhotosPerSource    = 1000
	MaxCaptionLen         = 300
	DefaultPhotoPageLimit = 50
	MaxPhotoPageLimit     = 200
)

var allowedPhotoTypes = map[string]bool{"image/jpeg": true, "image/png": true, "image/webp": true}

var (
	ErrPhotoTooLarge    = errors.New("photo too large")
	ErrPhotoUnsupported = errors.New("unsupported photo type")
	ErrPhotoNotFound    = errors.New("photo not found")
	ErrPhotoNotYours    = errors.New("not your photo")
	ErrTooManyPhotos    = errors.New("too many photos")
	ErrCaptionTooLong   = errors.New("caption too long")
	ErrHeroNotVisible   = errors.New("that photo is not one the owner can see")
	ErrOwnerUnknown     = errors.New("The vessel owner is unknown. Photos must stay private.")
	ErrNoPhotoStore     = errors.New("photo storage is not configured")
)

// Photo is the read DTO.
type Photo struct {
	ID               uuid.UUID
	VesselID         uuid.UUID
	Source           string
	TenantID         *uuid.UUID
	SharedWithOwner  bool
	ContentType      string
	SizeBytes        int64
	Width, Height    int
	Caption          string
	CreatedAt        time.Time
	MunicipalityName *string // set on a harbormaster photo
	UploadedByName   *string // harbormaster reads only
	IsHero           bool
	RemovedAt        *time.Time
	storageKey       string
	thumbKey         string
}

// Viewer is who is looking: the owner, or a municipality's staff.
type Viewer struct {
	owner    bool
	tenantID uuid.UUID
}

func ViewerOwner() Viewer             { return Viewer{owner: true} }
func ViewerTenant(t uuid.UUID) Viewer { return Viewer{tenantID: t} }

// photoVisibleTo is THE rule, the same as the two List queries. Pure.
func photoVisibleTo(v Viewer, p Photo) bool {
	if p.Source == SourceOwner {
		return true
	}
	if v.owner {
		return p.SharedWithOwner
	}
	return p.TenantID != nil && *p.TenantID == v.tenantID
}

// Actor is the staff member acting (for the audit row); the feed actor comes from the ctx.
type Actor struct {
	UserID     *uuid.UUID
	IdentityID *uuid.UUID
	Email      string
}

// PhotoUpload is one file to add.
type PhotoUpload struct {
	ContentType string
	Data        []byte
	Caption     string
	Shared      bool // harbormaster only
}

func photoAddedSentence(vessel, source string, shared bool) string {
	s := "added a photo of " + vessel
	if source == SourceHarbormaster && !shared {
		s += " (not shared with the owner)"
	}
	return s
}

func photoSharedSentence(vessel string, shared bool) string {
	if shared {
		return "shared a photo of " + vessel + " with the owner"
	}
	return "stopped sharing a photo of " + vessel + " with the owner"
}

// cleanContentType drops a parameter ("; charset=…") and normalizes the case.
func cleanContentType(ct string) string {
	ct = strings.ToLower(strings.TrimSpace(ct))
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}
	return ct
}

func checkUpload(u PhotoUpload) error {
	if int64(len(u.Data)) > MaxPhotoBytes {
		return ErrPhotoTooLarge
	}
	if !allowedPhotoTypes[cleanContentType(u.ContentType)] {
		return ErrPhotoUnsupported
	}
	if len([]rune(u.Caption)) > MaxCaptionLen {
		return ErrCaptionTooLong
	}
	return nil
}

func photoKeys(vesselID, photoID uuid.UUID) (string, string) {
	base := "vessel-photos/" + vesselID.String() + "/" + photoID.String()
	return base, base + ".thumb.jpg"
}

// emailKey is the storage key of a photo's email rendition (a JPEG of at most
// InlinePhotoSide px, made at upload): "vessel-photos/<vesselId>/<photoId>.email.jpg". Pure.
func emailKey(storageKey string) string { return storageKey + ".email.jpg" }

//go:fix inline
func strPtr(s string) *string { return new(s) }

func strOr(p *string, fallback string) string {
	if p != nil && *p != "" {
		return *p
	}
	return fallback
}

// storeAndInsert puts the original, the thumbnail and the email rendition, then inserts the
// row with q. A failed insert deletes the objects (best-effort). p carries the source, the
// uploader and sharing. The email rendition is best-effort: an email without it resizes the
// original (see emailImage).
func (s *Service) storeAndInsert(ctx context.Context, q *gen.Queries, vesselID uuid.UUID, u PhotoUpload, p gen.InsertVesselPhotoParams) (uuid.UUID, error) {
	if s.blob == nil {
		return uuid.Nil, ErrNoPhotoStore
	}
	if err := checkUpload(u); err != nil {
		return uuid.Nil, err
	}
	ct := cleanContentType(u.ContentType)
	th, err := images.Thumbnail(u.Data, ct)
	if err != nil {
		if errors.Is(err, images.ErrTooManyPixels) {
			return uuid.Nil, err
		}
		return uuid.Nil, ErrPhotoUnsupported
	}
	id := uuid.New()
	key, tkey := photoKeys(vesselID, id)
	if err := s.blob.Put(ctx, key, bytes.NewReader(u.Data), int64(len(u.Data))); err != nil {
		return uuid.Nil, err
	}
	if err := s.blob.Put(ctx, tkey, bytes.NewReader(th.JPEG), int64(len(th.JPEG))); err != nil {
		_ = s.blob.Delete(ctx, key)
		return uuid.Nil, err
	}
	ekey := emailKey(key)
	if em, err := images.Resize(u.Data, ct, InlinePhotoSide, InlinePhotoQuality); err != nil {
		slog.Warn("vessel photo: email rendition", "photo", id, "err", err)
	} else if err := s.blob.Put(ctx, ekey, bytes.NewReader(em.JPEG), int64(len(em.JPEG))); err != nil {
		slog.Warn("vessel photo: email rendition", "photo", id, "err", err)
	}
	p.ID = id
	p.VesselID = vesselID
	p.StorageKey, p.ThumbStorageKey = key, tkey
	p.ContentType, p.SizeBytes = ct, int64(len(u.Data))
	p.Width, p.Height = int32(th.Width), int32(th.Height)
	p.Caption = strings.TrimSpace(u.Caption)
	if _, err := q.InsertVesselPhoto(ctx, p); err != nil {
		s.deleteObjects(ctx, key, tkey)
		return uuid.Nil, err
	}
	return id, nil
}

func photoFromGetRow(r gen.GetVesselPhotoRow) Photo {
	return Photo{
		ID: r.ID, VesselID: r.VesselID, Source: r.Source, TenantID: fromPgUUID(r.TenantID),
		SharedWithOwner: r.SharedWithOwner, ContentType: r.ContentType, SizeBytes: r.SizeBytes,
		Width: int(r.Width), Height: int(r.Height), Caption: r.Caption, CreatedAt: r.CreatedAt.Time,
		MunicipalityName: r.MunicipalityName,
		storageKey:       r.StorageKey, thumbKey: r.ThumbStorageKey,
	}
}

func photoFromTenantGetRow(r gen.GetVesselPhotoForTenantRow) Photo {
	p := Photo{
		ID: r.ID, VesselID: r.VesselID, Source: r.Source, TenantID: fromPgUUID(r.TenantID),
		SharedWithOwner: r.SharedWithOwner, ContentType: r.ContentType, SizeBytes: r.SizeBytes,
		Width: int(r.Width), Height: int(r.Height), Caption: r.Caption, CreatedAt: r.CreatedAt.Time,
		MunicipalityName: r.MunicipalityName,
		storageKey:       r.StorageKey, thumbKey: r.ThumbStorageKey,
	}
	if r.UploadedByName != "" {
		n := r.UploadedByName
		p.UploadedByName = &n
	}
	return p
}

func archivedPhotoFromGetRow(r gen.GetArchivedVesselPhotoRow) Photo {
	return Photo{
		ID: r.ID, VesselID: r.VesselID, Source: r.Source, TenantID: fromPgUUID(r.TenantID),
		SharedWithOwner: r.SharedWithOwner, ContentType: r.ContentType, SizeBytes: r.SizeBytes,
		Width: int(r.Width), Height: int(r.Height), Caption: r.Caption, CreatedAt: r.CreatedAt.Time,
		RemovedAt: fromPgTime(r.RemovedAt), MunicipalityName: r.MunicipalityName,
		storageKey: r.StorageKey, thumbKey: r.ThumbStorageKey,
	}
}

func archivedPhotoFromTenantGetRow(r gen.GetArchivedVesselPhotoForTenantRow) Photo {
	p := Photo{
		ID: r.ID, VesselID: r.VesselID, Source: r.Source, TenantID: fromPgUUID(r.TenantID),
		SharedWithOwner: r.SharedWithOwner, ContentType: r.ContentType, SizeBytes: r.SizeBytes,
		Width: int(r.Width), Height: int(r.Height), Caption: r.Caption, CreatedAt: r.CreatedAt.Time,
		RemovedAt: fromPgTime(r.RemovedAt), MunicipalityName: r.MunicipalityName,
		storageKey: r.StorageKey, thumbKey: r.ThumbStorageKey,
	}
	if r.UploadedByName != "" {
		n := r.UploadedByName
		p.UploadedByName = &n
	}
	return p
}

func ownerPhotoFromRow(r gen.ListVesselPhotosForOwnerRow, hero *uuid.UUID) Photo {
	return Photo{
		ID: r.ID, VesselID: r.VesselID, Source: r.Source, TenantID: fromPgUUID(r.TenantID),
		SharedWithOwner: r.SharedWithOwner, ContentType: r.ContentType, SizeBytes: r.SizeBytes,
		Width: int(r.Width), Height: int(r.Height), Caption: r.Caption, CreatedAt: r.CreatedAt.Time,
		MunicipalityName: r.MunicipalityName,
		IsHero:           hero != nil && *hero == r.ID,
	}
}

func archivedOwnerPhotoFromRow(r gen.ListArchivedVesselPhotosForOwnerRow) Photo {
	return Photo{
		ID: r.ID, VesselID: r.VesselID, Source: r.Source, TenantID: fromPgUUID(r.TenantID),
		SharedWithOwner: r.SharedWithOwner, ContentType: r.ContentType, SizeBytes: r.SizeBytes,
		Width: int(r.Width), Height: int(r.Height), Caption: r.Caption, CreatedAt: r.CreatedAt.Time,
		RemovedAt: fromPgTime(r.RemovedAt), MunicipalityName: r.MunicipalityName,
	}
}

func tenantPhotoFromRow(r gen.ListVesselPhotosForTenantRow, hero *uuid.UUID) Photo {
	p := Photo{
		ID: r.ID, VesselID: r.VesselID, Source: r.Source, TenantID: fromPgUUID(r.TenantID),
		SharedWithOwner: r.SharedWithOwner, ContentType: r.ContentType, SizeBytes: r.SizeBytes,
		Width: int(r.Width), Height: int(r.Height), Caption: r.Caption, CreatedAt: r.CreatedAt.Time,
		MunicipalityName: r.MunicipalityName,
		IsHero:           hero != nil && *hero == r.ID,
	}
	if r.UploadedByName != "" {
		n := r.UploadedByName
		p.UploadedByName = &n
	}
	return p
}

func archivedTenantPhotoFromRow(r gen.ListArchivedVesselPhotosForTenantRow) Photo {
	p := Photo{
		ID: r.ID, VesselID: r.VesselID, Source: r.Source, TenantID: fromPgUUID(r.TenantID),
		SharedWithOwner: r.SharedWithOwner, ContentType: r.ContentType, SizeBytes: r.SizeBytes,
		Width: int(r.Width), Height: int(r.Height), Caption: r.Caption, CreatedAt: r.CreatedAt.Time,
		RemovedAt: fromPgTime(r.RemovedAt), MunicipalityName: r.MunicipalityName,
	}
	if r.UploadedByName != "" {
		n := r.UploadedByName
		p.UploadedByName = &n
	}
	return p
}

// PhotoPageQuery specifies optional pagination bounds for listing vessel photos.
type PhotoPageQuery struct {
	Limit  *int
	Offset *int
}

// PhotoPage is one page of vessel photos with total count and continuation state.
type PhotoPage struct {
	Photos  []Photo
	Total   int64
	HasMore bool
}

// PhotoPageError describes an invalid pagination parameter and its field name.
type PhotoPageError struct {
	Field   string
	Message string
}

func (e *PhotoPageError) Error() string { return e.Message }

// NormalizePhotoPage validates pagination bounds. When both Limit and Offset are nil,
// paged is false so existing unpaged callers receive every visible photo.
func NormalizePhotoPage(q PhotoPageQuery) (paged bool, limit, offset int, err error) {
	if q.Limit != nil && (*q.Limit < 1 || *q.Limit > MaxPhotoPageLimit) {
		return false, 0, 0, &PhotoPageError{
			Field:   "limit",
			Message: fmt.Sprintf("Limit must be between 1 and %d.", MaxPhotoPageLimit),
		}
	}
	if q.Offset != nil && (*q.Offset < 0 || *q.Offset > math.MaxInt32) {
		return false, 0, 0, &PhotoPageError{
			Field:   "offset",
			Message: fmt.Sprintf("Offset must be between 0 and %d.", math.MaxInt32),
		}
	}
	if q.Limit == nil && q.Offset == nil {
		return false, 0, 0, nil
	}
	limit = DefaultPhotoPageLimit
	if q.Limit != nil {
		limit = *q.Limit
	}
	if q.Offset != nil {
		offset = *q.Offset
	}
	return true, limit, offset, nil
}

// --- owner ---

// ListPhotos lists every photo the owner may see, newest first.
func (s *Service) ListPhotos(ctx context.Context, identityID, vesselID uuid.UUID) ([]Photo, error) {
	page, err := s.ListPhotosPage(ctx, identityID, vesselID, PhotoPageQuery{})
	if err != nil {
		return nil, err
	}
	return page.Photos, nil
}

// ListPhotosPage lists the photos the owner may see, newest first, optionally paginated.
func (s *Service) ListPhotosPage(ctx context.Context, identityID, vesselID uuid.UUID, pq PhotoPageQuery) (PhotoPage, error) {
	v, err := s.Get(ctx, identityID, vesselID)
	if err != nil {
		return PhotoPage{}, err
	}
	paged, limit, offset, err := NormalizePhotoPage(pq)
	if err != nil {
		return PhotoPage{}, err
	}
	if !paged {
		rows, err := s.store.Queries().ListVesselPhotosForOwner(ctx, vesselID)
		if err != nil {
			return PhotoPage{}, err
		}
		out := make([]Photo, 0, len(rows))
		for _, r := range rows {
			out = append(out, ownerPhotoFromRow(r, v.HeroPhotoID))
		}
		return PhotoPage{Photos: out, Total: int64(len(out)), HasMore: false}, nil
	}
	var page PhotoPage
	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		total, e := q.CountVisibleVesselPhotosForOwner(ctx, vesselID)
		if e != nil {
			return e
		}
		rows, e := q.ListVesselPhotosForOwnerPage(ctx, gen.ListVesselPhotosForOwnerPageParams{
			VesselID:   vesselID,
			PageLimit:  int32(limit),
			PageOffset: int32(offset),
		})
		if e != nil {
			return e
		}
		out := make([]Photo, 0, len(rows))
		for _, r := range rows {
			out = append(out, ownerPhotoFromRow(gen.ListVesselPhotosForOwnerRow(r), v.HeroPhotoID))
		}
		page = PhotoPage{
			Photos:  out,
			Total:   total,
			HasMore: int64(offset)+int64(len(out)) < total,
		}
		return nil
	})
	return page, err
}

// ListArchivedPhotosPage lists the archived photos the owner may see, newest removed first.
func (s *Service) ListArchivedPhotosPage(ctx context.Context, identityID, vesselID uuid.UUID, pq PhotoPageQuery) (PhotoPage, error) {
	if _, err := s.Get(ctx, identityID, vesselID); err != nil {
		return PhotoPage{}, err
	}
	paged, limit, offset, err := NormalizePhotoPage(pq)
	if err != nil {
		return PhotoPage{}, err
	}
	if !paged {
		rows, err := s.store.Queries().ListArchivedVesselPhotosForOwner(ctx, vesselID)
		if err != nil {
			return PhotoPage{}, err
		}
		out := make([]Photo, 0, len(rows))
		for _, r := range rows {
			out = append(out, archivedOwnerPhotoFromRow(r))
		}
		return PhotoPage{Photos: out, Total: int64(len(out)), HasMore: false}, nil
	}
	var page PhotoPage
	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		total, e := q.CountArchivedVisibleVesselPhotosForOwner(ctx, vesselID)
		if e != nil {
			return e
		}
		rows, e := q.ListArchivedVesselPhotosForOwnerPage(ctx, gen.ListArchivedVesselPhotosForOwnerPageParams{
			VesselID:   vesselID,
			PageLimit:  int32(limit),
			PageOffset: int32(offset),
		})
		if e != nil {
			return e
		}
		out := make([]Photo, 0, len(rows))
		for _, r := range rows {
			out = append(out, archivedOwnerPhotoFromRow(gen.ListArchivedVesselPhotosForOwnerRow(r)))
		}
		page = PhotoPage{
			Photos:  out,
			Total:   total,
			HasMore: int64(offset)+int64(len(out)) < total,
		}
		return nil
	})
	return page, err
}

// GetArchivedPhoto reads one archived photo as the viewer. Not visible → ErrPhotoNotFound.
func (s *Service) GetArchivedPhoto(ctx context.Context, v Viewer, vesselID, photoID uuid.UUID) (Photo, error) {
	r, err := s.store.Queries().GetArchivedVesselPhoto(ctx, gen.GetArchivedVesselPhotoParams{ID: photoID, VesselID: vesselID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Photo{}, ErrPhotoNotFound
	}
	if err != nil {
		return Photo{}, err
	}
	p := archivedPhotoFromGetRow(r)
	if !photoVisibleTo(v, p) {
		return Photo{}, ErrPhotoNotFound
	}
	return p, nil
}

// AddPhoto adds an owner photo. Count ≥ MaxPhotosPerSource → ErrTooManyPhotos.
func (s *Service) AddPhoto(ctx context.Context, identityID, vesselID uuid.UUID, u PhotoUpload) (Photo, error) {
	if _, err := s.Get(ctx, identityID, vesselID); err != nil {
		return Photo{}, err
	}
	q := s.store.Queries()
	n, err := q.CountVesselPhotos(ctx, gen.CountVesselPhotosParams{VesselID: vesselID, Source: SourceOwner})
	if err != nil {
		return Photo{}, err
	}
	if n >= MaxPhotosPerSource {
		return Photo{}, ErrTooManyPhotos
	}
	id, err := s.storeAndInsert(ctx, q, vesselID, u, gen.InsertVesselPhotoParams{
		Source: SourceOwner, UploaderIdentityID: pgUUID(identityID), SharedWithOwner: true,
	})
	if err != nil {
		return Photo{}, err
	}
	return s.GetPhoto(ctx, ViewerOwner(), vesselID, id)
}

// GetPhoto reads one photo as the viewer. Not visible → ErrPhotoNotFound (no leak).
func (s *Service) GetPhoto(ctx context.Context, v Viewer, vesselID, photoID uuid.UUID) (Photo, error) {
	q := s.store.Queries()
	r, err := q.GetVesselPhoto(ctx, gen.GetVesselPhotoParams{ID: photoID, VesselID: vesselID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Photo{}, ErrPhotoNotFound
	}
	if err != nil {
		return Photo{}, err
	}
	p := photoFromGetRow(r)
	if !photoVisibleTo(v, p) {
		return Photo{}, ErrPhotoNotFound
	}
	if vr, err := q.GetVessel(ctx, vesselID); err == nil && vr.HeroPhotoID.Valid && vr.HeroPhotoID.Bytes == photoID {
		p.IsHero = true
	}
	return p, nil
}

// OpenPhoto streams the original (size "full") or the thumbnail. The content type returned
// is the one to serve.
func (s *Service) OpenPhoto(ctx context.Context, p Photo, size string) (io.ReadCloser, string, error) {
	if s.blob == nil {
		return nil, "", ErrNoPhotoStore
	}
	if size == "thumb" {
		rc, err := s.blob.Get(ctx, p.thumbKey)
		return rc, "image/jpeg", err
	}
	rc, err := s.blob.Get(ctx, p.storageKey)
	return rc, p.ContentType, err
}

// UpdateMyPhoto changes the caption of the owner's own photo. A harbormaster photo → ErrPhotoNotYours.
func (s *Service) UpdateMyPhoto(ctx context.Context, identityID, vesselID, photoID uuid.UUID, caption string) (Photo, error) {
	if _, err := s.Get(ctx, identityID, vesselID); err != nil {
		return Photo{}, err
	}
	p, err := s.GetPhoto(ctx, ViewerOwner(), vesselID, photoID)
	if err != nil {
		return Photo{}, err
	}
	if p.Source != SourceOwner {
		return Photo{}, ErrPhotoNotYours
	}
	if len([]rune(caption)) > MaxCaptionLen {
		return Photo{}, ErrCaptionTooLong
	}
	if _, err := s.store.Queries().UpdateVesselPhoto(ctx, gen.UpdateVesselPhotoParams{ID: photoID, Caption: new(strings.TrimSpace(caption))}); err != nil {
		return Photo{}, err
	}
	return s.GetPhoto(ctx, ViewerOwner(), vesselID, photoID)
}

// DeleteMyPhoto soft-deletes the owner's own photo, clears hero_photo_id if needed, and preserves blobs.
func (s *Service) DeleteMyPhoto(ctx context.Context, identityID, vesselID, photoID uuid.UUID) error {
	if _, err := s.Get(ctx, identityID, vesselID); err != nil {
		return err
	}
	p, err := s.GetPhoto(ctx, ViewerOwner(), vesselID, photoID)
	if err != nil {
		return err
	}
	if p.Source != SourceOwner {
		return ErrPhotoNotYours
	}
	return s.store.WithTx(ctx, func(q *gen.Queries) error {
		return s.deletePhotoRow(ctx, q, vesselID, photoID)
	})
}

// RestoreMyPhoto restores one soft-deleted owner photo. A harbormaster photo → ErrPhotoNotYours.
func (s *Service) RestoreMyPhoto(ctx context.Context, identityID, vesselID, photoID uuid.UUID) (Photo, error) {
	if _, err := s.Get(ctx, identityID, vesselID); err != nil {
		return Photo{}, err
	}
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		r, e := q.GetArchivedVesselPhoto(ctx, gen.GetArchivedVesselPhotoParams{ID: photoID, VesselID: vesselID})
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrPhotoNotFound
		}
		if e != nil {
			return e
		}
		p := archivedPhotoFromGetRow(r)
		if !photoVisibleTo(ViewerOwner(), p) {
			return ErrPhotoNotFound
		}
		if p.Source != SourceOwner {
			return ErrPhotoNotYours
		}
		n, e := q.CountVesselPhotos(ctx, gen.CountVesselPhotosParams{VesselID: vesselID, Source: SourceOwner})
		if e != nil {
			return e
		}
		if n >= MaxPhotosPerSource {
			return ErrTooManyPhotos
		}
		rows, e := q.RestoreVesselPhoto(ctx, gen.RestoreVesselPhotoParams{ID: photoID, VesselID: vesselID})
		if e != nil {
			return e
		}
		if rows == 0 {
			return ErrPhotoNotFound
		}
		return nil
	})
	if err != nil {
		return Photo{}, err
	}
	return s.GetPhoto(ctx, ViewerOwner(), vesselID, photoID)
}

// deletePhotoRow soft-deletes the photo row and clears vessels.hero_photo_id when needed,
// keeping the object-storage blobs intact for retention and restore.
func (s *Service) deletePhotoRow(ctx context.Context, q *gen.Queries, vesselID, photoID uuid.UUID) error {
	n, err := q.DeleteVesselPhoto(ctx, photoID)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrPhotoNotFound
	}
	return q.ClearVesselHeroIfPhoto(ctx, gen.ClearVesselHeroIfPhotoParams{
		VesselID: vesselID,
		PhotoID:  pgUUID(photoID),
	})
}

// deleteObjects deletes a photo's original, its thumbnail and its email rendition
// (best-effort: an orphan object is harmless).
func (s *Service) deleteObjects(ctx context.Context, key, thumbKey string) {
	if s.blob == nil {
		return
	}
	_ = s.blob.Delete(ctx, key)
	_ = s.blob.Delete(ctx, thumbKey)
	_ = s.blob.Delete(ctx, emailKey(key))
}

// SetHero sets (or clears, nil) the owner's profile photo. The photo must be visible to the owner.
func (s *Service) SetHero(ctx context.Context, identityID, vesselID uuid.UUID, photoID *uuid.UUID) error {
	if _, err := s.Get(ctx, identityID, vesselID); err != nil {
		return err
	}
	if photoID != nil {
		if _, err := s.GetPhoto(ctx, ViewerOwner(), vesselID, *photoID); err != nil {
			return ErrHeroNotVisible
		}
	}
	return s.store.Queries().SetVesselHero(ctx, gen.SetVesselHeroParams{ID: vesselID, PhotoID: toPgUUID(photoID)})
}

// --- harbormaster (usage-link scoped; one tenant tx per mutation) ---

// ListPhotosForTenant lists the owner's photos and this municipality's.
func (s *Service) ListPhotosForTenant(ctx context.Context, tid, vesselID uuid.UUID) ([]Photo, error) {
	page, err := s.ListPhotosPageForTenant(ctx, tid, vesselID, PhotoPageQuery{})
	if err != nil {
		return nil, err
	}
	return page.Photos, nil
}

// ListPhotosPageForTenant lists the owner's photos and this municipality's, optionally paginated.
func (s *Service) ListPhotosPageForTenant(ctx context.Context, tid, vesselID uuid.UUID, pq PhotoPageQuery) (PhotoPage, error) {
	var page PhotoPage
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		v, e := s.tenantVessel(ctx, q, vesselID)
		if e != nil {
			return e
		}
		paged, limit, offset, e := NormalizePhotoPage(pq)
		if e != nil {
			return e
		}
		if !paged {
			rows, e := q.ListVesselPhotosForTenant(ctx, gen.ListVesselPhotosForTenantParams{VesselID: vesselID, TenantID: pgUUID(tid)})
			if e != nil {
				return e
			}
			out := make([]Photo, 0, len(rows))
			for _, r := range rows {
				out = append(out, tenantPhotoFromRow(r, v.HeroPhotoID))
			}
			page = PhotoPage{Photos: out, Total: int64(len(out)), HasMore: false}
			return nil
		}
		total, e := q.CountVisibleVesselPhotosForTenant(ctx, gen.CountVisibleVesselPhotosForTenantParams{
			VesselID: vesselID,
			TenantID: pgUUID(tid),
		})
		if e != nil {
			return e
		}
		rows, e := q.ListVesselPhotosForTenantPage(ctx, gen.ListVesselPhotosForTenantPageParams{
			VesselID:   vesselID,
			TenantID:   pgUUID(tid),
			PageLimit:  int32(limit),
			PageOffset: int32(offset),
		})
		if e != nil {
			return e
		}
		out := make([]Photo, 0, len(rows))
		for _, r := range rows {
			out = append(out, tenantPhotoFromRow(gen.ListVesselPhotosForTenantRow(r), v.HeroPhotoID))
		}
		page = PhotoPage{
			Photos:  out,
			Total:   total,
			HasMore: int64(offset)+int64(len(out)) < total,
		}
		return nil
	})
	return page, err
}

// ListArchivedPhotosPageForTenant lists archived owner and municipality photos, newest removed first.
func (s *Service) ListArchivedPhotosPageForTenant(ctx context.Context, tid, vesselID uuid.UUID, pq PhotoPageQuery) (PhotoPage, error) {
	var page PhotoPage
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if _, e := s.tenantVessel(ctx, q, vesselID); e != nil {
			return e
		}
		paged, limit, offset, e := NormalizePhotoPage(pq)
		if e != nil {
			return e
		}
		if !paged {
			rows, e := q.ListArchivedVesselPhotosForTenant(ctx, gen.ListArchivedVesselPhotosForTenantParams{VesselID: vesselID, TenantID: pgUUID(tid)})
			if e != nil {
				return e
			}
			out := make([]Photo, 0, len(rows))
			for _, r := range rows {
				out = append(out, archivedTenantPhotoFromRow(r))
			}
			page = PhotoPage{Photos: out, Total: int64(len(out)), HasMore: false}
			return nil
		}
		total, e := q.CountArchivedVisibleVesselPhotosForTenant(ctx, gen.CountArchivedVisibleVesselPhotosForTenantParams{
			VesselID: vesselID,
			TenantID: pgUUID(tid),
		})
		if e != nil {
			return e
		}
		rows, e := q.ListArchivedVesselPhotosForTenantPage(ctx, gen.ListArchivedVesselPhotosForTenantPageParams{
			VesselID:   vesselID,
			TenantID:   pgUUID(tid),
			PageLimit:  int32(limit),
			PageOffset: int32(offset),
		})
		if e != nil {
			return e
		}
		out := make([]Photo, 0, len(rows))
		for _, r := range rows {
			out = append(out, archivedTenantPhotoFromRow(gen.ListArchivedVesselPhotosForTenantRow(r)))
		}
		page = PhotoPage{
			Photos:  out,
			Total:   total,
			HasMore: int64(offset)+int64(len(out)) < total,
		}
		return nil
	})
	return page, err
}

// GetArchivedPhotoForTenant reads one archived photo the municipality may see.
func (s *Service) GetArchivedPhotoForTenant(ctx context.Context, tid, vesselID, photoID uuid.UUID) (Photo, error) {
	var out Photo
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if _, e := s.tenantVessel(ctx, q, vesselID); e != nil {
			return e
		}
		r, e := q.GetArchivedVesselPhotoForTenant(ctx, gen.GetArchivedVesselPhotoForTenantParams{ID: photoID, VesselID: vesselID})
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrPhotoNotFound
		}
		if e != nil {
			return e
		}
		p := archivedPhotoFromTenantGetRow(r)
		if !photoVisibleTo(ViewerTenant(tid), p) {
			return ErrPhotoNotFound
		}
		out = p
		return nil
	})
	return out, err
}

// getPhotoTx reads one photo inside a tenant tx with the uploader's name (the tenant query).
func (s *Service) getPhotoTx(ctx context.Context, q *gen.Queries, v Viewer, vesselID, photoID uuid.UUID) (Photo, error) {
	r, err := q.GetVesselPhotoForTenant(ctx, gen.GetVesselPhotoForTenantParams{ID: photoID, VesselID: vesselID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Photo{}, ErrPhotoNotFound
	}
	if err != nil {
		return Photo{}, err
	}
	p := photoFromTenantGetRow(r)
	if !photoVisibleTo(v, p) {
		return Photo{}, ErrPhotoNotFound
	}
	if vr, err := q.GetVessel(ctx, vesselID); err == nil && vr.HeroPhotoID.Valid && vr.HeroPhotoID.Bytes == photoID {
		p.IsHero = true
	}
	return p, nil
}

// GetPhotoForTenant is the admin image route's read: the usage-link, then the photo as the
// municipality's viewer, in one tenant tx.
func (s *Service) GetPhotoForTenant(ctx context.Context, tid, vesselID, photoID uuid.UUID) (Photo, error) {
	var out Photo
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if _, e := s.tenantVessel(ctx, q, vesselID); e != nil {
			return e
		}
		p, e := s.getPhotoTx(ctx, q, ViewerTenant(tid), vesselID, photoID)
		out = p
		return e
	})
	return out, err
}

// AddPhotoForTenant adds a harbormaster photo, audits it and records it in the feed.
func (s *Service) AddPhotoForTenant(ctx context.Context, tid uuid.UUID, actor Actor, vesselID uuid.UUID, u PhotoUpload) (Photo, error) {
	var out Photo
	var pending *pendingEmail
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		v, e := s.tenantVessel(ctx, q, vesselID)
		if e != nil {
			return e
		}
		if v.IdentityID == nil && u.Shared {
			return ErrOwnerUnknown
		}
		n, e := q.CountVesselPhotos(ctx, gen.CountVesselPhotosParams{VesselID: vesselID, Source: SourceHarbormaster, TenantID: pgUUID(tid)})
		if e != nil {
			return e
		}
		if n >= MaxPhotosPerSource {
			return ErrTooManyPhotos
		}
		id, e := s.storeAndInsert(ctx, q, vesselID, u, gen.InsertVesselPhotoParams{
			Source: SourceHarbormaster, TenantID: pgUUID(tid), UploaderIdentityID: toPgUUID(actor.IdentityID),
			UploaderUserID: toPgUUID(actor.UserID), SharedWithOwner: u.Shared,
		})
		if e != nil {
			return e
		}
		detail := map[string]any{"vesselId": vesselID, "vesselName": v.Name, "photoId": id, "shared": u.Shared, "caption": strings.TrimSpace(u.Caption)}
		if e := s.auditVessel(ctx, q, tid, actor, v, "vessel.photo.add", "vessel.photo_added", photoAddedSentence(v.Name, SourceHarbormaster, u.Shared), detail); e != nil {
			return e
		}
		// A shared photo is a system entry in the owner's thread (one per upload request).
		if u.Shared {
			if pending, e = s.systemPhotosShared(ctx, q, tid, actor, v, []uuid.UUID{id}); e != nil {
				return e
			}
		}
		// Read it back IN the tx: the tenant query joins the uploader's name (RLS).
		out, e = s.getPhotoTx(ctx, q, ViewerTenant(tid), vesselID, id)
		return e
	})
	if err != nil {
		return Photo{}, err
	}
	s.sendOwnerEmail(ctx, tid, pending)
	return out, nil
}

// MaxBatchPhotos is the most photos one multipart batch upload adds.
const MaxBatchPhotos = 10

// Batch photo errors.
var (
	ErrNoBatchPhotos      = errors.New("choose at least one photo")
	ErrTooManyBatchPhotos = errors.New("too many photos in one upload")
	ErrTooManyDraftBatch  = errors.New("too many photos in one draft commit")
)

// photosAddedSentence is the feed sentence of a batch upload. Pure.
func photosAddedSentence(vessel string, n int, shared bool) string {
	s := "added a photo of " + vessel
	if n != 1 {
		s = "added " + strconv.Itoa(n) + " photos of " + vessel
	}
	if !shared {
		s += " (not shared with the owner)"
	}
	return s
}

// AddPhotosForTenant adds up to MaxBatchPhotos harbormaster photos in ONE tenant tx: one audit
// row and one feed row for the batch and, when they are shared, ONE system entry in the owner's
// thread ("The harbormaster shared N photos.") and ONE owner email with them inline. Any
// refusal adds none (the objects already stored are deleted, best-effort).
func (s *Service) AddPhotosForTenant(ctx context.Context, tid uuid.UUID, actor Actor, vesselID uuid.UUID, uploads []PhotoUpload, shared bool) ([]Photo, error) {
	if len(uploads) == 0 {
		return nil, ErrPhotoUnsupported
	}
	if len(uploads) > MaxBatchPhotos {
		return nil, ErrTooManyBatchPhotos
	}
	for _, u := range uploads {
		if err := checkUpload(u); err != nil {
			return nil, err
		}
	}
	var out []Photo
	var pending *pendingEmail
	var stored []string // original keys, to delete when the tx fails
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		v, e := s.tenantVessel(ctx, q, vesselID)
		if e != nil {
			return e
		}
		if v.IdentityID == nil && shared {
			return ErrOwnerUnknown
		}
		n, e := q.CountVesselPhotos(ctx, gen.CountVesselPhotosParams{VesselID: vesselID, Source: SourceHarbormaster, TenantID: pgUUID(tid)})
		if e != nil {
			return e
		}
		if n+int64(len(uploads)) > MaxPhotosPerSource {
			return ErrTooManyPhotos
		}
		ids := make([]uuid.UUID, 0, len(uploads))
		for _, u := range uploads {
			u.Shared = shared
			id, e := s.storeAndInsert(ctx, q, vesselID, u, gen.InsertVesselPhotoParams{
				Source: SourceHarbormaster, TenantID: pgUUID(tid), UploaderIdentityID: toPgUUID(actor.IdentityID),
				UploaderUserID: toPgUUID(actor.UserID), SharedWithOwner: shared,
			})
			if e != nil {
				return e
			}
			key, _ := photoKeys(vesselID, id)
			stored = append(stored, key)
			ids = append(ids, id)
		}
		caption := ""
		if len(uploads) > 0 {
			caption = strings.TrimSpace(uploads[0].Caption)
		}
		detail := map[string]any{"vesselId": vesselID, "vesselName": v.Name, "photoIds": ids, "count": len(ids), "shared": shared, "caption": caption}
		if e := s.auditVessel(ctx, q, tid, actor, v, "vessel.photo.add", "vessel.photo_added", photosAddedSentence(v.Name, len(ids), shared), detail); e != nil {
			return e
		}
		if shared {
			if pending, e = s.systemPhotosShared(ctx, q, tid, actor, v, ids); e != nil {
				return e
			}
		}
		out, e = messagePhotosTx(ctx, q, ViewerTenant(tid), v, ids, func(Photo) bool { return true })
		return e
	})
	if err != nil {
		for _, key := range stored {
			s.deleteObjects(ctx, key, key+".thumb.jpg")
		}
		return nil, err
	}
	s.sendOwnerEmail(ctx, tid, pending)
	return out, nil
}

// UpdatePhotoForTenant changes the caption and/or the sharing of THIS municipality's photo.
func (s *Service) UpdatePhotoForTenant(ctx context.Context, tid uuid.UUID, actor Actor, vesselID, photoID uuid.UUID, caption *string, shared *bool) (Photo, error) {
	var out Photo
	var pending *pendingEmail
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		v, e := s.tenantVessel(ctx, q, vesselID)
		if e != nil {
			return e
		}
		if v.IdentityID == nil && shared != nil && *shared {
			return ErrOwnerUnknown
		}
		p, e := s.getPhotoTx(ctx, q, ViewerTenant(tid), vesselID, photoID)
		if e != nil {
			return e
		}
		if p.Source != SourceHarbormaster || p.TenantID == nil || *p.TenantID != tid {
			return ErrPhotoNotYours
		}
		if caption != nil && len([]rune(*caption)) > MaxCaptionLen {
			return ErrCaptionTooLong
		}
		params := gen.UpdateVesselPhotoParams{ID: photoID}
		if caption != nil {
			params.Caption = new(strings.TrimSpace(*caption))
		}
		if shared != nil {
			params.SharedWithOwner = shared
		}
		if _, e := q.UpdateVesselPhoto(ctx, params); e != nil {
			return e
		}
		detail := map[string]any{"vesselId": vesselID, "vesselName": v.Name, "photoId": photoID}
		kind, sentence := "vessel.photo_updated", "changed the caption of a photo of "+v.Name
		if shared != nil && *shared != p.SharedWithOwner {
			detail["shared"] = *shared
			kind, sentence = "vessel.photo_shared", photoSharedSentence(v.Name, *shared)
			// Shared now: a system entry in the owner's thread. An unshare tells the owner nothing.
			if *shared {
				if pending, e = s.systemPhotosShared(ctx, q, tid, actor, v, []uuid.UUID{photoID}); e != nil {
					return e
				}
			}
		} else if caption != nil {
			detail["caption"] = strings.TrimSpace(*caption)
		}
		if e := s.auditVessel(ctx, q, tid, actor, v, "vessel.photo.update", kind, sentence, detail); e != nil {
			return e
		}
		out, e = s.getPhotoTx(ctx, q, ViewerTenant(tid), vesselID, photoID)
		return e
	})
	if err != nil {
		return Photo{}, err
	}
	s.sendOwnerEmail(ctx, tid, pending)
	return out, nil
}

// DeletePhotoForTenant soft-deletes THIS municipality's photo.
func (s *Service) DeletePhotoForTenant(ctx context.Context, tid uuid.UUID, actor Actor, vesselID, photoID uuid.UUID) error {
	return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		v, e := s.tenantVessel(ctx, q, vesselID)
		if e != nil {
			return e
		}
		p, e := s.getPhotoTx(ctx, q, ViewerTenant(tid), vesselID, photoID)
		if e != nil {
			return e
		}
		if p.Source != SourceHarbormaster || p.TenantID == nil || *p.TenantID != tid {
			return ErrPhotoNotYours
		}
		if e := s.deletePhotoRow(ctx, q, vesselID, photoID); e != nil {
			return e
		}
		detail := map[string]any{"vesselId": vesselID, "vesselName": v.Name, "photoId": photoID}
		return s.auditVessel(ctx, q, tid, actor, v, "vessel.photo.delete", "vessel.photo_removed", "removed a photo of "+v.Name, detail)
	})
}

// RestorePhotoForTenant restores THIS municipality's soft-deleted photo.
func (s *Service) RestorePhotoForTenant(ctx context.Context, tid uuid.UUID, actor Actor, vesselID, photoID uuid.UUID) (Photo, error) {
	var out Photo
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		v, e := s.tenantVessel(ctx, q, vesselID)
		if e != nil {
			return e
		}
		r, e := q.GetArchivedVesselPhotoForTenant(ctx, gen.GetArchivedVesselPhotoForTenantParams{ID: photoID, VesselID: vesselID})
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrPhotoNotFound
		}
		if e != nil {
			return e
		}
		p := archivedPhotoFromTenantGetRow(r)
		if !photoVisibleTo(ViewerTenant(tid), p) {
			return ErrPhotoNotFound
		}
		if p.Source != SourceHarbormaster || p.TenantID == nil || *p.TenantID != tid {
			return ErrPhotoNotYours
		}
		n, e := q.CountVesselPhotos(ctx, gen.CountVesselPhotosParams{VesselID: vesselID, Source: SourceHarbormaster, TenantID: pgUUID(tid)})
		if e != nil {
			return e
		}
		if n >= MaxPhotosPerSource {
			return ErrTooManyPhotos
		}
		rows, e := q.RestoreVesselPhoto(ctx, gen.RestoreVesselPhotoParams{ID: photoID, VesselID: vesselID})
		if e != nil {
			return e
		}
		if rows == 0 {
			return ErrPhotoNotFound
		}
		detail := map[string]any{"vesselId": vesselID, "vesselName": v.Name, "photoId": photoID}
		if e := s.auditVessel(ctx, q, tid, actor, v, "vessel.photo.restore", "vessel.photo_restored", "restored a photo of "+v.Name, detail); e != nil {
			return e
		}
		out, e = s.getPhotoTx(ctx, q, ViewerTenant(tid), vesselID, photoID)
		return e
	})
	return out, err
}

// auditVessel writes the admin_audit_log row (target = the owner's membership here) and the
// feed row, inside the tenant tx. The feed row is guarded: it never fails the action.
func (s *Service) auditVessel(ctx context.Context, q *gen.Queries, tid uuid.UUID, actor Actor, v TenantVessel, action, kind, sentence string, detail map[string]any) error {
	b, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	if err := q.InsertAdminAudit(ctx, gen.InsertAdminAuditParams{
		TenantID: tid, ActorUserID: toPgUUID(actor.UserID), ActorIdentityID: toPgUUID(actor.IdentityID),
		ActorEmail: actor.Email, Action: action, TargetUserID: toPgUUID(v.OwnerMemberID), Detail: b,
	}); err != nil {
		return err
	}
	vid := v.ID
	fd := map[string]any{"action": action}
	maps.Copy(fd, detail)
	return feed.RecordActing(ctx, q, tid, feed.Event{
		Kind: kind, VesselID: &vid, VesselName: v.Name,
		SubjectUserID: v.OwnerMemberID, SubjectName: strOr(v.OwnerName, v.OwnerEmail),
		Link: "/admin/vessels/" + vid.String(), Detail: fd,
	}, func(actor string) string { return actor + " " + sentence })
}
