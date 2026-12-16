import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { http, HttpResponse } from "msw";
import { render, screen, waitFor, act, within, fireEvent } from "@testing-library/react";
import type { MapData } from "./useMapData";
import { server } from "../test/server";

// MapLibre can't render in jsdom (convention #17 carve-out). The shared fake map fires "load" at
// once and records what HarborMap drew: controls, sources, layers, markers and pop-ups. The
// actual tile rendering is the carve-out.
vi.mock("maplibre-gl", async () => (await import("../test/maplibreMock")).maplibreModule);

import { HarborMap } from "./HarborMap";
import { chartStyle } from "./basemap";
import { TIDELINE_COLORS } from "../tideline/tokens";
import { layerId, OBSERVED_POSITION_POINT_LAYER, OBSERVED_POSITION_SOURCE } from "./harborLayers";
import { mooringStatusFilter } from "./layerToggles";
import { DepthLegend, DepthReadout } from "./DepthOverlays";
import { useBottomSheetInset } from "../lib/cornerInset";
import { mapMock, FakeAttributionControl, FakeNavigationControl } from "../test/maplibreMock";
import { OTHER_TOWN_FADE, TIDELINE_TOWN_OUTLINES } from "./featureStyles";

// The DOM elements of the controls the last map added (the layer panel is one of them).
const controlEls = () => mapMock.last().controls.map((c) => c.element).filter((e): e is HTMLElement => e != null);
const layerPanel = () => controlEls().find((el) => el.querySelector('[aria-label="Show map layers"]'));
// The open panel (its header hides it); display "none" while folded to the icon button.
const panelCard = () => layerPanel()!.querySelector('[aria-label="Hide map layers"]')!.parentElement as HTMLElement;

const baseSettings: MapData["settings"] = {
  defaultZoom: 12,
  defaultReservedRadiusM: 15,
  ownershipVisibility: "occupancy_only",
};

const emptyFC = { type: "FeatureCollection", features: [] };
function withSurvey(extra?: Partial<MapData["settings"]>): MapData {
  return {
    settings: { ...baseSettings, hasDepthSurvey: true, depthRange: { minM: 0.8, maxM: 12.3 }, ...extra },
    restrictedAreas: emptyFC, moorings: emptyFC, mooringFields: emptyFC,
  };
}
const noSurvey: MapData = { settings: baseSettings, restrictedAreas: emptyFC, moorings: emptyFC, mooringFields: emptyFC };

// The base map control: one icon button and its menu (map/basemap.ts).
const baseMapControl = () => controlEls().find((el) => el.querySelector('[role="menu"][aria-label="Base map"]'))!;
const baseMapButton = () => within(baseMapControl()).getByRole("button", { name: "Choose a base map" });
const baseMapMenu = () => baseMapControl().querySelector<HTMLElement>('[role="menu"]')!;
const baseMapItems = () => [...baseMapMenu().querySelectorAll<HTMLElement>('[role="menuitemradio"]')];
const chosenBaseMap = () => baseMapItems().find((i) => i.getAttribute("aria-checked") === "true")?.dataset.basemap;
const chooseBaseMap = (id: string) => {
  fireEvent.click(baseMapButton());
  fireEvent.click(baseMapItems().find((i) => i.dataset.basemap === id)!);
};

// The layer panel saves each choice per browser; start every test from nothing saved.
beforeEach(() => {
  mapMock.reset();
  localStorage.clear();
});

describe("HarborMap base maps", () => {
  it("tells MapLibre where its worker file is", () => {
    // MapLibre 6 otherwise looks for the worker next to its own module, which Vite bundles
    // away: the server answered with the app's HTML and no map drew its layers.
    expect(mapMock.workerUrl).toMatch(/maplibre-gl-worker.*\.mjs/);
  });

  it("offers only Streets and Satellite on full, panel, thumb and location-only maps", () => {
    for (const size of ["full", "panel", "thumb"] as const) {
      const { unmount } = render(<HarborMap size={size} data={noSurvey} brand="#0f172a" />);
      expect(baseMapItems().map((item) => item.textContent)).toEqual([
        "Streets · OpenStreetMap", "Satellite · Esri",
      ]);
      unmount();
    }
    render(<HarborMap size="panel" layers="none" brand="#0f172a" start={{ center: [-70, 42], zoom: 10 }} />);
    expect(baseMapItems().map((item) => item.textContent)).toEqual([
      "Streets · OpenStreetMap", "Satellite · Esri",
    ]);
  });

  it("centers the base map toggle icon with selector specificity above MapLibre", () => {
    const indexCss = readFileSync(resolve(import.meta.dirname, "../index.css"), "utf8");
    const rule = indexCss.match(/\.maplibregl-ctrl-group\s+button\.map-basemap-toggle\s*\{[^}]*\}/)?.[0];
    expect(rule).toBeDefined();
    expect(rule).toContain("display: flex;");
    expect(rule).toContain("align-items: center;");
    expect(rule).toContain("justify-content: center;");
  });

  it("loads the depth tiles from the town's API", () => {
    render(<HarborMap size="full" data={withSurvey()} brand="#0f172a" />);
    const spec = mapMock.last().getSource(layerId("", "depth-tiles"))?.spec as { tiles?: string[] } | undefined;
    expect(spec?.tiles).toEqual([`${window.location.origin}/provincetown/api/v1/map/depth-tiles/{z}/{x}/{y}.png`]);
  });

  it("switches imagery without rebuilding the map, moving the view or hiding harbor layers and the pin", () => {
    render(<HarborMap size="full" data={withSurvey()} brand="#0f172a" pin={{ lng: -70, lat: 42 }} />);
    const map = mapMock.last();
    const center = map.getCenter();
    const zoom = map.getZoom();
    const pin = mapMock.markers[0];
    const moorings = map.getLayer(layerId("", "moorings-pt"));
    const depth = map.getLayer(layerId("", "depth-raster"));
    for (const selected of ["satellite", "osm"]) {
      chooseBaseMap(selected);
      expect(map.layout.get("satellite")?.visibility).toBe(selected === "satellite" ? "visible" : "none");
      expect(map.getLayer(layerId("", "moorings-pt"))).toBe(moorings);
      expect(map.getLayer(layerId("", "depth-raster"))).toBe(depth);
      expect(mapMock.markers[0]).toBe(pin);
      expect(map.getCenter()).toEqual(center);
      expect(map.getZoom()).toBe(zoom);
    }
    expect(mapMock.maps).toHaveLength(1);
    // OSM remains underneath imagery as a fallback beyond coverage.
    expect(map.layout.get("osm")?.visibility).not.toBe("none");
  });

  it("restores the selected base map when another map mounts", () => {
    const { unmount } = render(<HarborMap size="panel" data={noSurvey} brand="#0f172a" />);
    chooseBaseMap("satellite");
    unmount();
    render(<HarborMap size="panel" data={noSurvey} brand="#0f172a" />);
    expect(chosenBaseMap()).toBe("satellite");
    expect(mapMock.last().layout.get("satellite")?.visibility).toBe("visible");
  });

  it("shows the base maps as one icon button with a menu, on every screen size", () => {
    render(<HarborMap size="full" data={noSurvey} brand="#0f172a" />);
    const open = baseMapButton();
    // Folded: only the button shows, and there is no card and no select.
    expect(baseMapMenu().hidden).toBe(true);
    expect(open).toHaveAttribute("aria-expanded", "false");
    expect(baseMapControl().querySelector("select")).toBeNull();
    fireEvent.click(open);
    expect(baseMapMenu().hidden).toBe(false);
    expect(open).toHaveAttribute("aria-expanded", "true");
    expect(chosenBaseMap()).toBe("osm");
    // A choice changes the base map and closes the menu.
    fireEvent.click(baseMapItems().find((i) => i.dataset.basemap === "satellite")!);
    expect(mapMock.last().layout.get("satellite")?.visibility).toBe("visible");
    expect(chosenBaseMap()).toBe("satellite");
    expect(baseMapMenu().hidden).toBe(true);
    expect(open).toHaveAttribute("aria-expanded", "false");
  });

  it("closes the base map menu with Escape, a second click and a click outside", () => {
    render(<HarborMap size="full" data={noSurvey} brand="#0f172a" />);
    fireEvent.click(baseMapButton());
    fireEvent.keyDown(baseMapMenu(), { key: "Escape" });
    expect(baseMapMenu().hidden).toBe(true);
    fireEvent.click(baseMapButton());
    fireEvent.click(baseMapButton());
    expect(baseMapMenu().hidden).toBe(true);
    fireEvent.click(baseMapButton());
    fireEvent.pointerDown(document.body);
    expect(baseMapMenu().hidden).toBe(true);
    expect(mapMock.last().layout.get("satellite")?.visibility).toBe("none");
  });

  it("uses Streets when the saved base map is unknown", () => {
    localStorage.setItem("harbor-basemap", "retired-provider");
    render(<HarborMap size="panel" data={noSurvey} brand="#0f172a" />);
    expect(chosenBaseMap()).toBe("osm");
  });

  it("can select imagery when browser storage is unavailable", () => {
    const read = vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => { throw new Error("Storage disabled"); });
    const write = vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => { throw new Error("Storage disabled"); });
    try {
      render(<HarborMap size="panel" data={noSurvey} brand="#0f172a" />);
      chooseBaseMap("satellite");
      expect(chosenBaseMap()).toBe("satellite");
      expect(mapMock.last().layout.get("satellite")?.visibility).toBe("visible");
    } finally {
      read.mockRestore();
      write.mockRestore();
    }
  });
});

