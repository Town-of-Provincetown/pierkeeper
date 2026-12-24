import { useRef } from "react";
import { fieldBorder } from "../lib/formErrors";
import { formatDecimalDegrees } from "../map/coordsFormat";
import { useChartPick } from "../nav/chartPick";

export type Point = { lng: number; lat: number };

const PIN_BUTTON = "flex items-center justify-center rounded-md hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-tideline-magenta";

/** A pin that stands on a map. `add` puts a plus in the pin: a click lets the person place it. */
export function MapPinIcon({ add = false, className }: { add?: boolean; className?: string }) {
  return (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={1.8} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" className={className}>
      <path d="M12 18.5c-3.2-3.4-5.5-6.1-5.5-9.3a5.5 5.5 0 0 1 11 0c0 3.2-2.3 5.9-5.5 9.3z" />
      <path d="M7 14.2l-2.4.7-2.1 6.6h19l-2.1-6.6-2.4-.7" />
      {add ? <path data-pin-add="true" d="M12 6.7v5M9.5 9.2h5" /> : <circle cx="12" cy="9.2" r="1.9" fill="currentColor" stroke="none" />}
    </svg>
  );
}

/**
 * The place of a log entry: a text, and a pin icon that lets a person choose the point on Chart.
 * A page with no Chart behind it has no icon. `tile` is the small form beside the note of the entry box.
 */
export function PlaceInput({ id, text, point, onText, onPoint, className = "", error, placeholder, tile = false }: {
  id: string;
  text: string;
  point: Point | null;
  onText: (text: string) => void;
  /** `name` is the name of the mooring that the person clicked, when the text is empty. */
  onPoint: (point: Point | null, name?: string) => void;
  className?: string;
  error?: string;
  placeholder?: string;
  tile?: boolean;
}) {
  const chart = useChartPick();
  const button = useRef<HTMLButtonElement>(null);

  const choosing = chart?.task?.id === id;

  async function choose() {
    if (chart && choosing) return chart.finish(null); // the icon again: stop
    const place = await chart?.pick(id, "Place of the log entry", point);
    if (place) onPoint({ lng: place.lng, lat: place.lat }, text.trim() ? undefined : place.name);
    // After the click on the bar, which goes away.
    setTimeout(() => button.current?.focus({ preventScroll: true }));
  }

  const action = point ? "Move the pin on Chart" : "Add a pin on Chart";

  if (tile) {
    return (
      <div className={`relative flex min-h-24 w-full flex-col overflow-hidden rounded-lg border bg-white ${fieldBorder(error)}`}>
        {chart && (
          <button ref={button} type="button" aria-pressed={choosing} onClick={() => void choose()} aria-label={action}
            title={point ? `${action}: ${formatDecimalDegrees(point.lat, point.lng)}` : action}
            className={`flex min-h-11 flex-1 flex-col items-center justify-center gap-0.5 rounded-t-lg text-xs font-medium hover:bg-tideline-fog focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-tideline-magenta ${choosing ? "bg-tideline-fog" : ""} ${point ? "text-tideline-magenta" : "text-tideline-slate"}`}>
            <MapPinIcon add={!point} className="h-6 w-6" />
            {choosing ? "Click Chart" : point ? "Pin placed" : "Add a pin"}
          </button>
        )}
        {point && (
          <button type="button" aria-label="Remove the pin on Chart" title="Remove the pin" onClick={() => onPoint(null)}
            className="absolute right-0 top-0 flex h-8 w-8 items-center justify-center rounded-md text-tideline-slate hover:bg-tideline-fog hover:text-tideline-abyss focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-tideline-magenta">
            <span aria-hidden="true">×</span>
          </button>
        )}
        <input id={id} type="text" aria-label="Place" maxLength={200} value={text} placeholder={placeholder} title={text || undefined} onChange={(e) => onText(e.target.value)}
          className={`h-11 w-full min-w-0 rounded-b-lg px-2 text-base text-tideline-abyss focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-tideline-magenta sm:h-9 sm:text-sm ${chart ? "border-t border-tideline-line" : "flex-1"}`} />
      </div>
    );
  }

  return (
    <>
      <div className="relative">
        <input id={id} type="text" maxLength={200} value={text} placeholder={placeholder} onChange={(e) => onText(e.target.value)}
          className={`${className} ${chart ? "pr-11" : ""} ${fieldBorder(error)}`} />
        {chart && (
          <button ref={button} type="button" aria-pressed={choosing} onClick={() => void choose()} aria-label={action} title={action}
            className={`${PIN_BUTTON} absolute bottom-0 right-0 h-11 w-11 ${point ? "text-tideline-magenta" : "text-tideline-slate hover:text-tideline-abyss"}`}>
            <MapPinIcon add={!point} className="h-6 w-6" />
          </button>
        )}
      </div>
      {point && (
        <p className="mt-1 flex flex-wrap items-center gap-x-2 text-xs text-tideline-slate">
          <span>On Chart: <span className="tideline-mono">{formatDecimalDegrees(point.lat, point.lng)}</span></span>
          <button type="button" aria-label="Remove the pin on Chart" onClick={() => onPoint(null)} className="min-h-6 underline underline-offset-2 hover:text-tideline-abyss">Remove</button>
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
      <MapPinIcon className="h-4 w-4 shrink-0" />
      <span className="min-w-0 wrap-break-word">{label}</span>
    </button>
  );
}
