import { useCallback, useEffect, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { useBrand } from "../auth/ui";
import { useFlash } from "../flash/FlashProvider";
import { serverMessage } from "../lib/apiCall";
import { depthUnitOf, type DepthUnit } from "../lib/depthUnits";
import { useMapData } from "../map/useMapData";
import { Card } from "../ui/Card";
import { Button } from "../ui/Button";
import { ActivityFilters, type VesselChoice } from "./ActivityFilters";
import { ActivityRow } from "./ActivityRow";
import { LogEntryComposer } from "../incidents/LogEntryComposer";
import {
  apiQuery, applyScope, countsQuery, filtersToQuery, groupByDay, isPastRange, mergeNew, queryToFilters,
  unseen, windowStart, DEFAULT_FILTERS, type ActivityItem, type Category, type Filters, type LogbookScope,
} from "./feedState";

export type { LogbookScope } from "./feedState";

type PersonLogbookTabKey = "all" | "messages" | "permits" | "payments";

const PERSON_LOGBOOK_TABS: readonly { key: PersonLogbookTabKey; label: string; categories: Category[] }[] = [
  { key: "all", label: "All", categories: [] },
  { key: "messages", label: "Messages", categories: ["messages"] },
  { key: "permits", label: "Permits", categories: ["permits"] },
  { key: "payments", label: "Payments", categories: ["payments"] },
];

function activePersonLogbookTab(categories: Category[]): PersonLogbookTabKey | null {
  if (categories.length === 0) return "all";
  if (categories.length === 1) {
    const only = categories[0];
    if (only === "messages" || only === "permits" || only === "payments") return only;
  }
  return null;
}

type AdminUser = components["schemas"]["AdminUser"];

/** How often the page asks for new rows. */
export const POLL_MS = 5000;
/** A new row stays highlighted this long. */
const HIGHLIGHT_MS = 2000;
/** Scrolled further than this from the top, the page holds new rows back. */
const SCROLL_PAUSE_PX = 80;
/** At most this many live pages in one poll (500 rows each). */
const MAX_LIVE_PAGES = 20;

type LogbookProps = {
  /** Detail pages lock every read to this record. Only admin pages may render a Logbook. */
  scope?: LogbookScope;
  /** The main page controls filters through its URL. Embedded views keep local filters. */
  filters?: Filters;
  onFiltersChange?: (filters: Filters) => void;
  heading?: boolean;
  before?: ReactNode;
  renderItems?: (items: ActivityItem[], filters: Filters) => ReactNode;
  refreshKey?: number;
  showCategories?: boolean;
  showPeople?: boolean;
  depthUnit?: DepthUnit;
};

// One feed for the municipality or a record, with the same polling, filters and paging.
export function Logbook({ scope, filters: controlledFilters, onFiltersChange, heading = true, before, renderItems, refreshKey, showCategories = true, showPeople = true, depthUnit }: LogbookProps) {
  const brand = useBrand();
  const flash = useFlash();
  const { data: mapData } = useMapData();
  const resolvedUnit = depthUnit ?? depthUnitOf(mapData?.settings.depthUnit);
  const rootRef = useRef<HTMLElement>(null);
  const [localFilters, setLocalFilters] = useState<Filters>(DEFAULT_FILTERS);
  const selectedFilters = controlledFilters ?? localFilters;
  const filters = applyScope(selectedFilters, scope);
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
  const [users, setUsers] = useState<AdminUser[]>([]);
  const [vessels, setVessels] = useState<VesselChoice[] | null>(null);
  const [vesselNames, setVesselNames] = useState<Record<string, string>>({});
  const [showScopedComposer, setShowScopedComposer] = useState(false);
  const [localRefresh, setLocalRefresh] = useState(0);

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

  const setFilters = (patch: Partial<Filters>) => {
    const next = applyScope({ ...filters, ...patch }, scope);
    if (onFiltersChange) onFiltersChange(next);
    else setLocalFilters(next);
  };

  // A locked picker needs no directory request.
  useEffect(() => {
    if (scope?.kind !== "person" && showPeople) {
      void api.GET("/admin/users", { params: { query: { role: "all" } } }).then(({ data }) => setUsers(data ?? []));
    }
  }, [scope?.kind, showPeople]);

  // A person's Logbook offers only that person's vessels, past stories included (#826).
  const scopedPerson = scope?.kind === "person" ? scope.id : undefined;
  useEffect(() => {
    if (scope?.kind === "vessel") return;
    let active = true;
    setVessels(null);
    if (scopedPerson) {
      void api.GET("/admin/activity/vessels", { params: { query: { person: scopedPerson } } })
        .then(({ data }) => { if (active && data) setVessels(data); });
    } else {
      void api.GET("/admin/vessels").then(({ data }) => {
        if (active && data) setVessels(data.map((v) => ({ id: v.id, name: v.name, ownerName: v.ownerName || v.ownerEmail })));
      });
    }
    return () => { active = false; };
  }, [scope?.kind, scopedPerson]);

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
  useEffect(() => { if (localRefresh > 0) void poll(); }, [localRefresh, poll]);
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

  // Scrolled down → hold new rows back; back at the top → show them.
  useEffect(() => {
    const onScroll = () => {
      const down = scope ? (rootRef.current?.getBoundingClientRect().top ?? 0) < -SCROLL_PAUSE_PX : window.scrollY > SCROLL_PAUSE_PX;
      setScrolled(down);
      if (!down && pendingRef.current.length > 0) showPending();
    };
    window.addEventListener("scroll", onScroll, { passive: true });
    return () => window.removeEventListener("scroll", onScroll);
  }, [showPending, scope]);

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
    if (scope) rootRef.current?.scrollIntoView({ block: "start" });
    else window.scrollTo({ top: 0 });
    setScrolled(false);
  }

  function filterVessel(id: string, name: string) {
    setVesselNames((n) => ({ ...n, [id]: name }));
    setFilters({ vessel: id });
  }

  // Names for a person or vessel in the URL that the pickers do not list.
  const personName = (() => {
    for (const i of items) {
      if (i.actorUserId === filters.person) return i.actorName;
      if (i.subjectUserId === filters.person) return i.subjectName;
    }
    return "";
  })();
  const vesselName = vesselNames[filters.vessel] ?? items.find((i) => i.vesselId === filters.vessel)?.vesselName ?? "";

  const now = new Date();
  const groups = groupByDay(items, now);
  const paused = !polling || scrolled;
  const DayHeading = heading ? "h3" : "h2";

  let pausedReason = "";
  if (pastRange) pausedReason = "viewing a past range";
  else if (oldestFirst) pausedReason = "showing the oldest first";

  const isPersonScope = scope?.kind === "person";
  const selectedPersonTab = isPersonScope ? activePersonLogbookTab(filters.categories) : null;
  const personTabRefs = useRef<(HTMLButtonElement | null)[]>([]);

  function onPersonTabKeyDown(e: KeyboardEvent<HTMLDivElement>) {
    const currentIdx = PERSON_LOGBOOK_TABS.findIndex((t) => t.key === (selectedPersonTab ?? "all"));
    let nextIdx = -1;
    if (e.key === "ArrowRight") nextIdx = (currentIdx + 1) % PERSON_LOGBOOK_TABS.length;
    else if (e.key === "ArrowLeft") nextIdx = (currentIdx - 1 + PERSON_LOGBOOK_TABS.length) % PERSON_LOGBOOK_TABS.length;
    else if (e.key === "Home") nextIdx = 0;
    else if (e.key === "End") nextIdx = PERSON_LOGBOOK_TABS.length - 1;
    if (nextIdx < 0) return;
    e.preventDefault();
    const nextTab = PERSON_LOGBOOK_TABS[nextIdx];
    setFilters({ categories: nextTab.categories });
    personTabRefs.current[nextIdx]?.focus();
  }

  return (
    <section ref={rootRef} aria-label={heading ? "Logbook" : undefined} className="tideline-type">
      <div className="mb-4 flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap items-center gap-3">
          {heading && (
            <h2 className={isPersonScope ? "text-base font-semibold text-tideline-abyss" : "text-lg font-semibold text-slate-800"}>
              Logbook
            </h2>
          )}
          <div role="status" aria-label="Feed status" aria-live="polite" className="text-sm">
            {loading ? (
              <span className={isPersonScope ? "text-tideline-muted" : "text-slate-400"}>Loading…</span>
            ) : paused ? (
              <span className={isPersonScope ? "text-tideline-slate" : "text-slate-600"}>
                Paused —{" "}
                {pausedReason ? (
                  pausedReason
                ) : (
                  <>
                    <span className="tideline-tabular">{pending.length}</span> new ·{" "}
                    <button type="button" className="font-medium underline" style={{ color: brand }} onClick={showNow}>
                      Show
                    </button>
                  </>
                )}
              </span>
            ) : (
              <span className="flex items-center gap-2 font-medium text-green-700">
                <span className="relative flex h-2.5 w-2.5" aria-hidden="true">
                  <span className="absolute inline-flex h-full w-full animate-ping rounded-full bg-green-500 opacity-75" />
                  <span className="relative inline-flex h-2.5 w-2.5 rounded-full bg-green-600" />
                </span>
                Live
              </span>
            )}
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {isPersonScope && (
            <div
              role="tablist"
              aria-label="Filter logbook"
              onKeyDown={onPersonTabKeyDown}
              className="inline-flex flex-wrap rounded-xl border border-tideline-line bg-tideline-paper p-0.5"
            >
              {PERSON_LOGBOOK_TABS.map((t, idx) => {
                const active = selectedPersonTab === t.key;
                const count = t.key === "all" ? undefined : counts[t.key];
                return (
                  <button
                    key={t.key}
                    ref={(el) => { personTabRefs.current[idx] = el; }}
                    type="button"
                    role="tab"
                    aria-selected={active}
                    tabIndex={active || (selectedPersonTab === null && t.key === "all") ? 0 : -1}
                    onClick={() => setFilters({ categories: t.categories })}
                    className={`inline-flex min-h-11 items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition-colors focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta sm:min-h-9 motion-reduce:transition-none ${
                      active ? "bg-tideline-abyss text-white" : "text-tideline-slate hover:text-tideline-abyss"
                    }`}
                  >
                    <span>{t.label}</span>
                    {count !== undefined && <span className="tideline-tabular opacity-80">{count}</span>}
                  </button>
                );
              })}
            </div>
          )}
          {scope && (scope.kind === "person" || scope.kind === "vessel" || scope.kind === "mooring" || scope.kind === "permit") && (
            <Button
              size="sm"
              variant="secondary"
              onClick={() => setShowScopedComposer((v) => !v)}
            >
              {showScopedComposer ? "Close composer" : "Log entry"}
            </Button>
          )}
        </div>
      </div>

      {showScopedComposer && scope && (scope.kind === "person" || scope.kind === "vessel" || scope.kind === "mooring" || scope.kind === "permit") && (
        <div className="mb-4">
          <LogEntryComposer
            fixedSubject={{
              kind: scope.kind,
              id: scope.id,
              label: scope.kind === "person" ? personName || undefined : scope.kind === "vessel" ? vesselName || undefined : undefined,
            }}
            onCreated={() => {
              setShowScopedComposer(false);
              setLocalRefresh((n) => n + 1);
            }}
            onCancel={() => setShowScopedComposer(false)}
          />
        </div>
      )}

      {before}
      <Card className="mb-4 p-4">
        <ActivityFilters
          scope={scope}
          showCategories={showCategories}
          showPeople={showPeople}
          filters={filters}
          onChange={setFilters}
          counts={counts}
          users={users}
          vessels={vessels}
          personName={personName}
          vesselName={vesselName}
          brand={brand}
        />
      </Card>

      <Card className="p-4">
        {!renderItems && !loading && items.length === 0 && <p className="text-sm text-slate-500">Nothing matches these filters.</p>}
        {renderItems ? renderItems(items, filters) : groups.map((g) => (
          <section key={`${g.key}-${g.items[0].id}`} aria-label={g.heading} className="mb-4 last:mb-0">
            <DayHeading className="mb-1 border-b pb-1 text-xs font-semibold uppercase tracking-wide text-slate-500">{g.heading}</DayHeading>
            <ul>
              {g.items.map((i) => (
                <ActivityRow
                  key={i.id}
                  item={i}
                  highlight={highlight.has(i.id)}
                  scope={scope}
                  mode="admin"
                  depthUnit={resolvedUnit}
                  onVessel={scope?.kind === "vessel" ? undefined : filterVessel}
                />
              ))}
            </ul>
          </section>
        ))}
        {nextBefore !== undefined && (
          <div className="mt-4 text-center">
            <Button variant="secondary" disabled={loadingOlder} onClick={() => void loadOlder()}>
              {loadingOlder ? "Loading…" : oldestFirst ? "Load more" : "Load older"}
            </Button>
          </div>
        )}
      </Card>
    </section>
  );
}
