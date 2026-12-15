package spatial_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// featureCount returns the number of features in a survey FeatureCollection of the given kind
// as returned by GetMap.
func mapLayerFeatures(t *testing.T, m map[string]any, key string) []any {
	t.Helper()
	fc, ok := m[key].(map[string]any)
	if !ok {
		t.Fatalf("GetMap[%q] is not an object: %#v", key, m[key])
	}
	feats, ok := fc["features"].([]any)
	if !ok {
		return nil
	}
	return feats
}

func TestSurveyLayerIngest(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)

	tid, _ := seedDepthTenant(t, superDSN, "survey", "Survey Harbor")

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appPool.Close)
	svc := spatial.NewService(db.NewStore(appPool))

	// 1. Ingest an eelgrass FC (a LineString) with NO crs member (4326 coords near Ptown).
	eelgrass := json.RawMessage(`{
	  "type":"FeatureCollection",
	  "features":[
	    {"type":"Feature","properties":{"density":"dense"},
	     "geometry":{"type":"LineString","coordinates":[[-70.180,42.040],[-70.181,42.041]]}}
	  ]}`)
	n, err := svc.IngestSurveyLayer(ctx, tid, "eelgrass", eelgrass)
	if err != nil {
		t.Fatalf("IngestSurveyLayer(eelgrass): %v", err)
	}
	if n != 1 {
		t.Fatalf("eelgrass featureCount = %d, want 1", n)
	}

	// GetSurveyLayer returns it.
	fc, err := svc.GetSurveyLayer(ctx, tid, "eelgrass")
	if err != nil {
		t.Fatalf("GetSurveyLayer(eelgrass): %v", err)
	}
	if len(fc.Features) != 1 {
		t.Fatalf("GetSurveyLayer eelgrass features = %d, want 1", len(fc.Features))
	}
	if fc.Features[0].Properties["density"] != "dense" {
		t.Errorf("eelgrass props = %#v, want density=dense", fc.Features[0].Properties)
	}

	// GetMap carries the eelgrass feature.
	mp, err := svc.GetMap(ctx, tid, false)
	if err != nil {
		t.Fatalf("GetMap: %v", err)
	}
	m := mp.AsMap()
	if got := len(mapLayerFeatures(t, m, "eelgrass")); got != 1 {
		t.Errorf("GetMap eelgrass features = %d, want 1", got)
	}

	// 2. CRS-safe: a feature whose geometry has an EPSG:6348 crs member with UTM coords must
	// be REPROJECTED to 4326 (land in-harbor near -70.18,42.04), NOT relabeled near 0,0.
	utm := json.RawMessage(`{
	  "type":"FeatureCollection",
	  "features":[
	    {"type":"Feature","properties":{"name":"Contact0001","uclass":"mooring block","tlength":4.8},
	     "geometry":{"type":"Point","crs":{"type":"name","properties":{"name":"urn:ogc:def:crs:EPSG::6348"}},
	       "coordinates":[402200,4655600]}}
	  ]}`)
	n, err = svc.IngestSurveyLayer(ctx, tid, "mooring_block", utm)
	if err != nil {
		t.Fatalf("IngestSurveyLayer(mooring_block, crs): %v", err)
	}
	if n != 1 {
		t.Fatalf("mooring_block featureCount = %d, want 1", n)
	}

	mbFC, err := svc.GetSurveyLayer(ctx, tid, "mooring_block")
	if err != nil {
		t.Fatalf("GetSurveyLayer(mooring_block): %v", err)
	}
	if len(mbFC.Features) != 1 {
		t.Fatalf("mooring_block features = %d, want 1", len(mbFC.Features))
	}
	// Assert the stored coords reprojected in-harbor, NOT near 0,0.
	var geom struct {
		Type        string    `json:"type"`
		Coordinates []float64 `json:"coordinates"`
	}
	if err := json.Unmarshal(mbFC.Features[0].Geometry, &geom); err != nil {
		t.Fatalf("unmarshal mooring_block geom: %v", err)
	}
	if len(geom.Coordinates) != 2 {
		t.Fatalf("mooring_block coords = %#v, want [lng,lat]", geom.Coordinates)
	}
	lng, lat := geom.Coordinates[0], geom.Coordinates[1]
	if lng < -71 || lng > -70 || lat < 41 || lat > 43 {
		t.Errorf("CRS-safe FAIL: stored coords (%v,%v) not in-harbor near -70.18,42.04 (relabel bug?)", lng, lat)
	}
	// Properties carried through.
	if mbFC.Features[0].Properties["name"] != "Contact0001" {
		t.Errorf("mooring_block props = %#v, want name=Contact0001", mbFC.Features[0].Properties)
	}
	if mbFC.Features[0].Properties["uclass"] != "mooring block" {
		t.Errorf("mooring_block uclass = %#v", mbFC.Features[0].Properties["uclass"])
	}

	// GetMap carries mooringBlocks with properties.
	mp, err = svc.GetMap(ctx, tid, false)
	if err != nil {
		t.Fatalf("GetMap: %v", err)
	}
	m = mp.AsMap()
	feats := mapLayerFeatures(t, m, "mooringBlocks")
	if len(feats) != 1 {
		t.Fatalf("GetMap mooringBlocks features = %d, want 1", len(feats))
	}
	f0 := feats[0].(map[string]any)
	props := f0["properties"].(map[string]any)
	if props["name"] != "Contact0001" {
		t.Errorf("GetMap mooringBlocks props = %#v, want name=Contact0001", props)
	}

	// 3. Replace-per-kind: a 2nd eelgrass ingest supersedes the 1st (count reflects only new).
	eelgrass2 := json.RawMessage(`{
	  "type":"FeatureCollection",
	  "features":[
	    {"type":"Feature","properties":{},"geometry":{"type":"LineString","coordinates":[[-70.182,42.042],[-70.183,42.043]]}},
	    {"type":"Feature","properties":{},"geometry":{"type":"LineString","coordinates":[[-70.184,42.044],[-70.185,42.045]]}}
	  ]}`)
	n, err = svc.IngestSurveyLayer(ctx, tid, "eelgrass", eelgrass2)
	if err != nil {
		t.Fatalf("IngestSurveyLayer(eelgrass replace): %v", err)
	}
	if n != 2 {
		t.Fatalf("eelgrass replace featureCount = %d, want 2", n)
	}
	fc, err = svc.GetSurveyLayer(ctx, tid, "eelgrass")
	if err != nil {
		t.Fatalf("GetSurveyLayer after replace: %v", err)
	}
	if len(fc.Features) != 2 {
		t.Errorf("eelgrass after replace = %d features, want 2 (superseded)", len(fc.Features))
	}

	// 4. Empty FC clears the kind.
	empty := json.RawMessage(`{"type":"FeatureCollection","features":[]}`)
	n, err = svc.IngestSurveyLayer(ctx, tid, "eelgrass", empty)
	if err != nil {
		t.Fatalf("IngestSurveyLayer(empty): %v", err)
	}
	if n != 0 {
		t.Fatalf("empty featureCount = %d, want 0", n)
	}
	fc, err = svc.GetSurveyLayer(ctx, tid, "eelgrass")
	if err != nil {
		t.Fatalf("GetSurveyLayer after empty: %v", err)
	}
	if len(fc.Features) != 0 {
		t.Errorf("eelgrass after empty = %d features, want 0", len(fc.Features))
	}

	// 5. DeleteSurveyLayer removes a kind.
	if err := svc.DeleteSurveyLayer(ctx, tid, "mooring_block"); err != nil {
		t.Fatalf("DeleteSurveyLayer: %v", err)
	}
	mbFC, err = svc.GetSurveyLayer(ctx, tid, "mooring_block")
	if err != nil {
		t.Fatalf("GetSurveyLayer after delete: %v", err)
	}
	if len(mbFC.Features) != 0 {
		t.Errorf("mooring_block after delete = %d features, want 0", len(mbFC.Features))
	}
}

