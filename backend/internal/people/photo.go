// Package people holds what belongs to a person as a person (not as a member of one
// municipality): today the profile photo. The identity is global (migration 0045), so the
// photo is too: one picture, shown in every municipality the person uses.
package people

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/images"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
)

// MaxPhotoBytes caps a profile photo (20 MB: a phone photo).
const MaxPhotoBytes int64 = 20 << 20

var allowedTypes = map[string]bool{"image/jpeg": true, "image/png": true, "image/webp": true}

var (
	ErrTooLarge    = errors.New("photo too large")
	ErrUnsupported = errors.New("unsupported photo type")
	ErrNoPhoto     = errors.New("no profile photo")
	ErrNoStore     = errors.New("photo storage is not configured")
)

// PhotoService stores and serves a person's profile photo: the original and a thumbnail in
// the object store, the keys on the identity (migration 0085).
type PhotoService struct {
	store *db.Store
	blob  storage.Store
}

func NewPhotoService(store *db.Store, blob storage.Store) *PhotoService {
	return &PhotoService{store: store, blob: blob}
}

func cleanType(ct string) string {
	ct = strings.ToLower(strings.TrimSpace(ct))
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}
	return ct
}

// Set replaces the person's profile photo: the new objects are written first, then the keys,
// then the old objects are deleted (best-effort). Returns when it was set.
func (s *PhotoService) Set(ctx context.Context, identityID uuid.UUID, contentType string, data []byte) (time.Time, error) {
	if s.blob == nil {
		return time.Time{}, ErrNoStore
	}
	if int64(len(data)) > MaxPhotoBytes {
		return time.Time{}, ErrTooLarge
	}
	ct := cleanType(contentType)
	if !allowedTypes[ct] {
		return time.Time{}, ErrUnsupported
	}
	th, err := images.Thumbnail(data, ct)
	if err != nil {
		if errors.Is(err, images.ErrTooManyPixels) {
			return time.Time{}, err
		}
		return time.Time{}, ErrUnsupported
	}
	q := s.store.Queries()
	old, err := q.GetIdentityPhoto(ctx, identityID)
	if err != nil {
		return time.Time{}, err
	}
	base := "identity-photos/" + identityID.String() + "/" + uuid.NewString()
	key, tkey := base, base+".thumb.jpg"
	if err := s.blob.Put(ctx, key, bytes.NewReader(data), int64(len(data))); err != nil {
		return time.Time{}, err
	}
	if err := s.blob.Put(ctx, tkey, bytes.NewReader(th.JPEG), int64(len(th.JPEG))); err != nil {
		_ = s.blob.Delete(ctx, key)
		return time.Time{}, err
	}
	at, err := q.SetIdentityPhoto(ctx, gen.SetIdentityPhotoParams{ID: identityID, PhotoKey: key, PhotoThumbKey: tkey, PhotoContentType: ct})
	if err != nil {
		_ = s.blob.Delete(ctx, key)
		_ = s.blob.Delete(ctx, tkey)
		return time.Time{}, err
	}
	if old.PhotoKey != "" {
		_ = s.blob.Delete(ctx, old.PhotoKey)
		_ = s.blob.Delete(ctx, old.PhotoThumbKey)
	}
	return at.Time, nil
}

// Clear removes the person's profile photo. None → ErrNoPhoto.
func (s *PhotoService) Clear(ctx context.Context, identityID uuid.UUID) error {
	q := s.store.Queries()
	old, err := q.GetIdentityPhoto(ctx, identityID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && old.PhotoKey == "") {
		return ErrNoPhoto
	}
	if err != nil {
		return err
	}
	if err := q.ClearIdentityPhoto(ctx, identityID); err != nil {
		return err
	}
	if s.blob != nil {
		_ = s.blob.Delete(ctx, old.PhotoKey)
		_ = s.blob.Delete(ctx, old.PhotoThumbKey)
	}
	return nil
}

// ETag is the cache key of a person's photo: it changes when the photo does.
func ETag(identityID uuid.UUID, at time.Time, size string) string {
	return `"` + identityID.String() + "-" + at.UTC().Format("20060102T150405") + "-" + size + `"`
}

// Stamp says when the photo was set (for the ETag before opening), or ErrNoPhoto.
func (s *PhotoService) Stamp(ctx context.Context, identityID uuid.UUID) (time.Time, error) {
	p, err := s.store.Queries().GetIdentityPhoto(ctx, identityID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && p.PhotoKey == "") {
		return time.Time{}, ErrNoPhoto
	}
	if err != nil {
		return time.Time{}, err
	}
	return p.PhotoUpdatedAt.Time, nil
}

// Open streams the original ("full") or the thumbnail. The content type returned is the one
// to serve. None → ErrNoPhoto.
func (s *PhotoService) Open(ctx context.Context, identityID uuid.UUID, size string) (io.ReadCloser, string, error) {
	if s.blob == nil {
		return nil, "", ErrNoStore
	}
	p, err := s.store.Queries().GetIdentityPhoto(ctx, identityID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && p.PhotoKey == "") {
		return nil, "", ErrNoPhoto
	}
	if err != nil {
		return nil, "", err
	}
	if size == "thumb" {
		rc, err := s.blob.Get(ctx, p.PhotoThumbKey)
		return rc, "image/jpeg", err
	}
	rc, err := s.blob.Get(ctx, p.PhotoKey)
	return rc, p.PhotoContentType, err
}