describe("HarborMap baseStyle='chart'", () => {
  const towns: GeoJSON.FeatureCollection = {
    type: "FeatureCollection",
    features: [
      {
        type: "Feature",
        geometry: { type: "Point", coordinates: [-70.2, 42.05] },
        properties: { geoid: "2500155500", name: "Provincetown", state: "MA", slug: "provincetown", color: "#0369a1" },
      },
    ],
  };

  it("registers pmtiles and loads chartStyle with Tideline palette layers and graticule", () => {
    render(<HarborMap size="full" baseStyle="chart" data={withSurvey({ hasSonarSurvey: true })} brand="#0f172a" />);
    const map = mapMock.last();

    expect(mapMock.protocols.has("pmtiles")).toBe(true);
    expect(typeof mapMock.protocols.get("pmtiles")).toBe("function");
    expect(map.options.style).toBe(chartStyle);
    expect(map.getSource("protomaps")).toBeTruthy();
    expect(map.getSource("shoals")).toBeTruthy();
    expect(map.getSource("noaa")).toBeTruthy();
    expect(map.getSource("graticule")).toBeTruthy();

    expect((map.getLayer("chart-background")?.paint as Record<string, unknown>)["background-color"]).toBe(TIDELINE_COLORS.deep);
    expect((map.getLayer("chart-shoals")?.paint as Record<string, unknown>)["fill-color"]).toBe(TIDELINE_COLORS.shoal);
    expect((map.getLayer("chart-shoals") as { maxzoom?: number }).maxzoom).toBe(10);
    expect((map.getLayer("chart-noaa-depare") as { minzoom?: number }).minzoom).toBe(10);
    expect((map.getLayer("chart-noaa-depcnt-line") as { minzoom?: number }).minzoom).toBe(12);
    expect((map.getLayer("chart-noaa-depcnt-labels") as { minzoom?: number }).minzoom).toBe(12);
    expect((map.getLayer("chart-noaa-soundings") as { minzoom?: number }).minzoom).toBe(14);
    expect((map.getLayer("chart-noaa-seabed") as { minzoom?: number }).minzoom).toBe(15);
    expect((map.getLayer("chart-noaa-drgare-fill") as { minzoom?: number }).minzoom).toBe(10);
    expect((map.getLayer("chart-noaa-sndwav-line") as { minzoom?: number }).minzoom).toBe(12);
    expect((map.getLayer("chart-land")?.paint as Record<string, unknown>)["fill-color"]).toBe(TIDELINE_COLORS.land);
    expect((map.getLayer("chart-graticule-lines")?.paint as Record<string, unknown>)["line-color"]).toBe(TIDELINE_COLORS.line);
    expect((map.getLayer("chart-graticule-labels")?.paint as Record<string, unknown>)["text-color"]).toBe(TIDELINE_COLORS.muted);
    expect((map.getLayer("chart-place-labels")?.paint as Record<string, unknown>)["text-color"]).toBe(TIDELINE_COLORS.slate);
    expect(map.getLayer("chart-shoreline")).toBeTruthy();
    expect(map.getLayer("chart-water-inland")).toBeTruthy();
    // Deep water stays near white: the inland water tint must not cover the ocean.
    expect(chartStyle.layers.find((l) => l.id === "chart-water-inland")).toMatchObject({
      filter: ["!=", ["get", "kind"], "ocean"],
    });
    expect(map.getLayer("chart-water-labels")).toBeTruthy();

    expect(chosenBaseMap()).toBe("chart");
    for (const id of ["osm", "satellite"]) {
      expect(map.layout.get(id)?.visibility).toBe("none");
    }
  });

  it("renders NOAA chart labels in feet by default and switches to meters for metric towns", () => {
    const { rerender, unmount } = render(
      <HarborMap size="full" layers="none" baseStyle="chart" brand="#0f172a" start={{ center: [-70.5, 42.3], zoom: 12 }} />,
    );
    const map = mapMock.last();
    const initialSounding = (map.getLayer("chart-noaa-soundings")?.layout as Record<string, unknown>)["text-field"];
    expect(JSON.stringify(initialSounding)).toContain("3.28084");

    rerender(
      <HarborMap
        size="full"
        baseStyle="chart"
        data={withSurvey({ depthUnit: "m" })}
        brand="#0f172a"
      />,
    );
    const updatedSounding = map.layout.get("chart-noaa-soundings")?.["text-field"];
    const updatedContour = map.layout.get("chart-noaa-depcnt-labels")?.["text-field"];
    expect(JSON.stringify(updatedSounding)).not.toContain("3.28084");
    expect(JSON.stringify(updatedContour)).toContain('" m"');
    unmount();

    mapMock.reset();
    render(
      <HarborMap
        size="full"
        baseStyle="chart"
        data={withSurvey({ depthUnit: "m" })}
        brand="#0f172a"
      />,
    );
    const metricMap = mapMock.last();
    const metricSounding = (metricMap.getLayer("chart-noaa-soundings")?.layout as Record<string, unknown>)["text-field"];
    expect(JSON.stringify(metricSounding)).not.toContain("3.28084");
  });

  it("updates the graticule source on moveend", () => {
    render(<HarborMap size="full" layers="none" baseStyle="chart" brand="#0f172a" start={{ center: [-70.5, 42.3], zoom: 7 }} />);
    const map = mapMock.last();

    const initialLabels = ((map.getSource("graticule")?.data as GeoJSON.FeatureCollection).features)
      .filter((f) => f.properties?.kind === "label")
      .map((f) => String(f.properties?.label));
    expect(initialLabels.some((l) => l.includes("′"))).toBe(false);

    act(() => {
      map.jumpTo({ center: [-70.18, 42.05], zoom: 12 });
      map.fire("moveend");
    });

    const zoomedLabels = ((map.getSource("graticule")?.data as GeoJSON.FeatureCollection).features)
      .filter((f) => f.properties?.kind === "label")
      .map((f) => String(f.properties?.label));
    expect(zoomedLabels.length).toBeGreaterThan(0);
    expect(zoomedLabels.some((l) => l.includes("′"))).toBe(true);
  });

  it("toggles across all 3 base maps while preserving depth-raster, sonar-raster, towns-fill, and moorings-pt", () => {
    render(<HarborMap size="full" baseStyle="chart" data={withSurvey({ hasSonarSurvey: true })} brand="#0f172a" towns={towns} />);
    const map = mapMock.last();

    expect(baseMapItems().map((item) => item.textContent)).toEqual([
      "Nautical chart",
      "Streets · OpenStreetMap",
      "Satellite · Esri",
    ]);

    const depth = map.getLayer(layerId("", "depth-raster"));
    const townsFill = map.getLayer("towns-fill");
    const moorings = map.getLayer(layerId("", "moorings-pt"));
    expect(depth).toBeTruthy();
    expect(map.getLayer(layerId("", "sonar-raster"))).toBeUndefined();
    expect(map.getSource(layerId("", "sonar-tiles"))).toBeUndefined();
    expect(townsFill).toBeTruthy();
    expect(moorings).toBeTruthy();

    // Turning Sonar on adds sonar-raster above the basemap layers.
    const sonarCb = [...panelCard().querySelectorAll("label")].find((l) => l.textContent === "Sonar")!.querySelector("input") as HTMLInputElement;
    expect(sonarCb.checked).toBe(false);
    act(() => {
      sonarCb.checked = true;
      sonarCb.dispatchEvent(new Event("change"));
    });
    const sonar = map.getLayer(layerId("", "sonar-raster"));
    expect(sonar).toBeTruthy();

    // Raster toggle layers sit underneath towns and harbor overlays.
    expect(map.addedLayers.indexOf("osm")).toBeLessThan(map.addedLayers.indexOf("towns-fill"));
    expect(map.addedLayers.indexOf("satellite")).toBeLessThan(map.addedLayers.indexOf(layerId("", "sonar-raster")));
    expect(map.addedLayers.indexOf("satellite")).toBeLessThan(map.addedLayers.indexOf(layerId("", "depth-raster")));
    expect(map.addedLayers.indexOf("satellite")).toBeLessThan(map.addedLayers.indexOf(layerId("", "moorings-pt")));

    const rasterIds = ["osm", "satellite"];
    for (const selected of [...rasterIds, "chart"]) {
      chooseBaseMap(selected);
      expect(chosenBaseMap()).toBe(selected);
      for (const id of rasterIds) {
        expect(map.layout.get(id)?.visibility).toBe(selected === id ? "visible" : "none");
      }
      expect(map.getLayer(layerId("", "depth-raster"))).toBe(depth);
      expect(map.getLayer(layerId("", "sonar-raster"))).toBe(sonar);
      expect(map.getLayer("towns-fill")).toBe(townsFill);
      expect(map.getLayer(layerId("", "moorings-pt"))).toBe(moorings);
    }
  });

  it("uses a separate preference key and falls back to chart when unknown", () => {
    localStorage.setItem("harbor-basemap-chart", "retired-provider");
    const { unmount } = render(<HarborMap size="panel" baseStyle="chart" data={noSurvey} brand="#0f172a" />);
    expect(chosenBaseMap()).toBe("chart");
    chooseBaseMap("osm");
    expect(localStorage.getItem("harbor-basemap-chart")).toBe("osm");
    unmount();

    // OSM mode ignores the chart preference key.
    render(<HarborMap size="panel" data={noSurvey} brand="#0f172a" />);
    expect(chosenBaseMap()).toBe("osm");
  });
});

describe("HarborMap depth legend + layer panel (full)", () => {
  it("keeps the layer panel and its state while the data is read again", () => {
    const { rerender } = render(<HarborMap size="full" data={withSurvey()} brand="#0f172a" />);
    const panel = layerPanel();
    expect(panel).toBeTruthy();
    rerender(<HarborMap size="full" data={null} brand="#0f172a" />);
    expect(layerPanel()).toBe(panel);
    rerender(<HarborMap size="full" data={withSurvey()} brand="#0f172a" />);
    expect(layerPanel()).toBe(panel);
  });

  it("renders the depth legend (band ticks + intertidal swatch) when a survey exists and Depth is on", async () => {
    render(<HarborMap size="full" data={withSurvey()} brand="#0f172a" />);
    // The legend is identified by its intertidal swatch label (the "Depth at low tide" phrase is
    // shared with the always-on depth readout, so it can't disambiguate).
    await waitFor(() => expect(screen.getByText(/Intertidal — dries at low tide/)).toBeInTheDocument());
    // Feet by default: fixed mooring-band ticks 1/5/25 ft + the survey deep end (12.3 m → 40 ft).
    expect(screen.getByText("Depth at low tide (ft)")).toBeInTheDocument();
    expect(screen.getByText("5")).toBeInTheDocument();
    expect(screen.getByText("25")).toBeInTheDocument();
    // The deepest value is its own line, not a fourth label on the scale: at 100% it sat 5% of
    // the bar from the 25 tick, and the two numbers overlapped ("2557").
    expect(screen.getByText("Deepest surveyed: 40 ft")).toBeInTheDocument();
    expect(screen.queryByText("40")).not.toBeInTheDocument();
  });

  it("a small map shows a short depth key: the scale and its ticks only", async () => {
    render(<HarborMap size="panel" data={withSurvey()} brand="#0f172a" />);
    const key = await screen.findByLabelText("Depth at low tide (ft)");
    expect(key).toHaveTextContent("Depth (ft)");
    expect(within(key).getByText("5")).toBeInTheDocument();
    expect(within(key).getByText("25")).toBeInTheDocument();
    // The long lines of the full key covered a small map and its controls.
    expect(screen.queryByText(/Intertidal — dries at low tide/)).not.toBeInTheDocument();
    expect(screen.queryByText(/Deepest surveyed/)).not.toBeInTheDocument();
    expect(screen.queryByText(/mooring band/)).not.toBeInTheDocument();
  });

  it("renders the legend ticks in meters when the municipality unit is metric", async () => {
    render(<HarborMap size="full" data={withSurvey({ depthUnit: "m" })} brand="#0f172a" />);
    await waitFor(() => expect(screen.getByText("Depth at low tide (m)")).toBeInTheDocument());
    // 7.62 m mooring-band tick rounds to 8; the survey deep end 12.3 m rounds to 12.
    expect(screen.getByText("8")).toBeInTheDocument();
    expect(screen.getByText("Deepest surveyed: 12 m")).toBeInTheDocument();
  });

  it("renders no depth legend or readout when there's no survey", () => {
    render(<HarborMap size="full" data={noSurvey} brand="#0f172a" />);
    expect(screen.queryByText(/Intertidal — dries at low tide/i)).not.toBeInTheDocument();
    expect(screen.queryByText(/Depth at low tide/i)).not.toBeInTheDocument();
  });

  it("mounts the layer panel open, with a Depth checkbox, when a survey exists", () => {
    render(<HarborMap size="full" data={withSurvey()} brand="#0f172a" />);
    expect(panelCard().style.display).toBe("block");
    const checkboxes = layerPanel()!.querySelectorAll('input[type="checkbox"]');
    expect(checkboxes.length).toBe(1); // only Depth has data here
    expect((checkboxes[0] as HTMLInputElement).checked).toBe(true);
  });

  it("hides the legend when the Depth checkbox is unchecked", async () => {
    render(<HarborMap size="full" data={withSurvey()} brand="#0f172a" />);
    await waitFor(() => expect(screen.getByText(/Intertidal — dries at low tide/)).toBeInTheDocument());
    const cb = layerPanel()!.querySelector('input[type="checkbox"]') as HTMLInputElement;
    act(() => {
      cb.checked = false;
      cb.dispatchEvent(new Event("change"));
    });
    await waitFor(() => expect(screen.queryByText(/Intertidal — dries at low tide/)).not.toBeInTheDocument());
  });

  it("loads sonar imagery only when turned on and resets to off on reload while Depth keeps its state", () => {
    const bothSurveys = withSurvey({ hasSonarSurvey: true });
    const layerBox = (label: string) =>
      [...panelCard().querySelectorAll("label")].find((l) => l.textContent === label)!.querySelector("input") as HTMLInputElement;

    const { unmount } = render(<HarborMap size="full" data={bothSurveys} brand="#0f172a" />);
    const map1 = mapMock.last();

    // 1 & 2. Sonar control starts off; depth is on; no sonar source or layer exists yet.
    expect(layerBox("Depth").checked).toBe(true);
    expect(layerBox("Sonar").checked).toBe(false);
    expect(map1.getSource(layerId("", "depth-tiles"))).toBeTruthy();
    expect(map1.getLayer(layerId("", "depth-raster"))).toBeTruthy();
    expect(map1.getSource(layerId("", "sonar-tiles"))).toBeUndefined();
    expect(map1.getLayer(layerId("", "sonar-raster"))).toBeUndefined();

    // 3. Turn sonar on -> requests sonar tiles and adds sonar-raster; does not persist to localStorage.
    act(() => {
      layerBox("Sonar").checked = true;
      layerBox("Sonar").dispatchEvent(new Event("change"));
    });
    expect(map1.getSource(layerId("", "sonar-tiles"))?.spec).toEqual({
      type: "raster",
      tiles: [`${window.location.origin}/provincetown/api/v1/map/sonar-tiles/{z}/{x}/{y}.png`],
      tileSize: 256,
    });
    expect(map1.getLayer(layerId("", "sonar-raster"))).toBeTruthy();
    expect(localStorage.getItem("harbor.mapLayerVisibility:provincetown")).toBeNull();

    // 4. Turn sonar off -> removes sonar layer and tile source immediately; Depth stays on.
    act(() => {
      layerBox("Sonar").checked = false;
      layerBox("Sonar").dispatchEvent(new Event("change"));
    });
    expect(map1.getLayer(layerId("", "sonar-raster"))).toBeUndefined();
    expect(map1.getSource(layerId("", "sonar-tiles"))).toBeUndefined();
    expect(map1.getLayer(layerId("", "depth-raster"))).toBeTruthy();

    // Turn Sonar back on and Depth off before simulated reload.
    act(() => {
      layerBox("Sonar").checked = true;
      layerBox("Sonar").dispatchEvent(new Event("change"));
      layerBox("Depth").checked = false;
      layerBox("Depth").dispatchEvent(new Event("change"));
    });
    expect(map1.getLayer(layerId("", "sonar-raster"))).toBeTruthy();
    unmount();

    // 5. Reload -> Sonar starts off again with no sonar source/layer; Depth stays off.
    mapMock.reset();
    render(<HarborMap size="full" data={bothSurveys} brand="#0f172a" />);
    const map2 = mapMock.last();
    expect(layerBox("Sonar").checked).toBe(false);
    expect(layerBox("Depth").checked).toBe(false);
    expect(map2.getSource(layerId("", "sonar-tiles"))).toBeUndefined();
    expect(map2.getLayer(layerId("", "sonar-raster"))).toBeUndefined();
    expect(map2.layout.get(layerId("", "depth-raster"))).toEqual({ visibility: "none" });
  });
});

