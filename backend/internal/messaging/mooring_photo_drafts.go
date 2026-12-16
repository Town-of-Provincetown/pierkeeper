package messaging

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/images"
)

const (
	MaxMooringMessagePhotos    = 50
	MaxMooringInlinePhotos     = 5
	MooringInlinePhotoSide     = 1200
	MooringInlinePhotoQuality  = 82
	MaxMooringPhotoBytes       = 20 << 20 // 20 MiB
	MaxMooringPhotoDrafts      = 200
	MaxMooringPhotosPerMooring = 1000
	MooringPhotoDraftTimeout   = 2 * time.Minute
	mooringPhotoDraftGrace     = 5 * time.Minute

	MooringPhotoSourceStaff  = "staff"
	MooringPhotoSourceHolder = "holder"

	MooringPhotoKindInspection = "inspection"
	MooringPhotoKindHardware   = "hardware"
	MooringPhotoKindMessage    = "message"
)

var (
	ErrMooringMessagePhoto       = errors.New("a photo cannot be attached to this mooring message")
	ErrTooManyMooringMsgPhotos   = errors.New("too many photos in one message")
	ErrMooringEmailUnavailable   = errors.New("email is not available for mooring messages")
	ErrMooringNoPhotoStore       = errors.New("photo storage is not configured")
	ErrMooringPhotoTooLarge      = errors.New("photo is too large")
	ErrMooringPhotoUnsupported   = errors.New("unsupported photo type")
	ErrMooringPhotoNotFound      = errors.New("mooring photo not found")
	ErrMooringPhotoDraftNotFound = errors.New("photo draft not found")
	ErrMooringPhotoDraftExpired  = errors.New("photo draft expired or cancelled")
	ErrMooringPhotoDraftConflict = errors.New("photo draft was consumed or belongs to different bytes")
	ErrMooringPhotoDraftQuota    = errors.New("too many unfinished photo uploads; try again later")
	ErrMooringTooManyPhotos      = errors.New("this mooring has reached its photo limit")
	ErrInvalidIdempotencyKey     = errors.New("invalid idempotency key")
)

var allowedMooringPhotoTypes = map[string]bool{
	"image/jpeg": true,
	"image/png":  true,
	"image/webp": true,
}

// MooringPhotoUpload carries the image bytes and MIME type for a private mooring draft.
type MooringPhotoUpload struct {
	ContentType string
	Data        []byte
}

// MooringPhotoDraft describes one private, uploader-bound mooring message attachment draft.
type MooringPhotoDraft struct {
	ID        uuid.UUID
	Ready     bool
	ExpiresAt time.Time
}

// MooringPhotoBlob identifies an authorized mooring photo object in storage.
type MooringPhotoBlob struct {
	ID              uuid.UUID
	MooringID       uuid.UUID
	Kind            string
	StorageKey      string
	ThumbStorageKey string
	ContentType     string
}

func cleanMooringPhotoContentType(ct string) string {
	ct = strings.ToLower(strings.TrimSpace(ct))
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}
	return ct
}

func mooringEmailKey(storageKey string) string { return storageKey + ".email.jpg" }

func mooringDraftSource(staff bool) string {
	if staff {
		return MooringPhotoSourceStaff
	}
	return MooringPhotoSourceHolder
}

func mooringDraftState(row gen.MooringPhotoDraft) (MooringPhotoDraft, error) {
	if row.CommittedAt.Valid {
		return MooringPhotoDraft{}, ErrMooringPhotoDraftConflict
	}
	if row.CancelledAt.Valid || !row.ExpiresAt.Time.After(time.Now()) {
		return MooringPhotoDraft{}, ErrMooringPhotoDraftExpired
	}
	return MooringPhotoDraft{ID: row.ID, Ready: row.ReadyAt.Valid, ExpiresAt: row.ExpiresAt.Time}, nil
}

