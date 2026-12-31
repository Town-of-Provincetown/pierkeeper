import type * as maplibregl from "maplibre-gl";
import type { components } from "@harbor/core";
import { ensurePmtilesProtocol } from "./basemap";
import { esc } from "./harborLayers";
import { HARBOR_LAYER_NAMES, HARBOR_RASTER_LAYER_NAMES, layerId, OWN_PREFIX } from "./layerIds";

// The layers of public data catalogs (docs/architecture/maps.md, "Catalog layers"). A super user
// approves a catalog, the admins of an organization choose layers, and GET /map gives the chosen
// ones with the address of the latest file. The catalog sets the colors and the legend.
export type CatalogLayer = components["schemas"]["CatalogLayer"];

// catalogKey names one layer in the panel and in the saved choices.
export function catalogKey(l: CatalogLayer): string {
  return `catalog:${l.catalogId}:${l.id}`;
}

// The probe copy of a layer draws nothing. It loads the tiles, so the map can say what the
// catalog has at a pin while the layer is off.
export type CatalogDrawMode = "show" | "probe";
const PARTS = ["raster", "fill", "line", "pt", "label"] as const;
type Part = (typeof PARTS)[number];

function sourceId(l: CatalogLayer, mode: CatalogDrawMode): string {
  return (mode === "probe" ? "probe:" : "") + catalogKey(l);
}
function partId(l: CatalogLayer, part: Part, mode: CatalogDrawMode): string {
  return `${sourceId(l, mode)}:${part}`;
}

// catalogColor is the MapLibre color of a feature: one color, or one for each legend value.
export function catalogColor(l: CatalogLayer): unknown {
  const d = l.draw!;
  if (!d.colorBy) return d.color;
  return ["match", ["to-string", ["get", d.colorBy.field]], ...d.colorBy.values.flatMap((v) => [v.value, v.color]), d.color];
}

const isKind = (...types: string[]) => ["in", ["geometry-type"], ["literal", types]];

// firstMinZoom is the zoom from which the layer has tiles. A 256 px tile loads one level early.
export function firstMinZoom(l: CatalogLayer): number {
  return l.kind === "raster" && l.tileSize === 256 ? l.minZoom - 1 : l.minZoom;
}

// addCatalogLayer adds the source and the layers when a person turns the layer on. They go
// below the harbor of this prefix, so moorings stay on top. A picture goes below
// the depth and below the lines and shapes of the catalogs too.
export function addCatalogLayer(map: maplibregl.Map, l: CatalogLayer, prefix: string = OWN_PREFIX, mode: CatalogDrawMode = "show"): void {
  const src = sourceId(l, mode);
  if (map.getSource(src)) return;
  // The invisible copy draws nothing, so it adds no credit line to the map.
  const attribution = mode === "show" && l.attribution ? esc(l.attribution) : undefined;
  if (l.format === "pmtiles") {
    ensurePmtilesProtocol();
    const url = `pmtiles://${l.url}`;
    map.addSource(src, l.kind === "raster" ? { type: "raster", url, tileSize: l.tileSize, attribution } : { type: "vector", url, attribution });
  } else {
    map.addSource(src, {
      type: "raster",
      tiles: [l.url],
      tileSize: l.tileSize,
      minzoom: l.minZoom,
      maxzoom: l.maxZoom,
      attribution,
      ...(l.bounds?.length === 4 ? { bounds: l.bounds as [number, number, number, number] } : {}),
    });
  }
  const names = l.kind === "raster" ? [...HARBOR_RASTER_LAYER_NAMES, ...HARBOR_LAYER_NAMES] : HARBOR_LAYER_NAMES;
  const above = new Set(names.map((n) => layerId(prefix, n)));
  const isCatalogVector = (id: string) => /^(probe:)?catalog:.*:(fill|line|pt|label)$/.test(id);
  const below = map.getLayersOrder().find((id) => above.has(id) || (l.kind === "raster" && isCatalogVector(id)));
  const add = (part: Part, layer: Record<string, unknown>) =>
    map.addLayer({ id: partId(l, part, mode), source: src, ...layer } as unknown as maplibregl.LayerSpecification, below);

  if (l.kind === "raster") {
    add("raster", { type: "raster" });
    return;
  }
  const d = l.draw;
  if (!d) return;
  const vector = { "source-layer": l.sourceLayer };
  const color = catalogColor(l);
  const seen = mode === "probe" ? 0 : 1;
  const has = (g: string) => d.geometry.includes(g);
  if (has("polygon")) {
    add("fill", { ...vector, type: "fill", filter: isKind("Polygon", "MultiPolygon"), paint: { "fill-color": color, "fill-opacity": (d.opacity || 0.35) * seen } });
  }
  if (has("polygon") || has("line")) {
    add("line", {
      ...vector,
      type: "line",
      filter: isKind(...(has("polygon") ? ["Polygon", "MultiPolygon"] : []), ...(has("line") ? ["LineString", "MultiLineString"] : [])),
      paint: { "line-color": d.outline || color, "line-width": d.width || (has("line") ? 2 : 1), "line-opacity": seen, ...(d.dashed ? { "line-dasharray": [3, 2] } : {}) },
    });
  }
  if (has("point")) {
    add("pt", {
      ...vector,
      type: "circle",
      filter: isKind("Point", "MultiPoint"),
      paint: { "circle-color": color, "circle-radius": 5, "circle-stroke-color": "#ffffff", "circle-stroke-width": 1.5, "circle-opacity": seen, "circle-stroke-opacity": seen },
    });
  }
  if (d.labelField && mode === "show") {
    const alongLine = has("line") && !has("point");
    add("label", {
      ...vector,
      type: "symbol",
      minzoom: 13,
      filter: ["has", d.labelField],
      layout: {
        "text-field": ["to-string", ["get", d.labelField]],
        "text-font": ["Noto Sans Regular"],
        "text-size": 11,
        ...(alongLine ? { "symbol-placement": "line" } : { "text-offset": [0, 0.9], "text-anchor": "top" }),
      },
      paint: { "text-color": "#334155", "text-halo-color": "#ffffff", "text-halo-width": 1.5 },
    });
  }
}

