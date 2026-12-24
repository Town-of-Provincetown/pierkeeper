import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useChartRecords } from "../nav/chartRecords";
import { Link } from "react-router";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { useBrand } from "../auth/ui";
import { useFlash } from "../flash/FlashProvider";
import { apiCall, serverMessage } from "../lib/apiCall";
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
import {
  PublicWaitlistEntryControls,
  PublicWaitlistSettingsCard,
  type WaitlistRedactedField,
} from "../waitlists/PublicWaitlistControls";

type WaitlistDirectoryItem = components["schemas"]["WaitlistDirectoryItem"];
type WaitlistDirectoryPage = components["schemas"]["WaitlistDirectoryPage"];

type ViewKey = "all" | "waitlisted" | "offered";
type SortKey = "rank" | "waitingSince" | "applicant" | "vessel" | "queue" | "status";
type FilterKey = "queue" | "publicVisibility";

const WAITLISTS_LIST_KEY = "waitlists";
const PAGE_SIZE = 25;
const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

const VIEWS: readonly IndexPageView<ViewKey>[] = [
  { key: "all", label: "All" },
  { key: "waitlisted", label: "Waitlisted" },
  { key: "offered", label: "Offered" },
];

const URL_CONFIG: IndexUrlConfig<ViewKey, SortKey, FilterKey> = {
  views: ["all", "waitlisted", "offered"],
  defaultView: "all",
  sorts: {
    rank: { defaultDir: "asc" },
    waitingSince: { defaultDir: "asc" },
    applicant: { defaultDir: "asc" },
    vessel: { defaultDir: "asc" },
    queue: { defaultDir: "asc" },
    status: { defaultDir: "asc" },
  },
  defaultSort: "rank",
  defaultDir: "asc",
  filters: {
    queue: { normalize: (raw) => (UUID_RE.test(raw.trim()) ? raw.trim() : "") },
    publicVisibility: { values: ["visible", "suppressed", "redacted"] },
  },
};

const WAITLIST_COLUMN_DESCRIPTORS: readonly ColumnPreferenceDescriptor[] = [
  { key: "rank", locked: true, defaultVisible: true },
  { key: "applicant", locked: false, defaultVisible: true },
  { key: "queue", locked: false, defaultVisible: true },
  { key: "status", locked: false, defaultVisible: true },
  { key: "vessel", locked: false, defaultVisible: true },
  { key: "location", locked: false, defaultVisible: true },
  { key: "waitingSince", locked: false, defaultVisible: true },
  { key: "publicWaitlist", locked: false, defaultVisible: true },
  { key: "rateClass", locked: false, defaultVisible: false },
  { key: "thisSeason", locked: false, defaultVisible: false },
  { key: "offerHistory", locked: false, defaultVisible: false },
];

type PublicOverride = { suppressed: boolean; redactedFields: WaitlistRedactedField[] };

function formatWaitDate(iso?: string | null): string {
  if (!iso) return "Unknown";
  return formatDay(iso.slice(0, 10)) || "Unknown";
}

function entryLabel(item: WaitlistDirectoryItem): string {
  return item.applicantName || item.applicantEmail || item.reference;
}

/**
 * Paged harbormaster waitlists directory on IndexPage (#184, #203).
 * Renders either standalone at /console/waitlists or embedded under /console/permits?tab=waitlists.
 */
