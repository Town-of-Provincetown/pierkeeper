package api_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tracker"
)

type trackerFileJSON struct {
	Id, Filename, ContentType, UploaderName string
	CommentId                               *string
	SizeBytes                               int64
}

type trackerItemFilesJSON struct {
	Number      int
	Attachments []trackerFileJSON
}

// trackerPNG is the start of a real PNG file: the server finds the type in these bytes.
var trackerPNG = append([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), make([]byte, 64)...)

// TestTrackerAttachmentsE2E drives part 3 of the tracker over HTTP (#304): a super user
// attaches files to an item and to a comment, the server checks the real type and the size,
// only a super user opens a file, removing a file removes it from the bucket, and each add and
// removal writes an audit row and a line in the history.
func TestTrackerAttachmentsE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	hash, err := auth.Hash("superadminpw12")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `WITH i AS (INSERT INTO identities (password_hash,is_platform_admin,status)
		VALUES ($1,true,'active') RETURNING id) INSERT INTO identity_emails (identity_id,email,is_primary,verified_at) SELECT id,'ops@harbor.app',true,now() FROM i`, hash); err != nil {
		t.Fatal(err)
	}
	ops := e.anon(t, "")
	if r := ops.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("login: %d", r.StatusCode)
	}
	var item trackerItemFilesJSON
	decodeStatus(t, ops.post("/api/v1/admin/tracker/items", obj("kind", "bug", "title", "Map is blank", "whatHappened", "The map is white.")), 201, &item)
	if item.Attachments == nil || len(item.Attachments) != 0 {
		t.Fatalf("a new item has an empty list of files: %+v", item.Attachments)
	}
	base := fmt.Sprintf("/api/v1/admin/tracker/items/%d/attachments", item.Number)

	// A screenshot on the item. The browser says octet-stream; the server finds the PNG.
	decodeStatus(t, uploadTo(ops, base, "application/octet-stream", "screen 1.png", trackerPNG, nil), 201, &item)
	if len(item.Attachments) != 1 {
		t.Fatalf("files: %+v", item.Attachments)
	}
	shot := item.Attachments[0]
	if shot.Filename != "screen 1.png" || shot.ContentType != "image/png" || shot.CommentId != nil ||
		shot.UploaderName != "ops@harbor.app" || shot.SizeBytes != int64(len(trackerPNG)) {
		t.Fatalf("screenshot: %+v", shot)
	}

	// A text file on a comment.
	var tl []trackerEntryJSON
	decodeStatus(t, ops.post(fmt.Sprintf("/api/v1/admin/tracker/items/%d/comments", item.Number), obj("body", "The log is attached.")), 201, &tl)
	commentID := tl[len(tl)-1].Id
	decodeStatus(t, uploadTo(ops, base, "text/plain", "console.txt", []byte("TypeError: map is undefined\n"), map[string]string{"commentId": commentID}), 201, &item)
	if len(item.Attachments) != 2 || item.Attachments[1].CommentId == nil || *item.Attachments[1].CommentId != commentID ||
		item.Attachments[1].ContentType != "text/plain" {
		t.Fatalf("comment file: %+v", item.Attachments)
	}

	// Each refusal says what was wrong and names the field.
	for _, c := range []struct {
		name, ctype, filename string
		data                  []byte
		fields                map[string]string
		code                  int
		field                 string
	}{
		{"html", "image/png", "evil.png", []byte("<html><script>alert(1)</script></html>"), nil, 400, "file"},
		{"zip", "application/pdf", "a.pdf", []byte("PK\x03\x04 a zip file"), nil, 400, "file"},
		{"empty", "text/plain", "a.txt", nil, nil, 400, "file"},
		{"too large", "application/pdf", "big.pdf", append([]byte("%PDF-1.4 "), make([]byte, 25<<20)...), nil, 400, "file"},
		{"far too large", "application/pdf", "big.pdf", make([]byte, 27<<20), nil, 413, "file"},
		{"bad comment", "image/png", "a.png", trackerPNG, map[string]string{"commentId": "x"}, 400, "commentId"},
	} {
		r := uploadTo(ops, base, c.ctype, c.filename, c.data, c.fields)
		var bad struct{ Message, Field string }
		decodeStatus(t, r, c.code, &bad)
		if bad.Field != c.field || bad.Message == "" {
			t.Fatalf("%s: %+v", c.name, bad)
		}
	}
	// A comment of another item, or an item that does not exist: 404.
	var other trackerItemFilesJSON
	decodeStatus(t, ops.post("/api/v1/admin/tracker/items", obj("kind", "feature", "title", "Other", "whatItDoes", "x")), 201, &other)
	if r := uploadTo(ops, fmt.Sprintf("/api/v1/admin/tracker/items/%d/attachments", other.Number), "image/png", "a.png", trackerPNG,
		map[string]string{"commentId": commentID}); r.StatusCode != 404 {
		t.Fatalf("comment of another item: %d", r.StatusCode)
	}
	if r := uploadTo(ops, "/api/v1/admin/tracker/items/9999/attachments", "image/png", "a.png", trackerPNG, nil); r.StatusCode != 404 {
		t.Fatalf("no item: %d", r.StatusCode)
	}
	if r := uploadTo(ops, base, "image/png", "", nil, nil); r.StatusCode != 400 {
		t.Fatalf("no file part: %d", r.StatusCode)
	}

	// The file opens with the type that the server found, and nosniff.
	fileURL := fmt.Sprintf("%s/%s/file", base, shot.Id)
	r := ops.get(fileURL)
	body, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if r.StatusCode != 200 || !bytes.Equal(body, trackerPNG) || r.Header.Get("Content-Type") != "image/png" ||
		r.Header.Get("X-Content-Type-Options") != "nosniff" || r.Header.Get("Cache-Control") != "private, no-store" ||
		r.Header.Get("Content-Disposition") != `inline; filename="screen 1.png"` {
		t.Fatalf("open: %d %v", r.StatusCode, r.Header)
	}
	if r := ops.get(fileURL + "?download=1"); r.Header.Get("Content-Disposition") != `attachment; filename="screen 1.png"` {
		t.Fatalf("download: %v", r.Header.Get("Content-Disposition"))
	}
	if r := ops.get(fmt.Sprintf("/api/v1/admin/tracker/items/%d/attachments/%s/file", other.Number, shot.Id)); r.StatusCode != 404 {
		t.Fatalf("a file through another item: %d", r.StatusCode)
	}

	// Only a super user opens, adds or removes a file.
	boss := e.anon(t, "ptown")
	if r := boss.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	if r := boss.get(fileURL); r.StatusCode != 403 {
		t.Fatalf("town admin opens a file: %d", r.StatusCode)
	}
	if r := uploadTo(boss, base, "image/png", "a.png", trackerPNG, nil); r.StatusCode != 403 {
		t.Fatalf("town admin adds a file: %d", r.StatusCode)
	}
	if r := boss.del(fmt.Sprintf("%s/%s", base, shot.Id)); r.StatusCode != 403 {
		t.Fatalf("town admin removes a file: %d", r.StatusCode)
	}
	if r := e.anon(t, "").get(fileURL); r.StatusCode != 401 && r.StatusCode != 403 {
		t.Fatalf("anonymous opens a file: %d", r.StatusCode)
	}

	// Remove the screenshot: the row, then the file in the bucket.
	var key string
	if err := e.superPool.QueryRow(ctx, `SELECT storage_key FROM tracker_attachments WHERE id = $1`, shot.Id).Scan(&key); err != nil {
		t.Fatal(err)
	}
	decodeStatus(t, ops.del(fmt.Sprintf("%s/%s", base, shot.Id)), 200, &item)
	if len(item.Attachments) != 1 || item.Attachments[0].Filename != "console.txt" {
		t.Fatalf("after the removal: %+v", item.Attachments)
	}
	if rc, err := e.blob.Get(ctx, key); err == nil {
		rc.Close()
		t.Fatal("the removed file is still in the bucket")
	}
	if r := ops.get(fileURL); r.StatusCode != http.StatusNotFound {
		t.Fatalf("a removed file: %d", r.StatusCode)
	}
	if r := ops.del(fmt.Sprintf("%s/%s", base, shot.Id)); r.StatusCode != 404 {
		t.Fatalf("remove twice: %d", r.StatusCode)
	}

	// The file of the comment goes the same way.
	decodeStatus(t, ops.del(fmt.Sprintf("%s/%s", base, item.Attachments[0].Id)), 200, &item)
	if len(item.Attachments) != 0 {
		t.Fatalf("after the second removal: %+v", item.Attachments)
	}
	if r := ops.get(fmt.Sprintf("/api/v1/admin/tracker/items/9999/attachments/%s/file", shot.Id)); r.StatusCode != 404 {
		t.Fatalf("a file of no item: %d", r.StatusCode)
	}
	if r := ops.get(base + "/not-a-uuid/file"); r.StatusCode != 404 {
		t.Fatalf("a bad file id: %d", r.StatusCode)
	}
	if r := ops.post(base, obj("file", "x")); r.StatusCode != 400 {
		t.Fatalf("a body that is not a form: %d", r.StatusCode)
	}

	// The history and the audit log.
	decodeStatus(t, ops.get(fmt.Sprintf("/api/v1/admin/tracker/items/%d/timeline", item.Number)), 200, &tl)
	var lines []string
	for _, en := range tl {
		if en.Type == "file_added" {
			lines = append(lines, "+"+en.Changes[0].To)
		}
		if en.Type == "file_removed" {
			lines = append(lines, "-"+en.Changes[0].From)
		}
	}
	if fmt.Sprint(lines) != "[+screen 1.png +console.txt -screen 1.png -console.txt]" {
		t.Fatalf("history: %v", lines)
	}
	var adds, removes int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE action = 'tracker.attachment.add'),
		count(*) FILTER (WHERE action = 'tracker.attachment.remove') FROM platform_audit_log`).Scan(&adds, &removes); err != nil {
		t.Fatal(err)
	}
	if adds != 2 || removes != 2 {
		t.Fatalf("audit rows: %d adds, %d removes", adds, removes)
	}
}

// brokenBlob is a bucket that fails: every Put, Get and Delete returns an error.
type brokenBlob struct{}

func (brokenBlob) Put(context.Context, string, io.Reader, int64) error {
	return errors.New("bucket down")
}
func (brokenBlob) Get(context.Context, string) (io.ReadCloser, error) {
	return nil, errors.New("bucket down")
}
func (brokenBlob) Delete(context.Context, string) error { return errors.New("bucket down") }

// When the bucket fails, an upload is a 500 with a generic message and writes no row, a file
// does not open, and a removal still removes the row (the bucket error is only logged).
func TestTrackerAttachmentsBrokenBucketE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	hash, err := auth.Hash("superadminpw12")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `WITH i AS (INSERT INTO identities (password_hash,is_platform_admin,status)
		VALUES ($1,true,'active') RETURNING id) INSERT INTO identity_emails (identity_id,email,is_primary,verified_at) SELECT id,'ops@harbor.app',true,now() FROM i`, hash); err != nil {
		t.Fatal(err)
	}
	ops := e.anon(t, "")
	if r := ops.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("login: %d", r.StatusCode)
	}
	var item trackerItemFilesJSON
	decodeStatus(t, ops.post("/api/v1/admin/tracker/items", obj("kind", "bug", "title", "x", "whatHappened", "y")), 201, &item)
	base := fmt.Sprintf("/api/v1/admin/tracker/items/%d/attachments", item.Number)
	// A file stored while the bucket worked.
	decodeStatus(t, uploadTo(ops, base, "image/png", "a.png", trackerPNG, nil), 201, &item)

	broken := tracker.NewService(e.store)
	broken.SetBlob(brokenBlob{})
	e.srv.SetTracker(broken)
	var bad struct{ Message string }
	decodeStatus(t, uploadTo(ops, base, "image/png", "b.png", trackerPNG, nil), 500, &bad)
	if bad.Message != "The file could not be saved. Please try again." {
		t.Fatalf("message: %q", bad.Message)
	}
	if r := ops.get(fmt.Sprintf("%s/%s/file", base, item.Attachments[0].Id)); r.StatusCode != 500 {
		t.Fatalf("open with a broken bucket: %d", r.StatusCode)
	}
	decodeStatus(t, ops.del(fmt.Sprintf("%s/%s", base, item.Attachments[0].Id)), 200, &item)
	if len(item.Attachments) != 0 {
		t.Fatalf("the row stays: %+v", item.Attachments)
	}
}
