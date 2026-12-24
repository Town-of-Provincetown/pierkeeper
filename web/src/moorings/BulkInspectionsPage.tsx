import { useState } from "react";
import { Link, useLocation, useNavigate } from "react-router";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { Notice } from "../auth/ui";
import { useFlash } from "../flash/FlashProvider";
import { isoDay } from "../lib/accounting";
import { serverField, serverMessage } from "../lib/apiCall";
import {
  buildBulkRestoreNavigation, clearBulkSelectionHandoff, clearBulkSelectionRestore,
  createBulkSelectionHandoff, readBulkSelectionHandoff, type BulkSelectionHandoff,
} from "../lib/bulkSelection";
import { useContextSlug } from "../tenant/context";
import { StateGlyph } from "../tideline/StateGlyph";
import { DocumentField } from "../ui/DocumentField";
import { FormShell } from "../ui/FormShell";
import { usePageTitle } from "../usePageTitle";
import { StaffTextarea } from "../ui/StaffTextarea";

export type InspectionMeta = Pick<components["schemas"]["MooringsDirectoryItem"],
  "id" | "label" | "fieldName" | "holderName" | "tenure" | "physicalState" | "inspectionState" | "nextInspectionDueAt">;
type Result = components["schemas"]["BulkMooringInspectionItemResult"];
type Values = {
  inspectedAt: string;
  inspectorName: string;
  result: string;
  notes: string;
  reportDocumentId: string;
};
type Row = { id: string; label: string; meta?: InspectionMeta; edits?: Partial<Values>; failure?: Result };

const directory = "/console/moorings";
const secondary = "min-h-11 rounded-lg border border-tideline-line bg-tideline-paper px-3 text-sm font-medium hover:bg-tideline-fog disabled:opacity-50";
const primary = "min-h-11 rounded-lg bg-tideline-magenta px-4 text-sm font-semibold text-white hover:bg-tideline-magenta-hover disabled:opacity-50";
const input = "block min-h-11 w-full min-w-0 rounded-lg border border-tideline-line bg-tideline-paper px-2 py-2 text-sm";
const panel = "rounded-xl border border-tideline-line bg-tideline-paper p-4";
const fields = "grid min-w-0 gap-3 sm:grid-cols-2 xl:grid-cols-[10rem_9rem_1fr_1fr_1.2fr]";

function countLabel(n: number) {
  return n + (n === 1 ? " inspection" : " inspections");
}

function InspectionFields({ prefix, value, change, onBusyChange, validate }: {
  prefix: string;
  value: Values;
  change: (patch: Partial<Values>) => void;
  onBusyChange: (busy: boolean) => void;
  validate?: boolean;
}) {
  const report = prefix + "-report";
  return (
    <div className={fields}>
      <label className="min-w-0">Inspection date
        <input aria-required="true" className={input} type="date" value={value.inspectedAt}
          onChange={(e) => change({ inspectedAt: e.target.value })} />
        {validate && !value.inspectedAt && <span role="alert">Enter the inspection date.</span>}
      </label>
      <label>Result
        <select className={input} value={value.result} onChange={(e) => change({ result: e.target.value })}>
          <option value="pass">Pass</option>
          <option value="needs_work">Needs work</option>
          <option value="fail">Fail</option>
        </select>
      </label>
      <label className="min-w-0">Inspector name
        <input aria-required="true" className={input} value={value.inspectorName} onChange={(e) => change({ inspectorName: e.target.value })} />
        {validate && !value.inspectorName.trim() && <span role="alert">Enter the inspector name.</span>}
      </label>
      <div className="min-w-0">
        <label htmlFor={`${prefix}-notes`}>Notes</label>
        <StaffTextarea id={`${prefix}-notes`} rows={2} className={input} value={value.notes} onValue={(notes) => change({ notes })} />
      </div>
      <div className="min-w-0 [&_input]:min-h-11">
        {/* A shared report can belong to saved rows. Only remove the reference. */}
        {value.reportDocumentId ? (
          <button type="button" className={secondary} onClick={() => change({ reportDocumentId: "" })}>Clear report</button>
        ) : (
          <>
            <label htmlFor={report}>Inspection report (optional)</label>
            <DocumentField idPrefix={report} fieldLabel="Inspection report" value=""
              onBusyChange={onBusyChange}
              onChange={(id) => change({ reportDocumentId: typeof id === "string" ? id : "" })} />
          </>
        )}
      </div>
    </div>
  );
}

