import type * as maplibregl from "maplibre-gl";
import { apiUrl } from "../lib/appBase";
import { formatDepth, type DepthUnit } from "../lib/depthUnits";
import { FEATURE_STYLES, OTHER_TOWN_FADE, MOORING_STATUS_MARKERS, mooringStatusColor, mooringPhysicalStateLabel, MOORING_STATUS_LABELS, mooringMarkerText, PATON_STATUS_MARKERS, patonMarkerText, patonStatusLabel, patonStatusValue, patonIsAlertStatus, SPOT_POLYGON_COLORS, STRUCTURE_KIND_COLORS, STRUCTURE_OUTLINE_COLOR, structureKindLabel } from "./featureStyles";
import { applyInventoryFilters, applyPermitAreaFilters, hiddenInventoryTypeIds, hiddenPermitAreaIds, PERMIT_AREA_POINT_FILTER, PERMIT_AREA_POLYGON_FILTER } from "./layerToggles";
import { loadLayerPrefs } from "./layerPrefs";
import { circlePolygon } from "../lib/circle";
import type { MapData, PermitArea } from "./useMapData";
import { HARBOR_LAYER_NAMES, HARBOR_RASTER_LAYER_NAMES, HARBOR_RASTER_SOURCE_NAMES, HARBOR_SOURCE_NAMES, OWN_PREFIX, layerId, type HarborLayerName, type HarborSourceName } from "./layerIds";
import { SONAR_RASTER_OPACITY, addSonarRaster, removeSonarRaster } from "./sonarRaster";

// harborLayers draws the harbor on a map: the harbor boundaries, approved waters, restricted
// areas, mooring fields, moorings (with their swing circles and labels), the survey layers, the
// inventory layers, and the depth and sonar rasters. Every harbor map draws through
// renderHarborLayers, so the harbor looks the same on every page. Safe to call again when the
// data changes: sources update in place and each layer is added once.

function asFeature(geom: unknown) {
  return { type: "Feature" as const, geometry: geom, properties: {} };
}
function asFC(v: unknown) {
  return (v as GeoJSON.FeatureCollection) ?? { type: "FeatureCollection", features: [] };
}

function mooringCircleFeatures(data: MapData, overlapIds: readonly string[] = []): GeoJSON.FeatureCollection {
  const def = data.settings.defaultReservedRadiusM ?? 15;
  const overlapSet = new Set(overlapIds);
  const features = asFC(data.moorings)
    .features.map((mf) => {
      const c = (mf.geometry as GeoJSON.Point | undefined)?.coordinates;
      if (!c) return null;
      const r = (mf.properties?.reservedRadiusM as number | undefined) ?? def;
      const circle = circlePolygon(c[0], c[1], r);
      if (!circle) return null;
      const mooringId = String(mf.properties?.id ?? "");
      circle.properties = {
        ...(circle.properties ?? {}),
        id: mooringId,
        status: mf.properties?.status,
        overlap: overlapSet.has(mooringId),
      };
      return circle;
    })
    .filter((f): f is GeoJSON.Feature<GeoJSON.Polygon> => f !== null);
  return { type: "FeatureCollection", features };
}

// setMooringCircleOverlaps highlights overlapping neighboring mooring swing circles on the map.
export function setMooringCircleOverlaps(
  map: maplibregl.Map,
  data: MapData,
  overlapIds: readonly string[],
  prefix: string = OWN_PREFIX,
): void {
  const srcId = layerId(prefix, "mooring-circles");
  if (!map.getSource(srcId)) return;
  upsertSource(map, srcId, mooringCircleFeatures(data, overlapIds));
}

// setSelectedMooring highlights the selected mooring with a Chart magenta halo on the chart.
export function setSelectedMooring(
  map: maplibregl.Map,
  selectedId: string | null,
  prefix: string = OWN_PREFIX,
): void {
  const id = layerId(prefix, "moorings-selected");
  if (!map.getLayer(id)) return;
  const target = selectedId ? String(selectedId) : "";
  map.setFilter(id, ["==", ["get", "id"], target]);
}

export type ObservedPositionOverlay = {
  id: string;
  lng: number;
  lat: number;
  permittedLng?: number;
  permittedLat?: number;
  offPosition: boolean;
  distanceM: number;
  toleranceM: number;
  accuracyM: number | null;
  source?: string;
  observedAt?: string;
  label?: string;
};

export const OBSERVED_POSITION_SOURCE = "observed-position";
export const OBSERVED_POSITION_LINK_SOURCE = "observed-position-link";
export const OBSERVED_POSITION_ACCURACY_SOURCE = "observed-position-accuracy";
export const OBSERVED_POSITION_ACCURACY_FILL_LAYER = "observed-position-accuracy-fill";
export const OBSERVED_POSITION_ACCURACY_LINE_LAYER = "observed-position-accuracy-line";
export const OBSERVED_POSITION_LINK_LAYER = "observed-position-link";
export const OBSERVED_POSITION_POINT_LAYER = "observed-position-pt";

const OBSERVED_POSITION_LAYERS = [
  OBSERVED_POSITION_ACCURACY_FILL_LAYER,
  OBSERVED_POSITION_ACCURACY_LINE_LAYER,
  OBSERVED_POSITION_LINK_LAYER,
  OBSERVED_POSITION_POINT_LAYER,
] as const;

const OBSERVED_POSITION_SOURCES = [
  OBSERVED_POSITION_ACCURACY_SOURCE,
  OBSERVED_POSITION_LINK_SOURCE,
  OBSERVED_POSITION_SOURCE,
] as const;

