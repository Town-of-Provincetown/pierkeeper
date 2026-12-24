import { AREAS, KINDS, PRIORITIES, SOURCE_OPTIONS, STATUSES } from "./shared";

// The tracker list remembers the last filters and the List or Board view in this browser (#482).
// The address stays the source of truth: the page reads this only when the address has no parameters.

const LIST_STORAGE_KEY = "pk.tracker.list";

// The search text is not here: old text in the search box would hide items without a clear reason.
const REMEMBERED: Record<string, readonly string[]> = {
  kind: KINDS.map((k) => k.value),
  status: ["open", "closed", "all", ...STATUSES.map((s) => s.value)],
  priority: PRIORITIES.map((p) => p.value),
  area: AREAS,
  source: SOURCE_OPTIONS.map((s) => s.value),
  view: ["list", "board"],
};

/** Keep only the known filters. The server refuses a value that a later version removed. */
function rememberedQuery(params: URLSearchParams): string {
  const kept = new URLSearchParams();
  for (const [key, allowed] of Object.entries(REMEMBERED)) {
    const v = params.get(key);
    if (v !== null && allowed.includes(v)) kept.set(key, v);
  }
  return kept.toString();
}

/** The remembered filters and view as a query string. Empty when the last choice was the default. */
export function readListPreferences(): string {
  try {
    return rememberedQuery(new URLSearchParams(window.localStorage.getItem(LIST_STORAGE_KEY) ?? ""));
  } catch {
    return ""; // The browser can block storage: show the default list.
  }
}

export function writeListPreferences(params: URLSearchParams): void {
  try {
    window.localStorage.setItem(LIST_STORAGE_KEY, rememberedQuery(params));
  } catch {
    // The browser can block storage: the filters still work in the address.
  }
}
