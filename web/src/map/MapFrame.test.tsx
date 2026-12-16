import { StrictMode } from "react";
import { describe, it, expect, beforeEach, vi } from "vitest";
import { act, render, screen, waitFor } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { Route, Routes, useNavigate } from "react-router";
import { chartStyle } from "./basemap";

// The one map across the pages: one MapLibre map, kept through a town switch and through a page
// without a big map (docs/architecture/maps.md, "One map"). It runs the real ContextShell, the
// real frame and the real switchContext; MapLibre is the shared fake.
vi.mock("maplibre-gl", async () => (await import("../test/maplibreMock")).maplibreModule);

import { ContextShell } from "../tenant/ContextShell";
import { switchContext, useContextSlug } from "../tenant/context";
import { useFrameMap } from "./useFrameMap";
import { HarborMap } from "./HarborMap";
import { OTHER_TOWN_FADE } from "./featureStyles";
import { resetRegionCache } from "./useRegionTowns";
import { FakeNavigationControl, mapMock } from "../test/maplibreMock";
import { server } from "../test/server";
import type { MapData } from "./useMapData";

const square = (lng: number, lat: number): GeoJSON.Polygon => ({
  type: "Polygon",
  coordinates: [[[lng - 0.1, lat - 0.1], [lng + 0.1, lat - 0.1], [lng + 0.1, lat + 0.1], [lng - 0.1, lat + 0.1], [lng - 0.1, lat - 0.1]]],
});
const town = (slug: string, lng: number, color: string): GeoJSON.Feature => ({
  type: "Feature",
  geometry: square(lng, 42.05),
  properties: { name: slug, slug, color },
});
const towns = { type: "FeatureCollection", features: [town("provincetown", -70.2, "#0369a1"), town("truro", -70.1, "#b91c1c")] };
const harborOf = (id: string, lng: number): MapData => ({
  settings: { defaultZoom: 12, defaultReservedRadiusM: 15, ownershipVisibility: "occupancy_only", centerLng: -70.2, centerLat: 42.05 },
  harbors: { type: "FeatureCollection", features: [] },
  restrictedAreas: null,
  mooringFields: null,
  moorings: { type: "FeatureCollection", features: [{ type: "Feature", geometry: { type: "Point", coordinates: [lng, 42.05] }, properties: { id, label: id, status: "available" } }] },
});
// One data object for each town, so a page gives the frame the same object on every render.
const harbors: Record<string, MapData> = { provincetown: harborOf("p-1", -70.2), truro: harborOf("t-1", -70.1) };

// A page that shows the big map: a town's home, or (at the root) the towns only.
function MapPage() {
  const slug = useContextSlug();
  const slot = useFrameMap({
    identity: "anon",
    brand: "#0f172a",
    layers: slug ? "harbor" : "none",
    start: slug ? undefined : { center: [-70.9, 43.2], zoom: 6 },
    data: slug ? harbors[slug] : undefined,
  });
  return <div ref={slot} data-testid="slot" />;
}
// A page like the root map: it has a start view and a box to frame.
function FitPage() {
  const go = useNavigate();
  const slot = useFrameMap({ identity: "anon", brand: "#0f172a", layers: "none", start: { center: [-70.9, 43.2], zoom: 6 }, fit: [-70.3, 41.9, -70.1, 42.1] });
  return (
    <>
      <div ref={slot} data-testid="slot" />
      <button onClick={() => go("/")}>to the town map</button>
    </>
  );
}
function OtherPage() {
  const go = useNavigate();
  return <button onClick={() => go("/")}>back to the map</button>;
}
function Nav() {
  const go = useNavigate();
  return <button onClick={() => go("/other")}>to another page</button>;
}
function app() {
  return (
    <ContextShell>
      <Nav />
      <Routes>
        <Route path="/" element={<MapPage />} />
        <Route path="/other" element={<OtherPage />} />
        <Route path="/fit" element={<FitPage />} />
      </Routes>
    </ContextShell>
  );
}

const park = () => screen.getByTestId("map-frame-park");
const frameMap = () => mapMock.maps[0];