export default function AdminWaitlists({ embedded = false }: { embedded?: boolean }) {
  const brand = useBrand();
  const flash = useFlash();
  const urlState = useIndexUrlState<ViewKey, SortKey, FilterKey>(URL_CONFIG);

  const [publicEnabledOverride, setPublicEnabledOverride] = useState<boolean | null>(null);
  const [entryOverrides, setEntryOverrides] = useState<Record<string, PublicOverride>>({});
  const [offeringQueueId, setOfferingQueueId] = useState<string | null>(null);
  const [selectedOfferQueueId, setSelectedOfferQueueId] = useState<string>("");

  const [serverPrefs, setServerPrefs] = useState<TablePreferencePayload | null>(null);
  const [prefsError, setPrefsError] = useState<string | null>(null);
  const prefSeq = useRef(0);
  const userEditedColumnsRef = useRef(false);
  const userEditedDensityRef = useRef(false);
  const currentColumnsRef = useRef<TableColumnPreferences>(
    readColumnPreferences(WAITLISTS_LIST_KEY, WAITLIST_COLUMN_DESCRIPTORS),
  );
  const currentDensityRef = useRef<TableDensity>(readDensityPreference(WAITLISTS_LIST_KEY, "comfortable"));
  const latestPrefsRef = useRef<TablePreferencePayload | null>(null);

  const hasUrlViewRef = useRef(false);
  hasUrlViewRef.current = urlState.searchString.includes("view=");
  const setViewRef = useRef(urlState.setView);
  setViewRef.current = urlState.setView;

  const loadPreferences = useCallback(async () => {
    const seq = ++prefSeq.current;
    try {
      const items = await readServerTablePreferences();
      if (seq !== prefSeq.current) return;
      setPrefsError(null);
      const record = items.find((item) => item.listKey === WAITLISTS_LIST_KEY);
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
      const saved = await saveServerTablePreference(WAITLISTS_LIST_KEY, payload);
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
    const saved = await saveServerTablePreference(WAITLISTS_LIST_KEY, payload);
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
    currentColumnsRef.current = buildDefaultColumnPreferences(WAITLIST_COLUMN_DESCRIPTORS);
    await resetServerTablePreference(WAITLISTS_LIST_KEY);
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

  const activeQueueFilter = singleFilter(urlState.state.filters.queue);
  const activePubVisFilter = singleFilter(urlState.state.filters.publicVisibility);

  const queryParams = useMemo(
    () => ({
      page: urlState.state.page,
      pageSize: PAGE_SIZE,
      q: urlState.state.q,
      view: urlState.state.view,
      sort: urlState.state.sort,
      dir: urlState.state.dir,
      queue: activeQueueFilter,
      publicVisibility: activePubVisFilter,
    }),
    [urlState.state, activeQueueFilter, activePubVisFilter],
  );

  const fetcher = useCallback(
    async (params: typeof queryParams, signal: AbortSignal): Promise<WaitlistDirectoryPage> => {
      const res = await api.GET("/admin/waitlist/directory", {
        params: {
          query: {
            page: params.page,
            pageSize: params.pageSize,
            q: params.q || undefined,
            view: params.view,
            sort: params.sort,
            dir: params.dir,
            queue: params.queue || undefined,
            publicVisibility: params.publicVisibility || undefined,
          },
        },
        signal,
      });
      if (!res.response.ok || !res.data) {
        throw new DirectoryRequestError(
          serverMessage(res.error) ?? "Could not load waitlists.",
          res.response.status,
        );
      }
      setPublicEnabledOverride(null);
      setEntryOverrides({});
      return res.data;
    },
    [],
  );

  const { data, loading, error, forbidden, retry } = useAbortableDirectoryFetch(
    fetcher,
    queryParams,
  );

  const queues = useMemo(() => data?.queues ?? [], [data?.queues]);
  const activeQueue = useMemo(
    () => queues.find((q) => q.id === activeQueueFilter) ?? null,
    [queues, activeQueueFilter],
  );
  const targetOfferQueue = useMemo(() => {
    if (activeQueue) return activeQueue;
    if (queues.length === 1) return queues[0];
    if (selectedOfferQueueId) {
      return queues.find((q) => q.id === selectedOfferQueueId) ?? null;
    }
    return null;
  }, [activeQueue, queues, selectedOfferQueueId]);

  const effectivePublicEnabled = publicEnabledOverride ?? data?.publicEnabled ?? false;

  const items = useMemo<WaitlistDirectoryItem[]>(
    () =>
      (data?.items ?? []).map((item) => {
        const override = entryOverrides[item.id];
        if (!override) return item;
        return {
          ...item,
          suppressed: override.suppressed,
          redactedFields: override.redactedFields,
        };
      }),
    [data?.items, entryOverrides],
  );

  // The chart shows the entries on this page of the list, at the mooring or field they wait for.
  useChartRecords(
    data
      ? {
          kind: "waitlist",
          noun: { one: "waitlist entry", many: "waitlist entries" },
          indexRoute: "/console/waitlists",
          matching: data.meta.total,
          records: items.map((item) => ({
            id: item.id,
            label: entryLabel(item),
            route: `/console/waitlists/${encodeURIComponent(item.id)}`,
            places:
              item.location.id && item.location.kind === "mooring"
                ? [{ mooringId: item.location.id }]
                : item.location.id && item.location.kind === "mooring_field"
                  ? [{ areaId: item.location.id }]
                  : [],
            detail: [item.location.label, item.vesselName].filter(Boolean).join(" · ") || undefined,
          })),
        }
      : null,
  );

  const handleEntryPublicChange = useCallback(
    (applicationId: string, next: PublicOverride) => {
      setEntryOverrides((prev) => ({
        ...prev,
        [applicationId]: next,
      }));
    },
    [],
  );

  const handleOfferNext = useCallback(
    async (permitTypeId: string) => {
      setOfferingQueueId(permitTypeId);
      try {
        await apiCall(
          () =>
            api.POST("/admin/permit-types/{id}/offer-next", {
              params: { path: { id: permitTypeId } },
            }),
          {
            flash,
            success: "Offered to the next person on the waitlist.",
            onSuccess: () => retry(),
          },
        );
      } finally {
        setOfferingQueueId(null);
      }
    },
    [flash, retry],
  );

  const columns: readonly SortableTableColumn<WaitlistDirectoryItem>[] = useMemo(
    () => [
      {
        key: "rank",
        label: "Rank",
        locked: true,
        sortable: true,
        render: (item) => (
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-1.5 tideline-tabular">
              <span className="font-semibold text-tideline-abyss">{`#${item.position}`}</span>
              <span className="text-xs text-tideline-slate">{`of ${item.queueSize}`}</span>
            </div>
            {item.rejectedOffers > 0 && (
              <span className="mt-0.5 inline-block rounded-full bg-tideline-fog px-2 py-0.5 text-[11px] font-medium text-tideline-slate">
                Kept place
              </span>
            )}
          </div>
        ),
      },
      {
        key: "applicant",
        label: "Applicant",
        sortable: true,
        render: (item) => (
          <div className="min-w-0">
            <div className="font-medium text-tideline-abyss truncate max-w-52">
              {entryLabel(item)}
            </div>
            <div className="flex flex-wrap items-center gap-1.5 text-xs text-tideline-slate">
              {item.applicantEmail && item.applicantEmail !== item.applicantName && (
                <span className="truncate max-w-44">{item.applicantEmail}</span>
              )}
              <span className="tideline-mono text-tideline-muted">{item.reference}</span>
            </div>
          </div>
        ),
      },
      {
        key: "queue",
        label: "Queue",
        sortable: true,
        render: (item) => (
          <span className="text-tideline-abyss truncate block max-w-44">{item.permitTypeName}</span>
        ),
      },
      {
        key: "status",
        label: "Status",
        sortable: true,
        render: (item) =>
          item.status === "offered" ? (
            <StateGlyph state="offered" label="Offered" size="sm" />
          ) : (
            <StateGlyph state="asked_for" label="Waitlisted" size="sm" />
          ),
      },
      {
        key: "vessel",
        label: "Vessel",
        sortable: true,
        render: (item) => {
          if (!item.vesselName && item.vesselLengthFt == null) {
            return <span className="text-tideline-muted">—</span>;
          }
          const vesselText = item.vesselName || "Vessel";
          const sizeText = item.vesselLengthFt != null ? `${item.vesselLengthFt} ft` : null;
          return (
            <div className="min-w-0">
              {item.vesselId ? (
                <Link
                  to={`/console/vessels/${encodeURIComponent(item.vesselId)}`}
                  onClick={(e) => e.stopPropagation()}
                  className="text-tideline-abyss underline decoration-tideline-line underline-offset-3 hover:text-tideline-magenta truncate block max-w-44"
                >
                  {vesselText}
                </Link>
              ) : (
                <span className="text-tideline-abyss truncate block max-w-44">{vesselText}</span>
              )}
              {sizeText && (
                <span className="text-xs text-tideline-slate tideline-tabular">
                  {item.vesselTypeName ? `${item.vesselTypeName} · ${sizeText}` : sizeText}
                </span>
              )}
            </div>
          );
        },
      },
      {
        key: "location",
        label: "Location",
        sortable: false,
        render: (item) => {
          if (item.location.kind === "none" || !item.location.label) {
            return <span className="text-tideline-muted">—</span>;
          }
          return (
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="text-tideline-abyss">{item.location.label}</span>
              {item.location.isOffered && (
                <span className="rounded-full bg-tideline-magenta/10 px-2 py-0.5 text-[11px] font-medium text-tideline-magenta">
                  Offered spot
                </span>
              )}
            </div>
          );
        },
      },
      {
        key: "waitingSince",
        label: "Waiting since",
        sortable: true,
        render: (item) => (
          <span
            className={
              item.waitlistedAt
                ? "tideline-tabular text-tideline-abyss"
                : "text-tideline-muted"
            }
          >
            {formatWaitDate(item.waitlistedAt)}
          </span>
        ),
      },
      {
        key: "publicWaitlist",
        label: "Public waitlist",
        sortable: false,
        render: (item) => (
          <PublicWaitlistEntryControls
            entryId={item.id}
            label={entryLabel(item)}
            suppressed={item.suppressed}
            redactedFields={item.redactedFields}
            brand={brand}
            onEntryChange={handleEntryPublicChange}
          />
        ),
      },
      {
        key: "rateClass",
        label: "Rate class",
        defaultVisible: false,
        sortable: false,
        render: () => <span className="text-xs text-tideline-muted">— · Schema pending</span>,
      },
      {
        key: "thisSeason",
        label: "This season",
        defaultVisible: false,
        sortable: false,
        render: () => <span className="text-xs text-tideline-muted">— · Schema pending</span>,
      },
      {
        key: "offerHistory",
        label: "Offer history",
        defaultVisible: false,
        sortable: false,
        render: () => <span className="text-xs text-tideline-muted">— · Schema pending</span>,
      },
    ],
    [brand, handleEntryPublicChange],
  );

  const hasKnownQueue = activeQueueFilter === "" || queues.some((q) => q.id === activeQueueFilter);
  const allQueuesTotal = queues.reduce((acc, q) => acc + q.totalCount, 0);

  const hasActiveSearchOrFilters = Boolean(
    urlState.state.q ||
      activeQueueFilter ||
      activePubVisFilter ||
      urlState.state.view !== "all",
  );

  const emptyMessage =
    !hasActiveSearchOrFilters && data && queues.length === 0
      ? "No permit types have a waitlist enabled."
      : !hasActiveSearchOrFilters && data?.meta.viewCounts.all === 0
        ? "No one waiting."
        : "No waitlist entries match your filters.";

  const filterControls = (
    <div className="flex flex-wrap items-center gap-2">
      <label>
        <span className="sr-only">Queue filter</span>
        <select
          aria-label="Queue filter"
          value={activeQueueFilter}
          onChange={(e) => urlState.setFilter("queue", e.target.value || null)}
          className="min-h-11 rounded-lg border border-tideline-line bg-tideline-paper px-2.5 py-1.5 text-sm text-tideline-abyss sm:min-h-10"
        >
          <option value="">All queues</option>
          {!hasKnownQueue && <option value={activeQueueFilter}>{activeQueueFilter}</option>}
          {queues.map((q) => (
            <option key={q.id} value={q.id}>
              {q.name}
            </option>
          ))}
        </select>
      </label>
      <label>
        <span className="sr-only">Public visibility filter</span>
        <select
          aria-label="Public visibility filter"
          value={activePubVisFilter}
          onChange={(e) => urlState.setFilter("publicVisibility", e.target.value || null)}
          className="min-h-11 rounded-lg border border-tideline-line bg-tideline-paper px-2.5 py-1.5 text-sm text-tideline-abyss sm:min-h-10"
        >
          <option value="">All visibility</option>
          <option value="visible">Publicly visible</option>
          <option value="redacted">Partially redacted</option>
          <option value="suppressed">Suppressed</option>
        </select>
      </label>
    </div>
  );

  const clearBanner =
    !loading &&
    !error &&
    data &&
    items.length === 0 &&
    hasActiveSearchOrFilters ? (
      <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-tideline-line bg-tideline-paper px-3 py-2 text-sm text-tideline-slate">
        <span>No waitlist entries match the active filters.</span>
        <button
          type="button"
          onClick={() => urlState.clearFilters()}
          className="min-h-11 font-medium text-tideline-abyss underline underline-offset-3 hover:text-tideline-magenta sm:min-h-0"
        >
          Clear filters
        </button>
      </div>
    ) : null;

  const queueTabs =
    !forbidden && data && queues.length > 0 ? (
      <div className="flex flex-wrap items-center justify-between gap-3 border-b border-tideline-line pb-2.5">
        <nav aria-label="Waitlist queues" className="flex flex-wrap items-center gap-1.5">
          <button
            type="button"
            aria-current={activeQueueFilter === "" ? "page" : undefined}
            onClick={() => urlState.setFilter("queue", null)}
            className={`inline-flex min-h-11 items-center gap-1.5 rounded-lg border px-3 py-1.5 text-sm font-medium transition-colors sm:min-h-9 ${
              activeQueueFilter === ""
                ? "border-tideline-abyss bg-tideline-abyss text-tideline-paper"
                : "border-tideline-line bg-tideline-paper text-tideline-abyss hover:bg-tideline-fog"
            }`}
          >
            <span>All queues</span>
            <span className="tideline-tabular text-xs opacity-80">{allQueuesTotal}</span>
          </button>
          {queues.map((q) => {
            const isCurrent = q.id === activeQueueFilter;
            return (
              <button
                key={q.id}
                type="button"
                aria-current={isCurrent ? "page" : undefined}
                onClick={() => urlState.setFilter("queue", q.id)}
                className={`inline-flex min-h-11 items-center gap-1.5 rounded-lg border px-3 py-1.5 text-sm font-medium transition-colors sm:min-h-9 ${
                  isCurrent
                    ? "border-tideline-abyss bg-tideline-abyss text-tideline-paper"
                    : "border-tideline-line bg-tideline-paper text-tideline-abyss hover:bg-tideline-fog"
                }`}
              >
                <span>{q.name}</span>
                <span className="tideline-tabular text-xs opacity-80">{q.totalCount}</span>
                {q.waitlistMode === "none" && (
                  <span className="text-xs opacity-75">(Closed)</span>
                )}
              </button>
            );
          })}
        </nav>

        {!activeQueue && queues.length > 1 && (
          <div className="flex flex-wrap items-center gap-2">
            <label className="sr-only" htmlFor="waitlist-offer-queue-select">
              Select queue for Offer to next
            </label>
            <select
              id="waitlist-offer-queue-select"
              aria-label="Queue for Offer to next"
              value={selectedOfferQueueId}
              onChange={(e) => setSelectedOfferQueueId(e.target.value)}
              className="min-h-11 rounded-lg border border-tideline-line bg-tideline-paper px-2.5 py-1.5 text-sm text-tideline-abyss sm:min-h-9"
            >
              <option value="">Choose queue to offer next…</option>
              {queues.map((q) => (
                <option key={q.id} value={q.id}>
                  {`${q.name} (${q.waitlistedCount} waiting)`}
                </option>
              ))}
            </select>
          </div>
        )}
      </div>
    ) : null;

  const aboveTable =
    !forbidden && data ? (
      <div className="space-y-3">
        <PublicWaitlistSettingsCard
          brand={brand}
          enabled={effectivePublicEnabled}
          onChange={setPublicEnabledOverride}
        />
        {queueTabs}
        {clearBanner}
      </div>
    ) : clearBanner;

  const primaryAction =
    !forbidden && targetOfferQueue
      ? {
          label: offeringQueueId === targetOfferQueue.id ? "Offering…" : "Offer to next",
          onClick: () => void handleOfferNext(targetOfferQueue.id),
          disabled: offeringQueueId !== null || targetOfferQueue.waitlistedCount === 0,
          ariaLabel: `Offer to next in ${targetOfferQueue.name}`,
        }
      : undefined;

  return (
    <IndexPage<WaitlistDirectoryItem, ViewKey>
      title={embedded ? "Waitlists" : "Waitlists"}
      pageTitle={embedded ? false : "Waitlists"}
      subtitle={
        embedded
          ? undefined
          : "Full-queue FIFO order across permits, spot offers, and public waitlist visibility."
      }
      onChart
      backLink={embedded ? undefined : { to: "/console", label: "Console" }}
      primaryAction={primaryAction}
      storageKey={WAITLISTS_LIST_KEY}
      exportCsv={{
        path: "/admin/waitlist/directory/export",
        noun: { one: "waitlist entry", many: "waitlist entries" },
        filters: directoryExportFilters(urlState.state),
      }}
      aboveTable={aboveTable}
      items={items}
      meta={data?.meta ?? null}
      columns={columns}
      getRowId={(item) => item.id}
      getRowLabel={(item) => entryLabel(item)}
      getRowHref={(item) => urlState.getDetailHref(`/console/waitlists/${encodeURIComponent(item.id)}`)}
      views={VIEWS}
      activeView={urlState.state.view}
      onViewChange={(view) => urlState.setView(view)}
      viewsLabel="Waitlist statuses"
      searchValue={urlState.state.q}
      onSearchChange={(q) => urlState.setQuery(q)}
      searchLabel="Search applicants, vessels, locations, or references"
      searchPlaceholder="Search applicants, vessels, locations, or references"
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
      className={embedded ? "p-0 sm:p-0 min-h-0" : undefined}
      renderPhoneCard={(item) => {
        const label = entryLabel(item);
        return (
          <div className="space-y-2.5 rounded-xl border border-tideline-line bg-tideline-paper p-3.5">
            <div className="flex items-start justify-between gap-2">
              <div className="min-w-0">
                <Link
                  to={urlState.getDetailHref(`/console/waitlists/${encodeURIComponent(item.id)}`)}
                  className="inline-flex min-h-11 items-center gap-2 font-semibold text-tideline-abyss hover:text-tideline-magenta break-words"
                >
                  <span className="tideline-tabular">{`#${item.position}`}</span>
                  <span>{label}</span>
                </Link>
                <p className="text-xs text-tideline-slate">
                  {`${item.permitTypeName} · #${item.position} of ${item.queueSize}`}
                </p>
              </div>
              {item.status === "offered" ? (
                <StateGlyph state="offered" label="Offered" size="sm" />
              ) : (
                <StateGlyph state="asked_for" label="Waitlisted" size="sm" />
              )}
            </div>

            <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-tideline-slate">
              {item.vesselName && (
                <span>
                  {item.vesselName}
                  {item.vesselLengthFt != null ? ` (${item.vesselLengthFt} ft)` : ""}
                </span>
              )}
              {item.location.label && (
                <span>
                  {item.location.label}
                  {item.location.isOffered ? " · Offered spot" : ""}
                </span>
              )}
              <span className="tideline-tabular">
                {`Waiting since ${formatWaitDate(item.waitlistedAt)}`}
              </span>
            </div>

            <PublicWaitlistEntryControls
              entryId={item.id}
              label={label}
              suppressed={item.suppressed}
              redactedFields={item.redactedFields}
              brand={brand}
              onEntryChange={handleEntryPublicChange}
            />
          </div>
        );
      }}
    />
  );
}
