import { useEffect, useId, useState } from "react";
import { api } from "../auth/csrf";
import { serverMessage } from "../lib/apiCall";
import { useTenant } from "../tenant/TenantThemeProvider";
import type { LogEntrySubjectInput, LogEntrySubjectKind } from "./types";

/** One record that an entry names. A locked record comes from the page and stays. */
export type LinkedRecord = LogEntrySubjectInput & { displayLabel: string; locked?: boolean };

const KIND_LABEL: Record<LogEntrySubjectKind, string> = {
  person: "Person",
  vessel: "Vessel",
  mooring: "Mooring",
  application: "Application",
  permit: "Permit",
  invoice: "Invoice",
};

type Hit = { kind: LogEntrySubjectKind; id: string; label: string; detail: string };

const SEARCH_DELAY_MS = 250;
const MAX_HITS = 8;

/** Finds people, vessels and moorings of this town by typing, and lists the chosen ones. */
export function RecordLinkPicker({ value, onChange }: {
  value: LinkedRecord[];
  onChange: (next: LinkedRecord[]) => void;
}) {
  const inputId = useId();
  const slug = useTenant()?.slug;
  const [q, setQ] = useState("");
  const [hits, setHits] = useState<Hit[] | null>(null);
  const [problem, setProblem] = useState("");
  const text = q.trim();

  useEffect(() => {
    setHits(null);
    setProblem("");
    if (!text) return;
    let active = true;
    const timer = setTimeout(async () => {
      const { data, error } = await api.GET("/search", { params: { query: { q: text } } });
      if (!active) return;
      if (!data) {
        setProblem(serverMessage(error) ?? "The search did not work. Try again.");
        return;
      }
      // An admin of more than one town gets records of each. An entry names records of this town.
      const here = (item: { tenantSlug?: string | null }) => !slug || !item.tenantSlug || item.tenantSlug === slug;
      setHits([
        ...data.moorings.filter(here).map((m) => ({ kind: "mooring" as const, id: m.id, label: m.label, detail: m.holderName ?? "" })),
        ...data.vessels.filter(here).map((v) => ({ kind: "vessel" as const, id: v.id, label: v.name || "Unnamed vessel", detail: v.ownerName ?? "" })),
        ...data.people.filter(here).flatMap((p) =>
          p.userId ? [{ kind: "person" as const, id: p.userId, label: p.name, detail: p.email ?? p.phone ?? "" }] : []),
      ]);
    }, SEARCH_DELAY_MS);
    return () => { active = false; clearTimeout(timer); };
  }, [text, slug]);

  const open = (hits ?? []).filter((h) => !value.some((v) => v.kind === h.kind && v.id === h.id)).slice(0, MAX_HITS);

  function add(hit: Hit) {
    onChange([...value, { kind: hit.kind, id: hit.id, displayLabel: hit.label }]);
    setQ("");
  }

  return (
    <div>
      <label htmlFor={inputId} className="block text-xs font-medium text-tideline-slate">
        Link a person, vessel or mooring
      </label>
      <div className="relative mt-1">
        <input
          id={inputId}
          type="search"
          autoComplete="off"
          value={q}
          maxLength={100}
          onChange={(e) => setQ(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Escape" && q) { e.preventDefault(); e.stopPropagation(); setQ(""); }
            if (e.key !== "Enter") return;
            e.preventDefault();
            if (open.length === 1) add(open[0]);
          }}
          placeholder="Type a name or number"
          className="min-h-11 w-full rounded-lg border border-slate-300 bg-white px-3 py-2 text-base sm:text-sm"
        />
        {open.length > 0 && (
          <ul aria-label="Matching records" className="absolute z-30 mt-1 max-h-72 w-full overflow-y-auto rounded-lg border border-tideline-line bg-white shadow-lg">
            {open.map((h) => (
              <li key={`${h.kind}-${h.id}`}>
                <button
                  type="button"
                  onClick={() => add(h)}
                  className="flex min-h-11 w-full flex-wrap items-baseline gap-x-2 px-3 py-2 text-left text-sm hover:bg-tideline-fog focus-visible:bg-tideline-fog focus-visible:outline-none"
                >
                  <span className={`font-medium text-tideline-abyss ${h.kind === "mooring" ? "tideline-mono" : ""}`}>{h.label}</span>
                  <span className="text-xs text-tideline-slate">{[KIND_LABEL[h.kind], h.detail].filter(Boolean).join(" · ")}</span>
                </button>
              </li>
            ))}
          </ul>
        )}
      </div>
      <p role="status" className="text-xs text-tideline-slate">
        {problem || (hits && open.length === 0 ? "No other record matches." : "")}
      </p>
      {value.length > 0 && (
        <ul aria-label="Linked records" className="mt-2 flex flex-wrap gap-1.5">
          {value.map((r) => (
            <li key={`${r.kind}-${r.id}`} className="inline-flex max-w-full items-center rounded-full border border-tideline-line bg-tideline-fog pl-3 text-sm text-tideline-abyss">
              <span className="truncate py-1"><span className="text-tideline-slate">{KIND_LABEL[r.kind]}</span> {r.displayLabel}</span>
              {r.locked ? <span className="w-3" /> : (
                <button
                  type="button"
                  aria-label={`Remove ${r.displayLabel}`}
                  onClick={() => onChange(value.filter((v) => v !== r))}
                  className="flex min-h-9 min-w-9 items-center justify-center rounded-full text-tideline-slate hover:text-tideline-abyss focus-visible:outline-2 focus-visible:outline-tideline-magenta"
                >
                  <span aria-hidden="true">×</span>
                </button>
              )}
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
