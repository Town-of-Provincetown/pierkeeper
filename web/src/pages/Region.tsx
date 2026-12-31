import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { components } from "@harbor/core";
import { useNavigate } from "react-router";
import { usePageTitle } from "../usePageTitle";
import { useAuth } from "../auth/AuthProvider";
import { clientFor } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { apiCall, serverField, serverMessage } from "../lib/apiCall";
import { activityBounds, bboxOf, type Bbox } from "../lib/geoBounds";
import type { FlyToTarget } from "../map/frameStore";
import { useFrameMap, useHasPersistentHost } from "../map/useFrameMap";
import { useFrameTowns, useRegisterChartSearch, useViewerMemberships } from "../map/MapFrame";
import { useConsoleOpen } from "../nav/consoleState";
import { loadRegionTown } from "../map/useRegionTowns";
import type { MapData } from "../map/useMapData";
import type { StartView } from "../map/startView";
import { contextHref, switchContext } from "../tenant/context";
import { preloadTown, townIsCached } from "../tenant/townCache";
import { AddTownDialog } from "../tideline/AddTownDialog";
import { ChartControls } from "../tideline/ChartControls";
import { TownSheet, type TownSheetTown } from "../tideline/TownSheet";

// The view that frames New England (CT, RI, MA, NH, VT and ME).
const NEW_ENGLAND: StartView = { center: [-70.9, 43.2], zoom: 6 };
const TOWN_SEARCH_ZOOM = 12;

// Return fitBounds padding that keeps the framed Authority visible beside or above TownSheet.
export function townSheetFitPadding(): { top: number; right: number; bottom: number; left: number } {
  const width = typeof window !== "undefined" ? window.innerWidth : 1024;
  const height = typeof window !== "undefined" ? window.innerHeight : 768;
  if (width < 768) {
    const top = 88;
    const bottom = Math.max(48, Math.min(Math.round(height * 0.58) + 24, height - top - 80));
    return { top, right: 24, bottom, left: 24 };
  }
  return { top: 96, right: 48, bottom: 48, left: 420 };
}

// Return the geoid or slug identifier for a town feature.
export function featureTownId(feature: GeoJSON.Feature | null): string | null {
  if (!feature) return null;
  const props = feature.properties;
  if (typeof props?.geoid === "string" && props.geoid.trim()) return props.geoid.trim();
  if (typeof props?.slug === "string" && props.slug.trim()) return props.slug.trim();
  if (typeof feature.id === "string" && feature.id.trim()) return feature.id.trim();
  if (typeof feature.id === "number") return String(feature.id);
  return null;
}

// Convert GeoJSON town properties into TownSheet metadata.
export function townFromFeature(feature: GeoJSON.Feature): TownSheetTown {
  const props = (feature.properties ?? {}) as Record<string, unknown>;
  const str = (key: string) =>
    typeof props[key] === "string" && props[key].trim() ? props[key].trim() : undefined;
  const num = (key: string) =>
    typeof props[key] === "number" && Number.isFinite(props[key]) ? props[key] : undefined;
  const name = str("name") ?? str("municipality") ?? str("slug") ?? "Harbor";
  const geoid =
    str("geoid") ??
    (typeof feature.id === "string" && feature.id.trim() ? feature.id.trim() : undefined);
  let center: [number, number] | undefined;
  const rawCenter = props.center;
  if (
    Array.isArray(rawCenter) &&
    rawCenter.length >= 2 &&
    typeof rawCenter[0] === "number" &&
    Number.isFinite(rawCenter[0]) &&
    typeof rawCenter[1] === "number" &&
    Number.isFinite(rawCenter[1])
  ) {
    center = [rawCenter[0], rawCenter[1]];
  } else if (feature.geometry) {
    const box = bboxOf(feature.geometry);
    if (box) {
      center = [(box[0] + box[2]) / 2, (box[1] + box[3]) / 2];
    }
  }
  return {
    geoid,
    name,
    state: str("state"),
    censusKind: str("censusKind"),
    center,
    suggestedSlug: str("suggestedSlug"),
    slug: str("slug"),
    municipality: str("municipality"),
    color: str("color"),
    logoUrl: str("logoUrl"),
    website: str("website"),
    hidden: props.hidden === true ? true : undefined,
    vhfChannel: str("vhfChannel") ?? str("vhf_channel"),
    season: str("season"),
    description: str("description"),
    waitlistCount: num("waitlistCount") ?? num("waitlist_count"),
    permitsDisabled: props.permitsDisabled === true ? true : undefined,
    townSheetDisabled: props.townSheetDisabled === true ? true : undefined,
  };
}

