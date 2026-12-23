import { useEffect, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { useBrand } from "../auth/ui";
import { depthUnitOf, type DepthUnit } from "../lib/depthUnits";
import { useMapData } from "../map/useMapData";
import { Card } from "../ui/Card";
import { Button } from "../ui/Button";
import { ActivityFilters, type VesselChoice } from "./ActivityFilters";
import { ActivityRow } from "./ActivityRow";
import { LogEntryComposer } from "../incidents/LogEntryComposer";
import { FeedStatus } from "./FeedStatus";
import { useActivityFeed } from "./useActivityFeed";
import {
  applyScope, groupByDay, DEFAULT_FILTERS, type ActivityItem, type Category, type Filters, type LogbookScope,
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

type LogbookProps = {
  /** Detail pages lock every read to this record. Only admin pages may render a Logbook. */
  scope: LogbookScope;
  before?: ReactNode;
  renderItems?: (items: ActivityItem[], filters: Filters) => ReactNode;
  refreshKey?: number;
  showCategories?: boolean;
  showPeople?: boolean;
  depthUnit?: DepthUnit;
};

// The feed of one record. The Logbook page (LogbookTimeline) uses the same rows, polling and paging.
export function Logbook({ scope, before, renderItems, refreshKey, showCategories = true, showPeople = true, depthUnit }: LogbookProps) {
  const brand = useBrand();
  const { data: mapData } = useMapData();
  const resolvedUnit = depthUnit ?? depthUnitOf(mapData?.settings.depthUnit);
  const rootRef = useRef<HTMLElement>(null);
  const [localFilters, setLocalFilters] = useState<Filters>(DEFAULT_FILTERS);
  const filters = applyScope(localFilters, scope);
  const feed = useActivityFeed({ filters, embedded: true, refreshKey, rootRef });
  const { items, counts, loading, highlight, loadingOlder, loadOlder } = feed;

  const [users, setUsers] = useState<AdminUser[]>([]);
  const [vessels, setVessels] = useState<VesselChoice[] | null>(null);
  const [vesselNames, setVesselNames] = useState<Record<string, string>>({});
  const [showScopedComposer, setShowScopedComposer] = useState(false);

  const setFilters = (patch: Partial<Filters>) => {
    setLocalFilters(applyScope({ ...filters, ...patch }, scope));
  };

  // A locked picker needs no directory request.
  useEffect(() => {
    if (scope.kind !== "person" && showPeople) {
      void api.GET("/admin/users", { params: { query: { role: "all" } } }).then(({ data }) => setUsers(data ?? []));
    }
  }, [scope.kind, showPeople]);

  // A person's Logbook offers only that person's vessels, past stories included (#826).
  const scopedPerson = scope.kind === "person" ? scope.id : undefined;
  useEffect(() => {
    if (scope.kind === "vessel") return;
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
  }, [scope.kind, scopedPerson]);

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

  const isPersonScope = scope.kind === "person";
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
    <section ref={rootRef} aria-label="Logbook" className="tideline-type">
      <div className="mb-4 flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap items-center gap-3">
          <h2 className={isPersonScope ? "text-base font-semibold text-tideline-abyss" : "text-lg font-semibold text-slate-800"}>
            Logbook
          </h2>
          <FeedStatus feed={feed} />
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
          <Button size="sm" variant="secondary" onClick={() => setShowScopedComposer((v) => !v)}>
            {showScopedComposer ? "Close composer" : "Log entry"}
          </Button>
        </div>
      </div>

      {showScopedComposer && (
        <div className="mb-4">
          <LogEntryComposer
            fixedSubject={{
              kind: scope.kind,
              id: scope.id,
              label: scope.kind === "person" ? personName || undefined : scope.kind === "vessel" ? vesselName || undefined : undefined,
            }}
            onCreated={() => {
              setShowScopedComposer(false);
              void feed.refresh();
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
            <h3 className="mb-1 border-b pb-1 text-xs font-semibold uppercase tracking-wide text-slate-500">{g.heading}</h3>
            <ul>
              {g.items.map((i) => (
                <ActivityRow
                  key={i.id}
                  item={i}
                  highlight={highlight.has(i.id)}
                  scope={scope}
                  mode="admin"
                  depthUnit={resolvedUnit}
                  onVessel={scope.kind === "vessel" ? undefined : filterVessel}
                />
              ))}
            </ul>
          </section>
        ))}
        {feed.hasOlder && (
          <div className="mt-4 text-center">
            <Button variant="secondary" disabled={loadingOlder} onClick={() => void loadOlder()}>
              {loadingOlder ? "Loading…" : filters.order === "oldest" ? "Load more" : "Load older"}
            </Button>
          </div>
        )}
      </Card>
    </section>
  );
}
