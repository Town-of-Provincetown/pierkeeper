import type * as maplibregl from "maplibre-gl";
import type { MapData } from "./useMapData";
import { FEATURE_STYLES, STRUCTURE_KIND_COLORS, depthRampGradient, HIDDEN_MOORING_STATUSES, MOORING_STATUS_COLORS } from "./featureStyles";
import { loadLayerPrefs, saveLayerPref, layerVisible, type LayerPrefs } from "./layerPrefs";
import { layerId, OWN_PREFIX, type HarborLayerName } from "./layerIds";
import { addCatalogLayer, catalogKey, firstMinZoom, removeCatalogLayer, type CatalogLayer } from "./catalogLayers";
import { addSonarRaster, removeSonarRaster } from "./sonarRaster";

// The mooring layers a "show expired & derelict" filter governs (the dot, its label, and its
// faint swing circles — so a hidden mooring hides entirely). Names, not ids: see layerId.
export const MOORING_FILTER_LAYERS = ["moorings-pt", "moorings-label", "mooring-circles-fill", "mooring-circles-line"] as const satisfies readonly HarborLayerName[];

// hasHiddenStatusMoorings reports whether the /map data carries ANY expired/removed/derelict
// mooring — the data-driven gate for showing the "Show expired & derelict" toggle (mirrors the
// `present(data)` pattern). Both visitor and admin reads include those statuses.
// Pure (no MapLibre), so it's the unit-testable core.
export function hasHiddenStatusMoorings(data: MapData): boolean {
  const features = (data.moorings as { features?: { properties?: { status?: unknown } }[] } | undefined)?.features ?? [];
  const hidden: readonly string[] = HIDDEN_MOORING_STATUSES;
  return features.some((f) => hidden.includes(String(f.properties?.status ?? "")));
}

// mooringStatusFilter builds the MapLibre filter expression for the mooring layers. When
// `showHidden` is false (default), it EXCLUDES the expired/removed/derelict statuses; when true,
// it returns null (no filter → every mooring shows). expired_reserved is never filtered (it's a
// held spot, always shown). Pure + unit-tested.
export function mooringStatusFilter(showHidden: boolean): unknown[] | null {
  if (showHidden) return null;
  // ["!", ["in", ["get","status"], ["literal", [...hidden]]]]
  return ["!", ["in", ["get", "status"], ["literal", [...HIDDEN_MOORING_STATUSES]]]];
}

// applyMooringStatusFilter sets/clears the filter on every mooring layer of one harbor (the
// prefix, see layerId; "" is the town's own harbor) present on the map.
export function applyMooringStatusFilter(map: maplibregl.Map, showHidden: boolean, prefix: string = OWN_PREFIX): void {
  const filter = mooringStatusFilter(showHidden);
  for (const name of MOORING_FILTER_LAYERS) {
    const id = layerId(prefix, name);
    if (map.getLayer(id)) map.setFilter(id, filter as maplibregl.FilterSpecification | null);
  }
}

// A toggle group = one user-facing checkbox that controls one or more MapLibre layers,
// plus a `swatch` that previews the layer's map color (so the panel doubles as a legend).
// `layers` lists the name of every layer in the group (the panel works on the town's own
// harbor, prefix "": see layerId); `present(data)` decides whether the group
// has any data to show — only groups that pass render a row.
export type ToggleGroup = {
  key: "harbor" | "restricted" | "mooring-fields" | "moorings" | "patons" | "structures" | "depth" | "sonar" | "eelgrass" | "mooring-blocks";
  label: string;
  layers: HarborLayerName[];
  present: (data: MapData) => boolean;
  // swatch: how to draw the little color chip. `brand` uses the per-tenant brand color.
  swatch: { kind: "outline" | "fill" | "dash" | "dot" | "diamond" | "gradient"; color?: string; brand?: boolean };
  // defaultVisible: whether the group starts on when the person has not chosen. Absent = on.
  defaultVisible?: (ctx: { admin: boolean }) => boolean;
  // persist: whether the browser saves this choice across reloads. Absent = true.
  persist?: boolean;
};

// groupDefaultVisible says whether a group starts on for this viewer (before any saved choice).
export function groupDefaultVisible(g: ToggleGroup, admin: boolean): boolean {
  return g.defaultVisible ? g.defaultVisible({ admin }) : true;
}