// authorizeMooringDraftTargetTx verifies that the mooring is active in this municipality and,
// for a holder draft, that uploaderUserID is an active current holder of the mooring.
func authorizeMooringDraftTargetTx(ctx context.Context, q *gen.Queries, mooringID uuid.UUID, staff bool, uploaderUserID *uuid.UUID) error {
	if staff {
		m, err := q.GetMooringForThread(ctx, mooringID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && m.RemovedAt.Valid) {
			return ErrMooringNotFound
		}
		return err
	}
	if uploaderUserID == nil || *uploaderUserID == uuid.Nil {
		return ErrNotMooringHolder
	}
	if _, err := memberActiveForThread(ctx, q, *uploaderUserID); err != nil {
		return err
	}
	m, ok, err := isCurrentMooringHolderTx(ctx, q, mooringID, *uploaderUserID)
	if err != nil {
		return err
	}
	if m.RemovedAt.Valid {
		return ErrMooringNotFound
	}
	if !ok {
		return ErrNotMooringHolder
	}
	return nil
}

// StageMooringPhotoDraft stores a private, uploader-bound mooring message attachment draft.
// The server reserves private keys before it writes storage objects. Uncommitted drafts never
// appear in photo galleries or threads.
func (s *Service) StageMooringPhotoDraft(
	ctx context.Context,
	tid, mooringID, draftID uuid.UUID,
	staff bool,
	uploaderIdentityID uuid.UUID,
	uploaderUserID *uuid.UUID,
	upload MooringPhotoUpload,
) (MooringPhotoDraft, error) {
	if s.blob == nil {
		return MooringPhotoDraft{}, ErrMooringNoPhotoStore
	}
	ctx, cancel := context.WithTimeout(ctx, MooringPhotoDraftTimeout)
	defer cancel()
	if draftID == uuid.Nil || uploaderIdentityID == uuid.Nil {
		return MooringPhotoDraft{}, ErrMooringPhotoDraftNotFound
	}
	if err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		return authorizeMooringDraftTargetTx(ctx, q, mooringID, staff, uploaderUserID)
	}); err != nil {
		return MooringPhotoDraft{}, err
	}
	if len(upload.Data) == 0 {
		return MooringPhotoDraft{}, ErrMooringPhotoUnsupported
	}
	if int64(len(upload.Data)) > MaxMooringPhotoBytes {
		return MooringPhotoDraft{}, ErrMooringPhotoTooLarge
	}
	ct := cleanMooringPhotoContentType(upload.ContentType)
	if !allowedMooringPhotoTypes[ct] {
		return MooringPhotoDraft{}, ErrMooringPhotoUnsupported
	}
	thumb, err := images.Thumbnail(upload.Data, ct)
	if err != nil {
		if errors.Is(err, images.ErrTooManyPixels) {
			return MooringPhotoDraft{}, err
		}
		return MooringPhotoDraft{}, ErrMooringPhotoUnsupported
	}
	emailImg, emailResizeErr := images.Resize(upload.Data, ct, MooringInlinePhotoSide, MooringInlinePhotoQuality)
	if emailResizeErr != nil {
		slog.WarnContext(ctx, "messaging: mooring draft email rendition resize failed", "draft", draftID, "err", emailResizeErr)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(upload.Data))
	source := mooringDraftSource(staff)

	var row gen.MooringPhotoDraft
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if e := authorizeMooringDraftTargetTx(ctx, q, mooringID, staff, uploaderUserID); e != nil {
			return e
		}
		if e := q.LockMooringMessageWriter(ctx, "mooring-draft:"+tid.String()+":"+uploaderIdentityID.String()); e != nil {
			return e
		}
		var e error
		row, e = q.LockMooringPhotoDraftForUploader(ctx, gen.LockMooringPhotoDraftForUploaderParams{
			ID: draftID, MooringID: mooringID, UploaderIdentityID: uploaderIdentityID, Source: source,
		})
		if e == nil {
			if _, e = mooringDraftState(row); e != nil {
				return e
			}
			if row.ContentHash != digest {
				return ErrMooringPhotoDraftConflict
			}
			return nil
		}
		if !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		n, e := q.CountMooringPhotoDraftsForUploader(ctx, uploaderIdentityID)
		if e != nil {
			return e
		}
		if n >= MaxMooringPhotoDrafts {
			return ErrMooringPhotoDraftQuota
		}
		key := "mooring-photo-drafts/" + tid.String() + "/" + uploaderIdentityID.String() + "/" + draftID.String() + "/" + uuid.NewString()
		row, e = q.ReserveMooringPhotoDraft(ctx, gen.ReserveMooringPhotoDraftParams{
			ID: draftID, TenantID: tid, MooringID: mooringID,
			UploaderIdentityID: uploaderIdentityID, UploaderUserID: pgThreadUUID(uploaderUserID),
			Source: source, StorageKey: key, ThumbStorageKey: key + ".thumb.jpg",
			ContentHash: digest, ContentType: ct,
			SizeBytes: int64(len(upload.Data)), Width: int32(thumb.Width), Height: int32(thumb.Height),
		})
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrMooringPhotoDraftNotFound
		}
		return e
	})
	if err != nil {
		return MooringPhotoDraft{}, err
	}
	if row.ReadyAt.Valid {
		return mooringDraftState(row)
	}
	// Write blobs after reservation so expiry cleanup can recover an interrupted upload.
	if err = s.blob.Put(ctx, row.StorageKey, bytes.NewReader(upload.Data), int64(len(upload.Data))); err != nil {
		return MooringPhotoDraft{}, err
	}
	if err = s.blob.Put(ctx, row.ThumbStorageKey, bytes.NewReader(thumb.JPEG), int64(len(thumb.JPEG))); err != nil {
		return MooringPhotoDraft{}, err
	}
	if emailResizeErr == nil && len(emailImg.JPEG) > 0 {
		if e := s.blob.Put(ctx, mooringEmailKey(row.StorageKey), bytes.NewReader(emailImg.JPEG), int64(len(emailImg.JPEG))); e != nil {
			slog.WarnContext(ctx, "messaging: mooring draft email rendition upload failed", "draft", draftID, "err", e)
		}
	}
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		current, e := q.LockMooringPhotoDraftForUploader(ctx, gen.LockMooringPhotoDraftForUploaderParams{
			ID: draftID, MooringID: mooringID, UploaderIdentityID: uploaderIdentityID, Source: source,
		})
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrMooringPhotoDraftNotFound
		}
		if e != nil {
			return e
		}
		row = current
		if _, e = mooringDraftState(row); e != nil {
			return e
		}
		n, e := q.MarkMooringPhotoDraftReady(ctx, gen.MarkMooringPhotoDraftReadyParams{
			ID: draftID, UploaderIdentityID: uploaderIdentityID,
		})
		if e != nil {
			return e
		}
		if n != 1 {
			return ErrMooringPhotoDraftExpired
		}
		row.ReadyAt = pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}
		return nil
	})
	if err != nil {
		// Never delete blobs if the draft was already promoted into mooring_photos.
		if errors.Is(err, ErrMooringPhotoDraftExpired) && row.CancelledAt.Valid {
			cleanup, done := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer done()
			_ = s.deleteMooringPhotoDraftObjects(cleanup, row)
		}
		return MooringPhotoDraft{}, err
	}
	return mooringDraftState(row)
}

