import { useEffect, useId, useRef, useState, type FormEvent } from "react";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { serverField, serverMessage } from "../lib/apiCall";
import { apiPath } from "../lib/appBase";
import { FieldError, fieldBorder, useFormErrors } from "../lib/formErrors";
import { postForm } from "../lib/postForm";
import { PHOTO_ACCEPT } from "../lib/photoFiles";
import { FormShell } from "../ui/FormShell";
import { useFileDrop } from "../ui/useFileDrop";
import { usePhotoPreviews } from "../ui/usePhotoPreviews";
import { checkEntryFiles, ENTRY_MAX_FILES, ENTRY_UPLOAD } from "./entryFiles";
import { ENTRY_TYPES, fromDatetimeLocal } from "./labels";
import { RecordLinkPicker, type LinkedRecord } from "./RecordLinkPicker";
import type { LogEntry, LogEntrySubjectInput, LogEntryType } from "./types";

export type FixedLogSubject = {
  kind: "person" | "vessel" | "mooring" | "permit";
  id: string;
  label?: string;
};

const LOG_BUTTON =
  "min-h-11 rounded-lg bg-tideline-magenta px-4 text-sm font-semibold text-white hover:bg-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-60";
const PREVIEW_TYPES = ["image/jpeg", "image/png", "image/webp", "image/gif"];

