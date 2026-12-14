package vessels

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/arelenglish/harbor_master/backend/internal/db/gen"
	"github.com/arelenglish/harbor_master/backend/internal/feed"
	"github.com/arelenglish/harbor_master/backend/internal/images"
)

// Photos of a vessel. An owner photo is global; a harbormaster photo belongs to one
// municipality and is shared with the owner or not. ONE visibility rule: photoVisibleTo.
// The owner reaches a vessel through Get (identity-scoped, not removed); a harbormaster
// through the usage-link (tenantVessel). Bytes live in the object store, rows in the DB.

const (
	SourceOwner        = "owner"
	SourceHarbormaster = "harbormaster"
	MaxPhotoBytes      = 20 << 20
	MaxPhotosPerSource = 50
	MaxCaptionLen      = 300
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

func ownerPhotoFromRow(r gen.ListVesselPhotosForOwnerRow, hero *uuid.UUID) Photo {
	return Photo{
		ID: r.ID, VesselID: r.VesselID, Source: r.Source, TenantID: fromPgUUID(r.TenantID),
		SharedWithOwner: r.SharedWithOwner, ContentType: r.ContentType, SizeBytes: r.SizeBytes,
		Width: int(r.Width), Height: int(r.Height), Caption: r.Caption, CreatedAt: r.CreatedAt.Time,
		MunicipalityName: r.MunicipalityName,
		IsHero:           hero != nil && *hero == r.ID,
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

// --- owner ---

// ListPhotos lists the photos the owner may see, newest first.
func (s *Service) ListPhotos(ctx context.Context, identityID, vesselID uuid.UUID) ([]Photo, error) {
	v, err := s.Get(ctx, identityID, vesselID)
	if err != nil {
		return nil, err
	}
	rows, err := s.store.Queries().ListVesselPhotosForOwner(ctx, vesselID)
	if err != nil {
		return nil, err
	}
	out := make([]Photo, 0, len(rows))
	for _, r := range rows {
		out = append(out, ownerPhotoFromRow(r, v.HeroPhotoID))
	}
	return out, nil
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

// DeleteMyPhoto deletes the owner's own photo (the row first, then the objects, best-effort).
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
	return s.deletePhotoRow(ctx, s.store.Queries(), photoID)
}

// deletePhotoRow deletes the row, then the objects. An orphan object is harmless; an orphan
// row is not, so the row goes first.
func (s *Service) deletePhotoRow(ctx context.Context, q *gen.Queries, photoID uuid.UUID) error {
	keys, err := q.DeleteVesselPhoto(ctx, photoID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrPhotoNotFound
	}
	if err != nil {
		return err
	}
	s.deleteObjects(ctx, keys.StorageKey, keys.ThumbStorageKey)
	return nil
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
	var out []Photo
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		v, e := s.tenantVessel(ctx, q, vesselID)
		if e != nil {
			return e
		}
		rows, e := q.ListVesselPhotosForTenant(ctx, gen.ListVesselPhotosForTenantParams{VesselID: vesselID, TenantID: pgUUID(tid)})
		if e != nil {
			return e
		}
		out = make([]Photo, 0, len(rows))
		for _, r := range rows {
			out = append(out, tenantPhotoFromRow(r, v.HeroPhotoID))
		}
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

// DeletePhotoForTenant deletes THIS municipality's photo.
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
		if e := s.deletePhotoRow(ctx, q, photoID); e != nil {
			return e
		}
		detail := map[string]any{"vesselId": vesselID, "vesselName": v.Name, "photoId": photoID}
		return s.auditVessel(ctx, q, tid, actor, v, "vessel.photo.delete", "vessel.photo_removed", "removed a photo of "+v.Name, detail)
	})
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
