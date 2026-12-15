package api_test

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
)

// uploadPhoto POSTs a multipart photo to path (an owner or an admin photo route).
func uploadPhoto(c *client, path, contentType string, data []byte, fields map[string]string) *http.Response {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", `form-data; name="file"; filename="boat.jpg"`)
	h.Set("Content-Type", contentType)
	fw, _ := mw.CreatePart(h)
	_, _ = fw.Write(data)
	_ = mw.Close()
	req, _ := http.NewRequest(http.MethodPost, c.base+path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if c.csrf != "" {
		req.Header.Set("X-CSRF-Token", c.csrf)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatalf("upload: %v", err)
	}
	return resp
}

func testJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	im := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			im.Set(x, y, color.RGBA{uint8(x), uint8(y), 90, 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, im, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func pngBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type photoJSON struct {
	Id               string  `json:"id"`
	Source           string  `json:"source"`
	SharedWithOwner  bool    `json:"sharedWithOwner"`
	Caption          string  `json:"caption"`
	Width            int     `json:"width"`
	Height           int     `json:"height"`
	IsHero           bool    `json:"isHero"`
	MunicipalityName *string `json:"municipalityName"`
	UploadedByName   *string `json:"uploadedByName"`
}

// TestVesselPhotosE2E is the spec's walk-through: the owner's photos and profile photo, the
// harbormaster's shared and private photos, the second municipality, and the removed vessel.
func TestVesselPhotosE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	const ptown = "ptown"
	const glou = "glou"

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	type withID struct {
		Id   string `json:"id"`
		Slug string `json:"slug"`
	}
	var types []withID
	decode(t, admin.get("/api/v1/vessel-types"), &types)
	var kayakID string
	for _, vt := range types {
		if vt.Slug == "kayak" {
			kayakID = vt.Id
		}
	}
	if kayakID == "" {
		t.Fatalf("kayak vessel type not seeded: %+v", types)
	}

	// The boater registers, completes the profile and adds a vessel.
	const boaterEmail = "photos@ptown.test"
	boater := e.client(t, ptown)
	boater.ensureCSRF()
	if r := boater.post("/api/v1/auth/register", obj("email", boaterEmail, "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatalf("register boater: %d", r.StatusCode)
	}
	completeProfile(t, boater)
	var kayakV withID
	r := boater.post("/api/v1/vessels", obj("vesselTypeId", kayakID, "name", "Lil Yak", "lengthFt", 12, "commercial", false))
	if r.StatusCode != 200 {
		t.Fatalf("create kayak: %d", r.StatusCode)
	}
	decode(t, r, &kayakV)
	var boaterID string
	e.giveRecord(t, boaterEmail)
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM users WHERE email=$1 AND tenant_id=$2`, boaterEmail, e.tenantID).Scan(&boaterID); err != nil {
		t.Fatal(err)
	}

	ownerPhotos := "/api/v1/vessels/" + kayakV.Id + "/photos"
	adminPhotos := "/api/v1/admin/vessels/" + kayakV.Id + "/photos"
	big := testJPEG(t, 1600, 900)

	// 1. The owner uploads a photo: 201, oriented size, a 480-wide JPEG thumbnail, an ETag.
	var p1 photoJSON
	r = uploadPhoto(boater, ownerPhotos, "image/jpeg", big, map[string]string{"caption": "At the dock"})
	if r.StatusCode != 201 {
		t.Fatalf("owner upload: %d", r.StatusCode)
	}
	decode(t, r, &p1)
	if p1.Source != "owner" || p1.Width != 1600 || p1.Height != 900 || p1.Caption != "At the dock" || p1.IsHero || !p1.SharedWithOwner {
		t.Fatalf("photo: %+v", p1)
	}
	tr := boater.get(ownerPhotos + "/" + p1.Id + "/image?size=thumb")
	if tr.StatusCode != 200 || tr.Header.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("thumb: %d %s", tr.StatusCode, tr.Header.Get("Content-Type"))
	}
	cfg, _, err := image.DecodeConfig(tr.Body)
	if err != nil || cfg.Width != 480 || cfg.Height != 270 {
		t.Fatalf("thumb size: %+v %v", cfg, err)
	}
	etag := tr.Header.Get("ETag")
	if etag == "" || tr.Header.Get("Cache-Control") != "private, no-cache" {
		t.Fatalf("thumb headers: etag=%q cc=%q", etag, tr.Header.Get("Cache-Control"))
	}
	req, _ := http.NewRequest(http.MethodGet, boater.base+ownerPhotos+"/"+p1.Id+"/image?size=thumb", nil)
	req.Header.Set("If-None-Match", etag)
	if resp, err := boater.http.Do(req); err != nil || resp.StatusCode != 304 {
		t.Fatalf("conditional GET: %v %d", err, resp.StatusCode)
	}
	fr := boater.get(ownerPhotos + "/" + p1.Id + "/image")
	if fr.StatusCode != 200 || fr.Header.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("full: %d", fr.StatusCode)
	}

	// 2. Limits: 25 MB → 413, HEIC → 415, a caption over 300 → 400 with the field; a PNG works.
	if r := uploadPhoto(boater, ownerPhotos, "image/jpeg", make([]byte, 25<<20), nil); r.StatusCode != 413 {
		t.Fatalf("25 MB: %d", r.StatusCode)
	}
	if r := uploadPhoto(boater, ownerPhotos, "image/heic", big, nil); r.StatusCode != 415 {
		t.Fatalf("heic: %d", r.StatusCode)
	}
	r = uploadPhoto(boater, ownerPhotos, "image/jpeg", big, map[string]string{"caption": strings.Repeat("x", 301)})
	if r.StatusCode != 400 {
		t.Fatalf("long caption: %d", r.StatusCode)
	}
	var refusal struct {
		Message string  `json:"message"`
		Field   *string `json:"field"`
	}
	decode(t, r, &refusal)
	if refusal.Field == nil || *refusal.Field != "caption" || refusal.Message == "" {
		t.Fatalf("long caption refusal: %+v", refusal)
	}
	var pngP photoJSON
	var pb bytes.Buffer
	_ = png.Encode(&pb, image.NewRGBA(image.Rect(0, 0, 30, 60)))
	r = uploadPhoto(boater, ownerPhotos, "image/png", pb.Bytes(), nil)
	if r.StatusCode != 201 {
		t.Fatalf("png upload: %d", r.StatusCode)
	}
	decode(t, r, &pngP)
	if pngP.Width != 30 || pngP.Height != 60 {
		t.Fatalf("png: %+v", pngP)
	}

	// 3. Caption, profile photo, list, the vessel's heroPhotoId.
	r = boater.patch(ownerPhotos+"/"+p1.Id, obj("caption", "Spring launch"))
	if r.StatusCode != 200 {
		t.Fatalf("caption: %d", r.StatusCode)
	}
	decode(t, r, &p1)
	if p1.Caption != "Spring launch" {
		t.Fatalf("caption echo: %+v", p1)
	}
	if r := boater.put("/api/v1/vessels/"+kayakV.Id+"/hero", obj("photoId", p1.Id)); r.StatusCode != 204 {
		t.Fatalf("hero: %d", r.StatusCode)
	}
	var mine []photoJSON
	decode(t, boater.get(ownerPhotos), &mine)
	if len(mine) != 2 {
		t.Fatalf("list: %+v", mine)
	}
	for _, p := range mine {
		if p.IsHero != (p.Id == p1.Id) {
			t.Fatalf("isHero: %+v", p)
		}
	}
	var v struct {
		HeroPhotoId *string `json:"heroPhotoId"`
	}
	decode(t, boater.get("/api/v1/vessels/"+kayakV.Id), &v)
	if v.HeroPhotoId == nil || *v.HeroPhotoId != p1.Id {
		t.Fatalf("vessel heroPhotoId: %v", v.HeroPhotoId)
	}

	// 4. The harbormaster cannot reach the vessel before a usage-link (404).
	if r := admin.get("/api/v1/admin/vessels/" + kayakV.Id); r.StatusCode != 404 {
		t.Fatalf("admin before link: %d", r.StatusCode)
	}
	if r := admin.get(adminPhotos); r.StatusCode != 404 {
		t.Fatalf("admin photos before link: %d", r.StatusCode)
	}
	var mooringType string
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM permit_types WHERE tenant_id=$1 AND spatial_mode='mooring'`, e.tenantID).Scan(&mooringType); err != nil {
		t.Fatalf("resolve mooring permit type: %v", err)
	}
	if _, err := e.superPool.Exec(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, vessel_id, status)
		 VALUES ($1, $2, $3, 901, $4, 'submitted')`, e.tenantID, boaterID, mooringType, kayakV.Id); err != nil {
		t.Fatalf("seed usage-link application: %v", err)
	}
	var av struct {
		OwnerMemberId *string `json:"ownerMemberId"`
		HeroPhotoId   *string `json:"heroPhotoId"`
		RemovedAt     *string `json:"removedAt"`
		Insurance     *struct {
			Id string `json:"id"`
		} `json:"insurance"`
	}
	decode(t, admin.get("/api/v1/admin/vessels/"+kayakV.Id), &av)
	if av.OwnerMemberId == nil || *av.OwnerMemberId != boaterID || av.HeroPhotoId == nil || *av.HeroPhotoId != p1.Id || av.RemovedAt != nil || av.Insurance != nil {
		t.Fatalf("admin vessel: %+v", av)
	}

	// 5. The harbormaster adds a private and a shared photo; audit + feed rows.
	var priv, shared photoJSON
	r = uploadPhoto(admin, adminPhotos, "image/jpeg", big, map[string]string{"caption": "Hull damage, port side", "shared": "false"})
	if r.StatusCode != 201 {
		t.Fatalf("admin private upload: %d", r.StatusCode)
	}
	decode(t, r, &priv)
	r = uploadPhoto(admin, adminPhotos, "image/jpeg", big, map[string]string{"caption": "Tackle before the storm"})
	if r.StatusCode != 201 {
		t.Fatalf("admin shared upload: %d", r.StatusCode)
	}
	decode(t, r, &shared)
	if priv.Source != "harbormaster" || priv.SharedWithOwner || !shared.SharedWithOwner || priv.UploadedByName == nil || priv.MunicipalityName == nil {
		t.Fatalf("admin photos: %+v %+v", priv, shared)
	}
	var audits int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM admin_audit_log WHERE action='vessel.photo.add' AND tenant_id=$1 AND target_user_id=$2`, e.tenantID, boaterID).Scan(&audits); err != nil || audits != 2 {
		t.Fatalf("audit rows: %d %v", audits, err)
	}
	var feedN int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE kind='vessel.photo_added' AND actor_kind='staff' AND vessel_id=$1 AND link=$2`, kayakV.Id, "/admin/vessels/"+kayakV.Id).Scan(&feedN); err != nil || feedN != 2 {
		t.Fatalf("staff feed rows: %d %v", feedN, err)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE kind='vessel.photo_added' AND actor_kind='resident' AND vessel_id=$1`, kayakV.Id).Scan(&feedN); err != nil || feedN != 2 {
		t.Fatalf("resident feed rows: %d %v", feedN, err)
	}
	var adminList []photoJSON
	decode(t, admin.get(adminPhotos), &adminList)
	if len(adminList) != 4 {
		t.Fatalf("admin list: %d", len(adminList))
	}
	// 5b. The SHARED photo is a system entry in the vessel's conversation (unread for the
	//     owner); the private one writes nothing. No announcement and no broadcast.sent row.
	type inboxMsg struct {
		Id string `json:"id"`
	}
	systemEntries := func() []string {
		t.Helper()
		rows, err := e.superPool.Query(ctx, `SELECT m.body FROM vessel_messages m JOIN vessel_threads th ON th.id = m.thread_id
			WHERE th.vessel_id=$1 AND m.author_role='system' ORDER BY m.created_at`, kayakV.Id)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var b string
			if err := rows.Scan(&b); err != nil {
				t.Fatal(err)
			}
			out = append(out, b)
		}
		return out
	}
	if got := systemEntries(); len(got) != 1 || got[0] != "The harbormaster shared 1 photo." {
		t.Fatalf("system entries after the admin photos: %v", got)
	}
	var linked int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM vessel_message_photos WHERE photo_id=$1`, shared.Id).Scan(&linked); err != nil || linked != 1 {
		t.Fatalf("the shared photo must be linked to the system entry: %d %v", linked, err)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM vessel_message_photos WHERE photo_id=$1`, priv.Id).Scan(&linked); err != nil || linked != 0 {
		t.Fatalf("a private photo must not be in the conversation: %d %v", linked, err)
	}
	var inbox []inboxMsg
	decode(t, boater.get("/api/v1/me/messages"), &inbox)
	if len(inbox) != 0 {
		t.Fatalf("a photo is no longer an announcement: %+v", inbox)
	}
	// The system entry also emails the owner: the photo inline (CID), "View the photos".
	var sharedMail []string
	for _, m := range e.mail.to(boaterEmail) {
		if strings.Contains(m.Subject, "shared a photo of Lil Yak") {
			if len(m.Inline) != 1 || m.Inline[0].ContentID != "p1" || m.Inline[0].ContentType != "image/jpeg" || len(m.Inline[0].Data) == 0 {
				t.Fatalf("photos_shared inline: %+v", m.Inline)
			}
			if !strings.Contains(m.HTMLBody, `src="cid:p1"`) || !strings.Contains(m.HTMLBody, "/account/vessels/"+kayakV.Id) {
				t.Fatalf("photos_shared html: %s", m.HTMLBody)
			}
			sharedMail = append(sharedMail, m.Subject)
		}
	}
	if len(sharedMail) != 1 || sharedMail[0] != "Provincetown harbormaster shared a photo of Lil Yak" {
		t.Fatalf("photos_shared emails: %v", sharedMail)
	}
	var vesselMails int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM email_messages WHERE kind='vessel_message' AND recipient_user_id=$1`, boaterID).Scan(&vesselMails); err != nil || vesselMails != 1 {
		t.Fatalf("photos_shared email recorded: %d %v", vesselMails, err)
	}
	var bell bellJSON
	decode(t, boater.get("/api/v1/me/action-items"), &bell)
	for _, it := range bell.Items {
		if it.Kind == "announcement" {
			t.Fatalf("no announcement for a photo: %+v", bell)
		}
	}
	if title, ok := bell.find("vessel_message", "/account/vessels/"+kayakV.Id); !ok || title != "New message about Lil Yak (1 photo)" {
		t.Fatalf("the shared photo is a vessel_message bell item: %+v", bell)
	}
	var sentRows int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE kind='broadcast.sent' AND tenant_id=$1`, e.tenantID).Scan(&sentRows); err != nil || sentRows != 0 {
		t.Fatalf("a shared photo writes no broadcast.sent row: %d %v", sentRows, err)
	}
	for _, p := range adminList {
		if p.Source == "owner" && p.UploadedByName != nil {
			t.Fatalf("an owner photo has no uploader name: %+v", p)
		}
		if p.IsHero != (p.Id == p1.Id) {
			t.Fatalf("admin isHero: %+v", p)
		}
	}

	// 6. The owner sees only the shared one, with the municipality, and cannot touch it.
	decode(t, boater.get(ownerPhotos), &mine)
	if len(mine) != 3 {
		t.Fatalf("owner list after admin photos: %d", len(mine))
	}
	for _, p := range mine {
		if p.Id == priv.Id {
			t.Fatal("the private photo leaked to the owner")
		}
		if p.Id == shared.Id && (p.MunicipalityName == nil || p.UploadedByName != nil) {
			t.Fatalf("shared photo for the owner: %+v", p)
		}
	}
	if r := boater.get(ownerPhotos + "/" + priv.Id + "/image"); r.StatusCode != 404 {
		t.Fatalf("private image to owner: %d", r.StatusCode)
	}
	if r := boater.get(ownerPhotos + "/" + shared.Id + "/image?size=thumb"); r.StatusCode != 200 {
		t.Fatalf("shared image to owner: %d", r.StatusCode)
	}
	if r := boater.patch(ownerPhotos+"/"+shared.Id, obj("caption", "mine now")); r.StatusCode != 403 {
		t.Fatalf("owner captions admin photo: %d", r.StatusCode)
	}
	if r := boater.del(ownerPhotos + "/" + shared.Id); r.StatusCode != 403 {
		t.Fatalf("owner deletes admin photo: %d", r.StatusCode)
	}
	if r := boater.put("/api/v1/vessels/"+kayakV.Id+"/hero", obj("photoId", priv.Id)); r.StatusCode != 400 {
		t.Fatalf("hero = private photo: %d", r.StatusCode)
	}
	if r := boater.put("/api/v1/vessels/"+kayakV.Id+"/hero", obj("photoId", shared.Id)); r.StatusCode != 204 {
		t.Fatalf("hero = shared photo: %d", r.StatusCode)
	}

	// 7. The harbormaster cannot change the owner's photo; unsharing hides it at once.
	if r := admin.patch(adminPhotos+"/"+p1.Id, obj("caption", "no")); r.StatusCode != 403 {
		t.Fatalf("admin captions owner photo: %d", r.StatusCode)
	}
	r = admin.patch(adminPhotos+"/"+shared.Id, obj("sharedWithOwner", false))
	if r.StatusCode != 200 {
		t.Fatalf("unshare: %d", r.StatusCode)
	}
	decode(t, r, &shared)
	if shared.SharedWithOwner || shared.UploadedByName == nil {
		t.Fatalf("unshare echo: %+v", shared)
	}
	req2, _ := http.NewRequest(http.MethodGet, boater.base+ownerPhotos+"/"+shared.Id+"/image?size=thumb", nil)
	req2.Header.Set("If-None-Match", `"`+shared.Id+`-thumb"`)
	if resp, err := boater.http.Do(req2); err != nil || resp.StatusCode != 404 {
		t.Fatalf("unshared conditional GET must be 404, got %v %d", err, resp.StatusCode)
	}
	if r := admin.patch(adminPhotos+"/"+shared.Id, obj("sharedWithOwner", true)); r.StatusCode != 200 {
		t.Fatalf("share again: %d", r.StatusCode)
	}
	if r := admin.patch(adminPhotos+"/"+shared.Id, obj("caption", "Tackle, before the storm")); r.StatusCode != 200 {
		t.Fatalf("recaption: %d", r.StatusCode)
	}
	if r := admin.patch(adminPhotos+"/"+priv.Id, obj("caption", "Hull damage, port side, 2026")); r.StatusCode != 200 {
		t.Fatalf("recaption private: %d", r.StatusCode)
	}
	// The unshare wrote nothing; the share again is a second system entry; caption changes
	// write nothing.
	if got := systemEntries(); len(got) != 2 {
		t.Fatalf("system entries after share + caption: %v", got)
	}
	decode(t, boater.get("/api/v1/me/messages"), &inbox)
	if len(inbox) != 0 {
		t.Fatalf("no announcement after share + caption: %+v", inbox)
	}
	var sharedRows int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE kind='vessel.photo_shared' AND vessel_id=$1`, kayakV.Id).Scan(&sharedRows); err != nil || sharedRows != 2 {
		t.Fatalf("photo_shared rows: %d %v", sharedRows, err)
	}

	// 8. A second municipality's harbormaster sees the owner's photos and none of ptown's.
	var gtid string
	if err := e.superPool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('glou','Gloucester') RETURNING id::text`).Scan(&gtid); err != nil {
		t.Fatal(err)
	}
	// The same boss identity is an admin at Gloucester; the boater is a member there too.
	if _, err := e.superPool.Exec(ctx, `INSERT INTO users (tenant_id,identity_id,email,role,status)
		SELECT $1, identity_id, email, 'admin', 'active' FROM users WHERE id=$2`, gtid, e.ownerID); err != nil {
		t.Fatal(err)
	}
	var glouBoater, glouType string
	if err := e.superPool.QueryRow(ctx, `INSERT INTO users (tenant_id,identity_id,email,role,status)
		SELECT $1, identity_id, email, 'user', 'active' FROM users WHERE id=$2 RETURNING id::text`, gtid, boaterID).Scan(&glouBoater); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `WITH g AS (
		   INSERT INTO gl_codes (tenant_id, code) VALUES ($1,'5000') RETURNING id
		 )
		 INSERT INTO permit_types (tenant_id,name,slug,description,price_cents,gl_code_id,active,billing_period,spatial_mode)
		 SELECT $1,'Gloucester permit','glou-permit','',0,g.id,'t','annual','none' FROM g RETURNING id::text`, gtid).Scan(&glouType); err != nil {
		t.Fatal(err)
	}
	glouAdmin := e.client(t, glou)
	glouAdmin.ensureCSRF()
	if r := glouAdmin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("login at gloucester: %d", r.StatusCode)
	}
	if r := glouAdmin.get("/api/v1/admin/vessels/" + kayakV.Id); r.StatusCode != 404 {
		t.Fatalf("gloucester before its own link: %d", r.StatusCode)
	}
	if _, err := e.superPool.Exec(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, vessel_id, status)
		 VALUES ($1, $2, $3, 1, $4, 'submitted')`, gtid, glouBoater, glouType, kayakV.Id); err != nil {
		t.Fatal(err)
	}
	var glouList []photoJSON
	decode(t, glouAdmin.get(adminPhotos), &glouList)
	if len(glouList) != 2 {
		t.Fatalf("gloucester sees only the owner's photos: %+v", glouList)
	}
	for _, p := range glouList {
		if p.Source != "owner" {
			t.Fatalf("ptown's photo leaked to gloucester: %+v", p)
		}
	}
	if r := glouAdmin.get(adminPhotos + "/" + shared.Id + "/image?size=thumb"); r.StatusCode != 404 {
		t.Fatalf("ptown's shared photo image at gloucester: %d", r.StatusCode)
	}
	if r := glouAdmin.patch(adminPhotos+"/"+shared.Id, obj("caption", "ours")); r.StatusCode != 404 {
		t.Fatalf("gloucester edits ptown's photo: %d", r.StatusCode)
	}

	// 8b. The old 50-per-source limit is lifted (>50 photos succeed); the raised ceiling still enforces,
	//     and pagination (>50 photos) returns pages cleanly with X-Total-Count and X-Has-More.
	if _, err := e.superPool.Exec(ctx, `INSERT INTO vessel_photos (vessel_id, source, storage_key, thumb_storage_key, content_type, size_bytes, width, height)
		SELECT $1, 'owner', 'pad-'||g, 'pad-'||g||'.t', 'image/jpeg', 1, 1, 1 FROM generate_series(1, 58) g`, kayakV.Id); err != nil {
		t.Fatal(err)
	}
	if r := uploadPhoto(boater, ownerPhotos, "image/jpeg", big, nil); r.StatusCode != 201 {
		t.Fatalf("61st photo after lifting 50-photo cap: %d", r.StatusCode)
	}
	// Verify pagination bounds validation -> 400 ErrorResponse { message, field }.
	if _, f := refusalOf(t, boater.get(ownerPhotos+"?limit=0"), 400); f != "limit" {
		t.Fatalf("limit=0 field=%q, want limit", f)
	}
	if _, f := refusalOf(t, boater.get(ownerPhotos+"?limit=201"), 400); f != "limit" {
		t.Fatalf("limit=201 field=%q, want limit", f)
	}
	if _, f := refusalOf(t, boater.get(ownerPhotos+"?offset=-1"), 400); f != "offset" {
		t.Fatalf("offset=-1 field=%q, want offset", f)
	}
	if _, f := refusalOf(t, admin.get(adminPhotos+"?limit=0"), 400); f != "limit" {
		t.Fatalf("admin limit=0 field=%q, want limit", f)
	}
	if _, f := refusalOf(t, admin.get(adminPhotos+"?offset=-5"), 400); f != "offset" {
		t.Fatalf("admin offset=-5 field=%q, want offset", f)
	}
	if _, f := refusalOf(t, boater.get(ownerPhotos+"?offset=2147483648"), 400); f != "offset" {
		t.Fatalf("owner offset=2147483648 field=%q, want offset", f)
	}
	if _, f := refusalOf(t, boater.get(ownerPhotos+"?offset=4294967296"), 400); f != "offset" {
		t.Fatalf("owner offset=4294967296 field=%q, want offset", f)
	}
	if _, f := refusalOf(t, admin.get(adminPhotos+"?offset=2147483648"), 400); f != "offset" {
		t.Fatalf("admin offset=2147483648 field=%q, want offset", f)
	}
	// Owner currently sees 61 owner photos + 1 shared hm photo = 62 total.
	// Page 1 (limit=50, offset=0) -> 50 items, X-Total-Count=62, X-Has-More=true.
	p1Resp := boater.get(ownerPhotos + "?limit=50&offset=0")
	if p1Resp.StatusCode != 200 || p1Resp.Header.Get("X-Total-Count") != "62" || p1Resp.Header.Get("X-Has-More") != "true" {
		t.Fatalf("owner page 1 headers: status=%d total=%q more=%q", p1Resp.StatusCode, p1Resp.Header.Get("X-Total-Count"), p1Resp.Header.Get("X-Has-More"))
	}
	var page1 []photoJSON
	decode(t, p1Resp, &page1)
	p2Resp := boater.get(ownerPhotos + "?limit=50&offset=50")
	if p2Resp.StatusCode != 200 || p2Resp.Header.Get("X-Total-Count") != "62" || p2Resp.Header.Get("X-Has-More") != "false" {
		t.Fatalf("owner page 2 headers: status=%d total=%q more=%q", p2Resp.StatusCode, p2Resp.Header.Get("X-Total-Count"), p2Resp.Header.Get("X-Has-More"))
	}
	var page2 []photoJSON
	decode(t, p2Resp, &page2)
	if len(page1) != 50 || len(page2) != 12 {
		t.Fatalf("owner page lengths: %d + %d, want 50 + 12", len(page1), len(page2))
	}
	seenIDs := map[string]bool{}
	for _, p := range append(append([]photoJSON{}, page1...), page2...) {
		if seenIDs[p.Id] {
			t.Fatalf("duplicate photo across pages: %s", p.Id)
		}
		seenIDs[p.Id] = true
	}
	// Admin at ptown sees 61 owner + 2 ptown = 63; Gloucester admin sees only 61 owner photos (cross-tenant RLS/isolation).
	apResp := admin.get(adminPhotos + "?limit=40&offset=40")
	if apResp.Header.Get("X-Total-Count") != "63" || apResp.Header.Get("X-Has-More") != "false" {
		t.Fatalf("ptown admin page 2 headers: total=%q more=%q", apResp.Header.Get("X-Total-Count"), apResp.Header.Get("X-Has-More"))
	}
	var adminP2 []photoJSON
	decode(t, apResp, &adminP2)
	if len(adminP2) != 23 {
		t.Fatalf("ptown admin page 2 len=%d, want 23", len(adminP2))
	}
	gpResp := glouAdmin.get(adminPhotos + "?limit=40&offset=40")
	if gpResp.Header.Get("X-Total-Count") != "61" || gpResp.Header.Get("X-Has-More") != "false" {
		t.Fatalf("gloucester admin page 2 headers: total=%q more=%q", gpResp.Header.Get("X-Total-Count"), gpResp.Header.Get("X-Has-More"))
	}
	// Raised ceiling still enforces at MaxPhotosPerSource.
	padMore := vessels.MaxPhotosPerSource - 61
	if _, err := e.superPool.Exec(ctx, `INSERT INTO vessel_photos (vessel_id, source, storage_key, thumb_storage_key, content_type, size_bytes, width, height)
		SELECT $1, 'owner', 'padmax-'||g, 'padmax-'||g||'.t', 'image/jpeg', 1, 1, 1 FROM generate_series(1, $2) g`, kayakV.Id, padMore); err != nil {
		t.Fatal(err)
	}
	if _, f := refusalOf(t, uploadPhoto(boater, ownerPhotos, "image/jpeg", big, nil), 400); f != "file" {
		t.Fatalf("photo over raised cap: field=%q", f)
	}
	if _, err := e.superPool.Exec(ctx, `DELETE FROM vessel_photos WHERE storage_key LIKE 'pad%' OR id NOT IN ($1, $2, $3, $4)`, p1.Id, pngP.Id, priv.Id, shared.Id); err != nil {
		t.Fatal(err)
	}

	// 8c. The owner deletes the profile photo: the pointer clears; the PNG stays.
	if r := boater.put("/api/v1/vessels/"+kayakV.Id+"/hero", obj("photoId", p1.Id)); r.StatusCode != 204 {
		t.Fatalf("hero back to p1: %d", r.StatusCode)
	}
	if r := boater.del(ownerPhotos + "/" + p1.Id); r.StatusCode != 204 {
		t.Fatalf("delete p1: %d", r.StatusCode)
	}
	v.HeroPhotoId = nil // a null is omitted from the JSON, so reset before the decode
	decode(t, boater.get("/api/v1/vessels/"+kayakV.Id), &v)
	if v.HeroPhotoId != nil {
		t.Fatalf("hero must clear when its photo is deleted: %v", *v.HeroPhotoId)
	}
	if r := boater.get(ownerPhotos + "/" + p1.Id + "/image"); r.StatusCode != 404 {
		t.Fatalf("deleted image: %d", r.StatusCode)
	}

	// 9. The owner removes the vessel: 404 for the owner, refused on apply, still there for
	//    the harbormaster.
	if r := boater.del("/api/v1/vessels/" + kayakV.Id); r.StatusCode != 204 {
		t.Fatalf("remove: %d", r.StatusCode)
	}
	if r := boater.get(ownerPhotos); r.StatusCode != 404 {
		t.Fatalf("owner photos after remove: %d", r.StatusCode)
	}
	if r := boater.get(ownerPhotos + "/" + pngP.Id + "/image"); r.StatusCode != 404 {
		t.Fatalf("owner image after remove: %d", r.StatusCode)
	}
	r = boater.post("/api/v1/applications", obj(
		"kind", "point", "point", obj("type", "Point", "coordinates", []any{-70.178, 42.046}),
		"vessel", obj("name", "Lil Yak", "type", "kayak", "loaFt", 12.0),
		"vesselId", kayakV.Id,
	))
	if r.StatusCode < 400 || r.StatusCode >= 500 {
		t.Fatalf("apply with a removed vessel: %d", r.StatusCode)
	}
	decode(t, admin.get("/api/v1/admin/vessels/"+kayakV.Id), &av)
	if av.RemovedAt == nil {
		t.Fatal("admin must see removedAt")
	}
	if r := admin.get(adminPhotos + "/" + priv.Id + "/image?size=thumb"); r.StatusCode != 200 {
		t.Fatalf("admin image after remove: %d", r.StatusCode)
	}
	var all []struct {
		Id        string  `json:"id"`
		RemovedAt *string `json:"removedAt"`
	}
	decode(t, admin.get("/api/v1/admin/vessels"), &all)
	found := false
	for _, x := range all {
		if x.Id == kayakV.Id {
			found = x.RemovedAt != nil
		}
	}
	if !found {
		t.Fatalf("the removed vessel must be listed with removedAt: %+v", all)
	}
	if r := admin.del(adminPhotos + "/" + priv.Id); r.StatusCode != 204 {
		t.Fatalf("admin deletes its photo: %d", r.StatusCode)
	}
	if r := admin.del(adminPhotos + "/" + shared.Id); r.StatusCode != 204 {
		t.Fatalf("admin deletes its shared photo: %d", r.StatusCode)
	}
	// A removed photo writes no entry; the system entries stay, and the removed photo is hidden
	// from messages while keeping its row and blobs for archive/restore.
	if got := systemEntries(); len(got) != 2 {
		t.Fatalf("system entries after the deletes: %v", got)
	}
	var sharedRemovedAt *string
	if err := e.superPool.QueryRow(ctx, `SELECT removed_at::text FROM vessel_photos WHERE id=$1`, shared.Id).Scan(&sharedRemovedAt); err != nil || sharedRemovedAt == nil {
		t.Fatalf("shared photo must be soft-deleted: removed_at=%v err=%v", sharedRemovedAt, err)
	}
	var threadView struct {
		Messages []struct {
			Photos []photoJSON `json:"photos"`
		} `json:"messages"`
	}
	decode(t, admin.get("/api/v1/admin/vessels/"+kayakV.Id+"/messages"), &threadView)
	for _, m := range threadView.Messages {
		for _, ph := range m.Photos {
			if ph.Id == shared.Id || ph.Id == priv.Id {
				t.Fatalf("soft-deleted photo %s still shown in conversation", ph.Id)
			}
		}
	}
	for _, pid := range []string{p1.Id, priv.Id, shared.Id} {
		var sk, tk string
		if err := e.superPool.QueryRow(ctx, `SELECT storage_key, thumb_storage_key FROM vessel_photos WHERE id=$1`, pid).Scan(&sk, &tk); err != nil {
			t.Fatalf("lookup storage keys for %s: %v", pid, err)
		}
		for _, k := range []string{sk, tk} {
			rc, err := e.blob.Get(ctx, k)
			if err != nil {
				t.Fatalf("soft-deleted blob %s must be preserved: %v", k, err)
			}
			_ = rc.Close()
		}
	}
	decode(t, boater.get("/api/v1/me/messages"), &inbox)
	if len(inbox) != 0 {
		t.Fatalf("no announcement after the deletes: %+v", inbox)
	}
	var removedRows int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE kind='vessel.photo_removed' AND vessel_id=$1`, kayakV.Id).Scan(&removedRows); err != nil || removedRows != 3 {
		t.Fatalf("photo_removed rows (one resident, two staff): %d %v", removedRows, err)
	}

	// 10. A resident on the admin routes → 403; unauthenticated → 401.
	if r := boater.get(adminPhotos); r.StatusCode != 403 {
		t.Fatalf("resident on admin photos: %d", r.StatusCode)
	}
	if r := uploadPhoto(boater, adminPhotos, "image/jpeg", big, nil); r.StatusCode != 403 {
		t.Fatalf("resident uploads as admin: %d", r.StatusCode)
	}
	anon := e.anon(t, ptown)
	if r := anon.get(ownerPhotos); r.StatusCode != 401 {
		t.Fatalf("anonymous owner photos: %d", r.StatusCode)
	}
	if r := anon.get(ownerPhotos + "/" + pngP.Id + "/image"); r.StatusCode != 401 {
		t.Fatalf("anonymous image: %d", r.StatusCode)
	}
}

