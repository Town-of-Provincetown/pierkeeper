import { useRef, useState } from "react";
import { LogEntryComposer } from "../incidents/LogEntryComposer";
import { depthUnitOf } from "../lib/depthUnits";
import { useMapData } from "../map/useMapData";
import { Button } from "../ui/Button";
import { ActivityRow } from "./ActivityRow";
import { AddToIncidentDialog, CorrectDialog, EditEntryDialog, ShareDialog, type TextCheck } from "./EntryDialogs";
import { pickedEntries } from "./entryActions";
import { FeedStatus } from "./FeedStatus";
import { byEventTime, foldRoutine, groupByDay, timeOfDay, type ActivityItem, type Filters } from "./feedState";
import { StaffEntry } from "./StaffEntry";
import { TimelineFilters } from "./TimelineFilters";
import { useActivityFeed } from "./useActivityFeed";

type Task = "correct" | "share" | "incident";

const TOOL =
  "min-h-11 rounded-lg px-3 text-sm font-medium focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-white sm:min-h-9";

/** The Logbook page: the entry box, the filters, and one timeline of all activity. */
export function LogbookTimeline({ filters, onFiltersChange }: { filters: Filters; onFiltersChange: (next: Filters) => void }) {
  const rootRef = useRef<HTMLDivElement>(null);
  const feed = useActivityFeed({ filters, embedded: false, rootRef });
  const { data: mapData } = useMapData();
  const depthUnit = depthUnitOf(mapData?.settings.depthUnit);
  const [picked, setPicked] = useState<ReadonlyMap<number, ActivityItem>>(new Map());
  const [task, setTask] = useState<Task | null>(null);
  const [textCheck, setTextCheck] = useState<TextCheck>("reading");
  const checks = useRef(0);
  const [editing, setEditing] = useState<ActivityItem | null>(null);
  const [opened, setOpened] = useState<ReadonlySet<number>>(new Set());
  const [vesselNames, setVesselNames] = useState<Record<string, string>>({});
  const { items } = feed;

  const change = (patch: Partial<Filters>) => onFiltersChange({ ...filters, ...patch });
  const selection = pickedEntries(picked, items, feed.newest);
  const outOfView = selection.filter((s) => !items.some((i) => i.id === s.rowId)).length;
  const clear = () => setPicked(new Map());

  function pick(item: ActivityItem, on: boolean) {
    setPicked((cur) => {
      const next = new Map(cur);
      if (on) next.set(item.id, item);
      else next.delete(item.id);
      return next;
    });
  }

  // Routine rows fold only on the open page. A search or a filter shows each row it finds.
  const fold = !filters.q.trim() && filters.categories.length === 0 && !filters.person && !filters.vessel && !filters.mooring && !filters.permit;
  const days = groupByDay(byEventTime(items, filters.order), new Date());

  const personName = items.flatMap((i) => [
    { id: i.actorUserId, name: i.actorName }, { id: i.subjectUserId, name: i.subjectName },
  ]).find((p) => p.id === filters.person)?.name ?? "";
  const vesselName = vesselNames[filters.vessel] ?? items.find((i) => i.vesselId === filters.vessel)?.vesselName ?? "";

  const row = (item: ActivityItem) => item.entry ? (
    <StaffEntry key={item.id} rowId={item.id} entry={item.entry} author={item.actorName || item.entry.authorName}
      highlight={feed.highlight.has(item.id)} picked={picked.has(item.id)}
      onPick={(on) => pick(item, on)} onEdit={() => setEditing(item)} />
  ) : (
    <ActivityRow key={item.id} item={item} compact highlight={feed.highlight.has(item.id)} depthUnit={depthUnit}
      onVessel={(id, name) => {
        setVesselNames((n) => ({ ...n, [id]: name }));
        change({ vessel: id });
      }} />
  );

  // Another person can change a ticked entry, and a paused page does not hear of it. Read the
  // changes before a person acts on the entry.
  function start(next: Task) {
    setTask(next);
    void checkTicked();
  }

  async function checkTicked() {
    const check = ++checks.current;
    setTextCheck("reading");
    const read = await feed.refresh().catch(() => false);
    if (check === checks.current) setTextCheck(read ? "newest" : "failed");
  }

  function finish() {
    setTask(null);
    clear();
    void feed.refresh();
  }

  return (
    <div ref={rootRef} className="tideline-type space-y-3">
      {/* The person scrolls down to press Log it. Go back up, so that the new entry shows at once. */}
      <LogEntryComposer onCreated={() => { feed.showNow(); void feed.refresh(); }} />
      <TimelineFilters filters={filters} counts={feed.counts} personName={personName} vesselName={vesselName} onChange={change} />

      <div className="sticky top-0 z-20">
        {selection.length > 0 ? (
          <div role="toolbar" aria-label="Actions for the ticked entries" className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1 rounded-xl bg-tideline-abyss px-3 py-1.5 text-sm text-white">
            <div className="flex items-center gap-2">
              <span role="status">
                <b className="tideline-tabular">{selection.length}</b> selected{outOfView > 0 ? `, ${outOfView} not in view` : ""}
              </span>
              <button type="button" className={`${TOOL} underline`} onClick={clear}>Clear</button>
            </div>
            <div className="ml-auto flex flex-wrap items-center justify-end gap-1.5">
              {selection.length === 1 && (
                <button type="button" className={`${TOOL} border border-white/40`} onClick={() => start("correct")}>Correct</button>
              )}
              <button type="button" className={`${TOOL} border border-white/40`} onClick={() => start("share")}>Share</button>
              <button type="button" className={`${TOOL} bg-tideline-magenta hover:bg-tideline-magenta-hover`} onClick={() => start("incident")}>Add to incident</button>
            </div>
          </div>
        ) : (
          <div className="flex min-h-9 flex-wrap items-center justify-between gap-x-3 text-sm text-tideline-slate">
            <span className="hidden sm:inline">Tick an entry to correct it, share it or add it to an incident.</span>
            <FeedStatus feed={feed} />
          </div>
        )}
        {feed.scrolled && feed.pending.length > 0 && (
          <div className="pointer-events-none absolute inset-x-0 top-full mt-2 flex justify-center">
            <button type="button" onClick={feed.showNow}
              className="pointer-events-auto min-h-11 rounded-full border border-tideline-line bg-tideline-paper px-4 text-sm font-semibold text-tideline-abyss shadow-lg focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta">
              {feed.pending.length === 1 ? "1 new entry" : `${feed.pending.length} new entries`}
            </button>
          </div>
        )}
      </div>

      {!feed.loading && items.length === 0 && (
        <p className="py-6 text-sm text-tideline-slate">Nothing in the log matches. Try a different search or choose Everything.</p>
      )}
      {days.map((day) => (
        <section key={`${day.key}-${day.items[0].id}`} aria-label={day.heading}>
          <h2 className="border-b border-tideline-line pb-1 text-sm font-semibold text-tideline-abyss">{day.heading}</h2>
          <ul>
            {(fold ? foldRoutine(day.items) : day.items.map((item) => ({ kind: "row" as const, item }))).map((block) => {
              if (block.kind === "row") return row(block.item);
              // New rows join a run at its top, so any row of the run keeps it open.
              const open = block.items.some((i) => opened.has(i.id));
              return (
                <li key={`routine-${block.items.at(-1)!.id}`}>
                  <button type="button" aria-expanded={open}
                    onClick={() => setOpened((cur) => {
                      const next = new Set(cur);
                      for (const i of block.items) { if (open) next.delete(i.id); else next.add(i.id); }
                      return next;
                    })}
                    className="flex min-h-11 w-full items-center gap-2.5 rounded-lg px-3 text-left text-sm text-tideline-slate hover:bg-tideline-paper focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-tideline-magenta sm:gap-3">
                    <span className="tideline-tabular w-16 shrink-0">{timeOfDay(block.items[0].occurredAt)}</span>
                    <span className="flex-1">{block.items.length} routine events</span>
                    <span className="font-medium underline">{open ? "Hide" : "Show"}</span>
                  </button>
                  {open && <ul className="border-l-2 border-tideline-line">{block.items.map(row)}</ul>}
                </li>
              );
            })}
          </ul>
        </section>
      ))}
      {feed.hasOlder && (
        <div className="text-center">
          <Button variant="secondary" disabled={feed.loadingOlder} onClick={() => void feed.loadOlder()}>
            {feed.loadingOlder ? "Loading…" : filters.order === "oldest" ? "Load more" : "Load older"}
          </Button>
        </div>
      )}

      {task === "correct" && selection.length === 1 && (
        <CorrectDialog entry={selection[0].entry} onClose={() => setTask(null)} onConflict={() => void feed.refresh()} onDone={finish} />
      )}
      {task === "share" && selection.length > 0 && (
        <ShareDialog entries={selection} check={textCheck} onCheck={() => void checkTicked()} onClose={() => setTask(null)} />
      )}
      {task === "incident" && selection.length > 0 && <AddToIncidentDialog entries={selection} onClose={() => setTask(null)} onDone={finish} />}
      {editing?.entry && <EditEntryDialog entry={editing.entry} onClose={() => setEditing(null)} onChanged={() => void feed.refresh()} />}
    </div>
  );
}