// setObservedPositionLayer draws or clears a separate observed-point marker overlay when an
// Admin inspects a mooring position check. It never modifies moorings or moorings-pt.
export function setObservedPositionLayer(
  map: maplibregl.Map,
  observed: ObservedPositionOverlay | null | undefined,
): void {
  if (!observed || !Number.isFinite(observed.lng) || !Number.isFinite(observed.lat)) {
    for (const id of [...OBSERVED_POSITION_LAYERS].reverse()) {
      if (map.getLayer(id)) map.removeLayer(id);
    }
    for (const id of OBSERVED_POSITION_SOURCES) {
      if (map.getSource(id)) map.removeSource(id);
    }
    return;
  }

  const color = observed.offPosition ? "#C8197C" : "#0D1B1E";
  const accuracyRing =
    observed.accuracyM != null && Number.isFinite(observed.accuracyM) && observed.accuracyM > 0
      ? circlePolygon(observed.lng, observed.lat, observed.accuracyM)
      : null;

  upsertSource(map, OBSERVED_POSITION_ACCURACY_SOURCE, {
    type: "FeatureCollection",
    features: accuracyRing ? [accuracyRing] : [],
  });
  if (!map.getLayer(OBSERVED_POSITION_ACCURACY_FILL_LAYER)) {
    map.addLayer({
      id: OBSERVED_POSITION_ACCURACY_FILL_LAYER,
      type: "fill",
      source: OBSERVED_POSITION_ACCURACY_SOURCE,
      paint: { "fill-color": color, "fill-opacity": 0.14 },
    });
  } else {
    map.setPaintProperty(OBSERVED_POSITION_ACCURACY_FILL_LAYER, "fill-color", color);
  }
  if (!map.getLayer(OBSERVED_POSITION_ACCURACY_LINE_LAYER)) {
    map.addLayer({
      id: OBSERVED_POSITION_ACCURACY_LINE_LAYER,
      type: "line",
      source: OBSERVED_POSITION_ACCURACY_SOURCE,
      paint: { "line-color": color, "line-width": 1.5, "line-dasharray": [2, 2] },
    });
  } else {
    map.setPaintProperty(OBSERVED_POSITION_ACCURACY_LINE_LAYER, "line-color", color);
  }

  const hasPermitted =
    observed.permittedLng != null &&
    observed.permittedLat != null &&
    Number.isFinite(observed.permittedLng) &&
    Number.isFinite(observed.permittedLat);

  upsertSource(map, OBSERVED_POSITION_LINK_SOURCE, {
    type: "FeatureCollection",
    features: hasPermitted
      ? [
          {
            type: "Feature",
            geometry: {
              type: "LineString",
              coordinates: [
                [observed.permittedLng!, observed.permittedLat!],
                [observed.lng, observed.lat],
              ],
            },
            properties: { id: observed.id, offPosition: observed.offPosition },
          },
        ]
      : [],
  });
  if (!map.getLayer(OBSERVED_POSITION_LINK_LAYER)) {
    map.addLayer({
      id: OBSERVED_POSITION_LINK_LAYER,
      type: "line",
      source: OBSERVED_POSITION_LINK_SOURCE,
      paint: { "line-color": color, "line-width": 2, "line-dasharray": [3, 2] },
    });
  } else {
    map.setPaintProperty(OBSERVED_POSITION_LINK_LAYER, "line-color", color);
  }

  upsertSource(map, OBSERVED_POSITION_SOURCE, {
    type: "FeatureCollection",
    features: [
      {
        type: "Feature",
        geometry: { type: "Point", coordinates: [observed.lng, observed.lat] },
        properties: {
          id: observed.id,
          offPosition: observed.offPosition,
          distanceM: observed.distanceM,
          toleranceM: observed.toleranceM,
          accuracyM: observed.accuracyM,
          source: observed.source ?? "",
          observedAt: observed.observedAt ?? "",
          label: observed.label ?? "",
        },
      },
    ],
  });
  if (!map.getLayer(OBSERVED_POSITION_POINT_LAYER)) {
    map.addLayer({
      id: OBSERVED_POSITION_POINT_LAYER,
      type: "circle",
      source: OBSERVED_POSITION_SOURCE,
      paint: {
        "circle-radius": 7,
        "circle-color": "#FBFCFB",
        "circle-stroke-width": 3,
        "circle-stroke-color": color,
      },
    });
  } else {
    map.setPaintProperty(OBSERVED_POSITION_POINT_LAYER, "circle-stroke-color", color);
  }
}
function permitAreaFeatures(areas: PermitArea[] | undefined): GeoJSON.FeatureCollection {
  const features: GeoJSON.Feature[] = [];
  for (const a of areas ?? []) {
    if (!a.areaGeom || typeof a.areaGeom !== "object") continue;
    const g = a.areaGeom as GeoJSON.Geometry;
    if (!g.type) continue;
    features.push({
      type: "Feature",
      geometry: g,
      properties: {
        id: a.id,
        name: a.name,
        slug: a.slug,
        typeId: a.id,
        typeIds: a.id,
      },
    });
  }
  return { type: "FeatureCollection", features };
}

// The names, the prefix of the town's own harbor and layerId live in layerIds.ts (layerToggles.ts
// needs them too, and imports nothing from this file). They are exported here as well.
export { HARBOR_SOURCE_NAMES, HARBOR_LAYER_NAMES, HARBOR_RASTER_SOURCE_NAMES, HARBOR_RASTER_LAYER_NAMES, OWN_PREFIX, layerId } from "./layerIds";
export type { HarborSourceName, HarborLayerName } from "./layerIds";
export { addSonarRaster, removeSonarRaster } from "./sonarRaster";

// The inventory layers a click (and the pointer cursor) responds to (names, see layerId).
export const INVENTORY_CLICK_LAYERS = ["inventory-units-pt", "inventory-unit-areas-fill", "inventory-groups-pt"] as const satisfies readonly HarborLayerName[];

export function presentLayers(map: maplibregl.Map, ids: string[]): string[] {
  return ids.filter((id) => map.getLayer(id));
}

export function esc(v: unknown): string {
  return String(v).replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" }[c] as string));
}

// mooringPopupHTML renders the mooring card for ANY mooring: a header with a colored status
// pill + the mooring label, then — for assigned moorings — the vessel, owner (the permit
// holder's name), and permit number (the HM payload also carries ownerEmail). All values are
// escaped (user input). Exported for unit testing (pure function; the map paint itself is the
// jsdom carve-out).
export function mooringPopupHTML(p: Record<string, unknown>, detailsHref?: string): string {
  const status = p.status != null ? String(p.status) : "";
  const color = mooringStatusColor(status);
  const label = MOORING_STATUS_LABELS[(status in MOORING_STATUS_LABELS ? status : "default") as keyof typeof MOORING_STATUS_LABELS];
  const pill = `<span style="display:inline-block;padding:1px 8px;border-radius:9999px;background:${color};color:#fff;font-weight:600;font-size:11px">${esc(label)}</span>`;
  const header = `<div style="display:flex;align-items:center;gap:6px;margin-bottom:4px">${pill}${p.label ? `<b>${esc(p.label)}</b>` : ""}</div>`;
  const rows: string[] = [];
  const physicalLabel = mooringPhysicalStateLabel(p.physicalState);
  if (physicalLabel && p.physicalState !== "unknown") {
    rows.push(`<div>Physical state: ${esc(physicalLabel)}</div>`);
  }
  if (p.vesselName) rows.push(`<div>🛥 <b>${esc(p.vesselName)}</b>${p.vesselType ? ` · ${esc(p.vesselType)}` : ""}${p.vesselLoaFt ? ` · ${esc(p.vesselLoaFt)} ft` : ""}</div>`);
  if (p.holderName) rows.push(`<div>Owner: ${esc(p.holderName)}</div>`);
  if (p.permitNumber) rows.push(`<div>Permit #: ${esc(p.permitNumber)}</div>`);
  if (p.ownerEmail) rows.push(`<div style="color:#64748b">${esc(p.ownerEmail)}</div>`);
  const safeDetailsHref = safeAppHref(detailsHref);
  if (safeDetailsHref) {
    rows.push(`<div style="margin-top:6px"><a href="${esc(safeDetailsHref)}" style="color:#C8197C;font-weight:600;text-decoration:underline">Details</a></div>`);
  }
  return `<div style="font:13px/1.5 -apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,sans-serif;color:#0f172a">${header}${rows.join("")}</div>`;
}

