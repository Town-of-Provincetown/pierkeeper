import { useCallback, useEffect, useState, type FormEvent } from "react";
import { Link, useNavigate } from "react-router";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { serverMessage } from "../lib/apiCall";
import { apiPath } from "../lib/appBase";
import { postForm } from "../lib/postForm";
import { Button } from "../ui/Button";
import { Card } from "../ui/Card";
import { LogEntryComposer } from "./LogEntryComposer";
import {
  ENTRY_TYPES,
  entryTypeLabel,
  formatDateTime,
  formatFileSize,
  fromDatetimeLocal,
  toDatetimeLocal,
} from "./labels";
import type { IncidentSummary, LogEntry, LogEntryType } from "./types";

function normalizeSubjectLink(link?: string | null): string | null {
  if (!link) return null;
  const trimmed = link.trim();
  if (!trimmed.startsWith("/")) return null;
  if (trimmed.startsWith("/admin/")) return `/console/${trimmed.slice("/admin/".length)}`;
  return trimmed.startsWith("/console/") ? trimmed : null;
}

export function EvidenceGallery({ attachments }: { attachments: LogEntry["attachments"] }) {
  if (attachments.length === 0) return null;
  return (
    <div className="mt-2 flex flex-wrap gap-2">
      {attachments.map((att) => {
        const href = att.downloadUrl ?? undefined;
        return (
          <div
            key={att.id}
            className="flex items-center gap-2 rounded-lg border border-tideline-line bg-tideline-deep p-2 text-xs"
          >
            {att.kind === "photo" && (att.thumbUrl || href) && (
              <a
                href={href}
                target="_blank"
                rel="noreferrer"
                className="block h-12 w-16 shrink-0 overflow-hidden rounded border border-tideline-line bg-tideline-fog"
              >
                <img
                  src={att.thumbUrl || href}
                  alt={att.caption || att.originalFilename || "Evidence photo"}
                  className="h-full w-full object-cover"
                />
              </a>
            )}
            <div className="min-w-0">
              {href ? (
                <a
                  href={href}
                  target="_blank"
                  rel="noreferrer"
                  className="block truncate font-medium text-tideline-abyss underline hover:text-tideline-magenta-hover"
                >
                  {att.caption || att.originalFilename || "Evidence file"}
                </a>
              ) : (
                <span className="block truncate font-medium text-tideline-abyss">
                  {att.caption || att.originalFilename || "Evidence file"}
                </span>
              )}
              <div className="text-tideline-muted">
                {att.evidenceTag ? `${att.evidenceTag} · ` : ""}
                {formatFileSize(att.sizeBytes)}
                {att.collectedByName ? ` · ${att.collectedByName}` : ""}
              </div>
              {att.collectedLocation && (
                <div className="text-tideline-muted">Collected at {att.collectedLocation}</div>
              )}
            </div>
          </div>
        );
      })}
    </div>
  );
}

