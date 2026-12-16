import { describe, it, expect, vi, beforeEach } from "vitest";
import type * as maplibregl from "maplibre-gl";
import { saveLayerPref } from "./layerPrefs";
import {
  presentToggleGroups,
  groupDefaultVisible,
  LAYER_TOGGLE_GROUPS,
  newToggleGroups,
  addLayerToggles,
  hasHiddenStatusMoorings,
  mooringStatusFilter,
  MOORING_FILTER_LAYERS,
  permitAreaRows,
  hiddenPermitAreaIds,
  permitAreaLayerFilters,
  applyPermitAreaFilters,
  PERMIT_AREA_POLYGON_FILTER,
  PERMIT_AREA_POINT_FILTER,
  inventoryTypeRows,
  hiddenInventoryTypeIds,
  typeIdsMatchFilter,
  inventoryLayerFilters,
  INVENTORY_GROUP_ZOOM_FILTER,
  applyMooringStatusFilter,
  applyInventoryFilters,
} from "./layerToggles";
import { FakeMap } from "../test/maplibreMock";
import { layerId } from "./layerIds";
import { HIDDEN_MOORING_STATUSES } from "./featureStyles";
import type { MapData } from "./useMapData";

const baseSettings: MapData["settings"] = {
  defaultZoom: 12,
  defaultReservedRadiusM: 15,
  ownershipVisibility: "occupancy_only",
};

function fc(n: number) {
  return { type: "FeatureCollection", features: Array.from({ length: n }, () => ({ type: "Feature", geometry: null, properties: {} })) };
}

describe("presentToggleGroups", () => {
  it("renders no rows when there's no survey data", () => {
    const data: MapData = { settings: baseSettings, restrictedAreas: {}, moorings: {}, mooringFields: {} };
    expect(presentToggleGroups(data)).toEqual([]);
  });

  it("includes the core harbor layers (harbor/restricted/mooring-fields/moorings) when present, in order", () => {
    const data: MapData = {
      settings: baseSettings,
      harbors: fc(2),
      restrictedAreas: fc(1),
      mooringFields: fc(1),
      moorings: fc(5),
    };
    expect(presentToggleGroups(data).map((g) => g.key)).toEqual(["harbor", "restricted", "mooring-fields", "moorings"]);
  });

  it("includes every layer group, in catalog order, when all have data", () => {
    const data: MapData = {
      settings: { ...baseSettings, hasDepthSurvey: true, hasSonarSurvey: true },
      harbors: fc(1), restrictedAreas: fc(1), mooringFields: fc(1), moorings: fc(1),
      patons: fc(1) as unknown as GeoJSON.FeatureCollection,
      structures: fc(1) as unknown as GeoJSON.FeatureCollection,
      eelgrass: fc(1), mooringBlocks: fc(1),
    };
    expect(presentToggleGroups(data).map((g) => g.key)).toEqual([
      "harbor", "restricted", "mooring-fields", "moorings", "patons", "structures", "depth", "sonar", "eelgrass", "mooring-blocks",
    ]);
  });

  it("includes PATONs only when patons is non-empty", () => {
    const empty: MapData = {
      settings: baseSettings, restrictedAreas: {}, moorings: {}, mooringFields: {},
      patons: fc(0) as unknown as GeoJSON.FeatureCollection,
    };
    expect(presentToggleGroups(empty)).toEqual([]);
    const present = presentToggleGroups({ ...empty, patons: fc(2) as unknown as GeoJSON.FeatureCollection });
    expect(present.map((g) => ({ key: g.key, label: g.label, layers: g.layers }))).toEqual([
      { key: "patons", label: "PATONs", layers: ["patons-pt", "patons-label"] },
    ]);
  });

  it("includes Structures only when structures is non-empty", () => {
    const empty: MapData = {
      settings: baseSettings, restrictedAreas: {}, moorings: {}, mooringFields: {},
      structures: fc(0) as unknown as GeoJSON.FeatureCollection,
    };
    expect(presentToggleGroups(empty)).toEqual([]);
    const present = presentToggleGroups({ ...empty, structures: fc(2) as unknown as GeoJSON.FeatureCollection });
    expect(present.map((g) => ({ key: g.key, label: g.label, layers: g.layers }))).toEqual([
      { key: "structures", label: "Structures", layers: ["structures-3d", "structures-line"] },
    ]);
  });

  it("includes Depth only when hasDepthSurvey", () => {
    const data: MapData = { settings: { ...baseSettings, hasDepthSurvey: true }, restrictedAreas: {}, moorings: {}, mooringFields: {} };
    expect(presentToggleGroups(data).map((g) => g.key)).toEqual(["depth"]);
    expect(presentToggleGroups(data)[0].layers).toContain("depth-raster");
  });

  it("includes Sonar only when hasSonarSurvey", () => {
    const data: MapData = { settings: { ...baseSettings, hasSonarSurvey: true }, restrictedAreas: {}, moorings: {}, mooringFields: {} };
    expect(presentToggleGroups(data).map((g) => g.key)).toEqual(["sonar"]);
    expect(presentToggleGroups(data)[0].layers).toContain("sonar-raster");
  });

  it("includes Eelgrass / Mooring blocks only when those feature collections are non-empty", () => {
    const data: MapData = {
      settings: baseSettings,
      restrictedAreas: {}, moorings: {}, mooringFields: {},
      eelgrass: fc(2),
      mooringBlocks: fc(0), // empty → excluded
    };
    const keys = presentToggleGroups(data).map((g) => g.key);
    expect(keys).toEqual(["eelgrass"]);
  });

  it("includes all three when every layer has data", () => {
    const data: MapData = {
      settings: { ...baseSettings, hasDepthSurvey: true },
      restrictedAreas: {}, moorings: {}, mooringFields: {},
      eelgrass: fc(1),
      mooringBlocks: fc(3),
    };
    expect(presentToggleGroups(data).map((g) => g.key)).toEqual(["depth", "eelgrass", "mooring-blocks"]);
  });
});

