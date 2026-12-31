import { useCallback, useEffect, useState, type FormEvent, type ReactNode } from "react";
import { Link, useNavigate, useSearchParams } from "react-router";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { serverField, serverMessage } from "../lib/apiCall";
import { FieldError, fieldBorder, useFormErrors } from "../lib/formErrors";
import { useIndexUrlState, type IndexUrlConfig } from "../lib/indexUrlState";
import { localDirectory, type LocalDirectorySpec } from "../lib/localDirectory";
import { StateGlyph } from "../tideline/StateGlyph";
import { Button } from "../ui/Button";
import { Card } from "../ui/Card";
import { DisplayModeSwitch } from "../ui/DisplayModeSwitch";
import { FilterSelect } from "../ui/FilterSelect";
import { IndexPage, type IndexPageView } from "../ui/IndexPage";
import { KanbanBoard } from "../ui/KanbanBoard";
import type { SortableTableColumn } from "../ui/SortableTable";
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

type IncidentView = "all" | IncidentStatus;
type IncidentSort = "incidentNumber" | "title" | "status" | "type" | "location" | "occurredAt" | "entries" | "reports";
type SharedSort = "title" | "from" | "report" | "type" | "occurredAt" | "approvedAt" | "evidence";

/** The most incidents that the server returns in one answer. */
const INCIDENT_LIMIT = 200;

const INCIDENT_VIEWS: readonly IndexPageView<IncidentView>[] = [
  { key: "all", label: "All" },
  ...INCIDENT_STATUSES.map((s) => ({ key: s.value, label: s.label })),
];

const TYPE_FILTER = { type: { values: INCIDENT_TYPES.map((t) => t.value) } };

const INCIDENT_URL: IndexUrlConfig<IncidentView, IncidentSort, "type"> = {
  views: INCIDENT_VIEWS.map((v) => v.key),
  sorts: {
    incidentNumber: { defaultDir: "desc" },
    title: {},
    status: {},
    type: {},
    location: {},
    occurredAt: { defaultDir: "desc" },
    entries: { defaultDir: "desc" },
    reports: { defaultDir: "desc" },
  },
  defaultSort: "occurredAt",
  filters: TYPE_FILTER,
  scopeParam: "mode",
  scopes: ["list", "kanban"],
  // The server refuses a longer search.
  maxQueryLength: 100,
};

const INCIDENT_DIRECTORY: LocalDirectorySpec<IncidentSummary, IncidentView, IncidentSort, "type"> = {
  views: {
    all: () => true,
    draft: (inc) => inc.status === "draft",
    filed: (inc) => inc.status === "filed",
  },
  sorts: {
    incidentNumber: (inc) => inc.incidentNumber,
    title: (inc) => inc.title,
    status: (inc) => INCIDENT_STATUSES.findIndex((s) => s.value === inc.status),
    type: (inc) => incidentTypeLabel(inc.incidentType),
    location: (inc) => inc.locationText,
    occurredAt: (inc) => new Date(inc.occurredAt),
    entries: (inc) => inc.entryCount,
    reports: (inc) => inc.reportCount,
  },
};

const INCIDENT_COLUMNS: readonly SortableTableColumn<IncidentSummary>[] = [
  { key: "title", label: "Incident", sortable: true, locked: true, render: (inc) => inc.title },
  {
    key: "incidentNumber",
    label: "Number",
    sortable: true,
    render: (inc) => <span className="tideline-mono">{inc.incidentNumber}</span>,
  },
  { key: "status", label: "Status", sortable: true, render: (inc) => <IncidentStatusGlyph incident={inc} /> },
  { key: "type", label: "Type", sortable: true, render: (inc) => incidentTypeLabel(inc.incidentType) },
  { key: "location", label: "Location", sortable: true, render: (inc) => inc.locationText || "—" },
  {
    key: "occurredAt",
    label: "Occurred",
    sortable: true,
    tabular: true,
    render: (inc) => formatDateTime(inc.occurredAt),
  },
  { key: "entries", label: "Entries", sortable: true, tabular: true, align: "right", render: (inc) => inc.entryCount },
  {
    key: "reports",
    label: "Reports",
    sortable: true,
    tabular: true,
    align: "right",
    render: (inc) => `${inc.reportCount}${inc.activeShareCount > 0 ? ` (${inc.activeShareCount} shared)` : ""}`,
  },
];

const SHARED_URL: IndexUrlConfig<"all", SharedSort, "type"> = {
  views: ["all"],
  sorts: {
    title: {},
    from: {},
    report: {},
    type: {},
    occurredAt: { defaultDir: "desc" },
    approvedAt: { defaultDir: "desc" },
    evidence: { defaultDir: "desc" },
  },
  defaultSort: "approvedAt",
  filters: TYPE_FILTER,
};

