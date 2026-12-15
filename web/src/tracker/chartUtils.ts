import { useEffect, useState, type RefObject } from "react";
import type { components, paths } from "@harbor/core";
import { PULLS_SOURCE } from "./shared";

// Shared helpers, types, and persistence for tracker charts and the compact summary strip (#491).

export type TrackerChartsResponse = components["schemas"]["TrackerChartsResponse"];
export type TrackerChartRange = components["schemas"]["TrackerChartRange"];
export type TrackerChartScope = components["schemas"]["TrackerChartScope"];
export type TrackerChartBurnupPoint = components["schemas"]["TrackerChartBurnupPoint"];
export type TrackerChartBurnupSummary = components["schemas"]["TrackerChartBurnupSummary"];
export type TrackerChartAgingItem = components["schemas"]["TrackerChartAgingItem"];
export type TrackerChartColumnAging = components["schemas"]["TrackerChartColumnAging"];
export type TrackerChartCfdPoint = components["schemas"]["TrackerChartCfdPoint"];
export type ChartsQuery = NonNullable<paths["/admin/tracker/charts"]["get"]["parameters"]["query"]>;

export const DEFAULT_REVIEW_ALERT_DAYS = 2;
export const DEFAULT_PROGRESS_ALERT_DAYS = 5;
export const MIN_ALERT_DAYS = 1;
export const MAX_ALERT_DAYS = 30;
export const FORECAST_MAX_PLOT_DAYS = 84;

export const REVIEW_ALERT_STORAGE_KEY = "pk.tracker.reviewAlertDays";
export const PROGRESS_ALERT_STORAGE_KEY = "pk.tracker.progressAlertDays";

export const CHART_RANGES: { value: TrackerChartRange; label: string }[] = [
  { value: "30d", label: "30d" },
  { value: "90d", label: "90d" },
  { value: "6m", label: "6m" },
  { value: "all", label: "All" },
];

export const CHART_SCOPES: { value: TrackerChartScope; label: string }[] = [
  { value: "P1", label: "P1" },
  { value: "P1+P2", label: "P1 + P2" },
  { value: "all", label: "All items" },
];

const SHARED_FILTER_KEYS = ["q", "source", "kind", "priority", "area"] as const;
const SHORT_MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];

export function parseAlertDays(raw: string | null | undefined): number | null {
  if (!raw) return null;
  const trimmed = raw.trim();
  if (!/^\d+$/.test(trimmed)) return null;
  const n = Number.parseInt(trimmed, 10);
  if (!Number.isFinite(n) || n < MIN_ALERT_DAYS || n > MAX_ALERT_DAYS) return null;
  return n;
}

export function clampAlertDays(n: number, fallback: number): number {
  if (!Number.isFinite(n)) return fallback;
  return Math.max(MIN_ALERT_DAYS, Math.min(MAX_ALERT_DAYS, Math.round(n)));
}

export function readStoredAlertDays(storageKey: string): number | null {
  try {
    return parseAlertDays(window.localStorage.getItem(storageKey));
  } catch {
    return null;
  }
}

export function writeStoredAlertDays(storageKey: string, value: number): void {
  try {
    window.localStorage.setItem(storageKey, String(value));
  } catch {
    // Ignore storage restrictions in private contexts.
  }
}

/** Read custom alert age limits from URL query params first, then localStorage, then defaults (2d / 5d). */
export function resolveAlertDays(params: URLSearchParams): { reviewAlertDays: number; progressAlertDays: number } {
  return {
    reviewAlertDays:
      parseAlertDays(params.get("reviewAlertDays")) ??
      readStoredAlertDays(REVIEW_ALERT_STORAGE_KEY) ??
      DEFAULT_REVIEW_ALERT_DAYS,
    progressAlertDays:
      parseAlertDays(params.get("progressAlertDays")) ??
      readStoredAlertDays(PROGRESS_ALERT_STORAGE_KEY) ??
      DEFAULT_PROGRESS_ALERT_DAYS,
  };
}

export function parseUtcDayMs(ymd: string): number {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(ymd);
  if (!m) return 0;
  return Date.UTC(Number(m[1]), Number(m[2]) - 1, Number(m[3]));
}

export function addUtcDays(ymd: string, days: number): string {
  const dt = new Date(parseUtcDayMs(ymd) + days * 86_400_000);
  const y = dt.getUTCFullYear();
  const m = String(dt.getUTCMonth() + 1).padStart(2, "0");
  const d = String(dt.getUTCDate()).padStart(2, "0");
  return `${y}-${m}-${d}`;
}

export function diffUtcDays(later: string, earlier: string): number {
  return Math.round((parseUtcDayMs(later) - parseUtcDayMs(earlier)) / 86_400_000);
}

/** Format YYYY-MM-DD as short UTC calendar date ("Sep 10") for chart axes. */
export function formatShortUtcDay(ymd: string): string {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(ymd);
  if (!m) return ymd;
  return `${SHORT_MONTHS[Number(m[2]) - 1]} ${Number(m[3])}`;
}

/** Build a link from Progress back to Items (/console/tracker) keeping active shared filters. */
export function buildTrackerListHref(
  params: URLSearchParams,
  opts: { status?: string; view?: "list" | "board" } = {},
): string {
  const next = new URLSearchParams();
  for (const k of SHARED_FILTER_KEYS) {
    const v = params.get(k);
    if (v) next.set(k, v);
  }
  if (opts.status && opts.status !== "open") next.set("status", opts.status);
  if (opts.view === "board") next.set("view", "board");
  const qs = next.toString();
  return qs ? `/console/tracker?${qs}` : "/console/tracker";
}

/** Build a link from Items (/console/tracker) to Progress keeping compatible shared filters. */
export function buildTrackerProgressHref(
  params: URLSearchParams,
  opts: { scope?: TrackerChartScope; dropPriority?: boolean } = {},
): string {
  const next = new URLSearchParams();
  for (const k of SHARED_FILTER_KEYS) {
    if (opts.dropPriority && k === "priority") continue;
    const v = params.get(k);
    if (!v) continue;
    if (k === "source" && (v === "all" || v === PULLS_SOURCE)) continue;
    next.set(k, v);
  }
  if (opts.scope) next.set("scope", opts.scope);
  const qs = next.toString();
  return qs ? `/console/tracker/progress?${qs}` : "/console/tracker/progress";
}

/** Measure container width so charts switch cleanly between phone (390 px) and desktop (1440 px) viewBoxes. */
export function useChartCompact(ref: RefObject<HTMLElement | null>): boolean {
  const measure = () => {
    const w = ref.current?.clientWidth ?? 0;
    if (w > 0) return w < 500;
    return typeof window !== "undefined" ? window.innerWidth < 640 : false;
  };
  const [compact, setCompact] = useState<boolean>(() => measure());

  useEffect(() => {
    const update = () => setCompact(measure());
    update();
    const el = ref.current;
    const ro = el && typeof ResizeObserver !== "undefined" ? new ResizeObserver(update) : null;
    if (el && ro) ro.observe(el);
    window.addEventListener("resize", update);
    return () => {
      ro?.disconnect();
      window.removeEventListener("resize", update);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  return compact;
}

export function ageDaysForColumns(charts: TrackerChartsResponse | null): Map<number, number> {
  const map = new Map<number, number>();
  if (!charts) return map;
  for (const col of charts.columnAging.columns) {
    for (const item of col.oldestItems) {
      map.set(item.number, item.ageDays);
    }
  }
  return map;
}
