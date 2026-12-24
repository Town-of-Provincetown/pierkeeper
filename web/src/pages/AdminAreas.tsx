import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useChartRecords, useHasChartRecords, type ChartRecordSet } from "../nav/chartRecords";
import { Link } from "react-router";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { serverMessage } from "../lib/apiCall";
import { depthUnitOf, formatDepth } from "../lib/depthUnits";
import {
  DirectoryRequestError,
  useAbortableDirectoryFetch,
  useIndexUrlState,
  type IndexUrlConfig,
} from "../lib/indexUrlState";
import { HarborMap } from "../map/HarborMap";
import { useMapData, type MapData } from "../map/useMapData";
import { useTenant } from "../tenant/TenantThemeProvider";
import { IndexPage, type IndexPageView } from "../ui/IndexPage";
import { DisplayModeSwitch } from "../ui/DisplayModeSwitch";
import type { SortableTableColumn } from "../ui/SortableTable";
import {
  buildDefaultColumnPreferences,
  readColumnPreferences,
  readDensityPreference,
  readServerTablePreferences,
  resetServerTablePreference,
  saveServerTablePreference,
  type ColumnPreferenceDescriptor,
  type TableColumnPreferences,
  type TableDensity,
  type TablePreferencePayload,
} from "../ui/tablePreferences";
import { usePageTitle } from "../usePageTitle";

type AreasDirectoryItem = components["schemas"]["AreasDirectoryItem"];
type AreasDirectoryPage = components["schemas"]["AreasDirectoryPage"];
type AreasDirectoryMapResponse = components["schemas"]["AreasDirectoryMapResponse"];
type AreaDirectoryKind = components["schemas"]["AreaDirectoryKind"];
type AreaDirectoryWaitlistFilter = components["schemas"]["AreaDirectoryWaitlistFilter"];
type AreaDirectoryGeometryFilter = components["schemas"]["AreaDirectoryGeometryFilter"];

type ViewKey = "all" | "mooring_fields" | "restricted" | "archived";
type SortKey = "area" | "kind" | "moorings" | "waiting";
type FilterKey = "kind" | "waitlist" | "geometry";

const AREAS_LIST_KEY = "areas";
const PAGE_SIZE = 25;
const MAP_CAP = 1000;

const KIND_VALUES = [
  "mooring_field",
  "restricted_area",
] as const satisfies readonly AreaDirectoryKind[];

const WAITLIST_VALUES = [
  "open",
  "closed",
] as const satisfies readonly AreaDirectoryWaitlistFilter[];

const GEOMETRY_VALUES = [
  "has_geometry",
  "missing",
] as const satisfies readonly AreaDirectoryGeometryFilter[];

const AREAS_COLUMN_DESCRIPTORS: readonly ColumnPreferenceDescriptor[] = [
  { key: "area", locked: true, defaultVisible: true },
  { key: "kind", locked: false, defaultVisible: true },
  { key: "moorings", locked: false, defaultVisible: true },
  { key: "waiting", locked: false, defaultVisible: true },
  { key: "rules", locked: false, defaultVisible: true },
  { key: "depthRange", locked: false, defaultVisible: false },
  { key: "notices", locked: false, defaultVisible: false },
  { key: "geometry", locked: false, defaultVisible: false },
  { key: "actions", locked: false, defaultVisible: true },
];

const AREAS_URL_CONFIG: IndexUrlConfig<ViewKey, SortKey, FilterKey> = {
  views: ["all", "mooring_fields", "restricted", "archived"],
  defaultView: "all",
  sorts: {
    area: { defaultDir: "asc" },
    kind: { defaultDir: "asc" },
    moorings: { defaultDir: "desc" },
    waiting: { defaultDir: "desc" },
  },
  defaultSort: "area",
  defaultDir: "asc",
  scopeParam: "mode",
  scopes: ["list", "map"],
  defaultScope: "list",
  filters: {
    kind: { values: KIND_VALUES },
    waitlist: { values: WAITLIST_VALUES },
    geometry: { values: GEOMETRY_VALUES },
  },
};

function singleFilter(value: string | readonly string[] | undefined): string {
  return Array.isArray(value) ? (value[0] ?? "") : typeof value === "string" ? value : "";
}

function backendSortFor(key: SortKey): string {
  return key === "area" ? "name" : key;
}

