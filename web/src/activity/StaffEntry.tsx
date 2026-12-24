import { useState } from "react";
import { Link } from "react-router";
import { EntryPlace } from "../incidents/PlaceInput";
import { api } from "../auth/csrf";
import { serverMessage } from "../lib/apiCall";
import { entryTypeLabel, formatDateTime } from "../incidents/labels";
import { splitMentions } from "../lib/mentions";
import { MentionParts } from "../ui/MentionText";
import type { LogEntry } from "../incidents/types";
import { timeOfDay } from "./feedState";
import { SubjectPills, type SubjectPill, type SubjectScope } from "./SubjectPills";

/** More versions than this in one chain are not read. */
const MAX_VERSIONS = 20;

const TEXT_BUTTON =
  "inline-flex min-h-11 items-center rounded-xs text-xs sm:min-h-6 font-medium text-tideline-slate underline decoration-dotted hover:text-tideline-abyss focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta";

/** The records an entry names, as links. */
export function entrySubjects(entry: LogEntry): (SubjectPill & { name: string })[] {
  return entry.subjects.map((s) => ({ kind: s.kind, id: s.id, name: s.name, label: s.label, link: s.link ?? undefined }));
}

/** The note, split at the names that it links with "@". */
function noteParts(entry: LogEntry) {
  return splitMentions(entry.note, entrySubjects(entry).filter((s) => s.kind === "person" || s.kind === "vessel"));
}

/** The note, the earlier versions, the files and the links of one entry. */
export function EntryContent({ entry, scope }: { entry: LogEntry; scope?: SubjectScope }) {
  const photos = entry.attachments.filter((a) => a.kind === "photo" && (a.thumbUrl || a.downloadUrl));
  const files = entry.attachments.filter((a) => !photos.includes(a));
  const subjects = entrySubjects(entry);
  const parts = noteParts(entry);
  // A name that is a link in the note does not show again below it.
  const below = subjects.filter((s) => !parts.some((p) => p.record?.kind === s.kind && p.record.id === s.id));
  return (
    <>
      {entry.note && <p className="mt-0.5 whitespace-pre-wrap wrap-break-word text-[15px] leading-relaxed text-tideline-abyss"><MentionParts parts={parts} /></p>}
      {photos.length > 0 && (
        <div className="mt-2 flex flex-wrap gap-2">
          {photos.map((a) => (
            <a key={a.id} href={a.downloadUrl ?? undefined} target="_blank" rel="noreferrer" className="block max-w-full overflow-hidden rounded-lg border border-tideline-line focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta">
              <img src={a.thumbUrl || a.downloadUrl || undefined} alt={a.caption || a.originalFilename || "Photo"} loading="lazy" className="h-36 max-w-full object-cover sm:h-44" />
            </a>
          ))}
        </div>
      )}
      {files.length > 0 && (
        <ul className="mt-2 space-y-1 text-sm">
          {files.map((a) => (
            <li key={a.id}>
              <a href={a.downloadUrl ?? undefined} target="_blank" rel="noreferrer" className="wrap-break-word font-medium text-tideline-abyss underline">
                {a.caption || a.originalFilename || "File"}
              </a>
            </li>
          ))}
        </ul>
      )}
      <div className="flex flex-wrap items-center gap-1.5 empty:hidden [&:not(:empty)]:mt-2">
        <SubjectPills subjects={below} scope={scope} />
        {entry.incidents.map((inc) => (
          <Link
            key={inc.id}
            to={`/console/incidents/${inc.id}`}
            title={inc.title}
            className="tideline-mono inline-flex items-center rounded-full border border-tideline-line bg-tideline-paper px-2.5 py-0.5 text-xs text-tideline-abyss hover:border-tideline-slate focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta"
          >
            {inc.incidentNumber}
          </Link>
        ))}
      </div>
    </>
  );
}

