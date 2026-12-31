import { useEffect, useState } from "react";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { FieldError, fieldBorder } from "../lib/formErrors";
import { Button } from "../ui/Button";
import { TextField } from "../ui/TextField";
import { AREAS, KINDS, PRIORITIES, selectClass, tidelineSecondaryButtonClass, type TrackerArea, type TrackerItem, type TrackerKind, type TrackerPriority } from "./shared";

type Municipality = components["schemas"]["Municipality"];

/** The parts of an item that the new form and the detail page both edit. */
export type ItemDraft = {
  kind: TrackerKind;
  title: string;
  whatItDoes: string;
  howItDoesIt: string;
  whatHappened: string;
  whatShouldHaveHappened: string;
  stepsToRecreate: string;
  priority: TrackerPriority | "";
  areas: TrackerArea[];
  municipalityId: string;
  pageUrl: string;
};

export const emptyDraft = (kind: TrackerKind = "feature"): ItemDraft => ({
  kind, title: "", whatItDoes: "", howItDoesIt: "", whatHappened: "", whatShouldHaveHappened: "",
  stepsToRecreate: "", priority: "", areas: [], municipalityId: "", pageUrl: "",
});

export const draftOf = (it: TrackerItem): ItemDraft => ({
  kind: it.kind, title: it.title, whatItDoes: it.whatItDoes, howItDoesIt: it.howItDoesIt, whatHappened: it.whatHappened,
  whatShouldHaveHappened: it.whatShouldHaveHappened, stepsToRecreate: it.stepsToRecreate, priority: it.priority ?? "",
  areas: it.areas, municipalityId: it.municipality?.id ?? "", pageUrl: it.pageUrl,
});

/** The request body of a draft. Empty choices are left out. */
export function draftBody(d: ItemDraft): components["schemas"]["TrackerItemInput"] {
  return {
    kind: d.kind, title: d.title, whatItDoes: d.whatItDoes, howItDoesIt: d.howItDoesIt, whatHappened: d.whatHappened,
    whatShouldHaveHappened: d.whatShouldHaveHappened, stepsToRecreate: d.stepsToRecreate,
    ...(d.priority ? { priority: d.priority } : {}), areas: d.areas,
    ...(d.municipalityId ? { municipalityId: d.municipalityId } : {}), pageUrl: d.pageUrl,
  };
}

/** The first check of the form, before the server: a title and the first part of the template. */
export function draftErrors(d: ItemDraft): Record<string, string> {
  const errs: Record<string, string> = {};
  if (!d.title.trim()) errs.title = "Enter a title.";
  if (d.kind === "feature" && !d.whatItDoes.trim()) errs.whatItDoes = "Write what the feature does.";
  if (d.kind === "bug" && !d.whatHappened.trim()) errs.whatHappened = "Write what happened.";
  return errs;
}

export function TextArea({ label, hint, value, onChange, onBlur, error, rows = 4 }: {
  label: string; hint?: string; value: string; onChange: (v: string) => void; onBlur?: () => void; error?: string; rows?: number;
}) {
  return (
    <label className="mb-4 block">
      <span className="mb-1 block text-sm font-medium text-tideline-slate">{label}</span>
      {hint && <span className="mb-1 block text-xs text-tideline-muted">{hint}</span>}
      <textarea
        rows={rows}
        maxLength={20000}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        onBlur={onBlur}
        className={`w-full rounded-lg border bg-tideline-paper px-3 py-2 text-tideline-abyss outline-hidden focus:ring-2 focus:ring-tideline-slate ${error ? "border-tideline-magenta" : fieldBorder(error)}`}
      />
      <FieldError msg={error} />
    </label>
  );
}

/** The municipalities, for the "Municipality" choice. */
export function useMunicipalities() {
  const [rows, setRows] = useState<Municipality[]>([]);
  useEffect(() => {
    void api.GET("/admin/tenants").then(({ data }) => setRows(data ?? []));
  }, []);
  return rows;
}

const OPTIONAL_PARTS: Record<TrackerKind, (keyof ItemDraft)[]> = {
  feature: ["howItDoesIt"],
  bug: ["whatShouldHaveHappened", "stepsToRecreate"],
};

/**
 * The fields of an item. A feature shows the two parts of the feature template, a bug the
 * three parts of the bug template (docs/process/issues.md). With `tuckEmpty`, the empty optional
 * parts wait behind "Add details": the sender of feedback never saw those fields.
 */
