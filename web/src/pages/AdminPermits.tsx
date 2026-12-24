import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useChartRecords } from "../nav/chartRecords";
import { Link, useNavigate } from "react-router";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import type { PermitInvoiceSelectionMeta } from "../invoice/SendSelectedInvoicesPage";
import { apiCall, serverMessage } from "../lib/apiCall";
import { createBulkSelectionHandoff, useBulkDirectorySelection } from "../lib/bulkSelection";
import { formatPeriod, money } from "../lib/format";
import {
  directoryExportFilters,
  DirectoryRequestError,
  useAbortableDirectoryFetch,
  useIndexUrlState,
  type IndexUrlConfig,
} from "../lib/indexUrlState";
import { useContextSlug } from "../tenant/context";
import { IndexPage, type IndexPageView } from "../ui/IndexPage";
import { PermitActions } from "../ui/PermitActions";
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
import { PermitStatusBadge, StatusBadge } from "./MyApplications";

type PermitsDirectoryItem = components["schemas"]["PermitsDirectoryItem"];
type PermitsDirectoryPage = components["schemas"]["PermitsDirectoryPage"];
type PermitDirectoryStageFilter = components["schemas"]["PermitDirectoryStageFilter"];
type PermitsDirectoryTypeOption = components["schemas"]["PermitsDirectoryTypeOption"];

type ViewKey = "needs_action" | "payment_due" | "active" | "ending_soon" | "all";
type SortKey = "createdAt" | "holder" | "type" | "status" | "permitNumber" | "balance" | "periodEnd";
type FilterKey = "type" | "stage" | "year";

const PERMITS_LIST_KEY = "permits";
const PAGE_SIZE = 25;
const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const YEAR_RE = /^(?:19|20)\d{2}$/;

const STAGE_OPTIONS: readonly { value: PermitDirectoryStageFilter; label: string }[] = [
  { value: "in_review", label: "In review" },
  { value: "waitlisted", label: "Waitlisted" },
  { value: "active", label: "Active" },
  { value: "pending_number", label: "Pending #" },
  { value: "payment_required", label: "Payment required" },
  { value: "payment_failed", label: "Payment failed" },
  { value: "conditional", label: "Conditional" },
  { value: "expired", label: "Expired" },
  { value: "revoked", label: "Revoked" },
  { value: "rejected", label: "Rejected" },
  { value: "withdrawn", label: "Withdrawn" },
];

const STAGE_VALUES = STAGE_OPTIONS.map((o) => o.value);

const PERMITS_URL_CONFIG: IndexUrlConfig<ViewKey, SortKey, FilterKey> = {
  views: ["needs_action", "payment_due", "active", "ending_soon", "all"],
  defaultView: "needs_action",
  sorts: {
    createdAt: { defaultDir: "desc" },
    holder: { defaultDir: "asc" },
    type: { defaultDir: "asc" },
    status: { defaultDir: "asc" },
    permitNumber: { defaultDir: "asc" },
    balance: { defaultDir: "desc" },
    periodEnd: { defaultDir: "asc" },
  },
  defaultSort: "createdAt",
  defaultDir: "desc",
  filters: {
    type: { normalize: (raw) => (UUID_RE.test(raw.trim()) ? raw.trim() : null) },
    stage: { values: STAGE_VALUES },
    year: { normalize: (raw) => (YEAR_RE.test(raw.trim()) ? raw.trim() : null) },
  },
};

const PERMITS_COLUMN_DESCRIPTORS: readonly ColumnPreferenceDescriptor[] = [
  { key: "record", locked: true, defaultVisible: true },
  { key: "holder", locked: false, defaultVisible: true },
  { key: "type", locked: false, defaultVisible: true },
  { key: "stage", locked: false, defaultVisible: true },
  { key: "payment", locked: false, defaultVisible: true },
  { key: "term", locked: false, defaultVisible: true },
  { key: "location", locked: false, defaultVisible: false },
  { key: "vessel", locked: false, defaultVisible: false },
  { key: "season", locked: false, defaultVisible: false },
  { key: "rateClass", locked: false, defaultVisible: false },
  { key: "actions", locked: false, defaultVisible: true },
];

const ACTION_ROUTES = {
  approve: (id: string, permitNumber: string) =>
    api.POST("/admin/applications/{id}/grant", { params: { path: { id } }, body: { permitNumber } }),
  waitlist: (id: string) => api.POST("/admin/applications/{id}/waitlist", { params: { path: { id } } }),
  reject: (id: string) => api.POST("/admin/applications/{id}/reject", { params: { path: { id } } }),
} as const;

