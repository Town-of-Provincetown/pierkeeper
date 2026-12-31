import { act, render, screen } from "@testing-library/react";
import type * as maplibregl from "maplibre-gl";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { FakeMap, mapMock } from "../test/maplibreMock";
import { addCatalogLayer, catalogKey, catalogPopupHTML, removeCatalogLayer, type CatalogLayer } from "./catalogLayers";
import { HarborMap } from "./HarborMap";
import { addLayerToggles } from "./layerToggles";
import type { MapData } from "./useMapData";

vi.mock("maplibre-gl", async () => (await import("../test/maplibreMock")).maplibreModule);

const base = { catalogId: "c1", catalogTitle: "Data Catalog", tileSize: 256 };
const eelgrass: CatalogLayer = {
  ...base, id: "eelgrass", title: "Eelgrass beds", kind: "vector", format: "pmtiles", url: "https://t.example/1/marine.pmtiles", sourceLayer: "eelgrass", minZoom: 10, maxZoom: 16,
  attribution: "<b>MassDEP</b>", draw: { geometry: ["polygon"], color: "#7ab79c", outline: "#3f7d63", opacity: 0.32 }, facts: [{ field: "name", label: "Name" }, { field: "acres", label: "Acres" }],
};
const shore: CatalogLayer = {
  ...base, id: "shore", title: "Shorelines", kind: "vector", format: "pmtiles", url: "https://t.example/1/marine.pmtiles", sourceLayer: "shore", minZoom: 10, maxZoom: 16,
  draw: { geometry: ["line"], color: "#475569", dashed: true, labelField: "name", colorBy: { field: "survey_year", values: [{ value: "1933", label: "Year 1933", color: "#b45309" }] } },
};
const aids: CatalogLayer = { ...shore, id: "aids", title: "Aids", draw: { geometry: ["point"], color: "#0f4c81", labelField: "name" } };
const photo: CatalogLayer = { ...base, id: "photo", title: "Aerial photo", kind: "raster", format: "xyz", url: "https://img.example/{z}/{y}/{x}", minZoom: 14, maxZoom: 18, bounds: [-70.3, 42, -70.1, 42.1] };
const relief: CatalogLayer = { ...base, id: "relief", title: "Relief", kind: "raster", format: "pmtiles", url: "https://t.example/1/relief.pmtiles", minZoom: 10, maxZoom: 14 };

const data = (catalogLayers?: CatalogLayer[]): MapData => ({
  settings: { centerLng: -70.18, centerLat: 42.05, defaultZoom: 14, defaultReservedRadiusM: 15, ownershipVisibility: "occupancy_only" },
  restrictedAreas: { type: "FeatureCollection", features: [] },
  moorings: { type: "FeatureCollection", features: [] },
  mooringFields: { type: "FeatureCollection", features: [] },
  catalogLayers,
});
const fake = () => {
  const map = new FakeMap({ zoom: 12 });
  return { map, ml: map as unknown as maplibregl.Map };
};
const paint = (map: FakeMap, id: string) => (map.getLayer(id) as { paint: Record<string, unknown> }).paint;

beforeEach(() => {
  mapMock.reset();
  localStorage.clear();
});

