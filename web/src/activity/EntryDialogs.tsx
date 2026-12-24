import { useEffect, useId, useRef, useState, type FormEvent } from "react";
import { useNavigate } from "react-router";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { serverField, serverMessage } from "../lib/apiCall";
import { apiPath } from "../lib/appBase";
import { FieldError, fieldBorder, useFormErrors } from "../lib/formErrors";
import { ENTRY_UPLOAD } from "../incidents/entryFiles";
import { ChosenFileList, EntryDropZone, useEntryFiles } from "../incidents/ChosenFiles";
import { useFileDrop } from "../ui/useFileDrop";
import { mentions } from "../lib/mentions";
import { postForm } from "../lib/postForm";
import { useAutosave } from "../lib/useAutosave";
import { ENTRY_TYPES, INCIDENT_TYPES, fromDatetimeLocal, toDatetimeLocal } from "../incidents/labels";
import { linkFromNote, linksInNote, RecordLinkPicker, type LinkedRecord } from "../incidents/RecordLinkPicker";
import type { IncidentSummary, IncidentType, LogEntry, LogEntryType } from "../incidents/types";
import { useChartPick } from "../nav/chartPick";
import { PlaceInput, type Point } from "../incidents/PlaceInput";
import { Dialog } from "../ui/Dialog";
import { MentionTextarea } from "../ui/MentionTextarea";
import { SaveStatus } from "../ui/SaveStatus";
import { shareText, type PickedEntry } from "./entryActions";

const FIELD = "mt-1 min-h-11 w-full rounded-lg border bg-white px-3 py-2 text-base text-tideline-abyss sm:text-sm";
const LABEL = "block text-xs font-medium text-tideline-slate";
const PRIMARY =
  "min-h-11 rounded-lg bg-tideline-magenta px-4 text-sm font-semibold text-white hover:bg-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-60";

/** Writes a corrected version of one entry. The original stays as history. */
export function CorrectDialog({ entry, onClose, onDone }: { entry: LogEntry; onClose: () => void; onDone: () => void }) {
  const flash = useFlash();
  const id = useId();
  const [note, setNote] = useState(entry.note);
  const [type, setType] = useState<LogEntryType>(entry.entryType);
  const [before] = useState<LinkedRecord[]>(() => entry.subjects.map((s) => ({
    kind: s.kind, id: s.id, roleLabel: s.roleLabel, displayLabel: s.label,
    // A name that the correction takes out of the note takes its link out too.
    fromNote: [s.label, s.name].find((n) => mentions(entry.note, n)),
  })));
  const [links, setLinks] = useState(before);
  const [busy, setBusy] = useState(false);
  const { errors, setErrors, clearAll } = useFormErrors();

  async function submit(e: FormEvent) {
    e.preventDefault();
    clearAll();
    if (!note.trim()) return setErrors({ note: "Enter the corrected note." });
    if (note.trim() === entry.note.trim() && type === entry.entryType) {
      return setErrors({ note: "Change the note or the type first." });
    }
    setBusy(true);
    const { data, error } = await api.POST("/admin/log-entries/{id}/correct", {
      params: { path: { id: entry.id } },
      body: {
        entryType: type,
        note: note.trim(),
        // Without subjects, the server keeps the links of the original.
        ...(links === before ? {} : { subjects: links.map((s) => ({ kind: s.kind, id: s.id, ...(s.roleLabel ? { roleLabel: s.roleLabel } : {}) })) }),
      },
    });
    setBusy(false);
    if (!data) {
      return setErrors({ [serverField(error) ?? "note"]: serverMessage(error) ?? "We could not save the correction. Try again." });
    }
    flash.success("Corrected the entry.");
    onDone();
  }

  return (
    <Dialog name="Correct this entry" title="Correct this entry" busy={busy} onClose={onClose}
      description="The original stays on record. Photos, links and incidents carry over to the corrected entry.">
      <form onSubmit={(e) => void submit(e)} className="space-y-3">
        <div>
          <label htmlFor={`${id}-note`} className={LABEL}>Corrected note</label>
          <MentionTextarea id={`${id}-note`} rows={5} value={note} className={`${FIELD} ${fieldBorder(errors.note)}`}
            linked={links.map((l) => l.fromNote ?? l.displayLabel)}
            onValue={(text) => {
              setNote(text);
              setLinks((cur) => linksInNote(cur, text));
            }}
            onMention={(hit, text) => {
              setNote(text);
              setLinks((cur) => linksInNote(linkFromNote(cur, hit), text));
            }} />
          <p className="mt-1 text-xs text-tideline-slate">Type @ and a name to link a person or a vessel.</p>
          <FieldError msg={errors.note} />
        </div>
        <div>
          <label htmlFor={`${id}-type`} className={LABEL}>Type</label>
          <select id={`${id}-type`} value={type} onChange={(e) => setType(e.target.value as LogEntryType)} className={`${FIELD} ${fieldBorder(errors.entryType)}`}>
            <option value="observation">No type</option>
            {ENTRY_TYPES.map((t) => <option key={t.value} value={t.value}>{t.label}</option>)}
          </select>
          <FieldError msg={errors.entryType} />
        </div>
        <div className="flex justify-end">
          <button type="submit" className={PRIMARY} disabled={busy}>{busy ? "Saving…" : "Save correction"}</button>
        </div>
      </form>
    </Dialog>
  );
}

