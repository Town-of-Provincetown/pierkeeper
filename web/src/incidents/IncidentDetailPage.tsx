import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";
import { Link, useParams } from "react-router";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { serverMessage } from "../lib/apiCall";
import { apiPath } from "../lib/appBase";
import { postForm } from "../lib/postForm";
import { useAutosave } from "../lib/useAutosave";
import { DetailsCard, DetailsLayout } from "../tideline/DetailsLayout";
import { FactsBox } from "../tideline/FactsBox";
import { Button } from "../ui/Button";
import { SaveStatus } from "../ui/SaveStatus";
import { usePageTitle } from "../usePageTitle";
import { EvidenceGallery } from "./StaffLogPanel";
import {
  INCIDENT_STATUSES,
  INCIDENT_TYPES,
  entryTypeLabel,
  formatDateTime,
  formatFileSize,
  fromDatetimeLocal,
  incidentStatusLabel,
  incidentTidelineState,
  incidentTypeLabel,
  toDatetimeLocal,
} from "./labels";
import type {
  IncidentDetail,
  IncidentPerson,
  IncidentShareTarget,
  IncidentStatus,
  IncidentType,
  LogEntry,
} from "./types";

type DraftState = {
  title: string;
  incidentType: IncidentType;
  status: IncidentStatus;
  occurredAtLocal: string;
  locationText: string;
  weatherText: string;
  involvedPeople: IncidentPerson[];
  selectedAttachmentIds: string[];
  narrative: string;
  findings: string;
  actionsTaken: string;
  outcome: string;
  followUp: string;
};

function draftFromDetail(d: IncidentDetail): DraftState {
  return {
    title: d.title || "",
    incidentType: d.incidentType,
    status: d.status,
    occurredAtLocal: toDatetimeLocal(d.occurredAt),
    locationText: d.locationText || "",
    weatherText: d.weatherText || "",
    involvedPeople: d.involvedPeople.map((p) => ({ ...p })),
    selectedAttachmentIds: [...d.selectedAttachmentIds],
    narrative: d.narrative || "",
    findings: d.findings || "",
    actionsTaken: d.actionsTaken || "",
    outcome: d.outcome || "",
    followUp: d.followUp || "",
  };
}

function normalizeSubjectLink(link?: string | null): string | null {
  if (!link) return null;
  const trimmed = link.trim();
  if (!trimmed.startsWith("/")) return null;
  if (trimmed.startsWith("/admin/")) return `/console/${trimmed.slice("/admin/".length)}`;
  return trimmed.startsWith("/console/") ? trimmed : null;
}

