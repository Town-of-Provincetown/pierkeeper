import { useRef } from "react";
import { fieldBorder } from "../lib/formErrors";
import { formatDecimalDegrees } from "../map/coordsFormat";
import { useChartPick } from "../nav/chartPick";

export type Point = { lng: number; lat: number };

const PIN_BUTTON = "flex items-center justify-center rounded-md hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-tideline-magenta";

export function MapIcon({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={1.8} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" className={className}>
      <path d="M9 4 3 6.5V20l6-2.5 6 2.5 6-2.5V4l-6 2.5L9 4zM9 4v13.5M15 6.5V20" />
    </svg>
  );
}

/**
 * The place of a log entry: a text, and a map icon that lets a person choose the point on Chart.
 * A page with no Chart behind it has no icon.
 */
export function PlaceInput({ id, text, point, onText, onPoint, className, error, placeholder }: {
  id: string;
  text: string;
  point: Point | null;
  onText: (text: string) => void;
  /** `name` is the name of the mooring that the person clicked, when the text is empty. */
  onPoint: (point: Point | null, name?: string) => void;
  className: string;
  error?: string;
  placeholder?: string;
}) {
  const chart = useChartPick();
  const button = useRef<HTMLButtonElement>(null);

  async function choose() {
    if (chart?.task?.id === id) return chart.finish(null); // the icon again: stop
    const place = await chart?.pick(id, "Place of the log entry", point);
    if (place) onPoint({ lng: place.lng, lat: place.lat }, text.trim() ? undefined : place.name);
    // After the click on the bar, which goes away.
    setTimeout(() => button.current?.focus({ preventScroll: true }));
  }

  return (
    <>
      <div className="relative">
        <input id={id} type="text" maxLength={200} value={text} placeholder={placeholder} onChange={(e) => onText(e.target.value)}
          className={`${className} ${chart ? "pr-11" : ""} ${fieldBorder(error)}`} />
        {chart && (
          <button ref={button} type="button" aria-pressed={chart.task?.id === id} onClick={() => void choose()} aria-label={point ? "Change the place on Chart" : "Choose the place on Chart"} title="Choose on Chart"
            className={`${PIN_BUTTON} absolute bottom-0 right-0 h-11 w-11 ${point ? "text-tideline-magenta" : "text-tideline-slate hover:text-tideline-abyss"}`}>
            <MapIcon className="h-5 w-5" />
          </button>
        )}
      </div>
      {point && (
        <p className="mt-1 flex flex-wrap items-center gap-x-2 text-xs text-tideline-slate">
          <span>On Chart: <span className="tideline-mono">{formatDecimalDegrees(point.lat, point.lng)}</span></span>
          <button type="button" aria-label="Remove the place on Chart" onClick={() => onPoint(null)} className="min-h-6 underline underline-offset-2 hover:text-tideline-abyss">Remove</button>
        </p>
      )}
    </>
  );
}

/** The place of a saved entry. With a point, a click shows it on Chart. */
export function EntryPlace({ text, lat, lng }: { text: string; lat?: number | null; lng?: number | null }) {
  const chart = useChartPick();
  const has = lat != null && lng != null;
  const label = text || (has ? formatDecimalDegrees(lat, lng) : "");
  if (!label) return null;
  if (!has || !chart) return <span className="min-w-0 wrap-break-word text-tideline-slate">{label}</span>;
  return (
    <button type="button" onClick={() => void chart.show(text || "Place of the log entry", { lat, lng })} title="Show on Chart"
      className="inline-flex min-h-6 min-w-0 items-center gap-1 text-left text-tideline-slate underline decoration-tideline-slate/50 underline-offset-2 hover:text-tideline-abyss focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta">
      <MapIcon className="h-4 w-4 shrink-0" />
      <span className="min-w-0 wrap-break-word">{label}</span>
    </button>
  );
}