function fcCount(v: unknown): number {
  return ((v as { features?: unknown[] } | undefined)?.features ?? []).length;
}

// The full catalog of toggleable layer groups (declared once), in render order. Survey
// display layers (depth/eelgrass/mooring-blocks) come last so they read as a distinct group
// below the core harbor layers.
export const LAYER_TOGGLE_GROUPS: ToggleGroup[] = [
  { key: "harbor", label: "Harbor", layers: ["harbor-line", "approved-fill"], present: (d) => fcCount(d.harbors) > 0, swatch: { kind: "outline", brand: true } },
  { key: "restricted", label: "Restricted zones", layers: ["restricted-fill", "restricted-line"], present: (d) => fcCount(d.restrictedAreas) > 0, swatch: { kind: "fill", color: FEATURE_STYLES.restricted.color } },
  { key: "mooring-fields", label: "Mooring fields", layers: ["mooring-field-fill", "mooring-field-line"], present: (d) => fcCount(d.mooringFields) > 0, swatch: { kind: "dash", color: FEATURE_STYLES["mooring-field"].color } },
  { key: "moorings", label: "Moorings", layers: ["moorings-pt", "moorings-label", "mooring-circles-fill", "mooring-circles-line"], present: (d) => fcCount(d.moorings) > 0, swatch: { kind: "dot", brand: true } },
  { key: "patons", label: "PATONs", layers: ["patons-pt", "patons-label"], present: (d) => fcCount(d.patons) > 0, swatch: { kind: "diamond", color: "#0D1B1E" } },
  { key: "structures", label: "Structures", layers: ["structures-3d", "structures-line"], present: (d) => fcCount(d.structures) > 0, swatch: { kind: "fill", color: STRUCTURE_KIND_COLORS.pier_deck } },
  // The inventory (what residents can apply for) is not one group: each tree gets its own row,
  // after Moorings. See inventoryTreeRows below.
  { key: "depth", label: "Depth", layers: ["depth-raster"], present: (d) => d.settings.hasDepthSurvey === true, swatch: { kind: "gradient" } },
  {
    key: "sonar",
    label: "Sonar",
    layers: ["sonar-raster"],
    present: (d) => d.settings.hasSonarSurvey === true,
    swatch: { kind: "fill", color: "#64748b" },
    defaultVisible: () => false,
    persist: false,
  },
  { key: "eelgrass", label: "Eelgrass", layers: ["eelgrass-line"], present: (d) => fcCount(d.eelgrass) > 0, swatch: { kind: "outline", color: FEATURE_STYLES.eelgrass.color } },
  { key: "mooring-blocks", label: "Mooring blocks", layers: ["mooring-blocks-pt"], present: (d) => fcCount(d.mooringBlocks) > 0, swatch: { kind: "dot", color: FEATURE_STYLES["mooring-block"].color } },
];

// ---- Spatial permit types: one row per active area or inventory permit type ----
// Area permit types share the permit-areas-* layers (filtered by `typeId`), and inventory
// permit types share the inventory-* layers (filtered by comma-separated `typeIds`). Keeping a
// shared item visible whenever at least one selling permit type stays enabled ensures hiding
// one type hides only features sold exclusively by that type.

// The permit-area layers, split by geometry type so polygons and points render cleanly.
export const PERMIT_AREA_POLYGON_LAYERS = ["permit-areas-fill", "permit-areas-line"] as const satisfies readonly HarborLayerName[];
export const PERMIT_AREA_POINT_LAYERS = ["permit-areas-pt"] as const satisfies readonly HarborLayerName[];
export const PERMIT_AREA_LABEL_LAYERS = ["permit-areas-label"] as const satisfies readonly HarborLayerName[];
export const PERMIT_AREA_POLYGON_FILTER: unknown[] = ["in", ["geometry-type"], ["literal", ["Polygon", "MultiPolygon"]]];
export const PERMIT_AREA_POINT_FILTER: unknown[] = ["==", ["geometry-type"], "Point"];

