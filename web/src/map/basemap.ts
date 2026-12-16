import * as maplibregl from "maplibre-gl";
import type { ControlPosition, ExpressionSpecification, Map, RasterSourceSpecification, StyleSpecification } from "maplibre-gl";
import { Protocol } from "pmtiles";
import { TOWN_FADE_MS } from "./featureStyles";
import { TIDELINE_COLORS } from "../tideline/tokens";
import { buildGraticule } from "./graticule";
import type { DepthUnit } from "../lib/depthUnits";

const M_TO_FT = 3.28084;

/**
 * Four soft aqua-to-deep Tideline tints for NOAA DEPARE bands (0-2 m, 2-5 m, 5-10 m, >10 m).
 */
export const TIDELINE_CHART_DEPTH_BANDS = [
  TIDELINE_COLORS.shoal,
  "#DFECF1",
  "#ECF4F6",
  TIDELINE_COLORS.deep,
] as const;

export const NOAA_CHART_STYLE_CONSTANTS = {
  dredgedFill: "#E7F0F3",
  sandWaveLine: "#7E959C",
  contourLine: TIDELINE_COLORS.muted,
  shoreline: "#86A0A7",
  waterLabel: "#55717A",
} as const;

const OSM_RASTER_SOURCE: RasterSourceSpecification = {
  type: "raster",
  tiles: ["https://tile.openstreetmap.org/{z}/{x}/{y}.png"],
  tileSize: 256,
  // OSM serves tiles to z19; cap the source there so MapLibre overzooms (scales the
  // z19 tile) past it instead of requesting 404 tiles, keeping deep zoom usable.
  maxzoom: 19,
  attribution: "© OpenStreetMap contributors",
};

// OpenStreetMap raster basemap. Fine for dev/low volume; production should swap a
// keyed vector/nautical provider (config-driven tile URL).
export const osmStyle: StyleSpecification = {
  version: 8,
  // A change of a paint property (the opacity of a town) animates over this time.
  transition: { duration: TOWN_FADE_MS, delay: 0 },
  // Font glyphs for text labels (mooring markers), SELF-HOSTED from web/public/fonts (Noto
  // Sans Regular, OFL — see fonts/ATTRIBUTION.md). Same-origin so it works in dev (Vite serves
  // public/) and prod (the Go webui handler serves the embedded files); no external CDN
  // dependency. Missing ranges 404 (handler-enforced) so the map degrades gracefully.
  glyphs: "/fonts/{fontstack}/{range}.pbf",
  sources: {
    osm: OSM_RASTER_SOURCE,
  },
  layers: [{ id: "osm", type: "raster", source: "osm" }],
};

let pmtilesRegistered = false;

/**
 * Register the PMTiles protocol handler with MapLibre once per module load.
 */
export function ensurePmtilesProtocol(): void {
  if (pmtilesRegistered) return;
  if (typeof maplibregl.addProtocol !== "function") return;
  const protocol = new Protocol();
  maplibregl.addProtocol("pmtiles", protocol.tile as unknown as maplibregl.AddProtocolAction);
  pmtilesRegistered = true;
}

function depthValueExpression(prop: string, depthUnit: DepthUnit): ExpressionSpecification {
  const raw = ["to-number", ["get", prop]] as ExpressionSpecification;
  if (depthUnit === "ft") {
    return ["to-string", ["round", ["*", raw, M_TO_FT]]];
  }
  return ["to-string", ["/", ["round", ["*", raw, 10]], 10]];
}

/**
 * Format NOAA DEPCNT VALDCO contour depths in the town display unit.
 */
export function noaaContourTextField(depthUnit: DepthUnit): ExpressionSpecification {
  return ["concat", depthValueExpression("VALDCO", depthUnit), ` ${depthUnit}`];
}

/**
 * Format NOAA SOUNDG VALSOU sounding depths in the town display unit.
 */
export function noaaSoundingTextField(depthUnit: DepthUnit): ExpressionSpecification {
  return depthValueExpression("VALSOU", depthUnit);
}

/**
 * Format NOAA DRGARE maintained depth (DRVAL1) and optional channel name in the town display unit.
 */
