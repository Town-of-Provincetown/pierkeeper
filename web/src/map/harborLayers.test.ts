import { describe, it, expect, beforeEach } from "vitest";
import type * as maplibregl from "maplibre-gl";
import { FakeMap, mapMock } from "../test/maplibreMock";
import { OTHER_TOWN_FADE } from "./featureStyles";
import {
  renderHarborLayers,
  removeHarborLayers,
  addSonarRaster,
  removeSonarRaster,
  setHarborStrength,
  setHarbor3D,
  setMooringCircleOverlaps,
  setObservedPositionLayer,
  OBSERVED_POSITION_SOURCE,
  OBSERVED_POSITION_LINK_SOURCE,
  OBSERVED_POSITION_ACCURACY_SOURCE,
  OBSERVED_POSITION_POINT_LAYER,
  OBSERVED_POSITION_LINK_LAYER,
  OBSERVED_POSITION_ACCURACY_FILL_LAYER,
  OBSERVED_POSITION_ACCURACY_LINE_LAYER,
  demoteHarbor,
  structurePopupHTML,
  patonPopupHTML,
  permitAreaPopupHTML,
  layerId,
  HARBOR_LAYER_NAMES,
  HARBOR_SOURCE_NAMES,
  HARBOR_RASTER_LAYER_NAMES,
  HARBOR_RASTER_SOURCE_NAMES,
} from "./harborLayers";
import { STRUCTURE_KIND_COLORS, STRUCTURE_KIND_LABELS, FEATURE_STYLES } from "./featureStyles";
import { INVENTORY_GROUP_ZOOM_FILTER, PERMIT_AREA_POLYGON_FILTER, PERMIT_AREA_POINT_FILTER, permitAreaLayerFilters, typeIdsMatchFilter } from "./layerToggles";
import { layerPrefsKey } from "./layerPrefs";
import type { MapData } from "./useMapData";

// renderHarborLayers with a prefix (layerId): the root map draws other towns next to each other
// on one map, so the ids of one town never touch the ids of another town. The fake map records
// each source and layer by id.

const pt = (lng: number, lat: number, properties: Record<string, unknown> = {}) => ({
  type: "Feature",
  geometry: { type: "Point", coordinates: [lng, lat] },
  properties,
});
const fc = (...features: unknown[]) => ({ type: "FeatureCollection", features });
const square = { type: "Polygon", coordinates: [[[-70, 42], [-70.01, 42], [-70.01, 42.01], [-70, 42]]] };

// A harbor with every vector layer, the inventory, and both surveys.
function harbor(mooringId: string): MapData {
  return {
    settings: { defaultZoom: 12, defaultReservedRadiusM: 15, ownershipVisibility: "occupancy_only", hasDepthSurvey: true, hasSonarSurvey: true },
    approvedWaters: square,
    harbors: fc({ type: "Feature", geometry: square, properties: {} }),
    restrictedAreas: fc(),
    mooringFields: fc(),
    moorings: fc(pt(-70, 42, { id: mooringId, status: "available" })),
    patons: fc(pt(-70.002, 42.002, { id: "p1", aidName: "Buoy 1", latestStatus: "off_station", latestDistanceM: 14.2, latestCheckedAt: "2026-12-09T10:00:00Z" })) as unknown as GeoJSON.FeatureCollection,
    permitAreas: [
      { id: "a1", name: "Winter storage", slug: "winter-storage", areaGeom: square },
      { id: "a2", name: "Beach access", slug: "beach-access", areaGeom: { type: "Point", coordinates: [-70.003, 42.003] } },
    ],
    eelgrass: fc(),
    mooringBlocks: fc(),
    structures: fc({ type: "Feature", geometry: square, properties: { id: "s1", name: "Main Pier", kind: "pier_deck", baseElevationM: 1, topElevationM: 3 } }) as unknown as GeoJSON.FeatureCollection,
    inventoryGroups: fc(pt(-70, 42, { id: "g1", rootId: "racks", treeSlug: "kayak-racks", typeIds: "t1,t2" })),
    inventoryUnits: fc(pt(-70, 42, { id: "u1", rootId: "racks", treeSlug: "kayak-racks", typeIds: "t1" })),
    inventoryUnitAreas: fc({ type: "Feature", geometry: square, properties: { id: "u2", code: "S-1", status: "open", rootId: "racks", treeSlug: "kayak-racks", typeIds: "t2" } }),
    inventoryUnitAreaLabels: fc(pt(-70.005, 42.005, { id: "u2", code: "S-1", status: "open", rootId: "racks", treeSlug: "kayak-racks", typeIds: "t2" })),
    inventoryTypes: [
      { id: "t1", name: "Kayak rack", slug: "kayak-rack" },
      { id: "t2", name: "Dinghy rack", slug: "dinghy-rack" },
    ],
  } as MapData;
}

const asMap = (m: FakeMap) => m as unknown as maplibregl.Map;
const ids = (m: FakeMap) => [...m.sources.keys(), ...m.layers.keys()];

beforeEach(() => {
  mapMock.reset();
  localStorage.clear();
});

