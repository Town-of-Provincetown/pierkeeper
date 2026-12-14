import { useState } from "react";
import type { components } from "@harbor/core";
import { fmtDateTime } from "./format";

type EmailRecord = components["schemas"]["EmailRecord"];

// Per-stage Tideline styles for the email timeline (full classnames so Tailwind keeps them).
const TL_COLORS: Record<string, { dot: string; line: string; text: string }> = {
  sent: { dot: "bg-tideline-slate", line: "bg-tideline-line", text: "text-tideline-slate" },
  delivered: { dot: "bg-tideline-abyss", line: "bg-tideline-line", text: "text-tideline-abyss" },
  opened: { dot: "bg-tideline-abyss", line: "bg-tideline-line", text: "text-tideline-abyss" },
  clicked: { dot: "bg-tideline-abyss", line: "bg-tideline-line", text: "text-tideline-abyss" },
  bounced: { dot: "bg-tideline-magenta", line: "bg-tideline-magenta/40", text: "text-tideline-magenta-hover" },
};
const TL_PENDING = {
  dot: "bg-tideline-fog ring-1 ring-tideline-line",
  line: "bg-tideline-line",
  text: "text-tideline-muted",
};

// EmailStatusTimeline renders one sent email's lifecycle as a vertical dots-and-line timeline:
// Sent → Delivered → Opened → Clicked (or Sent → Bounced). Stages that have happened are colored +
// dated; pending stages are muted, so the harbormaster reads delivery at a glance. HM-only (this is
// delivery telemetry). Compact enough to sit beside a message on desktop and stack below on mobile.
export function EmailStatusTimeline({ rec }: { rec: EmailRecord }) {
  const [open, setOpen] = useState(false);
  const clickedUrl = rec.events?.find((e) => e.type === "clicked" && e.clickedUrl)?.clickedUrl;
  type Stage = { key: string; label: string; at?: string | null; sub?: string | null; done: boolean };
  const stages: Stage[] = rec.bouncedAt
    ? [
        { key: "sent", label: "Sent", at: rec.createdAt, done: true },
        { key: "bounced", label: "Bounced", at: rec.bouncedAt, done: true },
      ]
    : [
        { key: "sent", label: "Sent", at: rec.createdAt, done: true },
        { key: "delivered", label: "Delivered", at: rec.deliveredAt, done: !!rec.deliveredAt },
        { key: "opened", label: rec.openCount > 1 ? `Opened ×${rec.openCount}` : "Opened", at: rec.lastOpenedAt, done: rec.openCount > 0 },
        { key: "clicked", label: rec.clickCount > 1 ? `Clicked ×${rec.clickCount}` : "Clicked", at: rec.lastClickedAt, sub: clickedUrl, done: rec.clickCount > 0 },
      ];
  const furthest = [...stages].reverse().find((s) => s.done) ?? stages[0];
  const fStyle = TL_COLORS[furthest.key] ?? TL_COLORS.sent;

  return (
    <div className="text-xs">
      <button
        type="button"
        onClick={() => setOpen((o) => !o)}
        aria-expanded={open}
        className="-mx-1 flex min-h-11 w-full items-center gap-1.5 rounded-md px-1 py-1 text-left transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta sm:min-h-7 sm:py-0.5 motion-reduce:transition-none"
      >
        <svg
          viewBox="0 0 16 16"
          className={`h-3 w-3 shrink-0 text-tideline-muted transition-transform motion-reduce:transition-none ${open ? "rotate-90" : ""}`}
          fill="currentColor"
          aria-hidden="true"
        >
          <path d="M6 4l4 4-4 4V4z" />
        </svg>
        <span className={`font-medium ${fStyle.text}`}>{furthest.label}</span>
        {furthest.at && <span className="tideline-tabular text-tideline-muted">{fmtDateTime(furthest.at)}</span>}
      </button>
      {open && (
        <ol className="mt-2">
          {stages.map((s, i) => {
            const style = s.done ? TL_COLORS[s.key] ?? TL_COLORS.sent : TL_PENDING;
            const last = i === stages.length - 1;
            const next = stages[i + 1];
            const lineCls = !last ? (next.done ? (TL_COLORS[next.key] ?? TL_COLORS.sent).line : TL_PENDING.line) : "";
            return (
              <li key={s.key} className="flex gap-2">
                <div className="flex flex-col items-center self-stretch">
                  <span className={`mt-1 h-2.5 w-2.5 shrink-0 rounded-full ${style.dot}`} />
                  {!last && <span className={`my-0.5 w-px flex-1 ${lineCls}`} />}
                </div>
                <div className={last ? "" : "pb-2"}>
                  <div className={`font-medium leading-tight ${style.text}`}>{s.label}</div>
                  {s.done && s.at && <div className="tideline-tabular text-[11px] text-tideline-muted">{fmtDateTime(s.at)}</div>}
                  {s.done && s.sub && <div className="text-[11px] text-tideline-muted break-all">{s.sub}</div>}
                </div>
              </li>
            );
          })}
        </ol>
      )}
    </div>
  );
}
