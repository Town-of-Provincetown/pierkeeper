import { useEffect, useState } from "react";
import type { components } from "@harbor/core";
import { CustomerSearch, ChosenCustomer } from "../people/CustomerPicker";
import type { LogbookScope } from "./Logbook";
import { CATEGORIES, RANGES, type Category, type Filters } from "./feedState";

type AdminUser = components["schemas"]["AdminUser"];
export type VesselChoice = components["schemas"]["ActivityVessel"];

// The text search waits this long after the last key before it changes the URL (and reads).
const SEARCH_DEBOUNCE_MS = 350;

// Shared filters. A detail page hides the picker for its locked record.
export function ActivityFilters({
  scope,
  filters,
  onChange,
  counts,
  users,
  vessels,
  personName,
  vesselName,
  brand,
  showCategories = true,
  showPeople = true,
}: {
  scope?: LogbookScope;
  filters: Filters;
  onChange: (patch: Partial<Filters>) => void;
  counts: Record<string, number>;
  users: AdminUser[];
  /** The vessel choices. Null until the page reads them. */
  vessels: VesselChoice[] | null;
  /** A name for a person in the URL who is not in the users list (from the rows). */
  personName: string;
  /** A name for a vessel in the URL that the vessel list does not have (from the rows). */
  vesselName: string;
  brand: string;
  showCategories?: boolean;
  showPeople?: boolean;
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

  const chosenUser = users.find((u) => u.id === filters.person);
  const vesselListed = (vessels ?? []).some((v) => v.id === filters.vessel);
  // A person with no linked vessels has a blank picker, not a choice of "Any vessel".
  const noVessels = scope?.kind === "person" && vessels?.length === 0 && !filters.vessel;

  function toggleCategory(c: Category) {
    const has = filters.categories.includes(c);
    onChange({ categories: has ? filters.categories.filter((x) => x !== c) : [...filters.categories, c] });
  }

  const chip = (on: boolean) =>
    `rounded-full border px-3 py-1 text-sm ${on ? "text-white" : "bg-white text-slate-600 hover:bg-slate-50"}`;

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-2" role="group" aria-label="When">
        {RANGES.map((r) => (
          <button
            key={r.key}
            type="button"
            aria-pressed={filters.range === r.key}
            className={chip(filters.range === r.key)}
            style={filters.range === r.key ? { background: brand, borderColor: brand } : undefined}
            onClick={() => onChange({ range: r.key })}
          >
            {r.label}
          </button>
        ))}
        {filters.range === "custom" && (
          <span className="flex flex-wrap items-center gap-2 text-sm text-slate-600">
            <label className="flex items-center gap-1">
              From
              <input type="datetime-local" className="rounded-lg border border-slate-300 px-2 py-1" value={filters.from} onChange={(e) => onChange({ from: e.target.value })} />
            </label>
            <label className="flex items-center gap-1">
              To
              <input type="datetime-local" className="rounded-lg border border-slate-300 px-2 py-1" value={filters.to} onChange={(e) => onChange({ to: e.target.value })} />
            </label>
          </span>
        )}
      </div>

      {showCategories && <div className="flex flex-wrap gap-2" role="group" aria-label="Categories">
        {CATEGORIES.map((c) => {
          const on = filters.categories.includes(c.key);
          return (
            <button
              key={c.key}
              type="button"
              aria-pressed={on}
              className={chip(on)}
              style={on ? { background: c.color, borderColor: c.color } : undefined}
              onClick={() => toggleCategory(c.key)}
            >
              {c.label} <span className={`tideline-tabular ${on ? "opacity-80" : "text-slate-400"}`}>{counts[c.key] ?? 0}</span>
            </button>
          );
        })}
      </div>}

      <div className={`grid gap-3 ${(() => {
        const count = (showPeople && scope?.kind !== "person" ? 1 : 0) + (scope?.kind !== "vessel" ? 1 : 0) + 1;
        return count === 3 ? "md:grid-cols-3" : count === 2 ? "md:grid-cols-2" : "";
      })()}`}>
        {showPeople && scope?.kind !== "person" && <div>
          <div className="mb-1 text-xs font-medium text-slate-500">Person</div>
          {filters.person ? (
            chosenUser ? (
              <ChosenCustomer customer={chosenUser} onChange={() => onChange({ person: "" })} />
            ) : (
              <div className="flex items-center justify-between gap-3 rounded-lg border bg-slate-50 px-3 py-2 text-sm">
                <span className="font-medium text-slate-800">{personName || "The chosen person"}</span>
                <button type="button" className="text-sm underline text-slate-500" onClick={() => onChange({ person: "" })}>
                  Change
                </button>
              </div>
            )
          ) : (
            <CustomerSearch users={users} brand={brand} autoFocus={false} onPick={(u) => onChange({ person: u.id })} />
          )}
        </div>}
        {scope?.kind !== "vessel" && <label className="block">
          <div className="mb-1 text-xs font-medium text-slate-500">Vessel</div>
          <select
            className="w-full rounded-lg border border-slate-300 px-3 py-2 text-sm"
            value={filters.vessel}
            onChange={(e) => onChange({ vessel: e.target.value })}
          >
            <option value="">{noVessels ? "" : "Any vessel"}</option>
            {filters.vessel && !vesselListed && <option value={filters.vessel}>{vesselName || "The chosen vessel"}</option>}
            {(vessels ?? []).map((v) => (
              <option key={v.id} value={v.id}>
                {[v.name || "Unnamed vessel", v.ownerName].filter(Boolean).join(" · ")}
              </option>
            ))}
          </select>
        </label>}
        <label className="block">
          <div className="mb-1 text-xs font-medium text-slate-500">Search</div>
          <input
            type="search"
            className="w-full rounded-lg border border-slate-300 px-3 py-2 text-sm"
            placeholder="Words or names"
            maxLength={100}
            value={q}
            onChange={(e) => setQ(e.target.value)}
          />
        </label>
      </div>

      <div className="flex flex-wrap items-center gap-4 text-sm text-slate-600">
        <label className="flex items-center gap-2">
          <input type="checkbox" checked={filters.hideMinor} onChange={(e) => onChange({ hideMinor: e.target.checked })} />
          Hide minor
        </label>
        <label className="flex items-center gap-2">
          Order
          <select
            className="rounded-lg border border-slate-300 px-2 py-1"
            value={filters.order}
            onChange={(e) => onChange({ order: e.target.value === "oldest" ? "oldest" : "newest" })}
          >
            <option value="newest">Newest first</option>
            <option value="oldest">Oldest first</option>
          </select>
        </label>
      </div>
    </div>
  );
}
