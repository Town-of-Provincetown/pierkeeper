package api_test

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

func makeTestPNGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := range 16 {
		for x := range 16 {
			img.Set(x, y, color.RGBA{R: 200, G: 25, B: 124, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func postMultipartPhoto(t *testing.T, c *client, path, filename, contentType, caption string, data []byte) *http.Response {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if caption != "" {
		if err := mw.WriteField("caption", caption); err != nil {
			t.Fatal(err)
		}
	}
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", `form-data; name="file"; filename="`+filename+`"`)
	h.Set("Content-Type", contentType)
	fw, err := mw.CreatePart(h)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest("POST", c.base+path, &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if c.csrf != "" {
		req.Header.Set("X-CSRF-Token", c.csrf)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestPatonManagementE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	ctx := context.Background()

	anon := e.anon(t, ptown)
	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	// Non-admin resident user for 403 checks.
	resHash, err := auth.Hash("residentpass12")
	if err != nil {
		t.Fatal(err)
	}
	var resIdentID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `
		WITH i AS (INSERT INTO identities (password_hash, display_name, is_platform_admin, status)
		VALUES ($1, 'Boater Bob', false, 'active') RETURNING id),
		e AS (INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'boater@ptown.test', true, now() FROM i)
		SELECT id FROM i`, resHash).Scan(&resIdentID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, 'boater@ptown.test', 'user', 'active')`, e.tenantID, resIdentID); err != nil {
		t.Fatal(err)
	}
	resident := e.client(t, ptown)
	resident.ensureCSRF()
	if r := resident.post("/api/v1/auth/login", obj("email", "boater@ptown.test", "password", "residentpass12")); r.StatusCode != 200 {
		t.Fatalf("resident login: %d", r.StatusCode)
	}

	// Auth gates: unauthenticated (401) and non-admin (403).
	if r := anon.get("/api/v1/admin/patons"); r.StatusCode != 401 {
		t.Fatalf("anon list patons = %d, want 401", r.StatusCode)
	}
	if r := resident.get("/api/v1/admin/patons"); r.StatusCode != 403 {
		t.Fatalf("resident list patons = %d, want 403", r.StatusCode)
	}

	// 400 ErrorResponse validation on create.
	badCreates := []struct {
		name  string
		body  map[string]any
		field string
	}{
		{
			name:  "blank_aid_name",
			body:  obj("aidName", "   ", "permittedPoint", obj("type", "Point", "coordinates", []float64{-70.18, 42.05})),
			field: "aidName",
		},
		{
			name:  "out_of_bounds_point",
			body:  obj("aidName", "Buoy 1", "permittedPoint", obj("type", "Point", "coordinates", []float64{-190.0, 42.05})),
			field: "permittedPoint",
		},
		{
			name:  "polygon_instead_of_point",
			body:  obj("aidName", "Buoy 1", "permittedPoint", obj("type", "Polygon", "coordinates", [][][]float64{{{-70.18, 42.05}, {-70.17, 42.05}, {-70.17, 42.06}, {-70.18, 42.05}}})),
			field: "permittedPoint",
		},
		{
			name:  "null_coordinate",
			body:  obj("aidName", "Buoy 1", "permittedPoint", obj("type", "Point", "coordinates", []any{nil, 42.05})),
			field: "permittedPoint",
		},
		{
			name:  "long_llnr",
			body:  obj("aidName", "Buoy 1", "llnrOrLocalId", strings.Repeat("x", 121), "permittedPoint", obj("type", "Point", "coordinates", []float64{-70.18, 42.05})),
			field: "llnrOrLocalId",
		},
	}
	for _, tc := range badCreates {
		r := admin.post("/api/v1/admin/patons", tc.body)
		if r.StatusCode != 400 {
			t.Fatalf("%s status = %d, want 400", tc.name, r.StatusCode)
		}
		var er struct {
			Message string  `json:"message"`
			Field   *string `json:"field"`
		}
		decode(t, r, &er)
		if er.Field == nil || *er.Field != tc.field {
			t.Fatalf("%s field = %v, want %q (msg=%q)", tc.name, er.Field, tc.field, er.Message)
		}
	}

	// Create PATON with all 9 CG-2554 fields.
	permLng, permLat := -70.1800, 42.0500
	cr := admin.post("/api/v1/admin/patons", obj(
		"aidName", "West End Channel Buoy 1",
		"llnrOrLocalId", "LLNR-13245",
		"waterway", "Provincetown Harbor",
		"permittedPoint", obj("type", "Point", "coordinates", []float64{permLng, permLat}),
		"structureType", "Can",
		"colorAndDaymark", "Green with SG daymark",
		"characteristicOrSignal", "Fl G 4s",
		"seasonalDates", "May 1 – Oct 31",
		"ownerContact", "Harbormaster Office (508-555-0140)",
	))
	if cr.StatusCode != 200 {
		t.Fatalf("create paton: %d", cr.StatusCode)
	}
	var created struct {
		ID           string   `json:"id"`
		AidName      string   `json:"aidName"`
		PermittedLng float64  `json:"permittedLng"`
		PermittedLat float64  `json:"permittedLat"`
		LatestStatus string   `json:"latestStatus"`
		LatestDistM  *float64 `json:"latestDistanceM"`
		CheckCount   int      `json:"checkCount"`
	}
	decode(t, cr, &created)
	if created.ID == "" || created.LatestStatus != "unchecked" || created.CheckCount != 0 || created.LatestDistM != nil {
		t.Fatalf("unexpected created paton: %+v", created)
	}

	// List PATONs + public vs admin GET /api/v1/map exposure.
	var list []struct {
		ID      string `json:"id"`
		AidName string `json:"aidName"`
	}
	decode(t, admin.get("/api/v1/admin/patons"), &list)
	if len(list) != 1 || list[0].ID != created.ID {
		t.Fatalf("list patons = %+v, want 1 item", list)
	}

	var pubMap, adminMap struct {
		Patons struct {
			Type     string `json:"type"`
			Features []struct {
				Geometry   map[string]any `json:"geometry"`
				Properties map[string]any `json:"properties"`
			} `json:"features"`
		} `json:"patons"`
	}
	decode(t, anon.get("/api/v1/map"), &pubMap)
	decode(t, admin.get("/api/v1/map"), &adminMap)
	if pubMap.Patons.Type != "FeatureCollection" || len(pubMap.Patons.Features) != 1 {
		t.Fatalf("public map patons = %+v, want 1 feature", pubMap.Patons)
	}
	if _, leaked := pubMap.Patons.Features[0].Properties["ownerContact"]; leaked {
		t.Fatalf("public map leaked ownerContact: %+v", pubMap.Patons.Features[0].Properties)
	}
	if adminMap.Patons.Features[0].Properties["ownerContact"] != "Harbormaster Office (508-555-0140)" {
		t.Fatalf("admin map missing ownerContact: %+v", adminMap.Patons.Features[0].Properties)
	}

	// Update PATON.
	ur := admin.put("/api/v1/admin/patons/"+created.ID, obj(
		"aidName", "West End Channel Buoy 1A",
		"llnrOrLocalId", "LLNR-13245",
		"waterway", "Provincetown Harbor",
		"permittedPoint", obj("type", "Point", "coordinates", []float64{permLng, permLat}),
		"structureType", "Can",
		"colorAndDaymark", "Green with SG daymark",
		"characteristicOrSignal", "Fl G 2.5s",
		"seasonalDates", "Apr 15 – Nov 15",
		"ownerContact", "Harbormaster Office (508-555-0140)",
	))
	if ur.StatusCode != 200 {
		t.Fatalf("update paton: %d", ur.StatusCode)
	}
	if r := admin.put("/api/v1/admin/patons/"+uuid.NewString(), obj(
		"aidName", "Ghost",
		"permittedPoint", obj("type", "Point", "coordinates", []float64{permLng, permLat}),
	)); r.StatusCode != 404 {
		t.Fatalf("update missing paton = %d, want 404", r.StatusCode)
	}

	// Field check validation (400 ErrorResponse).
	badCheck := admin.post("/api/v1/admin/patons/"+created.ID+"/checks", obj(
		"observedPoint", obj("type", "Point", "coordinates", []float64{-70.18, 42.05}),
		"status", "bogus_status",
	))
	if badCheck.StatusCode != 400 {
		t.Fatalf("bad check status = %d, want 400", badCheck.StatusCode)
	}
	var badCheckErr struct {
		Field *string `json:"field"`
	}
	decode(t, badCheck, &badCheckErr)
	if badCheckErr.Field == nil || *badCheckErr.Field != "status" {
		t.Fatalf("bad check field = %v, want status", badCheckErr.Field)
	}

	// Null coordinate inside check observedPoint returns 400 ErrorResponse (never 500).
	nullCheck := admin.post("/api/v1/admin/patons/"+created.ID+"/checks", obj(
		"observedPoint", obj("type", "Point", "coordinates", []any{nil, 42.05}),
		"status", "on_station",
	))
	if nullCheck.StatusCode != 400 {
		t.Fatalf("null coord check status = %d, want 400", nullCheck.StatusCode)
	}

	// Record off_station check ~150m northeast.
	// Verify server-computed distanceM AND verify permittedPoint is NOT mutated.
	obsLng, obsLat := -70.1785, 42.0510
	chkResp := admin.post("/api/v1/admin/patons/"+created.ID+"/checks", obj(
		"observedPoint", obj("type", "Point", "coordinates", []float64{obsLng, obsLat}),
		"checkedAt", "2026-12-09T12:00:00Z",
		"status", "off_station",
		"notes", "Dragged southeast after storm",
	))
	if chkResp.StatusCode != 200 {
		t.Fatalf("record check: %d", chkResp.StatusCode)
	}
	var chk struct {
		ID        string  `json:"id"`
		DistanceM float64 `json:"distanceM"`
		Status    string  `json:"status"`
		Photos    []struct {
			ID         string `json:"id"`
			StorageKey string `json:"storageKey"`
		} `json:"photos"`
	}
	decode(t, chkResp, &chk)
	if chk.Status != "off_station" || chk.DistanceM < 120 || chk.DistanceM > 220 || len(chk.Photos) != 0 {
		t.Fatalf("unexpected check: %+v", chk)
	}

	// Upload two real multipart PNG photos to the recorded check, fetch image & thumb, delete photo 1, keep photo 2 for cascade cleanup.
	pngBytes := makeTestPNGBytes(t)
	upResp := postMultipartPhoto(t, admin, "/api/v1/admin/patons/"+created.ID+"/checks/"+chk.ID+"/photos", "buoy.png", "image/png", "Verification shot", pngBytes)
	if upResp.StatusCode != 200 {
		bodyBytes, _ := io.ReadAll(upResp.Body)
		t.Fatalf("upload check photo = %d (%s)", upResp.StatusCode, string(bodyBytes))
	}
	var uploadedPhoto struct {
		ID         string `json:"id"`
		StorageKey string `json:"storageKey"`
	}
	decode(t, upResp, &uploadedPhoto)

	upResp2 := postMultipartPhoto(t, admin, "/api/v1/admin/patons/"+created.ID+"/checks/"+chk.ID+"/photos", "buoy2.png", "image/png", "Secondary angle", pngBytes)
	if upResp2.StatusCode != 200 {
		bodyBytes, _ := io.ReadAll(upResp2.Body)
		t.Fatalf("upload check photo 2 = %d (%s)", upResp2.StatusCode, string(bodyBytes))
	}
	var uploadedPhoto2 struct {
		ID              string `json:"id"`
		StorageKey      string `json:"storageKey"`
		ThumbStorageKey string `json:"thumbStorageKey"`
	}
	decode(t, upResp2, &uploadedPhoto2)

	imgResp := admin.get("/api/v1/admin/patons/" + created.ID + "/checks/" + chk.ID + "/photos/" + uploadedPhoto.ID + "/image?size=thumb")
	if imgResp.StatusCode != 200 {
		t.Fatalf("get photo thumb = %d", imgResp.StatusCode)
	}
	etag1 := imgResp.Header.Get("ETag")
	_ = imgResp.Body.Close()

	// Valid same-tenant If-None-Match returns 304.
	req304, err := http.NewRequest("GET", admin.base+"/api/v1/admin/patons/"+created.ID+"/checks/"+chk.ID+"/photos/"+uploadedPhoto.ID+"/image?size=thumb", nil)
	if err != nil {
		t.Fatal(err)
	}
	req304.Header.Set("If-None-Match", etag1)
	res304, err := admin.http.Do(req304)
	if err != nil {
		t.Fatal(err)
	}
	_ = res304.Body.Close()
	if res304.StatusCode != 304 {
		t.Fatalf("expected 304 for matching ETag, got %d", res304.StatusCode)
	}

	// Verify GET /admin/patons/{id} preserves permitted_point unchanged and includes checks & photos.
	var detail struct {
		Paton struct {
			AidName      string   `json:"aidName"`
			PermittedLng float64  `json:"permittedLng"`
			PermittedLat float64  `json:"permittedLat"`
			LatestStatus string   `json:"latestStatus"`
			LatestDistM  *float64 `json:"latestDistanceM"`
			CheckCount   int      `json:"checkCount"`
		} `json:"paton"`
		Checks []struct {
			ID     string `json:"id"`
			Photos []struct {
				ID string `json:"id"`
			} `json:"photos"`
		} `json:"checks"`
	}
	decode(t, admin.get("/api/v1/admin/patons/"+created.ID), &detail)
	if detail.Paton.PermittedLng != permLng || detail.Paton.PermittedLat != permLat {
		t.Fatalf("permitted_point mutated after field check! got (%v, %v), want (%v, %v)",
			detail.Paton.PermittedLng, detail.Paton.PermittedLat, permLng, permLat)
	}
	if detail.Paton.LatestStatus != "off_station" || detail.Paton.CheckCount != 1 || len(detail.Checks) != 1 || len(detail.Checks[0].Photos) != 2 {
		t.Fatalf("unexpected detail: %+v", detail)
	}

	// Soft-delete the first uploaded multipart photo and verify blob preservation + If-None-Match returns 404 (not 304).
	if r := admin.del("/api/v1/admin/patons/" + created.ID + "/checks/" + chk.ID + "/photos/" + uploadedPhoto.ID); r.StatusCode != 204 {
		t.Fatalf("delete check photo = %d", r.StatusCode)
	}
	if rc, err := e.blob.Get(ctx, uploadedPhoto.StorageKey); err != nil {
		t.Fatalf("expected soft-deleted photo blob %q to be preserved: %v", uploadedPhoto.StorageKey, err)
	} else {
		_ = rc.Close()
	}
	reqDeleted304, err := http.NewRequest("GET", admin.base+"/api/v1/admin/patons/"+created.ID+"/checks/"+chk.ID+"/photos/"+uploadedPhoto.ID+"/image?size=thumb", nil)
	if err != nil {
		t.Fatal(err)
	}
	reqDeleted304.Header.Set("If-None-Match", etag1)
	resDeleted304, err := admin.http.Do(reqDeleted304)
	if err != nil {
		t.Fatal(err)
	}
	_ = resDeleted304.Body.Close()
	if resDeleted304.StatusCode != 404 {
		t.Fatalf("deleted photo with If-None-Match = %d, want 404", resDeleted304.StatusCode)
	}
	archivedImgResp := admin.get("/api/v1/admin/patons/" + created.ID + "/checks/" + chk.ID + "/photos/" + uploadedPhoto.ID + "/image?size=thumb&archived=true")
	if archivedImgResp.StatusCode != 200 {
		t.Fatalf("archived photo preview = %d, want 200", archivedImgResp.StatusCode)
	}
	_ = archivedImgResp.Body.Close()

	// Verify CG-2554 report endpoint.
	var report struct {
		MunicipalityName string `json:"municipalityName"`
		PermittedDMS     string `json:"permittedDms"`
		Paton            struct {
			AidName                string `json:"aidName"`
			LlnrOrLocalID          string `json:"llnrOrLocalId"`
			Waterway               string `json:"waterway"`
			StructureType          string `json:"structureType"`
			ColorAndDaymark        string `json:"colorAndDaymark"`
			CharacteristicOrSignal string `json:"characteristicOrSignal"`
			SeasonalDates          string `json:"seasonalDates"`
			OwnerContact           string `json:"ownerContact"`
		} `json:"paton"`
		LatestCheck *struct {
			Status    string  `json:"status"`
			DistanceM float64 `json:"distanceM"`
		} `json:"latestCheck"`
	}
	decode(t, admin.get("/api/v1/admin/patons/"+created.ID+"/cg-2554"), &report)
	if report.MunicipalityName != "Provincetown" || !strings.Contains(report.PermittedDMS, "N") || !strings.Contains(report.PermittedDMS, "W") {
		t.Fatalf("unexpected CG-2554 report header: %+v", report)
	}
	if report.Paton.AidName != "West End Channel Buoy 1A" || report.LatestCheck == nil || report.LatestCheck.Status != "off_station" {
		t.Fatalf("unexpected CG-2554 report body: %+v", report)
	}

	// Cross-tenant isolation: create a second town ("chatham") with its own admin.
	var tidB, userB uuid.UUID
	if err := e.superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('chatham', 'Chatham') RETURNING id`).Scan(&tidB); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, 'boater@ptown.test', 'admin', 'active') RETURNING id`, tidB, resIdentID).Scan(&userB); err != nil {
		t.Fatal(err)
	}
	adminB := e.client(t, "chatham")
	adminB.ensureCSRF()
	if r := adminB.post("/api/v1/auth/login", obj("email", "boater@ptown.test", "password", "residentpass12")); r.StatusCode != 200 {
		t.Fatalf("adminB login: %d", r.StatusCode)
	}
	var listB []any
	decode(t, adminB.get("/api/v1/admin/patons"), &listB)
	if len(listB) != 0 {
		t.Fatalf("cross-tenant list = %d, want 0", len(listB))
	}
	if r := adminB.get("/api/v1/admin/patons/" + created.ID); r.StatusCode != 404 {
		t.Fatalf("cross-tenant get paton = %d, want 404", r.StatusCode)
	}
	if r := adminB.get("/api/v1/admin/patons/" + created.ID + "/cg-2554"); r.StatusCode != 404 {
		t.Fatalf("cross-tenant cg-2554 = %d, want 404", r.StatusCode)
	}
	if r := adminB.post("/api/v1/admin/patons/"+created.ID+"/checks", obj(
		"observedPoint", obj("type", "Point", "coordinates", []float64{-70.18, 42.05}),
		"status", "on_station",
	)); r.StatusCode != 404 {
		t.Fatalf("cross-tenant record check = %d, want 404", r.StatusCode)
	}
	if r := adminB.del("/api/v1/admin/patons/" + created.ID); r.StatusCode != 404 {
		t.Fatalf("cross-tenant delete paton = %d, want 404", r.StatusCode)
	}
	reqCross304, err := http.NewRequest("GET", adminB.base+"/api/v1/admin/patons/"+created.ID+"/checks/"+chk.ID+"/photos/"+uploadedPhoto2.ID+"/image?size=thumb", nil)
	if err != nil {
		t.Fatal(err)
	}
	reqCross304.Header.Set("If-None-Match", `"`+uploadedPhoto2.ID+`-thumb"`)
	resCross304, err := adminB.http.Do(reqCross304)
	if err != nil {
		t.Fatal(err)
	}
	_ = resCross304.Body.Close()
	if resCross304.StatusCode != 404 {
		t.Fatalf("cross-tenant photo with If-None-Match = %d, want 404", resCross304.StatusCode)
	}

	// Soft-delete PATON and verify blob preservation + audit log + activity feed counts.
	if r := admin.del("/api/v1/admin/patons/" + created.ID); r.StatusCode != 204 {
		t.Fatalf("delete paton: %d", r.StatusCode)
	}
	if rc, err := e.blob.Get(ctx, uploadedPhoto2.StorageKey); err != nil {
		t.Fatalf("expected soft-deleted PATON photo blob %q to be preserved: %v", uploadedPhoto2.StorageKey, err)
	} else {
		_ = rc.Close()
	}
	if rc, err := e.blob.Get(ctx, uploadedPhoto2.ThumbStorageKey); err != nil {
		t.Fatalf("expected soft-deleted PATON thumb blob %q to be preserved: %v", uploadedPhoto2.ThumbStorageKey, err)
	} else {
		_ = rc.Close()
	}
	if r := admin.get("/api/v1/admin/patons/" + created.ID); r.StatusCode != 404 {
		t.Fatalf("get deleted paton = %d, want 404", r.StatusCode)
	}

	var auditCount, feedCount int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM admin_audit_log WHERE tenant_id = $1 AND action LIKE 'paton.%'`, e.tenantID).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount != 7 {
		t.Fatalf("paton auditCount = %d, want 7 (create, update, check, 2x photo_added, photo_deleted, delete)", auditCount)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE tenant_id = $1 AND kind LIKE 'paton.%'`, e.tenantID).Scan(&feedCount); err != nil {
		t.Fatal(err)
	}
	if feedCount != 5 {
		t.Fatalf("paton feedCount = %d, want 5 (created, updated, check_recorded, photo_deleted, deleted)", feedCount)
	}
}
