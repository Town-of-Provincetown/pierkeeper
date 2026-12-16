package messaging_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/config"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/messaging"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

type captureMooringMailer struct {
	mu       sync.Mutex
	sent     []auth.Email
	nextID   int
	suppress bool
	failErr  error
	onSend   func(auth.Email)
}

func (m *captureMooringMailer) Send(_ context.Context, msg auth.Email) (string, error) {
	m.mu.Lock()
	hook := m.onSend
	failErr := m.failErr
	suppress := m.suppress
	m.mu.Unlock()

	if hook != nil {
		hook(msg)
	}
	if failErr != nil {
		return "", failErr
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, msg)
	if suppress {
		return "", nil
	}
	m.nextID++
	return fmt.Sprintf("pm-mooring-%d-%s", m.nextID, uuid.NewString()[:8]), nil
}

func (m *captureMooringMailer) emails() []auth.Email {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]auth.Email, len(m.sent))
	copy(out, m.sent)
	return out
}

func (m *captureMooringMailer) reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = nil
	m.suppress = false
	m.failErr = nil
	m.onSend = nil
}

func testPNGBytes(t *testing.T, r, g, b uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	c := color.RGBA{R: r, G: g, B: b, A: 255}
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func testJPEGBytes(t *testing.T, r, g, b uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 24, 24))
	c := color.RGBA{R: r, G: g, B: b, A: 255}
	for y := 0; y < 24; y++ {
		for x := 0; x < 24; x++ {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func seedPhotoFixture(t *testing.T, mailer auth.Mailer) (context.Context, *pgxpool.Pool, *db.Store, *messaging.Service, storage.Store, uuid.UUID, uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(superPool.Close)

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appPool.Close)

	store := db.NewStore(appPool)
	blob, err := storage.New(config.Config{StagingDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	svc := messaging.NewService(store, mailer, func(slug string) string { return "https://pierkeeper.com/" + slug })
	svc.SetBlob(blob)

	var tidA, tidB uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('mp-a', 'Provincetown') RETURNING id`).Scan(&tidA); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('mp-b', 'Wellfleet') RETURNING id`).Scan(&tidB); err != nil {
		t.Fatal(err)
	}
	return ctx, superPool, store, svc, blob, tidA, tidB
}

func seedMemberNoEmail(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tid uuid.UUID, phone, displayName, role string) (uuid.UUID, uuid.UUID) {
	t.Helper()
	var identID, userID uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO identities (status, display_name, phone) VALUES ('active', $1, $2) RETURNING id`, displayName, phone).Scan(&identID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, role, status) VALUES ($1, $2, $3, 'active') RETURNING id`, tid, identID, role).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	return userID, identID
}

func seedMooring(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tid uuid.UUID, ownerUserID *uuid.UUID, label string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := pool.QueryRow(ctx, `
		INSERT INTO moorings (tenant_id, geom, status, owner_user_id, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 'assigned', $2, $3)
		RETURNING id`, tid, ownerUserID, label).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func seedGalleryPhoto(ctx context.Context, t *testing.T, pool *pgxpool.Pool, blob storage.Store, tid, mooringID, uploaderIdent, uploaderUser uuid.UUID, kind, caption string, imgBytes []byte) uuid.UUID {
	t.Helper()
	key := fmt.Sprintf("mooring-photos/%s/%s/%s", tid.String(), mooringID.String(), uuid.NewString())
	if err := blob.Put(ctx, key, bytes.NewReader(imgBytes), int64(len(imgBytes))); err != nil {
		t.Fatal(err)
	}
	if err := blob.Put(ctx, key+".thumb.jpg", bytes.NewReader(imgBytes), int64(len(imgBytes))); err != nil {
		t.Fatal(err)
	}
	var photoID uuid.UUID
	if err := pool.QueryRow(ctx, `
		INSERT INTO mooring_photos (tenant_id, mooring_id, kind, uploader_identity_id, uploader_user_id, storage_key, thumb_storage_key, content_type, size_bytes, width, height, caption)
		VALUES ($1, $2, $3, $4, $5, $6, $7, 'image/jpeg', $8, 24, 24, $9)
		RETURNING id`, tid, mooringID, kind, uploaderIdent, uploaderUser, key, key+".thumb.jpg", int64(len(imgBytes)), caption).Scan(&photoID); err != nil {
		t.Fatal(err)
	}
	return photoID
}

func boolPtr(v bool) *bool { return &v }

func TestMooringMessagePhotoLinkingAndPrivacy(t *testing.T) {
	t.Parallel()
	mailer := &captureMooringMailer{}
	ctx, pool, _, svc, blob, tidA, tidB := seedPhotoFixture(t, mailer)

	adminID, adminIdent := seedMember(ctx, t, pool, tidA, "hm@ptown.test", "Harbormaster Jane", "admin")
	holderA, _ := seedMember(ctx, t, pool, tidA, "holdera@ptown.test", "Holder A", "user")
	holderB, _ := seedMember(ctx, t, pool, tidA, "holderb@ptown.test", "Holder B", "user")
	otherUserB, otherIdentB := seedMember(ctx, t, pool, tidB, "other@wellfleet.test", "Other B", "user")

	mooring1 := seedMooring(ctx, t, pool, tidA, &holderA, "M-101")
	mooring2 := seedMooring(ctx, t, pool, tidA, &holderA, "M-102")
	mooringOtherTown := seedMooring(ctx, t, pool, tidB, &otherUserB, "W-1")
	removedMooring := seedMooring(ctx, t, pool, tidA, &holderA, "M-REM")
	if _, err := pool.Exec(ctx, `UPDATE moorings SET removed_at = now() WHERE id = $1`, removedMooring); err != nil {
		t.Fatal(err)
	}

	jpg1 := testJPEGBytes(t, 200, 10, 10)
	jpg2 := testJPEGBytes(t, 10, 200, 10)
	inspPhoto := seedGalleryPhoto(ctx, t, pool, blob, tidA, mooring1, adminIdent, adminID, messaging.MooringPhotoKindInspection, "Chain check", jpg1)
	hwPhoto := seedGalleryPhoto(ctx, t, pool, blob, tidA, mooring1, adminIdent, adminID, messaging.MooringPhotoKindHardware, "Shackle", jpg2)
	otherMooringPhoto := seedGalleryPhoto(ctx, t, pool, blob, tidA, mooring2, adminIdent, adminID, messaging.MooringPhotoKindInspection, "Other mooring", jpg1)
	otherTownPhoto := seedGalleryPhoto(ctx, t, pool, blob, tidB, mooringOtherTown, otherIdentB, otherUserB, messaging.MooringPhotoKindInspection, "Other town", jpg1)
	deletedPhoto := seedGalleryPhoto(ctx, t, pool, blob, tidA, mooring1, adminIdent, adminID, messaging.MooringPhotoKindInspection, "Removed", jpg1)
	if _, err := pool.Exec(ctx, `UPDATE mooring_photos SET removed_at = now() WHERE id = $1`, deletedPhoto); err != nil {
		t.Fatal(err)
	}

	staff := messaging.Sender{MemberID: &adminID, IdentityID: &adminIdent, Email: "hm@ptown.test"}

	// Input validation checks.
	if _, _, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff, mooring1, messaging.SendMooringMessageOptions{
		Body: "   ",
	}); !errors.Is(err, messaging.ErrThreadMessageEmpty) {
		t.Fatalf("empty body + no photos: got %v", err)
	}
	if _, _, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff, mooring1, messaging.SendMooringMessageOptions{
		Body: strings.Repeat("a", messaging.MaxThreadMessageLen+1),
	}); !errors.Is(err, messaging.ErrThreadMessageTooLong) {
		t.Fatalf("too long body: got %v", err)
	}
	if _, _, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff, mooring1, messaging.SendMooringMessageOptions{
		Body:           "bad key",
		IdempotencyKey: "   ",
	}); !errors.Is(err, messaging.ErrInvalidIdempotencyKey) {
		t.Fatalf("blank idempotency key: got %v", err)
	}
	if _, _, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff, mooring1, messaging.SendMooringMessageOptions{
		Body:           "too long key",
		IdempotencyKey: strings.Repeat("x", 129),
	}); !errors.Is(err, messaging.ErrInvalidIdempotencyKey) {
		t.Fatalf("overlong idempotency key: got %v", err)
	}
	tooMany := make([]uuid.UUID, messaging.MaxMooringMessagePhotos+1)
	for i := range tooMany {
		tooMany[i] = uuid.New()
	}
	if _, _, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff, mooring1, messaging.SendMooringMessageOptions{
		PhotoIDs: tooMany,
	}); !errors.Is(err, messaging.ErrTooManyMooringMsgPhotos) {
		t.Fatalf(">50 photos: got %v", err)
	}

	// Rejects removed mooring on resolve and send, and reports MooringRemoved on read.
	if _, err := svc.ResolveMooringRecipient(ctx, tidA, removedMooring, nil); !errors.Is(err, messaging.ErrMooringNotFound) {
		t.Fatalf("removed mooring resolve: got %v", err)
	}
	if _, _, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff, removedMooring, messaging.SendMooringMessageOptions{
		Body: "Removed",
	}); !errors.Is(err, messaging.ErrMooringNotFound) {
		t.Fatalf("removed mooring send: got %v", err)
	}
	remThread, err := svc.MooringThreadForAdmin(ctx, tidA, &adminID, removedMooring, holderA)
	if err != nil || !remThread.MooringRemoved || remThread.CanSend || remThread.CannotSendReason == "" {
		t.Fatalf("removed mooring thread state: %+v err=%v", remThread, err)
	}

	// Rejects photo from another mooring, another town, or soft-deleted photo.
	for name, badID := range map[string]uuid.UUID{
		"other mooring": otherMooringPhoto,
		"other town":    otherTownPhoto,
		"soft-deleted":  deletedPhoto,
		"missing":       uuid.New(),
	} {
		if _, _, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff, mooring1, messaging.SendMooringMessageOptions{
			Body:        "Bad photo",
			PhotoIDs:    []uuid.UUID{badID},
			EmailChoice: boolPtr(false),
		}); !errors.Is(err, messaging.ErrMooringMessagePhoto) {
			t.Fatalf("%s photo: expected ErrMooringMessagePhoto, got %v", name, err)
		}
	}

	// Staff attaches inspection + hardware photos of THIS mooring in order (duplicates deduplicated).
	_, msg, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff, mooring1, messaging.SendMooringMessageOptions{
		Body:        "Please review these photos.",
		PhotoIDs:    []uuid.UUID{hwPhoto, inspPhoto, hwPhoto, uuid.Nil},
		EmailChoice: boolPtr(false),
	})
	if err != nil {
		t.Fatalf("attach gallery photos: %v", err)
	}
	if len(msg.Photos) != 2 || msg.Photos[0].ID != hwPhoto || msg.Photos[1].ID != inspPhoto {
		t.Fatalf("unexpected photo order: %+v", msg.Photos)
	}
	if msg.Photos[0].UploadedByName == nil || *msg.Photos[0].UploadedByName != "Harbormaster Jane" {
		t.Fatalf("admin should see UploadedByName: %+v", msg.Photos[0])
	}

	// Holder view sees both attached photos in order with UploadedByName redacted.
	holderThread, err := svc.MooringThreadForHolder(ctx, tidA, mooring1, holderA)
	if err != nil {
		t.Fatalf("holder thread read: %v", err)
	}
	if !holderThread.CanSend || len(holderThread.Messages) != 1 || len(holderThread.Messages[0].Photos) != 2 {
		t.Fatalf("holder thread unexpected: %+v", holderThread)
	}
	if holderThread.Messages[0].Photos[0].ID != hwPhoto || holderThread.Messages[0].Photos[0].UploadedByName != nil {
		t.Fatalf("holder photo should redact UploadedByName: %+v", holderThread.Messages[0].Photos[0])
	}

	// Staff cannot re-attach a private 'message' photo from Holder A's thread via PhotoIDs into Holder B's thread.
	draftID := uuid.New()
	if _, err := svc.StageMooringPhotoDraft(ctx, tidA, mooring1, draftID, true, adminIdent, &adminID, messaging.MooringPhotoUpload{
		ContentType: "image/png", Data: testPNGBytes(t, 50, 100, 150),
	}); err != nil {
		t.Fatalf("stage draft: %v", err)
	}
	_, photoOnlyMsg, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff, mooring1, messaging.SendMooringMessageOptions{
		PhotoDraftIDs: []uuid.UUID{draftID},
		EmailChoice:   boolPtr(false),
	})
	if err != nil {
		t.Fatalf("photo-only send with draft: %v", err)
	}
	if photoOnlyMsg.Body != "" || len(photoOnlyMsg.Photos) != 1 || photoOnlyMsg.Photos[0].Kind != messaging.MooringPhotoKindMessage {
		t.Fatalf("unexpected photo-only message: %+v", photoOnlyMsg)
	}
	privatePhotoID := photoOnlyMsg.Photos[0].ID
	if _, _, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff, mooring1, messaging.SendMooringMessageOptions{
		ExplicitHolderUserID: &holderB,
		Body:                 "Trying to leak private photo",
		PhotoIDs:             []uuid.UUID{privatePhotoID},
		EmailChoice:          boolPtr(false),
	}); !errors.Is(err, messaging.ErrMooringMessagePhoto) {
		t.Fatalf("re-attaching private message photo via PhotoIDs: expected ErrMooringMessagePhoto, got %v", err)
	}

	// Soft-deleting the only photo of a photo-only message hides that message on subsequent reads.
	if _, err := pool.Exec(ctx, `UPDATE mooring_photos SET removed_at = now() WHERE id = $1`, privatePhotoID); err != nil {
		t.Fatal(err)
	}
	adminTh, err := svc.MooringThreadForAdmin(ctx, tidA, &adminID, mooring1, holderA)
	if err != nil {
		t.Fatal(err)
	}
	if len(adminTh.Messages) != 1 || adminTh.Messages[0].ID != msg.ID {
		t.Fatalf("soft-deleted photo-only message should be hidden for admin: %+v", adminTh.Messages)
	}
	holderTh, err := svc.MooringThreadForHolder(ctx, tidA, mooring1, holderA)
	if err != nil {
		t.Fatal(err)
	}
	if len(holderTh.Messages) != 1 || holderTh.Messages[0].ID != msg.ID {
		t.Fatalf("soft-deleted photo-only message should be hidden for holder: %+v", holderTh.Messages)
	}
	allAdminThs, err := svc.ListMooringThreadsForAdmin(ctx, tidA, &adminID, mooring1)
	if err != nil || len(allAdminThs) != 1 || len(allAdminThs[0].Messages) != 1 {
		t.Fatalf("soft-deleted photo-only message should be hidden in ListMooringThreadsForAdmin: %+v %v", allAdminThs, err)
	}
}