const SHARED_DIRECTORY: LocalDirectorySpec<SharedIncidentReportSummary, "all", SharedSort, "type"> = {
  views: { all: () => true },
  filters: { type: (sh, value) => sh.incidentType === value },
  searchText: (sh) => [sh.title, sh.incidentNumber, sh.originatingTenantName, sh.locationText, sh.note],
  sorts: {
    title: (sh) => sh.title,
    from: (sh) => sh.originatingTenantName,
    report: (sh) => sh.incidentNumber,
    type: (sh) => incidentTypeLabel(sh.incidentType),
    occurredAt: (sh) => new Date(sh.occurredAt),
    approvedAt: (sh) => new Date(sh.approvedAt),
    evidence: (sh) => sh.selectedAttachmentCount,
  },
};

const SHARED_COLUMNS: readonly SortableTableColumn<SharedIncidentReportSummary>[] = [
  { key: "title", label: "Incident", sortable: true, locked: true, render: (sh) => sh.title },
  { key: "from", label: "Shared by", sortable: true, render: (sh) => sh.originatingTenantName },
  {
    key: "report",
    label: "Report",
    sortable: true,
    render: (sh) => <span className="tideline-mono">{`${sh.incidentNumber} · v${sh.versionNumber}`}</span>,
  },
  { key: "type", label: "Type", sortable: true, render: (sh) => incidentTypeLabel(sh.incidentType) },
  {
    key: "occurredAt",
    label: "Occurred",
    sortable: true,
    tabular: true,
    render: (sh) => formatDateTime(sh.occurredAt),
  },
  {
    key: "approvedAt",
    label: "Approved",
    sortable: true,
    tabular: true,
    render: (sh) => formatDateTime(sh.approvedAt),
  },
  {
    key: "evidence",
    label: "Evidence",
    sortable: true,
    tabular: true,
    align: "right",
    render: (sh) => sh.selectedAttachmentCount,
  },
  { key: "note", label: "Note", render: (sh) => sh.note || "—" },
];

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

function IncidentStatusGlyph({ incident }: { incident: IncidentSummary }) {
  return (
    <StateGlyph
      state={incidentTidelineState(incident.status)}
      label={incidentStatusLabel(incident.status)}
      size="sm"
    />
  );
}

/** One incident on a phone and on the Kanban board. */
function IncidentCard({ incident }: { incident: IncidentSummary }) {
  return (
    <Link
      to={`/console/incidents/${incident.id}`}
      className="block rounded-xl border border-tideline-line bg-tideline-paper p-3 hover:border-tideline-abyss"
    >
      <span className="flex items-center justify-between gap-2">
        <span className="tideline-mono text-xs font-semibold text-tideline-abyss">{incident.incidentNumber}</span>
        <IncidentStatusGlyph incident={incident} />
      </span>
      <span className="mt-1 block font-medium text-tideline-abyss">{incident.title}</span>
      <span className="mt-1 block text-xs text-tideline-slate">
        {incidentTypeLabel(incident.incidentType)} · {formatDateTime(incident.occurredAt)}
      </span>
      {incident.locationText && (
        <span className="mt-0.5 block text-xs text-tideline-muted">{incident.locationText}</span>
      )}
    </Link>
  );
}

function IncidentTypeFilter({ value, onChange }: { value: unknown; onChange: (value: string | null) => void }) {
  return (
    <FilterSelect
      label="Filter incident type"
      allLabel="All types"
      value={typeof value === "string" ? value : ""}
      onChange={onChange}
      options={INCIDENT_TYPES}
    />
  );
}

export default function IncidentsPage() {
  const [params] = useSearchParams();
  return params.get("tab") === "shared" ? <SharedReportList /> : <IncidentList />;
}