describe("harbor layer ids", () => {
  it("with a prefix, creates only ids that start with the prefix, and no rasters", () => {
    const m = new FakeMap({});
    renderHarborLayers(asMap(m), harbor("m1"), "#000", { prefix: "t:glou:", rasters: false });
    expect(ids(m).length).toBeGreaterThan(0);
    expect(ids(m).filter((id) => !id.startsWith("t:glou:"))).toEqual([]);
    expect([...m.layers.keys()].sort()).toEqual(HARBOR_LAYER_NAMES.map((n) => layerId("t:glou:", n)).sort());
    expect([...m.sources.keys()].sort()).toEqual(HARBOR_SOURCE_NAMES.map((n) => layerId("t:glou:", n)).sort());
  });

  it("with a prefix, never draws the rasters, even when rasters is not set", () => {
    const m = new FakeMap({});
    renderHarborLayers(asMap(m), harbor("m1"), "#000", { prefix: "t:glou:" });
    for (const n of [...HARBOR_RASTER_LAYER_NAMES, ...HARBOR_RASTER_SOURCE_NAMES]) {
      expect(ids(m).some((id) => id.endsWith(n))).toBe(false);
    }
  });

  it("draws two towns on one map, each with its own moorings", () => {
    const m = new FakeMap({});
    renderHarborLayers(asMap(m), harbor("glou-1"), "#000", { prefix: "t:glou:", rasters: false });
    renderHarborLayers(asMap(m), harbor("ptown-1"), "#111", { prefix: "t:ptown:", rasters: false });
    expect(m.getLayer("t:glou:moorings-pt")?.source).toBe("t:glou:moorings");
    expect(m.getLayer("t:ptown:moorings-pt")?.source).toBe("t:ptown:moorings");
    const mooringIds = (src: string) => (m.getSource(src)?.data as GeoJSON.FeatureCollection).features.map((f) => f.properties?.id);
    expect(mooringIds("t:glou:moorings")).toEqual(["glou-1"]);
    expect(mooringIds("t:ptown:moorings")).toEqual(["ptown-1"]);
    // A new render of one town leaves the other town's data as it was.
    renderHarborLayers(asMap(m), harbor("glou-2"), "#000", { prefix: "t:glou:", rasters: false });
    expect(mooringIds("t:glou:moorings")).toEqual(["glou-2"]);
    expect(mooringIds("t:ptown:moorings")).toEqual(["ptown-1"]);
  });

  it("with the prefix \"\" keeps the ids the town's own map always had", () => {
    const m = new FakeMap({});
    renderHarborLayers(asMap(m), harbor("m1"), "#000");
    // Sonar loads only when the user turns it on, so initial render skips sonar-raster and sonar-tiles.
    expect(m.getLayer("sonar-raster")).toBeUndefined();
    expect(m.getSource("sonar-tiles")).toBeUndefined();
    expect(m.getLayer("depth-raster")).toBeTruthy();
    expect(m.getSource("depth-tiles")).toBeTruthy();

    addSonarRaster(asMap(m), "");
    // The literal list: a change to any of these ids is a change to every existing map.
    expect([...m.layers.keys()].sort()).toEqual(
      [
        "approved-fill", "harbor-line", "restricted-fill", "restricted-line", "mooring-field-fill", "mooring-field-line",
        "permit-areas-fill", "permit-areas-line", "permit-areas-pt", "permit-areas-label",
        "moorings-selected", "moorings-pt", "moorings-label", "mooring-circles-fill", "mooring-circles-line", "patons-pt", "patons-label", "eelgrass-line", "mooring-blocks-pt",
        "structures-line", "structures-3d",
        "inventory-groups-pt", "inventory-groups-label", "inventory-units-pt", "inventory-units-label",
        "inventory-unit-areas-fill", "inventory-unit-areas-line", "inventory-unit-areas-label", "depth-raster", "sonar-raster",
      ].sort(),
    );
    expect([...m.sources.keys()].sort()).toEqual(
      [
        "approved", "harbors", "restricted", "mooring-field", "permit-areas", "moorings", "mooring-circles", "patons", "eelgrass", "mooring-blocks",
        "structures", "inventory-groups", "inventory-units", "inventory-unit-areas", "inventory-unit-area-labels", "depth-tiles", "sonar-tiles",
      ].sort(),
    );
    expect([...HARBOR_LAYER_NAMES].map((n) => layerId("", n))).toEqual([...HARBOR_LAYER_NAMES]);
  });

  it("sets and clears the moorings-selected filter by prefix and clears it on demoteHarbor", async () => {
    const { setSelectedMooring } = await import("./harborLayers");
    const m = new FakeMap({});
    renderHarborLayers(asMap(m), harbor("m1"), "#000");
    renderHarborLayers(asMap(m), harbor("ptown-1"), "#111", { prefix: "t:ptown:", rasters: false });

    expect(m.getLayer("moorings-selected")?.filter).toEqual(["==", ["get", "id"], ""]);
    setSelectedMooring(asMap(m), "m1");
    expect(m.filters.get("moorings-selected")).toEqual(["==", ["get", "id"], "m1"]);
    setSelectedMooring(asMap(m), null);
    expect(m.filters.get("moorings-selected")).toEqual(["==", ["get", "id"], ""]);

    setSelectedMooring(asMap(m), "ptown-1", "t:ptown:");
    expect(m.filters.get("t:ptown:moorings-selected")).toEqual(["==", ["get", "id"], "ptown-1"]);
    demoteHarbor(asMap(m), "t:ptown:");
    expect(m.filters.get("t:ptown:moorings-selected")).toEqual(["==", ["get", "id"], ""]);
  });

  it("removeHarborLayers removes one town and keeps the other", () => {
    const m = new FakeMap({});
    renderHarborLayers(asMap(m), harbor("glou-1"), "#000", { prefix: "t:glou:", rasters: false });
    renderHarborLayers(asMap(m), harbor("ptown-1"), "#111", { prefix: "t:ptown:", rasters: false });
    removeHarborLayers(asMap(m), "t:glou:");
    expect(ids(m).filter((id) => id.startsWith("t:glou:"))).toEqual([]);
    expect([...m.layers.keys()].sort()).toEqual(HARBOR_LAYER_NAMES.map((n) => layerId("t:ptown:", n)).sort());
    expect([...m.sources.keys()].sort()).toEqual(HARBOR_SOURCE_NAMES.map((n) => layerId("t:ptown:", n)).sort());
    // A second call, with nothing left of that town, does nothing.
    removeHarborLayers(asMap(m), "t:glou:");
    expect(m.layers.size).toBe(HARBOR_LAYER_NAMES.length);
  });

  it("removeHarborLayers with the prefix \"\" also removes the rasters", () => {
    const m = new FakeMap({});
    renderHarborLayers(asMap(m), harbor("m1"), "#000");
    addSonarRaster(asMap(m), "");
    removeHarborLayers(asMap(m), "");
    expect(ids(m)).toEqual([]);
  });

  // The fake map ignores beforeId, so these tests record the second argument of addLayer.
  const recordBefore = (m: FakeMap) => {
    const calls = new Map<string, string | undefined>();
    const add = m.addLayer.bind(m);
    m.addLayer = ((layer: Record<string, unknown>, before?: string) => {
      calls.set(String(layer.id), before);
      add(layer);
    }) as typeof m.addLayer;
    return calls;
  };

  it("puts the swing circles of each town below the moorings of the same town", () => {
    const m = new FakeMap({});
    const before = recordBefore(m);
    renderHarborLayers(asMap(m), harbor("m1"), "#000", { prefix: "t:a:" });
    renderHarborLayers(asMap(m), harbor("m2"), "#000", { prefix: "t:b:" });
    for (const p of ["t:a:", "t:b:"]) {
      expect(before.get(layerId(p, "mooring-circles-fill"))).toBe(layerId(p, "moorings-pt"));
      expect(before.get(layerId(p, "mooring-circles-line"))).toBe(layerId(p, "moorings-pt"));
      expect(before.get(layerId(p, "approved-fill"))).toBeUndefined();
    }
  });

  it("without the own town, keeps the order inside the other town (its swing circles under its moorings)", () => {
    const m = new FakeMap({});
    const before = recordBefore(m);
    renderHarborLayers(asMap(m), harbor("glou-1"), "#000", { prefix: "t:glou:", rasters: false });
    expect(before.get("t:glou:mooring-circles-fill")).toBe("t:glou:moorings-pt");
    expect(before.get("t:glou:mooring-circles-line")).toBe("t:glou:moorings-pt");
    expect(before.get("t:glou:approved-fill")).toBeUndefined();
    expect(before.get("t:glou:moorings-pt")).toBeUndefined();
  });

  it("the own town keeps its order (no beforeId from another town)", () => {
    const m = new FakeMap({});
    renderHarborLayers(asMap(m), harbor("glou-1"), "#000", { prefix: "t:glou:", rasters: false });
    const before = recordBefore(m);
    renderHarborLayers(asMap(m), harbor("m1"), "#000", { rasters: false });
    expect(before.get("approved-fill")).toBeUndefined();
    expect(before.get("moorings-pt")).toBeUndefined();
    expect(before.get("mooring-circles-fill")).toBe("moorings-pt");
  });

  it("a prefixed town gets the zoom rule and geometry filters, not the current town's saved permit-type choices", () => {
    // The person hid permit types t1 and a1 in the current town.
    localStorage.setItem(layerPrefsKey(), JSON.stringify({ "permit-type:t1": false, "permit-type:a1": false }));
    const m = new FakeMap({});
    renderHarborLayers(asMap(m), harbor("m1"), "#000");
    renderHarborLayers(asMap(m), harbor("glou-1"), "#000", { prefix: "t:glou:", rasters: false });
    const onlyT2 = typeIdsMatchFilter(["t2"]);
    // The current town hides permit types t1 and a1.
    expect(m.filters.get("inventory-groups-pt")).toEqual(["all", INVENTORY_GROUP_ZOOM_FILTER, onlyT2]);
    expect(m.filters.get("inventory-units-pt")).toEqual(onlyT2);
    expect(m.filters.get("permit-areas-fill")).toEqual(permitAreaLayerFilters(["a1"])["permit-areas-fill"]);
    expect(m.filters.get("permit-areas-pt")).toEqual(permitAreaLayerFilters(["a1"])["permit-areas-pt"]);
    expect(m.filters.get("permit-areas-label")).toEqual(permitAreaLayerFilters(["a1"])["permit-areas-label"]);
    // The other town keeps all permit types on, with the zoom and geometry rules intact.
    expect(m.filters.get("t:glou:inventory-groups-pt")).toEqual(INVENTORY_GROUP_ZOOM_FILTER);
    expect(m.filters.get("t:glou:inventory-groups-label")).toEqual(INVENTORY_GROUP_ZOOM_FILTER);
    expect(m.filters.get("t:glou:inventory-units-pt")).toBeNull();
    expect(m.filters.get("t:glou:permit-areas-fill")).toEqual(PERMIT_AREA_POLYGON_FILTER);
    expect(m.filters.get("t:glou:permit-areas-pt")).toEqual(PERMIT_AREA_POINT_FILTER);
    expect(m.filters.get("t:glou:permit-areas-label")).toBeNull();

    // Demoting the current town clears all permit-area and inventory filters.
    demoteHarbor(asMap(m), "");
    expect(m.filters.get("inventory-units-pt")).toBeNull();
    expect(m.filters.get("permit-areas-fill")).toEqual(PERMIT_AREA_POLYGON_FILTER);
    expect(m.filters.get("permit-areas-label")).toBeNull();
  });
});

