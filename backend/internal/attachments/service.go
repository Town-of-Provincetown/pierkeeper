package attachments

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/images"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
)

const (
	EntityInventoryNode = "inventory_node"
	EntityLogEntry      = "log_entry"
	EntityIncident      = "incident"

	KindPhoto    = "photo"
	KindDocument = "document"
)

const (
	MaxImageBytes       = 20 << 20 // 20 MiB
	MaxFileBytes  int64 = 25 << 20 // 25 MiB
)

var (
	ErrNotFound     = errors.New("attachment not found")
	ErrNoStorage    = errors.New("attachment storage is not configured")
	ErrInvalidScope = errors.New("scope must be group, unit, or both")
	ErrInvalidImage = errors.New("upload a JPEG, PNG, or WebP image")
	ErrInvalidFile  = errors.New("upload a JPEG, PNG, WebP, PDF, plain text, or CSV file")
)

type Attachment struct {
	ID                    uuid.UUID
	EntityType            string
	EntityID              uuid.UUID
	Scope                 string
	Caption               string
	OriginalFilename      string
	Kind                  string
	ContentType           string
	SizeBytes             int64
	Width                 int
	Height                int
	CollectedByUserID     *uuid.UUID
	CollectedByIdentityID *uuid.UUID
	CollectedByName       string
	CollectedAt           *time.Time
	CollectedLocation     string
	EvidenceTag           string
	CreatedAt             time.Time
	RemovedAt             *time.Time
}

type UploadFileInput struct {
	EntityType            string
	EntityID              uuid.UUID
	Caption               string
	OriginalFilename      string
	DeclaredContentType   string
	UploaderIdentityID    uuid.UUID
	CollectedByUserID     *uuid.UUID
	CollectedByIdentityID *uuid.UUID
	CollectedByName       string
	CollectedAt           *time.Time
	CollectedLocation     string
	EvidenceTag           string
	Raw                   []byte
}

type StagedFile struct {
	Params gen.CreateEvidenceAttachmentParams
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

func hasBlockedExtension(filename string) bool {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(filename))) {
	case ".html", ".htm", ".svg", ".xhtml", ".xml", ".js", ".mjs":
		return true
	default:
		return false
	}
}

func detectEvidenceFile(raw []byte, filename, declaredCT string) (kind string, contentType string, thumb *images.Thumb, ok bool) {
	if len(raw) == 0 || int64(len(raw)) > MaxFileBytes || hasBlockedExtension(filename) {
		return "", "", nil, false
	}
	sniff := strings.ToLower(http.DetectContentType(raw))
	if i := strings.IndexByte(sniff, ';'); i >= 0 {
		sniff = strings.TrimSpace(sniff[:i])
	}
	if ct, isImg := allowedImageType(raw); isImg {
		t, err := images.Thumbnail(raw, ct)
		if err != nil {
			return "", "", nil, false
		}
		return KindPhoto, ct, &t, true
	}
	if bytes.HasPrefix(raw, []byte("%PDF-")) {
		return KindDocument, "application/pdf", nil, true
	}
	if sniff == "text/plain" && utf8.Valid(raw) && bytes.IndexByte(raw, 0) < 0 {
		decl := strings.ToLower(strings.TrimSpace(declaredCT))
		if i := strings.IndexByte(decl, ';'); i >= 0 {
			decl = strings.TrimSpace(decl[:i])
		}
		if decl == "text/html" || decl == "image/svg+xml" || decl == "application/xhtml+xml" {
			return "", "", nil, false
		}
		if strings.EqualFold(filepath.Ext(strings.TrimSpace(filename)), ".csv") || decl == "text/csv" {
			return KindDocument, "text/csv; charset=utf-8", nil, true
		}
		return KindDocument, "text/plain; charset=utf-8", nil, true
	}
	return "", "", nil, false
}

