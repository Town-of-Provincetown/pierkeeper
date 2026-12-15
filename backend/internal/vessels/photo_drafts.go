package vessels

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/images"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"log/slog"
	"strings"
	"time"
)

const PhotoDraftUploadTimeout = 2 * time.Minute
const photoDraftCleanupGrace = 5 * time.Minute
const MaxPhotoDrafts = 200
const MaxDraftBatch = 50

var (
	ErrPhotoDraftNotFound = errors.New("photo draft not found")
	ErrPhotoDraftExpired  = errors.New("photo draft expired or cancelled")
	ErrPhotoDraftConflict = errors.New("photo draft was consumed or belongs to different bytes")
	ErrPhotoDraftQuota    = errors.New("too many unfinished photo uploads; try again later")
)

type PhotoDraft struct {
	ID        uuid.UUID
	Ready     bool
	ExpiresAt time.Time
}

func draftSource(staff bool) string {
	if staff {
		return SourceHarbormaster
	}
	return SourceOwner
}
func draftState(row gen.VesselPhotoDraft) (PhotoDraft, error) {
	if row.CommittedAt.Valid {
		return PhotoDraft{}, ErrPhotoDraftConflict
	}
	if row.CancelledAt.Valid || !row.ExpiresAt.Time.After(time.Now()) {
		return PhotoDraft{}, ErrPhotoDraftExpired
	}
	return PhotoDraft{ID: row.ID, Ready: row.ReadyAt.Valid, ExpiresAt: row.ExpiresAt.Time}, nil
}

// Owner drafts are private even without municipal usage. Sending retains its existing
// authorization. Staff always need the municipality's usage link. Message drafts forbid
// removed vessels; staff gallery drafts allow them.
func (s *Service) draftTarget(ctx context.Context, q *gen.Queries, identityID, vesselID uuid.UUID, staff, allowRemoved bool) (TenantVessel, error) {
	var v TenantVessel
	if staff {
		var err error
		v, err = s.tenantVessel(ctx, q, vesselID)
		if err != nil {
			return v, err
		}
	} else {
		row, err := q.GetVesselForTenant(ctx, vesselID)
		if errors.Is(err, pgx.ErrNoRows) {
			return v, ErrNotFound
		}
		if err != nil {
			return v, err
		}
		v = tenantVesselFromRow(row)
		if v.IdentityID == nil || *v.IdentityID != identityID {
			return v, ErrNotOwner
		}
	}
	if v.RemovedAt != nil && (!staff || !allowRemoved) {
		return v, ErrVesselRemovedOwner
	}
	return v, nil
}

// StagePhotoDraft stages one private message attachment.
func (s *Service) StagePhotoDraft(ctx context.Context, tid, identityID, vesselID, draftID uuid.UUID, staff bool, actor Actor, upload PhotoUpload) (PhotoDraft, error) {
	return s.stagePhotoDraft(ctx, tid, identityID, identityID, vesselID, draftID, staff, false, actor, upload)
}

// StagePhotoDraftWithUploader stages one private message attachment where ownerIdentityID authorizes
// vessel ownership (!staff) and uploaderIdentityID records who uploaded the draft.
func (s *Service) StagePhotoDraftWithUploader(ctx context.Context, tid, ownerIdentityID, uploaderIdentityID, vesselID, draftID uuid.UUID, staff bool, actor Actor, upload PhotoUpload) (PhotoDraft, error) {
	return s.stagePhotoDraft(ctx, tid, ownerIdentityID, uploaderIdentityID, vesselID, draftID, staff, false, actor, upload)
}

// StageGalleryPhotoDraft stages one private staff gallery photo draft (allows removed vessels).
func (s *Service) StageGalleryPhotoDraft(ctx context.Context, tid, identityID, vesselID, draftID uuid.UUID, actor Actor, upload PhotoUpload) (PhotoDraft, error) {
	return s.stagePhotoDraft(ctx, tid, identityID, identityID, vesselID, draftID, true, true, actor, upload)
}