// A FeatureCollection of moorings with the given statuses.
function moorings(...statuses: string[]): MapData["moorings"] {
  return {
    type: "FeatureCollection",
    features: statuses.map((status) => ({ type: "Feature", geometry: { type: "Point", coordinates: [0, 0] }, properties: { status } })),
  } as MapData["moorings"];
}

describe("hasHiddenStatusMoorings", () => {
  const base = (m: MapData["moorings"]): MapData => ({ settings: baseSettings, restrictedAreas: {}, mooringFields: {}, moorings: m });

  it("is true iff ≥1 expired/removed/derelict mooring is present", () => {
    expect(hasHiddenStatusMoorings(base(moorings("expired")))).toBe(true);
    expect(hasHiddenStatusMoorings(base(moorings("removed")))).toBe(true);
    expect(hasHiddenStatusMoorings(base(moorings("derelict")))).toBe(true);
    expect(hasHiddenStatusMoorings(base(moorings("available", "assigned", "derelict")))).toBe(true);
  });

  it("is false for only visible statuses (incl. expired_reserved, which stays public)", () => {
    expect(hasHiddenStatusMoorings(base(moorings("available", "assigned", "applied_for", "inactive", "expired_reserved")))).toBe(false);
    expect(hasHiddenStatusMoorings(base(moorings()))).toBe(false);
    expect(hasHiddenStatusMoorings(base({} as MapData["moorings"]))).toBe(false);
  });
});

describe("mooringStatusFilter", () => {
  it("excludes the three hidden statuses by default (showHidden=false)", () => {
    const f = mooringStatusFilter(false);
    expect(f).toEqual(["!", ["in", ["get", "status"], ["literal", [...HIDDEN_MOORING_STATUSES]]]]);
    // the literal lists exactly expired/removed/derelict.
    const literal = (f as ["!", ["in", unknown, ["literal", string[]]]])[1][2][1];
    expect(literal).toEqual(["expired", "removed", "derelict"]);
  });

  it("returns null (show all) when showHidden=true", () => {
    expect(mooringStatusFilter(true)).toBeNull();
  });

  it("governs the dot, label, and swing-circle mooring layers", () => {
    expect([...MOORING_FILTER_LAYERS]).toEqual(["moorings-pt", "moorings-label", "mooring-circles-fill", "mooring-circles-line"]);
  });

  it("filters the layers of one prefix only (another town on the root map)", () => {
    const m = new FakeMap({});
    for (const p of ["", "t:glou:"]) for (const n of MOORING_FILTER_LAYERS) m.addLayer({ id: layerId(p, n) });
    applyMooringStatusFilter(m as unknown as maplibregl.Map, false, "t:glou:");
    expect([...m.filters.keys()].sort()).toEqual(MOORING_FILTER_LAYERS.map((n) => layerId("t:glou:", n)).sort());
    applyMooringStatusFilter(m as unknown as maplibregl.Map, false);
    expect(m.filters.get("moorings-pt")).toEqual(mooringStatusFilter(false));
  });
});