// blockPopupHTML renders a survey mooring-block card from its GeoJSON properties:
// name + classification (uclass) + dimensions (tlength × twidth, when present). All
// values are escaped. Display-only — these never participate in the apply/place flow.
export function blockPopupHTML(p: Record<string, unknown>): string {
  const rows: string[] = [];
  if (p.name) rows.push(`<div><b>${esc(p.name)}</b></div>`);
  if (p.uclass) rows.push(`<div>Classification: ${esc(p.uclass)}</div>`);
  if (p.tlength != null && p.twidth != null) rows.push(`<div>Dimensions: ${esc(p.tlength)} × ${esc(p.twidth)}</div>`);
  else if (p.tlength != null) rows.push(`<div>Length: ${esc(p.tlength)}</div>`);
  else if (p.twidth != null) rows.push(`<div>Width: ${esc(p.twidth)}</div>`);
  const header = rows.length ? "" : `<div><b>Mooring block</b></div>`;
  return `<div style="font:13px/1.5 -apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,sans-serif;color:#0f172a">${header}${rows.join("")}</div>`;
}

// structurePopupHTML renders a 3D waterfront structure card: escaped name, optional structure
// group, human-readable kind label, and base-to-top elevation in the town's measurement unit.
export function structurePopupHTML(p: Record<string, unknown>, unit: DepthUnit): string {
  const name = typeof p.name === "string" && p.name.trim() ? p.name.trim() : "Structure";
  const group = typeof p.structureGroup === "string" ? p.structureGroup.trim() : "";
  const kind = structureKindLabel(p.kind);
  const base = typeof p.baseElevationM === "number" ? p.baseElevationM : Number(p.baseElevationM);
  const top = typeof p.topElevationM === "number" ? p.topElevationM : Number(p.topElevationM);
  const rows: string[] = [`<div><b>${esc(name)}</b></div>`];
  if (group) rows.push(`<div style="color:#64748b">${esc(group)}</div>`);
  rows.push(`<div>Kind: ${esc(kind)}</div>`);
  if (Number.isFinite(base) && Number.isFinite(top)) {
    rows.push(`<div>Elevation: ${esc(formatDepth(base, unit))} to ${esc(formatDepth(top, unit))}</div>`);
  }
  return `<div style="font:13px/1.5 -apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,sans-serif;color:#0f172a">${rows.join("")}</div>`;
}

// permitAreaPopupHTML renders a card for an active area-mode permit type on the map.
export function permitAreaPopupHTML(p: Record<string, unknown>): string {
  const name = typeof p.name === "string" && p.name.trim() ? p.name.trim() : "Permit area";
  return `<div style="font:13px/1.5 -apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,sans-serif;color:#0f172a"><div><b>${esc(name)}</b></div><div style="color:#64748b">Permit area</div></div>`;
}

// patonPopupHTML renders a Tideline card for a private aid to navigation (PATON) with shape-plus-color
// status badge (Chart magenta #C8197C for off-station/missing/damaged alerts), CG-2554 metadata,
// and latest check offset distance when present.
export function patonPopupHTML(p: Record<string, unknown>, unit: DepthUnit): string {
  const status = patonStatusValue(p.latestStatus);
  const marker = PATON_STATUS_MARKERS[status];
  const alert = patonIsAlertStatus(status);
  const badgeBg = alert ? "#C8197C" : status === "on_station" ? "#0D1B1E" : "#3F5157";
  const badgeLabel = `${marker.glyph} ${patonStatusLabel(status)}`;
  const pill = `<span style="display:inline-block;padding:1px 8px;border-radius:9999px;background:${badgeBg};color:#FBFCFB;font-weight:600;font-size:11px">${esc(badgeLabel)}</span>`;
  const name = typeof p.aidName === "string" && p.aidName.trim() ? p.aidName.trim() : "PATON";
  const llnr = typeof p.llnrOrLocalId === "string" ? p.llnrOrLocalId.trim() : "";
  const header = `<div style="display:flex;align-items:center;gap:6px;flex-wrap:wrap;margin-bottom:4px">${pill}<b>${esc(name)}</b></div>`;
  const rows: string[] = [];
  if (llnr) rows.push(`<div style="font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-size:12px;color:#3F5157">${esc(llnr)}</div>`);
  if (p.waterway) rows.push(`<div>Waterway: ${esc(p.waterway)}</div>`);
  if (p.structureType) rows.push(`<div>Structure: ${esc(p.structureType)}</div>`);
  if (p.colorAndDaymark) rows.push(`<div>Daymark: ${esc(p.colorAndDaymark)}</div>`);
  if (p.characteristicOrSignal) rows.push(`<div>Signal: ${esc(p.characteristicOrSignal)}</div>`);
  if (p.seasonalDates) rows.push(`<div>Season: ${esc(p.seasonalDates)}</div>`);
  const distM = typeof p.latestDistanceM === "number" ? p.latestDistanceM : Number(p.latestDistanceM);
  if (p.latestCheckedAt && Number.isFinite(distM)) {
    rows.push(`<div style="color:${alert ? "#C8197C" : "#3F5157"}">Offset: ${esc(formatDepth(distM, unit))} (${esc(distM.toFixed(1))} m)</div>`);
  }
  if (p.ownerContact) rows.push(`<div style="color:#5F7075">${esc(p.ownerContact)}</div>`);
  return `<div style="font:13px/1.45 Geist,system-ui,-apple-system,sans-serif;color:#0D1B1E">${header}${rows.join("")}</div>`;
}

function parseHexRGB(hex: string): [number, number, number] {
  const n = Number.parseInt(hex.slice(1), 16);
  return [(n >> 16) & 255, (n >> 8) & 255, n & 255];
}

function buildPatonIconData(shape: string, fillHex: string, strokeHex: string): { width: number; height: number; data: Uint8Array } {
  const size = 24;
  const data = new Uint8Array(size * size * 4);
  const fill = parseHexRGB(fillHex);
  const stroke = parseHexRGB(strokeHex);
  const c = (size - 1) / 2;
  const setPx = (x: number, y: number, rgb: [number, number, number]) => {
    const i = (y * size + x) * 4;
    data[i] = rgb[0];
    data[i + 1] = rgb[1];
    data[i + 2] = rgb[2];
    data[i + 3] = 255;
  };
  for (let y = 0; y < size; y++) {
    for (let x = 0; x < size; x++) {
      if (shape === "alert-triangle") {
        const ny = (y - 3) / 18;
        if (ny < 0 || ny > 1) continue;
        const halfW = ny * 9.5;
        const dx = Math.abs(x - c);
        if (dx <= halfW) {
          const isEdge = ny > 0.87 || dx >= halfW - 1.8;
          setPx(x, y, isEdge ? stroke : fill);
        }
      } else {
        const d = Math.abs(x - c) + Math.abs(y - c);
        if (d <= 9.5) {
          const isEdge = d >= 7.2;
          setPx(x, y, isEdge ? stroke : fill);
        }
      }
    }
  }
  return { width: size, height: size, data };
}

