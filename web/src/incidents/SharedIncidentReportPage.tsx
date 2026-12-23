import { useCallback, useEffect, useState } from "react";
import { useParams } from "react-router";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { serverMessage } from "../lib/apiCall";
import { DetailsCard, DetailsLayout } from "../tideline/DetailsLayout";
import { FactsBox } from "../tideline/FactsBox";
import { usePageTitle } from "../usePageTitle";
import { EvidenceGallery } from "./EvidenceGallery";
import {
  entryTypeLabel,
  formatDateTime,
  incidentStatusLabel,
  incidentTidelineState,
  incidentTypeLabel,
} from "./labels";
import type { SharedIncidentReportDetail } from "./types";

export default function SharedIncidentReportPage() {
  usePageTitle("Shared incident report");
  const { shareId } = useParams<{ shareId: string }>();
  const flash = useFlash();

  const [detail, setDetail] = useState<SharedIncidentReportDetail | null>(null);
  const [loading, setLoading] = useState(true);
  const [notFound, setNotFound] = useState(false);

  const loadShare = useCallback(async () => {
    if (!shareId) return;
    setLoading(true);
    setNotFound(false);
    try {
      const { data, error, response } = await api.GET("/admin/incidents/shared/{shareId}", {
        params: { path: { shareId } },
      });
      if (response.status === 404 || !data) {
        if (response.status === 404) setNotFound(true);
        else flash.error(serverMessage(error) ?? "Could not load shared report.");
        return;
      }
      setDetail(data);
    } finally {
      setLoading(false);
    }
  }, [shareId, flash]);

  useEffect(() => {
    void loadShare();
  }, [loadShare]);

  if (loading) {
    return (
      <DetailsLayout
        breadcrumb={{
          parent: { to: "/console/incidents?tab=shared", label: "Shared with us" },
          current: "Shared incident",
          loading: true,
        }}
        factsBox={
          <FactsBox
            ariaLabel="Shared report overview"
            status="loading"
            title="Shared incident report"
            loadingMessage="Loading shared report…"
          />
        }
      />
    );
  }

  if (notFound || !detail) {
    return (
      <DetailsLayout
        breadcrumb={{
          parent: { to: "/console/incidents?tab=shared", label: "Shared with us" },
          current: "Shared incident not found",
        }}
        factsBox={
          <FactsBox
            ariaLabel="Shared report overview"
            status="error"
            title="Shared report unavailable"
            errorMessage="This shared incident report does not exist or access was revoked."
          />
        }
      />
    );
  }

  return (
    <DetailsLayout
      breadcrumb={{
        parent: { to: "/console/incidents?tab=shared", label: "Shared with us" },
        current: `${detail.incidentNumber} (v${detail.versionNumber}) — ${detail.title}`,
      }}
      factsBox={
        <FactsBox
          ariaLabel="Shared report overview"
          title={`${detail.incidentNumber} (v${detail.versionNumber}) — ${detail.title}`}
          subtitle={`Shared by ${detail.originatingTenantName} · Approved by ${detail.approvedByName}`}
          statusGlyphs={[
            {
              key: "status",
              state: incidentTidelineState(detail.statusAtFiling),
              label: incidentStatusLabel(detail.statusAtFiling),
            },
          ]}
          facts={[
            { key: "origin", label: "Originating authority", value: detail.originatingTenantName },
            { key: "version", label: "Version", value: `v${detail.versionNumber} (${detail.reportKind})` },
            { key: "type", label: "Type", value: incidentTypeLabel(detail.incidentType) },
            { key: "filed", label: "Filed", value: formatDateTime(detail.filedAt), tabular: true },
          ]}
        />
      }
      left={
        <>
          <DetailsCard title="Approved report snapshot" headingId="shared-report-facts" className="space-y-3 text-sm">
            <p className="text-xs text-tideline-muted">
              Read-only copy approved by {detail.approvedByName} on {formatDateTime(detail.approvedAt)}.
            </p>
            {detail.note && (
              <div className="rounded-lg border border-tideline-line bg-tideline-deep p-2.5 text-xs text-tideline-abyss">
                {detail.note}
              </div>
            )}
            <div>
              <div className="text-xs font-semibold text-tideline-muted">Narrative</div>
              <p className="mt-1 whitespace-pre-wrap text-tideline-abyss">{detail.narrative}</p>
            </div>
            {detail.findings && (
              <div>
                <div className="text-xs font-semibold text-tideline-muted">Findings</div>
                <p className="mt-0.5 text-tideline-slate">{detail.findings}</p>
              </div>
            )}
            {detail.actionsTaken && (
              <div>
                <div className="text-xs font-semibold text-tideline-muted">Actions taken</div>
                <p className="mt-0.5 text-tideline-slate">{detail.actionsTaken}</p>
              </div>
            )}
            {detail.outcome && (
              <div>
                <div className="text-xs font-semibold text-tideline-muted">Outcome</div>
                <p className="mt-0.5 text-tideline-slate">{detail.outcome}</p>
              </div>
            )}
            {detail.followUp && (
              <div>
                <div className="text-xs font-semibold text-tideline-muted">Follow-up</div>
                <p className="mt-0.5 text-tideline-slate">{detail.followUp}</p>
              </div>
            )}
          </DetailsCard>

          <DetailsCard title="People involved" headingId="shared-people-heading" className="space-y-2 text-xs">
            {detail.involvedPeople.length === 0 ? (
              <p className="text-tideline-muted">No involved people included in this snapshot.</p>
            ) : (
              detail.involvedPeople.map((p, idx) => (
                <div key={idx} className="rounded border border-tideline-line bg-white p-2">
                  <div className="font-medium text-tideline-abyss">
                    {p.name} {p.role ? `· ${p.role}` : ""}
                  </div>
                  {(p.phone || p.email) && (
                    <div className="text-tideline-slate">
                      {[p.phone, p.email].filter(Boolean).join(" · ")}
                    </div>
                  )}
                </div>
              ))
            )}
          </DetailsCard>
        </>
      }
      right={
        <>
          <DetailsCard title="Timeline snapshot" headingId="shared-timeline-heading" className="space-y-3">
            {detail.timeline.length === 0 ? (
              <p className="text-sm text-tideline-muted">No timeline observations in this report.</p>
            ) : (
              <ol className="space-y-3">
                {detail.timeline.map((row) => (
                  <li key={row.entryId} className="rounded-lg border border-tideline-line bg-white p-3">
                    <div className="flex flex-wrap items-center gap-2 text-xs">
                      <span className="rounded-full bg-tideline-shoal px-2 py-0.5 font-medium text-tideline-abyss">
                        {entryTypeLabel(row.entryType)}
                      </span>
                      <span className="font-medium text-tideline-abyss">{row.authorName}</span>
                      <span className="tideline-tabular text-tideline-slate">
                        {formatDateTime(row.occurredAt)}
                      </span>
                      {row.locationText && (
                        <span className="text-tideline-muted">· {row.locationText}</span>
                      )}
                    </div>
                    <p className="mt-1.5 text-sm text-tideline-abyss">
                      {row.note || (
                        <span className="italic text-tideline-muted">Photo or document observation</span>
                      )}
                    </p>
                    {row.subjects.length > 0 && (
                      <div className="mt-2 flex flex-wrap gap-1.5">
                        {row.subjects.map((sub) => (
                          <span
                            key={`${sub.kind}-${sub.id}`}
                            className="rounded-full border border-tideline-line bg-tideline-deep px-2 py-0.5 text-xs text-tideline-slate"
                          >
                            {sub.kind}: {sub.label || sub.id}
                          </span>
                        ))}
                      </div>
                    )}
                  </li>
                ))}
              </ol>
            )}
          </DetailsCard>

          <DetailsCard title="Shared evidence & custody" headingId="shared-evidence-heading" className="space-y-4">
            {detail.evidence.length === 0 ? (
              <p className="text-xs text-tideline-muted">
                No evidence attachments were approved with this share.
              </p>
            ) : (
              <EvidenceGallery attachments={detail.evidence} />
            )}

            {detail.custody.length > 0 && (
              <div className="space-y-2">
                <h3 className="text-xs font-semibold uppercase tracking-wide text-tideline-muted">
                  Chain of custody snapshot
                </h3>
                <ul className="space-y-2 text-xs">
                  {detail.custody.map((ct) => (
                    <li key={ct.id} className="rounded border border-tideline-line bg-white p-2">
                      <div className="font-medium text-tideline-abyss">
                        {ct.itemLabel} {ct.evidenceTag ? `(${ct.evidenceTag})` : ""}
                      </div>
                      <div className="text-tideline-slate">
                        {ct.fromCustodian} → {ct.toCustodian} · {formatDateTime(ct.transferredAt)}
                      </div>
                    </li>
                  ))}
                </ul>
              </div>
            )}
          </DetailsCard>
        </>
      }
    />
  );
}
