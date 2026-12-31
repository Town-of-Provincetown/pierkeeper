import { useCallback, useSyncExternalStore } from "react";
import { clientFor } from "../auth/csrf";
import { currentSlug } from "../tenant/context";
import type { components } from "@harbor/core";

export type MapSettings = {
  centerLng?: number | null;
  centerLat?: number | null;
  defaultZoom: number;
  defaultReservedRadiusM: number;
  ownershipVisibility: string;
  mooringSwingAllowanceM?: number;
  // Under-keel safety margin (m) added to a vessel's draft for the too-shallow check.
  depthSafetyMarginM?: number;
  // Per-municipality depth DISPLAY unit ("ft" default | "m"); depth is stored in meters.
  depthUnit?: string;
  // Whether the tenant has an active bathymetry survey driving depth validation.
  hasDepthSurvey?: boolean;
  // Whether the tenant has an active side-scan sonar imagery survey (display-only backdrop).
  hasSonarSurvey?: boolean;
  // GeoJSON geometry of the active depth survey's extent, or null when none.
  depthCoverage?: unknown;
  // The active survey's MLLW-relative depth range (m, positive-down) for the depth
  // legend, or null/absent when there's no survey.
  depthRange?: { minM: number; maxM: number } | null;
  description?: string;
  season?: string;
  vhfChannel?: string;
};

export type PermitArea = {
  id: string;
  name: string;
  slug: string;
  areaGeom?: unknown;
};

export type InventoryMapType = {
  id: string;
  name: string;
  slug: string;
};

// Geometry/collection fields are GeoJSON objects (loosely typed by the contract).
export type MapData = {
  settings: MapSettings;
  waitlistCount?: number;
  harbors?: unknown; // FeatureCollection of named harbor boundary polygons
  approvedWaters?: unknown;
  restrictedAreas: unknown;
  moorings: unknown;
  mooringFields: unknown;
  // Survey display-only layers (FeatureCollections, loosely typed by the contract).
  eelgrass?: unknown; // FeatureCollection of LineStrings (eelgrass beds)
  mooringBlocks?: unknown; // FeatureCollection of Points (mooring blocks, w/ properties)
  // 3D waterfront structures (display-only polygons with base/top elevations).
  structures?: GeoJSON.FeatureCollection;
  // Private aids to navigation (PATON) markers with latest check status.
  patons?: GeoJSON.FeatureCollection;
  // Active area-mode permit types with their designated map shapes.
  permitAreas?: PermitArea[];
  // The layers of public data catalogs that this map offers (map/catalogLayers.ts).
  catalogLayers?: components["schemas"]["CatalogLayer"][];
  // Not part of /map: the harbor map page adds the inventory layers (one marker per placed
  // inventory group, from /inventory/available — see inventory/mapLayer.ts).
  inventoryGroups?: unknown;
  // The unit dots: one point per unit that has its own point (inventory/mapLayer.ts).
  inventoryUnits?: unknown;
  // The unit polygons: one polygon per active unit with a polygon (inventory/mapLayer.ts).
  inventoryUnitAreas?: GeoJSON.FeatureCollection;
  // Centered label points for unit polygons (inventory/mapLayer.ts).
  inventoryUnitAreaLabels?: GeoJSON.FeatureCollection;
  // Active inventory permit types, one row each in the layer panel (inventory/mapLayer.ts inventoryTypes).
  inventoryTypes?: InventoryMapType[];
};

// The ONE source of map data. Every caller mounted at the same time shares one GET /map, and a
// refetch updates every caller. The data is dropped when the last caller unmounts, so the next
// page reads it fresh (an admin and a resident get different reads, and the server decides by
// the session). The store belongs to one context (its `slug`): a store of another town is
// never read, and the next subscriber starts a new one.
type State = { data: MapData | null; loading: boolean };
type Store = { slug: string | null; state: State; listeners: Set<() => void>; seq: number };

const INITIAL: State = { data: null, loading: true };
let store: Store | null = null;

function notify(s: Store) {
  for (const l of s.listeners) l();
}

// load reads /map into the store. A newer read wins over an older one; a read that comes back
// after the store was dropped changes nothing.
function load(s: Store): Promise<MapData | null> {
  const seq = ++s.seq;
  return clientFor(s.slug)
    .GET("/map")
    .then(({ data }) => (data as MapData) ?? null)
    .catch(() => null)
    .then((data) => {
      if (store === s && seq === s.seq) {
        s.state = { data: data ?? s.state.data, loading: false };
        notify(s);
      }
      return data;
    });
}

function subscribe(listener: () => void): () => void {
  if (!store || store.slug !== currentSlug()) {
    store = { slug: currentSlug(), state: INITIAL, listeners: new Set(), seq: 0 };
    void load(store);
  }
  const s = store;
  s.listeners.add(listener);
  return () => {
    s.listeners.delete(listener);
    if (s.listeners.size === 0 && store === s) store = null;
  };
}

function getSnapshot(): State {
  if (!store || store.slug !== currentSlug()) return INITIAL;
  return store.state;
}

// refetchMapData reads /map again for every caller (after an admin edit). The old data stays
// shown until the new data arrives.
export function refetchMapData(): Promise<MapData | null> {
  return store ? load(store) : Promise.resolve(null);
}

export function useMapData() {
  const state = useSyncExternalStore(subscribe, getSnapshot, getSnapshot);
  const refetch = useCallback(() => refetchMapData(), []);
  return { data: state.data, loading: state.loading, refetch };
}
