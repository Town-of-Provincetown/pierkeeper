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
	"strings"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/images"
)

func makeValidTestPNG(w, h int) []byte {
	im := image.NewRGBA(image.Rect(0, 0, w, h))
	im.Set(0, 0, color.RGBA{R: 14, G: 165, B: 233, A: 255})
	var buf bytes.Buffer
	_ = png.Encode(&buf, im)
	return buf.Bytes()
}

func TestAuthorityLogoE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()

	hash, err := auth.Hash("superadminpw12")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `
		WITH i AS (
			INSERT INTO identities (password_hash, is_platform_admin, status)
			VALUES ($1, true, 'active')
			RETURNING id
		)
		INSERT INTO identity_emails (identity_id, email, is_primary, verified_at)
		SELECT id, 'ops@harbor.app', true, now() FROM i`, hash); err != nil {
		t.Fatal(err)
	}

	const poly = `ST_Multi(ST_GeomFromText('POLYGON((-70.1 41.9,-70.0 41.9,-70.0 42.0,-70.1 42.0,-70.1 41.9))', 4326))`
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO towns (geoid, name, state, census_kind, suggested_slug, coastal, hidden, website, geom, display_geom) VALUES
		('2500174385', 'Wellfleet', 'MA', 'town', 'wellfleet-ma', true, false, 'https://www.wellfleet-ma.gov', `+poly+`, `+poly+`),
		('2500155500', 'Provincetown', 'MA', 'town', 'provincetown-ma', true, false, 'https://www.provincetown-ma.gov', `+poly+`, `+poly+`),
		('2500112995', 'Chatham', 'MA', 'town', 'chatham-ma', true, false, 'https://www.chatham-ma.gov', `+poly+`, `+poly+`),
		('2500170605', 'Truro', 'MA', 'town', 'truro-ma', true, true, 'https://www.truro-ma.gov', `+poly+`, `+poly+`),
		('2502782000', 'Worcester', 'MA', 'city', 'worcester-ma', false, false, NULL, `+poly+`, `+poly+`)
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE tenants SET town_geoid = '2500155500' WHERE id = $1`, e.tenantID); err != nil {
		t.Fatal(err)
	}
	// Also create an unlinked customer tenant to exercise 409 on unlinked console logo endpoints.
	if _, err := e.superPool.Exec(ctx, `INSERT INTO tenants (slug, name, primary_color) VALUES ('unlinked-marina', 'Unlinked Marina', '#0ea5e9')`); err != nil {
		t.Fatal(err)
	}

	ops := e.anon(t, "")
	if r := ops.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("ops login: %d", r.StatusCode)
	}
	var trackerKey, researchKey struct {
		Token string
	}
	decodeStatus(t, ops.post("/api/v1/admin/tracker/api-keys", obj("name", "Tracker bot", "scope", "tracker")), 201, &trackerKey)
	decodeStatus(t, ops.post("/api/v1/admin/tracker/api-keys", obj("name", "Research bot", "scope", "research")), 201, &researchKey)

	agent := e.client(t, "")
	agent.header("Authorization", "Bearer "+researchKey.Token)
	wrongScope := e.client(t, "")
	wrongScope.header("Authorization", "Bearer "+trackerKey.Token)
	tenantResearch := e.client(t, "ptown")
	tenantResearch.header("Authorization", "Bearer "+researchKey.Token)

	pngBytes := makeValidTestPNG(64, 48)
	validSVG := []byte(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 50"><!-- strip --><rect width="100" height="50" fill="#0ea5e9"/></svg>`)
	evilSVG := []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="100" height="100"><script>alert(1)</script></svg>`)

	// 1. Auth & scope guards on agent and console endpoints.
	if r := uploadTo(e.client(t, ""), "/api/v1/research/authorities/wellfleet-ma/logo", "image/png", "logo.png", pngBytes, map[string]string{"sourceUrl": "https://www.wellfleet-ma.gov/harbor"}); r.StatusCode != 401 {
		t.Fatalf("no key agent upload: %d, want 401", r.StatusCode)
	}
	if r := uploadTo(wrongScope, "/api/v1/research/authorities/wellfleet-ma/logo", "image/png", "logo.png", pngBytes, map[string]string{"sourceUrl": "https://www.wellfleet-ma.gov/harbor"}); r.StatusCode != 403 {
		t.Fatalf("wrong scope agent upload: %d, want 403", r.StatusCode)
	}
	if r := uploadTo(tenantResearch, "/api/v1/research/authorities/wellfleet-ma/logo", "image/png", "logo.png", pngBytes, map[string]string{"sourceUrl": "https://www.wellfleet-ma.gov/harbor"}); r.StatusCode != 404 {
		t.Fatalf("tenant path agent upload: %d, want 404", r.StatusCode)
	}
	if r := uploadTo(agent, "/api/v1/research/authorities/provincetown-ma/logo", "image/png", "logo.png", pngBytes, map[string]string{"sourceUrl": "https://www.provincetown-ma.gov/harbor"}); r.StatusCode != 409 {
		t.Fatalf("customer authority agent upload: %d, want 409", r.StatusCode)
	}

	anon := e.anon(t, "")
	if r := anon.get("/api/v1/admin/authorities/wellfleet-ma/logo"); r.StatusCode != 401 {
		t.Fatalf("anon get logo: %d, want 401", r.StatusCode)
	}
	townAdmin := e.anon(t, "ptown")
	if r := townAdmin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("townAdmin login: %d", r.StatusCode)
	}
	if r := townAdmin.get("/api/v1/admin/authorities/wellfleet-ma/logo"); r.StatusCode != 403 {
		t.Fatalf("townAdmin get logo: %d, want 403", r.StatusCode)
	}

	// 2. Agent validation: untrusted sourceUrl, vendor without linkedFromUrl, malicious SVG, HTML, oversized.
	var errResp struct {
		Message string `json:"message"`
		Field   string `json:"field"`
	}
	decodeStatus(t, uploadTo(agent, "/api/v1/research/authorities/wellfleet-ma/logo", "image/png", "logo.png", pngBytes, map[string]string{
		"sourceUrl": "https://evil.example/logo.png",
	}), 400, &errResp)
	if errResp.Field != "sourceUrl" {
		t.Fatalf("untrusted sourceUrl field = %q, want sourceUrl", errResp.Field)
	}

	decodeStatus(t, uploadTo(agent, "/api/v1/research/authorities/wellfleet-ma/logo", "image/png", "logo.png", pngBytes, map[string]string{
		"sourceUrl": "https://dockwa.com/wellfleet/logo.png",
	}), 400, &errResp)
	if errResp.Field != "linkedFromUrl" {
		t.Fatalf("vendor without linkedFromUrl field = %q, want linkedFromUrl", errResp.Field)
	}

	decodeStatus(t, uploadTo(agent, "/api/v1/research/authorities/wellfleet-ma/logo", "image/svg+xml", "evil.svg", evilSVG, map[string]string{
		"sourceUrl": "https://www.wellfleet-ma.gov/harbor",
	}), 400, &errResp)
	if errResp.Field != "file" {
		t.Fatalf("malicious SVG field = %q, want file", errResp.Field)
	}

	decodeStatus(t, uploadTo(agent, "/api/v1/research/authorities/wellfleet-ma/logo", "image/png", "fake.png", []byte("<html>not png</html>"), map[string]string{
		"sourceUrl": "https://www.wellfleet-ma.gov/harbor",
	}), 400, &errResp)
	if errResp.Field != "file" {
		t.Fatalf("html file field = %q, want file", errResp.Field)
	}

	oversized := make([]byte, images.MaxLogoBytes+1)
	decodeStatus(t, uploadTo(agent, "/api/v1/research/authorities/wellfleet-ma/logo", "image/png", "big.png", oversized, map[string]string{
		"sourceUrl": "https://www.wellfleet-ma.gov/harbor",
	}), 400, &errResp)
	if errResp.Field != "file" {
		t.Fatalf("oversized file field = %q, want file", errResp.Field)
	}

	// Extra validation branches: unknown slug, missing file part, invalid multipart body, > MaxBytesReader (413),
	// bad linkedFromUrl, untrusted vendor linkedFromUrl, and bootstrap town without official website.
	if r := uploadTo(agent, "/api/v1/research/authorities/no-such-slug/logo", "image/png", "logo.png", pngBytes, map[string]string{
		"sourceUrl": "https://www.wellfleet-ma.gov/harbor",
	}); r.StatusCode != 404 {
		t.Fatalf("unknown slug agent upload = %d, want 404", r.StatusCode)
	}
	if r := agent.post("/api/v1/research/authorities/wellfleet-ma/logo", obj("sourceUrl", "https://www.wellfleet-ma.gov")); r.StatusCode != 400 {
		t.Fatalf("non-multipart agent upload = %d, want 400", r.StatusCode)
	}
	if r := uploadTo(agent, "/api/v1/research/authorities/wellfleet-ma/logo", "image/png", "logo.png", pngBytes, map[string]string{
		"sourceUrl":     "https://dockwa.com/wellfleet/logo.png",
		"linkedFromUrl": "https://evil.example/page",
	}); r.StatusCode != 400 {
		t.Fatalf("vendor bad linkedFromUrl = %d, want 400", r.StatusCode)
	}
	if r := uploadTo(agent, "/api/v1/research/authorities/wellfleet-ma/logo", "image/png", "logo.png", pngBytes, map[string]string{
		"sourceUrl":     "https://dockwa.com/wellfleet/logo.png",
		"linkedFromUrl": "not-a-url",
	}); r.StatusCode != 400 {
		t.Fatalf("invalid linkedFromUrl = %d, want 400", r.StatusCode)
	}
	if r := uploadTo(agent, "/api/v1/research/authorities/worcester-ma/logo", "image/png", "logo.png", pngBytes, map[string]string{
		"sourceUrl": "https://worcester.example/logo.png",
	}); r.StatusCode != 400 {
		t.Fatalf("bootstrap town untrusted sourceUrl = %d, want 400", r.StatusCode)
	}
	huge := make([]byte, images.MaxLogoBytes+(1<<20)+4096)
	if r := uploadTo(ops, "/api/v1/admin/authorities/wellfleet-ma/logo", "image/png", "huge.png", huge, nil); r.StatusCode != 413 {
		t.Fatalf("huge multipart upload = %d, want 413", r.StatusCode)
	}
	if r := ops.post("/api/v1/admin/authorities/wellfleet-ma/logo", obj("x", "y")); r.StatusCode != 400 {
		t.Fatalf("non-multipart admin upload = %d, want 400", r.StatusCode)
	}
	if r := agent.post("/api/v1/research/authorities/wellfleet-ma/logo", obj("x", "y")); r.StatusCode != 400 {
		t.Fatalf("non-multipart agent upload = %d, want 400", r.StatusCode)
	}
	{
		var emptyForm bytes.Buffer
		mw := multipart.NewWriter(&emptyForm)
		_ = mw.WriteField("sourceUrl", "https://www.wellfleet-ma.gov/harbor")
		_ = mw.Close()
		reqAgent, _ := http.NewRequest(http.MethodPost, "http://"+e.addr+"/api/v1/research/authorities/wellfleet-ma/logo", bytes.NewReader(emptyForm.Bytes()))
		reqAgent.Header.Set("Content-Type", mw.FormDataContentType())
		reqAgent.Header.Set("Authorization", "Bearer "+researchKey.Token)
		if r, err := http.DefaultClient.Do(reqAgent); err != nil || r.StatusCode != 400 {
			t.Fatalf("missing file agent upload = %v/%v, want 400", r, err)
		} else {
			r.Body.Close()
		}

		reqAdmin, _ := http.NewRequest(http.MethodPost, ops.base+"/api/v1/admin/authorities/wellfleet-ma/logo", bytes.NewReader(emptyForm.Bytes()))
		reqAdmin.Header.Set("Content-Type", mw.FormDataContentType())
		if ops.csrf != "" {
			reqAdmin.Header.Set("X-CSRF-Token", ops.csrf)
		}
		ops.extra(reqAdmin)
		if r, err := ops.http.Do(reqAdmin); err != nil || r.StatusCode != 400 {
			t.Fatalf("missing file admin upload = %v/%v, want 400", r, err)
		} else {
			r.Body.Close()
		}
	}
	if r := ops.post("/api/v1/admin/authorities/unlinked-marina/logo/decision", obj("decision", "approve")); r.StatusCode != 409 {
		t.Fatalf("unlinked decision = %d, want 409", r.StatusCode)
	}
	if r := ops.del("/api/v1/admin/authorities/unlinked-marina/logo"); r.StatusCode != 409 {
		t.Fatalf("unlinked delete = %d, want 409", r.StatusCode)
	}
	if r := uploadTo(ops, "/api/v1/admin/authorities/unlinked-marina/logo", "image/png", "logo.png", pngBytes, nil); r.StatusCode != 409 {
		t.Fatalf("unlinked admin upload = %d, want 409", r.StatusCode)
	}
	if r := ops.get("/api/v1/admin/authorities/no-such-slug/logo"); r.StatusCode != 404 {
		t.Fatalf("unknown slug GET logo = %d, want 404", r.StatusCode)
	}
	if r := ops.post("/api/v1/admin/authorities/no-such-slug/logo/decision", obj("decision", "approve")); r.StatusCode != 404 {
		t.Fatalf("unknown slug decision = %d, want 404", r.StatusCode)
	}
	if r := ops.del("/api/v1/admin/authorities/no-such-slug/logo"); r.StatusCode != 404 {
		t.Fatalf("unknown slug delete = %d, want 404", r.StatusCode)
	}
	if r := ops.post("/api/v1/admin/authorities/wellfleet-ma/logo/decision", nil); r.StatusCode != 400 {
		t.Fatalf("empty decision body = %d, want 400", r.StatusCode)
	}
	if r := ops.post("/api/v1/admin/authorities/wellfleet-ma/logo/decision", obj("decision", "reject")); r.StatusCode != 409 {
		t.Fatalf("reject with no proposed logo = %d, want 409", r.StatusCode)
	}
	if r := anon.get("/api/v1/towns/bad-geoid/logo"); r.StatusCode != 400 {
		t.Fatalf("bad geoid public logo = %d, want 400", r.StatusCode)
	}
	if r := anon.get("/api/v1/authorities/unlinked-marina/logo"); r.StatusCode != 404 {
		t.Fatalf("unlinked public logo = %d, want 404", r.StatusCode)
	}
	if r := ops.get("/api/v1/admin/authorities/unlinked-marina/logos/00000000-0000-0000-0000-000000000000/file"); r.StatusCode != 404 {
		t.Fatalf("unlinked console file = %d, want 404", r.StatusCode)
	}
	if r := ops.get("/api/v1/admin/authorities/wellfleet-ma/logos/not-a-uuid/file"); r.StatusCode != 404 {
		t.Fatalf("bad uuid console file = %d, want 404", r.StatusCode)
	}
	if r := townAdmin.get("/api/v1/admin/authorities/wellfleet-ma/logos/00000000-0000-0000-0000-000000000000/file"); r.StatusCode != 403 {
		t.Fatalf("townAdmin console file = %d, want 403", r.StatusCode)
	}
	if r := anon.get("/api/v1/admin/authorities/wellfleet-ma/logos/00000000-0000-0000-0000-000000000000/file"); r.StatusCode != 401 {
		t.Fatalf("anon console file = %d, want 401", r.StatusCode)
	}

	// 3. Valid agent SVG upload -> 201 proposed; public endpoint stays 404 while pending; preview works for superuser.
	var proposedSVG struct {
		ID          string `json:"id"`
		State       string `json:"state"`
		ContentType string `json:"contentType"`
		PreviewURL  string `json:"previewUrl"`
		URL         string `json:"url"`
		SourceKind  string `json:"sourceKind"`
	}
	decodeStatus(t, uploadTo(agent, "/api/v1/research/authorities/wellfleet-ma/logo", "image/svg+xml", "seal.svg", validSVG, map[string]string{
		"sourceUrl": "https://www.wellfleet-ma.gov/harbor",
	}), 201, &proposedSVG)
	if proposedSVG.State != "proposed" || proposedSVG.ContentType != "image/svg+xml" || proposedSVG.SourceKind != "official" || proposedSVG.URL != "" {
		t.Fatalf("unexpected proposed logo: %+v", proposedSVG)
	}

	if r := anon.get("/api/v1/authorities/wellfleet-ma/logo"); r.StatusCode != 404 {
		t.Fatalf("pending logo public slug GET = %d, want 404", r.StatusCode)
	}
	if r := anon.get("/api/v1/towns/2500174385/logo"); r.StatusCode != 404 {
		t.Fatalf("pending logo public geoid GET = %d, want 404", r.StatusCode)
	}

	prevRes := ops.get(proposedSVG.PreviewURL)
	if prevRes.StatusCode != 200 {
		t.Fatalf("console preview GET = %d, want 200", prevRes.StatusCode)
	}
	prevBody, _ := io.ReadAll(prevRes.Body)
	prevRes.Body.Close()
	if prevETag := prevRes.Header.Get("ETag"); prevETag != "" {
		reqPrev304, _ := http.NewRequest(http.MethodGet, ops.base+proposedSVG.PreviewURL, nil)
		reqPrev304.Header.Set("If-None-Match", prevETag)
		ops.extra(reqPrev304)
		if resPrev304, err := ops.http.Do(reqPrev304); err != nil || resPrev304.StatusCode != http.StatusNotModified {
			t.Fatalf("console preview 304 = %v/%v, want 304", resPrev304, err)
		} else {
			resPrev304.Body.Close()
		}
	}
	if prevRes.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff on preview")
	}
	if gotCSP := prevRes.Header.Get("Content-Security-Policy"); !strings.Contains(gotCSP, "sandbox") || !strings.Contains(gotCSP, "default-src 'none'") {
		t.Fatalf("missing SVG CSP on preview: %q", gotCSP)
	}
	if strings.Contains(string(prevBody), "<!-- strip -->") {
		t.Fatalf("sanitized SVG still contained comment: %s", prevBody)
	}

	// Workspace includes logo state.
	var ws struct {
		Logo struct {
			Proposed *struct {
				ID string `json:"id"`
			} `json:"proposed"`
			Approved *struct {
				ID string `json:"id"`
			} `json:"approved"`
		} `json:"logo"`
	}
	decodeStatus(t, ops.get("/api/v1/admin/authorities/wellfleet-ma/research"), 200, &ws)
	if ws.Logo.Proposed == nil || ws.Logo.Proposed.ID != proposedSVG.ID || ws.Logo.Approved != nil {
		t.Fatalf("workspace logo = %+v", ws.Logo)
	}

	// 4. Approve SVG -> public endpoints serve 200 with nosniff + CSP + ETag/304.
	type logoStateResp struct {
		Approved *struct {
			ID          string `json:"id"`
			URL         string `json:"url"`
			ContentType string `json:"contentType"`
			Sha256      string `json:"sha256"`
		} `json:"approved"`
		Proposed *struct {
			ID string `json:"id"`
		} `json:"proposed"`
	}
	var logoState logoStateResp
	decodeStatus(t, ops.post("/api/v1/admin/authorities/wellfleet-ma/logo/decision", obj("decision", "approve")), 200, &logoState)
	if logoState.Approved == nil || logoState.Proposed != nil || logoState.Approved.URL == "" {
		t.Fatalf("after approve: %+v", logoState)
	}
	var fetchedState logoStateResp
	decodeStatus(t, ops.get("/api/v1/admin/authorities/wellfleet-ma/logo"), 200, &fetchedState)
	if fetchedState.Approved == nil || fetchedState.Approved.ID != logoState.Approved.ID {
		t.Fatalf("GET logo state = %+v", fetchedState)
	}

	pubRes := anon.get(logoState.Approved.URL)
	if pubRes.StatusCode != 200 {
		t.Fatalf("public approved SVG GET = %d, want 200", pubRes.StatusCode)
	}
	_, _ = io.ReadAll(pubRes.Body)
	pubRes.Body.Close()
	if pubRes.Header.Get("Content-Type") != "image/svg+xml" ||
		pubRes.Header.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(pubRes.Header.Get("Content-Security-Policy"), "sandbox") ||
		!strings.Contains(pubRes.Header.Get("Cache-Control"), "immutable") {
		t.Fatalf("unexpected public SVG headers: %+v", pubRes.Header)
	}
	etag := pubRes.Header.Get("ETag")
	req304, _ := http.NewRequest(http.MethodGet, "http://"+e.addr+"/api/v1/authorities/wellfleet-ma/logo", nil)
	req304.Header.Set("If-None-Match", etag)
	res304, err := http.DefaultClient.Do(req304)
	if err != nil {
		t.Fatal(err)
	}
	res304.Body.Close()
	if res304.StatusCode != http.StatusNotModified {
		t.Fatalf("ETag 304 check = %d, want 304", res304.StatusCode)
	}

	// 5. Agent proposes PNG replacement -> reject keeps approved SVG intact; re-propose + approve replaces and cleans up.
	var propPNG struct {
		ID string `json:"id"`
	}
	decodeStatus(t, uploadTo(agent, "/api/v1/research/authorities/wellfleet-ma/logo", "image/png", "new.png", pngBytes, map[string]string{
		"sourceUrl":     "https://dockwa.com/wellfleet/logo.png",
		"linkedFromUrl": "https://www.wellfleet-ma.gov/harbor",
	}), 201, &propPNG)
	var afterReject logoStateResp
	decodeStatus(t, ops.post("/api/v1/admin/authorities/wellfleet-ma/logo/decision", obj("decision", "reject", "rejectionReason", "blurry")), 200, &afterReject)
	if afterReject.Approved == nil || afterReject.Approved.ContentType != "image/svg+xml" || afterReject.Proposed != nil {
		t.Fatalf("after reject replacement: %+v", afterReject)
	}

	decodeStatus(t, uploadTo(agent, "/api/v1/research/authorities/wellfleet-ma/logo", "image/png", "new.png", pngBytes, map[string]string{
		"sourceUrl": "https://www.wellfleet-ma.gov/harbor",
	}), 201, &propPNG)
	var afterApprovePNG logoStateResp
	decodeStatus(t, ops.post("/api/v1/admin/authorities/wellfleet-ma/logo/decision", obj("decision", "approve")), 200, &afterApprovePNG)
	if afterApprovePNG.Approved == nil || afterApprovePNG.Approved.ContentType != "image/png" || afterApprovePNG.Proposed != nil {
		t.Fatalf("after approving replacement: %+v", afterApprovePNG)
	}
	geoidRes := anon.get("/api/v1/towns/2500174385/logo?v=" + afterApprovePNG.Approved.Sha256[:12])
	geoidRes.Body.Close()
	if geoidRes.StatusCode != 200 || geoidRes.Header.Get("Content-Type") != "image/png" || !strings.Contains(geoidRes.Header.Get("Cache-Control"), "immutable") {
		t.Fatalf("geoid public logo = %d %s %s", geoidRes.StatusCode, geoidRes.Header.Get("Content-Type"), geoidRes.Header.Get("Cache-Control"))
	}
	if geoidETag := geoidRes.Header.Get("ETag"); geoidETag != "" {
		reqG304, _ := http.NewRequest(http.MethodGet, "http://"+e.addr+"/api/v1/towns/2500174385/logo", nil)
		reqG304.Header.Set("If-None-Match", geoidETag)
		if resG304, err := http.DefaultClient.Do(reqG304); err != nil || resG304.StatusCode != http.StatusNotModified {
			t.Fatalf("geoid ETag 304 = %v/%v, want 304", resG304, err)
		} else {
			resG304.Body.Close()
		}
	}
	// Public GET without ?v= returns short max-age Cache-Control.
	noVerRes := anon.get("/api/v1/authorities/wellfleet-ma/logo")
	noVerRes.Body.Close()
	if noVerRes.StatusCode != 200 || strings.Contains(noVerRes.Header.Get("Cache-Control"), "immutable") {
		t.Fatalf("non-versioned public logo headers = %d %s", noVerRes.StatusCode, noVerRes.Header.Get("Cache-Control"))
	}
	// Agent re-proposing over an existing proposed logo supersedes the earlier proposal cleanly,
	// and direct admin upload replaces an existing approved logo cleanly.
	decodeStatus(t, uploadTo(agent, "/api/v1/research/authorities/wellfleet-ma/logo", "image/png", "p1.png", pngBytes, map[string]string{
		"sourceUrl": "https://www.wellfleet-ma.gov/harbor",
	}), 201, &propPNG)
	decodeStatus(t, uploadTo(agent, "/api/v1/research/authorities/wellfleet-ma/logo", "image/svg+xml", "p2.svg", validSVG, map[string]string{
		"sourceUrl": "https://www.wellfleet-ma.gov/harbor",
	}), 201, &propPNG)
	var afterDirectReplace logoStateResp
	decodeStatus(t, uploadTo(ops, "/api/v1/admin/authorities/wellfleet-ma/logo", "image/svg+xml", "admin.svg", validSVG, nil), 200, &afterDirectReplace)
	if afterDirectReplace.Approved == nil || afterDirectReplace.Approved.ContentType != "image/svg+xml" {
		t.Fatalf("after direct replace: %+v", afterDirectReplace)
	}
	// Superuser rejecting the pending proposal leaves the newly uploaded SVG approved.
	decodeStatus(t, ops.post("/api/v1/admin/authorities/wellfleet-ma/logo/decision", obj("decision", "reject")), 200, &afterReject)
	if afterReject.Approved == nil || afterReject.Proposed != nil {
		t.Fatalf("after reject pending after direct upload: %+v", afterReject)
	}

	// Delete approved logo -> public endpoint returns 404.
	var afterDelete logoStateResp
	decodeStatus(t, ops.del("/api/v1/admin/authorities/wellfleet-ma/logo"), 200, &afterDelete)
	if afterDelete.Approved != nil || afterDelete.Proposed != nil {
		t.Fatalf("after delete: %+v", afterDelete)
	}
	if r := anon.get("/api/v1/authorities/wellfleet-ma/logo"); r.StatusCode != 404 {
		t.Fatalf("deleted logo public GET = %d, want 404", r.StatusCode)
	}
	if r := ops.del("/api/v1/admin/authorities/wellfleet-ma/logo"); r.StatusCode != 404 {
		t.Fatalf("second delete logo = %d, want 404", r.StatusCode)
	}
	if r := ops.post("/api/v1/admin/authorities/wellfleet-ma/logo/decision", obj("decision", "bogus")); r.StatusCode != 400 {
		t.Fatalf("invalid logo decision = %d, want 400", r.StatusCode)
	}
	if r := ops.post("/api/v1/admin/authorities/wellfleet-ma/logo/decision", obj("decision", "approve")); r.StatusCode != 409 {
		t.Fatalf("approve with no proposed logo = %d, want 409", r.StatusCode)
	}
	if r := ops.get("/api/v1/admin/authorities/wellfleet-ma/logos/00000000-0000-0000-0000-000000000000/file"); r.StatusCode != 404 {
		t.Fatalf("missing logo preview = %d, want 404", r.StatusCode)
	}

	// 6. Customer Authority direct upload -> syncs tenants.logo_url, writes audit + feed; PATCH tenant preserves logo_url; remove clears it.
	var ptownLogoState logoStateResp
	decodeStatus(t, uploadTo(ops, "/api/v1/admin/authorities/ptown/logo", "image/png", "ptown.png", pngBytes, nil), 200, &ptownLogoState)
	if ptownLogoState.Approved == nil {
		t.Fatalf("expected approved logo on ptown")
	}
	var dbLogoURL *string
	if err := e.superPool.QueryRow(ctx, `SELECT logo_url FROM tenants WHERE id = $1`, e.tenantID).Scan(&dbLogoURL); err != nil {
		t.Fatal(err)
	}
	if dbLogoURL == nil || *dbLogoURL != ptownLogoState.Approved.URL {
		t.Fatalf("tenants.logo_url = %v, want %s", dbLogoURL, ptownLogoState.Approved.URL)
	}
	// Branding PATCH without logoUrl (and even attempting an override logoUrl) keeps tenants.logo_url pinned.
	if r := ops.patch("/api/v1/admin/tenants/"+e.tenantID.String(), obj("name", "Provincetown Harbor", "primaryColor", "#0369a1", "logoUrl", "https://evil.example/logo.png")); r.StatusCode != 200 {
		t.Fatalf("patch tenant branding: %d", r.StatusCode)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT logo_url FROM tenants WHERE id = $1`, e.tenantID).Scan(&dbLogoURL); err != nil {
		t.Fatal(err)
	}
	if dbLogoURL == nil || *dbLogoURL != ptownLogoState.Approved.URL {
		t.Fatalf("tenants.logo_url overwritten unexpectedly after branding patch: %v", dbLogoURL)
	}

	// Verify audit & activity_feed rows exist for customer logo upload.
	var auditCount, feedCount int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM platform_audit_log WHERE tenant_id = $1 AND action = 'authority_logo.upload'`, e.tenantID).Scan(&auditCount); err != nil || auditCount != 1 {
		t.Fatalf("audit count = %d (%v), want 1", auditCount, err)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE tenant_id = $1 AND kind = 'authority.logo_updated'`, e.tenantID).Scan(&feedCount); err != nil || feedCount != 1 {
		t.Fatalf("feed count = %d (%v), want 1", feedCount, err)
	}

	// Remove via decision -> clears tenants.logo_url & writes authority.logo_removed.
	var ptownAfterRemove logoStateResp
	decodeStatus(t, ops.post("/api/v1/admin/authorities/ptown/logo/decision", obj("decision", "remove")), 200, &ptownAfterRemove)
	if ptownAfterRemove.Approved != nil {
		t.Fatalf("ptown after remove: %+v", ptownAfterRemove)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT logo_url FROM tenants WHERE id = $1`, e.tenantID).Scan(&dbLogoURL); err != nil {
		t.Fatal(err)
	}
	if dbLogoURL != nil {
		t.Fatalf("tenants.logo_url = %v, want nil after remove", *dbLogoURL)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE tenant_id = $1 AND kind = 'authority.logo_removed'`, e.tenantID).Scan(&feedCount); err != nil || feedCount != 1 {
		t.Fatalf("removed feed count = %d (%v), want 1", feedCount, err)
	}

	// 7. Hidden unlinked town keeps 404 on public logo endpoint; activating a town with an approved logo syncs tenants.logo_url.
	decodeStatus(t, uploadTo(ops, "/api/v1/admin/authorities/truro-ma/logo", "image/png", "truro.png", pngBytes, nil), 200, &logoState)
	if r := anon.get("/api/v1/authorities/truro-ma/logo"); r.StatusCode != 404 {
		t.Fatalf("hidden unlinked town public logo = %d, want 404", r.StatusCode)
	}
	decodeStatus(t, uploadTo(ops, "/api/v1/admin/authorities/chatham-ma/logo", "image/png", "chatham.png", pngBytes, nil), 200, &logoState)
	var activated struct {
		LogoURL *string `json:"logoUrl"`
	}
	decodeStatus(t, ops.post("/api/v1/admin/authorities/activate", obj("townGeoid", "2500112995")), 200, &activated)
	if activated.LogoURL == nil || !strings.HasPrefix(*activated.LogoURL, "/api/v1/authorities/chatham-ma/logo?v=") {
		t.Fatalf("activated Chatham logoUrl = %v", activated.LogoURL)
	}
}