// The inventory layers. The group layers also keep a zoom rule: a group whose units all have
// their own point hides its marker from zoom 16, where its unit dots take over.
export const INVENTORY_GROUP_LAYERS = ["inventory-groups-pt", "inventory-groups-label"] as const satisfies readonly HarborLayerName[];
export const INVENTORY_UNIT_LAYERS = ["inventory-units-pt", "inventory-units-label", "inventory-unit-areas-fill", "inventory-unit-areas-line", "inventory-unit-areas-label"] as const satisfies readonly HarborLayerName[];
export const INVENTORY_GROUP_ZOOM_FILTER: unknown[] = ["any", ["!", ["to-boolean", ["get", "pointed"]]], ["<", ["zoom"], 16]];

// The prefix of a spatial permit type's key in the layer panel and saved choices: "permit-type:<id>".
export const PERMIT_TYPE_KEY_PREFIX = "permit-type:";
// An inventory permit type row's swatch: a green dot, the color of an open marker.
const INVENTORY_SWATCH: ToggleGroup["swatch"] = { kind: "dot", color: "#16a34a" };

export type PermitAreaRow = { key: string; id: string; label: string; swatch: ToggleGroup["swatch"] };
export type InventoryTypeRow = { key: string; id: string; label: string };

// permitAreaRows returns one row per active area-mode permit type in the data.
export function permitAreaRows(data: MapData): PermitAreaRow[] {
  return (data.permitAreas ?? []).map((a) => {
    const geomType = (a.areaGeom as { type?: string } | null | undefined)?.type;
    const swatch: ToggleGroup["swatch"] =
      geomType === "Point"
        ? { kind: "dot", color: FEATURE_STYLES["permit-area"].color }
        : { kind: "fill", color: FEATURE_STYLES["permit-area"].color };
    return { key: PERMIT_TYPE_KEY_PREFIX + a.id, id: a.id, label: a.name, swatch };
  });
}

// hiddenPermitAreaIds returns the ids of the area-mode permit types the person chose to hide.
export function hiddenPermitAreaIds(areas: { id: string }[] | undefined, prefs: LayerPrefs): string[] {
  return (areas ?? []).filter((a) => !layerVisible(prefs, PERMIT_TYPE_KEY_PREFIX + a.id, true)).map((a) => a.id);
}

// permitAreaLayerFilters builds the filter for each permit-area layer, combining geometry-type
// filters with any hidden permit-area ids.
export function permitAreaLayerFilters(hiddenIds: string[]): Partial<Record<HarborLayerName, unknown[] | null>> {
  const typeFilter = hiddenIds.length > 0 ? ["!", ["in", ["get", "typeId"], ["literal", [...hiddenIds]]]] : null;
  const out: Partial<Record<HarborLayerName, unknown[] | null>> = {};
  for (const id of PERMIT_AREA_POLYGON_LAYERS) {
    out[id] = typeFilter ? ["all", PERMIT_AREA_POLYGON_FILTER, typeFilter] : PERMIT_AREA_POLYGON_FILTER;
  }
  for (const id of PERMIT_AREA_POINT_LAYERS) {
    out[id] = typeFilter ? ["all", PERMIT_AREA_POINT_FILTER, typeFilter] : PERMIT_AREA_POINT_FILTER;
  }
  for (const id of PERMIT_AREA_LABEL_LAYERS) {
    out[id] = typeFilter;
  }
  return out;
}

// applyPermitAreaFilters sets the filters on every permit-area layer of one harbor present on the map.
export function applyPermitAreaFilters(map: maplibregl.Map, hiddenIds: string[], prefix: string = OWN_PREFIX): void {
  for (const [name, filter] of Object.entries(permitAreaLayerFilters(hiddenIds)) as [HarborLayerName, unknown[] | null][]) {
    const id = layerId(prefix, name);
    if (map.getLayer(id)) map.setFilter(id, filter as maplibregl.FilterSpecification | null);
  }
}

// inventoryTypeRows returns one row per active inventory permit type in the data.
export function inventoryTypeRows(data: MapData): InventoryTypeRow[] {
  return (data.inventoryTypes ?? []).map((t) => ({ key: PERMIT_TYPE_KEY_PREFIX + t.id, id: t.id, label: t.name }));
}

// hiddenInventoryTypeIds returns the ids of the inventory permit types the person chose to hide.
export function hiddenInventoryTypeIds(types: { id: string }[] | undefined, prefs: LayerPrefs): string[] {
  return (types ?? []).filter((t) => !layerVisible(prefs, PERMIT_TYPE_KEY_PREFIX + t.id, true)).map((t) => t.id);
}

