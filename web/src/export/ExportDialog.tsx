import { useState } from "react";
import { Button } from "../ui/Button";
import { Dialog } from "../ui/Dialog";
import { useStartExport, type ExportBody } from "./ExportProvider";

export interface ExportColumn {
  key: string;
  label: string;
  /** The column is ticked when the dialog opens: the list shows it. */
  shown: boolean;
}

/** ExportDialog says which rows the file holds, and lets the person choose its columns. */
export function ExportDialog({
  path,
  records,
  scope,
  columns,
  body,
  onClose,
}: {
  path: string;
  /** The records in the plural, such as "moorings". */
  records: string;
  /** One sentence that says which rows the file holds. */
  scope: string;
  columns: readonly ExportColumn[];
  body: Pick<ExportBody, "selectedIds" | "filters">;
  onClose: () => void;
}) {
  const start = useStartExport();
  const [chosen, setChosen] = useState<ReadonlySet<string>>(
    () => new Set(columns.filter((c) => c.shown).map((c) => c.key)),
  );
  const all = columns.every((c) => chosen.has(c.key));

  function toggle(key: string) {
    setChosen((cur) => {
      const next = new Set(cur);
      if (!next.delete(key)) next.add(key);
      return next;
    });
  }

  function submit() {
    start?.({
      path,
      records,
      body: {
        ...body,
        columns: columns.filter((c) => chosen.has(c.key)).map((c) => c.key),
        timeZone: Intl.DateTimeFormat().resolvedOptions().timeZone,
      },
    });
    onClose();
  }

  return (
    <Dialog name={`Export ${records}`} title={`Export ${records}`} description={scope} onClose={onClose}>
      <fieldset className="space-y-2">
        <div className="flex items-center justify-between gap-3">
          <legend className="float-left text-sm font-semibold text-slate-800">Columns</legend>
          <button
            type="button"
            className="min-h-9 text-sm text-slate-600 underline"
            onClick={() => setChosen(new Set(all ? [] : columns.map((c) => c.key)))}
          >
            {all ? "Clear all" : "Choose all"}
          </button>
        </div>
        <div className="grid grid-cols-2 gap-x-4">
          {columns.map((c) => (
            <label key={c.key} className="flex min-h-9 items-center gap-2 text-sm text-slate-700">
              <input type="checkbox" checked={chosen.has(c.key)} onChange={() => toggle(c.key)} />
              {c.label}
            </label>
          ))}
        </div>
      </fieldset>
      <p className="text-sm text-slate-600">
        The CSV file downloads when it is ready. You can go to another page while you wait.
      </p>
      <div className="flex justify-end">
        <Button type="button" className="min-h-11 disabled:opacity-50" disabled={chosen.size === 0} onClick={submit}>
          Export
        </Button>
      </div>
    </Dialog>
  );
}