describe("permit-area and inventory filters with a prefix", () => {
  it("sets inventory filters on the layers of that prefix only", () => {
    const m = new FakeMap({});
    for (const p of ["", "t:glou:"]) for (const n of ["inventory-groups-pt", "inventory-units-pt"] as const) m.addLayer({ id: layerId(p, n) });
    applyInventoryFilters(m as unknown as maplibregl.Map, ["t1", "t2"], ["t1"], "t:glou:");
    expect([...m.filters.keys()].sort()).toEqual(["t:glou:inventory-groups-pt", "t:glou:inventory-units-pt"]);
    expect(m.filters.get("t:glou:inventory-units-pt")).toEqual(inventoryLayerFilters(["t1", "t2"], ["t1"])["inventory-units-pt"]);
  });

  it("sets permit-area filters on the layers of that prefix only", () => {
    const m = new FakeMap({});
    for (const p of ["", "t:glou:"]) {
      for (const n of ["permit-areas-fill", "permit-areas-line", "permit-areas-pt", "permit-areas-label"] as const) {
        m.addLayer({ id: layerId(p, n) });
      }
    }
    applyPermitAreaFilters(m as unknown as maplibregl.Map, ["a1"], "t:glou:");
    expect([...m.filters.keys()].sort()).toEqual([
      "t:glou:permit-areas-fill",
      "t:glou:permit-areas-label",
      "t:glou:permit-areas-line",
      "t:glou:permit-areas-pt",
    ]);
    expect(m.filters.get("t:glou:permit-areas-fill")).toEqual(permitAreaLayerFilters(["a1"])["permit-areas-fill"]);
    expect(m.filters.get("t:glou:permit-areas-pt")).toEqual(permitAreaLayerFilters(["a1"])["permit-areas-pt"]);
    expect(m.filters.get("t:glou:permit-areas-label")).toEqual(permitAreaLayerFilters(["a1"])["permit-areas-label"]);
  });
});