// typeIdsMatchFilter builds a MapLibre filter that keeps features whose comma-separated `typeIds`
// property contains at least one visible permit type id (wrapped in commas so "t1" never matches "t10").
export function typeIdsMatchFilter(visibleTypeIds: string[]): unknown[] {
  if (visibleTypeIds.length === 0) return ["==", ["get", "id"], "__none__"];
  const checks = visibleTypeIds.map((id) => [
    "in",
    `,${id},`,
    ["concat", ",", ["coalesce", ["get", "typeIds"], ""], ","],
  ]);
  return checks.length === 1 ? checks[0] : ["any", ...checks];
}

// inventoryLayerFilters builds the filter for each inventory layer, keyed by the layer name: keep
// features sold by at least one visible permit type, and keep the zoom rule on the group layers.
// null = no filter. Pure, so it is unit-tested.
export function inventoryLayerFilters(allTypeIds: string[], hiddenTypeIds: string[]): Partial<Record<HarborLayerName, unknown[] | null>> {
  let typeFilter: unknown[] | null = null;
  if (hiddenTypeIds.length > 0) {
    const hidden = new Set(hiddenTypeIds);
    const visible = allTypeIds.filter((id) => !hidden.has(id));
    typeFilter = typeIdsMatchFilter(visible);
  }
  const out: Partial<Record<HarborLayerName, unknown[] | null>> = {};
  for (const id of INVENTORY_GROUP_LAYERS) out[id] = typeFilter ? ["all", INVENTORY_GROUP_ZOOM_FILTER, typeFilter] : INVENTORY_GROUP_ZOOM_FILTER;
  for (const id of INVENTORY_UNIT_LAYERS) out[id] = typeFilter;
  return out;
}

// applyInventoryFilters sets the filters on every inventory layer of one harbor (the prefix, see
// layerId; "" is the town's own harbor) present on the map.
export function applyInventoryFilters(map: maplibregl.Map, allTypeIds: string[], hiddenTypeIds: string[], prefix: string = OWN_PREFIX): void {
  for (const [name, filter] of Object.entries(inventoryLayerFilters(allTypeIds, hiddenTypeIds)) as [HarborLayerName, unknown[] | null][]) {
    const id = layerId(prefix, name);
    if (map.getLayer(id)) map.setFilter(id, filter as maplibregl.FilterSpecification | null);
  }
}

// presentToggleGroups returns just the groups that have data — the rows the panel renders.
// Pure (no MapLibre), so it's the unit-testable core.
export function presentToggleGroups(data: MapData): ToggleGroup[] {
  return LAYER_TOGGLE_GROUPS.filter((g) => g.present(data));
}

// swatchEl builds the little color chip for a group, previewing how the layer looks on the map.
function swatchEl(g: ToggleGroup, brand: string): HTMLElement {
  const s = document.createElement("span");
  s.style.flex = "0 0 auto";
  s.style.width = "13px";
  s.style.height = "13px";
  s.style.display = "inline-block";
  const color = g.swatch.brand ? brand : (g.swatch.color ?? "#94a3b8");
  switch (g.swatch.kind) {
    case "gradient":
      s.style.background = depthRampGradient();
      s.style.borderRadius = "3px";
      break;
    case "dot":
      s.style.background = color;
      s.style.borderRadius = "999px";
      break;
    case "diamond":
      s.style.background = color;
      s.style.borderRadius = "2px";
      s.style.transform = "rotate(45deg) scale(0.82)";
      break;
    case "fill":
      s.style.background = color;
      s.style.opacity = "0.55";
      s.style.border = `1px solid ${color}`;
      s.style.borderRadius = "3px";
      break;
    case "dash":
      s.style.border = `1.5px dashed ${color}`;
      s.style.borderRadius = "3px";
      break;
    case "outline":
    default:
      s.style.border = `2px solid ${color}`;
      s.style.borderRadius = "3px";
      break;
  }
  return s;
}

// Feather "layers" glyph for the collapsed button.
const LAYERS_ICON =
  '<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polygon points="12 2 2 7 12 12 22 7 12 2"/><polyline points="2 17 12 22 22 17"/><polyline points="2 12 12 17 22 12"/></svg>';

