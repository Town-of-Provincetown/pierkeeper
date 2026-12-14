import { useState } from "react";
import type { components } from "@harbor/core";
import { SubjectPills, type SubjectKind, type SubjectPill, type SubjectScope } from "../activity/SubjectPills";
import { DetailsCard } from "../tideline/DetailsLayout";
import { StateGlyph } from "../tideline/StateGlyph";
import { EmailStatusTimeline } from "./EmailStatusTimeline";
import { ThreadComposer } from "./ThreadComposer";
import { fmtDateTime } from "./format";

type ActivityEntry = components["schemas"]["ActivityEntry"];
export type RecordHistoryEntry = ActivityEntry & { subjects?: readonly SubjectPill[] };

// The admin's filters. "Emails" includes a message entry that an email delivered, because that
// email is its evidence of delivery.
type Filter = "all" | "messages" | "status" | "payments" | "emails";
const FILTERS: { key: Filter; label: string }[] = [
  { key: "all", label: "All" },
  { key: "messages", label: "Messages" },
  { key: "status", label: "Status" },
  { key: "payments", label: "Payments" },
  { key: "emails", label: "Emails" },
];

function matches(a: ActivityEntry, f: Filter): boolean {
  switch (f) {
    case "all":
      return true;
    case "messages":
      return a.kind === "message";
    case "status":
      return a.kind === "status" || a.kind === "audit";
    case "payments":
      return a.kind === "payment" || a.kind === "refund";
    case "emails":
      return a.kind === "email" || (a.kind === "message" && !!a.email);
  }
}

const DOT: Record<string, string> = {
  status: "bg-tideline-abyss",
  audit: "bg-tideline-magenta",
  payment: "bg-tideline-abyss",
  refund: "bg-tideline-magenta",
  email: "bg-tideline-slate",
};

// RecordHistory renders everything that happened to a permit record inside a Tideline
// DetailsCard: linked SubjectPills at the top, ThreadComposer above the chronological list
// (oldest first), and EmailStatusTimeline telemetry for staff.
export function RecordHistory({
  activity,
  mode,
  applicationId,
  viewerIsHolder,
  holderName,
  awaitingApplicant,
  scope,
  omitIds,
  subjects = [],
  onPosted,
}: {
  activity: RecordHistoryEntry[];
  mode: "personal" | "admin";
  applicationId?: string | null;
  viewerIsHolder: boolean;
  holderName?: string | null;
  awaitingApplicant: boolean;
  scope?: SubjectScope;
  omitIds?: Partial<Record<SubjectKind, readonly string[]>>;
  subjects?: readonly SubjectPill[];
  onPosted: () => void;
}) {
  const admin = mode === "admin";
  const [filter, setFilter] = useState<Filter>("all");
  const shown = activity.filter((a) => matches(a, filter));
  const canWrite = !!applicationId && (admin || viewerIsHolder);

  const filterBar = admin ? (
    <div className="flex flex-wrap gap-1.5" role="group" aria-label="Filter the history">
      {FILTERS.map((f) => (
        <button
          key={f.key}
          type="button"
          aria-pressed={filter === f.key}
          onClick={() => setFilter(f.key)}
          className={`inline-flex min-h-11 items-center rounded-full border px-3 py-1 text-xs font-medium transition-colors focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta sm:min-h-7 motion-reduce:transition-none ${
            filter === f.key
              ? "border-tideline-abyss bg-tideline-abyss text-white"
              : "border-tideline-line bg-tideline-paper text-tideline-slate hover:bg-tideline-fog hover:text-tideline-abyss"
          }`}
        >
          {f.label}
        </button>
      ))}
    </div>
  ) : undefined;

  return (
    <DetailsCard title="History" headingId="history-heading" action={filterBar} className="space-y-4">
      <SubjectPills subjects={subjects} mode={mode} scope={scope} omitIds={omitIds} />

      {canWrite && applicationId && (
        <div className="space-y-2">
          {!admin && awaitingApplicant && (
            <div className="flex flex-wrap items-center gap-2 rounded-lg border border-tideline-magenta/30 bg-[#FBF0F6] px-3 py-2 text-xs font-medium text-tideline-magenta-hover">
              <StateGlyph state="asked_for" label="Reply requested" size="sm" />
              <span>The harbormaster asked for more information. Reply below.</span>
            </div>
          )}
          <ThreadComposer
            mode={mode}
            applicationId={applicationId}
            emphasize={!admin && awaitingApplicant}
            onPosted={onPosted}
          />
        </div>
      )}

      {shown.length === 0 ? (
        <p className="text-sm text-tideline-slate">
          {activity.length === 0 ? "No activity yet." : "Nothing of this kind yet."}
        </p>
      ) : (
        <ol aria-label="History" className="space-y-3">
          {shown.map((a, i) =>
            a.kind === "message" ? (
              <MessageItem
                key={i}
                a={a}
                admin={admin}
                mode={mode}
                viewerIsHolder={viewerIsHolder}
                holderName={holderName}
                scope={scope}
                omitIds={omitIds}
              />
            ) : (
              <EventItem
                key={i}
                a={a}
                mode={mode}
                viewerIsHolder={viewerIsHolder}
                holderName={holderName}
                scope={scope}
                omitIds={omitIds}
              />
            ),
          )}
        </ol>
      )}
    </DetailsCard>
  );
}