export default function IncidentDetailPage() {
  usePageTitle("Incident report");
  const { id } = useParams<{ id: string }>();
  const flash = useFlash();

  const [detail, setDetail] = useState<IncidentDetail | null>(null);
  const [loading, setLoading] = useState(true);
  const [notFound, setNotFound] = useState(false);

  const [draft, setDraft] = useState<DraftState | null>(null);
  const draftRef = useRef<DraftState | null>(null);
  const updateDraftSync = (next: DraftState) => {
    draftRef.current = next;
    setDraft(next);
  };

  const [activeReportId, setActiveReportId] = useState<string>("");
  const [shareTargets, setShareTargets] = useState<IncidentShareTarget[]>([]);

  const [showAddEntries, setShowAddEntries] = useState(false);
  const [availableEntries, setAvailableEntries] = useState<LogEntry[]>([]);
  const [linkEntryIds, setLinkEntryIds] = useState<string[]>([]);

  const [evFile, setEvFile] = useState<File | null>(null);
  const [evCaption, setEvCaption] = useState("");
  const [evTag, setEvTag] = useState("");
  const [evLocation, setEvLocation] = useState("");
  const [uploadingEv, setUploadingEv] = useState(false);

  const [custodyAttId, setCustodyAttId] = useState("");
  const [custodyLabel, setCustodyLabel] = useState("");
  const [custodyTag, setCustodyTag] = useState("");
  const [custodyFrom, setCustodyFrom] = useState("");
  const [custodyTo, setCustodyTo] = useState("");
  const [custodyLocation, setCustodyLocation] = useState("");
  const [custodyNotes, setCustodyNotes] = useState("");
  const [savingCustody, setSavingCustody] = useState(false);

  const [shareReportId, setShareReportId] = useState("");
  const [shareRecipientId, setShareRecipientId] = useState("");
  const [shareAttachmentIds, setShareAttachmentIds] = useState<string[]>([]);
  const [shareNote, setShareNote] = useState("");
  const [sharing, setSharing] = useState(false);
  const [filing, setFiling] = useState(false);

  const loadIncident = useCallback(async () => {
    if (!id) return;
    setLoading(true);
    setNotFound(false);
    try {
      const { data, error, response } = await api.GET("/admin/incidents/{id}", {
        params: { path: { id } },
      });
      if (response.status === 404 || !data) {
        if (response.status === 404) setNotFound(true);
        else flash.error(serverMessage(error) ?? "Could not load incident.");
        return;
      }
      setDetail(data);
      updateDraftSync(draftFromDetail(data));
      if (data.reports.length > 0) {
        const latest = data.reports[0];
        setActiveReportId((cur) => (cur && data.reports.some((r) => r.id === cur) ? cur : latest.id));
        setShareReportId((cur) => (cur && data.reports.some((r) => r.id === cur) ? cur : latest.id));
      }
    } finally {
      setLoading(false);
    }
  }, [id, flash]);

  useEffect(() => {
    void loadIncident();
    void api.GET("/admin/incidents/share-targets").then(({ data }) => {
      if (data) setShareTargets(data);
    });
  }, [loadIncident]);

  const autosave = useAutosave({
    enabled: !!detail && !!id,
    delayMs: 600,
    save: async () => {
      const current = draftRef.current;
      if (!current || !id) return { ok: true };
      const occurredIso = current.occurredAtLocal.trim()
        ? fromDatetimeLocal(current.occurredAtLocal)
        : undefined;
      if (current.occurredAtLocal.trim() && !occurredIso) {
        return { ok: false, error: "Enter a valid event date and time." };
      }
      const { data, error } = await api.PATCH("/admin/incidents/{id}", {
        params: { path: { id } },
        body: {
          title: current.title,
          incidentType: current.incidentType,
          status: current.status,
          ...(occurredIso ? { occurredAt: occurredIso } : {}),
          locationText: current.locationText,
          weatherText: current.weatherText,
          involvedPeople: current.involvedPeople.filter((p) => p.name.trim() !== ""),
          selectedAttachmentIds: current.selectedAttachmentIds,
          narrative: current.narrative,
          findings: current.findings,
          actionsTaken: current.actionsTaken,
          outcome: current.outcome,
          followUp: current.followUp,
        },
      });
      if (!data) {
        return { ok: false, error: serverMessage(error) ?? "Could not save incident changes." };
      }
      setDetail(data);
      return { ok: true };
    },
  });

  function patchDraft(patch: Partial<DraftState>, immediate = false) {
    if (!draftRef.current) return;
    const next = { ...draftRef.current, ...patch };
    updateDraftSync(next);
    if (immediate) void autosave.saveNow();
    else autosave.schedule();
  }

  function toggleEvidenceSelection(attId: string) {
    if (!draftRef.current) return;
    const exists = draftRef.current.selectedAttachmentIds.includes(attId);
    const nextIds = exists
      ? draftRef.current.selectedAttachmentIds.filter((x) => x !== attId)
      : [...draftRef.current.selectedAttachmentIds, attId];
    patchDraft({ selectedAttachmentIds: nextIds }, true);
  }

  function addPersonRow() {
    if (!draftRef.current) return;
    updateDraftSync({
      ...draftRef.current,
      involvedPeople: [...draftRef.current.involvedPeople, { name: "", role: "" }],
    });
  }

  function updatePersonRow(idx: number, patch: Partial<IncidentPerson>) {
    if (!draftRef.current) return;
    const rows = draftRef.current.involvedPeople.map((row, i) => (i === idx ? { ...row, ...patch } : row));
    patchDraft({ involvedPeople: rows });
  }

  function removePersonRow(idx: number) {
    if (!draftRef.current) return;
    const rows = draftRef.current.involvedPeople.filter((_, i) => i !== idx);
    patchDraft({ involvedPeople: rows }, true);
  }

  async function openEntryPicker() {
    const nextOpen = !showAddEntries;
    setShowAddEntries(nextOpen);
    if (!nextOpen) return;
    const { data } = await api.GET("/admin/log-entries");
    if (data && detail) {
      const linked = new Set(detail.entries.map((e) => e.id));
      setAvailableEntries(data.filter((e) => !linked.has(e.id) && !e.supersededAt));
      setLinkEntryIds([]);
    }
  }

  async function submitLinkEntries() {
    if (!id || linkEntryIds.length === 0) return;
    const { data, error } = await api.POST("/admin/incidents/{id}/entries", {
      params: { path: { id } },
      body: { logEntryIds: linkEntryIds },
    });
    if (!data) {
      flash.error(serverMessage(error) ?? "Could not link entries.");
      return;
    }
    setDetail(data);
    updateDraftSync(draftFromDetail(data));
    setShowAddEntries(false);
    setLinkEntryIds([]);
    flash.success("Linked observations to the incident timeline.");
  }

  async function unlinkEntry(entryId: string) {
    if (!id) return;
    const { data, error } = await api.DELETE("/admin/incidents/{id}/entries/{entryId}", {
      params: { path: { id, entryId } },
    });
    if (!data) {
      flash.error(serverMessage(error) ?? "Could not unlink entry.");
      return;
    }
    setDetail(data);
    updateDraftSync(draftFromDetail(data));
    flash.success("Removed entry from incident. The original log entry remains in the Logbook.");
  }

  async function uploadDirectEvidence(e: FormEvent) {
    e.preventDefault();
    if (!id || !evFile) {
      flash.error("Choose a photo or document file to upload.");
      return;
    }
    setUploadingEv(true);
    try {
      const fd = new FormData();
      fd.append("file", evFile);
      if (evCaption.trim()) fd.append("caption", evCaption.trim());
      if (evTag.trim()) fd.append("evidenceTag", evTag.trim());
      if (evLocation.trim()) fd.append("collectedLocation", evLocation.trim());
      const res = await postForm(apiPath(`/admin/incidents/${id}/evidence`), fd);
      if (!res.ok) {
        flash.error(res.message);
        return;
      }
      setEvFile(null);
      setEvCaption("");
      setEvTag("");
      setEvLocation("");
      flash.success("Attached evidence to the incident.");
      await loadIncident();
    } finally {
      setUploadingEv(false);
    }
  }

  async function submitCustodyTransfer(e: FormEvent) {
    e.preventDefault();
    if (!id) return;
    if (!custodyLabel.trim() || !custodyFrom.trim() || !custodyTo.trim()) {
      flash.error("Enter the item label, source custodian, and receiving custodian.");
      return;
    }
    setSavingCustody(true);
    try {
      const { data, error } = await api.POST("/admin/incidents/{id}/custody", {
        params: { path: { id } },
        body: {
          ...(custodyAttId ? { attachmentId: custodyAttId } : {}),
          itemLabel: custodyLabel.trim(),
          ...(custodyTag.trim() ? { evidenceTag: custodyTag.trim() } : {}),
          fromCustodian: custodyFrom.trim(),
          toCustodian: custodyTo.trim(),
          ...(custodyLocation.trim() ? { locationText: custodyLocation.trim() } : {}),
          ...(custodyNotes.trim() ? { notes: custodyNotes.trim() } : {}),
        },
      });
      if (!data) {
        flash.error(serverMessage(error) ?? "Could not record custody transfer.");
        return;
      }
      setCustodyAttId("");
      setCustodyLabel("");
      setCustodyTag("");
      setCustodyFrom("");
      setCustodyTo("");
      setCustodyLocation("");
      setCustodyNotes("");
      flash.success("Recorded chain-of-custody transfer.");
      await loadIncident();
    } finally {
      setSavingCustody(false);
    }
  }

  async function fileReport() {
    if (!id || !draftRef.current) return;
    const saved = await autosave.flush();
    if (!saved) return;
    setFiling(true);
    try {
      const { data, error } = await api.POST("/admin/incidents/{id}/reports", {
        params: { path: { id } },
        body: { selectedAttachmentIds: draftRef.current.selectedAttachmentIds },
      });
      if (!data) {
        flash.error(serverMessage(error) ?? "Could not file incident report.");
        return;
      }
      setDetail(data);
      updateDraftSync(draftFromDetail(data));
      if (data.reports.length > 0) {
        setActiveReportId(data.reports[0].id);
        setShareReportId(data.reports[0].id);
      }
      flash.success(`Filed report version v${data.reports[0]?.versionNumber ?? 1}.`);
    } finally {
      setFiling(false);
    }
  }

  const chosenShareReport = detail?.reports.find((r) => r.id === shareReportId) ?? detail?.reports[0];

  useEffect(() => {
    if (!chosenShareReport) {
      setShareAttachmentIds([]);
      return;
    }
    setShareAttachmentIds((prev) =>
      prev.filter((attId) => chosenShareReport.evidence.some((ev) => ev.id === attId)),
    );
  }, [chosenShareReport?.id]); // eslint-disable-line react-hooks/exhaustive-deps

  async function approveShare(e: FormEvent) {
    e.preventDefault();
    if (!id || !chosenShareReport || !shareRecipientId) {
      flash.error("Choose a filed report version and a recipient municipality.");
      return;
    }
    setSharing(true);
    try {
      const { data, error } = await api.POST("/admin/incidents/{id}/reports/{reportId}/shares", {
        params: { path: { id, reportId: chosenShareReport.id } },
        body: {
          recipientTenantId: shareRecipientId,
          selectedAttachmentIds: shareAttachmentIds,
          ...(shareNote.trim() ? { note: shareNote.trim() } : {}),
        },
      });
      if (!data) {
        flash.error(serverMessage(error) ?? "Could not approve share.");
        return;
      }
      setShareRecipientId("");
      setShareAttachmentIds([]);
      setShareNote("");
      flash.success(`Shared report with ${data.recipientTenantName}.`);
      await loadIncident();
    } finally {
      setSharing(false);
    }
  }

  async function revokeShare(shareId: string) {
    if (!id) return;
    const { data, error } = await api.POST("/admin/incidents/{id}/shares/{shareId}/revoke", {
      params: { path: { id, shareId } },
      body: { reason: "Access revoked by originating Admin." },
    });
    if (!data) {
      flash.error(serverMessage(error) ?? "Could not revoke share.");
      return;
    }
    flash.success(`Revoked ${data.recipientTenantName} access immediately.`);
    await loadIncident();
  }

  if (loading && !detail) {
    return (
      <DetailsLayout
        breadcrumb={{ parent: { to: "/console/incidents", label: "Incidents" }, current: "Incident", loading: true }}
        factsBox={<FactsBox ariaLabel="Incident overview" status="loading" title="Incident report" loadingMessage="Loading incident workspace…" />}
      />
    );
  }

  if (notFound || !detail || !draft) {
    return (
      <DetailsLayout
        breadcrumb={{ parent: { to: "/console/incidents", label: "Incidents" }, current: "Not found" }}
        factsBox={
          <FactsBox
            ariaLabel="Incident overview"
            status="error"
            title="Incident not found"
            errorMessage="This incident record does not exist in this municipality."
          />
        }
      />
    );
  }

  const activeReport = detail.reports.find((r) => r.id === activeReportId) ?? detail.reports[0] ?? null;

  return (
    <DetailsLayout
      breadcrumb={{
        parent: { to: "/console/incidents", label: "Incidents" },
        current: `${detail.incidentNumber} — ${draft.title || detail.title}`,
      }}
      actions={
        <div className="flex flex-wrap items-center gap-3">
          <SaveStatus status={autosave.status} error={autosave.error} onRetry={() => void autosave.retry()} />
          <Button onClick={() => void fileReport()} disabled={filing}>
            {filing
              ? "Filing…"
              : detail.reports.length === 0
                ? "File report"
                : "File supplemental report"}
          </Button>
        </div>
      }
      factsBox={
        <FactsBox
          ariaLabel="Incident overview"
          title={`${detail.incidentNumber} — ${draft.title || detail.title}`}
          subtitle={`${incidentTypeLabel(draft.incidentType)} · Created by ${detail.createdByName}`}
          statusGlyphs={[
            {
              key: "status",
              state: incidentTidelineState(draft.status),
              label: incidentStatusLabel(draft.status),
            },
          ]}
          facts={[
            { key: "number", label: "Number", value: detail.incidentNumber, mono: true },
            { key: "occurred", label: "Occurred", value: formatDateTime(detail.occurredAt), tabular: true },
            { key: "entries", label: "Observations", value: String(detail.entries.length), tabular: true },
            { key: "reports", label: "Filed versions", value: String(detail.reports.length), tabular: true },
          ]}
        />
      }
      left={
        <>
          <DetailsCard
            title="Incident draft details"
            headingId="incident-draft-heading"
            action={<SaveStatus status={autosave.status} error={autosave.error} onRetry={() => void autosave.retry()} />}
            className="space-y-3"
          >
            <div>
              <label htmlFor="inc-title" className="block text-xs font-medium text-tideline-slate">
                Title
              </label>
              <input
                id="inc-title"
                type="text"
                value={draft.title}
                onChange={(e) => patchDraft({ title: e.target.value })}
                className="mt-1 w-full rounded-lg border border-slate-300 px-3 py-1.5 text-sm"
              />
            </div>

            <div className="grid gap-3 sm:grid-cols-2">
              <div>
                <label htmlFor="inc-type" className="block text-xs font-medium text-tideline-slate">
                  Incident type
                </label>
                <select
                  id="inc-type"
                  value={draft.incidentType}
                  onChange={(e) => patchDraft({ incidentType: e.target.value as IncidentType }, true)}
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
                <label htmlFor="inc-status" className="block text-xs font-medium text-tideline-slate">
                  Status
                </label>
                <select
                  id="inc-status"
                  value={draft.status}
                  onChange={(e) => patchDraft({ status: e.target.value as IncidentStatus }, true)}
                  className="mt-1 w-full rounded-lg border border-slate-300 px-2.5 py-1.5 text-sm"
                >
                  {INCIDENT_STATUSES.map((s) => (
                    <option key={s.value} value={s.value}>
                      {s.label}
                    </option>
                  ))}
                </select>
              </div>
            </div>

            <div>
              <label htmlFor="inc-occurred" className="block text-xs font-medium text-tideline-slate">
                Event date and time
              </label>
              <input
                id="inc-occurred"
                type="datetime-local"
                value={draft.occurredAtLocal}
                onChange={(e) => patchDraft({ occurredAtLocal: e.target.value })}
                className="mt-1 w-full rounded-lg border border-slate-300 px-2.5 py-1.5 text-sm"
              />
            </div>

            <div>
              <label htmlFor="inc-location" className="block text-xs font-medium text-tideline-slate">
                Location
              </label>
              <input
                id="inc-location"
                type="text"
                value={draft.locationText}
                onChange={(e) => patchDraft({ locationText: e.target.value })}
                className="mt-1 w-full rounded-lg border border-slate-300 px-3 py-1.5 text-sm"
              />
            </div>

            <div>
              <label htmlFor="inc-weather" className="block text-xs font-medium text-tideline-slate">
                Weather and sea conditions
              </label>
              <input
                id="inc-weather"
                type="text"
                value={draft.weatherText}
                onChange={(e) => patchDraft({ weatherText: e.target.value })}
                className="mt-1 w-full rounded-lg border border-slate-300 px-3 py-1.5 text-sm"
              />
            </div>

            <div>
              <label htmlFor="inc-narrative" className="block text-xs font-medium text-tideline-slate">
                Narrative
              </label>
              <textarea
                id="inc-narrative"
                rows={4}
                value={draft.narrative}
                onChange={(e) => patchDraft({ narrative: e.target.value })}
                className="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm"
              />
            </div>

            <div>
              <label htmlFor="inc-findings" className="block text-xs font-medium text-tideline-slate">
                Findings
              </label>
              <textarea
                id="inc-findings"
                rows={2}
                value={draft.findings}
                onChange={(e) => patchDraft({ findings: e.target.value })}
                className="mt-1 w-full rounded-lg border border-slate-300 px-3 py-1.5 text-sm"
              />
            </div>

            <div>
              <label htmlFor="inc-actions" className="block text-xs font-medium text-tideline-slate">
                Actions taken
              </label>
              <textarea
                id="inc-actions"
                rows={2}
                value={draft.actionsTaken}
                onChange={(e) => patchDraft({ actionsTaken: e.target.value })}
                className="mt-1 w-full rounded-lg border border-slate-300 px-3 py-1.5 text-sm"
              />
            </div>

            <div>
              <label htmlFor="inc-outcome" className="block text-xs font-medium text-tideline-slate">
                Outcome
              </label>
              <textarea
                id="inc-outcome"
                rows={2}
                value={draft.outcome}
                onChange={(e) => patchDraft({ outcome: e.target.value })}
                className="mt-1 w-full rounded-lg border border-slate-300 px-3 py-1.5 text-sm"
              />
            </div>

            <div>
              <label htmlFor="inc-followup" className="block text-xs font-medium text-tideline-slate">
                Follow-up
              </label>
              <textarea
                id="inc-followup"
                rows={2}
                value={draft.followUp}
                onChange={(e) => patchDraft({ followUp: e.target.value })}
                className="mt-1 w-full rounded-lg border border-slate-300 px-3 py-1.5 text-sm"
              />
            </div>
          </DetailsCard>

          <DetailsCard
            title="People involved"
            headingId="incident-people-heading"
            action={
              <Button type="button" size="sm" variant="secondary" onClick={addPersonRow}>
                Add person
              </Button>
            }
            className="space-y-3"
          >
            <p className="text-xs text-tideline-muted">
              Linking a customer or listing involved people never sends an email or grants access.
            </p>
            {draft.involvedPeople.length === 0 ? (
              <p className="text-xs text-tideline-muted">No involved people recorded yet.</p>
            ) : (
              draft.involvedPeople.map((person, idx) => (
                <div key={idx} className="space-y-2 rounded-lg border border-tideline-line bg-tideline-deep p-2.5 text-xs">
                  <div className="grid gap-2 sm:grid-cols-2">
                    <input
                      type="text"
                      placeholder="Full name"
                      aria-label={`Person ${idx + 1} name`}
                      value={person.name}
                      onChange={(e) => updatePersonRow(idx, { name: e.target.value })}
                      className="rounded border border-slate-300 bg-white px-2 py-1"
                    />
                    <input
                      type="text"
                      placeholder="Role (operator, witness…)"
                      aria-label={`Person ${idx + 1} role`}
                      value={person.role}
                      onChange={(e) => updatePersonRow(idx, { role: e.target.value })}
                      className="rounded border border-slate-300 bg-white px-2 py-1"
                    />
                  </div>
                  <div className="grid gap-2 sm:grid-cols-2">
                    <input
                      type="text"
                      placeholder="Phone"
                      value={person.phone ?? ""}
                      onChange={(e) => updatePersonRow(idx, { phone: e.target.value })}
                      className="rounded border border-slate-300 bg-white px-2 py-1"
                    />
                    <input
                      type="email"
                      placeholder="Email"
                      value={person.email ?? ""}
                      onChange={(e) => updatePersonRow(idx, { email: e.target.value })}
                      className="rounded border border-slate-300 bg-white px-2 py-1"
                    />
                  </div>
                  <div className="flex justify-end">
                    <button
                      type="button"
                      onClick={() => removePersonRow(idx)}
                      className="text-red-700 hover:underline"
                    >
                      Remove
                    </button>
                  </div>
                </div>
              ))
            )}
          </DetailsCard>
        </>
      }
      right={
        <>
          <DetailsCard
            title="Timeline"
            headingId="incident-timeline-heading"
            action={
              <Button type="button" size="sm" variant="secondary" onClick={() => void openEntryPicker()}>
                {showAddEntries ? "Close picker" : "Add entries"}
              </Button>
            }
            className="space-y-3"
          >
            {showAddEntries && (
              <div className="space-y-2 rounded-lg border border-tideline-line bg-tideline-deep p-3">
                <p className="text-xs font-medium text-tideline-abyss">
                  Choose harbor log observations to link into this incident timeline:
                </p>
                {availableEntries.length === 0 ? (
                  <p className="text-xs text-tideline-muted">No unlinked active log entries available.</p>
                ) : (
                  <div className="max-h-48 space-y-1.5 overflow-y-auto">
                    {availableEntries.map((cand) => (
                      <label key={cand.id} className="flex items-start gap-2 text-xs">
                        <input
                          type="checkbox"
                          checked={linkEntryIds.includes(cand.id)}
                          onChange={() =>
                            setLinkEntryIds((prev) =>
                              prev.includes(cand.id) ? prev.filter((x) => x !== cand.id) : [...prev, cand.id],
                            )
                          }
                          className="mt-0.5"
                        />
                        <span>
                          <strong>{cand.authorName}</strong> ({formatDateTime(cand.occurredAt)}):{" "}
                          {cand.note || "Photo/document observation"}
                        </span>
                      </label>
                    ))}
                  </div>
                )}
                <div className="flex justify-end">
                  <Button
                    type="button"
                    size="sm"
                    disabled={linkEntryIds.length === 0}
                    onClick={() => void submitLinkEntries()}
                  >
                    Link selected
                  </Button>
                </div>
              </div>
            )}

            {detail.entries.length === 0 ? (
              <p className="text-sm text-tideline-muted">No linked log entries yet.</p>
            ) : (
              <ol className="space-y-3">
                {detail.entries.map((entry) => (
                  <li key={entry.id} className="rounded-lg border border-tideline-line bg-white p-3">
                    <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="rounded-full bg-tideline-shoal px-2 py-0.5 font-medium text-tideline-abyss">
                          {entryTypeLabel(entry.entryType)}
                        </span>
                        <span className="font-medium text-tideline-abyss">{entry.authorName}</span>
                        <span className="tideline-tabular text-tideline-slate">
                          {formatDateTime(entry.occurredAt)}
                        </span>
                        {entry.locationText && (
                          <span className="text-tideline-muted">· {entry.locationText}</span>
                        )}
                      </div>
                      <button
                        type="button"
                        onClick={() => void unlinkEntry(entry.id)}
                        className="text-xs font-medium text-red-700 hover:underline"
                      >
                        Remove from incident
                      </button>
                    </div>
                    <p className="mt-1.5 text-sm text-tideline-abyss">
                      {entry.note || (
                        <span className="italic text-tideline-muted">Photo or document observation (no note)</span>
                      )}
                    </p>
                    {entry.subjects.length > 0 && (
                      <div className="mt-2 flex flex-wrap gap-1.5">
                        {entry.subjects.map((sub) => {
                          const to = normalizeSubjectLink(sub.link);
                          return to ? (
                            <Link
                              key={`${sub.kind}-${sub.id}`}
                              to={to}
                              className="rounded-full border border-tideline-line bg-tideline-deep px-2 py-0.5 text-xs hover:underline"
                            >
                              {sub.kind}: {sub.label || sub.id}
                            </Link>
                          ) : (
                            <span
                              key={`${sub.kind}-${sub.id}`}
                              className="rounded-full border border-tideline-line bg-tideline-deep px-2 py-0.5 text-xs"
                            >
                              {sub.kind}: {sub.label || sub.id}
                            </span>
                          );
                        })}
                      </div>
                    )}
                    <EvidenceGallery attachments={entry.attachments} />
                  </li>
                ))}
              </ol>
            )}
          </DetailsCard>

          <DetailsCard title="Evidence & custody" headingId="incident-evidence-heading" className="space-y-4">
            <div className="space-y-2">
              <h3 className="text-xs font-semibold uppercase tracking-wide text-tideline-muted">
                Selected report evidence
              </h3>
              {detail.attachments.length === 0 ? (
                <p className="text-xs text-tideline-muted">
                  No attachments yet. Add files to linked log entries or attach direct incident evidence below.
                </p>
              ) : (
                <div className="space-y-2">
                  {detail.attachments.map((att) => {
                    const checked = draft.selectedAttachmentIds.includes(att.id);
                    const href = att.downloadUrl ?? undefined;
                    return (
                      <div
                        key={att.id}
                        className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-tideline-line bg-white p-2.5 text-xs"
                      >
                        <label className="flex min-w-0 items-center gap-2">
                          <input
                            type="checkbox"
                            checked={checked}
                            onChange={() => toggleEvidenceSelection(att.id)}
                          />
                          <div className="min-w-0">
                            {href ? (
                              <a
                                href={href}
                                target="_blank"
                                rel="noreferrer"
                                className="font-medium text-tideline-abyss underline hover:text-tideline-magenta-hover"
                              >
                                {att.caption || att.originalFilename}
                              </a>
                            ) : (
                              <span className="font-medium text-tideline-abyss">
                                {att.caption || att.originalFilename}
                              </span>
                            )}
                            <div className="text-tideline-muted">
                              {att.evidenceTag ? `${att.evidenceTag} · ` : ""}
                              {formatFileSize(att.sizeBytes)}
                              {att.collectedByName ? ` · Collected by ${att.collectedByName}` : ""}
                              {att.collectedLocation ? ` at ${att.collectedLocation}` : ""}
                            </div>
                          </div>
                        </label>
                        <span className="text-tideline-muted">{att.kind}</span>
                      </div>
                    );
                  })}
                </div>
              )}
            </div>

            <form
              onSubmit={(e) => void uploadDirectEvidence(e)}
              className="space-y-2 rounded-lg border border-tideline-line bg-tideline-deep p-3"
            >
              <h3 className="text-xs font-semibold text-tideline-abyss">Add photo or document</h3>
              <div className="grid gap-2 sm:grid-cols-2">
                <input
                  type="file"
                  aria-label="Incident evidence file"
                  accept="image/jpeg,image/png,image/webp,application/pdf,text/plain,text/csv"
                  onChange={(e) => setEvFile(e.target.files?.[0] ?? null)}
                  className="text-xs"
                />
                <input
                  type="text"
                  placeholder="Caption"
                  value={evCaption}
                  onChange={(e) => setEvCaption(e.target.value)}
                  className="rounded border border-slate-300 bg-white px-2 py-1 text-xs"
                />
                <input
                  type="text"
                  placeholder="Evidence tag (EV-201)"
                  value={evTag}
                  onChange={(e) => setEvTag(e.target.value)}
                  className="rounded border border-slate-300 bg-white px-2 py-1 text-xs"
                />
                <input
                  type="text"
                  placeholder="Collection location"
                  value={evLocation}
                  onChange={(e) => setEvLocation(e.target.value)}
                  className="rounded border border-slate-300 bg-white px-2 py-1 text-xs"
                />
              </div>
              <div className="flex justify-end">
                <Button type="submit" size="sm" disabled={uploadingEv}>
                  {uploadingEv ? "Uploading…" : "Attach evidence"}
                </Button>
              </div>
            </form>

            <div className="space-y-2">
              <h3 className="text-xs font-semibold uppercase tracking-wide text-tideline-muted">
                Chain of custody
              </h3>
              {detail.custodyTransfers.length === 0 ? (
                <p className="text-xs text-tideline-muted">No custody transfers recorded.</p>
              ) : (
                <ul className="space-y-2 text-xs">
                  {detail.custodyTransfers.map((ct) => (
                    <li key={ct.id} className="rounded-lg border border-tideline-line bg-white p-2.5">
                      <div className="font-medium text-tideline-abyss">
                        {ct.itemLabel} {ct.evidenceTag ? `(${ct.evidenceTag})` : ""}
                      </div>
                      <div className="text-tideline-slate">
                        {ct.fromCustodian} → {ct.toCustodian} · {formatDateTime(ct.transferredAt)}
                        {ct.locationText ? ` · ${ct.locationText}` : ""}
                      </div>
                      {ct.notes && <div className="text-tideline-muted">{ct.notes}</div>}
                    </li>
                  ))}
                </ul>
              )}

              <form
                onSubmit={(e) => void submitCustodyTransfer(e)}
                className="space-y-2 rounded-lg border border-tideline-line bg-tideline-deep p-3"
              >
                <h4 className="text-xs font-semibold text-tideline-abyss">Record custody transfer</h4>
                <div className="grid gap-2 sm:grid-cols-2">
                  <select
                    aria-label="Related evidence attachment"
                    value={custodyAttId}
                    onChange={(e) => setCustodyAttId(e.target.value)}
                    className="rounded border border-slate-300 bg-white px-2 py-1 text-xs"
                  >
                    <option value="">Physical item / no attachment</option>
                    {detail.attachments.map((a) => (
                      <option key={a.id} value={a.id}>
                        {a.evidenceTag ? `${a.evidenceTag} · ` : ""}
                        {a.originalFilename}
                      </option>
                    ))}
                  </select>
                  <input
                    type="text"
                    placeholder="Item label"
                    value={custodyLabel}
                    onChange={(e) => setCustodyLabel(e.target.value)}
                    className="rounded border border-slate-300 bg-white px-2 py-1 text-xs"
                  />
                  <input
                    type="text"
                    placeholder="From custodian"
                    value={custodyFrom}
                    onChange={(e) => setCustodyFrom(e.target.value)}
                    className="rounded border border-slate-300 bg-white px-2 py-1 text-xs"
                  />
                  <input
                    type="text"
                    placeholder="To custodian"
                    value={custodyTo}
                    onChange={(e) => setCustodyTo(e.target.value)}
                    className="rounded border border-slate-300 bg-white px-2 py-1 text-xs"
                  />
                  <input
                    type="text"
                    placeholder="Evidence tag"
                    value={custodyTag}
                    onChange={(e) => setCustodyTag(e.target.value)}
                    className="rounded border border-slate-300 bg-white px-2 py-1 text-xs"
                  />
                  <input
                    type="text"
                    placeholder="Transfer location"
                    value={custodyLocation}
                    onChange={(e) => setCustodyLocation(e.target.value)}
                    className="rounded border border-slate-300 bg-white px-2 py-1 text-xs"
                  />
                </div>
                <input
                  type="text"
                  placeholder="Custody notes"
                  value={custodyNotes}
                  onChange={(e) => setCustodyNotes(e.target.value)}
                  className="w-full rounded border border-slate-300 bg-white px-2 py-1 text-xs"
                />
                <div className="flex justify-end">
                  <Button type="submit" size="sm" disabled={savingCustody}>
                    {savingCustody ? "Recording…" : "Record custody transfer"}
                  </Button>
                </div>
              </form>
            </div>
          </DetailsCard>

          <DetailsCard title="Filed reports" headingId="incident-filed-reports-heading" className="space-y-3">
            {detail.reports.length === 0 ? (
              <p className="text-sm text-tideline-muted">
                No filed reports yet. File a report when ready to freeze an immutable version.
              </p>
            ) : (
              <>
                <div className="flex flex-wrap gap-2">
                  {detail.reports.map((rep) => (
                    <button
                      key={rep.id}
                      type="button"
                      onClick={() => setActiveReportId(rep.id)}
                      className={`rounded-lg border px-3 py-1 text-xs font-medium ${
                        activeReport?.id === rep.id
                          ? "border-tideline-abyss bg-tideline-abyss text-white"
                          : "border-tideline-line bg-white text-tideline-abyss hover:bg-tideline-fog"
                      }`}
                    >
                      v{rep.versionNumber} · {rep.reportKind}
                    </button>
                  ))}
                </div>

                {activeReport && (
                  <div className="space-y-3 rounded-xl border border-tideline-line bg-tideline-deep p-3.5 text-sm">
                    <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-tideline-slate">
                      <span>
                        <strong>
                          v{activeReport.versionNumber} ({activeReport.reportKind})
                        </strong>{" "}
                        filed by {activeReport.filedByName}
                      </span>
                      <span className="tideline-tabular">{formatDateTime(activeReport.filedAt)}</span>
                    </div>
                    <div>
                      <div className="text-xs font-semibold text-tideline-muted">Frozen narrative</div>
                      <p className="mt-1 whitespace-pre-wrap text-tideline-abyss">{activeReport.narrative}</p>
                    </div>
                    {activeReport.findings && (
                      <div>
                        <div className="text-xs font-semibold text-tideline-muted">Findings</div>
                        <p className="mt-0.5 text-tideline-slate">{activeReport.findings}</p>
                      </div>
                    )}
                    {activeReport.actionsTaken && (
                      <div>
                        <div className="text-xs font-semibold text-tideline-muted">Actions taken</div>
                        <p className="mt-0.5 text-tideline-slate">{activeReport.actionsTaken}</p>
                      </div>
                    )}
                    {activeReport.outcome && (
                      <div>
                        <div className="text-xs font-semibold text-tideline-muted">Outcome</div>
                        <p className="mt-0.5 text-tideline-slate">{activeReport.outcome}</p>
                      </div>
                    )}
                    <div className="text-xs text-tideline-muted">
                      Frozen snapshot: {activeReport.timeline.length} timeline entries ·{" "}
                      {activeReport.evidence.length} selected evidence items · {activeReport.custody.length}{" "}
                      custody records.
                    </div>
                    <EvidenceGallery attachments={activeReport.evidence} />
                  </div>
                )}
              </>
            )}
          </DetailsCard>

          <DetailsCard title="Cross-municipality sharing" headingId="incident-sharing-heading" className="space-y-3">
            {detail.reports.length === 0 ? (
              <p className="text-sm text-tideline-muted">
                File an initial report version before sharing with another municipality.
              </p>
            ) : (
              <>
                <form
                  onSubmit={(e) => void approveShare(e)}
                  className="space-y-3 rounded-lg border border-tideline-line bg-tideline-deep p-3"
                >
                  <p className="text-xs text-tideline-slate">
                    Recipients see only the approved filed version and selected evidence. They never see
                    your Logbook or later drafts.
                  </p>
                  <div className="grid gap-2 sm:grid-cols-2">
                    <div>
                      <label htmlFor="share-report-version" className="block text-xs font-medium text-tideline-slate">
                        Filed report version
                      </label>
                      <select
                        id="share-report-version"
                        value={chosenShareReport?.id ?? ""}
                        onChange={(e) => setShareReportId(e.target.value)}
                        className="mt-1 w-full rounded border border-slate-300 bg-white px-2 py-1 text-xs"
                      >
                        {detail.reports.map((rep) => (
                          <option key={rep.id} value={rep.id}>
                            v{rep.versionNumber} ({rep.reportKind})
                          </option>
                        ))}
                      </select>
                    </div>
                    <div>
                      <label htmlFor="share-recipient-town" className="block text-xs font-medium text-tideline-slate">
                        Recipient municipality
                      </label>
                      <select
                        id="share-recipient-town"
                        value={shareRecipientId}
                        onChange={(e) => setShareRecipientId(e.target.value)}
                        className="mt-1 w-full rounded border border-slate-300 bg-white px-2 py-1 text-xs"
                      >
                        <option value="">Choose a municipality…</option>
                        {shareTargets.map((tgt) => (
                          <option key={tgt.id} value={tgt.id}>
                            {tgt.name}
                          </option>
                        ))}
                      </select>
                    </div>
                  </div>

                  {chosenShareReport && chosenShareReport.evidence.length > 0 && (
                    <div className="space-y-1">
                      <div className="text-xs font-medium text-tideline-slate">
                        Select evidence to share
                      </div>
                      {chosenShareReport.evidence.map((ev) => (
                        <label key={ev.id} className="flex items-center gap-2 text-xs">
                          <input
                            type="checkbox"
                            checked={shareAttachmentIds.includes(ev.id)}
                            onChange={() =>
                              setShareAttachmentIds((prev) =>
                                prev.includes(ev.id)
                                  ? prev.filter((x) => x !== ev.id)
                                  : [...prev, ev.id],
                              )
                            }
                          />
                          <span>
                            {ev.caption || ev.originalFilename}
                            {ev.evidenceTag ? ` (${ev.evidenceTag})` : ""}
                          </span>
                        </label>
                      ))}
                    </div>
                  )}

                  <div>
                    <label htmlFor="share-note" className="block text-xs font-medium text-tideline-slate">
                      Approval note
                    </label>
                    <input
                      id="share-note"
                      type="text"
                      value={shareNote}
                      onChange={(e) => setShareNote(e.target.value)}
                      placeholder="Optional context for recipient harbormasters"
                      className="mt-1 w-full rounded border border-slate-300 bg-white px-2.5 py-1 text-xs"
                    />
                  </div>
                  <div className="flex justify-end">
                    <Button type="submit" size="sm" disabled={sharing}>
                      {sharing ? "Sharing…" : "Approve share"}
                    </Button>
                  </div>
                </form>

                {detail.shares.length > 0 && (
                  <ul className="space-y-2 text-xs">
                    {detail.shares.map((sh) => (
                      <li
                        key={sh.id}
                        className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-tideline-line bg-white p-2.5"
                      >
                        <div>
                          <div className="font-medium text-tideline-abyss">
                            {sh.recipientTenantName} · v{sh.versionNumber} ({sh.reportKind})
                          </div>
                          <div className="text-tideline-slate">
                            Status: <strong>{sh.status}</strong> · Approved by {sh.approvedByName}{" "}
                            {formatDateTime(sh.approvedAt)} · {sh.selectedAttachmentIds.length} evidence item
                            {sh.selectedAttachmentIds.length === 1 ? "" : "s"}
                          </div>
                          {sh.status === "revoked" && sh.revokedAt && (
                            <div className="text-red-700">
                              Revoked by {sh.revokedByName} on {formatDateTime(sh.revokedAt)}
                              {sh.revokeReason ? `: ${sh.revokeReason}` : ""}
                            </div>
                          )}
                        </div>
                        {sh.status === "active" && (
                          <Button
                            type="button"
                            size="sm"
                            variant="secondary"
                            onClick={() => void revokeShare(sh.id)}
                          >
                            Revoke access
                          </Button>
                        )}
                      </li>
                    ))}
                  </ul>
                )}
              </>
            )}
          </DetailsCard>
        </>
      }
    />
  );
}