describe("addCatalogLayer", () => {
  it("draws the colors of the catalog and escapes the credit", () => {
    const { map, ml } = fake();
    for (const l of [eelgrass, shore, aids, photo, relief]) addCatalogLayer(ml, l);
    addCatalogLayer(ml, eelgrass); // a second call changes nothing
    expect(map.getSource("catalog:c1:eelgrass")?.spec).toMatchObject({ type: "vector", url: "pmtiles://https://t.example/1/marine.pmtiles", attribution: "&lt;b&gt;MassDEP&lt;/b&gt;" });
    expect(paint(map, "catalog:c1:eelgrass:fill")).toEqual({ "fill-color": "#7ab79c", "fill-opacity": 0.32 });
    expect(paint(map, "catalog:c1:eelgrass:line")["line-color"]).toBe("#3f7d63");
    expect(paint(map, "catalog:c1:shore:line")).toMatchObject({ "line-color": ["match", ["to-string", ["get", "survey_year"]], "1933", "#b45309", "#475569"], "line-dasharray": [3, 2] });
    expect(map.getLayer("catalog:c1:aids:pt")).toBeTruthy();
    expect(map.getSource("catalog:c1:photo")?.spec).toMatchObject({ type: "raster", tiles: [photo.url], minzoom: 14, bounds: photo.bounds });
    expect(map.getSource("catalog:c1:relief")?.spec).toMatchObject({ type: "raster", url: "pmtiles://https://t.example/1/relief.pmtiles" });
    // The pictures are below the lines and shapes, also when a person turns them on last.
    const order = map.getLayersOrder();
    expect(order.indexOf("catalog:c1:photo:raster")).toBeLessThan(order.indexOf("catalog:c1:eelgrass:fill"));
    removeCatalogLayer(ml, shore);
    expect(map.getSource("catalog:c1:shore")).toBeUndefined();
    expect(map.getLayer("catalog:c1:shore:label")).toBeUndefined();
  });

  it("escapes every value in the card and leaves out empty facts", () => {
    const html = catalogPopupHTML(eelgrass, { name: "<img src=x>", acres: 3.14159 });
    expect(html).toContain("&lt;img src=x&gt;");
    expect(html).toContain("3.14");
    expect(catalogPopupHTML(eelgrass, { name: null, acres: 2 })).not.toContain("Name");
  });
});

describe("the catalog rows of Map layers", () => {
  const box = (map: FakeMap, title: string) =>
    [...map.controls[0].element!.querySelectorAll("label")].find((l) => l.textContent!.includes(title))!.querySelector("input")!;
  const flip = (el: HTMLInputElement, on: boolean) => {
    el.checked = on;
    el.onchange!(new Event("change"));
  };

  it("starts off, loads a layer when it is turned on, and always follows the latest file", () => {
    const { map, ml } = fake();
    const toggles = addLayerToggles(ml, { data: data([eelgrass, shore, photo]) });
    const panel = map.controls[0].element!;
    expect(panel.textContent).toContain("Data Catalog");
    expect(map.sources.size).toBe(0);

    flip(box(map, "Eelgrass beds"), true);
    expect(map.getSource("catalog:c1:eelgrass")).toBeTruthy();
    flip(box(map, "Shorelines"), true);
    const legend = [...panel.querySelectorAll("div")].find((d) => d.children.length === 1 && d.textContent === "Year 1933")!;
    expect(legend).toBeTruthy();

    // The photo has tiles from zoom 13: the row says so until the person is near enough.
    flip(box(map, "Aerial photo"), true);
    expect(panel.textContent).toContain("zoom in");
    map.jumpTo({ zoom: 15 });
    map.fire("zoomend");
    expect(panel.textContent).not.toContain("zoom in");

    // The same data changes nothing. A newer file replaces the old one and stays on.
    const added = map.addedLayers.length;
    toggles.refresh(data([eelgrass, shore, photo]));
    expect(map.addedLayers).toHaveLength(added);
    toggles.refresh(data([{ ...eelgrass, url: "https://t.example/2/marine.pmtiles" }, photo]));
    expect(map.getSource("catalog:c1:eelgrass")?.spec).toMatchObject({ url: "pmtiles://https://t.example/2/marine.pmtiles" });
    expect(map.getSource("catalog:c1:shore")).toBeUndefined();
    expect(panel.textContent).not.toContain("Shorelines");

    flip(box(map, "Aerial photo"), false);
    expect(map.getSource("catalog:c1:photo")).toBeUndefined();
    toggles.dispose();
    expect(map.sources.size).toBe(0);

    // The choice is remembered.
    const again = fake();
    addLayerToggles(again.ml, { data: data([eelgrass, photo]) });
    expect([...again.map.sources.keys()]).toEqual([catalogKey(eelgrass)]);
  });
});

