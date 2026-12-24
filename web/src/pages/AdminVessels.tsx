import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useChartRecords } from "../nav/chartRecords";
import { Link, useLocation } from "react-router";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { serverMessage } from "../lib/apiCall";
import { formatDay } from "../lib/format";
import {
  directoryExportFilters,
  DirectoryRequestError,
  useAbortableDirectoryFetch,
  useIndexUrlState,
  type IndexUrlConfig,
} from "../lib/indexUrlState";
import { StateGlyph, type TidelineState } from "../tideline/StateGlyph";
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
import { vesselPagePath } from "../vessels/photoUrl";
import { VesselAvatar } from "../vessels/VesselAvatar";

type VesselsDirectoryItem = components["schemas"]["VesselsDirectoryItem"];
type VesselsDirectoryPage = components["schemas"]["VesselsDirectoryPage"];
type InsuranceStatus = components["schemas"]["VesselsDirectoryInsuranceStatus"];
type VesselType = components["schemas"]["VesselType"];

type ViewKey = "all" | "on_location" | "insurance_needed" | "removed";
type SortKey = "name" | "owner" | "loa" | "registration" | "draft";
type FilterKey = "type" | "insurance" | "location" | "commercial";

const VESSELS_LIST_KEY = "vessels";
const PAGE_SIZE = 25;
const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

const VIEWS: readonly IndexPageView<ViewKey>[] = [
  { key: "all", label: "All" },
  { key: "on_location", label: "On a location" },
  { key: "insurance_needed", label: "Insurance needed" },
  { key: "removed", label: "Removed" },
];

const URL_CONFIG: IndexUrlConfig<ViewKey, SortKey, FilterKey> = {
  views: ["all", "on_location", "insurance_needed", "removed"],
  defaultView: "all",
  sorts: {
    name: { defaultDir: "asc" },
    owner: { defaultDir: "asc" },
    loa: { defaultDir: "desc" },
    registration: { defaultDir: "asc" },
    draft: { defaultDir: "desc" },
  },
  defaultSort: "name",
  defaultDir: "asc",
  filters: {
    type: { normalize: (raw) => (UUID_RE.test(raw.trim()) ? raw.trim() : "") },
    insurance: { values: ["valid", "expiring", "expired", "missing", "not_needed"] },
    location: { values: ["on_location", "not_on_location"] },
    commercial: { values: ["true", "false"] },
  },
};

const VESSEL_COLUMN_DESCRIPTORS: readonly ColumnPreferenceDescriptor[] = [
  { key: "vessel", locked: true, defaultVisible: true },
  { key: "owner", locked: false, defaultVisible: true },
  { key: "loa", locked: false, defaultVisible: true },
  { key: "registration", locked: false, defaultVisible: true },
  { key: "documentation", locked: false, defaultVisible: true },
  { key: "location", locked: false, defaultVisible: true },
  { key: "insurance", locked: false, defaultVisible: true },
  { key: "hullId", locked: false, defaultVisible: false },
  { key: "serial", locked: false, defaultVisible: false },
  { key: "draft", locked: false, defaultVisible: false },
  { key: "makeModel", locked: false, defaultVisible: false },
];

const INSURANCE_BADGE: Record<InsuranceStatus, { state: TidelineState; label: string }> = {
  valid: { state: "held", label: "Valid" },
  expiring: { state: "in_grace", label: "Expiring" },
  expired: { state: "lapses_soon", label: "Expired" },
  missing: { state: "asked_for", label: "Missing" },
  not_needed: { state: "open", label: "Not needed" },
};

function resolveConfiguredLabel(
  vesselTypes: readonly VesselType[],
  activeTypeId: string,
  fieldKey: string,
  fallback: string,
): string {
  if (activeTypeId) {
    const active = vesselTypes.find((t) => t.id === activeTypeId);
    const hit = active?.fields.find((f) => f.key === fieldKey)?.label;
    if (hit) return hit;
  }
  for (const t of vesselTypes) {
    const hit = t.fields.find((f) => f.key === fieldKey)?.label;
    if (hit) return hit;
  }
  return fallback;
}

function ownerDisplayName(v: VesselsDirectoryItem): string {
  return v.ownerName || v.ownerEmail || "Owner unknown";
}

function registrationDisplay(v: VesselsDirectoryItem): string | null {
  const parts: string[] = [];
  if (v.registrationNumber) parts.push(v.registrationNumber);
  if (v.townPermitNumber) parts.push(`Town ${v.townPermitNumber}`);
  return parts.length ? parts.join(" · ") : null;
}

/**
 * AdminVessels renders the paged, URL-backed harbormaster Vessels directory on IndexPage (#181, #200).
 */
