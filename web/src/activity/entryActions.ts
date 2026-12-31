import { entryTypeLabel } from "../incidents/labels";
import type { LogEntry, LogEntrySubject } from "../incidents/types";
import { splitMentions } from "../lib/mentions";
import type { ActivityItem } from "./feedState";
import { isNewer, timeOfDay } from "./feedState";

/** A ticked entry: the current version, and the name of the person who wrote it first. */
export type PickedEntry = { rowId: number; entry: LogEntry; author: string };

/**
 * The ticked entries, oldest first. Each one is the newest copy that the page has read, also
 * when a search or a filter hides the row (`newest`). A person must not share a replaced text.
 */
export function pickedEntries(
  picked: ReadonlyMap<number, ActivityItem>, items: ActivityItem[], newest: ReadonlyMap<number, ActivityItem>,
): PickedEntry[] {
  const onPage = new Map(items.map((i) => [i.id, i]));
  return [...picked.values()]
    .map((old) => {
      const shown = onPage.get(old.id) ?? old;
      const read = newest.get(old.id);
      return isNewer(read, shown) ? read : shown;
    })
    .flatMap((i) => (i.entry ? [{ rowId: i.id, entry: i.entry, author: i.actorName || i.entry.authorName }] : []))
    .sort((a, b) => new Date(a.entry.occurredAt).getTime() - new Date(b.entry.occurredAt).getTime() || a.rowId - b.rowId);
}

/** The note, split at the names that it links with "@". */
export function noteParts(entry: LogEntry) {
  return splitMentions(entry.note, entry.subjects.filter((s) => s.kind === "person" || s.kind === "vessel"));
}

function sharedName(subject: LogEntrySubject): string {
  if (subject.kind !== "person") return subject.label;
  // ListLogEntrySubjectsByEntryIDs uses the email or phone as the name when the person has no display name.
  const name = subject.name.trim();
  return !name || /^[^\s@]+@[^\s@]+$|^\+[1-9]\d{7,14}$/.test(name) ? "No name on file" : name;
}

/** Plain text for a message: the day, the time, the person, the note and the links. */
export function shareText(entries: PickedEntry[]): string {
  return entries
    .map(({ entry, author }) => {
      const day = new Date(entry.occurredAt).toLocaleDateString("en-US", { month: "short", day: "numeric" });
      const type = entryTypeLabel(entry.entryType);
      const place = [entry.locationText, ...entry.subjects.map(sharedName)].filter(Boolean).join(", ");
      const note = noteParts(entry)
        .map(({ text, record }) => record?.kind === "person" ? `@${sharedName(record)}` : text)
        .join("");
      return [
        `${day}, ${timeOfDay(entry.occurredAt)}, ${author}${type ? ` (${type})` : ""}`,
        note || (entry.attachments.some((a) => a.kind === "photo") ? "Photo" : "File"),
        place,
      ].filter(Boolean).join("\n");
    })
    .join("\n\n");
}
