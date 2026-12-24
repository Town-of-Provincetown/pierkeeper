import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type ReactNode,
} from "react";
import { createPortal } from "react-dom";
import { HarborMap } from "./HarborMap";
import { FrameStore, type FrameMapOptions, type FrameView } from "./frameStore";
import { useTowns } from "./useTowns";
import { useRegionTowns } from "./useRegionTowns";
import type { FrameHarbor } from "./useOneMapLayers";
import type { Bbox } from "../lib/geoBounds";
import { useAuth, type MembershipList } from "../auth/AuthProvider";
import { contextHref, switchContext, useContextSlug } from "../tenant/context";
import { preloadTown, townIsCached } from "../tenant/townCache";
import type { ChartSearchHarbor, ChartSearchMooring } from "../tideline/ChartSearch";

// The frame of the ONE map (docs/architecture/maps.md, "One map"). FrameMapProvider sits in
// tenant/ContextShell.tsx above the router, so a town switch (which mounts the pages again) does
// not touch it. It owns ONE MapLibre map, through HarborMap, for the town home and the root map.
// The pages that show it (pages/Harbor.tsx, pages/Region.tsx) hand their options to the frame
// with useFrameMap and render an empty slot; the frame moves the map into the slot. On every other
// page the map stays mounted, parked in a hidden box, and resizes when it shows again.

export const FrameStoreCtx = createContext<FrameStore | null>(null);
const FrameTownsCtx = createContext<{
  towns: GeoJSON.FeatureCollection | null;
  failed: boolean;
  includeHidden: boolean;
  setIncludeHidden: (next: boolean) => void;
  refreshTowns: () => void;
}>({
  towns: null,
  failed: false,
  includeHidden: false,
  setIncludeHidden: () => {},
  refreshTowns: () => {},
});

// useFrameTowns gives the towns of New England that the frame reads, plus controls to refresh
// or include hidden towns for super users.
export function useFrameTowns() {
  return useContext(FrameTownsCtx);
}

type ChartSearchHandler = (feature: GeoJSON.Feature) => void;
type ChartSearchHarborHandler = (harbor: ChartSearchHarbor, navigate: () => void) => void;
type ChartSearchMooringHandler = (mooring: ChartSearchMooring, navigate: () => void) => void;

export type ChartSearchRegistration =
  | ChartSearchHandler
  | {
      onSelectTown: ChartSearchHandler;
      onSelectHarbor?: ChartSearchHarborHandler;
      onSelectMooring?: ChartSearchMooringHandler;
    };

const ChartSearchCtx = createContext<{
  register: (registration: ChartSearchRegistration | null) => () => void;
  selectTown: ChartSearchHandler;
  selectHarbor: (harbor: ChartSearchHarbor) => void;
  selectMooring: (mooring: ChartSearchMooring) => void;
}>({
  register: () => () => {},
  selectTown: () => {},
  selectHarbor: () => {},
  selectMooring: () => {},
});

/** Registers the active page handlers for town, harbor, and mooring selections from the top bar search. */
export function useRegisterChartSearch(registration: ChartSearchRegistration | null) {
  const { register } = useContext(ChartSearchCtx);
  useLayoutEffect(() => register(registration), [register, registration]);
}

/** Returns the active chart-search selection callbacks for the floating search bar. */
export function useChartSearch(): {
  selectTown: ChartSearchHandler;
  selectHarbor: (harbor: ChartSearchHarbor) => void;
  selectMooring: (mooring: ChartSearchMooring) => void;
} {
  const { selectTown, selectHarbor, selectMooring } = useContext(ChartSearchCtx);
  return useMemo(
    () => ({ selectTown, selectHarbor, selectMooring }),
    [selectTown, selectHarbor, selectMooring],
  );
}

class ViewerMembershipsStore {
  private identityId: string | null = null;
  private data: MembershipList | null = null;
  private resolved = false;
  private promise: Promise<MembershipList | null> | null = null;
  private listeners = new Set<() => void>();

  subscribe = (fn: () => void) => {
    this.listeners.add(fn);
    return () => {
      this.listeners.delete(fn);
    };
  };

  private emit() {
    for (const fn of this.listeners) fn();
  }

  getSnapshot = (identityId: string | null): MembershipList | null => {
    return identityId && this.identityId === identityId ? this.data : null;
  };

  clear() {
    if (this.identityId === null && this.data === null && !this.resolved && !this.promise) return;
    this.identityId = null;
    this.data = null;
    this.resolved = false;
    this.promise = null;
    this.emit();
  }

  ensure(identityId: string, load: () => Promise<MembershipList | null>) {
    if (this.identityId === identityId && (this.resolved || this.promise)) return;
    this.identityId = identityId;
    this.data = null;
    this.resolved = false;
    const req = load()
      .catch(() => null)
      .then((ml) => {
        if (this.promise === req && this.identityId === identityId) {
          this.data = ml;
          this.resolved = true;
          this.promise = null;
          this.emit();
        }
        return ml;
      });
    this.promise = req;
  }
}