function kindLabel(kind: AreaDirectoryKind): string {
  return kind === "mooring_field" ? "Mooring field" : "Restricted area";
}

function formatAreaSize(areaSqM: number): string {
  const acres = areaSqM / 4046.8564224;
  if (acres >= 0.1) return `${acres.toFixed(1)} acres`;
  return `${Math.round(areaSqM).toLocaleString()} m²`;
}

function formatDepthRange(
  minDepthM: number | null | undefined,
  maxDepthM: number | null | undefined,
  unit: "ft" | "m",
): string {
  if (minDepthM == null || maxDepthM == null) return "—";
  const minText = formatDepth(minDepthM, unit);
  const maxText = formatDepth(maxDepthM, unit);
  return minText === maxText ? minText : `${minText} – ${maxText}`;
}

const DEFAULT_MAP_SETTINGS: MapData["settings"] = {
  defaultZoom: 14,
  defaultReservedRadiusM: 15,
  ownershipVisibility: "occupancy_only",
  mooringSwingAllowanceM: 5,
  depthSafetyMarginM: 1,
  depthUnit: "ft",
  hasDepthSurvey: false,
  hasSonarSurvey: false,
};

const EMPTY_FC: GeoJSON.FeatureCollection = { type: "FeatureCollection", features: [] };

function areaChartRecords(features: readonly GeoJSON.Feature[]): ChartRecordSet {
  return {
    kind: "area",
    noun: { one: "area", many: "areas" },
    indexRoute: "/console/areas",
    records: features.flatMap((f) => {
      const { id, kind, name } = (f.properties ?? {}) as Record<string, unknown>;
      if (typeof id !== "string" || !f.geometry) return [];
      return [
        {
          id,
          label: typeof name === "string" && name.trim() ? name.trim() : "Unnamed area",
          route: `/console/areas/${encodeURIComponent(String(kind))}/${encodeURIComponent(id)}`,
          places: [{ geometry: f.geometry }],
          detail: kind === "restricted_area" ? "Restricted area" : "Mooring field",
        },
      ];
    }),
  };
}

