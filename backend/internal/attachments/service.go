package attachments

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/images"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
)

const EntityInventoryNode = "inventory_node"

const MaxImageBytes = 20 << 20 // 20 MiB

var (
	ErrNotFound     = errors.New("attachment not found")
	ErrNoStorage    = errors.New("attachment storage is not configured")
	ErrInvalidScope = errors.New("scope must be group, unit, or both")
	ErrInvalidImage = errors.New("upload a JPEG, PNG, or WebP image")
)

type Attachment struct {
	ID          uuid.UUID
	EntityType  string
	EntityID    uuid.UUID
	Scope       string
	Caption     string
	ContentType string
	SizeBytes   int64
	Width       int
	Height      int
	CreatedAt   time.Time
	RemovedAt   *time.Time
}

type Service struct {
	store *db.Store
	blob  storage.Store
}

func NewService(store *db.Store, blob storage.Store) *Service {
	return &Service{store: store, blob: blob}
}

func (s *Service) SetBlob(blob storage.Store) {
	s.blob = blob
}

func validScope(scope string) bool {
	return scope == "group" || scope == "unit" || scope == "both"
}

func allowedImageType(raw []byte) (string, bool) {
	ct := http.DetectContentType(raw)
	switch ct {
	case "image/jpeg", "image/png", "image/webp":
		return ct, true
	default:
		return ct, false
	}
}

func (s *Service) UploadImage(
	ctx context.Context,
	tenantID uuid.UUID,
	entityType string,
	entityID uuid.UUID,
	scope, caption string,
	uploaderIdentityID uuid.UUID,
	raw []byte,
) (Attachment, error) {
	if s.blob == nil {
		return Attachment{}, ErrNoStorage
	}
	if scope == "" {
		scope = "both"
	}
	if !validScope(scope) {
		return Attachment{}, ErrInvalidScope
	}
	if len(raw) == 0 || len(raw) > MaxImageBytes {
		return Attachment{}, ErrInvalidImage
	}
	ct, ok := allowedImageType(raw)
	if !ok {
		return Attachment{}, ErrInvalidImage
	}
	thumb, err := images.Thumbnail(raw, ct)
	if err != nil {
		return Attachment{}, ErrInvalidImage
	}

	id := uuid.New()
	fullKey := fmt.Sprintf("attachments/%s/%s/%s/%s", tenantID, entityType, entityID, id)
	thumbKey := fullKey + "-thumb.jpg"

	if err := s.blob.Put(ctx, fullKey, bytes.NewReader(raw), int64(len(raw))); err != nil {
		return Attachment{}, err
	}
	if err := s.blob.Put(ctx, thumbKey, bytes.NewReader(thumb.JPEG), int64(len(thumb.JPEG))); err != nil {
		_ = s.blob.Delete(ctx, fullKey)
		return Attachment{}, err
	}

	var upID pgtype.UUID
	if uploaderIdentityID != uuid.Nil {
		upID = pgtype.UUID{Bytes: uploaderIdentityID, Valid: true}
	}

	var row gen.Attachment
	err = s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		var e error
		row, e = q.CreateAttachment(ctx, gen.CreateAttachmentParams{
			ID:                   id,
			TenantID:             tenantID,
			EntityType:           entityType,
			EntityID:             entityID,
			Scope:                scope,
			Caption:              strings.TrimSpace(caption),
			StorageKey:           fullKey,
			ThumbStorageKey:      thumbKey,
			ContentType:          ct,
			SizeBytes:            int64(len(raw)),
			Width:                int32(thumb.Width),
			Height:               int32(thumb.Height),
			UploadedByIdentityID: upID,
		})
		return e
	})
	if err != nil {
		_ = s.blob.Delete(ctx, fullKey)
		_ = s.blob.Delete(ctx, thumbKey)
		return Attachment{}, err
	}
	return toModel(row), nil
}

func (s *Service) ListForEntity(ctx context.Context, tenantID uuid.UUID, entityType string, entityID uuid.UUID) ([]Attachment, error) {
	var out []Attachment
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		rows, e := q.ListAttachmentsForEntity(ctx, gen.ListAttachmentsForEntityParams{
			EntityType: entityType,
			EntityID:   entityID,
		})
		if e != nil {
			return e
		}
		out = make([]Attachment, 0, len(rows))
		for _, r := range rows {
			out = append(out, toModel(r))
		}
		return nil
	})
	return out, err
}

func (s *Service) ListByEntityType(ctx context.Context, tenantID uuid.UUID, entityType string) (map[uuid.UUID][]Attachment, error) {
	out := make(map[uuid.UUID][]Attachment)
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		rows, e := q.ListAttachmentsByEntityType(ctx, entityType)
		if e != nil {
			return e
		}
		for _, r := range rows {
			m := toModel(r)
			out[m.EntityID] = append(out[m.EntityID], m)
		}
		return nil
	})
	return out, err
}