beforeEach(() => {
  mapMock.reset();
  resetRegionCache();
  localStorage.clear();
  server.use(
    http.get("*/api/v1/towns", () => HttpResponse.json(towns)),
    http.get("*/provincetown/api/v1/map", () => HttpResponse.json(harbors.provincetown)),
    http.get("*/truro/api/v1/map", () => HttpResponse.json(harbors.truro)),
    http.get("*/api/v1/inventory/available", () => HttpResponse.json([])),
  );
});

describe("the one map across a town switch", () => {
  async function inProvincetown() {
    render(app());
    await waitFor(() => expect(mapMock.maps[0]?.getLayer("t:truro:moorings-pt")).toBeTruthy());
    await waitFor(() => expect(frameMap().getLayer("t:provincetown:moorings-pt")).toBeTruthy());
    return frameMap();
  }

  it("keeps one map, its view and its layers; the old town fades and the new town brightens", async () => {
    const map = await inProvincetown();
    const paint = (id: string) => map.getLayer(id)!.paint as Record<string, unknown>;
    expect(paint("t:truro:moorings-pt")["circle-opacity"]).toBe(OTHER_TOWN_FADE);
    expect(paint("t:provincetown:moorings-pt")["circle-opacity"]).toBeUndefined();
    const view = { center: map.getCenter(), zoom: map.getZoom() };
    const added = [...map.addedLayers];
    map.paintSets.length = 0;

    act(() => switchContext("/truro/"));

    // Truro brightens and Provincetown fades, with setPaintProperty (MapLibre animates it).
    const last = (id: string, prop: string) => map.paintSets.filter((x) => x.id === id && x.prop === prop).at(-1)?.value;
    await waitFor(() => expect(last("t:truro:moorings-pt", "circle-opacity")).toBe(1));
    expect(last("t:provincetown:moorings-pt", "circle-opacity")).toBe(OTHER_TOWN_FADE);
    expect(last("t:provincetown:approved-fill", "fill-opacity") ?? OTHER_TOWN_FADE * 0.18).toBeCloseTo(OTHER_TOWN_FADE * 0.18);
    // The outline of the new current town is the strong one.
    expect(JSON.stringify(map.getLayer("towns-line")!.paint)).toContain('"truro"');

    // One map, never rebuilt; no layer left, none added again; the camera did not move.
    expect(mapMock.maps).toHaveLength(1);
    expect(map.removed).toBe(false);
    expect(map.removedLayers.filter((id) => !/raster/.test(id))).toEqual([]);
    expect(map.addedLayers.filter((id) => !/raster/.test(id) && !added.includes(id))).toEqual([]);
    expect(map.getLayer("t:provincetown:moorings-pt")).toBeTruthy();
    expect(map.getLayer("t:truro:moorings-pt")).toBeTruthy();
    expect(map.fitted).toBeNull();
    expect(map.getCenter()).toEqual(view.center);
    expect(map.getZoom()).toBe(view.zoom);
    expect(window.location.pathname).toBe("/truro/");
  });

  it("never draws the old town's data as the new town after a switch", async () => {
    const map = await inProvincetown();
    // Every data set that Truro's mooring source gets from now on.
    const src = map.getSource("t:truro:moorings") as unknown as { data: unknown; setData: (d: unknown) => void };
    const sets: unknown[] = [];
    const real = src.setData;
    src.setData = (d: unknown) => {
      sets.push(d);
      real(d);
    };
    act(() => switchContext("/truro/"));
    await waitFor(() => expect(map.paintSets.some((x) => x.id === "t:truro:moorings-pt" && x.value === 1)).toBe(true));
    const ids = sets.flatMap((d) => (d as GeoJSON.FeatureCollection).features.map((f) => f.properties?.id));
    expect(ids).not.toContain("p-1");
    expect((src.data as GeoJSON.FeatureCollection).features[0].properties?.id).toBe("t-1");
  });

  it("never removes either town while the new town's page loads", async () => {
    const map = await inProvincetown();
    const removed = vi.spyOn(map, "removeLayer");
    act(() => switchContext("/truro/"));
    // The new page has not read its data yet; both towns are still drawn.
    expect(map.getLayer("t:provincetown:moorings-pt")).toBeTruthy();
    expect(map.getLayer("t:truro:moorings-pt")).toBeTruthy();
    await waitFor(() => expect(map.paintSets.some((x) => x.id === "t:truro:moorings-pt" && x.value === 1)).toBe(true));
    expect(removed).not.toHaveBeenCalled();
  });

  it("brightens a town again when Back returns to it, on the same map", async () => {
    const map = await inProvincetown();
    act(() => switchContext("/truro/"));
    await waitFor(() => expect(map.paintSets.some((x) => x.id === "t:truro:moorings-pt" && x.value === 1)).toBe(true));
    map.paintSets.length = 0;
    act(() => window.history.back());
    await waitFor(() => expect(window.location.pathname).toBe("/provincetown/"));
    await waitFor(() => expect(map.paintSets.some((x) => x.id === "t:provincetown:moorings-pt" && x.value === 1)).toBe(true));
    expect(map.paintSets.filter((x) => x.id === "t:truro:moorings-pt").at(-1)?.value).toBe(OTHER_TOWN_FADE);
    expect(mapMock.maps).toHaveLength(1);
  });

  it("keeps the view the person chose after a click that opens another town", async () => {
    const map = await inProvincetown();
    act(() => {
      map.jumpTo({ center: [-70.12, 42.07], zoom: 13.5 });
      map.fire("moveend", {});
    });
    map.queryRenderedFeatures = (() => [{ layer: { id: "towns-fill" }, properties: { slug: "truro", name: "truro" } }]) as never;
    act(() => map.fire("click", { point: { x: 1, y: 1 }, lngLat: { lng: -70.12, lat: 42.07 } }));
    await waitFor(() => expect(window.location.pathname).toBe("/truro/"));
    expect(map.getCenter()).toEqual({ lng: -70.12, lat: 42.07 });
    expect(map.getZoom()).toBe(13.5);
    expect(mapMock.maps).toHaveLength(1);
    expect(mapMock.popups).toHaveLength(0);
  });
});

