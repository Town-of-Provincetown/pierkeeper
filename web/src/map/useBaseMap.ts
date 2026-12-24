import { useEffect, useRef, useState, type RefObject } from "react";
import * as maplibregl from "maplibre-gl";
// MapLibre 6 loads its worker from "./maplibre-gl-worker.mjs" next to its own module. Vite
// bundles that module into our index file, so the worker file is not there: the server sent
// the app's HTML page, and every map drew no layers ("Worker failed to load"). The `?url`
// import makes Vite emit the worker as its own asset and gives its real URL.
import workerUrl from "maplibre-gl/dist/maplibre-gl-worker.mjs?url";
import { osmStyle, chartStyle, buildChartStyle, applyChartDepthUnit, ensurePmtilesProtocol, addBaseMapSelector } from "./basemap";
import { buildGraticule } from "./graticule";
import { addView3DToggle, MAX_PITCH } from "./view3d";
import { addRecenterControl } from "./recenter";
import { registerMapSnapshot } from "./mapSnapshots";
import type { StartView } from "./startView";
import type { DepthUnit } from "../lib/depthUnits";

maplibregl.setWorkerUrl(workerUrl);

// useBaseMap is the ONLY place that creates a MapLibre map (a guard test, map/oneMap.test.ts,
// fails on any other `new maplibregl.Map`). It creates the map ONCE, the first time `start` is
// not null, so a prop change or a refetch never rebuilds it and never resets the view. It adds
// the navigation control (interactive maps only), the base map selector and the attribution
// (compact on small maps; the OpenStreetMap license requires it on every map), and removes the
// map on unmount. `ready` turns true once the style is loaded (`style.load`), after the
// base layers, so the caller's layers draw on top of them. Not `load`: that waits for every
// first basemap tile, and one stalled tile (a throttled tile server) kept the harbor from
// ever drawing.
export function useBaseMap(opts: {
  containerRef: RefObject<HTMLDivElement | null>;
  start: StartView | null;
  interactive?: boolean;
  compact?: boolean;
  baseStyle?: "chart" | "osm";
  controlsPosition?: "top-right" | "bottom-right";
  depthUnit?: DepthUnit;
  recenterTarget?: StartView | null;
}): { mapRef: RefObject<maplibregl.Map | null>; ready: boolean; is3D: boolean } {
  const {
    containerRef,
    start,
    interactive = true,
    compact = false,
    baseStyle = "osm",
    controlsPosition = "top-right",
    depthUnit = "ft",
    recenterTarget,
  } = opts;
  const mapRef = useRef<maplibregl.Map | null>(null);
  const [ready, setReady] = useState(false);
  const [is3D, setIs3D] = useState(false);
  // Read once, when the map is created.
  const startRef = useRef(start);
  startRef.current = start;
  const recenterTargetRef = useRef<StartView | null>(recenterTarget !== undefined ? recenterTarget : start);
  recenterTargetRef.current = recenterTarget !== undefined ? recenterTarget : start;
  const depthUnitRef = useRef<DepthUnit>(depthUnit);
  depthUnitRef.current = depthUnit;
  const appliedUnitRef = useRef<DepthUnit>(depthUnit);
  // Once there is a start view the map exists for good: a start that turns null later (data
  // being read again) must not remove it.
  const createdRef = useRef(false);
  if (start != null) createdRef.current = true;
  const created = createdRef.current;

  useEffect(() => {
    const s = startRef.current;
    if (!containerRef.current || mapRef.current || !s) return;
    const isChart = baseStyle === "chart";
    const initialUnit = depthUnitRef.current;
    appliedUnitRef.current = initialUnit;
    if (isChart) ensurePmtilesProtocol();
    let map: maplibregl.Map;
    try {
      map = new maplibregl.Map({
        container: containerRef.current,
        style: isChart ? (initialUnit === "ft" ? chartStyle : buildChartStyle(initialUnit)) : osmStyle,
        center: s.center,
        zoom: s.zoom,
        pitch: 0,
        bearing: 0,
        maxPitch: MAX_PITCH,
        interactive,
        dragRotate: false,
        touchPitch: false,
        attributionControl: false,
      });
    } catch (err) {
      // No WebGL (a phone with the setting off, a blocked GPU): MapLibre throws here. Without
      // this the error ends the whole page, and the landing page is a visitor's first page.
      // The map stays empty and ready stays false; the page text works without it.
      console.error("The map could not start:", err);
      return;
    }
    const updateGraticule = () => {
      const src = map.getSource("graticule") as maplibregl.GeoJSONSource | undefined;
      if (!src || typeof src.setData !== "function") return;
      const b = map.getBounds();
      src.setData(
        buildGraticule(
          {
            west: b.getWest(),
            south: b.getSouth(),
            east: b.getEast(),
            north: b.getNorth(),
          },
          map.getZoom(),
        ),
      );
    };
    if (interactive) {
      map.addControl(new maplibregl.NavigationControl({ visualizePitch: true }), controlsPosition);
    }
    const view3d = interactive ? addView3DToggle(map, (next) => setIs3D(next), controlsPosition) : null;
    const recenter = interactive
      ? addRecenterControl(map, {
          getTarget: () => recenterTargetRef.current,
          onReset3D: () => view3d?.reset(),
          position: controlsPosition,
        })
      : null;
    map.addControl(new maplibregl.AttributionControl({ compact }), "bottom-right");
    map.once("style.load", () => {
      // Measure the container again. A container that had no size when the map was made (the
      // map then falls back to 400×300) and had its real size by MapLibre's first resize check
      // is never resized, because MapLibre skips that first check: the permit page's locator
      // drew at 400 px in a 672 px box.
      map.resize();
      addBaseMapSelector(map, {
        ...(isChart ? { defaultBase: "chart" } : {}),
        position: controlsPosition,
      });
      if (isChart) updateGraticule();
      setReady(true);
    });
    if (isChart) map.on("moveend", updateGraticule);
    mapRef.current = map;
    const unregisterSnapshot = registerMapSnapshot(map);
    return () => {
      unregisterSnapshot();
      if (isChart) map.off("moveend", updateGraticule);
      recenter?.remove();
      view3d?.remove();
      map.remove();
      mapRef.current = null;
      setReady(false);
      setIs3D(false);
    };
    // The map is created once; interactive, compact, and baseStyle are read then.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [created]);

  useEffect(() => {
    if (baseStyle !== "chart" || !ready || !mapRef.current) return;
    if (appliedUnitRef.current === depthUnit) return;
    appliedUnitRef.current = depthUnit;
    applyChartDepthUnit(mapRef.current, depthUnit);
  }, [baseStyle, ready, depthUnit]);

  return { mapRef, ready, is3D };
}
