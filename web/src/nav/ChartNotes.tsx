import { useMapData } from "../map/useMapData";
import { useConsoleChartView } from "./chartRecords";

/**
 * Says what the chart leaves out of the list: the records on other pages, the records past the limit,
 * and the records with no location. The compact list and a List Page in a side panel both show it.
 */
export function ChartNotes() {
  const { data } = useMapData();
  const view = useConsoleChartView(null, data);
  if (view?.mode !== "list") return null;
  const { set, records } = view;
  const { noun } = set;
  const missing = records.filter((r) => r.geometries.length === 0).length + (set.withoutLocation ?? 0);
  const notes = [
    set.total !== undefined &&
      `The chart shows ${records.length} of ${set.total} ${noun.many}. Use the filters of the list to show fewer.`,
    set.matching !== undefined &&
      set.matching > records.length &&
      `The chart shows one page of the list: ${records.length} of ${set.matching} ${noun.many}.`,
    missing > 0 &&
      `${missing} ${missing === 1 ? `${noun.one} in the list has` : `${noun.many} in the list have`} no location on the chart.`,
  ].filter((note): note is string => Boolean(note));
  return (
    <>
      {notes.map((note) => (
        <p key={note} className="px-1 text-xs text-tideline-slate">
          {note}
        </p>
      ))}
    </>
  );
}

/** Says why the records did not load on the chart, and tries again. */
export function ChartProblem() {
  const { data } = useMapData();
  const view = useConsoleChartView(null, data);
  const problem = view?.mode === "list" ? view.set.problem : undefined;
  if (!problem) return null;
  return (
    <div role="alert" className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-rose-200 bg-rose-50 px-3 py-2 text-sm text-rose-900">
      <span>{problem.message}</span>
      <button type="button" onClick={problem.retry} className="min-h-9 rounded-lg border border-rose-300 bg-tideline-paper px-3 py-1 font-medium hover:bg-rose-100">
        Try again
      </button>
    </div>
  );
}