describe("HarborMap sizes", () => {
  it("a panel map with a depth survey has the folded layer panel, the legend and the readout", async () => {
    render(<HarborMap size="panel" data={withSurvey()} brand="#0f172a" />);
    expect(layerPanel()).toBeTruthy();
    expect(panelCard().style.display).toBe("none"); // folded to the icon button
    await waitFor(() => expect(screen.getByLabelText("Depth at low tide (ft)")).toBeInTheDocument()); // the short key
    expect(screen.getByText(/Tap the water to read depth/)).toBeInTheDocument();
    expect(mapMock.last().getLayer(layerId("", "depth-raster"))).toBeTruthy();
    expect(mapMock.last().controlsOf(FakeNavigationControl)).toHaveLength(1);
    expect(screen.getByRole("region").style.height).toBe("320px");
  });

  it("a thumb map has no panel, no legend, no raster and no navigation control, and cannot be moved", () => {
    render(<HarborMap size="thumb" data={withSurvey()} brand="#0f172a" pin={{ lng: -70, lat: 42 }} />);
    const map = mapMock.last();
    expect(layerPanel()).toBeUndefined();
    expect(screen.queryByText(/Intertidal — dries at low tide/)).not.toBeInTheDocument();
    expect(screen.queryByText(/Depth at low tide/)).not.toBeInTheDocument();
    expect(map.getLayer(layerId("", "depth-raster"))).toBeUndefined();
    expect(map.getLayer(layerId("", "moorings-pt"))).toBeTruthy(); // it still draws the harbor
    expect(map.controlsOf(FakeNavigationControl)).toHaveLength(0);
    expect(map.options.interactive).toBe(false);
    expect(map.handlers.some((h) => h.event === "click")).toBe(false);
    // The pin is fixed, even though a pin drags by default.
    expect(mapMock.markers[0].draggable).toBe(false);
  });

  it("a pin with draggable false makes a fixed marker", () => {
    render(<HarborMap size="panel" data={noSurvey} brand="#0f172a" pin={{ lng: -70, lat: 42, draggable: false }} />);
    expect(mapMock.markers).toHaveLength(1);
    expect(mapMock.markers[0].draggable).toBe(false);
  });

  it("every size adds the attribution, compact on the small maps", () => {
    for (const size of ["full", "panel", "thumb"] as const) {
      mapMock.reset();
      const { unmount } = render(<HarborMap size={size} data={noSurvey} brand="#0f172a" />);
      const [attr] = mapMock.last().controlsOf(FakeAttributionControl);
      expect(attr).toBeTruthy();
      expect(attr.options.compact).toBe(size !== "full");
      unmount();
    }
  });

  it("measures the container again once the style has loaded", () => {
    render(<HarborMap size="thumb" data={noSurvey} brand="#0f172a" />);
    expect(mapMock.last().resizes).toBe(1);
  });

  it("waits for the harbor data before it creates the map", () => {
    const { rerender } = render(<HarborMap size="panel" data={null} brand="#0f172a" />);
    expect(mapMock.maps).toHaveLength(0);
    rerender(<HarborMap size="panel" data={noSurvey} brand="#0f172a" />);
    expect(mapMock.maps).toHaveLength(1);
    // New data never makes a second map.
    rerender(<HarborMap size="panel" data={{ ...noSurvey }} brand="#0f172a" />);
    expect(mapMock.maps).toHaveLength(1);
  });

  it("starts at the focus point (startView)", () => {
    render(<HarborMap size="panel" data={noSurvey} brand="#0f172a" focus={{ lng: -70.2, lat: 42.1 }} />);
    expect(mapMock.last().options.center).toEqual([-70.2, 42.1]);
    expect(mapMock.last().options.zoom).toBe(15);
  });

  it("with no harbor data starts where it is told and draws no harbor", () => {
    render(<HarborMap size="panel" layers="none" brand="#0f172a" start={{ center: [-70.5, 42.3], zoom: 8 }} />);
    const map = mapMock.last();
    expect(map.options.zoom).toBe(8);
    expect(map.getLayer(layerId("", "moorings-pt"))).toBeUndefined();
    expect(layerPanel()).toBeUndefined();
  });
});

describe("HarborMap clicks", () => {
  const mooringHit = [{ layer: { id: layerId("", "moorings-pt") }, properties: { id: "m1", status: "available", label: "M-1" } }];
  const click = (hits: unknown[]) => {
    const map = mapMock.last();
    map.queryRenderedFeatures = (() => hits) as never;
    act(() => map.fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.1, lat: 42.1 } }));
  };

  it("claims a mooring or places a point while placing", () => {
    const picks: unknown[] = [];
    render(<HarborMap size="panel" data={noSurvey} brand="#0f172a" onPick={(p) => picks.push(p)} />);
    click(mooringHit);
    click([]);
    expect(picks).toEqual([
      { kind: "mooring", mooringId: "m1", status: "available" },
      { kind: "point", lng: -70.1, lat: 42.1 },
    ]);
    expect(mapMock.last().getCanvas().style.cursor).toBe("crosshair");
  });

  it("shows the mooring card when not placing, but not on a drawing page", () => {
    const { unmount } = render(<HarborMap size="panel" data={noSurvey} brand="#0f172a" />);
    click(mooringHit);
    expect(mapMock.popups).toHaveLength(1);
    expect(mapMock.popups[0].html).toContain("M-1");
    expect(mapMock.popups[0].html).not.toContain("Details");
    unmount();
    mapMock.reset();
    render(<HarborMap size="panel" data={noSurvey} brand="#0f172a" admin />);
    click(mooringHit);
    expect(mapMock.popups).toHaveLength(1);
    expect(mapMock.popups[0].html).toContain('href="/provincetown/console/moorings/m1"');
    expect(mapMock.popups[0].html).toContain(">Details</a>");
    unmount();
    mapMock.reset();
    render(<HarborMap size="panel" data={noSurvey} brand="#0f172a" onReady={() => {}} />);
    click(mooringHit);
    expect(mapMock.popups).toHaveLength(0);
  });

  it("gives an inventory unit dot the click before anything else", () => {
    const units: unknown[] = [];
    render(<HarborMap size="full" data={noSurvey} brand="#0f172a" onInventoryUnitClick={(id, types, status) => units.push([id, types, status])} />);
    click([{ layer: { id: layerId("", "inventory-units-pt") }, properties: { id: "u1", typeIds: "t1,t2", status: "open" } }, ...mooringHit]);
    expect(units).toEqual([["u1", ["t1", "t2"], "open"]]);
    expect(mapMock.popups).toHaveLength(0);
  });

  it("opens a structure card in the town unit and adds the Structures toggle when present", () => {
    const dataWithStructures: MapData = {
      ...noSurvey,
      settings: { ...baseSettings, depthUnit: "m" },
      structures: {
        type: "FeatureCollection",
        features: [
          {
            type: "Feature",
            geometry: { type: "Polygon", coordinates: [[[-70.184, 42.049], [-70.183, 42.049], [-70.183, 42.050], [-70.184, 42.050], [-70.184, 42.049]]] },
            properties: {
              id: "s1",
              name: "Main Deck",
              structureGroup: "MacMillan Pier",
              kind: "pier_deck",
              baseElevationM: 1.5,
              topElevationM: 3.0,
              color: "#64748b",
            },
          },
        ],
      },
    };
    render(<HarborMap size="full" data={dataWithStructures} brand="#0f172a" />);
    const labels = [...panelCard().querySelectorAll("label")].map((l) => l.textContent);
    expect(labels).toContain("Structures");

    click([
      {
        layer: { id: layerId("", "structures-3d") },
        properties: {
          id: "s1",
          name: "Main Deck",
          structureGroup: "MacMillan Pier",
          kind: "pier_deck",
          baseElevationM: 1.5,
          topElevationM: 3.0,
        },
      },
    ]);
    expect(mapMock.popups).toHaveLength(1);
    expect(mapMock.popups[0].html).toContain("Main Deck");
    expect(mapMock.popups[0].html).toContain("MacMillan Pier");
    expect(mapMock.popups[0].html).toContain("Pier deck");
    expect(mapMock.popups[0].html).toContain("1.5 m to 3.0 m");
  });

  it("opens the same spot details flow when clicking a spot polygon", () => {
    const units: unknown[] = [];
    render(<HarborMap size="full" data={noSurvey} brand="#0f172a" onInventoryUnitClick={(id, types, status) => units.push([id, types, status])} />);
    click([{ layer: { id: layerId("", "inventory-unit-areas-fill") }, properties: { id: "u2", typeIds: "t1", status: "taken" } }, ...mooringHit]);
    expect(units).toEqual([["u2", ["t1"], "taken"]]);
    expect(mapMock.popups).toHaveLength(0);
  });
});

describe("HarborMap openMooring", () => {
  const harbor: MapData = {
    ...noSurvey,
    moorings: {
      type: "FeatureCollection",
      features: [{ type: "Feature", geometry: { type: "Point", coordinates: [-70.18, 42.05] }, properties: { id: "m-7", label: "A-7", status: "assigned" } }],
    } as MapData["moorings"],
  };

  it("opens the card of the mooring once, after the layers draw; a refetch does not open it again", () => {
    const { rerender, unmount } = render(<HarborMap size="full" data={harbor} brand="#0f172a" openMooring="m-7" />);
    expect(mapMock.last().getLayer(layerId("", "moorings-pt"))).toBeTruthy();
    expect(mapMock.popups).toHaveLength(1);
    expect(mapMock.popups[0].html).toContain("A-7");
    expect(mapMock.popups[0].html).not.toContain("Details");
    rerender(<HarborMap size="full" data={{ ...harbor }} brand="#0f172a" openMooring="m-7" />);
    expect(mapMock.popups).toHaveLength(1);
    unmount();

    mapMock.reset();
    render(<HarborMap size="full" data={harbor} brand="#0f172a" openMooring="m-7" admin />);
    expect(mapMock.popups).toHaveLength(1);
    expect(mapMock.popups[0].html).toContain('href="/provincetown/console/moorings/m-7"');
    expect(mapMock.popups[0].html).toContain(">Details</a>");
  });

  it("opens nothing for an unknown mooring", () => {
    render(<HarborMap size="full" data={harbor} brand="#0f172a" openMooring="m-404" />);
    expect(mapMock.popups).toHaveLength(0);
  });
});

describe("HarborMap towns (the map of the region)", () => {
  const towns: GeoJSON.FeatureCollection = {
    type: "FeatureCollection",
    features: [
      { type: "Feature", geometry: { type: "Point", coordinates: [-70.2, 42.05] }, properties: { geoid: "2500155500", name: "Provincetown", state: "MA", slug: "provincetown", municipality: "Provincetown Harbor", color: "#0369a1" } },
      { type: "Feature", geometry: { type: "Point", coordinates: [-70.05, 41.99] }, properties: { geoid: "2500170605", name: "Truro <i>", state: "MA", website: "https://www.truro-ma.gov/" } },
    ],
  };
  const linkedHit = [{ layer: { id: "towns-fill" }, properties: towns.features[0].properties }];
  const otherHit = [{ layer: { id: "towns-fill" }, properties: towns.features[1].properties }];
  const start = { center: [-70.9, 43.2] as [number, number], zoom: 6 };
  const click = (hits: unknown[]) => {
    const map = mapMock.last();
    map.queryRenderedFeatures = (() => hits) as never;
    act(() => map.fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.1, lat: 42.1 } }));
  };

  it("draws the source and the two town layers in each town's color", () => {
    render(<HarborMap size="full" layers="none" brand="#0f172a" start={start} towns={towns} />);
    const map = mapMock.last();
    expect(map.getSource("towns")?.data).toBe(towns);
    const fill = map.getLayer("towns-fill") as { type: string; paint: Record<string, unknown> };
    const line = map.getLayer("towns-line") as { type: string; paint: Record<string, unknown> };
    expect(fill.type).toBe("fill");
    expect(line.type).toBe("line");
    expect(JSON.stringify(fill.paint["fill-color"])).toContain('["get","color"]');
    // The linked fill fades from 0.25 at zoom 10 to 0.06 at zoom 12, where the towns' harbors
    // draw, so it does not hide their approved waters. MapLibre allows ["zoom"] only as the input
    // of a top-level interpolate, so the case sits inside each stop.
    const linked = ["to-boolean", ["get", "slug"]];
    expect(fill.paint["fill-opacity"]).toEqual(["interpolate", ["linear"], ["zoom"], 10, ["case", linked, 0.25, 0.01], 12, ["case", linked, 0.06, 0.01]]);
    expect(line.paint["line-width"]).toEqual(["case", ["to-boolean", ["get", "slug"]], 2, 0.75]);
  });

  it("draws no towns without the prop", () => {
    render(<HarborMap size="full" layers="none" brand="#0f172a" start={start} />);
    expect(mapMock.last().getLayer("towns-fill")).toBeUndefined();
  });

  it("opens a linked town with onTownClick", () => {
    const opened: unknown[] = [];
    render(<HarborMap size="full" layers="none" brand="#0f172a" start={start} towns={towns} onTownClick={(t) => opened.push(t)} />);
    click(linkedHit);
    expect(opened).toEqual([{ slug: "provincetown", name: "Provincetown", path: "/" }]);
    expect(mapMock.popups).toHaveLength(0);
  });

  it("shows the card of a town that does not use PierKeeper, escaped, with the website", () => {
    const opened: unknown[] = [];
    render(<HarborMap size="full" layers="none" brand="#0f172a" start={start} towns={towns} onTownClick={(t) => opened.push(t)} />);
    click(otherHit);
    expect(opened).toEqual([]);
    expect(mapMock.popups).toHaveLength(1);
    const html = mapMock.popups[0].html;
    expect(html).toContain("Truro &lt;i&gt;");
    expect(html).not.toContain("<i>");
    expect(html).toContain("This town does not use PierKeeper yet.");
    expect(html).toContain('href="https://www.truro-ma.gov/" target="_blank" rel="noopener noreferrer"');
  });

  it("gives no town the click while placing", () => {
    const opened: unknown[] = [];
    const picks: unknown[] = [];
    render(<HarborMap size="full" layers="none" brand="#0f172a" start={start} towns={towns} onTownClick={(t) => opened.push(t)} onPick={(p) => picks.push(p)} />);
    click(linkedHit);
    click(otherHit);
    expect(opened).toEqual([]);
    expect(mapMock.popups).toHaveLength(0);
    expect(picks).toHaveLength(2);
  });

  it("shows the pointer over a linked town only", () => {
    render(<HarborMap size="full" layers="none" brand="#0f172a" start={start} towns={towns} onTownClick={() => {}} />);
    const map = mapMock.last();
    const fire = (event: string, ev: unknown) => {
      for (const h of map.handlers.filter((x) => x.event === event && x.layer === "towns-fill")) act(() => h.fn(ev));
    };
    fire("mousemove", { features: [{ properties: towns.features[0].properties }] });
    expect(map.getCanvas().style.cursor).toBe("pointer");
    fire("mousemove", { features: [{ properties: towns.features[1].properties }] });
    expect(map.getCanvas().style.cursor).toBe("");
    fire("mousemove", { features: [{ properties: towns.features[0].properties }] });
    fire("mouseleave", {});
    expect(map.getCanvas().style.cursor).toBe("");
  });
});

