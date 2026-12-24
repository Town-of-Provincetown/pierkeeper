import { useEffect, useId, useRef, useState, type FormEvent } from "react";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { serverField, serverMessage } from "../lib/apiCall";
import { apiPath } from "../lib/appBase";
import { FieldError, fieldBorder, useFormErrors } from "../lib/formErrors";
import { postForm } from "../lib/postForm";
import { useChartPick } from "../nav/chartPick";
import { FormShell } from "../ui/FormShell";
import { MentionTextarea } from "../ui/MentionTextarea";
import { useFileDrop } from "../ui/useFileDrop";
import { ENTRY_UPLOAD } from "./entryFiles";
import { ChosenFileList, EntryDropZone, useEntryFiles } from "./ChosenFiles";
import { ENTRY_TYPES, fromDatetimeLocal } from "./labels";
import { linkFromNote, linksInNote, RecordLinkPicker, type LinkedRecord } from "./RecordLinkPicker";
import { PlaceInput, type Point } from "./PlaceInput";
import type { LogEntry, LogEntrySubjectInput, LogEntryType } from "./types";

export type FixedLogSubject = {
  kind: "person" | "vessel" | "mooring" | "permit";
  id: string;
  label?: string;
};

const LOG_BUTTON =
  "min-h-11 rounded-lg bg-tideline-magenta px-4 text-sm font-semibold text-white hover:bg-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-60";

