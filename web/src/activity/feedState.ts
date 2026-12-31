import type { components } from "@harbor/core";

// Pure helpers for the shared Logbook: categories, the filter ↔ URL mapping, the request
// query, the merge of new rows, and the day groups. No React here, so it is unit-tested.

export type ActivityItem = components["schemas"]["ActivityItem"];
export type Category = ActivityItem["category"];

// The categories in the order the chips show them, with a label, a color and a small symbol.
export const CATEGORIES: { key: Category; label: string; color: string; icon: string }[] = [
  { key: "applications", label: "Applications", color: "#2563eb", icon: "✎" },
  { key: "permits", label: "Permits", color: "#7c3aed", icon: "▣" },
  { key: "messages", label: "Messages", color: "#0891b2", icon: "✉" },
  { key: "payments", label: "Payments", color: "#16a34a", icon: "$" },
  { key: "sales", label: "Sales", color: "#ca8a04", icon: "◆" },
  { key: "vessels", label: "Vessels", color: "#0f766e", icon: "⚓" },
  { key: "harbor", label: "Staff entries", color: "#0d9488", icon: "◫" },
  { key: "incidents", label: "Incidents", color: "#b45309", icon: "△" },
  { key: "people", label: "People", color: "#db2777", icon: "●" },
  { key: "email", label: "Email", color: "#64748b", icon: "@" },
  { key: "setup", label: "Setup", color: "#475569", icon: "⚙" },
  { key: "system", label: "System", color: "#94a3b8", icon: "↻" },
];

// The one row of filters on the Logbook page. Each choice covers one or more categories.
export const ACTIVITY_GROUPS: { key: string; label: string; categories: Category[] }[] = [
  { key: "all", label: "Everything", categories: [] },
  { key: "staff", label: "Staff entries", categories: ["harbor"] },
  { key: "permits", label: "Permits", categories: ["applications", "permits"] },
  { key: "money", label: "Money", categories: ["payments", "sales"] },
  { key: "incidents", label: "Incidents", categories: ["incidents"] },
  { key: "messages", label: "Messages", categories: ["messages", "email"] },
  { key: "records", label: "Vessels and people", categories: ["vessels", "people"] },
  { key: "system", label: "System", categories: ["setup", "system"] },
];

/** The rows of a group. "Everything" is the sum of all categories. */
export function groupCount(categories: Category[], counts: Record<string, number>): number {
  if (categories.length === 0) return Object.values(counts).reduce((sum, n) => sum + n, 0);
  return categories.reduce((sum, c) => sum + (counts[c] ?? 0), 0);
}

const CATEGORY_KEYS = new Set<string>(CATEGORIES.map((c) => c.key));

export function categoryInfo(key: string) {
  return CATEGORIES.find((c) => c.key === key) ?? { key: key as Category, label: key, color: "#94a3b8", icon: "•" };
}

// The live poll starts this long before the newest recorded time it has seen, so a row that
// was given its id earlier but committed later still arrives (spec decision 3).
export const OVERLAP_MS = 5 * 60 * 1000;

export function windowStart(latestRecordedAt: string): string {
  return new Date(new Date(latestRecordedAt).getTime() - OVERLAP_MS).toISOString();
}

export type Range = "all" | "today" | "yesterday" | "7d" | "custom";
export type Order = "newest" | "oldest";
export type LogbookScope = { kind: "person" | "vessel" | "mooring" | "permit"; id: string };

export const RANGES: { key: Range; label: string }[] = [
  { key: "all", label: "All" },
  { key: "today", label: "Today" },
  { key: "yesterday", label: "Yesterday" },
  { key: "7d", label: "Last 7 days" },
  { key: "custom", label: "Custom" },
];

export type Filters = {
  range: Range;
  /** Custom range bounds as local "YYYY-MM-DDTHH:mm" (a datetime-local value). */
  from: string;
  to: string;
  categories: Category[];
  person: string;
  vessel: string;
  mooring: string;
  permit: string;
  q: string;
  hideMinor: boolean;
  order: Order;
};