func TestMooringPhotoDraftsLifecycleAndHandoffIsolation(t *testing.T) {
	t.Parallel()
	mailer := &captureMooringMailer{}
	ctx, pool, store, svc, blob, tidA, tidB := seedPhotoFixture(t, mailer)

	adminID, adminIdent := seedMember(ctx, t, pool, tidA, "hm2@ptown.test", "Harbormaster", "admin")
	admin2ID, admin2Ident := seedMember(ctx, t, pool, tidA, "asst@ptown.test", "Assistant", "admin")
	holderA, identA := seedMember(ctx, t, pool, tidA, "holdera2@ptown.test", "Holder A", "user")
	holderB, identB := seedMember(ctx, t, pool, tidA, "holderb2@ptown.test", "Holder B", "user")
	holderNoEmail, _ := seedMemberNoEmail(ctx, t, pool, tidA, "+15085550199", "Phone Holder", "user")
	stranger, identS := seedMember(ctx, t, pool, tidA, "stranger2@ptown.test", "Stranger", "user")

	mooring1 := seedMooring(ctx, t, pool, tidA, &holderA, "M-201")
	mooring2 := seedMooring(ctx, t, pool, tidA, &holderA, "M-202")
	mooringNoEmail := seedMooring(ctx, t, pool, tidA, &holderNoEmail, "M-203")

	// Seed permit type + active permit for Holder A so spatial.ListMooringPhotosForCurrentHolder works.
	var glID, ptID uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code) VALUES ($1, '4200') RETURNING id`, tidA).Scan(&glID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, spatial_mode) VALUES ($1, 'Mooring', 'mooring-2', 1000, $2, 'mooring') RETURNING id`, tidA, glID).Scan(&ptID); err != nil {
		t.Fatal(err)
	}
	var permitAID uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, mooring_id, permit_number, status) VALUES ($1, $2, $3, $4, 'P-H1', 'active') RETURNING id`, tidA, ptID, holderA, mooring1).Scan(&permitAID); err != nil {
		t.Fatal(err)
	}

	// Without blob store, StageMooringPhotoDraft refuses explicitly.
	noBlobSvc := messaging.NewService(store, nil, nil)
	if _, err := noBlobSvc.StageMooringPhotoDraft(ctx, tidA, mooring1, uuid.New(), true, adminIdent, &adminID, messaging.MooringPhotoUpload{
		ContentType: "image/png", Data: testPNGBytes(t, 1, 2, 3),
	}); !errors.Is(err, messaging.ErrMooringNoPhotoStore) {
		t.Fatalf("expected ErrMooringNoPhotoStore, got %v", err)
	}

	// Upload validation checks.
	if _, err := svc.StageMooringPhotoDraft(ctx, tidA, mooring1, uuid.New(), true, adminIdent, &adminID, messaging.MooringPhotoUpload{
		ContentType: "image/png", Data: nil,
	}); !errors.Is(err, messaging.ErrMooringPhotoUnsupported) {
		t.Fatalf("empty bytes: got %v", err)
	}
	if _, err := svc.StageMooringPhotoDraft(ctx, tidA, mooring1, uuid.New(), true, adminIdent, &adminID, messaging.MooringPhotoUpload{
		ContentType: "application/pdf", Data: []byte("pdf"),
	}); !errors.Is(err, messaging.ErrMooringPhotoUnsupported) {
		t.Fatalf("bad mime: got %v", err)
	}
	if _, err := svc.StageMooringPhotoDraft(ctx, tidA, mooring1, uuid.New(), true, adminIdent, &adminID, messaging.MooringPhotoUpload{
		ContentType: "image/png", Data: []byte("not-an-image"),
	}); !errors.Is(err, messaging.ErrMooringPhotoUnsupported) {
		t.Fatalf("corrupt image: got %v", err)
	}
	if _, err := svc.StageMooringPhotoDraft(ctx, tidA, mooring1, uuid.New(), true, adminIdent, &adminID, messaging.MooringPhotoUpload{
		ContentType: "image/png", Data: make([]byte, messaging.MaxMooringPhotoBytes+1),
	}); !errors.Is(err, messaging.ErrMooringPhotoTooLarge) {
		t.Fatalf("oversize image: got %v", err)
	}
	// Stranger cannot stage holder draft.
	if _, err := svc.StageMooringPhotoDraft(ctx, tidA, mooring1, uuid.New(), false, identS, &stranger, messaging.MooringPhotoUpload{
		ContentType: "image/png", Data: testPNGBytes(t, 9, 9, 9),
	}); !errors.Is(err, messaging.ErrNotMooringHolder) {
		t.Fatalf("stranger holder draft: got %v", err)
	}

	// Stage a private staff draft: idempotent retry succeeds, different bytes conflicts, stays invisible until send.
	img1 := testPNGBytes(t, 255, 0, 0)
	img2 := testPNGBytes(t, 0, 255, 0)
	staffDraftID := uuid.New()
	d1, err := svc.StageMooringPhotoDraft(ctx, tidA, mooring1, staffDraftID, true, adminIdent, &adminID, messaging.MooringPhotoUpload{
		ContentType: "image/png", Data: img1,
	})
	if err != nil || !d1.Ready || d1.ID != staffDraftID {
		t.Fatalf("stage staff draft: %+v err=%v", d1, err)
	}
	d1Retry, err := svc.StageMooringPhotoDraft(ctx, tidA, mooring1, staffDraftID, true, adminIdent, &adminID, messaging.MooringPhotoUpload{
		ContentType: "image/png", Data: img1,
	})
	if err != nil || !d1Retry.Ready {
		t.Fatalf("idempotent stage retry: %+v err=%v", d1Retry, err)
	}
	if _, err := svc.StageMooringPhotoDraft(ctx, tidA, mooring1, staffDraftID, true, adminIdent, &adminID, messaging.MooringPhotoUpload{
		ContentType: "image/png", Data: img2,
	}); !errors.Is(err, messaging.ErrMooringPhotoDraftConflict) {
		t.Fatalf("different bytes conflict: got %v", err)
	}

	// GetMooringPhotoDraft enforces uploader, source, mooring, and tenant isolation.
	gotDraft, err := svc.GetMooringPhotoDraft(ctx, tidA, mooring1, staffDraftID, true, adminIdent, &adminID)
	if err != nil || !gotDraft.Ready {
		t.Fatalf("GetMooringPhotoDraft: %+v err=%v", gotDraft, err)
	}
	if _, err := svc.GetMooringPhotoDraft(ctx, tidA, mooring1, staffDraftID, true, admin2Ident, &admin2ID); !errors.Is(err, messaging.ErrMooringPhotoDraftNotFound) {
		t.Fatalf("other uploader GetMooringPhotoDraft: got %v", err)
	}
	if _, err := svc.GetMooringPhotoDraft(ctx, tidA, mooring2, staffDraftID, true, adminIdent, &adminID); !errors.Is(err, messaging.ErrMooringPhotoDraftNotFound) {
		t.Fatalf("other mooring GetMooringPhotoDraft: got %v", err)
	}
	if _, err := svc.GetMooringPhotoDraft(ctx, tidB, mooring1, staffDraftID, true, adminIdent, &adminID); !errors.Is(err, messaging.ErrMooringNotFound) {
		t.Fatalf("other tenant GetMooringPhotoDraft: got %v", err)
	}

	// Uncommitted draft does NOT exist in mooring_photos.
	var photoCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM mooring_photos WHERE mooring_id = $1`, mooring1).Scan(&photoCount); err != nil || photoCount != 0 {
		t.Fatalf("uncommitted draft leaked into mooring_photos: count=%d err=%v", photoCount, err)
	}

	staff1 := messaging.Sender{MemberID: &adminID, IdentityID: &adminIdent, Email: "hm2@ptown.test"}
	staff2 := messaging.Sender{MemberID: &admin2ID, IdentityID: &admin2Ident, Email: "asst@ptown.test"}

	// Cross-uploader and cross-mooring draft promotion rejected.
	if _, _, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff2, mooring1, messaging.SendMooringMessageOptions{
		Body:          "Stealing draft",
		PhotoDraftIDs: []uuid.UUID{staffDraftID},
		EmailChoice:   boolPtr(false),
	}); !errors.Is(err, messaging.ErrMooringPhotoDraftNotFound) {
		t.Fatalf("cross-uploader draft promotion: got %v", err)
	}
	if _, _, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff1, mooring2, messaging.SendMooringMessageOptions{
		Body:          "Wrong mooring draft",
		PhotoDraftIDs: []uuid.UUID{staffDraftID},
		EmailChoice:   boolPtr(false),
	}); !errors.Is(err, messaging.ErrMooringPhotoDraftNotFound) {
		t.Fatalf("cross-mooring draft promotion: got %v", err)
	}

	// Failed send with bad sibling photo rolls back atomically: draft stays uncommitted & retry succeeds!
	if _, _, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff1, mooring1, messaging.SendMooringMessageOptions{
		Body:          "Should roll back",
		PhotoIDs:      []uuid.UUID{uuid.New()},
		PhotoDraftIDs: []uuid.UUID{staffDraftID},
		EmailChoice:   boolPtr(false),
	}); !errors.Is(err, messaging.ErrMooringMessagePhoto) {
		t.Fatalf("expected rollback on bad sibling photo, got %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM mooring_photos WHERE mooring_id = $1`, mooring1).Scan(&photoCount); err != nil || photoCount != 0 {
		t.Fatalf("failed send must not create mooring_photos: count=%d err=%v", photoCount, err)
	}

	// Failed send with explicit EmailChoice=true on email-less holder does NOT promote drafts.
	noEmailDraftID := uuid.New()
	if _, err := svc.StageMooringPhotoDraft(ctx, tidA, mooringNoEmail, noEmailDraftID, true, adminIdent, &adminID, messaging.MooringPhotoUpload{
		ContentType: "image/png", Data: img2,
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff1, mooringNoEmail, messaging.SendMooringMessageOptions{
		Body:          "Require email",
		PhotoDraftIDs: []uuid.UUID{noEmailDraftID},
		EmailChoice:   boolPtr(true),
	}); !errors.Is(err, messaging.ErrMooringEmailUnavailable) {
		t.Fatalf("explicit email unavailable: got %v", err)
	}
	if d, err := svc.GetMooringPhotoDraft(ctx, tidA, mooringNoEmail, noEmailDraftID, true, adminIdent, &adminID); err != nil || !d.Ready {
		t.Fatalf("draft should remain ready after email unavailable refusal: %+v err=%v", d, err)
	}

	// Retry staff send cleanly promotes staffDraftID!
	_, staffMsg, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff1, mooring1, messaging.SendMooringMessageOptions{
		Body:          "Staff private photo for Holder A",
		PhotoDraftIDs: []uuid.UUID{staffDraftID},
		EmailChoice:   boolPtr(false),
	})
	if err != nil || len(staffMsg.Photos) != 1 {
		t.Fatalf("retry staff send with draft: %+v err=%v", staffMsg, err)
	}
	staffPromotedID := staffMsg.Photos[0].ID

	// Discarding an already-committed draft MUST NOT delete published blobs.
	if err := svc.DiscardMooringPhotoDraft(ctx, tidA, mooring1, staffDraftID, true, adminIdent, &adminID); err != nil {
		t.Fatalf("discard committed draft: %v", err)
	}
	staffBlob, err := svc.GetMooringMessagePhotoForAdmin(ctx, tidA, mooring1, staffPromotedID)
	if err != nil {
		t.Fatalf("GetMooringMessagePhotoForAdmin: %v", err)
	}
	rc, ct, err := svc.OpenMooringPhotoBlob(ctx, staffBlob, "original")
	if err != nil || ct != "image/png" {
		t.Fatalf("open original after discard committed: ct=%q err=%v", ct, err)
	}
	gotBytes, _ := io.ReadAll(rc)
	rc.Close()
	if !bytes.Equal(gotBytes, img1) {
		t.Fatal("promoted original bytes mismatch")
	}
	rcThumb, ctThumb, err := svc.OpenMooringPhotoBlob(ctx, staffBlob, "thumb")
	if err != nil || ctThumb != "image/jpeg" {
		t.Fatalf("open thumb: ct=%q err=%v", ctThumb, err)
	}
	thumbBytes, _ := io.ReadAll(rcThumb)
	rcThumb.Close()
	if len(thumbBytes) == 0 {
		t.Fatal("expected non-empty thumbnail")
	}

	// Holder A stages a holder draft and sends a photo-only reply (wrong source rejected if staff tries it).
	holderDraftID := uuid.New()
	if _, err := svc.StageMooringPhotoDraft(ctx, tidA, mooring1, holderDraftID, false, identA, &holderA, messaging.MooringPhotoUpload{
		ContentType: "image/png", Data: img2,
	}); err != nil {
		t.Fatalf("stage holder draft: %v", err)
	}
	if _, _, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, messaging.Sender{MemberID: &holderA, IdentityID: &identA}, mooring1, messaging.SendMooringMessageOptions{
		Body:          "wrong source",
		PhotoDraftIDs: []uuid.UUID{holderDraftID},
		EmailChoice:   boolPtr(false),
	}); !errors.Is(err, messaging.ErrMooringPhotoDraftNotFound) {
		t.Fatalf("staff using holder draft must fail: got %v", err)
	}
	holderReply, err := svc.ReplyMooringMessageFromHolderWithOptions(ctx, tidA, mooring1, holderA, messaging.ReplyMooringMessageOptions{
		IdentityID:    &identA,
		PhotoDraftIDs: []uuid.UUID{holderDraftID},
	})
	if err != nil || holderReply.Body != "" || len(holderReply.Photos) != 1 {
		t.Fatalf("holder photo-only reply: %+v err=%v", holderReply, err)
	}
	holderPromotedID := holderReply.Photos[0].ID

	// Handoff mooring1 from Holder A to Holder B (both owner_user_id and active permit).
	if _, err := pool.Exec(ctx, `UPDATE moorings SET owner_user_id = $1 WHERE id = $2`, holderB, mooring1); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE permits SET status = 'expired' WHERE id = $1`, permitAID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, mooring_id, permit_number, status) VALUES ($1, $2, $3, $4, 'P-H2', 'active')`, tidA, ptID, holderB, mooring1); err != nil {
		t.Fatal(err)
	}

	// Holder A still reads Holder A's own thread photos (read-only: CanSend=false), while Holder B CANNOT read them!
	thA, err := svc.MooringThreadForHolder(ctx, tidA, mooring1, holderA)
	if err != nil || thA.CanSend || thA.CannotSendReason == "" || len(thA.Messages) != 2 {
		t.Fatalf("former Holder A thread state: %+v err=%v", thA, err)
	}
	if _, err := svc.GetMooringMessagePhotoForHolder(ctx, tidA, mooring1, holderA, staffPromotedID); err != nil {
		t.Fatalf("Holder A should read own message photo: %v", err)
	}
	if _, err := svc.GetMooringMessagePhotoForHolder(ctx, tidA, mooring1, holderA, holderPromotedID); err != nil {
		t.Fatalf("Holder A should read own reply photo: %v", err)
	}
	if _, err := svc.GetMooringMessagePhotoForHolder(ctx, tidA, mooring1, holderB, staffPromotedID); !errors.Is(err, messaging.ErrMooringPhotoNotFound) {
		t.Fatalf("HANDOFF LEAK: Holder B read Holder A's staff message photo: %v", err)
	}
	if _, err := svc.GetMooringMessagePhotoForHolder(ctx, tidA, mooring1, holderB, holderPromotedID); !errors.Is(err, messaging.ErrMooringPhotoNotFound) {
		t.Fatalf("HANDOFF LEAK: Holder B read Holder A's reply photo: %v", err)
	}

	// Private 'message' photos MUST NOT appear in spatial admin OR current-holder photo galleries!
	spatialSvc := spatial.NewService(store)
	spatialSvc.SetBlob(blob)
	adminIdentity := &auth.Identity{IdentityID: adminIdent, MembershipID: adminID, TenantID: tidA, Role: "admin", Email: "hm2@ptown.test"}
	holderBIdentity := &auth.Identity{IdentityID: identB, MembershipID: holderB, TenantID: tidA, Role: "user", Email: "holderb2@ptown.test"}
	adminGallery, err := spatialSvc.ListMooringPhotosForAdmin(ctx, tidA, mooring1, adminIdentity)
	if err != nil {
		t.Fatalf("spatial ListMooringPhotosForAdmin: %v", err)
	}
	if len(adminGallery) != 0 {
		t.Fatalf("private message photos leaked into admin gallery: %+v", adminGallery)
	}
	holderBGallery, err := spatialSvc.ListMooringPhotosForHolder(ctx, tidA, mooring1, holderBIdentity)
	if err != nil {
		t.Fatalf("spatial ListMooringPhotosForHolder: %v", err)
	}
	if len(holderBGallery) != 0 {
		t.Fatalf("private message photos leaked into Holder B gallery: %+v", holderBGallery)
	}

	// Discard unpublished draft removes blobs and blocks late stage race.
	discardDraftID := uuid.New()
	if _, err := svc.StageMooringPhotoDraft(ctx, tidA, mooring1, discardDraftID, true, adminIdent, &adminID, messaging.MooringPhotoUpload{
		ContentType: "image/png", Data: img1,
	}); err != nil {
		t.Fatal(err)
	}
	var discardKey string
	if err := pool.QueryRow(ctx, `SELECT storage_key FROM mooring_photo_drafts WHERE id = $1`, discardDraftID).Scan(&discardKey); err != nil {
		t.Fatal(err)
	}
	if err := svc.DiscardMooringPhotoDraft(ctx, tidA, mooring1, discardDraftID, true, adminIdent, &adminID); err != nil {
		t.Fatalf("DiscardMooringPhotoDraft: %v", err)
	}
	if _, err := blob.Get(ctx, discardKey); err == nil {
		t.Fatal("discarded draft blob should be deleted")
	}
	if _, err := svc.StageMooringPhotoDraft(ctx, tidA, mooring1, discardDraftID, true, adminIdent, &adminID, messaging.MooringPhotoUpload{
		ContentType: "image/png", Data: img1,
	}); !errors.Is(err, messaging.ErrMooringPhotoDraftExpired) {
		t.Fatalf("staging discarded draft ID should fail with ErrMooringPhotoDraftExpired, got %v", err)
	}

	// Sweep expired uncommitted drafts removes expired blobs without touching committed or unexpired drafts.
	expiredDraftID := uuid.New()
	if _, err := svc.StageMooringPhotoDraft(ctx, tidA, mooring1, expiredDraftID, true, adminIdent, &adminID, messaging.MooringPhotoUpload{
		ContentType: "image/png", Data: img1,
	}); err != nil {
		t.Fatal(err)
	}
	var expiredKey string
	if err := pool.QueryRow(ctx, `SELECT storage_key FROM mooring_photo_drafts WHERE id = $1`, expiredDraftID).Scan(&expiredKey); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE mooring_photo_drafts SET expires_at = now() - interval '2 hours' WHERE id = $1`, expiredDraftID); err != nil {
		t.Fatal(err)
	}
	svc.SweepAllMooringPhotoDrafts(ctx)
	if _, err := blob.Get(ctx, expiredKey); err == nil {
		t.Fatal("expired draft blob should be swept")
	}
	var remainingExpired int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM mooring_photo_drafts WHERE id = $1`, expiredDraftID).Scan(&remainingExpired); err != nil || remainingExpired != 0 {
		t.Fatalf("expired draft row should be deleted: count=%d err=%v", remainingExpired, err)
	}
	// Committed draft blob is still intact after sweep.
	if _, err := blob.Get(ctx, staffBlob.StorageKey); err != nil {
		t.Fatalf("sweep must never delete committed photo blobs: %v", err)
	}

	// Draft whose uploader_identity_id changed during account merge still discards and deletes its blobs cleanly.
	mergedDraftID := uuid.New()
	if _, err := svc.StageMooringPhotoDraft(ctx, tidA, mooring1, mergedDraftID, true, adminIdent, &adminID, messaging.MooringPhotoUpload{
		ContentType: "image/png", Data: img1,
	}); err != nil {
		t.Fatal(err)
	}
	var mergedKey string
	if err := pool.QueryRow(ctx, `SELECT storage_key FROM mooring_photo_drafts WHERE id = $1`, mergedDraftID).Scan(&mergedKey); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE mooring_photo_drafts SET uploader_identity_id = $1, uploader_user_id = $2 WHERE id = $3`, admin2Ident, admin2ID, mergedDraftID); err != nil {
		t.Fatal(err)
	}
	if err := svc.DiscardMooringPhotoDraft(ctx, tidA, mooring1, mergedDraftID, true, admin2Ident, &admin2ID); err != nil {
		t.Fatalf("discard merged draft: %v", err)
	}
	if _, err := blob.Get(ctx, mergedKey); err == nil {
		t.Fatal("merged draft blob should be deleted on discard")
	}

	// Discarding uuid.Nil is a no-op; discarding a never-staged draftID inserts a tombstone blocking late staging.
	if err := svc.DiscardMooringPhotoDraft(ctx, tidA, mooring1, uuid.Nil, true, adminIdent, &adminID); err != nil {
		t.Fatalf("discard nil draft: %v", err)
	}
	tombstoneID := uuid.New()
	if err := svc.DiscardMooringPhotoDraft(ctx, tidA, mooring1, tombstoneID, true, adminIdent, &adminID); err != nil {
		t.Fatalf("discard never-staged draft: %v", err)
	}
	if _, err := svc.StageMooringPhotoDraft(ctx, tidA, mooring1, tombstoneID, true, adminIdent, &adminID, messaging.MooringPhotoUpload{
		ContentType: "image/png", Data: img1,
	}); !errors.Is(err, messaging.ErrMooringPhotoDraftExpired) {
		t.Fatalf("staging tombstoned draft ID should fail with ErrMooringPhotoDraftExpired, got %v", err)
	}

	// GetMooringPhotoDraft edge cases: nil ID, committed draft conflict, and cancelled draft expired.
	if _, err := svc.GetMooringPhotoDraft(ctx, tidA, mooring1, uuid.Nil, true, adminIdent, &adminID); !errors.Is(err, messaging.ErrMooringPhotoDraftNotFound) {
		t.Fatalf("GetMooringPhotoDraft nil id: got %v", err)
	}
	if _, err := svc.GetMooringPhotoDraft(ctx, tidA, mooring1, staffDraftID, true, adminIdent, &adminID); !errors.Is(err, messaging.ErrMooringPhotoDraftConflict) {
		t.Fatalf("GetMooringPhotoDraft committed: got %v", err)
	}
	if _, err := svc.GetMooringPhotoDraft(ctx, tidA, mooring1, discardDraftID, true, adminIdent, &adminID); !errors.Is(err, messaging.ErrMooringPhotoDraftExpired) {
		t.Fatalf("GetMooringPhotoDraft cancelled: got %v", err)
	}

	// Promoting an unready draft (ready_at IS NULL) or cancelled draft fails cleanly.
	unreadyDraftID := uuid.New()
	unreadyKey := "mooring-photo-drafts/" + tidA.String() + "/" + adminIdent.String() + "/" + unreadyDraftID.String() + "/u1"
	if _, err := pool.Exec(ctx, `
		INSERT INTO mooring_photo_drafts (
			id, tenant_id, mooring_id, uploader_identity_id, uploader_user_id, source,
			storage_key, thumb_storage_key, content_hash, content_type, size_bytes, width, height
		)
		VALUES ($1, $2, $3, $4, $5, 'staff', $6, $7, $8, 'image/png', 100, 16, 16)`,
		unreadyDraftID, tidA, mooring1, adminIdent, adminID, unreadyKey, unreadyKey+".thumb.jpg", strings.Repeat("c", 64)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff1, mooring1, messaging.SendMooringMessageOptions{
		Body:          "Unready draft",
		PhotoDraftIDs: []uuid.UUID{unreadyDraftID},
		EmailChoice:   boolPtr(false),
	}); !errors.Is(err, messaging.ErrMooringPhotoDraftNotFound) {
		t.Fatalf("promoting unready draft: got %v", err)
	}
	if _, _, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff1, mooring1, messaging.SendMooringMessageOptions{
		Body:          "Cancelled draft",
		PhotoDraftIDs: []uuid.UUID{discardDraftID},
		EmailChoice:   boolPtr(false),
	}); !errors.Is(err, messaging.ErrMooringPhotoDraftExpired) {
		t.Fatalf("promoting cancelled draft: got %v", err)
	}

	// Missing photo lookup for admin and OpenMooringPhotoBlob without storage store.
	if _, err := svc.GetMooringMessagePhotoForAdmin(ctx, tidA, mooring1, uuid.New()); !errors.Is(err, messaging.ErrMooringPhotoNotFound) {
		t.Fatalf("missing admin photo: got %v", err)
	}
	if _, err := svc.GetMooringMessagePhotoForAdmin(ctx, tidB, mooring1, staffPromotedID); !errors.Is(err, messaging.ErrMooringPhotoNotFound) {
		t.Fatalf("cross-tenant admin photo: got %v", err)
	}
	if _, _, err := noBlobSvc.OpenMooringPhotoBlob(ctx, staffBlob, "original"); !errors.Is(err, messaging.ErrMooringNoPhotoStore) {
		t.Fatalf("OpenMooringPhotoBlob without store: got %v", err)
	}

	// Sweep refuses tampered draft storage keys and never deletes unvalidated storage paths.
	tamperedDraftID := uuid.New()
	if _, err := pool.Exec(ctx, `
		INSERT INTO mooring_photo_drafts (
			id, tenant_id, mooring_id, uploader_identity_id, source,
			storage_key, thumb_storage_key, expires_at
		)
		VALUES ($1, $2, $3, $4, 'staff', 'mooring-photo-drafts/tampered', 'mooring-photo-drafts/tampered.thumb.jpg', now() - interval '2 hours')`,
		tamperedDraftID, tidA, mooring1, adminIdent); err != nil {
		t.Fatal(err)
	}
	if err := svc.SweepMooringPhotoDrafts(ctx, tidA, time.Now().UTC()); !errors.Is(err, messaging.ErrMooringPhotoDraftConflict) {
		t.Fatalf("sweep tampered draft key: expected ErrMooringPhotoDraftConflict, got %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM mooring_photo_drafts WHERE id = $1`, tamperedDraftID); err != nil {
		t.Fatal(err)
	}

	// Sweep cleanly removes expired cancellation tombstone rows (empty storage keys).
	if _, err := pool.Exec(ctx, `UPDATE mooring_photo_drafts SET expires_at = now() - interval '2 hours' WHERE id = $1`, tombstoneID); err != nil {
		t.Fatal(err)
	}
	if err := svc.SweepMooringPhotoDrafts(ctx, tidA, time.Now().UTC()); err != nil {
		t.Fatalf("sweep expired tombstone: %v", err)
	}
	svc.WaitThreadEmails()
}