export default function AdminVessels() {
  usePageTitle("All vessels");
  const location = useLocation();
  const urlState = useIndexUrlState(URL_CONFIG);

  const [vesselTypes, setVesselTypes] = useState<VesselType[]>([]);
  const [serverPrefs, setServerPrefs] = useState<TablePreferencePayload | null>(null);
  const [prefsError, setPrefsError] = useState<string | null>(null);

  const prefSeq = useRef(0);
  const currentDensityRef = useRef<TableDensity>(readDensityPreference(VESSELS_LIST_KEY, "comfortable"));
  const currentColumnsRef = useRef<TableColumnPreferences>(
    readColumnPreferences(VESSELS_LIST_KEY, VESSEL_COLUMN_DESCRIPTORS),
  );
  const latestPrefsRef = useRef<TablePreferencePayload | null>(null);
  const userEditedColumnsRef = useRef(false);
  const userEditedDensityRef = useRef(false);
  const hasUrlViewRef = useRef(new URLSearchParams(location.search).has("view"));
  hasUrlViewRef.current = new URLSearchParams(location.search).has("view");
  const setViewRef = useRef(urlState.setView);
  setViewRef.current = urlState.setView;

  useEffect(() => {
    let current = true;
    void api
      .GET("/vessel-types")
      .then(({ data, response }) => {
        if (current && response.ok && Array.isArray(data)) {
          setVesselTypes(data);
        }
      })
      .catch(() => {
        // Vessel type labels fall back to defaults when unavailable.
      });
    return () => {
      current = false;
    };
  }, []);

  const loadPreferences = useCallback(async () => {
    const seq = ++prefSeq.current;
    try {
      const items = await readServerTablePreferences();
      if (seq !== prefSeq.current) return;
      setPrefsError(null);
      const record = items.find((item) => item.listKey === VESSELS_LIST_KEY);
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
      const saved = await saveServerTablePreference(VESSELS_LIST_KEY, payload);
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
    const saved = await saveServerTablePreference(VESSELS_LIST_KEY, payload);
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
    currentColumnsRef.current = buildDefaultColumnPreferences(VESSEL_COLUMN_DESCRIPTORS);
    await resetServerTablePreference(VESSELS_LIST_KEY);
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

  const queryParams = useMemo(
    () => ({
      page: urlState.state.page,
      pageSize: PAGE_SIZE,
      q: urlState.state.q,
      view: urlState.state.view,
      sort: urlState.state.sort,
      dir: urlState.state.dir,
      type: singleFilter(urlState.state.filters.type),
      insurance: singleFilter(urlState.state.filters.insurance),
      location: singleFilter(urlState.state.filters.location),
      commercial: singleFilter(urlState.state.filters.commercial),
    }),
    [urlState.state],
  );

  const fetcher = useCallback(
    async (
      params: typeof queryParams,
      signal: AbortSignal,
    ): Promise<VesselsDirectoryPage> => {
      const res = await api.GET("/admin/vessels/directory", {
        params: {
          query: {
            page: params.page,
            pageSize: params.pageSize,
            q: params.q || undefined,
            view: params.view,
            sort: params.sort,
            dir: params.dir,
            type: params.type || undefined,
            insurance: (params.insurance as InsuranceStatus | undefined) || undefined,
            location: (params.location as "on_location" | "not_on_location" | undefined) || undefined,
            commercial: (params.commercial as "true" | "false" | undefined) || undefined,
          },
        },
        signal,
      });
      if (!res.response.ok || !res.data) {
        throw new DirectoryRequestError(
          serverMessage(res.error) ?? "Could not load vessels directory.",
          res.response.status,
        );
      }
      return res.data;
    },
    [],
  );

  const { data, loading, error, forbidden, retry } = useAbortableDirectoryFetch(
    fetcher,
    queryParams,
  );

  // The chart shows the vessels on this page of the list, at their moorings.
  useChartRecords(
    data
      ? {
          kind: "vessel",
          noun: { one: "vessel", many: "vessels" },
          indexRoute: "/console/vessels",
          matching: data.meta.total,
          records: data.items.map((v) => ({
            id: v.id,
            label: v.name || "(unnamed)",
            route: vesselPagePath("admin", v.id),
            places: v.locations.flatMap((l) => (l.mooringId ? [{ mooringId: l.mooringId }] : [])),
            detail: [v.ownerName || v.ownerEmail, ...v.locations.map((l) => l.label)].filter(Boolean).join(" · ") || undefined,
          })),
        }
      : null,
  );

  const activeTypeFilter = singleFilter(urlState.state.filters.type);
  const regLabel = resolveConfiguredLabel(vesselTypes, activeTypeFilter, "registration_number", "Registration");
  const hullLabel = resolveConfiguredLabel(vesselTypes, activeTypeFilter, "hull_id", "Hull ID");
  const documentationLabel = resolveConfiguredLabel(vesselTypes, activeTypeFilter, "documentation_number", "USCG documentation");
  const serialLabel = resolveConfiguredLabel(vesselTypes, activeTypeFilter, "serial_number", "Manufacturer serial");
  const draftLabel = resolveConfiguredLabel(vesselTypes, activeTypeFilter, "draft_ft", "Draft");
  const makeLabel = resolveConfiguredLabel(vesselTypes, activeTypeFilter, "make", "");
  const modelLabel = resolveConfiguredLabel(vesselTypes, activeTypeFilter, "model", "");
  const makeModelLabel =
    makeLabel && modelLabel && (makeLabel !== "Make" || modelLabel !== "Model")
      ? `${makeLabel} / ${modelLabel}`
      : "Make and model";

  const columns: readonly SortableTableColumn<VesselsDirectoryItem>[] = useMemo(
    () => [
      {
        key: "vessel",
        label: "Vessel",
        locked: true,
        sortable: true,
        render: (v) => (
          <div className="flex items-center gap-3 min-w-0">
            <VesselAvatar vessel={v} mode="admin" size="sm" />
            <div className="min-w-0">
              <div className="flex flex-wrap items-center gap-1.5">
                <span className="font-medium text-tideline-abyss truncate max-w-56">
                  {v.name || "(unnamed)"}
                </span>
                {v.commercial && (
                  <span className="inline-flex items-center rounded-full bg-amber-100 px-2 py-0.5 text-xs font-medium text-amber-800">
                    commercial
                  </span>
                )}
                {v.removedAt && (
                  <span className="inline-flex items-center rounded-full bg-slate-200 px-2 py-0.5 text-xs font-medium text-slate-700">
                    Removed
                  </span>
                )}
              </div>
              <div className="text-xs text-tideline-slate">{v.typeName}</div>
            </div>
          </div>
        ),
      },
      {
        key: "owner",
        label: "Owner",
        sortable: true,
        render: (v) => {
          const label = ownerDisplayName(v);
          if (!v.identityId) {
            return <span className="text-tideline-muted">{label}</span>;
          }
          if (v.ownerMemberId) {
            return (
              <Link
                to={`/console/users/${v.ownerMemberId}`}
                className="text-tideline-abyss underline decoration-tideline-line underline-offset-3 hover:text-tideline-magenta truncate block max-w-44"
              >
                {label}
              </Link>
            );
          }
          return <span className="text-tideline-abyss truncate block max-w-44">{label}</span>;
        },
      },
      {
        key: "loa",
        label: "LOA",
        sortable: true,
        initialSortDirection: "desc",
        tabular: true,
        align: "right",
        render: (v) => <span className="tideline-tabular">{v.lengthFt} ft</span>,
      },
      {
        key: "registration",
        label: regLabel,
        sortable: true,
        render: (v) => {
          const reg = registrationDisplay(v);
          return reg ? (
            <span className="tideline-mono text-xs text-tideline-abyss">{reg}</span>
          ) : (
            <span className="text-tideline-muted">—</span>
          );
        },
      },
      {
        key: "documentation",
        label: documentationLabel,
        defaultVisible: true,
        sortable: false,
        render: (v) =>
          v.documentationNumber ? (
            <span className="tideline-mono text-xs text-tideline-abyss">{v.documentationNumber}</span>
          ) : (
            <span className="text-tideline-muted">—</span>
          ),
      },
      {
        key: "location",
        label: "On",
        sortable: false,
        render: (v) =>
          v.locations.length === 0 ? (
            <span className="text-tideline-muted">—</span>
          ) : (
            <div className="flex flex-wrap gap-1.5">
              {v.locations.map((loc) => (
                <Link
                  key={`${loc.permitId}:${loc.kind}:${loc.label}`}
                  to={loc.href}
                  className="inline-flex items-center rounded-md border border-tideline-line bg-tideline-fog px-2 py-0.5 text-xs font-medium text-tideline-abyss hover:border-tideline-magenta hover:text-tideline-magenta"
                >
                  {loc.label || loc.permitNumber}
                </Link>
              ))}
            </div>
          ),
      },
      {
        key: "insurance",
        label: "Insurance",
        sortable: false,
        render: (v) => {
          const badge = INSURANCE_BADGE[v.insuranceStatus] ?? INSURANCE_BADGE.missing;
          return (
            <div className="space-y-0.5">
              <StateGlyph state={badge.state} label={badge.label} size="sm" />
              {v.insuranceExpiryDate && (
                <div className="text-xs text-tideline-slate tideline-tabular">
                  {formatDay(v.insuranceExpiryDate)}
                </div>
              )}
            </div>
          );
        },
      },
      {
        key: "hullId",
        label: hullLabel,
        defaultVisible: false,
        sortable: false,
        render: (v) =>
          v.hullId ? (
            <span className="tideline-mono text-xs text-tideline-abyss">{v.hullId}</span>
          ) : (
            <span className="text-tideline-muted">—</span>
          ),
      },
      {
        key: "serial",
        label: serialLabel,
        defaultVisible: false,
        sortable: false,
        render: (v) =>
          v.serialNumber ? (
            <span className="tideline-mono text-xs text-tideline-abyss">{v.serialNumber}</span>
          ) : (
            <span className="text-tideline-muted">—</span>
          ),
      },
      {
        key: "draft",
        label: draftLabel,
        defaultVisible: false,
        sortable: true,
        initialSortDirection: "desc",
        tabular: true,
        align: "right",
        render: (v) =>
          v.draftFt != null ? (
            <span className="tideline-tabular">{v.draftFt} ft</span>
          ) : (
            <span className="text-tideline-muted">—</span>
          ),
      },
      {
        key: "makeModel",
        label: makeModelLabel,
        defaultVisible: false,
        sortable: false,
        render: (v) =>
          v.makeModel ? (
            <span className="text-tideline-abyss">{v.makeModel}</span>
          ) : (
            <span className="text-tideline-muted">—</span>
          ),
      },
    ],
    [regLabel, documentationLabel, hullLabel, serialLabel, draftLabel, makeModelLabel, urlState],
  );

  const filterControls = (
    <div className="flex flex-wrap items-center gap-2">
      <label>
        <span className="sr-only">Vessel type filter</span>
        <select
          aria-label="Vessel type filter"
          value={urlState.state.filters.type ?? ""}
          onChange={(e) => urlState.setFilter("type", e.target.value || null)}
          className="min-h-11 rounded-lg border border-tideline-line bg-tideline-paper px-2.5 py-1.5 text-sm text-tideline-abyss"
        >
          <option value="">All types</option>
          {vesselTypes.map((t) => (
            <option key={t.id} value={t.id}>
              {t.name}
            </option>
          ))}
        </select>
      </label>
      <label>
        <span className="sr-only">Insurance filter</span>
        <select
          aria-label="Insurance filter"
          value={urlState.state.filters.insurance ?? ""}
          onChange={(e) => urlState.setFilter("insurance", e.target.value || null)}
          className="min-h-11 rounded-lg border border-tideline-line bg-tideline-paper px-2.5 py-1.5 text-sm text-tideline-abyss"
        >
          <option value="">All insurance</option>
          <option value="valid">Valid</option>
          <option value="expiring">Expiring soon</option>
          <option value="expired">Expired</option>
          <option value="missing">Missing</option>
          <option value="not_needed">Not needed</option>
        </select>
      </label>
      <label>
        <span className="sr-only">Location filter</span>
        <select
          aria-label="Location filter"
          value={urlState.state.filters.location ?? ""}
          onChange={(e) => urlState.setFilter("location", e.target.value || null)}
          className="min-h-11 rounded-lg border border-tideline-line bg-tideline-paper px-2.5 py-1.5 text-sm text-tideline-abyss"
        >
          <option value="">All locations</option>
          <option value="on_location">On a location</option>
          <option value="not_on_location">Not on a location</option>
        </select>
      </label>
      <label>
        <span className="sr-only">Commercial filter</span>
        <select
          aria-label="Commercial filter"
          value={urlState.state.filters.commercial ?? ""}
          onChange={(e) => urlState.setFilter("commercial", e.target.value || null)}
          className="min-h-11 rounded-lg border border-tideline-line bg-tideline-paper px-2.5 py-1.5 text-sm text-tideline-abyss"
        >
          <option value="">All uses</option>
          <option value="true">Commercial</option>
          <option value="false">Recreational</option>
        </select>
      </label>
    </div>
  );

  return (
    <IndexPage<VesselsDirectoryItem, ViewKey>
      title="All vessels"
      pageTitle={false}
      subtitle="Vessels registered or permitted in this municipality."
      storageKey={VESSELS_LIST_KEY}
      exportCsv={{
        path: "/admin/vessels/directory/export",
        noun: { one: "vessel", many: "vessels" },
        filters: directoryExportFilters(urlState.state),
      }}
      onChart
      primaryAction={{ label: "Add vessel", to: "/console/vessels/new" }}
      items={data?.items ?? []}
      meta={data?.meta ?? null}
      columns={columns}
      getRowId={(v) => v.id}
      getRowLabel={(v) => v.name || "(unnamed)"}
      getRowHref={(v) => urlState.getDetailHref(vesselPagePath("admin", v.id))}
      views={VIEWS}
      activeView={urlState.state.view}
      onViewChange={(view) => urlState.setView(view)}
      searchValue={urlState.state.q}
      onSearchChange={(q) => urlState.setQuery(q)}
      searchLabel="Search by boat, registration, hull ID, or owner"
      searchPlaceholder="Search by boat, registration, hull ID, or owner"
      filters={filterControls}
      sort={{
        key: urlState.state.sort === "name" ? "vessel" : urlState.state.sort,
        direction: urlState.state.dir,
      }}
      onSortChange={(next) =>
        urlState.setSort({
          key: (next.key === "vessel" ? "name" : next.key) as SortKey,
          direction: next.direction,
        })
      }
      onPageChange={(page) => urlState.setPage(page)}
      loading={loading}
      error={error}
      onRetry={retry}
      forbidden={forbidden}
      emptyMessage={urlState.state.q ? "No vessels match." : "No vessels."}
      serverPreferences={serverPrefs}
      preferencesError={prefsError}
      onRetryPreferences={loadPreferences}
      onColumnsSave={handleColumnsSave}
      onColumnsReset={handleColumnsReset}
      onDensityChange={handleDensityChange}
      renderPhoneCard={(v) => {
        const badge = INSURANCE_BADGE[v.insuranceStatus] ?? INSURANCE_BADGE.missing;
        const reg = registrationDisplay(v);
        const owner = ownerDisplayName(v);
        return (
          <div className="rounded-xl border border-tideline-line bg-tideline-paper p-3.5 space-y-2">
            <div className="flex items-start justify-between gap-2">
              <div className="flex items-center gap-3 min-w-0">
                <VesselAvatar vessel={v} mode="admin" size="sm" />
                <div className="min-w-0">
                  <Link
                    to={urlState.getDetailHref(vesselPagePath("admin", v.id))}
                    className="inline-flex min-h-11 items-center font-semibold text-tideline-abyss hover:text-tideline-magenta truncate"
                  >
                    {v.name || "(unnamed)"}
                  </Link>
                  <div className="text-xs text-tideline-slate">
                    {v.typeName} · <span className="tideline-tabular">{v.lengthFt} ft</span>
                  </div>
                </div>
              </div>
              <StateGlyph state={badge.state} label={badge.label} size="sm" />
            </div>
            <div className="flex flex-wrap items-center gap-1.5">
              {v.commercial && (
                <span className="inline-flex items-center rounded-full bg-amber-100 px-2 py-0.5 text-xs font-medium text-amber-800">
                  commercial
                </span>
              )}
              {v.removedAt && (
                <span className="inline-flex items-center rounded-full bg-slate-200 px-2 py-0.5 text-xs font-medium text-slate-700">
                  Removed
                </span>
              )}
            </div>
            <div className="text-sm text-tideline-slate truncate">
              {v.ownerMemberId ? (
                <Link
                  to={`/console/users/${v.ownerMemberId}`}
                  className="inline-flex min-h-11 items-center text-tideline-abyss underline decoration-tideline-line underline-offset-3 hover:text-tideline-magenta"
                >
                  {owner}
                </Link>
              ) : (
                <span>{owner}</span>
              )}
            </div>
            <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-tideline-slate">
              <span>
                {regLabel}: {reg ? <span className="tideline-mono text-tideline-abyss">{reg}</span> : "—"}
              </span>
              {v.draftFt != null && (
                <span>
                  {draftLabel}: <span className="tideline-tabular text-tideline-abyss">{v.draftFt} ft</span>
                </span>
              )}
            </div>
            {v.locations.length > 0 && (
              <div className="flex flex-wrap gap-1.5 pt-1">
                {v.locations.map((loc) => (
                  <Link
                    key={`${loc.permitId}:${loc.kind}:${loc.label}`}
                    to={loc.href}
                    className="inline-flex min-h-11 items-center rounded-md border border-tideline-line bg-tideline-fog px-2.5 text-xs font-medium text-tideline-abyss hover:border-tideline-magenta hover:text-tideline-magenta"
                  >
                    {loc.label || loc.permitNumber}
                  </Link>
                ))}
              </div>
            )}
          </div>
        );
      }}
    />
  );
}
