import { useEffect, useRef, type ReactNode } from "react";
import { Link } from "react-router";

// The small parts that the Invoices and Charges lists of the Payments tab share.

export const ROW_ACTION = "text-sm text-tideline-slate underline underline-offset-3 hover:text-tideline-abyss";

/** The customer of an invoice or a charge, linked to that person's page. */
export function PersonLink({ id, name }: { id?: string; name: string }) {
  if (!name) return <>—</>;
  if (!id) return <>{name}</>;
  return (
    <Link to={`/console/users/${id}`} className="font-medium text-tideline-abyss hover:underline">
      {name}
    </Link>
  );
}

/** The panel above the list with the actions of one row. */
export function RowPanel({ label, onClose, children }: { label: string; onClose: () => void; children: ReactNode }) {
  const root = useRef<HTMLElement>(null);
  // The panel opens above the list. Bring it into view when the row is far down the page.
  useEffect(() => {
    root.current?.scrollIntoView?.({ block: "nearest" });
  }, [label]);
  return (
    <section ref={root} aria-label={label} className="space-y-1.5">
      <ul>{children}</ul>
      <div className="flex justify-end">
        <button type="button" className={ROW_ACTION} onClick={onClose}>
          Close
        </button>
      </div>
    </section>
  );
}
