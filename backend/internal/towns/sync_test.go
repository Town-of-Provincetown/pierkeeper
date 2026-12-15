package towns_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"os"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/towns"
)

const (
	fixture        = "three-towns.geojson.gz"         // Provincetown, Truro and Wellfleet (10 m, testdata)
	displayFixture = "three-towns-display.geojson.gz" // Provincetown, Truro and Wellfleet (25 m, testdata)
)

// The harbor of Provincetown: open water, inside the town's Census polygon.
const ptownHarbor = `ST_SetSRID(ST_MakePoint(-70.175, 42.035), 4326)`

// migrated returns a pool on a new, migrated database with no towns, and its URL.
func migrated(t *testing.T) (*pgxpool.Pool, string) {
	t.Helper()
	dsn := testutil.MigratedPostgis(t)
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool, dsn
}

func TestSyncImportsANewFile(t *testing.T) {
	ctx := context.Background()
	pool, _ := migrated(t)
	res, err := towns.SyncPair(ctx, pool, os.DirFS("testdata"), fixture, displayFixture)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed || res.Towns != 3 || len(res.SHA256) != 64 {
		t.Fatalf("result %+v", res)
	}
	var names, slugs, kinds string
	var differs, allCoastal bool
	if err := pool.QueryRow(ctx, `SELECT
		string_agg(name, ',' ORDER BY name),
		string_agg(suggested_slug, ',' ORDER BY name),
		string_agg(census_kind, ',' ORDER BY name),
		bool_and(NOT ST_Equals(display_geom, geom)),
		bool_and(coastal) FROM towns`).
		Scan(&names, &slugs, &kinds, &differs, &allCoastal); err != nil {
		t.Fatal(err)
	}
	if names != "Provincetown,Truro,Wellfleet" || slugs != "provincetown-ma,truro-ma,wellfleet-ma" || kinds != "town,town,town" || !differs || !allCoastal {
		t.Fatalf("towns %q slugs %q kinds %q; display_geom differs from 10 m geom: %v; coastal: %v", names, slugs, kinds, differs, allCoastal)
	}
	displayFile, err := towns.Read(os.DirFS("testdata"), displayFixture)
	if err != nil {
		t.Fatal(err)
	}
	for _, tw := range displayFile.Towns {
		var exact bool
		if err := pool.QueryRow(ctx, `SELECT ST_Equals(display_geom, ST_Multi(ST_CollectionExtract(ST_MakeValid(ST_SetSRID(ST_GeomFromGeoJSON($2), 4326)), 3)))
			FROM towns WHERE geoid = $1`, tw.Geoid, string(tw.Geometry)).Scan(&exact); err != nil || !exact {
			t.Fatalf("%s display_geom does not match %s (%v)", tw.Name, displayFixture, err)
		}
	}
	var overlaps int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM towns a JOIN towns b
		ON a.geoid < b.geoid AND a.display_geom && b.display_geom
		AND ST_Relate(a.display_geom, b.display_geom, '2********')`).Scan(&overlaps); err != nil || overlaps != 0 {
		t.Fatalf("overlapping display_geom pairs = %d (%v), want 0", overlaps, err)
	}
	var borderDim int
	if err := pool.QueryRow(ctx, `SELECT ST_Dimension(ST_Intersection(a.display_geom, b.display_geom))
		FROM towns a, towns b WHERE a.geoid = '2500155500' AND b.geoid = '2500170605'`).Scan(&borderDim); err != nil || borderDim != 1 {
		t.Fatalf("Provincetown-Truro display_geom border dimension = %d (%v), want 1", borderDim, err)
	}
	var stored string
	if err := pool.QueryRow(ctx, `SELECT sha256 FROM towns_import`).Scan(&stored); err != nil || stored != res.SHA256 {
		t.Fatalf("stored hash %q (%v), want %q", stored, err, res.SHA256)
	}
	// The Census polygon is not clipped at the shore: Provincetown covers its harbor.
	var water bool
	if err := pool.QueryRow(ctx, `SELECT ST_Contains(geom, `+ptownHarbor+`) FROM towns WHERE geoid = '2500155500'`).
		Scan(&water); err != nil || !water {
		t.Fatalf("Provincetown must cover its harbor water (%v)", err)
	}
}

func TestSyncSkipsTheSameFile(t *testing.T) {
	ctx := context.Background()
	pool, _ := migrated(t)
	if _, err := towns.SyncPair(ctx, pool, os.DirFS("testdata"), fixture, displayFixture); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE towns SET updated_at = '2026-01-01'`); err != nil {
		t.Fatal(err)
	}
	res, err := towns.SyncPair(ctx, pool, os.DirFS("testdata"), fixture, displayFixture)
	if err != nil || res.Changed {
		t.Fatalf("second SyncPair: %+v %v; want no change", res, err)
	}
	var touched int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM towns WHERE updated_at <> '2026-01-01'`).Scan(&touched); err != nil || touched != 0 {
		t.Fatalf("%d towns changed (%v); an unchanged pair must change nothing", touched, err)
	}

	// Changing only the display file triggers a re-import and updates display_geom.
	geomRaw, err := os.ReadFile("testdata/" + fixture)
	if err != nil {
		t.Fatal(err)
	}
	altered := fstest.MapFS{
		fixture:        {Data: geomRaw},
		displayFixture: {Data: rewriteGeom(t, "testdata/"+displayFixture, "2500155500", square)},
	}
	res, err = towns.SyncPair(ctx, pool, altered, fixture, displayFixture)
	if err != nil || !res.Changed {
		t.Fatalf("SyncPair with changed display file: %+v %v; want Changed=true", res, err)
	}
	var matched bool
	if err := pool.QueryRow(ctx, `SELECT ST_Equals(display_geom, ST_Multi(ST_SetSRID(ST_GeomFromGeoJSON($1), 4326)))
		FROM towns WHERE geoid = '2500155500'`, square).Scan(&matched); err != nil || !matched {
		t.Fatalf("display_geom did not update from new display file (%v)", err)
	}
}

func TestSyncSingleFile(t *testing.T) {
	ctx := context.Background()
	pool, _ := migrated(t)
	res, err := towns.Sync(ctx, pool, os.DirFS("testdata"), fixture)
	if err != nil || !res.Changed || res.Towns != 3 {
		t.Fatalf("Sync: %+v %v", res, err)
	}
	var same bool
	if err := pool.QueryRow(ctx, `SELECT bool_and(ST_Equals(geom, display_geom)) FROM towns`).Scan(&same); err != nil || !same {
		t.Fatalf("single-file Sync must copy geom to display_geom (%v)", err)
	}
}

func rewriteGeom(t *testing.T, path, geoid, rawGeom string) []byte {
	t.Helper()
	fc := readFC(t, path)
	var geom any
	if err := json.Unmarshal([]byte(rawGeom), &geom); err != nil {
		t.Fatal(err)
	}
	for _, f := range fc["features"].([]any) {
		fm := f.(map[string]any)
		if fm["properties"].(map[string]any)["geoid"] == geoid {
			fm["geometry"] = geom
		}
	}
	out, err := json.Marshal(fc)
	if err != nil {
		t.Fatal(err)
	}
	return gz(t, string(out))
}

func readFC(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	var fc map[string]any
	if err := json.Unmarshal(plain, &fc); err != nil {
		t.Fatal(err)
	}
	return fc
}

func renameFC(t *testing.T, path, from, to string) []byte {
	t.Helper()
	fc := readFC(t, path)
	for _, f := range fc["features"].([]any) {
		p := f.(map[string]any)["properties"].(map[string]any)
		if p["name"] == from {
			p["name"] = to
		}
	}
	out, err := json.Marshal(fc)
	if err != nil {
		t.Fatal(err)
	}
	return gz(t, string(out))
}

// renamed returns both fixtures with one town's name changed: new files, with a new combined hash.
func renamed(t *testing.T, from, to string) fstest.MapFS {
	t.Helper()
	return fstest.MapFS{
		"changed.geojson.gz":         {Data: renameFC(t, "testdata/"+fixture, from, to)},
		"changed-display.geojson.gz": {Data: renameFC(t, "testdata/"+displayFixture, from, to)},
	}
}

// A new file updates the towns and keeps every website and every municipality's link.
func TestSyncKeepsWebsitesAndLinks(t *testing.T) {
	ctx := context.Background()
	pool, _ := migrated(t)
	first, err := towns.SyncPair(ctx, pool, os.DirFS("testdata"), fixture, displayFixture)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE towns SET website = 'https://www.provincetown-ma.gov', hidden = true, coastal = false WHERE geoid = '2500155500'`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO tenants (slug, name, town_geoid) VALUES ('provincetown', 'Provincetown Harbor', '2500155500')`); err != nil {
		t.Fatal(err)
	}

	res, err := towns.SyncPair(ctx, pool, renamed(t, "Truro", "Truro Town"), "changed.geojson.gz", "changed-display.geojson.gz")
	if err != nil || !res.Changed || res.SHA256 == first.SHA256 {
		t.Fatalf("SyncPair of a new file: %+v %v", res, err)
	}
	var truro, truroSlug, truroKind, website, link string
	var ptownHidden, ptownCoastal bool
	if err := pool.QueryRow(ctx, `SELECT
		(SELECT name FROM towns WHERE geoid = '2500170605'),
		(SELECT suggested_slug FROM towns WHERE geoid = '2500170605'),
		(SELECT census_kind FROM towns WHERE geoid = '2500170605'),
		(SELECT website FROM towns WHERE geoid = '2500155500'),
		(SELECT hidden FROM towns WHERE geoid = '2500155500'),
		(SELECT coastal FROM towns WHERE geoid = '2500155500'),
		(SELECT town_geoid FROM tenants WHERE slug = 'provincetown')`).Scan(&truro, &truroSlug, &truroKind, &website, &ptownHidden, &ptownCoastal, &link); err != nil {
		t.Fatal(err)
	}
	if truro != "Truro Town" || truroSlug != "truro-town-ma" || truroKind != "town" || website != "https://www.provincetown-ma.gov" || !ptownHidden || !ptownCoastal || link != "2500155500" {
		t.Fatalf("truro %q slug %q kind %q, website %q, hidden %v, coastal %v, link %q", truro, truroSlug, truroKind, website, ptownHidden, ptownCoastal, link)
	}
}

// SyncURL imports both embedded files once: every New England town with zero overlaps.
func TestSyncURLImportsTheEmbeddedFile(t *testing.T) {
	ctx := context.Background()
	pool, dsn := migrated(t)
	res, err := towns.SyncURL(ctx, dsn)
	if err != nil || !res.Changed || res.Towns < 1500 {
		t.Fatalf("SyncURL: %+v %v", res, err)
	}
	var n, distinctSlugs, maCoastal, otherCoastal int
	var ptown, gloucester, worcesterInland bool
	var rutlandSlug, penobscotSlug string
	if err := pool.QueryRow(ctx, `SELECT count(*), count(DISTINCT suggested_slug),
		count(*) FILTER (WHERE state = 'MA' AND coastal),
		count(*) FILTER (WHERE state <> 'MA' AND coastal),
		bool_or(geoid = '2500155500' AND coastal AND ST_Contains(geom, `+ptownHarbor+`)),
		bool_or(geoid = '2500926150' AND coastal AND ST_Contains(geom, ST_SetSRID(ST_MakePoint(-70.67, 42.59), 4326))),
		bool_or(geoid = '2502782000' AND NOT coastal),
		COALESCE(max(suggested_slug) FILTER (WHERE geoid = '5002161225'), ''),
		COALESCE(max(suggested_slug) FILTER (WHERE geoid = '2300357936'), '')
		FROM towns`).Scan(&n, &distinctSlugs, &maCoastal, &otherCoastal, &ptown, &gloucester, &worcesterInland, &rutlandSlug, &penobscotSlug); err != nil {
		t.Fatal(err)
	}
	if n != res.Towns || distinctSlugs != n || maCoastal == 0 || otherCoastal == 0 || !ptown || !gloucester || !worcesterInland ||
		rutlandSlug != "rutland-city-vt" || penobscotSlug != "penobscot-indian-island-reservation-me-2300357936" {
		t.Fatalf("%d towns (%d slugs, want %d); maCoastal=%d otherCoastal=%d ptown=%v gloucester=%v worcesterInland=%v rutland=%q penobscot=%q",
			n, distinctSlugs, res.Towns, maCoastal, otherCoastal, ptown, gloucester, worcesterInland, rutlandSlug, penobscotSlug)
	}

	var displayOverlaps, geomOverlaps int
	if err := pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM towns a JOIN towns b ON a.geoid < b.geoid AND a.display_geom && b.display_geom AND ST_Relate(a.display_geom, b.display_geom, '2********')),
		(SELECT count(*) FROM towns a JOIN towns b ON a.geoid < b.geoid AND a.geom && b.geom AND ST_Relate(a.geom, b.geom, '2********'))`).
		Scan(&displayOverlaps, &geomOverlaps); err != nil {
		t.Fatal(err)
	}
	if displayOverlaps != 0 || geomOverlaps != 0 {
		t.Fatalf("overlapping town pairs: display_geom=%d, geom=%d (want 0, 0)", displayOverlaps, geomOverlaps)
	}

	body, err := gen.New(pool).TownsFeatureCollection(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var fc struct {
		Type     string            `json:"type"`
		Features []json.RawMessage `json:"features"`
	}
	if err := json.Unmarshal([]byte(body), &fc); err != nil || fc.Type != "FeatureCollection" || len(fc.Features) != res.Towns {
		t.Fatalf("TownsFeatureCollection: type=%q features=%d (%v)", fc.Type, len(fc.Features), err)
	}
	var gzBuf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&gzBuf, gzip.BestCompression)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := zw.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	t.Logf("TownsFeatureCollection: raw=%d bytes, gzip=%d bytes", len(body), gzBuf.Len())
	if gzBuf.Len() >= 2_000_000 {
		t.Fatalf("TownsFeatureCollection gzipped is %d bytes; want under 2 MB", gzBuf.Len())
	}

	again, err := towns.SyncURL(ctx, dsn)
	if err != nil || again.Changed {
		t.Fatalf("second SyncURL: %+v %v; want no change", again, err)
	}
}