// Reserve private keys before storing bytes. Cancellation blocks late requests, and
// the digest makes retries immutable. No photo, feed entry or notification exists yet.
func (s *Service) stagePhotoDraft(ctx context.Context, tid, ownerIdentityID, uploaderIdentityID, vesselID, draftID uuid.UUID, staff, allowRemoved bool, actor Actor, upload PhotoUpload) (PhotoDraft, error) {
	if s.blob == nil {
		return PhotoDraft{}, ErrNoPhotoStore
	}
	ctx, cancel := context.WithTimeout(ctx, PhotoDraftUploadTimeout)
	defer cancel()
	if draftID == uuid.Nil || uploaderIdentityID == uuid.Nil || (!staff && ownerIdentityID == uuid.Nil) {
		return PhotoDraft{}, ErrPhotoDraftNotFound
	}
	if err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		_, err := s.draftTarget(ctx, q, ownerIdentityID, vesselID, staff, allowRemoved)
		return err
	}); err != nil {
		return PhotoDraft{}, err
	}
	if err := checkUpload(upload); err != nil {
		return PhotoDraft{}, err
	}
	if len(upload.Data) == 0 {
		return PhotoDraft{}, ErrPhotoUnsupported
	}
	ct := cleanContentType(upload.ContentType)
	thumb, err := images.Thumbnail(upload.Data, ct)
	if err != nil {
		if errors.Is(err, images.ErrTooManyPixels) {
			return PhotoDraft{}, err
		}
		return PhotoDraft{}, ErrPhotoUnsupported
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(upload.Data))
	var row gen.VesselPhotoDraft
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if _, e := s.draftTarget(ctx, q, ownerIdentityID, vesselID, staff, allowRemoved); e != nil {
			return e
		}
		if e := q.LockVesselPhotoDraftWriter(ctx, tid.String()+":"+uploaderIdentityID.String()); e != nil {
			return e
		}
		var e error
		row, e = q.LockVesselPhotoDraftForUploader(ctx, gen.LockVesselPhotoDraftForUploaderParams{ID: draftID, VesselID: vesselID, UploaderIdentityID: uploaderIdentityID, Source: draftSource(staff)})
		if e == nil {
			if _, e = draftState(row); e != nil {
				return e
			}
			if row.ContentHash != digest {
				return ErrPhotoDraftConflict
			}
			return nil
		}
		if !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		n, e := q.CountVesselPhotoDraftsForUploader(ctx, uploaderIdentityID)
		if e != nil {
			return e
		}
		if n >= MaxPhotoDrafts {
			return ErrPhotoDraftQuota
		}
		key := "vessel-photo-drafts/" + tid.String() + "/" + uploaderIdentityID.String() + "/" + draftID.String() + "/" + uuid.NewString()
		row, e = q.ReserveVesselPhotoDraft(ctx, gen.ReserveVesselPhotoDraftParams{ID: draftID, TenantID: tid, VesselID: vesselID, UploaderIdentityID: uploaderIdentityID, UploaderUserID: toPgUUID(actor.UserID), Source: draftSource(staff), StorageKey: key, ThumbStorageKey: key + ".thumb.jpg", ContentHash: digest, ContentType: ct, SizeBytes: int64(len(upload.Data)), Width: int32(thumb.Width), Height: int32(thumb.Height)})
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrPhotoDraftNotFound
		}
		return e
	})
	if err != nil {
		return PhotoDraft{}, err
	}
	if row.ReadyAt.Valid {
		return draftState(row)
	}
	// The durable reservation lets expiry cleanup recover an interrupted storage request.
	if err = s.blob.Put(ctx, row.StorageKey, bytes.NewReader(upload.Data), int64(len(upload.Data))); err != nil {
		return PhotoDraft{}, err
	}
	if err = s.blob.Put(ctx, row.ThumbStorageKey, bytes.NewReader(thumb.JPEG), int64(len(thumb.JPEG))); err != nil {
		return PhotoDraft{}, err
	}
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		current, e := q.LockVesselPhotoDraftForUploader(ctx, gen.LockVesselPhotoDraftForUploaderParams{ID: draftID, VesselID: vesselID, UploaderIdentityID: uploaderIdentityID, Source: draftSource(staff)})
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrPhotoDraftNotFound
		}
		if e != nil {
			return e
		}
		row = current
		if _, e = draftState(row); e != nil {
			return e
		}
		n, e := q.MarkVesselPhotoDraftReady(ctx, gen.MarkVesselPhotoDraftReadyParams{ID: draftID, UploaderIdentityID: uploaderIdentityID})
		if e != nil {
			return e
		}
		if n != 1 {
			return ErrPhotoDraftExpired
		}
		row.ReadyAt = pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}
		return nil
	})
	if err != nil {
		// A consumed row can reference published objects. Never delete those after a late upload.
		if errors.Is(err, ErrPhotoDraftExpired) && row.CancelledAt.Valid {
			cleanup, done := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer done()
			_ = s.deletePhotoDraftObjects(cleanup, row)
		}
		return PhotoDraft{}, err
	}
	return draftState(row)
}

