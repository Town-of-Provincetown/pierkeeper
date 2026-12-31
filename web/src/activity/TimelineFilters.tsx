import { useEffect, useState } from "react";
import { ACTIVITY_GROUPS, categoryInfo, groupCount, RANGES, type Filters, type Range } from "./feedState";

// The text search waits this long after the last key before it changes the URL (and reads).
const SEARCH_DEBOUNCE_MS = 350;
const INPUT = "min-h-11 rounded-lg border border-tideline-line bg-white px-3 py-2 text-base text-tideline-abyss sm:text-sm";

/** The search box, the dates and the one row of filters above the Logbook. */
export function TimelineFilters({ filters, counts, personName, vesselName, onChange }: {
  filters: Filters;
  counts: Record<string, number>;
  /** Names for a person or a vessel that the address or a row chose. */
  personName: string;
  vesselName: string;
  onChange: (patch: Partial<Filters>) => void;
}) {
  const [q, setQ] = useState(filters.q);
  // A new URL (back, a shared link) puts its text in the box.
  useEffect(() => setQ(filters.q), [filters.q]);
  useEffect(() => {
    if (q === filters.q) return;
    const t = setTimeout(() => onChange({ q }), SEARCH_DEBOUNCE_MS);
    return () => clearTimeout(t);
    // onChange changes on each render of the page; the text is what matters.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [q]);

  const chosen = [...filters.categories].sort().join();
  const group = ACTIVITY_GROUPS.find((g) => [...g.categories].sort().join() === chosen);
  // An old address can hold a choice that is not one of the groups. Name it, so a person can clear it.
  const extra: { key: string; label: string; clear: Partial<Filters> }[] = [
    ...(group ? [] : [{ key: "categories", label: filters.categories.map((c) => categoryInfo(c).label).join(", "), clear: { categories: [] } }]),
    ...(filters.person ? [{ key: "person", label: personName || "One person", clear: { person: "" } }] : []),
    ...(filters.vessel ? [{ key: "vessel", label: vesselName || "One vessel", clear: { vessel: "" } }] : []),
    ...(filters.mooring ? [{ key: "mooring", label: "One mooring", clear: { mooring: "" } }] : []),
    ...(filters.permit ? [{ key: "permit", label: "One permit", clear: { permit: "" } }] : []),
    ...(filters.hideMinor ? [{ key: "minor", label: "Routine events hidden", clear: { hideMinor: false } }] : []),
    ...(filters.order === "oldest" ? [{ key: "order", label: "Oldest first", clear: { order: "newest" as const } }] : []),
  ];

  return (
    <div className="space-y-2">
      <div className="flex gap-2">
        <input type="search" aria-label="Search the Logbook" placeholder="Search the Logbook" maxLength={100} value={q}
          onChange={(e) => setQ(e.target.value)} className={`${INPUT} min-w-0 flex-1`} />
        <select aria-label="Dates" value={filters.range} onChange={(e) => onChange({ range: e.target.value as Range })} className={`${INPUT} max-w-36 shrink-0`}>
          {RANGES.map((r) => <option key={r.key} value={r.key}>{r.key === "all" ? "All dates" : r.key === "custom" ? "Choose dates" : r.label}</option>)}
        </select>
      </div>
      {filters.range === "custom" && (
        <div className="grid gap-2 sm:grid-cols-2">
          <label className="text-xs font-medium text-tideline-slate">From
            <input type="datetime-local" value={filters.from} onChange={(e) => onChange({ from: e.target.value })} className={`${INPUT} mt-1 w-full`} />
          </label>
          <label className="text-xs font-medium text-tideline-slate">To
            <input type="datetime-local" value={filters.to} onChange={(e) => onChange({ to: e.target.value })} className={`${INPUT} mt-1 w-full`} />
          </label>
        </div>
      )}
      <div role="group" aria-label="Show" className="flex gap-1.5 overflow-x-auto overscroll-x-contain py-0.5 [scrollbar-width:none] sm:flex-wrap [&::-webkit-scrollbar]:hidden">
        {ACTIVITY_GROUPS.map((g) => {
          const on = g === group;
          return (
            <button key={g.key} type="button" aria-pressed={on} onClick={() => onChange({ categories: g.categories })}
              className={`inline-flex min-h-11 shrink-0 items-center gap-1.5 rounded-full border px-3 text-sm focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-tideline-magenta sm:min-h-9 ${
                on ? "border-tideline-abyss bg-tideline-abyss text-white" : "border-tideline-line bg-tideline-paper text-tideline-slate hover:text-tideline-abyss"
              }`}>
              {g.label} <span className="tideline-tabular text-xs opacity-75">{groupCount(g.categories, counts)}</span>
            </button>
          );
        })}
      </div>
      {extra.length > 0 && (
        <ul aria-label="Other filters" className="flex flex-wrap gap-1.5">
          {extra.map((x) => (
            <li key={x.key}>
              <button type="button" aria-label={`Remove the filter: ${x.label}`} onClick={() => onChange(x.clear)}
                className="inline-flex min-h-9 items-center gap-2 rounded-full border border-tideline-slate bg-tideline-paper px-3 text-sm text-tideline-abyss">
                {x.label} <span aria-hidden="true">×</span>
              </button>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
