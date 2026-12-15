import { useEffect, useState, type FormEvent } from "react";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { serverField, serverMessage } from "../lib/apiCall";
import { apiPath } from "../lib/appBase";
import { FieldError, fieldBorder, useFormErrors } from "../lib/formErrors";
import { postForm } from "../lib/postForm";
import { personLabel } from "../people/display";
import { Button } from "../ui/Button";
import { FormShell } from "../ui/FormShell";
import { ENTRY_TYPES, fromDatetimeLocal } from "./labels";
import type { LogEntry, LogEntrySubjectInput, LogEntrySubjectKind, LogEntryType } from "./types";

type AdminUser = components["schemas"]["AdminUser"];
type AdminVessel = components["schemas"]["AdminVessel"];
type Mooring = components["schemas"]["Mooring"];

export type FixedLogSubject = {
  kind: "person" | "vessel" | "mooring" | "permit";
  id: string;
  label?: string;
};

type SelectedSubject = LogEntrySubjectInput & { displayLabel: string; locked?: boolean };

export function LogEntryComposer({
  fixedSubject,
  embedded = false,
  onCreated,
  onCancel,
}: {
  fixedSubject?: FixedLogSubject;
  embedded?: boolean;
  onCreated: (entry: LogEntry) => void;
  onCancel?: () => void;
}) {
  const flash = useFlash();
  const { errors, setErrors, clearField, clearAll } = useFormErrors();

  const [entryType, setEntryType] = useState<LogEntryType>("observation");
  const [note, setNote] = useState("");
  const [files, setFiles] = useState<File[]>([]);
  const [showDetails, setShowDetails] = useState(false);
  const [occurredAtLocal, setOccurredAtLocal] = useState("");
  const [locationText, setLocationText] = useState("");
  const [caption, setCaption] = useState("");
  const [collectedLocation, setCollectedLocation] = useState("");
  const [evidenceTag, setEvidenceTag] = useState("");
  const [subjects, setSubjects] = useState<SelectedSubject[]>(() =>
    fixedSubject
      ? [
          {
            kind: fixedSubject.kind,
            id: fixedSubject.id,
            displayLabel: fixedSubject.label || `${fixedSubject.kind} record`,
            locked: true,
          },
        ]
      : [],
  );

  const [users, setUsers] = useState<AdminUser[]>([]);
  const [vessels, setVessels] = useState<AdminVessel[]>([]);
  const [moorings, setMoorings] = useState<Mooring[]>([]);
  const [loadedPickers, setLoadedPickers] = useState(false);
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    if (!showDetails || loadedPickers) return;
    setLoadedPickers(true);
    if (fixedSubject?.kind !== "person") {
      void api.GET("/admin/users", { params: { query: { role: "all" } } }).then(({ data }) => {
        if (data) setUsers(data);
      });
    }
    if (fixedSubject?.kind !== "vessel") {
      void api.GET("/admin/vessels").then(({ data }) => {
        if (data) setVessels(data);
      });
    }
    if (fixedSubject?.kind !== "mooring") {
      void api.GET("/admin/moorings").then(({ data }) => {
        if (data) setMoorings(data);
      });
    }
  }, [showDetails, loadedPickers, fixedSubject?.kind]);

  function addSubject(kind: LogEntrySubjectKind, id: string, displayLabel: string) {
    if (!id) return;
    setSubjects((prev) => {
      if (prev.some((s) => s.kind === kind && s.id === id)) return prev;
      return [...prev, { kind, id, displayLabel }];
    });
  }

  function removeSubject(kind: LogEntrySubjectKind, id: string) {
    setSubjects((prev) => prev.filter((s) => !(s.kind === kind && s.id === id && !s.locked)));
  }

  function resetForm() {
    setNote("");
    setFiles([]);
    setOccurredAtLocal("");
    setLocationText("");
    setCaption("");
    setCollectedLocation("");
    setEvidenceTag("");
    setSubjects(
      fixedSubject
        ? [
            {
              kind: fixedSubject.kind,
              id: fixedSubject.id,
              displayLabel: fixedSubject.label || `${fixedSubject.kind} record`,
              locked: true,
            },
          ]
        : [],
    );
    clearAll();
  }

  async function submit() {
    clearAll();
    const trimmedNote = note.trim();
    if (!trimmedNote && files.length === 0) {
      setErrors({ note: "Write a short note or attach at least one photo or file." });
      return;
    }
    let occurredAtIso: string | undefined;
    if (occurredAtLocal.trim()) {
      const converted = fromDatetimeLocal(occurredAtLocal);
      if (!converted) {
        setErrors({ occurredAt: "Enter a valid event date and time." });
        return;
      }
      occurredAtIso = converted;
    }

    const subjectPayload: LogEntrySubjectInput[] = subjects.map((s) => ({
      kind: s.kind,
      id: s.id,
      ...(s.roleLabel ? { roleLabel: s.roleLabel } : {}),
    }));

    setSaving(true);
    try {
      if (files.length > 0) {
        const fd = new FormData();
        fd.append("entryType", entryType);
        if (trimmedNote) fd.append("note", trimmedNote);
        if (occurredAtIso) fd.append("occurredAt", occurredAtIso);
        if (locationText.trim()) fd.append("locationText", locationText.trim());
        if (caption.trim()) fd.append("caption", caption.trim());
        if (collectedLocation.trim()) fd.append("collectedLocation", collectedLocation.trim());
        if (evidenceTag.trim()) fd.append("evidenceTag", evidenceTag.trim());
        if (subjectPayload.length > 0) {
          fd.append("subjectsJson", JSON.stringify(subjectPayload));
        }
        for (const f of files) {
          fd.append("files", f);
        }
        const res = await postForm(apiPath("/admin/log-entries/with-evidence"), fd);
        if (!res.ok) {
          const field = res.field || "file";
          setErrors({ [field]: res.message });
          flash.error(res.message);
          return;
        }
        const created = res.body as LogEntry;
        resetForm();
        flash.success("Added entry to the Logbook.");
        onCreated(created);
        return;
      }

      const res = await api.POST("/admin/log-entries", {
        body: {
          entryType,
          note: trimmedNote,
          ...(occurredAtIso ? { occurredAt: occurredAtIso } : {}),
          ...(locationText.trim() ? { locationText: locationText.trim() } : {}),
          ...(subjectPayload.length > 0 ? { subjects: subjectPayload } : {}),
        },
      });
      if (!res.response.ok || !res.data) {
        const msg = serverMessage(res.error) ?? "Could not add the log entry.";
        const field = serverField(res.error);
        if (field) setErrors({ [field]: msg });
        else setErrors({ note: msg });
        flash.error(msg);
        return;
      }
      resetForm();
      flash.success("Added entry to the Logbook.");
      onCreated(res.data);
    } finally {
      setSaving(false);
    }
  }

  function handleSubmit(e?: FormEvent) {
    e?.preventDefault();
    void submit();
  }

  const hasCustomerSubject = subjects.some((s) => s.kind === "person");

  return (
    <FormShell
      embedded={embedded}
      onSubmit={handleSubmit}
      aria-label="New harbor log entry"
      className="space-y-3 rounded-xl border border-tideline-line bg-tideline-deep p-4"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="text-sm font-semibold text-tideline-abyss">New harbor log entry</h3>
        {onCancel && (
          <button
            type="button"
            onClick={onCancel}
            className="text-xs font-medium text-tideline-slate hover:text-tideline-abyss hover:underline"
          >
            Cancel
          </button>
        )}
      </div>

      {fixedSubject && (
        <div className="flex flex-wrap items-center gap-2 text-xs text-tideline-slate">
          <span>Linked record:</span>
          <span className="inline-flex items-center rounded-full border border-tideline-line bg-tideline-paper px-2.5 py-0.5 font-medium text-tideline-abyss">
            {fixedSubject.label || fixedSubject.kind}
          </span>
        </div>
      )}

      <div className="grid gap-3 sm:grid-cols-3">
        <div>
          <label htmlFor="log-entry-type" className="block text-xs font-medium text-tideline-slate">
            Activity type
          </label>
          <select
            id="log-entry-type"
            value={entryType}
            onChange={(e) => setEntryType(e.target.value as LogEntryType)}
            className={`mt-1 w-full rounded-lg border bg-white px-2.5 py-1.5 text-sm text-tideline-abyss ${fieldBorder(errors.entryType)}`}
          >
            {ENTRY_TYPES.map((opt) => (
              <option key={opt.value} value={opt.value}>
                {opt.label}
              </option>
            ))}
          </select>
          <FieldError msg={errors.entryType} />
        </div>

        <div className="sm:col-span-2">
          <label htmlFor="log-entry-files" className="block text-xs font-medium text-tideline-slate">
            Photos or documents (optional — photo-only entries need no note)
          </label>
          <input
            id="log-entry-files"
            type="file"
            multiple
            accept="image/jpeg,image/png,image/webp,application/pdf,text/plain,text/csv"
            onChange={(e) => {
              const list = Array.from(e.target.files ?? []);
              setFiles(list);
              clearField("file");
              clearField("note");
            }}
            className="mt-1 block w-full text-xs text-tideline-slate file:mr-3 file:rounded-lg file:border file:border-tideline-line file:bg-white file:px-3 file:py-1.5 file:text-xs file:font-medium file:text-tideline-abyss hover:file:bg-tideline-fog"
          />
          {files.length > 0 && (
            <p className="mt-1 text-xs text-tideline-muted">
              Selected: {files.map((f) => f.name).join(", ")}
            </p>
          )}
          <FieldError msg={errors.file} />
        </div>
      </div>

      <div>
        <label htmlFor="log-entry-note" className="block text-xs font-medium text-tideline-slate">
          Note
        </label>
        <textarea
          id="log-entry-note"
          rows={3}
          value={note}
          onChange={(e) => {
            setNote(e.target.value);
            clearField("note");
          }}
          placeholder="Describe what staff observed, inspected, or assisted..."
          className={`mt-1 w-full rounded-lg border bg-white px-3 py-2 text-sm text-tideline-abyss ${fieldBorder(errors.note)}`}
        />
        <FieldError msg={errors.note} />
      </div>

      <div>
        <button
          type="button"
          onClick={() => setShowDetails((v) => !v)}
          className="text-xs font-medium text-tideline-abyss underline hover:text-tideline-magenta-hover"
        >
          {showDetails ? "Hide details & links" : "Details & links (time, location, people, vessels)"}
        </button>
      </div>

      {showDetails && (
        <div className="space-y-3 rounded-lg border border-tideline-line bg-white p-3">
          <div className="grid gap-3 sm:grid-cols-2">
            <div>
              <label htmlFor="log-entry-occurred" className="block text-xs font-medium text-tideline-slate">
                Event date and time (defaults to now)
              </label>
              <input
                id="log-entry-occurred"
                type="datetime-local"
                value={occurredAtLocal}
                onChange={(e) => {
                  setOccurredAtLocal(e.target.value);
                  clearField("occurredAt");
                }}
                className={`mt-1 w-full rounded-lg border px-2.5 py-1.5 text-sm ${fieldBorder(errors.occurredAt)}`}
              />
              <FieldError msg={errors.occurredAt} />
            </div>

            <div>
              <label htmlFor="log-entry-location" className="block text-xs font-medium text-tideline-slate">
                Location
              </label>
              <input
                id="log-entry-location"
                type="text"
                value={locationText}
                onChange={(e) => setLocationText(e.target.value)}
                placeholder="Pier, float, slip, channel marker, or mooring"
                className="mt-1 w-full rounded-lg border border-slate-300 px-2.5 py-1.5 text-sm"
              />
            </div>
          </div>

          {files.length > 0 && (
            <div className="grid gap-3 sm:grid-cols-3">
              <div>
                <label htmlFor="log-entry-caption" className="block text-xs font-medium text-tideline-slate">
                  Evidence caption
                </label>
                <input
                  id="log-entry-caption"
                  type="text"
                  value={caption}
                  onChange={(e) => setCaption(e.target.value)}
                  className="mt-1 w-full rounded-lg border border-slate-300 px-2.5 py-1.5 text-sm"
                />
              </div>
              <div>
                <label htmlFor="log-entry-tag" className="block text-xs font-medium text-tideline-slate">
                  Evidence tag
                </label>
                <input
                  id="log-entry-tag"
                  type="text"
                  value={evidenceTag}
                  onChange={(e) => setEvidenceTag(e.target.value)}
                  placeholder="EV-101"
                  className="mt-1 w-full rounded-lg border border-slate-300 px-2.5 py-1.5 text-sm"
                />
              </div>
              <div>
                <label htmlFor="log-entry-collected-loc" className="block text-xs font-medium text-tideline-slate">
                  Collection location
                </label>
                <input
                  id="log-entry-collected-loc"
                  type="text"
                  value={collectedLocation}
                  onChange={(e) => setCollectedLocation(e.target.value)}
                  className="mt-1 w-full rounded-lg border border-slate-300 px-2.5 py-1.5 text-sm"
                />
              </div>
            </div>
          )}

          <div className="grid gap-3 sm:grid-cols-3">
            {fixedSubject?.kind !== "person" && (
              <div>
                <label htmlFor="log-entry-add-person" className="block text-xs font-medium text-tideline-slate">
                  Link customer
                </label>
                <select
                  id="log-entry-add-person"
                  defaultValue=""
                  onChange={(e) => {
                    const u = users.find((x) => x.id === e.target.value);
                    if (u) addSubject("person", u.id, personLabel(u));
                    e.target.value = "";
                  }}
                  className="mt-1 w-full rounded-lg border border-slate-300 px-2.5 py-1.5 text-sm"
                >
                  <option value="">Choose a person…</option>
                  {users.map((u) => (
                    <option key={u.id} value={u.id}>
                      {personLabel(u)}
                    </option>
                  ))}
                </select>
              </div>
            )}

            {fixedSubject?.kind !== "vessel" && (
              <div>
                <label htmlFor="log-entry-add-vessel" className="block text-xs font-medium text-tideline-slate">
                  Link vessel
                </label>
                <select
                  id="log-entry-add-vessel"
                  defaultValue=""
                  onChange={(e) => {
                    const v = vessels.find((x) => x.id === e.target.value);
                    if (v) addSubject("vessel", v.id, v.name);
                    e.target.value = "";
                  }}
                  className="mt-1 w-full rounded-lg border border-slate-300 px-2.5 py-1.5 text-sm"
                >
                  <option value="">Choose a vessel…</option>
                  {vessels.map((v) => (
                    <option key={v.id} value={v.id}>
                      {v.name}
                    </option>
                  ))}
                </select>
              </div>
            )}

            {fixedSubject?.kind !== "mooring" && (
              <div>
                <label htmlFor="log-entry-add-mooring" className="block text-xs font-medium text-tideline-slate">
                  Link mooring
                </label>
                <select
                  id="log-entry-add-mooring"
                  defaultValue=""
                  onChange={(e) => {
                    const m = moorings.find((x) => x.id === e.target.value);
                    if (m) addSubject("mooring", m.id, m.label || "Mooring");
                    e.target.value = "";
                  }}
                  className="mt-1 w-full rounded-lg border border-slate-300 px-2.5 py-1.5 text-sm"
                >
                  <option value="">Choose a mooring…</option>
                  {moorings.map((m) => (
                    <option key={m.id} value={m.id}>
                      {m.label || m.id}
                    </option>
                  ))}
                </select>
              </div>
            )}
          </div>

          {subjects.length > 0 && (
            <div className="flex flex-wrap gap-1.5">
              {subjects.map((sub) => (
                <span
                  key={`${sub.kind}-${sub.id}`}
                  className="inline-flex items-center gap-1 rounded-full border border-tideline-line bg-tideline-paper px-2.5 py-0.5 text-xs text-tideline-abyss"
                >
                  <span className="capitalize text-tideline-muted">{sub.kind}:</span>
                  <span>{sub.displayLabel}</span>
                  {!sub.locked && (
                    <button
                      type="button"
                      onClick={() => removeSubject(sub.kind, sub.id)}
                      aria-label={`Remove ${sub.displayLabel}`}
                      className="ml-1 text-tideline-muted hover:text-tideline-abyss"
                    >
                      ×
                    </button>
                  )}
                </span>
              ))}
            </div>
          )}

          {hasCustomerSubject && (
            <p className="text-xs text-tideline-muted">
              Linking a customer never sends an email or shows this entry in their account.
            </p>
          )}
        </div>
      )}

      <div className="flex items-center justify-end gap-2">
        <Button
          type={embedded ? "button" : "submit"}
          onClick={embedded ? () => void submit() : undefined}
          disabled={saving}
        >
          {saving ? "Adding…" : "Add to log"}
        </Button>
      </div>
    </FormShell>
  );
}