export function StaffLogPanel({ onActivityChanged }: { onActivityChanged?: () => void }) {
  const navigate = useNavigate();
  const flash = useFlash();

  const [entries, setEntries] = useState<LogEntry[]>([]);
  const [loading, setLoading] = useState(true);
  const [showComposer, setShowComposer] = useState(false);

  const [filterType, setFilterType] = useState<string>("");
  const [searchQ, setSearchQ] = useState("");
  const [includeSuperseded, setIncludeSuperseded] = useState(false);

  const [selectedIds, setSelectedIds] = useState<string[]>([]);
  const [incidents, setIncidents] = useState<IncidentSummary[]>([]);
  const [targetIncidentId, setTargetIncidentId] = useState("");
  const [newIncidentTitle, setNewIncidentTitle] = useState("");
  const [actionBusy, setActionBusy] = useState(false);

  const [editingEntryId, setEditingEntryId] = useState<string | null>(null);
  const [editOccurred, setEditOccurred] = useState("");
  const [editLocation, setEditLocation] = useState("");

  const [addingEvidenceId, setAddingEvidenceId] = useState<string | null>(null);
  const [evidenceFile, setEvidenceFile] = useState<File | null>(null);
  const [evidenceCaption, setEvidenceCaption] = useState("");
  const [evidenceTag, setEvidenceTag] = useState("");
  const [evidenceLocation, setEvidenceLocation] = useState("");

  const [correctingEntryId, setCorrectingEntryId] = useState<string | null>(null);
  const [correctionNote, setCorrectionNote] = useState("");
  const [correctionLocation, setCorrectionLocation] = useState("");
  const [correctionOccurred, setCorrectionOccurred] = useState("");

  const loadEntries = useCallback(async () => {
    setLoading(true);
    try {
      const { data, error } = await api.GET("/admin/log-entries", {
        params: {
          query: {
            ...(filterType ? { entryType: filterType as LogEntryType } : {}),
            ...(searchQ.trim() ? { q: searchQ.trim() } : {}),
            ...(includeSuperseded ? { includeSuperseded: true } : {}),
          },
        },
      });
      if (!data) {
        flash.error(serverMessage(error) ?? "Could not load harbor log entries.");
        return;
      }
      setEntries(data);
    } finally {
      setLoading(false);
    }
  }, [filterType, searchQ, includeSuperseded, flash]);

  useEffect(() => {
    void loadEntries();
  }, [loadEntries]);

  useEffect(() => {
    if (selectedIds.length === 0) return;
    void api.GET("/admin/incidents").then(({ data }) => {
      if (data) setIncidents(data);
    });
  }, [selectedIds.length]);

  function toggleSelected(id: string) {
    setSelectedIds((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]));
  }

  function startEdit(entry: LogEntry) {
    setEditingEntryId(entry.id);
    setEditOccurred(toDatetimeLocal(entry.occurredAt));
    setEditLocation(entry.locationText || "");
    setAddingEvidenceId(null);
    setCorrectingEntryId(null);
  }

  async function saveEdit(e: FormEvent, entryId: string) {
    e.preventDefault();
    const iso = editOccurred.trim() ? fromDatetimeLocal(editOccurred) : null;
    if (editOccurred.trim() && !iso) {
      flash.error("Enter a valid event date and time.");
      return;
    }
    const { data, error } = await api.PATCH("/admin/log-entries/{id}", {
      params: { path: { id: entryId } },
      body: {
        ...(iso ? { occurredAt: iso } : {}),
        locationText: editLocation.trim(),
      },
    });
    if (!data) {
      flash.error(serverMessage(error) ?? "Could not update log entry.");
      return;
    }
    setEntries((prev) => prev.map((row) => (row.id === entryId ? data : row)));
    setEditingEntryId(null);
    flash.success("Updated log entry details.");
    onActivityChanged?.();
  }

  async function uploadEvidence(e: FormEvent, entryId: string) {
    e.preventDefault();
    if (!evidenceFile) {
      flash.error("Choose a photo or document file to attach.");
      return;
    }
    const fd = new FormData();
    fd.append("file", evidenceFile);
    if (evidenceCaption.trim()) fd.append("caption", evidenceCaption.trim());
    if (evidenceTag.trim()) fd.append("evidenceTag", evidenceTag.trim());
    if (evidenceLocation.trim()) fd.append("collectedLocation", evidenceLocation.trim());
    const res = await postForm(apiPath(`/admin/log-entries/${entryId}/evidence`), fd);
    if (!res.ok) {
      flash.error(res.message);
      return;
    }
    setAddingEvidenceId(null);
    setEvidenceFile(null);
    setEvidenceCaption("");
    setEvidenceTag("");
    setEvidenceLocation("");
    flash.success("Attached evidence to the log entry.");
    await loadEntries();
    onActivityChanged?.();
  }

  async function submitCorrection(e: FormEvent, entry: LogEntry) {
    e.preventDefault();
    const trimmed = correctionNote.trim();
    if (!trimmed) {
      flash.error("Enter the corrected observation note.");
      return;
    }
    const iso = correctionOccurred.trim() ? fromDatetimeLocal(correctionOccurred) : null;
    const { data, error } = await api.POST("/admin/log-entries/{id}/correct", {
      params: { path: { id: entry.id } },
      body: {
        entryType: entry.entryType,
        note: trimmed,
        locationText: correctionLocation.trim() || entry.locationText,
        ...(iso ? { occurredAt: iso } : { occurredAt: entry.occurredAt }),
      },
    });
    if (!data) {
      flash.error(serverMessage(error) ?? "Could not record correction.");
      return;
    }
    setCorrectingEntryId(null);
    setCorrectionNote("");
    flash.success("Recorded correction entry.");
    await loadEntries();
    onActivityChanged?.();
  }

  async function startIncident() {
    if (selectedIds.length === 0) return;
    setActionBusy(true);
    try {
      const first = entries.find((e) => selectedIds.includes(e.id));
      const fallbackTitle = first?.note
        ? first.note.slice(0, 72)
        : `Harbor incident (${new Date().toLocaleDateString()})`;
      const title = newIncidentTitle.trim() || fallbackTitle;
      const { data, error } = await api.POST("/admin/incidents", {
        body: {
          title,
          incidentType: "other",
          locationText: first?.locationText || "",
          logEntryIds: selectedIds,
        },
      });
      if (!data) {
        flash.error(serverMessage(error) ?? "Could not start incident.");
        return;
      }
      flash.success(`Started incident ${data.incidentNumber}.`);
      onActivityChanged?.();
      navigate(`/console/incidents/${data.id}`);
    } finally {
      setActionBusy(false);
    }
  }

  async function linkToExistingIncident() {
    if (selectedIds.length === 0 || !targetIncidentId) return;
    setActionBusy(true);
    try {
      const { data, error } = await api.POST("/admin/incidents/{id}/entries", {
        params: { path: { id: targetIncidentId } },
        body: { logEntryIds: selectedIds },
      });
      if (!data) {
        flash.error(serverMessage(error) ?? "Could not add entries to incident.");
        return;
      }
      setSelectedIds([]);
      setTargetIncidentId("");
      flash.success(`Added observations to ${data.incidentNumber}.`);
      await loadEntries();
      onActivityChanged?.();
    } finally {
      setActionBusy(false);
    }
  }

  return (
    <Card className="mb-5 border border-tideline-line bg-tideline-paper p-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 className="text-base font-semibold text-tideline-abyss">Harbor observations</h2>
          <p className="text-xs text-tideline-slate">
            Record patrols, assists, enforcement, and photos without opening an incident.
          </p>
        </div>
        <Button onClick={() => setShowComposer((v) => !v)}>
          {showComposer ? "Close composer" : "Log entry"}
        </Button>
      </div>

      {showComposer && (
        <div className="mt-4">
          <LogEntryComposer
            onCreated={() => {
              setShowComposer(false);
              void loadEntries();
              onActivityChanged?.();
            }}
            onCancel={() => setShowComposer(false)}
          />
        </div>
      )}

      <div className="mt-4 flex flex-wrap items-center gap-2 border-b border-tideline-line pb-3">
        <input
          type="search"
          aria-label="Search harbor observations"
          value={searchQ}
          onChange={(e) => setSearchQ(e.target.value)}
          placeholder="Search notes, location, staff…"
          className="min-w-48 flex-1 rounded-lg border border-tideline-line bg-white px-3 py-1.5 text-sm text-tideline-abyss"
        />
        <select
          aria-label="Filter observation type"
          value={filterType}
          onChange={(e) => setFilterType(e.target.value)}
          className="rounded-lg border border-tideline-line bg-white px-2.5 py-1.5 text-sm text-tideline-abyss"
        >
          <option value="">All entry types</option>
          {ENTRY_TYPES.map((t) => (
            <option key={t.value} value={t.value}>
              {t.label}
            </option>
          ))}
        </select>
        <label className="inline-flex items-center gap-1.5 text-xs text-tideline-slate">
          <input
            type="checkbox"
            checked={includeSuperseded}
            onChange={(e) => setIncludeSuperseded(e.target.checked)}
          />
          Include superseded
        </label>
      </div>

      {selectedIds.length > 0 && (
        <div className="mt-3 flex flex-wrap items-center justify-between gap-3 rounded-lg border border-tideline-magenta/30 bg-[#FBF0F6] p-3">
          <div className="text-xs font-medium text-tideline-abyss">
            {selectedIds.length} observation{selectedIds.length === 1 ? "" : "s"} selected
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <input
              type="text"
              value={newIncidentTitle}
              onChange={(e) => setNewIncidentTitle(e.target.value)}
              placeholder="Optional incident title"
              aria-label="New incident title"
              className="rounded-lg border border-tideline-line bg-white px-2.5 py-1 text-xs"
            />
            <Button size="sm" onClick={() => void startIncident()} disabled={actionBusy}>
              Start incident
            </Button>
            {incidents.length > 0 && (
              <>
                <select
                  aria-label="Existing incident"
                  value={targetIncidentId}
                  onChange={(e) => setTargetIncidentId(e.target.value)}
                  className="rounded-lg border border-tideline-line bg-white px-2 py-1 text-xs"
                >
                  <option value="">Choose incident…</option>
                  {incidents.map((inc) => (
                    <option key={inc.id} value={inc.id}>
                      {inc.incidentNumber} · {inc.title}
                    </option>
                  ))}
                </select>
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={!targetIncidentId || actionBusy}
                  onClick={() => void linkToExistingIncident()}
                >
                  Add to incident
                </Button>
              </>
            )}
          </div>
        </div>
      )}

      <div className="mt-3 space-y-3">
        {loading ? (
          <p className="text-sm text-tideline-muted">Loading harbor observations…</p>
        ) : entries.length === 0 ? (
          <p className="text-sm text-tideline-muted">
            No staff observations yet. Select Log entry to record patrols, assists, or photos.
          </p>
        ) : (
          entries.map((entry) => {
            const isSelected = selectedIds.includes(entry.id);
            return (
              <div
                key={entry.id}
                className={`rounded-xl border p-3 ${
                  entry.supersededAt
                    ? "border-tideline-line bg-tideline-fog/50 opacity-85"
                    : "border-tideline-line bg-white"
                }`}
              >
                <div className="flex flex-wrap items-start justify-between gap-2">
                  <div className="flex items-start gap-2.5 min-w-0">
                    <input
                      type="checkbox"
                      aria-label={`Select observation ${entry.id}`}
                      checked={isSelected}
                      onChange={() => toggleSelected(entry.id)}
                      className="mt-1"
                    />
                    <div className="min-w-0 space-y-1">
                      <div className="flex flex-wrap items-center gap-1.5 text-xs">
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
                        {entry.correctsEntryId && (
                          <span className="rounded-full border border-tideline-line bg-tideline-deep px-2 py-0.5 text-tideline-slate">
                            Correction
                          </span>
                        )}
                        {entry.supersededAt && (
                          <span className="rounded-full border border-amber-300 bg-amber-50 px-2 py-0.5 text-amber-800">
                            Superseded
                          </span>
                        )}
                      </div>

                      <p className="text-sm text-tideline-abyss">
                        {entry.note || (
                          <span className="italic text-tideline-muted">Photo or document observation (no note)</span>
                        )}
                      </p>

                      {entry.subjects.length > 0 && (
                        <div className="flex flex-wrap gap-1.5 pt-1">
                          {entry.subjects.map((sub) => {
                            const to = normalizeSubjectLink(sub.link);
                            return to ? (
                              <Link
                                key={`${sub.kind}-${sub.id}`}
                                to={to}
                                className="rounded-full border border-tideline-line bg-tideline-deep px-2 py-0.5 text-xs text-tideline-abyss hover:underline"
                              >
                                {sub.kind}: {sub.label || sub.id}
                              </Link>
                            ) : (
                              <span
                                key={`${sub.kind}-${sub.id}`}
                                className="rounded-full border border-tideline-line bg-tideline-deep px-2 py-0.5 text-xs text-tideline-slate"
                              >
                                {sub.kind}: {sub.label || sub.id}
                              </span>
                            );
                          })}
                        </div>
                      )}

                      {entry.incidents.length > 0 && (
                        <div className="flex flex-wrap items-center gap-1.5 pt-1 text-xs">
                          <span className="text-tideline-muted">Incidents:</span>
                          {entry.incidents.map((inc) => (
                            <Link
                              key={inc.id}
                              to={`/console/incidents/${inc.id}`}
                              className="tideline-mono rounded border border-tideline-line bg-tideline-paper px-2 py-0.5 font-medium text-tideline-abyss hover:border-tideline-magenta"
                            >
                              {inc.incidentNumber}
                            </Link>
                          ))}
                        </div>
                      )}

                      <EvidenceGallery attachments={entry.attachments} />
                    </div>
                  </div>

                  <div className="flex flex-wrap gap-2 text-xs">
                    <button
                      type="button"
                      onClick={() => (editingEntryId === entry.id ? setEditingEntryId(null) : startEdit(entry))}
                      className="font-medium text-tideline-slate hover:text-tideline-abyss hover:underline"
                    >
                      Edit details & links
                    </button>
                    <button
                      type="button"
                      onClick={() => {
                        setAddingEvidenceId(addingEvidenceId === entry.id ? null : entry.id);
                        setEditingEntryId(null);
                        setCorrectingEntryId(null);
                      }}
                      className="font-medium text-tideline-slate hover:text-tideline-abyss hover:underline"
                    >
                      Add evidence
                    </button>
                    {!entry.supersededAt && (
                      <button
                        type="button"
                        onClick={() => {
                          setCorrectingEntryId(correctingEntryId === entry.id ? null : entry.id);
                          setCorrectionLocation(entry.locationText || "");
                          setCorrectionOccurred(toDatetimeLocal(entry.occurredAt));
                          setEditingEntryId(null);
                          setAddingEvidenceId(null);
                        }}
                        className="font-medium text-tideline-slate hover:text-tideline-abyss hover:underline"
                      >
                        Record correction
                      </button>
                    )}
                  </div>
                </div>

                {editingEntryId === entry.id && (
                  <form
                    onSubmit={(ev) => void saveEdit(ev, entry.id)}
                    className="mt-3 grid gap-2 rounded-lg border border-tideline-line bg-tideline-deep p-3 sm:grid-cols-3"
                  >
                    <div>
                      <label className="block text-xs font-medium text-tideline-slate">Event time</label>
                      <input
                        type="datetime-local"
                        value={editOccurred}
                        onChange={(ev) => setEditOccurred(ev.target.value)}
                        className="mt-1 w-full rounded border border-slate-300 bg-white px-2 py-1 text-xs"
                      />
                    </div>
                    <div>
                      <label className="block text-xs font-medium text-tideline-slate">Location</label>
                      <input
                        type="text"
                        value={editLocation}
                        onChange={(ev) => setEditLocation(ev.target.value)}
                        className="mt-1 w-full rounded border border-slate-300 bg-white px-2 py-1 text-xs"
                      />
                    </div>
                    <div className="flex items-end gap-2">
                      <Button type="submit" size="sm">
                        Update details
                      </Button>
                      <Button type="button" size="sm" variant="secondary" onClick={() => setEditingEntryId(null)}>
                        Cancel
                      </Button>
                    </div>
                  </form>
                )}

                {addingEvidenceId === entry.id && (
                  <form
                    onSubmit={(ev) => void uploadEvidence(ev, entry.id)}
                    className="mt-3 grid gap-2 rounded-lg border border-tideline-line bg-tideline-deep p-3 sm:grid-cols-4"
                  >
                    <div>
                      <label className="block text-xs font-medium text-tideline-slate">File</label>
                      <input
                        type="file"
                        accept="image/jpeg,image/png,image/webp,application/pdf,text/plain,text/csv"
                        onChange={(ev) => setEvidenceFile(ev.target.files?.[0] ?? null)}
                        className="mt-1 w-full text-xs"
                      />
                    </div>
                    <div>
                      <label className="block text-xs font-medium text-tideline-slate">Caption</label>
                      <input
                        type="text"
                        value={evidenceCaption}
                        onChange={(ev) => setEvidenceCaption(ev.target.value)}
                        className="mt-1 w-full rounded border border-slate-300 bg-white px-2 py-1 text-xs"
                      />
                    </div>
                    <div>
                      <label className="block text-xs font-medium text-tideline-slate">Tag / location</label>
                      <input
                        type="text"
                        value={evidenceTag}
                        onChange={(ev) => setEvidenceTag(ev.target.value)}
                        placeholder="EV-01"
                        className="mt-1 w-full rounded border border-slate-300 bg-white px-2 py-1 text-xs"
                      />
                    </div>
                    <div className="flex items-end gap-2">
                      <Button type="submit" size="sm">
                        Attach file
                      </Button>
                      <Button type="button" size="sm" variant="secondary" onClick={() => setAddingEvidenceId(null)}>
                        Cancel
                      </Button>
                    </div>
                  </form>
                )}

                {correctingEntryId === entry.id && (
                  <form
                    onSubmit={(ev) => void submitCorrection(ev, entry)}
                    className="mt-3 space-y-2 rounded-lg border border-tideline-line bg-tideline-deep p-3"
                  >
                    <p className="text-xs text-tideline-slate">
                      Recording a correction keeps this original entry and marks it superseded.
                    </p>
                    <textarea
                      rows={2}
                      value={correctionNote}
                      onChange={(ev) => setCorrectionNote(ev.target.value)}
                      placeholder="Enter the corrected note..."
                      className="w-full rounded border border-slate-300 bg-white px-2.5 py-1.5 text-sm"
                    />
                    <div className="flex flex-wrap items-center gap-2">
                      <input
                        type="text"
                        value={correctionLocation}
                        onChange={(ev) => setCorrectionLocation(ev.target.value)}
                        placeholder="Location"
                        className="rounded border border-slate-300 bg-white px-2 py-1 text-xs"
                      />
                      <input
                        type="datetime-local"
                        value={correctionOccurred}
                        onChange={(ev) => setCorrectionOccurred(ev.target.value)}
                        className="rounded border border-slate-300 bg-white px-2 py-1 text-xs"
                      />
                      <Button type="submit" size="sm">
                        Submit correction
                      </Button>
                      <Button type="button" size="sm" variant="secondary" onClick={() => setCorrectingEntryId(null)}>
                        Cancel
                      </Button>
                    </div>
                  </form>
                )}
              </div>
            );
          })
        )}
      </div>
    </Card>
  );
}