func TestMooringEmailDeliveryTrackingAndInlineCID(t *testing.T) {
	t.Parallel()
	mailer := &captureMooringMailer{}
	ctx, pool, store, svc, blob, tidA, _ := seedPhotoFixture(t, mailer)

	adminID, adminIdent := seedMember(ctx, t, pool, tidA, "hm3@ptown.test", "Harbormaster Sam", "admin")
	deactAdminID, _ := seedMember(ctx, t, pool, tidA, "former-admin@ptown.test", "Former Admin", "admin")
	if _, err := pool.Exec(ctx, `UPDATE users SET status = 'deactivated' WHERE id = $1`, deactAdminID); err != nil {
		t.Fatal(err)
	}
	holderID, holderIdent := seedMember(ctx, t, pool, tidA, "claimed@ptown.test", "Claimed Carl", "user")
	if _, err := pool.Exec(ctx, `UPDATE identities SET password_hash = 'argon2id-hash' WHERE id = $1`, holderIdent); err != nil {
		t.Fatal(err)
	}
	unclaimedID, _ := seedMember(ctx, t, pool, tidA, "unclaimed@ptown.test", "Unclaimed Uma", "user")
	phoneOnlyID, _ := seedMemberNoEmail(ctx, t, pool, tidA, "+15085550222", "Phone Pat", "user")

	mooringClaimed := seedMooring(ctx, t, pool, tidA, &holderID, "M-301")
	mooringUnclaimed := seedMooring(ctx, t, pool, tidA, &unclaimedID, "M-302")
	mooringPhone := seedMooring(ctx, t, pool, tidA, &phoneOnlyID, "M-303")
	staff := messaging.Sender{MemberID: &adminID, IdentityID: &adminIdent, Email: "hm3@ptown.test"}

	// 1. In-app only (EmailChoice = false): email_requested = false, email_status = nil, 0 emails.
	_, inAppMsg, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff, mooringClaimed, messaging.SendMooringMessageOptions{
		Body:        "In-app note only",
		EmailChoice: boolPtr(false),
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.WaitThreadEmails()
	if inAppMsg.EmailRequested == nil || *inAppMsg.EmailRequested || inAppMsg.EmailStatus != nil {
		t.Fatalf("in-app only email fields: req=%v status=%v", inAppMsg.EmailRequested, inAppMsg.EmailStatus)
	}
	if len(mailer.emails()) != 0 {
		t.Fatalf("expected 0 emails for in-app only, got %d", len(mailer.emails()))
	}

	// 2. Omitted EmailChoice with no email address -> saved with email_requested=true, email_status='unavailable'.
	_, unavailMsg, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff, mooringPhone, messaging.SendMooringMessageOptions{
		Body: "Phone-only holder note",
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.WaitThreadEmails()
	if unavailMsg.EmailRequested == nil || !*unavailMsg.EmailRequested || unavailMsg.EmailStatus == nil || *unavailMsg.EmailStatus != "unavailable" {
		t.Fatalf("expected unavailable status: req=%v status=%v", unavailMsg.EmailRequested, unavailMsg.EmailStatus)
	}
	// Explicit EmailChoice=true when mailer==nil -> refused.
	noMailerSvc := messaging.NewService(store, nil, nil)
	if _, _, err := noMailerSvc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff, mooringClaimed, messaging.SendMooringMessageOptions{
		Body:        "Needs mailer",
		EmailChoice: boolPtr(true),
	}); !errors.Is(err, messaging.ErrMooringEmailUnavailable) {
		t.Fatalf("explicit email with nil mailer: got %v", err)
	}

	// 3. Happy path with 6 photos (2 gallery + 4 drafts) -> 5 inline CIDs + "1 more photo" + tracked email_messages row.
	g1 := seedGalleryPhoto(ctx, t, pool, blob, tidA, mooringClaimed, adminIdent, adminID, messaging.MooringPhotoKindInspection, "G1", testJPEGBytes(t, 200, 10, 10))
	g2 := seedGalleryPhoto(ctx, t, pool, blob, tidA, mooringClaimed, adminIdent, adminID, messaging.MooringPhotoKindHardware, "G2", testJPEGBytes(t, 10, 200, 10))
	var draftIDs []uuid.UUID
	for i := 0; i < 4; i++ {
		did := uuid.New()
		if _, err := svc.StageMooringPhotoDraft(ctx, tidA, mooringClaimed, did, true, adminIdent, &adminID, messaging.MooringPhotoUpload{
			ContentType: "image/png", Data: testPNGBytes(t, uint8(40*i), 100, 200),
		}); err != nil {
			t.Fatal(err)
		}
		draftIDs = append(draftIDs, did)
	}
	_, sentMsg, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff, mooringClaimed, messaging.SendMooringMessageOptions{
		Body:          "Inspect the chain and pennant.",
		AsksReply:     true,
		EmailChoice:   boolPtr(true),
		PhotoIDs:      []uuid.UUID{g1, g2},
		PhotoDraftIDs: draftIDs,
	})
	if err != nil {
		t.Fatalf("happy path 6 photos: %v", err)
	}
	if sentMsg.EmailStatus == nil || *sentMsg.EmailStatus != "pending" {
		t.Fatalf("expected initial pending status, got %v", sentMsg.EmailStatus)
	}
	svc.WaitThreadEmails()

	var dbEmailStatus string
	if err := pool.QueryRow(ctx, `SELECT email_status FROM mooring_messages WHERE id = $1`, sentMsg.ID).Scan(&dbEmailStatus); err != nil || dbEmailStatus != "sent" {
		t.Fatalf("expected email_status=sent after delivery, got %q err=%v", dbEmailStatus, err)
	}
	var emailMsgCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM email_messages WHERE tenant_id = $1 AND kind = 'mooring_message' AND recipient_user_id = $2`, tidA, holderID).Scan(&emailMsgCount); err != nil || emailMsgCount != 1 {
		t.Fatalf("expected 1 email_messages row, got %d err=%v", emailMsgCount, err)
	}
	emails := mailer.emails()
	if len(emails) != 1 {
		t.Fatalf("expected 1 email sent, got %d", len(emails))
	}
	em := emails[0]
	if em.To != "claimed@ptown.test" || !em.Track || len(em.Inline) != messaging.MaxMooringInlinePhotos {
		t.Fatalf("unexpected email metadata: to=%q track=%v inline=%d", em.To, em.Track, len(em.Inline))
	}
	for i := 1; i <= 5; i++ {
		cid := fmt.Sprintf("p%d", i)
		if em.Inline[i-1].ContentID != cid || !strings.Contains(em.HTMLBody, `src="cid:`+cid+`"`) {
			t.Fatalf("missing inline CID %s", cid)
		}
	}
	if !strings.Contains(em.TextBody, "There is 1 more photo in your mooring conversation.") {
		t.Fatalf("expected 1 more photo line, got text: %s", em.TextBody)
	}
	wantURL := "https://pierkeeper.com/mp-a/account/messages/moorings/" + mooringClaimed.String()
	if !strings.Contains(em.HTMLBody, wantURL) || !strings.Contains(em.TextBody, wantURL) {
		t.Fatalf("expected button URL %s in email", wantURL)
	}

	// 4. Unclaimed holder gets claim link and Track=false.
	mailer.reset()
	svc.SetClaimLinker(func(_ context.Context, base, addr, next string) (string, error) {
		return base + "/claim?token=secret&email=" + addr + "&next=" + next, nil
	})
	_, unclaimedMsg, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff, mooringUnclaimed, messaging.SendMooringMessageOptions{
		Body: "Welcome aboard.",
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.WaitThreadEmails()
	if err := pool.QueryRow(ctx, `SELECT email_status FROM mooring_messages WHERE id = $1`, unclaimedMsg.ID).Scan(&dbEmailStatus); err != nil || dbEmailStatus != "sent" {
		t.Fatalf("unclaimed email_status=%q err=%v", dbEmailStatus, err)
	}
	unclaimedEmails := mailer.emails()
	if len(unclaimedEmails) != 1 || unclaimedEmails[0].Track || !strings.Contains(unclaimedEmails[0].HTMLBody, "Set your password and reply") || !strings.Contains(unclaimedEmails[0].HTMLBody, "/claim?token=secret") {
		t.Fatalf("expected untracked claim link email, got %+v", unclaimedEmails)
	}

	// 5. Suppressed mailer (empty providerID) marks email_status='unavailable' (NOT 'sent').
	mailer.reset()
	mailer.suppress = true
	_, supMsg, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff, mooringClaimed, messaging.SendMooringMessageOptions{
		Body: "Allowlist suppressed",
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.WaitThreadEmails()
	if err := pool.QueryRow(ctx, `SELECT email_status FROM mooring_messages WHERE id = $1`, supMsg.ID).Scan(&dbEmailStatus); err != nil || dbEmailStatus != "unavailable" {
		t.Fatalf("suppressed mailer should record unavailable, got %q err=%v", dbEmailStatus, err)
	}

	// 6. Failing mailer marks email_status='failed' without losing saved message or photos.
	mailer.reset()
	mailer.failErr = errors.New("smtp timeout")
	_, failMsg, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff, mooringClaimed, messaging.SendMooringMessageOptions{
		Body:     "Mailer down",
		PhotoIDs: []uuid.UUID{g1},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.WaitThreadEmails()
	if err := pool.QueryRow(ctx, `SELECT email_status FROM mooring_messages WHERE id = $1`, failMsg.ID).Scan(&dbEmailStatus); err != nil || dbEmailStatus != "failed" {
		t.Fatalf("failing mailer should record failed, got %q err=%v", dbEmailStatus, err)
	}
	thAfterFail, err := svc.MooringThreadForAdmin(ctx, tidA, &adminID, mooringClaimed, holderID)
	if err != nil {
		t.Fatal(err)
	}
	foundFail := false
	for _, m := range thAfterFail.Messages {
		if m.ID == failMsg.ID && len(m.Photos) == 1 && m.EmailStatus != nil && *m.EmailStatus == "failed" {
			foundFail = true
		}
	}
	if !foundFail {
		t.Fatal("failed email must keep saved message and attached photo intact")
	}

	// 7. Holder reply emails active town admins only (not deactivated admin) with /console/moorings/{id} link.
	mailer.reset()
	replyDraft := uuid.New()
	if _, err := svc.StageMooringPhotoDraft(ctx, tidA, mooringClaimed, replyDraft, false, holderIdent, &holderID, messaging.MooringPhotoUpload{
		ContentType: "image/png", Data: testPNGBytes(t, 10, 20, 30),
	}); err != nil {
		t.Fatal(err)
	}
	_, err = svc.ReplyMooringMessageFromHolderWithOptions(ctx, tidA, mooringClaimed, holderID, messaging.ReplyMooringMessageOptions{
		IdentityID:    &holderIdent,
		Body:          "Replaced the pennant today.",
		PhotoDraftIDs: []uuid.UUID{replyDraft},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.WaitThreadEmails()
	adminAlerts := mailer.emails()
	if len(adminAlerts) != 1 || adminAlerts[0].To != "hm3@ptown.test" {
		t.Fatalf("expected 1 active admin alert to hm3@ptown.test, got %+v", adminAlerts)
	}
	wantAdminURL := "https://pierkeeper.com/mp-a/console/moorings/" + mooringClaimed.String()
	if !strings.Contains(adminAlerts[0].HTMLBody, wantAdminURL) || !strings.Contains(adminAlerts[0].TextBody, "Replaced the pennant today.") || !strings.Contains(adminAlerts[0].TextBody, "(1 photo)") {
		t.Fatalf("unexpected admin alert body/url: %s", adminAlerts[0].TextBody)
	}

	// 8. Activity feed links for both staff send and holder reply use /console/moorings/{id} (NOT /admin/harbor).
	feedSvc := feed.NewService(db.NewStore(pool))
	page, err := feedSvc.List(ctx, tidA, feed.Filter{Mooring: &mooringClaimed, IncludeMinor: true})
	if err != nil {
		t.Fatal(err)
	}
	wantFeedLink := "/console/moorings/" + mooringClaimed.String()
	var staffFeedSeen, residentFeedSeen bool
	for _, item := range page.Items {
		if item.Kind == "message.from_staff" {
			staffFeedSeen = true
			if item.Link != wantFeedLink {
				t.Fatalf("staff feed link = %q, want %q", item.Link, wantFeedLink)
			}
		}
		if item.Kind == "message.from_resident" {
			residentFeedSeen = true
			if item.Link != wantFeedLink {
				t.Fatalf("resident feed link = %q, want %q", item.Link, wantFeedLink)
			}
		}
	}
	if !staffFeedSeen || !residentFeedSeen {
		t.Fatalf("expected both staff and resident feed items: staff=%v resident=%v", staffFeedSeen, residentFeedSeen)
	}

	// 9. Seven attached photos (2 gallery + 5 drafts) sends 5 inline CIDs and plural overflow note.
	mailer.reset()
	var fiveDrafts []uuid.UUID
	for i := 0; i < 5; i++ {
		did := uuid.New()
		if _, err := svc.StageMooringPhotoDraft(ctx, tidA, mooringClaimed, did, true, adminIdent, &adminID, messaging.MooringPhotoUpload{
			ContentType: "image/png", Data: testPNGBytes(t, uint8(10+30*i), 50, 90),
		}); err != nil {
			t.Fatal(err)
		}
		fiveDrafts = append(fiveDrafts, did)
	}
	_, sevenMsg, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff, mooringClaimed, messaging.SendMooringMessageOptions{
		PhotoIDs:      []uuid.UUID{g1, g2},
		PhotoDraftIDs: fiveDrafts,
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.WaitThreadEmails()
	sevenEmails := mailer.emails()
	if len(sevenEmails) != 1 || len(sevenEmails[0].Inline) != 5 {
		t.Fatalf("expected 1 email with 5 inline images, got %+v", sevenEmails)
	}
	if !strings.Contains(sevenEmails[0].TextBody, "sent you 7 photos") || !strings.Contains(sevenEmails[0].TextBody, "There are 2 more photos in your mooring conversation.") {
		t.Fatalf("expected photo-only + 2 more photos text, got: %s", sevenEmails[0].TextBody)
	}
	if err := pool.QueryRow(ctx, `SELECT email_status FROM mooring_messages WHERE id = $1`, sevenMsg.ID).Scan(&dbEmailStatus); err != nil || dbEmailStatus != "sent" {
		t.Fatalf("expected sent for 7-photo message, got %q err=%v", dbEmailStatus, err)
	}

	// 10. Photo-only holder reply alerts active admin cleanly.
	mailer.reset()
	holderOnlyDraft := uuid.New()
	if _, err := svc.StageMooringPhotoDraft(ctx, tidA, mooringClaimed, holderOnlyDraft, false, holderIdent, &holderID, messaging.MooringPhotoUpload{
		ContentType: "image/png", Data: testPNGBytes(t, 77, 88, 99),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ReplyMooringMessageFromHolderWithOptions(ctx, tidA, mooringClaimed, holderID, messaging.ReplyMooringMessageOptions{
		IdentityID:    &holderIdent,
		PhotoDraftIDs: []uuid.UUID{holderOnlyDraft},
	}); err != nil {
		t.Fatal(err)
	}
	svc.WaitThreadEmails()
	if ems := mailer.emails(); len(ems) != 1 || !strings.Contains(ems[0].TextBody, "sent 1 photo about mooring M-301") {
		t.Fatalf("expected photo-only admin reply alert, got %+v", ems)
	}
}

func TestMooringMessageIdempotencyAndHolderChanges(t *testing.T) {
	t.Parallel()
	mailer := &captureMooringMailer{}
	ctx, pool, _, svc, blob, tidA, _ := seedPhotoFixture(t, mailer)

	adminID, adminIdent := seedMember(ctx, t, pool, tidA, "hm4@ptown.test", "Harbormaster", "admin")
	holderA, identA := seedMember(ctx, t, pool, tidA, "holdera4@ptown.test", "Holder A", "user")
	holderB, _ := seedMember(ctx, t, pool, tidA, "holderb4@ptown.test", "Holder B", "user")
	mooring := seedMooring(ctx, t, pool, tidA, &holderA, "M-401")
	staff := messaging.Sender{MemberID: &adminID, IdentityID: &adminIdent, Email: "hm4@ptown.test"}

	// 1. Sequential idempotent retry of staff send with draft: zero duplicate messages, drafts, audit, feed, or emails.
	draftID := uuid.New()
	if _, err := svc.StageMooringPhotoDraft(ctx, tidA, mooring, draftID, true, adminIdent, &adminID, messaging.MooringPhotoUpload{
		ContentType: "image/png", Data: testPNGBytes(t, 11, 22, 33),
	}); err != nil {
		t.Fatal(err)
	}
	opts := messaging.SendMooringMessageOptions{
		Body:           "Idempotent staff note",
		AsksReply:      true,
		PhotoDraftIDs:  []uuid.UUID{draftID},
		IdempotencyKey: "staff-req-1",
	}
	_, first, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff, mooring, opts)
	if err != nil {
		t.Fatalf("first staff send: %v", err)
	}
	svc.WaitThreadEmails()
	_, second, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff, mooring, opts)
	if err != nil {
		t.Fatalf("retry staff send: %v", err)
	}
	svc.WaitThreadEmails()
	if first.ID != second.ID || len(second.Photos) != 1 || first.Photos[0].ID != second.Photos[0].ID {
		t.Fatalf("idempotent retry returned different message/photos: first=%+v second=%+v", first, second)
	}
	var msgCount, auditCount, feedCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM mooring_messages WHERE idempotency_key = 'staff-req-1'`).Scan(&msgCount); err != nil || msgCount != 1 {
		t.Fatalf("expected 1 message row, got %d err=%v", msgCount, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM admin_audit_log WHERE tenant_id = $1 AND action = 'mooring.message.send'`, tidA).Scan(&auditCount); err != nil || auditCount != 1 {
		t.Fatalf("expected 1 audit row, got %d err=%v", auditCount, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE tenant_id = $1 AND mooring_id = $2 AND kind = 'message.from_staff'`, tidA, mooring).Scan(&feedCount); err != nil || feedCount != 1 {
		t.Fatalf("expected 1 feed row, got %d err=%v", feedCount, err)
	}
	if len(mailer.emails()) != 1 {
		t.Fatalf("expected exactly 1 email sent across retries, got %d", len(mailer.emails()))
	}

	// 2. Sequential idempotent retry of holder reply.
	mailer.reset()
	replyOpts := messaging.ReplyMooringMessageOptions{
		IdentityID:     &identA,
		Body:           "Idempotent holder reply",
		IdempotencyKey: "holder-req-1",
	}
	r1, err := svc.ReplyMooringMessageFromHolderWithOptions(ctx, tidA, mooring, holderA, replyOpts)
	if err != nil {
		t.Fatal(err)
	}
	svc.WaitThreadEmails()
	r2, err := svc.ReplyMooringMessageFromHolderWithOptions(ctx, tidA, mooring, holderA, replyOpts)
	if err != nil {
		t.Fatal(err)
	}
	svc.WaitThreadEmails()
	if r1.ID != r2.ID || len(mailer.emails()) != 1 {
		t.Fatalf("holder idempotent retry mismatch: r1=%v r2=%v emails=%d", r1.ID, r2.ID, len(mailer.emails()))
	}

	// 3. Concurrent duplicate retries on a brand-new mooring serialize cleanly with 1 row and 1 email.
	mailer.reset()
	freshMooring := seedMooring(ctx, t, pool, tidA, &holderA, "M-CONC")
	const workers = 5
	var wg sync.WaitGroup
	ids := make([]uuid.UUID, workers)
	errs := make([]error, workers)
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, m, e := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff, freshMooring, messaging.SendMooringMessageOptions{
				Body:           "Concurrent retry test",
				IdempotencyKey: "conc-key-1",
			})
			ids[idx] = m.ID
			errs[idx] = e
		}(i)
	}
	close(start)
	wg.Wait()
	svc.WaitThreadEmails()
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("concurrent worker %d failed: %v", i, errs[i])
		}
		if ids[i] != ids[0] {
			t.Fatalf("concurrent worker %d returned different message id %v != %v", i, ids[i], ids[0])
		}
	}
	if len(mailer.emails()) != 1 {
		t.Fatalf("expected 1 email across concurrent retries, got %d", len(mailer.emails()))
	}

	// 4. Holder change BEFORE send (A -> B): resolves Holder B, isolates into Holder B's thread, emails Holder B only.
	mailer.reset()
	if _, err := pool.Exec(ctx, `UPDATE moorings SET owner_user_id = $1 WHERE id = $2`, holderB, mooring); err != nil {
		t.Fatal(err)
	}
	thAfterHandoff, _, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff, mooring, messaging.SendMooringMessageOptions{
		Body: "Hello new Holder B",
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.WaitThreadEmails()
	if thAfterHandoff.HolderUserID != holderB {
		t.Fatalf("expected Holder B %v, got %v", holderB, thAfterHandoff.HolderUserID)
	}
	if ems := mailer.emails(); len(ems) != 1 || ems[0].To != "holderb4@ptown.test" {
		t.Fatalf("expected email only to Holder B, got %+v", ems)
	}

	// 5. Holder change AFTER commit (B -> A): Holder B's message/photos NEVER email Holder A.
	// Also test send-time re-verification directly with removed photo & deactivated recipient!
	mailer.reset()
	handoffMooring := seedMooring(ctx, t, pool, tidA, &holderA, "M-RACE")
	p1 := seedGalleryPhoto(ctx, t, pool, blob, tidA, handoffMooring, adminIdent, adminID, messaging.MooringPhotoKindInspection, "P1", testJPEGBytes(t, 255, 0, 0))
	p2 := seedGalleryPhoto(ctx, t, pool, blob, tidA, handoffMooring, adminIdent, adminID, messaging.MooringPhotoKindInspection, "P2", testJPEGBytes(t, 0, 255, 0))
	_, msgForA, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff, handoffMooring, messaging.SendMooringMessageOptions{
		Body:     "Private to Holder A",
		PhotoIDs: []uuid.UUID{p1, p2},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Immediately switch mooring to Holder B; regardless of timing, Holder B MUST NEVER receive Holder A's email!
	if _, err := pool.Exec(ctx, `UPDATE moorings SET owner_user_id = $1 WHERE id = $2`, holderB, handoffMooring); err != nil {
		t.Fatal(err)
	}
	svc.WaitThreadEmails()
	for _, em := range mailer.emails() {
		if em.To == "holderb4@ptown.test" {
			t.Fatalf("HANDOFF LEAK: Holder A's email was sent to Holder B: %+v", em)
		}
	}
	_ = msgForA

	// 6. Send-time re-verification on photo soft-delete and removed mooring using deterministic direct helper check:
	// Verify that a soft-deleted photo is excluded from inline images when re-checked at send time via a second mooring.
	mailer.reset()
	var msgID uuid.UUID
	var thID uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO mooring_threads (tenant_id, mooring_id, holder_user_id) VALUES ($1, $2, $3) RETURNING id`, tidA, handoffMooring, holderB).Scan(&thID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO mooring_messages (tenant_id, thread_id, author_role, author_name, body, email_requested, email_status) VALUES ($1, $2, 'staff', 'Harbormaster', 'Check', true, 'pending') RETURNING id`, tidA, thID).Scan(&msgID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO mooring_message_photos (tenant_id, message_id, photo_id, position) VALUES ($1, $2, $3, 0), ($1, $2, $4, 1)`, tidA, msgID, p1, p2); err != nil {
		t.Fatal(err)
	}
	// Soft-delete p2 BEFORE triggering send-time verification.
	if _, err := pool.Exec(ctx, `UPDATE mooring_photos SET removed_at = now() WHERE id = $1`, p2); err != nil {
		t.Fatal(err)
	}
	svc.NotifyHolderMooringMessageForTest(ctx, tidA, handoffMooring, thID, msgID, holderB, "Harbormaster", "Check", false, []uuid.UUID{p1, p2})
	ems := mailer.emails()
	if len(ems) != 1 || len(ems[0].Inline) != 1 || ems[0].Inline[0].ContentID != "p1" {
		t.Fatalf("expected only 1 non-deleted inline photo (p1), got %+v", ems)
	}

	// Soft-deleting the ONLY photo of a photo-only message before send marks email_status='unavailable' and sends 0 emails.
	mailer.reset()
	var photoOnlyID uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO mooring_messages (tenant_id, thread_id, author_role, author_name, body, email_requested, email_status) VALUES ($1, $2, 'staff', 'Harbormaster', '', true, 'pending') RETURNING id`, tidA, thID).Scan(&photoOnlyID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO mooring_message_photos (tenant_id, message_id, photo_id, position) VALUES ($1, $2, $3, 0)`, tidA, photoOnlyID, p2); err != nil {
		t.Fatal(err)
	}
	svc.NotifyHolderMooringMessageForTest(ctx, tidA, handoffMooring, thID, photoOnlyID, holderB, "Harbormaster", "", false, []uuid.UUID{p2})
	if len(mailer.emails()) != 0 {
		t.Fatalf("expected 0 emails when photo-only message has 0 visible photos at send time, got %d", len(mailer.emails()))
	}
	var status string
	if err := pool.QueryRow(ctx, `SELECT email_status FROM mooring_messages WHERE id = $1`, photoOnlyID).Scan(&status); err != nil || status != "unavailable" {
		t.Fatalf("expected unavailable status for vanished photo-only email, got %q err=%v", status, err)
	}

	// Send-time check: if the recipient becomes deactivated before delivery, marks unavailable and sends 0 emails.
	mailer.reset()
	var deactMsgID uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO mooring_messages (tenant_id, thread_id, author_role, author_name, body, email_requested, email_status) VALUES ($1, $2, 'staff', 'Harbormaster', 'Blocked before send', true, 'pending') RETURNING id`, tidA, thID).Scan(&deactMsgID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET status = 'deactivated' WHERE id = $1`, holderB); err != nil {
		t.Fatal(err)
	}
	svc.NotifyHolderMooringMessageForTest(ctx, tidA, handoffMooring, thID, deactMsgID, holderB, "Harbormaster", "Blocked before send", false, nil)
	if len(mailer.emails()) != 0 {
		t.Fatalf("deactivated holder should receive 0 emails, got %d", len(mailer.emails()))
	}
	if err := pool.QueryRow(ctx, `SELECT email_status FROM mooring_messages WHERE id = $1`, deactMsgID).Scan(&status); err != nil || status != "unavailable" {
		t.Fatalf("expected unavailable for deactivated holder, got %q err=%v", status, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET status = 'active' WHERE id = $1`, holderB); err != nil {
		t.Fatal(err)
	}

	// Send-time check: if the mooring is removed before delivery, marks unavailable and sends 0 emails.
	mailer.reset()
	var remMsgID uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO mooring_messages (tenant_id, thread_id, author_role, author_name, body, email_requested, email_status) VALUES ($1, $2, 'staff', 'Harbormaster', 'Removed before send', true, 'pending') RETURNING id`, tidA, thID).Scan(&remMsgID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE moorings SET removed_at = now() WHERE id = $1`, handoffMooring); err != nil {
		t.Fatal(err)
	}
	svc.NotifyHolderMooringMessageForTest(ctx, tidA, handoffMooring, thID, remMsgID, holderB, "Harbormaster", "Removed before send", false, nil)
	if len(mailer.emails()) != 0 {
		t.Fatalf("removed mooring should send 0 emails, got %d", len(mailer.emails()))
	}
	if err := pool.QueryRow(ctx, `SELECT email_status FROM mooring_messages WHERE id = $1`, remMsgID).Scan(&status); err != nil || status != "unavailable" {
		t.Fatalf("expected unavailable for removed mooring, got %q err=%v", status, err)
	}
}

