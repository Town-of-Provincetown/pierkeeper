import { useCallback, useEffect, useRef, useState, type RefObject } from "react";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { serverMessage } from "../lib/apiCall";
import {
  apiQuery, countsQuery, filtersToQuery, isPastRange, mergeNew, queryToFilters, replaceChanged,
  unseen, windowStart, type ActivityItem, type Filters,
} from "./feedState";

/** How often the page asks for new rows. */
export const POLL_MS = 5000;
/** A new row stays highlighted this long. */
const HIGHLIGHT_MS = 2000;
/** Scrolled further than this from the top, the page holds new rows back. */
const SCROLL_PAUSE_PX = 80;
/** At most this many live pages in one poll (500 rows each). */
const MAX_LIVE_PAGES = 20;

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
 * of a row on the page takes its place at once. `embedded` is a Logbook inside a record page:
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
  const latestRef = useRef<string | null>(null);
  // A new filter starts a new generation; answers of an older generation are dropped.
  const genRef = useRef(0);
  const pollingInFlightRef = useRef(false);
  const pollQueuedRef = useRef(false);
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
    pollingInFlightRef.current = false;
    pollQueuedRef.current = false;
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

  // poll reads every row recorded since the window start, page by page.
  const poll = useCallback(async () => {
    const gen = genRef.current;
    const latest = latestRef.current;
    if (!latest) return;
    if (pollingInFlightRef.current) {
      pollQueuedRef.current = true;
      return;
    }
    pollingInFlightRef.current = true;
    try {
      const f = queryToFilters(new URLSearchParams(filterKey));
      const base = { ...apiQuery(f, new Date()), since: windowStart(latest) };
      delete base.order;
      const incoming: ActivityItem[] = [];
      let sinceKey: string | undefined;
      let clock: string | undefined;
      for (let page = 0; page < MAX_LIVE_PAGES; page++) {
        const { data } = await api.GET("/admin/activity", { params: { query: { ...base, sinceKey } } });
        if (!data || gen !== genRef.current) return;
        clock ??= data.latestRecordedAt;
        incoming.push(...data.items);
        if (!data.nextSinceKey) break;
        sinceKey = data.nextSinceKey;
      }
      if (clock) latestRef.current = clock;
      setItems((cur) => replaceChanged(cur, incoming));
      setPending((cur) => replaceChanged(cur, incoming));
      const fresh = unseen([...itemsRef.current, ...pendingRef.current], incoming);
      if (fresh.length === 0) return;
      if (scrolledRef.current) {
        setPending((p) => {
          const add = unseen([...itemsRef.current, ...p], fresh);
          return add.length ? [...p, ...add] : p;
        });
      } else {
        setItems((cur) => mergeNew(cur, fresh, f.order).items);
        flashRows(fresh.map((i) => i.id));
      }
      void loadCounts(f, gen);
    } finally {
      pollingInFlightRef.current = false;
      if (pollQueuedRef.current && gen === genRef.current) {
        pollQueuedRef.current = false;
        void poll();
      }
    }
  }, [filterKey, flashRows, loadCounts]);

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
    timer = setTimeout(tick, POLL_MS);
    return () => {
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
    items, counts, loading, pending, highlight, loadingOlder, pausedReason, scrolled,
    hasOlder: nextBefore !== undefined,
    paused: !polling || scrolled,
    loadOlder, showNow, refresh: poll,
  };
}

export type ActivityFeed = ReturnType<typeof useActivityFeed>;