describe("HarborMap oneMap (the towns on the one map)", () => {
  const start = { center: [-70.66, 42.61] as [number, number], zoom: 12 };
  const glou: MapData = {
    ...withSurvey({ hasSonarSurvey: true }),
    approvedWaters: { type: "Polygon", coordinates: [[[-70.6, 42.6], [-70.7, 42.6], [-70.7, 42.7], [-70.6, 42.6]]] } as MapData["approvedWaters"],
    moorings: {
      type: "FeatureCollection",
      features: [{ type: "Feature", geometry: { type: "Point", coordinates: [-70.66, 42.61] }, properties: { id: "m-7", label: "G-7", status: "available" } }],
    } as MapData["moorings"],
    inventoryGroups: { type: "FeatureCollection", features: [{ type: "Feature", geometry: { type: "Point", coordinates: [-70.65, 42.6] }, properties: { id: "g1", rootId: "racks", treeSlug: "kayak-racks", open: 1, typeIds: "t1" } }] },
    inventoryTypes: [{ id: "t1", name: "Kayak racks", slug: "kayak-racks" }],
  };
  const harbors = [{ slug: "glou", brand: "#b91c1c", data: glou }];
  const one = (current: string | null, h = harbors) => ({ current, harbors: h, visible: true });
  const click = (hits: unknown[]) => {
    const map = mapMock.last();
    map.queryRenderedFeatures = (() => hits) as never;
    act(() => map.fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.66, lat: 42.61 } }));
  };

  it("draws a town with its prefix, vector layers only when it is not the current town", () => {
    render(<HarborMap size="full" layers="none" brand="#0f172a" start={start} oneMap={one(null)} />);
    const map = mapMock.last();
    expect(map.getLayer("t:glou:moorings-pt")).toBeTruthy();
    expect(map.getLayer("t:glou:inventory-groups-pt")).toBeTruthy();
    expect((map.getSource("t:glou:moorings")?.data as GeoJSON.FeatureCollection).features[0].properties?.id).toBe("m-7");
    expect([...map.layers.keys()].filter((id) => /raster/.test(id))).toEqual([]);
    expect([...map.sources.keys()].filter((id) => /tiles/.test(id))).toEqual([]);
  });

  it("draws the rasters of the current town only, under its prefix", () => {
    render(<HarborMap size="full" data={glou} brand="#0f172a" oneMap={one("glou")} />);
    const map = mapMock.last();
    expect(map.getLayer("t:glou:depth-raster")).toBeTruthy();
    expect(map.getLayer("t:glou:sonar-raster")).toBeUndefined();
    expect(map.getSource("t:glou:sonar-tiles")).toBeUndefined();
    expect(map.getLayer("depth-raster")).toBeUndefined();

    const sonarCb = [...panelCard().querySelectorAll("label")].find((l) => l.textContent === "Sonar")!.querySelector("input") as HTMLInputElement;
    expect(sonarCb.checked).toBe(false);
    act(() => {
      sonarCb.checked = true;
      sonarCb.dispatchEvent(new Event("change"));
    });
    expect(map.getLayer("t:glou:sonar-raster")).toBeTruthy();
    expect(map.getSource("t:glou:sonar-tiles")).toBeTruthy();
    expect(map.getLayer("sonar-raster")).toBeUndefined();
  });

  it("removes active sonar when switching towns on oneMap and starts the next town with Sonar off", () => {
    const ptown = { slug: "ptown", brand: "#0369a1", data: glou };
    const both = [...harbors, ptown];
    const { rerender } = render(<HarborMap size="full" data={ptown.data} brand="#0f172a" oneMap={one("ptown", both)} />);
    const map = mapMock.last();
    const box = (label: string) =>
      [...panelCard().querySelectorAll("label")].find((l) => l.textContent === label)!.querySelector("input") as HTMLInputElement;

    act(() => {
      box("Sonar").checked = true;
      box("Sonar").dispatchEvent(new Event("change"));
    });
    expect(map.getLayer("t:ptown:sonar-raster")).toBeTruthy();
    expect(map.getSource("t:ptown:sonar-tiles")).toBeTruthy();

    rerender(<HarborMap size="full" data={glou} brand="#0f172a" oneMap={one("glou", both)} />);
    expect(map.getLayer("t:ptown:sonar-raster")).toBeUndefined();
    expect(map.getSource("t:ptown:sonar-tiles")).toBeUndefined();
    expect(box("Sonar").checked).toBe(false);
    expect(map.getLayer("t:glou:sonar-raster")).toBeUndefined();
    expect(map.getSource("t:glou:sonar-tiles")).toBeUndefined();
  });

  it("draws every town at full strength at the root, and the other towns faded in a town", () => {
    const ptown = { slug: "ptown", brand: "#0369a1", data: glou };
    const paint = (m: ReturnType<typeof mapMock.last>, id: string) => m.getLayer(id)!.paint as Record<string, unknown>;
    render(<HarborMap size="full" layers="none" brand="#0f172a" start={start} oneMap={one(null, [...harbors, ptown])} />);
    expect(paint(mapMock.last(), "t:glou:moorings-pt")["circle-opacity"]).toBeUndefined();
    expect(paint(mapMock.last(), "t:ptown:moorings-pt")["circle-opacity"]).toBeUndefined();
    mapMock.reset();
    render(<HarborMap size="full" layers="none" brand="#0f172a" start={start} oneMap={one("ptown", [...harbors, ptown])} />);
    expect(paint(mapMock.last(), "t:glou:moorings-pt")["circle-opacity"]).toBe(OTHER_TOWN_FADE);
    expect(paint(mapMock.last(), "t:ptown:moorings-pt")["circle-opacity"]).toBeUndefined();
  });

  it("changes the current town with setPaintProperty: no vector layer is removed or added", () => {
    const ptown = { slug: "ptown", brand: "#0369a1", data: glou };
    const both = [...harbors, ptown];
    const { rerender } = render(<HarborMap size="full" layers="none" brand="#0f172a" start={start} oneMap={one("ptown", both)} />);
    const map = mapMock.last();
    const added = [...map.addedLayers];
    map.paintSets.length = 0;
    rerender(<HarborMap size="full" layers="none" brand="#0f172a" start={start} oneMap={one("glou", both)} />);
    // Truro-like town brightens to full strength, the other fades.
    const last = (id: string, prop: string) => map.paintSets.filter((x) => x.id === id && x.prop === prop).at(-1)?.value;
    expect(last("t:glou:moorings-pt", "circle-opacity")).toBe(1);
    expect(last("t:glou:approved-fill", "fill-opacity")).toBeCloseTo(0.18);
    expect(last("t:ptown:moorings-pt", "circle-opacity")).toBe(OTHER_TOWN_FADE);
    expect(last("t:ptown:approved-fill", "fill-opacity")).toBeCloseTo(0.18 * OTHER_TOWN_FADE);
    // No vector layer is added again or removed. The new current town gets its rasters.
    expect(map.addedLayers.filter((id) => !/raster/.test(id))).toEqual(added.filter((id) => !/raster/.test(id)));
    // The town that was current loses its rasters: no switch and no legend act on them now.
    expect(map.removedLayers).toEqual(["t:ptown:depth-raster"]);
    expect(map.getSource("t:ptown:depth-tiles")).toBeUndefined();
    expect(map.getLayer("t:glou:depth-raster")).toBeTruthy();
  });

  it("reads the current town at the time of the pointer move, after a town switch", () => {
    const linked: GeoJSON.FeatureCollection = { type: "FeatureCollection", features: [{ type: "Feature", geometry: { type: "Point", coordinates: [0, 0] }, properties: { slug: "glou" } }] };
    const ptown = { slug: "ptown", brand: "#0369a1", data: glou };
    const both = [...harbors, ptown];
    // The map is made at the root: the pointer handler is made then, with no current town.
    const { rerender } = render(<HarborMap size="full" layers="none" brand="#0f172a" start={start} towns={linked} onTownClick={() => {}} oneMap={one(null, both)} />);
    const map = mapMock.last();
    rerender(<HarborMap size="full" layers="none" brand="#0f172a" start={start} towns={linked} onTownClick={() => {}} oneMap={one("glou", both)} />);
    // The pointer is over a mooring of each town. Only the layers asked for answer.
    map.queryRenderedFeatures = ((_p: unknown, o: { layers: string[] }) =>
      ["t:glou:moorings-pt", "t:ptown:moorings-pt"].filter((id) => o.layers.includes(id)).map((id) => ({ layer: { id } }))) as never;
    const asked: string[][] = [];
    const real = map.queryRenderedFeatures;
    map.queryRenderedFeatures = ((p: unknown, o: { layers: string[] }) => {
      asked.push(o.layers);
      return (real as never as (p: unknown, o: { layers: string[] }) => unknown[])(p, o);
    }) as never;
    for (const h of map.handlers.filter((x) => x.event === "mousemove" && x.layer === "towns-fill")) {
      act(() => h.fn({ point: { x: 1, y: 1 }, features: [{ properties: { slug: "glou" } }] }));
    }
    // The layers of the current town (glou) never count as another town; ptown's do.
    expect(asked.at(-1)!.some((id) => id.startsWith("t:glou:"))).toBe(false);
    expect(asked.at(-1)!.some((id) => id.startsWith("t:ptown:"))).toBe(true);
  });

  it("shows a town opened from a link at its start view, and does not move after a click on the map", () => {
    const far = { center: [-60, 30] as [number, number], zoom: 6 };
    const data = { ...glou, settings: { ...glou.settings, centerLng: -70.66, centerLat: 42.61 } };
    for (const byClick of [false, true]) {
      mapMock.reset();
      const { rerender, unmount } = render(<HarborMap size="full" layers="none" brand="#0f172a" start={far} oneMap={one(null, [])} />);
      const map = mapMock.last();
      // The town arrives first, its data later.
      rerender(<HarborMap size="full" brand="#0f172a" start={far} oneMap={{ ...one("glou", []), byClick }} />);
      expect(map.getCenter()).toEqual({ lng: -60, lat: 30 });
      rerender(<HarborMap size="full" data={data} brand="#0f172a" start={far} oneMap={{ ...one("glou", [{ slug: "glou", brand: "#b91c1c", data }]), byClick }} />);
      if (byClick) {
        expect(map.getCenter()).toEqual({ lng: -60, lat: 30 });
        expect(map.getZoom()).toBe(6);
      } else {
        expect(map.getCenter()).toEqual({ lng: -70.66, lat: 42.61 });
        expect(map.getZoom()).toBe(12);
      }
      // Later data never moves the map again.
      act(() => map.jumpTo({ center: [-50, 20], zoom: 5 }));
      const again = { ...data };
      rerender(<HarborMap size="full" data={again} brand="#0f172a" start={far} oneMap={{ ...one("glou", [{ slug: "glou", brand: "#b91c1c", data: again }]), byClick }} />);
      expect(map.getCenter()).toEqual({ lng: -50, lat: 20 });
      unmount();
    }
  });

  it("does not move for a town opened from a link when the town is in view at a harbor zoom", () => {
    const data = { ...glou, settings: { ...glou.settings, centerLng: -70.66, centerLat: 42.61 } };
    const near = { center: [-70.65, 42.6] as [number, number], zoom: 13 };
    const { rerender } = render(<HarborMap size="full" layers="none" brand="#0f172a" start={near} oneMap={one(null, [])} />);
    const map = mapMock.last();
    rerender(<HarborMap size="full" data={data} brand="#0f172a" start={near} oneMap={one("glou", [{ slug: "glou", brand: "#b91c1c", data }])} />);
    expect(map.getCenter()).toEqual({ lng: -70.65, lat: 42.6 });
    expect(map.getZoom()).toBe(13);
  });

  it("ends the layer choices of a town that stops being current, at the root too", () => {
    const ptown = { slug: "ptown", brand: "#0369a1", data: glou };
    const { rerender } = render(<HarborMap size="full" data={glou} brand="#0f172a" oneMap={one("ptown", [ptown])} />);
    const map = mapMock.last();
    // The person hid the moorings of the current town in the layer panel.
    map.setLayoutProperty("t:ptown:moorings-pt", "visibility", "none");
    // The root: no current town, and the old town is not in the list any more.
    rerender(<HarborMap size="full" layers="none" brand="#0f172a" start={start} oneMap={one(null, [])} />);
    expect(map.layout.get("t:ptown:moorings-pt")?.visibility).toBe("visible");
    expect(map.getLayer("t:ptown:depth-raster")).toBeUndefined();
    expect(map.getLayer("t:ptown:moorings-pt")).toBeTruthy();
  });

  it("keeps a town on the map when it leaves the list, until the cap needs its place", () => {
    const ptown = { slug: "ptown", brand: "#0369a1", data: glou };
    const { rerender } = render(<HarborMap size="full" layers="none" brand="#0f172a" start={start} oneMap={one("ptown", [...harbors, ptown])} />);
    const map = mapMock.last();
    rerender(<HarborMap size="full" layers="none" brand="#0f172a" start={start} oneMap={one("ptown", [ptown])} />);
    expect(map.getLayer("t:glou:moorings-pt")).toBeTruthy();
    expect(map.removedLayers).toEqual([]);
    // Eight towns at once: the least recently listed town that is not current leaves.
    const eight = Array.from({ length: 8 }, (_, i) => ({ slug: `town-${i}`, brand: "#000000", data: glou }));
    rerender(<HarborMap size="full" layers="none" brand="#0f172a" start={start} oneMap={one("town-0", eight)} />);
    expect(map.getLayer("t:glou:moorings-pt")).toBeUndefined();
    expect([...map.layers.keys()].filter((id) => id.startsWith("t:ptown:"))).toEqual([]);
    expect(map.getLayer("t:town-0:moorings-pt")).toBeTruthy();
  });

  it("adds no layer panel row for another town, and the panel acts on the current town", () => {
    const { unmount } = render(<HarborMap size="full" data={withSurvey()} brand="#0f172a" />);
    const alone = layerPanel()!.querySelectorAll('input[type="checkbox"]').length;
    unmount();
    mapMock.reset();
    const ptown = { slug: "ptown", brand: "#0369a1", data: withSurvey() };
    render(<HarborMap size="full" data={ptown.data} brand="#0f172a" oneMap={one("ptown", [...harbors, ptown])} />);
    const map = mapMock.last();
    expect(map.getLayer("t:glou:inventory-groups-pt")).toBeTruthy();
    expect(layerPanel()!.querySelectorAll('input[type="checkbox"]').length).toBe(alone);
    expect(layerPanel()!.textContent).not.toContain("Kayak racks");
    // Turning Depth off hides the depth raster of ptown, not another town's.
    const depth = layerPanel()!.querySelector('input[type="checkbox"]') as HTMLInputElement;
    act(() => {
      depth.checked = false;
      depth.dispatchEvent(new Event("change"));
    });
    expect(map.layout.get("t:ptown:depth-raster")).toMatchObject({ visibility: "none" });
    expect(map.layout.get("t:glou:depth-raster")).toBeUndefined();
  });

  it("takes the panel off the map when the current town changes", () => {
    const ptown = { slug: "ptown", brand: "#0369a1", data: withSurvey() };
    const { rerender } = render(<HarborMap size="full" data={ptown.data} brand="#0f172a" oneMap={one("ptown", [ptown])} />);
    const map = mapMock.last();
    expect(layerPanel()).toBeTruthy();
    rerender(<HarborMap size="full" data={null} brand="#0f172a" oneMap={one("glou", [ptown])} />);
    expect(map.controls.some((c) => c.element?.querySelector('[aria-label="Show map layers"]'))).toBe(false);
  });

  it("keeps expired, removed, and derelict moorings visible on another town (visitor map)", () => {
    render(<HarborMap size="full" layers="none" brand="#0f172a" start={start} oneMap={one(null)} />);
    const map = mapMock.last();
    expect(map.filters.get("t:glou:moorings-pt")).toBeUndefined();
    expect(map.filters.get("t:glou:mooring-circles-fill")).toBeUndefined();
  });

  it("opens another town on a click on its mooring, inventory or water, and nothing else", () => {
    const opened: unknown[] = [];
    render(<HarborMap size="full" layers="none" brand="#0f172a" start={start} oneMap={one("ptown")} onTownClick={(t) => opened.push(t)} />);
    click([{ layer: { id: "t:glou:moorings-pt" }, properties: { id: "m-7" } }, { layer: { id: "t:glou:approved-fill" }, properties: {} }]);
    click([{ layer: { id: "t:glou:inventory-groups-pt" }, properties: { id: "g1", treeSlug: "kayak-racks" } }]);
    click([{ layer: { id: "t:glou:approved-fill" }, properties: {} }]);
    expect(opened).toEqual([
      { slug: "glou", name: "", path: "/" },
      { slug: "glou", name: "", path: "/" },
      { slug: "glou", name: "", path: "/" },
    ]);
    // No card, no pop-up, no move of the camera.
    expect(mapMock.popups).toHaveLength(0);
    expect(mapMock.last().fitted).toBeNull();
  });

  it("opens another town on a click anywhere in its boundary, even where nothing is drawn", () => {
    const towns: GeoJSON.FeatureCollection = {
      type: "FeatureCollection",
      features: [{ type: "Feature", geometry: { type: "Point", coordinates: [-70.66, 42.61] }, properties: { slug: "glou", name: "Gloucester" } }],
    };
    const opened: unknown[] = [];
    render(<HarborMap size="full" layers="none" brand="#0f172a" start={start} towns={towns} oneMap={one("ptown", [])} onTownClick={(t) => opened.push(t)} />);
    click([{ layer: { id: "towns-fill" }, properties: towns.features[0].properties }]);
    expect(opened).toEqual([{ slug: "glou", name: "Gloucester", path: "/" }]);
  });

  it("leaves a click inside the current town to the current town", () => {
    const towns: GeoJSON.FeatureCollection = {
      type: "FeatureCollection",
      features: [
        { type: "Feature", geometry: { type: "Point", coordinates: [-70.66, 42.61] }, properties: { slug: "glou" } },
        { type: "Feature", geometry: { type: "Point", coordinates: [-70.66, 42.61] }, properties: { slug: "ptown" } },
      ],
    };
    const opened: unknown[] = [];
    render(<HarborMap size="full" layers="none" brand="#0f172a" start={start} towns={towns} oneMap={one("ptown")} onTownClick={(t) => opened.push(t)} />);
    click([{ layer: { id: "t:glou:moorings-pt" }, properties: {} }, { layer: { id: "towns-fill" }, properties: towns.features[1].properties }]);
    expect(opened).toEqual([]);
  });

  it("without onTownClick, another town's mooring takes no click", () => {
    render(<HarborMap size="full" layers="none" brand="#0f172a" start={start} oneMap={one("ptown")} />);
    click([{ layer: { id: "t:glou:moorings-pt" }, properties: { id: "m-7" } }]);
    expect(mapMock.popups).toHaveLength(0);
  });

  it("asks MapLibre for the click layers of each other town, not the current one", () => {
    const ptown = { slug: "ptown", brand: "#0369a1", data: glou };
    render(<HarborMap size="full" layers="none" brand="#0f172a" start={start} oneMap={one("ptown", [...harbors, ptown])} onTownClick={() => {}} />);
    const map = mapMock.last();
    let asked: string[] = [];
    map.queryRenderedFeatures = ((_p: unknown, o: { layers: string[] }) => {
      asked = o.layers;
      return [];
    }) as never;
    act(() => map.fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.66, lat: 42.61 } }));
    expect(asked).toEqual(expect.arrayContaining(["t:glou:moorings-pt", "t:glou:inventory-groups-pt", "t:glou:approved-fill"]));
    expect(asked).toContain("t:ptown:moorings-pt"); // the current town's own mooring (pop-up)
    expect(asked).not.toContain("t:glou:inventory-units-pt");
    expect(asked).not.toContain("t:ptown:approved-fill");
  });

  it("shows the card of a mooring of the current town", () => {
    render(<HarborMap size="full" data={glou} brand="#0f172a" oneMap={one("glou")} onTownClick={() => {}} />);
    click([{ layer: { id: "t:glou:moorings-pt" }, properties: { id: "m-7", status: "available", label: "G-7" } }]);
    expect(mapMock.popups).toHaveLength(1);
  });

  it("shows the pointer over another town's harbor inside a town that does not use PierKeeper", () => {
    const towns: GeoJSON.FeatureCollection = {
      type: "FeatureCollection",
      features: [{ type: "Feature", geometry: { type: "Point", coordinates: [-70.62, 42.65] }, properties: { name: "Rockport", state: "MA" } }],
    };
    render(<HarborMap size="full" layers="none" brand="#0f172a" start={start} towns={towns} oneMap={one(null)} onTownClick={() => {}} />);
    const map = mapMock.last();
    const move = (hits: unknown[]) => {
      map.queryRenderedFeatures = (() => hits) as never;
      for (const h of map.handlers.filter((x) => x.event === "mousemove" && x.layer === "towns-fill")) {
        act(() => h.fn({ point: { x: 1, y: 1 }, features: [{ properties: towns.features[0].properties }] }));
      }
    };
    move([{ layer: { id: "t:glou:moorings-pt" }, properties: { id: "m-7" } }]);
    expect(map.getCanvas().style.cursor).toBe("pointer");
    move([]);
    expect(map.getCanvas().style.cursor).toBe("");
  });

  it("resizes when the map shows again, and not while it stays hidden", () => {
    const { rerender } = render(<HarborMap size="full" layers="none" brand="#0f172a" start={start} oneMap={{ ...one(null), visible: true }} />);
    const map = mapMock.last();
    const before = map.resizes;
    rerender(<HarborMap size="full" layers="none" brand="#0f172a" start={start} oneMap={{ ...one(null), visible: false }} />);
    expect(map.resizes).toBe(before);
    rerender(<HarborMap size="full" layers="none" brand="#0f172a" start={start} oneMap={{ ...one(null), visible: true }} />);
    expect(map.resizes).toBe(before + 1);
  });

  it("moves to a new deliberate focus once, and never for the focus it started with", () => {
    const { rerender } = render(<HarborMap size="full" data={glou} brand="#0f172a" focus={{ lng: -70.1, lat: 42.1 }} oneMap={one("glou", [])} />);
    const map = mapMock.last();
    expect(map.options.center).toEqual([-70.1, 42.1]);
    rerender(<HarborMap size="full" data={glou} brand="#0f172a" focus={{ lng: -70.1, lat: 42.1 }} oneMap={one("glou", [])} />);
    expect(map.getCenter()).toEqual({ lng: -70.1, lat: 42.1 });
    rerender(<HarborMap size="full" data={glou} brand="#0f172a" focus={{ lng: -70.3, lat: 42.2 }} oneMap={one("glou", [])} />);
    expect(map.getCenter()).toEqual({ lng: -70.3, lat: 42.2 });
    expect(map.getZoom()).toBeGreaterThanOrEqual(15);
    // No focus (a plain switch of town): the view stays.
    rerender(<HarborMap size="full" data={glou} brand="#0f172a" focus={null} oneMap={one("glou", [])} />);
    expect(map.getCenter()).toEqual({ lng: -70.3, lat: 42.2 });
  });
});

