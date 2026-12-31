package api_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tracker"
)

// TestFeedbackE2E drives the feedback button over HTTP (#25): only a signed-in person sends;
// the message becomes a tracker item with source feedback, the municipality of the path and the
// page without its query; the rules refuse with the field; the eleventh message in one hour is
// refused; the item writes a platform audit row.
func TestFeedbackE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()

	// Nobody signed in: 401, at the root and in a town.
	for _, town := range []string{"", "ptown"} {
		if r := e.anon(t, town).post("/api/v1/feedback", obj("kind", "idea", "message", "x", "pageUrl", "https://pierkeeper.com/")); r.StatusCode != 401 {
			t.Fatalf("anonymous feedback (%q): %d, want 401", town, r.StatusCode)
		}
	}

	// A resident signs up in the town and sends a problem from a page with a query and a fragment.
	res := e.anon(t, "ptown")
	if r := res.post("/api/v1/auth/register", obj("email", "fb@x.test", "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("register: %d", r.StatusCode)
	}
	send := func(body map[string]any) int {
		t.Helper()
		r := res.post("/api/v1/feedback", body)
		r.Body.Close()
		return r.StatusCode
	}
	if c := send(obj("kind", "problem", "message", "  The map is blank on my phone.\nI tried twice.  ",
		"pageUrl", "https://pierkeeper.com/ptown/invoices/1?token=secret#pay",
		"browser", "Mozilla/5.0 (iPhone)", "screenWidth", 390, "screenHeight", 844)); c != 204 {
		t.Fatalf("send a problem: %d, want 204", c)
	}

	// The rules refuse with the field.
	for _, c := range []struct {
		body  map[string]any
		field string
	}{
		{obj("kind", "complaint", "message", "x", "pageUrl", "https://pierkeeper.com/"), "kind"},
		{obj("kind", "idea", "message", "   ", "pageUrl", "https://pierkeeper.com/"), "message"},
		{obj("kind", "idea", "message", strings.Repeat("a", 5001), "pageUrl", "https://pierkeeper.com/"), "message"},
		{obj("kind", "idea", "message", "x", "pageUrl", "javascript:alert(1)"), "pageUrl"},
		{obj("kind", "idea", "message", "x", "pageUrl", "https://pierkeeper.com/", "screenWidth", -1, "screenHeight", 5), "screenWidth"},
	} {
		var bad struct{ Message, Field string }
		decodeStatus(t, res.post("/api/v1/feedback", c.body), 400, &bad)
		if bad.Field != c.field || bad.Message == "" {
			t.Fatalf("refusal for %v: %+v, want field %s", c.body["kind"], bad, c.field)
		}
	}

	// A super user finds the item in the tracker.
	hash, err := auth.Hash("superadminpw12")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `WITH i AS (INSERT INTO identities (password_hash,display_name,is_platform_admin,status)
		VALUES ($1,'Olive Ops',true,'active') RETURNING id) INSERT INTO identity_emails (identity_id,email,is_primary,verified_at) SELECT id,'ops@harbor.app',true,now() FROM i`, hash); err != nil {
		t.Fatal(err)
	}
	ops := e.anon(t, "")
	if r := ops.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("super user login: %d", r.StatusCode)
	}
	var rows []trackerItemJSON
	decodeStatus(t, ops.get("/api/v1/admin/tracker/items?q=blank"), 200, &rows)
	if len(rows) != 1 {
		t.Fatalf("tracker search: %d rows, want 1", len(rows))
	}
	var bug trackerItemJSON
	decodeStatus(t, ops.get("/api/v1/admin/tracker/items/"+strconv.Itoa(rows[0].Number)), 200, &bug)
	if bug.Kind != "bug" || bug.Source != "feedback" || bug.Status != "backlog" || bug.ReporterName != "fb@x.test" ||
		bug.Title != "The map is blank on my phone." || bug.Priority != nil {
		t.Fatalf("feedback item: %+v", bug)
	}
	if bug.PageUrl != "https://pierkeeper.com/ptown/invoices/1" {
		t.Fatalf("page: %q, want no query and no fragment", bug.PageUrl)
	}
	if bug.Municipality == nil || bug.Municipality.Slug != "ptown" {
		t.Fatalf("municipality: %+v, want ptown (from the path)", bug.Municipality)
	}
	if bug.Sender == nil || bug.Sender.Email != "fb@x.test" || bug.Sender.Role != "customer" {
		t.Fatalf("sender: %+v, want the resident", bug.Sender)
	}
	for _, want := range []string{"The map is blank on my phone.\nI tried twice.", "Sent with the feedback button.", "Browser: Mozilla/5.0 (iPhone)", "Window: 390 × 844 pixels"} {
		if !strings.Contains(bug.WhatHappened, want) {
			t.Fatalf("text %q does not hold %q", bug.WhatHappened, want)
		}
	}
	var audits int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM platform_audit_log
		WHERE action = 'tracker.item.create' AND actor_email = 'fb@x.test' AND detail->>'source' = 'feedback'`).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("audit rows: %d (%v), want 1", audits, err)
	}
	// The history of the item starts with the filing by the sender (#303).
	var tl []trackerEntryJSON
	decodeStatus(t, ops.get("/api/v1/admin/tracker/items/"+strconv.Itoa(bug.Number)+"/timeline"), 200, &tl)
	if len(tl) != 1 || tl[0].Type != "created" || tl[0].ActorName != "fb@x.test" {
		t.Fatalf("feedback timeline: %+v", tl)
	}

	// An idea at the root of the host: a feature with no municipality.
	if r := ops.post("/api/v1/feedback", obj("kind", "idea", "message", "Show the tide on the chart.", "pageUrl", "https://pierkeeper.com/admin/tenants")); r.StatusCode != 204 {
		t.Fatalf("idea at the root: %d", r.StatusCode)
	}
	decodeStatus(t, ops.get("/api/v1/admin/tracker/items?q=tide"), 200, &rows)
	var idea trackerItemJSON
	decodeStatus(t, ops.get("/api/v1/admin/tracker/items/"+strconv.Itoa(rows[0].Number)), 200, &idea)
	if idea.Sender == nil || idea.Sender.Name != "Olive Ops" || idea.Sender.Email != "ops@harbor.app" || idea.Sender.Role != "superuser" {
		t.Fatalf("sender: %+v, want the super user", idea.Sender)
	}
	// The same resident as an admin of the town of the item.
	if _, err := e.superPool.Exec(ctx, `INSERT INTO users (tenant_id, identity_id, email, role)
		SELECT t.id, ie.identity_id, ie.email, 'admin' FROM tenants t, identity_emails ie
		WHERE t.slug = 'ptown' AND ie.email = 'fb@x.test'`); err != nil {
		t.Fatal(err)
	}
	decodeStatus(t, ops.get("/api/v1/admin/tracker/items/"+strconv.Itoa(bug.Number)), 200, &bug)
	if bug.Sender == nil || bug.Sender.Role != "admin" {
		t.Fatalf("sender: %+v, want a town admin", bug.Sender)
	}
	if idea.Kind != "feature" || idea.Municipality != nil || !strings.HasPrefix(idea.WhatItDoes, "Show the tide on the chart.") {
		t.Fatalf("idea: %+v", idea)
	}

	// At most tracker.FeedbackPerHour (100) in one hour for one person: the resident sent 1, so
	// the rest pass and the next one fails.
	more := tracker.FeedbackPerHour - 1
	for i := 0; i < more; i++ {
		if c := send(obj("kind", "idea", "message", "More "+strconv.Itoa(i), "pageUrl", "https://pierkeeper.com/ptown/")); c != 204 {
			t.Fatalf("message %d: %d, want 204", i+2, c)
		}
	}
	// The super user got an email about each of the new items (#303).
	fbMail := 0
	for _, m := range e.mail.to("ops@harbor.app") {
		if strings.Contains(m.Subject, "new feature request") && strings.Contains(m.TextBody, "fb@x.test filed a new feature request") {
			fbMail++
		}
	}
	if fbMail != more {
		t.Fatalf("Ops got %d emails about the feedback items, want %d", fbMail, more)
	}
	var tooMany struct{ Message string }
	decodeStatus(t, res.post("/api/v1/feedback", obj("kind", "idea", "message", "One more", "pageUrl", "https://pierkeeper.com/ptown/")), 429, &tooMany)
	if !strings.Contains(tooMany.Message, strconv.Itoa(tracker.FeedbackPerHour)+" messages in the last hour") {
		t.Fatalf("429 message: %q", tooMany.Message)
	}
	// Another person is not limited by the resident's messages.
	if r := ops.post("/api/v1/feedback", obj("kind", "idea", "message", "Another idea", "pageUrl", "https://pierkeeper.com/")); r.StatusCode != 204 {
		t.Fatalf("another person: %d, want 204", r.StatusCode)
	}
	// An hour later the resident can send again.
	if _, err := e.superPool.Exec(ctx, `UPDATE tracker_items SET created_at = created_at - interval '61 minutes' WHERE reporter_name = 'fb@x.test'`); err != nil {
		t.Fatal(err)
	}
	if c := send(obj("kind", "idea", "message", "Back again", "pageUrl", "https://pierkeeper.com/ptown/")); c != 204 {
		t.Fatalf("after an hour: %d, want 204", c)
	}

	// FEEDBACK_PER_HOUR changes the limit (the default is 100). With 2, the resident sends one more.
	limited := tracker.NewService(e.store)
	limited.SetFeedbackPerHour(2)
	e.srv.SetTracker(limited)
	if c := send(obj("kind", "idea", "message", "Second in the hour", "pageUrl", "https://pierkeeper.com/ptown/")); c != 204 {
		t.Fatalf("second under a limit of 2: %d, want 204", c)
	}
	decodeStatus(t, res.post("/api/v1/feedback", obj("kind", "idea", "message", "Third", "pageUrl", "https://pierkeeper.com/ptown/")), 429, &tooMany)
	if !strings.Contains(tooMany.Message, "2 messages in the last hour") {
		t.Fatalf("429 message under a limit of 2: %q", tooMany.Message)
	}
}

type feedbackUploadFile struct {
	filename    string
	contentType string
	data        []byte
}

func postFeedbackMultipart(c *client, fields map[string]string, files []feedbackUploadFile) *http.Response {
	c.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			c.t.Fatalf("write field %s: %v", k, err)
		}
	}
	for _, f := range files {
		h := make(textproto.MIMEHeader)
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="images"; filename="%s"`, f.filename))
		if f.contentType != "" {
			h.Set("Content-Type", f.contentType)
		}
		fw, err := mw.CreatePart(h)
		if err != nil {
			c.t.Fatalf("create part: %v", err)
		}
		if _, err := fw.Write(f.data); err != nil {
			c.t.Fatalf("write part: %v", err)
		}
	}
	if err := mw.Close(); err != nil {
		c.t.Fatalf("close multipart: %v", err)
	}
	req, _ := http.NewRequest(http.MethodPost, c.base+"/api/v1/feedback", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if c.csrf != "" {
		req.Header.Set("X-CSRF-Token", c.csrf)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatalf("post feedback multipart: %v", err)
	}
	return resp
}