func (s *Service) GetPhotoDraft(ctx context.Context, tid, identityID, vesselID, draftID uuid.UUID, staff bool) (PhotoDraft, error) {
	return s.getPhotoDraft(ctx, tid, identityID, identityID, vesselID, draftID, staff, false)
}

func (s *Service) GetPhotoDraftWithUploader(ctx context.Context, tid, ownerIdentityID, uploaderIdentityID, vesselID, draftID uuid.UUID, staff bool) (PhotoDraft, error) {
	return s.getPhotoDraft(ctx, tid, ownerIdentityID, uploaderIdentityID, vesselID, draftID, staff, false)
}

func (s *Service) GetGalleryPhotoDraft(ctx context.Context, tid, identityID, vesselID, draftID uuid.UUID) (PhotoDraft, error) {
	return s.getPhotoDraft(ctx, tid, identityID, identityID, vesselID, draftID, true, true)
}

func (s *Service) getPhotoDraft(ctx context.Context, tid, ownerIdentityID, uploaderIdentityID, vesselID, draftID uuid.UUID, staff, allowRemoved bool) (PhotoDraft, error) {
	var out PhotoDraft
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if _, e := s.draftTarget(ctx, q, ownerIdentityID, vesselID, staff, allowRemoved); e != nil {
			return e
		}
		row, e := q.GetVesselPhotoDraftForUploader(ctx, gen.GetVesselPhotoDraftForUploaderParams{ID: draftID, VesselID: vesselID, UploaderIdentityID: uploaderIdentityID, Source: draftSource(staff)})
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrPhotoDraftNotFound
		}
		if e != nil {
			return e
		}
		out, e = draftState(row)
		return e
	})
	return out, err
}

// Cancel only this uploader's unpublished data. Consumed markers prevent late cleanup
// from deleting published objects. A marker also blocks cancel-before-reserve races.
func (s *Service) DiscardPhotoDraft(ctx context.Context, tid, identityID, vesselID, draftID uuid.UUID, staff bool) error {
	return s.discardPhotoDraft(ctx, tid, identityID, identityID, vesselID, draftID, staff, false)
}

func (s *Service) DiscardPhotoDraftWithUploader(ctx context.Context, tid, ownerIdentityID, uploaderIdentityID, vesselID, draftID uuid.UUID, staff bool) error {
	return s.discardPhotoDraft(ctx, tid, ownerIdentityID, uploaderIdentityID, vesselID, draftID, staff, false)
}

func (s *Service) DiscardGalleryPhotoDraft(ctx context.Context, tid, identityID, vesselID, draftID uuid.UUID) error {
	return s.discardPhotoDraft(ctx, tid, identityID, identityID, vesselID, draftID, true, true)
}

func (s *Service) discardPhotoDraft(ctx context.Context, tid, ownerIdentityID, uploaderIdentityID, vesselID, draftID uuid.UUID, staff, allowRemoved bool) error {
	var cancelled *gen.VesselPhotoDraft
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if e := q.LockVesselPhotoDraftWriter(ctx, tid.String()+":"+uploaderIdentityID.String()); e != nil {
			return e
		}
		row, e := q.LockVesselPhotoDraftForUploader(ctx, gen.LockVesselPhotoDraftForUploaderParams{ID: draftID, VesselID: vesselID, UploaderIdentityID: uploaderIdentityID, Source: draftSource(staff)})
		if errors.Is(e, pgx.ErrNoRows) {
			if _, e = s.draftTarget(ctx, q, ownerIdentityID, vesselID, staff, allowRemoved); e != nil {
				return nil
			}
			n, e := q.CountVesselPhotoDraftsForUploader(ctx, uploaderIdentityID)
			if e != nil {
				return e
			}
			if n >= MaxPhotoDrafts {
				return nil
			}
			return q.InsertVesselPhotoDraftCancellation(ctx, gen.InsertVesselPhotoDraftCancellationParams{ID: draftID, TenantID: tid, VesselID: vesselID, UploaderIdentityID: uploaderIdentityID, Source: draftSource(staff)})
		}
		if e != nil {
			return e
		}
		if row.CommittedAt.Valid {
			return nil
		}
		row, e = q.CancelVesselPhotoDraft(ctx, gen.CancelVesselPhotoDraftParams{ID: draftID, UploaderIdentityID: uploaderIdentityID})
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
		if e := s.deletePhotoDraftObjects(ctx, *cancelled); e != nil {
			slog.Warn("photo draft discard: cleanup will retry", "draft", draftID, "err", e)
		}
	}
	return nil
}