// GetMooringPhotoDraft reads the state of one private mooring photo draft for its uploader.
func (s *Service) GetMooringPhotoDraft(
	ctx context.Context,
	tid, mooringID, draftID uuid.UUID,
	staff bool,
	uploaderIdentityID uuid.UUID,
	uploaderUserID *uuid.UUID,
) (MooringPhotoDraft, error) {
	if draftID == uuid.Nil || uploaderIdentityID == uuid.Nil {
		return MooringPhotoDraft{}, ErrMooringPhotoDraftNotFound
	}
	var out MooringPhotoDraft
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if e := authorizeMooringDraftTargetTx(ctx, q, mooringID, staff, uploaderUserID); e != nil {
			return e
		}
		row, e := q.GetMooringPhotoDraftForUploader(ctx, gen.GetMooringPhotoDraftForUploaderParams{
			ID: draftID, MooringID: mooringID, UploaderIdentityID: uploaderIdentityID, Source: mooringDraftSource(staff),
		})
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrMooringPhotoDraftNotFound
		}
		if e != nil {
			return e
		}
		out, e = mooringDraftState(row)
		return e
	})
	return out, err
}

// DiscardMooringPhotoDraft cancels an unpublished mooring photo draft for its uploader and
// deletes its private blobs. Committed drafts are never deleted because their blobs belong
// to published mooring_photos rows.
func (s *Service) DiscardMooringPhotoDraft(
	ctx context.Context,
	tid, mooringID, draftID uuid.UUID,
	staff bool,
	uploaderIdentityID uuid.UUID,
	uploaderUserID *uuid.UUID,
) error {
	if draftID == uuid.Nil || uploaderIdentityID == uuid.Nil {
		return nil
	}
	source := mooringDraftSource(staff)
	var cancelled *gen.MooringPhotoDraft
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if e := q.LockMooringMessageWriter(ctx, "mooring-draft:"+tid.String()+":"+uploaderIdentityID.String()); e != nil {
			return e
		}
		row, e := q.LockMooringPhotoDraftForUploader(ctx, gen.LockMooringPhotoDraftForUploaderParams{
			ID: draftID, MooringID: mooringID, UploaderIdentityID: uploaderIdentityID, Source: source,
		})
		if errors.Is(e, pgx.ErrNoRows) {
			if e := authorizeMooringDraftTargetTx(ctx, q, mooringID, staff, uploaderUserID); e != nil {
				return nil
			}
			n, e := q.CountMooringPhotoDraftsForUploader(ctx, uploaderIdentityID)
			if e != nil {
				return e
			}
			if n >= MaxMooringPhotoDrafts {
				return nil
			}
			return q.InsertMooringPhotoDraftCancellation(ctx, gen.InsertMooringPhotoDraftCancellationParams{
				ID: draftID, TenantID: tid, MooringID: mooringID, UploaderIdentityID: uploaderIdentityID, Source: source,
			})
		}
		if e != nil {
			return e
		}
		if row.CommittedAt.Valid {
			return nil
		}
		row, e = q.CancelMooringPhotoDraft(ctx, gen.CancelMooringPhotoDraftParams{
			ID: draftID, UploaderIdentityID: uploaderIdentityID,
		})
		if e != nil {
			return e
		}
		cancelled = &row
		return nil
	})
	if err != nil {
		return err
	}
	if cancelled != nil {
		if e := s.deleteMooringPhotoDraftObjects(ctx, *cancelled); e != nil {
			slog.WarnContext(ctx, "messaging: mooring photo draft discard cleanup will retry", "draft", draftID, "err", e)
		}
	}
	return nil
}

