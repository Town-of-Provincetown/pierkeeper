import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { createBulkSelectionHandoff, useBulkDirectorySelection } from "../lib/bulkSelection";
import type { InspectionMeta } from "../moorings/BulkInspectionsPage";
import { useContextSlug } from "../tenant/context";
import { Link, useNavigate } from "react-router";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { serverMessage } from "../lib/apiCall";
import { depthUnitOf, formatDepth } from "../lib/depthUnits";
import { formatDay } from "../lib/format";
import {
  DirectoryRequestError,
  useAbortableDirectoryFetch,
  useIndexUrlState,
  type IndexUrlConfig,
} from "../lib/indexUrlState";
import { HarborMap } from "../map/HarborMap";
import {
  MOORING_PHYSICAL_STATE_LABELS,
  MOORING_STATUS_LABELS,
  mooringPhysicalStateLabel,
} from "../map/featureStyles";
import { useMapData, type MapData } from "../map/useMapData";
import { useTenant } from "../tenant/TenantThemeProvider";
import { StateGlyph, stateForDomainStatus, type TidelineState } from "../tideline/StateGlyph";
import { IndexPage, type IndexPageView } from "../ui/IndexPage";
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

type MooringsDirectoryItem = components["schemas"]["MooringsDirectoryItem"];
type MooringsDirectoryPage = components["schemas"]["MooringsDirectoryPage"];
type MooringsDirectoryMapResponse = components["schemas"]["MooringsDirectoryMapResponse"];
type MooringsDirectoryInspectionState = components["schemas"]["MooringsDirectoryInspectionState"];
type MooringTenureState = components["schemas"]["MooringTenureState"];
type MooringPhysicalState = components["schemas"]["MooringPhysicalState"];

type ViewKey = "all" | "assigned" | "available" | "inspection_due" | "off_position";
type SortKey = "mooring" | "holder" | "vessel" | "nextInspection" | "depth" | "ratedCapacity";
type FilterKey = "field" | "useClass" | "status" | "physicalState" | "inspection";

const MOORINGS_LIST_KEY = "moorings";
const PAGE_SIZE = 25;
const MAP_CAP = 1000;
const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

const TENURE_STATUS_VALUES = [
  "available",
  "applied_for",
  "assigned",
  "inactive",
  "expired_reserved",
  "expired",
  "removed",
  "derelict",
] as const satisfies readonly MooringTenureState[];

const PHYSICAL_STATE_VALUES = [
  "unknown",
  "planned",
  "set_in_service",
  "out_of_water",
  "damaged",
  "derelict",
  "removed",
] as const satisfies readonly MooringPhysicalState[];

const INSPECTION_STATE_VALUES = [
  "due",
  "overdue",
  "passed",
  "needs_work",
  "failed",
  "uninspected",
] as const satisfies readonly MooringsDirectoryInspectionState[];

const MOORING_COLUMN_DESCRIPTORS: readonly ColumnPreferenceDescriptor[] = [
  { key: "mooring", locked: true, defaultVisible: true },
  { key: "holder", locked: false, defaultVisible: true },
  { key: "vessel", locked: false, defaultVisible: true },
  { key: "useClass", locked: false, defaultVisible: true },
  { key: "nextInspection", locked: false, defaultVisible: true },
  { key: "status", locked: false, defaultVisible: true },
  { key: "depth", locked: false, defaultVisible: false },
  { key: "ratedCapacity", locked: false, defaultVisible: false },
  { key: "anchor", locked: false, defaultVisible: false },
];

const MOORINGS_URL_CONFIG: IndexUrlConfig<ViewKey, SortKey, FilterKey> = {
  views: ["all", "assigned", "available", "inspection_due", "off_position"],
  defaultView: "all",
  sorts: {
    mooring: { defaultDir: "asc" },
    holder: { defaultDir: "asc" },
    vessel: { defaultDir: "asc" },
    nextInspection: { defaultDir: "asc" },
    depth: { defaultDir: "desc" },
    ratedCapacity: { defaultDir: "desc" },
  },
  defaultSort: "mooring",
  defaultDir: "asc",
  scopeParam: "mode",
  scopes: ["list", "map"],
  defaultScope: "list",
  filters: {
    field: {
      normalize: (raw) => {
        const trimmed = raw.trim();
        if (trimmed === "outside" || UUID_RE.test(trimmed)) return trimmed;
        return null;
      },
    },
    useClass: {
      normalize: (raw) => {
        const trimmed = raw.trim();
        if (!trimmed || trimmed.length > 120) return null;
        return trimmed;
      },
    },
    status: { values: TENURE_STATUS_VALUES },
    physicalState: { values: PHYSICAL_STATE_VALUES },
    inspection: { values: INSPECTION_STATE_VALUES },
  },
};

