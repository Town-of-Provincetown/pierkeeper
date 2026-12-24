import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useChartRecords } from "../nav/chartRecords";
import { Link, useLocation, useParams } from "react-router";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { roomText } from "../inventory/tree";
import { serverMessage } from "../lib/apiCall";
import { formatDay } from "../lib/format";
import {
  directoryExportFilters,
  DirectoryRequestError,
  useAbortableDirectoryFetch,
  useIndexUrlState,
  type IndexUrlConfig,
} from "../lib/indexUrlState";
import { StateGlyph } from "../tideline/StateGlyph";
import { IndexPage, type IndexPageView } from "../ui/IndexPage";
import { PageShell } from "../ui/PageShell";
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

type InventoryRecordItem = components["schemas"]["InventoryRecordItem"];
type InventoryRecordsPage = components["schemas"]["InventoryRecordsPage"];
type InventoryRecordStatus = components["schemas"]["InventoryRecordStatus"];
type InventoryRoot = components["schemas"]["InventoryRoot"];
type InventoryTraitDef = components["schemas"]["InventoryTraitDef"];

type ViewKey = "all" | "open" | "shared" | "retired";
type SortKey = "place" | "holder" | "term";
type FilterKey = "site" | "permitType" | "status";

const PLACES_LIST_KEY = "places";
const PAGE_SIZE = 25;
const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

const VIEWS: readonly IndexPageView<ViewKey>[] = [
  { key: "all", label: "All" },
  { key: "open", label: "Open" },
  { key: "shared", label: "Shared" },
  { key: "retired", label: "Retired" },
];

const URL_CONFIG: IndexUrlConfig<ViewKey, SortKey, FilterKey> = {
  views: ["all", "open", "shared", "retired"],
  defaultView: "all",
  sorts: {
    place: { defaultDir: "asc" },
    holder: { defaultDir: "asc" },
    term: { defaultDir: "asc" },
  },
  defaultSort: "place",
  defaultDir: "asc",
  filters: {
    site: { normalize: (raw) => (UUID_RE.test(raw.trim()) ? raw.trim() : "") },
    permitType: { normalize: (raw) => (UUID_RE.test(raw.trim()) ? raw.trim() : "") },
    status: { values: ["open", "taken", "retired"] },
  },
};

const PLACE_COLUMN_DESCRIPTORS: readonly ColumnPreferenceDescriptor[] = [
  { key: "place", locked: true, defaultVisible: true },
  { key: "status", locked: false, defaultVisible: true },
  { key: "holder", locked: false, defaultVisible: true },
  { key: "term", locked: false, defaultVisible: true },
  { key: "vessel", locked: false, defaultVisible: true },
  { key: "permitTypes", locked: false, defaultVisible: true },
  { key: "level", locked: false, defaultVisible: false },
  { key: "width", locked: false, defaultVisible: false },
  { key: "power", locked: false, defaultVisible: false },
];

type OptionalTraitKey = "level" | "width" | "power";

const OPTIONAL_TRAIT_META: Record<
  OptionalTraitKey,
  { fallbackLabel: string; aliases: readonly string[] }
> = {
  level: {
    fallbackLabel: "Level",
    aliases: ["level", "tier", "row"],
  },
  width: {
    fallbackLabel: "Width",
    aliases: ["width", "widthin", "width_in", "widthft", "width_ft"],
  },
  power: {
    fallbackLabel: "Power",
    aliases: ["power", "shorepower", "shore_power", "electric"],
  },
};

function findTraitDef(
  traitDefs: readonly InventoryTraitDef[],
  colKey: OptionalTraitKey,
): InventoryTraitDef | undefined {
  const aliases = OPTIONAL_TRAIT_META[colKey].aliases;
  for (const alias of aliases) {
    const found = traitDefs.find(
      (def) => def.key.trim().toLowerCase() === alias.toLowerCase(),
    );
    if (found) return found;
  }
  return undefined;
}

