package vessels_test

import (
	"context"
	"errors"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/config"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"io"
	"os"
	"sync"
	"testing"
	"time"
)

type draftBlob struct {
	storage.Store
	mu               sync.Mutex
	puts             int
	failAt           int
	failDelete       bool
	entered, release chan struct{}
}

func (b *draftBlob) Put(ctx context.Context, key string, r io.Reader, size int64) error {
	b.mu.Lock()
	b.puts++
	n := b.puts
	fail := b.failAt == n
	gate := b.entered != nil && n == 1
	b.mu.Unlock()
	if gate {
		close(b.entered)
		<-b.release
	}
	if fail {
		return errors.New("storage refused this upload")
	}
	return b.Store.Put(ctx, key, r, size)
}
func (b *draftBlob) Delete(ctx context.Context, key string) error {
	if b.failDelete {
		return errors.New("storage cleanup unavailable")
	}
	return b.Store.Delete(ctx, key)
}
func newDraftBlob(t *testing.T) *draftBlob {
	t.Helper()
	blob, err := storage.New(config.Config{StagingDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	return &draftBlob{Store: blob}
}

func TestPhotoDraftPrivacyAndAtomicPublication(t *testing.T) {
	ctx, store, pool, tid, owner, other := setup(t)
	blob := newDraftBlob(t)
	svc := vessels.NewService(store).SetBlob(blob)
	vid, err := svc.Create(ctx, owner, tid, vessels.VesselWrite{VesselTypeID: typeIDBySlug(ctx, t, store, tid, "kayak"), Name: "Draft vessel", LengthFt: 12})
	if err != nil {
		t.Fatal(err)
	}
	useVessel(ctx, t, pool, tid, owner, vid, 1)
	member := seedAdmin(ctx, t, pool, tid, "draft-admin@example.test")
	var adminID uuid.UUID
	if err := pool.QueryRow(ctx, "SELECT identity_id FROM users WHERE id=$1", member).Scan(&adminID); err != nil {
		t.Fatal(err)
	}
	actor := vessels.Actor{UserID: &member, Email: "draft-admin@example.test"}
	upload := vessels.PhotoUpload{ContentType: "image/png", Data: pngBytes(t, 8, 8)}
	ownerDraft, staffDraft := uuid.New(), uuid.New()
	for _, item := range []struct {
		id, identity uuid.UUID
		staff        bool
		actor        vessels.Actor
	}{{ownerDraft, owner, false, vessels.Actor{}}, {staffDraft, adminID, true, actor}} {
		draft, err := svc.StagePhotoDraft(ctx, tid, item.identity, vid, item.id, item.staff, item.actor, upload)
		if err != nil || !draft.Ready || draft.ID != item.id {
			t.Fatalf("stage=%+v %v", draft, err)
		}
	}
	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM vessel_photos WHERE vessel_id=$1", vid).Scan(&count); err != nil || count != 0 {
		t.Fatalf("draft published photos: %d %v", count, err)
	}
	own, _ := svc.ListPhotos(ctx, owner, vid)
	if len(own) != 0 {
		t.Fatal("owner draft escaped into gallery")
	}
	timeline, err := svc.Timeline(ctx, tid, vessels.ChatStaff(&member), vid)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range timeline {
		if len(entry.Photos) > 0 || entry.Message != nil {
			t.Fatal("draft escaped into timeline")
		}
	}
	if _, err := svc.GetPhoto(ctx, vessels.ViewerOwner(), vid, ownerDraft); !errors.Is(err, vessels.ErrPhotoNotFound) {
		t.Fatalf("draft image leaked: %v", err)
	}
	if _, err := svc.GetPhotoDraft(ctx, tid, other, vid, ownerDraft, true); !errors.Is(err, vessels.ErrPhotoDraftNotFound) {
		t.Fatalf("other uploader read: %v", err)
	}
	if err := svc.DiscardPhotoDraft(ctx, tid, other, vid, ownerDraft, true); err != nil {
		t.Fatal(err)
	}
	if draft, err := svc.GetPhotoDraft(ctx, tid, owner, vid, ownerDraft, false); err != nil || !draft.Ready {
		t.Fatalf("other uploader cancelled draft: %v", err)
	}
	if _, err := svc.ReplyFromOwnerWithDrafts(ctx, tid, owner, vid, "", nil, []uuid.UUID{ownerDraft, uuid.New()}); err == nil {
		t.Fatal("mixed foreign draft accepted")
	}
	if _, err := svc.ReplyFromOwnerWithDrafts(ctx, tid, owner, vid, "", []uuid.UUID{uuid.New()}, []uuid.UUID{ownerDraft}); err == nil {
		t.Fatal("bad legacy photo accepted")
	}
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM vessel_photos WHERE vessel_id=$1", vid).Scan(&count); err != nil || count != 0 {
		t.Fatal("failed send partially promoted drafts", count, err)
	}
	ownerMessage, err := svc.ReplyFromOwnerWithDrafts(ctx, tid, owner, vid, "Owner photo", nil, []uuid.UUID{ownerDraft})
	if err != nil || len(ownerMessage.Photos) != 1 {
		t.Fatalf("publish owner: %+v %v", ownerMessage, err)
	}
	no := false
	staffMessage, err := svc.SendFromStaffWithDrafts(ctx, tid, actor, vid, "Staff photo", nil, false, &no, adminID, []uuid.UUID{staffDraft})
	if err != nil || len(staffMessage.Photos) != 1 || !staffMessage.Photos[0].SharedWithOwner {
		t.Fatalf("publish staff: %+v %v", staffMessage, err)
	}
	if _, err := svc.GetPhotoDraft(ctx, tid, owner, vid, ownerDraft, false); !errors.Is(err, vessels.ErrPhotoDraftConflict) {
		t.Fatalf("consumed draft reused: %v", err)
	}
	if err := svc.DiscardPhotoDraft(ctx, tid, owner, vid, ownerDraft, false); err != nil {
		t.Fatal(err)
	}
	if err := svc.SweepPhotoDrafts(ctx, tid, time.Now().Add(48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, p := range []vessels.Photo{ownerMessage.Photos[0], staffMessage.Photos[0]} {
		rc, _, err := svc.OpenPhoto(ctx, p, "full")
		if err != nil {
			t.Fatalf("cleanup deleted published photo: %v", err)
		}
		data, _ := io.ReadAll(rc)
		rc.Close()
		if len(data) != len(upload.Data) {
			t.Fatal("published bytes changed")
		}
	}
	if _, err := svc.ReplyFromOwnerWithDrafts(ctx, tid, owner, vid, "again", nil, []uuid.UUID{ownerDraft}); err == nil {
		t.Fatal("consumed draft sent twice")
	}
}

func TestPhotoDraftRetryCancellationAndExpiry(t *testing.T) {
	ctx, store, pool, tid, owner, _ := setup(t)
	blob := newDraftBlob(t)
	svc := vessels.NewService(store).SetBlob(blob)
	vid, err := svc.Create(ctx, owner, tid, vessels.VesselWrite{VesselTypeID: typeIDBySlug(ctx, t, store, tid, "kayak"), Name: "Retry draft", LengthFt: 12})
	if err != nil {
		t.Fatal(err)
	}
	upload := vessels.PhotoUpload{ContentType: "image/png", Data: pngBytes(t, 8, 8)}
	id := uuid.New()
	if _, err := svc.StagePhotoDraft(ctx, tid, owner, vid, id, false, vessels.Actor{}, upload); err != nil {
		t.Fatal(err)
	}
	puts := blob.puts
	if _, err := svc.StagePhotoDraft(ctx, tid, owner, vid, id, false, vessels.Actor{}, upload); err != nil || blob.puts != puts {
		t.Fatal("ready retry stored duplicate objects", err)
	}
	changed := upload
	changed.Data = append(append([]byte{}, upload.Data...), byte(1))
	if _, err := svc.StagePhotoDraft(ctx, tid, owner, vid, id, false, vessels.Actor{}, changed); !errors.Is(err, vessels.ErrPhotoDraftConflict) {
		t.Fatalf("changed bytes accepted: %v", err)
	}
	blob.failDelete = true
	if err := svc.DiscardPhotoDraft(ctx, tid, owner, vid, id, false); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.StagePhotoDraft(ctx, tid, owner, vid, id, false, vessels.Actor{}, upload); !errors.Is(err, vessels.ErrPhotoDraftExpired) {
		t.Fatalf("cancelled upload resurrected: %v", err)
	}
	future := time.Now().Add(20 * time.Minute)
	if err := svc.SweepPhotoDrafts(ctx, tid, future); err == nil {
		t.Fatal("cleanup failure lost retry metadata")
	}
	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM vessel_photo_drafts WHERE id=$1", id).Scan(&count); err != nil || count != 1 {
		t.Fatal("cleanup metadata lost", count, err)
	}
	blob.failDelete = false
	if err := svc.SweepPhotoDrafts(ctx, tid, future); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM vessel_photo_drafts WHERE id=$1", id).Scan(&count); err != nil || count != 0 {
		t.Fatal("expired draft survived", count, err)
	}
	before := uuid.New()
	if err := svc.DiscardPhotoDraft(ctx, tid, owner, vid, before, false); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.StagePhotoDraft(ctx, tid, owner, vid, before, false, vessels.Actor{}, upload); !errors.Is(err, vessels.ErrPhotoDraftExpired) {
		t.Fatalf("cancel-before-reserve resurrected: %v", err)
	}
	retry := uuid.New()
	blob.failAt = blob.puts + 2
	if _, err := svc.StagePhotoDraft(ctx, tid, owner, vid, retry, false, vessels.Actor{}, upload); err == nil {
		t.Fatal("storage failure hidden")
	}
	if draft, err := svc.GetPhotoDraft(ctx, tid, owner, vid, retry, false); err != nil || draft.Ready {
		t.Fatal("failed storage marked ready", draft, err)
	}
	blob.failAt = 0
	if draft, err := svc.StagePhotoDraft(ctx, tid, owner, vid, retry, false, vessels.Actor{}, upload); err != nil || !draft.Ready {
		t.Fatal("retry failed", draft, err)
	}
}

