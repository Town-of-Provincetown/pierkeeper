import { useEffect, useRef, useState } from "react";
import { Link, Navigate, useNavigate, useSearchParams } from "react-router";
import type { paths } from "@harbor/core";
import { usePageTitle } from "../usePageTitle";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { apiCall, serverMessage } from "../lib/apiCall";
import { formatMoment } from "../lib/format";
import { StateGlyph } from "../tideline/StateGlyph";
import { PageShell } from "../ui/PageShell";
import { RowLink } from "../ui/RowLink";
import { Button } from "../ui/Button";
import { EmailSetting } from "./EmailSetting";
import { TransferButtons } from "./Transfer";
import { GitHubSyncStatus, PullRequestCard } from "./GitHubPanel";
import {
  ageDaysForColumns, buildTrackerProgressHref, resolveAlertDays,
  type ChartsQuery, type TrackerChartsResponse,
} from "./chartUtils";
import { readListPreferences, writeListPreferences } from "./listPreferences";
import {
  AREAS, AlertRing, AreaBadges, BOARD_COLUMNS, GitHubStateBadge, KINDS, KindBadge, PRIORITIES, PULLS_SOURCE, PriorityBadge,
  PullRequestBadge, SOURCE_OPTIONS, STATUSES, StatusBadge, selectClass, sortPullRequests, statusLabel,
  tidelineCardClass, tidelinePrimaryButtonClass, tidelineSecondaryButtonClass, tidelineSurfaceClass,
  type TrackerBoardColumn, type TrackerGitHubPullRequest, type TrackerGitHubStatus, type TrackerSummary,
} from "./shared";

// The tracker (#301, #353, #314): the board for all PierKeeper work, with GitHub issues, pull
// requests, ideas and feedback. Super users only.
// The filters live in the address (?status=open&source=github&view=board…), so a view can be shared.
// An address with no parameters opens the last filters and view of this browser (#482).
// An open pull request is always in progress: it shows in the In progress column and cannot move.
// Drag a card to another column to move it; the column select does the same from the keyboard.

type ListQuery = NonNullable<paths["/admin/tracker/items"]["get"]["parameters"]["query"]>;
const FILTERS = ["kind", "status", "priority", "area", "source", "q"] as const satisfies readonly (keyof ListQuery)[];
type FilterKey = (typeof FILTERS)[number];

const BACKGROUND_POLL_MS = 30_000;

type PullFilterSnapshot = {
  source: string;
  status: string;
  kind: string;
  priority: string;
  area: string;
  q: string;
};

function filterVisiblePulls(
  openPRs: readonly TrackerGitHubPullRequest[],
  snap: PullFilterSnapshot,
): TrackerGitHubPullRequest[] {
  const pullsOnly = snap.source === PULLS_SOURCE;
  // A pull request has no kind, priority or area, and it is always open and in progress.
  const showPulls = (snap.source === "" || snap.source === "all" || pullsOnly)
    && ["open", "all", "in_progress"].includes(snap.status)
    && !snap.kind && !snap.priority && !snap.area;
  if (!showPulls) return [];
  const searchLower = snap.q.toLowerCase();
  return sortPullRequests([...openPRs]).filter(
    (pr) => !searchLower || pr.title.toLowerCase().includes(searchLower) || `#${pr.number}`.includes(searchLower),
  );
}

function prFingerprint(pr: TrackerGitHubPullRequest): string {
  return JSON.stringify([
    pr.number,
    pr.title,
    pr.state,
    pr.draft,
    pr.headRef,
    pr.baseRef,
    pr.authorLogin,
    pr.url,
    pr.linkedIssueNumbers,
    pr.updatedAt,
    pr.mergedAt ?? "",
    pr.closedAt ?? "",
  ]);
}

function itemFingerprint(it: TrackerSummary): string {
  return JSON.stringify([
    it.id,
    it.number,
    it.kind,
    it.title,
    it.status,
    it.priority ?? "",
    it.areas,
    it.verified,
    it.partlyBuilt,
    it.reporterName,
    it.source,
    it.githubIssueNumber ?? null,
    it.githubState ?? "",
    it.githubUrl ?? "",
    it.assignees,
    it.pullRequests.map(prFingerprint),
    it.updatedAt,
    it.closedAt ?? "",
  ]);
}

function itemsChanged(prevItems: readonly TrackerSummary[], nextItems: readonly TrackerSummary[]): boolean {
  if (prevItems.length !== nextItems.length) return true;
  for (let i = 0; i < prevItems.length; i += 1) {
    if (itemFingerprint(prevItems[i]) !== itemFingerprint(nextItems[i])) return true;
  }
  return false;
}

function pullsChanged(prevPulls: readonly TrackerGitHubPullRequest[], nextPulls: readonly TrackerGitHubPullRequest[]): boolean {
  if (prevPulls.length !== nextPulls.length) return true;
  for (let i = 0; i < prevPulls.length; i += 1) {
    if (prFingerprint(prevPulls[i]) !== prFingerprint(nextPulls[i])) return true;
  }
  return false;
}