func (s *Service) ListArchivedForEntity(ctx context.Context, tenantID uuid.UUID, entityType string, entityID uuid.UUID) ([]Attachment, error) {
	var out []Attachment
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		rows, e := q.ListArchivedAttachmentsForEntity(ctx, gen.ListArchivedAttachmentsForEntityParams{
			EntityType: entityType,
			EntityID:   entityID,
		})
		if e != nil {
			return e
		}
		out = make([]Attachment, 0, len(rows))
		for _, r := range rows {
			out = append(out, toModel(r))
		}
		return nil
	})
	return out, err
}

func (s *Service) GetImage(ctx context.Context, tenantID, id uuid.UUID, thumb bool) ([]byte, string, error) {
	return s.getImage(ctx, tenantID, id, thumb, false)
}

func (s *Service) GetArchivedImage(ctx context.Context, tenantID, id uuid.UUID, thumb bool) ([]byte, string, error) {
	return s.getImage(ctx, tenantID, id, thumb, true)
}

func (s *Service) getImage(ctx context.Context, tenantID, id uuid.UUID, thumb, archived bool) ([]byte, string, error) {
	if s.blob == nil {
		return nil, "", ErrNoStorage
	}
	var row gen.Attachment
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		var e error
		if archived {
			row, e = q.GetArchivedAttachment(ctx, id)
		} else {
			row, e = q.GetAttachment(ctx, id)
		}
		return e
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", ErrNotFound
	}
	if err != nil {
		return nil, "", err
	}
	key := row.StorageKey
	ct := row.ContentType
	if thumb && row.ThumbStorageKey != "" {
		key = row.ThumbStorageKey
		ct = "image/jpeg"
	}
	rc, err := s.blob.Get(ctx, key)
	if err != nil {
		return nil, "", err
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	if err != nil {
		return nil, "", err
	}
	return b, ct, nil
}

func (s *Service) UpdateMeta(ctx context.Context, tenantID, id uuid.UUID, scope *string, caption *string) (Attachment, error) {
	if scope != nil && !validScope(*scope) {
		return Attachment{}, ErrInvalidScope
	}
	var capPtr *string
	if caption != nil {
		c := strings.TrimSpace(*caption)
		capPtr = &c
	}
	var row gen.Attachment
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		var e error
		row, e = q.UpdateAttachmentMeta(ctx, gen.UpdateAttachmentMetaParams{
			ID:      id,
			Scope:   scope,
			Caption: capPtr,
		})
		return e
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Attachment{}, ErrNotFound
	}
	if err != nil {
		return Attachment{}, err
	}
	return toModel(row), nil
}

// Delete soft-deletes an attachment row inside a tenant transaction while keeping its blobs intact.
func (s *Service) Delete(ctx context.Context, tenantID, id uuid.UUID) error {
	return s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		_, e := s.DeleteTx(ctx, q, id)
		return e
	})
}

// DeleteTx soft-deletes an attachment row using an existing tenant transaction and preserves blobs.
func (s *Service) DeleteTx(ctx context.Context, q *gen.Queries, id uuid.UUID) (Attachment, error) {
	row, err := q.DeleteAttachment(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Attachment{}, ErrNotFound
	}
	if err != nil {
		return Attachment{}, err
	}
	return toModel(row), nil
}

// Restore clears removed_at on a soft-deleted attachment inside a tenant transaction.
func (s *Service) Restore(ctx context.Context, tenantID, id uuid.UUID) (Attachment, error) {
	var out Attachment
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		a, e := s.RestoreTx(ctx, q, id)
		out = a
		return e
	})
	return out, err
}

// RestoreTx clears removed_at on a soft-deleted attachment using an existing tenant transaction.
func (s *Service) RestoreTx(ctx context.Context, q *gen.Queries, id uuid.UUID) (Attachment, error) {
	row, err := q.RestoreAttachment(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Attachment{}, ErrNotFound
	}
	if err != nil {
		return Attachment{}, err
	}
	return toModel(row), nil
}

func toModel(r gen.Attachment) Attachment {
	var removedAt *time.Time
	if r.RemovedAt.Valid {
		t := r.RemovedAt.Time.UTC()
		removedAt = &t
	}
	return Attachment{
		ID:          r.ID,
		EntityType:  r.EntityType,
		EntityID:    r.EntityID,
		Scope:       r.Scope,
		Caption:     r.Caption,
		ContentType: r.ContentType,
		SizeBytes:   r.SizeBytes,
		Width:       int(r.Width),
		Height:      int(r.Height),
		CreatedAt:   r.CreatedAt.Time.UTC(),
		RemovedAt:   removedAt,
	}
}
