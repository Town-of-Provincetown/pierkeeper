import { Link } from "react-router";
import { formatOffsetDistance, type DepthUnit } from "../lib/depthUnits";
import { StateGlyph } from "../tideline/StateGlyph";
import { categoryInfo, sentenceParts, timeOfDay, type ActivityItem } from "./feedState";
import { StaffEntry } from "./StaffEntry";
import { activityItemSubjects, SubjectPills, type SubjectScope, type ViewerMode } from "./SubjectPills";

const FOCUS_RING =
  "rounded-xs focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta";

function authorizeOpenLink(rawLink: string, mode: ViewerMode): string | null {
  const trimmed = rawLink.trim();
  if (!trimmed || !trimmed.startsWith("/") || trimmed.startsWith("//") || trimmed.includes("://")) {
    return null;
  }
  if (mode === "admin") {
    const normalized = trimmed.startsWith("/admin/") ? `/console/${trimmed.slice("/admin/".length)}` : trimmed;
    return normalized.startsWith("/console/") ? normalized : null;
  }
  if (trimmed.startsWith("/console/") || trimmed.startsWith("/admin/")) return null;
  if (
    trimmed.startsWith("/account") ||
    trimmed.startsWith("/vessels/") ||
    trimmed.startsWith("/permits/") ||
    trimmed.startsWith("/invoices/")
  ) {
    return trimmed;
  }
  return null;
}