func validMooringDraftStorageKeys(row gen.MooringPhotoDraft) bool {
	parts := strings.Split(row.StorageKey, "/")
	if len(parts) != 5 {
		return false
	}
	if parts[0] != "mooring-photo-drafts" || parts[1] != row.TenantID.String() || parts[3] != row.ID.String() {
		return false
	}
	if _, err := uuid.Parse(parts[2]); err != nil {
		return false
	}
	if parts[4] == "" || parts[4] == "." || parts[4] == ".." || strings.Contains(parts[4], "..") {
		return false
	}
	return row.ThumbStorageKey == row.StorageKey+".thumb.jpg"
}

func (s *Service) deleteMooringPhotoDraftObjects(ctx context.Context, row gen.MooringPhotoDraft) error {
	if row.StorageKey == "" && row.ThumbStorageKey == "" {
		return nil
	}
	if !validMooringDraftStorageKeys(row) {
		return ErrMooringPhotoDraftConflict
	}
	if s.blob == nil {
		return ErrMooringNoPhotoStore
	}
	for _, key := range []string{row.StorageKey, row.ThumbStorageKey, mooringEmailKey(row.StorageKey)} {
		if err := s.blob.Delete(ctx, key); err != nil {
			return err
		}
	}
	return nil
}

// promoteMooringPhotoDraftsTx promotes uploader-bound ready drafts into mooring_photos
// (kind = 'message') inside the message send transaction. Any error rolls back the
// transaction and leaves every draft private and uncommitted.
func (s *Service) promoteMooringPhotoDraftsTx(
	ctx context.Context,
	q *gen.Queries,
	tid, mooringID, uploaderIdentityID uuid.UUID,
	uploaderUserID *uuid.UUID,
	staff bool,
	ids []uuid.UUID,
) ([]uuid.UUID, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if uploaderIdentityID == uuid.Nil {
		return nil, ErrMooringPhotoDraftNotFound
	}
	if err := q.LockMooringMessageWriter(ctx, "mooring-draft-publish:"+tid.String()+":"+mooringID.String()); err != nil {
		return nil, err
	}
	rows, err := q.LockMooringPhotoDraftsToPromote(ctx, gen.LockMooringPhotoDraftsToPromoteParams{
		Ids: ids, MooringID: mooringID, UploaderIdentityID: uploaderIdentityID, Source: mooringDraftSource(staff),
	})
	if err != nil {
		return nil, err
	}
	if len(rows) != len(ids) {
		return nil, ErrMooringPhotoDraftNotFound
	}
	byID := make(map[uuid.UUID]gen.MooringPhotoDraft, len(rows))
	for _, row := range rows {
		state, e := mooringDraftState(row)
		if e != nil {
			return nil, e
		}
		if !state.Ready {
			return nil, ErrMooringPhotoDraftNotFound
		}
		byID[row.ID] = row
	}
	existingCount, err := q.CountMooringPhotos(ctx, mooringID)
	if err != nil {
		return nil, err
	}
	if existingCount+int64(len(ids)) > MaxMooringPhotosPerMooring {
		return nil, ErrMooringTooManyPhotos
	}
	out := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		row := byID[id]
		photo, err := q.InsertMooringPhoto(ctx, gen.InsertMooringPhotoParams{
			TenantID:           tid,
			MooringID:          mooringID,
			InspectionID:       pgtype.UUID{},
			Kind:               MooringPhotoKindMessage,
			UploaderIdentityID: pgThreadUUID(&uploaderIdentityID),
			UploaderUserID:     pgThreadUUID(uploaderUserID),
			StorageKey:         row.StorageKey,
			ThumbStorageKey:    row.ThumbStorageKey,
			ContentType:        row.ContentType,
			SizeBytes:          row.SizeBytes,
			Width:              row.Width,
			Height:             row.Height,
			Caption:            "",
		})
		if err != nil {
			return nil, err
		}
		changed, err := q.CommitMooringPhotoDraft(ctx, gen.CommitMooringPhotoDraftParams{
			ID: id, UploaderIdentityID: uploaderIdentityID,
		})
		if err != nil {
			return nil, err
		}
		if changed != 1 {
			return nil, ErrMooringPhotoDraftConflict
		}
		out = append(out, photo.ID)
	}
	return out, nil
}

