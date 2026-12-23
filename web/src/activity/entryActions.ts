import { entryTypeLabel } from "../incidents/labels";
import type { LogEntry } from "../incidents/types";
import type { ActivityItem } from "./feedState";
import { timeOfDay } from "./feedState";

/** A ticked entry: the current version, and the name of the person who wrote it first. */
export type PickedEntry = { rowId: number; entry: LogEntry; author: string };

/**
 * The ticked entries, oldest first. A row on the page gives the newest copy. A row that a
 * search or a filter hides gives the copy from when it was ticked.
 */
export function pickedEntries(picked: ReadonlyMap<number, ActivityItem>, items: ActivityItem[]): PickedEntry[] {
  const onPage = new Map(items.map((i) => [i.id, i]));
  return [...picked.values()]
    .map((old) => onPage.get(old.id) ?? old)
    .flatMap((i) => (i.entry ? [{ rowId: i.id, entry: i.entry, author: i.actorName || i.entry.authorName }] : []))
    .sort((a, b) => new Date(a.entry.occurredAt).getTime() - new Date(b.entry.occurredAt).getTime() || a.rowId - b.rowId);
}

/** Plain text for a message: the day, the time, the person, the note and the links. */
export function shareText(entries: PickedEntry[]): string {
  return entries
    .map(({ entry, author }) => {
      const day = new Date(entry.occurredAt).toLocaleDateString("en-US", { month: "short", day: "numeric" });
      const type = entryTypeLabel(entry.entryType);
      const place = [entry.locationText, ...entry.subjects.map((s) => s.label)].filter(Boolean).join(", ");
      return [
        `${day}, ${timeOfDay(entry.occurredAt)}, ${author}${type ? ` (${type})` : ""}`,
        entry.note || (entry.attachments.some((a) => a.kind === "photo") ? "Photo" : "File"),
        place,
      ].filter(Boolean).join("\n");
    })
    .join("\n\n");
}