describe("HarborMap view (fit and onViewChange)", () => {
  const start = { center: [-70.5, 42.3] as [number, number], zoom: 8 };
  const box: [number, number, number, number] = [-70.3, 41.9, -70.1, 42.1];

  it("onViewChange gives the bounds", () => {
    const views: unknown[] = [];
    render(<HarborMap size="full" layers="none" brand="#0f172a" start={start} onViewChange={(v) => views.push(v)} />);
    act(() => mapMock.last().fire("moveend"));
    // The fake's bounds: half a tile on each side of the center (360 / 2^(zoom + 1) degrees).
    const d = 360 / 2 ** 9;
    expect(views).toEqual([{ lng: -70.5, lat: 42.3, zoom: 8, bounds: [-70.5 - d, 42.3 - d / 2, -70.5 + d, 42.3 + d / 2] }]);
  });

  it("frames the fit bounds once, with padding and a maximum zoom", () => {
    const { rerender } = render(<HarborMap size="full" layers="none" brand="#0f172a" start={start} fit={null} />);
    const map = mapMock.last();
    expect(map.fitted).toBeNull();
    rerender(<HarborMap size="full" layers="none" brand="#0f172a" start={start} fit={box} />);
    expect(map.fitted).toEqual({ bounds: [[-70.3, 41.9], [-70.1, 42.1]], options: { padding: 48, maxZoom: 12, duration: 0 } });
    // A new box later never moves the map again.
    rerender(<HarborMap size="full" layers="none" brand="#0f172a" start={start} fit={[-71, 41, -70.9, 41.1]} />);
    expect(map.fitted!.bounds).toEqual([[-70.3, 41.9], [-70.1, 42.1]]);
  });

  it("does not frame the fit after the person dragged the map", () => {
    const { rerender } = render(<HarborMap size="full" layers="none" brand="#0f172a" start={start} />);
    const map = mapMock.last();
    act(() => map.fire("dragstart", {}));
    rerender(<HarborMap size="full" layers="none" brand="#0f172a" start={start} fit={box} />);
    expect(map.fitted).toBeNull();
  });

  it("does not frame the fit after the person zoomed the map (a move with an originalEvent)", () => {
    const { rerender } = render(<HarborMap size="full" layers="none" brand="#0f172a" start={start} />);
    const map = mapMock.last();
    act(() => map.fire("movestart", { originalEvent: new Event("wheel") }));
    rerender(<HarborMap size="full" layers="none" brand="#0f172a" start={start} fit={box} />);
    expect(map.fitted).toBeNull();
  });

  it("still frames the fit after a move started by code (no originalEvent)", () => {
    const { rerender } = render(<HarborMap size="full" layers="none" brand="#0f172a" start={start} />);
    const map = mapMock.last();
    act(() => map.fire("movestart", {}));
    rerender(<HarborMap size="full" layers="none" brand="#0f172a" start={start} fit={box} />);
    expect(map.fitted).not.toBeNull();
  });
});

describe("DepthReadout", () => {
  it("shows a placeholder before the first probe (undefined)", () => {
    render(<DepthReadout depthM={undefined} unit="ft" />);
    expect(screen.getByText(/Tap the water to read depth/i)).toBeInTheDocument();
  });

  it("shows 'No depth data' off-coverage (null)", () => {
    render(<DepthReadout depthM={null} unit="ft" />);
    expect(screen.getByText(/No depth data/i)).toBeInTheDocument();
  });

  it("formats the depth in the given unit (feet)", () => {
    render(<DepthReadout depthM={1.5} unit="ft" />);
    // 1.5 m → 4.9 ft
    expect(screen.getByText(/4\.9 ft/)).toBeInTheDocument();
  });

  it("formats the depth in meters when unit is m", () => {
    render(<DepthReadout depthM={1.5} unit="m" />);
    expect(screen.getByText(/1\.5 m/)).toBeInTheDocument();
  });

  it("registers non-compact readout as a narrow-screen bottom obstacle and skips compact mode", async () => {
    function InsetProbe() {
      const inset = useBottomSheetInset();
      return <span data-testid="bottom-inset">{inset}</span>;
    }
    const origWidth = window.innerWidth;
    const origRect = HTMLElement.prototype.getBoundingClientRect;
    HTMLElement.prototype.getBoundingClientRect = function () {
      if (this.classList.contains("depth-readout")) {
        return { top: window.innerHeight - 60, bottom: window.innerHeight - 24, left: 12, right: 344, width: 332, height: 36, x: 12, y: window.innerHeight - 60, toJSON: () => ({}) } as DOMRect;
      }
      return origRect.call(this);
    };
    try {
      Object.defineProperty(window, "innerWidth", { value: 390, configurable: true, writable: true });
      const { rerender, unmount } = render(
        <>
          <InsetProbe />
          <DepthReadout depthM={undefined} unit="ft" />
        </>,
      );
      await waitFor(() => expect(screen.getByTestId("bottom-inset")).toHaveTextContent("60"));

      rerender(
        <>
          <InsetProbe />
          <DepthReadout depthM={undefined} unit="ft" compact />
        </>,
      );
      await waitFor(() => expect(screen.getByTestId("bottom-inset")).toHaveTextContent("0"));
      unmount();
    } finally {
      Object.defineProperty(window, "innerWidth", { value: origWidth, configurable: true, writable: true });
      HTMLElement.prototype.getBoundingClientRect = origRect;
    }
  });

  it("offsets FullDepthLegend above the lifted Feedback button on narrow screens", () => {
    const { container } = render(<DepthLegend range={{ minM: 0.3, maxM: 17 }} unit="ft" />);
    const legend = container.querySelector("[data-corner-legend]");
    expect(legend).toHaveClass("bottom-32", "md:bottom-6");
  });
});

