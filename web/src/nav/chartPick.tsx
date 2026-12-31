import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useLocation } from "react-router";
import { formatDecimalDegrees } from "../map/coordsFormat";
import type { FlyToPadding, FrameMapOptions } from "../map/frameStore";
import type { MapPick } from "../map/HarborMap";
import type { MapData } from "../map/useMapData";
import { useConsole, type ConsolePosition } from "./consoleState";

/** A place that a person chose on Chart. `name` is the mooring that they clicked, if any. */
export type ChartPlace = { lng: number; lat: number; name?: string };

type Task = { id: string; mode: "pick" | "show"; title: string; place: ChartPlace | null; flyTo: FrameMapOptions["flyTo"] };

type ChartPick = {
  task: Task | null;
  /** Waits for a place on Chart. Null: the person canceled. `id` names the box that asks. */
  pick: (id: string, title: string, start: ChartPlace | null) => Promise<ChartPlace | null>;
  /** Shows a saved place on Chart. */
  show: (title: string, place: ChartPlace) => Promise<ChartPlace | null>;
  move: (place: ChartPlace) => void;
  finish: (place: ChartPlace | null) => void;
};

const PLACE_ZOOM = 15;
const Ctx = createContext<ChartPick | null>(null);

/** The space that the Console covers, and a margin, so that a saved place shows beside the Console. */
function framePadding(position: ConsolePosition): FlyToPadding {
  const { innerWidth: w, innerHeight: h } = window;
  const side = w >= 768 ? w * 0.4 : Math.min(w * 0.72, 300);
  return {
    top: position === "half" ? h * 0.5 + 60 : position === "visor" ? h * 0.25 + 60 : 100,
    bottom: 40,
    left: position === "left" ? side + 20 : 40,
    right: position === "right" ? side + 20 : 40,
  };
}

/**
 * Lets a form in the Console ask for a place on Chart. The Console stays as it is, and the focus
 * moves to Chart. Full covers Chart, so from Full the Console moves to Left side (Half down on a
 * phone, where Left side leaves no room) and goes back to Full after the choice.
 */
export function ChartPickProvider({ enabled, children }: { enabled: boolean; children: ReactNode }) {
  const [task, setTask] = useState<Task | null>(null);
  const answer = useRef<((place: ChartPlace | null) => void) | null>(null);
  const seq = useRef(0);
  const { position, requestPosition } = useConsole();
  const at = useRef(position);
  at.current = position;
  // The position that the choice gave the Console. A person who moves it again keeps their own.
  const moved = useRef<ConsolePosition | null>(null);
  const { pathname, search } = useLocation();

  const finish = useCallback((place: ChartPlace | null) => {
    setTask(null);
    if (moved.current && at.current === moved.current) requestPosition("full");
    moved.current = null;
    answer.current?.(place);
    answer.current = null;
  }, [requestPosition]);
  const start = useCallback((id: string, mode: Task["mode"], title: string, place: ChartPlace | null) => {
    answer.current?.(null);
    if (at.current === "full") {
      moved.current = window.innerWidth >= 768 ? "left" : "half";
      requestPosition(moved.current);
    }
    // The negative number is never the number of another camera move of the layout.
    seq.current -= 1;
    setTask({
      id, mode, title, place,
      flyTo: place && { bbox: [place.lng, place.lat, place.lng, place.lat], padding: framePadding(moved.current ?? at.current), maxZoom: PLACE_ZOOM, seq: seq.current },
    });
    return new Promise<ChartPlace | null>((resolve) => { answer.current = resolve; });
  }, [requestPosition]);
  const move = useCallback((place: ChartPlace) => setTask((cur) => (cur?.mode === "pick" ? { ...cur, place } : cur)), []);

  // Another page, or a layout without Chart, ends the choice.
  useEffect(() => () => finish(null), [pathname, search, enabled, finish]);

  const value = useMemo<ChartPick | null>(() => enabled ? {
    task, move, finish,
    pick: (id, title, place) => start(id, "pick", title, place),
    show: (title, place) => start("", "show", title, place),
  } : null, [enabled, task, move, finish, start]);
  return <Ctx.Provider value={value}>{children}</Ctx.Provider>;
}

/** Null when the page has no Chart behind it. */
export function useChartPick(): ChartPick | null {
  return useContext(Ctx);
}