/** Changes the time, the place and the links of one entry, and adds files. It saves by itself. */
export function EditEntryDialog({ entry, onClose, onChanged }: { entry: LogEntry; onClose: () => void; onChanged: () => void }) {
  const flash = useFlash();
  const id = useId();
  const [time, setTime] = useState(toDatetimeLocal(entry.occurredAt));
  const [place, setPlace] = useState(entry.locationText);
  const [point, setPoint] = useState<Point | null>(
    entry.locationLat != null && entry.locationLng != null ? { lat: entry.locationLat, lng: entry.locationLng } : null);
  const choosing = !!useChartPick()?.task;
  const [links, setLinks] = useState<LinkedRecord[]>(() =>
    entry.subjects.map((s) => ({ kind: s.kind, id: s.id, roleLabel: s.roleLabel, displayLabel: s.label })));
  const [uploading, setUploading] = useState(false);
  const [caption, setCaption] = useState("");
  const [tag, setTag] = useState("");
  const { errors, setErrors, setFieldError, clearField } = useFormErrors();
  const draft = useRef({ time, place, point, links });
  // The server copy keeps seconds. Send the time only after a person changes it.
  const timeChanged = useRef(false);

  const autosave = useAutosave({
    save: async () => {
      const d = draft.current;
      const occurredAt = fromDatetimeLocal(d.time);
      if (!occurredAt) {
        setFieldError("occurredAt", "Enter a valid date and time.");
        return { ok: false, error: "Enter a valid date and time." };
      }
      const { data, error } = await api.PATCH("/admin/log-entries/{id}", {
        params: { path: { id: entry.id } },
        body: {
          ...(timeChanged.current ? { occurredAt } : {}),
          locationText: d.place.trim(),
          ...(d.point ? { locationLat: d.point.lat, locationLng: d.point.lng } : { clearLocationCoords: true }),
          subjects: d.links.map((s) => ({ kind: s.kind, id: s.id, ...(s.roleLabel ? { roleLabel: s.roleLabel } : {}) })),
        },
      });
      if (!data) {
        const message = serverMessage(error) ?? "We could not save the changes.";
        const field = serverField(error);
        if (field) setFieldError(field, message);
        return { ok: false, error: message };
      }
      setErrors({});
      onChanged();
      return { ok: true };
    },
  });

  const entryFiles = useEntryFiles({
    onProblem: (message) => (message ? setFieldError("file", message) : clearField("file")),
  });
  // Files that wait keep the dialog open once, so that a person does not lose them.
  const warned = useRef(false);
  const sent = useRef(new Set<File>());

  function choose(files: File[], folder = false) {
    warned.current = false;
    entryFiles.add(files, folder);
  }

  // The files upload one at a time, so each file has the full 100 MB. A file that uploaded
  // leaves the list, so a second try sends only the others.
  async function uploadAll() {
    clearField("file");
    setUploading(true);
    let added = 0;
    let refusal: string | null = null;
    for (const c of entryFiles.chosen) {
      for (const file of c.marked ? [c.file, c.marked] : [c.file]) {
        if (sent.current.has(file)) continue;
        refusal = await upload(file);
        if (refusal) {
          setFieldError("file", `${file.name}: ${refusal}`);
          break;
        }
        sent.current.add(file);
        added++;
      }
      if (refusal) break;
      entryFiles.remove(c.file);
    }
    setUploading(false);
    if (added > 0) {
      flash.success(added === 1 ? "Added 1 file." : `Added ${added} files.`);
      onChanged();
    }
    if (!refusal) {
      setCaption("");
      setTag("");
    }
  }

  const { dragging, nearby, dropProps } = useFileDrop({ disabled: uploading, onDrop: choose });

  /** Uploads one file. It returns the reason for a refusal, or null. */
  async function upload(file: File): Promise<string | null> {
    const fd = new FormData();
    fd.append("file", file);
    if (caption.trim()) fd.append("caption", caption.trim());
    if (tag.trim()) fd.append("evidenceTag", tag.trim());
    const res = await postForm(apiPath(`/admin/log-entries/${entry.id}/evidence`), fd, ENTRY_UPLOAD);
    return res.ok ? null : res.message;
  }

  async function close() {
    if (entryFiles.chosen.length > 0 && !warned.current) {
      warned.current = true;
      setFieldError("file", "These files are not added yet. Add them, or close again to leave them out.");
      return;
    }
    // A refused change keeps the dialog open once, with its reason. The next close leaves it unsaved.
    const seen = autosave.status === "error";
    if ((await autosave.flush()) || seen) onClose();
  }

  return (
    <Dialog name="Edit details and links" title="Edit details and links" busy={uploading} away={choosing} onClose={() => void close()}>
      <div className="space-y-3">
        <div className="grid gap-3 sm:grid-cols-2">
          <div>
            <label htmlFor={`${id}-time`} className={LABEL}>Time</label>
            <input id={`${id}-time`} type="datetime-local" value={time} className={`${FIELD} ${fieldBorder(errors.occurredAt)}`}
              onChange={(e) => {
                setTime(e.target.value);
                timeChanged.current = true;
                draft.current = { ...draft.current, time: e.target.value };
                clearField("occurredAt");
                autosave.schedule();
              }} />
            <FieldError msg={errors.occurredAt} />
          </div>
          <div>
            <label htmlFor={`${id}-place`} className={LABEL}>Place</label>
            <PlaceInput id={`${id}-place`} text={place} point={point} className={FIELD} error={errors.locationText}
              onText={(text) => {
                setPlace(text);
                draft.current = { ...draft.current, place: text };
                clearField("locationText");
                autosave.schedule();
              }}
              onPoint={(next, name) => {
                setPoint(next);
                if (name) setPlace(name);
                draft.current = { ...draft.current, point: next, ...(name ? { place: name } : {}) };
                clearField("locationLat");
                void autosave.saveNow();
              }} />
            <FieldError msg={errors.locationText ?? errors.locationLat ?? errors.locationLng} />
          </div>
        </div>
        <RecordLinkPicker value={links} onChange={(next) => {
          setLinks(next);
          draft.current = { ...draft.current, links: next };
          void autosave.saveNow();
        }} />
        <FieldError msg={errors.subjects} />
        <SaveStatus status={autosave.status} error={autosave.error} onRetry={() => void autosave.retry()} />
        <fieldset {...dropProps} className={`space-y-2 border-t pt-3 ${dragging ? "border-tideline-magenta bg-tideline-fog" : "border-tideline-line"}`} disabled={uploading}>
          <legend className="text-sm font-semibold text-tideline-abyss">Add photos or files</legend>
          <div className="grid gap-3 sm:grid-cols-2">
            <div>
              <label htmlFor={`${id}-caption`} className={LABEL}>Caption (optional)</label>
              <input id={`${id}-caption`} type="text" maxLength={300} value={caption} onChange={(e) => setCaption(e.target.value)} className={`${FIELD} border-slate-300`} />
            </div>
            <div>
              <label htmlFor={`${id}-tag`} className={LABEL}>Evidence tag (optional)</label>
              <input id={`${id}-tag`} type="text" maxLength={80} value={tag} onChange={(e) => setTag(e.target.value)} className={`${FIELD} border-slate-300`} />
            </div>
          </div>
          <ChosenFileList files={entryFiles} disabled={uploading} />
          <EntryDropZone active={nearby || dragging} disabled={uploading} onFiles={choose} />
          <FieldError msg={errors.file} />
          {entryFiles.toSend.length > 0 && (
            <div className="flex justify-end">
              <button type="button" className={PRIMARY} disabled={uploading} onClick={() => void uploadAll()}>
                {uploading ? "Uploading…" : entryFiles.toSend.length === 1 ? "Add 1 file" : `Add ${entryFiles.toSend.length} files`}
              </button>
            </div>
          )}
        </fieldset>
      </div>
    </Dialog>
  );
}