// The guard: an app file never gives a harbor source or layer name straight to MapLibre. It goes
// through layerId (map/layerIds.ts), so a town drawn with a prefix cannot clash with another.
const sources = import.meta.glob("/src/**/*.{ts,tsx}", { query: "?raw", import: "default", eager: true }) as Record<string, string>;
const NAMES = [...HARBOR_LAYER_NAMES, ...HARBOR_SOURCE_NAMES, ...HARBOR_RASTER_LAYER_NAMES, ...HARBOR_RASTER_SOURCE_NAMES]
  .map((n) => n.replace(/-/g, "\\-"))
  .join("|");
const Q = `["'\`](?:${NAMES})["'\`]`;
const RAW_ID = new RegExp(
  [
    // map.getLayer("moorings-pt"), map.setFilter("moorings-pt", …), upsertSource(map, "moorings", …)
    `\\.(?:getLayer|getSource|addSource|removeLayer|removeSource|setFilter|setLayoutProperty|setPaintProperty|moveLayer)\\(\\s*${Q}`,
    `upsertSource\\(\\s*\\w+\\s*,\\s*${Q}`,
    // map.on("mouseenter", "inventory-units-pt", …)
    `\\.(?:on|off|once)\\(\\s*["'][a-z]+["']\\s*,\\s*${Q}`,
    // { id: "moorings-pt", source: "moorings" }
    `\\b(?:id|source)\\s*:\\s*${Q}`,
    // a hit's layer id compared with a name
    `layer\\.id\\s*===?\\s*${Q}`,
    // a click: presentLayers(map, ["moorings-pt"]), find("moorings-pt")
    `presentLayers\\([^)]*${Q}`,
    `\\bfind\\(\\s*${Q}`,
  ].join("|"),
);

