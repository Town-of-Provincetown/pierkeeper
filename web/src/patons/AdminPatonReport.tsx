import { useCallback, useEffect, useState } from "react";
import { Link, useParams } from "react-router";
import { usePageTitle } from "../usePageTitle";
import { api } from "../auth/csrf";
import { serverMessage } from "../lib/apiCall";
import { depthUnitOf } from "../lib/depthUnits";
import { formatMoment } from "../lib/format";
import { useMapData } from "../map/useMapData";
import { PageShell } from "../ui/PageShell";
import { PatonStatusBadge, formatPatonDistance, type PatonCg2554Report } from "./shared";

export default function AdminPatonReport() {
  usePageTitle("CG-2554 report");
  const { id } = useParams<{ id: string }>();
  const { data: mapData } = useMapData();
  const unit = depthUnitOf(mapData?.settings.depthUnit);

  const [report, setReport] = useState<PatonCg2554Report | null>(null);
  const [loading, setLoading] = useState(true);
  const [notFound, setNotFound] = useState(false);
  const [loadError, setLoadError] = useState<string | null>(null);

  const loadReport = useCallback(async () => {
    if (!id) return;
    setLoading(true);
    setNotFound(false);
    setLoadError(null);
    const { data, response, error } = await api.GET("/admin/patons/{id}/cg-2554", {
      params: { path: { id } },
    });
    if (response.status === 404) {
      setNotFound(true);
      setLoading(false);
      return;
    }
    if (!response.ok || !data) {
      setLoadError(serverMessage(error) ?? "Could not load CG-2554 report.");
      setLoading(false);
      return;
    }
    setReport(data);
    setLoading(false);
  }, [id]);

  useEffect(() => {
    void loadReport();
  }, [loadReport]);

  return (
    <div className="tideline-surface tideline-type min-h-full print:bg-white">
      <PageShell
        title="CG-2554 report"
        subtitle={report ? `${report.municipalityName} · Private Aid to Navigation Record` : undefined}
        breadcrumb={{
          parent: id
            ? { to: `/console/patons/${id}`, label: report ? report.paton.aidName : "PATON" }
            : { to: "/console/patons", label: "PATONs" },
          current: "CG-2554 report",
          loading: loading && !report,
        }}
        maxWidth="max-w-3xl"
        actions={
          <div className="flex items-center gap-2 print:hidden">
            {id && (
              <Link
                to={`/console/patons/${id}`}
                className="inline-flex min-h-10 items-center rounded-lg border border-[#D9E0E0] bg-[#FBFCFB] px-3 py-2 text-xs font-medium text-[#0D1B1E] hover:bg-[#EDF0EF]"
              >
                Field checks
              </Link>
            )}
            <button
              type="button"
              onClick={() => window.print()}
              disabled={!report}
              className="inline-flex min-h-10 items-center rounded-lg bg-[#C8197C] px-4 py-2 text-xs font-semibold text-[#FBFCFB] hover:bg-[#A8146A] disabled:opacity-50"
            >
              Print CG-2554
            </button>
          </div>
        }
      >
        {loading && (
          <div className="rounded-xl border border-[#D9E0E0] bg-[#FBFCFB] p-6 text-sm text-[#5F7075]">
            Loading CG-2554 report…
          </div>
        )}

        {notFound && !loading && (
          <div className="rounded-xl border border-[#D9E0E0] bg-[#FBFCFB] p-6 text-sm text-[#3F5157]">
            We did not find that PATON.
          </div>
        )}

        {loadError && !loading && (
          <div role="alert" className="rounded-xl border border-red-300 bg-red-50 p-4 text-sm text-red-800">
            {loadError}
          </div>
        )}

        {report && !loading && (
          <article className="rounded-xl border border-[#D9E0E0] bg-white p-6 space-y-6 print:border-0 print:p-0">
            <header className="border-b border-[#D9E0E0] pb-4 flex flex-wrap items-start justify-between gap-3">
              <div>
                <div className="text-xs font-semibold uppercase tracking-wide text-[#5F7075]">
                  U.S. Coast Guard Form CG-2554 Summary
                </div>
                <h2 className="mt-1 text-xl font-bold text-[#0D1B1E]">{report.paton.aidName}</h2>
                <div className="mt-0.5 text-xs text-[#3F5157] tideline-tabular">
                  Authority: {report.municipalityName} · Generated {formatMoment(report.generatedAt)}
                </div>
              </div>
              <PatonStatusBadge status={report.paton.latestStatus} />
            </header>

            <section>
              <h3 className="text-xs font-semibold uppercase tracking-wide text-[#5F7075] mb-3">
                Core CG-2554 Station Fields
              </h3>
              <dl className="grid grid-cols-1 gap-4 sm:grid-cols-2 border border-[#D9E0E0] rounded-lg p-4">
                <div>
                  <dt className="text-xs font-medium text-[#5F7075]">1. Aid name</dt>
                  <dd className="mt-0.5 text-sm font-semibold text-[#0D1B1E]">{report.paton.aidName}</dd>
                </div>
                <div>
                  <dt className="text-xs font-medium text-[#5F7075]">2. LLNR or local ID</dt>
                  <dd className="mt-0.5 text-sm font-medium text-[#0D1B1E] tideline-mono">
                    {report.paton.llnrOrLocalId || "—"}
                  </dd>
                </div>
                <div>
                  <dt className="text-xs font-medium text-[#5F7075]">3. Waterway</dt>
                  <dd className="mt-0.5 text-sm font-medium text-[#0D1B1E]">{report.paton.waterway || "—"}</dd>
                </div>
                <div>
                  <dt className="text-xs font-medium text-[#5F7075]">4. Permitted position (WGS84)</dt>
                  <dd className="mt-0.5 text-sm font-medium text-[#0D1B1E] tideline-mono">{report.permittedDms}</dd>
                  <dd className="text-xs text-[#5F7075] tideline-mono">
                    {report.paton.permittedLat.toFixed(6)}, {report.paton.permittedLng.toFixed(6)}
                  </dd>
                </div>
                <div>
                  <dt className="text-xs font-medium text-[#5F7075]">5. Structure type</dt>
                  <dd className="mt-0.5 text-sm font-medium text-[#0D1B1E]">{report.paton.structureType || "—"}</dd>
                </div>
                <div>
                  <dt className="text-xs font-medium text-[#5F7075]">6. Color and daymark</dt>
                  <dd className="mt-0.5 text-sm font-medium text-[#0D1B1E]">{report.paton.colorAndDaymark || "—"}</dd>
                </div>
                <div>
                  <dt className="text-xs font-medium text-[#5F7075]">7. Characteristic or signal</dt>
                  <dd className="mt-0.5 text-sm font-medium text-[#0D1B1E]">{report.paton.characteristicOrSignal || "—"}</dd>
                </div>
                <div>
                  <dt className="text-xs font-medium text-[#5F7075]">8. Seasonal dates</dt>
                  <dd className="mt-0.5 text-sm font-medium text-[#0D1B1E]">{report.paton.seasonalDates || "—"}</dd>
                </div>
                <div className="sm:col-span-2">
                  <dt className="text-xs font-medium text-[#5F7075]">9. Owner / permittee contact</dt>
                  <dd className="mt-0.5 text-sm font-medium text-[#0D1B1E]">{report.paton.ownerContact || "—"}</dd>
                </div>
              </dl>
            </section>

            <section>
              <h3 className="text-xs font-semibold uppercase tracking-wide text-[#5F7075] mb-3">
                Latest Station Verification
              </h3>
              {report.latestCheck ? (
                <div className="border border-[#D9E0E0] rounded-lg p-4 space-y-2">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <PatonStatusBadge status={report.latestCheck.status} />
                    <span className="text-xs text-[#5F7075] tideline-tabular">
                      Checked {formatMoment(report.latestCheck.checkedAt)}
                    </span>
                  </div>
                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 pt-1">
                    <div>
                      <div className="text-xs font-medium text-[#5F7075]">Observed position</div>
                      <div className="mt-0.5 text-sm text-[#0D1B1E] tideline-mono">
                        {report.latestCheck.observedLat.toFixed(6)}, {report.latestCheck.observedLng.toFixed(6)}
                      </div>
                    </div>
                    <div>
                      <div className="text-xs font-medium text-[#5F7075]">Offset from permitted station</div>
                      <div className="mt-0.5 text-sm font-semibold text-[#0D1B1E] tideline-tabular">
                        {formatPatonDistance(report.latestCheck.distanceM, unit)}
                      </div>
                    </div>
                  </div>
                  {report.latestCheck.checkedByName && (
                    <div className="text-xs text-[#3F5157]">Inspector: {report.latestCheck.checkedByName}</div>
                  )}
                  {report.latestCheck.notes && (
                    <div className="text-sm text-[#0D1B1E]">{report.latestCheck.notes}</div>
                  )}
                </div>
              ) : (
                <div className="border border-[#D9E0E0] rounded-lg p-4 text-sm text-[#5F7075]">
                  No field verification check recorded yet.
                </div>
              )}
            </section>
          </article>
        )}
      </PageShell>
    </div>
  );
}