// SweepMooringPhotoDrafts deletes expired, uncommitted mooring photo drafts and their blobs
// after the upload grace period. Committed drafts are never touched.
func (s *Service) SweepMooringPhotoDrafts(ctx context.Context, tid uuid.UUID, now time.Time) error {
	cutoff := pgtype.Timestamptz{Time: now.Add(-mooringPhotoDraftGrace), Valid: true}
	var firstErr error
	for {
		var batchRows int
		var deleted int
		err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
			rows, e := q.ListExpiredMooringPhotoDrafts(ctx, cutoff)
			if e != nil {
				return e
			}
			batchRows = len(rows)
			for _, row := range rows {
				if e := s.deleteMooringPhotoDraftObjects(ctx, row); e != nil {
					if firstErr == nil {
						firstErr = e
					}
					continue
				}
				if _, e := q.DeleteExpiredMooringPhotoDraft(ctx, gen.DeleteExpiredMooringPhotoDraftParams{
					ID: row.ID, Cutoff: cutoff,
				}); e != nil {
					return e
				}
				deleted++
			}
			return nil
		})
		if err != nil {
			return err
		}
		if batchRows < 100 || deleted == 0 || firstErr != nil {
			break
		}
	}
	return firstErr
}

// SweepAllMooringPhotoDrafts sweeps expired mooring photo drafts across every municipality.
func (s *Service) SweepAllMooringPhotoDrafts(ctx context.Context) {
	tenants, err := s.store.Queries().ListTenants(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "messaging: mooring photo draft sweep list tenants", "err", err)
		return
	}
	for _, tenant := range tenants {
		work, cancel := context.WithTimeout(ctx, 2*time.Minute)
		err := s.SweepMooringPhotoDrafts(work, tenant.ID, time.Now().UTC())
		cancel()
		if err != nil {
			slog.ErrorContext(ctx, "messaging: mooring photo draft sweep failed", "tenant", tenant.ID, "err", err)
		}
	}
}