/** The text of the ticked entries, ready to copy to a message. */
export function ShareDialog({ entries, onClose }: { entries: PickedEntry[]; onClose: () => void }) {
  const flash = useFlash();
  const box = useRef<HTMLTextAreaElement>(null);
  const text = shareText(entries);
  const photos = entries.reduce((n, e) => n + e.entry.attachments.length, 0);

  async function copy() {
    try {
      await navigator.clipboard.writeText(text);
      flash.success("Copied the text.");
      onClose();
    } catch {
      box.current?.select();
      flash.error("The browser did not copy the text. It is selected: copy it from the box.");
    }
  }

  const title = entries.length === 1 ? "Share this entry" : `Share ${entries.length} entries`;
  return (
    <Dialog name={title} title={title} onClose={onClose}
      description={`Copy this text, then paste it into a message or an email.${photos ? " Files are not in the text." : ""}`}>
      <textarea ref={box} readOnly aria-label="Text to share" rows={Math.min(14, text.split("\n").length + 1)} value={text} className={`${FIELD} border-slate-300`} />
      <div className="flex justify-end">
        <button type="button" className={PRIMARY} onClick={() => void copy()}>Copy text</button>
      </div>
    </Dialog>
  );
}

/** Adds the ticked entries to an incident that exists, or starts a new one with them. */
export function AddToIncidentDialog({ entries, onClose, onDone }: { entries: PickedEntry[]; onClose: () => void; onDone: () => void }) {
  const flash = useFlash();
  const navigate = useNavigate();
  const id = useId();
  const [incidents, setIncidents] = useState<IncidentSummary[] | null>(null);
  const [q, setQ] = useState("");
  const [title, setTitle] = useState("");
  const [type, setType] = useState<IncidentType>("other");
  const [busy, setBusy] = useState(false);
  const { errors, setErrors, clearAll } = useFormErrors();
  const ids = entries.map((e) => e.entry.id);

  useEffect(() => {
    let active = true;
    void api.GET("/admin/incidents").then(({ data, error }) => {
      if (!active) return;
      setIncidents(data ?? []);
      if (!data) setErrors({ list: serverMessage(error) ?? "We could not read the incidents. Close this box and try again." });
    });
    return () => { active = false; };
    // Read the list once, when the dialog opens.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // An incident that holds every ticked entry already is not a choice.
  const words = q.trim().toLowerCase();
  const choices = (incidents ?? []).filter((inc) =>
    !entries.every((e) => e.entry.incidents.some((i) => i.id === inc.id)) &&
    `${inc.incidentNumber} ${inc.title}`.toLowerCase().includes(words));

  async function addTo(inc: IncidentSummary) {
    clearAll();
    setBusy(true);
    const { data, error } = await api.POST("/admin/incidents/{id}/entries", { params: { path: { id: inc.id } }, body: { logEntryIds: ids } });
    setBusy(false);
    if (!data) return setErrors({ list: serverMessage(error) ?? "We could not add the entries. Try again." });
    flash.success(`Added to ${data.incidentNumber}.`);
    onDone();
  }

  async function start(e: FormEvent) {
    e.preventDefault();
    clearAll();
    if (!title.trim()) return setErrors({ title: "Enter a title for the incident." });
    setBusy(true);
    const { data, error } = await api.POST("/admin/incidents", {
      body: { title: title.trim(), incidentType: type, occurredAt: entries[0].entry.occurredAt, locationText: entries[0].entry.locationText, logEntryIds: ids },
    });
    setBusy(false);
    if (!data) return setErrors({ [serverField(error) ?? "title"]: serverMessage(error) ?? "We could not start the incident. Try again." });
    flash.success(`Started ${data.incidentNumber}.`);
    onDone();
    navigate(`/console/incidents/${data.id}`);
  }

  return (
    <Dialog name="Add to an incident" title={entries.length === 1 ? "Add this entry to an incident" : `Add ${entries.length} entries to an incident`} busy={busy} onClose={onClose}>
      <section aria-label="Incidents that exist" className="space-y-2">
        <input type="search" aria-label="Find an incident" placeholder="Find an incident" value={q} onChange={(e) => setQ(e.target.value)} className={`${FIELD} border-slate-300`} />
        {incidents === null ? <p className="text-sm text-tideline-slate">Loading…</p> : choices.length === 0 ? (
          <p className="text-sm text-tideline-slate">No incident to add to. Start a new one.</p>
        ) : (
          <ul className="max-h-56 divide-y divide-tideline-line overflow-y-auto rounded-lg border border-tideline-line">
            {choices.map((inc) => (
              <li key={inc.id}>
                <button type="button" disabled={busy} onClick={() => void addTo(inc)}
                  className="flex min-h-11 w-full flex-wrap items-baseline justify-between gap-x-3 px-3 py-2 text-left text-sm hover:bg-tideline-fog focus-visible:bg-tideline-fog">
                  <span className="min-w-0 wrap-break-word font-medium text-tideline-abyss">{inc.title}</span>
                  <span className="tideline-mono text-xs text-tideline-slate">{inc.incidentNumber}</span>
                </button>
              </li>
            ))}
          </ul>
        )}
        <FieldError msg={errors.list} />
      </section>
      <form onSubmit={(e) => void start(e)} aria-label="Start a new incident" className="space-y-3 border-t border-tideline-line pt-3">
        <h3 className="text-sm font-semibold text-tideline-abyss">Or start a new one</h3>
        <div>
          <label htmlFor={`${id}-title`} className={LABEL}>Title</label>
          <input id={`${id}-title`} type="text" maxLength={200} value={title} onChange={(e) => setTitle(e.target.value)} className={`${FIELD} ${fieldBorder(errors.title)}`} />
          <FieldError msg={errors.title} />
        </div>
        <div>
          <label htmlFor={`${id}-type`} className={LABEL}>Type of incident</label>
          <select id={`${id}-type`} value={type} onChange={(e) => setType(e.target.value as IncidentType)} className={`${FIELD} ${fieldBorder(errors.incidentType)}`}>
            {INCIDENT_TYPES.map((t) => <option key={t.value} value={t.value}>{t.label}</option>)}
          </select>
          <FieldError msg={errors.incidentType} />
        </div>
        <div className="flex justify-end">
          <button type="submit" className={PRIMARY} disabled={busy}>Start incident</button>
        </div>
      </form>
    </Dialog>
  );
}