func cleanFilename(name, contentType string) string {
	base := strings.TrimSpace(filepath.Base(strings.ReplaceAll(name, "\\", "/")))
	base = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '"' {
			return -1
		}
		return r
	}, base)
	if base == "" || base == "." || base == ".." {
		switch {
		case strings.HasPrefix(contentType, "image/jpeg"):
			return "photo.jpg"
		case strings.HasPrefix(contentType, "image/png"):
			return "photo.png"
		case strings.HasPrefix(contentType, "image/webp"):
			return "photo.webp"
		case contentType == "application/pdf":
			return "document.pdf"
		case strings.HasPrefix(contentType, "text/csv"):
			return "notes.csv"
		default:
			return "attachment.txt"
		}
	}
	if len(base) > 160 {
		base = base[:160]
	}
	return base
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

// StageFile validates a photo or document and writes its object(s) to blob storage.
// The caller inserts the returned row inside a tenant transaction and runs cleanup on failure.
func (s *Service) StageFile(ctx context.Context, tenantID uuid.UUID, in UploadFileInput) (StagedFile, func(), error) {
	if s.blob == nil {
		return StagedFile{}, nil, ErrNoStorage
	}
	if strings.TrimSpace(in.EntityType) == "" || in.EntityID == uuid.Nil {
		return StagedFile{}, nil, ErrInvalidFile
	}
	kind, ct, thumb, ok := detectEvidenceFile(in.Raw, in.OriginalFilename, in.DeclaredContentType)
	if !ok {
		return StagedFile{}, nil, ErrInvalidFile
	}

	id := uuid.New()
	fullKey := fmt.Sprintf("attachments/%s/%s/%s/%s", tenantID, in.EntityType, in.EntityID, id)
	thumbKey := ""
	var width, height int32

	if err := s.blob.Put(ctx, fullKey, bytes.NewReader(in.Raw), int64(len(in.Raw))); err != nil {
		return StagedFile{}, nil, err
	}
	if thumb != nil {
		thumbKey = fullKey + "-thumb.jpg"
		if err := s.blob.Put(ctx, thumbKey, bytes.NewReader(thumb.JPEG), int64(len(thumb.JPEG))); err != nil {
			_ = s.blob.Delete(ctx, fullKey)
			return StagedFile{}, nil, err
		}
		width = int32(thumb.Width)
		height = int32(thumb.Height)
	}

	cleanup := func() {
		_ = s.blob.Delete(context.Background(), fullKey)
		if thumbKey != "" {
			_ = s.blob.Delete(context.Background(), thumbKey)
		}
	}

	var upID, colUserID, colIdentID pgtype.UUID
	if in.UploaderIdentityID != uuid.Nil {
		upID = pgtype.UUID{Bytes: in.UploaderIdentityID, Valid: true}
	}
	if in.CollectedByUserID != nil && *in.CollectedByUserID != uuid.Nil {
		colUserID = pgtype.UUID{Bytes: *in.CollectedByUserID, Valid: true}
	}
	if in.CollectedByIdentityID != nil && *in.CollectedByIdentityID != uuid.Nil {
		colIdentID = pgtype.UUID{Bytes: *in.CollectedByIdentityID, Valid: true}
	}
	var colAt pgtype.Timestamptz
	if in.CollectedAt != nil && !in.CollectedAt.IsZero() {
		colAt = pgtype.Timestamptz{Time: in.CollectedAt.UTC(), Valid: true}
	}

	return StagedFile{
		Params: gen.CreateEvidenceAttachmentParams{
			ID:                    id,
			TenantID:              tenantID,
			EntityType:            in.EntityType,
			EntityID:              in.EntityID,
			Scope:                 "both",
			Caption:               strings.TrimSpace(in.Caption),
			StorageKey:            fullKey,
			ThumbStorageKey:       thumbKey,
			ContentType:           ct,
			SizeBytes:             int64(len(in.Raw)),
			Width:                 width,
			Height:                height,
			UploadedByIdentityID:  upID,
			OriginalFilename:      cleanFilename(in.OriginalFilename, ct),
			Kind:                  kind,
			CollectedByUserID:     colUserID,
			CollectedByIdentityID: colIdentID,
			CollectedByName:       strings.TrimSpace(in.CollectedByName),
			CollectedAt:           colAt,
			CollectedLocation:     strings.TrimSpace(in.CollectedLocation),
			EvidenceTag:           strings.TrimSpace(in.EvidenceTag),
		},
	}, cleanup, nil
}