/**
 * The entry box of the Logbook and of the record pages. The note comes first. The other
 * choices open when the person starts to write or adds a file, so that the empty box stays small.
 * A person can drop files of any type on the box, and draw on a photo before it uploads.
 */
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
  const fixedLinks: LinkedRecord[] = fixedSubject
    ? [{ kind: fixedSubject.kind, id: fixedSubject.id, displayLabel: fixedSubject.label || "This record", locked: true }]
    : [];
  const { errors, setErrors, clearField, clearAll } = useFormErrors();

  const ids = useId();
  const rootRef = useRef<HTMLDivElement>(null);
  const noteRef = useRef<HTMLTextAreaElement>(null);

  const [entryType, setEntryType] = useState<LogEntryType>("observation");
  const [note, setNote] = useState("");
  const entryFiles = useEntryFiles({
    onProblem: (message) => (message ? setErrors({ ...errors, file: message }) : clearField("file")),
  });
  const files = entryFiles.toSend;
  const [showDetails, setShowDetails] = useState(false);
  const [occurredAtLocal, setOccurredAtLocal] = useState("");
  const [locationText, setLocationText] = useState("");
  const [point, setPoint] = useState<Point | null>(null);
  const chart = useChartPick();
  const choosing = !!chart?.task;
  const [subjects, setSubjects] = useState<LinkedRecord[]>(fixedLinks);

  const [saving, setSaving] = useState(false);
  const [percent, setPercent] = useState<number | null>(null);

  function resetForm() {
    setNote("");
    entryFiles.clear();
    setOccurredAtLocal("");
    setLocationText("");
    setPoint(null);
    setSubjects(fixedLinks);
    setEntryType("observation");
    setShowDetails(false);
    clearAll();
  }

  async function submit() {
    clearAll();
    const trimmedNote = note.trim();
    if (!trimmedNote && files.length === 0) {
      setErrors({ note: "Write a short note or attach at least one photo or file." });
      noteRef.current?.focus();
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

    // "Log it" with the pin on Chart takes the place of the pin.
    const pinned = chart?.task?.id === `${ids}-place` ? chart.task.place : null;
    const at = pinned ?? point;
    const place = locationText.trim() || pinned?.name || "";
    if (chart?.task?.id === `${ids}-place`) chart.finish(pinned);

    setSaving(true);
    try {
      if (files.length > 0) {
        const fd = new FormData();
        fd.append("entryType", entryType);
        if (trimmedNote) fd.append("note", trimmedNote);
        if (occurredAtIso) fd.append("occurredAt", occurredAtIso);
        if (place) fd.append("locationText", place);
        if (at) {
          fd.append("locationLat", String(at.lat));
          fd.append("locationLng", String(at.lng));
        }
        if (subjectPayload.length > 0) {
          fd.append("subjectsJson", JSON.stringify(subjectPayload));
        }
        for (const f of files) {
          fd.append("files", f);
        }
        const res = await postForm(apiPath("/admin/log-entries/with-evidence"), fd, {
          ...ENTRY_UPLOAD,
          onProgress: (bytes) => setPercent(bytes ? Math.floor((bytes.loaded / bytes.total) * 100) : null),
          onProcessing: () => setPercent(null),
        });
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
          ...(place ? { locationText: place } : {}),
          ...(at ? { locationLat: at.lat, locationLng: at.lng } : {}),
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
      setPercent(null);
    }
  }

  const empty = !note.trim() && files.length === 0 && !occurredAtLocal && !locationText.trim() && !point
    && entryType === "observation" && subjects.every((s) => s.locked);

  // A click outside an empty box makes it small again.
  useEffect(() => {
    if (!showDetails || !empty || choosing) return;
    const onClick = (e: MouseEvent) => {
      const path = e.composedPath();
      // The buttons of the bar on Chart answer this form.
      if (path.some((n) => n instanceof HTMLElement && n.dataset.chartPickBar)) return;
      if (rootRef.current && !path.includes(rootRef.current)) setShowDetails(false);
    };
    document.addEventListener("click", onClick);
    return () => document.removeEventListener("click", onClick);
  }, [showDetails, empty, choosing]);

  function addFiles(list: File[], folder = false) {
    if (!entryFiles.add(list, folder)) return;
    setShowDetails(true);
    clearField("note");
  }

  const { dragging, nearby, dropProps } = useFileDrop({ disabled: saving, onDrop: addFiles });

  function handleSubmit(e?: FormEvent) {
    e?.preventDefault();
    void submit();
  }

  const fieldClass = "mt-1 min-h-11 w-full rounded-lg border bg-white px-3 py-2 text-base text-tideline-abyss sm:text-sm";

  return (
    <div ref={rootRef} {...dropProps} className="relative">
      {dragging && (
        <div className="pointer-events-none absolute inset-0 z-10 flex items-center justify-center rounded-xl border-2 border-dashed border-tideline-magenta bg-tideline-paper/95 text-base font-semibold text-tideline-abyss">
          Drop files to add them to the entry
        </div>
      )}
      <FormShell
        embedded={embedded}
        onSubmit={handleSubmit}
        aria-label="New log entry"
        className="space-y-3 rounded-xl border border-tideline-line bg-tideline-paper p-3 sm:p-4"
      >
        <div className="flex items-start gap-2">
          <div className="min-w-0 flex-1">
            <label htmlFor={`${ids}-note`} className="sr-only">
              Note
            </label>
            <MentionTextarea
              id={`${ids}-note`}
              ref={noteRef}
              rows={showDetails ? 3 : 1}
              value={note}
              onFocus={() => setShowDetails(true)}
              onValue={(text) => {
                setNote(text);
                setSubjects((cur) => linksInNote(cur, text));
                clearField("note");
              }}
              onMention={(hit, text) => {
                setNote(text);
                setSubjects((cur) => linksInNote(linkFromNote(cur, hit), text));
              }}
              linked={subjects.map((s) => s.displayLabel)}
              placeholder="What happened?"
              className={`block min-h-11 w-full rounded-lg border bg-white px-3 py-2.5 text-base text-tideline-abyss ${fieldBorder(errors.note)}`}
            />
            {showDetails && <p className="mt-1 text-xs text-tideline-slate">Type @ and a name to link a person or a vessel.</p>}
            <FieldError msg={errors.note} />
          </div>
          {!showDetails && (
            <button type={embedded ? "button" : "submit"} className={LOG_BUTTON} disabled={saving} onClick={embedded ? () => void submit() : undefined}>
              Log it
            </button>
          )}
        </div>

        <ChosenFileList files={entryFiles} disabled={saving} />
        <EntryDropZone active={nearby} disabled={saving} onFiles={addFiles} />
        <FieldError msg={errors.file} />

        {showDetails && (
          <>
            <div role="group" aria-label="Type (optional)" className="flex flex-wrap gap-1.5">
              {ENTRY_TYPES.map((t) => (
                <button
                  key={t.value}
                  type="button"
                  aria-pressed={entryType === t.value}
                  onClick={() => setEntryType(entryType === t.value ? "observation" : t.value)}
                  className={`min-h-11 rounded-full border px-3 text-sm sm:min-h-9 ${
                    entryType === t.value
                      ? "border-tideline-abyss bg-tideline-abyss text-white"
                      : "border-tideline-line bg-white text-tideline-slate hover:text-tideline-abyss"
                  }`}
                >
                  {t.label}
                </button>
              ))}
            </div>
            <FieldError msg={errors.entryType} />

            <div className="grid gap-3 sm:grid-cols-3">
              <div>
                <label htmlFor={`${ids}-time`} className="block text-xs font-medium text-tideline-slate">
                  Time (empty means now)
                </label>
                <input
                  id={`${ids}-time`}
                  type="datetime-local"
                  value={occurredAtLocal}
                  onChange={(e) => {
                    setOccurredAtLocal(e.target.value);
                    clearField("occurredAt");
                  }}
                  className={`${fieldClass} ${fieldBorder(errors.occurredAt)}`}
                />
                <FieldError msg={errors.occurredAt} />
              </div>
              <div>
                <label htmlFor={`${ids}-place`} className="block text-xs font-medium text-tideline-slate">
                  Place
                </label>
                <PlaceInput
                  id={`${ids}-place`}
                  text={locationText}
                  point={point}
                  onText={(text) => {
                    setLocationText(text);
                    clearField("locationText");
                  }}
                  onPoint={(next, name) => {
                    setPoint(next);
                    if (name) setLocationText(name);
                    clearField("locationLat");
                  }}
                  placeholder="Pier, float or channel marker"
                  className={fieldClass}
                  error={errors.locationText}
                />
                <FieldError msg={errors.locationText ?? errors.locationLat ?? errors.locationLng} />
              </div>
              <div>
                <RecordLinkPicker value={subjects} onChange={setSubjects} />
                <FieldError msg={errors.subjects} />
              </div>
            </div>
            {subjects.some((s) => s.kind === "person") && (
              <p className="text-xs text-tideline-slate">A link to a person sends no email. The person does not see this entry.</p>
            )}

            <div className="flex items-center justify-end gap-3">
              {onCancel && (
                <button type="button" onClick={onCancel} className="min-h-11 px-3 text-sm font-medium text-tideline-slate hover:text-tideline-abyss hover:underline">
                  Cancel
                </button>
              )}
              <button type={embedded ? "button" : "submit"} className={LOG_BUTTON} disabled={saving} onClick={embedded ? () => void submit() : undefined}>
                {percent !== null ? `Uploading ${percent}%` : saving ? "Saving…" : "Log it"}
              </button>
            </div>
          </>
        )}
      </FormShell>
    </div>
  );
}