describe("harbor layer ids go through layerId", () => {
  it("no app file gives a harbor name to MapLibre as a plain string", () => {
    const app = Object.entries(sources).filter(([p]) => !/\.test\.tsx?$/.test(p) && !p.startsWith("/src/test/"));
    expect(app.length).toBeGreaterThan(10);
    const bad = app.filter(([, text]) => RAW_ID.test(text)).map(([p]) => p);
    expect(bad).toEqual([]);
  });

  it("the guard finds a plain id", () => {
    expect(RAW_ID.test(`map.getLayer("moorings-pt")`)).toBe(true);
    expect(RAW_ID.test(`map.addLayer({ id: "approved-fill", type: "fill" })`)).toBe(true);
    expect(RAW_ID.test(`upsertSource(map, "moorings", fc)`)).toBe(true);
    expect(RAW_ID.test(`map.on("mouseenter", "inventory-units-pt", enter)`)).toBe(true);
    expect(RAW_ID.test(`presentLayers(map, [PLACE_AREA_LAYER, "moorings-pt"])`)).toBe(true);
    expect(RAW_ID.test(`const mooring = find("moorings-pt");`)).toBe(true);
    expect(RAW_ID.test(`hits.find((h) => h.layer.id === "moorings-pt")`)).toBe(true);
    expect(RAW_ID.test(`map.getLayer(id("moorings-pt"))`)).toBe(false);
    expect(RAW_ID.test(`map.getLayer(TOWN_FILL_LAYER)`)).toBe(false);
  });
});