function IncidentList() {
  const navigate = useNavigate();
  const flash = useFlash();
  const url = useIndexUrlState(INCIDENT_URL);
  const kanban = url.state.scope === "kanban";
  const q = url.state.q.trim();
  const type = typeof url.state.filters.type === "string" ? url.state.filters.type : "";

  const [incidents, setIncidents] = useState<IncidentSummary[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [attempt, setAttempt] = useState(0);

  const [showNew, setShowNew] = useState(false);
  const [title, setTitle] = useState("");
  const [incidentType, setIncidentType] = useState<IncidentType>("navigation");
  const [occurredLocal, setOccurredLocal] = useState("");
  const [locationText, setLocationText] = useState("");
  const [creating, setCreating] = useState(false);
  const { errors, setErrors, clearField, clearAll } = useFormErrors();

  // The server does the search and the type filter. The page does the status, so that each
  // View Tab can show its count.
  useEffect(() => {
    let stale = false;
    setLoadError(null);
    void api
      .GET("/admin/incidents", {
        params: {
          query: {
            limit: INCIDENT_LIMIT,
            ...(type ? { incidentType: type as IncidentType } : {}),
            ...(q ? { q } : {}),
          },
        },
      })
      .then(({ data, error }) => {
        if (stale) return;
        setLoading(false);
        if (!data) setLoadError(serverMessage(error) ?? "Could not load incidents.");
        else setIncidents(data);
      });
    return () => {
      stale = true;
    };
  }, [q, type, attempt]);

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

  // The board shows each status as a column, so the View Tabs do not apply to it.
  const directory = localDirectory(incidents, kanban ? { ...url.state, view: "all" } : url.state, INCIDENT_DIRECTORY);

  let firstIncidentHint: ReactNode = null;
  if (!loading && !loadError && incidents.length === 0 && !q && !type) {
    firstIncidentHint = (
      <p className="text-[13.5px] text-tideline-slate">
        Select entries in the{" "}
        <Link to="/console/activity" className="font-medium text-tideline-abyss underline">
          Logbook
        </Link>{" "}
        to start an incident from them, or use New incident.
      </p>
    );
  }

  return (
    <IndexPage<IncidentSummary, IncidentView>
      title="Incidents"
      subtitle="Assemble harbor log entries, evidence, custody transfers, filed reports, and mutual-aid shares."
      primaryAction={{ label: showNew ? "Close form" : "New incident", onClick: () => setShowNew((v) => !v) }}
      aboveTable={
        <>
          <HarborLogSubnav active="incidents" />
          {showNew && (
            <Card className="border border-tideline-line bg-tideline-paper p-4">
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
          {incidents.length === INCIDENT_LIMIT && (
            <p role="status" className="text-[13.5px] text-tideline-slate">
              {`This list shows the ${INCIDENT_LIMIT} newest incidents that match. Search or filter to find an older one.`}
            </p>
          )}
        </>
      }
      items={directory.items}
      meta={directory.meta}
      columns={INCIDENT_COLUMNS}
      getRowId={(inc) => inc.id}
      getRowLabel={(inc) => inc.incidentNumber}
      getRowHref={(inc) => `/console/incidents/${inc.id}`}
      renderPhoneCard={(inc) => <IncidentCard incident={inc} />}
      views={kanban ? undefined : INCIDENT_VIEWS}
      viewsLabel="Incident views"
      onViewChange={(view) => url.setView(view)}
      searchValue={url.state.q}
      onSearchChange={(next) => url.setQuery(next)}
      searchLabel="Search incidents"
      searchPlaceholder="Search number, title, or location"
      filters={<IncidentTypeFilter value={type} onChange={(value) => url.setFilter("type", value)} />}
      toolbarExtras={
        <DisplayModeSwitch
          mode={kanban ? "kanban" : "list"}
          onChange={(mode) => url.setScope(mode)}
          options={[
            { value: "list", label: "List" },
            { value: "kanban", label: "Kanban" },
          ]}
        />
      }
      onSortChange={(sort) => url.setSort(sort)}
      onPageChange={(page) => url.setPage(page)}
      loading={loading}
      error={loadError}
      onRetry={() => setAttempt((n) => n + 1)}
      emptyMessage={incidents.length > 0 || q || type ? "No harbor incidents match these filters." : "No incidents yet."}
      hideTable={kanban && !loading}
      storageKey="incidents"
    >
      {kanban && !loading && !loadError && (
        <KanbanBoard
          label="Incidents by status"
          columns={INCIDENT_STATUSES}
          items={directory.matches}
          getColumn={(inc) => inc.status}
          getRowId={(inc) => inc.id}
          renderCard={(inc) => <IncidentCard incident={inc} />}
        />
      )}
      {firstIncidentHint}
    </IndexPage>
  );
}

function SharedReportList() {
  const url = useIndexUrlState(SHARED_URL);
  const [reports, setReports] = useState<SharedIncidentReportSummary[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);

  const load = useCallback(async () => {
    setLoadError(null);
    const { data, error } = await api.GET("/admin/incidents/shared");
    setLoading(false);
    if (!data) setLoadError(serverMessage(error) ?? "Could not load shared reports.");
    else setReports(data);
  }, []);
  useEffect(() => {
    void load();
  }, [load]);

  const directory = localDirectory(reports, url.state, SHARED_DIRECTORY);

  return (
    <IndexPage<SharedIncidentReportSummary>
      title="Shared incident reports"
      subtitle="Approved filed report versions that another Authority shared with this one."
      aboveTable={<HarborLogSubnav active="shared" />}
      items={directory.items}
      meta={directory.meta}
      columns={SHARED_COLUMNS}
      getRowId={(sh) => sh.shareId}
      getRowLabel={(sh) => sh.incidentNumber}
      getRowHref={(sh) => `/console/incidents/shared/${sh.shareId}`}
      searchValue={url.state.q}
      onSearchChange={(q) => url.setQuery(q)}
      searchLabel="Search shared reports"
      searchPlaceholder="Search title, number, or Authority"
      filters={
        <IncidentTypeFilter value={url.state.filters.type} onChange={(value) => url.setFilter("type", value)} />
      }
      onSortChange={(sort) => url.setSort(sort)}
      onPageChange={(page) => url.setPage(page)}
      loading={loading}
      error={loadError}
      onRetry={() => void load()}
      emptyMessage={
        reports.length > 0
          ? "No shared reports match these filters."
          : "No active incident report shares from other municipalities."
      }
      storageKey="incidents-shared"
    />
  );
}