export default function AdminAreas() {
  usePageTitle("Fields & areas");

  const tenant = useTenant();
  const inConsole = useHasChartRecords();
  const urlState = useIndexUrlState<ViewKey, SortKey, FilterKey>(AREAS_URL_CONFIG);
  const mode = urlState.state.scope === "map" ? "map" : "list";
  const isMapMode = mode === "map";

  const { data: mapData } = useMapData();
  const depthUnit = depthUnitOf(mapData?.settings.depthUnit);

  const [serverPrefs, setServerPrefs] = useState<TablePreferencePayload | null>(null);
  const [prefsError, setPrefsError] = useState<string | null>(null);
  const prefSeq = useRef(0);
  const userEditedColumnsRef = useRef(false);
  const userEditedDensityRef = useRef(false);
  const currentColumnsRef = useRef<TableColumnPreferences>(
    readColumnPreferences(AREAS_LIST_KEY, AREAS_COLUMN_DESCRIPTORS),
  );
  const currentDensityRef = useRef<TableDensity>(
    readDensityPreference(AREAS_LIST_KEY, "comfortable"),
  );
  const latestPrefsRef = useRef<TablePreferencePayload | null>(null);

  const loadPreferences = useCallback(async () => {
    const seq = ++prefSeq.current;
    try {
      const items = await readServerTablePreferences();
      if (seq !== prefSeq.current) return;
      setPrefsError(null);
      const record = items.find((item) => item.listKey === AREAS_LIST_KEY);
      if (!record) return;
      const hydrated: TablePreferencePayload = {
        schemaVersion: record.schemaVersion,
        columns: record.columns,
        density: record.density,
        activeView: record.activeView,
        savedViews: record.savedViews,
      };
      if (!userEditedColumnsRef.current) {
        currentColumnsRef.current = record.columns;
      }
      if (!userEditedDensityRef.current) {
        currentDensityRef.current = record.density;
      }
      latestPrefsRef.current = hydrated;
      setServerPrefs(hydrated);
    } catch (e) {
      if (seq !== prefSeq.current) return;
      setPrefsError(e instanceof Error ? e.message : "Could not load table preferences.");
    }
  }, []);

  useEffect(() => {
    void loadPreferences();
  }, [loadPreferences]);

  function buildPreferencePayload(overrides?: {
    columns?: TableColumnPreferences;
    density?: TableDensity;
    activeView?: string;
  }): TablePreferencePayload {
    const base = latestPrefsRef.current;
    return {
      schemaVersion: 1,
      columns: overrides?.columns ?? currentColumnsRef.current,
      density: overrides?.density ?? currentDensityRef.current,
      activeView: overrides?.activeView ?? base?.activeView,
      savedViews: base?.savedViews,
    };
  }

  async function persistToolbarPreference(payload: TablePreferencePayload, seq = ++prefSeq.current) {
    try {
      const saved = await saveServerTablePreference(AREAS_LIST_KEY, payload);
      if (seq !== prefSeq.current) return;
      setPrefsError(null);
      const next: TablePreferencePayload = {
        schemaVersion: saved.schemaVersion,
        columns: saved.columns,
        density: saved.density,
        activeView: saved.activeView,
        savedViews: saved.savedViews,
      };
      latestPrefsRef.current = next;
      setServerPrefs(next);
    } catch (e) {
      if (seq !== prefSeq.current) return;
      setPrefsError(e instanceof Error ? e.message : "Could not save table preferences.");
    }
  }

  async function handleColumnsSave(nextColumns: TableColumnPreferences) {
    const seq = ++prefSeq.current;
    userEditedColumnsRef.current = true;
    currentColumnsRef.current = nextColumns;
    const payload = buildPreferencePayload({ columns: nextColumns });
    latestPrefsRef.current = payload;
    setServerPrefs(payload);
    const saved = await saveServerTablePreference(AREAS_LIST_KEY, payload);
    if (seq !== prefSeq.current) return;
    setPrefsError(null);
    latestPrefsRef.current = {
      schemaVersion: saved.schemaVersion,
      columns: saved.columns,
      density: saved.density,
      activeView: saved.activeView,
      savedViews: saved.savedViews,
    };
    setServerPrefs(latestPrefsRef.current);
  }

  async function handleColumnsReset() {
    const seq = ++prefSeq.current;
    userEditedColumnsRef.current = true;
    currentColumnsRef.current = buildDefaultColumnPreferences(AREAS_COLUMN_DESCRIPTORS);
    await resetServerTablePreference(AREAS_LIST_KEY);
    if (seq !== prefSeq.current) return;
    latestPrefsRef.current = null;
    setServerPrefs(null);
    setPrefsError(null);
  }

  function handleDensityChange(next: TableDensity) {
    const seq = ++prefSeq.current;
    userEditedDensityRef.current = true;
    currentDensityRef.current = next;
    const payload = buildPreferencePayload({ density: next });
    latestPrefsRef.current = payload;
    setServerPrefs(payload);
    void persistToolbarPreference(payload, seq);
  }

  const activeKind = singleFilter(urlState.state.filters.kind);
  const activeWaitlist = singleFilter(urlState.state.filters.waitlist);
  const activeGeometry = singleFilter(urlState.state.filters.geometry);

  const listQueryParams = useMemo(
    () => ({
      page: urlState.state.page,
      pageSize: PAGE_SIZE,
      q: urlState.state.q,
      view: urlState.state.view,
      sort: backendSortFor(urlState.state.sort),
      dir: urlState.state.dir,
      kind: activeKind,
      waitlist: activeWaitlist,
      geometry: activeGeometry,
    }),
    [
      urlState.state.page,
      urlState.state.q,
      urlState.state.view,
      urlState.state.sort,
      urlState.state.dir,
      activeKind,
      activeWaitlist,
      activeGeometry,
    ],
  );

  const mapQueryParams = useMemo(
    () => ({
      q: urlState.state.q,
      view: urlState.state.view,
      kind: activeKind,
      waitlist: activeWaitlist,
      geometry: activeGeometry,
      cap: MAP_CAP,
    }),
    [
      urlState.state.q,
      urlState.state.view,
      activeKind,
      activeWaitlist,
      activeGeometry,
    ],
  );

  const fetchDirectory = useCallback(
    async (params: typeof listQueryParams, signal: AbortSignal): Promise<AreasDirectoryPage> => {
      const res = await api.GET("/admin/areas/directory", {
        params: {
          query: {
            page: params.page,
            pageSize: params.pageSize,
            q: params.q || undefined,
            view: params.view,
            sort: params.sort,
            dir: params.dir,
            kind: (params.kind as AreaDirectoryKind | undefined) || undefined,
            waitlist: (params.waitlist as AreaDirectoryWaitlistFilter | undefined) || undefined,
            geometry: (params.geometry as AreaDirectoryGeometryFilter | undefined) || undefined,
          },
        },
        signal,
      });
      if (!res.response.ok || !res.data) {
        throw new DirectoryRequestError(
          serverMessage(res.error) ?? "Could not load areas directory.",
          res.response.status,
        );
      }
      return res.data;
    },
    [],
  );

  const fetchMapDirectory = useCallback(
    async (
      params: typeof mapQueryParams,
      signal: AbortSignal,
    ): Promise<AreasDirectoryMapResponse> => {
      const res = await api.GET("/admin/areas/directory/map", {
        params: {
          query: {
            q: params.q || undefined,
            view: params.view,
            kind: (params.kind as AreaDirectoryKind | undefined) || undefined,
            waitlist: (params.waitlist as AreaDirectoryWaitlistFilter | undefined) || undefined,
            geometry: (params.geometry as AreaDirectoryGeometryFilter | undefined) || undefined,
            cap: params.cap,
          },
        },
        signal,
      });
      if (!res.response.ok || !res.data) {
        throw new DirectoryRequestError(
          serverMessage(res.error) ?? "Could not load filtered areas map.",
          res.response.status,
        );
      }
      return res.data;
    },
    [],
  );

  const { data, loading, error, forbidden, retry } = useAbortableDirectoryFetch(
    fetchDirectory,
    listQueryParams,
  );

  const {
    data: mapDirectoryData,
    loading: mapLoading,
    error: mapError,
    forbidden: mapForbidden,
    retry: retryMap,
  } = useAbortableDirectoryFetch(fetchMapDirectory, mapQueryParams, {
    enabled: isMapMode || inConsole,
  });

  // The chart shows every area that matches, on all pages of the list.
  useChartRecords(mapDirectoryData ? areaChartRecords(mapDirectoryData.features as unknown as GeoJSON.Feature[]) : null);

  const views: readonly IndexPageView<ViewKey>[] = useMemo(() => {
    const counts = data?.meta?.viewCounts;
    return [
      { key: "all", label: "All", count: counts?.all },
      { key: "mooring_fields", label: "Mooring fields", count: counts?.mooring_fields },
      { key: "restricted", label: "Restricted", count: counts?.restricted },
      { key: "archived", label: "Archived", count: counts?.archived },
    ];
  }, [data?.meta?.viewCounts]);

  const columns: readonly SortableTableColumn<AreasDirectoryItem>[] = useMemo(
    () => [
      {
        key: "area",
        label: "Area",
        locked: true,
        sortable: true,
        render: (a) => (
          <div className="min-w-0 space-y-0.5">
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="font-medium text-tideline-abyss truncate">
                {a.name.trim() || "Unnamed area"}
              </span>
              {!a.hasGeometry && (
                <span className="inline-flex items-center rounded-full border border-amber-300 bg-amber-50 px-2 py-0.5 text-xs font-medium text-amber-900">
                  No geometry
                </span>
              )}
              {a.archived && (
                <span className="inline-flex items-center rounded-full border border-tideline-line bg-tideline-mist px-2 py-0.5 text-xs font-medium text-tideline-slate">
                  Archived
                </span>
              )}
            </div>
            {a.harborName && (
              <div className="text-xs text-tideline-slate truncate">{a.harborName}</div>
            )}
          </div>
        ),
      },
      {
        key: "kind",
        label: "Kind",
        sortable: true,
        render: (a) => (
          <span
            className={[
              "inline-flex items-center rounded-full border px-2 py-0.5 text-xs font-medium",
              a.kind === "mooring_field"
                ? "border-emerald-200 bg-emerald-50 text-emerald-900"
                : "border-rose-200 bg-rose-50 text-rose-900",
            ].join(" ")}
          >
            {kindLabel(a.kind)}
          </span>
        ),
      },
      {
        key: "moorings",
        label: "Moorings",
        sortable: true,
        align: "right",
        render: (a) =>
          a.kind === "mooring_field" && a.hasGeometry && a.mooringCount != null ? (
            <div className="text-right">
              <div className="font-medium text-tideline-abyss tideline-tabular">
                {a.mooringCount}
              </div>
              <div className="text-xs text-tideline-slate tideline-tabular">
                {a.assignedMooringCount ?? 0} assigned · {a.availableMooringCount ?? 0} available
              </div>
            </div>
          ) : (
            <span className="text-tideline-slate">—</span>
          ),
      },
      {
        key: "waiting",
        label: "Waiting",
        sortable: true,
        align: "right",
        render: (a) =>
          a.kind === "mooring_field" && a.waitingCount != null ? (
            <div className="flex flex-col items-end gap-0.5">
              <span className="font-medium text-tideline-abyss tideline-tabular">
                {a.waitingCount}
              </span>
              <span
                className={[
                  "inline-flex items-center rounded-full border px-1.5 py-0.5 text-[11px] font-medium",
                  a.waitlistOpen
                    ? "border-emerald-200 bg-emerald-50 text-emerald-900"
                    : "border-tideline-line bg-tideline-mist text-tideline-slate",
                ].join(" ")}
              >
                {a.waitlistOpen ? "Open" : "Closed"}
              </span>
            </div>
          ) : (
            <span className="text-tideline-slate">—</span>
          ),
      },
      {
        key: "rules",
        label: "Rules",
        sortable: false,
        render: () => <span className="text-tideline-slate">—</span>,
      },
      {
        key: "depthRange",
        label: "Depth range",
        sortable: false,
        defaultVisible: false,
        align: "right",
        render: (a) => (
          <span className="tideline-tabular text-tideline-slate">
            {formatDepthRange(a.minDepthM, a.maxDepthM, depthUnit)}
          </span>
        ),
      },
      {
        key: "notices",
        label: "Notices",
        sortable: false,
        defaultVisible: false,
        render: () => <span className="text-tideline-slate">—</span>,
      },
      {
        key: "geometry",
        label: "Geometry",
        sortable: false,
        defaultVisible: false,
        render: (a) =>
          a.hasGeometry && a.areaSqM != null ? (
            <span className="tideline-tabular text-sm text-tideline-slate">
              {formatAreaSize(a.areaSqM)}
            </span>
          ) : (
            <span className="text-xs font-medium text-amber-800">Missing geometry</span>
          ),
      },
      {
        key: "actions",
        label: "Editor",
        sortable: false,
        render: () => (
          <Link
            to="/console/harbor"
            className="text-xs font-medium text-tideline-abyss hover:text-tideline-magenta hover:underline"
          >
            Edit in Harbor settings
          </Link>
        ),
      },
    ],
    [depthUnit],
  );

  const filterControls = (
    <div className="flex flex-wrap items-center gap-2">
      <label>
        <span className="sr-only">Kind filter</span>
        <select
          aria-label="Kind filter"
          value={activeKind}
          onChange={(e) => urlState.setFilter("kind", e.target.value || null)}
          className="min-h-11 rounded-lg border border-tideline-line bg-tideline-paper px-2.5 py-1.5 text-sm text-tideline-abyss"
        >
          <option value="">All kinds</option>
          <option value="mooring_field">Mooring fields</option>
          <option value="restricted_area">Restricted areas</option>
        </select>
      </label>

      <label>
        <span className="sr-only">Waitlist filter</span>
        <select
          aria-label="Waitlist filter"
          value={activeWaitlist}
          onChange={(e) => urlState.setFilter("waitlist", e.target.value || null)}
          className="min-h-11 rounded-lg border border-tideline-line bg-tideline-paper px-2.5 py-1.5 text-sm text-tideline-abyss"
        >
          <option value="">All waitlists</option>
          <option value="open">Waitlist open</option>
          <option value="closed">Waitlist closed</option>
        </select>
      </label>

      <label>
        <span className="sr-only">Geometry filter</span>
        <select
          aria-label="Geometry filter"
          value={activeGeometry}
          onChange={(e) => urlState.setFilter("geometry", e.target.value || null)}
          className="min-h-11 rounded-lg border border-tideline-line bg-tideline-paper px-2.5 py-1.5 text-sm text-tideline-abyss"
        >
          <option value="">All geometry</option>
          <option value="has_geometry">Has geometry</option>
          <option value="missing">Missing geometry</option>
        </select>
      </label>
    </div>
  );

  const filteredMapData: MapData | null = useMemo(() => {
    if (!isMapMode || !mapDirectoryData) return null;
    const base: MapData = mapData ?? {
      settings: DEFAULT_MAP_SETTINGS,
      harbors: EMPTY_FC,
      approvedWaters: null,
      restrictedAreas: EMPTY_FC,
      moorings: EMPTY_FC,
      mooringFields: EMPTY_FC,
      eelgrass: EMPTY_FC,
      mooringBlocks: EMPTY_FC,
      structures: EMPTY_FC,
      patons: EMPTY_FC,
      permitAreas: [],
      waitlistCount: 0,
    };
    const mooringFieldFeatures: GeoJSON.Feature[] = [];
    const restrictedFeatures: GeoJSON.Feature[] = [];
    for (const rawFeature of mapDirectoryData.features) {
      const feature = rawFeature as unknown as GeoJSON.Feature;
      const featureKind = (feature.properties as Record<string, unknown> | null)?.kind;
      if (featureKind === "mooring_field") {
        mooringFieldFeatures.push(feature);
      } else if (featureKind === "restricted_area") {
        restrictedFeatures.push(feature);
      }
    }
    return {
      ...base,
      mooringFields: {
        type: "FeatureCollection",
        features: mooringFieldFeatures,
      },
      restrictedAreas: {
        type: "FeatureCollection",
        features: restrictedFeatures,
      },
    };
  }, [isMapMode, mapDirectoryData, mapData]);

  const modeToggle = (
    <DisplayModeSwitch
      mode={mode}
      onChange={(next) => urlState.setScope(next)}
      options={[
        { value: "list", label: "List" },
        { value: "map", label: "Map" },
      ]}
    />
  );

  const mapSection = isMapMode ? (
    <section aria-label="Filtered areas map panel" className="space-y-3">
      {mapLoading && !mapDirectoryData && (
        <div className="rounded-xl border border-tideline-line bg-tideline-paper p-6 text-sm text-tideline-slate">
          Loading areas on map…
        </div>
      )}
      {mapError && !mapLoading && (
        <div
          role="alert"
          className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-rose-200 bg-rose-50 px-4 py-3 text-sm text-rose-900"
        >
          <span>{mapError}</span>
          <button
            type="button"
            onClick={retryMap}
            className="min-h-10 rounded-lg border border-rose-300 bg-white px-3 py-1.5 text-sm font-medium text-rose-900 hover:bg-rose-100"
          >
            Retry map
          </button>
        </div>
      )}
      {mapDirectoryData?.truncated && (
        <div
          role="status"
          className="rounded-xl border border-amber-200 bg-amber-50 px-4 py-3 text-sm text-amber-900"
        >
          Showing {mapDirectoryData.features.length} of {mapDirectoryData.mappedTotal} mapped areas
          (cap {mapDirectoryData.cap}). Narrow your filters to show every area on the map.
        </div>
      )}
      {mapDirectoryData && mapDirectoryData.missingGeometryCount > 0 && (
        <div
          role="status"
          className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-amber-200 bg-amber-50 px-4 py-3 text-sm text-amber-900"
        >
          <span>
            {mapDirectoryData.missingGeometryCount}{" "}
            {mapDirectoryData.missingGeometryCount === 1
              ? "matching area has no map geometry."
              : "matching areas have no map geometry."}{" "}
            Draw boundaries in Harbor settings.
          </span>
          <Link
            to="/console/harbor"
            className="font-medium underline hover:text-tideline-magenta"
          >
            Edit in Harbor settings
          </Link>
        </div>
      )}
      {mapDirectoryData && mapDirectoryData.features.length === 0 && !mapLoading && !mapError && (
        <div
          role="status"
          className="rounded-xl border border-tideline-line bg-tideline-paper px-4 py-3 text-sm text-tideline-slate"
        >
          No mapped areas match the active filters.
        </div>
      )}
      {filteredMapData && (
        <div className="overflow-hidden rounded-xl border border-tideline-line bg-tideline-paper">
          <HarborMap
            size="panel"
            height={560}
            admin
            brand={tenant?.theme?.primaryColor ?? "#0f766e"}
            data={filteredMapData}
            label="Filtered areas map"
          />
        </div>
      )}
    </section>
  ) : undefined;

  return (
    <IndexPage<AreasDirectoryItem, ViewKey>
      title="Fields & areas"
      pageTitle={false}
      subtitle="Mooring fields, restricted areas, mooring counts, and field waitlists."
      storageKey={AREAS_LIST_KEY}
      primaryAction={{ label: "Edit in Harbor settings", to: "/console/harbor" }}
      headerActions={modeToggle}
      aboveTable={mapSection}
      hideTable={isMapMode}
      items={data?.items ?? []}
      meta={data?.meta ?? null}
      columns={columns}
      getRowId={(a) => `${a.kind}:${a.id}`}
      getRowLabel={(a) => a.name.trim() || "Unnamed area"}
      getRowHref={(a) =>
        urlState.getDetailHref(`/console/areas/${encodeURIComponent(a.kind)}/${encodeURIComponent(a.id)}`)
      }
      views={views}
      activeView={urlState.state.view}
      onViewChange={(view) => urlState.setView(view)}
      searchValue={urlState.state.q}
      onSearchChange={(q) => urlState.setQuery(q)}
      searchLabel="Search by area name or harbor"
      searchPlaceholder="Search by area name or harbor"
      filters={filterControls}
      sort={{
        key: urlState.state.sort,
        direction: urlState.state.dir,
      }}
      onSortChange={(next) =>
        urlState.setSort({
          key: next.key as SortKey,
          direction: next.direction,
        })
      }
      onPageChange={(page) => urlState.setPage(page)}
      loading={loading}
      error={error}
      onRetry={retry}
      forbidden={forbidden || mapForbidden}
      emptyMessage={urlState.state.q ? "No fields or areas match." : "No fields or areas."}
      serverPreferences={serverPrefs}
      preferencesError={prefsError}
      onRetryPreferences={loadPreferences}
      onColumnsSave={handleColumnsSave}
      onColumnsReset={handleColumnsReset}
      onDensityChange={handleDensityChange}
      renderPhoneCard={(a) => (
        <div className="rounded-xl border border-tideline-line bg-tideline-paper p-3.5 space-y-2">
          <div className="flex items-start justify-between gap-2">
            <div className="min-w-0">
              <Link
                to={urlState.getDetailHref(
                  `/console/areas/${encodeURIComponent(a.kind)}/${encodeURIComponent(a.id)}`,
                )}
                className="inline-flex min-h-11 items-center font-semibold text-tideline-abyss hover:text-tideline-magenta truncate"
              >
                {a.name.trim() || "Unnamed area"}
              </Link>
              {a.harborName && (
                <div className="text-xs text-tideline-slate truncate">{a.harborName}</div>
              )}
            </div>
            <span
              className={[
                "inline-flex items-center rounded-full border px-2 py-0.5 text-xs font-medium shrink-0",
                a.kind === "mooring_field"
                  ? "border-emerald-200 bg-emerald-50 text-emerald-900"
                  : "border-rose-200 bg-rose-50 text-rose-900",
              ].join(" ")}
            >
              {kindLabel(a.kind)}
            </span>
          </div>

          <div className="flex flex-wrap items-center gap-2 text-xs">
            {!a.hasGeometry && (
              <span className="inline-flex items-center rounded-full border border-amber-300 bg-amber-50 px-2 py-0.5 font-medium text-amber-900">
                No geometry
              </span>
            )}
            {a.archived && (
              <span className="inline-flex items-center rounded-full border border-tideline-line bg-tideline-mist px-2 py-0.5 font-medium text-tideline-slate">
                Archived
              </span>
            )}
          </div>

          <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-tideline-slate">
            <span className="tideline-tabular">
              Moorings:{" "}
              {a.kind === "mooring_field" && a.hasGeometry && a.mooringCount != null
                ? `${a.mooringCount} (${a.assignedMooringCount ?? 0} assigned)`
                : "—"}
            </span>
            <span className="tideline-tabular">
              Waiting:{" "}
              {a.kind === "mooring_field" && a.waitingCount != null
                ? `${a.waitingCount} (${a.waitlistOpen ? "Open" : "Closed"})`
                : "—"}
            </span>
          </div>

          <div className="border-t border-tideline-line pt-2">
            <Link
              to="/console/harbor"
              className="inline-flex min-h-11 items-center text-xs font-medium text-tideline-abyss hover:text-tideline-magenta hover:underline"
            >
              Edit in Harbor settings
            </Link>
          </div>
        </div>
      )}
    />
  );
}