// GetMooringMessagePhotoForAdmin resolves any active photo on mooringID in this municipality
// for Town Admin display.
func (s *Service) GetMooringMessagePhotoForAdmin(ctx context.Context, tid, mooringID, photoID uuid.UUID) (MooringPhotoBlob, error) {
	var out MooringPhotoBlob
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		row, e := q.GetMooringMessagePhotoForAdmin(ctx, gen.GetMooringMessagePhotoForAdminParams{
			ID: photoID, MooringID: mooringID,
		})
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrMooringPhotoNotFound
		}
		if e != nil {
			return e
		}
		out = MooringPhotoBlob{
			ID: row.ID, MooringID: row.MooringID, Kind: row.Kind,
			StorageKey: row.StorageKey, ThumbStorageKey: row.ThumbStorageKey, ContentType: row.ContentType,
		}
		return nil
	})
	return out, err
}

// GetMooringMessagePhotoForHolder resolves an active photo linked to a message inside
// (tenant_id, mooring_id, holder_user_id)'s own thread. Another holder receives ErrMooringPhotoNotFound.
func (s *Service) GetMooringMessagePhotoForHolder(ctx context.Context, tid, mooringID, holderUserID, photoID uuid.UUID) (MooringPhotoBlob, error) {
	var out MooringPhotoBlob
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		row, e := q.GetMooringMessagePhotoForHolder(ctx, gen.GetMooringMessagePhotoForHolderParams{
			ID: photoID, MooringID: mooringID, HolderUserID: holderUserID,
		})
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrMooringPhotoNotFound
		}
		if e != nil {
			return e
		}
		out = MooringPhotoBlob{
			ID: row.ID, MooringID: row.MooringID, Kind: row.Kind,
			StorageKey: row.StorageKey, ThumbStorageKey: row.ThumbStorageKey, ContentType: row.ContentType,
		}
		return nil
	})
	return out, err
}

// OpenMooringPhotoBlob opens the stored original or thumbnail stream for an authorized photo.
func (s *Service) OpenMooringPhotoBlob(ctx context.Context, p MooringPhotoBlob, size string) (io.ReadCloser, string, error) {
	if s.blob == nil {
		return nil, "", ErrMooringNoPhotoStore
	}
	key := p.StorageKey
	ct := p.ContentType
	if size == "thumb" {
		key = p.ThumbStorageKey
		ct = "image/jpeg"
	}
	rc, err := s.blob.Get(ctx, key)
	if err != nil {
		return nil, "", err
	}
	return rc, ct, nil
}