func (s *Service) deletePhotoDraftObjects(ctx context.Context, row gen.VesselPhotoDraft) error {
	if row.StorageKey == "" && row.ThumbStorageKey == "" {
		return nil
	}
	prefix := "vessel-photo-drafts/" + row.TenantID.String() + "/" + row.UploaderIdentityID.String() + "/" + row.ID.String() + "/"
	if !strings.HasPrefix(row.StorageKey, prefix) || row.ThumbStorageKey != row.StorageKey+".thumb.jpg" {
		return ErrPhotoDraftConflict
	}
	if s.blob == nil {
		return ErrNoPhotoStore
	}
	for _, key := range []string{row.StorageKey, row.ThumbStorageKey, emailKey(row.StorageKey)} {
		if err := s.blob.Delete(ctx, key); err != nil {
			return err
		}
	}
	return nil
}

// Publish within the message transaction. Rollback restores every draft. The caller keeps
// the existing photo visibility, message, sharing, audit and notification rules.
func (s *Service) promotePhotoDraftsTx(ctx context.Context, q *gen.Queries, tid, identityID uuid.UUID, v TenantVessel, staff bool, actor Actor, ids []uuid.UUID) ([]uuid.UUID, error) {
	return s.promotePhotoDraftsWithOptionsTx(ctx, q, tid, identityID, v, staff, actor, ids, !staff, "")
}

func (s *Service) promotePhotoDraftsWithOptionsTx(ctx context.Context, q *gen.Queries, tid, identityID uuid.UUID, v TenantVessel, staff bool, actor Actor, ids []uuid.UUID, shared bool, caption string) ([]uuid.UUID, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if identityID == uuid.Nil {
		return nil, ErrPhotoDraftNotFound
	}
	if e := q.LockVesselPhotoDraftWriter(ctx, "publish:"+v.ID.String()); e != nil {
		return nil, e
	}
	rows, err := q.LockVesselPhotoDraftsToPromote(ctx, gen.LockVesselPhotoDraftsToPromoteParams{Ids: ids, VesselID: v.ID, UploaderIdentityID: identityID, Source: draftSource(staff)})
	if err != nil {
		return nil, err
	}
	if len(rows) != len(ids) {
		return nil, ErrPhotoDraftNotFound
	}
	byID := make(map[uuid.UUID]gen.VesselPhotoDraft, len(rows))
	for _, row := range rows {
		state, e := draftState(row)
		if e != nil || !state.Ready {
			return nil, ErrPhotoDraftNotFound
		}
		byID[row.ID] = row
	}
	tenant := pgtype.UUID{}
	if staff {
		tenant = pgUUID(tid)
	}
	n, err := q.CountVesselPhotos(ctx, gen.CountVesselPhotosParams{VesselID: v.ID, Source: draftSource(staff), TenantID: tenant})
	if err != nil {
		return nil, err
	}
	if n+int64(len(ids)) > MaxPhotosPerSource {
		return nil, ErrTooManyPhotos
	}
	out := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		row := byID[id]
		photoID := uuid.New()
		_, err := q.InsertVesselPhoto(ctx, gen.InsertVesselPhotoParams{ID: photoID, VesselID: v.ID, Source: row.Source, TenantID: tenant, UploaderIdentityID: pgUUID(identityID), UploaderUserID: toPgUUID(actor.UserID), SharedWithOwner: shared, StorageKey: row.StorageKey, ThumbStorageKey: row.ThumbStorageKey, ContentType: row.ContentType, SizeBytes: row.SizeBytes, Width: row.Width, Height: row.Height, Caption: caption})
		if err != nil {
			return nil, err
		}
		changed, err := q.CommitVesselPhotoDraft(ctx, gen.CommitVesselPhotoDraftParams{ID: id, UploaderIdentityID: identityID})
		if err != nil {
			return nil, err
		}
		if changed != 1 {
			return nil, ErrPhotoDraftNotFound
		}
		out = append(out, photoID)
	}
	return out, nil
}