type TownPublicFactsResponse = components["schemas"]["TownPublicFactsResponse"];

// Manage town selection, public harbor loading, and camera fly-to transitions on the chart.
export function useChartSelection(identity: string, towns?: GeoJSON.FeatureCollection | null) {
  const [rawSelectedFeature, setSelectedFeature] = useState<GeoJSON.Feature | null>(null);
  const [harborState, setHarborState] = useState<{
    slug: string;
    data: MapData | null;
    loading: boolean;
  }>({ slug: "", data: null, loading: false });
  const [factsState, setFactsState] = useState<{
    geoid: string;
    data: TownPublicFactsResponse | null;
    loading: boolean;
    error: string | null;
  }>({ geoid: "", data: null, loading: false, error: null });
  const [factsRetryTick, setFactsRetryTick] = useState(0);
  const flySeqRef = useRef(0);
  const [flyTo, setFlyTo] = useState<FlyToTarget | null>(null);
  const switchingRef = useRef(false);

  const selectedTownId = useMemo(() => featureTownId(rawSelectedFeature), [rawSelectedFeature]);
  const selectedFeature = useMemo(() => {
    if (!rawSelectedFeature) return null;
    if (!towns?.features?.length || !selectedTownId) return rawSelectedFeature;
    return towns.features.find((f) => featureTownId(f) === selectedTownId) ?? rawSelectedFeature;
  }, [rawSelectedFeature, towns, selectedTownId]);
  const selectedTown = useMemo(
    () => (selectedFeature ? townFromFeature(selectedFeature) : null),
    [selectedFeature],
  );
  const selectedSlug = selectedTown?.slug ?? "";
  const selectedGeoid = selectedTown?.geoid ?? "";
  const selectedHidden = Boolean(selectedTown?.hidden);
  const selectedTownSheetDisabled = Boolean(selectedTown?.townSheetDisabled);
  const factsGeoid = !selectedSlug && !selectedTownSheetDisabled && selectedGeoid ? selectedGeoid : "";

  useEffect(() => {
    if (!selectedSlug || selectedTownSheetDisabled) {
      setHarborState({ slug: "", data: null, loading: false });
      return;
    }
    let cancelled = false;
    setHarborState({ slug: selectedSlug, data: null, loading: true });
    void loadRegionTown(identity, selectedSlug).then((data) => {
      if (!cancelled) {
        setHarborState({ slug: selectedSlug, data, loading: false });
      }
    });
    return () => {
      cancelled = true;
    };
  }, [identity, selectedSlug, selectedTownSheetDisabled]);

  useEffect(() => {
    if (!factsGeoid) {
      setFactsState({ geoid: "", data: null, loading: false, error: null });
      return;
    }
    let cancelled = false;
    const controller = new AbortController();
    setFactsState({ geoid: factsGeoid, data: null, loading: true, error: null });
    void clientFor(null)
      .GET("/towns/{geoid}/facts", {
        params: { path: { geoid: factsGeoid } },
        signal: controller.signal,
      })
      .then(({ data, error, response }) => {
        if (cancelled || controller.signal.aborted) return;
        if (response.ok && data) {
          setFactsState({ geoid: factsGeoid, data, loading: false, error: null });
          return;
        }
        if (response.status === 404 && selectedHidden) {
          setFactsState({
            geoid: factsGeoid,
            data: {
              isCustomer: false,
              checkedAt: null,
              moorings: [],
              slips: [],
              transient: [],
              launchRamp: [],
              office: [],
              links: [],
            },
            loading: false,
            error: null,
          });
          return;
        }
        setFactsState({
          geoid: factsGeoid,
          data: null,
          loading: false,
          error: serverMessage(error) ?? "Could not load harbor details.",
        });
      })
      .catch((err: unknown) => {
        if (cancelled || controller.signal.aborted) return;
        if (err instanceof DOMException && err.name === "AbortError") return;
        setFactsState({
          geoid: factsGeoid,
          data: null,
          loading: false,
          error: "Could not load harbor details.",
        });
      });
    return () => {
      cancelled = true;
      controller.abort();
    };
  }, [factsGeoid, factsRetryTick, selectedHidden]);

  const retryFacts = useCallback(() => {
    setFactsRetryTick((n) => n + 1);
  }, []);

  const flyToLocation = useCallback((center: [number, number], zoom: number) => {
    flySeqRef.current += 1;
    setFlyTo({ center, zoom, seq: flySeqRef.current });
  }, []);

  const flyToBounds = useCallback((bbox: Bbox) => {
    flySeqRef.current += 1;
    setFlyTo({
      bbox,
      padding: townSheetFitPadding(),
      maxZoom: TOWN_SEARCH_ZOOM,
      seq: flySeqRef.current,
    });
  }, []);

  const selectTownFromMap = useCallback(
    (feature: GeoJSON.Feature) => {
      // A double-click sends two clicks before the map zooms in.
      if (selectedTownId && featureTownId(feature) === selectedTownId) return;
      setSelectedFeature(feature);
      const box = bboxOf(feature.geometry);
      if (box && (box[0] !== box[2] || box[1] !== box[3])) {
        flyToBounds(box);
        return;
      }
      const center = box
        ? ([(box[0] + box[2]) / 2, (box[1] + box[3]) / 2] as [number, number])
        : townFromFeature(feature).center;
      if (center) {
        flyToLocation(center, TOWN_SEARCH_ZOOM);
      }
    },
    [selectedTownId, flyToBounds, flyToLocation],
  );

  const selectTownFromSearch = useCallback(
    (feature: GeoJSON.Feature) => {
      setSelectedFeature(feature);
      const box = bboxOf(feature.geometry);
      if (box) {
        flyToLocation([(box[0] + box[2]) / 2, (box[1] + box[3]) / 2], TOWN_SEARCH_ZOOM);
      }
    },
    [flyToLocation],
  );

  const clearSelection = useCallback(() => {
    setSelectedFeature(null);
  }, []);

  const openTown = useCallback((slug: string) => {
    if (switchingRef.current) return;
    const go = () => {
      switchingRef.current = false;
      switchContext(contextHref(slug, "/"));
    };
    if (townIsCached(slug)) {
      go();
      return;
    }
    switchingRef.current = true;
    void preloadTown(slug).then(go);
  }, []);

  const isCurrentSlug = Boolean(selectedSlug) && harborState.slug === selectedSlug;
  const harborData = isCurrentSlug ? harborState.data : null;
  const loadingHarbor = Boolean(selectedSlug) && (!isCurrentSlug || harborState.loading);
  const isCurrentFacts = Boolean(factsGeoid) && factsState.geoid === factsGeoid;
  const publicFacts = isCurrentFacts ? factsState.data : null;
  const loadingFacts = Boolean(factsGeoid) && (!isCurrentFacts || factsState.loading);
  const factsError = isCurrentFacts ? factsState.error : null;

  return {
    selectedFeature,
    selectedTownId,
    selectedTown,
    harborData,
    loadingHarbor,
    publicFacts,
    loadingFacts,
    factsError,
    retryFacts,
    flyTo,
    flyToLocation,
    selectTownFromMap,
    selectTownFromSearch,
    clearSelection,
    openTown,
  };
}

