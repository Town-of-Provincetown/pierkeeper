package attachments_test

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/attachments"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/config"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

func testPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	im := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			im.Set(x, y, color.RGBA{R: 12, G: 35, B: 60, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, im); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func readContent(t *testing.T, c *attachments.Content) []byte {
	t.Helper()
	defer c.Close()
	b, err := io.ReadAll(c)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestAttachmentEvidenceLifecycleAndValidation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	var tidA, tidB, identID uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('att-a', 'Town A') RETURNING id`).Scan(&tidA); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('att-b', 'Town B') RETURNING id`).Scan(&tidB); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO identities (display_name, status) VALUES ('Officer Reed', 'active') RETURNING id`).Scan(&identID); err != nil {
		t.Fatal(err)
	}

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	defer appPool.Close()

	store := db.NewStore(appPool)
	blob, err := storage.New(config.Config{StagingDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	svc := attachments.NewService(store, blob)

	entityID := uuid.New()
	now := time.Now().UTC().Truncate(time.Second)
	pngBytes := testPNG(t, 32, 24)

	photo, err := svc.UploadFile(ctx, tidA, attachments.UploadFileInput{
		EntityType:            attachments.EntityLogEntry,
		EntityID:              entityID,
		Caption:               "Broken cleat",
		OriginalFilename:      "cleat.png",
		UploaderIdentityID:    identID,
		CollectedByIdentityID: &identID,
		CollectedByName:       "Officer Reed",
		CollectedAt:           &now,
		CollectedLocation:     "MacMillan Float C",
		EvidenceTag:           "EV-001",
		Source:                attachments.BytesSource(pngBytes),
	})
	if err != nil {
		t.Fatalf("upload photo: %v", err)
	}
	if photo.Kind != attachments.KindPhoto || photo.ContentType != "image/png" {
		t.Fatalf("unexpected photo metadata: %+v", photo)
	}
	if photo.Width <= 0 || photo.Height <= 0 || photo.EvidenceTag != "EV-001" {
		t.Fatalf("unexpected photo dimensions or tag: %+v", photo)
	}

	got, gotCT, gotName, err := svc.GetFile(ctx, tidA, photo.ID, false)
	if err != nil {
		t.Fatalf("get photo full: %v", err)
	}
	if got.Size != int64(len(pngBytes)) {
		t.Fatalf("size = %d, want %d", got.Size, len(pngBytes))
	}
	gotBytes := readContent(t, got)
	if gotCT != "image/png" || gotName != "cleat.png" || !bytes.Equal(gotBytes, pngBytes) {
		t.Fatalf("full photo mismatch: ct=%q name=%q len=%d", gotCT, gotName, len(gotBytes))
	}

	small, thumbCT, _, err := svc.GetFile(ctx, tidA, photo.ID, true)
	if err != nil {
		t.Fatalf("get photo thumb: %v", err)
	}
	thumbBytes := readContent(t, small)
	if thumbCT != "image/jpeg" || len(thumbBytes) == 0 {
		t.Fatalf("unexpected thumb result: ct=%q len=%d", thumbCT, len(thumbBytes))
	}

	if _, _, _, err := svc.GetFile(ctx, tidB, photo.ID, false); !errors.Is(err, attachments.ErrNotFound) {
		t.Fatalf("cross-tenant GetFile want ErrNotFound, got %v", err)
	}

	pdfBytes := []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\ntrailer\n<<>>\n%%EOF\n")
	pdfAtt, err := svc.UploadFile(ctx, tidA, attachments.UploadFileInput{
		EntityType:         attachments.EntityIncident,
		EntityID:           entityID,
		Caption:            "Harbor statement",
		OriginalFilename:   "statement.pdf",
		UploaderIdentityID: identID,
		CollectedByName:    "Officer Reed",
		Source:             attachments.BytesSource(pdfBytes),
	})
	if err != nil {
		t.Fatalf("upload pdf: %v", err)
	}
	if pdfAtt.Kind != attachments.KindDocument || pdfAtt.ContentType != "application/pdf" {
		t.Fatalf("unexpected pdf metadata: %+v", pdfAtt)
	}

	csvBytes := []byte("time,note\n09:00,all clear\n")
	csvAtt, err := svc.UploadFile(ctx, tidA, attachments.UploadFileInput{
		EntityType:         attachments.EntityIncident,
		EntityID:           entityID,
		OriginalFilename:   "watch.csv",
		UploaderIdentityID: identID,
		Source:             attachments.BytesSource(csvBytes),
	})
	if err != nil {
		t.Fatalf("upload csv: %v", err)
	}
	if csvAtt.Kind != attachments.KindDocument || csvAtt.ContentType != "text/csv; charset=utf-8" {
		t.Fatalf("unexpected csv metadata: %+v", csvAtt)
	}

	staged, cleanup, err := svc.StageFile(ctx, tidA, attachments.UploadFileInput{
		EntityType:         attachments.EntityLogEntry,
		EntityID:           entityID,
		OriginalFilename:   "log.txt",
		UploaderIdentityID: identID,
		Source:             attachments.BytesSource([]byte("Patrol completed without incident.")),
	})
	if err != nil {
		t.Fatalf("stage txt: %v", err)
	}
	var txAtt attachments.Attachment
	if err := store.WithTenantTx(ctx, tidA, func(q *gen.Queries) error {
		var e error
		txAtt, e = svc.CreateEvidenceTx(ctx, q, staged)
		return e
	}); err != nil {
		cleanup()
		t.Fatalf("CreateEvidenceTx: %v", err)
	}
	if txAtt.ContentType != "text/plain; charset=utf-8" {
		t.Fatalf("unexpected txt content type: %q", txAtt.ContentType)
	}

	byEntity, err := svc.ListForEntities(ctx, tidA, attachments.EntityLogEntry, []uuid.UUID{entityID})
	if err != nil {
		t.Fatalf("ListForEntities: %v", err)
	}
	if len(byEntity[entityID]) != 2 {
		t.Fatalf("want 2 log entry attachments, got %d", len(byEntity[entityID]))
	}

	byIDs, err := svc.ListByIDs(ctx, tidA, []uuid.UUID{photo.ID, pdfAtt.ID, txAtt.ID})
	if err != nil {
		t.Fatalf("ListByIDs: %v", err)
	}
	if len(byIDs) != 3 {
		t.Fatalf("want 3 attachments from ListByIDs, got %d", len(byIDs))
	}

	stagedRollback, cleanupRollback, err := svc.StageFile(ctx, tidA, attachments.UploadFileInput{
		EntityType:         attachments.EntityLogEntry,
		EntityID:           entityID,
		OriginalFilename:   "cleanup.txt",
		UploaderIdentityID: identID,
		Source:             attachments.BytesSource([]byte("temporary")),
	})
	if err != nil {
		t.Fatalf("stage cleanup: %v", err)
	}
	cleanupRollback()
	if _, _, _, err := svc.ReadBlob(ctx, stagedRollback.Params.StorageKey, "", "text/plain; charset=utf-8", "cleanup.txt", false); err == nil {
		t.Fatal("expected deleted staged blob read to fail after cleanup")
	}

	// Every type is accepted. A type that a browser could run is stored as plain bytes, and only
	// an image that the server can decode is a photo.
	accepted := []struct {
		name, file, wantType string
		raw                  []byte
	}{
		{"html page", "page.html", "application/octet-stream", []byte("<html><script>alert(1)</script></html>")},
		{"svg picture", "logo.svg", "application/octet-stream", []byte(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg"></svg>`)},
		{"damaged png", "fake.png", "application/octet-stream", []byte("\x89PNG\r\n\x1a\nnot-a-valid-png")},
		{"word file", "letter.docx", "application/octet-stream", []byte("PK\x03\x04 word")},
		{"video", "dock.mp4", "application/octet-stream", append([]byte{0, 0, 0, 24}, []byte("ftypmp42\x00\x00\x00\x00mp42isom")...)},
		{"script", "tool.js", "text/plain; charset=utf-8", []byte("alert(1)")},
	}
	for _, tc := range accepted {
		att, err := svc.UploadFile(ctx, tidA, attachments.UploadFileInput{
			EntityType: attachments.EntityLogEntry, EntityID: entityID, OriginalFilename: tc.file,
			UploaderIdentityID: identID, Source: attachments.BytesSource(tc.raw),
		})
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if att.Kind != attachments.KindDocument || att.ContentType != tc.wantType || att.OriginalFilename != tc.file || att.SizeBytes != int64(len(tc.raw)) {
			t.Fatalf("%s: unexpected attachment %+v", tc.name, att)
		}
		body, _, _, err := svc.GetFile(ctx, tidA, att.ID, false)
		if err != nil || !bytes.Equal(readContent(t, body), tc.raw) {
			t.Fatalf("%s: the stored bytes differ (%v)", tc.name, err)
		}
	}

	long, err := svc.UploadFile(ctx, tidA, attachments.UploadFileInput{
		EntityType: attachments.EntityLogEntry, EntityID: entityID, OriginalFilename: strings.Repeat("é", 200) + ".xlsx",
		UploaderIdentityID: identID, Source: attachments.BytesSource([]byte("PK\x03\x04")),
	})
	if err != nil || utf8.RuneCountInString(long.OriginalFilename) != 160 || !strings.HasSuffix(long.OriginalFilename, ".xlsx") {
		t.Fatalf("long name = %q, %v; want 160 characters that end in .xlsx", long.OriginalFilename, err)
	}

	unread := attachments.Source{Size: 10, Open: func() (io.ReadSeekCloser, error) { return nil, errors.New("gone") }}
	tooLarge := attachments.BytesSource([]byte("x"))
	tooLarge.Size = attachments.MaxFileBytes + 1
	for _, tc := range []struct {
		name string
		src  attachments.Source
		want error
	}{
		{"empty file", attachments.BytesSource(nil), attachments.ErrInvalidFile},
		{"no file", attachments.Source{}, attachments.ErrInvalidFile},
		{"unreadable file", unread, attachments.ErrInvalidFile},
		{"over 100 MB", tooLarge, attachments.ErrFileTooLarge},
	} {
		if _, err := svc.UploadFile(ctx, tidA, attachments.UploadFileInput{
			EntityType: attachments.EntityLogEntry, EntityID: entityID, OriginalFilename: "a.txt",
			UploaderIdentityID: identID, Source: tc.src,
		}); !errors.Is(err, tc.want) {
			t.Fatalf("%s: got %v, want %v", tc.name, err, tc.want)
		}
	}

	noStorageSvc := attachments.NewService(store, nil)
	if _, err := noStorageSvc.UploadFile(ctx, tidA, attachments.UploadFileInput{
		EntityType:         attachments.EntityLogEntry,
		EntityID:           entityID,
		OriginalFilename:   "a.txt",
		UploaderIdentityID: identID,
		Source:             attachments.BytesSource([]byte("ok")),
	}); !errors.Is(err, attachments.ErrNoStorage) {
		t.Fatalf("nil storage upload: want ErrNoStorage, got %v", err)
	}
	if _, _, _, err := noStorageSvc.GetFile(ctx, tidA, photo.ID, false); !errors.Is(err, attachments.ErrNoStorage) {
		t.Fatalf("nil storage get: want ErrNoStorage, got %v", err)
	}
}