describe("HarborMap with catalog layers", () => {
  const hit = (id: string) => [{ layer: { id }, properties: { name: "Bed 7", acres: 12 } }];

  it("shows the card of a clicked feature, but not on a drawing page", () => {
    const click = (hits: unknown[]) => {
      const map = mapMock.last();
      map.queryRenderedFeatures = (() => hits) as never;
      act(() => map.fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.18, lat: 42.05 } }));
    };
    const { unmount } = render(<HarborMap size="panel" data={data([eelgrass])} brand="#0f172a" />);
    click(hit("catalog:c1:eelgrass:fill"));
    expect(mapMock.popups).toHaveLength(1);
    expect(mapMock.popups[0].html).toContain("Bed 7");
    unmount();
    render(<HarborMap size="panel" data={data([eelgrass])} brand="#0f172a" onReady={() => {}} />);
    click(hit("catalog:c1:eelgrass:fill"));
    expect(mapMock.popups).toHaveLength(1);
  });

  it("tells an admin what the catalog has at the pin, also for a layer that is off", () => {
    const pin = { lng: -70.18, lat: 42.05, radiusM: 10, valid: null };
    const layers = data([eelgrass, photo]);
    const view = render(<HarborMap size="panel" data={layers} brand="#0f172a" admin />);
    const map = mapMock.last();
    expect(map.getSource("probe:catalog:c1:eelgrass")).toBeUndefined();

    let hits: unknown[] = [];
    map.queryRenderedFeatures = (() => hits) as never;
    view.rerender(<HarborMap size="panel" data={layers} brand="#0f172a" admin pin={pin} />);
    expect(paint(map, "probe:catalog:c1:eelgrass:fill")["fill-opacity"]).toBe(0);
    expect(screen.getByRole("status", { name: "Catalog data at the pin" })).toHaveTextContent("No catalog data at the pin");
    hits = hit("probe:catalog:c1:eelgrass:fill");
    act(() => map.fire("idle"));
    expect(screen.getByRole("status", { name: "Catalog data at the pin" })).toHaveTextContent("Eelgrass beds · Name Bed 7 · Acres 12");

    // Too far out for the tiles: no answer, not a wrong one.
    map.jumpTo({ zoom: 6 });
    act(() => map.fire("idle"));
    expect(screen.queryByRole("status", { name: "Catalog data at the pin" })).not.toBeInTheDocument();
    view.rerender(<HarborMap size="panel" data={layers} brand="#0f172a" admin pin={null} />);
    expect(map.getSource("probe:catalog:c1:eelgrass")).toBeUndefined();

    // A visitor who places a pin gets no readout.
    view.unmount();
    render(<HarborMap size="panel" data={layers} brand="#0f172a" pin={pin} />);
    expect(mapMock.last().getSource("probe:catalog:c1:eelgrass")).toBeUndefined();
  });

  it("tells an admin on a drawing page what the catalog has under the pointer, before the click", () => {
    render(<HarborMap size="full" data={data([eelgrass])} brand="#0f172a" admin onReady={() => {}} />);
    const map = mapMock.last();
    expect(map.getSource("probe:catalog:c1:eelgrass")).toBeTruthy(); // the tiles load first
    expect(map.getSource("probe:catalog:c1:eelgrass")?.spec).toMatchObject({ attribution: undefined });
    let hits: unknown[] = [];
    map.queryRenderedFeatures = (() => hits) as never;
    const move = (lng: number) => act(() => map.fire("mousemove", { point: { x: 0, y: 0 }, lngLat: { lng, lat: 42.05 } }));
    move(-70.18);
    expect(screen.queryByText(/No catalog data/)).not.toBeInTheDocument(); // empty water stays quiet
    hits = hit("probe:catalog:c1:eelgrass:fill");
    move(-70.181);
    expect(screen.getByRole("note", { name: "Catalog data at the pointer" })).toHaveTextContent("Eelgrass beds · Name Bed 7");
  });
});