/**
 * The entry box of the Logbook and of the record pages. The note comes first. The other
 * choices open when the person starts to write or adds a file, so that the empty box stays small.
 * A person can drop files of any type on the box.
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
  const filesRef = useRef<HTMLInputElement>(null);
  const cameraRef = useRef<HTMLInputElement>(null);

  const [entryType, setEntryType] = useState<LogEntryType>("observation");
  const [note, setNote] = useState("");
  const [files, setFiles] = useState<File[]>([]);
  const [showDetails, setShowDetails] = useState(false);
  const [occurredAtLocal, setOccurredAtLocal] = useState("");
  const [locationText, setLocationText] = useState("");
  const [subjects, setSubjects] = useState<LinkedRecord[]>(fixedLinks);

  const [saving, setSaving] = useState(false);
  const [percent, setPercent] = useState<number | null>(null);

  function resetForm() {
    setNote("");
    setFiles([]);
    setOccurredAtLocal("");
    setLocationText("");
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

    setSaving(true);
    try {
      if (files.length > 0) {
        const fd = new FormData();
        fd.append("entryType", entryType);
        if (trimmedNote) fd.append("note", trimmedNote);
        if (occurredAtIso) fd.append("occurredAt", occurredAtIso);
        if (locationText.trim()) fd.append("locationText", locationText.trim());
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
      setPercent(null);
    }
  }

  const previews = usePhotoPreviews(files);
  const empty = !note.trim() && files.length === 0 && !occurredAtLocal && !locationText.trim()
    && entryType === "observation" && subjects.every((s) => s.locked);

  // A click outside an empty box makes it small again.
  useEffect(() => {
    if (!showDetails || !empty) return;
    const onClick = (e: MouseEvent) => {
      const path = e.composedPath();
      if (rootRef.current && !path.includes(rootRef.current)) setShowDetails(false);
    };
    document.addEventListener("click", onClick);
    return () => document.removeEventListener("click", onClick);
  }, [showDetails, empty]);

  function addFiles(list: File[], folder = false) {
    const { good, problem } = checkEntryFiles(list, folder);
    const room = ENTRY_MAX_FILES - files.length;
    const tooMany = good.length > room ? `One entry can hold ${ENTRY_MAX_FILES} files. The other files were not added.` : "";
    if (good.length > 0) {
      setFiles([...files, ...good.slice(0, room)]);
      setShowDetails(true);
      clearField("note");
    }
    const message = [problem, tooMany].filter(Boolean).join(" ");
    if (message) setErrors({ ...errors, file: message });
    else clearField("file");
  }

  const { dragging, dropProps } = useFileDrop({ disabled: saving, onDrop: addFiles });

  function handleSubmit(e?: FormEvent) {
    e?.preventDefault();
    void submit();
  }

  const fieldClass = "mt-1 min-h-11 w-full rounded-lg border bg-white px-3 py-2 text-base text-tideline-abyss sm:text-sm";
  const attachButton =
    "inline-flex min-h-11 items-center gap-1.5 rounded-lg border border-tideline-line bg-white px-3 text-sm font-medium text-tideline-abyss hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta";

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
        <div className={showDetails || files.length > 0 ? "space-y-3" : "space-y-3 sm:flex sm:items-start sm:gap-2 sm:space-y-0"}>
          <div className="min-w-0 flex-1">
            <label htmlFor={`${ids}-note`} className="sr-only">
              Note
            </label>
            <textarea
              id={`${ids}-note`}
              ref={noteRef}
              rows={showDetails ? 3 : 1}
              value={note}
              onFocus={() => setShowDetails(true)}
              onChange={(e) => {
                setNote(e.target.value);
                clearField("note");
              }}
              placeholder="What happened?"
              className={`min-h-11 w-full rounded-lg border bg-white px-3 py-2.5 text-base text-tideline-abyss ${fieldBorder(errors.note)}`}
            />
            <FieldError msg={errors.note} />
          </div>

          {files.length > 0 && (
            <ul aria-label="Chosen files" className="flex flex-wrap gap-2">
              {previews.map((p, index) => (
                <li key={p.id} className="flex max-w-full items-center gap-2 rounded-lg border border-tideline-line bg-white p-1.5 text-xs">
                  {PREVIEW_TYPES.includes(p.file.type) && (
                    <img src={p.preview} alt="" className="h-12 w-16 rounded object-cover" />
                  )}
                  <span className="max-w-40 truncate text-tideline-abyss">{p.file.name}</span>
                  <button
                    type="button"
                    aria-label={`Remove ${p.file.name}`}
                    disabled={saving}
                    onClick={() => setFiles((cur) => cur.filter((_, i) => i !== index))}
                    className="flex min-h-9 min-w-9 items-center justify-center text-base text-tideline-slate hover:text-tideline-abyss"
                  >
                    <span aria-hidden="true">×</span>
                  </button>
                </li>
              ))}
            </ul>
          )}
          <FieldError msg={errors.file} />

          <div className="flex flex-wrap items-center gap-2">
            <input
              ref={filesRef}
              type="file"
              multiple
              hidden
              aria-label="Photos or documents"
              onChange={(e) => {
                addFiles(Array.from(e.target.files ?? []));
                e.target.value = "";
              }}
            />
            <input
              ref={cameraRef}
              type="file"
              hidden
              aria-label="Take a photo"
              accept={PHOTO_ACCEPT}
              capture="environment"
              onChange={(e) => {
                addFiles(Array.from(e.target.files ?? []));
                e.target.value = "";
              }}
            />
            <button type="button" className={attachButton} onClick={() => filesRef.current?.click()}>
              Photo or file
            </button>
            {(showDetails || files.length > 0) && (
              <span className="text-xs text-tideline-slate">
                <span className="hidden sm:inline">Or drop files here. </span>Any type, up to 100 MB each.
              </span>
            )}
            <button type="button" className={`${attachButton} sm:hidden`} onClick={() => cameraRef.current?.click()}>
              Camera
            </button>
            {!showDetails && (
              <button type={embedded ? "button" : "submit"} className={`${LOG_BUTTON} ml-auto sm:ml-0`} disabled={saving} onClick={embedded ? () => void submit() : undefined}>
                Log it
              </button>
            )}
          </div>
        </div>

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
                <input
                  id={`${ids}-place`}
                  type="text"
                  maxLength={200}
                  value={locationText}
                  onChange={(e) => {
                    setLocationText(e.target.value);
                    clearField("locationText");
                  }}
                  placeholder="Pier, float or channel marker"
                  className={`${fieldClass} ${fieldBorder(errors.locationText)}`}
                />
                <FieldError msg={errors.locationText} />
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