/** Adds the pin and the clicks of the choice to the options of Chart. */
export function useChartPickOptions(options: FrameMapOptions, data: MapData | null | undefined): FrameMapOptions {
  const chart = useChartPick();
  const task = chart?.task;
  // The camera moves of the page and of the choice have different numbers. When a choice ends, the last
  // move of the page is old, so Chart must not repeat it and leave the place that the person chose.
  const held = useRef<{ page: number; choice: NonNullable<FrameMapOptions["flyTo"]> } | null>(null);
  if (task?.mode === "pick" && task.flyTo && options.flyTo) held.current = { page: options.flyTo.seq, choice: task.flyTo };
  if (!chart || !task) {
    return held.current && options.flyTo?.seq === held.current.page ? { ...options, flyTo: held.current.choice } : options;
  }
  const picking = task.mode === "pick";
  return {
    ...options,
    overlapMooringIds: undefined,
    ...(task.flyTo ? { flyTo: task.flyTo } : {}),
    pin: task.place && { lng: task.place.lng, lat: task.place.lat, draggable: picking },
    onPinMove: (lng, lat) => chart.move({ lng, lat }),
    onPick: (p) => {
      const place = placeOf(p, data);
      if (place) chart.move(place);
    },
  };
}

/** A click on a mooring gives the point of the mooring and its name. */
function placeOf(p: MapPick, data: MapData | null | undefined): ChartPlace | null {
  if (p.kind === "point") return { lng: p.lng, lat: p.lat };
  const moorings = (data?.moorings as GeoJSON.FeatureCollection | undefined)?.features ?? [];
  const found = moorings.find((f) => String(f.properties?.id) === p.mooringId);
  if (found?.geometry.type !== "Point") return null;
  const [lng, lat] = found.geometry.coordinates;
  const label = found.properties?.label;
  return { lng, lat, name: label ? `Mooring ${String(label)}` : undefined };
}

// The bar is on the part of Chart that the Console does not cover. On a phone it leaves the map buttons free.
const BAR_CENTER = "bottom-7 left-3 right-16 sm:bottom-4 sm:left-1/2 sm:right-auto sm:w-max sm:-translate-x-1/2";
const BAR_PLACE: Partial<Record<ConsolePosition, string>> = {
  left: "bottom-7 left-3 right-16 sm:left-auto sm:w-max md:left-[70%] md:right-auto md:bottom-4 md:-translate-x-1/2",
  right: "bottom-7 left-3 right-16 sm:right-auto sm:w-max md:left-[30%] md:bottom-4 md:-translate-x-1/2",
};

/** The bar on Chart while a person chooses a place, or looks at one. */
export function ChartPickBar() {
  const chart = useChartPick();
  const task = chart?.task ?? null;
  const { position } = useConsole();
  const active = task !== null;

  useEffect(() => {
    if (!active) return;
    // The arrow keys then move Chart.
    document.querySelector<HTMLElement>('[data-console-chart-layer="1"] canvas')?.focus({ preventScroll: true });
    // This Escape ends the choice only. The Console listens to Escape too.
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      e.preventDefault();
      e.stopPropagation();
      chart?.finish(null);
    };
    window.addEventListener("keydown", onKey, true);
    return () => window.removeEventListener("keydown", onKey, true);
  }, [active, chart]);

  if (!chart || !task) return null;
  const { place } = task;
  const picking = task.mode === "pick";
  return (
    <section
      aria-label={task.title}
      data-chart-pick-bar="true"
      className={`tideline-glass-place tideline-type fixed z-[26] flex ${BAR_PLACE[position] ?? BAR_CENTER} flex-wrap items-center gap-3 rounded-2xl border border-tideline-line px-3.5 py-2.5 shadow-lg print:hidden`}
    >
      <div className="min-w-0 space-y-0.5 text-xs">
        <p className="font-semibold text-tideline-abyss">{task.title}</p>
        <p role="status" className="text-tideline-slate">
          {place ? (
            <>{place.name && `${place.name} · `}<span className="tideline-mono">{formatDecimalDegrees(place.lat, place.lng)}</span></>
          ) : "Click Chart to place the pin."}
        </p>
      </div>
      <div className="flex items-center gap-2">
        {picking && (
          <button
            type="button"
            disabled={!place}
            onClick={() => chart.finish(place)}
            className="min-h-11 rounded-lg bg-tideline-magenta px-3.5 text-xs font-semibold text-white hover:bg-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:cursor-not-allowed disabled:opacity-50"
          >
            Use this place
          </button>
        )}
        <button
          type="button"
          onClick={() => chart.finish(null)}
          className="min-h-11 rounded-lg border border-tideline-line bg-tideline-paper px-3 text-xs font-medium text-tideline-abyss hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta"
        >
          {picking ? "Cancel" : "Back"}
        </button>
      </div>
    </section>
  );
}