/** Apply a locked record scope onto filters without losing other active filters. */
export function applyScope(filters: Filters, scope?: LogbookScope): Filters {
  if (!scope) return filters;
  return { ...filters, [scope.kind]: scope.id };
}

export const DEFAULT_FILTERS: Filters = {
  range: "all",
  from: "",
  to: "",
  categories: [],
  person: "",
  vessel: "",
  mooring: "",
  permit: "",
  q: "",
  hideMinor: false,
  order: "newest",
};

// queryToFilters reads the filters from the URL query. Unknown values fall back to the defaults.
export function queryToFilters(params: URLSearchParams): Filters {
  const range = params.get("range");
  const order = params.get("order");
  return {
    range: RANGES.some((r) => r.key === range) ? (range as Range) : "all",
    from: params.get("from") ?? "",
    to: params.get("to") ?? "",
    categories: (params.get("cat") ?? "")
      .split(",")
      .filter((c) => CATEGORY_KEYS.has(c)) as Category[],
    person: params.get("person") ?? "",
    vessel: params.get("vessel") ?? "",
    mooring: params.get("mooring") ?? "",
    permit: params.get("permit") ?? "",
    q: params.get("q") ?? "",
    hideMinor: params.get("minor") === "0",
    order: order === "oldest" ? "oldest" : "newest",
  };
}

// filtersToQuery writes the filters to a URL query. Default values are left out, so the
// plain page has a plain URL.
export function filtersToQuery(f: Filters): URLSearchParams {
  const p = new URLSearchParams();
  if (f.range !== "all") p.set("range", f.range);
  if (f.range === "custom") {
    if (f.from) p.set("from", f.from);
    if (f.to) p.set("to", f.to);
  }
  if (f.categories.length) p.set("cat", f.categories.join(","));
  if (f.person) p.set("person", f.person);
  if (f.vessel) p.set("vessel", f.vessel);
  if (f.mooring) p.set("mooring", f.mooring);
  if (f.permit) p.set("permit", f.permit);
  if (f.q) p.set("q", f.q);
  if (f.hideMinor) p.set("minor", "0");
  if (f.order === "oldest") p.set("order", "oldest");
  return p;
}

function startOfDay(d: Date): Date {
  return new Date(d.getFullYear(), d.getMonth(), d.getDate());
}

function addDays(d: Date, n: number): Date {
  return new Date(d.getFullYear(), d.getMonth(), d.getDate() + n);
}

// rangeBounds gives the occurred-at bounds of the range, in the viewer's time zone.
export function rangeBounds(f: Filters, now: Date): { from?: Date; to?: Date } {
  const today = startOfDay(now);
  switch (f.range) {
    case "today":
      return { from: today };
    case "yesterday":
      return { from: addDays(today, -1), to: new Date(today.getTime() - 1) };
    case "7d":
      return { from: addDays(today, -6) };
    case "custom": {
      const from = f.from ? new Date(f.from) : undefined;
      const to = f.to ? new Date(f.to) : undefined;
      return {
        from: from && !Number.isNaN(from.getTime()) ? from : undefined,
        to: to && !Number.isNaN(to.getTime()) ? to : undefined,
      };
    }
    default:
      return {};
  }
}

// isPastRange: the range ends before now, so no new row can match it.
export function isPastRange(f: Filters, now: Date): boolean {
  const { to } = rangeBounds(f, now);
  return to !== undefined && to.getTime() < now.getTime();
}

export type FeedQuery = {
  from?: string;
  to?: string;
  person?: string;
  vessel?: string;
  mooring?: string;
  permit?: string;
  categories?: string;
  q?: string;
  minor?: boolean;
  order?: Order;
};

