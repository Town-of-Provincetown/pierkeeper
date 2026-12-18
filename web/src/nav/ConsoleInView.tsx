import { useMemo, useState } from "react";
import { Link } from "react-router";
import { useMapData } from "../map/useMapData";
import { useFrameView } from "../map/MapFrame";
import type { FrameView } from "../map/frameStore";
import { MOORING_STATUS_COLORS, MOORING_STATUS_LABELS, type MooringStatus } from "../map/featureStyles";
import { useTenant } from "../tenant/TenantThemeProvider";
import { isSidePosition, useConsole, type ConsolePosition } from "./consoleState";

/** One mooring on the chart, as the Console list shows it. */
export type InViewMooring = {
  id: string;
  label: string;
  status: string;
  holderName?: string;
  vesselName?: string;
  permitNumber?: string;
  lng: number;
  lat: number;
};

type Bbox = [number, number, number, number];

/** Reads the moorings of the town from the chart data (GET /map). Features without a point are skipped. */
export function mooringsFromMapData(moorings: unknown): InViewMooring[] {
  const features = (moorings as GeoJSON.FeatureCollection | null | undefined)?.features;
  if (!Array.isArray(features)) return [];
  const out: InViewMooring[] = [];
  for (const f of features) {
    const p = (f.properties ?? {}) as Record<string, unknown>;
    if (f.geometry?.type !== "Point" || typeof p.id !== "string") continue;
    const [lng, lat] = f.geometry.coordinates;
    if (typeof lng !== "number" || typeof lat !== "number") continue;
    const str = (k: string) => (typeof p[k] === "string" && p[k] ? (p[k] as string) : undefined);
    out.push({
      id: p.id,
      label: str("label") ?? p.id,
      status: str("status") ?? "default",
      holderName: str("holderName"),
      vesselName: str("vesselName"),
      permitNumber: str("permitNumber"),
      lng,
      lat,
    });
  }
  return out;
}

/**
 * Returns the part of the chart that the Console panel does not cover. Left side and Right side cover
 * 40% of the width from 768 px (72% up to 300 px below 768 px). Visor covers the top band.
 */
export function visibleBounds(view: FrameView, position: ConsolePosition, viewportW: number): Bbox {
  const [w, s, e, n] = view.bounds;
  const width = e - w;
  if (isSidePosition(position)) {
    const share = viewportW >= 768 ? 0.4 : Math.min(0.72, 300 / Math.max(1, viewportW));
    return position === "left" ? [w + width * share, s, e, n] : [w, s, e - width * share, n];
  }
  if (position === "visor") return [w, s, e, n - (n - s) * 0.25];
  return [w, s, e, n];
}

function inBox(m: InViewMooring, box: Bbox): boolean {
  return m.lng >= box[0] && m.lng <= box[2] && m.lat >= box[1] && m.lat <= box[3];
}

function statusKey(status: string): MooringStatus {
  return status in MOORING_STATUS_COLORS ? (status as MooringStatus) : "default";
}