type ActionVerb = keyof typeof ACTION_ROUTES;

const APPLICATION_ACTIONS: Record<string, readonly { label: string; verb: ActionVerb }[]> = {
  submitted: [
    { label: "Approve", verb: "approve" },
    { label: "Waitlist", verb: "waitlist" },
    { label: "Reject", verb: "reject" },
  ],
  under_review: [
    { label: "Approve", verb: "approve" },
    { label: "Waitlist", verb: "waitlist" },
    { label: "Reject", verb: "reject" },
  ],
  approved: [
    { label: "Approve", verb: "approve" },
    { label: "Reject", verb: "reject" },
  ],
};

function singleFilter(value: string | readonly string[] | undefined): string {
  return Array.isArray(value) ? (value[0] ?? "") : typeof value === "string" ? value : "";
}

function recordHeadline(item: PermitsDirectoryItem): string {
  if (item.permitNumber) return `Permit #${item.permitNumber}`;
  if (item.reference) return `#${item.reference}`;
  return "Permit record";
}

function recordSelectionLabel(item: PermitsDirectoryItem): string {
  const person = item.holderName || item.holderEmail || "Unknown applicant";
  const code = item.permitNumber || item.reference || "";
  return `${item.permitTypeName}${code ? ` ${code}` : ""} for ${person}`;
}

function recordRowLabel(item: PermitsDirectoryItem): string {
  return `Open ${recordSelectionLabel(item)}`;
}

function feeSummary(item: PermitsDirectoryItem): string | null {
  if (item.feeCents == null) return null;
  const label = item.feeEstimated ? `Estimated fee ${money(item.feeCents)}` : `Fee ${money(item.feeCents)}`;
  if (item.paidCents > 0 && item.balanceCents > 0) {
    return `${label} · ${money(item.paidCents)} paid · ${money(item.balanceCents)} due`;
  }
  return label;
}