/** A button on a corrected entry. It shows and hides the text of the earlier versions. */
export function EarlierVersions({ entry }: { entry: LogEntry }) {
  const [open, setOpen] = useState(false);
  const [versions, setVersions] = useState<LogEntry[] | null>(null);
  const [problem, setProblem] = useState("");
  if (!entry.correctsEntryId) return null;

  async function toggle() {
    setOpen(!open);
    if (open || versions) return;
    setProblem("");
    const found: LogEntry[] = [];
    for (let id = entry.correctsEntryId; id && found.length < MAX_VERSIONS; ) {
      const { data, error } = await api.GET("/admin/log-entries/{id}", { params: { path: { id } } });
      if (!data) {
        setProblem(serverMessage(error) ?? "We could not read the earlier text. Try again.");
        return;
      }
      found.push(data);
      id = data.correctsEntryId;
    }
    setVersions(found);
  }

  return (
    <>
      <button type="button" aria-expanded={open} onClick={() => void toggle()} className={TEXT_BUTTON}>
        Corrected
      </button>
      {open && (
        <div className="mb-1 basis-full space-y-1 border-l-2 border-tideline-line pl-3 text-sm text-tideline-slate">
          {problem && <p role="alert" className="text-red-700">{problem}</p>}
          {!versions && !problem && <p>Loading…</p>}
          {versions?.map((v) => (
            <p key={v.id} className="whitespace-pre-wrap wrap-break-word">
              <span className="text-xs">Before, by {v.authorName}, {formatDateTime(v.occurredAt)}: </span>
              <del>{v.note ? <MentionParts parts={noteParts(v)} /> : "No note"}</del>
            </p>
          ))}
        </div>
      )}
    </>
  );
}

/**
 * One staff entry in a timeline, in full. With `onPick`, a checkbox sits under the time. With
 * `onEdit`, the entry offers its details and links for a change.
 */
export function StaffEntry({ rowId, entry, author, highlight = false, scope, picked = false, onPick, onEdit }: {
  rowId: number;
  entry: LogEntry;
  /** The person who wrote the entry first. A correction can come from another person. */
  author: string;
  highlight?: boolean;
  scope?: SubjectScope;
  picked?: boolean;
  onPick?: (on: boolean) => void;
  onEdit?: () => void;
}) {
  const type = entryTypeLabel(entry.entryType);
  const time = timeOfDay(entry.occurredAt);
  return (
    <li
      data-testid={`activity-${rowId}`}
      data-highlight={highlight ? "true" : undefined}
      className={`my-2 flex gap-2.5 rounded-xl border px-3 py-2.5 transition-colors duration-700 sm:gap-3 ${
        picked ? "border-tideline-abyss" : "border-tideline-line"
      } ${highlight ? "bg-amber-100" : "bg-tideline-paper"}`}
    >
      <div className="w-16 shrink-0 text-sm text-tideline-slate">
        <time dateTime={entry.occurredAt} className="tideline-tabular block whitespace-nowrap">{time}</time>
        {onPick && (
          <label className="-ml-3 flex h-11 w-11 cursor-pointer items-center justify-center">
            <input
              type="checkbox"
              checked={picked}
              onChange={(e) => onPick(e.target.checked)}
              aria-label={`Select the ${time} entry by ${author}`}
              className="h-5 w-5 accent-tideline-abyss"
            />
          </label>
        )}
      </div>
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5 text-sm">
          <span className="font-semibold text-tideline-abyss">{author}</span>
          {type && <span className="text-tideline-slate">{type}</span>}
          <EntryPlace text={entry.locationText} lat={entry.locationLat} lng={entry.locationLng} />
          <EarlierVersions key={entry.id} entry={entry} />
        </div>
        <EntryContent entry={entry} scope={scope} />
        {onEdit && (
          <button type="button" onClick={onEdit} aria-label={`Edit details and links of the ${time} entry by ${author}`} className={`${TEXT_BUTTON} mt-1`}>
            Edit details and links
          </button>
        )}
      </div>
    </li>
  );
}