export function noaaDredgedTextField(depthUnit: DepthUnit): ExpressionSpecification {
  const maintained = ["concat", depthValueExpression("DRVAL1", depthUnit), ` ${depthUnit}`] as ExpressionSpecification;
  return [
    "case",
    ["all", ["has", "OBJNAM"], ["has", "DRVAL1"]],
    ["concat", ["get", "OBJNAM"], " · ", maintained],
    ["has", "DRVAL1"],
    maintained,
    ["has", "OBJNAM"],
    ["get", "OBJNAM"],
    "",
  ];
}

/**
 * Map S-57 NATSUR seabed codes to compact S (sand), M (mud), or R (rock) labels.
 */
export function noaaSeabedTextField(): ExpressionSpecification {
  const padded = ["concat", ",", ["to-string", ["coalesce", ["get", "NATSUR"], ""]], ","] as ExpressionSpecification;
  return [
    "case",
    [
      "any",
      ["in", ",9,", padded],
      ["in", ",18,", padded],
      ["in", ",5,", padded],
      ["in", ",6,", padded],
      ["in", ",7,", padded],
      ["in", ",8,", padded],
    ],
    "R",
    ["in", ",4,", padded],
    "S",
    [
      "any",
      ["in", ",1,", padded],
      ["in", ",2,", padded],
      ["in", ",3,", padded],
    ],
    "M",
    "",
  ];
}

/**
 * Build the Tideline nautical chart style for the given town depth unit.
 */