// A faded harbor (the other towns on a town's own map): every fill, line, circle and label
// draws at OTHER_TOWN_FADE times its opacity. The own harbor keeps its normal paint.
describe("a faded harbor", () => {
  const paintOf = (m: FakeMap, id: string) => (m.layers.get(id)?.paint ?? {}) as Record<string, unknown>;
  const faded = () => {
    const m = new FakeMap({});
    renderHarborLayers(asMap(m), harbor("m1"), "#000", { prefix: "t:glou:", rasters: false, faded: true });
    return m;
  };

  it("uses a factor below 1", () => {
    expect(OTHER_TOWN_FADE).toBeGreaterThan(0);
    expect(OTHER_TOWN_FADE).toBeLessThan(1);
  });

  it("multiplies the opacity of fills and lines that have one", () => {
    const m = faded();
    expect(paintOf(m, "t:glou:approved-fill")["fill-opacity"]).toBeCloseTo(0.18 * OTHER_TOWN_FADE);
    expect(paintOf(m, "t:glou:restricted-fill")["fill-opacity"]).toBeCloseTo(0.3 * OTHER_TOWN_FADE);
    expect(paintOf(m, "t:glou:permit-areas-fill")["fill-opacity"]).toBeCloseTo(FEATURE_STYLES["permit-area"].fillOpacity * OTHER_TOWN_FADE);
    expect(paintOf(m, "t:glou:mooring-circles-line")["line-opacity"]).toBeCloseTo(0.25 * OTHER_TOWN_FADE);
    expect(paintOf(m, "t:glou:structures-3d")["fill-extrusion-opacity"]).toBeCloseTo(0.92 * OTHER_TOWN_FADE);
    expect(paintOf(m, "t:glou:inventory-unit-areas-fill")["fill-extrusion-opacity"]).toBeCloseTo(0.78 * OTHER_TOWN_FADE);
  });

  it("sets the opacity of lines, circles and labels that have none", () => {
    const m = faded();
    for (const id of ["harbor-line", "restricted-line", "mooring-field-line", "permit-areas-line", "eelgrass-line", "structures-line", "inventory-unit-areas-line"]) {
      expect(paintOf(m, `t:glou:${id}`)["line-opacity"]).toBe(OTHER_TOWN_FADE);
    }
    for (const id of ["permit-areas-pt", "moorings-pt", "mooring-blocks-pt", "inventory-groups-pt", "inventory-units-pt"]) {
      expect(paintOf(m, `t:glou:${id}`)["circle-opacity"]).toBe(OTHER_TOWN_FADE);
      expect(paintOf(m, `t:glou:${id}`)["circle-stroke-opacity"]).toBe(OTHER_TOWN_FADE);
    }
    for (const id of ["permit-areas-label", "moorings-label", "patons-label", "inventory-groups-label", "inventory-units-label", "inventory-unit-areas-label"]) {
      expect(paintOf(m, `t:glou:${id}`)["text-opacity"]).toBe(OTHER_TOWN_FADE);
    }
    expect(paintOf(m, "t:glou:patons-pt")["icon-opacity"]).toBe(OTHER_TOWN_FADE);
  });

  it("leaves the paint of an unfaded harbor as it was", () => {
    const m = new FakeMap({});
    renderHarborLayers(asMap(m), harbor("m1"), "#000", { prefix: "t:glou:", rasters: false });
    renderHarborLayers(asMap(m), harbor("m1"), "#000");
    expect(paintOf(m, "t:glou:approved-fill")["fill-opacity"]).toBe(0.18);
    expect(paintOf(m, "moorings-pt")["circle-opacity"]).toBeUndefined();
    expect(paintOf(m, "harbor-line")["line-opacity"]).toBeUndefined();
    expect(paintOf(m, "moorings-label")["text-opacity"]).toBeUndefined();
  });

  it("uses shape and color expressions on moorings-pt for all mooring statuses including expired, removed, and derelict", () => {
    const m = new FakeMap({});
    renderHarborLayers(asMap(m), harbor("m1"), "#000");
    const paint = paintOf(m, "moorings-pt");
    expect(JSON.stringify(paint["circle-color"])).toContain("#ffffff");
    expect(JSON.stringify(paint["circle-stroke-color"])).toContain("#22c55e");
    expect(JSON.stringify(paint["circle-stroke-color"])).toContain("#dc2626");
    expect(JSON.stringify(paint["circle-radius"])).toContain("removed");
    expect(JSON.stringify(paint["circle-radius"])).toContain("derelict");
  });
  it("renders paton icons and patonPopupHTML with Tideline magenta alert styling", () => {
    const m = new FakeMap({});
    renderHarborLayers(asMap(m), harbor("m1"), "#000");
    expect(m.images.has("paton-on_station")).toBe(true);
    expect(m.images.has("paton-off_station")).toBe(true);
    expect(m.images.has("paton-missing")).toBe(true);
    expect(m.images.has("paton-damaged")).toBe(true);
    expect(m.images.has("paton-unchecked")).toBe(true);
    const html = patonPopupHTML({
      aidName: "Channel Buoy <1>",
      llnrOrLocalId: "LLNR-100",
      waterway: "Harbor",
      structureType: "Can",
      colorAndDaymark: "Green",
      characteristicOrSignal: "Fl G 4s",
      seasonalDates: "May 1 - Oct 31",
      latestStatus: "off_station",
      latestDistanceM: 12.5,
      latestCheckedAt: "2026-12-09T10:00:00Z",
      ownerContact: "Harbormaster",
    }, "ft");
    expect(html).toContain("Channel Buoy &lt;1&gt;");
    expect(html).toContain("#C8197C");
    expect(html).toContain("Off station");
    expect(html).toContain("12.5 m");
    expect(html).toContain("Harbormaster");
  });
});