func TestPhotoDraftLateUploadCannotResurrectCancellation(t *testing.T) {
	ctx, store, pool, tid, owner, _ := setup(t)
	dir := t.TempDir()
	base, err := storage.New(config.Config{StagingDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	blob := &draftBlob{Store: base, entered: make(chan struct{}), release: make(chan struct{})}
	svc := vessels.NewService(store).SetBlob(blob)
	vid, err := svc.Create(ctx, owner, tid, vessels.VesselWrite{VesselTypeID: typeIDBySlug(ctx, t, store, tid, "kayak"), Name: "Late draft", LengthFt: 12})
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.New()
	finished := make(chan error, 1)
	upload := vessels.PhotoUpload{ContentType: "image/png", Data: pngBytes(t, 8, 8)}
	go func() {
		_, err := svc.StagePhotoDraft(ctx, tid, owner, vid, id, false, vessels.Actor{}, upload)
		finished <- err
	}()
	select {
	case <-blob.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("upload never reached storage")
	}
	if err := svc.DiscardPhotoDraft(ctx, tid, owner, vid, id, false); err != nil {
		t.Fatal(err)
	}
	close(blob.release)
	if err := <-finished; !errors.Is(err, vessels.ErrPhotoDraftExpired) {
		t.Fatalf("late upload restored draft: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatal("late objects not cleaned", len(entries), err)
	}
	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM vessel_photos WHERE vessel_id=$1", vid).Scan(&count); err != nil || count != 0 {
		t.Fatal("cancelled upload published", count, err)
	}
}

func TestPhotoDraftTenantIsolationAndValidation(t *testing.T) {
	ctx, store, pool, tid, owner, other := setup(t)
	svc := vessels.NewService(store).SetBlob(newDraftBlob(t))
	vid, err := svc.Create(ctx, owner, tid, vessels.VesselWrite{VesselTypeID: typeIDBySlug(ctx, t, store, tid, "kayak"), Name: "Scoped draft", LengthFt: 12})
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.New()
	good := vessels.PhotoUpload{ContentType: "image/png", Data: pngBytes(t, 8, 8)}
	if _, err := svc.StagePhotoDraft(ctx, tid, other, vid, id, false, vessels.Actor{}, good); !errors.Is(err, vessels.ErrNotOwner) {
		t.Fatal("wrong owner stage", err)
	}
	if _, err := svc.StagePhotoDraft(ctx, tid, owner, vid, id, false, vessels.Actor{}, vessels.PhotoUpload{ContentType: "image/png", Data: make([]byte, vessels.MaxPhotoBytes+1)}); !errors.Is(err, vessels.ErrPhotoTooLarge) {
		t.Fatal("oversize", err)
	}
	if _, err := svc.StagePhotoDraft(ctx, tid, owner, vid, id, false, vessels.Actor{}, vessels.PhotoUpload{ContentType: "image/png", Data: []byte("not an image")}); !errors.Is(err, vessels.ErrPhotoUnsupported) {
		t.Fatal("invalid bytes", err)
	}
	if _, err := svc.StagePhotoDraft(ctx, tid, owner, vid, id, false, vessels.Actor{}, good); err != nil {
		t.Fatal(err)
	}
	var foreign uuid.UUID
	if err := pool.QueryRow(ctx, "INSERT INTO tenants(slug,name) VALUES('draft-foreign','Draft foreign') RETURNING id").Scan(&foreign); err != nil {
		t.Fatal(err)
	}
	if err := store.WithTenantTx(ctx, foreign, func(q *gen.Queries) error {
		_, err := q.GetVesselPhotoDraftForUploader(ctx, gen.GetVesselPhotoDraftForUploaderParams{ID: id, VesselID: vid, UploaderIdentityID: owner, Source: vessels.SourceOwner})
		if !errors.Is(err, pgx.ErrNoRows) {
			return errors.New("foreign tenant read private draft")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.SweepPhotoDrafts(ctx, foreign, time.Now().Add(48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if draft, err := svc.GetPhotoDraft(ctx, tid, owner, vid, id, false); err != nil || !draft.Ready {
		t.Fatal("foreign sweep changed draft", draft, err)
	}
}

func TestPhotoDraftQuotaAndPublicationLimit(t *testing.T) {
	ctx, store, pool, tid, owner, _ := setup(t)
	svc := vessels.NewService(store).SetBlob(newDraftBlob(t))
	vid, err := svc.Create(ctx, owner, tid, vessels.VesselWrite{VesselTypeID: typeIDBySlug(ctx, t, store, tid, "kayak"), Name: "Quota", LengthFt: 12})
	if err != nil {
		t.Fatal(err)
	}
	useVessel(ctx, t, pool, tid, owner, vid, 1)
	// Staging >50 drafts succeeds now that the 50-draft cap was lifted.
	if _, err := pool.Exec(ctx, `INSERT INTO vessel_photo_drafts(id,tenant_id,vessel_id,uploader_identity_id,source,cancelled_at) SELECT gen_random_uuid(),$1,$2,$3,'owner',now() FROM generate_series(1,55)`, tid, vid, owner); err != nil {
		t.Fatal(err)
	}
	upload := vessels.PhotoUpload{ContentType: "image/png", Data: pngBytes(t, 8, 8)}
	above50 := uuid.New()
	if _, err := svc.StagePhotoDraft(ctx, tid, owner, vid, above50, false, vessels.Actor{}, upload); err != nil {
		t.Fatalf("staging 56th draft should succeed after lifting 50-draft cap: %v", err)
	}
	// Filling up to MaxPhotoDrafts hits ErrPhotoDraftQuota.
	remaining := vessels.MaxPhotoDrafts - 56
	if _, err := pool.Exec(ctx, `INSERT INTO vessel_photo_drafts(id,tenant_id,vessel_id,uploader_identity_id,source,cancelled_at) SELECT gen_random_uuid(),$1,$2,$3,'owner',now() FROM generate_series(1,$4)`, tid, vid, owner, remaining); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.StagePhotoDraft(ctx, tid, owner, vid, uuid.New(), false, vessels.Actor{}, upload); !errors.Is(err, vessels.ErrPhotoDraftQuota) {
		t.Fatal("quota", err)
	}
	if err := svc.DiscardPhotoDraft(ctx, tid, owner, vid, uuid.New(), false); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM vessel_photo_drafts WHERE tenant_id=$1", tid).Scan(&count); err != nil || count != vessels.MaxPhotoDrafts {
		t.Fatal("cancellation bypassed quota", count, err)
	}
	if _, err := pool.Exec(ctx, "UPDATE vessel_photo_drafts SET expires_at=now()-interval '10 minutes' WHERE tenant_id=$1", tid); err != nil {
		t.Fatal(err)
	}
	svc.SweepAllPhotoDrafts(ctx)
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM vessel_photo_drafts WHERE tenant_id=$1", tid).Scan(&count); err != nil || count != 0 {
		t.Fatal("background expiry left private reservations", count, err)
	}
	// Publishing >50 photos succeeds now that the 50-photo cap was lifted.
	if _, err := pool.Exec(ctx, `INSERT INTO vessel_photos(id,vessel_id,source,storage_key,thumb_storage_key,content_type,size_bytes,width,height,shared_with_owner) SELECT gen_random_uuid(),$1,'owner','existing','existing.thumb','image/png',1,1,1,true FROM generate_series(1,55)`, vid); err != nil {
		t.Fatal(err)
	}
	okDraft := uuid.New()
	if _, err := svc.StagePhotoDraft(ctx, tid, owner, vid, okDraft, false, vessels.Actor{}, upload); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ReplyFromOwnerWithDrafts(ctx, tid, owner, vid, "Above fifty", nil, []uuid.UUID{okDraft}); err != nil {
		t.Fatalf("publishing 56th photo should succeed after lifting 50-photo cap: %v", err)
	}
	id := uuid.New()
	if _, err := svc.StagePhotoDraft(ctx, tid, owner, vid, id, false, vessels.Actor{}, upload); err != nil {
		t.Fatal(err)
	}
	padToMax := vessels.MaxPhotosPerSource - 56
	if _, err := pool.Exec(ctx, `INSERT INTO vessel_photos(id,vessel_id,source,storage_key,thumb_storage_key,content_type,size_bytes,width,height,shared_with_owner) SELECT gen_random_uuid(),$1,'owner','existing','existing.thumb','image/png',1,1,1,true FROM generate_series(1,$2)`, vid, padToMax); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ReplyFromOwnerWithDrafts(ctx, tid, owner, vid, "Limit", nil, []uuid.UUID{id}); !errors.Is(err, vessels.ErrTooManyPhotos) {
		t.Fatal("publication limit", err)
	}
	if _, err := svc.GetPhotoDraft(ctx, tid, owner, vid, id, false); err != nil {
		t.Fatal("failed publication lost draft", err)
	}
}

func TestPhotoDraftAccessRemovedAndInvalidTargets(t *testing.T) {
	ctx, store, pool, tid, owner, _ := setup(t)
	plain := vessels.NewService(store)
	svc := plain.SetBlob(newDraftBlob(t))
	vid, err := svc.Create(ctx, owner, tid, vessels.VesselWrite{VesselTypeID: typeIDBySlug(ctx, t, store, tid, "kayak"), Name: "Access", LengthFt: 12})
	if err != nil {
		t.Fatal(err)
	}
	upload := vessels.PhotoUpload{ContentType: "image/png", Data: pngBytes(t, 8, 8)}
	if _, err := vessels.NewService(store).StagePhotoDraft(ctx, tid, owner, vid, uuid.New(), false, vessels.Actor{}, upload); !errors.Is(err, vessels.ErrNoPhotoStore) {
		t.Fatal(err)
	}
	if _, err := svc.StagePhotoDraft(ctx, tid, owner, vid, uuid.Nil, false, vessels.Actor{}, upload); !errors.Is(err, vessels.ErrPhotoDraftNotFound) {
		t.Fatal(err)
	}
	if _, err := svc.StagePhotoDraft(ctx, tid, uuid.Nil, vid, uuid.New(), false, vessels.Actor{}, upload); !errors.Is(err, vessels.ErrPhotoDraftNotFound) {
		t.Fatal(err)
	}
	if _, err := svc.StagePhotoDraft(ctx, tid, owner, uuid.New(), uuid.New(), false, vessels.Actor{}, upload); !errors.Is(err, vessels.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := svc.StagePhotoDraft(ctx, tid, owner, vid, uuid.New(), true, vessels.Actor{}, upload); !errors.Is(err, vessels.ErrNotFound) {
		t.Fatal("no municipal usage", err)
	}
	if _, err := svc.StagePhotoDraft(ctx, tid, owner, vid, uuid.New(), false, vessels.Actor{}, vessels.PhotoUpload{ContentType: "image/png"}); !errors.Is(err, vessels.ErrPhotoUnsupported) {
		t.Fatal(err)
	}
	useVessel(ctx, t, pool, tid, owner, vid, 1)
	if err := svc.Delete(ctx, owner, vid); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.StagePhotoDraft(ctx, tid, owner, vid, uuid.New(), false, vessels.Actor{}, upload); !errors.Is(err, vessels.ErrVesselRemovedOwner) {
		t.Fatal("removed owner", err)
	}
	if _, err := svc.StagePhotoDraft(ctx, tid, owner, vid, uuid.New(), true, vessels.Actor{}, upload); !errors.Is(err, vessels.ErrVesselRemovedOwner) {
		t.Fatal("removed staff", err)
	}
	if _, err := svc.GetPhotoDraft(ctx, tid, owner, vid, uuid.New(), false); !errors.Is(err, vessels.ErrVesselRemovedOwner) {
		t.Fatal(err)
	}
	if _, err := svc.ReplyFromOwnerWithDrafts(ctx, tid, owner, vid, "Cannot send", nil, []uuid.UUID{uuid.New()}); !errors.Is(err, vessels.ErrRemoved) {
		t.Fatal("removed reply", err)
	}
}