function ensurePatonIcons(map: maplibregl.Map): void {
  const m = map as unknown as { hasImage?: (id: string) => boolean; addImage?: (id: string, img: { width: number; height: number; data: Uint8Array }) => void };
  if (typeof m.hasImage !== "function" || typeof m.addImage !== "function") return;
  for (const [status, style] of Object.entries(PATON_STATUS_MARKERS)) {
    const iconId = `paton-${status}`;
    if (!m.hasImage(iconId)) {
      m.addImage(iconId, buildPatonIconData(style.shape, style.fill, style.stroke));
    }
  }
}

// townPopupHTML renders the card of a town that does not use PierKeeper (the map of the
// region): the town name and state, one line, and a link to the town's website when it has one.
// The link is only an http or https address, and it opens in a new tab. All values are escaped.
export function townPopupHTML(p: Record<string, unknown>): string {
  const name = p.name ? esc(p.name) : "This town";
  const state = p.state ? `, ${esc(p.state)}` : "";
  const site = webAddress(p.website);
  const link = site
    ? `<div style="margin-top:4px"><a href="${esc(site)}" target="_blank" rel="noopener noreferrer" style="color:#0369a1;text-decoration:underline">Visit the town's website</a></div>`
    : "";
  return `<div style="font:13px/1.5 -apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,sans-serif;color:#0f172a"><div><b>${name}</b>${state}</div><div>This town does not use PierKeeper yet.</div>${link}</div>`;
}

// safeAppHref allows a root-relative app path or http/https URL, else null.
function safeAppHref(v: unknown): string | null {
  if (typeof v !== "string") return null;
  const trimmed = v.trim();
  if (!trimmed) return null;
  if (trimmed.startsWith("/") && !trimmed.startsWith("//")) return trimmed;
  return webAddress(trimmed);
}

// webAddress returns the value when it is an http or https address, else null.
function webAddress(v: unknown): string | null {
  if (typeof v !== "string" || v === "") return null;
  try {
    const u = new URL(v);
    return u.protocol === "http:" || u.protocol === "https:" ? u.href : null;
  } catch {
    return null;
  }
}

export function upsertSource(map: maplibregl.Map, id: string, geojson: unknown) {
  const src = map.getSource(id) as maplibregl.GeoJSONSource | undefined;
  if (src) src.setData(geojson as GeoJSON.GeoJSON);
  else map.addSource(id, { type: "geojson", data: geojson as GeoJSON.GeoJSON });
}

// The opacity properties of every harbor layer, with the value at full strength. A faded harbor
// (the other towns on a town's own map) draws each at base times its strength. One table serves
// the first draw (applyData) and the later change of strength (setHarborStrength), so the two
// never differ. A property with base 1 is left unset at full strength: its default is 1.
const OPACITY: Record<HarborLayerName, Record<string, number>> = {
  "approved-fill": { "fill-opacity": 0.18 },
  "harbor-line": { "line-opacity": 1 },
  "restricted-fill": { "fill-opacity": FEATURE_STYLES.restricted.fillOpacity },
  "restricted-line": { "line-opacity": 1 },
  "mooring-field-fill": { "fill-opacity": FEATURE_STYLES["mooring-field"].fillOpacity },
  "mooring-field-line": { "line-opacity": 1 },
  "permit-areas-fill": { "fill-opacity": FEATURE_STYLES["permit-area"].fillOpacity },
  "permit-areas-line": { "line-opacity": 1 },
  "permit-areas-pt": { "circle-opacity": 1, "circle-stroke-opacity": 1 },
  "permit-areas-label": { "text-opacity": 1 },
  "moorings-selected": { "circle-opacity": 0.24, "circle-stroke-opacity": 1 },
  "moorings-pt": { "circle-opacity": 1, "circle-stroke-opacity": 1 },
  "moorings-label": { "text-opacity": 1 },
  "mooring-circles-fill": { "fill-opacity": 0.08 },
  "mooring-circles-line": { "line-opacity": 0.25 },
  "patons-pt": { "icon-opacity": 1 },
  "patons-label": { "text-opacity": 1 },
  "eelgrass-line": { "line-opacity": 1 },
  "mooring-blocks-pt": { "circle-opacity": 1, "circle-stroke-opacity": 1 },
  "structures-line": { "line-opacity": 1 },
  "structures-3d": { "fill-extrusion-opacity": 0.92 },
  "inventory-groups-pt": { "circle-opacity": 1, "circle-stroke-opacity": 1 },
  "inventory-groups-label": { "text-opacity": 1 },
  "inventory-units-pt": { "circle-opacity": 1, "circle-stroke-opacity": 1 },
  "inventory-units-label": { "text-opacity": 1 },
  "inventory-unit-areas-fill": { "fill-extrusion-opacity": 0.78 },
  "inventory-unit-areas-line": { "line-opacity": 1 },
  "inventory-unit-areas-label": { "text-opacity": 1 },
  "depth-raster": { "raster-opacity": 0.6 },
  "sonar-raster": { "raster-opacity": SONAR_RASTER_OPACITY },
};

// setHarborStrength changes the opacity of every layer of one harbor (the prefix) that is on the
// map, with setPaintProperty. MapLibre then fades the change over the transition time of the
// style (TOWN_FADE_MS in basemap.ts). No layer is removed or added. 1 is the full strength of the
// current town; OTHER_TOWN_FADE is the strength of another town on a town's map.
export function setHarborStrength(map: maplibregl.Map, prefix: string, strength: number): void {
  for (const name of Object.keys(OPACITY) as HarborLayerName[]) setLayerStrength(map, prefix, name, strength);
}

// setLayerStrength changes the opacity of one layer of one harbor.
export function setLayerStrength(map: maplibregl.Map, prefix: string, name: HarborLayerName, strength: number): void {
  const id = layerId(prefix, name);
  const props: Record<string, number> | undefined = OPACITY[name];
  if (!props || !map.getLayer(id)) return;
  for (const [prop, base] of Object.entries(props)) map.setPaintProperty(id, prop as "fill-opacity", base * strength);
}

export const SPOT_POLYGON_HEIGHT_M = 0.3;