export function buildChartStyle(depthUnit: DepthUnit = "ft"): StyleSpecification {
  return {
    version: 8,
    transition: { duration: TOWN_FADE_MS, delay: 0 },
    glyphs: "/fonts/{fontstack}/{range}.pbf",
    sources: {
      protomaps: {
        type: "vector",
        url: "pmtiles:///tiles/protomaps-new-england.pmtiles",
        attribution: "© OpenStreetMap contributors",
      },
      shoals: {
        type: "vector",
        url: "pmtiles:///tiles/shoals-new-england.pmtiles",
        attribution: "NOAA ENC (not for navigation)",
      },
      noaa: {
        type: "vector",
        url: "pmtiles:///tiles/noaa-enc-new-england.pmtiles",
        attribution: "NOAA ENC (not for navigation)",
      },
      graticule: {
        type: "geojson",
        data: buildGraticule(),
      },
    },
    layers: [
      {
        id: "chart-background",
        type: "background",
        paint: { "background-color": TIDELINE_COLORS.deep },
      },
      {
        id: "chart-shoals",
        type: "fill",
        source: "shoals",
        "source-layer": "shoals",
        maxzoom: 10,
        paint: { "fill-color": TIDELINE_COLORS.shoal },
      },
      {
        id: "chart-noaa-depare",
        type: "fill",
        source: "noaa",
        "source-layer": "depare",
        minzoom: 10,
        paint: {
          "fill-color": [
            "step",
            ["coalesce", ["to-number", ["get", "DRVAL2"]], 999],
            TIDELINE_CHART_DEPTH_BANDS[0],
            2.001,
            TIDELINE_CHART_DEPTH_BANDS[1],
            5.001,
            TIDELINE_CHART_DEPTH_BANDS[2],
            10.001,
            TIDELINE_CHART_DEPTH_BANDS[3],
          ],
        },
      },
      {
        id: "chart-noaa-drgare-fill",
        type: "fill",
        source: "noaa",
        "source-layer": "drgare",
        minzoom: 10,
        paint: {
          "fill-color": NOAA_CHART_STYLE_CONSTANTS.dredgedFill,
          "fill-opacity": 0.45,
        },
      },
      {
        id: "chart-noaa-drgare-line",
        type: "line",
        source: "noaa",
        "source-layer": "drgare",
        minzoom: 12,
        paint: {
          "line-color": TIDELINE_COLORS.muted,
          "line-width": 1,
          "line-dasharray": [4, 3],
          "line-opacity": 0.65,
        },
      },
      {
        id: "chart-noaa-sndwav-line",
        type: "line",
        source: "noaa",
        "source-layer": "sndwav",
        minzoom: 12,
        paint: {
          "line-color": NOAA_CHART_STYLE_CONSTANTS.sandWaveLine,
          "line-width": 1,
          "line-dasharray": [2, 2],
          "line-opacity": 0.55,
        },
      },
      {
        id: "chart-noaa-depcnt-line",
        type: "line",
        source: "noaa",
        "source-layer": "depcnt",
        minzoom: 12,
        paint: {
          "line-color": NOAA_CHART_STYLE_CONSTANTS.contourLine,
          "line-width": 0.85,
          "line-opacity": 0.45,
        },
      },
      {
        id: "chart-land",
        type: "fill",
        source: "protomaps",
        "source-layer": "earth",
        paint: { "fill-color": TIDELINE_COLORS.land },
      },
      {
        id: "chart-shoreline",
        type: "line",
        source: "protomaps",
        "source-layer": "earth",
        paint: { "line-color": NOAA_CHART_STYLE_CONSTANTS.shoreline, "line-width": 1 },
      },
      {
        id: "chart-water-inland",
        type: "fill",
        source: "protomaps",
        "source-layer": "water",
        // The Protomaps water layer includes the ocean. Tint only lakes and rivers, so deep
        // water keeps the near-white background.
        filter: ["!=", ["get", "kind"], "ocean"],
        paint: { "fill-color": TIDELINE_COLORS.shoal },
      },
      {
        id: "chart-graticule-lines",
        type: "line",
        source: "graticule",
        filter: ["==", ["get", "kind"], "line"],
        paint: { "line-color": TIDELINE_COLORS.line, "line-width": 1, "line-opacity": 0.7 },
      },
      {
        id: "chart-graticule-labels",
        type: "symbol",
        source: "graticule",
        filter: ["==", ["get", "kind"], "label"],
        layout: {
          "text-field": ["get", "label"],
          "text-font": ["Noto Sans Regular"],
          "text-size": 10,
        },
        paint: {
          "text-color": TIDELINE_COLORS.muted,
          "text-halo-color": TIDELINE_COLORS.deep,
          "text-halo-width": 1,
        },
      },
      {
        id: "chart-noaa-depcnt-labels",
        type: "symbol",
        source: "noaa",
        "source-layer": "depcnt",
        minzoom: 12,
        filter: ["has", "VALDCO"],
        layout: {
          "symbol-placement": "line",
          "symbol-spacing": 350,
          "text-field": noaaContourTextField(depthUnit),
          "text-font": ["Noto Sans Regular"],
          "text-size": 10,
        },
        paint: {
          "text-color": TIDELINE_COLORS.slate,
          "text-halo-color": TIDELINE_COLORS.deep,
          "text-halo-width": 1.5,
          "text-opacity": 0.85,
        },
      },
      {
        id: "chart-noaa-drgare-labels",
        type: "symbol",
        source: "noaa",
        "source-layer": "drgare",
        minzoom: 13,
        filter: ["any", ["has", "DRVAL1"], ["has", "OBJNAM"]],
        layout: {
          "text-field": noaaDredgedTextField(depthUnit),
          "text-font": ["Noto Sans Regular"],
          "text-size": 10,
        },
        paint: {
          "text-color": TIDELINE_COLORS.slate,
          "text-halo-color": TIDELINE_COLORS.deep,
          "text-halo-width": 1.2,
          "text-opacity": 0.85,
        },
      },
      {
        id: "chart-noaa-soundings",
        type: "symbol",
        source: "noaa",
        "source-layer": "soundg",
        minzoom: 14,
        filter: ["has", "VALSOU"],
        layout: {
          "text-field": noaaSoundingTextField(depthUnit),
          "text-font": ["Noto Sans Regular"],
          "text-size": 10,
          "text-padding": 6,
        },
        paint: {
          "text-color": TIDELINE_COLORS.slate,
          "text-halo-color": TIDELINE_COLORS.deep,
          "text-halo-width": 1.2,
          "text-opacity": 0.85,
        },
      },
      {
        id: "chart-noaa-seabed",
        type: "symbol",
        source: "noaa",
        "source-layer": "sbdare",
        minzoom: 15,
        filter: ["has", "NATSUR"],
        layout: {
          "text-field": noaaSeabedTextField(),
          "text-font": ["Noto Sans Regular"],
          "text-size": 10,
          "text-letter-spacing": 0.05,
          "text-padding": 8,
        },
        paint: {
          "text-color": TIDELINE_COLORS.muted,
          "text-halo-color": TIDELINE_COLORS.deep,
          "text-halo-width": 1.2,
          "text-opacity": 0.9,
        },
      },
      {
        id: "chart-water-labels",
        type: "symbol",
        source: "protomaps",
        "source-layer": "water",
        layout: {
          "text-field": ["get", "name"],
          "text-font": ["Noto Sans Regular"],
          "text-size": 12,
          "text-letter-spacing": 0.12,
        },
        paint: {
          "text-color": NOAA_CHART_STYLE_CONSTANTS.waterLabel,
          "text-halo-color": TIDELINE_COLORS.deep,
          "text-halo-width": 1,
        },
      },
      {
        id: "chart-place-labels",
        type: "symbol",
        source: "protomaps",
        "source-layer": "places",
        layout: {
          "text-field": ["get", "name"],
          "text-font": ["Noto Sans Regular"],
          "text-size": 12,
        },
        paint: {
          "text-color": TIDELINE_COLORS.slate,
          "text-halo-color": TIDELINE_COLORS.land,
          "text-halo-width": 1,
        },
      },
    ],
  };
}