describe("the one map on a page without a big map", () => {
  it("stays mounted and hidden, and measures itself again when it shows again", async () => {
    render(app());
    await waitFor(() => expect(mapMock.maps).toHaveLength(1));
    const map = frameMap();
    const host = screen.getByTestId("slot").firstElementChild as HTMLElement;
    expect(host).toBeTruthy();
    expect(park().contains(host)).toBe(false);

    act(() => screen.getByRole("button", { name: "to another page" }).click());
    await screen.findByRole("button", { name: "back to the map" });
    // Hidden: the map is in the park (visibility: hidden), not removed.
    expect(park().contains(host)).toBe(true);
    expect(park().style.visibility).toBe("hidden");
    expect(map.removed).toBe(false);
    expect(mapMock.maps).toHaveLength(1);
    const resizes = map.resizes;

    act(() => screen.getByRole("button", { name: "back to the map" }).click());
    await waitFor(() => expect(screen.getByTestId("slot").contains(host)).toBe(true));
    await waitFor(() => expect(map.resizes).toBe(resizes + 1));
    expect(mapMock.maps).toHaveLength(1);
  });

  it("creates no map, and reads no towns, until a page shows it", async () => {
    window.history.replaceState(null, "", "/provincetown/other");
    let townsRead = 0;
    server.use(http.get("*/api/v1/towns", () => (townsRead++, HttpResponse.json(towns))));
    render(app());
    await screen.findByRole("button", { name: "back to the map" });
    expect(mapMock.maps).toHaveLength(0);
    expect(townsRead).toBe(0);
    act(() => screen.getByRole("button", { name: "back to the map" }).click());
    await waitFor(() => expect(mapMock.maps).toHaveLength(1));
    await waitFor(() => expect(townsRead).toBe(1));
  });

  it("keeps the view when the home map comes back after another page", async () => {
    render(app());
    await waitFor(() => expect(mapMock.maps).toHaveLength(1));
    const map = frameMap();
    act(() => {
      map.jumpTo({ center: [-70.0, 42.0], zoom: 9 });
      map.fire("moveend", {});
    });
    act(() => screen.getByRole("button", { name: "to another page" }).click());
    await screen.findByRole("button", { name: "back to the map" });
    act(() => screen.getByRole("button", { name: "back to the map" }).click());
    await waitFor(() => expect(screen.getByTestId("slot").firstElementChild).toBeTruthy());
    expect(map.getCenter()).toEqual({ lng: -70.0, lat: 42.0 });
    expect(map.getZoom()).toBe(9);
  });
});