// apiQuery gives the query of GET /admin/activity for the filters (no paging fields).
export function apiQuery(f: Filters, now: Date): FeedQuery {
  const { from, to } = rangeBounds(f, now);
  const out: FeedQuery = {};
  if (from) out.from = from.toISOString();
  if (to) out.to = to.toISOString();
  if (f.person) out.person = f.person;
  if (f.vessel) out.vessel = f.vessel;
  if (f.mooring) out.mooring = f.mooring;
  if (f.permit) out.permit = f.permit;
  if (f.categories.length) out.categories = f.categories.join(",");
  const q = f.q.trim();
  if (q) out.q = q;
  if (f.hideMinor) out.minor = false;
  if (f.order === "oldest") out.order = "oldest";
  return out;
}

// countsQuery is the same filters for GET /admin/activity/counts (no categories, no order).
export function countsQuery(f: Filters, now: Date): Omit<FeedQuery, "categories" | "order"> {
  const q = apiQuery(f, now);
  delete q.categories;
  delete q.order;
  return q;
}

// replaceChanged puts the newer copy of a row in the place of the old one. A staff entry has one
// row, so an edit, a correction or a file sends the same row again with a later recordedAt.
export function replaceChanged(items: ActivityItem[], incoming: ActivityItem[]): ActivityItem[] {
  const newer = new Map(incoming.map((i) => [i.id, i]));
  let changed = false;
  const out = items.map((i) => {
    const n = newer.get(i.id);
    if (!isNewer(n, i)) return i;
    changed = true;
    return n;
  });
  return changed ? out : items;
}

// dropUnmatched takes out the rows that no longer match the filters. `changed` holds each recent
// change without the filters, and `matching` holds the recent rows that match them. A row that
// changed and does not match shows an old text, so it must not stay.
export function dropUnmatched(items: ActivityItem[], changed: ActivityItem[], matching: ActivityItem[]): ActivityItem[] {
  const matches = new Set(matching.map((i) => i.id));
  const left = new Map(changed.filter((i) => !matches.has(i.id)).map((i) => [i.id, i]));
  const out = items.filter((i) => !isNewer(left.get(i.id), i));
  return out.length === items.length ? items : out;
}

// keepNewest remembers the newest copy of each staff entry, also of one that a filter hides.
export function keepNewest(known: ReadonlyMap<number, ActivityItem>, rows: ActivityItem[]): ReadonlyMap<number, ActivityItem> {
  const newer = rows.filter((r) => r.entry && (!known.has(r.id) || isNewer(r, known.get(r.id)!)));
  return newer.length ? new Map([...known, ...newer.map((r) => [r.id, r] as const)]) : known;
}

/** True when `copy` is a later copy of the row than `row`. */
export function isNewer(copy: ActivityItem | undefined, row: ActivityItem): copy is ActivityItem {
  return !!copy && new Date(copy.recordedAt).getTime() > new Date(row.recordedAt).getTime();
}

// mergeNew adds the incoming rows that the list does not have yet, and takes the newer copy of
// a row it has. The list stays in id order (newest first, or oldest first). `added` names the
// ids that are new.
export function mergeNew(
  items: ActivityItem[],
  incoming: ActivityItem[],
  order: Order = "newest",
): { items: ActivityItem[]; added: number[] } {
  const current = replaceChanged(items, incoming);
  const fresh = unseen(items, incoming);
  if (fresh.length === 0) return { items: current, added: [] };
  const all = [...current, ...fresh];
  all.sort((a, b) => (order === "newest" ? b.id - a.id : a.id - b.id));
  return { items: all, added: fresh.map((i) => i.id) };
}

// byEventTime puts the rows in the order of when they happened. An entry that staff write later
// about this morning takes its place in this morning.
export function byEventTime(items: ActivityItem[], order: Order): ActivityItem[] {
  const sign = order === "newest" ? -1 : 1;
  return [...items].sort(
    (a, b) => sign * (new Date(a.occurredAt).getTime() - new Date(b.occurredAt).getTime() || a.id - b.id),
  );
}

export type TimelineBlock = { kind: "row"; item: ActivityItem } | { kind: "routine"; items: ActivityItem[] };

