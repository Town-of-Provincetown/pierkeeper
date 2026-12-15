import { useCallback, useEffect, useState, type FormEvent } from "react";
import { Link, useNavigate, useSearchParams } from "react-router";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { serverField, serverMessage } from "../lib/apiCall";
import { FieldError, fieldBorder, useFormErrors } from "../lib/formErrors";
import { StateGlyph } from "../tideline/StateGlyph";
import { Button } from "../ui/Button";
import { Card } from "../ui/Card";
import { PageShell } from "../ui/PageShell";
import { usePageTitle } from "../usePageTitle";
import {
  INCIDENT_STATUSES,
  INCIDENT_TYPES,
  formatDateTime,
  fromDatetimeLocal,
  incidentStatusLabel,
  incidentTidelineState,
  incidentTypeLabel,
} from "./labels";
import type {
  IncidentStatus,
  IncidentSummary,
  IncidentType,
  SharedIncidentReportSummary,
} from "./types";

export function HarborLogSubnav({ active }: { active: "logbook" | "incidents" | "shared" }) {
  const pillClass = (isOn: boolean) =>
    `inline-flex min-h-10 items-center rounded-lg px-3 py-1.5 text-sm font-medium transition-colors sm:min-h-8 ${
      isOn
        ? "bg-tideline-abyss text-white"
        : "border border-tideline-line bg-tideline-paper text-tideline-slate hover:bg-tideline-fog hover:text-tideline-abyss"
    }`;
  return (
    <nav aria-label="Logbook and incidents" className="mb-4 flex flex-wrap items-center gap-2">
      <Link to="/console/activity" className={pillClass(active === "logbook")}>
        Logbook
      </Link>
      <Link to="/console/incidents" className={pillClass(active === "incidents")}>
        Incidents
      </Link>
      <Link to="/console/incidents?tab=shared" className={pillClass(active === "shared")}>
        Shared with us
      </Link>
    </nav>
  );
}