// addLayerToggles mounts a "Map layers" panel (one row per data-bearing layer group, each
// with a color swatch + checkbox) as a MapLibre control in the top-right control stack,
// styled to match the app's overlay cards. Most groups start visible; Sonar starts off and
// loads tiles only when selected. The panel is COLLAPSIBLE — a small layers-icon button
// expands it; it starts collapsed on narrow (mobile) viewports so it doesn't crowd the
// screen. onDepthToggle bridges the Depth checkbox state to React so the depth legend shows
// only while Depth is on.
// newToggleGroups returns the groups that now have data but have no row yet, in catalog order.
// The control calls it when the data changes, so a layer whose data arrives late (the
// inventory) still gets its row. Pure, so it is unit-tested.
export function newToggleGroups(data: MapData, shown: ReadonlySet<string>): ToggleGroup[] {
  return presentToggleGroups(data).filter((g) => !shown.has(g.key));
}

// LayerToggles is the handle addLayerToggles returns: refresh(data) adds the rows of groups
// and inventory trees whose data arrived after the map loaded.
// `admin` updates who is viewing (the sign-in check can end after the map loads).
// `dispose` takes the panel off the map (the current town changed: its rows act on another town).
export type LayerToggles = { refresh: (data: MapData, admin?: boolean) => void; dispose: () => void };

