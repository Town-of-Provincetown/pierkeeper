import { useEffect } from "react";
import { Link, useLocation } from "react-router";
import { useOptionalConsole } from "../nav/consoleState";

export interface BreadcrumbData {
  parent: { to: string; label: string };
  current: string;
  /** True while the record is still loading so the Console pill preserves any preselected chart label. */
  loading?: boolean;
}

/**
 * Top-left Tideline breadcrumb (`<Index> › <Record>`) for Console detail pages.
 */
export function Breadcrumb({ parent, current, loading }: BreadcrumbData) {
  const consoleCtx = useOptionalConsole();
  const { pathname } = useLocation();
  const updateLabel = consoleCtx?.updateSelectedRecordLabel;

  useEffect(() => {
    if (!updateLabel || loading) return;
    const trimmed = current.trim();
    if (!trimmed) return;
    updateLabel(pathname, trimmed);
  }, [updateLabel, pathname, current, loading]);

  return (
    <nav aria-label="Breadcrumb" className="flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-1 text-sm">
      <Link
        to={parent.to}
        className="inline-flex min-h-11 items-center rounded-xs font-medium text-tideline-slate transition-[color,background-color,border-color,text-decoration-color] hover:text-tideline-abyss hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta motion-reduce:transition-none"
      >
        {parent.label}
      </Link>
      <span aria-hidden="true" className="select-none text-tideline-muted">
        ›
      </span>
      <span aria-current="page" className="min-w-0 truncate font-medium text-tideline-abyss">
        {current}
      </span>
    </nav>
  );
}