export default function IncidentsPage() {
  usePageTitle("Incidents");
  const navigate = useNavigate();
  const flash = useFlash();
  const [params, setParams] = useSearchParams();
  const tab = params.get("tab") === "shared" ? "shared" : "incidents";

  const [incidents, setIncidents] = useState<IncidentSummary[]>([]);
  const [sharedReports, setSharedReports] = useState<SharedIncidentReportSummary[]>([]);
  const [loading, setLoading] = useState(true);

  const [statusFilter, setStatusFilter] = useState("");
  const [typeFilter, setTypeFilter] = useState("");
  const [searchQ, setSearchQ] = useState("");

  const [showNew, setShowNew] = useState(false);
  const [title, setTitle] = useState("");
  const [incidentType, setIncidentType] = useState<IncidentType>("navigation");
  const [occurredLocal, setOccurredLocal] = useState("");
  const [locationText, setLocationText] = useState("");
  const [creating, setCreating] = useState(false);
  const { errors, setErrors, clearField, clearAll } = useFormErrors();

  const loadData = useCallback(async () => {
    setLoading(true);
    try {
      if (tab === "shared") {
        const { data, error } = await api.GET("/admin/incidents/shared");
        if (!data) {
          flash.error(serverMessage(error) ?? "Could not load shared reports.");
          return;
        }
        setSharedReports(data);
        return;
      }
      const { data, error } = await api.GET("/admin/incidents", {
        params: {
          query: {
            ...(statusFilter ? { status: statusFilter as IncidentStatus } : {}),
            ...(typeFilter ? { incidentType: typeFilter as IncidentType } : {}),
            ...(searchQ.trim() ? { q: searchQ.trim() } : {}),
          },
        },
      });
      if (!data) {
        flash.error(serverMessage(error) ?? "Could not load incidents.");
        return;
      }
      setIncidents(data);
    } finally {
      setLoading(false);
    }
  }, [tab, statusFilter, typeFilter, searchQ, flash]);

  useEffect(() => {
    void loadData();
  }, [loadData]);

  async function createIncident(e: FormEvent) {
    e.preventDefault();
    clearAll();
    const trimmed = title.trim();
    if (!trimmed) {
      setErrors({ title: "Enter an incident title." });
      return;
    }
    let occurredAt: string | undefined;
    if (occurredLocal.trim()) {
      const iso = fromDatetimeLocal(occurredLocal);
      if (!iso) {
        setErrors({ occurredAt: "Enter a valid event date and time." });
        return;
      }
      occurredAt = iso;
    }
    setCreating(true);
    try {
      const { data, error } = await api.POST("/admin/incidents", {
        body: {
          title: trimmed,
          incidentType,
          ...(occurredAt ? { occurredAt } : {}),
          ...(locationText.trim() ? { locationText: locationText.trim() } : {}),
        },
      });
      if (!data) {
        const msg = serverMessage(error) ?? "Could not create incident.";
        const field = serverField(error);
        if (field) setErrors({ [field]: msg });
        else setErrors({ title: msg });
        flash.error(msg);
        return;
      }
      flash.success(`Started incident ${data.incidentNumber}.`);
      setShowNew(false);
      navigate(`/console/incidents/${data.id}`);
    } finally {
      setCreating(false);
    }
  }

  return (
    <PageShell
      title="Incidents"
      subtitle="Assemble harbor log entries, evidence, custody transfers, filed reports, and mutual-aid shares."
      maxWidth="max-w-5xl"
      actions={
        tab === "incidents" ? (
          <Button onClick={() => setShowNew((v) => !v)}>
            {showNew ? "Close form" : "New incident"}
          </Button>
        ) : undefined
      }
    >
      <HarborLogSubnav active={tab === "shared" ? "shared" : "incidents"} />

      {showNew && tab === "incidents" && (
        <Card className="mb-4 border border-tideline-line bg-tideline-paper p-4">
          <form onSubmit={(e) => void createIncident(e)} className="space-y-3">
            <div className="flex items-center justify-between gap-2">
              <h2 className="text-sm font-semibold text-tideline-abyss">Start a harbor incident</h2>
              <button
                type="button"
                onClick={() => setShowNew(false)}
                className="text-xs text-tideline-slate hover:underline"
              >
                Cancel
              </button>
            </div>
            <div className="grid gap-3 sm:grid-cols-2">
              <div>
                <label htmlFor="new-incident-title" className="block text-xs font-medium text-tideline-slate">
                  Title
                </label>
                <input
                  id="new-incident-title"
                  type="text"
                  value={title}
                  onChange={(e) => {
                    setTitle(e.target.value);
                    clearField("title");
                  }}
                  placeholder="Short incident summary"
                  className={`mt-1 w-full rounded-lg border px-3 py-1.5 text-sm ${fieldBorder(errors.title)}`}
                />
                <FieldError msg={errors.title} />
              </div>
              <div>
                <label htmlFor="new-incident-type" className="block text-xs font-medium text-tideline-slate">
                  Incident type
                </label>
                <select
                  id="new-incident-type"
                  value={incidentType}
                  onChange={(e) => setIncidentType(e.target.value as IncidentType)}
                  className="mt-1 w-full rounded-lg border border-slate-300 px-2.5 py-1.5 text-sm"
                >
                  {INCIDENT_TYPES.map((t) => (
                    <option key={t.value} value={t.value}>
                      {t.label}
                    </option>
                  ))}
                </select>
              </div>
              <div>
                <label htmlFor="new-incident-occurred" className="block text-xs font-medium text-tideline-slate">
                  Event time
                </label>
                <input
                  id="new-incident-occurred"
                  type="datetime-local"
                  value={occurredLocal}
                  onChange={(e) => {
                    setOccurredLocal(e.target.value);
                    clearField("occurredAt");
                  }}
                  className={`mt-1 w-full rounded-lg border px-2.5 py-1.5 text-sm ${fieldBorder(errors.occurredAt)}`}
                />
                <FieldError msg={errors.occurredAt} />
              </div>
              <div>
                <label htmlFor="new-incident-location" className="block text-xs font-medium text-tideline-slate">
                  Location
                </label>
                <input
                  id="new-incident-location"
                  type="text"
                  value={locationText}
                  onChange={(e) => setLocationText(e.target.value)}
                  placeholder="Harbor area, float, slip, or mooring"
                  className="mt-1 w-full rounded-lg border border-slate-300 px-3 py-1.5 text-sm"
                />
              </div>
            </div>
            <div className="flex justify-end">
              <Button type="submit" disabled={creating}>
                {creating ? "Creating…" : "Create incident"}
              </Button>
            </div>
          </form>
        </Card>
      )}

      {tab === "incidents" ? (
        <Card className="border border-tideline-line bg-tideline-paper p-4">
          <div className="mb-4 flex flex-wrap items-center gap-2 border-b border-tideline-line pb-3">
            <input
              type="search"
              aria-label="Search incidents"
              value={searchQ}
              onChange={(e) => setSearchQ(e.target.value)}
              placeholder="Search number, title, or location…"
              className="min-w-48 flex-1 rounded-lg border border-tideline-line bg-white px-3 py-1.5 text-sm"
            />
            <select
              aria-label="Filter incident status"
              value={statusFilter}
              onChange={(e) => setStatusFilter(e.target.value)}
              className="rounded-lg border border-tideline-line bg-white px-2.5 py-1.5 text-sm"
            >
              <option value="">All statuses</option>
              {INCIDENT_STATUSES.map((s) => (
                <option key={s.value} value={s.value}>
                  {s.label}
                </option>
              ))}
            </select>
            <select
              aria-label="Filter incident type"
              value={typeFilter}
              onChange={(e) => setTypeFilter(e.target.value)}
              className="rounded-lg border border-tideline-line bg-white px-2.5 py-1.5 text-sm"
            >
              <option value="">All types</option>
              {INCIDENT_TYPES.map((t) => (
                <option key={t.value} value={t.value}>
                  {t.label}
                </option>
              ))}
            </select>
          </div>

          {loading ? (
            <p className="text-sm text-tideline-muted">Loading incidents…</p>
          ) : incidents.length === 0 ? (
            <div className="space-y-2 py-4 text-sm text-tideline-muted">
              <p>No harbor incidents match these filters.</p>
              <p>
                Select observations in the{" "}
                <Link to="/console/activity" className="font-medium text-tideline-abyss underline">
                  Logbook
                </Link>{" "}
                or start a blank incident above.
              </p>
            </div>
          ) : (
            <>
              <div className="hidden overflow-x-auto md:block">
                <table className="w-full text-left text-sm">
                  <thead className="border-b border-tideline-line text-xs uppercase text-tideline-muted">
                    <tr>
                      <th className="py-2 pr-3">Number</th>
                      <th className="py-2 pr-3">Title</th>
                      <th className="py-2 pr-3">Status</th>
                      <th className="py-2 pr-3">Type</th>
                      <th className="py-2 pr-3">Occurred</th>
                      <th className="py-2 pr-3">Entries</th>
                      <th className="py-2">Reports</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-tideline-line">
                    {incidents.map((inc) => (
                      <tr key={inc.id} className="hover:bg-tideline-deep">
                        <td className="py-2.5 pr-3 tideline-mono font-medium">
                          <Link to={`/console/incidents/${inc.id}`} className="text-tideline-abyss hover:underline">
                            {inc.incidentNumber}
                          </Link>
                        </td>
                        <td className="py-2.5 pr-3">
                          <Link to={`/console/incidents/${inc.id}`} className="font-medium text-tideline-abyss hover:underline">
                            {inc.title}
                          </Link>
                          {inc.locationText && (
                            <div className="text-xs text-tideline-muted">{inc.locationText}</div>
                          )}
                        </td>
                        <td className="py-2.5 pr-3">
                          <StateGlyph
                            state={incidentTidelineState(inc.status)}
                            label={incidentStatusLabel(inc.status)}
                            size="sm"
                          />
                        </td>
                        <td className="py-2.5 pr-3 text-tideline-slate">{incidentTypeLabel(inc.incidentType)}</td>
                        <td className="py-2.5 pr-3 tideline-tabular text-xs text-tideline-slate">
                          {formatDateTime(inc.occurredAt)}
                        </td>
                        <td className="py-2.5 pr-3 tideline-tabular">{inc.entryCount}</td>
                        <td className="py-2.5 tideline-tabular">
                          {inc.reportCount}
                          {inc.activeShareCount > 0 ? ` (${inc.activeShareCount} shared)` : ""}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>

              <div className="space-y-3 md:hidden">
                {incidents.map((inc) => (
                  <Link
                    key={inc.id}
                    to={`/console/incidents/${inc.id}`}
                    className="block rounded-xl border border-tideline-line bg-white p-3 hover:border-tideline-abyss"
                  >
                    <div className="flex items-center justify-between gap-2">
                      <span className="tideline-mono text-xs font-semibold text-tideline-abyss">
                        {inc.incidentNumber}
                      </span>
                      <StateGlyph
                        state={incidentTidelineState(inc.status)}
                        label={incidentStatusLabel(inc.status)}
                        size="sm"
                      />
                    </div>
                    <div className="mt-1 font-medium text-tideline-abyss">{inc.title}</div>
                    <div className="mt-1 text-xs text-tideline-slate">
                      {incidentTypeLabel(inc.incidentType)} · {formatDateTime(inc.occurredAt)}
                    </div>
                  </Link>
                ))}
              </div>
            </>
          )}
        </Card>
      ) : (
        <Card className="border border-tideline-line bg-tideline-paper p-4">
          <div className="mb-3 flex items-center justify-between gap-2">
            <div>
              <h2 className="text-base font-semibold text-tideline-abyss">Shared incident reports</h2>
              <p className="text-xs text-tideline-slate">
                Approved filed report versions shared with this municipality by another Authority.
              </p>
            </div>
            <Button
              size="sm"
              variant="secondary"
              onClick={() => setParams({}, { replace: true })}
            >
              View our incidents
            </Button>
          </div>
          {loading ? (
            <p className="text-sm text-tideline-muted">Loading shared reports…</p>
          ) : sharedReports.length === 0 ? (
            <p className="py-4 text-sm text-tideline-muted">
              No active incident report shares from other municipalities.
            </p>
          ) : (
            <div className="space-y-3">
              {sharedReports.map((sh) => (
                <Link
                  key={sh.shareId}
                  to={`/console/incidents/shared/${sh.shareId}`}
                  className="block rounded-xl border border-tideline-line bg-white p-3.5 hover:border-tideline-abyss"
                >
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="rounded-full bg-tideline-shoal px-2.5 py-0.5 text-xs font-medium text-tideline-abyss">
                        {sh.originatingTenantName}
                      </span>
                      <span className="tideline-mono text-xs font-semibold text-tideline-abyss">
                        {sh.incidentNumber} · v{sh.versionNumber}
                      </span>
                    </div>
                    <span className="tideline-tabular text-xs text-tideline-muted">
                      Approved {formatDateTime(sh.approvedAt)}
                    </span>
                  </div>
                  <div className="mt-1 font-medium text-tideline-abyss">{sh.title}</div>
                  <div className="mt-1 text-xs text-tideline-slate">
                    {incidentTypeLabel(sh.incidentType)} · {formatDateTime(sh.occurredAt)}
                    {sh.selectedAttachmentCount > 0
                      ? ` · ${sh.selectedAttachmentCount} evidence item${sh.selectedAttachmentCount === 1 ? "" : "s"}`
                      : ""}
                  </div>
                  {sh.note && <p className="mt-1 text-xs text-tideline-muted">{sh.note}</p>}
                </Link>
              ))}
            </div>
          )}
        </Card>
      )}
    </PageShell>
  );
}
