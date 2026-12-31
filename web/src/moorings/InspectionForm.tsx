import { useEffect, useRef, useState, type FormEvent } from "react";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { serverField, serverMessage } from "../lib/apiCall";
import { apiPath } from "../lib/appBase";
import { formatDay } from "../lib/format";
import { FieldError, useFormErrors } from "../lib/formErrors";
import { DocumentField } from "../ui/DocumentField";
import { FormShell } from "../ui/FormShell";
import { useRecordDraft, type InspectionDraft } from "../nav/recordDraftStore";
import { StaffTextarea } from "../ui/StaffTextarea";

export type MooringInspection = components["schemas"]["MooringInspection"];
export type MooringInspectionSummary = components["schemas"]["MooringInspectionSummary"];
export type MooringInspectionResult = components["schemas"]["MooringInspectionResult"];
export type MooringInspectionRecordResponse = components["schemas"]["MooringInspectionRecordResponse"];
export type MooringInspectionsResponse = components["schemas"]["MooringInspectionsResponse"];

export interface InspectionFormProps {
  mooringId: string;
  mode: "create" | "correct";
  initialInspection?: MooringInspection;
  embedded?: boolean;
  onSaved: (record: MooringInspectionRecordResponse) => void;
  onCancel: () => void;
}

const RESULT_OPTIONS: ReadonlyArray<{ value: MooringInspectionResult; label: string }> = [
  { value: "pass", label: "Pass" },
  { value: "needs_work", label: "Needs work" },
  { value: "fail", label: "Fail" },
];

const FIELD_IDS: Readonly<Record<string, string>> = {
  inspectedAt: "inspection-date",
  inspectorName: "inspection-inspector",
  result: "inspection-result",
  notes: "inspection-notes",
  reportDocumentId: "inspection-report",
};

function todayLocalDate(): string {
  const now = new Date();
  const yyyy = now.getFullYear();
  const mm = String(now.getMonth() + 1).padStart(2, "0");
  const dd = String(now.getDate()).padStart(2, "0");
  return `${yyyy}-${mm}-${dd}`;
}

function normalizeResult(raw: string | undefined): MooringInspectionResult {
  if (raw === "needs_work" || raw === "fail") return raw;
  return "pass";
}

function focusField(field: string) {
  const targetId = FIELD_IDS[field];
  if (!targetId || typeof document === "undefined") return;
  const el = document.getElementById(targetId);
  if (el && typeof el.focus === "function") el.focus();
}

/**
 * Inline Tideline FormShell form for logging or correcting a mooring inspection (#481).
 * Uses FormShell so it never nests a <form> inside another <form>.
 */