describe("one row per spatial permit type", () => {
  const types = [
    { id: "t1", name: "Kayak rack", slug: "kayak-rack" },
    { id: "t2", name: "Dinghy rack", slug: "dinghy-rack" },
  ];
  const areas = [
    { id: "a1", name: "Winter storage", slug: "winter-storage", areaGeom: { type: "Polygon", coordinates: [] } },
    { id: "a2", name: "Beach access", slug: "beach-access", areaGeom: { type: "Point", coordinates: [-70.18, 42.05] } },
  ];
  const data = (t = types): MapData => ({
    settings: baseSettings,
    restrictedAreas: {},
    moorings: fc(1),
    mooringFields: {},
    inventoryGroups: fc(1),
    inventoryTypes: t,
    permitAreas: areas,
  });

  it("makes a row per inventory permit type and per area permit type, keyed permit-type:<id>", () => {
    expect(inventoryTypeRows(data())).toEqual([
      { key: "permit-type:t1", id: "t1", label: "Kayak rack" },
      { key: "permit-type:t2", id: "t2", label: "Dinghy rack" },
    ]);
    expect(inventoryTypeRows({ ...data(), inventoryTypes: undefined })).toEqual([]);
    expect(permitAreaRows(data())).toEqual([
      { key: "permit-type:a1", id: "a1", label: "Winter storage", swatch: { kind: "fill", color: "#7c3aed" } },
      { key: "permit-type:a2", id: "a2", label: "Beach access", swatch: { kind: "dot", color: "#7c3aed" } },
    ]);
    expect(permitAreaRows({ ...data(), permitAreas: undefined })).toEqual([]);
  });

  it("no longer has a single Available group and defaults Sonar to off", () => {
    expect(LAYER_TOGGLE_GROUPS.map((g) => g.key)).not.toContain("available");
    expect(presentToggleGroups(data()).map((g) => g.key)).toEqual(["moorings"]);
    for (const g of LAYER_TOGGLE_GROUPS) {
      const expected = g.key !== "sonar";
      expect(groupDefaultVisible(g, true)).toBe(expected);
      expect(groupDefaultVisible(g, false)).toBe(expected);
    }
  });

  it("hides only permit types with a saved choice to hide them", () => {
    expect(hiddenInventoryTypeIds(types, {})).toEqual([]);
    expect(hiddenInventoryTypeIds(types, { "permit-type:t2": false, "permit-type:t1": true })).toEqual(["t2"]);
    expect(hiddenInventoryTypeIds(undefined, { "permit-type:t2": false })).toEqual([]);
    expect(hiddenPermitAreaIds(areas, {})).toEqual([]);
    expect(hiddenPermitAreaIds(areas, { "permit-type:a1": false, "permit-type:a2": true })).toEqual(["a1"]);
    expect(hiddenPermitAreaIds(undefined, { "permit-type:a1": false })).toEqual([]);
  });

  it("filters inventory layers by visible typeIds so shared items stay visible while another selling type stays on", () => {
    const none = inventoryLayerFilters(["t1", "t2"], []);
    expect(none["inventory-groups-pt"]).toEqual(INVENTORY_GROUP_ZOOM_FILTER);
    expect(none["inventory-groups-label"]).toEqual(INVENTORY_GROUP_ZOOM_FILTER);
    expect(none["inventory-units-pt"]).toBeNull();
    expect(none["inventory-units-label"]).toBeNull();
    expect(none["inventory-unit-areas-fill"]).toBeNull();
    expect(none["inventory-unit-areas-line"]).toBeNull();
    expect(none["inventory-unit-areas-label"]).toBeNull();

    // Hide t1, keep t2 on -> matches features whose comma-wrapped typeIds contains ,t2,
    const onlyT2 = typeIdsMatchFilter(["t2"]);
    expect(onlyT2).toEqual(["in", ",t2,", ["concat", ",", ["coalesce", ["get", "typeIds"], ""], ","]]);
    const oneHidden = inventoryLayerFilters(["t1", "t2"], ["t1"]);
    expect(oneHidden["inventory-groups-pt"]).toEqual(["all", INVENTORY_GROUP_ZOOM_FILTER, onlyT2]);
    expect(oneHidden["inventory-units-pt"]).toEqual(onlyT2);
    expect(oneHidden["inventory-units-label"]).toEqual(onlyT2);
    expect(oneHidden["inventory-unit-areas-fill"]).toEqual(onlyT2);
    expect(oneHidden["inventory-unit-areas-line"]).toEqual(onlyT2);
    expect(oneHidden["inventory-unit-areas-label"]).toEqual(onlyT2);

    // Three types, one hidden -> matches any of the two remaining visible types
    const twoVisible = typeIdsMatchFilter(["t2", "t3"]);
    expect(twoVisible).toEqual([
      "any",
      ["in", ",t2,", ["concat", ",", ["coalesce", ["get", "typeIds"], ""], ","]],
      ["in", ",t3,", ["concat", ",", ["coalesce", ["get", "typeIds"], ""], ","]],
    ]);

    // All types hidden -> hides everything
    const allHidden = inventoryLayerFilters(["t1", "t2"], ["t1", "t2"]);
    expect(allHidden["inventory-units-pt"]).toEqual(["==", ["get", "id"], "__none__"]);
    expect(allHidden["inventory-groups-pt"]).toEqual(["all", INVENTORY_GROUP_ZOOM_FILTER, ["==", ["get", "id"], "__none__"]]);
  });

  it("filters permit-area layers by geometry type and hidden typeId", () => {
    const none = permitAreaLayerFilters([]);
    expect(none["permit-areas-fill"]).toEqual(PERMIT_AREA_POLYGON_FILTER);
    expect(none["permit-areas-line"]).toEqual(PERMIT_AREA_POLYGON_FILTER);
    expect(none["permit-areas-pt"]).toEqual(PERMIT_AREA_POINT_FILTER);
    expect(none["permit-areas-label"]).toBeNull();

    const hidden = ["!", ["in", ["get", "typeId"], ["literal", ["a1"]]]];
    const some = permitAreaLayerFilters(["a1"]);
    expect(some["permit-areas-fill"]).toEqual(["all", PERMIT_AREA_POLYGON_FILTER, hidden]);
    expect(some["permit-areas-line"]).toEqual(["all", PERMIT_AREA_POLYGON_FILTER, hidden]);
    expect(some["permit-areas-pt"]).toEqual(["all", PERMIT_AREA_POINT_FILTER, hidden]);
    expect(some["permit-areas-label"]).toEqual(hidden);
  });
});