// CreateEvidenceTx inserts a staged evidence attachment row inside an active tenant transaction.
func (s *Service) CreateEvidenceTx(ctx context.Context, q *gen.Queries, staged StagedFile) (Attachment, error) {
	row, err := q.CreateEvidenceAttachment(ctx, staged.Params)
	if err != nil {
		return Attachment{}, err
	}
	return toModel(row), nil
}

// UploadFile validates, stores, and records an evidence photo or document for an entity.
func (s *Service) UploadFile(ctx context.Context, tenantID uuid.UUID, in UploadFileInput) (Attachment, error) {
	staged, cleanup, err := s.StageFile(ctx, tenantID, in)
	if err != nil {
		return Attachment{}, err
	}
	var row gen.Attachment
	err = s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		var e error
		row, e = q.CreateEvidenceAttachment(ctx, staged.Params)
		return e
	})
	if err != nil {
		cleanup()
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

func (s *Service) ListForEntities(ctx context.Context, tenantID uuid.UUID, entityType string, entityIDs []uuid.UUID) (map[uuid.UUID][]Attachment, error) {
	out := make(map[uuid.UUID][]Attachment)
	if len(entityIDs) == 0 {
		return out, nil
	}
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		rows, e := q.ListEvidenceAttachmentsForEntities(ctx, gen.ListEvidenceAttachmentsForEntitiesParams{
			EntityType: entityType,
			EntityIds:  entityIDs,
		})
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

func (s *Service) ListByIDs(ctx context.Context, tenantID uuid.UUID, ids []uuid.UUID) ([]Attachment, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var out []Attachment
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		rows, e := q.ListEvidenceAttachmentsByIDs(ctx, ids)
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

func (s *Service) GetFile(ctx context.Context, tenantID, id uuid.UUID, thumb bool) ([]byte, string, string, error) {
	if s.blob == nil {
		return nil, "", "", ErrNoStorage
	}
	var row gen.Attachment
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		var e error
		row, e = q.GetAttachment(ctx, id)
		return e
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", "", ErrNotFound
	}
	if err != nil {
		return nil, "", "", err
	}
	return s.ReadBlob(ctx, row.StorageKey, row.ThumbStorageKey, row.ContentType, row.OriginalFilename, thumb)
}

func (s *Service) ReadBlob(ctx context.Context, storageKey, thumbStorageKey, contentType, originalFilename string, thumb bool) ([]byte, string, string, error) {
	if s.blob == nil {
		return nil, "", "", ErrNoStorage
	}
	key := storageKey
	ct := contentType
	if thumb && thumbStorageKey != "" {
		key = thumbStorageKey
		ct = "image/jpeg"
	}
	rc, err := s.blob.Get(ctx, key)
	if err != nil {
		return nil, "", "", err
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	if err != nil {
		return nil, "", "", err
	}
	return b, ct, originalFilename, nil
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

func pgUUIDPtr(u pgtype.UUID) *uuid.UUID {
	if !u.Valid {
		return nil
	}
	id := uuid.UUID(u.Bytes)
	return &id
}

func toModel(r gen.Attachment) Attachment {
	var removedAt, collectedAt *time.Time
	if r.RemovedAt.Valid {
		t := r.RemovedAt.Time.UTC()
		removedAt = &t
	}
	if r.CollectedAt.Valid {
		t := r.CollectedAt.Time.UTC()
		collectedAt = &t
	}
	return Attachment{
		ID:                    r.ID,
		EntityType:            r.EntityType,
		EntityID:              r.EntityID,
		Scope:                 r.Scope,
		Caption:               r.Caption,
		OriginalFilename:      r.OriginalFilename,
		Kind:                  r.Kind,
		ContentType:           r.ContentType,
		SizeBytes:             r.SizeBytes,
		Width:                 int(r.Width),
		Height:                int(r.Height),
		CollectedByUserID:     pgUUIDPtr(r.CollectedByUserID),
		CollectedByIdentityID: pgUUIDPtr(r.CollectedByIdentityID),
		CollectedByName:       r.CollectedByName,
		CollectedAt:           collectedAt,
		CollectedLocation:     r.CollectedLocation,
		EvidenceTag:           r.EvidenceTag,
		CreatedAt:             r.CreatedAt.Time.UTC(),
		RemovedAt:             removedAt,
	}
}