function MessageItem({
  a,
  admin,
  mode,
  viewerIsHolder,
  holderName,
  scope,
  omitIds,
}: {
  a: RecordHistoryEntry;
  admin: boolean;
  mode: "personal" | "admin";
  viewerIsHolder: boolean;
  holderName?: string | null;
  scope?: SubjectScope;
  omitIds?: Partial<Record<SubjectKind, readonly string[]>>;
}) {
  const fromHM = a.actorKind === "harbormaster";
  return (
    <li className="flex gap-3">
      <span
        className={`mt-1 flex h-6 w-6 shrink-0 items-center justify-center rounded-full border text-[11px] font-semibold ${
          fromHM
            ? "border-tideline-line bg-tideline-shoal/50 text-tideline-abyss"
            : "border-tideline-line bg-tideline-fog text-tideline-slate"
        }`}
        aria-hidden="true"
      >
        {fromHM ? "HM" : "A"}
      </span>
      <div className="min-w-0 flex-1 space-y-1.5">
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-tideline-muted">
          <span className="font-semibold text-tideline-abyss">{actorLabel(a, viewerIsHolder, holderName)}</span>
          <span aria-hidden="true">·</span>
          <time dateTime={a.at} className="tideline-tabular">
            {fmtDateTime(a.at)}
          </time>
        </div>
        <div
          className={`whitespace-pre-wrap rounded-xl border px-3.5 py-2.5 text-sm text-tideline-abyss wrap-anywhere ${
            fromHM ? "border-tideline-line bg-tideline-deep" : "border-tideline-line bg-tideline-paper"
          }`}
        >
          {a.body}
        </div>
        {a.subjects && a.subjects.length > 0 && (
          <SubjectPills subjects={a.subjects} mode={mode} scope={scope} omitIds={omitIds} />
        )}
        {admin && a.email && (
          <div className="max-w-xs">
            <EmailStatusTimeline rec={a.email} />
          </div>
        )}
      </div>
    </li>
  );
}

function EventItem({
  a,
  mode,
  viewerIsHolder,
  holderName,
  scope,
  omitIds,
}: {
  a: RecordHistoryEntry;
  mode: "personal" | "admin";
  viewerIsHolder: boolean;
  holderName?: string | null;
  scope?: SubjectScope;
  omitIds?: Partial<Record<SubjectKind, readonly string[]>>;
}) {
  return (
    <li className="flex gap-3 rounded-xl border border-tideline-line bg-tideline-paper px-3.5 py-2.5">
      <span className="flex h-5 w-6 shrink-0 items-center justify-center" aria-hidden="true">
        <span className={`h-2.5 w-2.5 rounded-full ${DOT[a.kind] ?? "bg-tideline-muted"}`} />
      </span>
      <div className="min-w-0 flex-1 space-y-1">
        <div className="text-sm font-medium text-tideline-abyss wrap-anywhere">{a.summary}</div>
        {a.email ? (
          <div className="max-w-xs space-y-0.5">
            <div className="text-xs text-tideline-slate wrap-anywhere">Sent to {a.email.recipientEmail}</div>
            <EmailStatusTimeline rec={a.email} />
          </div>
        ) : (
          a.detail && <div className="text-xs text-tideline-slate wrap-anywhere">{a.detail}</div>
        )}
        {a.subjects && a.subjects.length > 0 && (
          <SubjectPills subjects={a.subjects} mode={mode} scope={scope} omitIds={omitIds} />
        )}
        <div className="text-xs text-tideline-muted">
          {actorLabel(a, viewerIsHolder, holderName)} ·{" "}
          <time dateTime={a.at} className="tideline-tabular">
            {fmtDateTime(a.at)}
          </time>
        </div>
      </div>
    </li>
  );
}

function actorLabel(a: ActivityEntry, viewerIsHolder: boolean, holderName?: string | null): string {
  if (a.actorKind === "applicant") {
    if (viewerIsHolder) return "You";
    return a.actorName || holderName || "Applicant";
  }
  if (a.actorKind === "harbormaster") return a.actorName ? `Harbormaster · ${a.actorName}` : "Harbormaster";
  return "System";
}
