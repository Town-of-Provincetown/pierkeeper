import type { ReactNode } from "react";

/**
 * One column for each status, in order. Use it only for a record whose statuses follow one
 * another and exclude one another, such as Draft and then Filed. The board does not change a
 * status: open the record to do that.
 */
export function KanbanBoard<T>({
  label,
  columns,
  items,
  getColumn,
  getRowId,
  renderCard,
}: {
  label: string;
  columns: readonly { value: string; label: string }[];
  items: readonly T[];
  getColumn: (row: T) => string;
  getRowId: (row: T) => string;
  renderCard: (row: T) => ReactNode;
}) {
  return (
    <section
      aria-label={label}
      className="grid items-start gap-3 md:auto-cols-fr md:grid-flow-col"
    >
      {columns.map((column) => {
        const rows = items.filter((row) => getColumn(row) === column.value);
        return (
          <div key={column.value} className="rounded-xl border border-tideline-line bg-tideline-deep p-3">
            <h2 className="mb-2 flex items-center gap-2 text-sm font-semibold text-tideline-abyss">
              {column.label}
              <span className="tideline-tabular rounded-full bg-tideline-fog px-1.5 py-0.5 text-xs font-medium text-tideline-slate">
                {rows.length}
              </span>
            </h2>
            {rows.length === 0 ? (
              <p className="py-2 text-sm text-tideline-muted">None</p>
            ) : (
              <ul aria-label={column.label} className="space-y-2">
                {rows.map((row) => (
                  <li key={getRowId(row)}>{renderCard(row)}</li>
                ))}
              </ul>
            )}
          </div>
        );
      })}
    </section>
  );
}