describe("HarborMap Tideline town outlines, onSelectTown, and flyTo", () => {
  const start = { center: [-70.9, 43.2] as [number, number], zoom: 6 };
  const townsWithPolygons: GeoJSON.FeatureCollection = {
    type: "FeatureCollection",
    features: [
      {
        type: "Feature",
        geometry: {
          type: "Polygon",
          coordinates: [[[-70.22, 42.02], [-70.14, 42.02], [-70.14, 42.08], [-70.22, 42.08], [-70.22, 42.02]]],
        },
        properties: { geoid: "2500155500", name: "Provincetown", state: "MA", slug: "provincetown", color: "#0369a1" },
      },
      {
        type: "Feature",
        geometry: {
          type: "Polygon",
          coordinates: [[[-70.1, 41.95], [-70.0, 41.95], [-70.0, 42.03], [-70.1, 42.03], [-70.1, 41.95]]],
        },
        properties: { geoid: "2500170605", name: "Truro", state: "MA", website: "https://www.truro-ma.gov/" },
      },
    ],
  };

  it("draws quiet town boundary outlines, hover glow, and selection highlight without centroid dots", () => {
    const { rerender } = render(
      <HarborMap
        size="full"
        layers="none"
        baseStyle="chart"
        brand="#0f172a"
        start={start}
        towns={townsWithPolygons}
        showTownMarks
        selectedTown={null}
      />,
    );
    const map = mapMock.last();

    expect(map.getSource("town-points")).toBeUndefined();
    expect(map.getLayer("towns-dots")).toBeUndefined();
    expect(map.getLayer("towns-selected-halo")).toBeUndefined();

    const fill = map.getLayer("towns-fill") as { paint: Record<string, unknown> };
    expect(JSON.stringify(fill.paint["fill-opacity"])).toContain(String(TIDELINE_TOWN_OUTLINES.hiddenFillOpacity));
    expect(JSON.stringify(fill.paint["fill-opacity"])).toContain("0.01");

    const line = map.getLayer("towns-line") as { type: string; paint: Record<string, unknown> };
    expect(line.type).toBe("line");
    expect(JSON.stringify(line.paint["line-width"])).toContain(String(TIDELINE_TOWN_OUTLINES.activeLineWidth));
    expect(JSON.stringify(line.paint["line-width"])).toContain(String(TIDELINE_TOWN_OUTLINES.hiddenLineWidth));
    expect(JSON.stringify(line.paint["line-width"])).toContain(String(TIDELINE_TOWN_OUTLINES.listedLineWidth));
    expect(JSON.stringify(line.paint["line-opacity"])).toContain(String(TIDELINE_TOWN_OUTLINES.activeLineOpacity));
    expect(JSON.stringify(line.paint["line-opacity"])).toContain(String(TIDELINE_TOWN_OUTLINES.hiddenLineOpacity));
    expect(JSON.stringify(line.paint["line-opacity"])).toContain(String(TIDELINE_TOWN_OUTLINES.listedLineOpacity));

    const hoverFill = map.getLayer("towns-hover-fill") as { type: string; paint: Record<string, unknown> };
    const hoverGlow = map.getLayer("towns-hover-glow") as { type: string; paint: Record<string, unknown> };
    const hoverLine = map.getLayer("towns-hover-line") as { type: string; paint: Record<string, unknown> };
    expect(hoverFill.type).toBe("fill");
    expect(hoverGlow.type).toBe("line");
    expect(hoverGlow.paint["line-blur"]).toBe(TIDELINE_TOWN_OUTLINES.hoverGlowBlur);
    expect(hoverLine.paint["line-width"]).toBe(TIDELINE_TOWN_OUTLINES.hoverLineWidth);

    const selectedFill = map.getLayer("towns-selected-fill") as { type: string; paint: Record<string, unknown> };
    const selectedGlow = map.getLayer("towns-selected-glow") as { type: string; paint: Record<string, unknown> };
    const selectedLine = map.getLayer("towns-selected-line") as { type: string; paint: Record<string, unknown> };
    expect(selectedFill.type).toBe("fill");
    expect(selectedFill.paint["fill-color"]).toBe(TIDELINE_TOWN_OUTLINES.selectedFill);
    expect(selectedGlow.type).toBe("line");
    expect(selectedGlow.paint["line-color"]).toBe(TIDELINE_TOWN_OUTLINES.selectedGlow);
    expect(selectedGlow.paint["line-blur"]).toBe(TIDELINE_TOWN_OUTLINES.selectedGlowBlur);
    expect(selectedLine.paint["line-color"]).toBe(TIDELINE_TOWN_OUTLINES.selectedLine);

    // Hovering a town boundary turns on the hover glow and pointer cursor; leaving resets them.
    for (const h of map.handlers.filter((x) => x.event === "mousemove" && x.layer === "towns-fill")) {
      act(() => h.fn({ point: { x: 1, y: 1 }, features: [{ properties: townsWithPolygons.features[1].properties }] }));
    }
    expect(JSON.stringify(map.filters.get("towns-hover-glow"))).toContain("2500170605");
    expect(JSON.stringify(map.filters.get("towns-hover-line"))).toContain("2500170605");
    expect(JSON.stringify(map.filters.get("towns-hover-fill"))).toContain("2500170605");
    for (const h of map.handlers.filter((x) => x.event === "mouseleave" && x.layer === "towns-fill")) {
      act(() => h.fn({}));
    }
    expect(JSON.stringify(map.filters.get("towns-hover-glow"))).toContain("__none__");

    rerender(
      <HarborMap
        size="full"
        layers="none"
        baseStyle="chart"
        brand="#0f172a"
        start={start}
        towns={townsWithPolygons}
        showTownMarks
        selectedTown="provincetown"
      />,
    );
    expect(JSON.stringify(map.filters.get("towns-selected-fill"))).toContain("provincetown");
    expect(JSON.stringify(map.filters.get("towns-selected-glow"))).toContain("provincetown");
    expect(JSON.stringify(map.filters.get("towns-selected-line"))).toContain("provincetown");

    rerender(
      <HarborMap
        size="full"
        layers="none"
        baseStyle="chart"
        brand="#0f172a"
        start={start}
        towns={townsWithPolygons}
        showTownMarks={false}
        selectedTown={null}
      />,
    );
    expect(map.layout.get("towns-hover-glow")?.visibility).toBe("none");
    expect(map.layout.get("towns-selected-glow")?.visibility).toBe("none");
  });

  it("calls onSelectTown instead of onTownClick or popup when clicking towns-fill", () => {
    const selected: GeoJSON.Feature[] = [];
    const opened: unknown[] = [];
    render(
      <HarborMap
        size="full"
        layers="none"
        brand="#0f172a"
        start={start}
        towns={townsWithPolygons}
        showTownMarks
        onTownClick={(t) => opened.push(t)}
        onSelectTown={(f) => selected.push(f)}
      />,
    );
    const map = mapMock.last();

    map.queryRenderedFeatures = (() => [
      { layer: { id: "towns-fill" }, properties: townsWithPolygons.features[0].properties },
    ]) as never;
    act(() => map.fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.18, lat: 42.05 } }));

    map.queryRenderedFeatures = (() => [
      { layer: { id: "towns-fill" }, properties: townsWithPolygons.features[1].properties },
    ]) as never;
    act(() => map.fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.05, lat: 41.99 } }));

    expect(selected).toEqual([townsWithPolygons.features[0], townsWithPolygons.features[1]]);
    expect(opened).toEqual([]);
    expect(mapMock.popups).toHaveLength(0);

    // Pointer cursor shows over listed town boundaries too when onSelectTown is provided.
    for (const h of map.handlers.filter((x) => x.event === "mousemove" && x.layer === "towns-fill")) {
      act(() => h.fn({ point: { x: 1, y: 1 }, features: [{ properties: townsWithPolygons.features[1].properties }] }));
    }
    expect(map.getCanvas().style.cursor).toBe("pointer");
    for (const h of map.handlers.filter((x) => x.event === "mouseleave" && x.layer === "towns-fill")) {
      act(() => h.fn({}));
    }
    expect(map.getCanvas().style.cursor).toBe("");
  });

  it("calls map.easeTo once per flyTo seq change", () => {
    const { rerender } = render(
      <HarborMap
        size="full"
        layers="none"
        brand="#0f172a"
        start={start}
        flyTo={{ center: [-70.18, 41.78], zoom: 9.5, seq: 1 }}
      />,
    );
    const map = mapMock.last();
    expect(map.eases).toHaveLength(1);
    expect(map.eases[0]).toMatchObject({ center: [-70.18, 41.78], zoom: 9.5 });

    // Re-rendering with the same seq does not trigger another easeTo.
    rerender(
      <HarborMap
        size="full"
        layers="none"
        brand="#0f172a"
        start={start}
        flyTo={{ center: [-70.18, 41.78], zoom: 9.5, seq: 1 }}
      />,
    );
    expect(map.eases).toHaveLength(1);

    // Incrementing seq moves the camera again.
    rerender(
      <HarborMap
        size="full"
        layers="none"
        brand="#0f172a"
        start={start}
        flyTo={{ center: [-69.15, 43.95], zoom: 8.5, seq: 2 }}
      />,
    );
    expect(map.eases).toHaveLength(2);
    expect(map.eases[1]).toMatchObject({ center: [-69.15, 43.95], zoom: 8.5 });
  });

  it("calls map.fitBounds with asymmetric padding once per bbox flyTo seq and respects reduced motion", () => {
    let reduceMotion = false;
    const origMatchMedia = window.matchMedia;
    Object.defineProperty(window, "matchMedia", {
      configurable: true,
      writable: true,
      value: (q: string) => ({
        matches: reduceMotion && q.includes("reduce"),
        media: q,
        addEventListener() {},
        removeEventListener() {},
      }),
    });
    try {
      const padding = { top: 96, right: 48, bottom: 48, left: 420 };
      const { rerender } = render(
        <HarborMap
          size="full"
          layers="none"
          brand="#0f172a"
          start={start}
          flyTo={{ bbox: [-70.22, 42.02, -70.14, 42.08], padding, maxZoom: 12, seq: 1 }}
        />,
      );
      const map = mapMock.last();
      expect(map.fitted).toEqual({
        bounds: [[-70.22, 42.02], [-70.14, 42.08]],
        options: { padding, maxZoom: 12, duration: 800 },
      });

      const fitSpy = vi.spyOn(map, "fitBounds");
      rerender(
        <HarborMap
          size="full"
          layers="none"
          brand="#0f172a"
          start={start}
          flyTo={{ bbox: [-70.22, 42.02, -70.14, 42.08], padding: { ...padding }, maxZoom: 12, seq: 1 }}
        />,
      );
      expect(fitSpy).not.toHaveBeenCalled();

      reduceMotion = true;
      rerender(
        <HarborMap
          size="full"
          layers="none"
          brand="#0f172a"
          start={start}
          flyTo={{ bbox: [-70.1, 41.95, -70.0, 42.03], padding: { top: 88, right: 24, bottom: 514, left: 24 }, maxZoom: 12, seq: 2 }}
        />,
      );
      expect(fitSpy).toHaveBeenCalledTimes(1);
      expect(map.fitted).toEqual({
        bounds: [[-70.1, 41.95], [-70.0, 42.03]],
        options: { padding: { top: 88, right: 24, bottom: 514, left: 24 }, maxZoom: 12, duration: 0 },
      });
    } finally {
      Object.defineProperty(window, "matchMedia", {
        configurable: true,
        writable: true,
        value: origMatchMedia,
      });
    }
  });

  it("falls back to satellite visibility when chart PMTiles return 404 or error, and stays on chart when 200", async () => {
    render(<HarborMap size="full" layers="none" baseStyle="chart" brand="#0f172a" start={start} />);
    const okMap = mapMock.last();
    await waitFor(() => expect(okMap.layout.get("satellite")?.visibility).toBe("none"));
    expect(okMap.layout.get("osm")?.visibility).toBe("none");

    server.use(http.head("*/tiles/protomaps-new-england.pmtiles", () => new HttpResponse(null, { status: 404 })));
    render(<HarborMap size="full" layers="none" baseStyle="chart" brand="#0f172a" start={start} />);
    const fallbackMap = mapMock.last();
    await waitFor(() => expect(fallbackMap.layout.get("satellite")?.visibility).toBe("visible"));
    expect(fallbackMap.layout.get("osm")?.visibility).toBe("none");

    server.use(http.head("*/tiles/protomaps-new-england.pmtiles", () => HttpResponse.error()));
    render(<HarborMap size="full" layers="none" baseStyle="chart" brand="#0f172a" start={start} />);
    const errorMap = mapMock.last();
    await waitFor(() => expect(errorMap.layout.get("satellite")?.visibility).toBe("visible"));
    expect(errorMap.layout.get("osm")?.visibility).toBe("none");
  });
});

