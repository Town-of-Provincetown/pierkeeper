import type { Bbox } from "../lib/geoBounds";
import type { MapPin } from "./useMapPin";
import type { MapData } from "./useMapData";
import type { MapPick, SelectedMooringInfo } from "./HarborMap";
import type { StartView } from "./startView";
import type { RecordMarks } from "./recordMarks";

export type FlyToPadding =
  | number
  | {
      top: number;
      right: number;
      bottom: number;
      left: number;
    };

export type FlyToTarget =
  | { center: [number, number]; zoom: number; seq: number }
  | { bbox: Bbox; padding?: FlyToPadding; maxZoom?: number; seq: number };

// What a page hands to the one map (useFrameMap). The frame adds the towns, the other harbors,
// the current town and the clicks on a town.
export type FrameMapOptions = {
  // Who looks (the cache of the other towns' harbors is by identity). Undefined while the page
  // does not know yet (the sign-in check is running): the frame keeps the last identity.
  identity?: string;
  brand: string;
  // "none" at the root: the towns only. Default "harbor": the current town's harbor.
  layers?: "harbor" | "none";
  // The current town's harbor (the page reads it). Null or absent while it loads.
  data?: MapData | null;
  // Where the map starts at the root. It applies only when the frame creates the map.
  start?: StartView | null;
  focus?: { lng: number; lat: number } | null;
  openMooring?: string | null;
  admin?: boolean;
  // Frame these bounds once, only when the root map created the map (HarborMap `fit`).
  fit?: Bbox | null;
  label?: string;
  // false: the map shows but nobody can use it (HarborMap `locked`). Default true.
  interactive?: boolean;
  // The camera drifts slowly along the coast (HarborMap `drift`).
  drift?: boolean;
  // Base map style ("osm" by default, or "chart" for the Tideline nautical chart).
  baseStyle?: "chart" | "osm";
  // Draw Tideline town circle marks and selected halo instead of opaque Census fills.
  showTownMarks?: boolean;
  // Selected town geoid or slug highlighted on the chart.
  selectedTown?: string | null;
  // Select a town on click instead of navigating immediately.
  onSelectTown?: (feature: GeoJSON.Feature) => void;
  // Smooth camera transition triggered when seq changes.
  flyTo?: FlyToTarget | null;
  // Hide interactive chart overlays while Full down Console covers the chart.
  controlsHidden?: boolean;
  // Highlighted mooring ID on the chart.
  selectedMooringId?: string | null;
  // The records of the page in the Console (recordMarks.ts).
  recordMarks?: RecordMarks | null;
  // Opens a record that was clicked on the chart.
  onSelectRecord?: (id: string) => void;
  // Overlapping neighbor mooring IDs during live placement.
  overlapMooringIds?: string[];
  // Overrides the default mooring popup when selecting a mooring from the chart.
  onSelectMooring?: (mooring: SelectedMooringInfo) => void;
  // Fires on a genuine non-drag water click when not placing.
  onEmptyWaterClick?: () => void;
  onPick?: (p: MapPick) => void;
  pin?: MapPin | null;
  onPinMove?: (lng: number, lat: number) => void;
  onInventoryGroupClick?: (nodeId: string, typeIds: string[]) => void;
  onInventoryUnitClick?: (unitId: string, typeIds: string[], status: "open" | "taken") => void;
};

export type FrameSnapshot = {
  // The options of the page that shows the big map now, or null.
  options: FrameMapOptions | null;
  // The town of that page (null at the root). After a town switch the frame renders once with
  // the new town and the options of the old page: it must not draw them as the new town's.
  town: string | null;
  // A page or persistent layout host holds the map: the map shows.
  attached: boolean;
  // A page showed the map at least once: the frame creates the map, and keeps it.
  everShown: boolean;
  // The map drew its style at least once: a page fades the map in.
  mapReady: boolean;
};