const ViewerMembershipsCtx = createContext<ViewerMembershipsStore | null>(null);

/** Reads and caches GET /auth/memberships by viewer identity inside FrameMapProvider. */
export function useViewerMemberships(enabled = true): MembershipList | null {
  const store = useContext(ViewerMembershipsCtx);
  const { me, loading, fetchMemberships } = useAuth();
  const fetchRef = useRef(fetchMemberships);
  fetchRef.current = fetchMemberships;
  const identityId = !loading && me ? me.id : null;

  const memberships = useSyncExternalStore(
    store ? store.subscribe : noSubscribe,
    () => (store && enabled ? store.getSnapshot(identityId) : null),
    () => null,
  );

  useEffect(() => {
    if (!store || loading) return;
    if (!identityId) {
      store.clear();
      return;
    }
    if (!enabled) return;
    store.ensure(identityId, () => fetchRef.current());
  }, [store, loading, identityId, enabled]);

  return memberships;
}

// The options of a page that holds no slot (the map is parked): no callbacks, no harbor of its own.
const IDLE: FrameMapOptions = { brand: "#0f172a", layers: "none" };

// useFrameReady tells if the one map drew its style. A page fades the map in with it.
/** Gives a function that reads the view of the one map now. It does not render the caller on a move. */
export function useReadFrameView(): () => FrameView | null {
  return useContext(FrameStoreCtx)?.getView ?? noView;
}

/** Reads the view of the one map after each move, or null before the first move or outside the frame. */
export function useFrameView(): FrameView | null {
  const store = useContext(FrameStoreCtx);
  return useSyncExternalStore(
    store ? store.subscribeView : noViewSubscribe,
    store ? store.getView : noView,
    store ? store.getView : noView,
  );
}
const noViewSubscribe = () => () => {};
const noView = () => null;

export function useFrameReady(): boolean {
  const store = useContext(FrameStoreCtx);
  return useSyncExternalStore(
    store ? store.subscribe : noSubscribe,
    () => store?.getSnapshot().mapReady ?? false,
    () => false,
  );
}
const noSubscribe = () => () => {};

export function FrameMapProvider({ children }: { children: ReactNode }) {
  const [store] = useState(() => new FrameStore());
  const [membershipsStore] = useState(() => new ViewerMembershipsStore());
  const snap = useSyncExternalStore(store.subscribe, store.getSnapshot, store.getSnapshot);
  const [includeHidden, setIncludeHidden] = useState(false);
  const [version, setVersion] = useState(0);
  const refreshTowns = useCallback(() => setVersion((v) => v + 1), []);
  // The towns are read when the first page shows the map, not on every page of the app.
  const { towns, failed } = useTowns(snap.everShown, includeHidden, version);
  const townsValue = useMemo(
    () => ({ towns, failed, includeHidden, setIncludeHidden, refreshTowns }),
    [towns, failed, includeHidden, refreshTowns],
  );
  const chartSearchRef = useRef<ChartSearchRegistration | null>(null);
  const switchingSearchRef = useRef(false);
  const chartSearchValue = useMemo(() => {
    const navigateToTownPath = (to: string, path: string) => {
      if (switchingSearchRef.current) return;
      const go = () => {
        switchingSearchRef.current = false;
        switchContext(contextHref(to, path));
      };
      if (townIsCached(to)) {
        go();
        return;
      }
      switchingSearchRef.current = true;
      void preloadTown(to).then(go);
    };
    return {
      register: (registration: ChartSearchRegistration | null) => {
        chartSearchRef.current = registration;
        return () => {
          if (chartSearchRef.current === registration) {
            chartSearchRef.current = null;
          }
        };
      },
      selectTown: (feature: GeoJSON.Feature) => {
        const reg = chartSearchRef.current;
        if (typeof reg === "function") reg(feature);
        else reg?.onSelectTown(feature);
      },
      selectHarbor: (harbor: ChartSearchHarbor) => {
        const go = () => navigateToTownPath(harbor.tenantSlug, `/?lng=${harbor.lng}&lat=${harbor.lat}`);
        const reg = chartSearchRef.current;
        if (reg && typeof reg !== "function" && reg.onSelectHarbor) {
          reg.onSelectHarbor(harbor, go);
          return;
        }
        go();
      },
      selectMooring: (mooring: ChartSearchMooring) => {
        const go = () =>
          navigateToTownPath(
            mooring.tenantSlug,
            `/?mooring=${encodeURIComponent(mooring.id)}&lng=${mooring.lng}&lat=${mooring.lat}`,
          );
        const reg = chartSearchRef.current;
        if (reg && typeof reg !== "function" && reg.onSelectMooring) {
          reg.onSelectMooring(mooring, go);
          return;
        }
        go();
      },
    };
  }, []);
  return (
    <FrameStoreCtx value={store}>
      <FrameTownsCtx value={townsValue}>
        <ChartSearchCtx value={chartSearchValue}>
          <ViewerMembershipsCtx value={membershipsStore}>
            {children}
            {/* The park: the hidden home of the map on a page that does not show it. It keeps the
                size of the window, so the map keeps its size. */}
            <div
              ref={store.setPark}
              aria-hidden="true"
              data-testid="map-frame-park"
              style={{ position: "fixed", inset: 0, visibility: "hidden", pointerEvents: "none", zIndex: -1 }}
            />
            {snap.everShown ? createPortal(<MapFrame options={snap.options} town={snap.town} attached={snap.attached} towns={towns} onStyleReady={() => store.setMapReady()} />, store.host) : null}
          </ViewerMembershipsCtx>
        </ChartSearchCtx>
      </FrameTownsCtx>
    </FrameStoreCtx>
  );
}

