import { useEffect, useRef, type ReactNode } from "react";
import * as maplibregl from "maplibre-gl";
import { useBaseMap } from "./useBaseMap";
import { startView, FOCUS_ZOOM, type StartView } from "./startView";
import { renderHarborLayers, setHarbor3D, setMooringCircleOverlaps, setObservedPositionLayer, setSelectedMooring, INVENTORY_CLICK_LAYERS, presentLayers, mooringPopupHTML, patonPopupHTML, blockPopupHTML, structurePopupHTML, permitAreaPopupHTML, townPopupHTML, layerId, OWN_PREFIX, type HarborLayerName, type ObservedPositionOverlay } from "./harborLayers";
import { townPrefix, whichTown, REGION_CLICK_NAMES } from "./regionClick";
import { useOneMapLayers, type FrameHarbor } from "./useOneMapLayers";
import { REGION_MIN_ZOOM } from "./useRegionTowns";
import { useLayerPanel } from "./useLayerPanel";
import { useMapPin, type MapPin } from "./useMapPin";
import { usePlaces, isSelectable, PLACE_AREA_LAYER, type Place } from "./usePlaces";
import { useDepthProbe } from "./useDepthProbe";
import { usePointerCoords } from "./usePointerCoords";
import { useTownLayers, TOWN_FILL_LAYER } from "./useTownLayers";
import { clickTarget } from "./clickTarget";
import { setMapInput } from "./mapInput";
import { RECORD_MARKS_LAYERS, RECORD_POINT_LAYERS, setContextFade, setRecordMarks, type RecordMarks } from "./recordMarks";
import { catalogHitIds, catalogLayerOf, catalogPopupHTML } from "./catalogLayers";
import { CatalogSpot, useCatalogSpot } from "./useCatalogSpot";
import { useMapDrift } from "./useMapDrift";
import { prefersReducedMotion } from "../lib/reducedMotion";
import { DepthReadout, DepthLegend } from "./DepthOverlays";
import { depthUnitOf } from "../lib/depthUnits";
import { parseTypeIds } from "../inventory/mapLayer";
import type { MapData } from "./useMapData";
import { bboxOf, bboxIntersects, type Bbox } from "../lib/geoBounds";
import type { FlyToTarget } from "./frameStore";
import { currentBasePath } from "../tenant/context";
import { withReturnTo } from "../lib/indexUrlState";

export type { MapPin } from "./useMapPin";
export type { Place } from "./usePlaces";
export type { ObservedPositionOverlay } from "./harborLayers";

export interface SelectedMooringInfo {
  id: string;
  label: string;
  status: string;
}

// MapPick is what a page gets when a person clicks the map while placing (onPick): an existing
// mooring, or a point in the water.
export type MapPick =
  | { kind: "mooring"; mooringId: string; status: string }
  | { kind: "point"; lng: number; lat: number };

export type HarborMapSize = "full" | "panel" | "thumb";

// The frame of the `fit` prop: the space kept clear on each side of the box, in pixels, and the
// closest zoom it may reach (a small town, or one point, must not fill the screen).
export const FIT_PADDING = 48;
export const FIT_MAX_ZOOM = 12;

