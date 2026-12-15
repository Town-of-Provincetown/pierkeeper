package api_test

import (
	"bytes"
	"context"
	"image"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
)

func TestMooringPhotosSoftDeleteE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	const ptown = "ptown"

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	// Register a permit holder and an unlinked resident.
	const holderEmail = "mholder@ptown.test"
	holder := e.client(t, ptown)
	holder.ensureCSRF()
	if r := holder.post("/api/v1/auth/register", obj("email", holderEmail, "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatalf("register holder: %d", r.StatusCode)
	}
	e.giveRecord(t, holderEmail)
	var holderUserID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `SELECT id FROM users WHERE email = $1 AND tenant_id = $2`, holderEmail, e.tenantID).Scan(&holderUserID); err != nil {
		t.Fatal(err)
	}

	outsider := e.client(t, ptown)
	outsider.ensureCSRF()
	if r := outsider.post("/api/v1/auth/register", obj("email", "outsider@ptown.test", "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatalf("register outsider: %d", r.StatusCode)
	}

	m1, err := e.spatial.CreateMooring(ctx, e.tenantID, `{"type":"Point","coordinates":[-70.181,42.051]}`, nil, "assigned", &holderUserID, "MP-1", spatial.MooringFieldsInput{})
	if err != nil {
		t.Fatalf("CreateMooring: %v", err)
	}
	var ptID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `SELECT id FROM permit_types WHERE tenant_id = $1 AND spatial_mode = 'mooring' LIMIT 1`, e.tenantID).Scan(&ptID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, mooring_id, permit_number, status)
		VALUES ($1, $2, $3, $4, 'MP-PERMIT-1', 'active')`, e.tenantID, ptID, holderUserID, m1.ID); err != nil {
		t.Fatal(err)
	}

	var bossIdentID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `SELECT identity_id FROM users WHERE id = $1`, e.ownerID).Scan(&bossIdentID); err != nil {
		t.Fatal(err)
	}
	bossActor := &auth.Identity{
		IdentityID:   bossIdentID,
		Email:        e.adminEmail,
		DisplayName:  "Boss Admin",
		TenantID:     e.tenantID,
		MembershipID: e.ownerID,
		Role:         "admin",
	}

	const key = "moorings/mp1/shackle.jpg"
	const thumbKey = "moorings/mp1/shackle.thumb.jpg"
	if err := e.blob.Put(ctx, key, bytes.NewReader([]byte("img")), 3); err != nil {
		t.Fatal(err)
	}
	if err := e.blob.Put(ctx, thumbKey, bytes.NewReader([]byte("thm")), 3); err != nil {
		t.Fatal(err)
	}
	photo, err := e.spatial.AddMooringPhoto(ctx, e.tenantID, m1.ID, bossActor, spatial.AddMooringPhotoInput{
		Kind:            spatial.MooringPhotoKindHardware,
		StorageKey:      key,
		ThumbStorageKey: thumbKey,
		ContentType:     "image/jpeg",
		SizeBytes:       3,
		Width:           100,
		Height:          100,
		Caption:         "Bottom chain",
	})
	if err != nil {
		t.Fatalf("AddMooringPhoto: %v", err)
	}

	type mpJSON struct {
		Id        string  `json:"id"`
		Caption   string  `json:"caption"`
		RemovedAt *string `json:"removedAt"`
	}

	adminListPath := "/api/v1/admin/moorings/" + m1.ID.String() + "/photos"
	holderListPath := "/api/v1/moorings/" + m1.ID.String() + "/photos"

	// Active reads: admin and current holder see the photo; outsider/anon are refused.
	var list []mpJSON
	decodeStatus(t, admin.get(adminListPath), http.StatusOK, &list)
	if len(list) != 1 || list[0].Id != photo.ID.String() {
		t.Fatalf("admin active mooring photos = %+v", list)
	}
	decodeStatus(t, holder.get(holderListPath), http.StatusOK, &list)
	if len(list) != 1 || list[0].Id != photo.ID.String() {
		t.Fatalf("holder active mooring photos = %+v", list)
	}
	if r := outsider.get(holderListPath); r.StatusCode != http.StatusForbidden {
		t.Fatalf("non-holder mooring photos = %d, want 403", r.StatusCode)
	}
	if r := holder.get(adminListPath); r.StatusCode != http.StatusForbidden {
		t.Fatalf("resident on admin mooring photos = %d, want 403", r.StatusCode)
	}
	if r := e.anon(t, ptown).get(holderListPath); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anon mooring photos = %d, want 401", r.StatusCode)
	}

	// Soft-delete preserves blobs and sets removed_at.
	if r := admin.del(adminListPath + "/" + photo.ID.String()); r.StatusCode != http.StatusNoContent {
		t.Fatalf("delete mooring photo = %d, want 204", r.StatusCode)
	}
	var removedAt *string
	if err := e.superPool.QueryRow(ctx, `SELECT removed_at::text FROM mooring_photos WHERE id = $1`, photo.ID).Scan(&removedAt); err != nil || removedAt == nil {
		t.Fatalf("mooring_photos.removed_at must be set: %v %v", removedAt, err)
	}
	for _, k := range []string{key, thumbKey} {
		rc, err := e.blob.Get(ctx, k)
		if err != nil {
			t.Fatalf("mooring photo blob %s must be preserved: %v", k, err)
		}
		_ = rc.Close()
	}

	// Active lists for admin and holder hide the removed photo; admin archive lists it.
	decodeStatus(t, admin.get(adminListPath), http.StatusOK, &list)
	if len(list) != 0 {
		t.Fatalf("admin active after delete = %+v", list)
	}
	decodeStatus(t, holder.get(holderListPath), http.StatusOK, &list)
	if len(list) != 0 {
		t.Fatalf("holder active after delete = %+v", list)
	}
	decodeStatus(t, admin.get(adminListPath+"?archived=true"), http.StatusOK, &list)
	if len(list) != 1 || list[0].Id != photo.ID.String() || list[0].RemovedAt == nil {
		t.Fatalf("admin archived mooring photos = %+v", list)
	}

	// Cross-tenant isolation: another town cannot see or restore m1's archived photo.
	if _, err := e.superPool.Exec(ctx, `INSERT INTO tenants (slug, name) VALUES ('glou', 'Gloucester')`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `INSERT INTO users (tenant_id, identity_id, email, role, status)
		SELECT id, $1, $2, 'admin', 'active' FROM tenants WHERE slug = 'glou'`, bossIdentID, e.adminEmail); err != nil {
		t.Fatal(err)
	}
	glouAdmin := e.client(t, "glou")
	glouAdmin.ensureCSRF()
	if r := glouAdmin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("gloucester login: %d", r.StatusCode)
	}
	if r := glouAdmin.get(adminListPath + "?archived=true"); r.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-tenant archived mooring photos = %d, want 404", r.StatusCode)
	}
	if r := glouAdmin.post(adminListPath+"/"+photo.ID.String()+"/restore", nil); r.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-tenant restore mooring photo = %d, want 404", r.StatusCode)
	}

	// Resident cannot restore.
	if r := holder.post(adminListPath+"/"+photo.ID.String()+"/restore", nil); r.StatusCode != http.StatusForbidden {
		t.Fatalf("holder restore mooring photo = %d, want 403", r.StatusCode)
	}

	// Admin restores the photo cleanly; holder sees it again; second restore returns 404.
	var restored mpJSON
	decodeStatus(t, admin.post(adminListPath+"/"+photo.ID.String()+"/restore", nil), http.StatusOK, &restored)
	if restored.Id != photo.ID.String() || restored.RemovedAt != nil {
		t.Fatalf("restored mooring photo = %+v", restored)
	}
	decodeStatus(t, holder.get(holderListPath), http.StatusOK, &list)
	if len(list) != 1 || list[0].Id != photo.ID.String() {
		t.Fatalf("holder active after restore = %+v", list)
	}
	if r := admin.post(adminListPath+"/"+photo.ID.String()+"/restore", nil); r.StatusCode != http.StatusNotFound {
		t.Fatalf("restoring active mooring photo = %d, want 404", r.StatusCode)
	}

	var remCount, resCount int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE tenant_id=$1 AND mooring_id=$2 AND kind='mooring.photo_removed'`, e.tenantID, m1.ID).Scan(&remCount); err != nil || remCount != 1 {
		t.Fatalf("mooring.photo_removed count = %d, want 1 (err=%v)", remCount, err)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE tenant_id=$1 AND mooring_id=$2 AND kind='mooring.photo_restored'`, e.tenantID, m1.ID).Scan(&resCount); err != nil || resCount != 1 {
		t.Fatalf("mooring.photo_restored count = %d, want 1 (err=%v)", resCount, err)
	}
}

func postMooringPhotoMultipart(t *testing.T, c *client, path, contentType string, data []byte, fields map[string]string) *http.Response {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	if data != nil {
		h := make(textproto.MIMEHeader)
		h.Set("Content-Disposition", `form-data; name="file"; filename="mooring.jpg"`)
		if contentType != "" {
			h.Set("Content-Type", contentType)
		}
		fw, err := mw.CreatePart(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, c.base+path, &buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if c.csrf != "" {
		req.Header.Set("X-CSRF-Token", c.csrf)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	return resp
}

func decodeAPIError(t *testing.T, r *http.Response, wantStatus int, wantField string) {
	t.Helper()
	var er api.ErrorResponse
	decodeStatus(t, r, wantStatus, &er)
	if strings.TrimSpace(er.Message) == "" {
		t.Fatalf("expected non-empty ErrorResponse.Message for status %d, got %+v", wantStatus, er)
	}
	if wantField != "" && (er.Field == nil || *er.Field != wantField) {
		t.Fatalf("ErrorResponse.Field = %v, want %q (status %d, msg %q)", er.Field, wantField, wantStatus, er.Message)
	}
}

func TestMooringPhotosUploadCaptionAndBinaryE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	const ptown = "ptown"
	const glou = "glou"

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	// Register current holder and non-holder resident in Town A.
	const holderEmail = "holder-bin@ptown.test"
	holder := e.client(t, ptown)
	holder.ensureCSRF()
	if r := holder.post("/api/v1/auth/register", obj("email", holderEmail, "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatalf("register holder: %d", r.StatusCode)
	}
	e.giveRecord(t, holderEmail)
	var holderUserID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `SELECT id FROM users WHERE email = $1 AND tenant_id = $2`, holderEmail, e.tenantID).Scan(&holderUserID); err != nil {
		t.Fatal(err)
	}

	outsider := e.client(t, ptown)
	outsider.ensureCSRF()
	if r := outsider.post("/api/v1/auth/register", obj("email", "nonholder@ptown.test", "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatalf("register outsider: %d", r.StatusCode)
	}

	// Seed a second municipality (Gloucester) with an admin sharing the admin identity.
	var bossIdentID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `SELECT identity_id FROM users WHERE id = $1`, e.ownerID).Scan(&bossIdentID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `INSERT INTO tenants (slug, name) VALUES ($1, 'Gloucester')`, glou); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `INSERT INTO users (tenant_id, identity_id, email, role, status)
		SELECT id, $1, $2, 'admin', 'active' FROM tenants WHERE slug = $3`, bossIdentID, e.adminEmail, glou); err != nil {
		t.Fatal(err)
	}
	glouAdmin := e.client(t, glou)
	glouAdmin.ensureCSRF()
	if r := glouAdmin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("gloucester login: %d", r.StatusCode)
	}

	// Create two moorings (m1 assigned with active permit, m2 separate), plus one inspection on m1.
	m1, err := e.spatial.CreateMooring(ctx, e.tenantID, `{"type":"Point","coordinates":[-70.181,42.051]}`, nil, "assigned", &holderUserID, "MP-240", spatial.MooringFieldsInput{})
	if err != nil {
		t.Fatalf("CreateMooring m1: %v", err)
	}
	m2, err := e.spatial.CreateMooring(ctx, e.tenantID, `{"type":"Point","coordinates":[-70.182,42.052]}`, nil, "available", nil, "MP-241", spatial.MooringFieldsInput{})
	if err != nil {
		t.Fatalf("CreateMooring m2: %v", err)
	}
	var ptID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `SELECT id FROM permit_types WHERE tenant_id = $1 AND spatial_mode = 'mooring' LIMIT 1`, e.tenantID).Scan(&ptID); err != nil {
		t.Fatal(err)
	}
	var permitID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, mooring_id, permit_number, status)
		VALUES ($1, $2, $3, $4, 'MP-PERMIT-240', 'active') RETURNING id`, e.tenantID, ptID, holderUserID, m1.ID).Scan(&permitID); err != nil {
		t.Fatal(err)
	}

	bossActor := &auth.Identity{
		IdentityID:   bossIdentID,
		Email:        e.adminEmail,
		DisplayName:  "Boss Admin",
		TenantID:     e.tenantID,
		MembershipID: e.ownerID,
		Role:         "admin",
	}
	inspM1, err := e.spatial.CreateMooringInspection(ctx, e.tenantID, m1.ID, bossActor, spatial.CreateInspectionInput{
		InspectedAt:   time.Now().UTC().Add(-2 * time.Hour),
		InspectorName: "Diver Pat",
		Result:        spatial.InspectionResultPass,
		Notes:         "Chain intact",
	})
	if err != nil {
		t.Fatalf("CreateMooringInspection m1: %v", err)
	}
	inspM2, err := e.spatial.CreateMooringInspection(ctx, e.tenantID, m2.ID, bossActor, spatial.CreateInspectionInput{
		InspectedAt:   time.Now().UTC().Add(-2 * time.Hour),
		InspectorName: "Diver Pat",
		Result:        spatial.InspectionResultPass,
	})
	if err != nil {
		t.Fatalf("CreateMooringInspection m2: %v", err)
	}

	adminPhotosPath := "/api/v1/admin/moorings/" + m1.ID.String() + "/photos"
	holderPhotosPath := "/api/v1/moorings/" + m1.ID.String() + "/photos"
	jpg := testJPEG(t, 1600, 900)
	png := pngBytes(t, 800, 600)

	// 1. Auth checks on upload: unauthenticated -> 401, non-admin -> 403, cross-tenant -> 404.
	if r := postMooringPhotoMultipart(t, e.anon(t, ptown), adminPhotosPath, "image/jpeg", jpg, map[string]string{"kind": "hardware"}); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anon upload = %d, want 401", r.StatusCode)
	}
	if r := postMooringPhotoMultipart(t, holder, adminPhotosPath, "image/jpeg", jpg, map[string]string{"kind": "hardware"}); r.StatusCode != http.StatusForbidden {
		t.Fatalf("holder upload = %d, want 403", r.StatusCode)
	}
	decodeAPIError(t, postMooringPhotoMultipart(t, glouAdmin, adminPhotosPath, "image/jpeg", jpg, map[string]string{"kind": "hardware"}), http.StatusNotFound, "")

	// 2. Upload validation & ErrorResponse { message, field } checks.
	decodeAPIError(t, postMooringPhotoMultipart(t, admin, adminPhotosPath, "", nil, map[string]string{"kind": "hardware"}), http.StatusBadRequest, "file")
	decodeAPIError(t, postMooringPhotoMultipart(t, admin, adminPhotosPath, "image/heic", jpg, map[string]string{"kind": "hardware"}), http.StatusUnsupportedMediaType, "file")
	decodeAPIError(t, postMooringPhotoMultipart(t, admin, adminPhotosPath, "image/jpeg", []byte("not-a-jpeg"), map[string]string{"kind": "hardware"}), http.StatusUnsupportedMediaType, "file")
	decodeAPIError(t, postMooringPhotoMultipart(t, admin, adminPhotosPath, "image/jpeg", make([]byte, (20<<20)+10), map[string]string{"kind": "hardware"}), http.StatusRequestEntityTooLarge, "file")
	decodeAPIError(t, postMooringPhotoMultipart(t, admin, adminPhotosPath, "image/jpeg", jpg, map[string]string{"kind": "vessel"}), http.StatusBadRequest, "kind")
	decodeAPIError(t, postMooringPhotoMultipart(t, admin, adminPhotosPath, "image/jpeg", jpg, map[string]string{"kind": "hardware", "caption": strings.Repeat("x", 301)}), http.StatusBadRequest, "caption")
	decodeAPIError(t, postMooringPhotoMultipart(t, admin, adminPhotosPath, "image/jpeg", jpg, map[string]string{"kind": "inspection", "inspectionId": "not-a-uuid"}), http.StatusBadRequest, "inspectionId")
	decodeAPIError(t, postMooringPhotoMultipart(t, admin, adminPhotosPath, "image/jpeg", jpg, map[string]string{"kind": "inspection", "inspectionId": uuid.New().String()}), http.StatusBadRequest, "inspectionId")
	decodeAPIError(t, postMooringPhotoMultipart(t, admin, adminPhotosPath, "image/jpeg", jpg, map[string]string{"kind": "inspection", "inspectionId": inspM2.ID.String()}), http.StatusBadRequest, "inspectionId")

	// Verify failed inspectionId / bad mooring uploads left zero rows in mooring_photos.
	var photoCount int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM mooring_photos WHERE mooring_id = $1`, m1.ID).Scan(&photoCount); err != nil || photoCount != 0 {
		t.Fatalf("expected 0 mooring_photos after failed uploads, got %d (err=%v)", photoCount, err)
	}

	// 3. Successful multipart upload: hardware JPEG + inspection PNG linked to inspM1.
	type mpResp struct {
		Id             string  `json:"id"`
		MooringId      string  `json:"mooringId"`
		InspectionId   *string `json:"inspectionId"`
		Kind           string  `json:"kind"`
		Caption        string  `json:"caption"`
		ContentType    string  `json:"contentType"`
		SizeBytes      int64   `json:"sizeBytes"`
		Width          int     `json:"width"`
		Height         int     `json:"height"`
		UploadedByName *string `json:"uploadedByName"`
	}
	var hwPhoto, inspPhoto mpResp
	decodeStatus(t, postMooringPhotoMultipart(t, admin, adminPhotosPath, "image/jpeg", jpg, map[string]string{
		"kind":    "hardware",
		"caption": "  Swivel and pennant  ",
	}), http.StatusCreated, &hwPhoto)
	if hwPhoto.Kind != "hardware" || hwPhoto.Caption != "Swivel and pennant" || hwPhoto.Width != 1600 || hwPhoto.Height != 900 || hwPhoto.ContentType != "image/jpeg" {
		t.Fatalf("unexpected hardware upload response: %+v", hwPhoto)
	}

	decodeStatus(t, postMooringPhotoMultipart(t, admin, adminPhotosPath, "image/png", png, map[string]string{
		"kind":         "inspection",
		"inspectionId": inspM1.ID.String(),
		"caption":      "Chain shackle close-up",
	}), http.StatusCreated, &inspPhoto)
	if inspPhoto.Kind != "inspection" || inspPhoto.InspectionId == nil || *inspPhoto.InspectionId != inspM1.ID.String() || inspPhoto.Width != 800 || inspPhoto.Height != 600 || inspPhoto.ContentType != "image/png" {
		t.Fatalf("unexpected inspection upload response: %+v", inspPhoto)
	}

	// 4. Caption update via PATCH /admin/moorings/{id}/photos/{photoId}.
	decodeAPIError(t, admin.patch(adminPhotosPath+"/"+hwPhoto.Id, obj()), http.StatusBadRequest, "caption")
	decodeAPIError(t, admin.patch(adminPhotosPath+"/"+hwPhoto.Id, obj("caption", strings.Repeat("y", 301))), http.StatusBadRequest, "caption")
	if r := holder.patch(adminPhotosPath+"/"+hwPhoto.Id, obj("caption", "Resident edit")); r.StatusCode != http.StatusForbidden {
		t.Fatalf("holder patch = %d, want 403", r.StatusCode)
	}
	decodeAPIError(t, glouAdmin.patch(adminPhotosPath+"/"+hwPhoto.Id, obj("caption", "Cross-town")), http.StatusNotFound, "")

	var patched mpResp
	decodeStatus(t, admin.patch(adminPhotosPath+"/"+hwPhoto.Id, obj("caption", "  Updated swivel caption  ")), http.StatusOK, &patched)
	if patched.Caption != "Updated swivel caption" {
		t.Fatalf("patched caption = %q, want %q", patched.Caption, "Updated swivel caption")
	}
	// Clearing caption to empty string works when caption field is present.
	decodeStatus(t, admin.patch(adminPhotosPath+"/"+hwPhoto.Id, obj("caption", "")), http.StatusOK, &patched)
	if patched.Caption != "" {
		t.Fatalf("cleared caption = %q, want empty", patched.Caption)
	}

	// 5. Binary reads (admin & current permit holder) for both full and thumbnail + ETag / Cache-Control.
	adminFullURL := adminPhotosPath + "/" + hwPhoto.Id + "/image"
	adminThumbURL := adminFullURL + "?size=thumb"
	holderFullURL := holderPhotosPath + "/" + inspPhoto.Id + "/image"
	holderThumbURL := holderFullURL + "?size=thumb"
	holderHwThumbURL := holderPhotosPath + "/" + hwPhoto.Id + "/image?size=thumb"

	// Admin full & thumb.
	af := admin.get(adminFullURL)
	if af.StatusCode != http.StatusOK || af.Header.Get("Content-Type") != "image/jpeg" || af.Header.Get("Cache-Control") != "private, no-cache" || af.Header.Get("ETag") == "" {
		t.Fatalf("admin full headers = status=%d ct=%q cc=%q etag=%q", af.StatusCode, af.Header.Get("Content-Type"), af.Header.Get("Cache-Control"), af.Header.Get("ETag"))
	}
	afBytes, _ := io.ReadAll(af.Body)
	_ = af.Body.Close()
	if !bytes.Equal(afBytes, jpg) {
		t.Fatalf("admin full bytes mismatch: got %d, want %d", len(afBytes), len(jpg))
	}

	at := admin.get(adminThumbURL)
	if at.StatusCode != http.StatusOK || at.Header.Get("Content-Type") != "image/jpeg" || at.Header.Get("Cache-Control") != "private, no-cache" {
		t.Fatalf("admin thumb status=%d ct=%q cc=%q", at.StatusCode, at.Header.Get("Content-Type"), at.Header.Get("Cache-Control"))
	}
	cfg, _, err := image.DecodeConfig(at.Body)
	_ = at.Body.Close()
	if err != nil || cfg.Width != 480 || cfg.Height != 270 {
		t.Fatalf("admin thumb dimensions = %+v (err=%v)", cfg, err)
	}
	adminThumbETag := at.Header.Get("ETag")

	// Matching If-None-Match returns 304 for authorized admin.
	req304, _ := http.NewRequest(http.MethodGet, admin.base+adminThumbURL, nil)
	req304.Header.Set("If-None-Match", adminThumbETag)
	if res304, err := admin.http.Do(req304); err != nil || res304.StatusCode != http.StatusNotModified {
		t.Fatalf("admin If-None-Match = %v %v, want 304", res304, err)
	} else {
		_ = res304.Body.Close()
	}

	// Holder reads both inspection (PNG) and hardware (JPEG thumb) photos.
	hf := holder.get(holderFullURL)
	if hf.StatusCode != http.StatusOK || hf.Header.Get("Content-Type") != "image/png" || hf.Header.Get("Cache-Control") != "private, no-cache" {
		t.Fatalf("holder full status=%d ct=%q cc=%q", hf.StatusCode, hf.Header.Get("Content-Type"), hf.Header.Get("Cache-Control"))
	}
	hfBytes, _ := io.ReadAll(hf.Body)
	_ = hf.Body.Close()
	if !bytes.Equal(hfBytes, png) {
		t.Fatalf("holder full PNG bytes mismatch")
	}

	ht := holder.get(holderThumbURL)
	if ht.StatusCode != http.StatusOK || ht.Header.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("holder thumb status=%d ct=%q", ht.StatusCode, ht.Header.Get("Content-Type"))
	}
	holderThumbETag := ht.Header.Get("ETag")
	_ = ht.Body.Close()
	if r := holder.get(holderHwThumbURL); r.StatusCode != http.StatusOK {
		t.Fatalf("holder hardware thumb status = %d, want 200", r.StatusCode)
	} else {
		_ = r.Body.Close()
	}

	// Unauthorized binary reads: anon -> 401, non-holder -> 403 ErrorResponse, cross-town -> 404/403.
	if r := e.anon(t, ptown).get(holderFullURL); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anon holder image = %d, want 401", r.StatusCode)
	}
	decodeAPIError(t, outsider.get(holderFullURL), http.StatusForbidden, "")
	decodeAPIError(t, glouAdmin.get(adminFullURL), http.StatusNotFound, "")
	decodeAPIError(t, glouAdmin.get(holderFullURL), http.StatusNotFound, "")
	if r := holder.get(adminFullURL); r.StatusCode != http.StatusForbidden {
		t.Fatalf("holder on admin image = %d, want 403", r.StatusCode)
	}

	// Soft-delete hides photo from normal admin & holder image reads even when If-None-Match is sent,
	// while admin ?archived=true still previews it, and restore makes it readable again.
	if r := admin.del(adminPhotosPath + "/" + inspPhoto.Id); r.StatusCode != http.StatusNoContent {
		t.Fatalf("delete photo = %d, want 204", r.StatusCode)
	}
	reqDelAdmin, _ := http.NewRequest(http.MethodGet, admin.base+adminPhotosPath+"/"+inspPhoto.Id+"/image?size=thumb", nil)
	reqDelAdmin.Header.Set("If-None-Match", `"`+inspPhoto.Id+`-thumb"`)
	if r, err := admin.http.Do(reqDelAdmin); err != nil {
		t.Fatal(err)
	} else {
		decodeAPIError(t, r, http.StatusNotFound, "")
	}
	reqDelHolder, _ := http.NewRequest(http.MethodGet, holder.base+holderThumbURL, nil)
	reqDelHolder.Header.Set("If-None-Match", holderThumbETag)
	if r, err := holder.http.Do(reqDelHolder); err != nil {
		t.Fatal(err)
	} else {
		decodeAPIError(t, r, http.StatusNotFound, "")
	}
	if r := admin.get(adminPhotosPath + "/" + inspPhoto.Id + "/image?archived=true"); r.StatusCode != http.StatusOK {
		t.Fatalf("admin archived image preview = %d, want 200", r.StatusCode)
	} else {
		_ = r.Body.Close()
	}
	// Holder cannot bypass archive check via ?archived=true.
	decodeAPIError(t, holder.get(holderFullURL+"?archived=true"), http.StatusNotFound, "")

	// Restore photo -> holder can stream again; then revoke permit -> holder loses access (even with If-None-Match).
	if r := admin.post(adminPhotosPath+"/"+inspPhoto.Id+"/restore", nil); r.StatusCode != http.StatusOK {
		t.Fatalf("restore photo = %d, want 200", r.StatusCode)
	}
	if r := holder.get(holderFullURL); r.StatusCode != http.StatusOK {
		t.Fatalf("holder full after restore = %d, want 200", r.StatusCode)
	} else {
		_ = r.Body.Close()
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE permits SET status = 'revoked' WHERE id = $1`, permitID); err != nil {
		t.Fatal(err)
	}
	reqRevoked, _ := http.NewRequest(http.MethodGet, holder.base+holderThumbURL, nil)
	reqRevoked.Header.Set("If-None-Match", holderThumbETag)
	if r, err := holder.http.Do(reqRevoked); err != nil {
		t.Fatal(err)
	} else {
		decodeAPIError(t, r, http.StatusForbidden, "")
	}

	// Public map endpoint must stay free of mooring photo storage keys and URLs.
	mapResp := e.anon(t, ptown).get("/api/v1/map")
	if mapResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/map = %d", mapResp.StatusCode)
	}
	mapBody, _ := io.ReadAll(mapResp.Body)
	_ = mapResp.Body.Close()
	for _, leak := range []string{"mooring-photos", hwPhoto.Id, inspPhoto.Id, "thumbStorageKey", "storageKey"} {
		if bytes.Contains(mapBody, []byte(leak)) {
			t.Fatalf("public GET /api/v1/map leaked mooring photo identifier %q", leak)
		}
	}
}