// MapFrame renders the one HarborMap. It lives as long as the provider.
function MapFrame({ options, town, attached, towns, onStyleReady }: { options: FrameMapOptions | null; town: string | null; attached: boolean; towns: GeoJSON.FeatureCollection | null; onStyleReady: () => void }) {
  const slug = useContextSlug();
  // After a town switch this renders once with the new town and the options of the old page
  // (the old page clears them when it unmounts). They are not the new town's: use none.
  const o = options && town === slug ? options : IDLE;
  // The last identity: a hidden map keeps the harbors it has read.
  const identityRef = useRef("anon");
  if (options?.identity) identityRef.current = options.identity;

  // The view after each move. The harbors of the towns in it load from zoom 11 (useRegionTowns).
  const [view, setView] = useState<{ zoom: number; bounds: Bbox } | null>(null);
  const frameStore = useContext(FrameStoreCtx);
  const region = useRegionTowns({ towns, view, identity: identityRef.current, exclude: slug });

  // The towns to draw: the harbors the region hook read, and the current town's own harbor from
  // the page (the page reads it as the viewer, and it replaces the public one in place).
  const data = o.data ?? null;
  const harbors = useMemo<FrameHarbor[]>(
    () => (slug && data ? [...region, { slug, brand: o.brand, data }] : region),
    [region, slug, data, o.brand],
  );

  // Only the root map that created the map may frame the active towns (HarborMap `fit`): the
  // view never jumps after that, whatever page comes next.
  const createdAtRoot = useRef<boolean | null>(null);
  if (createdAtRoot.current === null) createdAtRoot.current = !!options?.start;

  // How the person came to the current town: by a click on the map (the map does not move), or
  // another way, such as the list of municipalities or a link (the map shows the town).
  const clicked = useRef<string | null>(null);
  const arrival = useRef<{ slug: string | null; byClick: boolean }>({ slug, byClick: false });
  if (arrival.current.slug !== slug) {
    arrival.current = { slug, byClick: clicked.current === slug };
    clicked.current = null;
  }

  // The gentle click. The town and the viewer in it are read before the address changes
  // (tenant/townCache.ts), so the new page draws in its first frame and the page does not flash.
  const switching = useRef(false);
  const onTownClick = useCallback(({ slug: to, path }: { slug: string; path: string }) => {
    if (switching.current) return;
    const go = () => {
      switching.current = false;
      clicked.current = to;
      switchContext(contextHref(to, path));
    };
    if (townIsCached(to)) return go();
    switching.current = true;
    void preloadTown(to).then(go);
  }, []);

  const oneMap = useMemo(
    () => ({ current: slug, harbors, visible: attached && !!options, byClick: arrival.current.byClick }),
    [slug, harbors, attached, options],
  );

  return (
    <HarborMap
      size="full"
      brand={o.brand}
      layers={o.layers ?? "harbor"}
      data={o.data}
      start={o.start}
      focus={o.focus}
      openMooring={o.openMooring}
      admin={o.admin}
      fit={createdAtRoot.current ? o.fit : null}
      label={o.label}
      locked={o.interactive === false}
      drift={o.drift}
      baseStyle={o.baseStyle}
      controlsPosition="bottom-right"
      showTownMarks={o.showTownMarks}
      selectedTown={o.selectedTown}
      onSelectTown={o.onSelectTown}
      flyTo={o.flyTo}
      controlsHidden={o.controlsHidden}
      selectedMooringId={o.selectedMooringId}
      recordMarks={o.recordMarks}
      onSelectRecord={o.onSelectRecord}
      overlapMooringIds={o.overlapMooringIds}
      onSelectMooring={o.onSelectMooring}
      onEmptyWaterClick={o.onEmptyWaterClick}
      onStyleReady={onStyleReady}
      onPick={o.onPick}
      pin={o.pin}
      onPinMove={o.onPinMove}
      onInventoryGroupClick={o.onInventoryGroupClick}
      onInventoryUnitClick={o.onInventoryUnitClick}
      towns={towns}
      oneMap={oneMap}
      onTownClick={onTownClick}
      onViewChange={(v) => {
        setView({ zoom: v.zoom, bounds: v.bounds });
        frameStore?.setView({ zoom: v.zoom, bounds: v.bounds });
      }}
    />
  );
}
