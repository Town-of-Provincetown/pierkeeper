import { useId, useState } from "react";
import { Link } from "react-router";
import { DetailsCard } from "../tideline/DetailsLayout";
import type { IncidentPerson } from "./types";
import { useRecordSearch } from "./useRecordSearch";

const INPUT = "min-h-11 w-full rounded-lg border border-slate-300 bg-white px-3 py-2 text-base text-tideline-abyss sm:min-h-9 sm:py-1.5 sm:text-sm";
const MAX_HITS = 6;

/**
 * The people of an incident. A person comes from a PierKeeper record, or from a typed name when
 * there is no record. `immediate` asks the page to save at once.
 */
export function IncidentPeople({ people, onChange }: {
  people: IncidentPerson[];
  onChange: (next: IncidentPerson[], immediate: boolean) => void;
}) {
  const id = useId();
  const [q, setQ] = useState("");
  const { hits, problem } = useRecordSearch(q);
  const name = q.trim();
  const found = (hits ?? []).filter((h) => h.kind === "person" && !people.some((p) => p.userId === h.id)).slice(0, MAX_HITS);

  function add(person: IncidentPerson) {
    onChange([...people, person], true);
    setQ("");
  }
  const update = (index: number, patch: Partial<IncidentPerson>) =>
    onChange(people.map((p, i) => (i === index ? { ...p, ...patch } : p)), false);

  return (
    <DetailsCard title="People involved" headingId="incident-people-heading" className="space-y-3">
      <div className="relative">
        <label htmlFor={`${id}-find`} className="block text-xs font-medium text-tideline-slate">Add a person</label>
        <input
          id={`${id}-find`}
          type="search"
          autoComplete="off"
          maxLength={100}
          value={q}
          onChange={(e) => setQ(e.target.value)}
          onKeyDown={(e) => { if (e.key === "Escape") setQ(""); }}
          placeholder="Type a name"
          className={`${INPUT} mt-1`}
        />
        {name && (
          <ul aria-label="People to add" className="absolute z-30 mt-1 w-full overflow-hidden rounded-lg border border-tideline-line bg-white text-sm shadow-lg">
            {found.map((h) => (
              <li key={h.id}>
                <button type="button" onClick={() => add({ userId: h.id, name: h.label, role: "" })}
                  className="flex min-h-11 w-full flex-wrap items-baseline gap-x-2 px-3 py-2 text-left hover:bg-tideline-fog focus-visible:bg-tideline-fog focus-visible:outline-none">
                  <span className="font-medium text-tideline-abyss">{h.label}</span>
                  <span className="text-xs text-tideline-slate">{h.detail}</span>
                </button>
              </li>
            ))}
            <li className="border-t border-tideline-line first:border-t-0">
              <button type="button" onClick={() => add({ name, role: "" })}
                className="min-h-11 w-full px-3 py-2 text-left text-tideline-slate hover:bg-tideline-fog focus-visible:bg-tideline-fog focus-visible:outline-none">
                Add “{name}” without a record
              </button>
            </li>
          </ul>
        )}
        {problem && <p role="status" className="text-xs text-tideline-slate">{problem}</p>}
      </div>
      <p className="text-xs text-tideline-slate">A person on this list gets no email and no access.</p>
      {people.map((person, index) => (
        <div key={index} role="group" aria-label={person.name || `Person ${index + 1}`} className="space-y-2 rounded-lg border border-tideline-line p-3">
          <div className="flex items-center justify-between gap-2">
            {person.userId ? (
              <Link to={`/console/users/${person.userId}`} className="min-w-0 wrap-break-word text-sm font-semibold text-tideline-abyss underline">{person.name}</Link>
            ) : (
              <input type="text" maxLength={120} aria-label={`Person ${index + 1} name`} value={person.name} onChange={(e) => update(index, { name: e.target.value })} className={INPUT} />
            )}
            <button type="button" aria-label={`Remove ${person.name || `person ${index + 1}`}`} onClick={() => onChange(people.filter((_, i) => i !== index), true)}
              className="min-h-11 shrink-0 px-2 text-sm font-medium text-tideline-slate hover:text-tideline-abyss hover:underline sm:min-h-9">
              Remove
            </button>
          </div>
          <input type="text" maxLength={80} aria-label={`Person ${index + 1} role`} placeholder="Role, such as operator or witness" value={person.role} onChange={(e) => update(index, { role: e.target.value })} className={INPUT} />
          <div className="grid gap-2 sm:grid-cols-2">
            <input type="tel" maxLength={40} aria-label={`Person ${index + 1} phone`} placeholder="Phone" value={person.phone ?? ""} onChange={(e) => update(index, { phone: e.target.value })} className={INPUT} />
            <input type="email" maxLength={160} aria-label={`Person ${index + 1} email`} placeholder="Email" value={person.email ?? ""} onChange={(e) => update(index, { email: e.target.value })} className={INPUT} />
          </div>
        </div>
      ))}
    </DetailsCard>
  );
}
