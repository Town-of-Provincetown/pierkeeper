import { useEffect, useRef, useState, type ReactNode } from "react";
import { Link, useSearchParams } from "react-router";
import { api } from "../auth/csrf";
import { serverMessage } from "../lib/apiCall";
import { formatDay } from "../lib/format";
import { TIDELINE_COLORS } from "../tideline/tokens";
import { PageShell } from "../ui/PageShell";
import { usePageTitle } from "../usePageTitle";
import { GitHubSyncStatus } from "./GitHubPanel";
import {
  AREAS, AlertRing, BOARD_COLUMNS, KINDS, PRIORITIES, PriorityBadge, SOURCES, STATUS_CLASS, selectClass,
  type TrackerArea, type TrackerBoardColumn, type TrackerGitHubStatus, type TrackerKind, type TrackerPriority,
} from "./shared";
import {
  CHART_RANGES, CHART_SCOPES, FORECAST_MAX_PLOT_DAYS, MAX_ALERT_DAYS, MIN_ALERT_DAYS,
  PROGRESS_ALERT_STORAGE_KEY, REVIEW_ALERT_STORAGE_KEY, addUtcDays, buildTrackerListHref, clampAlertDays,
  diffUtcDays, formatShortUtcDay, parseAlertDays, parseUtcDayMs, resolveAlertDays, useChartCompact,
  writeStoredAlertDays,
  type ChartsQuery, type TrackerChartAgingItem, type TrackerChartBurnupPoint, type TrackerChartCfdPoint,
  type TrackerChartColumnAging, type TrackerChartRange, type TrackerChartScope, type TrackerChartsResponse,
} from "./chartUtils";

// Progress charts page (/console/tracker/progress, #491): Launch burnup, Live column aging,
// Waiting longest stale items, and Cumulative flow diagram from GET /admin/tracker/charts (#489).

const VALID_RANGES = new Set<TrackerChartRange>(["30d", "90d", "6m", "all"]);
const VALID_SCOPES = new Set<TrackerChartScope>(["P1", "P1+P2", "all"]);
const SCOPE_LABELS: Record<TrackerChartScope | TrackerPriority, string> = {
  P1: "P1",
  P2: "P2",
  P3: "P3",
  "P1+P2": "P1 + P2",
  all: "All items",
};

type CfdSeriesSpec = {
  key: TrackerBoardColumn;
  field: keyof Omit<TrackerChartCfdPoint, "date" | "done">;
  label: string;
  stroke: string;
  fill: string;
  shape: "square" | "diamond" | "triangle" | "circle";
};

const CFD_SERIES: CfdSeriesSpec[] = [
  { key: "done", field: "doneInRange", label: "Done (in range)", stroke: "#059669", fill: "#a7f3d0", shape: "circle" },
  { key: "in_review", field: "inReview", label: "In review", stroke: "#1d4ed8", fill: "#bfdbfe", shape: "square" },
  { key: "in_progress", field: "inProgress", label: "In progress", stroke: "#b45309", fill: "#fde68a", shape: "triangle" },
  { key: "ready", field: "ready", label: "Ready", stroke: "#0369a1", fill: "#bae6fd", shape: "circle" },
  { key: "backlog", field: "backlog", label: "Backlog", stroke: "#475569", fill: "#cbd5e1", shape: "square" },
];