describe("the box to frame (fit)", () => {
  it("frames once when the page with a start view made the map", async () => {
    window.history.replaceState(null, "", "/provincetown/fit");
    render(app());
    await waitFor(() => expect(mapMock.maps[0]?.fitted).not.toBeNull());
    expect(mapMock.maps[0].options.center).toEqual([-70.9, 43.2]);
  });

  it("does not frame a map that a town page made and the person has already seen", async () => {
    render(app());
    await waitFor(() => expect(mapMock.maps).toHaveLength(1));
    act(() => screen.getByRole("button", { name: "to another page" }).click());
    await screen.findByRole("button", { name: "back to the map" });
    act(() => switchContext("/provincetown/fit"));
    await screen.findByRole("button", { name: "to the town map" });
    // The view never jumps: the box is ignored, whatever page comes next.
    expect(frameMap().fitted).toBeNull();
    expect(mapMock.maps).toHaveLength(1);
  });
});

describe("the maps of the editors and the pickers", () => {
  const data: MapData = harbors.provincetown;

  it("keep their own map next to the one map", async () => {
    render(
      <ContextShell>
        <Routes>
          <Route path="/" element={<MapPage />} />
        </Routes>
        <HarborMap size="panel" data={data} brand="#0f172a" label="Editor map" />
      </ContextShell>,
    );
    await waitFor(() => expect(mapMock.maps).toHaveLength(2));
    // The editor's map has no towns on it; only the frame's map has the prefix of a town.
    await waitFor(() => expect(mapMock.maps.some((m) => m.getLayer("t:provincetown:moorings-pt"))).toBe(true));
    const framed = mapMock.maps.find((m) => m.getLayer("t:provincetown:moorings-pt"))!;
    const editor = mapMock.maps.find((m) => m !== framed)!;
    expect([...editor.layers.keys()].some((id) => id.startsWith("t:"))).toBe(false);
    expect(editor.getLayer("moorings-pt")).toBeTruthy();
    expect(framed.getLayer("t:provincetown:moorings-pt")).toBeTruthy();
  });
});

describe("React StrictMode", () => {
  it("leaves one live map for the frame after the double mount", async () => {
    render(<StrictMode>{app()}</StrictMode>);
    await waitFor(() => expect(mapMock.maps.some((m) => !m.removed && m.getLayer("t:provincetown:moorings-pt"))).toBe(true));
    expect(mapMock.maps.filter((m) => !m.removed)).toHaveLength(1);
  });
});