function formatTraitCell(
  item: InventoryRecordItem,
  traitDefs: readonly InventoryTraitDef[],
  colKey: OptionalTraitKey,
): string | null {
  const def = findTraitDef(traitDefs, colKey);
  const candidateKeys = def
    ? [def.key, ...OPTIONAL_TRAIT_META[colKey].aliases]
    : [...OPTIONAL_TRAIT_META[colKey].aliases];
  const traits = item.traits ?? {};

  let matched: unknown;
  for (const key of candidateKeys) {
    if (Object.prototype.hasOwnProperty.call(traits, key)) {
      matched = traits[key];
      break;
    }
    const lowerKey = key.toLowerCase();
    const ciKey = Object.keys(traits).find((k) => k.trim().toLowerCase() === lowerKey);
    if (ciKey) {
      matched = traits[ciKey];
      break;
    }
  }

  if (matched === undefined || matched === null) return null;
  if (typeof matched === "boolean") return matched ? "Yes" : "No";
  if (typeof matched === "number") return Number.isFinite(matched) ? String(matched) : null;
  if (typeof matched === "string") {
    const trimmed = matched.trim();
    return trimmed !== "" ? trimmed : null;
  }
  return null;
}

function renderStatusContent(item: InventoryRecordItem) {
  if (item.status === "retired") {
    return (
      <div className="flex flex-wrap items-center gap-1.5">
        <span className="inline-flex items-center rounded-full bg-slate-200 px-2 py-0.5 text-xs font-medium text-slate-700">
          Retired
        </span>
        {item.retiredByAncestor && (
          <span className="text-xs text-tideline-slate">Parent retired</span>
        )}
      </div>
    );
  }
  if (!item.unlimited && item.capacity <= 1) {
    const taken = item.status === "taken";
    return (
      <StateGlyph
        state={taken ? "held" : "open"}
        size="sm"
        label={taken ? "Occupied" : "Open"}
      />
    );
  }
  const label = roomText({
    kind: "unit",
    status: item.status === "taken" ? "taken" : "open",
    capacity: item.capacity,
    unlimited: item.unlimited,
    heldCount: item.heldCount,
    openCount: 0,
    totalCount: 0,
  });
  return (
    <StateGlyph
      state={item.heldCount > 0 ? "held" : "open"}
      size="sm"
      label={label}
    />
  );
}

function formatHolderTerm(item: InventoryRecordItem): string | null {
  if (!item.holder || item.holder.shared) return null;
  if (!item.holder.periodEnd) return "Open-ended";
  if (item.holder.periodStart) {
    return `${formatDay(item.holder.periodStart)} – ${formatDay(item.holder.periodEnd)}`;
  }
  return `Ends ${formatDay(item.holder.periodEnd)}`;
}

/**
 * AdminInventoryRecords renders the paged unit records directory for one inventory tree (#183, #202).
 */