function PermitDirectoryRowActions({
  item,
  brand,
  onDone,
}: {
  item: PermitsDirectoryItem;
  brand: string;
  onDone: () => void;
}) {
  const flash = useFlash();
  const [granting, setGranting] = useState(false);
  const [draft, setDraft] = useState("");
  const [busy, setBusy] = useState(false);

  const decisions =
    item.statusKind === "application" && item.applicationId
      ? APPLICATION_ACTIONS[item.status] ?? []
      : [];
  const pendingNumber =
    item.statusKind === "permit" && item.status === "active" && !item.permitNumber && Boolean(item.permitId);
  const revocable =
    item.statusKind === "permit" && item.status === "active" && Boolean(item.permitId);

  if (decisions.length === 0 && !pendingNumber && !revocable) return null;

  const personLabel = item.holderName || item.holderEmail || "holder";
  const btnCls =
    "min-h-11 rounded-md border bg-tideline-paper px-2.5 py-1 text-xs font-medium transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta sm:min-h-8";

  async function act(verb: ActionVerb, permitNumber = "") {
    if (!item.applicationId) return;
    const errorMap: Record<number, string> = {
      422:
        verb === "approve"
          ? "That spot is no longer placeable. Open the application to move the pin or propose a new spot."
          : "That action is not allowed from the current status.",
    };
    if (verb !== "approve") {
      errorMap[409] = "That action is not allowed from the current status.";
    }
    setBusy(true);
    await apiCall(
      () =>
        verb === "approve"
          ? ACTION_ROUTES.approve(item.applicationId as string, permitNumber)
          : ACTION_ROUTES[verb](item.applicationId as string),
      {
        flash,
        success: verb === "approve" ? "Permit granted." : "Application updated.",
        errors: errorMap,
        onSuccess: () => {
          setGranting(false);
          setDraft("");
          onDone();
        },
      },
    );
    setBusy(false);
  }

  async function assignNumber() {
    if (!item.permitId || !draft.trim()) return;
    setBusy(true);
    await apiCall(
      () =>
        api.POST("/admin/permits/{id}/assign-number", {
          params: { path: { id: item.permitId as string } },
          body: { permitNumber: draft.trim() },
        }),
      {
        flash,
        success: "Permit number assigned.",
        onSuccess: () => {
          setDraft("");
          onDone();
        },
      },
    );
    setBusy(false);
  }

  return (
    <div
      className="flex flex-wrap items-center gap-1.5"
      onClick={(e) => e.stopPropagation()}
    >
      {granting && item.applicationId ? (
        <>
          <input
            type="text"
            autoFocus
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && draft.trim() && !busy) {
                void act("approve", draft.trim());
              }
            }}
            placeholder={item.isMooring ? "Permit number (e.g. M-2026-014)" : "Permit number"}
            aria-label="Permit number"
            className="min-h-11 rounded-md border border-tideline-line bg-tideline-paper px-2.5 py-1 text-xs text-tideline-abyss sm:min-h-8"
          />
          <button
            type="button"
            disabled={!draft.trim() || busy}
            onClick={() => void act("approve", draft.trim())}
            className="min-h-11 rounded-md border border-transparent bg-tideline-magenta px-3 py-1 text-xs font-semibold text-white disabled:opacity-40 sm:min-h-8"
          >
            Grant
          </button>
          <button
            type="button"
            disabled={busy}
            onClick={() => {
              setGranting(false);
              setDraft("");
            }}
            className="min-h-11 px-2 text-xs text-tideline-slate hover:text-tideline-abyss sm:min-h-8"
          >
            Cancel
          </button>
        </>
      ) : (
        <>
          {decisions.map((d) => (
            <button
              key={d.verb}
              type="button"
              disabled={busy}
              onClick={() => (d.verb === "approve" ? setGranting(true) : void act(d.verb))}
              className={btnCls}
              style={{ color: brand, borderColor: brand }}
            >
              {d.label}
            </button>
          ))}
          {pendingNumber && (
            <>
              <input
                type="text"
                value={draft}
                onChange={(e) => setDraft(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter" && draft.trim() && !busy) {
                    void assignNumber();
                  }
                }}
                placeholder={item.isMooring ? "Permit number (e.g. M-2026-014)" : "Permit number"}
                aria-label={`Assign permit number for ${personLabel}`}
                className="min-h-11 rounded-md border border-tideline-line bg-tideline-paper px-2.5 py-1 text-xs text-tideline-abyss sm:min-h-8"
              />
              <button
                type="button"
                disabled={!draft.trim() || busy}
                onClick={() => void assignNumber()}
                className="min-h-11 rounded-md border border-transparent px-3 py-1 text-xs font-semibold text-white disabled:opacity-40 sm:min-h-8"
                style={{ backgroundColor: brand }}
              >
                Assign #
              </button>
            </>
          )}
          {revocable && item.permitId && (
            <PermitActions
              permitId={item.permitId}
              paymentState={item.paymentState ?? undefined}
              paidCents={item.paidCents}
              onDone={onDone}
            />
          )}
        </>
      )}
    </div>
  );
}

/**
 * Unified paged Permits tab rendered on IndexPage inside AdminConsole (#182, #201).
 */
