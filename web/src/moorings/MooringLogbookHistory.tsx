import type { components } from "@harbor/core";
import type { DepthUnit } from "../lib/depthUnits";
import { ActivityRow } from "../activity/ActivityRow";
import { dayHeading, rangeBounds, timeOfDay, type ActivityItem, type Filters } from "../activity/feedState";
import { activityItemSubjects, SubjectPills } from "../activity/SubjectPills";
import { apiPath } from "../lib/appBase";
import { formatDay } from "../lib/format";
import { StateGlyph, type TidelineState } from "../tideline/StateGlyph";
import { localDay } from "../vessels/VesselTimeline";
import type { MooringInspection, MooringInspectionSummary } from "./InspectionForm";
import { MentionText } from "../ui/MentionText";

export interface InspectionSummaryDisplay {
  state: TidelineState;
  label: string;
  nextDueText: string;
}

const INSPECTION_RESULT_META: Readonly<
  Record<components["schemas"]["MooringInspectionResult"], { state: TidelineState; label: string }>
> = {
  pass: { state: "held", label: "Pass" },
  needs_work: { state: "asked_for", label: "Needs work" },
  fail: { state: "lapses_soon", label: "Fail" },
};

/**
 * Map a MooringInspectionSummary to a shape-first StateGlyph pill and tabular due date.
 */
export function inspectionSummaryDisplay(
  summary: MooringInspectionSummary,
): InspectionSummaryDisplay {
  const nextDueText = summary.nextDueAt ? formatDay(summary.nextDueAt.slice(0, 10)) : "—";

  switch (summary.status) {
    case "uninspected":
      return { state: "open", label: "Uninspected", nextDueText: "—" };
    case "fail":
      return { state: "lapses_soon", label: "Failed", nextDueText };
    case "needs_work":
      return { state: "asked_for", label: "Needs work", nextDueText };
    case "pass":
      return summary.overdue
        ? { state: "lapses_soon", label: "Overdue", nextDueText }
        : { state: "held", label: "Current", nextDueText };
  }
}

/**
 * Resolve an Authority-authorized inspection report download URL, or return null when denied.
 */
export function inspectionReportHref(
  reportDocumentId: string | null | undefined,
  options: { isTownAdmin: boolean; authorized?: boolean },
): string | null {
  if (!options.isTownAdmin || options.authorized === false) return null;
  const trimmed = reportDocumentId?.trim() ?? "";
  if (!trimmed || trimmed.includes("/") || trimmed.includes("..")) return null;
  return apiPath(`/admin/documents/${encodeURIComponent(trimmed)}`);
}

function stringField(detail: Record<string, unknown>, ...keys: string[]): string {
  for (const key of keys) {
    const val = detail[key];
    if (typeof val === "string" && val.trim()) return val.trim();
  }
  return "";
}

function isReportDeniedByActivity(activity?: ActivityItem): boolean {
  if (!activity) return false;
  const detail = (activity.detail ?? {}) as Record<string, unknown>;
  if (detail.reportAuthorized === false) return true;
  if (typeof detail.reportLink === "string" && detail.reportLink.trim() === "") return true;
  if (Array.isArray(activity.subjects)) {
    for (const subj of activity.subjects) {
      if ((subj.kind as string) === "document" && subj.link !== undefined && subj.link.trim() === "") {
        return true;
      }
    }
  }
  return false;
}

type MergedRow =
  | {
      kind: "inspection";
      key: string;
      at: string;
      inspection: MooringInspection;
      priorInspection?: MooringInspection;
      activity?: ActivityItem;
    }
  | {
      kind: "activity";
      key: string;
      at: string;
      activity: ActivityItem;
    };

export interface MooringLogbookHistoryProps {
  mooringId: string;
  inspections: readonly MooringInspection[];
  inspectionsStatus: "loading" | "ready" | "error";
  onRetryInspections?: () => void;
  activities: readonly ActivityItem[];
  filters: Filters;
  isTownAdmin: boolean;
  canCorrect: boolean;
  correctingId?: string | null;
  depthUnit?: DepthUnit;
  onCorrect: (inspection: MooringInspection) => void;
}

function matchesInspectionFilters(
  row: Extract<MergedRow, { kind: "inspection" }>,
  filters: Filters,
): boolean {
  if (filters.categories.length > 0 && !filters.categories.includes("setup")) {
    return false;
  }
  const bounds = rangeBounds(filters, new Date());
  const atMs = Date.parse(row.at);
  if (bounds.from && atMs < bounds.from.getTime()) return false;
  if (bounds.to && atMs > bounds.to.getTime()) return false;

  const q = filters.q.trim().toLocaleLowerCase();
  if (!q) return true;

  const resultLabel = INSPECTION_RESULT_META[row.inspection.result]?.label ?? row.inspection.result;
  const haystack = [
    row.inspection.inspectorName,
    row.inspection.notes,
    resultLabel,
    row.inspection.supersededAt ? "superseded" : "",
    row.priorInspection ? "correction" : "",
    row.activity?.summary ?? "",
    row.activity?.actorName ?? "",
  ]
    .filter(Boolean)
    .join(" ")
    .toLocaleLowerCase();

  return haystack.includes(q);
}

