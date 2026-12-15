import { useEffect, useState } from "react";
import { Link } from "react-router";
import type { components } from "@harbor/core";
import { usePageTitle } from "../usePageTitle";
import { api } from "../auth/csrf";
import { PageShell } from "../ui/PageShell";
import {
  StateBadge,
  formatDay,
  tidelineCalloutCriticalClass,
  tidelineCardClass,
  tidelineLinkClass,
  tidelineSurfaceClass,
} from "./shared";

type Overview = components["schemas"]["ComplianceOverview"];

// The Overview (#266, #548): every requirement of the security program and its state today. A
// reminder email links here. Late items come first, then the ones not done, then due soon.
export default function ComplianceOverview() {
  usePageTitle("Compliance");
  const [data, setData] = useState<Overview | null>(null);
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    void api.GET("/admin/compliance/overview").then(({ data, error }) => {
      if (error || !data) setFailed(true);
      else setData(data);
    });
  }, []);

  const open = data?.items.filter((it) => it.state !== "ok") ?? [];
  const lateCount = data?.items.filter((it) => it.state === "late").length ?? 0;
  const missingCount = data?.items.filter((it) => it.state === "missing").length ?? 0;
  const dueSoonCount = data?.items.filter((it) => it.state === "due_soon").length ?? 0;
  const okCount = data?.items.filter((it) => it.state === "ok").length ?? 0;

  return (
    <PageShell
      title="Compliance"
      subtitle="The town's security program under 201 CMR 17.00. Each line is one requirement and what to do next."
      maxWidth="max-w-4xl"
    >
      <div className={tidelineSurfaceClass}>
        {failed && (
          <p role="alert" className={tidelineCalloutCriticalClass}>
            The overview could not be loaded. Reload the page to try again.
          </p>
        )}
        {!failed && !data && <p className="text-sm text-tideline-muted">Loading…</p>}
        {data && (
          <>
            <div className={`mb-4 flex flex-wrap items-center justify-between gap-3 ${tidelineCardClass} px-4 py-3`}>
              <p className="text-sm font-medium text-tideline-abyss">
                {open.length === 0 ? "Everything is current." : `${open.length} of ${data.items.length} requirements need a super user.`}
              </p>
              <div className="tideline-mono tideline-tabular flex flex-wrap items-center gap-3 text-xs text-tideline-slate">
                {lateCount > 0 && <span className="font-semibold text-tideline-magenta">{lateCount} late</span>}
                {missingCount > 0 && <span className="font-medium text-tideline-magenta">{missingCount} not done</span>}
                {dueSoonCount > 0 && <span>{dueSoonCount} due soon</span>}
                <span>{okCount} OK</span>
              </div>
            </div>
            <ul className={`divide-y divide-tideline-line ${tidelineCardClass}`}>
              {data.items.map((it) => (
                <li key={it.key} className="flex flex-col gap-2 px-4 py-3 sm:flex-row sm:items-start sm:gap-4">
                  <div className="shrink-0 sm:w-28"><StateBadge state={it.state} /></div>
                  <div className="min-w-0 flex-1">
                    <div className="font-medium text-tideline-abyss">{it.title}</div>
                    {it.action && <div className="text-sm text-tideline-slate">{it.action}</div>}
                    {it.dueOn && (
                      <div className="tideline-mono tideline-tabular mt-0.5 text-xs text-tideline-muted">
                        Due {formatDay(it.dueOn)}
                      </div>
                    )}
                  </div>
                  <Link to={it.link} className={`${tidelineLinkClass} self-start text-sm sm:shrink-0`}>
                    Open <span className="sr-only">{it.title}</span>
                  </Link>
                </li>
              ))}
            </ul>
          </>
        )}
      </div>
    </PageShell>
  );
}