// setHarborStrength: the fade of the one map. A town switch changes opacity only.
describe("setHarborStrength", () => {
  const paintOf = (m: FakeMap, id: string) => (m.layers.get(id)?.paint ?? {}) as Record<string, unknown>;

  it("scales every opacity of the layers on the map with setPaintProperty, and removes nothing", () => {
    const m = new FakeMap({});
    renderHarborLayers(asMap(m), harbor("m1"), "#000", { prefix: "t:glou:" });
    const added = [...m.addedLayers];
    setHarborStrength(asMap(m), "t:glou:", OTHER_TOWN_FADE);
    expect(paintOf(m, "t:glou:approved-fill")["fill-opacity"]).toBeCloseTo(0.18 * OTHER_TOWN_FADE);
    expect(paintOf(m, "t:glou:moorings-pt")["circle-opacity"]).toBe(OTHER_TOWN_FADE);
    expect(paintOf(m, "t:glou:moorings-pt")["circle-stroke-opacity"]).toBe(OTHER_TOWN_FADE);
    expect(paintOf(m, "t:glou:moorings-label")["text-opacity"]).toBe(OTHER_TOWN_FADE);
    expect(paintOf(m, "t:glou:mooring-circles-line")["line-opacity"]).toBeCloseTo(0.25 * OTHER_TOWN_FADE);
    setHarborStrength(asMap(m), "t:glou:", 1);
    expect(paintOf(m, "t:glou:approved-fill")["fill-opacity"]).toBeCloseTo(0.18);
    expect(paintOf(m, "t:glou:moorings-pt")["circle-opacity"]).toBe(1);
    expect(m.addedLayers).toEqual(added);
    expect(m.removedLayers).toEqual([]);
  });

  it("changes only the harbor of the prefix, and skips layers that are not on the map", () => {
    const m = new FakeMap({});
    renderHarborLayers(asMap(m), harbor("m1"), "#000", { prefix: "t:a:" });
    renderHarborLayers(asMap(m), harbor("m2"), "#000", { prefix: "t:b:" });
    m.paintSets.length = 0;
    setHarborStrength(asMap(m), "t:a:", 0.3);
    expect(m.paintSets.length).toBeGreaterThan(0);
    expect(m.paintSets.every((x) => x.id.startsWith("t:a:"))).toBe(true);
    expect(m.paintSets.some((x) => x.id.endsWith("depth-raster"))).toBe(false);
  });

  it("draws the rasters of a current prefixed town, under its prefix", () => {
    const m = new FakeMap({});
    const withSurvey = { ...harbor("m1"), settings: { ...harbor("m1").settings, hasDepthSurvey: true } };
    renderHarborLayers(asMap(m), withSurvey, "#000", { prefix: "t:a:", current: true });
    renderHarborLayers(asMap(m), withSurvey, "#000", { prefix: "t:b:" });
    expect(m.getLayer("t:a:depth-raster")).toBeTruthy();
    expect(m.getLayer("t:b:depth-raster")).toBeUndefined();
  });
});

describe("3D waterfront structures layer and popup", () => {
  it("renders structures-3d as a fill-extrusion layer using base/top elevation and kind colors", () => {
    const m = new FakeMap({});
    renderHarborLayers(asMap(m), harbor("m1"), "#000");
    const layer = m.getLayer("structures-3d") as { type?: string; paint?: Record<string, unknown> } | undefined;
    expect(layer?.type).toBe("fill-extrusion");
    expect(layer?.paint?.["fill-extrusion-base"]).toEqual(["coalesce", ["to-number", ["get", "baseElevationM"]], 0]);
    expect(layer?.paint?.["fill-extrusion-height"]).toEqual(["coalesce", ["to-number", ["get", "topElevationM"]], 0]);
    expect(layer?.paint?.["fill-extrusion-opacity"]).toBe(0.92);
    expect(layer?.paint?.["fill-extrusion-vertical-gradient"]).toBe(true);
    expect(JSON.stringify(layer?.paint?.["fill-extrusion-color"])).toContain(STRUCTURE_KIND_COLORS.pier_deck);
    expect(JSON.stringify(layer?.paint?.["fill-extrusion-color"])).toContain(STRUCTURE_KIND_COLORS.building);
  });

  it("formats structurePopupHTML with escaped text, optional group, kind label, and unit elevation", () => {
    const htmlFt = structurePopupHTML(
      {
        name: "Deck <1>",
        structureGroup: "MacMillan & Pier",
        kind: "pier_deck",
        baseElevationM: 1.5,
        topElevationM: 3.0,
      },
      "ft",
    );
    expect(htmlFt).toContain("Deck &lt;1&gt;");
    expect(htmlFt).toContain("MacMillan &amp; Pier");
    expect(htmlFt).toContain(STRUCTURE_KIND_LABELS.pier_deck);
    expect(htmlFt).toContain("4.9 ft to 9.8 ft");

    const htmlM = structurePopupHTML(
      {
        name: "South Float",
        structureGroup: "",
        kind: "floating_dock",
        baseElevationM: 0,
        topElevationM: 0.5,
      },
      "m",
    );
    expect(htmlM).toContain("South Float");
    expect(htmlM).toContain(STRUCTURE_KIND_LABELS.floating_dock);
    expect(htmlM).toContain("0.0 m to 0.5 m");
  });
});

