import {
  createContext,
  useContext,
  useLayoutEffect,
  useMemo,
  useRef,
  useSyncExternalStore,
  type ReactNode,
} from "react";
import { useLocation } from "react-router";
import type { MapData } from "../map/useMapData";
import type { ChartMark } from "../map/recordMarks";
import { MOORING_STATUS_COLORS, MOORING_STATUS_LABELS, PATON_STATUS_MARKERS, mooringMarkerStyle, patonStatusLabel, patonStatusValue, type MooringStatus } from "../map/featureStyles";
import { currentSlug } from "../tenant/context";
import { parseConsoleDetailRoute, type ConsoleRecordKind, type SelectedConsoleRecord } from "./consoleState";

/**
 * Where a record is. A page gives a point or a shape when it has one. If not, it names the mooring or
 * the area that holds the record, and the Console reads the shape from GET /map.
 */
export type ChartPlace =
  | { point: readonly [number, number] }
  | { geometry: GeoJSON.Geometry }
  | { mooringId: string }
  | { areaId: string };

/** The status of a record: the text and the color of its dot. Color is never the only signal. */
export type ChartRecordStatus = { key: string; label: string; color: string };

/** One record of the page in the Console. */
export type ChartRecord = {
  id: string;
  label: string;
  /** The Record Page. Leave it out when the record has no page. */
  route?: string;
  places: readonly ChartPlace[];
  /** The second line in the compact list. */
  detail?: string;
  status?: ChartRecordStatus;
  /** How the chart draws a point. The default is a plain dark dot. */
  mark?: ChartMark;
};

/** The records of one List Page. */
export type ChartRecordSet = {
  kind: ConsoleRecordKind;
  /** The words for one record and for more records, such as "PATON" and "PATONs". */
  noun: { one: string; many: string };
  indexRoute: string;
  records: readonly ChartRecord[];
  /** The records that match but have no location, when `records` leaves them out. */
  withoutLocation?: number;
  /** The records that match and have a location, when the chart shows only the first of them. */
  total?: number;
  /** All the records that match, when `records` is only one page of the list. */
  matching?: number;
  /** The records did not load. The compact list says why and tries again. */
  problem?: { message: string; retry: () => void };
};

/** A record with the shapes that the chart draws. The list is empty when the record has no location. */
export type LocatedRecord = ChartRecord & { geometries: GeoJSON.Geometry[] };

// `at` is the path and the query of the page: another tab of the same page is another list.
type Published = { slug: string | null; at: string; set: ChartRecordSet };
type Snapshot = {
  /** The List Page that shows now, or null. */
  page: Published | null;
  /** The last List Page. It stays while one of its records is open, and while the Console is retracted. */
  last: Published | null;
  /** The page shows its own list in Left side and Right side. */
  ownsSidePanel: boolean;
};

class ChartRecordsStore {
  private snap: Snapshot = { page: null, last: null, ownsSidePanel: false };
  private sideOwners = 0;
  private owner: symbol | null = null;
  private listeners = new Set<() => void>();

  subscribe = (fn: () => void) => {
    this.listeners.add(fn);
    return () => {
      this.listeners.delete(fn);
    };
  };
  getSnapshot = () => this.snap;

  publish(owner: symbol, at: string, set: ChartRecordSet) {
    const slug = currentSlug();
    const page = this.snap.page;
    if (this.owner === owner && page && page.slug === slug && page.at === at && sameSet(page.set, set)) return;
    this.owner = owner;
    const next = { slug, at, set };
    this.emit({ ...this.snap, page: next, last: next });
  }

  // Only the page that published can clear, so a page that leaves late does not clear a new page.
  clear(owner: symbol) {
    if (this.owner !== owner) return;
    this.owner = null;
    this.emit({ ...this.snap, page: null });
  }

  ownSidePanel() {
    this.sideOwners += 1;
    this.syncSideOwners();
    return () => {
      this.sideOwners -= 1;
      this.syncSideOwners();
    };
  }

  private syncSideOwners() {
    const ownsSidePanel = this.sideOwners > 0;
    if (ownsSidePanel !== this.snap.ownsSidePanel) this.emit({ ...this.snap, ownsSidePanel });
  }

  private emit(snap: Snapshot) {
    this.snap = snap;
    for (const fn of this.listeners) fn();
  }
}