// Share super-user town activation and hide controls between Region and Harbor.
export function useTownCuration({
  includeHidden,
  clearSelection,
  refreshTowns,
  onActivated,
}: {
  includeHidden: boolean;
  clearSelection: () => void;
  refreshTowns: () => void;
  onActivated: (slug: string) => void;
}) {
  const flash = useFlash();
  const [curationBusy, setCurationBusy] = useState(false);
  const [addTarget, setAddTarget] = useState<{
    feature: GeoJSON.Feature;
    town: TownSheetTown;
  } | null>(null);

  const handleSetHidden = useCallback(
    async (town: TownSheetTown, hidden: boolean) => {
      if (!town.geoid) return;
      setCurationBusy(true);
      try {
        await apiCall(
          () =>
            clientFor(null).PUT("/admin/towns/{geoid}/hidden", {
              params: { path: { geoid: town.geoid! } },
              body: { hidden },
            }),
          {
            flash,
            success: hidden
              ? `${town.name} is hidden from Pierkeeper.`
              : `${town.name} is visible in Pierkeeper.`,
            errors: { 409: "Remove the municipality link before hiding this town." },
            onSuccess: () => {
              if (hidden && !includeHidden) clearSelection();
              refreshTowns();
            },
          },
        );
      } finally {
        setCurationBusy(false);
      }
    },
    [flash, includeHidden, clearSelection, refreshTowns],
  );

  const handleSetWebsite = useCallback(
    async (
      town: TownSheetTown,
      website: string,
    ): Promise<{ ok: boolean; error?: string; fieldError?: string }> => {
      if (!town.geoid) {
        return { ok: false, error: "Invalid town id." };
      }
      const res = await clientFor(null).PUT("/admin/towns/{geoid}/website", {
        params: { path: { geoid: town.geoid } },
        body: { website },
      });
      if (!res.response.ok) {
        const msg = serverMessage(res.error) ?? "Could not save the town website.";
        return {
          ok: false,
          error: msg,
          fieldError: serverField(res.error) === "website" ? msg : undefined,
        };
      }
      refreshTowns();
      return { ok: true };
    },
    [refreshTowns],
  );

  const curationDialog = addTarget ? (
    <AddTownDialog
      town={addTarget.town}
      onClose={() => setAddTarget(null)}
      onCreated={(detail) => {
        setAddTarget(null);
        clearSelection();
        refreshTowns();
        onActivated(detail.slug);
      }}
    />
  ) : null;

  return { curationBusy, setAddTarget, handleSetHidden, handleSetWebsite, curationDialog };
}