export default function BulkInspectionsPage() {
  usePageTitle("Log inspections");
  const slug = useContextSlug();
  const location = useLocation();
  const [handoff] = useState(() => readBulkSelectionHandoff<InspectionMeta>("log_inspections", slug, location.state));
  if (location.state?.inspectionDenied) {
    return (
      <section className="mx-auto my-12 max-w-md space-y-4 rounded-xl bg-tideline-paper p-6">
        <StateGlyph state="lapses_soon" label="403 · Permission required" />
        <h1 className="text-2xl font-semibold">Access denied</h1>
        <Link to="/">← Back to harbor chart</Link>
      </section>
    );
  }
  if (handoff?.directory !== "moorings" || !handoff.selectedRowIds.length) {
    return <section className="p-6"><h1>Log inspections</h1>
      <p>No moorings selected. The selection may have expired.</p><Link to={directory}>Back to Moorings</Link>
    </section>;
  }
  return <Review handoff={handoff} />;
}

function Review({ handoff }: { handoff: BulkSelectionHandoff<InspectionMeta> }) {
  const navigate = useNavigate();
  const flash = useFlash();
  const [defaults, setDefaults] = useState<Values>(() => ({
    inspectedAt: isoDay(new Date()), result: "pass",
    inspectorName: "", notes: "", reportDocumentId: "",
  }));
  const [rows, setRows] = useState<Row[]>(() => handoff.selectedRowIds.map((id) => {
    const meta = handoff.metaByRowId?.[id];
    return { id, meta, label: meta?.label || id };
  }));
  const [saved, setSaved] = useState<Row[]>([]);
  const [uploading, setUploading] = useState(false);
  const [validate, setValidate] = useState(false);
  const [confirm, setConfirm] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const excluded: Row[] = [];
  const pending: Row[] = [];
  for (const row of rows) {
    if (row.meta?.tenure === "removed" || row.meta?.physicalState === "removed") excluded.push(row);
    else pending.push(row);
  }
  const count = pending.length;
  const overLimit = count > 200;
  const retry = pending.some((row) => row.failure);
  const busy = saving || uploading;
  const values = (row: Row) => ({ ...defaults, ...row.edits });
  const applyDefaults = () => setRows(rows.map((row) => ({ ...row, edits: undefined })));
  const remove = (row: Row) => setRows(rows.filter((item) => item !== row));

  function leave(restore: boolean) {
    clearBulkSelectionHandoff("log_inspections", handoff.tenantSlug);
    if (restore) {
      const nav = buildBulkRestoreNavigation(handoff, directory);
      navigate(nav.to, { replace: true, state: nav.state });
    } else {
      clearBulkSelectionRestore("moorings", handoff.tenantSlug);
      navigate(handoff.returnTo, { replace: true });
    }
  }

  async function submit() {
    if (busy || !count || overLimit) return;
    setValidate(true);
    setError("");
    const items = pending.map((row) => {
      const { reportDocumentId, inspectorName, ...rest } = values(row);
      return { mooringId: row.id, ...rest, inspectorName: inspectorName.trim(),
        ...(reportDocumentId ? { reportDocumentId } : { clearReportDocumentId: true }) };
    });
    if (items.some((item) => !item.inspectedAt || !item.inspectorName)) {
      setError("Enter an inspection date and inspector name for each row.");
      return;
    }
    if (!confirm) {
      setConfirm(true);
      return;
    }
    setSaving(true);
    try {
      const { data, response, error } = await api.POST("/admin/moorings/inspections/bulk", { body: { items } });
      if (response.status === 403 || response.status === 401) {
        clearBulkSelectionHandoff("log_inspections", handoff.tenantSlug);
        navigate("/console/moorings/log-inspections", { replace: true, state: { inspectionDenied: true } });
        return;
      }
      if (!data) {
        setError([serverField(error), serverMessage(error) || "Could not save inspections."].filter(Boolean).join(" · "));
        return;
      }
      const total = saved.length + data.savedCount;
      if (!data.errorCount) {
        flash.success("Saved " + countLabel(total));
        leave(false);
        return;
      }
      const results = new Map(data.results.map((result) => [result.mooringId, result]));
      const completed = pending.filter((row) => results.get(row.id)?.status === "saved");
      const failed = pending.filter((row) => results.get(row.id)?.status === "error")
        .map((row) => ({ ...row, failure: results.get(row.id) }));
      setSaved([...saved, ...completed]);
      setRows(failed);
      // Replace both copies of the selection so refresh cannot repeat a saved inspection.
      const { locationState } = createBulkSelectionHandoff({
        ...handoff, selectedRowIds: failed.map((row) => row.id), fallbackReturnTo: directory,
      });
      navigate("/console/moorings/log-inspections", { replace: true, state: locationState });
    } catch {
      setError("Could not verify the save. Check the inspection history before you retry.");
    } finally {
      setSaving(false);
      setConfirm(false);
    }
  }

  return (
    <div className="mx-auto max-w-7xl space-y-4 p-3 text-sm text-tideline-abyss sm:p-6">
      <h1 className="text-2xl font-semibold">Log inspections</h1>
      {excluded.map((row) => (
        <div key={row.id} className={panel}>{row.label} · Excluded because this mooring was removed.{" "}
          <button className={secondary} disabled={busy || confirm} onClick={() => remove(row)}>Remove row</button>
        </div>
      ))}
      {(retry || saved.length > 0) && (
        <Notice kind="info">Saved {countLabel(saved.length)} · {count} {count === 1 ? "needs" : "need"} attention
          <ul>{saved.map((row) => <li key={row.id}>{row.label} · Saved ✓</li>)}</ul>
        </Notice>
      )}
      <fieldset disabled={confirm || busy} className="min-w-0 space-y-4">
        <FormShell embedded aria-label="Shared defaults" className={panel + " space-y-3"}
          onSubmit={applyDefaults}>
          <h2 className="text-lg font-semibold">Shared defaults</h2>
          <InspectionFields prefix="shared" value={defaults} change={(patch) => setDefaults((prev) => ({ ...prev, ...patch }))} onBusyChange={setUploading} />
          <button type="button" className={secondary} disabled={busy || !count}
            onClick={applyDefaults}>
            Apply defaults to {count} {count === 1 ? "row" : "rows"}
          </button>
        </FormShell>
        {overLimit && <Notice kind="error">Review up to 200 inspections. Remove {count - 200} {count === 201 ? "row" : "rows"} to continue.</Notice>}
        <table className="block w-full xl:table xl:table-fixed">
          <caption className="mb-2 block text-left text-lg font-semibold xl:table-caption">Review moorings ({count})</caption>
          <thead className="hidden xl:table-header-group">
            <tr><th className="w-44 text-left">Mooring</th><th className="text-left">Inspection</th></tr>
          </thead>
          <tbody className="block space-y-3 xl:table-row-group">
            {pending.map((row) => (
              <tr key={row.id} aria-label={row.label} className="block rounded-xl border border-tideline-line bg-tideline-paper align-top xl:table-row">
                <th scope="row" className="block break-words p-3 text-left xl:table-cell">
                  {row.label}
                  <div className="font-normal">{[row.meta?.fieldName, row.meta?.holderName].filter(Boolean).join(" · ")}</div>
                  <div className="text-xs">{row.edits ? "Edited" : "Defaults"}</div>
                  <button type="button" className={secondary + " mt-2"} disabled={busy} onClick={() => remove(row)}>Remove row</button>
                </th>
                <td className="block min-w-0 p-3 xl:table-cell">
                  {row.failure && <Notice kind="error">{[row.failure.field, row.failure.error].filter(Boolean).join(" · ")}</Notice>}
                  <InspectionFields prefix={row.id} value={values(row)} validate={validate} onBusyChange={setUploading}
                    change={(patch) => setRows((prev) => prev.map((item) => item.id === row.id
                      ? { ...item, edits: { ...item.edits, ...patch } } : item))} />
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </fieldset>
      {uploading && <Notice kind="info">Uploading the report…</Notice>}
      {error && <Notice kind="error">{error}</Notice>}
      {confirm && <Notice kind="info">Confirm that the details are correct for {countLabel(count)}.</Notice>}
      <div className="flex flex-wrap justify-end gap-3">
        <button className={secondary} disabled={busy} onClick={() => leave(!saved.length)}>{saved.length ? "Return to Moorings" : "Cancel"}</button>
        {confirm && <button className={secondary} disabled={busy} onClick={() => setConfirm(false)}>Edit rows</button>}
        <button key={confirm ? "confirm" : "review"} className={primary} disabled={busy || !count || overLimit} onClick={submit}>
          {saving ? "Saving…" : (confirm ? "Confirm " : retry ? "Retry " : "Log ") + countLabel(count)}
        </button>
      </div>
    </div>
  );
}