function countWord(n: number, singular: string, plural: string): string {
  return `${n} ${n === 1 ? singular : plural}`;
}

export function summarizeTrackerDiff(
  prevItems: readonly TrackerSummary[],
  nextItems: readonly TrackerSummary[],
  prevPulls: readonly TrackerGitHubPullRequest[],
  nextPulls: readonly TrackerGitHubPullRequest[],
): string | null {
  const prevItemMap = new Map(prevItems.map((it) => [it.number, itemFingerprint(it)]));
  const nextItemMap = new Map(nextItems.map((it) => [it.number, itemFingerprint(it)]));

  let itemsAdded = 0;
  let itemsUpdated = 0;
  let itemsRemoved = 0;
  for (const [num, fp] of nextItemMap) {
    const oldFp = prevItemMap.get(num);
    if (oldFp === undefined) itemsAdded += 1;
    else if (oldFp !== fp) itemsUpdated += 1;
  }
  for (const num of prevItemMap.keys()) {
    if (!nextItemMap.has(num)) itemsRemoved += 1;
  }

  const prevPullMap = new Map(prevPulls.map((pr) => [pr.number, prFingerprint(pr)]));
  const nextPullMap = new Map(nextPulls.map((pr) => [pr.number, prFingerprint(pr)]));

  let pullsAdded = 0;
  let pullsUpdated = 0;
  let pullsRemoved = 0;
  for (const [num, fp] of nextPullMap) {
    const oldFp = prevPullMap.get(num);
    if (oldFp === undefined) pullsAdded += 1;
    else if (oldFp !== fp) pullsUpdated += 1;
  }
  for (const num of prevPullMap.keys()) {
    if (!nextPullMap.has(num)) pullsRemoved += 1;
  }

  const parts: string[] = [];
  if (itemsAdded > 0) parts.push(`${countWord(itemsAdded, "item", "items")} added`);
  if (itemsUpdated > 0) parts.push(`${countWord(itemsUpdated, "item", "items")} updated`);
  if (itemsRemoved > 0) parts.push(`${countWord(itemsRemoved, "item", "items")} removed`);
  if (pullsAdded > 0) parts.push(`${countWord(pullsAdded, "pull request", "pull requests")} added`);
  if (pullsUpdated > 0) parts.push(`${countWord(pullsUpdated, "pull request", "pull requests")} updated`);
  if (pullsRemoved > 0) parts.push(`${countWord(pullsRemoved, "pull request", "pull requests")} removed`);

  if (parts.length === 0) return null;
  return parts.join(" · ");
}

export default function TrackerList() {
  usePageTitle("Tracker");
  const [params] = useSearchParams();
  const remembered = params.size === 0 ? readListPreferences() : "";
  // Change the address before the list mounts, so the page reads the items one time only.
  if (remembered) return <Navigate to={{ search: remembered }} replace />;
  return <TrackerItems />;
}

