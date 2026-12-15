import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";
import type { components } from "@harbor/core";
import { usePageTitle } from "../usePageTitle";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { apiCall, serverField, serverMessage } from "../lib/apiCall";
import { useFormErrors, FieldError } from "../lib/formErrors";
import { useAutosave } from "../lib/useAutosave";
import { PageShell } from "../ui/PageShell";
import { TextField } from "../ui/TextField";
import { Button } from "../ui/Button";
import { SaveStatus } from "../ui/SaveStatus";
import { formatDay, oneYearAfter, selectClass, tidelineCardClass, tidelineCheckboxClass, tidelineLabelClass, tidelinePrimaryButtonClass, tidelineSecondaryButtonClass, tidelineSurfaceClass, todayInMassachusetts } from "./shared";

type Program = components["schemas"]["ComplianceProgram"];
type Form = {
  legalEntity: string; responsibleId: string; backupId: string; adoptedOn: string; nextReviewOn: string;
  legalConfirmedOn: string; legalConfirmedBy: string; legalNotes: string;
  backupContact: string; counselContact: string; municipalContacts: string;
};

const formOf = (p: Program): Form => ({
  legalEntity: p.legalEntity, responsibleId: p.responsibleId ?? "", backupId: p.backupId ?? "",
  adoptedOn: p.adoptedOn ?? "", nextReviewOn: p.nextReviewOn ?? "",
  legalConfirmedOn: p.legalConfirmedOn ?? "", legalConfirmedBy: p.legalConfirmedBy, legalNotes: p.legalNotes,
  backupContact: p.backupContact, counselContact: p.counselContact, municipalContacts: p.municipalContacts,
});

const DISCRETE_FIELDS = new Set<keyof Form>(["responsibleId", "backupId"]);

