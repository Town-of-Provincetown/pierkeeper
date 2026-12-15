package towns_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/towns"
)

// gz compresses s.
func gz(t *testing.T, s string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	if _, err := w.Write([]byte(s)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

const square = `{"type":"Polygon","coordinates":[[[-70.2,42.0],[-70.1,42.0],[-70.1,42.1],[-70.2,42.1],[-70.2,42.0]]]}`

func feature(geoid, name, state string) string {
	return `{"type":"Feature","properties":{"geoid":"` + geoid + `","name":"` + name + `","state":"` + state + `"},"geometry":` + square + `}`
}

func featureWithKind(geoid, name, state, lsad, namelsad string) string {
	return `{"type":"Feature","properties":{"geoid":"` + geoid + `","name":"` + name + `","state":"` + state + `","lsad":"` + lsad + `","namelsad":"` + namelsad + `"},"geometry":` + square + `}`
}

func collection(features ...string) string {
	return `{"type":"FeatureCollection","features":[` + strings.Join(features, ",") + `]}`
}

// The embedded files hold every New England town: six states, about 1,600 towns, and both
// demo towns, under 5 MB (10 m) and 2 MB (25 m display).
func TestEmbeddedFile(t *testing.T) {
	info, err := fs.Stat(towns.Data, towns.FileName)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() >= 5_000_000 {
		t.Fatalf("%s is %d bytes; it must stay under 5 MB", towns.FileName, info.Size())
	}
	displayInfo, err := fs.Stat(towns.Data, towns.DisplayFileName)
	if err != nil {
		t.Fatal(err)
	}
	if displayInfo.Size() >= 2_000_000 {
		t.Fatalf("%s is %d bytes; it must stay under 2 MB", towns.DisplayFileName, displayInfo.Size())
	}
	f, err := towns.ReadPair(towns.Data, towns.FileName, towns.DisplayFileName)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(f.Towns); n < 1500 || n > 1700 {
		t.Fatalf("%d towns, want about 1,600", n)
	}
	states := map[string]int{}
	byGeoid := map[string]towns.Town{}
	slugs := map[string]string{}
	for _, tw := range f.Towns {
		if len(tw.DisplayGeometry) == 0 {
			t.Fatalf("%s (%s) has empty DisplayGeometry", tw.Name, tw.Geoid)
		}
		states[tw.State]++
		byGeoid[tw.Geoid] = tw
		if !tenancy.TownShaped(tw.SuggestedSlug) {
			t.Fatalf("%s (%s, %s): suggested slug %q is not town-shaped", tw.Geoid, tw.Name, tw.State, tw.SuggestedSlug)
		}
		if prev, dup := slugs[tw.SuggestedSlug]; dup {
			t.Fatalf("duplicate suggested slug %q for %s and %s", tw.SuggestedSlug, prev, tw.Geoid)
		}
		slugs[tw.SuggestedSlug] = tw.Geoid
	}
	if len(states) != 6 {
		t.Fatalf("states %v, want the six New England states", states)
	}
	for geoid, want := range map[string]struct {
		name, state, slug string
		coastal           bool
	}{
		"2500155500": {"Provincetown", "MA", "provincetown-ma", true},
		"2500174385": {"Wellfleet", "MA", "wellfleet-ma", true},
		"2500926150": {"Gloucester", "MA", "gloucester-ma", true},
		"2502782000": {"Worcester", "MA", "worcester-ma", false},
		"3300334500": {"Hart's Location", "NH", "harts-location-nh", false},
		"5002303175": {"Barre", "VT", "barre-city-vt", false},
		"5002303250": {"Barre", "VT", "barre-town-vt", false},
		"3300704100": {"Beans", "NH", "beans-grant-nh", false},
		"3300704260": {"Beans", "NH", "beans-purchase-nh", false},
		"2301739422": {"Lincoln", "ME", "lincoln-plantation-me", false},
		"2301939475": {"Lincoln", "ME", "lincoln-town-me", false},
		"5001948850": {"Newport", "VT", "newport-city-vt", false},
		"5001948925": {"Newport", "VT", "newport-town-vt", false},
		"2300357936": {"Penobscot Indian Island", "ME", "penobscot-indian-island-reservation-me-2300357936", false},
		"2301957936": {"Penobscot Indian Island", "ME", "penobscot-indian-island-reservation-me-2301957936", false},
		"2300761840": {"Rangeley", "ME", "rangeley-town-me", false},
		"2300761875": {"Rangeley", "ME", "rangeley-plantation-me", false},
		"5002161225": {"Rutland", "VT", "rutland-city-vt", false},
		"5002161300": {"Rutland", "VT", "rutland-town-vt", false},
		"5001161675": {"St. Albans", "VT", "st-albans-city-vt", false},
		"5001161750": {"St. Albans", "VT", "st-albans-town-vt", false},
		"2301178190": {"Unity", "ME", "unity-ut-me", false},
		"2302778255": {"Unity", "ME", "unity-town-me", false},
		"3300780740": {"Wentworth", "NH", "wentworth-location-nh", false},
		"3300980500": {"Wentworth", "NH", "wentworth-town-nh", false},
	} {
		tw, ok := byGeoid[geoid]
		if !ok || tw.Name != want.name || tw.State != want.state || tw.SuggestedSlug != want.slug || tw.Coastal != want.coastal {
			t.Fatalf("%s = %+v, want %+v", geoid, tw, want)
		}
	}
	if len(f.SHA256) != 64 {
		t.Fatalf("sha256 %q", f.SHA256)
	}
}

// TestSuggestedSlugCollisionTiersAndTruncation checks Tier 1/2/3 fallbacks and the 80-char limit.
func TestSuggestedSlugCollisionTiersAndTruncation(t *testing.T) {
	longName := strings.Repeat("Longtown ", 9) + "North"
	fsys := fstest.MapFS{
		"towns.geojson.gz": {
			Data: gz(t, collection(
				featureWithKind("2500100001", "Truro", "MA", "43", "Truro town"),
				featureWithKind("5002100001", "Rutland", "VT", "25", "Rutland city"),
				featureWithKind("5002100002", "Rutland", "VT", "43", "Rutland town"),
				featureWithKind("2300300001", "Penobscot Indian Island", "ME", "86", "Penobscot Indian Island Reservation"),
				featureWithKind("2301900002", "Penobscot Indian Island", "ME", "86", "Penobscot Indian Island Reservation"),
				feature("3300100001", "NoKind", "NH"),
				feature("3300100002", "NoKind", "NH"),
				// Tier 2 would collide with a Tier 1 town named "Foo City", so Tier 3 must take over.
				featureWithKind("2500100002", "Foo City", "MA", "43", "Foo City town"),
				featureWithKind("2500100003", "Foo", "MA", "25", "Foo city"),
				featureWithKind("2500100004", "Foo", "MA", "43", "Foo town"),
				featureWithKind("2300100001", longName, "ME", "43", longName+" town"),
				featureWithKind("2300100002", longName, "ME", "43", longName+" town"),
			)),
		},
	}
	f, err := towns.Read(fsys, "towns.geojson.gz")
	if err != nil {
		t.Fatal(err)
	}
	got := make(map[string]string, len(f.Towns))
	for _, tw := range f.Towns {
		if !tenancy.TownShaped(tw.SuggestedSlug) {
			t.Fatalf("%s: %q is not town-shaped", tw.Geoid, tw.SuggestedSlug)
		}
		got[tw.Geoid] = tw.SuggestedSlug
	}
	want := map[string]string{
		"2500100001": "truro-ma",
		"5002100001": "rutland-city-vt",
		"5002100002": "rutland-town-vt",
		"2300300001": "penobscot-indian-island-reservation-me-2300300001",
		"2301900002": "penobscot-indian-island-reservation-me-2301900002",
		"3300100001": "nokind-nh-3300100001",
		"3300100002": "nokind-nh-3300100002",
		"2500100002": "foo-city-ma",
		"2500100003": "foo-city-ma-2500100003",
		"2500100004": "foo-town-ma",
	}
	for geoid, w := range want {
		if got[geoid] != w {
			t.Errorf("%s: got %q, want %q", geoid, got[geoid], w)
		}
	}
	for _, geoid := range []string{"2300100001", "2300100002"} {
		if len(got[geoid]) > 80 || !strings.HasSuffix(got[geoid], "-"+geoid) {
			t.Errorf("%s: got %q (len %d), want len <= 80 with suffix -%s", geoid, got[geoid], len(got[geoid]), geoid)
		}
	}
}

// Read refuses a file that is not a clean list of New England towns. Sync reads first, so it
// refuses the same files before it touches a database (nil here).
func TestReadRefusesABadFile(t *testing.T) {
	cases := map[string][]byte{
		"not gzip":          []byte("plain text"),
		"not GeoJSON":       gz(t, "[1, 2"),
		"not a collection":  gz(t, `{"type":"Feature"}`),
		"no towns":          gz(t, collection()),
		"a short geoid":     gz(t, collection(feature("25001", "Provincetown", "MA"))),
		"a state elsewhere": gz(t, collection(feature("3600100000", "Albany", "NY"))),
		"no name":           gz(t, collection(feature("2500155500", " ", "MA"))),
		"a geoid twice":     gz(t, collection(feature("2500155500", "Provincetown", "MA"), feature("2500155500", "Provincetown", "MA"))),
		"no geometry":       gz(t, collection(`{"type":"Feature","properties":{"geoid":"2500155500","name":"Provincetown","state":"MA"},"geometry":null}`)),
		"a point":           gz(t, collection(`{"type":"Feature","properties":{"geoid":"2500155500","name":"Provincetown","state":"MA"},"geometry":{"type":"Point","coordinates":[-70.2,42.0]}}`)),
		"a line":            gz(t, collection(`{"type":"Feature","properties":{"geoid":"2500155500","name":"Provincetown","state":"MA"},"geometry":{"type":"LineString","coordinates":[[-70.2,42.0],[-70.1,42.0]]}}`)),
	}
	for name, data := range cases {
		fsys := fstest.MapFS{"towns.geojson.gz": {Data: data}}
		if _, err := towns.Read(fsys, "towns.geojson.gz"); err == nil {
			t.Errorf("%s: Read accepted the file", name)
		} else if (name == "a point" || name == "a line") && !strings.Contains(err.Error(), "2500155500") {
			t.Errorf("%s: the error does not name the geoid: %v", name, err)
		}
		if _, err := towns.Sync(context.Background(), nil, fsys, "towns.geojson.gz"); err == nil {
			t.Errorf("%s: Sync accepted the file", name)
		}
	}
	if _, err := towns.Read(fstest.MapFS{}, "missing.geojson.gz"); err == nil {
		t.Error("Read accepted a missing file")
	}
	good := fstest.MapFS{"one.geojson.gz": {Data: gz(t, collection(feature("2500155500", "Provincetown", "MA")))}}
	if f, err := towns.Read(good, "one.geojson.gz"); err != nil || len(f.Towns) != 1 || f.Towns[0].Name != "Provincetown" {
		t.Fatalf("Read of one good town: %+v %v", f, err)
	}
}

// ReadPair and SyncPair refuse missing, invalid, or mismatched town and display files.
func TestReadPairRefusesMismatch(t *testing.T) {
	base := gz(t, collection(feature("2500155500", "Provincetown", "MA")))
	cases := map[string]fstest.MapFS{
		"missing display": {
			"geom.geojson.gz": {Data: base},
		},
		"bad display": {
			"geom.geojson.gz":    {Data: base},
			"display.geojson.gz": {Data: []byte("not gzip")},
		},
		"count mismatch": {
			"geom.geojson.gz":    {Data: base},
			"display.geojson.gz": {Data: gz(t, collection(feature("2500155500", "Provincetown", "MA"), feature("2500170605", "Truro", "MA")))},
		},
		"geoid mismatch": {
			"geom.geojson.gz":    {Data: base},
			"display.geojson.gz": {Data: gz(t, collection(feature("2500170605", "Provincetown", "MA")))},
		},
		"name mismatch": {
			"geom.geojson.gz":    {Data: base},
			"display.geojson.gz": {Data: gz(t, collection(feature("2500155500", "Truro", "MA")))},
		},
		"state mismatch": {
			"geom.geojson.gz":    {Data: base},
			"display.geojson.gz": {Data: gz(t, collection(feature("2500155500", "Provincetown", "ME")))},
		},
	}
	for name, fsys := range cases {
		if _, err := towns.ReadPair(fsys, "geom.geojson.gz", "display.geojson.gz"); err == nil {
			t.Errorf("%s: ReadPair accepted bad pair", name)
		}
		if _, err := towns.SyncPair(context.Background(), nil, fsys, "geom.geojson.gz", "display.geojson.gz"); err == nil {
			t.Errorf("%s: SyncPair accepted bad pair", name)
		}
	}
	if _, err := towns.ReadPair(fstest.MapFS{}, "missing.geojson.gz", "display.geojson.gz"); err == nil {
		t.Error("ReadPair accepted missing geom file")
	}
}
