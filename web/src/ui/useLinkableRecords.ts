import { useCallback, useSyncExternalStore } from "react";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { serverMessage } from "../lib/apiCall";
import { prepare, type Prepared } from "../lib/bestMatch";
import { currentSlug } from "../tenant/context";
import { cachedViewer } from "../tenant/townCache";

export type LinkableRecord = components["schemas"]["LinkableRecord"];

/** A list older than this is read again at the next focus. The old one stays until then. */
const FRESH_MS = 5_000;

type State = { key: string; records: Prepared<LinkableRecord>[] | null; problem: string };
const EMPTY: State = { key: "", records: null, problem: "" };

// One list for the page session, for one viewer in one town. Every text box shares it.
let state = EMPTY;
let readAt = 0;
let reading = "";
const listeners = new Set<() => void>();

function set(next: State) {
  state = next;
  listeners.forEach((l) => l());
}

function subscribe(l: () => void) {
  listeners.add(l);
  return () => { listeners.delete(l); };
}

const keyNow = () => {
  const slug = currentSlug();
  return `${slug ?? ""}|${cachedViewer(slug)?.id ?? ""}`;
};

async function read(key: string) {
  reading = key;
  const { data, error } = await api.GET("/admin/record-mentions").catch(() => ({ data: undefined, error: undefined }));
  if (reading !== key) return; // another town or viewer now
  reading = "";
  if (data) {
    readAt = Date.now();
    set({ key, records: prepare(data), problem: "" });
  } else if (state.key !== key || !state.records) {
    set({ key, records: null, problem: serverMessage(error) ?? "The names did not load. Type @ again." });
  }
}

/** Every person and vessel that "@" can name, kept in the browser so that a search has no wait. */
export function useLinkableRecords() {
  const s = useSyncExternalStore(subscribe, () => state);
  const key = keyNow();
  const load = useCallback(() => {
    const k = keyNow();
    if (reading === k || (state.key === k && state.records && Date.now() - readAt < FRESH_MS)) return;
    void read(k);
  }, []);
  return { ...(s.key === key ? s : EMPTY), load };
}

export function resetLinkableRecords() {
  state = EMPTY;
  reading = "";
}