// One row of the feed. A major row is a full sentence; a minor row (sign-ins, email
// delivery, automatic actions) uses muted text and stays compact.
// Names in the sentence link to the person in admin mode; the vessel name sets the vessel filter.
export function ActivityRow({
  item,
  highlight,
  scope,
  mode = "admin",
  depthUnit = "ft",
  compact = false,
  onVessel,
}: {
  item: ActivityItem;
  highlight: boolean;
  scope?: SubjectScope;
  mode?: ViewerMode;
  depthUnit?: DepthUnit;
  /** The Logbook page: an icon in place of the category name, and no links under the sentence. */
  compact?: boolean;
  onVessel?: (id: string, name: string) => void;
}) {
  // A staff entry shows in full everywhere. The feed is only for admins, so a resident never has one.
  if (item.entry) {
    return <StaffEntry rowId={item.id} entry={item.entry} author={item.actorName || item.entry.authorName} highlight={highlight} scope={scope} />;
  }
  const cat = categoryInfo(item.category);
  const minor = item.prominence === "minor";
  const detail = (item.detail ?? {}) as Record<string, unknown>;
  const impersonatorName = typeof detail.impersonatorName === "string" ? detail.impersonatorName : "";
  const impersonatedName = typeof detail.impersonatedName === "string" ? detail.impersonatedName : "";
  const impersonatedUserId = typeof detail.impersonatedUserId === "string" ? detail.impersonatedUserId : "";
  const summaryText =
    impersonatorName && impersonatedName && !item.summary.includes(" on behalf of ")
      ? `${impersonatorName} on behalf of ${impersonatedName}: ${item.summary}`
      : item.summary;
  const parts = sentenceParts(summaryText, [
    { text: item.actorName || impersonatorName, ref: "actor" },
    { text: item.subjectName, ref: "subject" },
    ...(impersonatedName && impersonatedUserId && impersonatedUserId !== item.subjectUserId
      ? [{ text: impersonatedName, ref: "impersonated" as const }]
      : []),
    { text: item.vesselName, ref: "vessel" },
  ]);

  const canLinkPerson = (id?: string) =>
    mode === "admin" && !!id && !(scope?.kind === "person" && scope.id === id);

  function part(p: (typeof parts)[number], i: number) {
    if (p.ref === "actor" && canLinkPerson(item.actorUserId)) {
      return (
        <Link key={i} to={`/console/users/${item.actorUserId}`} className={`font-medium hover:underline ${FOCUS_RING}`}>
          {p.text}
        </Link>
      );
    }
    if (p.ref === "subject" && canLinkPerson(item.subjectUserId)) {
      return (
        <Link key={i} to={`/console/users/${item.subjectUserId}`} className={`font-medium hover:underline ${FOCUS_RING}`}>
          {p.text}
        </Link>
      );
    }
    if (p.ref === "impersonated" && canLinkPerson(impersonatedUserId)) {
      return (
        <Link key={i} to={`/console/users/${impersonatedUserId}`} className={`font-medium hover:underline ${FOCUS_RING}`}>
          {p.text}
        </Link>
      );
    }
    if (p.ref === "vessel" && item.vesselId && onVessel && !(scope?.kind === "vessel" && scope.id === item.vesselId)) {
      const id = item.vesselId;
      return (
        <button
          key={i}
          type="button"
          className={`font-medium underline decoration-dotted hover:decoration-solid ${FOCUS_RING}`}
          title={`Show only ${p.text}`}
          onClick={() => onVessel(id, p.text)}
        >
          {p.text}
        </button>
      );
    }
    return <span key={i}>{p.text}</span>;
  }

  const openHref = item.link ? authorizeOpenLink(item.link, mode) : null;
  const subjects = activityItemSubjects(item);
  const rawDistanceM =
    item.kind === "mooring.position_checked"
      ? typeof detail.distance_m === "number"
        ? detail.distance_m
        : typeof detail.distanceM === "number"
          ? detail.distanceM
          : null
      : null;
  const rawToleranceM =
    item.kind === "mooring.position_checked"
      ? typeof detail.tolerance_m === "number"
        ? detail.tolerance_m
        : typeof detail.toleranceM === "number"
          ? detail.toleranceM
          : null
      : null;
  const positionOff =
    item.kind === "mooring.position_checked"
      ? typeof detail.off_position === "boolean"
        ? detail.off_position
        : typeof detail.offPosition === "boolean"
          ? detail.offPosition
          : null
      : null;

  return (
    <li
      data-testid={`activity-${item.id}`}
      data-prominence={item.prominence}
      data-highlight={highlight ? "true" : undefined}
      className={`flex items-baseline gap-2.5 sm:gap-3 rounded-lg px-3 text-sm transition-colors duration-700 ${
        minor ? "py-1 text-slate-500" : "py-2 text-slate-800"
      } ${highlight ? "bg-amber-100" : ""}`}
    >
      <time dateTime={item.occurredAt} className={`w-16 shrink-0 tideline-tabular tabular-nums ${minor ? "" : "text-slate-500"}`}>
        {timeOfDay(item.occurredAt)}
      </time>
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-baseline gap-x-2 gap-y-1">
          <span
            data-category-badge={item.category}
            title={compact ? cat.label : undefined}
            className={`inline-flex shrink-0 items-center gap-1 text-xs font-medium text-tideline-slate ${compact ? "w-4 justify-center" : "rounded-full border border-tideline-line bg-tideline-paper px-2 py-0.5"} ${minor ? "opacity-75" : ""}`}
          >
            <span aria-hidden="true" style={{ color: cat.color }}>
              {cat.icon}
            </span>
            <span className={compact ? "sr-only" : undefined}>{cat.label}</span>
          </span>
          <span className={`min-w-0 flex-1 wrap-break-word ${minor ? "truncate whitespace-nowrap" : ""}`}>
            {parts.map(part)}
          </span>
        </div>
        {rawDistanceM !== null && Number.isFinite(rawDistanceM) && (
          <div
            data-position-check-entry="true"
            className="mt-1 flex flex-wrap items-center gap-x-2.5 gap-y-1 text-xs text-tideline-slate"
          >
            {positionOff !== null && (
              <StateGlyph
                state={positionOff ? "lapses_soon" : "held"}
                label={positionOff ? "Off position" : "On position"}
                size="sm"
              />
            )}
            <span>
              Observed distance:{" "}
              <span className="tideline-tabular font-medium text-tideline-abyss">
                {formatOffsetDistance(rawDistanceM, depthUnit)}
              </span>
              {rawToleranceM !== null && Number.isFinite(rawToleranceM) && (
                <>
                  {" · Tolerance: "}
                  <span className="tideline-tabular text-tideline-slate">
                    {formatOffsetDistance(rawToleranceM, depthUnit)}
                  </span>
                </>
              )}
            </span>
          </div>
        )}
        {!compact && <SubjectPills subjects={subjects} mode={mode} scope={scope} className="mt-1.5" />}
      </div>
      {openHref && (
        <Link
          to={openHref}
          className={`shrink-0 hover:underline ${FOCUS_RING} ${minor ? "" : "text-slate-500"}`}
          aria-label={`Open: ${item.summary}`}
        >
          Open
        </Link>
      )}
    </li>
  );
}
