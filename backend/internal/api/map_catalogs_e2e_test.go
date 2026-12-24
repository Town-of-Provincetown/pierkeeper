package api_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

// catalogFiles stands in for the public site of a data catalog.
type catalogFiles struct {
	mu sync.Mutex
	m  map[string]string
}

func (f *catalogFiles) Get(_ context.Context, u string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s, ok := f.m[u]; ok {
		return []byte(s), nil
	}
	return nil, errors.New("HTTP 404")
}

func (f *catalogFiles) set(u, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.m[u] = body
}

// TestMapCatalogsE2E: a super user approves a catalog, an admin chooses a layer, the map gets the
// latest file by itself, and a removed catalog leaves every map.
func TestMapCatalogsE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	const listURL, manifestURL = "https://data.example/layers.json", "https://tiles.example/manifest.json"
	manifest := `{"assets":[{"id":"marine","kind":"vector","format":"pmtiles","url":"https://tiles.example/1/marine.pmtiles","minzoom":10,"maxzoom":16,"bounds":[10,10,11,11],"rights":{"attribution":"MassDEP"}}]}`
	site := &catalogFiles{m: map[string]string{
		manifestURL: manifest,
		listURL: `{"schema_version":1,"title":"Data Catalog","manifest_url":"` + manifestURL + `","layers":[
			{"id":"eelgrass","title":"Eelgrass beds","asset":"marine","source_layer":"eelgrass","draw":{"geometry":["polygon"],"color":"#7ab79c"},"facts":[{"field":"acres","label":"Acres"}]},
			{"id":"shore","title":"Shorelines","asset":"marine","source_layer":"shore","draw":{"geometry":["line"],"color":"#475569","color_by":{"field":"year","values":[{"value":1933,"label":"1933","color":"#b45309"}]}}}]}`,
	}}
	svc := e.srv.MapCatalogs()
	svc.SetFetcher(site)

	admin := e.client(t, "ptown")
	admin.ensureCSRF()
	expectStatus(t, admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)), 200, "admin login")
	expectStatus(t, admin.get("/api/v1/admin/map-catalogs"), 403, "a harbor admin does not approve catalogs")

	hash, err := auth.Hash("superadminpw12")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `WITH i AS (INSERT INTO identities (password_hash,display_name,is_platform_admin,status)
		VALUES ($1,'Olive Ops',true,'active') RETURNING id)
		INSERT INTO identity_emails (identity_id,email,is_primary,verified_at) SELECT id,'ops@harbor.app',true,now() FROM i`, hash); err != nil {
		t.Fatal(err)
	}
	ops := e.anon(t, "")
	expectStatus(t, ops.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")), 200, "super user login")
	var bad struct{ Message, Field string }
	decodeStatus(t, ops.post("/api/v1/admin/map-catalogs", obj("url", "https://data.example/none.json")), 400, &bad)
	if bad.Field != "url" || !strings.Contains(bad.Message, "could not read") {
		t.Fatalf("a wrong address: %+v", bad)
	}
	type catalog struct {
		Id, Url, Title, CheckError string
		Layers                     []string
	}
	var c catalog
	decodeStatus(t, ops.post("/api/v1/admin/map-catalogs", obj("url", " "+listURL+" ")), 200, &c)
	if c.Title != "Data Catalog" || c.Url != listURL || len(c.Layers) != 2 {
		t.Fatalf("approved: %+v", c)
	}
	expectStatus(t, ops.post("/api/v1/admin/map-catalogs", obj("url", listURL)), 409, "the same catalog again")

	type layer struct {
		Id, CatalogId, CatalogTitle, Title, Url, Attribution string
		Draw                                                 struct {
			ColorBy *struct{ Values []struct{ Value string } }
		}
	}
	mapLayers := func() []layer {
		t.Helper()
		var m struct{ CatalogLayers []layer }
		decodeStatus(t, e.anon(t, "ptown").get("/api/v1/map"), 200, &m)
		return m.CatalogLayers
	}
	if got := mapLayers(); len(got) != 0 {
		t.Fatalf("an approved catalog shows nothing until an admin chooses: %+v", got)
	}

	var choices []struct {
		Layer                  layer
		Selected, CoversHarbor bool
	}
	decodeStatus(t, admin.get("/api/v1/admin/catalog-layers"), 200, &choices)
	if len(choices) != 2 || choices[0].Selected {
		t.Fatalf("choices: %+v", choices)
	}
	path := "/api/v1/admin/catalog-layers/" + c.Id + "/"
	expectStatus(t, admin.put(path+"shore", obj("selected", true)), 204, "choose")
	expectStatus(t, admin.put(path+"shore", obj("selected", true)), 204, "choose again")
	expectStatus(t, admin.put(path+"none", obj("selected", true)), 404, "an unknown layer")
	expectStatus(t, admin.put("/api/v1/admin/catalog-layers/"+uuid.NewString()+"/shore", obj("selected", true)), 404, "an unknown catalog")
	got := mapLayers()
	if len(got) != 1 || got[0].Id != "shore" || got[0].CatalogTitle != "Data Catalog" || got[0].Attribution != "MassDEP" || got[0].Draw.ColorBy.Values[0].Value != "1933" {
		t.Fatalf("map: %+v", got)
	}

	// One Logbook row and one audit row for the choice, none for the repeat.
	var rows, audits int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE kind='setup.map_layer' AND summary='Boss Admin added the map layer Shorelines'`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM admin_audit_log WHERE action='map_layer.added'`).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if rows != 1 || audits != 1 {
		t.Fatalf("feed rows %d, audit rows %d, want 1 and 1", rows, audits)
	}

	// The catalog publishes a new file. The map follows it with no review.
	refresh := func() {
		t.Helper()
		if err := svc.RefreshStale(ctx, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	site.set(manifestURL, strings.ReplaceAll(manifest, "/1/", "/2/"))
	if err := svc.RefreshStale(ctx, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := mapLayers(); got[0].Url != "https://tiles.example/1/marine.pmtiles" {
		t.Fatalf("a fresh catalog was read again: %+v", got)
	}
	refresh()
	if got := mapLayers(); got[0].Url != "https://tiles.example/2/marine.pmtiles" {
		t.Fatalf("the map kept the old file: %+v", got)
	}

	// The catalog does not answer: the map keeps the last good copy, and the console says why.
	site.set(listURL, "<html>")
	refresh()
	if got := mapLayers(); len(got) != 1 {
		t.Fatalf("the map lost the layer: %+v", got)
	}
	var all []catalog
	decodeStatus(t, ops.get("/api/v1/admin/map-catalogs"), 200, &all)
	if len(all) != 1 || !strings.Contains(all[0].CheckError, "not a map layer list") {
		t.Fatalf("catalogs after a failed read: %+v", all)
	}

	expectStatus(t, admin.put(path+"shore", obj("selected", false)), 204, "take off")
	if got := mapLayers(); len(got) != 0 {
		t.Fatalf("after taking it off: %+v", got)
	}
	expectStatus(t, admin.put(path+"eelgrass", obj("selected", true)), 204, "choose eelgrass")
	expectStatus(t, admin.del("/api/v1/admin/map-catalogs/"+c.Id), 403, "a harbor admin does not remove a catalog")
	expectStatus(t, ops.del("/api/v1/admin/map-catalogs/"+c.Id), 204, "remove")
	expectStatus(t, ops.del("/api/v1/admin/map-catalogs/"+c.Id), 404, "remove again")
	if got := mapLayers(); len(got) != 0 {
		t.Fatalf("after removing the catalog: %+v", got)
	}
}