// FrameStore connects pages to the one map. The map lives inside `host`, a div that the store moves.
// The store attaches `host` to the persistent Console host when active, to the active page slot, or to the hidden park.
// The map never remounts, and its DOM size stays constant across `/` and `/console/*` transitions. A page registers with a token; only the
// last token that set options can clear them, so the registration of a page that leaves in the
// same commit as the page that arrives does not clear the new options.
/** The view of the one map: its zoom and its box [west, south, east, north]. */
export type FrameView = { zoom: number; bounds: [number, number, number, number] };

export class FrameStore {
  readonly host: HTMLElement;
  private park: HTMLElement | null = null;
  private slot: HTMLElement | null = null;
  private persistentHost: HTMLElement | null = null;
  private token: symbol | null = null;
  private hostToken: symbol | null = null;
  private pageOptions: FrameMapOptions | null = null;
  private pageTown: string | null = null;
  private hostOptions: FrameMapOptions | null = null;
  private hostTown: string | null = null;
  private snap: FrameSnapshot = { options: null, town: null, attached: false, everShown: false, mapReady: false };
  private listeners = new Set<() => void>();

  constructor() {
    this.host = document.createElement("div");
    this.host.style.position = "absolute";
    this.host.style.inset = "0";
  }

  // The view of the one map after each move: its zoom and its box [west, south, east, north]. The
  // Console lists the records in this view (#843). It has its own listeners: a move renders only
  // the readers of the view, not the map.
  private view: FrameView | null = null;
  private viewListeners = new Set<() => void>();
  subscribeView = (fn: () => void) => {
    this.viewListeners.add(fn);
    return () => {
      this.viewListeners.delete(fn);
    };
  };
  getView = () => this.view;
  setView = (view: FrameView | null) => {
    const cur = this.view;
    if (
      cur === view ||
      (cur && view && cur.zoom === view.zoom && cur.bounds.every((v, i) => v === view.bounds[i]))
    ) {
      return;
    }
    this.view = view;
    for (const fn of this.viewListeners) fn();
  };

  subscribe = (fn: () => void) => {
    this.listeners.add(fn);
    return () => {
      this.listeners.delete(fn);
    };
  };
  getSnapshot = () => this.snap;
  hasPersistentHost = () => this.persistentHost !== null;

  setPark = (el: HTMLElement | null) => {
    this.park = el;
    this.place();
  };

  attachHost(el: HTMLElement | null) {
    if (this.persistentHost === el) return;
    this.persistentHost = el;
    this.place();
    this.update({ attached: Boolean(this.persistentHost || this.slot) });
  }

  attach(slot: HTMLElement) {
    this.slot = slot;
    this.place();
    const attached = Boolean(this.persistentHost || this.slot);
    if (this.snap.attached !== attached) this.update({ attached });
  }

  detach(slot: HTMLElement) {
    if (this.slot !== slot) return;
    this.slot = null;
    this.place();
    const attached = Boolean(this.persistentHost || this.slot);
    if (this.snap.attached !== attached) this.update({ attached });
  }

  setMapReady() {
    if (!this.snap.mapReady) this.update({ mapReady: true });
  }

  // A page calls this after every render. Options equal to the last ones change nothing, so
  // a render of the page (a key in a form) does not render the map again.
  setOptions(token: symbol, options: FrameMapOptions, town: string | null) {
    this.token = token;
    if (this.pageTown === town && this.pageOptions && sameOptions(this.pageOptions, options)) return;
    this.pageOptions = options;
    this.pageTown = town;
    const effective = this.computeEffective();
    if (this.snap.town === effective.town && sameMaybeOptions(this.snap.options, effective.options)) return;
    this.update({ options: effective.options, town: effective.town });
  }

  clearOptions(token: symbol) {
    if (this.token !== token) return;
    this.token = null;
    this.pageOptions = null;
    this.pageTown = null;
    const effective = this.computeEffective();
    if (this.snap.town === effective.town && sameMaybeOptions(this.snap.options, effective.options)) return;
    this.update({ options: effective.options, town: effective.town });
  }