describe("rows added after the map loads", () => {
  const types = [
    { id: "t1", name: "Kayak rack", slug: "kayak-rack" },
    { id: "t2", name: "Dinghy rack", slug: "dinghy-rack" },
  ];
  const areas = [
    { id: "a1", name: "Winter storage", slug: "winter-storage", areaGeom: { type: "Polygon", coordinates: [] } },
  ];
  const data = (n: number): MapData => ({ settings: baseSettings, restrictedAreas: {}, moorings: fc(1), mooringFields: {}, inventoryGroups: fc(n) });

  it("newToggleGroups lists only groups with data and no row yet", () => {
    expect(newToggleGroups(data(0), new Set()).map((g) => g.key)).toEqual(["moorings"]);
    expect(newToggleGroups(data(2), new Set(["moorings"]))).toEqual([]);
  });

  function fakeMap() {
    const controls: HTMLElement[] = [];
    const setLayoutProperty = vi.fn();
    const setFilter = vi.fn();
    const map = {
      getLayer: () => ({}),
      setLayoutProperty,
      setFilter,
      addControl: vi.fn((c: { onAdd: () => HTMLElement }) => controls.push(c.onAdd())),
    } as unknown as maplibregl.Map;
    return { map, controls, setLayoutProperty, setFilter };
  }
  const labels = (root: HTMLElement) => Array.from(root.querySelectorAll("label")).map((l) => l.textContent);
  const box = (root: HTMLElement, label: string) =>
    Array.from(root.querySelectorAll("label")).find((l) => l.textContent === label)!.querySelector("input") as HTMLInputElement;
  const lastFilter = (setFilter: ReturnType<typeof vi.fn>, id: string) => setFilter.mock.calls.filter((c) => c[0] === id).at(-1)?.[1];

  beforeEach(() => localStorage.clear());

  it("refresh adds a row per spatial permit type in place of Available, on by default", () => {
    const { map, controls, setFilter } = fakeMap();
    const all: MapData = { ...data(0), harbors: fc(1), eelgrass: fc(1), permitAreas: areas };
    const toggles = addLayerToggles(map, { data: all, admin: true });
    expect(labels(controls[0])).toEqual(["Harbor", "Moorings", "Winter storage", "Eelgrass"]);
    toggles.refresh({ ...all, inventoryGroups: fc(1), inventoryTypes: types }, true);
    toggles.refresh({ ...all, inventoryGroups: fc(1), inventoryTypes: types }, true); // a second refresh adds nothing
    expect(labels(controls[0])).toEqual(["Harbor", "Moorings", "Winter storage", "Kayak rack", "Dinghy rack", "Eelgrass"]);
    expect(box(controls[0], "Winter storage").checked).toBe(true);
    expect(box(controls[0], "Kayak rack").checked).toBe(true);
    expect(box(controls[0], "Dinghy rack").checked).toBe(true);
    expect(lastFilter(setFilter, layerId("", "inventory-units-pt"))).toBeNull();
    expect(lastFilter(setFilter, layerId("", "inventory-groups-pt"))).toEqual(INVENTORY_GROUP_ZOOM_FILTER);
    expect(map.addControl).toHaveBeenCalledTimes(1);
  });

  it("turning one inventory permit type off keeps shared items visible via remaining typeIds and saves the choice", () => {
    const { map, controls, setFilter } = fakeMap();
    addLayerToggles(map, { data: { ...data(1), inventoryTypes: types } });
    const cb = box(controls[0], "Dinghy rack");
    cb.checked = false;
    cb.dispatchEvent(new Event("change"));
    const onlyT1 = typeIdsMatchFilter(["t1"]);
    expect(lastFilter(setFilter, layerId("", "inventory-units-pt"))).toEqual(onlyT1);
    expect(lastFilter(setFilter, layerId("", "inventory-groups-pt"))).toEqual(["all", INVENTORY_GROUP_ZOOM_FILTER, onlyT1]);
    expect(JSON.parse(localStorage.getItem("harbor.mapLayerVisibility:provincetown")!)).toEqual({ "permit-type:t2": false });

    // Turning off the remaining permit type hides all inventory features.
    const cb1 = box(controls[0], "Kayak rack");
    cb1.checked = false;
    cb1.dispatchEvent(new Event("change"));
    expect(lastFilter(setFilter, layerId("", "inventory-units-pt"))).toEqual(["==", ["get", "id"], "__none__"]);
  });

  it("turning an area permit type off filters permit-areas layers and saves the choice", () => {
    const { map, controls, setFilter } = fakeMap();
    addLayerToggles(map, { data: { ...data(0), permitAreas: areas } });
    const cb = box(controls[0], "Winter storage");
    cb.checked = false;
    cb.dispatchEvent(new Event("change"));
    const expected = permitAreaLayerFilters(["a1"]);
    expect(lastFilter(setFilter, layerId("", "permit-areas-fill"))).toEqual(expected["permit-areas-fill"]);
    expect(lastFilter(setFilter, layerId("", "permit-areas-line"))).toEqual(expected["permit-areas-line"]);
    expect(lastFilter(setFilter, layerId("", "permit-areas-pt"))).toEqual(expected["permit-areas-pt"]);
    expect(lastFilter(setFilter, layerId("", "permit-areas-label"))).toEqual(expected["permit-areas-label"]);
    expect(JSON.parse(localStorage.getItem("harbor.mapLayerVisibility:provincetown")!)).toEqual({ "permit-type:a1": false });
  });

  it("a saved choice to hide a permit type wins over the default", () => {
    saveLayerPref("permit-type:t1", false);
    saveLayerPref("permit-type:a1", false);
    const { map, controls, setFilter } = fakeMap();
    addLayerToggles(map, { data: { ...data(1), inventoryTypes: types, permitAreas: areas }, admin: true });
    expect(box(controls[0], "Winter storage").checked).toBe(false);
    expect(box(controls[0], "Kayak rack").checked).toBe(false);
    expect(box(controls[0], "Dinghy rack").checked).toBe(true);
    expect(lastFilter(setFilter, layerId("", "inventory-units-pt"))).toEqual(typeIdsMatchFilter(["t2"]));
    expect(lastFilter(setFilter, layerId("", "permit-areas-fill"))).toEqual(permitAreaLayerFilters(["a1"])["permit-areas-fill"]);
  });

  it("mounts the panel only once it has a row, and a permit-type row starts on for the public", () => {
    const { map, controls } = fakeMap();
    const empty: MapData = { settings: baseSettings, restrictedAreas: {}, moorings: {}, mooringFields: {} };
    const toggles = addLayerToggles(map, { data: empty });
    expect(map.addControl).not.toHaveBeenCalled();
    toggles.refresh({ ...empty, inventoryGroups: fc(1), inventoryTypes: [types[0]] }, false);
    expect(map.addControl).toHaveBeenCalledTimes(1);
    expect(labels(controls[0])).toEqual(["Kayak rack"]);
    expect((controls[0].querySelector("input") as HTMLInputElement).checked).toBe(true);
  });

  it("keeps expired, removed, and derelict moorings visible by default and filters only when unchecked", () => {
    const { map, controls, setFilter } = fakeMap();
    const withExpired: MapData = {
      settings: baseSettings,
      restrictedAreas: {},
      mooringFields: {},
      moorings: moorings("available", "expired", "removed", "derelict"),
    };
    addLayerToggles(map, { data: withExpired });
    // Nothing hidden on mount.
    expect(setFilter).not.toHaveBeenCalled();
    const cb = box(controls[0], "Show expired & derelict");
    expect(cb.checked).toBe(true);

    cb.checked = false;
    cb.dispatchEvent(new Event("change"));
    expect(lastFilter(setFilter, layerId("", "moorings-pt"))).toEqual(mooringStatusFilter(false));

    cb.checked = true;
    cb.dispatchEvent(new Event("change"));
    expect(lastFilter(setFilter, layerId("", "moorings-pt"))).toBeNull();
  });
});