export default function AdminInventoryRecords() {
  const { rootId = "" } = useParams();
  const [roots, setRoots] = useState<InventoryRoot[]>([]);
  const matchedNavRoot = roots.find((r) => r.id === rootId) ?? null;

  const location = useLocation();
  const urlState = useIndexUrlState(URL_CONFIG);

  const [serverPrefs, setServerPrefs] = useState<TablePreferencePayload | null>(null);
  const [prefsError, setPrefsError] = useState<string | null>(null);

  const prefSeq = useRef(0);
  const currentDensityRef = useRef<TableDensity>(readDensityPreference(PLACES_LIST_KEY, "comfortable"));
  const currentColumnsRef = useRef<TableColumnPreferences>(
    readColumnPreferences(PLACES_LIST_KEY, PLACE_COLUMN_DESCRIPTORS),
  );
  const latestPrefsRef = useRef<TablePreferencePayload | null>(null);
  const userEditedColumnsRef = useRef(false);
  const userEditedDensityRef = useRef(false);
  const hasUrlViewRef = useRef(new URLSearchParams(location.search).has("view"));
  hasUrlViewRef.current = new URLSearchParams(location.search).has("view");
  const setViewRef = useRef(urlState.setView);
  setViewRef.current = urlState.setView;

  const loadRoots = useCallback(async () => {
    try {
      const res = await api.GET("/admin/inventory");
      if (res.response.ok && Array.isArray(res.data)) {
        setRoots(res.data);
      }
    } catch {
      // Dynamic root tabs stay hidden when the root list is unavailable.
    }
  }, []);

  useEffect(() => {
    let live = true;
    void api
      .GET("/admin/inventory")
      .then((res) => {
        if (live && res.response.ok && Array.isArray(res.data)) {
          setRoots(res.data);
        }
      })
      .catch(() => {});
    const onUpdated = () => {
      void loadRoots();
    };
    window.addEventListener("inventory-updated", onUpdated);
    return () => {
      live = false;
      window.removeEventListener("inventory-updated", onUpdated);
    };
  }, [loadRoots]);

  const loadPreferences = useCallback(async () => {
    const seq = ++prefSeq.current;
    try {
      const items = await readServerTablePreferences();
      if (seq !== prefSeq.current) return;
      setPrefsError(null);
      const record = items.find((item) => item.listKey === PLACES_LIST_KEY);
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
      setServerPrefs({
        ...hydrated,
        columns: currentColumnsRef.current,
        density: currentDensityRef.current,
      });
      if (record.activeView && !hasUrlViewRef.current) {
        setViewRef.current(record.activeView as ViewKey);
      }
    } catch (err) {
      if (seq !== prefSeq.current) return;
      setPrefsError(err instanceof Error ? err.message : "Could not load table preferences.");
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
      const saved = await saveServerTablePreference(PLACES_LIST_KEY, payload);
      if (seq !== prefSeq.current) return;
      latestPrefsRef.current = {
        schemaVersion: saved.schemaVersion,
        columns: saved.columns,
        density: saved.density,
        activeView: saved.activeView,
        savedViews: saved.savedViews,
      };
      setPrefsError(null);
    } catch (err) {
      if (seq !== prefSeq.current) return;
      setPrefsError(err instanceof Error ? err.message : "Could not save table preferences.");
    }
  }

  async function handleColumnsSave(nextColumns: TableColumnPreferences) {
    const seq = ++prefSeq.current;
    userEditedColumnsRef.current = true;
    currentColumnsRef.current = nextColumns;
    const payload = buildPreferencePayload({ columns: nextColumns });
    latestPrefsRef.current = payload;
    setServerPrefs(payload);
    const saved = await saveServerTablePreference(PLACES_LIST_KEY, payload);
    if (seq !== prefSeq.current) return;
    latestPrefsRef.current = {
      schemaVersion: saved.schemaVersion,
      columns: saved.columns,
      density: saved.density,
      activeView: saved.activeView,
      savedViews: saved.savedViews,
    };
    setServerPrefs(latestPrefsRef.current);
    setPrefsError(null);
  }

  async function handleColumnsReset() {
    const seq = ++prefSeq.current;
    userEditedColumnsRef.current = true;
    currentColumnsRef.current = buildDefaultColumnPreferences(PLACE_COLUMN_DESCRIPTORS);
    await resetServerTablePreference(PLACES_LIST_KEY);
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

  const singleFilter = (value: string | readonly string[] | undefined): string =>
    Array.isArray(value) ? (value[0] ?? "") : typeof value === "string" ? value : "";

  const activeSiteFilter = singleFilter(urlState.state.filters.site);
  const activePermitTypeFilter = singleFilter(urlState.state.filters.permitType);
  const activeStatusFilter = singleFilter(urlState.state.filters.status);

  const queryParams = useMemo(
    () => ({
      rootId,
      page: urlState.state.page,
      pageSize: PAGE_SIZE,
      q: urlState.state.q,
      view: urlState.state.view,
      sort: urlState.state.sort,
      dir: urlState.state.dir,
      site: activeSiteFilter,
      permitType: activePermitTypeFilter,
      status: activeStatusFilter,
    }),
    [rootId, urlState.state, activeSiteFilter, activePermitTypeFilter, activeStatusFilter],
  );

  const fetcher = useCallback(
    async (
      params: typeof queryParams,
      signal: AbortSignal,
    ): Promise<InventoryRecordsPage> => {
      const res = await api.GET("/admin/inventory/{rootId}/records", {
        params: {
          path: { rootId: params.rootId },
          query: {
            page: params.page,
            pageSize: params.pageSize,
            q: params.q || undefined,
            view: params.view,
            sort: params.sort,
            dir: params.dir,
            site: params.site || undefined,
            permitType: params.permitType || undefined,
            status: (params.status as InventoryRecordStatus | undefined) || undefined,
          },
        },
        signal,
      });
      if (!res.response.ok || !res.data) {
        throw new DirectoryRequestError(
          serverMessage(res.error) ?? "Could not load location records.",
          res.response.status,
        );
      }
      return res.data;
    },
    [],
  );

  const { data, loading, error, status: fetchStatus, forbidden, retry } = useAbortableDirectoryFetch(
    fetcher,
    queryParams,
    { enabled: rootId !== "" },
  );

  const activeData = data && data.root.id === rootId ? data : null;
  const activeRoot = activeData?.root ?? (matchedNavRoot ? {
    id: matchedNavRoot.id,
    name: matchedNavRoot.name,
    slug: matchedNavRoot.slug,
    active: matchedNavRoot.active,
  } : null);

  // The chart shows the places on this page of the list.
  useChartRecords(
    activeData
      ? {
          kind: "place",
          noun: { one: "place", many: "places" },
          indexRoute: `/console/inventory-records/${encodeURIComponent(rootId)}`,
          matching: activeData.meta.total,
          records: activeData.items.map((item) => ({
            id: item.id,
            label: item.title,
            route: `/console/inventory-records/${encodeURIComponent(rootId)}/${encodeURIComponent(item.id)}`,
            places: item.markerPoint?.length === 2 ? [{ point: [item.markerPoint[0], item.markerPoint[1]] as const }] : [],
            detail: [item.holder?.name, item.vessel?.name].filter(Boolean).join(" · ") || undefined,
          })),
        }
      : null,
  );

  const pageTitleText = activeRoot?.name || "Location records";
  usePageTitle(pageTitleText);

  const rootSlugOrId = activeRoot?.slug || activeRoot?.id || rootId;
  const traitDefs = activeData?.traitDefs ?? [];
  const sites = activeData?.sites ?? [];
  const permitTypes = activeData?.permitTypes ?? [];

  const levelLabel = findTraitDef(traitDefs, "level")?.label ?? OPTIONAL_TRAIT_META.level.fallbackLabel;
  const widthLabel = findTraitDef(traitDefs, "width")?.label ?? OPTIONAL_TRAIT_META.width.fallbackLabel;
  const powerLabel = findTraitDef(traitDefs, "power")?.label ?? OPTIONAL_TRAIT_META.power.fallbackLabel;

  const columns: readonly SortableTableColumn<InventoryRecordItem>[] = useMemo(
    () => [
      {
        key: "place",
        label: "Place",
        locked: true,
        sortable: true,
        render: (item) => (
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="font-medium text-tideline-abyss truncate max-w-60">
                {item.title}
              </span>
              {item.gpsMissing && (
                <span className="inline-flex items-center rounded-full bg-amber-100 px-2 py-0.5 text-xs font-medium text-amber-800">
                  GPS missing
                </span>
              )}
            </div>
            <div className="text-xs text-tideline-slate truncate">
              {item.pathLabel || pageTitleText}
            </div>
          </div>
        ),
      },
      {
        key: "status",
        label: "Status",
        sortable: false,
        render: (item) => renderStatusContent(item),
      },
      {
        key: "holder",
        label: "Holder",
        sortable: true,
        render: (item) => {
          if (!item.holder) {
            return <span className="text-tideline-muted">—</span>;
          }
          if (item.holder.shared) {
            return (
              <span className="text-tideline-abyss">
                {`${item.heldCount} ${item.heldCount === 1 ? "holder" : "holders"}`}
              </span>
            );
          }
          const holderText = `${item.holder.name || item.holder.email}${item.holder.permitNumber ? ` · ${item.holder.permitNumber}` : ""}`;
          return (
            <Link
              to={`/console/permits/${item.holder.permitId}`}
              className="text-tideline-abyss underline decoration-tideline-line underline-offset-3 hover:text-tideline-magenta truncate block max-w-48"
            >
              {holderText}
            </Link>
          );
        },
      },
      {
        key: "term",
        label: "Term",
        sortable: true,
        render: (item) => {
          const term = formatHolderTerm(item);
          return term ? (
            <span className="tideline-tabular text-tideline-abyss">{term}</span>
          ) : (
            <span className="text-tideline-muted">—</span>
          );
        },
      },
      {
        key: "vessel",
        label: "Vessel",
        sortable: false,
        render: (item) => {
          if (!item.vessel) {
            return <span className="text-tideline-muted">—</span>;
          }
          return (
            <Link
              to={`/console/vessels/${item.vessel.id}`}
              className="text-tideline-abyss underline decoration-tideline-line underline-offset-3 hover:text-tideline-magenta truncate block max-w-44"
            >
              {item.vessel.name}
              {item.vessel.lengthFt != null ? ` (${item.vessel.lengthFt} ft)` : ""}
            </Link>
          );
        },
      },
      {
        key: "permitTypes",
        label: "Permit types",
        sortable: false,
        render: (item) =>
          item.permitTypes.length > 0 ? (
            <span className="text-tideline-abyss">
              {item.permitTypes.map((pt) => pt.name).join(", ")}
            </span>
          ) : (
            <span className="text-tideline-muted">—</span>
          ),
      },
      {
        key: "level",
        label: levelLabel,
        defaultVisible: false,
        sortable: false,
        render: (item) => {
          const val = formatTraitCell(item, traitDefs, "level");
          return val !== null ? (
            <span className="text-tideline-abyss">{val}</span>
          ) : (
            <span className="text-tideline-muted">—</span>
          );
        },
      },
      {
        key: "width",
        label: widthLabel,
        defaultVisible: false,
        sortable: false,
        tabular: true,
        align: "right",
        render: (item) => {
          const val = formatTraitCell(item, traitDefs, "width");
          return val !== null ? (
            <span className="tideline-tabular text-tideline-abyss">{val}</span>
          ) : (
            <span className="text-tideline-muted">—</span>
          );
        },
      },
      {
        key: "power",
        label: powerLabel,
        defaultVisible: false,
        sortable: false,
        render: (item) => {
          const val = formatTraitCell(item, traitDefs, "power");
          return val !== null ? (
            <span className="text-tideline-abyss">{val}</span>
          ) : (
            <span className="text-tideline-muted">—</span>
          );
        },
      },
    ],
    [levelLabel, widthLabel, powerLabel, traitDefs, pageTitleText],
  );

  if (!loading && fetchStatus === 404) {
    return (
      <PageShell title="Location records" maxWidth="max-w-5xl">
        <p className="text-sm text-tideline-slate">
          This location is not available in this municipality.
        </p>
      </PageShell>
    );
  }

  const hasActiveSearchOrFilters = Boolean(
    urlState.state.q ||
      activeSiteFilter ||
      activePermitTypeFilter ||
      activeStatusFilter ||
      urlState.state.view !== "all",
  );

  const emptyMessage =
    !hasActiveSearchOrFilters && activeData?.meta.viewCounts.all === 0
      ? "No items in this tree yet."
      : "No items match your filters.";

  const hasKnownSite = activeSiteFilter === "" || sites.some((s) => s.id === activeSiteFilter);
  const hasKnownPermitType =
    activePermitTypeFilter === "" || permitTypes.some((pt) => pt.id === activePermitTypeFilter);

  const filterControls = (
    <div className="flex flex-wrap items-center gap-2">
      <label>
        <span className="sr-only">Site filter</span>
        <select
          aria-label="Site filter"
          value={activeSiteFilter}
          onChange={(e) => urlState.setFilter("site", e.target.value || null)}
          className="min-h-11 rounded-lg border border-tideline-line bg-tideline-paper px-2.5 py-1.5 text-sm text-tideline-abyss"
        >
          <option value="">All sites</option>
          {!hasKnownSite && <option value={activeSiteFilter}>{activeSiteFilter}</option>}
          {sites.map((s) => (
            <option key={s.id} value={s.id}>
              {s.label}
            </option>
          ))}
        </select>
      </label>
      <label>
        <span className="sr-only">Permit type filter</span>
        <select
          aria-label="Permit type filter"
          value={activePermitTypeFilter}
          onChange={(e) => urlState.setFilter("permitType", e.target.value || null)}
          className="min-h-11 rounded-lg border border-tideline-line bg-tideline-paper px-2.5 py-1.5 text-sm text-tideline-abyss"
        >
          <option value="">All permit types</option>
          {!hasKnownPermitType && (
            <option value={activePermitTypeFilter}>{activePermitTypeFilter}</option>
          )}
          {permitTypes.map((pt) => (
            <option key={pt.id} value={pt.id}>
              {pt.name}
            </option>
          ))}
        </select>
      </label>
      <label>
        <span className="sr-only">Status filter</span>
        <select
          aria-label="Status filter"
          value={activeStatusFilter}
          onChange={(e) => urlState.setFilter("status", e.target.value || null)}
          className="min-h-11 rounded-lg border border-tideline-line bg-tideline-paper px-2.5 py-1.5 text-sm text-tideline-abyss"
        >
          <option value="">All statuses</option>
          <option value="open">Open</option>
          <option value="taken">Occupied</option>
          <option value="retired">Retired</option>
        </select>
      </label>
    </div>
  );

  const rootTabs = roots.length > 0 ? (
    <nav aria-label="Locations" className="flex flex-wrap items-center gap-1.5 border-b border-tideline-line pb-2">
      {roots.map((r) => {
        const isCurrent = r.id === rootId;
        return (
          <Link
            key={r.id}
            to={`/console/inventory-records/${r.id}`}
            aria-current={isCurrent ? "page" : undefined}
            className={`inline-flex min-h-11 items-center gap-1.5 rounded-lg border px-3 py-1.5 text-sm font-medium transition-colors ${
              isCurrent
                ? "border-tideline-abyss bg-tideline-abyss text-tideline-paper"
                : "border-tideline-line bg-tideline-paper text-tideline-abyss hover:bg-tideline-fog"
            }`}
          >
            <span>{r.name}</span>
            {!r.active && (
              <span className={`text-xs ${isCurrent ? "text-tideline-fog" : "text-tideline-slate"}`}>
                (Retired)
              </span>
            )}
          </Link>
        );
      })}
    </nav>
  ) : null;

  const clearBanner =
    !loading &&
    !error &&
    activeData &&
    activeData.items.length === 0 &&
    hasActiveSearchOrFilters ? (
      <div className="flex items-center justify-between gap-2 rounded-lg border border-tideline-line bg-tideline-paper px-3 py-2 text-sm text-tideline-slate">
        <span>No matching spots found for the active filters.</span>
        <button
          type="button"
          onClick={() => urlState.clearFilters()}
          className="font-medium text-tideline-abyss underline underline-offset-3 hover:text-tideline-magenta"
        >
          Clear filters
        </button>
      </div>
    ) : null;

  const aboveTable =
    rootTabs || clearBanner ? (
      <div className="space-y-3">
        {rootTabs}
        {clearBanner}
      </div>
    ) : undefined;

  const subtitle = `${
    activeRoot && !activeRoot.active ? "Retired location · " : ""
  }All spots of this location, including the spots of the locations inside it.`;

  return (
    <IndexPage<InventoryRecordItem, ViewKey>
      title={pageTitleText}
      pageTitle={false}
      subtitle={subtitle}
      storageKey={PLACES_LIST_KEY}
      exportCsv={{
        path: `/admin/inventory/${encodeURIComponent(rootId)}/records/export`,
        noun: { one: "place", many: "places" },
        filters: directoryExportFilters(urlState.state),
      }}
      onChart
      headerActions={
        <Link
          to={`/console/inventory/${rootSlugOrId}`}
          className="inline-flex min-h-11 items-center rounded-lg border border-tideline-line bg-tideline-paper px-3.5 py-2 text-sm font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog"
        >
          Manage this inventory
        </Link>
      }
      aboveTable={aboveTable}
      items={activeData?.items ?? []}
      meta={activeData?.meta ?? null}
      columns={columns}
      getRowId={(item) => item.id}
      getRowLabel={(item) => item.title}
      getRowHref={(item) => urlState.getDetailHref(`/console/inventory-records/${encodeURIComponent(rootId)}/${encodeURIComponent(item.id)}`)}
      views={VIEWS}
      activeView={urlState.state.view}
      onViewChange={(view) => urlState.setView(view)}
      searchValue={urlState.state.q}
      onSearchChange={(q) => urlState.setQuery(q)}
      searchLabel="Search places, holders, permits, or vessels"
      searchPlaceholder="Search places, holders, permits, or vessels"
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
      forbidden={forbidden}
      emptyMessage={emptyMessage}
      serverPreferences={serverPrefs}
      preferencesError={prefsError}
      onRetryPreferences={loadPreferences}
      onColumnsSave={handleColumnsSave}
      onColumnsReset={handleColumnsReset}
      onDensityChange={handleDensityChange}
      renderPhoneCard={(item) => {
        const term = formatHolderTerm(item);
        return (
          <div className="rounded-xl border border-tideline-line bg-tideline-paper p-3.5 space-y-2">
            <div className="flex items-start justify-between gap-2">
              <div className="min-w-0">
                <Link
                  to={urlState.getDetailHref(`/console/inventory-records/${encodeURIComponent(rootId)}/${encodeURIComponent(item.id)}`)}
                  className="inline-flex min-h-11 items-center font-semibold text-tideline-abyss hover:text-tideline-magenta break-words"
                >
                  {item.title}
                </Link>
                <div className="text-xs text-tideline-slate break-words">
                  {item.pathLabel || pageTitleText}
                </div>
              </div>
              <div className="shrink-0">{renderStatusContent(item)}</div>
            </div>
            {item.gpsMissing && (
              <div>
                <span className="inline-flex items-center rounded-full bg-amber-100 px-2 py-0.5 text-xs font-medium text-amber-800">
                  GPS missing
                </span>
              </div>
            )}
            {item.holder && (
              <div className="text-sm text-tideline-abyss">
                {item.holder.shared ? (
                  <span>{`${item.heldCount} ${item.heldCount === 1 ? "holder" : "holders"}`}</span>
                ) : (
                  <Link
                    to={`/console/permits/${item.holder.permitId}`}
                    className="inline-flex min-h-11 items-center underline decoration-tideline-line underline-offset-3 hover:text-tideline-magenta"
                  >
                    {item.holder.name || item.holder.email}
                    {item.holder.permitNumber ? ` · ${item.holder.permitNumber}` : ""}
                  </Link>
                )}
                {term && <span className="ml-2 text-xs text-tideline-slate">{term}</span>}
              </div>
            )}
            {item.vessel && (
              <div className="text-xs text-tideline-slate">
                <Link
                  to={`/console/vessels/${item.vessel.id}`}
                  className="inline-flex min-h-11 items-center text-tideline-abyss underline decoration-tideline-line underline-offset-3 hover:text-tideline-magenta"
                >
                  {item.vessel.name}
                  {item.vessel.lengthFt != null ? ` (${item.vessel.lengthFt} ft)` : ""}
                </Link>
              </div>
            )}
            {item.permitTypes.length > 0 && (
              <div className="text-xs text-tideline-slate">
                {item.permitTypes.map((pt) => pt.name).join(", ")}
              </div>
            )}
          </div>
        );
      }}
    />
  );
}