  setHostOptions(options: FrameMapOptions | null, town: string | null, token?: symbol) {
    if (token !== undefined) {
      if (options !== null) {
        this.hostToken = token;
      } else {
        if (this.hostToken && this.hostToken !== token) return;
        this.hostToken = null;
      }
    }
    const nextTown = options ? town : null;
    if (this.hostTown === nextTown && sameMaybeOptions(this.hostOptions, options)) return;
    this.hostOptions = options;
    this.hostTown = nextTown;
    const effective = this.computeEffective();
    if (this.snap.town === effective.town && sameMaybeOptions(this.snap.options, effective.options)) return;
    this.update({ options: effective.options, town: effective.town });
  }

  getEffectiveOptions(): FrameMapOptions | null {
    return this.computeEffective().options;
  }

  private computeEffective(): { options: FrameMapOptions | null; town: string | null } {
    if (this.pageOptions) {
      const host = this.hostOptions;
      if (!host || this.hostTown !== this.pageTown) {
        return { options: this.pageOptions, town: this.pageTown };
      }
      const merged: FrameMapOptions = { ...this.pageOptions };
      let changed = false;
      if (merged.controlsHidden === undefined && host.controlsHidden !== undefined) {
        merged.controlsHidden = host.controlsHidden;
        changed = true;
      }
      if (merged.selectedMooringId === undefined && host.selectedMooringId !== undefined) {
        merged.selectedMooringId = host.selectedMooringId;
        changed = true;
      }
      if (merged.onSelectMooring === undefined && host.onSelectMooring !== undefined) {
        merged.onSelectMooring = host.onSelectMooring;
        changed = true;
      }
      if (merged.onEmptyWaterClick === undefined && host.onEmptyWaterClick !== undefined) {
        merged.onEmptyWaterClick = host.onEmptyWaterClick;
        changed = true;
      }
      if (host.onPick !== undefined) {
        merged.onPick = host.onPick;
        merged.pin = host.pin;
        merged.onPinMove = host.onPinMove;
        merged.overlapMooringIds = host.overlapMooringIds;
        changed = true;
      }
      return {
        options: changed ? merged : this.pageOptions,
        town: this.pageTown,
      };
    }
    if (this.hostOptions) {
      return { options: this.hostOptions, town: this.hostTown };
    }
    return { options: null, town: null };
  }

  private place() {
    const parent = this.persistentHost ?? this.slot ?? this.park;
    if (parent && this.host.parentNode !== parent) parent.appendChild(this.host);
  }

  private update(patch: Partial<FrameSnapshot>) {
    const next = { ...this.snap, ...patch };
    next.everShown = this.snap.everShown || (next.attached && next.options !== null);
    this.snap = next;
    for (const fn of this.listeners) fn();
  }
}

function sameMaybeOptions(a: FrameMapOptions | null, b: FrameMapOptions | null): boolean {
  if (a === b) return true;
  if (!a || !b) return false;
  return sameOptions(a, b);
}

// sameOptions compares two sets of options: each value by identity, and the small value objects
// (the pin, the focus, the start view) by their fields. useFrameMap gives the callbacks a stable
// identity.
export function sameOptions(a: FrameMapOptions, b: FrameMapOptions): boolean {
  const keys = new Set([...Object.keys(a), ...Object.keys(b)]) as Set<keyof FrameMapOptions>;
  for (const k of keys) {
    const x = a[k];
    const y = b[k];
    if (Object.is(x, y)) continue;
    if (k === "overlapMooringIds" && Array.isArray(x) && Array.isArray(y) && sameValue(x, y)) continue;
    if ((k === "pin" || k === "focus" || k === "start" || k === "flyTo") && x && y && sameFields(x as object, y as object)) continue;
    return false;
  }
  return true;
}

function sameFields(x: object, y: object): boolean {
  const xs = Object.entries(x);
  if (xs.length !== Object.keys(y).length) return false;
  return xs.every(([k, v]) => {
    const w = (y as Record<string, unknown>)[k];
    return sameValue(v, w);
  });
}

function sameValue(v: unknown, w: unknown): boolean {
  if (Object.is(v, w)) return true;
  if (Array.isArray(v) && Array.isArray(w)) {
    return v.length === w.length && v.every((e, i) => Object.is(e, w[i]));
  }
  if (typeof v === "object" && v !== null && typeof w === "object" && w !== null && !Array.isArray(w)) {
    return sameFields(v, w);
  }
  return false;
}