// removeCatalogLayer takes the layer and its source off the map.
export function removeCatalogLayer(map: maplibregl.Map, l: CatalogLayer, mode: CatalogDrawMode = "show"): void {
  for (const part of [...PARTS].reverse()) {
    const id = partId(l, part, mode);
    if (map.getLayer(id)) map.removeLayer(id);
  }
  const src = sourceId(l, mode);
  if (map.getSource(src)) map.removeSource(src);
}

// catalogHitIds gives the layers on the map that answer a click.
export function catalogHitIds(map: maplibregl.Map, layers: CatalogLayer[] | undefined, mode: CatalogDrawMode = "show"): string[] {
  return (layers ?? []).flatMap((l) => (["pt", "line", "fill"] as const).map((p) => partId(l, p, mode))).filter((id) => map.getLayer(id));
}

// catalogLayerOf finds the catalog layer of a rendered feature by its MapLibre layer id.
export function catalogLayerOf(layers: CatalogLayer[] | undefined, id: string): CatalogLayer | undefined {
  const key = id.replace(/^probe:/, "").replace(/:[a-z]+$/, "");
  return layers?.find((l) => catalogKey(l) === key);
}

function factText(v: unknown): string {
  if (v === null || v === undefined) return "";
  if (typeof v === "number") return Number.isInteger(v) ? String(v) : v.toFixed(2);
  return String(v).trim();
}

// catalogFacts gives the facts of a feature that have a value, in the catalog's order.
export function catalogFacts(l: CatalogLayer, props: Record<string, unknown>): { label: string; value: string }[] {
  return (l.facts ?? []).map((f) => ({ label: f.label, value: factText(props[f.field]) })).filter((f) => f.value !== "");
}

// catalogPopupHTML is the card of a clicked feature. Every value comes from an outside file, so
// every value goes through esc.
export function catalogPopupHTML(l: CatalogLayer, props: Record<string, unknown>): string {
  const rows = catalogFacts(l, props).map((f) => `<div><span style="color:#5F7075">${esc(f.label)}:</span> ${esc(f.value)}</div>`);
  return `<div style="font:13px/1.45 Geist,system-ui,-apple-system,sans-serif;color:#0D1B1E"><b>${esc(l.title)}</b>${rows.join("")}<div style="color:#5F7075;font-size:11px;margin-top:4px">${esc(l.catalogTitle)}</div></div>`;
}
