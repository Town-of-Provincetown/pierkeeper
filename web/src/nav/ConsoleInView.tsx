import { useMemo, useState } from "react";
import { Link, useLocation } from "react-router";
import { bboxIntersects, bboxOf, type Bbox } from "../lib/geoBounds";
import { useMapData } from "../map/useMapData";
import { useFrameView } from "../map/MapFrame";
import { useTenant } from "../tenant/TenantThemeProvider";
import { visibleBounds } from "./chartFrame";
import {
  mooringRecordStatus,
  useConsoleChartView,
  type ChartRecord,
  type ChartRecordStatus,
  type LocatedRecord,
} from "./chartRecords";
import { ListMapSwitch } from "./ListMapSwitch";
import { parseConsoleDetailRoute, useConsole } from "./consoleState";

/** Reads the moorings of the town from the chart data (GET /map). Features without a point are skipped. */
export function mooringsFromMapData(moorings: unknown): ChartRecord[] {
  const features = (moorings as GeoJSON.FeatureCollection | null | undefined)?.features;
  if (!Array.isArray(features)) return [];
  const out: ChartRecord[] = [];
  for (const f of features) {
    const p = (f.properties ?? {}) as Record<string, unknown>;
    if (f.geometry?.type !== "Point" || typeof p.id !== "string") continue;
    const [lng, lat] = f.geometry.coordinates;
    if (typeof lng !== "number" || typeof lat !== "number") continue;
    const str = (k: string) => (typeof p[k] === "string" && p[k] ? (p[k] as string) : undefined);
    out.push({
      id: p.id,
      label: str("label") ?? p.id,
      route: `/console/moorings/${encodeURIComponent(p.id)}`,
      detail: [str("holderName"), str("vesselName"), str("permitNumber")].filter(Boolean).join(" · ") || undefined,
      status: mooringRecordStatus(str("status")),
      places: [{ point: [lng, lat] }],
    });
  }
  return out;
}

function inBox(record: LocatedRecord, box: Bbox): boolean {
  return record.geometries.some((g) => {
    const b = bboxOf(g);
    return b !== null && bboxIntersects(b, box);
  });
}

// The moorings that need an action come first. Another kind of record keeps the order of its list.
const MOORING_ORDER: string[] = [
  "applied_for",
  "expired_reserved",
  "derelict",
  "available",
  "assigned",
  "expired",
  "inactive",
  "removed",
  "default",
];

const byLabel = (a: ChartRecord, b: ChartRecord) =>
  a.label.localeCompare(b.label, undefined, { numeric: true, sensitivity: "base" });

// The moorings of the town, for a page that shows no records of its own on the chart.
function townMoorings(moorings: unknown): LocatedRecord[] {
  return mooringsFromMapData(moorings)
    .map((m) => ({
      ...m,
      geometries: m.places.flatMap((p) => ("point" in p ? [{ type: "Point" as const, coordinates: [...p.point] }] : [])),
    }))
    .sort(byLabel);
}

/**
 * ConsoleInView fills Visor, Left side and Right side when no record is selected (#843). It lists the
 * records of the page in the Console that the chart shows next to the panel. A page with no records on
 * the chart lists the moorings. A status chip and a text filter narrow the list. A move of the chart
 * updates it. A row opens that record in the same position.
 */