// setHarbor3D sets the extrusion height of spot polygons for one harbor (0.3 m in 3D, 0 in 2D)
// without touching layer visibility.
export function setHarbor3D(map: maplibregl.Map, prefix: string, is3D: boolean): void {
  const id = layerId(prefix, "inventory-unit-areas-fill");
  if (map.getLayer(id)) {
    map.setPaintProperty(id, "fill-extrusion-height", is3D ? SPOT_POLYGON_HEIGHT_M : 0);
  }
}

// renderHarborLayers draws/updates the read-only harbor layers on a map. `rasters: false` skips
// the depth and sonar rasters: a map without the layer panel (the thumb) must not color the water
// with no legend and no switch. `prefix` (default "") goes in front of every source and layer id
// (layerId). A prefixed harbor is a town on the one map. It draws no rasters (their tiles come
// from the current town's API) and ignores the saved layer choices of this town, unless
// `current: true` says it is the current town. `strength` (default 1) scales the opacity of every
// fill, line, circle and label when the layer is added; `faded: true` means OTHER_TOWN_FADE.
// Later changes of strength go through setHarborStrength.
export function renderHarborLayers(
  map: maplibregl.Map,
  data: MapData,
  brand: string,
  opts: { rasters?: boolean; prefix?: string; faded?: boolean; strength?: number; current?: boolean; is3D?: boolean } = {},
) {
  const prefix = opts.prefix ?? OWN_PREFIX;
  const own = !prefix || !!opts.current;
  const strength = opts.strength ?? (opts.faded ? OTHER_TOWN_FADE : 1);
  applyData(map, data, brand, own ? (opts.rasters ?? true) : false, prefix, strength, own, !!opts.is3D);
}

// removeHarborLayers removes the layers of one prefix, then its sources. Safe to call when some
// or all of them are not on the map.
export function removeHarborLayers(map: maplibregl.Map, prefix: string): void {
  for (const n of [...HARBOR_RASTER_LAYER_NAMES, ...HARBOR_LAYER_NAMES].reverse()) {
    const id = layerId(prefix, n);
    if (map.getLayer(id)) map.removeLayer(id);
  }
  for (const n of [...HARBOR_SOURCE_NAMES, ...HARBOR_RASTER_SOURCE_NAMES]) {
    const id = layerId(prefix, n);
    if (map.getSource(id)) map.removeSource(id);
  }
}

// demoteHarbor makes a harbor that was the current town of the one map a plain other town again:
// it removes the depth and sonar rasters (another town has vector layers only: no switch and no
// legend act on them), shows every layer that the layer panel hid, and clears the inventory
// filters. The mooring filter is the caller's (applyMooringStatusFilter). The vector layers
// stay, so the town can fade.
export function demoteHarbor(map: maplibregl.Map, prefix: string): void {
  for (const n of HARBOR_RASTER_LAYER_NAMES) {
    const id = layerId(prefix, n);
    if (map.getLayer(id)) map.removeLayer(id);
  }
  for (const n of HARBOR_RASTER_SOURCE_NAMES) {
    const id = layerId(prefix, n);
    if (map.getSource(id)) map.removeSource(id);
  }
  for (const n of HARBOR_LAYER_NAMES) {
    const id = layerId(prefix, n);
    if (map.getLayer(id)) map.setLayoutProperty(id, "visibility", "visible");
  }
  applyInventoryFilters(map, [], [], prefix);
  applyPermitAreaFilters(map, [], prefix);
  setSelectedMooring(map, null, prefix);
}

// addDepthRaster adds the server-rendered color-by-depth raster tile layer when the
// tenant has a survey. Inserted BELOW the lowest vector overlay (via beforeId) so the
// harbor/restricted/mooring markers stay on top; opacity ~0.6 lets the basemap show
// through. Added once (guarded). No survey → no layer.
function addDepthRaster(map: maplibregl.Map, data: MapData, prefix: string, strength: number) {
  const id = (n: HarborLayerName | HarborSourceName) => layerId(prefix, n);
  if (!data.settings.hasDepthSurvey) return;
  if (!map.getSource(id("depth-tiles")))
    map.addSource(id("depth-tiles"), {
      type: "raster",
      tiles: [apiUrl("/map/depth-tiles/{z}/{x}/{y}.png")],
      tileSize: 256,
    });
  if (!map.getLayer(id("depth-raster"))) {
    // Sit beneath the lowest existing vector overlay so markers/lines render on top.
    const below = (["approved-fill", "harbor-line", "restricted-fill", "mooring-field-fill", "permit-areas-fill", "permit-areas-pt", "eelgrass-line", "mooring-blocks-pt", "moorings-pt"] as const).map(id).find((x) => map.getLayer(x));
    map.addLayer({ id: id("depth-raster"), type: "raster", source: id("depth-tiles"), paint: { "raster-opacity": OPACITY["depth-raster"]["raster-opacity"] * strength } }, below);
  }
}