export type HarborMapProps = {
  brand: string;
  // full: fills its positioned parent (the harbor page, the harbor editor); the layer panel
  // starts open. panel: an embedded map in a form or a record, a rounded box `height` high
  // (320 px); the layer panel starts folded. thumb: the small locator (240 px); it cannot be
  // moved or clicked, and draws the vector layers only.
  size: HarborMapSize;
  height?: number;
  // "none": no harbor data (the apex LocationPicker); `start` then says where it starts.
  layers?: "harbor" | "none";
  // The harbor (useMapData). Required for "harbor": the map waits for it.
  data?: MapData | null;
  // Where it starts (startView): this point, at FOCUS_ZOOM or closer.
  focus?: { lng: number; lat: number } | null;
  // Open the card of this mooring once, after the harbor is drawn (the town home at
  // ?mooring=<id>). A later value or new data never opens it again.
  openMooring?: string | null;
  // An explicit start view, for a map with no harbor data (layers "none").
  start?: StartView | null;
  // The viewer manages this harbor: some layer groups start off.
  admin?: boolean;
  // Choose an existing place.
  places?: Place[];
  selectedId?: string;
  onSelect?: (id: string) => void;
  // Place something new: a mooring click, or a point in the water. Sets the crosshair cursor.
  onPick?: (p: MapPick) => void;
  // The one pin (and its swing circle).
  pin?: MapPin | null;
  onPinMove?: (lng: number, lat: number) => void;
  // Mooring IDs whose swing circles overlap the active candidate pin.
  overlapMooringIds?: string[];
  // Highlighted mooring ID for the Console selection halo.
  selectedMooringId?: string | null;
  // The records of the page in the Console (recordMarks.ts), and the click on one.
  recordMarks?: RecordMarks | null;
  onSelectRecord?: (id: string) => void;
  // Overrides the default mooring popup when clicking a mooring on the chart.
  onSelectMooring?: (mooring: SelectedMooringInfo) => void;
  // Fires on a genuine non-drag water click when not placing.
  onEmptyWaterClick?: () => void;
  // The inventory layers (the harbor page adds their data to `data`).
  onInventoryGroupClick?: (nodeId: string, typeIds: string[]) => void;
  onInventoryUnitClick?: (unitId: string, typeIds: string[], status: "open" | "taken") => void;
  // The towns of New England (GET /towns), for the map of the region. A click on a town that uses
  // PierKeeper calls onTownClick with path "/"; a click on another town shows its card.
  towns?: GeoJSON.FeatureCollection | null;
  // The ONE map (MapFrame only; docs/architecture/maps.md): every town draws with its own prefix
  // (useOneMapLayers). `current` is the town of the URL, or null at the root. It draws at full
  // strength, the other towns fade, its outline is stronger, nothing tints the water, and the
  // layer panel, the pop-ups and the placing act on it. `harbors` are the towns to draw (the
  // current town's page data is also `data`). `visible` is false while a page that has no big
  // map is open: the map stays, hidden, and resizes when it shows again. The map reports its
  // first view (onViewChange) so the frame can read the other towns in it. `byClick` says that
  // the person came to the current town by a click on the map: then the map does not move. A
  // town opened another way (the list of municipalities, a link) is shown at its start view when
  // it is out of view or too far to see its harbor.
  oneMap?: { current: string | null; harbors: FrameHarbor[]; visible: boolean; byClick?: boolean };
  // A click anywhere in another linked town (the gentle click), or on a linked town: open it.
  // `path` is always "/"; the map does not move.
  onTownClick?: (t: { slug: string; name: string; path: string }) => void;
  // Frame these bounds once, when they first arrive, unless the person already moved the map
  // (a drag, a wheel zoom, a pinch or a control). A later value never moves the map again.
  fit?: Bbox | null;
  // Reports the view after each move (LocationPicker), with the box in view.
  onViewChange?: (v: { lng: number; lat: number; zoom: number; bounds: Bbox }) => void;
  // The ONLY way out to MapLibre, and only to connect useMapEditor (a drawing page). A drawing
  // page gets no information pop-ups: its clicks draw shapes.
  onReady?: (map: maplibregl.Map) => void;
  // Overlays drawn over the map (LocationPicker's center pin).
  children?: ReactNode;
  // A name for the map region (screen readers).
  label?: string;
  // The map shows but nobody can use it: no pan, zoom, rotate, keyboard or click, no controls, and
  // the page scrolls over it (the landing page covers the one map). The view stays as it is.
  locked?: boolean;
  // The camera drifts slowly along the coast (map/useMapDrift.ts). It stops with
  // prefers-reduced-motion and while the tab is hidden.
  drift?: boolean;
  // Called once the map is ready to draw (the style is loaded).
  onStyleReady?: () => void;
  // Base map style ("osm" by default, or "chart" for the Tideline nautical chart).
  baseStyle?: "chart" | "osm";
  // Corner for zoom, 3D, and base map controls ("top-right" by default).
  controlsPosition?: "top-right" | "bottom-right";
  // Draw quiet Tideline town boundary outlines, hover glow, and selection highlight instead of opaque Census fills.
  showTownMarks?: boolean;
  // Selected town geoid or slug highlighted on the chart.
  selectedTown?: string | null;
  // Select a town on click instead of navigating immediately.
  onSelectTown?: (feature: GeoJSON.Feature) => void;
  // Smooth camera transition triggered when seq changes.
  flyTo?: FlyToTarget | null;
  // True while a drawing controller (useMapEditor) is editing a polygon, turning off right-click
  // coordinate copy so vertex deletion keeps working.
  editingPolygon?: boolean;
  // Separate observed-point marker overlay when an Admin inspects a mooring position check.
  observedPosition?: ObservedPositionOverlay | null;
  // Optional return URL attached to admin mooring Details links from popup cards (#253).
  mooringReturnTo?: string | null;
  // Hide interactive chart overlays while Full down Console covers the chart.
  controlsHidden?: boolean;
};

// HarborMap draws EVERY map in the app (docs/superpowers/specs/2026-10-23-one-harbor-map-design.md).
// A page turns features on with props; a page never adds a source, a layer, a marker or a
// control itself. It composes the map hooks: useBaseMap (create once), renderHarborLayers,
// useLayerPanel, useTownLayers, usePlaces, useMapPin and useDepthProbe, and owns the ONE click order
// (clickTarget). Every callback is read through a ref, so a prop change never rebuilds the map.
// The raster rule: a map that draws the depth or sonar raster also draws its switch (the layer
// panel), the depth legend and the depth readout; a thumb has no panel, so it draws no raster.
// MapLibre rendering is the jsdom carve-out (convention #17): tests use test/maplibreMock.ts.
// The own harbor of an editor or a picker uses the prefix "" (OWN_PREFIX). On the one map the
// current town uses townPrefix(slug), and no town at all (the root) uses NO_TOWN, which no layer has.
// `ownOf(prefix)` gives the id of one of its layers.
const NO_TOWN = townPrefix("-");
const NO_HARBORS: FrameHarbor[] = [];
const ownOf = (prefix: string) => (name: HarborLayerName) => layerId(prefix, name);