export default function TrackerProgress() {
  usePageTitle("Progress");
  const [params, setParams] = useSearchParams();

  const q = params.get("q") ?? "";
  const rawSource = params.get("source") ?? "all";
  const source = rawSource === "github" || rawSource === "other" ? rawSource : "all";
  const rawKind = params.get("kind") ?? "";
  const kind = rawKind === "bug" || rawKind === "feature" ? (rawKind as TrackerKind) : "";
  const rawPriority = params.get("priority") ?? "";
  const priority = rawPriority === "P1" || rawPriority === "P2" || rawPriority === "P3" ? (rawPriority as TrackerPriority) : "";
  const rawArea = params.get("area") ?? "";
  const area = AREAS.includes(rawArea as TrackerArea) ? (rawArea as TrackerArea) : "";
  const rawRange = params.get("range") ?? "90d";
  const range: TrackerChartRange = VALID_RANGES.has(rawRange as TrackerChartRange) ? (rawRange as TrackerChartRange) : "90d";
  const rawScope = params.get("scope") ?? "P1";
  const scope: TrackerChartScope = VALID_SCOPES.has(rawScope as TrackerChartScope) ? (rawScope as TrackerChartScope) : "P1";
  const keepEffectivePriority = params.get("keepEffectivePriority") !== "false";

  const { reviewAlertDays, progressAlertDays } = resolveAlertDays(params);

  const [search, setSearch] = useState(q);
  const [reviewInput, setReviewInput] = useState(String(reviewAlertDays));
  const [progressInput, setProgressInput] = useState(String(progressAlertDays));
  const [showReviewBand, setShowReviewBand] = useState(true);
  const [showBacklog, setShowBacklog] = useState(false);
  const [showDoneInRange, setShowDoneInRange] = useState(true);
  const [pinnedCfdCol, setPinnedCfdCol] = useState<TrackerBoardColumn | null>(null);
  const [hoverCfdCol, setHoverCfdCol] = useState<TrackerBoardColumn | null>(null);
  const highlightCfdCol = hoverCfdCol ?? pinnedCfdCol;

  const [charts, setCharts] = useState<TrackerChartsResponse | null>(null);
  const [chartsError, setChartsError] = useState<string | null>(null);
  const [ghStatus, setGhStatus] = useState<TrackerGitHubStatus | null>(null);
  const [reload, setReload] = useState(0);

  useEffect(() => {
    setSearch(q);
  }, [q]);

  useEffect(() => {
    setReviewInput(String(reviewAlertDays));
  }, [reviewAlertDays]);

  useEffect(() => {
    setProgressInput(String(progressAlertDays));
  }, [progressAlertDays]);

  const setParam = (key: string, val: string, defaultVal?: string) => {
    const next = new URLSearchParams(params);
    if (val && val !== defaultVal) next.set(key, val);
    else next.delete(key);
    setParams(next, { replace: true });
  };

  // Debounce free-text search while still committing immediately on Enter or clear.
  useEffect(() => {
    const trimmed = search.trim();
    if (trimmed === q) return;
    if (!trimmed) {
      setParam("q", "");
      return;
    }
    const timer = window.setTimeout(() => {
      setParam("q", trimmed);
    }, 200);
    return () => window.clearTimeout(timer);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [search]);

  useEffect(() => {
    let live = true;
    void api.GET("/admin/tracker/github/status").then(({ data }) => {
      if (live && data) setGhStatus(data);
    });
    return () => {
      live = false;
    };
  }, [reload]);

  const chartRequestKey = [q, source, kind, priority, area, range, scope, String(keepEffectivePriority)].join("|");

  useEffect(() => {
    let live = true;
    const query: ChartsQuery = {
      range,
      scope,
      keepEffectivePriority,
    };
    if (source !== "all") query.source = source;
    if (kind) query.kind = kind;
    if (priority) query.priority = priority;
    if (area) query.area = area;
    if (q) query.q = q;

    setChartsError(null);
    void api.GET("/admin/tracker/charts", { params: { query } }).then(({ data, error, response }) => {
      if (!live) return;
      if (response.ok && data) {
        setCharts(data);
      } else {
        setChartsError(serverMessage(error) ?? "Could not load tracker charts.");
      }
    });
    return () => {
      live = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [chartRequestKey, reload]);

  function handleAlertChange(which: "reviewAlertDays" | "progressAlertDays", raw: string) {
    if (which === "reviewAlertDays") setReviewInput(raw);
    else setProgressInput(raw);

    const parsed = parseAlertDays(raw);
    if (parsed !== null) {
      const storageKey = which === "reviewAlertDays" ? REVIEW_ALERT_STORAGE_KEY : PROGRESS_ALERT_STORAGE_KEY;
      writeStoredAlertDays(storageKey, parsed);
      const next = new URLSearchParams(params);
      next.set(which, String(parsed));
      setParams(next, { replace: true });
    }
  }

  function handleAlertBlur(which: "reviewAlertDays" | "progressAlertDays", raw: string) {
    const current = which === "reviewAlertDays" ? reviewAlertDays : progressAlertDays;
    const storageKey = which === "reviewAlertDays" ? REVIEW_ALERT_STORAGE_KEY : PROGRESS_ALERT_STORAGE_KEY;
    const parsed = parseAlertDays(raw);
    if (parsed !== null) return;

    const trimmed = raw.trim();
    if (!trimmed) {
      if (which === "reviewAlertDays") setReviewInput(String(current));
      else setProgressInput(String(current));
      return;
    }

    const clamped = clampAlertDays(Number(trimmed), current);
    writeStoredAlertDays(storageKey, clamped);
    if (which === "reviewAlertDays") setReviewInput(String(clamped));
    else setProgressInput(String(clamped));
    const next = new URLSearchParams(params);
    next.set(which, String(clamped));
    setParams(next, { replace: true });
  }

  return (
    <PageShell
      title="Progress"
      subtitle="Launch burnup, live column aging, and daily flow across all tracker items."
      maxWidth="max-w-none"
      actions={<GitHubSyncStatus status={ghStatus} onSynced={() => setReload((n) => n + 1)} />}
    >
      {/* Top filter bar (shared filters stay synced in URL parameters) */}
      <div className="mb-4 grid grid-cols-2 items-end gap-3 sm:flex sm:flex-wrap">
        <form
          role="search"
          className="col-span-2 sm:min-w-52 sm:flex-1 sm:basis-64"
          onSubmit={(e) => {
            e.preventDefault();
            setParam("q", search.trim());
          }}
        >
          <label className="block">
            <span className="mb-1 block text-sm font-medium text-slate-700">Search</span>
            <input
              type="search"
              value={search}
              maxLength={200}
              placeholder="Title, text or number"
              onChange={(e) => setSearch(e.target.value)}
              className={selectClass}
            />
          </label>
        </form>

        <ProgressFilter
          label="Source"
          value={source}
          onChange={(v) => setParam("source", v, "all")}
          options={SOURCES}
        />
        <ProgressFilter
          label="Kind"
          value={kind}
          onChange={(v) => setParam("kind", v)}
          options={KINDS}
          any="Any kind"
        />
        <ProgressFilter
          label="Priority"
          value={priority}
          onChange={(v) => setParam("priority", v)}
          options={PRIORITIES.map((p) => ({ value: p.value, label: p.value }))}
          any="Any priority"
        />
        <ProgressFilter
          label="Area"
          value={area}
          onChange={(v) => setParam("area", v)}
          options={AREAS.map((a) => ({ value: a, label: a }))}
          any="Any area"
        />
      </div>

      {/* Range, effective priority, and custom alert age limits */}
      <div className="mb-5 flex flex-col items-start justify-between gap-3 rounded-xl border border-[#D9E0E0] bg-[#FBFCFB] px-4 py-3 text-xs lg:flex-row lg:flex-wrap lg:items-center">
        <div className="flex flex-wrap items-center gap-3">
          <span className="font-medium text-[#3F5157]">Range</span>
          <div className="inline-flex rounded-lg border border-[#D9E0E0] bg-[#EDF0EF] p-0.5" role="group" aria-label="Date range">
            {CHART_RANGES.map((r) => (
              <button
                key={r.value}
                type="button"
                aria-pressed={range === r.value}
                onClick={() => setParam("range", r.value, "90d")}
                className={`rounded-md px-2.5 py-1 font-medium tabular-nums ${
                  range === r.value ? "bg-[#0D1B1E] text-white" : "text-[#3F5157] hover:text-[#0D1B1E]"
                }`}
              >
                {r.label}
              </button>
            ))}
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-x-5 gap-y-2 text-[#3F5157]">
          <label className="inline-flex items-center gap-2 font-medium text-[#0D1B1E]">
            <input
              type="checkbox"
              checked={keepEffectivePriority}
              onChange={(e) => setParam("keepEffectivePriority", e.target.checked ? "" : "false")}
              className="accent-[#0D1B1E]"
            />
            Keep the last known priority
          </label>
          <label className="inline-flex items-center gap-1.5">
            <span>In review alert &gt;</span>
            <input
              type="number"
              min={MIN_ALERT_DAYS}
              max={MAX_ALERT_DAYS}
              value={reviewInput}
              onChange={(e) => handleAlertChange("reviewAlertDays", e.target.value)}
              onBlur={(e) => handleAlertBlur("reviewAlertDays", e.target.value)}
              className="w-14 rounded-md border border-[#D9E0E0] bg-white px-2 py-0.5 text-center tabular-nums text-[#0D1B1E]"
            />
            <span>d</span>
          </label>
          <label className="inline-flex items-center gap-1.5">
            <span>In progress alert &gt;</span>
            <input
              type="number"
              min={MIN_ALERT_DAYS}
              max={MAX_ALERT_DAYS}
              value={progressInput}
              onChange={(e) => handleAlertChange("progressAlertDays", e.target.value)}
              onBlur={(e) => handleAlertBlur("progressAlertDays", e.target.value)}
              className="w-14 rounded-md border border-[#D9E0E0] bg-white px-2 py-0.5 text-center tabular-nums text-[#0D1B1E]"
            />
            <span>d</span>
          </label>
        </div>
      </div>

      {chartsError && (
        <div
          role="alert"
          className="mb-5 flex flex-wrap items-center justify-between gap-3 rounded-xl border border-red-300 bg-red-50 px-4 py-3 text-sm text-red-900"
        >
          <span>{chartsError}</span>
          <button
            type="button"
            onClick={() => setReload((n) => n + 1)}
            className="rounded-lg border border-red-300 bg-white px-3 py-1 text-xs font-medium text-red-800 hover:bg-red-50"
          >
            Retry
          </button>
        </div>
      )}

      {!charts && !chartsError ? (
        <p role="status" className="rounded-xl border border-[#D9E0E0] bg-[#FBFCFB] px-4 py-6 text-sm text-[#5F7075]">
          Loading progress…
        </p>
      ) : charts ? (
        <div className="space-y-5">
          <LaunchBurnupCard
            charts={charts}
            priority={priority}
            scope={scope}
            keepEffectivePriority={keepEffectivePriority}
            showReviewBand={showReviewBand}
            onSelectScope={(s) => setParam("scope", s, "P1")}
            onToggleReviewBand={setShowReviewBand}
          />

          <PipelineAgingAndFlowCard
            charts={charts}
            params={params}
            reviewAlertDays={reviewAlertDays}
            progressAlertDays={progressAlertDays}
            showBacklog={showBacklog}
            showDoneInRange={showDoneInRange}
            highlightCfdCol={highlightCfdCol}
            pinnedCfdCol={pinnedCfdCol}
            onHoverCfdCol={setHoverCfdCol}
            onTogglePinCfdCol={(col) => {
              if (pinnedCfdCol === col) {
                setPinnedCfdCol(null);
                setHoverCfdCol(null);
              } else {
                setPinnedCfdCol(col);
              }
            }}
            onToggleBacklog={setShowBacklog}
            onToggleDoneInRange={setShowDoneInRange}
          />
        </div>
      ) : null}
    </PageShell>
  );
}

function ProgressFilter({
  label,
  value,
  onChange,
  options,
  any,
}: {
  label: string;
  value: string;
  onChange: (v: string) => void;
  options: { value: string; label: string }[];
  any?: string;
}) {
  return (
    <label className="block min-w-0">
      <span className="mb-1 block text-sm font-medium text-slate-700">{label}</span>
      <select className={selectClass} value={value} onChange={(e) => onChange(e.target.value)}>
        {any && <option value="">{any}</option>}
        {options.map((o) => (
          <option key={o.value} value={o.value}>
            {o.label}
          </option>
        ))}
      </select>
    </label>
  );
}

function LaunchBurnupCard({
  charts,
  priority,
  scope,
  keepEffectivePriority,
  showReviewBand,
  onSelectScope,
  onToggleReviewBand,
}: {
  charts: TrackerChartsResponse;
  priority: TrackerPriority | "";
  scope: TrackerChartScope;
  keepEffectivePriority: boolean;
  showReviewBand: boolean;
  onSelectScope: (s: TrackerChartScope) => void;
  onToggleReviewBand: (show: boolean) => void;
}) {
  const stageRef = useRef<HTMLDivElement>(null);
  const compact = useChartCompact(stageRef);
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);

  const series = charts.burnup.series;
  const summary = charts.burnup.summary;
  const asOfDate = charts.asOfDate;

  const scopeLocked = Boolean(priority);
  const activeScope = priority || scope;
  const scopeLabel = SCOPE_LABELS[activeScope];

  const paceText = summary.weeklyPace > 0 ? `${summary.weeklyPace.toFixed(1)} / week` : "0 / week";
  const forecastSpanDays = summary.forecastDate ? diffUtcDays(summary.forecastDate, asOfDate) : 0;
  const forecastTooFar = Boolean(
    summary.forecastDate && summary.weeklyPace > 0 && summary.remainingToMerge > 0 && forecastSpanDays > FORECAST_MAX_PLOT_DAYS,
  );
  const forecastNote =
    summary.scope === 0
      ? "No items in scope"
      : summary.remainingToMerge === 0
        ? "Complete"
        : summary.weeklyPace === 0 || !summary.forecastDate
          ? "No recent merges"
          : forecastTooFar
            ? "Past 12 weeks"
            : `Est. ${formatDay(summary.forecastDate)}`;

  const latest: TrackerChartBurnupPoint = series[series.length - 1] ?? {
    date: asOfDate,
    scope: summary.scope,
    reviewPlus: summary.reviewPlus,
    done: summary.done,
  };
  const activePt = hoverIdx !== null && hoverIdx < series.length ? series[hoverIdx] : latest;
  const activeInReview = Math.max(0, activePt.reviewPlus - activePt.done);
  const activeRem = Math.max(0, activePt.scope - activePt.done);
  const activeDateText = `${formatDay(activePt.date)}${activePt.date === asOfDate ? " · Today" : ""}`;
  const activeValsText = showReviewBand
    ? `Scope ${activePt.scope} · In review ${activeInReview} · Done ${activePt.done} · Left to merge ${activeRem}`
    : `Scope ${activePt.scope} · Done ${activePt.done} · Left to merge ${activeRem}`;

  const forecastPlotDays =
    summary.forecastDate && summary.weeklyPace > 0 && summary.remainingToMerge > 0
      ? Math.min(FORECAST_MAX_PLOT_DAYS, Math.max(4, forecastSpanDays))
      : 0;
  const forecastPlotEndYmd = forecastPlotDays > 0 ? addUtcDays(asOfDate, forecastPlotDays) : asOfDate;

  return (
    <section aria-label="Launch burnup" className="rounded-xl border border-[#D9E0E0] bg-[#FBFCFB] p-5">
      <div className="mb-4 flex flex-col items-start justify-between gap-3 sm:flex-row sm:flex-wrap">
        <div>
          <h2 className="text-lg font-semibold text-[#0D1B1E]">Launch burnup</h2>
          <p className="text-xs text-[#5F7075]">Total scope against completed work over time ({scopeLabel}).</p>
        </div>
        <div className="flex flex-wrap items-center gap-3 text-xs">
          <div className="inline-flex rounded-lg border border-[#D9E0E0] bg-[#EDF0EF] p-0.5" role="group" aria-label="Burnup scope">
            {CHART_SCOPES.map((s) => (
              <button
                key={s.value}
                type="button"
                disabled={scopeLocked}
                aria-pressed={activeScope === s.value}
                onClick={() => onSelectScope(s.value)}
                className={`rounded-md px-2.5 py-1 font-medium ${
                  activeScope === s.value ? "bg-[#0D1B1E] text-white" : "text-[#3F5157] hover:text-[#0D1B1E]"
                } ${scopeLocked ? "opacity-50" : ""}`}
              >
                {s.label}
              </button>
            ))}
          </div>
          <label className="inline-flex items-center gap-1.5 text-[#3F5157]">
            <input
              type="checkbox"
              checked={showReviewBand}
              onChange={(e) => onToggleReviewBand(e.target.checked)}
              className="accent-[#0D1B1E]"
            />
            Show review band
          </label>
        </div>
      </div>

      {!keepEffectivePriority && activeScope !== "all" && (
        <div role="status" className="mb-4 rounded-lg border border-[#3F5157] bg-[#EDF0EF] px-3 py-2 text-xs text-[#0D1B1E]">
          Showing current labels only. Items without a current priority drop out of {scopeLabel}.
        </div>
      )}

      {/* 4 KPI tiles */}
      <div className="mb-4 grid grid-cols-2 gap-3 lg:grid-cols-4">
        <div className="rounded-lg border border-[#D9E0E0] bg-white px-3.5 py-2.5">
          <div className="text-xs text-[#5F7075]">Merged into development</div>
          <div className="mt-0.5 text-xl font-bold tabular-nums text-[#0D1B1E]">
            {summary.done} <span className="text-xs font-normal text-[#5F7075]">of {summary.scope}</span>
          </div>
        </div>
        <div className="rounded-lg border border-[#D9E0E0] bg-white px-3.5 py-2.5">
          <div className="text-xs text-[#5F7075]">In review</div>
          <div className="mt-0.5 text-xl font-bold tabular-nums text-[#3F5157]">{summary.inReview}</div>
        </div>
        <div className="rounded-lg border border-[#D9E0E0] bg-white px-3.5 py-2.5">
          <div className="text-xs text-[#5F7075]">Remaining to build</div>
          <div className="mt-0.5 text-xl font-bold tabular-nums text-[#0D1B1E]">{summary.remainingToBuild}</div>
        </div>
        <div className="rounded-lg border border-[#D9E0E0] bg-white px-3.5 py-2.5">
          <div className="text-xs text-[#5F7075]">4-week pace</div>
          <div className="mt-0.5 text-xl font-bold tabular-nums text-[#0D1B1E]">{paceText}</div>
          <div className="text-xs tabular-nums text-[#5F7075]">{forecastNote}</div>
        </div>
      </div>

      {series.length === 0 ? (
        <p className="rounded-lg border border-[#D9E0E0] bg-white px-4 py-6 text-center text-xs text-[#5F7075]">
          No history in this range.
        </p>
      ) : (
        <>
          <div className="mb-2 flex flex-wrap items-center justify-between gap-2 rounded-lg bg-[#EDF0EF] px-3 py-1.5 text-xs">
            <span className="font-medium text-[#3F5157]">{activeDateText}</span>
            <span className="font-mono tabular-nums text-[#0D1B1E]">{activeValsText}</span>
          </div>

          <div ref={stageRef} className="w-full overflow-x-auto">
            {(() => {
              const W = compact ? 340 : 840;
              const H = compact ? 220 : 290;
              const pad = compact ? { l: 34, r: 16, t: 22, b: 28 } : { l: 44, r: 28, t: 22, b: 34 };
              const plotW = W - pad.l - pad.r;
              const plotH = H - pad.t - pad.b;

              const minMs = parseUtcDayMs(series[0].date);
              const maxMs = parseUtcDayMs(forecastPlotEndYmd);
              const spanMs = Math.max(86_400_000, maxMs - minMs);
              const xForYmd = (ymd: string) => pad.l + ((parseUtcDayMs(ymd) - minMs) / spanMs) * plotW;

              const maxVal = Math.max(8, ...series.map((d) => d.scope));
              const yStep = maxVal <= 20 ? 5 : maxVal <= 50 ? 10 : 15;
              const maxY = Math.ceil((maxVal + 2) / yStep) * yStep;
              const yFor = (v: number) => pad.t + plotH - (v / maxY) * plotH;

              const gridVals: number[] = [];
              for (let v = 0; v <= maxY; v += yStep) gridVals.push(v);

              const totalSpanDays = Math.max(1, Math.round(spanMs / 86_400_000));
              const tickCount = compact ? 3 : 6;
              const xTicks = Array.from({ length: tickCount + 1 }, (_, i) => {
                const ymd = addUtcDays(series[0].date, Math.round((i / tickCount) * totalSpanDays));
                const anchor: "start" | "middle" | "end" =
                  compact && i === 0 ? "start" : compact && i === tickCount ? "end" : "middle";
                return { ymd, x: xForYmd(ymd), anchor, key: String(i) };
              });

              const scopePath = series.map((d, i) => `${i === 0 ? "M" : "L"}${xForYmd(d.date).toFixed(1)},${yFor(d.scope).toFixed(1)}`).join(" ");
              const reviewPath = series.map((d, i) => `${i === 0 ? "M" : "L"}${xForYmd(d.date).toFixed(1)},${yFor(d.reviewPlus).toFixed(1)}`).join(" ");
              const donePath = series.map((d, i) => `${i === 0 ? "M" : "L"}${xForYmd(d.date).toFixed(1)},${yFor(d.done).toFixed(1)}`).join(" ");

              const doneArea = [
                `M${xForYmd(series[0].date).toFixed(1)},${yFor(0).toFixed(1)}`,
                ...series.map((d) => `L${xForYmd(d.date).toFixed(1)},${yFor(d.done).toFixed(1)}`),
                `L${xForYmd(series[series.length - 1].date).toFixed(1)},${yFor(0).toFixed(1)}`,
                "Z",
              ].join(" ");

              const reviewBandArea = [
                ...series.map((d, i) => `${i === 0 ? "M" : "L"}${xForYmd(d.date).toFixed(1)},${yFor(d.reviewPlus).toFixed(1)}`),
                ...series.slice().reverse().map((d) => `L${xForYmd(d.date).toFixed(1)},${yFor(d.done).toFixed(1)}`),
                "Z",
              ].join(" ");

              const stepDays = series.length <= 35 ? 5 : series.length <= 100 ? 10 : 14;
              const markerIndices: number[] = [];
              for (let i = 0; i < series.length; i += stepDays) markerIndices.push(i);
              if (markerIndices[markerIndices.length - 1] !== series.length - 1) markerIndices.push(series.length - 1);

              const xToday = xForYmd(asOfDate);
              const targetDone =
                forecastPlotDays > 0
                  ? Math.min(latest.scope, latest.done + summary.weeklyPace * (forecastPlotDays / 7))
                  : latest.done;
              const xEnd = xForYmd(forecastPlotEndYmd);

              const colWidth = Math.max(4, (xForYmd(series[series.length - 1].date) - pad.l) / series.length);
              const hovered = hoverIdx !== null && hoverIdx < series.length ? series[hoverIdx] : null;
              const hoveredX = hovered ? xForYmd(hovered.date) : 0;

              return (
                <svg
                  viewBox={`0 0 ${W} ${H}`}
                  className="h-auto w-full select-none tabular-nums"
                  role="img"
                  aria-label="Launch burnup chart"
                  onMouseLeave={() => setHoverIdx(null)}
                >
                  <ChartGrid
                    width={W}
                    height={H}
                    pad={pad}
                    plotH={plotH}
                    gridVals={gridVals}
                    yFor={yFor}
                    xTicks={xTicks}
                  />

                  <line
                    x1={xToday.toFixed(1)}
                    y1={pad.t}
                    x2={xToday.toFixed(1)}
                    y2={pad.t + plotH}
                    stroke={TIDELINE_COLORS.muted}
                    strokeWidth="1"
                    strokeDasharray="3 3"
                  />
                  <text
                    x={xToday.toFixed(1)}
                    y={pad.t - 6}
                    textAnchor="middle"
                    fontSize="12"
                    fontWeight="600"
                    fill={TIDELINE_COLORS.slate}
                  >
                    Today
                  </text>

                  {showReviewBand && <path d={reviewBandArea} fill={TIDELINE_COLORS.shoal} opacity="0.65" />}
                  <path d={doneArea} fill={TIDELINE_COLORS.abyss} opacity="0.06" />
                  <path d={scopePath} fill="none" stroke={TIDELINE_COLORS.slate} strokeWidth="2" strokeDasharray="6 4" />
                  {showReviewBand && <path d={reviewPath} fill="none" stroke={TIDELINE_COLORS.slate} strokeWidth="1.5" />}
                  <path d={donePath} fill="none" stroke={TIDELINE_COLORS.abyss} strokeWidth="2.5" />

                  {forecastPlotDays > 0 && (
                    <g>
                      <line
                        x1={xToday.toFixed(1)}
                        y1={yFor(latest.scope).toFixed(1)}
                        x2={xEnd.toFixed(1)}
                        y2={yFor(latest.scope).toFixed(1)}
                        stroke={TIDELINE_COLORS.slate}
                        strokeWidth="1.5"
                        strokeDasharray="3 4"
                        opacity="0.55"
                      />
                      <line
                        x1={xToday.toFixed(1)}
                        y1={yFor(latest.done).toFixed(1)}
                        x2={xEnd.toFixed(1)}
                        y2={yFor(targetDone).toFixed(1)}
                        stroke={TIDELINE_COLORS.abyss}
                        strokeWidth="2"
                        strokeDasharray="5 4"
                        opacity="0.6"
                      />
                      <circle
                        cx={xEnd.toFixed(1)}
                        cy={yFor(targetDone).toFixed(1)}
                        r="4"
                        fill={TIDELINE_COLORS.paper}
                        stroke={TIDELINE_COLORS.abyss}
                        strokeWidth="2"
                      />
                      {!forecastTooFar && summary.forecastDate && (
                        <text
                          x={(xEnd - 6).toFixed(1)}
                          y={(yFor(targetDone) - 10).toFixed(1)}
                          textAnchor="end"
                          fontSize="12"
                          fontWeight="600"
                          fill={TIDELINE_COLORS.abyss}
                        >
                          {formatShortUtcDay(summary.forecastDate)}
                        </text>
                      )}
                    </g>
                  )}

                  {markerIndices.map((idx) => {
                    const d = series[idx];
                    const x = xForYmd(d.date).toFixed(1);
                    const yd = yFor(d.done).toFixed(1);
                    const ys = yFor(d.scope).toFixed(1);
                    const yReview = yFor(d.reviewPlus);
                    return (
                      <g key={d.date}>
                        <circle cx={x} cy={ys} r="3.5" fill={TIDELINE_COLORS.paper} stroke={TIDELINE_COLORS.slate} strokeWidth="1.8" />
                        {showReviewBand && (
                          <polygon
                            points={`${x},${(yReview - 4).toFixed(1)} ${(Number(x) + 4).toFixed(1)},${yReview.toFixed(1)} ${x},${(yReview + 4).toFixed(1)} ${(Number(x) - 4).toFixed(1)},${yReview.toFixed(1)}`}
                            fill={TIDELINE_COLORS.slate}
                          />
                        )}
                        <circle cx={x} cy={yd} r="3.8" fill={TIDELINE_COLORS.abyss} />
                      </g>
                    );
                  })}

                  {hovered && (
                    <g pointerEvents="none">
                      <line
                        x1={hoveredX.toFixed(1)}
                        y1={pad.t}
                        x2={hoveredX.toFixed(1)}
                        y2={pad.t + plotH}
                        stroke={TIDELINE_COLORS.abyss}
                        strokeWidth="1.5"
                        opacity="0.7"
                      />
                      <circle
                        cx={hoveredX.toFixed(1)}
                        cy={yFor(hovered.scope).toFixed(1)}
                        r="5"
                        fill={TIDELINE_COLORS.paper}
                        stroke={TIDELINE_COLORS.slate}
                        strokeWidth="2"
                      />
                      {showReviewBand && (
                        <circle
                          cx={hoveredX.toFixed(1)}
                          cy={yFor(hovered.reviewPlus).toFixed(1)}
                          r="4.5"
                          fill={TIDELINE_COLORS.shoal}
                          stroke={TIDELINE_COLORS.slate}
                          strokeWidth="1.8"
                        />
                      )}
                      <circle
                        cx={hoveredX.toFixed(1)}
                        cy={yFor(hovered.done).toFixed(1)}
                        r="5"
                        fill={TIDELINE_COLORS.abyss}
                      />
                    </g>
                  )}

                  {series.map((d, i) => (
                    <rect
                      key={d.date}
                      data-testid={`burnup-hit-${d.date}`}
                      x={(xForYmd(d.date) - colWidth / 2).toFixed(1)}
                      y={pad.t}
                      width={colWidth.toFixed(1)}
                      height={plotH}
                      fill="transparent"
                      className="cursor-crosshair"
                      onMouseEnter={() => setHoverIdx(i)}
                    />
                  ))}
                </svg>
              );
            })()}
          </div>
        </>
      )}

      <div className="mt-3 flex flex-wrap items-center justify-between gap-3 border-t border-[#D9E0E0] pt-3 text-xs text-[#5F7075]">
        <div className="flex flex-wrap items-center gap-4">
          <span className="inline-flex items-center gap-1.5">
            <svg width="18" height="12" aria-hidden="true">
              <line x1="0" y1="6" x2="18" y2="6" stroke={TIDELINE_COLORS.slate} strokeWidth="2" strokeDasharray="4 3" />
              <circle cx="9" cy="6" r="3" fill={TIDELINE_COLORS.paper} stroke={TIDELINE_COLORS.slate} strokeWidth="1.8" />
            </svg>
            Total scope
          </span>
          {showReviewBand && (
            <span className="inline-flex items-center gap-1.5">
              <svg width="18" height="12" aria-hidden="true">
                <rect x="1" y="2" width="16" height="8" rx="1" fill={TIDELINE_COLORS.shoal} />
                <line x1="1" y1="2" x2="17" y2="2" stroke={TIDELINE_COLORS.slate} strokeWidth="1.5" />
                <polygon points="9,0 12,3 9,6 6,3" fill={TIDELINE_COLORS.slate} />
              </svg>
              In review or done
            </span>
          )}
          <span className="inline-flex items-center gap-1.5">
            <svg width="18" height="12" aria-hidden="true">
              <line x1="0" y1="6" x2="18" y2="6" stroke={TIDELINE_COLORS.abyss} strokeWidth="2.5" />
              <circle cx="9" cy="6" r="3.5" fill={TIDELINE_COLORS.abyss} />
            </svg>
            Merged into development
          </span>
          <span className="inline-flex items-center gap-1.5">
            <svg width="18" height="12" aria-hidden="true">
              <line x1="0" y1="6" x2="18" y2="6" stroke={TIDELINE_COLORS.abyss} strokeWidth="2" strokeDasharray="3 3" opacity="0.55" />
            </svg>
            Forecast
          </span>
        </div>
        <span>Reconstructed from GitHub label history and tracker events.</span>
      </div>
    </section>
  );
}

type AgingCardModel = {
  column: TrackerBoardColumn;
  title: string;
  isDone14d: boolean;
  count: number;
  medianDays: number;
  oldestDays: number;
  limit: number | null;
  staleItems: TrackerChartAgingItem[];
};

function PipelineAgingAndFlowCard({
  charts,
  params,
  reviewAlertDays,
  progressAlertDays,
  showBacklog,
  showDoneInRange,
  highlightCfdCol,
  pinnedCfdCol,
  onHoverCfdCol,
  onTogglePinCfdCol,
  onToggleBacklog,
  onToggleDoneInRange,
}: {
  charts: TrackerChartsResponse;
  params: URLSearchParams;
  reviewAlertDays: number;
  progressAlertDays: number;
  showBacklog: boolean;
  showDoneInRange: boolean;
  highlightCfdCol: TrackerBoardColumn | null;
  pinnedCfdCol: TrackerBoardColumn | null;
  onHoverCfdCol: (col: TrackerBoardColumn | null) => void;
  onTogglePinCfdCol: (col: TrackerBoardColumn) => void;
  onToggleBacklog: (show: boolean) => void;
  onToggleDoneInRange: (show: boolean) => void;
}) {
  const byCol = new Map<TrackerBoardColumn, TrackerChartColumnAging>(
    charts.columnAging.columns.map((c) => [c.column, c]),
  );
  const cards: AgingCardModel[] = BOARD_COLUMNS.filter((c) => c.value !== "done").map((col) => {
    const bucket = byCol.get(col.value);
    const limit =
      col.value === "in_review"
        ? reviewAlertDays
        : col.value === "in_progress"
          ? progressAlertDays
          : null;
    const oldestItems = bucket?.oldestItems ?? [];
    const staleItems = limit !== null ? oldestItems.filter((it) => it.ageDays > limit) : [];
    return {
      column: col.value,
      title: col.label,
      isDone14d: false,
      count: bucket?.count ?? 0,
      medianDays: bucket?.medianDays ?? 0,
      oldestDays: bucket?.oldestDays ?? 0,
      limit,
      staleItems,
    };
  });
  cards.push({
    column: "done",
    title: "Done (14d)",
    isDone14d: true,
    count: charts.columnAging.done14d.count,
    medianDays: charts.columnAging.done14d.medianDays,
    oldestDays: charts.columnAging.done14d.oldestDays,
    limit: null,
    staleItems: [],
  });

  const maxCardCount = Math.max(1, ...cards.map((c) => c.count));

  const staleList = [
    ...(cards.find((c) => c.column === "in_review")?.staleItems ?? []).map((it) => ({
      ...it,
      colLabel: "In review",
    })),
    ...(cards.find((c) => c.column === "in_progress")?.staleItems ?? []).map((it) => ({
      ...it,
      colLabel: "In progress",
    })),
  ].sort((a, b) => b.ageDays - a.ageDays || a.number - b.number);

  return (
    <section aria-label="Pipeline aging and flow" className="space-y-5 rounded-xl border border-[#D9E0E0] bg-[#FBFCFB] p-5">
      <div>
        <h2 className="text-lg font-semibold text-[#0D1B1E]">Pipeline aging and flow</h2>
        <p className="text-xs text-[#5F7075]">Current items in each column and daily column counts over time.</p>
      </div>

      {/* Live column aging */}
      <div>
        <div className="mb-2.5 flex flex-wrap items-center justify-between gap-2">
          <h3 className="text-sm font-semibold text-[#0D1B1E]">Live column aging</h3>
          <span className="text-xs text-[#5F7075]">Click any column card to open its items on the board.</span>
        </div>

        <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-4 xl:grid-cols-5">
          {cards.map((card) => {
            const pct = Math.round((card.count / maxCardCount) * 100);
            const staleCount = card.staleItems.length;
            const needsAttention = card.limit !== null && (staleCount > 0 || (card.count > 0 && card.oldestDays > card.limit));
            const shownStaleCount = staleCount > 0 ? staleCount : needsAttention ? 1 : 0;
            const href = buildTrackerListHref(params, { status: card.column, view: "board" });

            return (
              <Link
                key={card.isDone14d ? "done14d" : card.column}
                to={href}
                onMouseEnter={() => onHoverCfdCol(card.column)}
                onMouseLeave={() => onHoverCfdCol(null)}
                onFocus={() => onHoverCfdCol(card.column)}
                onBlur={() => onHoverCfdCol(null)}
                className={`block rounded-lg border bg-white p-3 text-left transition-colors hover:bg-[#F6F9F9] ${
                  needsAttention ? "border-[#C8197C] ring-1 ring-[#C8197C]/20" : "border-[#D9E0E0]"
                }`}
              >
                <div className="flex items-center justify-between gap-1">
                  <span className={`inline-block rounded-full px-2 py-0.5 text-xs font-medium whitespace-nowrap ${STATUS_CLASS[card.column]}`}>
                    {card.title}
                  </span>
                  {needsAttention && <AlertRing active label="Needs action" />}
                </div>
                <div className="mt-2 text-2xl font-bold tabular-nums text-[#0D1B1E]">{card.count}</div>
                <div className="mt-1.5 h-1.5 w-full overflow-hidden rounded-full bg-[#EDF0EF]">
                  <div
                    style={{ width: `${pct}%` }}
                    className={`h-full rounded-full ${needsAttention ? "bg-[#C8197C]" : "bg-[#0D1B1E]"}`}
                  />
                </div>
                <div className="mt-2 text-xs tabular-nums text-[#5F7075]">
                  {card.isDone14d
                    ? "Merged in last 14d"
                    : card.count === 0
                      ? "No items waiting"
                      : `Median ${card.medianDays}d · Oldest ${card.oldestDays}d`}
                </div>
                {shownStaleCount > 0 && card.limit !== null && (
                  <div className="mt-1 text-xs font-semibold tabular-nums text-[#C8197C]">
                    {shownStaleCount} {shownStaleCount === 1 ? "item" : "items"} &gt; {card.limit}d
                  </div>
                )}
              </Link>
            );
          })}
        </div>

        {/* Waiting longest */}
        <section
          aria-label="Waiting longest"
          className={`mt-3 rounded-lg border bg-white px-3.5 py-2.5 text-xs ${
            staleList.length > 0 ? "border-[#C8197C]/50" : "border-[#D9E0E0]"
          }`}
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2 font-semibold text-[#0D1B1E]">
              <AlertRing active={staleList.length > 0} />
              <span>Waiting longest</span>
            </div>
            <span className="text-[#5F7075]">
              In review &gt; {reviewAlertDays}d or In progress &gt; {progressAlertDays}d
            </span>
          </div>
          {staleList.length > 0 ? (
            <ul className="mt-2 divide-y divide-[#EDF0EF]">
              {staleList.slice(0, 5).map((it) => (
                <li key={it.number} className="flex flex-col justify-between gap-1.5 py-1.5 sm:flex-row sm:items-center sm:gap-2">
                  <div className="flex min-w-0 flex-wrap items-center gap-2">
                    <span className="tabular-nums text-[#5F7075]">#{it.number}</span>
                    <Link
                      to={`/console/tracker/${it.number}`}
                      className="min-w-0 truncate text-left font-medium text-[#0D1B1E] hover:underline"
                    >
                      {it.title}
                    </Link>
                    <PriorityBadge priority={it.effectivePriority ?? it.priority} />
                  </div>
                  <div className="flex shrink-0 items-center gap-2 tabular-nums">
                    <span className="text-[#5F7075]">{it.colLabel}</span>
                    <span className="font-semibold text-[#C8197C]">{it.ageDays}d</span>
                  </div>
                </li>
              ))}
            </ul>
          ) : (
            <p className="mt-1.5 text-[#5F7075]">No items sit past the age limit right now.</p>
          )}
        </section>
      </div>

      {/* Cumulative Flow Diagram */}
      <CumulativeFlowSection
        rows={charts.cumulativeFlow}
        asOfDate={charts.asOfDate}
        showBacklog={showBacklog}
        showDoneInRange={showDoneInRange}
        highlightCfdCol={highlightCfdCol}
        pinnedCfdCol={pinnedCfdCol}
        onHoverCfdCol={onHoverCfdCol}
        onTogglePinCfdCol={onTogglePinCfdCol}
        onToggleBacklog={onToggleBacklog}
        onToggleDoneInRange={onToggleDoneInRange}
      />
    </section>
  );
}

function CfdLegendGlyph({ spec }: { spec: CfdSeriesSpec }) {
  return (
    <svg width="12" height="12" viewBox="0 0 12 12" aria-hidden="true">
      {spec.shape === "circle" && (
        <circle cx="6" cy="6" r="4.5" fill={spec.fill} stroke={spec.stroke} strokeWidth="1.5" />
      )}
      {spec.shape === "diamond" && (
        <polygon points="6,1 11,6 6,11 1,6" fill={spec.fill} stroke={spec.stroke} strokeWidth="1.3" />
      )}
      {spec.shape === "triangle" && (
        <polygon points="6,1.5 11,10.5 1,10.5" fill={spec.fill} stroke={spec.stroke} strokeWidth="1.3" />
      )}
      {spec.shape === "square" && (
        <rect x="1.5" y="1.5" width="9" height="9" rx="1.5" fill={spec.fill} stroke={spec.stroke} strokeWidth="1.3" />
      )}
    </svg>
  );
}

function CumulativeFlowSection({
  rows,
  asOfDate,
  showBacklog,
  showDoneInRange,
  highlightCfdCol,
  pinnedCfdCol,
  onHoverCfdCol,
  onTogglePinCfdCol,
  onToggleBacklog,
  onToggleDoneInRange,
}: {
  rows: TrackerChartCfdPoint[];
  asOfDate: string;
  showBacklog: boolean;
  showDoneInRange: boolean;
  highlightCfdCol: TrackerBoardColumn | null;
  pinnedCfdCol: TrackerBoardColumn | null;
  onHoverCfdCol: (col: TrackerBoardColumn | null) => void;
  onTogglePinCfdCol: (col: TrackerBoardColumn) => void;
  onToggleBacklog: (show: boolean) => void;
  onToggleDoneInRange: (show: boolean) => void;
}) {
  const stageRef = useRef<HTMLDivElement>(null);
  const compact = useChartCompact(stageRef);
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);

  const visibleSeries = CFD_SERIES.filter((s) => {
    if (s.key === "backlog" && !showBacklog) return false;
    if (s.key === "done" && !showDoneInRange) return false;
    return true;
  });

  const activeRow =
    rows.length === 0
      ? null
      : hoverIdx !== null && hoverIdx < rows.length
        ? rows[hoverIdx]
        : rows[rows.length - 1];

  const readoutDate = activeRow ? `${formatDay(activeRow.date)}${activeRow.date === asOfDate ? " · Today" : ""}` : "";
  const readoutVals = activeRow
    ? visibleSeries
        .slice()
        .reverse()
        .map((s) => `${s.label.replace(" (in range)", "")} ${activeRow[s.field]}`)
        .join(" · ")
    : "";

  return (
    <div className="border-t border-[#D9E0E0] pt-4">
      <div className="mb-2.5 flex flex-wrap items-center justify-between gap-3">
        <div>
          <h3 className="text-sm font-semibold text-[#0D1B1E]">Cumulative flow</h3>
          <p className="text-xs text-[#5F7075]">Wider bands show where items wait between steps.</p>
        </div>
        <div className="flex flex-wrap items-center gap-4 text-xs text-[#3F5157]">
          <label className="inline-flex items-center gap-1.5">
            <input
              type="checkbox"
              checked={showBacklog}
              onChange={(e) => onToggleBacklog(e.target.checked)}
              className="accent-[#0D1B1E]"
            />
            Show backlog
          </label>
          <label className="inline-flex items-center gap-1.5">
            <input
              type="checkbox"
              checked={showDoneInRange}
              onChange={(e) => onToggleDoneInRange(e.target.checked)}
              className="accent-[#0D1B1E]"
            />
            Show done in range
          </label>
        </div>
      </div>

      {rows.length === 0 ? (
        <p className="rounded-lg border border-[#D9E0E0] bg-white px-4 py-6 text-center text-xs text-[#5F7075]">
          No history in this range.
        </p>
      ) : (
        <>
          <div className="mb-2 flex flex-wrap items-center justify-between gap-2 rounded-lg bg-[#EDF0EF] px-3 py-1.5 text-xs">
            <span className="font-medium text-[#3F5157]">{readoutDate}</span>
            <span className="font-mono tabular-nums text-[#0D1B1E]">{readoutVals}</span>
          </div>

          <div ref={stageRef} className="w-full overflow-x-auto">
            {(() => {
              const W = compact ? 340 : 840;
              const H = compact ? 210 : 260;
              const pad = compact ? { l: 34, r: 12, t: 16, b: 28 } : { l: 44, r: 22, t: 16, b: 34 };
              const plotW = W - pad.l - pad.r;
              const plotH = H - pad.t - pad.b;

              const rowTotals = rows.map((r) => visibleSeries.reduce((sum, s) => sum + r[s.field], 0));
              const maxTotal = Math.max(8, ...rowTotals);
              const yStep = maxTotal <= 25 ? 5 : maxTotal <= 60 ? 10 : 15;
              const maxY = Math.ceil((maxTotal + 2) / yStep) * yStep;
              const xFor = (i: number) => pad.l + (i / Math.max(1, rows.length - 1)) * plotW;
              const yFor = (v: number) => pad.t + plotH - (v / maxY) * plotH;

              const stacks = visibleSeries.map((s) => ({ ...s, pts: [] as { x: number; y0: number; y1: number }[] }));
              for (let i = 0; i < rows.length; i++) {
                let acc = 0;
                for (const st of stacks) {
                  const y0 = acc;
                  acc += rows[i][st.field];
                  st.pts.push({ x: xFor(i), y0, y1: acc });
                }
              }

              const gridVals: number[] = [];
              for (let v = 0; v <= maxY; v += yStep) gridVals.push(v);

              const tickCount = compact ? 3 : 6;
              const xTicks = Array.from({ length: tickCount + 1 }, (_, t) => {
                const idx = Math.round((t / tickCount) * (rows.length - 1));
                const anchor: "start" | "middle" | "end" =
                  compact && t === 0 ? "start" : compact && t === tickCount ? "end" : "middle";
                return { key: String(t), x: xFor(idx), ymd: rows[idx].date, anchor };
              });

              const colW = Math.max(4, plotW / rows.length);
              const ruleX = hoverIdx !== null && hoverIdx < rows.length ? xFor(hoverIdx) : null;

              return (
                <svg
                  viewBox={`0 0 ${W} ${H}`}
                  className="h-auto w-full select-none tabular-nums"
                  role="img"
                  aria-label="Cumulative flow diagram"
                  onMouseLeave={() => setHoverIdx(null)}
                >
                  <ChartGrid
                    width={W}
                    height={H}
                    pad={pad}
                    plotH={plotH}
                    gridVals={gridVals}
                    yFor={yFor}
                    xTicks={xTicks}
                    afterGrid={
                      <>
                        {stacks.map((st) => {
                          const topPts = st.pts.map((p, i) => `${i === 0 ? "M" : "L"}${p.x.toFixed(1)},${yFor(p.y1).toFixed(1)}`).join(" ");
                          const botPts = st.pts.slice().reverse().map((p) => `L${p.x.toFixed(1)},${yFor(p.y0).toFixed(1)}`).join(" ");
                          const dimmed = highlightCfdCol !== null && highlightCfdCol !== st.key;
                          const focused = highlightCfdCol === st.key;
                          return (
                            <g key={st.key} data-testid={`cfd-band-${st.key}`} style={{ opacity: dimmed ? 0.25 : 1 }}>
                              <path d={`${topPts} ${botPts} Z`} fill={st.fill} fillOpacity="0.88" />
                              <path d={topPts} fill="none" stroke={st.stroke} strokeWidth={focused ? 2.2 : 1.2} />
                            </g>
                          );
                        })}
                      </>
                    }
                  />

                  {ruleX !== null && (
                    <line
                      x1={ruleX.toFixed(1)}
                      y1={pad.t}
                      x2={ruleX.toFixed(1)}
                      y2={pad.t + plotH}
                      stroke={TIDELINE_COLORS.abyss}
                      strokeWidth="1.5"
                      opacity="0.7"
                      pointerEvents="none"
                    />
                  )}

                  {rows.map((r, i) => (
                    <rect
                      key={r.date}
                      data-testid={`cfd-hit-${r.date}`}
                      x={(xFor(i) - colW / 2).toFixed(1)}
                      y={pad.t}
                      width={colW.toFixed(1)}
                      height={plotH}
                      fill="transparent"
                      className="cursor-crosshair"
                      onMouseEnter={() => setHoverIdx(i)}
                    />
                  ))}
                </svg>
              );
            })()}
          </div>

          <div className="mt-3 flex flex-wrap items-center gap-2 border-t border-[#D9E0E0] pt-3 text-xs">
            {visibleSeries
              .slice()
              .reverse()
              .map((s) => (
                <button
                  key={s.key}
                  type="button"
                  onMouseEnter={() => onHoverCfdCol(s.key)}
                  onMouseLeave={() => onHoverCfdCol(null)}
                  onFocus={() => onHoverCfdCol(s.key)}
                  onBlur={() => onHoverCfdCol(null)}
                  onClick={() => onTogglePinCfdCol(s.key)}
                  aria-pressed={pinnedCfdCol === s.key}
                  className={`inline-flex items-center gap-1.5 rounded-full border bg-white px-2.5 py-0.5 text-xs text-[#3F5157] hover:border-[#0D1B1E] ${
                    highlightCfdCol === s.key ? "border-[#0D1B1E] font-medium text-[#0D1B1E]" : "border-[#D9E0E0]"
                  }`}
                >
                  <CfdLegendGlyph spec={s} />
                  <span>{s.label}</span>
                </button>
              ))}
          </div>
        </>
      )}
    </div>
  );
}

function ChartGrid({
  width,
  height,
  pad,
  plotH,
  gridVals,
  yFor,
  xTicks,
  afterGrid,
}: {
  width: number;
  height: number;
  pad: { l: number; r: number; t: number; b: number };
  plotH: number;
  gridVals: number[];
  yFor: (v: number) => number;
  xTicks: { key: string; x: number; ymd: string; anchor: "start" | "middle" | "end" }[];
  afterGrid?: ReactNode;
}) {
  return (
    <>
      {gridVals.map((v) => (
        <g key={v}>
          <line
            x1={pad.l}
            y1={yFor(v).toFixed(1)}
            x2={width - pad.r}
            y2={yFor(v).toFixed(1)}
            stroke={TIDELINE_COLORS.fog}
            strokeWidth="1"
          />
          <text x={pad.l - 8} y={(yFor(v) + 4).toFixed(1)} textAnchor="end" fontSize="12" fill={TIDELINE_COLORS.muted}>
            {v}
          </text>
        </g>
      ))}
      {afterGrid}
      <line x1={pad.l} y1={pad.t + plotH} x2={width - pad.r} y2={pad.t + plotH} stroke={TIDELINE_COLORS.line} strokeWidth="1" />
      {xTicks.map((t) => (
        <text key={`${t.key}-${t.ymd}`} x={t.x.toFixed(1)} y={height - 8} textAnchor={t.anchor} fontSize="12" fill={TIDELINE_COLORS.muted}>
          {formatShortUtcDay(t.ymd)}
        </text>
      ))}
    </>
  );
}