/**
 * Combines mooring inspection records (with supersession history and authorized report links)
 * and scoped Logbook activity entries under day headings.
 */
export function MooringLogbookHistory({
  mooringId,
  inspections,
  inspectionsStatus,
  onRetryInspections,
  activities,
  filters,
  isTownAdmin,
  canCorrect,
  correctingId,
  depthUnit = "ft",
  onCorrect,
}: MooringLogbookHistoryProps) {
  const inspectionsById = new Map<string, MooringInspection>();
  const supersedesMap = new Map<string, MooringInspection>();

  for (const insp of inspections) {
    inspectionsById.set(insp.id, insp);
    if (insp.supersededById) {
      supersedesMap.set(insp.supersededById, insp);
    }
  }

  const matchedActivityByInspectionId = new Map<string, ActivityItem>();
  const remainingActivities: ActivityItem[] = [];

  for (const item of activities) {
    const detail = (item.detail ?? {}) as Record<string, unknown>;
    const matchedId =
      item.kind === "mooring.inspection_recorded"
        ? stringField(detail, "inspection_id", "inspectionId")
        : item.kind === "mooring.inspection_corrected"
          ? stringField(detail, "new_inspection_id", "newInspectionId")
          : "";

    if (matchedId && inspectionsById.has(matchedId) && !matchedActivityByInspectionId.has(matchedId)) {
      matchedActivityByInspectionId.set(matchedId, item);
      continue;
    }
    remainingActivities.push(item);
  }

  const rows: MergedRow[] = [];

  for (const insp of inspections) {
    const row: Extract<MergedRow, { kind: "inspection" }> = {
      kind: "inspection",
      key: `inspection:${insp.id}`,
      at: insp.inspectedAt,
      inspection: insp,
      priorInspection: supersedesMap.get(insp.id),
      activity: matchedActivityByInspectionId.get(insp.id),
    };
    if (matchesInspectionFilters(row, filters)) {
      rows.push(row);
    }
  }

  for (const item of remainingActivities) {
    rows.push({
      kind: "activity",
      key: `activity:${item.id}`,
      at: item.occurredAt,
      activity: item,
    });
  }

  const oldestFirst = filters.order === "oldest";
  rows.sort((a, b) => {
    const cmp = Date.parse(a.at) - Date.parse(b.at);
    if (cmp !== 0) return oldestFirst ? cmp : -cmp;
    return a.key.localeCompare(b.key);
  });

  const now = new Date();
  const groups: Array<{ day: string; heading: string; rows: MergedRow[] }> = [];
  for (const row of rows) {
    const day = localDay(row.at);
    const last = groups.at(-1);
    if (last && last.day === day) {
      last.rows.push(row);
    } else {
      const parsed = new Date(row.at);
      const heading = Number.isNaN(parsed.getTime()) ? day : dayHeading(parsed, now);
      groups.push({ day, heading, rows: [row] });
    }
  }

  const mode = isTownAdmin ? "admin" : "personal";

  return (
    <div className="space-y-4">
      {inspectionsStatus === "error" && (
        <div
          role="alert"
          className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-red-300 bg-red-50 px-3.5 py-2.5 text-xs text-red-900"
        >
          <span>Inspection history could not be loaded.</span>
          {onRetryInspections && (
            <button
              type="button"
              onClick={onRetryInspections}
              className="inline-flex min-h-11 items-center justify-center rounded-lg border border-red-300 bg-white px-3 py-1 text-xs font-semibold text-red-900 hover:bg-red-100 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta sm:min-h-9"
            >
              Try again
            </button>
          )}
        </div>
      )}

      {groups.length === 0 ? (
        <p className="text-sm text-tideline-slate">Nothing matches these filters.</p>
      ) : (
        groups.map((group) => (
          <section
            key={`${group.day}-${group.rows[0].key}`}
            aria-label={group.heading}
            className="mb-4 last:mb-0"
          >
            <h3 className="mb-1 border-b border-tideline-line pb-1 text-xs font-semibold uppercase tracking-wide text-tideline-muted">
              {group.heading}
            </h3>
            <ul className="divide-y divide-tideline-line/60">
              {group.rows.map((row) => {
                if (row.kind === "activity") {
                  return (
                    <ActivityRow
                      key={row.key}
                      item={row.activity}
                      highlight={false}
                      scope={{ kind: "mooring", id: mooringId }}
                      mode={mode}
                      depthUnit={depthUnit}
                    />
                  );
                }

                const { inspection, priorInspection, activity } = row;
                const resultMeta = INSPECTION_RESULT_META[inspection.result] ?? {
                  state: "open" as TidelineState,
                  label: inspection.result,
                };
                const superseded = Boolean(inspection.supersededAt);
                const reportHref = inspectionReportHref(inspection.reportDocumentId, {
                  isTownAdmin,
                  authorized: !isReportDeniedByActivity(activity),
                });
                const subjects = activity ? activityItemSubjects(activity) : [];
                const isEditingThis = correctingId === inspection.id;

                return (
                  <li
                    key={row.key}
                    data-testid={`inspection-row-${inspection.id}`}
                    data-superseded={superseded ? "true" : "false"}
                    className={`flex flex-col gap-2 px-3 py-2.5 text-sm sm:flex-row sm:items-baseline sm:justify-between sm:gap-3 ${
                      superseded ? "bg-tideline-fog/60 text-tideline-slate" : "text-tideline-abyss"
                    }`}
                  >
                    <div className="flex min-w-0 flex-1 items-baseline gap-2.5 sm:gap-3">
                      <time
                        dateTime={inspection.inspectedAt}
                        className="w-16 shrink-0 tideline-tabular tabular-nums text-tideline-muted"
                      >
                        {timeOfDay(inspection.inspectedAt)}
                      </time>

                      <div className="min-w-0 flex-1 space-y-1">
                        <div className="flex flex-wrap items-center gap-2">
                          <StateGlyph
                            state={resultMeta.state}
                            label={resultMeta.label}
                            size="sm"
                          />
                          <span className={superseded ? "line-through opacity-80" : "font-medium"}>
                            {inspection.inspectorName}
                          </span>
                          {priorInspection && (
                            <span className="inline-flex items-center rounded-full border border-tideline-line bg-tideline-paper px-2 py-0.5 text-xs font-medium text-tideline-slate">
                              Correction
                            </span>
                          )}
                          {superseded && (
                            <span className="inline-flex items-center rounded-full border border-tideline-line bg-tideline-paper px-2 py-0.5 text-xs font-medium text-tideline-muted">
                              Superseded
                            </span>
                          )}
                        </div>

                        {priorInspection && (
                          <p className="text-xs text-tideline-slate">
                            Supersedes{" "}
                            <span className="tideline-tabular">
                              {formatDay(priorInspection.inspectedAt.slice(0, 10))}
                            </span>{" "}
                            ({INSPECTION_RESULT_META[priorInspection.result]?.label ?? priorInspection.result})
                          </p>
                        )}

                        {superseded && inspection.supersededAt && (
                          <p className="text-xs text-tideline-muted">
                            Superseded on{" "}
                            <time
                              dateTime={inspection.supersededAt}
                              className="tideline-tabular"
                            >
                              {formatDay(inspection.supersededAt.slice(0, 10))}
                            </time>
                          </p>
                        )}

                        {inspection.notes && (
                          <p className="text-xs leading-relaxed text-tideline-slate wrap-break-word">
                            <MentionText text={inspection.notes} />
                          </p>
                        )}

                        <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                          {reportHref && (
                            <a
                              href={reportHref}
                              target="_blank"
                              rel="noreferrer"
                              className="inline-flex min-h-11 items-center rounded-xs text-xs font-medium text-tideline-abyss underline decoration-tideline-line underline-offset-3 hover:text-tideline-magenta-hover hover:decoration-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta sm:min-h-0"
                            >
                              Open report
                            </a>
                          )}
                          {subjects.length > 0 && (
                            <SubjectPills
                              subjects={subjects}
                              mode={mode}
                              scope={{ kind: "mooring", id: mooringId }}
                            />
                          )}
                        </div>
                      </div>
                    </div>

                    {canCorrect && !superseded && (
                      <div className="shrink-0 pl-[74px] sm:pl-0">
                        <button
                          type="button"
                          disabled={isEditingThis}
                          onClick={() => onCorrect(inspection)}
                          className="inline-flex min-h-11 items-center justify-center rounded-lg border border-tideline-line bg-tideline-paper px-3 py-1.5 text-xs font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-50 sm:min-h-9 motion-reduce:transition-none"
                        >
                          {isEditingThis ? "Correcting…" : "Correct"}
                        </button>
                      </div>
                    )}
                  </li>
                );
              })}
            </ul>
          </section>
        ))
      )}
    </div>
  );
}