function mooringDetailsHref(
  isAdmin: boolean | undefined,
  props: Record<string, unknown>,
  returnTo?: string | null,
): string | undefined {
  if (!isAdmin) return undefined;
  const id = typeof props.id === "string" ? props.id.trim() : "";
  if (!id) return undefined;
  const base = `${currentBasePath()}/console/moorings/${encodeURIComponent(id)}`;
  return returnTo ? withReturnTo(base, returnTo) : base;
}

export function HarborMap(props: HarborMapProps) {
  const { brand, size, layers = "harbor", data, focus, admin = false, children, oneMap } = props;
  const thumb = size === "thumb";
  const interactive = !thumb;
  const harbor = layers === "harbor";
  const containerRef = useRef<HTMLDivElement | null>(null);

  // Where it starts (read once: the map is created once).
  const start = harbor ? (data ? startView(data.settings, focus) : null) : (props.start ?? startView(null, focus));
  const recenterTarget = harbor ? (data ? startView(data.settings) : null) : (props.start ?? startView(null, null));
  const unit = depthUnitOf(data?.settings.depthUnit);

  // The callbacks, read by the map's handlers.
  const propsRef = useRef(props);
  propsRef.current = props;
  // The prefix of the harbor that the panel, the pop-ups and the placing act on.
  const curPrefix = oneMap ? (oneMap.current ? townPrefix(oneMap.current) : NO_TOWN) : OWN_PREFIX;
  const curPrefixRef = useRef(curPrefix);
  curPrefixRef.current = curPrefix;

  const { mapRef, ready, is3D } = useBaseMap({
    containerRef,
    start,
    interactive,
    compact: size !== "full",
    baseStyle: props.baseStyle,
    controlsPosition: props.controlsPosition,
    depthUnit: unit,
    recenterTarget,
  });
  const is3DRef = useRef(is3D);
  is3DRef.current = is3D;

  const locked = props.locked === true;
  useEffect(() => {
    const map = mapRef.current;
    if (map && ready) setMapInput(map, interactive && !locked, is3D);
  }, [mapRef, ready, interactive, locked, is3D]);
  useMapDrift({ mapRef, ready, enabled: props.drift === true });
  useEffect(() => {
    if (ready) propsRef.current.onStyleReady?.();
  }, [ready]);

  // The harbor, drawn again when the data changes. (The one map draws every town in useOneMapLayers.)
  useEffect(() => {
    const map = mapRef.current;
    if (map && ready && harbor && data && !oneMap) renderHarborLayers(map, data, brand, { rasters: !thumb, is3D: is3DRef.current });
  }, [mapRef, ready, harbor, data, brand, thumb, oneMap]);

  // Draw or clear the separate observed-point marker layer when inspecting a position check.
  useEffect(() => {
    const map = mapRef.current;
    if (!map || !ready) return;
    setObservedPositionLayer(map, props.observedPosition ?? null);
  }, [mapRef, ready, harbor, data, props.observedPosition]);

  // The towns of the one map, and the slugs on it (for the click order).
  const drawnSlugs = useOneMapLayers({ mapRef, ready, enabled: !!oneMap, harbors: oneMap?.harbors ?? NO_HARBORS, current: oneMap?.current ?? null, is3D });

  // Highlight overlapping neighbor swing circles during live mooring placement/editing.
  useEffect(() => {
    const map = mapRef.current;
    if (map && ready && harbor && data && (!oneMap || oneMap.current)) {
      setMooringCircleOverlaps(map, data, props.overlapMooringIds ?? [], curPrefix);
    }
  }, [mapRef, ready, harbor, data, oneMap, curPrefix, props.overlapMooringIds]);

  // Highlight the active Console mooring selection with a Chart magenta halo.
  useEffect(() => {
    const map = mapRef.current;
    if (map && ready && harbor && (!oneMap || oneMap.current)) {
      setSelectedMooring(map, props.selectedMooringId ?? null, curPrefix);
    }
  }, [mapRef, ready, harbor, data, oneMap, curPrefix, props.selectedMooringId]);

  // The records of the page in the Console. On a List Page the other records of the town fade.
  // A new draw of the harbor (`data`) gives new layers their full strength, so this runs after it.
  const fadedPrefixRef = useRef<string | null>(null);
  const recordMarks = props.recordMarks;
  useEffect(() => {
    const map = mapRef.current;
    if (!map || !ready) return;
    setRecordMarks(map, recordMarks);
    const fade = recordMarks?.mode === "list";
    if (fade || fadedPrefixRef.current === curPrefix) setContextFade(map, curPrefix, fade);
    fadedPrefixRef.current = fade ? curPrefix : null;
  }, [mapRef, ready, data, oneMap, curPrefix, recordMarks]);

  // Update 3D extrusion height on spot polygons when the 3D view toggles.
  useEffect(() => {
    const map = mapRef.current;
    if (!map || !ready) return;
    if (oneMap) {
      for (const slug of drawnSlugs()) setHarbor3D(map, townPrefix(slug), is3D);
    } else {
      setHarbor3D(map, OWN_PREFIX, is3D);
    }
  }, [mapRef, ready, is3D, oneMap, drawnSlugs]);

  // The map shows again after a page without a big map: measure the container again.
  const visible = oneMap?.visible ?? true;
  const wasVisible = useRef(visible);
  useEffect(() => {
    const map = mapRef.current;
    if (map && ready && visible && !wasVisible.current) map.resize();
    wasVisible.current = visible;
  }, [mapRef, ready, visible]);

  // openMooring: the card opens once, after the harbor is drawn (the effect above ran first).
  // The one map lives for the whole visit, so "once" is once for each mooring id.
  const openedRef = useRef<string | null>(null);
  const openMooring = props.openMooring;
  useEffect(() => {
    const map = mapRef.current;
    if (!openMooring) openedRef.current = null;
    if (!map || !ready || !harbor || !data || !openMooring || openedRef.current === openMooring) return;
    const f = (data.moorings as GeoJSON.FeatureCollection | undefined)?.features.find((x) => x.properties?.id === openMooring);
    const c = (f?.geometry as GeoJSON.Point | undefined)?.coordinates;
    if (!f || !c) return;
    openedRef.current = openMooring;
    const mooringProps = (f.properties ?? {}) as Record<string, unknown>;
    new maplibregl.Popup({ closeButton: true, maxWidth: "260px" })
      .setLngLat([c[0], c[1]])
      .setHTML(mooringPopupHTML(mooringProps, mooringDetailsHref(admin, mooringProps, props.mooringReturnTo)))
      .addTo(map);
  }, [mapRef, ready, harbor, data, openMooring, admin, props.mooringReturnTo]);

  const controlsHidden = props.controlsHidden === true;
  const { depthOn } = useLayerPanel({ mapRef, ready, enabled: harbor && !thumb && (!oneMap || !!oneMap.current), data, brand, admin, startOpen: size === "full", prefix: curPrefix });
  const hasDepth = harbor && !thumb && data?.settings.hasDepthSurvey === true;
  const { depthM, probe } = useDepthProbe({ mapRef, ready, enabled: hasDepth });
  const showPointerCoords = harbor && !thumb && !locked && !controlsHidden && (!oneMap || !!oneMap.current);
  const { coords, copyStatus } = usePointerCoords({
    mapRef,
    containerRef,
    ready,
    enabled: showPointerCoords,
    copyDisabled: props.editingPolygon === true,
  });
  // What the catalog has where an admin places a mooring: at the pin, and before there is a pin
  // under the pointer (a drawing page, or a page that places by a click).
  const placing = !!props.onReady || !!props.onPick;
  const catalogSpot = useCatalogSpot({
    mapRef,
    ready,
    enabled: harbor && !thumb && admin,
    waiting: placing,
    layers: data?.catalogLayers,
    at: props.pin ?? (placing ? coords : null),
    prefix: curPrefix,
  });

  // The layers of the other towns on the map that answer a click (they name the town that was hit).
  // The current town is read at call time: the pointer handler of useTownLayers is made once.
  const otherClickLayers = (map: maplibregl.Map) =>
    presentLayers(map, drawnSlugs().filter((s) => s !== propsRef.current.oneMap?.current).flatMap((s) => REGION_CLICK_NAMES.map((n) => layerId(townPrefix(s), n))));

  useTownLayers({
    mapRef,
    ready,
    towns: interactive ? props.towns : undefined,
    current: oneMap ? oneMap.current : undefined,
    showTownMarks: props.showTownMarks,
    selectedTown: props.selectedTown,
    selectAnyTown: !!props.onSelectTown,
    pointerAllowed: () => !propsRef.current.onPick,
    // Another town's harbor shows the pointer when the page opens it (onTownClick).
    pointerAt: (point) => {
      const map = mapRef.current;
      if (!map || !propsRef.current.onTownClick || drawnSlugs().length === 0) return false;
      const ids = otherClickLayers(map);
      return ids.length > 0 && map.queryRenderedFeatures(point, { layers: ids }).length > 0;
    },
  });

  usePlaces({ mapRef, ready, places: interactive ? props.places : undefined, selectedId: props.selectedId, onSelect: props.onSelect, brand });
  useMapPin({
    mapRef,
    ready,
    pin: props.pin ? { ...props.pin, draggable: interactive && (props.pin.draggable ?? true) } : null,
    brand,
    onPinMove: props.onPinMove,
    onDrag: probe,
  });

  const probeRef = useRef(probe);
  probeRef.current = probe;

  // fit: the frame happens once, and never after the person moved the map.
  const fittedRef = useRef(false);
  const movedRef = useRef(false);
  const fit = props.fit;
  useEffect(() => {
    const map = mapRef.current;
    if (!map || !ready || !fit || fittedRef.current || movedRef.current) return;
    fittedRef.current = true;
    map.fitBounds([[fit[0], fit[1]], [fit[2], fit[3]]], { padding: FIT_PADDING, maxZoom: FIT_MAX_ZOOM, duration: 0 });
  }, [mapRef, ready, fit]);

  // Smoothly move the camera when flyTo receives a new sequence number.
  const flyTo = props.flyTo;
  const lastFlySeqRef = useRef<number | null>(null);
  useEffect(() => {
    if (!flyTo) {
      lastFlySeqRef.current = null;
      return;
    }
    const map = mapRef.current;
    if (!map || !ready || lastFlySeqRef.current === flyTo.seq) return;
    lastFlySeqRef.current = flyTo.seq;
    movedRef.current = true;
    const duration = prefersReducedMotion() ? 0 : 800;
    if ("bbox" in flyTo) {
      map.fitBounds(
        [
          [flyTo.bbox[0], flyTo.bbox[1]],
          [flyTo.bbox[2], flyTo.bbox[3]],
        ],
        {
          padding: flyTo.padding ?? FIT_PADDING,
          maxZoom: flyTo.maxZoom ?? FIT_MAX_ZOOM,
          duration,
        },
      );
      return;
    }
    map.easeTo({
      center: flyTo.center,
      zoom: flyTo.zoom,
      duration,
    });
  }, [mapRef, ready, flyTo]);

  // The one map never jumps on its own. Only a new deliberate focus (a link with ?mooring or
  // ?lng and ?lat, followed inside the app) moves it, once. The focus that the map was created
  // with is the baseline, because the start view already shows it.
  const focusKey = focus ? `${focus.lng},${focus.lat}` : "";
  const focusBase = useRef<string | null>(null);
  useEffect(() => {
    const map = mapRef.current;
    if (!oneMap || !map || !ready) return;
    if (focusBase.current === null) {
      focusBase.current = focusKey;
      return;
    }
    if (!focus) {
      focusBase.current = ""; // a later link to the same place moves the map again
      return;
    }
    if (focusKey === focusBase.current) return;
    focusBase.current = focusKey;
    map.jumpTo({ center: [focus.lng, focus.lat], zoom: Math.max(map.getZoom(), FOCUS_ZOOM) });
    // The key stands for the focus.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [mapRef, ready, oneMap === undefined, focusKey]);

  // A town that the person opened without a click on the map (the list of municipalities, a
  // link, Back): when its data arrives, show its start view, unless the town is in view already
  // at a zoom that shows its harbor. Once for each arrival. A gentle click never moves the map.
  const arrivedRef = useRef<string | null>(null);
  const current = oneMap?.current ?? null;
  const byClick = oneMap?.byClick === true;
  useEffect(() => {
    const map = mapRef.current;
    if (!current) arrivedRef.current = null;
    if (!current || !map || !ready || !harbor || !data || arrivedRef.current === current) return;
    arrivedRef.current = current;
    if (byClick || focus) return;
    const s = startView(data.settings, null);
    const b = map.getBounds();
    const view: Bbox = [b.getWest(), b.getSouth(), b.getEast(), b.getNorth()];
    const town = propsRef.current.towns?.features.find((f) => f.properties?.slug === current);
    const box = town ? bboxOf(town.geometry) : null;
    const inView = box ? bboxIntersects(box, view) : s.center[0] >= view[0] && s.center[0] <= view[2] && s.center[1] >= view[1] && s.center[1] <= view[3];
    if (inView && map.getZoom() >= REGION_MIN_ZOOM) return;
    map.jumpTo({ center: s.center, zoom: s.zoom });
    // `focus` is read when the town arrives; a later focus moves the map in the effect above.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [mapRef, ready, harbor, data, current, byClick]);

  // The ONE click order (map/clickTarget.ts), and the pointer over a clickable inventory feature.
  useEffect(() => {
    const map = mapRef.current;
    if (!map || !ready || !interactive) return;

    const DRAG_THRESHOLD_PX = 6;
    let dragStartPt: { x: number; y: number } | null = null;
    let dragMoved = false;
    let dragClearTimer: ReturnType<typeof setTimeout> | null = null;
    const clearDragTimer = () => {
      if (dragClearTimer !== null) {
        clearTimeout(dragClearTimer);
        dragClearTimer = null;
      }
    };
    const resetGesture = (clientX: number, clientY: number) => {
      clearDragTimer();
      dragStartPt = { x: clientX, y: clientY };
      dragMoved = false;
    };
    const updateGesture = (clientX: number, clientY: number) => {
      if (!dragStartPt) return;
      if (Math.hypot(clientX - dragStartPt.x, clientY - dragStartPt.y) > DRAG_THRESHOLD_PX) {
        dragMoved = true;
      }
    };
    const endGesture = () => {
      if (dragMoved) {
        clearDragTimer();
        dragClearTimer = setTimeout(() => {
          dragMoved = false;
          dragStartPt = null;
          dragClearTimer = null;
        }, 80);
      } else {
        dragStartPt = null;
      }
    };

    const canvasEl = map.getCanvas() as unknown as Partial<HTMLElement> | null;
    const gestureTarget =
      canvasEl && typeof canvasEl.addEventListener === "function"
        ? (canvasEl as HTMLElement)
        : map.getContainer();
    const onPointerDown = (e: globalThis.PointerEvent) => resetGesture(e.clientX, e.clientY);
    const onPointerMove = (e: globalThis.PointerEvent) => updateGesture(e.clientX, e.clientY);
    const onMouseDown = (e: MouseEvent) => resetGesture(e.clientX, e.clientY);
    const onMouseMove = (e: MouseEvent) => updateGesture(e.clientX, e.clientY);
    const onTouchStart = (e: TouchEvent) => {
      const t = e.touches[0];
      if (t) resetGesture(t.clientX, t.clientY);
    };
    const onTouchMove = (e: TouchEvent) => {
      const t = e.touches[0];
      if (t) updateGesture(t.clientX, t.clientY);
    };
    const hasGestureEl = Boolean(gestureTarget && typeof gestureTarget.addEventListener === "function");
    if (hasGestureEl) {
      gestureTarget.addEventListener("pointerdown", onPointerDown, { passive: true });
      gestureTarget.addEventListener("pointermove", onPointerMove, { passive: true });
      gestureTarget.addEventListener("pointerup", endGesture, { passive: true });
      gestureTarget.addEventListener("pointercancel", endGesture, { passive: true });
      gestureTarget.addEventListener("mousedown", onMouseDown, { passive: true });
      gestureTarget.addEventListener("mousemove", onMouseMove, { passive: true });
      gestureTarget.addEventListener("mouseup", endGesture, { passive: true });
      gestureTarget.addEventListener("touchstart", onTouchStart, { passive: true });
      gestureTarget.addEventListener("touchmove", onTouchMove, { passive: true });
      gestureTarget.addEventListener("touchend", endGesture, { passive: true });
      gestureTarget.addEventListener("touchcancel", endGesture, { passive: true });
    }

    const onClick = (ev: maplibregl.MapMouseEvent) => {
      if (dragMoved) {
        dragMoved = false;
        dragStartPt = null;
        clearDragTimer();
        return;
      }
      const p = propsRef.current;
      if (p.locked) return;
      const own = ownOf(curPrefixRef.current);
      // A record of the page in the Console comes first: its point, then its area.
      const recordAt = (layers: readonly string[]) => {
        const present = p.recordMarks?.mode === "list" && p.onSelectRecord && !p.onPick ? presentLayers(map, [...layers]) : [];
        const found = present.length > 0 ? map.queryRenderedFeatures(ev.point, { layers: present }) : [];
        const hit = found.find((h) => present.includes(h.layer.id));
        return typeof hit?.properties?.id === "string" ? hit.properties.id : null;
      };
      const recordPoint = recordAt(RECORD_POINT_LAYERS);
      if (recordPoint) {
        p.onSelectRecord?.(recordPoint);
        return;
      }
      const ids = [
        ...presentLayers(map, [...INVENTORY_CLICK_LAYERS.map(own), PLACE_AREA_LAYER, own("moorings-pt"), own("patons-pt"), own("structures-3d"), own("mooring-blocks-pt"), own("permit-areas-pt"), own("permit-areas-fill"), TOWN_FILL_LAYER]),
        ...catalogHitIds(map, p.data?.catalogLayers),
        ...otherClickLayers(map),
      ];
      const hits = ids.length > 0 ? map.queryRenderedFeatures(ev.point, { layers: ids }) : [];
      const find = (id: string) => hits.find((h) => h.layer.id === id);
      const unit = find(own("inventory-units-pt")) ?? find(own("inventory-unit-areas-fill"));
      const group = find(own("inventory-groups-pt"));
      const area = find(PLACE_AREA_LAYER);
      const place = area ? (p.places ?? []).find((x) => x.id === area.properties?.id && isSelectable(x)) : undefined;
      const mooring = find(own("moorings-pt"));
      const paton = find(own("patons-pt"));
      const structure = find(own("structures-3d"));
      const recordArea = mooring || paton || unit || group ? null : recordAt([RECORD_MARKS_LAYERS.areaFill]);
      if (recordArea) {
        p.onSelectRecord?.(recordArea);
        return;
      }
      const block = find(own("mooring-blocks-pt"));
      const permitArea = find(own("permit-areas-pt")) ?? find(own("permit-areas-fill"));
      const catalogHit = hits.find((h) => catalogLayerOf(p.data?.catalogLayers, h.layer.id));
      // Which town was hit (whichTown): inside the current town the click is the current town's.
      // Anywhere in another linked town (a mooring, a dot, the water, the land) opens that town.
      // A town without PierKeeper shows its card. A town counts only on a map that draws the towns.
      const at = whichTown(hits, p.oneMap?.current ?? null);
      const switchSlug = at.switchTo;
      const card = p.towns ? at.card : null;
      if (
        p.onSelectTown &&
        !p.onPick &&
        !p.onReady &&
        !(unit && p.onInventoryUnitClick) &&
        !(group && p.onInventoryGroupClick) &&
        !(place && p.onSelect) &&
        !mooring &&
        !paton &&
        !structure &&
        !block &&
        !permitArea &&
        !catalogHit
      ) {
        const townHit = find(TOWN_FILL_LAYER);
        if (townHit) {
          const hitProps = (townHit.properties ?? {}) as Record<string, unknown>;
          const geoid = typeof hitProps.geoid === "string" ? hitProps.geoid : null;
          const slug = typeof hitProps.slug === "string" ? hitProps.slug : null;
          const match = p.towns?.features.find(
            (f) => (geoid && f.properties?.geoid === geoid) || (slug && f.properties?.slug === slug),
          );
          const feature: GeoJSON.Feature = match ?? {
            type: "Feature",
            geometry: (townHit.geometry as GeoJSON.Geometry | undefined) ?? {
              type: "Point",
              coordinates: [ev.lngLat.lng, ev.lngLat.lat],
            },
            properties: { ...hitProps },
          };
          p.onSelectTown(feature);
          return;
        }
      }
      const target = clickTarget({
        inventoryUnit: !!unit && !!p.onInventoryUnitClick,
        inventoryGroup: !!group && !!p.onInventoryGroupClick,
        place: !!place && !!p.onSelect,
        mooring: !!mooring,
        paton: !!paton,
        structure: !!structure,
        block: !!block,
        permitArea: !!permitArea,
        catalog: !!catalogHit,
        picking: !!p.onPick,
        drawing: !!p.onReady,
        otherTown: !!switchSlug && !!p.onTownClick,
        town: !!card,
      });
      const popup = (html: string) => new maplibregl.Popup({ closeButton: true, maxWidth: "260px" }).setLngLat(ev.lngLat).setHTML(html).addTo(map);
      switch (target) {
        case "inventory-unit": {
          const q = unit!.properties ?? {};
          p.onInventoryUnitClick?.(String(q.id), parseTypeIds(q.typeIds), q.status === "open" ? "open" : "taken");
          return;
        }
        case "inventory-group": {
          const q = group!.properties ?? {};
          p.onInventoryGroupClick?.(String(q.id), parseTypeIds(q.typeIds));
          return;
        }
        case "place":
          p.onSelect?.(place!.id);
          return;
        case "pick-mooring": {
          const q = mooring!.properties ?? {};
          p.onPick?.({ kind: "mooring", mooringId: String(q.id), status: String(q.status ?? "") });
          return;
        }
        case "pick-point":
          p.onPick?.({ kind: "point", lng: ev.lngLat.lng, lat: ev.lngLat.lat });
          // A tap places the pin and reads the depth there (a phone has no hover).
          probeRef.current(ev.lngLat.lng, ev.lngLat.lat);
          return;
        case "popup-mooring": {
          const props = (mooring!.properties ?? {}) as Record<string, unknown>;
          if (p.onSelectMooring) {
            p.onSelectMooring({
              id: String(props.id ?? ""),
              label: String(props.label ?? props.id ?? ""),
              status: String(props.status ?? ""),
            });
            return;
          }
          popup(mooringPopupHTML(props, mooringDetailsHref(p.admin, props, p.mooringReturnTo)));
          return;
        }
        case "popup-paton":
          popup(patonPopupHTML(paton!.properties ?? {}, depthUnitOf(p.data?.settings.depthUnit)));
          return;
        case "popup-structure":
          popup(structurePopupHTML(structure!.properties ?? {}, depthUnitOf(p.data?.settings.depthUnit)));
          return;
        case "popup-block":
          popup(blockPopupHTML(block!.properties ?? {}));
          return;
        case "popup-permit-area":
          popup(permitAreaPopupHTML(permitArea!.properties ?? {}));
          return;
        case "popup-catalog":
          popup(catalogPopupHTML(catalogLayerOf(p.data?.catalogLayers, catalogHit!.layer.id)!, catalogHit!.properties ?? {}));
          return;
        case "other-town":
          // The gentle click: the address changes, the towns fade and brighten, nothing else.
          p.onTownClick?.({ slug: switchSlug!, name: at.switchName, path: "/" });
          return;
        case "town":
          popup(townPopupHTML(card!));
          return;
        case "depth":
          probeRef.current(ev.lngLat.lng, ev.lngLat.lat);
          if (!p.onPick) {
            p.onEmptyWaterClick?.();
          }
      }
    };
    map.on("click", onClick);
    // A pointer over an inventory dot or group marker says it can be clicked. MapLibre checks
    // the layers when the event fires, so this works for layers added later. While placing a
    // mooring the crosshair stays.
    const enter = () => {
      if (!propsRef.current.onPick) map.getCanvas().style.cursor = "pointer";
    };
    const leave = () => {
      map.getCanvas().style.cursor = propsRef.current.onPick ? "crosshair" : "";
    };
    const own = ownOf(curPrefix);
    const pointerLayers = [...INVENTORY_CLICK_LAYERS, "moorings-pt", "patons-pt", "structures-3d", "permit-areas-pt"] as const;
    for (const name of pointerLayers) {
      map.on("mouseenter", own(name), enter);
      map.on("mouseleave", own(name), leave);
    }
    for (const id of [...RECORD_POINT_LAYERS, RECORD_MARKS_LAYERS.areaFill]) {
      map.on("mouseenter", id, enter);
      map.on("mouseleave", id, leave);
    }
    const moved = () => {
      const c = map.getCenter();
      const b = map.getBounds();
      propsRef.current.onViewChange?.({
        lng: c.lng,
        lat: c.lat,
        zoom: map.getZoom(),
        bounds: [b.getWest(), b.getSouth(), b.getEast(), b.getNorth()],
      });
    };
    map.on("moveend", moved);
    // A town's own map reports where it starts: no move has happened yet.
    if (propsRef.current.oneMap) moved();
    // The person moved the map: a drag, or a move with an input event (a wheel, a pinch, the
    // zoom buttons, the keyboard). A move by code (fitBounds, jumpTo) has no originalEvent.
    const onDrag = () => {
      movedRef.current = true;
      dragMoved = true;
    };
    const onDragEnd = () => {
      endGesture();
    };
    const onMoveStart = (ev: { originalEvent?: unknown }) => {
      if (ev.originalEvent) movedRef.current = true;
    };
    map.on("dragstart", onDrag);
    map.on("dragend", onDragEnd);
    map.on("movestart", onMoveStart);
    return () => {
      clearDragTimer();
      if (hasGestureEl) {
        gestureTarget.removeEventListener("pointerdown", onPointerDown);
        gestureTarget.removeEventListener("pointermove", onPointerMove);
        gestureTarget.removeEventListener("pointerup", endGesture);
        gestureTarget.removeEventListener("pointercancel", endGesture);
        gestureTarget.removeEventListener("mousedown", onMouseDown);
        gestureTarget.removeEventListener("mousemove", onMouseMove);
        gestureTarget.removeEventListener("mouseup", endGesture);
        gestureTarget.removeEventListener("touchstart", onTouchStart);
        gestureTarget.removeEventListener("touchmove", onTouchMove);
        gestureTarget.removeEventListener("touchend", endGesture);
        gestureTarget.removeEventListener("touchcancel", endGesture);
      }
      map.off("click", onClick);
      map.off("moveend", moved);
      map.off("dragstart", onDrag);
      map.off("dragend", onDragEnd);
      map.off("movestart", onMoveStart);
      for (const name of pointerLayers) {
        map.off("mouseenter", own(name), enter);
        map.off("mouseleave", own(name), leave);
      }
      for (const id of [...RECORD_POINT_LAYERS, RECORD_MARKS_LAYERS.areaFill]) {
        map.off("mouseenter", id, enter);
        map.off("mouseleave", id, leave);
      }
    };
  }, [mapRef, ready, interactive, curPrefix]);

  // Placing reads as "placing": a crosshair instead of the pan hand.
  const picking = interactive && !!props.onPick;
  useEffect(() => {
    const map = mapRef.current;
    if (!map || !ready) return;
    map.getCanvas().style.cursor = picking ? "crosshair" : "";
  }, [mapRef, ready, picking]);

  // Hand the map to a drawing page, once.
  const handedRef = useRef(false);
  useEffect(() => {
    const map = mapRef.current;
    if (!map || !ready || handedRef.current) return;
    handedRef.current = true;
    propsRef.current.onReady?.(map);
  }, [mapRef, ready]);

  const showReadout = !controlsHidden && (hasDepth || (showPointerCoords && (coords !== null || copyStatus !== null)));
  const overlays = (
    <>
      <div ref={containerRef} style={{ position: "absolute", inset: 0 }} />
      {showReadout && (
        <DepthReadout
          depthM={depthM}
          unit={unit}
          compact={size !== "full"}
          showDepth={hasDepth}
          coords={showPointerCoords ? coords : null}
          copyStatus={showPointerCoords ? copyStatus : null}
        />
      )}
      {!controlsHidden && catalogSpot && (props.pin || catalogSpot.length > 0) && <CatalogSpot facts={catalogSpot} where={props.pin ? "pin" : "pointer"} compact={size !== "full"} />}
      {!controlsHidden && hasDepth && depthOn && <DepthLegend range={data?.settings.depthRange ?? null} unit={unit} compact={size !== "full"} />}
      {children}
    </>
  );
  const label = props.label ?? (props.onPick ? "Map: click where the new one goes" : props.onSelect ? "Map: click a place to choose it" : "Harbor map");
  if (size === "full") {
    return (
      <div
        role="region"
        aria-label={label}
        data-map-locked={locked ? "true" : undefined}
        data-controls-hidden={controlsHidden ? "true" : undefined}
        data-controls-position={props.controlsPosition}
        style={{ position: "absolute", inset: 0, pointerEvents: locked ? "none" : undefined }}
      >
        {overlays}
      </div>
    );
  }
  const height = props.height ?? (thumb ? 240 : 320);
  return (
    <div
      role="region"
      aria-label={label}
      className={`relative w-full overflow-hidden border ${thumb ? "rounded-xl" : "rounded-lg"}`}
      style={{ height }}
    >
      {overlays}
    </div>
  );
}