const ChartRecordsCtx = createContext<ChartRecordsStore | null>(null);
const NO_SNAPSHOT: Snapshot = { page: null, last: null, ownsSidePanel: false };
const noSubscribe = () => () => {};
const noSnapshot = () => NO_SNAPSHOT;

/** Holds the records that the page in the Console shows on the chart. */
export function ChartRecordsProvider({ children }: { children: ReactNode }) {
  const store = useRef<ChartRecordsStore | null>(null);
  store.current ??= new ChartRecordsStore();
  return <ChartRecordsCtx value={store.current}>{children}</ChartRecordsCtx>;
}

/** Reports whether the page is in the Console, so that the chart can show its records. */
export function useHasChartRecords(): boolean {
  return useContext(ChartRecordsCtx) !== null;
}

/**
 * A List Page calls this with every record that it shows. The chart then shows those records in each
 * Console position, and the compact positions list them. Pass null while the records load.
 */
export function useChartRecords(set: ChartRecordSet | null): void {
  const store = useContext(ChartRecordsCtx);
  const { pathname, search } = useLocation();
  const owner = useRef<symbol | null>(null);
  owner.current ??= Symbol("chart-records");

  // It runs after every render. The store drops a set that is equal to the last one.
  useLayoutEffect(() => {
    if (!store) return;
    if (set) store.publish(owner.current!, pathname + search, set);
    else store.clear(owner.current!);
  });
  useLayoutEffect(() => {
    const token = owner.current!;
    return () => store?.clear(token);
  }, [store]);
}

/**
 * A List Page calls this with true when it shows its own controls and rows in Left side and Right side.
 * The Console then keeps the page there and does not put the compact list over it.
 */
export function useOwnSidePanel(active: boolean): void {
  const store = useContext(ChartRecordsCtx);
  useLayoutEffect(() => (active ? store?.ownSidePanel() : undefined), [store, active]);
}

/** Reports whether the page that is open shows its own list in Left side and Right side. */
export function usePageOwnsSidePanel(): boolean {
  const store = useContext(ChartRecordsCtx);
  const read = () => (store ? store.getSnapshot() : NO_SNAPSHOT).ownsSidePanel;
  return useSyncExternalStore(store ? store.subscribe : noSubscribe, read, read);
}

/** What the chart and the compact list show for the Console now. */
export type ConsoleChartView =
  | { mode: "list"; set: ChartRecordSet; records: LocatedRecord[] }
  | { mode: "record"; record: LocatedRecord }
  | null;

/**
 * Selects the records for the chart. An open record shows alone. If no record is open, the List Page
 * shows its records. The page unmounts when the Console retracts, but its records stay on the chart.
 * "In view on the chart" goes back from a record to the list that it came from.
 */
export function chartViewOf(
  snap: Snapshot,
  selected: SelectedConsoleRecord | null,
  location: { pathname: string; search: string },
  slug: string | null,
  data: MapData | null,
): ConsoleChartView {
  const locate = locator(data);
  const last = snap.last?.slug === slug ? snap.last.set : null;
  if (selected) {
    const record = selectedAsRecord(selected, last, data);
    const located = record ? locate(record) : null;
    return located && located.geometries.length > 0 ? { mode: "record", record: located } : null;
  }
  const page = snap.page?.slug === slug ? snap.page.set : null;
  const detail = parseConsoleDetailRoute(location.pathname);
  const fromLast = detail
    ? last?.kind === detail.kind || last?.records.some((r) => r.route === detail.route)
    : snap.last?.at === location.pathname + location.search;
  const set = page ?? (fromLast ? last : null);
  return set ? { mode: "list", set, records: set.records.map(locate) } : null;
}

/** Reads what the chart shows for the Console, for the chart itself and for the compact list. */
export function useConsoleChartView(
  selected: SelectedConsoleRecord | null,
  data: MapData | null,
): ConsoleChartView {
  const { pathname, search } = useLocation();
  const store = useContext(ChartRecordsCtx);
  const snap = useSyncExternalStore(
    store ? store.subscribe : noSubscribe,
    store ? store.getSnapshot : noSnapshot,
    store ? store.getSnapshot : noSnapshot,
  );
  const slug = currentSlug();
  return useMemo(
    () => chartViewOf(snap, selected, { pathname, search }, slug, data),
    [snap, selected, pathname, search, slug, data],
  );
}