export function InspectionForm({
  mooringId,
  mode,
  initialInspection,
  embedded = false,
  onSaved,
  onCancel,
}: InspectionFormProps) {
  const flash = useFlash();
  const fe = useFormErrors();
  const dateInputRef = useRef<HTMLInputElement>(null);
  const { draft: recordDraft, setFieldDraft } = useRecordDraft(
    mooringId ? `mooring:${mooringId}` : null,
  );

  const existingReportId =
    mode === "correct" ? (initialInspection?.reportDocumentId ?? "") : "";

  const savedInspection =
    recordDraft?.inspection?.open &&
    recordDraft.inspection.mode === mode &&
    (mode !== "correct" || recordDraft.inspection.initialInspectionId === initialInspection?.id)
      ? recordDraft.inspection
      : undefined;

  const [inspectedAt, setInspectedAt] = useState<string>(() =>
    savedInspection?.inspectedAt ??
    (mode === "correct" && initialInspection
      ? initialInspection.inspectedAt.slice(0, 10)
      : todayLocalDate()),
  );
  const [inspectorName, setInspectorName] = useState<string>(() =>
    savedInspection?.inspectorName ??
    (mode === "correct" && initialInspection ? initialInspection.inspectorName : ""),
  );
  const [result, setResult] = useState<MooringInspectionResult>(() =>
    normalizeResult(
      savedInspection?.result ??
        (mode === "correct" && initialInspection ? initialInspection.result : "pass"),
    ),
  );
  const [notes, setNotes] = useState<string>(() =>
    savedInspection?.notes ??
    (mode === "correct" && initialInspection ? (initialInspection.notes ?? "") : ""),
  );
  const [reportDocumentId, setReportDocumentId] = useState<string>(
    () => savedInspection?.reportDocumentId ?? existingReportId,
  );
  const [docBusy, setDocBusy] = useState(false);
  const [busy, setBusy] = useState(false);
  const [submitError, setSubmitError] = useState<string | null>(null);

  function persistDraft(patch: Partial<InspectionDraft>) {
    if (!mooringId) return;
    setFieldDraft({
      inspection: {
        open: true,
        mode,
        initialInspectionId: mode === "correct" ? initialInspection?.id : undefined,
        inspectedAt,
        inspectorName,
        result,
        notes,
        reportDocumentId,
        ...patch,
      },
    });
  }

  function handleCancel() {
    if (mooringId) {
      setFieldDraft({ inspection: undefined });
    }
    onCancel();
  }

  useEffect(() => {
    dateInputRef.current?.focus();
    if (mooringId && !savedInspection) {
      setFieldDraft({
        inspection: {
          open: true,
          mode,
          initialInspectionId: mode === "correct" ? initialInspection?.id : undefined,
          inspectedAt,
          inspectorName,
          result,
          notes,
          reportDocumentId,
        },
      });
    }
    // Only record initial open state for the active mooring/mode once on mount or mode switch.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [mooringId, mode, initialInspection?.id]);

  const keepingPriorReport =
    mode === "correct" &&
    Boolean(existingReportId) &&
    reportDocumentId === existingReportId;

  async function submit(e?: FormEvent) {
    e?.preventDefault();
    if (busy || docBusy) return;

    fe.clearAll();
    setSubmitError(null);

    if (!inspectedAt.trim()) {
      const msg = "Enter the inspection date.";
      fe.setFieldError("inspectedAt", msg);
      setSubmitError(msg);
      focusField("inspectedAt");
      return;
    }

    if (!inspectorName.trim()) {
      const msg = "Enter the inspector name.";
      fe.setFieldError("inspectorName", msg);
      setSubmitError(msg);
      focusField("inspectorName");
      return;
    }

    setBusy(true);
    const body = {
      inspectedAt: inspectedAt.trim(),
      inspectorName: inspectorName.trim(),
      result,
      notes: notes.trim(),
      reportDocumentId: reportDocumentId.trim() ? reportDocumentId.trim() : null,
    };

    try {
      const res =
        mode === "correct" && initialInspection
          ? await api.POST("/admin/moorings/{id}/inspections/{inspectionId}/correct", {
              params: { path: { id: mooringId, inspectionId: initialInspection.id } },
              body,
            })
          : await api.POST("/admin/moorings/{id}/inspections", {
              params: { path: { id: mooringId } },
              body,
            });

      if (!res.response.ok || !res.data) {
        const msg =
          serverMessage(res.error) ??
          (mode === "correct"
            ? "Could not correct inspection."
            : "Could not log inspection.");
        const field = serverField(res.error);
        if (field && field in FIELD_IDS) {
          fe.setFieldError(field, msg);
          focusField(field);
        }
        setSubmitError(msg);
        return;
      }

      if (mooringId) {
        setFieldDraft({ inspection: undefined });
      }
      flash.success(
        mode === "correct" ? "Inspection corrected." : "Inspection recorded.",
      );
      onSaved(res.data);
    } catch {
      setSubmitError(
        mode === "correct"
          ? "Could not correct inspection."
          : "Could not log inspection.",
      );
    } finally {
      setBusy(false);
    }
  }

  const title = mode === "correct" ? "Correct inspection" : "Log inspection";
  const submitLabel = busy
    ? "Saving…"
    : mode === "correct"
      ? "Correct"
      : "Log inspection";

  return (
    <section
      aria-labelledby="inspection-form-heading"
      className="tideline-glass-task rounded-2xl border border-tideline-line p-4 sm:p-5"
    >
      <div className="mb-4 flex flex-wrap items-start justify-between gap-2">
        <div>
          <h3
            id="inspection-form-heading"
            className="text-base font-semibold tracking-tight text-tideline-abyss"
          >
            {title}
          </h3>
          {mode === "correct" && initialInspection && (
            <p className="mt-1 text-xs text-tideline-slate">
              Recording a correction supersedes the{" "}
              <span className="tideline-tabular">
                {formatDay(initialInspection.inspectedAt.slice(0, 10))}
              </span>{" "}
              inspection and preserves history.
            </p>
          )}
        </div>
        <button
          type="button"
          onClick={handleCancel}
          disabled={busy}
          className="inline-flex min-h-11 items-center justify-center rounded-lg border border-tideline-line bg-tideline-paper px-3 py-1.5 text-xs font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-50 sm:min-h-9 motion-reduce:transition-none"
        >
          Cancel
        </button>
      </div>

      <FormShell
        embedded={embedded}
        onSubmit={(e) => void submit(e)}
        className="space-y-4"
      >
        {submitError && (
          <div
            role="alert"
            className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-red-300 bg-red-50 px-3.5 py-2.5 text-xs text-red-900"
          >
            <span>{submitError}</span>
            <button
              type="button"
              onClick={() => void submit()}
              disabled={busy || docBusy}
              className="inline-flex min-h-11 items-center justify-center rounded-lg border border-red-300 bg-white px-3 py-1.5 text-xs font-semibold text-red-900 transition-colors hover:bg-red-100 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-50 sm:min-h-9 motion-reduce:transition-none"
            >
              Retry
            </button>
          </div>
        )}

        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <div>
            <label
              htmlFor="inspection-date"
              className="block text-xs font-medium text-tideline-slate"
            >
              Inspection date
            </label>
            <input
              ref={dateInputRef}
              id="inspection-date"
              type="date"
              value={inspectedAt}
              aria-invalid={Boolean(fe.errors.inspectedAt)}
              onChange={(e) => {
                const next = e.target.value;
                fe.clearField("inspectedAt");
                setSubmitError(null);
                setInspectedAt(next);
                persistDraft({ inspectedAt: next });
              }}
              className={`mt-1.5 min-h-11 w-full rounded-lg border ${
                fe.errors.inspectedAt ? "border-red-400" : "border-tideline-line"
              } bg-tideline-paper px-3 py-2 text-sm text-tideline-abyss tideline-tabular focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta`}
            />
            <FieldError msg={fe.errors.inspectedAt} />
          </div>

          <div>
            <label
              htmlFor="inspection-result"
              className="block text-xs font-medium text-tideline-slate"
            >
              Result
            </label>
            <select
              id="inspection-result"
              value={result}
              aria-invalid={Boolean(fe.errors.result)}
              onChange={(e) => {
                const next = normalizeResult(e.target.value);
                fe.clearField("result");
                setSubmitError(null);
                setResult(next);
                persistDraft({ result: next });
              }}
              className={`mt-1.5 min-h-11 w-full rounded-lg border ${
                fe.errors.result ? "border-red-400" : "border-tideline-line"
              } bg-tideline-paper px-3 py-2 text-sm font-medium text-tideline-abyss focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta`}
            >
              {RESULT_OPTIONS.map((opt) => (
                <option key={opt.value} value={opt.value}>
                  {opt.label}
                </option>
              ))}
            </select>
            <FieldError msg={fe.errors.result} />
          </div>
        </div>

        <div>
          <label
            htmlFor="inspection-inspector"
            className="block text-xs font-medium text-tideline-slate"
          >
            Inspector name
          </label>
          <input
            id="inspection-inspector"
            type="text"
            maxLength={200}
            placeholder="Diver or inspector name"
            value={inspectorName}
            aria-invalid={Boolean(fe.errors.inspectorName)}
            onChange={(e) => {
              const next = e.target.value;
              fe.clearField("inspectorName");
              setSubmitError(null);
              setInspectorName(next);
              persistDraft({ inspectorName: next });
            }}
            className={`mt-1.5 min-h-11 w-full rounded-lg border ${
              fe.errors.inspectorName ? "border-red-400" : "border-tideline-line"
            } bg-tideline-paper px-3 py-2 text-sm text-tideline-abyss focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta`}
          />
          <FieldError msg={fe.errors.inspectorName} />
        </div>

        <div>
          <label
            htmlFor="inspection-notes"
            className="block text-xs font-medium text-tideline-slate"
          >
            Notes
          </label>
          <StaffTextarea
            id="inspection-notes"
            rows={3}
            maxLength={4000}
            placeholder="Condition details, chain wear, or follow-up notes"
            value={notes}
            aria-invalid={Boolean(fe.errors.notes)}
            onValue={(next) => {
              fe.clearField("notes");
              setSubmitError(null);
              setNotes(next);
              persistDraft({ notes: next });
            }}
            className={`mt-1.5 w-full rounded-lg border ${
              fe.errors.notes ? "border-red-400" : "border-tideline-line"
            } bg-tideline-paper px-3 py-2 text-sm text-tideline-abyss focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta`}
          />
          <FieldError msg={fe.errors.notes} />
        </div>

        <div>
          <span className="mb-1.5 block text-xs font-medium text-tideline-slate">
            Inspection report (optional)
          </span>
          {keepingPriorReport ? (
            <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-tideline-line bg-tideline-paper px-3 py-2 text-sm">
              <a
                href={apiPath(`/admin/documents/${encodeURIComponent(reportDocumentId)}`)}
                target="_blank"
                rel="noreferrer"
                className="font-medium text-tideline-abyss underline decoration-tideline-line underline-offset-3 hover:text-tideline-magenta-hover hover:decoration-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta"
              >
                Current inspection report
              </a>
              <button
                type="button"
                onClick={() => {
                  fe.clearField("reportDocumentId");
                  setSubmitError(null);
                  setReportDocumentId("");
                  persistDraft({ reportDocumentId: "" });
                }}
                className="inline-flex min-h-11 items-center justify-center rounded-lg border border-tideline-line bg-tideline-paper px-3 py-1 text-xs font-medium text-tideline-abyss hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta sm:min-h-9"
              >
                Replace report
              </button>
              <FieldError msg={fe.errors.reportDocumentId} />
            </div>
          ) : (
            <DocumentField
              value={reportDocumentId}
              onChange={(next) => {
                const nextDocId = typeof next === "string" ? next : "";
                fe.clearField("reportDocumentId");
                setSubmitError(null);
                setReportDocumentId(nextDocId);
                persistDraft({ reportDocumentId: nextDocId });
              }}
              error={fe.errors.reportDocumentId}
              idPrefix="inspection-report"
              fieldLabel="Inspection report"
              onBusyChange={setDocBusy}
            />
          )}
        </div>

        <div className="flex flex-wrap items-center gap-2 pt-1">
          <button
            type={embedded ? "button" : "submit"}
            onClick={embedded ? () => void submit() : undefined}
            disabled={busy || docBusy}
            className="inline-flex min-h-11 items-center justify-center rounded-lg border border-transparent bg-tideline-magenta px-4 py-2 text-sm font-semibold text-white transition-colors hover:bg-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-50 motion-reduce:transition-none"
          >
            {submitLabel}
          </button>
          <button
            type="button"
            onClick={handleCancel}
            disabled={busy}
            className="inline-flex min-h-11 items-center justify-center rounded-lg border border-tideline-line bg-tideline-paper px-4 py-2 text-sm font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-50 motion-reduce:transition-none"
          >
            Cancel
          </button>
        </div>
      </FormShell>
    </section>
  );
}
