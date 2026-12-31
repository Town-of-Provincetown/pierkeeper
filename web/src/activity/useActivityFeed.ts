import { useCallback, useEffect, useRef, useState, type RefObject } from "react";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { serverMessage } from "../lib/apiCall";
import { reportError } from "../lib/errorReporter";
import {
  apiQuery, countsQuery, dropUnmatched, filtersToQuery, isPastRange, keepNewest, mergeNew, queryToFilters,
  replaceChanged, unseen, windowStart, type ActivityItem, type FeedQuery, type Filters,
} from "./feedState";

/** How often the page asks for new rows. */
export const POLL_MS = 5000;
const LIVE_READ_TIMEOUT_MS = 15_000;
/** A new row stays highlighted this long. */
const HIGHLIGHT_MS = 2000;
/** Scrolled further than this from the top, the page holds new rows back. */
const SCROLL_PAUSE_PX = 80;
/** At most this many live pages in one poll (500 rows each). */
const MAX_LIVE_PAGES = 20;

// A pending request blocks the timer and any refresh that is waiting for its turn.
async function readLivePage(query: FeedQuery & { since: string; sinceKey?: string }) {
  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), LIVE_READ_TIMEOUT_MS);
  try {
    const { data } = await api.GET("/admin/activity", { params: { query }, signal: controller.signal });
    return data;
  } catch (error) {
    reportError(error);
    return undefined;
  } finally {
    clearTimeout(timeout);
  }
}

/** The element that scrolls around el. Null when the window scrolls. */
function scrollParent(el: HTMLElement | null): HTMLElement | null {
  for (let p = el?.parentElement ?? null; p && p !== document.body; p = p.parentElement) {
    const overflow = getComputedStyle(p).overflowY;
    if ((overflow === "auto" || overflow === "scroll") && p.scrollHeight > p.clientHeight) return p;
  }
  return null;
}

/**
 * The rows of one feed: the first page, the live poll, older pages and the counts. Every
 * Logbook uses it. While the reader is scrolled down, new rows wait in `pending`. A newer copy
 * of a row on the page takes its place at once, and a row that no longer matches the filters goes
 * away. `newest` holds the newest copy of each staff entry that changed. `refresh` reads the
 * changes now and tells if it could. `embedded` is a Logbook inside a record page:
 * its own top decides whether the reader is scrolled down.
 */