export function ConsoleInView() {
  const tenant = useTenant();
  const { position, openFromChart, requestPosition } = useConsole();
  const { data, loading } = useMapData();
  const view = useFrameView();
  const { pathname, search } = useLocation();
  const [status, setStatus] = useState<string | null>(null);
  const [filter, setFilter] = useState("");
  const compact = position === "visor";

  const onRecordPage = parseConsoleDetailRoute(pathname) !== null;
  const page = useConsoleChartView(null, data);
  const set = page?.mode === "list" ? page.set : null;
  const kind = set?.kind ?? "mooring";
  const noun = set?.noun ?? { one: "mooring", many: "moorings" };
  // The list under this one keeps its filters. A record page goes back to the whole list.
  const indexRoute = set && !onRecordPage ? `${pathname}${search}` : (set?.indexRoute ?? "/console/moorings");
  const all = useMemo(
    () => (page?.mode === "list" ? page.records : townMoorings(tenant ? data?.moorings : null)),
    [page, tenant, data],
  );
  const located = useMemo(() => all.filter((r) => r.geometries.length > 0), [all]);
  const withoutPlace = all.length - located.length + (set?.withoutLocation ?? 0);
  const viewportW = typeof window === "undefined" ? 1440 : window.innerWidth;
  const inView = useMemo(() => {
    if (!view) return located;
    const box = visibleBounds(view, position, viewportW);
    return located.filter((m) => inBox(m, box));
  }, [located, view, position, viewportW]);

  const counts = useMemo(() => {
    const c = new Map<string, ChartRecordStatus & { count: number }>();
    for (const { status: st } of inView) {
      if (st) c.set(st.key, { ...st, count: (c.get(st.key)?.count ?? 0) + 1 });
    }
    const chips = [...c.values()];
    if (kind !== "mooring") return chips;
    return chips.sort((a, b) => MOORING_ORDER.indexOf(a.key) - MOORING_ORDER.indexOf(b.key));
  }, [inView, kind]);

  const q = filter.trim().toLowerCase();
  const rows = useMemo(
    () =>
      inView
        .filter((m) => !status || m.status?.key === status)
        .filter((m) => !q || [m.label, m.detail].some((v) => v?.toLowerCase().includes(q))),
    [inView, status, q],
  );

  const open = (m: ChartRecord) => {
    if (m.route) openFromChart({ kind, id: m.id, label: m.label, route: m.route });
  };

  const heading = (
    <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1">
      <h2 className="text-sm font-semibold text-tideline-abyss">In view on the chart</h2>
      <p className="tideline-tabular text-xs text-tideline-slate" role="status" aria-live="polite">
        {tenant
          ? `${inView.length} ${inView.length === 1 ? noun.one : noun.many} in view`
          : "Open a town"}
      </p>
    </div>
  );

  if (!tenant) {
    return (
      <section aria-label="In view on the chart" data-console-in-view="true" className="space-y-2 p-4">
        {heading}
        <p className="text-sm text-tideline-slate">
          Open a town on the chart. The Console then lists the moorings that you can see.
        </p>
      </section>
    );
  }

  const chips = counts.length > 0 && (
    <div role="group" aria-label="Filter by status" className={compact ? "hidden shrink-0 gap-1.5 md:flex" : "flex flex-wrap gap-1.5"}>
      <button
        type="button"
        aria-pressed={status === null}
        onClick={() => setStatus(null)}
        className={chipClass(status === null)}
      >
        All <span className="tideline-tabular">{inView.length}</span>
      </button>
      {counts.map(({ key: k, label, color, count }) => (
        <button
          key={k}
          type="button"
          aria-pressed={status === k}
          onClick={() => setStatus(status === k ? null : k)}
          className={chipClass(status === k)}
        >
          <span aria-hidden="true" className="inline-block h-2 w-2 rounded-full" style={{ backgroundColor: color }} />
          {label} <span className="tideline-tabular">{count}</span>
        </button>
      ))}
    </div>
  );

  const list =
    set?.problem ? (
      <div role="alert" className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-rose-200 bg-rose-50 px-3 py-2 text-sm text-rose-900">
        <span>{set.problem.message}</span>
        <button type="button" onClick={set.problem.retry} className="min-h-9 rounded-lg border border-rose-300 bg-tideline-paper px-3 py-1 font-medium hover:bg-rose-100">
          Try again
        </button>
      </div>
    ) : loading && !data ? (
      <p className="px-1 py-2 text-sm text-tideline-slate">Loading the chart…</p>
    ) : inView.length === 0 ? (
      <p className="px-1 py-2 text-sm text-tideline-slate">
        {set && all.length === 0
          ? `The list has no ${noun.many} to show.`
          : set && located.length === 0
            ? `No ${noun.one} in the list has a location.`
            : `No ${noun.many} in view. Move or zoom out the chart to see more.`}
      </p>
    ) : rows.length === 0 ? (
      <p className="px-1 py-2 text-sm text-tideline-slate">No {noun.many} in view match the filter.</p>
    ) : (
      <ul
        aria-label={`${noun.many.charAt(0).toUpperCase()}${noun.many.slice(1)} in view`}
        className={compact ? "flex gap-2 overflow-x-auto pb-1" : "divide-y divide-tideline-line/70"}
      >
        {rows.map((m) => {
          return (
            <li key={m.id} className={compact ? "shrink-0" : undefined}>
              <button
                type="button"
                onClick={() => open(m)}
                data-in-view-record={m.id}
                disabled={!m.route}
                className={`w-full text-left focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta ${
                  compact
                    ? "flex min-h-11 w-56 flex-col justify-center rounded-xl border border-tideline-line bg-tideline-paper px-3 py-2 hover:bg-tideline-fog"
                    : "flex min-h-11 items-center justify-between gap-3 rounded-lg px-2 py-2 hover:bg-tideline-fog"
                }`}
              >
                <span className="min-w-0">
                  <span className="tideline-mono block truncate text-sm font-semibold text-tideline-abyss">{m.label}</span>
                  {m.detail && <span className="block truncate text-xs text-tideline-slate">{m.detail}</span>}
                </span>
                {m.status && (
                  <span className={`inline-flex shrink-0 items-center gap-1.5 text-xs font-medium text-tideline-slate ${compact ? "mt-1" : ""}`}>
                    <span aria-hidden="true" className="inline-block h-2.5 w-2.5 rounded-full" style={{ backgroundColor: m.status.color }} />
                    {m.status.label}
                  </span>
                )}
              </button>
            </li>
          );
        })}
      </ul>
    );

  return (
    <section
      aria-label="In view on the chart"
      data-console-in-view="true"
      className={compact ? "space-y-2 px-4 py-3" : "flex min-h-0 flex-col gap-3 p-4"}
    >
      {heading}
      {!compact && chips}
      <div className="flex flex-wrap items-center gap-2">
        {compact && chips}
        <input
          type="search"
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
          aria-label={`Filter ${noun.many} in view`}
          placeholder={kind === "mooring" ? "Filter by mooring, holder, vessel or permit" : `Filter ${noun.many}`}
          className="min-h-9 min-w-0 flex-1 rounded-full border border-tideline-line bg-tideline-paper px-3 text-sm text-tideline-abyss placeholder:text-tideline-muted focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta"
        />
        {set && !onRecordPage ? (
          <ListMapSwitch />
        ) : (
          <Link
            to={indexRoute}
            onClick={() => requestPosition("half")}
            className="shrink-0 rounded-full px-2 py-1 text-xs font-medium text-tideline-slate hover:bg-tideline-fog hover:text-tideline-abyss"
          >
            All {noun.many}
          </Link>
        )}
      </div>
      {list}
      {set?.total !== undefined && (
        <p className="px-1 text-xs text-tideline-slate">
          The chart shows {all.length} of {set.total} {noun.many}. Use the filters of the list to show fewer.
        </p>
      )}
      {set?.matching !== undefined && set.matching > all.length && (
        <p className="px-1 text-xs text-tideline-slate">
          The chart shows one page of the list: {all.length} of {set.matching} {noun.many}. Go to List to change the page.
        </p>
      )}
      {withoutPlace > 0 && (
        <p className="px-1 text-xs text-tideline-slate">
          {withoutPlace} {withoutPlace === 1 ? `${noun.one} in the list has` : `${noun.many} in the list have`} no location on the chart.
        </p>
      )}
    </section>
  );
}

function chipClass(active: boolean): string {
  return `inline-flex min-h-8 items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-xs font-medium focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta ${
    active
      ? "border-tideline-abyss bg-tideline-abyss text-tideline-paper"
      : "border-tideline-line bg-tideline-paper text-tideline-slate hover:bg-tideline-fog hover:text-tideline-abyss"
  }`;
}