// An open mooring, PATON or area is in GET /map. Another record keeps the places that its list gave.
function selectedAsRecord(
  selected: SelectedConsoleRecord,
  last: ChartRecordSet | null,
  data: MapData | null,
): ChartRecord | null {
  const listed = last?.records.find((r) => r.route === selected.route);
  if (listed) return listed;
  const base = { id: selected.id, label: selected.label, route: selected.route };
  if (selected.kind === "mooring") {
    const f = byId(data?.moorings, selected.id);
    return f ? { ...base, places: [{ mooringId: selected.id }], mark: mooringMark(f.properties?.status) } : null;
  }
  if (selected.kind === "area") return { ...base, places: [{ areaId: selected.id }] };
  if (selected.kind === "paton") {
    const f = byId(data?.patons, selected.id);
    return f?.geometry ? { ...base, places: [{ geometry: f.geometry }], mark: patonMark(f.properties?.latestStatus) } : null;
  }
  return null;
}

function featuresOf(fc: unknown): GeoJSON.Feature[] {
  const list = (fc as GeoJSON.FeatureCollection | null | undefined)?.features;
  return Array.isArray(list) ? list : [];
}

function byId(fc: unknown, id: string): GeoJSON.Feature | undefined {
  return featuresOf(fc).find((f) => f.properties?.id === id);
}

function locator(data: MapData | null): (record: ChartRecord) => LocatedRecord {
  // The maps are made once, and only when a record names a mooring or an area.
  let moorings: Map<string, GeoJSON.Geometry> | null = null;
  let areas: Map<string, GeoJSON.Geometry> | null = null;
  const index = (features: GeoJSON.Feature[]) =>
    new Map(features.flatMap((f) => (typeof f.properties?.id === "string" && f.geometry ? [[f.properties.id, f.geometry] as const] : [])));
  const shape = (place: ChartPlace): GeoJSON.Geometry | null | undefined => {
    if ("point" in place) return { type: "Point", coordinates: [...place.point] };
    if ("geometry" in place) return place.geometry;
    if ("mooringId" in place) return (moorings ??= index(featuresOf(data?.moorings))).get(place.mooringId);
    return (areas ??= index([...featuresOf(data?.mooringFields), ...featuresOf(data?.restrictedAreas)])).get(place.areaId);
  };
  return (record) => ({
    ...record,
    geometries: record.places.flatMap((p) => {
      const g = shape(p);
      return g ? [g] : [];
    }),
  });
}

function sameSet(a: ChartRecordSet, b: ChartRecordSet): boolean {
  return (
    a.kind === b.kind &&
    a.indexRoute === b.indexRoute &&
    a.noun.one === b.noun.one &&
    a.noun.many === b.noun.many &&
    same(a, b)
  );
}

function same(a: unknown, b: unknown): boolean {
  if (Object.is(a, b)) return true;
  if (typeof a !== "object" || typeof b !== "object" || !a || !b) return false;
  const keys = Object.keys(a);
  if (keys.length !== Object.keys(b).length) return false;
  return keys.every((k) => same((a as Record<string, unknown>)[k], (b as Record<string, unknown>)[k]));
}

/** The mark of a mooring: the same colors as on the harbor map. */
export function mooringMark(status: unknown): ChartMark {
  const { fill, stroke } = mooringMarkerStyle(typeof status === "string" ? status : null);
  return { fill, stroke };
}

/** The mark of a PATON: the same icon as on the harbor map. */
export function patonMark(status: unknown): ChartMark {
  return { icon: `paton-${patonStatusValue(status as string)}` };
}

export function mooringRecordStatus(status: string | null | undefined): ChartRecordStatus {
  const key: MooringStatus = status && status in MOORING_STATUS_COLORS ? (status as MooringStatus) : "default";
  return { key, label: MOORING_STATUS_LABELS[key], color: MOORING_STATUS_COLORS[key] };
}

export function patonRecordStatus(status: string | null | undefined): ChartRecordStatus {
  const key = patonStatusValue(status);
  const style = PATON_STATUS_MARKERS[key];
  // An open mark has a paper fill, which does not show on paper. Its line color does.
  return { key, label: patonStatusLabel(key), color: style.fill === "#FBFCFB" ? style.stroke : style.fill };
}
