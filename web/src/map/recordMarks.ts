import type * as maplibregl from "maplibre-gl";
import type { HarborLayerName } from "./layerIds";
import { setLayerStrength, upsertSource } from "./harborLayers";

// The records of the page in the Console, drawn on the one map (docs/architecture/maps.md, "The
// records of the Console page"). They have their own source and layers, so they show when a person
// turned their harbor layer off, and when GET /map does not hold them (an archived PATON).

/** How the chart draws the point of a record: a dot with two colors, or an icon of the map. */
export type ChartMark = { fill: string; stroke: string } | { icon: string };

export type RecordMarks = {
  // One feature for each shape. Properties: id, label, and fill and stroke, or icon.
  features: GeoJSON.FeatureCollection;
  // "list": the records of a List Page. The other harbor records fade.
  // "record": the one open record, with the magenta halo. Nothing fades.
  mode: "list" | "record";
};

export const RECORD_MARKS_SOURCE = "console-records";
export const RECORD_MARKS_LAYERS = {
  areaFill: "console-records-fill",
  areaLine: "console-records-line",
  halo: "console-records-halo",
  dot: "console-records-dot",
  icon: "console-records-icon",
  label: "console-records-label",
} as const;
// The layers that answer a click, the points before the areas.
export const RECORD_POINT_LAYERS = [RECORD_MARKS_LAYERS.icon, RECORD_MARKS_LAYERS.dot] as const;

const DARK = "#0D1B1E";
const PAPER = "#FBFCFB";
const MAGENTA = "#C8197C";
const NONE: GeoJSON.FeatureCollection = { type: "FeatureCollection", features: [] };

/** The strength of the other records when the Console page shows its own. Their labels go away. */
export const CONTEXT_FADE = 0.3;
const CONTEXT_MARKS: HarborLayerName[] = [
  "moorings-pt", "mooring-circles-fill", "mooring-circles-line", "patons-pt", "mooring-blocks-pt",
  "mooring-field-fill", "mooring-field-line", "restricted-fill", "restricted-line",
  "permit-areas-fill", "permit-areas-line", "permit-areas-pt",
  "inventory-groups-pt", "inventory-units-pt", "inventory-unit-areas-fill", "inventory-unit-areas-line",
];
const CONTEXT_LABELS: HarborLayerName[] = [
  "moorings-label", "patons-label", "permit-areas-label", "inventory-groups-label", "inventory-units-label", "inventory-unit-areas-label",
];

/** Fades the other records of one harbor, or gives them their full strength again. */
export function setContextFade(map: maplibregl.Map, prefix: string, faded: boolean): void {
  for (const name of CONTEXT_MARKS) setLayerStrength(map, prefix, name, faded ? CONTEXT_FADE : 1);
  for (const name of CONTEXT_LABELS) setLayerStrength(map, prefix, name, faded ? 0 : 1);
}

/** Draws the records of the Console page above the harbor, or clears them. */
export function setRecordMarks(map: maplibregl.Map, marks: RecordMarks | null | undefined): void {
  const L = RECORD_MARKS_LAYERS;
  if (!marks) {
    if (map.getSource(RECORD_MARKS_SOURCE)) upsertSource(map, RECORD_MARKS_SOURCE, NONE);
    return;
  }
  upsertSource(map, RECORD_MARKS_SOURCE, marks.features);
  const point: maplibregl.FilterSpecification = ["==", ["geometry-type"], "Point"];
  const area: maplibregl.FilterSpecification = ["!=", ["geometry-type"], "Point"];
  const source = RECORD_MARKS_SOURCE;
  if (!map.getLayer(L.areaFill)) {
    map.addLayer({ id: L.areaFill, type: "fill", source, filter: area, paint: { "fill-color": DARK, "fill-opacity": 0.1 } });
    map.addLayer({ id: L.areaLine, type: "line", source, filter: area, paint: { "line-color": DARK, "line-width": 2 } });
    map.addLayer({
      id: L.halo,
      type: "circle",
      source,
      filter: point,
      paint: {
        "circle-radius": 16,
        "circle-color": MAGENTA,
        "circle-opacity": 0.24,
        "circle-stroke-color": MAGENTA,
        "circle-stroke-width": 2,
      },
    });
    map.addLayer({
      id: L.dot,
      type: "circle",
      source,
      filter: ["all", point, ["!", ["has", "icon"]]],
      paint: {
        "circle-radius": 7,
        "circle-color": ["coalesce", ["get", "fill"], DARK],
        "circle-stroke-color": ["coalesce", ["get", "stroke"], PAPER],
        "circle-stroke-width": 2.5,
      },
    });
    map.addLayer({
      id: L.icon,
      type: "symbol",
      source,
      filter: ["all", point, ["has", "icon"]],
      layout: { "icon-image": ["get", "icon"], "icon-size": 1.1, "icon-allow-overlap": true, "icon-ignore-placement": true },
    });
    map.addLayer({
      id: L.label,
      type: "symbol",
      source,
      layout: {
        "text-field": ["get", "label"],
        "text-font": ["Noto Sans Regular"],
        "text-size": 12,
        "text-anchor": "top",
        "text-offset": [0, 0.95],
        "text-optional": true,
      },
      paint: { "text-color": DARK, "text-halo-color": PAPER, "text-halo-width": 1.6 },
    });
  }
  const record = marks.mode === "record";
  map.setLayoutProperty(L.halo, "visibility", record ? "visible" : "none");
  // The harbor already draws the label of an open record.
  map.setLayoutProperty(L.label, "visibility", record ? "none" : "visible");
  map.setPaintProperty(L.areaLine, "line-color", record ? MAGENTA : DARK);
  map.setPaintProperty(L.areaFill, "fill-color", record ? MAGENTA : DARK);
  // A harbor that arrives later draws its layers on top. The records stay above them.
  for (const id of Object.values(L)) map.moveLayer(id);
}
