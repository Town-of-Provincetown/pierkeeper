import { useState } from "react";
import { ExportDialog, type ExportColumn } from "../export/ExportDialog";
import { useIsPhone } from "../lib/useIsPhone";
import { apiQuery, type Filters } from "./feedState";

const COLUMNS: readonly ExportColumn[] = [
  { key: "when", label: "When", shown: true },
  { key: "category", label: "Category", shown: true },
  { key: "by", label: "By", shown: true },
  { key: "activity", label: "Activity", shown: true },
  { key: "note", label: "Note", shown: true },
  { key: "place", label: "Place", shown: true },
  { key: "customer", label: "Customer", shown: true },
  { key: "vessel", label: "Vessel", shown: true },
  { key: "recorded", label: "Recorded", shown: false },
];

/** The Export button of the Logbook page. The file holds every row that the filters match. */
export function ExportLogbook({ filters }: { filters: Filters }) {
  const [open, setOpen] = useState(false);
  if (useIsPhone()) return null;
  const { q, order, minor, ...criteria } = apiQuery(filters, new Date());
  return (
    <>
      <button
        type="button"
        onClick={() => setOpen(true)}
        className="inline-flex min-h-11 items-center rounded-lg border border-tideline-line bg-tideline-paper px-3.5 py-2 text-sm font-medium text-tideline-abyss hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta"
      >
        Export
      </button>
      {open && (
        <ExportDialog
          path="/admin/activity/export"
          records="the Logbook"
          scope={`The file holds every Logbook row that matches the search, the dates and the filters${minor === false ? "" : ", with the routine events"}.`}
          columns={COLUMNS}
          body={{
            filters: {
              q,
              sortDir: order === "oldest" ? "asc" : "desc",
              criteria: minor === false ? { ...criteria, minor: "false" } : criteria,
            },
          }}
          onClose={() => setOpen(false)}
        />
      )}
    </>
  );
}