describe("spot polygon layers and setHarbor3D", () => {
  it("renders spot polygons with fill-extrusion, outline, and label layers, and toggles 3D height", () => {
    const m = new FakeMap({});
    renderHarborLayers(asMap(m), harbor("m1"), "#000", { is3D: false });
    const fill = m.getLayer("inventory-unit-areas-fill") as { type: string; minzoom: number; paint: Record<string, unknown> };
    const line = m.getLayer("inventory-unit-areas-line") as { type: string; minzoom: number; paint: Record<string, unknown> };
    const label = m.getLayer("inventory-unit-areas-label") as { type: string; minzoom: number; layout: Record<string, unknown> };

    expect(fill.type).toBe("fill-extrusion");
    expect(fill.minzoom).toBe(15);
    expect(fill.paint["fill-extrusion-color"]).toEqual(["match", ["get", "status"], "open", "#16a34a", "#2563eb"]);
    expect(fill.paint["fill-extrusion-base"]).toBe(0);
    expect(fill.paint["fill-extrusion-height"]).toBe(0);
    expect(fill.paint["fill-extrusion-opacity"]).toBe(0.78);

    expect(line.type).toBe("line");
    expect(line.minzoom).toBe(15);
    expect(line.paint["line-color"]).toEqual(["match", ["get", "status"], "open", "#15803d", "#1d4ed8"]);

    expect(label.type).toBe("symbol");
    expect(label.minzoom).toBe(16);
    expect(label.layout["text-field"]).toEqual(["get", "code"]);

    setHarbor3D(asMap(m), "", true);
    expect((m.getLayer("inventory-unit-areas-fill")!.paint as Record<string, unknown>)["fill-extrusion-height"]).toBe(0.3);
    expect(m.layout.get("inventory-unit-areas-fill")).toBeUndefined();

    setHarbor3D(asMap(m), "", false);
    expect((m.getLayer("inventory-unit-areas-fill")!.paint as Record<string, unknown>)["fill-extrusion-height"]).toBe(0);
  });

  it("draws spot polygons at 0.3m height immediately when created in 3D", () => {
    const m = new FakeMap({});
    renderHarborLayers(asMap(m), harbor("m1"), "#000", { prefix: "t:glou:", is3D: true });
    expect((m.getLayer("t:glou:inventory-unit-areas-fill")!.paint as Record<string, unknown>)["fill-extrusion-height"]).toBe(0.3);
  });
});

describe("permit-areas source, layers, and popup", () => {
  it("builds permit-areas features from permitAreas and escapes permitAreaPopupHTML", () => {
    const m = new FakeMap({});
    renderHarborLayers(asMap(m), harbor("m1"), "#000");
    const fcData = m.getSource("permit-areas")?.data as GeoJSON.FeatureCollection;
    expect(fcData.features.map((f) => ({ type: f.geometry.type, props: f.properties }))).toEqual([
      { type: "Polygon", props: { id: "a1", name: "Winter storage", slug: "winter-storage", typeId: "a1", typeIds: "a1" } },
      { type: "Point", props: { id: "a2", name: "Beach access", slug: "beach-access", typeId: "a2", typeIds: "a2" } },
    ]);
    expect(permitAreaPopupHTML({ name: "Winter <Storage>" })).toContain("Winter &lt;Storage&gt;");
    expect(permitAreaPopupHTML({})).toContain("Permit area");
  });
});

describe("setMooringCircleOverlaps", () => {
  it("marks overlapping neighbor mooring circles and clears them when empty", () => {
    const m = new FakeMap({});
    const data = harbor("m1");
    renderHarborLayers(asMap(m), data, "#0ea5e9");

    setMooringCircleOverlaps(asMap(m), data, ["m1"]);
    const highlighted = m.getSource("mooring-circles")?.data as GeoJSON.FeatureCollection;
    expect(highlighted.features[0]?.properties?.overlap).toBe(true);

    setMooringCircleOverlaps(asMap(m), data, []);
    const cleared = m.getSource("mooring-circles")?.data as GeoJSON.FeatureCollection;
    expect(cleared.features[0]?.properties?.overlap).toBe(false);
  });
});