// GalleryDraftCommit holds the staged drafts and metadata for one staff gallery commit.
type GalleryDraftCommit struct {
	DraftIDs []uuid.UUID
	Caption  string
	Shared   bool
}

// CommitPhotoDraftsForTenant promotes 1..MaxDraftBatch staged harbormaster drafts into the
// vessel gallery in ONE tenant transaction: one audit row, one feed row, and when shared, ONE
// system entry and at most ONE owner email.
func (s *Service) CommitPhotoDraftsForTenant(ctx context.Context, tid, identityID uuid.UUID, actor Actor, vesselID uuid.UUID, in GalleryDraftCommit) ([]Photo, error) {
	if len(in.DraftIDs) == 0 {
		return nil, ErrNoBatchPhotos
	}
	if len(in.DraftIDs) > MaxDraftBatch {
		return nil, ErrTooManyDraftBatch
	}
	draftIDs := cleanPhotoIDs(in.DraftIDs)
	if len(draftIDs) == 0 {
		return nil, ErrPhotoDraftNotFound
	}
	caption := strings.TrimSpace(in.Caption)
	if len([]rune(caption)) > MaxCaptionLen {
		return nil, ErrCaptionTooLong
	}
	var out []Photo
	var pending *pendingEmail
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		v, e := s.tenantVessel(ctx, q, vesselID)
		if e != nil {
			return e
		}
		if v.IdentityID == nil && in.Shared {
			return ErrOwnerUnknown
		}
		ids, e := s.promotePhotoDraftsWithOptionsTx(ctx, q, tid, identityID, v, true, actor, draftIDs, in.Shared, caption)
		if e != nil {
			return e
		}
		detail := map[string]any{"vesselId": vesselID, "vesselName": v.Name, "photoIds": ids, "count": len(ids), "shared": in.Shared, "caption": caption}
		if e := s.auditVessel(ctx, q, tid, actor, v, "vessel.photo.add", "vessel.photo_added", photosAddedSentence(v.Name, len(ids), in.Shared), detail); e != nil {
			return e
		}
		if in.Shared {
			if pending, e = s.systemPhotosShared(ctx, q, tid, actor, v, ids); e != nil {
				return e
			}
		}
		out, e = messagePhotosTx(ctx, q, ViewerTenant(tid), v, ids, func(Photo) bool { return true })
		return e
	})
	if err != nil {
		return nil, err
	}
	s.sendOwnerEmail(ctx, tid, pending)
	return out, nil
}

func (s *Service) SweepPhotoDrafts(ctx context.Context, tid uuid.UUID, now time.Time) error {
	// The grace exceeds the maximum upload duration, so a late write cannot outlive its reservation.
	cutoff := pgtype.Timestamptz{Time: now.Add(-photoDraftCleanupGrace), Valid: true}
	var firstErr error
	for {
		var batchRows int
		var deleted int
		err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
			rows, err := q.ListExpiredVesselPhotoDrafts(ctx, cutoff)
			if err != nil {
				return err
			}
			batchRows = len(rows)
			for _, row := range rows {
				if err := s.deletePhotoDraftObjects(ctx, row); err != nil {
					if firstErr == nil {
						firstErr = err
					}
					continue
				}
				if _, err := q.DeleteExpiredVesselPhotoDraft(ctx, gen.DeleteExpiredVesselPhotoDraftParams{ID: row.ID, Cutoff: cutoff}); err != nil {
					return err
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

func (s *Service) SweepAllPhotoDrafts(ctx context.Context) {
	tenants, err := s.store.Queries().ListTenants(ctx)
	if err != nil {
		slog.Error("photo draft sweep: list tenants", "err", err)
		return
	}
	for _, tenant := range tenants {
		work, cancel := context.WithTimeout(ctx, 2*time.Minute)
		err := s.SweepPhotoDrafts(work, tenant.ID, time.Now().UTC())
		cancel()
		if err != nil {
			slog.Error("photo draft sweep", "tenant", tenant.ID, "err", err)
		}
	}
}