describe("HarborMap 3D view toggle", () => {
  const view3DButton = () =>
    controlEls()
      .map((el) => el.querySelector<HTMLButtonElement>("button.pk-3d-btn"))
      .find((btn): btn is HTMLButtonElement => btn != null);

  it("starts interactive maps in 2D with visualizePitch and a 3D toggle button", () => {
    for (const size of ["full", "panel"] as const) {
      mapMock.reset();
      const { unmount } = render(<HarborMap size={size} data={noSurvey} brand="#0f172a" />);
      const map = mapMock.last();
      expect(map.options.pitch).toBe(0);
      expect(map.options.bearing).toBe(0);
      expect(map.options.maxPitch).toBe(60);
      expect(map.options.dragRotate).toBe(false);
      expect(map.options.touchPitch).toBe(false);
      expect(map.getPitch()).toBe(0);
      expect(map.getBearing()).toBe(0);
      expect(map.canTilt3D).toBe(false);
      const [nav] = map.controlsOf(FakeNavigationControl);
      expect(nav.options).toEqual({ visualizePitch: true });

      const btn = view3DButton();
      expect(btn).toBeTruthy();
      expect(btn!.textContent).toBe("3D");
      expect(btn).toHaveAttribute("aria-label", "Switch to 3D view");
      expect(btn).toHaveAttribute("aria-pressed", "false");
      unmount();
    }
  });

  it("keeps thumb maps in 2D without showing the 3D toggle button", () => {
    render(<HarborMap size="thumb" data={noSurvey} brand="#0f172a" />);
    const map = mapMock.last();
    expect(view3DButton()).toBeUndefined();
    expect(map.getPitch()).toBe(0);
    expect(map.getBearing()).toBe(0);
    expect(map.interactive).toBe(false);
    expect(map.canTilt3D).toBe(false);
  });

  it("tilts to 3D on click, returns to flat north-up 2D, and keeps 3D tilt across basemap and layer changes", () => {
    render(<HarborMap size="full" data={withSurvey()} brand="#0f172a" />);
    const map = mapMock.last();
    const btn = view3DButton()!;

    fireEvent.click(btn);
    expect(btn.textContent).toBe("2D");
    expect(btn).toHaveAttribute("aria-label", "Switch to 2D view");
    expect(btn).toHaveAttribute("aria-pressed", "true");
    expect(map.getPitch()).toBe(55);
    expect(map.canTilt3D).toBe(true);
    expect(map.touchZoomRotate.enableRotation).toHaveBeenCalled();

    // Simulate user orbiting to a bearing while in 3D, then switch base map and toggle Depth.
    act(() => {
      map.setBearing(30);
    });
    chooseBaseMap("satellite");
    expect(map.getPitch()).toBe(55);
    expect(map.getBearing()).toBe(30);
    expect(btn.textContent).toBe("2D");

    const cb = layerPanel()!.querySelector('input[type="checkbox"]') as HTMLInputElement;
    act(() => {
      cb.checked = false;
      cb.dispatchEvent(new Event("change"));
    });
    expect(map.getPitch()).toBe(55);
    expect(map.getBearing()).toBe(30);
    expect(btn.textContent).toBe("2D");

    // Click 2D to return to flat north-up view.
    fireEvent.click(btn);
    expect(btn.textContent).toBe("3D");
    expect(btn).toHaveAttribute("aria-pressed", "false");
    expect(map.getPitch()).toBe(0);
    expect(map.getBearing()).toBe(0);
    expect(map.canTilt3D).toBe(false);
    expect(map.touchZoomRotate.disableRotation).toHaveBeenCalled();
  });

  it("disables 3D orbit when locked and restores the current 2D or 3D input state when unlocked", () => {
    const { rerender } = render(<HarborMap size="full" data={noSurvey} brand="#0f172a" locked={false} />);
    const map = mapMock.last();
    const btn = view3DButton()!;

    fireEvent.click(btn);
    expect(map.interactive).toBe(true);
    expect(map.canTilt3D).toBe(true);

    rerender(<HarborMap size="full" data={noSurvey} brand="#0f172a" locked />);
    expect(map.interactive).toBe(false);
    expect(map.canTilt3D).toBe(false);

    rerender(<HarborMap size="full" data={noSurvey} brand="#0f172a" locked={false} />);
    expect(map.interactive).toBe(true);
    expect(map.canTilt3D).toBe(true);
  });

  it("updates spot polygon extrusion height when toggling between 2D and 3D", () => {
    const withAreas: MapData = {
      ...noSurvey,
      inventoryUnitAreas: {
        type: "FeatureCollection",
        features: [{ type: "Feature", geometry: { type: "Polygon", coordinates: [[[-70, 42], [-70.01, 42], [-70.01, 42.01], [-70, 42]]] }, properties: { id: "u1", code: "S-1", status: "open", rootId: "r1" } }],
      },
    };
    render(<HarborMap size="full" data={withAreas} brand="#0f172a" />);
    const map = mapMock.last();
    const btn = view3DButton()!;
    const height = () => (map.getLayer(layerId("", "inventory-unit-areas-fill"))!.paint as Record<string, unknown>)["fill-extrusion-height"];

    expect(height()).toBe(0);
    fireEvent.click(btn);
    expect(height()).toBe(0.3);
    fireEvent.click(btn);
    expect(height()).toBe(0);
  });

  it("updates spot polygon extrusion height for region towns on the one map", () => {
    const glouWithAreas: MapData = {
      ...noSurvey,
      inventoryUnitAreas: {
        type: "FeatureCollection",
        features: [{ type: "Feature", geometry: { type: "Polygon", coordinates: [[[-70.6, 42.6], [-70.61, 42.6], [-70.61, 42.61], [-70.6, 42.6]]] }, properties: { id: "u1", code: "S-1", status: "open", rootId: "r1" } }],
      },
    };
    render(
      <HarborMap
        size="full"
        data={glouWithAreas}
        brand="#0f172a"
        oneMap={{ current: "glou", harbors: [{ slug: "glou", brand: "#b91c1c", data: glouWithAreas }], visible: true }}
      />,
    );
    const map = mapMock.last();
    const btn = view3DButton()!;
    const height = () => (map.getLayer("t:glou:inventory-unit-areas-fill")!.paint as Record<string, unknown>)["fill-extrusion-height"];

    expect(height()).toBe(0);
    fireEvent.click(btn);
    expect(height()).toBe(0.3);
    fireEvent.click(btn);
    expect(height()).toBe(0);
  });

  it("defaults controls to top-right and moves zoom, recenter, 3D, and base map to bottom-right when requested", () => {
    const startView = { center: [-70.2, 42.05] as [number, number], zoom: 12 };
    const first = render(<HarborMap size="full" layers="none" brand="#0f172a" start={startView} />);
    const defaultMap = mapMock.last();
    expect(defaultMap.controls.find((c) => c.control instanceof FakeNavigationControl)?.position).toBe("top-right");
    expect(defaultMap.controls.find((c) => c.element?.classList.contains("pk-recenter-ctrl"))?.position).toBe("top-right");
    expect(defaultMap.controls.find((c) => c.element?.classList.contains("pk-3d-ctrl"))?.position).toBe("top-right");
    expect(defaultMap.controls.find((c) => c.element?.classList.contains("map-basemap"))?.position).toBe("top-right");
    expect(document.querySelector("[data-controls-position]")).toBeNull();
    first.unmount();

    mapMock.reset();
    render(
      <HarborMap
        size="full"
        layers="none"
        brand="#0f172a"
        start={startView}
        controlsPosition="bottom-right"
      />,
    );
    const chartMap = mapMock.last();
    expect(chartMap.controls.find((c) => c.control instanceof FakeNavigationControl)?.position).toBe("bottom-right");
    expect(chartMap.controls.find((c) => c.element?.classList.contains("pk-recenter-ctrl"))?.position).toBe("bottom-right");
    expect(chartMap.controls.find((c) => c.element?.classList.contains("pk-3d-ctrl"))?.position).toBe("bottom-right");
    expect(chartMap.controls.find((c) => c.element?.classList.contains("map-basemap"))?.position).toBe("bottom-right");
    expect(chartMap.controls.find((c) => c.control instanceof FakeAttributionControl)?.position).toBe("bottom-right");
    expect(document.querySelector('[data-controls-position="bottom-right"]')).toBeInTheDocument();
  });

  it("recenters to the authority StartView (ignoring focus) while resetting 3D, and omits Recenter on thumb maps", () => {
    const thumb = render(<HarborMap size="thumb" data={noSurvey} brand="#0f172a" />);
    expect(mapMock.last().controls.find((c) => c.element?.querySelector('[data-map-recenter="true"]'))).toBeUndefined();
    thumb.unmount();

    mapMock.reset();
    const withCenter: MapData = {
      ...noSurvey,
      settings: { ...noSurvey.settings, centerLng: -70.1845, centerLat: 42.0584, defaultZoom: 13 },
    };
    render(
      <HarborMap
        size="full"
        data={withCenter}
        focus={{ lng: -70.19, lat: 42.06 }}
        brand="#0f172a"
      />,
    );
    const map = mapMock.last();
    const btn3d = view3DButton()!;
    const recenterBtn = controlEls()
      .map((el) => el.querySelector<HTMLButtonElement>('button[data-map-recenter="true"]'))
      .find((b): b is HTMLButtonElement => b != null)!;

    expect(recenterBtn).toHaveAttribute("aria-label", "Recenter map");
    fireEvent.click(btn3d);
    expect(btn3d).toHaveAttribute("aria-pressed", "true");

    act(() => {
      map.jumpTo({ center: [-70.5, 42.4], zoom: 16, bearing: 25 });
    });
    fireEvent.click(recenterBtn);

    expect(btn3d).toHaveAttribute("aria-pressed", "false");
    expect(btn3d.textContent).toBe("3D");
    expect(map.getPitch()).toBe(0);
    expect(map.getBearing()).toBe(0);
    expect(map.eases.at(-1)).toMatchObject({
      center: [-70.1845, 42.0584],
      zoom: 13,
      bearing: 0,
      pitch: 0,
    });
  });

  it("hides DepthReadout and DepthLegend when controlsHidden is true and restores them when false", () => {
    const { rerender } = render(<HarborMap size="full" data={withSurvey()} brand="#0f172a" controlsHidden />);
    expect(document.querySelector('[data-controls-hidden="true"]')).toBeInTheDocument();
    expect(document.querySelector(".depth-readout")).toBeNull();
    expect(document.querySelector("[data-corner-legend]")).toBeNull();

    rerender(<HarborMap size="full" data={withSurvey()} brand="#0f172a" controlsHidden={false} />);
    expect(document.querySelector('[data-controls-hidden="true"]')).toBeNull();
    expect(document.querySelector(".depth-readout")).toBeInTheDocument();
    expect(document.querySelector("[data-corner-legend]")).toBeInTheDocument();
  });
});