function applyData(map: maplibregl.Map, data: MapData, brand: string, rasters: boolean, prefix: string, strength: number, own: boolean, is3D: boolean) {
  const faded = strength !== 1;
  // f scales an opacity of a faded harbor. x gives the opacity paint properties of a layer that
  // has none of its own (an unfaded layer keeps the default, so its paint does not change).
  const f = (v: number) => v * strength;
  const x = (...keys: string[]) => (faded ? Object.fromEntries(keys.map((k) => [k, strength])) : {});
  // Every source and layer id goes through layerId, so two towns can share one map.
  const id = (n: HarborLayerName | HarborSourceName) => layerId(prefix, n);
  // add adds one layer on top of the map, or below `before` (e.g. the swing circles under the
  // moorings of the same town). Towns draw in the order they arrive; harbors do not overlap.
  const add = (layer: Parameters<maplibregl.Map["addLayer"]>[0], before?: string) => {
    map.addLayer(layer, before);
  };
  // Approved waters fill (brand, translucent)
  if (data.approvedWaters) {
    upsertSource(map, id("approved"), asFeature(data.approvedWaters));
    if (!map.getLayer(id("approved-fill")))
      add({ id: id("approved-fill"), type: "fill", source: id("approved"), paint: { "fill-color": brand, "fill-opacity": f(0.18) } });
  }
  // Harbor boundaries (named polygons; outline only)
  upsertSource(map, id("harbors"), asFC(data.harbors));
  if (!map.getLayer(id("harbor-line")))
    add({ id: id("harbor-line"), type: "line", source: id("harbors"), paint: { "line-color": brand, "line-width": 2, ...x("line-opacity") } });
  // Restricted areas (red)
  upsertSource(map, id("restricted"), asFC(data.restrictedAreas));
  if (!map.getLayer(id("restricted-fill")))
    add({ id: id("restricted-fill"), type: "fill", source: id("restricted"), paint: { "fill-color": FEATURE_STYLES.restricted.color, "fill-opacity": f(FEATURE_STYLES.restricted.fillOpacity) } });
  if (!map.getLayer(id("restricted-line")))
    add({ id: id("restricted-line"), type: "line", source: id("restricted"), paint: { "line-color": FEATURE_STYLES.restricted.color, "line-width": FEATURE_STYLES.restricted.lineWidth, ...x("line-opacity") } });
  // Mooring fields (dashed green)
  upsertSource(map, id("mooring-field"), asFC(data.mooringFields));
  if (!map.getLayer(id("mooring-field-fill")))
    add({ id: id("mooring-field-fill"), type: "fill", source: id("mooring-field"), paint: { "fill-color": FEATURE_STYLES["mooring-field"].color, "fill-opacity": f(FEATURE_STYLES["mooring-field"].fillOpacity) } });
  if (!map.getLayer(id("mooring-field-line")))
    add({ id: id("mooring-field-line"), type: "line", source: id("mooring-field"), paint: { "line-color": FEATURE_STYLES["mooring-field"].color, "line-width": FEATURE_STYLES["mooring-field"].lineWidth, "line-dasharray": FEATURE_STYLES["mooring-field"].lineDash!, ...x("line-opacity") } });
  // Active area-mode permit types (designated zones or points on the map).
  upsertSource(map, id("permit-areas"), permitAreaFeatures(data.permitAreas));
  if (!map.getLayer(id("permit-areas-fill")))
    add({
      id: id("permit-areas-fill"),
      type: "fill",
      source: id("permit-areas"),
      filter: PERMIT_AREA_POLYGON_FILTER as maplibregl.FilterSpecification,
      paint: { "fill-color": FEATURE_STYLES["permit-area"].color, "fill-opacity": f(FEATURE_STYLES["permit-area"].fillOpacity) },
    });
  if (!map.getLayer(id("permit-areas-line")))
    add({
      id: id("permit-areas-line"),
      type: "line",
      source: id("permit-areas"),
      filter: PERMIT_AREA_POLYGON_FILTER as maplibregl.FilterSpecification,
      paint: { "line-color": FEATURE_STYLES["permit-area"].color, "line-width": FEATURE_STYLES["permit-area"].lineWidth, ...x("line-opacity") },
    });
  if (!map.getLayer(id("permit-areas-pt")))
    add({
      id: id("permit-areas-pt"),
      type: "circle",
      source: id("permit-areas"),
      filter: PERMIT_AREA_POINT_FILTER as maplibregl.FilterSpecification,
      paint: {
        "circle-radius": 7,
        "circle-color": FEATURE_STYLES["permit-area"].color,
        "circle-stroke-width": 2,
        "circle-stroke-color": "#ffffff",
        ...x("circle-opacity", "circle-stroke-opacity"),
      },
    });
  if (!map.getLayer(id("permit-areas-label")))
    add({
      id: id("permit-areas-label"),
      type: "symbol",
      source: id("permit-areas"),
      minzoom: 13,
      layout: {
        "text-field": ["get", "name"],
        "text-font": ["Noto Sans Regular"],
        "text-size": 11,
        "text-anchor": "top",
        "text-offset": [0, 0.85],
        "text-allow-overlap": false,
        "text-optional": true,
      },
      paint: {
        "text-color": "#4c1d95",
        "text-halo-color": "#ffffff",
        "text-halo-width": 1.4,
        ...x("text-opacity"),
      },
    });
  // Moorings — a status-colored dot + a two-line text label (mooring number/name on top,
  // boat name + length below for assigned moorings). markerText is precomputed per feature
  // (pure helper) so the symbol layer just reads it.
  const mooringsSrc = asFC(data.moorings);
  upsertSource(map, id("moorings"), {
    type: "FeatureCollection",
    features: mooringsSrc.features.map((f) => ({
      ...f,
      properties: { ...(f.properties ?? {}), markerText: mooringMarkerText(f.properties ?? {}) },
    })),
  });
  if (!map.getLayer(id("moorings-pt")))
    add({
      id: id("moorings-pt"),
      type: "circle",
      source: id("moorings"),
      paint: {
        // Color and shape cues (fill, stroke, stroke width, radius) defined once in featureStyles.
        "circle-radius": [
          "match",
          ["get", "status"],
          "available", MOORING_STATUS_MARKERS.available.radius,
          "applied_for", MOORING_STATUS_MARKERS.applied_for.radius,
          "assigned", MOORING_STATUS_MARKERS.assigned.radius,
          "inactive", MOORING_STATUS_MARKERS.inactive.radius,
          "expired_reserved", MOORING_STATUS_MARKERS.expired_reserved.radius,
          "expired", MOORING_STATUS_MARKERS.expired.radius,
          "removed", MOORING_STATUS_MARKERS.removed.radius,
          "derelict", MOORING_STATUS_MARKERS.derelict.radius,
          MOORING_STATUS_MARKERS.default.radius,
        ],
        "circle-stroke-width": [
          "match",
          ["get", "status"],
          "available", MOORING_STATUS_MARKERS.available.strokeWidth,
          "applied_for", MOORING_STATUS_MARKERS.applied_for.strokeWidth,
          "assigned", MOORING_STATUS_MARKERS.assigned.strokeWidth,
          "inactive", MOORING_STATUS_MARKERS.inactive.strokeWidth,
          "expired_reserved", MOORING_STATUS_MARKERS.expired_reserved.strokeWidth,
          "expired", MOORING_STATUS_MARKERS.expired.strokeWidth,
          "removed", MOORING_STATUS_MARKERS.removed.strokeWidth,
          "derelict", MOORING_STATUS_MARKERS.derelict.strokeWidth,
          MOORING_STATUS_MARKERS.default.strokeWidth,
        ],
        "circle-stroke-color": [
          "match",
          ["get", "status"],
          "available", MOORING_STATUS_MARKERS.available.stroke,
          "applied_for", MOORING_STATUS_MARKERS.applied_for.stroke,
          "assigned", MOORING_STATUS_MARKERS.assigned.stroke,
          "inactive", MOORING_STATUS_MARKERS.inactive.stroke,
          "expired_reserved", MOORING_STATUS_MARKERS.expired_reserved.stroke,
          "expired", MOORING_STATUS_MARKERS.expired.stroke,
          "removed", MOORING_STATUS_MARKERS.removed.stroke,
          "derelict", MOORING_STATUS_MARKERS.derelict.stroke,
          MOORING_STATUS_MARKERS.default.stroke,
        ],
        ...x("circle-opacity", "circle-stroke-opacity"),
        // Fallback slate when status is absent (e.g. the fully_hidden ownership policy exposes no status).
        "circle-color": [
          "match",
          ["get", "status"],
          "available", MOORING_STATUS_MARKERS.available.fill,
          "applied_for", MOORING_STATUS_MARKERS.applied_for.fill,
          "assigned", MOORING_STATUS_MARKERS.assigned.fill,
          "inactive", MOORING_STATUS_MARKERS.inactive.fill,
          "expired_reserved", MOORING_STATUS_MARKERS.expired_reserved.fill,
          "expired", MOORING_STATUS_MARKERS.expired.fill,
          "removed", MOORING_STATUS_MARKERS.removed.fill,
          "derelict", MOORING_STATUS_MARKERS.derelict.fill,
          MOORING_STATUS_MARKERS.default.fill,
        ],
      },
    });
  // Two-line label beneath each mooring dot. Collision-managed (overlapping labels drop) +
  // optional, with a white halo for legibility over the basemap. minzoom keeps wide views
  // clean. Added after moorings-pt so labels sit on top.
  if (!map.getLayer(id("moorings-label")))
    add({
      id: id("moorings-label"),
      type: "symbol",
      source: id("moorings"),
      minzoom: 13,
      layout: {
        "text-field": ["get", "markerText"],
        "text-font": ["Noto Sans Regular"],
        "text-size": 11,
        "text-line-height": 1.15,
        "text-anchor": "top",
        "text-offset": [0, 0.85],
        "text-allow-overlap": false,
        "text-optional": true,
      },
      paint: {
        "text-color": "#0f172a",
        "text-halo-color": "#ffffff",
        "text-halo-width": 1.4,
        ...x("text-opacity"),
      },
    });
  // Swing circles for existing moorings (faint) — so an applying boater sees the field "full".
  // Inserted beneath moorings-pt (which is added just above) so the clickable points stay on top.
  upsertSource(map, id("mooring-circles"), mooringCircleFeatures(data));
  if (!map.getLayer(id("mooring-circles-fill")))
    add(
      {
        id: id("mooring-circles-fill"),
        type: "fill",
        source: id("mooring-circles"),
        paint: {
          "fill-color": ["case", ["boolean", ["get", "overlap"], false], "#dc2626", brand],
          "fill-opacity": f(0.08),
        },
      },
      id("moorings-pt"),
    );
  if (!map.getLayer(id("mooring-circles-line")))
    add(
      {
        id: id("mooring-circles-line"),
        type: "line",
        source: id("mooring-circles"),
        paint: {
          "line-color": ["case", ["boolean", ["get", "overlap"], false], "#dc2626", brand],
          "line-opacity": f(0.25),
          "line-width": ["case", ["boolean", ["get", "overlap"], false], 2.5, 1],
        },
      },
      id("moorings-pt"),
    );
  if (!map.getLayer(id("moorings-selected")))
    add(
      {
        id: id("moorings-selected"),
        type: "circle",
        source: id("moorings"),
        filter: ["==", ["get", "id"], ""],
        paint: {
          "circle-radius": 14,
          "circle-color": "#C8197C",
          "circle-stroke-color": "#C8197C",
          "circle-stroke-width": 3,
          "circle-opacity": f(0.24),
          ...x("circle-stroke-opacity"),
        },
      },
      id("moorings-pt"),
    );
  // Private Aids to Navigation (PATON): diamond/triangle beacon symbols distinct from circular moorings.
  ensurePatonIcons(map);
  const patonsSrc = asFC(data.patons);
  upsertSource(map, id("patons"), {
    type: "FeatureCollection",
    features: patonsSrc.features.map((pf) => ({
      ...pf,
      properties: { ...(pf.properties ?? {}), markerText: patonMarkerText(pf.properties ?? {}) },
    })),
  });
  if (!map.getLayer(id("patons-pt")))
    add({
      id: id("patons-pt"),
      type: "symbol",
      source: id("patons"),
      layout: {
        "icon-image": [
          "match",
          ["get", "latestStatus"],
          "on_station", "paton-on_station",
          "off_station", "paton-off_station",
          "missing", "paton-missing",
          "damaged", "paton-damaged",
          "paton-unchecked",
        ],
        "icon-size": 0.9,
        "icon-allow-overlap": true,
      },
      paint: { ...x("icon-opacity") },
    });
  if (!map.getLayer(id("patons-label")))
    add({
      id: id("patons-label"),
      type: "symbol",
      source: id("patons"),
      minzoom: 13,
      layout: {
        "text-field": ["get", "markerText"],
        "text-font": ["Noto Sans Regular"],
        "text-size": 11,
        "text-line-height": 1.15,
        "text-anchor": "top",
        "text-offset": [0, 0.95],
        "text-allow-overlap": false,
        "text-optional": true,
      },
      paint: {
        "text-color": ["case", ["in", ["get", "latestStatus"], ["literal", ["off_station", "missing", "damaged"]]], "#C8197C", "#0D1B1E"],
        "text-halo-color": "#FBFCFB",
        "text-halo-width": 1.4,
        ...x("text-opacity"),
      },
    });
  // Survey display-only layers (NOT apply/pick targets): eelgrass beds (teal lines) +
  // mooring blocks (slate markers, click-for-attributes popup wired in the map click handler).
  upsertSource(map, id("eelgrass"), asFC(data.eelgrass));
  if (!map.getLayer(id("eelgrass-line")))
    add({ id: id("eelgrass-line"), type: "line", source: id("eelgrass"), paint: { "line-color": FEATURE_STYLES.eelgrass.color, "line-width": FEATURE_STYLES.eelgrass.lineWidth, ...x("line-opacity") } });
  upsertSource(map, id("mooring-blocks"), asFC(data.mooringBlocks));
  if (!map.getLayer(id("mooring-blocks-pt")))
    add({
      id: id("mooring-blocks-pt"),
      type: "circle",
      source: id("mooring-blocks"),
      paint: { "circle-radius": 4, "circle-color": FEATURE_STYLES["mooring-block"].color, "circle-stroke-width": 1, "circle-stroke-color": "#ffffff", ...x("circle-opacity", "circle-stroke-opacity") },
    });
  // 3D waterfront structures (piers, finger piers, floating docks, wave attenuators, buildings).
  upsertSource(map, id("structures"), asFC(data.structures));
  if (!map.getLayer(id("structures-line")))
    add({
      id: id("structures-line"),
      type: "line",
      source: id("structures"),
      paint: { "line-color": STRUCTURE_OUTLINE_COLOR, "line-width": 1, ...x("line-opacity") },
    });
  if (!map.getLayer(id("structures-3d")))
    add({
      id: id("structures-3d"),
      type: "fill-extrusion",
      source: id("structures"),
      paint: {
        "fill-extrusion-base": ["coalesce", ["to-number", ["get", "baseElevationM"]], 0],
        "fill-extrusion-height": ["coalesce", ["to-number", ["get", "topElevationM"]], 0],
        "fill-extrusion-color": [
          "case",
          ["!=", ["coalesce", ["get", "color"], ""], ""],
          ["get", "color"],
          [
            "match",
            ["get", "kind"],
            "pier_deck", STRUCTURE_KIND_COLORS.pier_deck,
            "finger_pier", STRUCTURE_KIND_COLORS.finger_pier,
            "floating_dock", STRUCTURE_KIND_COLORS.floating_dock,
            "wave_attenuator", STRUCTURE_KIND_COLORS.wave_attenuator,
            "building", STRUCTURE_KIND_COLORS.building,
            STRUCTURE_KIND_COLORS.other,
          ],
        ],
        "fill-extrusion-opacity": f(OPACITY["structures-3d"]["fill-extrusion-opacity"]),
        "fill-extrusion-vertical-gradient": true,
      },
    });
  // The inventory: one marker per placed inventory group, labeled with its open count, green
  // when something is open and red when nothing is. Only the harbor map page supplies it
  // (inventory/mapLayer.ts builds the points). The layer panel has one row per tree; a row
  // hides its tree with a filter (layerToggles.ts), because every tree shares these layers.
  if (data.inventoryGroups) {
    upsertSource(map, id("inventory-groups"), asFC(data.inventoryGroups));
    if (!map.getLayer(id("inventory-groups-pt")))
      add({
        id: id("inventory-groups-pt"),
        type: "circle",
        source: id("inventory-groups"),
        paint: {
          "circle-radius": 9,
          "circle-color": ["case", [">", ["get", "open"], 0], "#16a34a", "#dc2626"],
          "circle-stroke-width": 2,
          "circle-stroke-color": "#ffffff",
          ...x("circle-opacity", "circle-stroke-opacity"),
        },
      });
    if (!map.getLayer(id("inventory-groups-label")))
      add({
        id: id("inventory-groups-label"),
        type: "symbol",
        source: id("inventory-groups"),
        layout: {
          "text-field": ["get", "label"],
          "text-font": ["Noto Sans Regular"],
          "text-size": 12,
          "text-anchor": "top",
          "text-offset": [0, 1],
          "text-optional": true,
        },
        paint: { "text-color": "#14532d", "text-halo-color": "#ffffff", "text-halo-width": 1.5, ...x("text-opacity") },
      });
  }
  // The unit dots: units with their own point, green when open and red when taken, from zoom
  // 16 (the code shows from zoom 17). A group whose units all have points hides its marker from
  // zoom 16, where its dots take over; any other group keeps its marker at every zoom.
  if (data.inventoryUnits) {
    upsertSource(map, id("inventory-units"), asFC(data.inventoryUnits));
    if (!map.getLayer(id("inventory-units-pt")))
      add({
        id: id("inventory-units-pt"),
        type: "circle",
        source: id("inventory-units"),
        minzoom: 16,
        paint: {
          "circle-radius": 6,
          "circle-color": ["match", ["get", "status"], "open", "#16a34a", "#dc2626"],
          "circle-stroke-width": 1.5,
          "circle-stroke-color": "#ffffff",
          ...x("circle-opacity", "circle-stroke-opacity"),
        },
      });
    if (!map.getLayer(id("inventory-units-label")))
      add({
        id: id("inventory-units-label"),
        type: "symbol",
        source: id("inventory-units"),
        minzoom: 17,
        layout: {
          "text-field": ["get", "code"],
          "text-font": ["Noto Sans Regular"],
          "text-size": 11,
          "text-anchor": "top",
          "text-offset": [0, 0.8],
          "text-optional": true,
        },
        paint: { "text-color": "#334155", "text-halo-color": "#ffffff", "text-halo-width": 1.5, ...x("text-opacity") },
      });
  }
  // Spot polygons: active units with a polygon or multipolygon shape, green when open and blue when
  // taken, rising slightly above the water in 3D view. Labels sit at each polygon's markerPoint.
  if (data.inventoryUnitAreas) {
    upsertSource(map, id("inventory-unit-areas"), asFC(data.inventoryUnitAreas));
    if (!map.getLayer(id("inventory-unit-areas-fill")))
      add({
        id: id("inventory-unit-areas-fill"),
        type: "fill-extrusion",
        source: id("inventory-unit-areas"),
        minzoom: 15,
        paint: {
          "fill-extrusion-color": ["match", ["get", "status"], "open", SPOT_POLYGON_COLORS.open, SPOT_POLYGON_COLORS.taken],
          "fill-extrusion-base": 0,
          "fill-extrusion-height": is3D ? SPOT_POLYGON_HEIGHT_M : 0,
          "fill-extrusion-opacity": f(0.78),
        },
      });
    else setHarbor3D(map, prefix, is3D);
    if (!map.getLayer(id("inventory-unit-areas-line")))
      add({
        id: id("inventory-unit-areas-line"),
        type: "line",
        source: id("inventory-unit-areas"),
        minzoom: 15,
        paint: {
          "line-color": ["match", ["get", "status"], "open", SPOT_POLYGON_COLORS.openStroke, SPOT_POLYGON_COLORS.takenStroke],
          "line-width": 1.5,
          ...x("line-opacity"),
        },
      });
  }
  if (data.inventoryUnitAreaLabels) {
    upsertSource(map, id("inventory-unit-area-labels"), asFC(data.inventoryUnitAreaLabels));
    if (!map.getLayer(id("inventory-unit-areas-label")))
      add({
        id: id("inventory-unit-areas-label"),
        type: "symbol",
        source: id("inventory-unit-area-labels"),
        minzoom: 16,
        layout: {
          "text-field": ["get", "code"],
          "text-font": ["Noto Sans Regular"],
          "text-size": 11,
          "text-anchor": "center",
          "text-optional": true,
        },
        paint: { "text-color": "#0f172a", "text-halo-color": "#ffffff", "text-halo-width": 1.5, ...x("text-opacity") },
      });
  }
  // The filters: the permit types the person turned off, and the group markers' zoom rule. The
  // saved choices belong to the current town, so another town (a prefix) keeps every layer on.
  const prefs = own ? loadLayerPrefs() : {};
  const hiddenAreas = !own ? [] : hiddenPermitAreaIds(data.permitAreas, prefs);
  applyPermitAreaFilters(map, hiddenAreas, prefix);
  if (data.inventoryGroups || data.inventoryUnits || data.inventoryUnitAreas || data.inventoryUnitAreaLabels) {
    const allTypeIds = (data.inventoryTypes ?? []).map((t) => t.id);
    const hidden = !own ? [] : hiddenInventoryTypeIds(data.inventoryTypes, prefs);
    applyInventoryFilters(map, allTypeIds, hidden, prefix);
  }
  // Depth loads with the harbor below the lowest vector overlay. Sonar loads only when the
  // user turns Sonar on in the layer control, and clears here if the survey disappears.
  if (!rasters) return;
  addDepthRaster(map, data, prefix, strength);
  if (!data.settings.hasSonarSurvey) removeSonarRaster(map, prefix);
}