function singleFilter(value: string | readonly string[] | undefined): string {
  return Array.isArray(value) ? (value[0] ?? "") : typeof value === "string" ? value : "";
}

function backendSortFor(key: SortKey): string {
  return key === "mooring" ? "label" : key;
}

function inspectionDisplay(
  item: Pick<MooringsDirectoryItem, "inspectionState" | "nextInspectionDueAt">,
): { state: TidelineState; label: string; dueText: string } {
  const dueText = item.nextInspectionDueAt ? formatDay(item.nextInspectionDueAt.slice(0, 10)) : "—";
  switch (item.inspectionState) {
    case "passed":
      return { state: "held", label: "Passed", dueText };
    case "due":
      return { state: "lapses_soon", label: "Due", dueText };
    case "needs_work":
      return { state: "asked_for", label: "Needs work", dueText };
    case "overdue":
      return { state: "lapses_soon", label: "Overdue", dueText };
    case "failed":
      return { state: "lapses_soon", label: "Failed", dueText };
    case "uninspected":
    default:
      return { state: "open", label: "Uninspected", dueText: "—" };
  }
}

function tenureLabel(status: MooringTenureState): string {
  return MOORING_STATUS_LABELS[status] ?? status;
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

export default function AdminMoorings() {
  usePageTitle("Moorings");

  const tenant = useTenant();
  const slug = useContextSlug();
  const navigate = useNavigate();
  const selection = useBulkDirectorySelection<InspectionMeta>("moorings");
  const urlState = useIndexUrlState<ViewKey, SortKey, FilterKey>(MOORINGS_URL_CONFIG);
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
    readColumnPreferences(MOORINGS_LIST_KEY, MOORING_COLUMN_DESCRIPTORS),
  );
  const currentDensityRef = useRef<TableDensity>(
    readDensityPreference(MOORINGS_LIST_KEY, "comfortable"),
  );
  const latestPrefsRef = useRef<TablePreferencePayload | null>(null);

  const loadPreferences = useCallback(async () => {
    const seq = ++prefSeq.current;
    try {
      const items = await readServerTablePreferences();
      if (seq !== prefSeq.current) return;
      setPrefsError(null);
      const record = items.find((item) => item.listKey === MOORINGS_LIST_KEY);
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
      const saved = await saveServerTablePreference(MOORINGS_LIST_KEY, payload);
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
    const saved = await saveServerTablePreference(MOORINGS_LIST_KEY, payload);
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
    currentColumnsRef.current = buildDefaultColumnPreferences(MOORING_COLUMN_DESCRIPTORS);
    await resetServerTablePreference(MOORINGS_LIST_KEY);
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

  const activeField = singleFilter(urlState.state.filters.field);
  const activeUseClass = singleFilter(urlState.state.filters.useClass);
  const activeStatus = singleFilter(urlState.state.filters.status);
  const activePhysicalState = singleFilter(urlState.state.filters.physicalState);
  const activeInspection = singleFilter(urlState.state.filters.inspection);

  const listQueryParams = useMemo(
    () => ({
      page: urlState.state.page,
      pageSize: PAGE_SIZE,
      q: urlState.state.q,
      view: urlState.state.view,
      sort: backendSortFor(urlState.state.sort),
      dir: urlState.state.dir,
      field: activeField,
      useClass: activeUseClass,
      status: activeStatus,
      physicalState: activePhysicalState,
      inspection: activeInspection,
    }),
    [
      urlState.state.page,
      urlState.state.q,
      urlState.state.view,
      urlState.state.sort,
      urlState.state.dir,
      activeField,
      activeUseClass,
      activeStatus,
      activePhysicalState,
      activeInspection,
    ],
  );

  const mapQueryParams = useMemo(
    () => ({
      q: urlState.state.q,
      view: urlState.state.view,
      field: activeField,
      useClass: activeUseClass,
      status: activeStatus,
      physicalState: activePhysicalState,
      inspection: activeInspection,
      cap: MAP_CAP,
    }),
    [
      urlState.state.q,
      urlState.state.view,
      activeField,
      activeUseClass,
      activeStatus,
      activePhysicalState,
      activeInspection,
    ],
  );

  const fetchDirectory = useCallback(
    async (params: typeof listQueryParams, signal: AbortSignal): Promise<MooringsDirectoryPage> => {
      const res = await api.GET("/admin/moorings/directory", {
        params: {
          query: {
            page: params.page,
            pageSize: params.pageSize,
            q: params.q || undefined,
            view: params.view,
            sort: params.sort,
            dir: params.dir,
            field: params.field || undefined,
            useClass: params.useClass || undefined,
            status: (params.status as MooringTenureState | undefined) || undefined,
            physicalState: (params.physicalState as MooringPhysicalState | undefined) || undefined,
            inspection:
              (params.inspection as MooringsDirectoryInspectionState | undefined) || undefined,
          },
        },
        signal,
      });
      if (!res.response.ok || !res.data) {
        throw new DirectoryRequestError(
          serverMessage(res.error) ?? "Could not load moorings directory.",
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
    ): Promise<MooringsDirectoryMapResponse> => {
      const res = await api.GET("/admin/moorings/directory/map", {
        params: {
          query: {
            q: params.q || undefined,
            view: params.view,
            field: params.field || undefined,
            useClass: params.useClass || undefined,
            status: (params.status as MooringTenureState | undefined) || undefined,
            physicalState: (params.physicalState as MooringPhysicalState | undefined) || undefined,
            inspection:
              (params.inspection as MooringsDirectoryInspectionState | undefined) || undefined,
            cap: params.cap,
          },
        },
        signal,
      });
      if (!res.response.ok || !res.data) {
        throw new DirectoryRequestError(
          serverMessage(res.error) ?? "Could not load filtered moorings map.",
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
    enabled: isMapMode,
  });

  const fieldOptions = useMemo(() => {
    const fc = mapData?.mooringFields as GeoJSON.FeatureCollection | undefined;
    const rows: { id: string; name: string }[] = [];
    for (const f of fc?.features ?? []) {
      const id = typeof f.properties?.id === "string" ? f.properties.id.trim() : "";
      const name = typeof f.properties?.name === "string" ? f.properties.name.trim() : "";
      if (id && name) rows.push({ id, name });
    }
    rows.sort((a, b) => a.name.localeCompare(b.name));
    return rows;
  }, [mapData]);

  const useClassOptions = useMemo(() => {
    const set = new Set<string>(data?.useClasses ?? []);
    if (activeUseClass && activeUseClass !== "unknown") {
      set.add(activeUseClass);
    }
    return [...set].sort((a, b) => a.localeCompare(b));
  }, [data?.useClasses, activeUseClass]);

  useEffect(() => {
    if (!data?.items) return;
    selection.rememberRows(data.items, (row) => row.id, ({
      id, label, fieldName, holderName, tenure, physicalState, inspectionState, nextInspectionDueAt,
    }) => ({ id, label, fieldName, holderName, tenure, physicalState, inspectionState, nextInspectionDueAt }));
  }, [data?.items, selection.rememberRows]);

  function logInspections(ids: readonly string[]) {
    const { locationState } = createBulkSelectionHandoff({
      tenantSlug: slug,
      directory: "moorings",
      action: "log_inspections",
      selectedRowIds: ids,
      metaByRowId: selection.getSelectedMeta(ids),
      returnTo: urlState.returnTo,
      fallbackReturnTo: "/console/moorings",
    });
    navigate("/console/moorings/log-inspections", { state: locationState });
  }

  const views: readonly IndexPageView<ViewKey>[] = useMemo(() => {
    const counts = data?.meta?.viewCounts;
    return [
      { key: "all", label: "All", count: counts?.all },
      { key: "assigned", label: "Assigned", count: counts?.assigned },
      { key: "available", label: "Available", count: counts?.available },
      { key: "inspection_due", label: "Inspection due", count: counts?.inspection_due },
      { key: "off_position", label: "Off position", count: counts?.off_position },
    ];
  }, [data?.meta?.viewCounts]);

  const columns: readonly SortableTableColumn<MooringsDirectoryItem>[] = useMemo(
    () => [
      {
        key: "mooring",
        label: "Mooring",
        locked: true,
        sortable: true,
        render: (m) => (
          <div className="min-w-0">
            <div className="font-medium text-tideline-abyss truncate">
              {m.label || "(unlabeled)"}
            </div>
            <div className="text-xs text-tideline-slate truncate">
              {m.fieldName || "Outside fields"}
            </div>
          </div>
        ),
      },
      {
        key: "holder",
        label: "Holder",
        sortable: true,
        render: (m) =>
          m.holderName ? (
            <div className="min-w-0">
              <div className="text-sm text-tideline-abyss truncate max-w-48">{m.holderName}</div>
              {m.holderEmail && (
                <div className="text-xs text-tideline-slate truncate max-w-48">
                  {m.holderEmail}
                </div>
              )}
            </div>
          ) : (
            <span className="text-tideline-slate">—</span>
          ),
      },
      {
        key: "vessel",
        label: "Vessel",
        sortable: true,
        render: (m) =>
          m.vesselName ? (
            <div className="min-w-0">
              <div className="text-sm text-tideline-abyss truncate max-w-44">{m.vesselName}</div>
              {m.vesselLoaFt != null && (
                <div className="text-xs text-tideline-slate tideline-tabular">
                  {m.vesselLoaFt} ft
                </div>
              )}
            </div>
          ) : (
            <span className="text-tideline-slate">—</span>
          ),
      },
      {
        key: "useClass",
        label: "Use class",
        sortable: false,
        render: (m) =>
          m.useClass ? (
            <span className="text-sm text-tideline-abyss">{m.useClass}</span>
          ) : (
            <span className="text-tideline-slate">—</span>
          ),
      },
      {
        key: "nextInspection",
        label: "Next inspection",
        sortable: true,
        render: (m) => {
          const insp = inspectionDisplay(m);
          return (
            <div className="space-y-0.5">
              <StateGlyph state={insp.state} label={insp.label} size="sm" />
              <div className="text-xs text-tideline-slate tideline-tabular">{insp.dueText}</div>
            </div>
          );
        },
      },
      {
        key: "status",
        label: "Status",
        sortable: false,
        render: (m) => {
          const physLabel = mooringPhysicalStateLabel(m.physicalState);
          return (
            <div className="space-y-1">
              <StateGlyph
                state={stateForDomainStatus(m.tenure) ?? "open"}
                label={tenureLabel(m.tenure)}
                size="sm"
              />
              {m.physicalState !== "unknown" && (
                <div className="text-xs text-tideline-slate">{physLabel}</div>
              )}
              {m.offPosition && (
                <span className="inline-flex items-center rounded-full bg-rose-100 px-2 py-0.5 text-xs font-medium text-tideline-magenta">
                  Off position
                </span>
              )}
            </div>
          );
        },
      },
      {
        key: "depth",
        label: "Depth at MLLW",
        sortable: true,
        defaultVisible: false,
        align: "right",
        render: (m) => (
          <span className="tideline-tabular">
            {m.depthMllwM != null ? formatDepth(m.depthMllwM, depthUnit) : "—"}
          </span>
        ),
      },
      {
        key: "ratedCapacity",
        label: "Rated to",
        sortable: true,
        defaultVisible: false,
        align: "right",
        render: (m) => (
          <span className="tideline-tabular">
            {m.ratedCapacityFt != null ? `${m.ratedCapacityFt} ft` : "—"}
          </span>
        ),
      },
      {
        key: "anchor",
        label: "Anchor",
        sortable: false,
        defaultVisible: false,
        render: (m) => (
          <span className="text-sm text-tideline-slate">{m.anchor?.trim() || "—"}</span>
        ),
      },
    ],
    [depthUnit],
  );

  const filterControls = (
    <div className="flex flex-wrap items-center gap-2">
      <label>
        <span className="sr-only">Field filter</span>
        <select
          aria-label="Field filter"
          value={activeField}
          onChange={(e) => urlState.setFilter("field", e.target.value || null)}
          className="min-h-11 rounded-lg border border-tideline-line bg-tideline-paper px-2.5 py-1.5 text-sm text-tideline-abyss"
        >
          <option value="">All fields</option>
          <option value="outside">Outside fields</option>
          {activeField &&
            activeField !== "outside" &&
            !fieldOptions.some((f) => f.id === activeField) && (
              <option value={activeField}>Selected field</option>
            )}
          {fieldOptions.map((f) => (
            <option key={f.id} value={f.id}>
              {f.name}
            </option>
          ))}
        </select>
      </label>

      <label>
        <span className="sr-only">Use class filter</span>
        <select
          aria-label="Use class filter"
          value={activeUseClass}
          onChange={(e) => urlState.setFilter("useClass", e.target.value || null)}
          className="min-h-11 rounded-lg border border-tideline-line bg-tideline-paper px-2.5 py-1.5 text-sm text-tideline-abyss"
        >
          <option value="">All use classes</option>
          <option value="unknown">Unknown</option>
          {useClassOptions.map((u) => (
            <option key={u} value={u}>
              {u}
            </option>
          ))}
        </select>
      </label>

      <label>
        <span className="sr-only">Tenure status filter</span>
        <select
          aria-label="Tenure status filter"
          value={activeStatus}
          onChange={(e) => urlState.setFilter("status", e.target.value || null)}
          className="min-h-11 rounded-lg border border-tideline-line bg-tideline-paper px-2.5 py-1.5 text-sm text-tideline-abyss"
        >
          <option value="">All tenure states</option>
          {TENURE_STATUS_VALUES.map((st) => (
            <option key={st} value={st}>
              {tenureLabel(st)}
            </option>
          ))}
        </select>
      </label>

      <label>
        <span className="sr-only">Physical state filter</span>
        <select
          aria-label="Physical state filter"
          value={activePhysicalState}
          onChange={(e) => urlState.setFilter("physicalState", e.target.value || null)}
          className="min-h-11 rounded-lg border border-tideline-line bg-tideline-paper px-2.5 py-1.5 text-sm text-tideline-abyss"
        >
          <option value="">All physical states</option>
          {PHYSICAL_STATE_VALUES.map((ps) => (
            <option key={ps} value={ps}>
              {MOORING_PHYSICAL_STATE_LABELS[ps]}
            </option>
          ))}
        </select>
      </label>

      <label>
        <span className="sr-only">Inspection filter</span>
        <select
          aria-label="Inspection filter"
          value={activeInspection}
          onChange={(e) => urlState.setFilter("inspection", e.target.value || null)}
          className="min-h-11 rounded-lg border border-tideline-line bg-tideline-paper px-2.5 py-1.5 text-sm text-tideline-abyss"
        >
          <option value="">All inspections</option>
          <option value="due">Due soon</option>
          <option value="overdue">Overdue</option>
          <option value="passed">Passed</option>
          <option value="needs_work">Needs work</option>
          <option value="failed">Failed</option>
          <option value="uninspected">Uninspected</option>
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
    return {
      ...base,
      moorings: {
        type: "FeatureCollection",
        features: mapDirectoryData.features,
      },
    };
  }, [isMapMode, mapDirectoryData, mapData]);

  const modeToggle = (
    <div
      role="group"
      aria-label="Display mode"
      className="inline-flex rounded-lg border border-tideline-line bg-tideline-paper p-0.5"
    >
      <button
        type="button"
        aria-pressed={mode === "list"}
        onClick={() => urlState.setScope("list")}
        className={[
          "min-h-10 rounded-md px-3 py-1.5 text-sm font-medium transition-colors",
          mode === "list"
            ? "bg-tideline-navy text-white"
            : "text-tideline-slate hover:text-tideline-abyss",
        ].join(" ")}
      >
        List
      </button>
      <button
        type="button"
        aria-pressed={mode === "map"}
        onClick={() => urlState.setScope("map")}
        className={[
          "min-h-10 rounded-md px-3 py-1.5 text-sm font-medium transition-colors",
          mode === "map"
            ? "bg-tideline-navy text-white"
            : "text-tideline-slate hover:text-tideline-abyss",
        ].join(" ")}
      >
        Map
      </button>
    </div>
  );

  const mapSection = isMapMode ? (
    <section aria-label="Filtered moorings map panel" className="space-y-3">
      {mapLoading && !mapDirectoryData && (
        <div className="rounded-xl border border-tideline-line bg-tideline-paper p-6 text-sm text-tideline-slate">
          Loading moorings on map…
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
          Showing {mapDirectoryData.features.length} of {mapDirectoryData.total} matching moorings
          (cap {mapDirectoryData.cap}). Narrow your filters to show every mooring on the map.
        </div>
      )}
      {mapDirectoryData && mapDirectoryData.features.length === 0 && !mapLoading && !mapError && (
        <div
          role="status"
          className="rounded-xl border border-tideline-line bg-tideline-paper px-4 py-3 text-sm text-tideline-slate"
        >
          No moorings match the active filters on the map.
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
            mooringReturnTo={urlState.returnTo}
            label="Filtered moorings map"
          />
        </div>
      )}
    </section>
  ) : undefined;

  return (
    <IndexPage<MooringsDirectoryItem, ViewKey>
      title="Moorings"
      pageTitle={false}
      subtitle="Moorings, permit tenure, physical gear states, and inspection status."
      storageKey={MOORINGS_LIST_KEY}
      primaryAction={{ label: "Add a mooring", to: "/console/harbor" }}
      headerActions={modeToggle}
      aboveTable={mapSection}
      hideTable={isMapMode}
      selectable={!isMapMode}
      selectedIds={selection.selectedIds}
      onSelectionChange={selection.setSelectedIds}
      bulkActions={(ids) => (
        <button
          type="button"
          className="min-h-9 rounded-lg bg-tideline-paper px-3 text-sm font-semibold text-tideline-abyss hover:bg-tideline-fog"
          onClick={() => logInspections(ids)}
        >
          Log inspections
        </button>
      )}
      items={data?.items ?? []}
      meta={data?.meta ?? null}
      columns={columns}
      getRowId={(m) => m.id}
      getRowLabel={(m) => m.label || "(unlabeled)"}
      getRowHref={(m) => urlState.getDetailHref(`/console/moorings/${encodeURIComponent(m.id)}`)}
      views={views}
      activeView={urlState.state.view}
      onViewChange={(view) => urlState.setView(view)}
      searchValue={urlState.state.q}
      onSearchChange={(q) => urlState.setQuery(q)}
      searchLabel="Search by mooring, permit, holder, vessel, or field"
      searchPlaceholder="Search by mooring, permit, holder, vessel, or field"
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
      emptyMessage={urlState.state.q ? "No moorings match." : "No moorings."}
      serverPreferences={serverPrefs}
      preferencesError={prefsError}
      onRetryPreferences={loadPreferences}
      onColumnsSave={handleColumnsSave}
      onColumnsReset={handleColumnsReset}
      onDensityChange={handleDensityChange}
      renderPhoneCard={(m) => {
        const insp = inspectionDisplay(m);
        const detailHref = urlState.getDetailHref(`/console/moorings/${encodeURIComponent(m.id)}`);
        return (
          <div className="rounded-xl border border-tideline-line bg-tideline-paper p-3.5 space-y-2">
            <div className="flex items-start justify-between gap-2">
              <div className="min-w-0">
                <Link
                  to={detailHref}
                  className="inline-flex min-h-11 items-center font-semibold text-tideline-abyss hover:text-tideline-magenta truncate"
                >
                  {m.label || "(unlabeled)"}
                </Link>
                <div className="text-xs text-tideline-slate truncate">
                  {m.fieldName || "Outside fields"}
                  {m.useClass ? ` · ${m.useClass}` : ""}
                </div>
              </div>
              <StateGlyph
                state={stateForDomainStatus(m.tenure) ?? "open"}
                label={tenureLabel(m.tenure)}
                size="sm"
              />
            </div>

            <div className="flex flex-wrap items-center gap-2 text-xs text-tideline-slate">
              {m.physicalState !== "unknown" && (
                <span>{mooringPhysicalStateLabel(m.physicalState)}</span>
              )}
              <StateGlyph state={insp.state} label={insp.label} size="sm" />
              {m.offPosition && (
                <span className="inline-flex items-center rounded-full bg-rose-100 px-2 py-0.5 font-medium text-tideline-magenta">
                  Off position
                </span>
              )}
            </div>

            <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-tideline-slate">
              <span className="truncate">
                {m.holderName ? `Holder: ${m.holderName}` : "Unassigned"}
                {m.vesselName ? ` · ${m.vesselName}` : ""}
              </span>
              <span className="tideline-tabular">{insp.dueText}</span>
            </div>
          </div>
        );
      }}
    />
  );
}