func TestMooringStaffIdempotencyAfterHandoffReleaseAndRemoval(t *testing.T) {
	t.Parallel()
	mailer := &captureMooringMailer{}
	ctx, pool, _, svc, _, tidA, _ := seedPhotoFixture(t, mailer)

	adminID, adminIdent := seedMember(ctx, t, pool, tidA, "hm5@ptown.test", "Harbormaster", "admin")
	holderA, _ := seedMember(ctx, t, pool, tidA, "holdera5@ptown.test", "Holder A", "user")
	holderB, _ := seedMember(ctx, t, pool, tidA, "holderb5@ptown.test", "Holder B", "user")
	staff := messaging.Sender{MemberID: &adminID, IdentityID: &adminIdent, Email: "hm5@ptown.test"}

	// 1. Handoff (Holder A -> Holder B) before retry with ExplicitHolderUserID == nil:
	//    Must return Holder A's original thread/message/photos, create no thread for Holder B,
	//    and send zero emails to Holder B.
	mHandoff := seedMooring(ctx, t, pool, tidA, &holderA, "M-HANDOFF-IDEM")
	draftID := uuid.New()
	if _, err := svc.StageMooringPhotoDraft(ctx, tidA, mHandoff, draftID, true, adminIdent, &adminID, messaging.MooringPhotoUpload{
		ContentType: "image/png", Data: testPNGBytes(t, 44, 88, 132),
	}); err != nil {
		t.Fatal(err)
	}
	handoffOpts := messaging.SendMooringMessageOptions{
		Body:           "Confidential note for Holder A",
		AsksReply:      true,
		PhotoDraftIDs:  []uuid.UUID{draftID},
		IdempotencyKey: "staff-handoff-key",
	}
	thFirst, msgFirst, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff, mHandoff, handoffOpts)
	if err != nil {
		t.Fatalf("initial staff send: %v", err)
	}
	svc.WaitThreadEmails()
	if thFirst.HolderUserID != holderA || thFirst.ID == nil || len(msgFirst.Photos) != 1 {
		t.Fatalf("unexpected initial send result: thread=%+v msg=%+v", thFirst, msgFirst)
	}
	if ems := mailer.emails(); len(ems) != 1 || ems[0].To != "holdera5@ptown.test" {
		t.Fatalf("expected 1 email to Holder A, got %+v", ems)
	}

	// Transfer mooring to Holder B before the client retries the exact same request.
	if _, err := pool.Exec(ctx, `UPDATE moorings SET owner_user_id = $1 WHERE id = $2`, holderB, mHandoff); err != nil {
		t.Fatal(err)
	}

	thRetry, msgRetry, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff, mHandoff, handoffOpts)
	if err != nil {
		t.Fatalf("retry after handoff failed: %v", err)
	}
	svc.WaitThreadEmails()
	if thRetry.ID == nil || *thRetry.ID != *thFirst.ID || thRetry.HolderUserID != holderA || msgRetry.ID != msgFirst.ID {
		t.Fatalf("retry crossed threads/holders: first=(%v,%v,%v) retry=(%v,%v,%v)",
			*thFirst.ID, thFirst.HolderUserID, msgFirst.ID, thRetry.ID, thRetry.HolderUserID, msgRetry.ID)
	}
	if len(msgRetry.Photos) != 1 || msgRetry.Photos[0].ID != msgFirst.Photos[0].ID {
		t.Fatalf("retry photos mismatch: first=%+v retry=%+v", msgFirst.Photos, msgRetry.Photos)
	}
	var holderBThreads, totalMsgs int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM mooring_threads WHERE mooring_id = $1 AND holder_user_id = $2`, mHandoff, holderB).Scan(&holderBThreads); err != nil || holderBThreads != 0 {
		t.Fatalf("retry leaked thread creation for Holder B: count=%d err=%v", holderBThreads, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM mooring_messages WHERE idempotency_key = 'staff-handoff-key'`).Scan(&totalMsgs); err != nil || totalMsgs != 1 {
		t.Fatalf("expected 1 message row, got %d err=%v", totalMsgs, err)
	}
	if ems := mailer.emails(); len(ems) != 1 {
		t.Fatalf("retry after handoff must send 0 extra emails, total=%d (%+v)", len(ems), ems)
	}

	// 2. Mooring release (owner_user_id = NULL) and soft-removal (removed_at != NULL) before retry:
	//    Must return Holder A's original thread/message cleanly with 0 extra emails.
	mRelease := seedMooring(ctx, t, pool, tidA, &holderA, "M-RELEASE-IDEM")
	relOpts := messaging.SendMooringMessageOptions{
		Body:           "Note before release and removal",
		IdempotencyKey: "staff-release-key",
	}
	thRelFirst, msgRelFirst, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff, mRelease, relOpts)
	if err != nil {
		t.Fatalf("initial send before release: %v", err)
	}
	svc.WaitThreadEmails()

	if _, err := pool.Exec(ctx, `UPDATE moorings SET owner_user_id = NULL, status = 'available' WHERE id = $1`, mRelease); err != nil {
		t.Fatal(err)
	}
	thRelRetry, msgRelRetry, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff, mRelease, relOpts)
	if err != nil {
		t.Fatalf("retry after release failed: %v", err)
	}
	if thRelRetry.ID == nil || *thRelRetry.ID != *thRelFirst.ID || thRelRetry.HolderUserID != holderA || msgRelRetry.ID != msgRelFirst.ID || thRelRetry.MooringRemoved || !thRelRetry.CanSend {
		t.Fatalf("unexpected retry-after-release result: %+v msg=%+v", thRelRetry, msgRelRetry)
	}

	if _, err := pool.Exec(ctx, `UPDATE moorings SET removed_at = now() WHERE id = $1`, mRelease); err != nil {
		t.Fatal(err)
	}
	thRemRetry, msgRemRetry, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff, mRelease, relOpts)
	if err != nil {
		t.Fatalf("retry after removal failed: %v", err)
	}
	svc.WaitThreadEmails()
	if thRemRetry.ID == nil || *thRemRetry.ID != *thRelFirst.ID || thRemRetry.HolderUserID != holderA || msgRemRetry.ID != msgRelFirst.ID || !thRemRetry.MooringRemoved || thRemRetry.CanSend {
		t.Fatalf("unexpected retry-after-removal result: %+v msg=%+v", thRemRetry, msgRemRetry)
	}
	if ems := mailer.emails(); len(ems) != 2 {
		t.Fatalf("expected exactly 2 total emails (1 handoff + 1 release), got %d", len(ems))
	}

	// 3. claimLink failure logs and falls back cleanly to standard View and reply button.
	mailer.reset()
	unclaimedHolder, _ := seedMember(ctx, t, pool, tidA, "unclaimed5@ptown.test", "Unclaimed Holder", "user")
	if _, err := pool.Exec(ctx, `UPDATE identities SET password_hash = NULL WHERE id = (SELECT identity_id FROM users WHERE id = $1)`, unclaimedHolder); err != nil {
		t.Fatal(err)
	}
	mUnclaimed := seedMooring(ctx, t, pool, tidA, &unclaimedHolder, "M-CLAIM-ERR")
	svc.SetClaimLinker(func(context.Context, string, string, string) (string, error) {
		return "", errors.New("token mint failure")
	})
	_, claimFallbackMsg, err := svc.SendMooringMessageFromStaffWithOptions(ctx, tidA, staff, mUnclaimed, messaging.SendMooringMessageOptions{
		Body: "Fallback test",
	})
	if err != nil {
		t.Fatalf("send with failing claimLink: %v", err)
	}
	svc.WaitThreadEmails()
	var emailStatus string
	if err := pool.QueryRow(ctx, `SELECT email_status FROM mooring_messages WHERE id = $1`, claimFallbackMsg.ID).Scan(&emailStatus); err != nil || emailStatus != "sent" {
		t.Fatalf("expected sent status on claimLink fallback, got %q err=%v", emailStatus, err)
	}
	ems := mailer.emails()
	if len(ems) != 1 || !ems[0].Track || !strings.Contains(ems[0].HTMLBody, "View and reply") {
		t.Fatalf("expected tracked View and reply fallback email, got %+v", ems)
	}
}