describe("HarborMap pointer coordinates & right-click copy", () => {
  const movePointer = (lng: number, lat: number) => {
    act(() => mapMock.last().fire("mousemove", { lngLat: { lng, lat } }));
  };

  const rightClick = (lng: number, lat: number) => {
    const preventDefault = vi.fn();
    const originalPreventDefault = vi.fn();
    act(() =>
      mapMock.last().fire("contextmenu", {
        lngLat: { lng, lat },
        preventDefault,
        originalEvent: { preventDefault: originalPreventDefault },
      }),
    );
    return { preventDefault, originalPreventDefault };
  };

  it("displays decimal degrees and degrees with decimal minutes on town harbor maps and clears on mouse leave", () => {
    render(<HarborMap size="full" data={withSurvey()} brand="#0f172a" />);
    expect(screen.queryByTestId("pointer-coords")).not.toBeInTheDocument();

    movePointer(-70.18456, 42.05123);
    expect(screen.getByText("42.05123, -70.18456")).toBeInTheDocument();
    expect(screen.getByText("42° 03.074' N, 70° 11.074' W")).toBeInTheDocument();
    expect(screen.getByText(/Depth at low tide:/i)).toBeInTheDocument();

    act(() => mapMock.last().fire("mouseout"));
    expect(screen.queryByTestId("pointer-coords")).not.toBeInTheDocument();

    movePointer(-70.19, 42.06);
    expect(screen.getByTestId("pointer-coords")).toBeInTheDocument();
    const container = mapMock.last().getContainer();
    fireEvent.mouseLeave(container);
    expect(screen.queryByTestId("pointer-coords")).not.toBeInTheDocument();
  });

  it("shows pointer coordinates on town harbor maps without a depth survey and in panel/oneMap town modes", () => {
    const { unmount } = render(<HarborMap size="panel" data={noSurvey} brand="#0f172a" />);
    movePointer(-70.18456, 42.05123);
    expect(screen.getByText("42.05123, -70.18456")).toBeInTheDocument();
    expect(screen.getByText("42° 03.074' N, 70° 11.074' W")).toBeInTheDocument();
    expect(screen.queryByText(/Depth at low tide:/i)).not.toBeInTheDocument();
    unmount();

    mapMock.reset();
    render(
      <HarborMap
        size="full"
        data={noSurvey}
        brand="#0f172a"
        oneMap={{ current: "provincetown", harbors: [{ slug: "provincetown", brand: "#0f172a", data: noSurvey }], visible: true }}
      />,
    );
    movePointer(-70.18456, 42.05123);
    expect(screen.getByText("42.05123, -70.18456")).toBeInTheDocument();
  });

  it("copies both formats on right-click, prevents the browser menu, and auto-clears the confirmation", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText },
      configurable: true,
    });

    vi.useFakeTimers();
    try {
      render(<HarborMap size="full" data={noSurvey} brand="#0f172a" />);
      const { preventDefault, originalPreventDefault } = rightClick(-70.18456, 42.05123);

      expect(preventDefault).toHaveBeenCalledTimes(1);
      expect(originalPreventDefault).toHaveBeenCalledTimes(1);
      expect(writeText).toHaveBeenCalledWith("42.05123, -70.18456\n42° 03.074' N, 70° 11.074' W");

      await act(async () => {
        await Promise.resolve();
      });
      expect(screen.getByRole("status")).toHaveTextContent("Copied coordinates ✓");

      act(() => {
        vi.advanceTimersByTime(2600);
      });
      expect(screen.queryByRole("status")).not.toBeInTheDocument();
    } finally {
      vi.useRealTimers();
    }
  });

  it("handles clipboard rejection or missing clipboard gracefully without throwing", async () => {
    const writeText = vi.fn().mockRejectedValue(new Error("Permission denied"));
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText },
      configurable: true,
    });

    render(<HarborMap size="full" data={noSurvey} brand="#0f172a" />);
    rightClick(-70.18456, 42.05123);
    await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent("Could not copy coordinates"));

    Object.defineProperty(navigator, "clipboard", {
      value: undefined,
      configurable: true,
    });
    rightClick(-70.18, 42.05);
    await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent("Could not copy coordinates"));

    const execCommand = vi.fn().mockReturnValue(true);
    Object.defineProperty(document, "execCommand", {
      value: execCommand,
      configurable: true,
    });
    try {
      rightClick(-70.18456, 42.05123);
      expect(execCommand).toHaveBeenCalledWith("copy");
      await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent("Copied coordinates ✓"));
    } finally {
      Reflect.deleteProperty(document, "execCommand");
    }
  });

  it("disables right-click copy while editingPolygon is true so vertex deletion keeps working", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText },
      configurable: true,
    });

    const { rerender } = render(<HarborMap size="full" data={noSurvey} brand="#0f172a" editingPolygon />);
    movePointer(-70.18456, 42.05123);
    expect(screen.getByTestId("pointer-coords")).toBeInTheDocument();

    const blocked = rightClick(-70.18456, 42.05123);
    expect(blocked.preventDefault).not.toHaveBeenCalled();
    expect(blocked.originalPreventDefault).not.toHaveBeenCalled();
    expect(writeText).not.toHaveBeenCalled();
    expect(screen.queryByRole("status")).not.toBeInTheDocument();

    rerender(<HarborMap size="full" data={noSurvey} brand="#0f172a" editingPolygon={false} />);
    const allowed = rightClick(-70.18456, 42.05123);
    expect(allowed.originalPreventDefault).toHaveBeenCalledTimes(1);
    expect(writeText).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent("Copied coordinates ✓"));
  });

  it("omits pointer coordinates and right-click copy on regional, location-picker, locked, and thumbnail maps", () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText },
      configurable: true,
    });
    const start = { center: [-70.9, 43.2] as [number, number], zoom: 6 };

    const cases = [
      <HarborMap key="region" size="full" layers="none" brand="#0f172a" start={start} oneMap={{ current: null, harbors: [], visible: true }} />,
      <HarborMap key="picker" size="panel" layers="none" brand="#0f172a" start={start} />,
      <HarborMap key="locked" size="full" data={noSurvey} brand="#0f172a" locked />,
      <HarborMap key="thumb" size="thumb" data={withSurvey()} brand="#0f172a" />,
    ];

    for (const el of cases) {
      mapMock.reset();
      const { unmount } = render(el);
      movePointer(-70.18456, 42.05123);
      expect(screen.queryByTestId("pointer-coords")).not.toBeInTheDocument();
      const { preventDefault } = rightClick(-70.18456, 42.05123);
      expect(preventDefault).not.toHaveBeenCalled();
      expect(writeText).not.toHaveBeenCalled();
      unmount();
    }
  });
});

describe("HarborMap permitAreas and per-type toggles", () => {
  it("renders permit-areas layers, toggles each area and inventory permit type independently, and shows permit area popup on click", () => {
    const withPermits: MapData = {
      ...noSurvey,
      permitAreas: [
        {
          id: "a1",
          name: "Winter storage",
          slug: "winter-storage",
          areaGeom: { type: "Polygon", coordinates: [[[-70.19, 42.04], [-70.18, 42.04], [-70.18, 42.05], [-70.19, 42.05], [-70.19, 42.04]]] },
        },
        {
          id: "a2",
          name: "Beach access",
          slug: "beach-access",
          areaGeom: { type: "Point", coordinates: [-70.185, 42.045] },
        },
      ],
      inventoryGroups: {
        type: "FeatureCollection",
        features: [
          { type: "Feature", geometry: { type: "Point", coordinates: [-70.18, 42.05] }, properties: { id: "g1", label: "Town Beach", open: 2, typeIds: "t1,t2", pointed: false, rootId: "r1", treeSlug: "town-beach" } },
        ],
      },
      inventoryUnits: {
        type: "FeatureCollection",
        features: [
          { type: "Feature", geometry: { type: "Point", coordinates: [-70.181, 42.051] }, properties: { id: "u1", code: "K-1", status: "open", typeIds: "t1", rootId: "r1", treeSlug: "town-beach" } },
          { type: "Feature", geometry: { type: "Point", coordinates: [-70.182, 42.052] }, properties: { id: "u2", code: "S-1", status: "open", typeIds: "t1,t2", rootId: "r1", treeSlug: "town-beach" } },
        ],
      },
      inventoryTypes: [
        { id: "t1", name: "Kayak rack", slug: "kayak-rack" },
        { id: "t2", name: "Dinghy rack", slug: "dinghy-rack" },
      ],
    };

    render(<HarborMap size="full" data={withPermits} brand="#0f172a" />);
    const map = mapMock.last();

    expect(map.getLayer(layerId("", "permit-areas-fill"))).toBeTruthy();
    expect(map.getLayer(layerId("", "permit-areas-line"))).toBeTruthy();
    expect(map.getLayer(layerId("", "permit-areas-pt"))).toBeTruthy();
    expect(map.getLayer(layerId("", "permit-areas-label"))).toBeTruthy();

    const labels = [...panelCard().querySelectorAll("label")].map((l) => l.textContent);
    expect(labels).toEqual(["Winter storage", "Beach access", "Kayak rack", "Dinghy rack"]);

    // Click a permit area polygon -> opens popup
    map.queryRenderedFeatures = (() => [
      { layer: { id: layerId("", "permit-areas-fill") }, properties: { id: "a1", name: "Winter storage", slug: "winter-storage" } },
    ]) as never;
    act(() => map.fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.185, lat: 42.045 } }));
    expect(mapMock.popups).toHaveLength(1);
    expect(mapMock.popups[0].html).toContain("Winter storage");
    expect(mapMock.popups[0].html).toContain("Permit area");

    // Uncheck Kayak rack -> filter keeps t2 (shared u2 stays visible, exclusive u1 hides)
    const kayakCb = [...panelCard().querySelectorAll("label")].find((l) => l.textContent === "Kayak rack")!.querySelector("input") as HTMLInputElement;
    act(() => {
      kayakCb.checked = false;
      kayakCb.dispatchEvent(new Event("change"));
    });
    expect(JSON.stringify(map.filters.get(layerId("", "inventory-units-pt")))).toContain(",t2,");
    expect(JSON.stringify(map.filters.get(layerId("", "inventory-units-pt")))).not.toContain(",t1,");
  });

  it("renders and clears observedPosition marker layer separately from moorings.geom", () => {
    const withMooring: MapData = {
      ...noSurvey,
      moorings: {
        type: "FeatureCollection",
        features: [
          {
            type: "Feature",
            geometry: { type: "Point", coordinates: [-70.18456, 42.05123] },
            properties: { id: "m-1", label: "M-114", status: "assigned" },
          },
        ],
      },
    };

    const { rerender } = render(
      <HarborMap
        size="panel"
        data={withMooring}
        brand="#0f172a"
        observedPosition={{
          id: "chk-1",
          lng: -70.1849,
          lat: 42.0514,
          permittedLng: -70.18456,
          permittedLat: 42.05123,
          offPosition: true,
          distanceM: 33.8,
          toleranceM: 10,
          accuracyM: null,
        }}
      />,
    );

    const map = mapMock.last();
    expect(map.getLayer(OBSERVED_POSITION_POINT_LAYER)).toBeTruthy();
    const obsData = map.getSource(OBSERVED_POSITION_SOURCE)?.data as GeoJSON.FeatureCollection;
    expect((obsData.features[0]?.geometry as GeoJSON.Point).coordinates).toEqual([-70.1849, 42.0514]);
    const mooringsData = map.getSource(layerId("", "moorings"))?.data as GeoJSON.FeatureCollection;
    expect((mooringsData.features[0]?.geometry as GeoJSON.Point).coordinates).toEqual([-70.18456, 42.05123]);

    rerender(<HarborMap size="panel" data={withMooring} brand="#0f172a" observedPosition={null} />);
    expect(map.getLayer(OBSERVED_POSITION_POINT_LAYER)).toBeUndefined();
    expect((map.getSource(layerId("", "moorings"))?.data as GeoJSON.FeatureCollection).features[0]?.geometry).toEqual({
      type: "Point",
      coordinates: [-70.18456, 42.05123],
    });
  });

  it("highlights selectedMooringId, delegates mooring and empty-water taps, and suppresses clicks after pointer drag", () => {
    const withMoorings: MapData = {
      ...noSurvey,
      moorings: {
        type: "FeatureCollection",
        features: [
          {
            type: "Feature",
            geometry: { type: "Point", coordinates: [-70.184, 42.051] },
            properties: { id: "m-1", label: "M-114", status: "available" },
          },
          {
            type: "Feature",
            geometry: { type: "Point", coordinates: [-70.185, 42.052] },
            properties: { id: "m-2", label: "M-115", status: "assigned" },
          },
        ],
      },
    };
    const onSelectMooring = vi.fn();
    const onEmptyWaterClick = vi.fn();

    const { rerender } = render(
      <HarborMap
        size="full"
        data={withMoorings}
        brand="#0f172a"
        selectedMooringId="m-1"
        onSelectMooring={onSelectMooring}
        onEmptyWaterClick={onEmptyWaterClick}
      />,
    );
    const map = mapMock.last();

    expect(map.filters.get(layerId("", "moorings-selected"))).toEqual(["==", ["get", "id"], "m-1"]);

    // Clicking a mooring calls onSelectMooring without opening a raw popup.
    map.queryRenderedFeatures = (() => [
      { layer: { id: layerId("", "moorings-pt") }, properties: { id: "m-2", label: "M-115", status: "assigned" } },
    ]) as never;
    act(() => map.fire("click", { point: { x: 10, y: 10 }, lngLat: { lng: -70.185, lat: 42.052 } }));
    expect(onSelectMooring).toHaveBeenCalledWith({ id: "m-2", label: "M-115", status: "assigned" });
    expect(mapMock.popups).toHaveLength(0);

    // Drag > 6 px suppresses the subsequent click event.
    const gestureTarget = map.getContainer();
    act(() => {
      fireEvent.mouseDown(gestureTarget, { clientX: 100, clientY: 100 });
      fireEvent.mouseMove(gestureTarget, { clientX: 118, clientY: 118 });
      fireEvent.mouseUp(gestureTarget, { clientX: 118, clientY: 118 });
      map.fire("click", { point: { x: 20, y: 20 }, lngLat: { lng: -70.186, lat: 42.053 } });
    });
    expect(onSelectMooring).toHaveBeenCalledTimes(1);
    expect(onEmptyWaterClick).not.toHaveBeenCalled();

    // Non-drag tap on empty water fires onEmptyWaterClick.
    map.queryRenderedFeatures = (() => []) as never;
    act(() => {
      fireEvent.mouseDown(gestureTarget, { clientX: 200, clientY: 200 });
      fireEvent.mouseMove(gestureTarget, { clientX: 202, clientY: 201 });
      fireEvent.mouseUp(gestureTarget, { clientX: 202, clientY: 201 });
      map.fire("click", { point: { x: 202, y: 201 }, lngLat: { lng: -70.187, lat: 42.054 } });
    });
    expect(onEmptyWaterClick).toHaveBeenCalledTimes(1);

    // Clearing selection updates filter and setting onPick disables empty-water callback.
    const onPick = vi.fn();
    rerender(
      <HarborMap
        size="full"
        data={withMoorings}
        brand="#0f172a"
        selectedMooringId={null}
        onPick={onPick}
        onSelectMooring={onSelectMooring}
        onEmptyWaterClick={onEmptyWaterClick}
      />,
    );
    expect(map.filters.get(layerId("", "moorings-selected"))).toEqual(["==", ["get", "id"], ""]);
    act(() => map.fire("click", { point: { x: 30, y: 30 }, lngLat: { lng: -70.187, lat: 42.054 } }));
    expect(onPick).toHaveBeenCalledWith({ kind: "point", lng: -70.187, lat: 42.054 });
    expect(onEmptyWaterClick).toHaveBeenCalledTimes(1);
  });

  it("applies overlapMooringIds onto mooring-circles source in oneMap mode using curPrefix", async () => {
    const withMooring: MapData = {
      ...noSurvey,
      moorings: {
        type: "FeatureCollection",
        features: [
          {
            type: "Feature",
            geometry: { type: "Point", coordinates: [-70.184, 42.051] },
            properties: { id: "m-overlap", label: "M-114", status: "available" },
          },
        ],
      },
    };
    const oneMap = {
      current: "provincetown",
      harbors: [{ slug: "provincetown", brand: "#0f172a", data: withMooring }],
      visible: true,
    };

    render(
      <HarborMap
        size="full"
        data={withMooring}
        brand="#0f172a"
        oneMap={oneMap}
        overlapMooringIds={["m-overlap"]}
      />,
    );
    const map = mapMock.last();
    await waitFor(() => {
      const src = map.getSource("t:provincetown:mooring-circles")?.data as GeoJSON.FeatureCollection | undefined;
      expect(src?.features[0]?.properties?.overlap).toBe(true);
    });
  });
});