// foldRoutine puts each run of two or more minor rows in one block.
export function foldRoutine(items: ActivityItem[]): TimelineBlock[] {
  const out: TimelineBlock[] = [];
  let run: ActivityItem[] = [];
  const close = () => {
    if (run.length > 1) out.push({ kind: "routine", items: run });
    else if (run.length === 1) out.push({ kind: "row", item: run[0] });
    run = [];
  };
  for (const item of items) {
    if (item.prominence === "minor") {
      run.push(item);
      continue;
    }
    close();
    out.push({ kind: "row", item });
  }
  close();
  return out;
}

// unseen gives the incoming rows the list does not have yet (for the "N new" count).
export function unseen(items: ActivityItem[], incoming: ActivityItem[]): ActivityItem[] {
  const seen = new Set(items.map((i) => i.id));
  const out: ActivityItem[] = [];
  for (const i of incoming) {
    if (!seen.has(i.id)) {
      seen.add(i.id);
      out.push(i);
    }
  }
  return out;
}

export type DayGroup = { key: string; heading: string; items: ActivityItem[] };

function dayKey(d: Date): string {
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
}

// dayHeading gives "Today", "Yesterday", or "Wed, Oct 7" (with the year when it is not this year).
export function dayHeading(d: Date, now: Date): string {
  const k = dayKey(d);
  if (k === dayKey(now)) return "Today";
  if (k === dayKey(addDays(startOfDay(now), -1))) return "Yesterday";
  const opts: Intl.DateTimeFormatOptions = { weekday: "short", month: "short", day: "numeric" };
  if (d.getFullYear() !== now.getFullYear()) opts.year = "numeric";
  return d.toLocaleDateString("en-US", opts);
}

// groupByDay puts the rows under day headings (by when it happened, in the viewer's time
// zone), keeping the list order. A day that comes back later in the list starts a new group.
export function groupByDay(items: ActivityItem[], now: Date): DayGroup[] {
  const groups: DayGroup[] = [];
  for (const i of items) {
    const d = new Date(i.occurredAt);
    const key = dayKey(d);
    const last = groups[groups.length - 1];
    if (last && last.key === key) last.items.push(i);
    else groups.push({ key, heading: dayHeading(d, now), items: [i] });
  }
  return groups;
}

// timeOfDay gives "3:04 PM".
export function timeOfDay(ts: string): string {
  return new Date(ts).toLocaleTimeString("en-US", { hour: "numeric", minute: "2-digit" });
}

export type SentencePart = { text: string; ref?: "actor" | "subject" | "impersonated" | "vessel" };

// sentenceParts splits the sentence around the actor, subject and vessel names, so the page
// can link each name. A name that is empty or not in the sentence is not linked.
export function sentenceParts(
  summary: string,
  names: { text?: string; ref: "actor" | "subject" | "impersonated" | "vessel" }[],
): SentencePart[] {
  const wanted = names.filter((n): n is { text: string; ref: "actor" | "subject" | "impersonated" | "vessel" } =>
    typeof n.text === "string" && n.text.trim() !== "",
  );
  const out: SentencePart[] = [];
  let rest = summary;
  const used = new Set<string>();
  for (;;) {
    let best: { at: number; text: string; ref: SentencePart["ref"] } | null = null;
    for (const n of wanted) {
      if (used.has(n.ref!)) continue;
      const at = rest.indexOf(n.text);
      if (at < 0) continue;
      if (!best || at < best.at || (at === best.at && n.text.length > best.text.length)) best = { at, text: n.text, ref: n.ref };
    }
    if (!best) break;
    if (best.at > 0) out.push({ text: rest.slice(0, best.at) });
    out.push({ text: best.text, ref: best.ref });
    used.add(best.ref!);
    // The same person as actor and subject is linked once.
    for (const n of wanted) if (n.text === best.text) used.add(n.ref);
    rest = rest.slice(best.at + best.text.length);
  }
  if (rest) out.push({ text: rest });
  return out;
}