/**
 * Default Tideline nautical chart base style in feet (used on /explore and ft towns).
 */
export const chartStyle: StyleSpecification = buildChartStyle("ft");

/**
 * Update NOAA depth label text-field expressions on an active chart map when town depthUnit changes.
 */
export function applyChartDepthUnit(map: Map, depthUnit: DepthUnit): void {
  if (map.getLayer("chart-noaa-depcnt-labels")) {
    map.setLayoutProperty("chart-noaa-depcnt-labels", "text-field", noaaContourTextField(depthUnit));
  }
  if (map.getLayer("chart-noaa-soundings")) {
    map.setLayoutProperty("chart-noaa-soundings", "text-field", noaaSoundingTextField(depthUnit));
  }
  if (map.getLayer("chart-noaa-drgare-labels")) {
    map.setLayoutProperty("chart-noaa-drgare-labels", "text-field", noaaDredgedTextField(depthUnit));
  }
}

const BASEMAP_PREF = "harbor-basemap";
const CHART_BASEMAP_PREF = "harbor-basemap-chart";
// A folded map: the icon of the base map button.
const BASEMAP_ICON =
  '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polygon points="3 6 9 3 15 6 21 3 21 18 15 21 9 18 3 21"/><line x1="9" y1="3" x2="9" y2="18"/><line x1="15" y1="6" x2="15" y2="21"/></svg>';
// The mark of the chosen base map in the menu.
const CHECK_ICON =
  '<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polyline points="5 12 10 17 19 7"/></svg>';

// Keep OSM underneath the imagery for locations outside its coverage and for wide views.
// Source zoom limits let MapLibre enlarge existing tiles when the user zooms in further.
const imagery: { id: string; label: string; source: RasterSourceSpecification }[] = [
  {
    id: "satellite", label: "Satellite · Esri",
    source: {
      type: "raster", tileSize: 256, maxzoom: 19,
      tiles: ["https://server.arcgisonline.com/ArcGIS/rest/services/World_Imagery/MapServer/tile/{z}/{y}/{x}"],
      attribution: "Imagery © Esri",
    },
  },
];