export function RecordsRegistry({
  brand,
  onMutation,
}: {
  brand: string;
  onMutation?: () => void;
}) {
  const navigate = useNavigate();
  const slug = useContextSlug();
  const urlState = useIndexUrlState<ViewKey, SortKey, FilterKey>(PERMITS_URL_CONFIG);
  const selection = useBulkDirectorySelection<PermitInvoiceSelectionMeta>("permits");
  const hasRestoredSelectionRef = useRef(selection.hasRestoredSelection);
  hasRestoredSelectionRef.current = selection.hasRestoredSelection;

  const [serverPrefs, setServerPrefs] = useState<TablePreferencePayload | null>(null);
  const [prefsError, setPrefsError] = useState<string | null>(null);
  const prefSeq = useRef(0);
  const userEditedColumnsRef = useRef(false);
  const userEditedDensityRef = useRef(false);
  const currentColumnsRef = useRef<TableColumnPreferences>(
    readColumnPreferences(PERMITS_LIST_KEY, PERMITS_COLUMN_DESCRIPTORS),
  );
  const currentDensityRef = useRef<TableDensity>(
    readDensityPreference(PERMITS_LIST_KEY, "comfortable"),
  );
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
      const record = items.find((item) => item.listKey === PERMITS_LIST_KEY);
      if (!record) return;
      const hydrated: TablePreferencePayload = {
        schemaVersion: record.schemaVersion,
        columns: record.columns,
        density: record.density,
        activeView: record.activeView,
        savedViews: record.savedViews,
      };
      if (userEditedColumnsRef.current) hydrated.columns = currentColumnsRef.current;
      if (userEditedDensityRef.current) hydrated.density = currentDensityRef.current;
      latestPrefsRef.current = hydrated;
      setServerPrefs(hydrated);
      if (
        !hasUrlViewRef.current &&
        !hasRestoredSelectionRef.current &&
        record.activeView &&
        PERMITS_URL_CONFIG.views.includes(record.activeView as ViewKey)
      ) {
        setViewRef.current(record.activeView as ViewKey, { replace: true });
      }
    } catch (e) {
      if (seq !== prefSeq.current) return;
      setPrefsError(e instanceof Error ? e.message : "Could not load table preferences.");
    }
  }, []);

  useEffect(() => {
    void loadPreferences();
  }, [loadPreferences]);

  function buildPreferencePayload(patch: Partial<TablePreferencePayload>): TablePreferencePayload {
    const base = latestPrefsRef.current;
    return {
      schemaVersion: 1,
      columns: patch.columns ?? base?.columns ?? currentColumnsRef.current,
      density: patch.density ?? base?.density ?? currentDensityRef.current,
      activeView: patch.activeView !== undefined ? patch.activeView : base?.activeView,
      savedViews: patch.savedViews !== undefined ? patch.savedViews : base?.savedViews,
    };
  }

  async function persistToolbarPreference(payload: TablePreferencePayload, seq: number) {
    try {
      const saved = await saveServerTablePreference(PERMITS_LIST_KEY, payload);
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
    const saved = await saveServerTablePreference(PERMITS_LIST_KEY, payload);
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
    currentColumnsRef.current = buildDefaultColumnPreferences(PERMITS_COLUMN_DESCRIPTORS);
    await resetServerTablePreference(PERMITS_LIST_KEY);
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

  const activeType = singleFilter(urlState.state.filters.type);
  const activeStage = singleFilter(urlState.state.filters.stage);
  const activeYear = singleFilter(urlState.state.filters.year);

  const queryParams = useMemo(
    () => ({
      page: urlState.state.page,
      pageSize: PAGE_SIZE,
      q: urlState.state.q,
      view: urlState.state.view,
      sort: urlState.state.sort,
      dir: urlState.state.dir,
      type: activeType,
      stage: activeStage,
      year: activeYear,
    }),
    [urlState.state, activeType, activeStage, activeYear],
  );

  const fetcher = useCallback(
    async (params: typeof queryParams, signal: AbortSignal): Promise<PermitsDirectoryPage> => {
      const res = await api.GET("/admin/permits/directory", {
        params: {
          query: {
            page: params.page,
            pageSize: params.pageSize,
            q: params.q || undefined,
            view: params.view,
            sort: params.sort,
            dir: params.dir,
            type: params.type || undefined,
            stage: params.stage || undefined,
            year: params.year || undefined,
          },
        },
        signal,
      });
      if (!res.response.ok || !res.data) {
        throw new DirectoryRequestError(
          serverMessage(res.error) ?? "Could not load permit registry.",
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

  // The chart shows the permits on this page of the list, at their mooring or mooring field.
  useChartRecords(
    data
      ? {
          kind: "permit",
          noun: { one: "permit", many: "permits" },
          indexRoute: "/console/permits",
          matching: data.meta.total,
          records: data.items.map((item) => ({
            id: item.key,
            label: item.spotLabel || recordHeadline(item),
            route: item.href,
            places: item.mooringId
              ? [{ mooringId: item.mooringId }]
              : item.mooringFieldId
                ? [{ areaId: item.mooringFieldId }]
                : [],
            detail: [item.holderName || item.holderEmail, item.vesselName, item.permitNumber].filter(Boolean).join(" · ") || undefined,
          })),
        }
      : null,
  );

  useEffect(() => {
    const items = data?.items;
    if (!items || items.length === 0) return;
    selection.rememberRows(
      items,
      (item) => item.key,
      (item) => ({
        permitId: item.permitId ?? null,
        applicationId: item.applicationId ?? null,
        label: recordHeadline(item),
        holderName: item.holderName || item.holderEmail || "",
        permitTypeName: item.permitTypeName,
      }),
    );
  }, [data?.items, selection.rememberRows]);

  const handleSendInvoices = useCallback(
    (ids: readonly string[]) => {
      if (ids.length === 0) return;
      const { locationState } = createBulkSelectionHandoff<PermitInvoiceSelectionMeta>({
        tenantSlug: slug,
        directory: "permits",
        action: "send_invoices",
        selectedRowIds: ids,
        metaByRowId: selection.getSelectedMeta(ids),
        returnTo: urlState.returnTo,
        fallbackReturnTo: "/console/permits?tab=permits",
      });
      navigate("/console/invoices/send-selected", { state: locationState });
    },
    [navigate, selection.getSelectedMeta, slug, urlState.returnTo],
  );

  const handleActionDone = useCallback(() => {
    retry();
    onMutation?.();
  }, [retry, onMutation]);

  const [knownTypes, setKnownTypes] = useState<readonly PermitsDirectoryTypeOption[]>([]);
  const [knownYears, setKnownYears] = useState<readonly number[]>([]);
  useEffect(() => {
    if (data?.filterOptions.permitTypes.length) {
      setKnownTypes(data.filterOptions.permitTypes);
    }
    if (data?.filterOptions.years.length) {
      setKnownYears(data.filterOptions.years);
    }
  }, [data?.filterOptions]);

  const typeOptions = data?.filterOptions.permitTypes.length ? data.filterOptions.permitTypes : knownTypes;
  const yearOptions = data?.filterOptions.years.length ? data.filterOptions.years : knownYears;

  const views: readonly IndexPageView<ViewKey>[] = useMemo(() => {
    const counts = data?.meta?.viewCounts;
    return [
      { key: "needs_action", label: "Needs your action", count: counts?.needs_action },
      { key: "payment_due", label: "Payment due", count: counts?.payment_due },
      { key: "active", label: "Active", count: counts?.active },
      { key: "ending_soon", label: "Ending in 30 days", count: counts?.ending_soon },
      { key: "all", label: "All", count: counts?.all },
    ];
  }, [data?.meta?.viewCounts]);

  const columns: readonly SortableTableColumn<PermitsDirectoryItem>[] = useMemo(
    () => [
      {
        key: "record",
        label: "Record",
        locked: true,
        sortable: true,
        sortKey: "permitNumber",
        render: (item) => {
          const pendingNum =
            item.statusKind === "permit" && item.status === "active" && !item.permitNumber;
          return (
            <div className="min-w-0 space-y-0.5">
              <div className="flex flex-wrap items-center gap-1.5">
                <span className="font-medium text-tideline-abyss tideline-mono">
                  {recordHeadline(item)}
                </span>
                {pendingNum && (
                  <span className="inline-flex items-center rounded-full border border-amber-300 bg-amber-50 px-2 py-0.5 text-xs font-medium text-amber-900">
                    Pending #
                  </span>
                )}
                {item.conditional && (
                  <span className="inline-flex items-center rounded-full border border-tideline-line bg-tideline-fog px-2 py-0.5 text-xs font-medium text-tideline-slate">
                    Conditional
                  </span>
                )}
              </div>
              <p className="text-xs text-tideline-slate">{item.next}</p>
            </div>
          );
        },
      },
      {
        key: "holder",
        label: "Holder",
        sortable: true,
        sortKey: "holder",
        render: (item) => (
          <div className="min-w-0 space-y-0.5">
            {item.holderUserId ? (
              <Link
                to={`/console/users/${encodeURIComponent(item.holderUserId)}`}
                onClick={(e) => e.stopPropagation()}
                className="font-medium text-tideline-abyss hover:text-tideline-magenta hover:underline truncate block"
              >
                {item.holderName || item.holderEmail}
              </Link>
            ) : (
              <span className="font-medium text-tideline-abyss truncate block">
                {item.holderName || item.holderEmail || "—"}
              </span>
            )}
            {item.holderEmail && item.holderName && (
              <div className="text-xs text-tideline-slate truncate">{item.holderEmail}</div>
            )}
          </div>
        ),
      },
      {
        key: "type",
        label: "Type",
        sortable: true,
        sortKey: "type",
        render: (item) => <span className="text-sm text-tideline-abyss">{item.permitTypeName}</span>,
      },
      {
        key: "stage",
        label: "Stage",
        sortable: true,
        sortKey: "status",
        render: (item) => (
          <div className="flex flex-wrap items-center gap-1.5">
            {item.statusKind === "permit" ? (
              <PermitStatusBadge status={item.status} />
            ) : (
              <StatusBadge status={item.status} />
            )}
            {item.waitlistPosition != null && item.waitlistSize != null && (
              <span className="text-xs text-tideline-slate tideline-tabular">
                {`#${item.waitlistPosition} of ${item.waitlistSize}`}
              </span>
            )}
          </div>
        ),
      },
      {
        key: "payment",
        label: "Payment",
        sortable: true,
        sortKey: "balance",
        align: "right",
        render: (item) => {
          const feeText = feeSummary(item);
          return (
            <div className="text-right space-y-0.5 tideline-tabular">
              <div>
                {item.paymentFailed ? (
                  <span className="inline-flex items-center rounded-full border border-rose-200 bg-rose-50 px-2 py-0.5 text-xs font-medium text-rose-900">
                    Payment failed
                  </span>
                ) : item.paymentState === "refunded" ? (
                  <span className="inline-flex items-center rounded-full border border-tideline-line bg-tideline-fog px-2 py-0.5 text-xs font-medium text-tideline-slate">
                    Refunded
                  </span>
                ) : item.paymentState === "open" ? (
                  <span className="text-xs font-semibold text-tideline-magenta">
                    {`${money(item.balanceCents)} due`}
                  </span>
                ) : item.paymentState === "paid" ? (
                  <span className="text-xs font-medium text-tideline-abyss">Paid</span>
                ) : item.paymentState === "unbilled" ? (
                  <span className="text-xs text-tideline-slate">Not billed</span>
                ) : (
                  <span className="text-xs text-tideline-muted">—</span>
                )}
              </div>
              {feeText && <div className="text-xs text-tideline-slate">{feeText}</div>}
            </div>
          );
        },
      },
      {
        key: "term",
        label: "Term",
        sortable: true,
        sortKey: "periodEnd",
        render: (item) => (
          <span className="text-sm text-tideline-slate tideline-tabular">
            {item.periodStart || item.periodEnd
              ? formatPeriod(item.periodStart, item.periodEnd)
              : item.year != null
                ? String(item.year)
                : "—"}
          </span>
        ),
      },
      {
        key: "location",
        label: "Location",
        sortable: false,
        defaultVisible: false,
        render: (item) => <span className="text-sm text-tideline-slate">{item.spotLabel || "—"}</span>,
      },
      {
        key: "vessel",
        label: "Vessel",
        sortable: false,
        defaultVisible: false,
        render: (item) =>
          item.vesselName ? (
            <span className="text-sm text-tideline-slate tideline-tabular">
              {item.vesselName}
              {item.vesselLengthFt != null ? ` · ${item.vesselLengthFt} ft` : ""}
            </span>
          ) : (
            <span className="text-tideline-muted">—</span>
          ),
      },
      {
        key: "season",
        label: "Season",
        sortable: false,
        defaultVisible: false,
        render: () => <span className="text-tideline-muted">—</span>,
      },
      {
        key: "rateClass",
        label: "Rate class",
        sortable: false,
        defaultVisible: false,
        render: () => <span className="text-tideline-muted">—</span>,
      },
      {
        key: "actions",
        label: "Actions",
        sortable: false,
        render: (item) => (
          <PermitDirectoryRowActions item={item} brand={brand} onDone={handleActionDone} />
        ),
      },
    ],
    [brand, handleActionDone],
  );

  const filterControls = (
    <div className="flex flex-wrap items-center gap-2">
      <label>
        <span className="sr-only">Filter by permit type</span>
        <select
          aria-label="Filter by permit type"
          value={activeType}
          onChange={(e) => urlState.setFilter("type", e.target.value || null)}
          className="min-h-11 rounded-lg border border-tideline-line bg-tideline-paper px-2.5 py-1.5 text-sm text-tideline-abyss"
        >
          <option value="">All types</option>
          {typeOptions.map((pt) => (
            <option key={pt.id} value={pt.id}>
              {pt.name}
            </option>
          ))}
        </select>
      </label>

      <label>
        <span className="sr-only">Filter by stage</span>
        <select
          aria-label="Filter by stage"
          value={activeStage}
          onChange={(e) => urlState.setFilter("stage", e.target.value || null)}
          className="min-h-11 rounded-lg border border-tideline-line bg-tideline-paper px-2.5 py-1.5 text-sm text-tideline-abyss"
        >
          <option value="">All stages</option>
          {STAGE_OPTIONS.map((opt) => (
            <option key={opt.value} value={opt.value}>
              {opt.label}
            </option>
          ))}
        </select>
      </label>

      <label>
        <span className="sr-only">Filter by year</span>
        <select
          aria-label="Filter by year"
          value={activeYear}
          onChange={(e) => urlState.setFilter("year", e.target.value || null)}
          className="min-h-11 rounded-lg border border-tideline-line bg-tideline-paper px-2.5 py-1.5 text-sm text-tideline-abyss"
        >
          <option value="">All years</option>
          {yearOptions.map((y) => (
            <option key={y} value={String(y)}>
              {y}
            </option>
          ))}
        </select>
      </label>
    </div>
  );

  return (
    <IndexPage<PermitsDirectoryItem, ViewKey>
      title="Permits"
      pageTitle={false}
      subtitle="Applications and granted permits across every status."
      storageKey={PERMITS_LIST_KEY}
      exportCsv={{
        path: "/admin/permits/directory/export",
        noun: { one: "permit record", many: "permit records" },
        filters: directoryExportFilters(urlState.state),
        // A row key is an application id, or "permit-" and the id of a permit without one.
        recordIds: (keys) => keys.map((key) => key.replace(/^permit-/, "")),
      }}
      onChart
      className="p-0 sm:p-0 min-h-0"
      items={data?.items ?? []}
      meta={data?.meta ?? null}
      columns={columns}
      getRowId={(item) => item.key}
      getRowLabel={recordSelectionLabel}
      getRowHref={(item) => urlState.getDetailHref(item.href)}
      selectable
      selectedIds={selection.selectedIds}
      onSelectionChange={selection.setSelectedIds}
      bulkActions={(ids) => (
        <button
          type="button"
          onClick={() => handleSendInvoices(ids)}
          className="inline-flex min-h-9 items-center justify-center rounded-lg bg-tideline-paper px-3 py-1.5 text-xs font-semibold text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-white motion-reduce:transition-none"
        >
          Send invoices
        </button>
      )}
      views={views}
      activeView={urlState.state.view}
      onViewChange={(view) => urlState.setView(view)}
      searchValue={urlState.state.q}
      onSearchChange={(q) => urlState.setQuery(q)}
      searchLabel="Search permits"
      searchPlaceholder="Search permit #, application #, person, type, vessel…"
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
      emptyMessage={urlState.state.q ? "No permit records match." : "No permit records."}
      serverPreferences={serverPrefs}
      preferencesError={prefsError}
      onRetryPreferences={loadPreferences}
      onColumnsSave={handleColumnsSave}
      onColumnsReset={handleColumnsReset}
      onDensityChange={handleDensityChange}
      renderPhoneCard={(item) => {
        const feeText = feeSummary(item);
        return (
          <div className="space-y-2.5 rounded-xl border border-tideline-line bg-tideline-paper p-3.5">
            <div className="flex items-start justify-between gap-2">
              <div className="min-w-0">
                <Link
                  to={urlState.getDetailHref(item.href)}
                  aria-label={recordRowLabel(item)}
                  className="inline-flex min-h-11 items-center gap-1.5 font-semibold text-tideline-abyss hover:text-tideline-magenta tideline-mono break-words"
                >
                  <span>{recordHeadline(item)}</span>
                </Link>
                <div className="text-xs font-medium text-tideline-abyss">
                  {item.holderName || item.holderEmail}
                </div>
                <div className="text-xs text-tideline-slate">{item.permitTypeName}</div>
              </div>
              {item.statusKind === "permit" ? (
                <PermitStatusBadge status={item.status} />
              ) : (
                <StatusBadge status={item.status} />
              )}
            </div>

            <div className="flex flex-wrap items-center gap-2 text-xs text-tideline-slate">
              <span>{item.next}</span>
              {item.paymentFailed && (
                <span className="inline-flex items-center rounded-full border border-rose-200 bg-rose-50 px-2 py-0.5 font-medium text-rose-900">
                  Payment failed
                </span>
              )}
              {item.paymentState === "refunded" && (
                <span className="inline-flex items-center rounded-full border border-tideline-line bg-tideline-fog px-2 py-0.5 font-medium text-tideline-slate">
                  Refunded
                </span>
              )}
              {feeText && <span className="tideline-tabular">{feeText}</span>}
            </div>

            <div className="border-t border-tideline-line pt-2">
              <PermitDirectoryRowActions item={item} brand={brand} onDone={handleActionDone} />
            </div>
          </div>
        );
      }}
    />
  );
}