const STATUS_ORDER: MooringStatus[] = [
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

const byLabel = (a: InViewMooring, b: InViewMooring) =>
  a.label.localeCompare(b.label, undefined, { numeric: true, sensitivity: "base" });

/**
 * ConsoleInView fills Visor, Left side and Right side when no record is selected (#843). It lists the
 * moorings that the chart shows next to the panel, with a count for each status. A status chip and a text
 * filter narrow the list. A move of the chart updates it. A row opens that mooring in the same position.
 */
export function ConsoleInView() {
  const tenant = useTenant();
  const { position, openFromChart } = useConsole();
  const { data, loading } = useMapData();
  const view = useFrameView();
  const [status, setStatus] = useState<MooringStatus | null>(null);
  const [filter, setFilter] = useState("");
  const compact = position === "visor";

  const all = useMemo(() => mooringsFromMapData(tenant ? data?.moorings : null), [tenant, data]);
  const viewportW = typeof window === "undefined" ? 1440 : window.innerWidth;
  const inView = useMemo(() => {
    if (!view) return all;
    const box = visibleBounds(view, position, viewportW);
    return all.filter((m) => inBox(m, box));
  }, [all, view, position, viewportW]);

  const counts = useMemo(() => {
    const c = new Map<MooringStatus, number>();
    for (const m of inView) c.set(statusKey(m.status), (c.get(statusKey(m.status)) ?? 0) + 1);
    return STATUS_ORDER.filter((k) => c.has(k)).map((k) => ({ status: k, count: c.get(k)! }));
  }, [inView]);

  const q = filter.trim().toLowerCase();
  const rows = useMemo(
    () =>
      inView
        .filter((m) => !status || statusKey(m.status) === status)
        .filter(
          (m) =>
            !q ||
            [m.label, m.holderName, m.vesselName, m.permitNumber].some((v) => v?.toLowerCase().includes(q)),
        )
        .sort(byLabel),
    [inView, status, q],
  );

  const open = (m: InViewMooring) =>
    openFromChart({
      kind: "mooring",
      id: m.id,
      label: m.label,
      route: `/console/moorings/${encodeURIComponent(m.id)}`,
    });

  const heading = (
    <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1">
      <h2 className="text-sm font-semibold text-tideline-abyss">In view on the chart</h2>
      <p className="tideline-tabular text-xs text-tideline-slate" role="status" aria-live="polite">
        {tenant
          ? `${inView.length} ${inView.length === 1 ? "mooring" : "moorings"} in view`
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

  const chips = (
    <div role="group" aria-label="Filter by status" className="flex flex-wrap gap-1.5">
      <button
        type="button"
        aria-pressed={status === null}
        onClick={() => setStatus(null)}
        className={chipClass(status === null)}
      >
        All <span className="tideline-tabular">{inView.length}</span>
      </button>
      {counts.map(({ status: k, count }) => (
        <button
          key={k}
          type="button"
          aria-pressed={status === k}
          onClick={() => setStatus(status === k ? null : k)}
          className={chipClass(status === k)}
        >
          <span aria-hidden="true" className="inline-block h-2 w-2 rounded-full" style={{ backgroundColor: MOORING_STATUS_COLORS[k] }} />
          {MOORING_STATUS_LABELS[k]} <span className="tideline-tabular">{count}</span>
        </button>
      ))}
    </div>
  );

  const list =
    loading && !data ? (
      <p className="px-1 py-2 text-sm text-tideline-slate">Loading the chart…</p>
    ) : inView.length === 0 ? (
      <p className="px-1 py-2 text-sm text-tideline-slate">
        No moorings in view. Move or zoom out the chart to see more.
      </p>
    ) : rows.length === 0 ? (
      <p className="px-1 py-2 text-sm text-tideline-slate">No moorings in view match the filter.</p>
    ) : (
      <ul
        aria-label="Moorings in view"
        className={compact ? "flex gap-2 overflow-x-auto pb-1" : "divide-y divide-tideline-line/70"}
      >
        {rows.map((m) => {
          const k = statusKey(m.status);
          const sub = [m.holderName, m.vesselName, m.permitNumber].filter(Boolean).join(" · ");
          return (
            <li key={m.id} className={compact ? "shrink-0" : undefined}>
              <button
                type="button"
                onClick={() => open(m)}
                data-in-view-mooring={m.id}
                className={`w-full text-left focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta ${
                  compact
                    ? "flex min-h-11 w-56 flex-col justify-center rounded-xl border border-tideline-line bg-tideline-paper px-3 py-2 hover:bg-tideline-fog"
                    : "flex min-h-11 items-center justify-between gap-3 rounded-lg px-2 py-2 hover:bg-tideline-fog"
                }`}
              >
                <span className="min-w-0">
                  <span className="tideline-mono block truncate text-sm font-semibold text-tideline-abyss">{m.label}</span>
                  {sub && <span className="block truncate text-xs text-tideline-slate">{sub}</span>}
                </span>
                <span className={`inline-flex shrink-0 items-center gap-1.5 text-xs font-medium text-tideline-slate ${compact ? "mt-1" : ""}`}>
                  <span aria-hidden="true" className="inline-block h-2.5 w-2.5 rounded-full" style={{ backgroundColor: MOORING_STATUS_COLORS[k] }} />
                  {MOORING_STATUS_LABELS[k]}
                </span>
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
      {chips}
      <div className="flex flex-wrap items-center gap-2">
        <input
          type="search"
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
          aria-label="Filter moorings in view"
          placeholder="Filter by mooring, holder, vessel or permit"
          className="min-h-9 min-w-0 flex-1 rounded-full border border-tideline-line bg-tideline-paper px-3 text-sm text-tideline-abyss placeholder:text-tideline-muted focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta"
        />
        <Link
          to="/console/moorings"
          className="shrink-0 rounded-full px-2 py-1 text-xs font-medium text-tideline-slate hover:bg-tideline-fog hover:text-tideline-abyss"
        >
          All moorings
        </Link>
      </div>
      {list}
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