describe("MapFrame chart options forwarding", () => {
  it("forwards baseStyle, showTownMarks, selectedTown, onSelectTown, and flyTo", async () => {
    const onSelectTown = vi.fn();
    function ChartPage() {
      const slot = useFrameMap({
        identity: "anon",
        brand: "#0D1B1E",
        layers: "none",
        baseStyle: "chart",
        showTownMarks: true,
        selectedTown: "provincetown",
        onSelectTown,
        flyTo: { center: [-70.18, 41.78], zoom: 9.5, seq: 1 },
        start: { center: [-70.9, 43.2], zoom: 6 },
      });
      return <div ref={slot} data-testid="chart-slot" />;
    }
    render(
      <ContextShell>
        <Routes>
          <Route path="/" element={<ChartPage />} />
        </Routes>
      </ContextShell>,
    );

    await waitFor(() => expect(mapMock.maps).toHaveLength(1));
    const map = frameMap();
    expect(map.options.style).toBe(chartStyle);
    await waitFor(() => expect(map.getLayer("towns-hover-glow")).toBeTruthy());
    expect(map.getLayer("towns-dots")).toBeUndefined();
    expect(map.getLayer("towns-selected-glow")).toBeTruthy();
    expect(JSON.stringify(map.filters.get("towns-selected-glow") ?? map.getLayer("towns-selected-glow")?.filter)).toContain("provincetown");
    expect(map.eases.some((e) => e.center?.[0] === -70.18 && (e as { zoom?: number }).zoom === 9.5)).toBe(true);

    map.queryRenderedFeatures = (() => [
      { layer: { id: "towns-fill" }, properties: towns.features[0].properties },
    ]) as never;
    act(() => map.fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.2, lat: 42.05 } }));
    expect(onSelectTown).toHaveBeenCalledWith(towns.features[0]);

    // MapFrame mounts zoom, recenter, 3D, and base map controls at bottom-right.
    expect(document.querySelector('[data-controls-position="bottom-right"]')).toBeInTheDocument();
    expect(map.controls.filter((c) => c.control instanceof FakeNavigationControl)[0]?.position).toBe("bottom-right");
    expect(map.controls.find((c) => c.element?.classList.contains("pk-recenter-ctrl"))?.position).toBe("bottom-right");
    expect(map.controls.find((c) => c.element?.querySelector('[data-map-recenter="true"]'))?.position).toBe("bottom-right");
    expect(map.controls.find((c) => c.element?.classList.contains("pk-3d-ctrl"))?.position).toBe("bottom-right");
    expect(map.controls.find((c) => c.element?.classList.contains("map-basemap"))?.position).toBe("bottom-right");
  });

  it("merges host options over page options in the same town and updates overlapMooringIds cleanly", async () => {
    const onSelectMooring = vi.fn();
    const onEmptyWaterClick = vi.fn();
    const onPick = vi.fn();
    const { useFrameHost } = await import("./useFrameMap");

    function DualMount({ overlap }: { overlap: string[] }) {
      const pageSlot = useFrameMap({
        identity: "admin",
        brand: "#0f172a",
        layers: "harbor",
        data: harbors.provincetown,
      });
      const hostSlot = useFrameHost({
        identity: "admin",
        brand: "#0f172a",
        layers: "harbor",
        data: harbors.provincetown,
        controlsHidden: false,
        selectedMooringId: "p-1",
        overlapMooringIds: overlap,
        onSelectMooring,
        onEmptyWaterClick,
        onPick,
        pin: { lng: -70.2, lat: 42.05, radiusM: 15, valid: true },
      });
      return (
        <>
          <div ref={pageSlot} data-testid="page-slot" />
          <div ref={hostSlot} data-testid="host-slot" />
        </>
      );
    }

    const { rerender } = render(
      <ContextShell>
        <Routes>
          <Route path="/" element={<DualMount overlap={["p-1"]} />} />
        </Routes>
      </ContextShell>,
    );

    await waitFor(() => expect(mapMock.maps).toHaveLength(1));
    const map = frameMap();
    await waitFor(() =>
      expect(map.filters.get("t:provincetown:moorings-selected")).toEqual(["==", ["get", "id"], "p-1"]),
    );
    const circleOverlap = () => {
      const src = map.getSource("t:provincetown:mooring-circles")?.data as GeoJSON.FeatureCollection | undefined;
      return src?.features[0]?.properties?.overlap;
    };
    await waitFor(() => expect(circleOverlap()).toBe(true));

    rerender(
      <ContextShell>
        <Routes>
          <Route path="/" element={<DualMount overlap={[]} />} />
        </Routes>
      </ContextShell>,
    );
    await waitFor(() => expect(circleOverlap()).toBe(false));

    act(() => map.fire("click", { point: { x: 1, y: 1 }, lngLat: { lng: -70.2, lat: 42.05 } }));
    expect(onPick).toHaveBeenCalledTimes(1);
  });
});