// The Program page (#266): who operates PierKeeper, who is responsible, the adoption, and
// the yearly review (201 CMR 17.03(2)(a) and (i)).
export default function ProgramPage() {
  usePageTitle("Security program");
  const flash = useFlash();
  const fe = useFormErrors();
  const [program, setProgram] = useState<Program | null>(null);
  const [form, setForm] = useState<Form | null>(null);
  const formRef = useRef<Form | null>(null);
  const savedFormRef = useRef<Form | null>(null);
  const [reviewOpen, setReviewOpen] = useState(false);
  const [emailsBusy, setEmailsBusy] = useState(false);

  const validateProgram = useCallback((): boolean => {
    const cur = formRef.current;
    if (!cur) return true;
    const errs: Record<string, string> = {};
    const today = todayInMassachusetts();
    if (!cur.legalEntity.trim()) {
      errs.legalEntity = "Enter the legal entity that operates PierKeeper.";
    }
    if (cur.responsibleId && cur.backupId && cur.responsibleId === cur.backupId) {
      errs.backupId = "The backup must be a different person.";
    }
    if (cur.adoptedOn && cur.adoptedOn > today) {
      errs.adoptedOn = "The adoption date cannot be in the future.";
    }
    if (cur.legalConfirmedOn && cur.legalConfirmedOn > today) {
      errs.legalConfirmedOn = "The date cannot be in the future.";
    }
    if (cur.legalConfirmedOn && !cur.legalConfirmedBy.trim()) {
      errs.legalConfirmedBy = "Name the lawyer or firm who confirmed it.";
    }
    if (Object.keys(errs).length > 0) {
      fe.setErrors(errs);
      return false;
    }
    return true;
  }, [fe]);

  const saveProgram = useCallback(async () => {
    const snap = formRef.current;
    if (!snap) return { ok: true };
    if (savedFormRef.current && JSON.stringify(snap) === JSON.stringify(savedFormRef.current)) {
      return { ok: true };
    }
    fe.clearAll();
    try {
      const res = await api.PUT("/admin/compliance/program", {
        body: {
          legalEntity: snap.legalEntity,
          ...(snap.responsibleId ? { responsibleId: snap.responsibleId } : {}),
          ...(snap.backupId ? { backupId: snap.backupId } : {}),
          ...(snap.adoptedOn ? { adoptedOn: snap.adoptedOn } : {}),
          ...(snap.nextReviewOn ? { nextReviewOn: snap.nextReviewOn } : {}),
          ...(snap.legalConfirmedOn ? { legalConfirmedOn: snap.legalConfirmedOn } : {}),
          legalConfirmedBy: snap.legalConfirmedBy,
          legalNotes: snap.legalNotes,
          backupContact: snap.backupContact,
          counselContact: snap.counselContact,
          municipalContacts: snap.municipalContacts,
        },
      });
      if (!res.response.ok || !res.data) {
        const msg = serverMessage(res.error) ?? "Could not save program.";
        const field = serverField(res.error);
        if (field && msg) {
          fe.setFieldError(field, msg);
          return { ok: false, error: "Could not save program." };
        }
        return { ok: false, error: msg };
      }
      const nextSaved = formOf(res.data);
      savedFormRef.current = nextSaved;
      setProgram(res.data);
      if (JSON.stringify(formRef.current) === JSON.stringify(snap)) {
        formRef.current = nextSaved;
        setForm(nextSaved);
      }
      return { ok: true };
    } catch {
      return { ok: false, error: "Could not save program." };
    }
  }, [fe]);

  const autosave = useAutosave({
    save: saveProgram,
    validate: validateProgram,
    enabled: !!form,
  });
  const { reset: resetAutosave } = autosave;

  useEffect(() => {
    void api.GET("/admin/compliance/program").then(({ data }) => {
      if (!data) return;
      const next = formOf(data);
      setProgram(data);
      formRef.current = next;
      savedFormRef.current = next;
      setForm(next);
      resetAutosave();
    });
  }, [resetAutosave]);

  if (!program || !form) {
    return (
      <PageShell title="Security program" maxWidth="max-w-3xl">
        <div className={tidelineSurfaceClass}>
          <p className="text-sm text-tideline-muted">Loading…</p>
        </div>
      </PageShell>
    );
  }

  const set = (k: keyof Form) => (e: { target: { value: string } }) => {
    fe.clearField(k);
    if (k === "responsibleId" || k === "backupId") {
      fe.clearField("backupId");
    }
    if (k === "legalConfirmedBy" || k === "legalConfirmedOn") {
      fe.clearField("legalConfirmedBy");
    }
    const base = formRef.current ?? form;
    const next = { ...base, [k]: e.target.value };
    formRef.current = next;
    setForm(next);
    if (DISCRETE_FIELDS.has(k)) {
      void autosave.saveNow();
    } else {
      autosave.schedule();
    }
  };

  // The switch of the compliance emails saves at once. It keeps the unsaved edits of the form.
  async function setEmails(enabled: boolean) {
    setEmailsBusy(true);
    await apiCall(() => api.PUT("/admin/compliance/emails", { body: { enabled } }), {
      flash,
      success: enabled ? "The compliance emails are on." : "The compliance emails are off.",
      onSuccess: (p) => p && setProgram(p),
    });
    setEmailsBusy(false);
  }

  const people = program.superUsers;
  return (
    <PageShell
      title="Security program"
      subtitle="The written information security program (201 CMR 17.00). The full text is docs/security/wisp.md in the repository."
      maxWidth="max-w-3xl"
    >
      <div className={tidelineSurfaceClass}>
        <form
          aria-label="Security program"
          onSubmit={(e) => {
            e.preventDefault();
            void autosave.flush();
          }}
          className={`mb-8 ${tidelineCardClass} p-5`}
        >
          <TextField label="Legal entity that operates PierKeeper" id="program-legalEntity" required maxLength={200}
            value={form.legalEntity} onChange={set("legalEntity")} onBlur={() => void autosave.flush()} error={fe.errors.legalEntity} />
          <div className="grid gap-x-4 sm:grid-cols-2">
            <label className="mb-4 block">
              <span className={tidelineLabelClass}>Responsible person</span>
              <select id="program-responsibleId" className={selectClass} value={form.responsibleId} onChange={set("responsibleId")}>
                <option value="">Choose a super user</option>
                {people.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
              </select>
              <FieldError msg={fe.errors.responsibleId} />
            </label>
            <label className="mb-4 block">
              <span className={tidelineLabelClass}>Backup</span>
              <select id="program-backupId" className={selectClass} value={form.backupId} onChange={set("backupId")}>
                <option value="">Choose a super user</option>
                {people.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
              </select>
              <FieldError msg={fe.errors.backupId} />
            </label>
            <TextField label="Adopted on" id="program-adoptedOn" type="date" max={todayInMassachusetts()}
              value={form.adoptedOn} onChange={set("adoptedOn")} onBlur={() => void autosave.flush()} error={fe.errors.adoptedOn} />
            <TextField label="Next review" id="program-nextReviewOn" type="date"
              value={form.nextReviewOn} onChange={set("nextReviewOn")} onBlur={() => void autosave.flush()} error={fe.errors.nextReviewOn} />
          </div>
          {program.adoptedOn && (
            <p className="mb-4 text-sm text-tideline-slate">
              Adopted on <span className="tideline-mono tideline-tabular">{formatDay(program.adoptedOn)}</span>{program.adoptedBy ? ` by ${program.adoptedBy.name}` : ""}.
            </p>
          )}
          <p className="mb-4 text-xs text-tideline-muted">The responsible person and the backup must be super users. Add one on the Super users page.</p>

          <fieldset className="mb-4 border-t border-tideline-line pt-4">
            <legend className="mb-2 text-sm font-semibold text-tideline-abyss">Legal applicability</legend>
            <p className="mb-3 text-xs text-tideline-muted">A lawyer confirms whether 201 CMR 17.00 applies to the Town of Provincetown and which data it covers. Record it here.</p>
            <div className="grid gap-x-4 sm:grid-cols-2">
              <TextField label="Confirmed by (lawyer or firm)" id="program-legalConfirmedBy" maxLength={200}
                value={form.legalConfirmedBy} onChange={set("legalConfirmedBy")} onBlur={() => void autosave.flush()} error={fe.errors.legalConfirmedBy} />
              <TextField label="Confirmed on" id="program-legalConfirmedOn" type="date" max={todayInMassachusetts()}
                value={form.legalConfirmedOn} onChange={set("legalConfirmedOn")} onBlur={() => void autosave.flush()} error={fe.errors.legalConfirmedOn} />
            </div>
            <label className="mb-4 block">
              <span className={tidelineLabelClass}>What applies, and the data it covers</span>
              <textarea id="program-legalNotes" rows={2} maxLength={5000} className={selectClass} value={form.legalNotes} onChange={set("legalNotes")} onBlur={() => void autosave.flush()} />
              <FieldError msg={fe.errors.legalNotes} />
            </label>
          </fieldset>

          <fieldset className="mb-4 border-t border-tideline-line pt-4">
            <legend className="mb-2 text-sm font-semibold text-tideline-abyss">Incident contacts</legend>
            <p className="mb-3 text-xs text-tideline-muted">Who to call in an incident, and how. Super users only see this page.</p>
            {([["backupContact", "How to reach the backup (phone, email)"], ["counselContact", "The lawyer (name, phone, email)"],
              ["municipalContacts", "Each municipality's security contact"]] as const).map(([k, label]) => (
              <label key={k} className="mb-4 block">
                <span className={tidelineLabelClass}>{label}</span>
                <textarea id={`program-${k}`} rows={2} maxLength={5000} className={selectClass} value={form[k]} onChange={set(k)} onBlur={() => void autosave.flush()} />
                <FieldError msg={fe.errors[k]} />
              </label>
            ))}
          </fieldset>
          <SaveStatus status={autosave.status} error={autosave.error} onRetry={() => void autosave.retry()} />
        </form>

        <section aria-labelledby="emails-heading" className={`mb-8 ${tidelineCardClass} p-5`}>
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div>
              <h2 id="emails-heading" className="font-semibold text-tideline-abyss">Compliance emails</h2>
              <p className="mt-1 text-sm text-tideline-slate" role="status">
                {program.emailsEnabled ? "The compliance emails are on." : "The compliance emails are off."}
              </p>
            </div>
            <Button
              size="sm"
              variant={program.emailsEnabled ? "secondary" : "primary"}
              className={program.emailsEnabled ? tidelineSecondaryButtonClass : tidelinePrimaryButtonClass}
              disabled={emailsBusy}
              onClick={() => void setEmails(!program.emailsEnabled)}
            >
              {program.emailsEnabled ? "Turn off the emails" : "Turn on the emails"}
            </Button>
          </div>
          <p className="mt-3 text-xs text-tideline-muted">
            These are the reminders of due items and the emails about new findings of the monitoring. They go to every
            super user. The Overview shows each item and each finding, with the emails on or off.
          </p>
        </section>

        <section aria-labelledby="reviews-heading">
          <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
            <h2 id="reviews-heading" className="font-semibold text-tideline-abyss">Reviews</h2>
            {!reviewOpen && (
              <Button size="sm" className={tidelinePrimaryButtonClass} onClick={() => setReviewOpen(true)}>
                Record a review
              </Button>
            )}
          </div>
          {reviewOpen && (
            <ReviewForm
              program={program}
              onDone={(p) => {
                if (p) {
                  setProgram(p);
                  const next = formOf(p);
                  if (savedFormRef.current) savedFormRef.current.nextReviewOn = next.nextReviewOn;
                  if (formRef.current && formRef.current.nextReviewOn === (program.nextReviewOn ?? "")) {
                    const updated = { ...formRef.current, nextReviewOn: next.nextReviewOn };
                    formRef.current = updated;
                    setForm(updated);
                  }
                }
                setReviewOpen(false);
              }}
            />
          )}
          <ul className={`divide-y divide-tideline-line ${tidelineCardClass}`}>
            {program.reviews.map((r) => {
              const no = program.reviewQuestions.filter((q) => r.answers[q.key] === false);
              return (
                <li key={r.id} className="px-4 py-3 text-sm">
                  <div className="font-medium text-tideline-abyss">
                    Reviewed on <span className="tideline-mono tideline-tabular">{formatDay(r.reviewedOn)}</span> by{" "}
                    <span className="tideline-mono">{r.reviewerEmail}</span>
                  </div>
                  <div className="tideline-mono tideline-tabular text-xs text-tideline-slate">
                    Next review: {formatDay(r.nextReviewOn)}
                  </div>
                  {no.length > 0 && (
                    <div className="mt-1 font-medium text-tideline-magenta">
                      Open: {no.map((q) => q.text).join(" ")}
                    </div>
                  )}
                  {r.notes && <div className="mt-1 whitespace-pre-wrap text-tideline-slate">{r.notes}</div>}
                </li>
              );
            })}
            {program.reviews.length === 0 && (
              <li className="px-4 py-3 text-sm text-tideline-muted">No review recorded yet.</li>
            )}
          </ul>
        </section>
      </div>
    </PageShell>
  );
}

function ReviewForm({ program, onDone }: { program: Program; onDone: (p?: Program) => void }) {
  const flash = useFlash();
  const fe = useFormErrors();
  const today = todayInMassachusetts();
  const [reviewedOn, setReviewedOn] = useState(today);
  const [nextReviewOn, setNextReviewOn] = useState(oneYearAfter(today));
  const [answers, setAnswers] = useState<Record<string, boolean>>({});
  const [notes, setNotes] = useState("");
  const [busy, setBusy] = useState(false);

  async function submit(e: FormEvent) {
    e.preventDefault();
    fe.clearAll();
    setBusy(true);
    const full = Object.fromEntries(program.reviewQuestions.map((q) => [q.key, answers[q.key] === true]));
    await apiCall(() => api.POST("/admin/compliance/reviews", { body: { reviewedOn, nextReviewOn, answers: full, notes } }), {
      flash,
      success: "Review recorded.",
      onSuccess: (p) => onDone(p),
      onError: (_status, body) => {
        const field = serverField(body);
        if (field) fe.setFieldError(field, serverMessage(body) ?? "Check this field.");
        return false;
      },
    });
    setBusy(false);
  }

  return (
    <form onSubmit={submit} aria-label="Record a review" className={`mb-4 ${tidelineCardClass} p-5`}>
      <fieldset className="mb-4">
        <legend className="mb-2 text-sm font-medium text-tideline-slate">Tick each statement that is true today. Leave the others open.</legend>
        {program.reviewQuestions.map((q) => (
          <label key={q.key} className="mb-2 flex items-start gap-2 text-sm text-tideline-abyss">
            <input type="checkbox" className={tidelineCheckboxClass} checked={answers[q.key] === true}
              onChange={(e) => setAnswers({ ...answers, [q.key]: e.target.checked })} />
            {q.text}
          </label>
        ))}
      </fieldset>
      <label className="mb-4 block">
        <span className={tidelineLabelClass}>Notes: what changed, and what to fix</span>
        <textarea rows={3} maxLength={5000} className={selectClass} value={notes} onChange={(e) => setNotes(e.target.value)} />
        <FieldError msg={fe.errors.notes} />
      </label>
      <div className="grid gap-x-4 sm:grid-cols-2">
        <TextField label="Reviewed on" type="date" max={today} value={reviewedOn} onChange={(e) => setReviewedOn(e.target.value)} error={fe.errors.reviewedOn} required />
        <TextField label="Next review (at most one year later)" type="date" value={nextReviewOn} onChange={(e) => setNextReviewOn(e.target.value)} error={fe.errors.nextReviewOn} required />
      </div>
      <div className="flex flex-wrap gap-2">
        <Button className={tidelinePrimaryButtonClass} disabled={busy}>{busy ? "Saving…" : "Record the review"}</Button>
        <Button type="button" variant="secondary" className={tidelineSecondaryButtonClass} onClick={() => onDone()}>Cancel</Button>
      </div>
    </form>
  );
}