func TestAuthorityLogoExposureAcrossTownsTenantAndResearch(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()

	hash, err := auth.Hash("superadminpw12")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `
		WITH i AS (
			INSERT INTO identities (password_hash, is_platform_admin, status)
			VALUES ($1, true, 'active')
			RETURNING id
		)
		INSERT INTO identity_emails (identity_id, email, is_primary, verified_at)
		SELECT id, 'ops@harbor.app', true, now() FROM i`, hash); err != nil {
		t.Fatal(err)
	}

	const poly = `ST_Multi(ST_GeomFromText('POLYGON((-70.1 41.9,-70.0 41.9,-70.0 42.0,-70.1 42.0,-70.1 41.9))', 4326))`
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO towns (geoid, name, state, census_kind, suggested_slug, coastal, hidden, website, geom, display_geom) VALUES
		('2500155500', 'Provincetown', 'MA', 'town', 'provincetown-ma', true, false, 'https://www.provincetown-ma.gov', `+poly+`, `+poly+`),
		('2500174385', 'Wellfleet', 'MA', 'town', 'wellfleet-ma', true, false, 'https://www.wellfleet-ma.gov', `+poly+`, `+poly+`),
		('2500170605', 'Truro', 'MA', 'town', 'truro-ma', true, true, 'https://www.truro-ma.gov', `+poly+`, `+poly+`)
	`); err != nil {
		t.Fatal(err)
	}
	// Link ptown and plant an unvalidated legacy tenants.logo_url with no approved authority_logos row.
	if _, err := e.superPool.Exec(ctx, `
		UPDATE tenants SET town_geoid = '2500155500', logo_url = 'https://evil.example/legacy.png' WHERE id = $1
	`, e.tenantID); err != nil {
		t.Fatal(err)
	}

	ops := e.anon(t, "")
	if r := ops.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("ops login: %d", r.StatusCode)
	}
	var researchKey struct{ Token string }
	decodeStatus(t, ops.post("/api/v1/admin/tracker/api-keys", obj("name", "Research bot", "scope", "research")), 201, &researchKey)
	agent := e.client(t, "")
	agent.header("Authorization", "Bearer "+researchKey.Token)

	pngBytes := makeValidTestPNG(48, 32)
	// Propose (unapproved) logo on Wellfleet.
	if r := uploadTo(agent, "/api/v1/research/authorities/wellfleet-ma/logo", "image/png", "wf.png", pngBytes, map[string]string{
		"sourceUrl": "https://www.wellfleet-ma.gov/harbor",
	}); r.StatusCode != 201 {
		t.Fatalf("propose wellfleet logo: %d", r.StatusCode)
	}

	type tenantResp struct {
		Theme struct {
			LogoURL *string `json:"logoUrl"`
		} `json:"theme"`
	}
	type researchResp struct {
		Authority struct {
			LogoURL *string `json:"logoUrl"`
		} `json:"authority"`
	}

	// Before approval: unvalidated tenants.logo_url and proposed logos must NOT appear anywhere.
	var tb townsBody
	decodeStatus(t, e.anon(t, "").get("/api/v1/towns"), 200, &tb)
	if _, has := tb.props(t, "2500155500")["logoUrl"]; has {
		t.Fatalf("GET /towns exposed unapproved logoUrl on ptown: %v", tb.props(t, "2500155500"))
	}
	if _, has := tb.props(t, "2500174385")["logoUrl"]; has {
		t.Fatalf("GET /towns exposed proposed logoUrl on wellfleet: %v", tb.props(t, "2500174385"))
	}

	var atb townsBody
	decodeStatus(t, ops.get("/api/v1/admin/towns/geojson"), 200, &atb)
	for _, g := range []string{"2500155500", "2500174385", "2500170605"} {
		if _, has := atb.props(t, g)["logoUrl"]; has {
			t.Fatalf("GET /admin/towns/geojson exposed unapproved logoUrl on %s: %v", g, atb.props(t, g))
		}
	}

	var tr tenantResp
	decodeStatus(t, e.anon(t, "ptown").get("/api/v1/tenant"), 200, &tr)
	if tr.Theme.LogoURL != nil {
		t.Fatalf("GET /tenant exposed unvalidated tenants.logo_url: %v", *tr.Theme.LogoURL)
	}

	var rr researchResp
	decodeStatus(t, ops.get("/api/v1/admin/authorities/ptown/research"), 200, &rr)
	if rr.Authority.LogoURL != nil {
		t.Fatalf("AuthorityResearchHeader exposed unvalidated tenants.logo_url on ptown: %v", *rr.Authority.LogoURL)
	}
	decodeStatus(t, ops.get("/api/v1/admin/authorities/wellfleet-ma/research"), 200, &rr)
	if rr.Authority.LogoURL != nil {
		t.Fatalf("AuthorityResearchHeader exposed proposed logo on wellfleet: %v", *rr.Authority.LogoURL)
	}

	// Approve logos on ptown, wellfleet-ma, and hidden unlinked truro-ma.
	var ptLogo, wfLogo, trLogo struct {
		Approved *struct {
			URL        string `json:"url"`
			PreviewURL string `json:"previewUrl"`
		} `json:"approved"`
	}
	decodeStatus(t, uploadTo(ops, "/api/v1/admin/authorities/ptown/logo", "image/png", "pt.png", pngBytes, nil), 200, &ptLogo)
	decodeStatus(t, ops.post("/api/v1/admin/authorities/wellfleet-ma/logo/decision", obj("decision", "approve")), 200, &wfLogo)
	decodeStatus(t, uploadTo(ops, "/api/v1/admin/authorities/truro-ma/logo", "image/png", "tr.png", pngBytes, nil), 200, &trLogo)

	// After approval: GET /towns exposes /api/v1/towns/{geoid}/logo?v=... for public/linked towns.
	decodeStatus(t, e.anon(t, "").get("/api/v1/towns"), 200, &tb)
	ptTownURL, ok := tb.props(t, "2500155500")["logoUrl"].(string)
	if !ok || !strings.HasPrefix(ptTownURL, "/api/v1/towns/2500155500/logo?v=") {
		t.Fatalf("GET /towns ptown logoUrl = %v", tb.props(t, "2500155500")["logoUrl"])
	}
	wfTownURL, ok := tb.props(t, "2500174385")["logoUrl"].(string)
	if !ok || !strings.HasPrefix(wfTownURL, "/api/v1/towns/2500174385/logo?v=") {
		t.Fatalf("GET /towns wellfleet logoUrl = %v", tb.props(t, "2500174385")["logoUrl"])
	}
	if r := e.anon(t, "").get(ptTownURL); r.StatusCode != 200 {
		t.Fatalf("GET %s = %d, want 200", ptTownURL, r.StatusCode)
	}
	if r := e.anon(t, "").get(wfTownURL); r.StatusCode != 200 {
		t.Fatalf("GET %s = %d, want 200", wfTownURL, r.StatusCode)
	}

	// GET /admin/towns/geojson exposes public URL for visible/linked towns and preview URL for hidden unlinked towns.
	decodeStatus(t, ops.get("/api/v1/admin/towns/geojson"), 200, &atb)
	if got := atb.props(t, "2500155500")["logoUrl"]; got != ptTownURL {
		t.Fatalf("GET /admin/towns/geojson ptown logoUrl = %v, want %s", got, ptTownURL)
	}
	trAdminURL, ok := atb.props(t, "2500170605")["logoUrl"].(string)
	if !ok || trLogo.Approved == nil || trAdminURL != trLogo.Approved.PreviewURL {
		t.Fatalf("GET /admin/towns/geojson hidden truro logoUrl = %v, want %v", atb.props(t, "2500170605")["logoUrl"], trLogo.Approved)
	}
	if r := ops.get(trAdminURL); r.StatusCode != 200 {
		t.Fatalf("GET %s = %d, want 200", trAdminURL, r.StatusCode)
	}

	// GET /tenant exposes /api/v1/authorities/{slug}/logo?v=...
	decodeStatus(t, e.anon(t, "ptown").get("/api/v1/tenant"), 200, &tr)
	if tr.Theme.LogoURL == nil || *tr.Theme.LogoURL != ptLogo.Approved.URL {
		t.Fatalf("GET /tenant theme.logoUrl = %v, want %s", tr.Theme.LogoURL, ptLogo.Approved.URL)
	}
	if r := e.anon(t, "").get(*tr.Theme.LogoURL); r.StatusCode != 200 {
		t.Fatalf("GET %s = %d, want 200", *tr.Theme.LogoURL, r.StatusCode)
	}

	// AuthorityResearchHeader exposes approved URL (and preview URL for hidden unlinked town).
	decodeStatus(t, ops.get("/api/v1/admin/authorities/ptown/research"), 200, &rr)
	if rr.Authority.LogoURL == nil || *rr.Authority.LogoURL != ptLogo.Approved.URL {
		t.Fatalf("ptown research header logoUrl = %v, want %s", rr.Authority.LogoURL, ptLogo.Approved.URL)
	}
	decodeStatus(t, ops.get("/api/v1/admin/authorities/wellfleet-ma/research"), 200, &rr)
	if rr.Authority.LogoURL == nil || *rr.Authority.LogoURL != wfLogo.Approved.URL {
		t.Fatalf("wellfleet research header logoUrl = %v, want %s", rr.Authority.LogoURL, wfLogo.Approved.URL)
	}
	decodeStatus(t, ops.get("/api/v1/admin/authorities/truro-ma/research"), 200, &rr)
	if rr.Authority.LogoURL == nil || *rr.Authority.LogoURL != trLogo.Approved.PreviewURL {
		t.Fatalf("truro research header logoUrl = %v, want %s", rr.Authority.LogoURL, trLogo.Approved.PreviewURL)
	}

	// Removing approved logo + planting unvalidated tenants.logo_url still leaves every endpoint nil/omitted.
	if r := ops.del("/api/v1/admin/authorities/ptown/logo"); r.StatusCode != 200 {
		t.Fatalf("delete ptown logo: %d", r.StatusCode)
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE tenants SET logo_url = 'https://evil.example/after-remove.png' WHERE id = $1`, e.tenantID); err != nil {
		t.Fatal(err)
	}
	var trAfter tenantResp
	decodeStatus(t, e.anon(t, "ptown").get("/api/v1/tenant"), 200, &trAfter)
	if trAfter.Theme.LogoURL != nil {
		t.Fatalf("GET /tenant after remove exposed %v", *trAfter.Theme.LogoURL)
	}
	var rrAfter researchResp
	decodeStatus(t, ops.get("/api/v1/admin/authorities/ptown/research"), 200, &rrAfter)
	if rrAfter.Authority.LogoURL != nil {
		t.Fatalf("research header after remove exposed %v", *rrAfter.Authority.LogoURL)
	}
	var tbAfter townsBody
	decodeStatus(t, e.anon(t, "").get("/api/v1/towns"), 200, &tbAfter)
	if _, has := tbAfter.props(t, "2500155500")["logoUrl"]; has {
		t.Fatalf("GET /towns after remove exposed %v", tbAfter.props(t, "2500155500"))
	}
}