function TrackerItems() {
  const navigate = useNavigate();
  const flash = useFlash();
  const [params, setParams] = useSearchParams();
  // Open items by default. "all" shows every status.
  const status = params.get("status") ?? "open";
  const view = params.get("view") === "board" ? "board" : "list";
  const value = (k: FilterKey) => (k === "status" ? status : params.get(k) ?? "");
  const [search, setSearch] = useState(params.get("q") ?? "");
  const [rows, setRows] = useState<TrackerSummary[] | null>(null);
  const [ghStatus, setGhStatus] = useState<TrackerGitHubStatus | null>(null);
  const [openPRs, setOpenPRs] = useState<TrackerGitHubPullRequest[]>([]);
  const [movingNumber, setMovingNumber] = useState<number | null>(null);
  const [dragNumber, setDragNumber] = useState<number | null>(null);
  const [dropColumn, setDropColumn] = useState<TrackerBoardColumn | null>(null);
  const [reload, setReload] = useState(0); // an import or sync adds items: read again
  const [chartsReload, setChartsReload] = useState(0);
  const [charts, setCharts] = useState<TrackerChartsResponse | null>(null);
  const [chartsError, setChartsError] = useState<string | null>(null);
  const [updateNotice, setUpdateNotice] = useState<string | null>(null);
  const [tabVisible, setTabVisible] = useState(() =>
    typeof document === "undefined" ? true : document.visibilityState !== "hidden",
  );
  const query = params.toString();
  const pullsOnly = value("source") === PULLS_SOURCE;
  const { reviewAlertDays, progressAlertDays } = resolveAlertDays(params);

  // The address is not checked here: the server refuses an unknown value with a 400.
  const filterQuery = () => {
    const q: Record<string, string> = {};
    for (const k of FILTERS) {
      const v = value(k);
      if (!v) continue;
      if (k === "status" && v === "all") continue;
      if (k === "source" && (v === "all" || v === PULLS_SOURCE)) continue;
      q[k] = v;
    }
    return q;
  };

  const buildChartsQuery = (): ChartsQuery => {
    const q: ChartsQuery = { scope: "P1", range: "30d" };
    const kind = value("kind");
    const area = value("area");
    const source = value("source");
    const text = value("q");
    if (kind) q.kind = kind as ChartsQuery["kind"];
    if (area) q.area = area as ChartsQuery["area"];
    if (source && source !== "all") q.source = source as ChartsQuery["source"];
    if (text) q.q = text;
    return q;
  };

  // Summary strip queries P1 launch and live column ages independent of status and priority filters.
  const stripChartsKey = [value("kind"), value("area"), pullsOnly ? PULLS_SOURCE : value("source"), value("q")].join("|");

  const mountedRef = useRef(true);
  const inFlightRef = useRef(false);
  const rowsRef = useRef(rows);
  rowsRef.current = rows;
  const openPRsRef = useRef(openPRs);
  openPRsRef.current = openPRs;
  const dragNumberRef = useRef(dragNumber);
  dragNumberRef.current = dragNumber;
  const movingNumberRef = useRef(movingNumber);
  movingNumberRef.current = movingNumber;
  const queryRef = useRef(query);
  queryRef.current = query;
  const stripChartsKeyRef = useRef(stripChartsKey);
  stripChartsKeyRef.current = stripChartsKey;
  const reloadRef = useRef(reload);
  reloadRef.current = reload;

  const pullFilterSnap: PullFilterSnapshot = {
    source: value("source"),
    status,
    kind: value("kind"),
    priority: value("priority"),
    area: value("area"),
    q: value("q"),
  };

  const snapshotRef = useRef({
    query,
    stripChartsKey,
    reload,
    pullsOnly,
    pullFilterSnap,
    itemsQuery: filterQuery() as ListQuery,
    chartsQuery: buildChartsQuery(),
  });
  snapshotRef.current = {
    query,
    stripChartsKey,
    reload,
    pullsOnly,
    pullFilterSnap,
    itemsQuery: filterQuery() as ListQuery,
    chartsQuery: buildChartsQuery(),
  };

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    setUpdateNotice(null);
  }, [query, reload]);

  useEffect(() => {
    let live = true;
    if (pullsOnly) {
      setCharts(null);
      setChartsError(null);
      return;
    }
    const q = buildChartsQuery();

    setChartsError(null);
    void api.GET("/admin/tracker/charts", { params: { query: q } }).then(({ data, error, response }) => {
      if (!live) return;
      if (response.ok && data) {
        setCharts(data);
      } else {
        setCharts(null);
        setChartsError(serverMessage(error) ?? "Could not load launch summary.");
      }
    });
    return () => {
      live = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [stripChartsKey, reload, chartsReload]);

  useEffect(() => {
    let live = true;
    // The pull requests come from their own endpoint: no item matches this source.
    if (pullsOnly) {
      setRows([]);
      return;
    }
    const q = filterQuery();
    setRows(null);
    void api.GET("/admin/tracker/items", { params: { query: q as ListQuery } }).then(({ data }) => {
      if (live) setRows(data ?? []);
    });
    return () => {
      live = false;
    };
    // The address is the only input.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [query, reload]);

  useEffect(() => {
    let live = true;
    void Promise.all([
      api.GET("/admin/tracker/github/status"),
      api.GET("/admin/tracker/github/pull-requests", { params: { query: { state: "open" } } }),
    ]).then(([st, prs]) => {
      if (!live) return;
      if (st.data) setGhStatus(st.data);
      if (prs.data) setOpenPRs(prs.data);
    });
    return () => {
      live = false;
    };
  }, [reload]);

  const refreshRef = useRef<() => Promise<void>>(async () => {});
  refreshRef.current = async () => {
    if (!mountedRef.current) return;
    if (document.visibilityState === "hidden") return;
    if (inFlightRef.current) return;
    if (dragNumberRef.current !== null || movingNumberRef.current !== null) return;
    const snap = snapshotRef.current;
    if (!snap.pullsOnly && rowsRef.current === null) return;

    inFlightRef.current = true;
    try {
      const [itemsRes, statusRes, prsRes, chartsRes] = await Promise.all([
        snap.pullsOnly
          ? Promise.resolve(null)
          : api.GET("/admin/tracker/items", { params: { query: snap.itemsQuery } }),
        api.GET("/admin/tracker/github/status"),
        api.GET("/admin/tracker/github/pull-requests", { params: { query: { state: "open" } } }),
        snap.pullsOnly
          ? Promise.resolve(null)
          : api.GET("/admin/tracker/charts", { params: { query: snap.chartsQuery } }),
      ]);

      if (!mountedRef.current) return;
      if (dragNumberRef.current !== null || movingNumberRef.current !== null) return;
      if (
        snap.query !== queryRef.current ||
        snap.stripChartsKey !== stripChartsKeyRef.current ||
        snap.reload !== reloadRef.current
      ) {
        return;
      }

      const nextRows = itemsRes && itemsRes.response.ok && itemsRes.data ? itemsRes.data : null;
      const nextStatus = statusRes.response.ok && statusRes.data ? statusRes.data : null;
      const nextPRs = prsRes.response.ok && prsRes.data ? prsRes.data : null;
      const nextCharts = chartsRes && chartsRes.response.ok && chartsRes.data ? chartsRes.data : null;

      const prevVisibleItems = snap.pullsOnly ? [] : (rowsRef.current ?? []);
      const nextVisibleItems = snap.pullsOnly ? [] : (nextRows ?? prevVisibleItems);
      const prevVisiblePulls = filterVisiblePulls(openPRsRef.current, snap.pullFilterSnap);
      const nextVisiblePulls = filterVisiblePulls(nextPRs ?? openPRsRef.current, snap.pullFilterSnap);

      const diff = summarizeTrackerDiff(prevVisibleItems, nextVisibleItems, prevVisiblePulls, nextVisiblePulls);
      if (diff !== null) {
        setUpdateNotice(diff);
      }

      if (!snap.pullsOnly && nextRows !== null && itemsChanged(prevVisibleItems, nextRows)) {
        setRows(nextRows);
      }
      if (nextPRs !== null && pullsChanged(openPRsRef.current, nextPRs)) {
        setOpenPRs(nextPRs);
      }
      if (nextStatus !== null) {
        setGhStatus(nextStatus);
      }
      if (!snap.pullsOnly && nextCharts !== null) {
        setCharts(nextCharts);
        setChartsError(null);
      }
    } finally {
      inFlightRef.current = false;
    }
  };

  useEffect(() => {
    if (!tabVisible) return;
    const id = window.setInterval(() => {
      void refreshRef.current();
    }, BACKGROUND_POLL_MS);
    return () => window.clearInterval(id);
  }, [tabVisible, query, reload]);

  useEffect(() => {
    const onVisibilityChange = () => {
      const visible = document.visibilityState !== "hidden";
      setTabVisible(visible);
      if (visible) {
        void refreshRef.current();
      }
    };
    const onFocus = () => {
      if (document.visibilityState !== "hidden") {
        void refreshRef.current();
      }
    };
    document.addEventListener("visibilitychange", onVisibilityChange);
    window.addEventListener("focus", onFocus);
    return () => {
      document.removeEventListener("visibilitychange", onVisibilityChange);
      window.removeEventListener("focus", onFocus);
    };
  }, []);

  const setFilter = (k: FilterKey | "view", v: string) => {
    const next = new URLSearchParams(params);
    if (v) next.set(k, v);
    else next.delete(k);
    writeListPreferences(next); // before the address changes: an empty address reads it
    setParams(next, { replace: true });
  };

  const pulls = filterVisiblePulls(openPRs, pullFilterSnap);

  function dropOn(col: TrackerBoardColumn) {
    const it = rows?.find((r) => r.number === dragNumber);
    dragNumberRef.current = null;
    setDragNumber(null);
    setDropColumn(null);
    if (it) void moveColumn(it, col);
  }

  async function moveColumn(item: TrackerSummary, nextStatus: TrackerBoardColumn) {
    if (item.status === nextStatus) return;
    movingNumberRef.current = item.number;
    setMovingNumber(item.number);
    await apiCall(() => api.PUT("/admin/tracker/items/{number}/column", {
      params: { path: { number: item.number } },
      body: { status: nextStatus },
    }), {
      flash,
      success: `Moved #${item.number} to ${statusLabel(nextStatus)}.`,
      onSuccess: (updated) => {
        if (!updated) return;
        setRows((cur) => cur?.map((r) => (r.number === updated.number ? { ...r, status: updated.status, updatedAt: updated.updatedAt, closedAt: updated.closedAt } : r)) ?? null);
        setChartsReload((n) => n + 1);
      },
    });
    movingNumberRef.current = null;
    setMovingNumber(null);
  }

  return (
    <PageShell title="Tracker" subtitle="Every GitHub issue, pull request, idea and feedback item. Only super users see the tracker." maxWidth="max-w-none"
      actions={<GitHubSyncStatus status={ghStatus} onSynced={() => setReload((n) => n + 1)} />}>
      <div className={tidelineSurfaceClass}>
        <div className="mb-4 flex flex-wrap items-end gap-3">
          <form role="search" className="min-w-52 flex-1 basis-64" onSubmit={(e) => { e.preventDefault(); setFilter("q", search.trim()); }}>
            <label className="block">
              <span className="mb-1 block text-sm font-medium text-tideline-slate">Search</span>
              <input type="search" value={search} maxLength={200} placeholder="Title, text or number"
                onChange={(e) => { setSearch(e.target.value); if (!e.target.value) setFilter("q", ""); }} className={selectClass} />
            </label>
          </form>
          <Filter label="Source" value={value("source") || "all"} onChange={(v) => setFilter("source", v === "all" ? "" : v)} options={SOURCE_OPTIONS} />
          <Filter label="Kind" value={value("kind")} onChange={(v) => setFilter("kind", v)} options={KINDS} any="Any kind" />
          <Filter label="Status" value={status} onChange={(v) => setFilter("status", v === "open" ? "" : v)}
            options={[{ value: "open", label: "Open" }, { value: "closed", label: "Closed" }, { value: "all", label: "All" }, ...STATUSES]} />
          <Filter label="Priority" value={value("priority")} onChange={(v) => setFilter("priority", v)} options={PRIORITIES.map((p) => ({ value: p.value, label: p.value }))} any="Any priority" />
          <Filter label="Area" value={value("area")} onChange={(v) => setFilter("area", v)} options={AREAS.map((a) => ({ value: a, label: a }))} any="Any area" />
          <div className="flex flex-wrap items-center gap-2 sm:ml-auto">
            <div className="flex rounded-lg border border-tideline-line bg-tideline-paper p-0.5 text-sm" role="group" aria-label="View">
              <button type="button" onClick={() => setFilter("view", "")}
                className={`rounded-md px-2.5 py-1.5 font-medium ${view === "list" ? "bg-tideline-abyss text-white" : "text-tideline-slate hover:bg-tideline-fog"}`}>
                List
              </button>
              <button type="button" onClick={() => setFilter("view", "board")}
                className={`rounded-md px-2.5 py-1.5 font-medium ${view === "board" ? "bg-tideline-abyss text-white" : "text-tideline-slate hover:bg-tideline-fog"}`}>
                Board
              </button>
            </div>
            <Button type="button" className={tidelinePrimaryButtonClass} onClick={() => navigate("/console/tracker/new")}>New item</Button>
            <Button type="button" variant="secondary" className={tidelineSecondaryButtonClass} onClick={() => navigate("/console/tracker/api-keys")}>API keys</Button>
            {!pullsOnly && <TransferButtons query={filterQuery() as ListQuery} onImported={() => setReload((n) => n + 1)} />}
          </div>
        </div>

        <EmailSetting />

        <LaunchSummaryStrip
          charts={charts}
          chartsError={chartsError}
          pullsOnly={pullsOnly}
          status={status}
          reviewAlertDays={reviewAlertDays}
          progressAlertDays={progressAlertDays}
          progressHref={buildTrackerProgressHref(params)}
          p1Href={buildTrackerProgressHref(params, { scope: "P1", dropPriority: true })}
          onSelectColumn={(col) => setFilter("status", col)}
          onRetry={() => setChartsReload((n) => n + 1)}
        />

        {updateNotice && (
          <div
            role="status"
            aria-label="Live tracker updates"
            className="mb-4 flex items-center justify-between gap-3 rounded-xl border border-tideline-line border-l-[3px] border-l-tideline-slate bg-tideline-paper px-3.5 py-2.5 text-xs text-tideline-abyss"
          >
            <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-2 gap-y-1">
              <StateGlyph
                state="held"
                label="Tracker updated"
                size="sm"
                className="font-semibold text-tideline-abyss!"
              />
              <span aria-hidden="true" className="text-tideline-muted">·</span>
              <span className="tideline-tabular tabular-nums text-tideline-slate">{updateNotice}</span>
            </div>
            <button
              type="button"
              onClick={() => setUpdateNotice(null)}
              aria-label="Dismiss update notice"
              className="inline-flex min-h-11 min-w-11 shrink-0 items-center justify-center rounded-lg border border-tideline-line bg-tideline-paper px-2.5 text-sm leading-none text-tideline-slate hover:bg-tideline-fog hover:text-tideline-abyss focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-slate sm:min-h-8 sm:min-w-8"
            >
              ×
            </button>
          </div>
        )}

        {view === "list" ? (
          <ul aria-label="Tracker items" className={`divide-y divide-tideline-line ${tidelineCardClass}`}>
            {rows?.map((it) => (it.source === "github" ? (
              <li key={it.id} className="px-4 py-3 hover:bg-tideline-deep/70">
                <div className="flex flex-wrap items-start justify-between gap-3">
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-baseline gap-x-2 gap-y-1">
                      <span className="tideline-mono tideline-tabular text-sm text-tideline-muted">#{it.number}</span>
                      <Link to={`/console/tracker/${it.number}`} className="font-medium text-tideline-abyss hover:text-tideline-magenta hover:underline">{it.title}</Link>
                      {it.githubUrl && (
                        <a href={it.githubUrl} target="_blank" rel="noreferrer" className="tideline-mono tideline-tabular text-xs text-tideline-slate underline decoration-tideline-line underline-offset-2 hover:text-tideline-magenta">
                          GitHub #{it.githubIssueNumber}
                        </a>
                      )}
                    </div>
                    <div className="mt-1 flex flex-wrap items-center gap-1.5 text-xs text-tideline-muted">
                      <KindBadge kind={it.kind} />
                      <GitHubStateBadge state={it.githubState} />
                      <StatusBadge status={it.status} />
                      <PriorityBadge priority={it.priority} />
                      <AreaBadges areas={it.areas} verified={it.verified} partlyBuilt={it.partlyBuilt} />
                      {it.assignees.length > 0 && <span>Assigned to {it.assignees.join(", ")}</span>}
                      {it.pullRequests.map((pr) => <PullRequestBadge key={pr.number} pr={pr} />)}
                      <span className="tideline-tabular ml-1">Filed by {it.reporterName} · changed {formatMoment(it.updatedAt)}</span>
                    </div>
                  </div>
                  <label className="shrink-0">
                    <span className="sr-only">Column for #{it.number}</span>
                    <select aria-label={`Column for #${it.number}`} value={it.status} disabled={movingNumber === it.number}
                      onChange={(e) => void moveColumn(it, e.target.value as TrackerBoardColumn)}
                      className="rounded-lg border border-tideline-line bg-tideline-paper px-2 py-1 text-xs text-tideline-abyss">
                      {BOARD_COLUMNS.map((c) => <option key={c.value} value={c.value}>{c.label}</option>)}
                    </select>
                  </label>
                </div>
              </li>
            ) : (
              <RowLink key={it.id} to={`/console/tracker/${it.number}`}>
                <div className="flex flex-wrap items-baseline gap-x-2 gap-y-1">
                  <span className="tideline-mono tideline-tabular text-sm text-tideline-muted">#{it.number}</span>
                  <span className="font-medium text-tideline-abyss">{it.title}</span>
                </div>
                <div className="mt-1 flex flex-wrap items-center gap-1.5 text-xs text-tideline-muted">
                  <KindBadge kind={it.kind} />
                  <StatusBadge status={it.status} />
                  <PriorityBadge priority={it.priority} />
                  <AreaBadges areas={it.areas} verified={it.verified} partlyBuilt={it.partlyBuilt} />
                  <span className="tideline-tabular ml-1">Filed by {it.reporterName} · changed {formatMoment(it.updatedAt)}</span>
                </div>
              </RowLink>
            )))}
            {rows !== null && pulls.map((pr) => <li key={`pr-${pr.number}`}><PullRequestCard pr={pr} row /></li>)}
            {rows === null && <li className="px-4 py-3 text-sm text-tideline-muted">Loading…</li>}
            {rows?.length === 0 && pulls.length === 0 && <li className="px-4 py-3 text-sm text-tideline-muted">No items match.</li>}
          </ul>
        ) : (
          // Each column keeps a minimum width of 15rem on every screen. When the five columns do not
          // fit, the board scrolls sideways, so the columns never stack and never get too narrow.
          // `relative` keeps absolute sr-only labels inside the scroll container so the page stays 390 px wide.
          <div aria-label="Tracker board"
            className="relative grid min-w-0 snap-x snap-proximity auto-cols-[minmax(15rem,1fr)] grid-flow-col gap-3 overflow-x-auto overscroll-x-contain pb-2">
            {(() => {
              const itemAges = ageDaysForColumns(charts);
              return BOARD_COLUMNS.map((col) => {
                const colItems = rows?.filter((r) => r.status === col.value) ?? [];
                const colPulls = col.value === "in_progress" && rows !== null ? pulls : [];
                const dropping = dropColumn === col.value;
                const colLimit = col.value === "in_review"
                  ? reviewAlertDays
                  : col.value === "in_progress"
                    ? progressAlertDays
                    : null;
                const colAging = charts?.columnAging.columns.find((c) => c.column === col.value);
                const colOver = colLimit !== null && (
                  (colAging !== undefined && colAging.count > 0 && colAging.oldestDays > colLimit) ||
                  colItems.some((it) => {
                    const age = itemAges.get(it.number);
                    return age !== undefined && age > colLimit;
                  })
                );
                return (
                  <section key={col.value} aria-label={col.label}
                    onDragOver={(e) => {
                      if (dragNumber === null) return;
                      e.preventDefault();
                      if (e.dataTransfer) e.dataTransfer.dropEffect = "move";
                      setDropColumn(col.value);
                    }}
                    onDragLeave={(e) => {
                      if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setDropColumn(null);
                    }}
                    onDrop={(e) => { e.preventDefault(); dropOn(col.value); }}
                    className={`flex min-w-0 snap-start flex-col rounded-xl border p-2.5 ${
                      dropping
                        ? "border-tideline-slate bg-tideline-shoal/45"
                        : colOver
                          ? "border-[#C8197C] bg-[#FDF2F8]/50"
                          : "border-tideline-line bg-tideline-deep"
                    }`}>
                    <header className="mb-2 flex items-center justify-between px-1">
                      <h2 className={`text-xs font-semibold tracking-wide uppercase ${colOver ? "text-[#C8197C]" : "text-tideline-slate"}`}>{col.label}</h2>
                      <span className="tideline-tabular rounded-full border border-tideline-line bg-tideline-paper px-2 py-0.5 text-xs font-medium tabular-nums text-tideline-slate">{colItems.length + colPulls.length}</span>
                    </header>
                    <div className="min-h-16 space-y-2">
                      {colItems.map((it) => {
                        const ageDays = itemAges.get(it.number);
                        const stale = colLimit !== null && ageDays !== undefined && ageDays > colLimit;
                        return (
                          <article key={it.id} aria-label={`Item #${it.number}`} draggable title="Drag to another column"
                            onDragStart={(e) => {
                              if (e.dataTransfer) {
                                e.dataTransfer.setData("text/plain", String(it.number));
                                e.dataTransfer.effectAllowed = "move";
                              }
                              dragNumberRef.current = it.number;
                              setDragNumber(it.number);
                            }}
                            onDragEnd={() => {
                              dragNumberRef.current = null;
                              setDragNumber(null);
                              setDropColumn(null);
                            }}
                            className={`min-w-0 cursor-grab rounded-lg border bg-tideline-paper p-2.5 text-xs active:cursor-grabbing ${stale ? "border-[#C8197C]" : "border-tideline-line"} ${dragNumber === it.number ? "opacity-50" : ""}`}>
                            <div className="mb-1 flex items-center justify-between gap-1 text-tideline-muted">
                              <span className="tideline-mono tideline-tabular tabular-nums">#{it.number}</span>
                              <div className="flex items-center gap-2">
                                {it.githubUrl && (
                                  <a href={it.githubUrl} target="_blank" rel="noreferrer" className="tideline-mono tideline-tabular text-tideline-slate underline decoration-tideline-line underline-offset-2 hover:text-tideline-magenta">
                                    GH #{it.githubIssueNumber}
                                  </a>
                                )}
                                {ageDays !== undefined && (
                                  <span
                                    className={`tideline-tabular tabular-nums font-medium ${stale ? "text-[#C8197C]" : "text-tideline-muted"}`}
                                    title={`${ageDays} days in column`}
                                  >
                                    {ageDays}d
                                  </span>
                                )}
                              </div>
                            </div>
                            <Link to={`/console/tracker/${it.number}`} className="block break-words font-medium text-tideline-abyss hover:text-tideline-magenta hover:underline">
                              {it.title}
                            </Link>
                            <div className="mt-1.5 flex flex-wrap gap-1">
                              <KindBadge kind={it.kind} />
                              <GitHubStateBadge state={it.githubState} />
                              <PriorityBadge priority={it.priority} />
                              <AreaBadges areas={it.areas} verified={it.verified} partlyBuilt={it.partlyBuilt} />
                            </div>
                            {it.assignees.length > 0 && (
                              <p className="mt-1.5 text-tideline-muted">Assigned to {it.assignees.join(", ")}</p>
                            )}
                            {it.pullRequests.length > 0 && (
                              <div className="mt-1.5 flex flex-wrap gap-1">
                                {it.pullRequests.map((pr) => <PullRequestBadge key={pr.number} pr={pr} />)}
                              </div>
                            )}
                            <label className="mt-2 block">
                              <span className="sr-only">Column for #{it.number}</span>
                              <select aria-label={`Column for #${it.number}`} value={it.status} disabled={movingNumber === it.number}
                                onChange={(e) => void moveColumn(it, e.target.value as TrackerBoardColumn)}
                                className="w-full rounded border border-tideline-line bg-tideline-paper px-2 py-1 text-xs text-tideline-abyss">
                                {BOARD_COLUMNS.map((c) => <option key={c.value} value={c.value}>{c.label}</option>)}
                              </select>
                            </label>
                          </article>
                        );
                      })}
                      {colPulls.map((pr) => <PullRequestCard key={`pr-${pr.number}`} pr={pr} />)}
                      {rows !== null && colItems.length === 0 && colPulls.length === 0 && <p className="px-1 py-2 text-xs text-tideline-muted">No items.</p>}
                    </div>
                  </section>
                );
              });
            })()}
          </div>
        )}
      </div>
    </PageShell>
  );
}

function LaunchSummaryStrip({
  charts,
  chartsError,
  pullsOnly,
  status,
  reviewAlertDays,
  progressAlertDays,
  progressHref,
  p1Href,
  onSelectColumn,
  onRetry,
}: {
  charts: TrackerChartsResponse | null;
  chartsError: string | null;
  pullsOnly: boolean;
  status: string;
  reviewAlertDays: number;
  progressAlertDays: number;
  progressHref: string;
  p1Href: string;
  onSelectColumn: (col: TrackerBoardColumn) => void;
  onRetry: () => void;
}) {
  const summary = pullsOnly
    ? { scope: 0, done: 0, inReview: 0, remainingToBuild: 0 }
    : charts?.burnup.summary;
  const p1Scope = summary?.scope ?? 0;
  const p1Done = summary?.done ?? 0;
  const p1Review = summary?.inReview ?? 0;
  const p1Left = summary?.remainingToBuild ?? Math.max(0, p1Scope - p1Done - p1Review);
  const pctDone = p1Scope > 0 ? Math.round((p1Done / p1Scope) * 100) : 0;
  const pctReview = p1Scope > 0 ? Math.round((p1Review / p1Scope) * 100) : 0;

  const agingCols = pullsOnly ? [] : (charts?.columnAging.columns ?? []);
  const review = agingCols.find((c) => c.column === "in_review");
  const progress = agingCols.find((c) => c.column === "in_progress");
  const reviewCount = review?.count ?? 0;
  const reviewOldest = review?.oldestDays ?? 0;
  const reviewStale = reviewCount > 0 && reviewOldest > reviewAlertDays;
  const progressCount = progress?.count ?? 0;
  const progressOldest = progress?.oldestDays ?? 0;
  const progressStale = progressCount > 0 && progressOldest > progressAlertDays;

  return (
    <section
      aria-label="Launch and review summary"
      className="mb-4 rounded-xl border border-[#D9E0E0] bg-[#FBFCFB] px-4 py-3"
    >
      {chartsError ? (
        <div role="alert" className="flex flex-wrap items-center justify-between gap-2 text-xs text-tideline-magenta">
          <span>{chartsError}</span>
          <div className="flex items-center gap-3">
            <button
              type="button"
              onClick={onRetry}
              className="rounded-md border border-tideline-magenta bg-tideline-paper px-2.5 py-1 font-medium text-tideline-magenta hover:bg-tideline-fog"
            >
              Retry
            </button>
            <Link
              to={progressHref}
              className="font-medium text-[#0D1B1E] underline decoration-[#D9E0E0] underline-offset-4 hover:text-[#C8197C] hover:decoration-[#C8197C]"
            >
              Open progress →
            </Link>
          </div>
        </div>
      ) : (
        <div className="flex flex-col items-stretch justify-between gap-3 text-xs md:flex-row md:flex-wrap md:items-center">
          <Link
            to={p1Href}
            className="-mx-1.5 flex flex-wrap items-center gap-3 rounded-lg px-1.5 py-1 text-left transition-colors hover:bg-[#EDF0EF]"
          >
            <span className="font-semibold text-[#0D1B1E]">P1 launch</span>
            <span
              className="inline-flex h-2.5 w-32 overflow-hidden rounded-full border border-[#D9E0E0] bg-[#EDF0EF]"
              aria-hidden="true"
            >
              <span style={{ width: `${pctDone}%` }} className="bg-[#0D1B1E]" />
              <span
                style={{ width: `${pctReview}%` }}
                className={`bg-[#D2E4EB] ${pctReview > 0 ? "border-l border-[#3F5157]" : ""}`}
              />
            </span>
            <span className="tideline-tabular tabular-nums text-[#3F5157]">
              {summary ? (
                <>
                  <strong className="font-semibold text-[#0D1B1E]">{p1Done}</strong> / {p1Scope} done · {p1Review} in review · {p1Left} left
                </>
              ) : (
                "Loading…"
              )}
            </span>
          </Link>

          <div className="flex flex-wrap items-center gap-2">
            <button
              type="button"
              aria-pressed={status === "in_review"}
              onClick={() => onSelectColumn("in_review")}
              className={`tideline-tabular inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 font-medium tabular-nums transition-colors ${
                reviewStale
                  ? "border-[#C8197C] bg-white text-[#C8197C] hover:bg-[#FDF2F8]"
                  : "border-[#D9E0E0] bg-white text-[#3F5157] hover:bg-tideline-fog"
              }`}
            >
              <AlertRing active={reviewStale} />
              <span>In review · {reviewCount}{reviewCount > 0 ? ` (oldest ${reviewOldest}d)` : ""}</span>
            </button>

            <button
              type="button"
              aria-pressed={status === "in_progress"}
              onClick={() => onSelectColumn("in_progress")}
              className={`tideline-tabular inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 font-medium tabular-nums transition-colors ${
                progressStale
                  ? "border-[#C8197C] bg-white text-[#C8197C] hover:bg-[#FDF2F8]"
                  : "border-[#D9E0E0] bg-white text-[#3F5157] hover:bg-tideline-fog"
              }`}
            >
              <AlertRing active={progressStale} />
              <span>In progress · {progressCount}{progressCount > 0 ? ` (oldest ${progressOldest}d)` : ""}</span>
            </button>

            <Link
              to={progressHref}
              className="ml-1 font-medium text-[#0D1B1E] underline decoration-[#D9E0E0] underline-offset-4 hover:text-[#C8197C] hover:decoration-[#C8197C]"
            >
              Open progress →
            </Link>
          </div>
        </div>
      )}
    </section>
  );
}

function Filter({ label, value, onChange, options, any }: {
  label: string; value: string; onChange: (v: string) => void; options: { value: string; label: string }[]; any?: string;
}) {
  return (
    <label className="block">
      <span className="mb-1 block text-sm font-medium text-tideline-slate">{label}</span>
      <select className={selectClass} value={value} onChange={(e) => onChange(e.target.value)}>
        {any && <option value="">{any}</option>}
        {options.map((o) => <option key={o.value} value={o.value}>{o.label}</option>)}
      </select>
    </label>
  );
}