describe("Sonar toggle lazy loading", () => {
  const sonarData = (extra?: Partial<MapData["settings"]>): MapData => ({
    settings: { ...baseSettings, hasDepthSurvey: true, hasSonarSurvey: true, ...extra },
    restrictedAreas: {},
    moorings: {},
    mooringFields: {},
  });

  const panelControls = (m: FakeMap) => m.controls[0].element!;
  const checkbox = (root: HTMLElement, label: string) =>
    Array.from(root.querySelectorAll("label")).find((l) => l.textContent === label)!.querySelector("input") as HTMLInputElement;

  beforeEach(() => localStorage.clear());

  it("starts off without adding sonar-tiles or sonar-raster, even with stale localStorage", () => {
    saveLayerPref("sonar", true);
    const m = new FakeMap({});
    m.addSource("depth-tiles", {});
    m.addLayer({ id: "depth-raster", type: "raster", source: "depth-tiles" });

    addLayerToggles(m as unknown as maplibregl.Map, { data: sonarData() });

    const root = panelControls(m);
    const depthCb = checkbox(root, "Depth");
    const sonarCb = checkbox(root, "Sonar");
    expect(depthCb.checked).toBe(true);
    expect(sonarCb.checked).toBe(false);
    expect(m.getSource("sonar-tiles")).toBeUndefined();
    expect(m.getLayer("sonar-raster")).toBeUndefined();
    expect(m.getLayer("depth-raster")).toBeTruthy();
  });

  it("adds sonar-tiles and sonar-raster when turned on, removes both when turned off, and never persists sonar", () => {
    const m = new FakeMap({});
    m.addSource("t:glou:depth-tiles", {});
    m.addLayer({ id: "t:glou:depth-raster", type: "raster", source: "t:glou:depth-tiles" });

    addLayerToggles(m as unknown as maplibregl.Map, { data: sonarData(), prefix: "t:glou:" });

    const root = panelControls(m);
    const depthCb = checkbox(root, "Depth");
    const sonarCb = checkbox(root, "Sonar");

    // Turn Sonar on -> adds source and layer under the active prefix, without writing localStorage.
    sonarCb.checked = true;
    sonarCb.dispatchEvent(new Event("change"));
    expect(m.getSource("t:glou:sonar-tiles")?.spec).toEqual({
      type: "raster",
      tiles: [`${window.location.origin}/provincetown/api/v1/map/sonar-tiles/{z}/{x}/{y}.png`],
      tileSize: 256,
    });
    expect(m.getLayer("t:glou:sonar-raster")).toBeTruthy();
    expect(localStorage.getItem("harbor.mapLayerVisibility:provincetown")).toBeNull();

    // Depth keeps persisting to localStorage independently.
    depthCb.checked = false;
    depthCb.dispatchEvent(new Event("change"));
    expect(m.layout.get("t:glou:depth-raster")).toEqual({ visibility: "none" });
    expect(JSON.parse(localStorage.getItem("harbor.mapLayerVisibility:provincetown")!)).toEqual({ depth: false });

    // Turn Sonar off -> removes layer and source immediately; Depth preference stays intact.
    sonarCb.checked = false;
    sonarCb.dispatchEvent(new Event("change"));
    expect(m.getLayer("t:glou:sonar-raster")).toBeUndefined();
    expect(m.getSource("t:glou:sonar-tiles")).toBeUndefined();
    expect(JSON.parse(localStorage.getItem("harbor.mapLayerVisibility:provincetown")!)).toEqual({ depth: false });
  });

  it("unchecks Sonar and removes its source and layer if refresh reports hasSonarSurvey false", () => {
    const m = new FakeMap({});
    const toggles = addLayerToggles(m as unknown as maplibregl.Map, { data: sonarData() });
    const sonarCb = checkbox(panelControls(m), "Sonar");

    sonarCb.checked = true;
    sonarCb.dispatchEvent(new Event("change"));
    expect(m.getLayer("sonar-raster")).toBeTruthy();
    expect(m.getSource("sonar-tiles")).toBeTruthy();

    toggles.refresh(sonarData({ hasSonarSurvey: false }));
    expect(sonarCb.checked).toBe(false);
    expect(m.getLayer("sonar-raster")).toBeUndefined();
    expect(m.getSource("sonar-tiles")).toBeUndefined();
  });
});