export function addLayerToggles(
  map: maplibregl.Map,
  opts: { data: MapData; brand?: string; admin?: boolean; startOpen?: boolean; onDepthToggle?: (visible: boolean) => void; prefix?: string } = { data: {} as MapData },
): LayerToggles {
  // The panel acts on the layers of one harbor: the plain names on an editor map, the current
  // town's prefix on the one map.
  const prefix = opts.prefix ?? OWN_PREFIX;
  const groups = presentToggleGroups(opts.data);
  // The "show expired & derelict" toggle is data-driven: render when the read contains an
  // expired, removed, or derelict mooring. It starts checked so all moorings show by default.
  const showExpiredToggle = hasHiddenStatusMoorings(opts.data);
  const brand = opts.brand ?? "#0f172a";
  // Expired, removed, and derelict moorings stay visible by default on visitor and admin maps;
  // the user can uncheck "Show expired & derelict" to filter them out.

  const root = document.createElement("div");
  root.className = "maplibregl-ctrl";

  // Collapsed form: a single icon button styled like the other map controls (e.g. satellite).
  const collapsed = document.createElement("div");
  collapsed.className = "maplibregl-ctrl-group";
  const iconBtn = document.createElement("button");
  iconBtn.type = "button";
  iconBtn.title = "Map layers";
  iconBtn.setAttribute("aria-label", "Show map layers");
  iconBtn.innerHTML = LAYERS_ICON;
  iconBtn.style.display = "flex";
  iconBtn.style.alignItems = "center";
  iconBtn.style.justifyContent = "center";
  iconBtn.style.color = "#334155";
  collapsed.appendChild(iconBtn);
  root.appendChild(collapsed);

  // Expanded form: the full card.
  const wrap = document.createElement("div");
  // A longer label grows the panel.
  wrap.style.minWidth = "216px";
  wrap.style.boxSizing = "border-box";
  // Catalog layers can make a long list: index.css limits the height, and the list scrolls.
  wrap.className = "map-layers-panel";
  // Solid: on a phone the open panel can lie over the side box, whose text showed through.
  wrap.style.background = "#fff";
  wrap.style.borderRadius = "12px";
  wrap.style.boxShadow = "0 4px 14px rgba(15,23,42,0.18)";
  wrap.style.padding = "9px 11px";
  wrap.style.font = "12px/1.45 -apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,sans-serif";
  wrap.style.color = "#334155";
  root.appendChild(wrap);

  // Header doubles as the collapse control (tap to hide the panel back to the icon).
  const header = document.createElement("button");
  header.type = "button";
  header.setAttribute("aria-label", "Hide map layers");
  header.style.display = "flex";
  header.style.alignItems = "center";
  header.style.justifyContent = "space-between";
  header.style.gap = "10px";
  header.style.width = "100%";
  header.style.padding = "0";
  header.style.margin = "0 0 6px";
  header.style.background = "none";
  header.style.border = "none";
  header.style.cursor = "pointer";
  const headerLabel = document.createElement("span");
  headerLabel.textContent = "Map layers";
  headerLabel.style.fontSize = "10px";
  headerLabel.style.fontWeight = "700";
  headerLabel.style.letterSpacing = "0.06em";
  headerLabel.style.textTransform = "uppercase";
  headerLabel.style.color = "#94a3b8";
  const chevron = document.createElement("span");
  chevron.innerHTML =
    '<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round"><polyline points="18 15 12 9 6 15"/></svg>';
  chevron.style.color = "#cbd5e1";
  chevron.style.display = "flex";
  header.appendChild(headerLabel);
  header.appendChild(chevron);
  wrap.appendChild(header);

  // Collapse/expand wiring. Starts collapsed on narrow (mobile) viewports, and on an embedded
  // map (startOpen false), where the open panel would cover the map.
  const setCollapsed = (c: boolean) => {
    collapsed.style.display = c ? "" : "none";
    wrap.style.display = c ? "none" : "block";
  };
  iconBtn.onclick = () => setCollapsed(false);
  header.onclick = () => setCollapsed(true);
  const isMobile = typeof window !== "undefined" && window.innerWidth < 768;
  setCollapsed(isMobile || opts.startOpen === false);

  // The group rows go in their own box, so a row added later stays above the
  // "show expired" row.
  const rowsBox = document.createElement("div");
  wrap.appendChild(rowsBox);
  const shown = new Set<string>();
  let admin = opts.admin ?? false;
  let hasSonar = opts.data.settings.hasSonarSurvey === true;
  let sonarCheckbox: HTMLInputElement | null = null;

  // Keep catalog order: a late row goes before the first row that comes after it. The spatial
  // permit-type rows sit right after Moorings, in the order they arrive.
  const mooringsAt = LAYER_TOGGLE_GROUPS.findIndex((x) => x.key === "moorings");
  const order = (k: string | undefined) => (k?.startsWith(PERMIT_TYPE_KEY_PREFIX) ? mooringsAt + 0.5 : LAYER_TOGGLE_GROUPS.findIndex((x) => x.key === k));
  const makeRow = (
    key: string,
    label: string,
    swatch: ToggleGroup["swatch"],
    checked: boolean,
    onChange: (on: boolean) => void,
    persist = true,
    box = rowsBox,
  ): HTMLInputElement => {
    shown.add(key);
    const row = document.createElement("label");
    row.style.display = "flex";
    row.style.alignItems = "center";
    row.style.gap = "8px";
    row.style.cursor = "pointer";
    row.style.whiteSpace = "nowrap";
    row.style.padding = "2px 0";

    const cb = document.createElement("input");
    cb.type = "checkbox";
    cb.checked = checked;
    cb.style.cursor = "pointer";
    cb.style.margin = "0";
    cb.style.accentColor = brand;
    cb.onchange = () => {
      onChange(cb.checked);
      if (persist) saveLayerPref(key, cb.checked);
    };

    const text = document.createElement("span");
    text.textContent = label;
    text.style.flex = "1 1 auto";

    row.appendChild(cb);
    row.appendChild(swatchEl({ swatch } as ToggleGroup, brand));
    row.appendChild(text);
    row.dataset.key = key;
    const next = Array.from(box.children).find((el) => order((el as HTMLElement).dataset.key) > order(key));
    box.insertBefore(row, next ?? null);
    return cb;
  };

  const addRow = (g: ToggleGroup) => {
    const persist = g.persist !== false;
    // Restore the group's saved visibility when persisted; otherwise use its default.
    const visible = persist ? layerVisible(loadLayerPrefs(), g.key, groupDefaultVisible(g, admin)) : groupDefaultVisible(g, admin);
    const applyVisibility = (vis: boolean) => {
      if (g.key === "sonar") {
        if (vis && hasSonar) addSonarRaster(map, prefix);
        else removeSonarRaster(map, prefix);
        return;
      }
      const v = vis ? "visible" : "none";
      for (const name of g.layers) {
        const id = layerId(prefix, name);
        if (map.getLayer(id)) map.setLayoutProperty(id, "visibility", v);
      }
      if (g.key === "depth") opts.onDepthToggle?.(vis);
    };
    // Apply the initial state to the map up front (vector and depth layers start visible, so
    // this hides any layer the user turned off and seeds the depth legend state).
    applyVisibility(visible);
    const cb = makeRow(g.key, g.label, g.swatch, visible, applyVisibility, persist);
    if (g.key === "sonar") sonarCheckbox = cb;
  };

  // The spatial permit types the person turned off. Each starts on unless a saved choice says otherwise.
  const hiddenAreaIds = new Set<string>();
  const hiddenInventoryIds = new Set<string>();
  let hasPermitAreas = false;
  let hasInventoryTypes = false;
  let allInventoryTypeIds: string[] = [];

  const addPermitTypeRows = (data: MapData) => {
    for (const a of permitAreaRows(data)) {
      if (!shown.has(a.key)) {
        hasPermitAreas = true;
        const visible = layerVisible(loadLayerPrefs(), a.key, true);
        if (!visible) hiddenAreaIds.add(a.id);
        makeRow(a.key, a.label, a.swatch, visible, (on) => {
          if (on) hiddenAreaIds.delete(a.id);
          else hiddenAreaIds.add(a.id);
          applyPermitAreaFilters(map, [...hiddenAreaIds], prefix);
        });
      }
    }
    if (hasPermitAreas) applyPermitAreaFilters(map, [...hiddenAreaIds], prefix);

    const invRows = inventoryTypeRows(data);
    allInventoryTypeIds = invRows.map((t) => t.id);
    for (const t of invRows) {
      if (!shown.has(t.key)) {
        hasInventoryTypes = true;
        const visible = layerVisible(loadLayerPrefs(), t.key, true);
        if (!visible) hiddenInventoryIds.add(t.id);
        makeRow(t.key, t.label, INVENTORY_SWATCH, visible, (on) => {
          if (on) hiddenInventoryIds.delete(t.id);
          else hiddenInventoryIds.add(t.id);
          applyInventoryFilters(map, allInventoryTypeIds, [...hiddenInventoryIds], prefix);
        });
      }
    }
    if (hasInventoryTypes) applyInventoryFilters(map, allInventoryTypeIds, [...hiddenInventoryIds], prefix);
  };

  // The catalog layers come last, under the name of their catalog. They start off, and a layer
  // loads nothing until a person turns it on. New data can bring a newer file or drop a layer.
  const catalogBox = document.createElement("div");
  let catalogDrawn: CatalogLayer[] = [];
  let catalogRows: { layer: CatalogLayer; cb: HTMLInputElement; note: HTMLElement }[] = [];
  let catalogSeen = "";
  const showCatalogNotes = () => {
    for (const { layer, cb, note } of catalogRows) note.textContent = cb.checked && map.getZoom() < firstMinZoom(layer) ? "zoom in" : "";
  };
  const removeCatalog = (keep: (l: CatalogLayer) => boolean = () => false) => {
    for (const l of catalogDrawn) if (!keep(l)) removeCatalogLayer(map, l);
    catalogDrawn = catalogDrawn.filter(keep);
  };
  const addCatalogRows = (data: MapData) => {
    const layers = data.catalogLayers ?? [];
    const seen = JSON.stringify(layers);
    if (seen === catalogSeen || (layers.length === 0 && catalogSeen === "")) return;
    if (catalogSeen === "") map.on("zoomend", showCatalogNotes);
    catalogSeen = seen;
    const now = new Set(layers.map((l) => JSON.stringify(l)));
    removeCatalog((l) => now.has(JSON.stringify(l)));
    for (const { layer } of catalogRows) shown.delete(catalogKey(layer));
    catalogRows = [];
    catalogBox.replaceChildren();
    let heading = "";
    for (const layer of layers) {
      if (layer.catalogId !== heading) {
        heading = layer.catalogId;
        const h = document.createElement("div");
        h.textContent = layer.catalogTitle;
        h.style.cssText = "margin-top:6px;padding-top:6px;border-top:1px solid #f1f5f9;font-size:11px;font-weight:600;color:#64748b";
        catalogBox.appendChild(h);
      }
      const draw = layer.draw;
      const swatch: ToggleGroup["swatch"] = {
        kind: !draw || draw.geometry[0] === "polygon" ? "fill" : draw.geometry[0] === "point" ? "dot" : draw.dashed ? "dash" : "outline",
        color: draw?.color ?? "#64748b",
      };
      const key = catalogKey(layer);
      const on = layerVisible(loadLayerPrefs(), key, false);
      const legend = document.createElement("div");
      legend.style.cssText = "padding:0 0 2px 42px;font-size:11px;color:#64748b";
      for (const v of draw?.colorBy?.values ?? []) {
        const item = document.createElement("div");
        item.style.cssText = "display:flex;align-items:center;gap:6px";
        const dot = document.createElement("span");
        dot.style.cssText = "width:9px;height:9px;border-radius:999px;flex:0 0 auto";
        dot.style.background = v.color;
        const text = document.createElement("span");
        text.textContent = v.label;
        item.append(dot, text);
        legend.appendChild(item);
      }
      const apply = (vis: boolean) => {
        if (vis && !catalogDrawn.some((l) => catalogKey(l) === key)) {
          addCatalogLayer(map, layer, prefix);
          catalogDrawn.push(layer);
        } else if (!vis) {
          removeCatalog((l) => catalogKey(l) !== key);
        }
        legend.style.display = vis && legend.childElementCount > 0 ? "" : "none";
        showCatalogNotes();
      };
      const cb = makeRow(key, layer.title, swatch, on, apply, true, catalogBox);
      const note = document.createElement("span");
      note.style.cssText = "font-size:11px;color:#94a3b8";
      cb.parentElement!.appendChild(note);
      if (layer.description) cb.parentElement!.title = layer.description;
      catalogBox.appendChild(legend);
      catalogRows.push({ layer, cb, note });
      apply(on);
    }
    showCatalogNotes();
  };

  for (const g of groups) addRow(g);
  addPermitTypeRows(opts.data);

  // "Show expired & derelict" — toggles a MapLibre filter on the mooring layers rather than a
  // layer's visibility (checked by default so expired, removed, and derelict moorings stay visible).
  // Surfaced only when the data contains an expired, removed, or derelict mooring.
  if (showExpiredToggle) {
    const row = document.createElement("label");
    row.style.display = "flex";
    row.style.alignItems = "center";
    row.style.gap = "8px";
    row.style.cursor = "pointer";
    row.style.whiteSpace = "nowrap";
    row.style.padding = "2px 0";
    row.style.marginTop = "4px";
    row.style.borderTop = "1px solid #f1f5f9";
    row.style.paddingTop = "6px";

    const cb = document.createElement("input");
    cb.type = "checkbox";
    cb.checked = true; // visible by default on visitor and admin maps
    cb.style.cursor = "pointer";
    cb.style.margin = "0";
    cb.style.accentColor = brand;
    cb.onchange = () => applyMooringStatusFilter(map, cb.checked, prefix);

    const text = document.createElement("span");
    text.textContent = "Show expired & derelict";
    text.style.flex = "1 1 auto";

    row.appendChild(cb);
    row.appendChild(swatchEl({ swatch: { kind: "dot", color: MOORING_STATUS_COLORS.expired } } as ToggleGroup, brand));
    row.appendChild(text);
    wrap.appendChild(row);
  }

  wrap.appendChild(catalogBox);
  addCatalogRows(opts.data);

  // The control goes on the map only once it has a row (a map with nothing to toggle shows no panel).
  let mounted = false;
  const control = { onAdd: () => root, onRemove: () => root.remove() };
  const mount = () => {
    if (mounted || (shown.size === 0 && !showExpiredToggle)) return;
    mounted = true;
    map.addControl(control, "top-right");
  };
  mount();
  return {
    dispose() {
      if (catalogSeen !== "") map.off("zoomend", showCatalogNotes);
      removeCatalog();
      if (mounted) map.removeControl(control);
      mounted = false;
    },
    refresh(data: MapData, nowAdmin?: boolean) {
      if (nowAdmin !== undefined) admin = nowAdmin;
      hasSonar = data.settings.hasSonarSurvey === true;
      if (!hasSonar && sonarCheckbox?.checked) {
        sonarCheckbox.checked = false;
        removeSonarRaster(map, prefix);
      }
      for (const g of newToggleGroups(data, shown)) addRow(g);
      addPermitTypeRows(data);
      addCatalogRows(data);
      mount();
    },
  };
}