type countingFeedbackBlob struct {
	inner   trackerBlobStore
	puts    int
	deletes []string
	failOn  int
}

type trackerBlobStore interface {
	Put(context.Context, string, io.Reader, int64) error
	Get(context.Context, string) (io.ReadCloser, error)
	Delete(context.Context, string) error
}

func (b *countingFeedbackBlob) Put(ctx context.Context, key string, r io.Reader, size int64) error {
	b.puts++
	if b.failOn > 0 && b.puts == b.failOn {
		return errors.New("put failed")
	}
	return b.inner.Put(ctx, key, r, size)
}

func (b *countingFeedbackBlob) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	return b.inner.Get(ctx, key)
}

func (b *countingFeedbackBlob) Delete(ctx context.Context, key string) error {
	b.deletes = append(b.deletes, key)
	return b.inner.Delete(ctx, key)
}

// TestFeedbackImagesE2E drives multipart feedback submissions with PNG and JPEG attachments,
// server-side type/size/count checks, rate limiting before storage writes, and blob cleanup.
func TestFeedbackImagesE2E(t *testing.T) {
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
		t.Fatalf("super user login: %d", r.StatusCode)
	}

	res := e.anon(t, "ptown")
	if r := res.post("/api/v1/auth/register", obj("email", "shots@x.test", "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("register: %d", r.StatusCode)
	}

	jpegBytes := append([]byte("\xff\xd8\xff\xe0\x00\x10JFIF\x00\x01\x01\x00\x00\x01\x00\x01\x00\x00"), make([]byte, 32)...)

	// Multipart with PNG + JPEG images attaches both to the new tracker item.
	fields := map[string]string{
		"kind":         "problem",
		"message":      "Button overlaps the map legend.",
		"pageUrl":      "https://pierkeeper.com/ptown/map?debug=1",
		"browser":      "Mozilla/5.0",
		"screenWidth":  "390",
		"screenHeight": "844",
	}
	r := postFeedbackMultipart(res, fields, []feedbackUploadFile{
		{filename: "annotated.png", contentType: "image/png", data: trackerPNG},
		{filename: "photo.jpg", contentType: "application/octet-stream", data: jpegBytes},
	})
	r.Body.Close()
	if r.StatusCode != 204 {
		t.Fatalf("multipart with 2 images: %d, want 204", r.StatusCode)
	}

	var rows []trackerItemJSON
	decodeStatus(t, ops.get("/api/v1/admin/tracker/items?q=overlaps"), 200, &rows)
	if len(rows) != 1 {
		t.Fatalf("items matching overlaps: %d, want 1", len(rows))
	}
	var item trackerItemFilesJSON
	decodeStatus(t, ops.get(fmt.Sprintf("/api/v1/admin/tracker/items/%d", rows[0].Number)), 200, &item)
	if len(item.Attachments) != 2 {
		t.Fatalf("attachments: %+v, want 2", item.Attachments)
	}
	byName := map[string]trackerFileJSON{}
	for _, a := range item.Attachments {
		byName[a.Filename] = a
	}
	pngAtt, ok := byName["annotated.png"]
	if !ok || pngAtt.ContentType != "image/png" || pngAtt.CommentId != nil || pngAtt.UploaderName != "shots@x.test" {
		t.Fatalf("png attachment: %+v", byName)
	}
	jpgAtt, ok := byName["photo.jpg"]
	if !ok || jpgAtt.ContentType != "image/jpeg" || jpgAtt.CommentId != nil {
		t.Fatalf("jpeg attachment: %+v", byName)
	}
	fileResp := ops.get(fmt.Sprintf("/api/v1/admin/tracker/items/%d/attachments/%s/file", item.Number, pngAtt.Id))
	gotBytes, _ := io.ReadAll(fileResp.Body)
	fileResp.Body.Close()
	if fileResp.StatusCode != 200 || !bytes.Equal(gotBytes, trackerPNG) {
		t.Fatalf("download PNG: status=%d len=%d", fileResp.StatusCode, len(gotBytes))
	}

	// Multipart with zero images also succeeds.
	r = postFeedbackMultipart(res, map[string]string{
		"kind": "idea", "message": "Add tide chart", "pageUrl": "https://pierkeeper.com/ptown/",
	}, nil)
	r.Body.Close()
	if r.StatusCode != 204 {
		t.Fatalf("multipart with 0 images: %d, want 204", r.StatusCode)
	}

	// Validation refusals name the field.
	tooBigImage := append(append([]byte{}, trackerPNG...), make([]byte, tracker.MaxFeedbackImageBytes)...)
	for _, tc := range []struct {
		name   string
		fields map[string]string
		files  []feedbackUploadFile
		code   int
		field  string
	}{
		{"bad width", map[string]string{"kind": "idea", "message": "x", "pageUrl": "https://pierkeeper.com/", "screenWidth": "wide"}, nil, 400, "screenWidth"},
		{"bad height", map[string]string{"kind": "idea", "message": "x", "pageUrl": "https://pierkeeper.com/", "screenHeight": "tall"}, nil, 400, "screenHeight"},
		{"html file", fields, []feedbackUploadFile{{filename: "evil.png", contentType: "image/png", data: []byte("<html><script>alert(1)</script></html>")}}, 400, "images"},
		{"pdf file", fields, []feedbackUploadFile{{filename: "doc.pdf", contentType: "application/pdf", data: []byte("%PDF-1.4 body")}}, 400, "images"},
		{"empty file", fields, []feedbackUploadFile{{filename: "empty.png", contentType: "image/png", data: nil}}, 400, "images"},
		{"over 10 MB", fields, []feedbackUploadFile{{filename: "big.png", contentType: "image/png", data: tooBigImage}}, 400, "images"},
		{"6 images", fields, []feedbackUploadFile{
			{filename: "1.png", contentType: "image/png", data: trackerPNG},
			{filename: "2.png", contentType: "image/png", data: trackerPNG},
			{filename: "3.png", contentType: "image/png", data: trackerPNG},
			{filename: "4.png", contentType: "image/png", data: trackerPNG},
			{filename: "5.png", contentType: "image/png", data: trackerPNG},
			{filename: "6.png", contentType: "image/png", data: trackerPNG},
		}, 400, "images"},
	} {
		resp := postFeedbackMultipart(res, tc.fields, tc.files)
		var bad struct{ Message, Field string }
		decodeStatus(t, resp, tc.code, &bad)
		if bad.Field != tc.field || bad.Message == "" {
			t.Fatalf("%s: got %+v, want field %q", tc.name, bad, tc.field)
		}
	}

	// Over 55 MB total request body fails with 413 on images.
	bigPart := make([]byte, 12<<20)
	copy(bigPart, trackerPNG)
	resp413 := postFeedbackMultipart(res, fields, []feedbackUploadFile{
		{filename: "1.png", contentType: "image/png", data: bigPart},
		{filename: "2.png", contentType: "image/png", data: bigPart},
		{filename: "3.png", contentType: "image/png", data: bigPart},
		{filename: "4.png", contentType: "image/png", data: bigPart},
		{filename: "5.png", contentType: "image/png", data: bigPart},
	})
	var bad413 struct{ Message, Field string }
	decodeStatus(t, resp413, 413, &bad413)
	if bad413.Field != "images" || bad413.Message == "" {
		t.Fatalf("413 body: %+v", bad413)
	}

	// Unsupported content type and malformed JSON return 400.
	reqText, _ := http.NewRequest(http.MethodPost, res.base+"/api/v1/feedback", strings.NewReader("hello"))
	reqText.Header.Set("Content-Type", "text/plain")
	reqText.Header.Set("X-CSRF-Token", res.csrf)
	respText, err := res.http.Do(reqText)
	if err != nil {
		t.Fatal(err)
	}
	respText.Body.Close()
	if respText.StatusCode != 400 {
		t.Fatalf("text/plain feedback: %d, want 400", respText.StatusCode)
	}
	reqBadJSON, _ := http.NewRequest(http.MethodPost, res.base+"/api/v1/feedback", strings.NewReader("{bad"))
	reqBadJSON.Header.Set("Content-Type", "application/json")
	reqBadJSON.Header.Set("X-CSRF-Token", res.csrf)
	respBadJSON, err := res.http.Do(reqBadJSON)
	if err != nil {
		t.Fatal(err)
	}
	respBadJSON.Body.Close()
	if respBadJSON.StatusCode != 400 {
		t.Fatalf("bad JSON feedback: %d, want 400", respBadJSON.StatusCode)
	}

	// Rate limit check runs before any object-storage write, and failed multi-image Put deletes prior blobs.
	spy := &countingFeedbackBlob{inner: e.blob}
	limited := tracker.NewService(e.store)
	limited.SetBlob(spy)
	limited.SetFeedbackPerHour(2)
	e.srv.SetTracker(limited)

	// Resident already sent 2 messages above, so the next multipart request fails with 429 and 0 Puts.
	var tooMany struct{ Message string }
	decodeStatus(t, postFeedbackMultipart(res, fields, []feedbackUploadFile{
		{filename: "blocked.png", contentType: "image/png", data: trackerPNG},
	}), 429, &tooMany)
	if spy.puts != 0 {
		t.Fatalf("rate-limited request wrote %d blobs, want 0", spy.puts)
	}

	// If the second Put fails for an unthrottled user, the first uploaded blob is cleaned up.
	spy.failOn = 2
	var err500 struct{ Message string }
	decodeStatus(t, postFeedbackMultipart(ops, fields, []feedbackUploadFile{
		{filename: "one.png", contentType: "image/png", data: trackerPNG},
		{filename: "two.png", contentType: "image/png", data: trackerPNG},
	}), 500, &err500)
	if len(spy.deletes) != 1 {
		t.Fatalf("deleted blobs after partial put failure: %v, want 1", spy.deletes)
	}
}