// uploadPhotoBatch POSTs n multipart `file` parts plus fields to the admin batch route.
func uploadPhotoBatch(c *client, path string, data []byte, n int, fields map[string]string) *http.Response {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	for i := range n {
		h := make(textproto.MIMEHeader)
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="boat-%d.jpg"`, i))
		h.Set("Content-Type", "image/jpeg")
		fw, _ := mw.CreatePart(h)
		_, _ = fw.Write(data)
	}
	_ = mw.Close()
	req, _ := http.NewRequest(http.MethodPost, c.base+path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if c.csrf != "" {
		req.Header.Set("X-CSRF-Token", c.csrf)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatalf("batch upload: %v", err)
	}
	return resp
}

// TestVesselPhotoBatchE2E: POST /admin/vessels/{id}/photos/batch adds several photos in one
// tx: 201 {photos}, one caption for all, ONE system entry and ONE owner email with the photos
// inline; the refusals add nothing.
func TestVesselPhotoBatchE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	const ptown = "ptown"
	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	const ownerEmail = "batch@ptown.test"
	owner := e.client(t, ptown)
	owner.ensureCSRF()
	if r := owner.post("/api/v1/auth/register", obj("email", ownerEmail, "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatalf("register: %d", r.StatusCode)
	}
	completeProfile(t, owner)
	var types []struct {
		Id string `json:"id"`
	}
	decode(t, owner.get("/api/v1/vessel-types"), &types)
	var boat struct {
		Id string `json:"id"`
	}
	r := owner.post("/api/v1/vessels", obj("vesselTypeId", types[0].Id, "name", "Sea Breeze", "lengthFt", 22, "commercial", false))
	if r.StatusCode != 200 {
		t.Fatalf("vessel: %d", r.StatusCode)
	}
	decode(t, r, &boat)
	var member string
	e.giveRecord(t, ownerEmail)
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM users WHERE email=$1 AND tenant_id=$2`, ownerEmail, e.tenantID).Scan(&member); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, vessel_id, status)
		SELECT $1, $2, id, 900, $3, 'submitted' FROM permit_types WHERE tenant_id=$1 AND spatial_mode='mooring'`, e.tenantID, member, boat.Id); err != nil {
		t.Fatal(err)
	}
	batchPath := "/api/v1/admin/vessels/" + boat.Id + "/photos/batch"
	jpeg := testJPEG(t, 1600, 900)

	// Refusals: a resident, no file, 11 files. Nothing is added.
	if r := uploadPhotoBatch(owner, batchPath, jpeg, 1, nil); r.StatusCode != 403 {
		t.Fatalf("resident: %d", r.StatusCode)
	}
	if _, f := refusalOf(t, uploadPhotoBatch(admin, batchPath, jpeg, 0, map[string]string{"caption": "x"}), 400); f != "file" {
		t.Fatalf("no file: %q", f)
	}
	if msg, f := refusalOf(t, uploadPhotoBatch(admin, batchPath, jpeg, 11, nil), 400); f != "file" || msg != "Send at most 10 photos at once." {
		t.Fatalf("11 files: %q %q", msg, f)
	}
	var n int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM vessel_photos WHERE vessel_id=$1`, boat.Id).Scan(&n); err != nil || n != 0 {
		t.Fatalf("refusals added photos: %d %v", n, err)
	}

	// Three shared photos with one caption.
	r = uploadPhotoBatch(admin, batchPath, jpeg, 3, map[string]string{"caption": "Storm damage", "shared": "true"})
	if r.StatusCode != 201 {
		t.Fatalf("batch: %d", r.StatusCode)
	}
	var out struct {
		Photos []photoJSON `json:"photos"`
	}
	decode(t, r, &out)
	if len(out.Photos) != 3 {
		t.Fatalf("batch photos: %+v", out)
	}
	for _, p := range out.Photos {
		if p.Source != "harbormaster" || p.Caption != "Storm damage" || !p.SharedWithOwner || p.Width != 1600 {
			t.Fatalf("batch photo: %+v", p)
		}
	}
	var sys []string
	rows, err := e.superPool.Query(ctx, `SELECT m.body FROM vessel_messages m JOIN vessel_threads th ON th.id = m.thread_id
		WHERE th.vessel_id=$1 AND m.author_role='system'`, boat.Id)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var b string
		_ = rows.Scan(&b)
		sys = append(sys, b)
	}
	rows.Close()
	if len(sys) != 1 || sys[0] != "The harbormaster shared 3 photos." {
		t.Fatalf("one system entry: %v", sys)
	}
	var mails []string
	for _, m := range e.mail.to(ownerEmail) {
		if strings.Contains(m.Subject, "shared photos of Sea Breeze") {
			mails = append(mails, m.Subject)
			if len(m.Inline) != 3 || m.Inline[2].ContentID != "p3" || !strings.Contains(m.HTMLBody, `src="cid:p3"`) {
				t.Fatalf("batch email inline: %d %s", len(m.Inline), m.HTMLBody)
			}
		}
	}
	if len(mails) != 1 {
		t.Fatalf("one owner email: %v", mails)
	}

	// Two private photos: no system entry, no email.
	r = uploadPhotoBatch(admin, batchPath, jpeg, 2, map[string]string{"shared": "false"})
	if r.StatusCode != 201 {
		t.Fatalf("private batch: %d", r.StatusCode)
	}
	decode(t, r, &out)
	if len(out.Photos) != 2 || out.Photos[0].SharedWithOwner {
		t.Fatalf("private batch: %+v", out)
	}
	var sysN int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM vessel_messages m JOIN vessel_threads th ON th.id = m.thread_id
		WHERE th.vessel_id=$1 AND m.author_role='system'`, boat.Id).Scan(&sysN); err != nil || sysN != 1 {
		t.Fatalf("a private batch writes no entry: %d %v", sysN, err)
	}
	if got := len(e.mail.to(ownerEmail)); got == 0 {
		t.Fatal("lost the earlier email")
	}
	for _, m := range e.mail.to(ownerEmail) {
		if strings.Contains(m.Subject, "shared a photo") {
			t.Fatalf("a private batch emails nothing: %s", m.Subject)
		}
	}
}

// TestVesselPhotoDraftCommitE2E stages >10 (12) photos one by one through photo-drafts?purpose=gallery
// so server RAM stays bounded per request, then commits all 12 in one JSON request: 201 {photos},
// ONE timeline entry, ONE feed row, ONE audit row, and ONE owner email with 5 inline photos and
// the remaining count note.
func TestVesselPhotoDraftCommitE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	const ptown = "ptown"
	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	const ownerEmail = "draft-commit@ptown.test"
	owner := e.client(t, ptown)
	owner.ensureCSRF()
	if r := owner.post("/api/v1/auth/register", obj("email", ownerEmail, "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatalf("register: %d", r.StatusCode)
	}
	completeProfile(t, owner)
	var types []struct {
		Id string `json:"id"`
	}
	decode(t, owner.get("/api/v1/vessel-types"), &types)
	var boat struct {
		Id string `json:"id"`
	}
	r := owner.post("/api/v1/vessels", obj("vesselTypeId", types[0].Id, "name", "Twelve Wind", "lengthFt", 26, "commercial", false))
	if r.StatusCode != 200 {
		t.Fatalf("vessel: %d", r.StatusCode)
	}
	decode(t, r, &boat)
	var member string
	e.giveRecord(t, ownerEmail)
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM users WHERE email=$1 AND tenant_id=$2`, ownerEmail, e.tenantID).Scan(&member); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, vessel_id, status)
		SELECT $1, $2, id, 902, $3, 'submitted' FROM permit_types WHERE tenant_id=$1 AND spatial_mode='mooring'`, e.tenantID, member, boat.Id); err != nil {
		t.Fatal(err)
	}

	commitPath := "/api/v1/admin/vessels/" + boat.Id + "/photos/commit"
	jpeg := testJPEG(t, 1600, 900)

	// Auth/CSRF/validation boundaries.
	if r := owner.post(commitPath, obj("photoDraftIds", []string{uuid.NewString()})); r.StatusCode != 403 {
		t.Fatalf("resident commit: %d", r.StatusCode)
	}
	if r := e.anon(t, ptown).post(commitPath, obj("photoDraftIds", []string{uuid.NewString()})); r.StatusCode != 401 && r.StatusCode != 403 {
		t.Fatalf("anon commit: %d", r.StatusCode)
	}
	if _, f := refusalOf(t, admin.post(commitPath, obj("photoDraftIds", []string{})), 400); f != "photoDraftIds" {
		t.Fatalf("empty commit field=%q", f)
	}
	tooMany := make([]string, 51)
	for i := range tooMany {
		tooMany[i] = uuid.NewString()
	}
	if msg, f := refusalOf(t, admin.post(commitPath, obj("photoDraftIds", tooMany)), 400); f != "photoDraftIds" || msg != "Send at most 50 photos at once." {
		t.Fatalf("51 commit: %q %q", msg, f)
	}

	// Stage 12 drafts individually with ?purpose=gallery.
	draftIDs := make([]string, 12)
	for i := range draftIDs {
		draftIDs[i] = uuid.NewString()
		r := putPhotoDraft(admin, "/api/v1/admin/vessels/"+boat.Id+"/photo-drafts/"+draftIDs[i]+"?purpose=gallery", "image/jpeg", jpeg, true)
		if r.StatusCode != 201 {
			t.Fatalf("stage draft %d: %d", i, r.StatusCode)
		}
	}
	var beforePhotos []photoJSON
	decode(t, admin.get("/api/v1/admin/vessels/"+boat.Id+"/photos"), &beforePhotos)
	if len(beforePhotos) != 0 {
		t.Fatalf("drafts escaped before commit: %d", len(beforePhotos))
	}

	// Commit all 12 in one call.
	r = admin.post(commitPath, obj("photoDraftIds", draftIDs, "caption", "Storm survey", "sharedWithOwner", true))
	if r.StatusCode != 201 {
		t.Fatalf("commit 12: %d", r.StatusCode)
	}
	var out struct {
		Photos []photoJSON `json:"photos"`
	}
	decode(t, r, &out)
	if len(out.Photos) != 12 {
		t.Fatalf("committed photos = %d, want 12", len(out.Photos))
	}
	for _, p := range out.Photos {
		if p.Caption != "Storm survey" || !p.SharedWithOwner || p.Source != "harbormaster" {
			t.Fatalf("committed photo: %+v", p)
		}
	}

	// One system entry, one audit row, one feed row, one owner email with 5 inline + 7 more note.
	var sysBodies []string
	rows, err := e.superPool.Query(ctx, `SELECT m.body FROM vessel_messages m JOIN vessel_threads th ON th.id = m.thread_id
		WHERE th.vessel_id=$1 AND m.author_role='system'`, boat.Id)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var b string
		_ = rows.Scan(&b)
		sysBodies = append(sysBodies, b)
	}
	rows.Close()
	if len(sysBodies) != 1 || sysBodies[0] != "The harbormaster shared 12 photos." {
		t.Fatalf("system entries: %v", sysBodies)
	}
	var audits, feedN int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM admin_audit_log WHERE action='vessel.photo.add' AND tenant_id=$1 AND target_user_id=$2`, e.tenantID, member).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("audits=%d %v", audits, err)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE kind='vessel.photo_added' AND vessel_id=$1`, boat.Id).Scan(&feedN); err != nil || feedN != 1 {
		t.Fatalf("feedN=%d %v", feedN, err)
	}
	var mails int
	for _, m := range e.mail.to(ownerEmail) {
		if strings.Contains(m.Subject, "shared photos of Twelve Wind") {
			mails++
			if len(m.Inline) != 5 || m.Inline[4].ContentID != "p5" {
				t.Fatalf("inline count = %d, want 5", len(m.Inline))
			}
			if !strings.Contains(m.HTMLBody, "There are 7 more photos on your vessel page.") {
				t.Fatalf("missing remaining count note in email: %s", m.HTMLBody)
			}
		}
	}
	if mails != 1 {
		t.Fatalf("owner emails = %d, want 1", mails)
	}
}

// TestVesselPhotosSoftDeleteAndRestoreE2E proves soft delete preserves blobs, clears hero_photo_id
// (for both owner and shared harbormaster hero photos), hides removed photos from active
// galleries/reads/hero selection, enforces photoVisibleTo in archive views, and restores items.
func TestVesselPhotosSoftDeleteAndRestoreE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	const ptown = "ptown"
	const glou = "glou"

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	const boaterEmail = "softmedia@ptown.test"
	boater := e.client(t, ptown)
	boater.ensureCSRF()
	if r := boater.post("/api/v1/auth/register", obj("email", boaterEmail, "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatalf("register boater: %d", r.StatusCode)
	}
	completeProfile(t, boater)

	var types []struct {
		Id   string `json:"id"`
		Slug string `json:"slug"`
	}
	decode(t, boater.get("/api/v1/vessel-types"), &types)
	var boat struct {
		Id          string  `json:"id"`
		HeroPhotoId *string `json:"heroPhotoId"`
	}
	decodeStatus(t, boater.post("/api/v1/vessels", obj("vesselTypeId", types[0].Id, "name", "Soft Sail", "lengthFt", 18, "commercial", false)), 200, &boat)

	var boaterID string
	e.giveRecord(t, boaterEmail)
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM users WHERE email=$1 AND tenant_id=$2`, boaterEmail, e.tenantID).Scan(&boaterID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, vessel_id, status)
		SELECT $1, $2, id, 910, $3, 'submitted' FROM permit_types WHERE tenant_id=$1 AND spatial_mode='mooring'`, e.tenantID, boaterID, boat.Id); err != nil {
		t.Fatal(err)
	}

	// Set up a second municipality (Gloucester) with a usage link on the same vessel.
	var gtid, glouBoater, glouType string
	if err := e.superPool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('glou','Gloucester') RETURNING id::text`).Scan(&gtid); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `INSERT INTO users (tenant_id,identity_id,email,role,status)
		SELECT $1, identity_id, email, 'admin', 'active' FROM users WHERE id=$2`, gtid, e.ownerID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `INSERT INTO users (tenant_id,identity_id,email,role,status)
		SELECT $1, identity_id, email, 'user', 'active' FROM users WHERE id=$2 RETURNING id::text`, gtid, boaterID).Scan(&glouBoater); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `WITH g AS (
		   INSERT INTO gl_codes (tenant_id, code) VALUES ($1,'5000') RETURNING id
		 )
		 INSERT INTO permit_types (tenant_id,name,slug,description,price_cents,gl_code_id,active,billing_period,spatial_mode)
		 SELECT $1,'Glou permit','glou-permit','',0,g.id,'t','annual','none' FROM g RETURNING id::text`, gtid).Scan(&glouType); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, vessel_id, status)
		VALUES ($1, $2, $3, 1, $4, 'submitted')`, gtid, glouBoater, glouType, boat.Id); err != nil {
		t.Fatal(err)
	}
	glouAdmin := e.client(t, glou)
	glouAdmin.ensureCSRF()
	if r := glouAdmin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("gloucester login: %d", r.StatusCode)
	}

	ownerBase := "/api/v1/vessels/" + boat.Id + "/photos"
	adminBase := "/api/v1/admin/vessels/" + boat.Id + "/photos"
	jpeg := testJPEG(t, 400, 300)

	var pOwner, pShared, pPriv photoJSON
	decodeStatus(t, uploadPhoto(boater, ownerBase, "image/jpeg", jpeg, map[string]string{"caption": "Owner deck"}), 201, &pOwner)
	decodeStatus(t, uploadPhoto(admin, adminBase, "image/jpeg", jpeg, map[string]string{"caption": "Ptown shared", "shared": "true"}), 201, &pShared)
	decodeStatus(t, uploadPhoto(admin, adminBase, "image/jpeg", jpeg, map[string]string{"caption": "Ptown private", "shared": "false"}), 201, &pPriv)

	// Owner sets shared harbormaster photo as hero; admin soft-deleting it clears hero_photo_id.
	if r := boater.put("/api/v1/vessels/"+boat.Id+"/hero", obj("photoId", pShared.Id)); r.StatusCode != 204 {
		t.Fatalf("set hero to shared: %d", r.StatusCode)
	}
	if r := admin.del(adminBase + "/" + pShared.Id); r.StatusCode != 204 {
		t.Fatalf("admin soft-delete shared hero: %d", r.StatusCode)
	}
	boat.HeroPhotoId = nil
	decode(t, boater.get("/api/v1/vessels/"+boat.Id), &boat)
	if boat.HeroPhotoId != nil {
		t.Fatalf("hero_photo_id must clear when shared hero photo is soft-deleted, got %v", *boat.HeroPhotoId)
	}

	// Owner soft-deletes their own photo as well; admin also soft-deletes private photo.
	if r := boater.del(ownerBase + "/" + pOwner.Id); r.StatusCode != 204 {
		t.Fatalf("owner soft-delete: %d", r.StatusCode)
	}
	if r := admin.del(adminBase + "/" + pPriv.Id); r.StatusCode != 204 {
		t.Fatalf("admin soft-delete private: %d", r.StatusCode)
	}

	// Blobs for all 3 photos remain in storage.
	for _, pid := range []string{pOwner.Id, pShared.Id, pPriv.Id} {
		var sk, tk string
		if err := e.superPool.QueryRow(ctx, `SELECT storage_key, thumb_storage_key FROM vessel_photos WHERE id=$1`, pid).Scan(&sk, &tk); err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{sk, tk, sk + ".email.jpg"} {
			rc, err := e.blob.Get(ctx, k)
			if err != nil {
				t.Fatalf("blob %s missing after soft delete: %v", k, err)
			}
			_ = rc.Close()
		}
	}

	// Active lists, normal image reads, mutations, and hero selection hide/reject removed photos.
	var active []photoJSON
	decode(t, boater.get(ownerBase), &active)
	if len(active) != 0 {
		t.Fatalf("owner active photos must be empty, got %+v", active)
	}
	decode(t, admin.get(adminBase), &active)
	if len(active) != 0 {
		t.Fatalf("admin active photos must be empty, got %+v", active)
	}
	if r := boater.get(ownerBase + "/" + pOwner.Id + "/image"); r.StatusCode != 404 {
		t.Fatalf("normal owner image for removed photo: %d", r.StatusCode)
	}
	if r := admin.get(adminBase + "/" + pShared.Id + "/image"); r.StatusCode != 404 {
		t.Fatalf("normal admin image for removed photo: %d", r.StatusCode)
	}
	if r := boater.patch(ownerBase+"/"+pOwner.Id, obj("caption", "edit removed")); r.StatusCode != 404 {
		t.Fatalf("patch removed owner photo: %d", r.StatusCode)
	}
	if r := admin.patch(adminBase+"/"+pShared.Id, obj("caption", "edit removed")); r.StatusCode != 404 {
		t.Fatalf("patch removed admin photo: %d", r.StatusCode)
	}
	if _, f := refusalOf(t, boater.put("/api/v1/vessels/"+boat.Id+"/hero", obj("photoId", pOwner.Id)), 400); f != "photoId" {
		t.Fatalf("setting removed photo as hero: field=%q, want photoId", f)
	}

	// Archive views enforce photoVisibleTo:
	// - Owner sees pOwner and pShared (NOT pPriv).
	// - Ptown admin sees pOwner, pShared, and pPriv.
	// - Gloucester admin sees ONLY pOwner (NEVER ptown's shared or private photos).
	type archivedPhotoJSON struct {
		photoJSON
		RemovedAt *string `json:"removedAt"`
	}
	var ownerArch, adminArch, glouArch []archivedPhotoJSON
	decodeStatus(t, boater.get(ownerBase+"?archived=true"), 200, &ownerArch)
	if len(ownerArch) != 2 {
		t.Fatalf("owner archived count = %d, want 2: %+v", len(ownerArch), ownerArch)
	}
	for _, p := range ownerArch {
		if p.Id == pPriv.Id || p.RemovedAt == nil {
			t.Fatalf("unexpected owner archived photo: %+v", p)
		}
	}
	decodeStatus(t, admin.get(adminBase+"?archived=true"), 200, &adminArch)
	if len(adminArch) != 3 {
		t.Fatalf("ptown admin archived count = %d, want 3", len(adminArch))
	}
	decodeStatus(t, glouAdmin.get(adminBase+"?archived=true"), 200, &glouArch)
	if len(glouArch) != 1 || glouArch[0].Id != pOwner.Id {
		t.Fatalf("gloucester archived must see only owner photo, got %+v", glouArch)
	}

	// Archived image endpoint respects photoVisibleTo.
	if r := boater.get(ownerBase + "/" + pOwner.Id + "/image?size=thumb&archived=true"); r.StatusCode != 200 {
		t.Fatalf("owner archived thumb = %d, want 200", r.StatusCode)
	}
	if r := boater.get(ownerBase + "/" + pPriv.Id + "/image?size=thumb&archived=true"); r.StatusCode != 404 {
		t.Fatalf("owner archived private thumb = %d, want 404", r.StatusCode)
	}
	if r := glouAdmin.get(adminBase + "/" + pShared.Id + "/image?size=thumb&archived=true"); r.StatusCode != 404 {
		t.Fatalf("gloucester archived ptown thumb = %d, want 404", r.StatusCode)
	}

	// Cross-owner / cross-role restore refusals.
	if r := boater.post(ownerBase+"/"+pShared.Id+"/restore", nil); r.StatusCode != 403 {
		t.Fatalf("owner restoring admin photo: want 403, got %d", r.StatusCode)
	}
	if r := admin.post(adminBase+"/"+pOwner.Id+"/restore", nil); r.StatusCode != 403 {
		t.Fatalf("admin restoring owner photo: want 403, got %d", r.StatusCode)
	}
	if r := glouAdmin.post(adminBase+"/"+pShared.Id+"/restore", nil); r.StatusCode != 404 {
		t.Fatalf("gloucester restoring ptown photo: want 404, got %d", r.StatusCode)
	}

	// Quota check on restore: padding active owner photos to MaxPhotosPerSource refuses restore with 400.
	if _, err := e.superPool.Exec(ctx, `INSERT INTO vessel_photos (vessel_id, source, storage_key, thumb_storage_key, content_type, size_bytes, width, height)
		SELECT $1, 'owner', 'quotapad-'||g, 'quotapad-'||g||'.t', 'image/jpeg', 1, 1, 1 FROM generate_series(1, $2) g`, boat.Id, vessels.MaxPhotosPerSource); err != nil {
		t.Fatal(err)
	}
	if _, f := refusalOf(t, boater.post(ownerBase+"/"+pOwner.Id+"/restore", nil), 400); f != "file" {
		t.Fatalf("restore over quota: want field file, got %q", f)
	}
	if _, err := e.superPool.Exec(ctx, `DELETE FROM vessel_photos WHERE storage_key LIKE 'quotapad-%'`); err != nil {
		t.Fatal(err)
	}

	// Valid restores: owner restores pOwner, admin restores pShared.
	var restoredOwner, restoredShared archivedPhotoJSON
	decodeStatus(t, boater.post(ownerBase+"/"+pOwner.Id+"/restore", nil), 200, &restoredOwner)
	if restoredOwner.Id != pOwner.Id || restoredOwner.RemovedAt != nil {
		t.Fatalf("restored owner photo: %+v", restoredOwner)
	}
	decodeStatus(t, admin.post(adminBase+"/"+pShared.Id+"/restore", nil), 200, &restoredShared)
	if restoredShared.Id != pShared.Id || restoredShared.RemovedAt != nil {
		t.Fatalf("restored shared photo: %+v", restoredShared)
	}
	// Restoring an already active photo returns 404.
	if r := boater.post(ownerBase+"/"+pOwner.Id+"/restore", nil); r.StatusCode != 404 {
		t.Fatalf("restoring active photo: want 404, got %d", r.StatusCode)
	}
	// Restored photos reappear in active lists and conversations; hero stays nil until chosen again.
	decode(t, boater.get(ownerBase), &active)
	if len(active) != 2 {
		t.Fatalf("owner active photos after restore = %d, want 2", len(active))
	}
	boat.HeroPhotoId = nil
	decode(t, boater.get("/api/v1/vessels/"+boat.Id), &boat)
	if boat.HeroPhotoId != nil {
		t.Fatalf("restored photo must not auto-set hero_photo_id: %v", *boat.HeroPhotoId)
	}
	var feedCount int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE kind='vessel.photo_restored' AND vessel_id=$1`, boat.Id).Scan(&feedCount); err != nil || feedCount != 2 {
		t.Fatalf("vessel.photo_restored feed rows = %d, want 2 (err=%v)", feedCount, err)
	}
}