// Add before harbor and editor layers. Changing the base only changes visibility, preserving overlays and the view.
export function addBaseMapSelector(map: Map, opts?: { defaultBase?: "chart" | "osm"; position?: ControlPosition }) {
  if (map.getLayer("satellite")) return;
  const isChart = opts?.defaultBase === "chart";
  const prefKey = isChart ? CHART_BASEMAP_PREF : BASEMAP_PREF;
  const baseOption = isChart
    ? { id: "chart", label: "Nautical chart" }
    : { id: "osm", label: "Streets · OpenStreetMap" };
  const toggleLayers = isChart
    ? [{ id: "osm", label: "Streets · OpenStreetMap", source: OSM_RASTER_SOURCE }, ...imagery]
    : imagery;

  for (const { id, source } of toggleLayers) {
    map.addSource(id, source);
    map.addLayer({ id, type: "raster", source: id, layout: { visibility: "none" } });
  }

  // The control is one icon button, the size of a zoom button. A click opens a small menu to the
  // left of it, so the controls under it do not move. A choice, Escape or a click outside closes it.
  const root = document.createElement("div");
  root.className = "maplibregl-ctrl map-basemap";
  const group = document.createElement("div");
  group.className = "maplibregl-ctrl-group";
  const toggle = document.createElement("button");
  toggle.type = "button";
  toggle.className = "map-basemap-toggle";
  toggle.title = "Base map";
  toggle.setAttribute("aria-label", "Choose a base map");
  toggle.setAttribute("aria-haspopup", "menu");
  toggle.innerHTML = BASEMAP_ICON;
  group.appendChild(toggle);

  const menu = document.createElement("div");
  menu.className = "map-basemap-menu";
  menu.setAttribute("role", "menu");
  menu.setAttribute("aria-label", "Base map");
  const items = [baseOption, ...toggleLayers].map(({ id, label }) => {
    const item = document.createElement("button");
    item.type = "button";
    item.setAttribute("role", "menuitemradio");
    item.dataset.basemap = id;
    const text = document.createElement("span");
    text.textContent = label;
    const check = document.createElement("span");
    check.className = "map-basemap-check";
    check.innerHTML = CHECK_ICON;
    item.append(text, check);
    menu.appendChild(item);
    return item;
  });

  let activeId = "";
  let probeId = 0;
  function probeChartTiles() {
    if (!isChart || activeId !== "chart" || typeof fetch !== "function") return;
    const seq = ++probeId;
    void fetch("/tiles/protomaps-new-england.pmtiles", { method: "HEAD" })
      .then((res) => {
        if (seq !== probeId || activeId !== "chart" || res.ok) return;
        if (map.getLayer("satellite")) map.setLayoutProperty("satellite", "visibility", "visible");
      })
      .catch(() => {
        if (seq !== probeId || activeId !== "chart") return;
        if (map.getLayer("satellite")) map.setLayoutProperty("satellite", "visibility", "visible");
      });
  }

  function choose(id: string) {
    activeId = id;
    for (const item of items) item.setAttribute("aria-checked", String(item.dataset.basemap === id));
    for (const layer of toggleLayers) {
      map.setLayoutProperty(layer.id, "visibility", layer.id === id ? "visible" : "none");
    }
    if (isChart && id === "chart") probeChartTiles();
  }
  let saved: string | null = null;
  try { saved = localStorage.getItem(prefKey); } catch { /* Storage can be disabled. */ }
  choose(toggleLayers.some(({ id }) => id === saved) ? saved! : baseOption.id);

  let isOpen = false;
  const setOpen = (open: boolean) => {
    isOpen = open;
    menu.hidden = !open;
    toggle.setAttribute("aria-expanded", String(open));
  };
  setOpen(false);
  toggle.onclick = () => {
    setOpen(!isOpen);
    if (isOpen) (items.find((i) => i.getAttribute("aria-checked") === "true") ?? items[0]).focus();
  };
  for (const item of items) {
    item.onclick = () => {
      const id = item.dataset.basemap!;
      choose(id);
      try { localStorage.setItem(prefKey, id); } catch { /* The choice still works without storage. */ }
      setOpen(false);
      toggle.focus();
    };
  }
  // The keyboard: the arrows move in the menu, Escape closes it.
  toggle.onkeydown = (ev) => {
    if (ev.key === "Escape" && isOpen) {
      ev.preventDefault();
      ev.stopPropagation();
      setOpen(false);
    }
  };
  menu.onkeydown = (ev) => {
    const at = items.indexOf(document.activeElement as HTMLButtonElement);
    if (ev.key === "Escape") {
      ev.preventDefault();
      ev.stopPropagation();
      setOpen(false);
      toggle.focus();
    } else if (ev.key === "ArrowDown" || ev.key === "ArrowUp") {
      ev.preventDefault();
      items[(at + (ev.key === "ArrowDown" ? 1 : items.length - 1)) % items.length].focus();
    }
  };
  const onOutside = (ev: Event) => {
    if (isOpen && !root.contains(ev.target as Node)) setOpen(false);
  };
  const onDocKeyDown = (ev: KeyboardEvent) => {
    if (!isOpen || ev.defaultPrevented || ev.key !== "Escape") return;
    if (document.querySelector('[role="dialog"][aria-modal="true"]')) return;
    ev.preventDefault();
    ev.stopPropagation();
    const focusInside = root.contains(document.activeElement);
    setOpen(false);
    if (focusInside) toggle.focus();
  };
  root.append(group, menu);
  map.addControl(
    {
      onAdd: () => {
        document.addEventListener("pointerdown", onOutside);
        document.addEventListener("focusin", onOutside);
        document.addEventListener("keydown", onDocKeyDown);
        return root;
      },
      onRemove: () => {
        document.removeEventListener("pointerdown", onOutside);
        document.removeEventListener("focusin", onOutside);
        document.removeEventListener("keydown", onDocKeyDown);
        root.remove();
      },
    },
    opts?.position ?? "top-right",
  );
}