describe("setObservedPositionLayer", () => {
  it("draws observed point, link line, and optional accuracy ring separately without mutating moorings", () => {
    const m = new FakeMap({});
    const data = harbor("m1");
    renderHarborLayers(asMap(m), data, "#0ea5e9");
    const mooringsBefore = JSON.stringify(m.getSource("moorings")?.data);

    setObservedPositionLayer(asMap(m), {
      id: "chk-1",
      lng: -70.0003,
      lat: 42.0002,
      permittedLng: -70,
      permittedLat: 42,
      offPosition: true,
      distanceM: 28.4,
      toleranceM: 10,
      accuracyM: 2.5,
      source: "gps",
      label: "M-1",
    });

    expect(JSON.stringify(m.getSource("moorings")?.data)).toBe(mooringsBefore);
    const ptSrc = m.getSource(OBSERVED_POSITION_SOURCE)?.data as GeoJSON.FeatureCollection;
    expect(ptSrc.features).toHaveLength(1);
    expect((ptSrc.features[0]?.geometry as GeoJSON.Point).coordinates).toEqual([-70.0003, 42.0002]);
    expect(m.getLayer(OBSERVED_POSITION_POINT_LAYER)?.paint).toMatchObject({
      "circle-stroke-color": "#C8197C",
    });
    expect((m.getSource(OBSERVED_POSITION_LINK_SOURCE)?.data as GeoJSON.FeatureCollection).features).toHaveLength(1);
    expect(m.getLayer(OBSERVED_POSITION_LINK_LAYER)).toBeTruthy();
    expect((m.getSource(OBSERVED_POSITION_ACCURACY_SOURCE)?.data as GeoJSON.FeatureCollection).features).toHaveLength(1);
    expect(m.getLayer(OBSERVED_POSITION_ACCURACY_FILL_LAYER)).toBeTruthy();
    expect(m.getLayer(OBSERVED_POSITION_ACCURACY_LINE_LAYER)).toBeTruthy();

    // Null accuracy clears accuracy ring features while keeping point in Tideline Abyss when on position
    setObservedPositionLayer(asMap(m), {
      id: "chk-2",
      lng: -70.00002,
      lat: 42.00001,
      permittedLng: -70,
      permittedLat: 42,
      offPosition: false,
      distanceM: 2.1,
      toleranceM: 10,
      accuracyM: null,
      source: "survey",
      label: "M-1",
    });
    expect(m.getLayer(OBSERVED_POSITION_POINT_LAYER)?.paint).toMatchObject({
      "circle-stroke-color": "#0D1B1E",
    });
    expect((m.getSource(OBSERVED_POSITION_ACCURACY_SOURCE)?.data as GeoJSON.FeatureCollection).features).toHaveLength(0);

    // Passing null removes observed layers and sources without touching moorings
    setObservedPositionLayer(asMap(m), null);
    expect(m.getLayer(OBSERVED_POSITION_POINT_LAYER)).toBeUndefined();
    expect(m.getSource(OBSERVED_POSITION_SOURCE)).toBeUndefined();
    expect(JSON.stringify(m.getSource("moorings")?.data)).toBe(mooringsBefore);
  });
});

describe("addSonarRaster and removeSonarRaster", () => {
  const beforeCalls = (m: FakeMap) => {
    const calls = new Map<string, string | undefined>();
    const add = m.addLayer.bind(m);
    m.addLayer = ((layer: Record<string, unknown>, before?: string) => {
      calls.set(String(layer.id), before);
      add(layer);
    }) as typeof m.addLayer;
    return calls;
  };

  it("places sonar-raster below depth-raster when depth exists and below approved-fill when depth is absent", () => {
    const withDepth = new FakeMap({});
    const beforeWithDepth = beforeCalls(withDepth);
    renderHarborLayers(asMap(withDepth), harbor("m1"), "#000");
    addSonarRaster(asMap(withDepth), "", 0.5);

    expect(beforeWithDepth.get("sonar-raster")).toBe("depth-raster");
    expect(withDepth.getSource("sonar-tiles")?.spec).toEqual({
      type: "raster",
      tiles: [`${window.location.origin}/provincetown/api/v1/map/sonar-tiles/{z}/{x}/{y}.png`],
      tileSize: 256,
    });
    expect(withDepth.getLayer("sonar-raster")?.paint).toEqual({ "raster-opacity": 0.85 * 0.5 });

    const noDepth = new FakeMap({});
    const beforeNoDepth = beforeCalls(noDepth);
    const dataNoDepth: MapData = { ...harbor("m1"), settings: { ...harbor("m1").settings, hasDepthSurvey: false } };
    renderHarborLayers(asMap(noDepth), dataNoDepth, "#000");
    addSonarRaster(asMap(noDepth));
    expect(beforeNoDepth.get("sonar-raster")).toBe("approved-fill");
  });

  it("supports prefixed towns, is idempotent, and removes layer before source", () => {
    const m = new FakeMap({});
    addSonarRaster(asMap(m), "t:glou:");
    addSonarRaster(asMap(m), "t:glou:");
    expect(m.addedLayers).toEqual(["t:glou:sonar-raster"]);
    expect(m.getSource("t:glou:sonar-tiles")).toBeTruthy();

    removeSonarRaster(asMap(m), "t:glou:");
    expect(m.removedLayers).toEqual(["t:glou:sonar-raster"]);
    expect(m.getLayer("t:glou:sonar-raster")).toBeUndefined();
    expect(m.getSource("t:glou:sonar-tiles")).toBeUndefined();

    // Removing again when absent is a safe no-op.
    removeSonarRaster(asMap(m), "t:glou:");
    expect(m.removedLayers).toEqual(["t:glou:sonar-raster"]);
  });

  it("keeps active sonar on data refresh when hasSonarSurvey stays true, and removes it when false", () => {
    const m = new FakeMap({});
    const data = harbor("m1");
    renderHarborLayers(asMap(m), data, "#000");
    addSonarRaster(asMap(m), "");
    expect(m.getLayer("sonar-raster")).toBeTruthy();

    renderHarborLayers(asMap(m), { ...data }, "#000");
    expect(m.getLayer("sonar-raster")).toBeTruthy();
    expect(m.getSource("sonar-tiles")).toBeTruthy();

    renderHarborLayers(asMap(m), { ...data, settings: { ...data.settings, hasSonarSurvey: false } }, "#000");
    expect(m.getLayer("sonar-raster")).toBeUndefined();
    expect(m.getSource("sonar-tiles")).toBeUndefined();
  });
});