func TestSurveyLayerBadKind(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	tid, _ := seedDepthTenant(t, superDSN, "survey-bad", "Bad Kind Harbor")
	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appPool.Close)
	svc := spatial.NewService(db.NewStore(appPool))

	fc := json.RawMessage(`{"type":"FeatureCollection","features":[]}`)
	if _, err := svc.IngestSurveyLayer(ctx, tid, "weed", fc); err != spatial.ErrBadKind {
		t.Fatalf("IngestSurveyLayer(bad kind) err = %v, want ErrBadKind", err)
	}
	if _, err := svc.GetSurveyLayer(ctx, tid, "weed"); err != spatial.ErrBadKind {
		t.Fatalf("GetSurveyLayer(bad kind) err = %v, want ErrBadKind", err)
	}
}

// TestSurveyLayerRLSIsolation: a 2nd tenant doesn't see the 1st's survey features (GetMap scoped).
func TestSurveyLayerRLSIsolation(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	tidA, _ := seedDepthTenant(t, superDSN, "survey-a", "Survey A")
	tidB, _ := seedDepthTenant(t, superDSN, "survey-b", "Survey B")

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appPool.Close)
	svc := spatial.NewService(db.NewStore(appPool))

	fc := json.RawMessage(`{
	  "type":"FeatureCollection",
	  "features":[{"type":"Feature","properties":{},"geometry":{"type":"LineString","coordinates":[[-70.18,42.04],[-70.181,42.041]]}}]}`)
	if _, err := svc.IngestSurveyLayer(ctx, tidA, "eelgrass", fc); err != nil {
		t.Fatalf("ingest for A: %v", err)
	}

	// Tenant B sees none.
	bFC, err := svc.GetSurveyLayer(ctx, tidB, "eelgrass")
	if err != nil {
		t.Fatalf("GetSurveyLayer B: %v", err)
	}
	if len(bFC.Features) != 0 {
		t.Errorf("tenant B sees %d eelgrass features, want 0 (RLS leak)", len(bFC.Features))
	}
	mp, err := svc.GetMap(ctx, tidB, false)
	if err != nil {
		t.Fatalf("GetMap B: %v", err)
	}
	if got := len(mapLayerFeatures(t, mp.AsMap(), "eelgrass")); got != 0 {
		t.Errorf("GetMap B eelgrass features = %d, want 0 (RLS leak)", got)
	}
	// Tenant A still sees its own.
	if got := len(mapLayerFeatures(t, func() map[string]any { x, _ := svc.GetMap(ctx, tidA, false); return x.AsMap() }(), "eelgrass")); got != 1 {
		t.Errorf("GetMap A eelgrass features = %d, want 1", got)
	}
}