export function ItemFields({ draft, onChange, onBlur, errors, municipalities, tuckEmpty = false }: {
  draft: ItemDraft;
  onChange: (next: ItemDraft, field: keyof ItemDraft) => void;
  onBlur?: (field: keyof ItemDraft) => void;
  errors: Record<string, string | undefined>;
  municipalities: Municipality[];
  tuckEmpty?: boolean;
}) {
  const [showAll, setShowAll] = useState(!tuckEmpty);
  const set = <K extends keyof ItemDraft>(field: K, value: ItemDraft[K]) => {
    // An optional part that the user empties stays on the page while the user edits it.
    if (OPTIONAL_PARTS[draft.kind].includes(field)) setShowAll(true);
    onChange({ ...draft, [field]: value }, field);
  };
  const shows = (field: keyof ItemDraft) => showAll || !!draft[field] || !!errors[field];
  const blur = (field: keyof ItemDraft) => () => onBlur?.(field);
  const toggleArea = (a: TrackerArea, on: boolean) =>
    set("areas", AREAS.filter((x) => (x === a ? on : draft.areas.includes(x))));
  return (
    <>
      <fieldset className="mb-4">
        <legend className="mb-1 text-sm font-medium text-tideline-slate">Kind</legend>
        <div className="flex gap-4">
          {KINDS.map((k) => (
            <label key={k.value} className="flex items-center gap-2 text-sm text-tideline-abyss">
              <input
                type="radio"
                name="tracker-kind"
                value={k.value}
                checked={draft.kind === k.value}
                onChange={() => set("kind", k.value)}
                className="accent-tideline-abyss"
              />
              {k.label}
            </label>
          ))}
        </div>
        <FieldError msg={errors.kind} />
      </fieldset>
      <TextField label="Title" maxLength={200} value={draft.title} onChange={(e) => set("title", e.target.value)} onBlur={blur("title")} error={errors.title} />
      {draft.kind === "feature" ? (
        <>
          <TextArea label="What it does" hint="What the feature does, for whom." value={draft.whatItDoes} onChange={(v) => set("whatItDoes", v)} onBlur={blur("whatItDoes")} error={errors.whatItDoes} />
          {shows("howItDoesIt") && (
            <TextArea label="How it does it (optional)" hint="The pages, buttons and rules." value={draft.howItDoesIt} onChange={(v) => set("howItDoesIt", v)} onBlur={blur("howItDoesIt")} error={errors.howItDoesIt} />
          )}
        </>
      ) : (
        <>
          <TextArea label="What happened" value={draft.whatHappened} onChange={(v) => set("whatHappened", v)} onBlur={blur("whatHappened")} error={errors.whatHappened} />
          {shows("whatShouldHaveHappened") && (
            <TextArea label="What should have happened (optional)" value={draft.whatShouldHaveHappened} onChange={(v) => set("whatShouldHaveHappened", v)} onBlur={blur("whatShouldHaveHappened")} error={errors.whatShouldHaveHappened} rows={3} />
          )}
          {shows("stepsToRecreate") && (
            <TextArea label="Steps to recreate (optional)" value={draft.stepsToRecreate} onChange={(v) => set("stepsToRecreate", v)} onBlur={blur("stepsToRecreate")} error={errors.stepsToRecreate} />
          )}
        </>
      )}
      {!OPTIONAL_PARTS[draft.kind].every(shows) && (
        <Button type="button" size="sm" variant="secondary" className={`mb-4 ${tidelineSecondaryButtonClass}`} onClick={() => setShowAll(true)}>
          Add details
        </Button>
      )}
      <div className="grid gap-x-4 sm:grid-cols-2">
        <label className="mb-4 block">
          <span className="mb-1 block text-sm font-medium text-tideline-slate">Priority</span>
          <select className={selectClass} value={draft.priority} onChange={(e) => set("priority", e.target.value as TrackerPriority | "")}>
            <option value="">No priority</option>
            {PRIORITIES.map((p) => <option key={p.value} value={p.value}>{p.label}</option>)}
          </select>
          <FieldError msg={errors.priority} />
        </label>
        <label className="mb-4 block">
          <span className="mb-1 block text-sm font-medium text-tideline-slate">Municipality (optional)</span>
          <select className={selectClass} value={draft.municipalityId} onChange={(e) => set("municipalityId", e.target.value)}>
            <option value="">None</option>
            {municipalities.map((m) => <option key={m.id} value={m.id}>{m.name}</option>)}
          </select>
          <FieldError msg={errors.municipalityId} />
        </label>
      </div>
      <TextField label="Address of the page (optional)" type="url" maxLength={2000} placeholder="https://pierkeeper.com/provincetown/admin/permits"
        value={draft.pageUrl} onChange={(e) => set("pageUrl", e.target.value)} onBlur={blur("pageUrl")} error={errors.pageUrl} />
      <fieldset className="mb-4">
        <legend className="mb-1 text-sm font-medium text-tideline-slate">Areas</legend>
        <div className="flex flex-wrap gap-x-4 gap-y-1">
          {AREAS.map((a) => (
            <label key={a} className="flex items-center gap-1.5 text-sm text-tideline-abyss">
              <input type="checkbox" checked={draft.areas.includes(a)} onChange={(e) => toggleArea(a, e.target.checked)} className="accent-tideline-abyss" />
              <span className="tideline-mono">{a}</span>
            </label>
          ))}
        </div>
        <FieldError msg={errors.areas} />
      </fieldset>
    </>
  );
}