// Region shows the map of all towns at the root for a signed-in person.
export default function Region() {
  usePageTitle("Map");
  const navigate = useNavigate();
  const { towns, failed, includeHidden, setIncludeHidden, refreshTowns } = useFrameTowns();
  const { me, loading } = useAuth();
  const memberships = useViewerMemberships();
  const isSuperAdmin = Boolean(me?.isPlatformAdmin);
  const viewerIdentity = me?.id ?? "anon";
  const {
    selectedFeature,
    selectedTownId,
    selectedTown,
    harborData,
    loadingHarbor,
    publicFacts,
    loadingFacts,
    factsError,
    retryFacts,
    flyTo,
    selectTownFromMap,
    selectTownFromSearch,
    clearSelection,
    openTown,
  } = useChartSelection(viewerIdentity, towns);
  useRegisterChartSearch(selectTownFromSearch);

  useEffect(() => {
    if (!isSuperAdmin && includeHidden) setIncludeHidden(false);
  }, [isSuperAdmin, includeHidden, setIncludeHidden]);

  const { curationBusy, setAddTarget, handleSetHidden, handleSetWebsite, curationDialog } = useTownCuration({
    includeHidden,
    clearSelection,
    refreshTowns,
    onActivated: (slug) => navigate(`/console/authorities/${slug}`),
  });

  const canManage = Boolean(
    selectedTown?.slug &&
      (isSuperAdmin ||
        memberships?.municipalities.some((m) => m.slug === selectedTown.slug && m.role === "admin")),
  );

  const fit = useMemo(() => activityBounds(towns, memberships?.municipalities ?? []), [towns, memberships]);

  const slot = useFrameMap({
    identity: loading ? undefined : viewerIdentity,
    brand: "#0f172a",
    layers: "none",
    start: NEW_ENGLAND,
    fit,
    label: "Map of the towns of New England",
    baseStyle: "chart",
    showTownMarks: true,
    selectedTown: selectedTownId,
    onSelectTown: selectTownFromMap,
    flyTo,
  });

  const hasHost = useHasPersistentHost();
  const consoleOpen = useConsoleOpen();

  return (
    <div className="pointer-events-none" style={{ position: "absolute", inset: 0, overflow: "hidden" }}>
      <div ref={slot} style={{ position: "absolute", inset: 0, pointerEvents: hasHost ? "none" : "auto" }} />
      {!consoleOpen && (
        <ChartControls
          failed={failed}
          bottomLeftSlot={
            isSuperAdmin ? (
              <button
                type="button"
                aria-pressed={includeHidden}
                onClick={() => {
                  const next = !includeHidden;
                  if (!next && selectedTown?.hidden) clearSelection();
                  setIncludeHidden(next);
                }}
                className={`pointer-events-auto min-h-11 items-center rounded-full px-4 text-sm font-medium transition-colors focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[#C8197C] ${
                  selectedTown ? "hidden md:inline-flex" : "inline-flex"
                } ${
                  includeHidden
                    ? "bg-[#0D1B1E] text-white shadow-md hover:bg-[#0D1B1E]/90"
                    : "tideline-glass-place text-[#0D1B1E] hover:text-[#A8146A]"
                }`}
              >
                Show hidden towns
              </button>
            ) : undefined
          }
        />
      )}
      {selectedTown && !consoleOpen && (
        <TownSheet
          town={selectedTown}
          harborData={harborData}
          loadingHarbor={loadingHarbor}
          publicFacts={publicFacts}
          loadingFacts={loadingFacts}
          factsError={factsError}
          onRetryFacts={retryFacts}
          onClose={clearSelection}
          onShowMoorings={openTown}
          canManage={canManage}
          superAdmin={isSuperAdmin}
          curationBusy={curationBusy}
          onAddToPierKeeper={(town) => {
            if (selectedFeature) setAddTarget({ feature: selectedFeature, town });
          }}
          onSetHidden={(town, hidden) => {
            void handleSetHidden(town, hidden);
          }}
          onSetWebsite={handleSetWebsite}
        />
      )}
      {curationDialog}
    </div>
  );
}