export function useActivityFeed({ filters, embedded, refreshKey, rootRef }: {
  filters: Filters;
  embedded: boolean;
  refreshKey?: number;
  rootRef: RefObject<HTMLElement | null>;
}) {
  const flash = useFlash();
  const filterKey = filtersToQuery(filters).toString();
  const [items, setItems] = useState<ActivityItem[]>([]);
  const [loading, setLoading] = useState(true);
  const [nextBefore, setNextBefore] = useState<number | undefined>();
  const [loadingOlder, setLoadingOlder] = useState(false);
  const [counts, setCounts] = useState<Record<string, number>>({});
  const [pending, setPending] = useState<ActivityItem[]>([]);
  const [newest, setNewest] = useState<ReadonlyMap<number, ActivityItem>>(new Map());
  const [highlight, setHighlight] = useState<Set<number>>(new Set());
  const [scrolled, setScrolled] = useState(false);
  const [hidden, setHidden] = useState(() => typeof document !== "undefined" && document.visibilityState === "hidden");

  // Live values for the poll, which runs outside React's render.
  const itemsRef = useRef(items);
  itemsRef.current = items;
  const pendingRef = useRef(pending);
  pendingRef.current = pending;
  const scrolledRef = useRef(scrolled);
  scrolledRef.current = scrolled;
  // Only a staff entry changes. After the page has one, the poll also looks for changes that the
  // filters hide: a ticked entry stays ticked when the filters change.
  const hasEntryRef = useRef(false);
  if (items.some((i) => i.entry) || pending.some((i) => i.entry)) hasEntryRef.current = true;
  const latestRef = useRef<string | null>(null);
  // The time of the last read of all changes. A change of filters does not move it: the page can
  // be paused before that change, and an entry that is still ticked can change in the pause.
  const allReadRef = useRef<string | null>(null);
  // A new filter starts a new generation; answers of an older generation are dropped.
  const genRef = useRef(0);
  const runningPollRef = useRef<Promise<boolean> | null>(null);
  const queuedPollRef = useRef<Promise<boolean> | null>(null);
  const loadingOlderRef = useRef(false);

  const loadCounts = useCallback(async (f: Filters, gen: number) => {
    const { data } = await api.GET("/admin/activity/counts", { params: { query: countsQuery(f, new Date()) } });
    if (data && gen === genRef.current) setCounts(data.counts);
  }, []);

  // First page whenever the filters change.
  useEffect(() => {
    const gen = ++genRef.current;
    const f = queryToFilters(new URLSearchParams(filterKey));
    setLoading(true);
    setItems([]);
    setPending([]);
    setNextBefore(undefined);
    setLoadingOlder(false);
    loadingOlderRef.current = false;
    runningPollRef.current = null;
    queuedPollRef.current = null;
    latestRef.current = null;
    void (async () => {
      const { data, error } = await api.GET("/admin/activity", { params: { query: apiQuery(f, new Date()) } });
      if (gen !== genRef.current) return;
      setLoading(false);
      if (!data) {
        flash.error(serverMessage(error) ?? "We could not read the logbook. Please try again.");
        return;
      }
      setItems(data.items);
      setNextBefore(data.nextBefore);
      latestRef.current = data.latestRecordedAt;
      // Before the first staff entry there is no older copy to correct.
      if (!hasEntryRef.current || !allReadRef.current) allReadRef.current = data.latestRecordedAt;
    })();
    void loadCounts(f, gen);
    return () => { ++genRef.current; };
    // flash is stable enough; the filters are the key.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [filterKey, loadCounts]);

  const flashRows = useCallback((ids: number[]) => {
    if (ids.length === 0) return;
    setHighlight((h) => new Set([...h, ...ids]));
    setTimeout(() => {
      setHighlight((h) => {
        const next = new Set(h);
        for (const id of ids) next.delete(id);
        return next;
      });
    }, HIGHLIGHT_MS);
  }, []);

  // readSince reads every matching row recorded since a time, page by page. It gives null when a
  // read fails or the filters change.
  const readSince = useCallback(async (query: FeedQuery, since: string, gen: number) => {
    const rows: ActivityItem[] = [];
    let sinceKey: string | undefined;
    let clock: string | undefined;
    for (let page = 0; page < MAX_LIVE_PAGES; page++) {
      const data = await readLivePage({ ...query, since, sinceKey });
      if (!data || gen !== genRef.current) return null;
      clock ??= data.latestRecordedAt;
      rows.push(...data.items);
      if (!data.nextSinceKey) break;
      sinceKey = data.nextSinceKey;
    }
    return { rows, clock };
  }, []);

  // readChanges reads the rows recorded since the last read. It gives false when it could not.
  const readChanges = useCallback(async (gen: number): Promise<boolean> => {
    const latest = latestRef.current;
    if (!latest) return false;
    const f = queryToFilters(new URLSearchParams(filterKey));
    const query = apiQuery(f, new Date());
    delete query.order;
    // The answer to a filtered read does not name a row that stopped matching. So read all the
    // changes too, and read them first: a row that changes between the two reads and still
    // matches is then in the second one.
    const allRead = allReadRef.current ?? latest;
    const filtered = Object.keys(query).length > 0;
    const behind = new Date(allRead).getTime() < new Date(latest).getTime();
    const all = hasEntryRef.current && (filtered || behind) ? await readSince({}, windowStart(allRead), gen) : undefined;
    if (all === null) return false;
    const matching = await readSince(query, windowStart(latest), gen);
    if (!matching) return false;
    const incoming = matching.rows;
    const changed = all?.rows ?? incoming;
    // The next window starts at the earlier read, so it misses no change.
    const clock = all?.clock ?? matching.clock;
    if (clock) {
      latestRef.current = clock;
      allReadRef.current = clock;
    }
    setNewest((cur) => keepNewest(cur, changed));
    const update = (cur: ActivityItem[]) => replaceChanged(dropUnmatched(cur, changed, incoming), incoming);
    setItems(update);
    setPending(update);
    const left = dropUnmatched(itemsRef.current, changed, incoming).length < itemsRef.current.length;
    const fresh = unseen([...itemsRef.current, ...pendingRef.current], incoming);
    if (fresh.length > 0) {
      if (scrolledRef.current) {
        setPending((p) => {
          const add = unseen([...itemsRef.current, ...p], fresh);
          return add.length ? [...p, ...add] : p;
        });
      } else {
        setItems((cur) => mergeNew(cur, fresh, f.order).items);
        flashRows(fresh.map((i) => i.id));
      }
    }
    if (fresh.length > 0 || left) void loadCounts(f, gen);
    return true;
  }, [filterKey, flashRows, loadCounts, readSince]);

  // One read runs at a time. A call during a read gets the next read, because the present one can
  // be too early to have the change that the caller asks for.
  const poll = useCallback((): Promise<boolean> => {
    const gen = genRef.current;
    const running = runningPollRef.current;
    if (!running) {
      const run = readChanges(gen).finally(() => {
        if (runningPollRef.current === run) runningPollRef.current = null;
      });
      runningPollRef.current = run;
      return run;
    }
    if (!queuedPollRef.current) {
      const next = () => {
        if (gen !== genRef.current) return false;
        queuedPollRef.current = null;
        return poll();
      };
      queuedPollRef.current = running.then(next, next);
    }
    return queuedPollRef.current;
  }, [readChanges]);

  const pastRange = isPastRange(filters, new Date());
  useEffect(() => { if (refreshKey !== undefined) void poll(); }, [refreshKey, poll]);
  const oldestFirst = filters.order === "oldest";
  const polling = !loading && !hidden && !pastRange && !oldestFirst;

  useEffect(() => {
    if (!polling) return;
    let stopped = false;
    let timer: ReturnType<typeof setTimeout>;
    const tick = async () => {
      await poll();
      if (!stopped) timer = setTimeout(tick, POLL_MS);
    };
    const onOnline = () => { void poll(); };
    window.addEventListener("online", onOnline);
    timer = setTimeout(tick, POLL_MS);
    return () => {
      window.removeEventListener("online", onOnline);
      stopped = true;
      clearTimeout(timer);
    };
  }, [polling, poll]);

  // The tab: hidden → no polling; shown again → read at once.
  useEffect(() => {
    const onVis = () => {
      const isHidden = document.visibilityState === "hidden";
      setHidden(isHidden);
      if (!isHidden) void poll();
    };
    document.addEventListener("visibilitychange", onVis);
    return () => document.removeEventListener("visibilitychange", onVis);
  }, [poll]);

  const showPending = useCallback(() => {
    const merged = mergeNew(itemsRef.current, pendingRef.current, queryToFilters(new URLSearchParams(filterKey)).order);
    setItems(merged.items);
    setPending([]);
    flashRows(merged.added);
  }, [filterKey, flashRows]);

  // Scrolled down → hold new rows back; back at the top → show them. The console scrolls inside
  // its panel, so the listener also hears the scroll of an inner element (capture).
  useEffect(() => {
    const onScroll = () => {
      const box = scrollParent(rootRef.current);
      const down = embedded
        ? (rootRef.current?.getBoundingClientRect().top ?? 0) - (box?.getBoundingClientRect().top ?? 0) < -SCROLL_PAUSE_PX
        : (box?.scrollTop ?? window.scrollY) > SCROLL_PAUSE_PX;
      setScrolled(down);
      if (!down && pendingRef.current.length > 0) showPending();
    };
    window.addEventListener("scroll", onScroll, { passive: true, capture: true });
    return () => window.removeEventListener("scroll", onScroll, { capture: true });
  }, [showPending, embedded, rootRef]);

  async function loadOlder() {
    if (nextBefore === undefined || loadingOlderRef.current) return;
    const gen = genRef.current;
    loadingOlderRef.current = true;
    setLoadingOlder(true);
    try {
      const { data, error } = await api.GET("/admin/activity", {
        params: { query: { ...apiQuery(filters, new Date()), before: nextBefore } },
      });
      if (gen !== genRef.current) return;
      if (!data) {
        flash.error(serverMessage(error) ?? "We could not read more logbook entries. Please try again.");
        return;
      }
      setItems((cur) => mergeNew(cur, data.items, filters.order).items);
      setNextBefore(data.nextBefore);
    } finally {
      if (gen === genRef.current) {
        loadingOlderRef.current = false;
        setLoadingOlder(false);
      }
    }
  }

  function showNow() {
    showPending();
    const box = scrollParent(rootRef.current);
    if (embedded) rootRef.current?.scrollIntoView({ block: "start" });
    else if (box) box.scrollTop = 0;
    else window.scrollTo({ top: 0 });
    setScrolled(false);
  }

  let pausedReason = "";
  if (pastRange) pausedReason = "viewing a past range";
  else if (oldestFirst) pausedReason = "showing the oldest first";

  return {
    items, newest, counts, loading, pending, highlight, loadingOlder, pausedReason, scrolled,
    hasOlder: nextBefore !== undefined,
    paused: !polling || scrolled,
    loadOlder, showNow, refresh: poll,
  };
}

export type ActivityFeed = ReturnType<typeof useActivityFeed>;
