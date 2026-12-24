import { useId, useState } from "react";
import { mentions } from "../lib/mentions";
import type { LogEntrySubjectInput, LogEntrySubjectKind } from "./types";
import { useRecordSearch, type RecordHit } from "./useRecordSearch";

/**
 * One record that an entry names. A locked record comes from the page and stays. A record
 * with `fromNote` came from an "@" in the note. It holds the name as the note has it, and the
 * record goes when the note no longer has that name.
 */
export type LinkedRecord = LogEntrySubjectInput & { displayLabel: string; locked?: boolean; fromNote?: string };

/** Adds the record that a person chose with "@". A record that is linked already stays as it is. */
export function linkFromNote(links: LinkedRecord[], hit: RecordHit): LinkedRecord[] {
  if (links.some((l) => l.kind === hit.kind && l.id === hit.id)) return links;
  return [...links, { kind: hit.kind, id: hit.id, displayLabel: hit.label, fromNote: hit.label }];
}

/** The links that still hold after the note changes. */
export function linksInNote(links: LinkedRecord[], note: string): LinkedRecord[] {
  const holds = (l: LinkedRecord) => !l.fromNote || mentions(note, l.fromNote);
  return links.every(holds) ? links : links.filter(holds);
}

const KIND_LABEL: Record<LogEntrySubjectKind, string> = {
  person: "Person",
  vessel: "Vessel",
  mooring: "Mooring",
  application: "Application",
  permit: "Permit",
  invoice: "Invoice",
};

const MAX_HITS = 8;

/** Finds people, vessels and moorings of this town by typing, and lists the chosen ones. */
export function RecordLinkPicker({ value, onChange }: {
  value: LinkedRecord[];
  onChange: (next: LinkedRecord[]) => void;
}) {
  const inputId = useId();
  const [q, setQ] = useState("");
  const { hits, problem } = useRecordSearch(q);

  const open = (hits ?? []).filter((h) => !value.some((v) => v.kind === h.kind && v.id === h.id)).slice(0, MAX_HITS);

  function add(hit: RecordHit) {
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
