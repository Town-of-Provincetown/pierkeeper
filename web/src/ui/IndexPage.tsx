import { isValidElement, useEffect, useId, useMemo, useState, type ReactNode } from "react";
import { ExportDialog } from "../export/ExportDialog";
import { useStartExport, type ExportBody } from "../export/ExportProvider";
import { ChartNotes, ChartProblem } from "../nav/ChartNotes";
import { useOwnSidePanel } from "../nav/chartRecords";
import { isSidePosition, useOptionalConsole } from "../nav/consoleState";
import { ListMapSwitch } from "../nav/ListMapSwitch";
import { Link, useInRouterContext } from "react-router";
import type { components } from "@harbor/core";
import { isSafeInternalPath } from "../lib/indexUrlState";
import { useIsPhone } from "../lib/useIsPhone";
import { useTenant } from "../tenant/TenantThemeProvider";
import { StateGlyph, type TidelineState } from "../tideline/StateGlyph";
import {
  SortableTable,
  type SortableTableColumn,
  type SortableTableView,
  type TableColumnPreferences,
  type TableDensity,
  type TablePreferencePayload,
  type TableSort,
} from "./SortableTable";
import { readColumnPreferences } from "./tablePreferences";

export type DirectoryPageMeta = components["schemas"]["DirectoryPageMeta"];

export const DEFAULT_DIRECTORY_PAGE_SIZE = 25;

export interface IndexPageView<V extends string = string> {
  key: V;
  label: string;
  count?: number;
}

export interface IndexPagePrimaryAction {
  label: string;
  onClick?: () => void;
  to?: string;
  disabled?: boolean;
  ariaLabel?: string;
}

export interface IndexPageExportAction {
  label?: string;
  onClick?: () => void;
  href?: string;
  disabled?: boolean;
  loading?: boolean;
  ariaLabel?: string;
}

/** How a list exports its rows to a CSV file. The column keys of the list are the keys of the server. */
export interface IndexPageExport {
  /** The API path of the export, such as "/admin/moorings/directory/export". */
  path: string;
  /** The records in the singular and the plural, such as "mooring" and "moorings". */
  noun: { one: string; many: string };
  /** The search, view, sort and filters of the list, when the server applies them. */
  filters?: ExportBody["filters"];
  /** Every row that matches, in the order of the list, when the page applies its own filters. */
  matchingIds?: readonly string[];
  /** The record ids of the selected rows, when a row id is not a record id. */
  recordIds?: (rowIds: readonly string[]) => string[];
}

export interface IndexPageProps<T, V extends string = string> {
  /** Page heading and default document title. */
  title: string;
  /** Optional document title override; pass `false` if the parent page manages `usePageTitle`. */
  pageTitle?: string | false;
  /** Optional subtitle rendered below the page heading. */
  subtitle?: string;
  /** Optional back link rendered above the page heading. */
  backLink?: { to: string; label: string };
  /** Show the total count pill next to the title when `meta?.total` is available (default true). */
  showTotalBadge?: boolean;
  /** Optional Tideline state glyph badge shown beside the title. */
  headerBadge?: { state: TidelineState; label: string };
  /** Chart-magenta (#C8197C) primary CTA button in the page header. */
  primaryAction?: IndexPagePrimaryAction | ReactNode;
  /** Desktop-only Export action (`hidden md:inline-flex`, omitted on 390 px phones). */
  exportAction?: IndexPageExportAction | ReactNode;
  /** Export to CSV: the header button, the column chooser, and the selected rows (desktop only). */
  exportCsv?: IndexPageExport;
  /** Optional extra controls rendered in the header action bar before Export / primaryAction. */
  headerActions?: ReactNode;
  /**
   * The page gives its records to the chart (`useChartRecords`). It then has the List and Map switch, and
   * it keeps its controls and rows in Left side and Right side.
   */
  onChart?: boolean;
  /** Optional content rendered between the header and table (e.g. banners or summaries). */
  aboveTable?: ReactNode;

  /** Current page rows (already paged by the server). */
  items: readonly T[];
  /** Server pagination, active view/sort, and server `viewCounts` metadata (#165). */
  meta?: DirectoryPageMeta | null;
  /** Column definitions passed to `SortableTable`. */
  columns: readonly SortableTableColumn<T>[];
  /** Stable unique row key extractor. */
  getRowId: (row: T) => string;
  /** Human-readable row label used for checkbox `aria-label` ("Select <name>"). */
  getRowLabel?: (row: T) => string;
  /** Route path for opening a row's detail page. */
  getRowHref?: (row: T) => string;
  /** Callback to open a row when clicked or activated by keyboard. */
  onRowOpen?: (row: T) => void;
  /** Custom stacked card renderer for 390 px phone viewports. */
  renderPhoneCard?: (row: T) => ReactNode;

  /** Saved view tabs; counts automatically hydrate from `meta.viewCounts`. */
  views?: readonly IndexPageView<V>[];
  /** Controlled active saved-view key (defaults to `meta?.view`). */
  activeView?: V;
  /** Called when a saved-view tab is selected. */
  onViewChange?: (view: V) => void;
  /** Accessible label for the saved-view tablist. */
  viewsLabel?: string;

  /** Controlled search query. */
  searchValue?: string;
  /** Called when the search input changes. */
  onSearchChange?: (value: string) => void;
  /** Accessible label for the search input. */
  searchLabel?: string;
  /** Search input placeholder. */
  searchPlaceholder?: string;

  /** Filter controls rendered next to search in the table toolbar. */
  filters?: ReactNode;
  /** Extra controls placed at the end of the table toolbar (for example, List/Map switch). */
  toolbarExtras?: ReactNode;

  /** Controlled active sort (defaults to `meta ? { key: meta.sort, direction: meta.dir } : undefined`). */
  sort?: TableSort | null;
  /** Called when a sortable column heading is clicked. */
  onSortChange?: (next: TableSort) => void;

  /** Called when the user navigates to another 1-based page. */
  onPageChange?: (page: number) => void;

  /** Loading state for the directory fetch. */
  loading?: boolean;
  /** Inline error message with optional retry action. */
  error?: string | null;
  /** Retry handler shown with the inline error state. */
  onRetry?: () => void;
  /** Empty state message shown when `items` is empty. */
  emptyMessage?: string;

  /** Render the 403 permission screen instead of the table. */
  forbidden?: boolean;
  /** Heading for the 403 permission screen (defaults to "Access denied"). */
  forbiddenTitle?: string;
  /** Explanatory message for the 403 permission screen. */
  forbiddenMessage?: string;
  /** Navigation link shown on the 403 screen (defaults to `backLink` or `{ to: "/console", label: "Back to console" }`). */
  forbiddenAction?: { to: string; label: string };

  /** Unique storage key per directory for localStorage and `#190` server preferences. */
  storageKey?: string;
  /** `#190` server-hydrated table preferences (`schemaVersion === 1`). */
  serverPreferences?: TablePreferencePayload | null;
  /** `#190` inline preference load/save/reset error message. */
  preferencesError?: string | null;
  /** `#190` retry handler for preference failures. */
  onRetryPreferences?: () => void;
  /** `#190` column preferences save callback. */
  onColumnsSave?: (prefs: TableColumnPreferences) => void | Promise<void>;
  /** `#190` column preferences reset callback. */
  onColumnsReset?: () => void | Promise<void>;
  /** Controlled row density. */
  density?: TableDensity;
  /** Initial row density when no saved preference exists. */
  defaultDensity?: TableDensity;
  /** `#190` density change callback. */
  onDensityChange?: (next: TableDensity) => void;
  /** Show or hide the row density toggle (default true). */
  showDensityToggle?: boolean;
  /** Show or hide the desktop Columns chooser (default true). */
  showColumnsChooser?: boolean;

  /** Enable desktop row selection checkboxes and bulk action bar. */
  selectable?: boolean;
  /** Controlled selected row IDs. */
  selectedIds?: readonly string[];
  /** Initial selected row IDs for uncontrolled selection. */
  defaultSelectedIds?: readonly string[];
  /** Called when row selection changes. */
  onSelectionChange?: (ids: string[]) => void;
  /** Bulk action controls shown inside the desktop selection status bar. */
  bulkActions?: ReactNode | ((selectedIds: readonly string[], clear: () => void) => ReactNode);

  /** Optional scrollable container maxHeight passed to SortableTable. */
  maxHeight?: string;
  /** Hide the table/pagination body (e.g. when displaying a Map view in `children`). */
  hideTable?: boolean;
  /** Tailwind max-width utility (defaults to `"max-w-7xl"`). */
  maxWidth?: string;
  /** Accessible table label override (defaults to `title`). */
  tableLabel?: string;
  /** Optional content rendered below the table (e.g. Map mode or notes). */
  children?: ReactNode;
  /** Optional wrapper class name. */
  className?: string;
}

const PRIMARY_CTA_CLASS =
  "inline-flex min-h-11 items-center justify-center rounded-lg bg-tideline-magenta px-4 py-2 text-sm font-medium text-white transition-colors hover:bg-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:cursor-not-allowed disabled:opacity-60 motion-reduce:transition-none";

const SECONDARY_BUTTON_CLASS =
  "inline-flex min-h-11 items-center justify-center rounded-lg border border-tideline-line bg-tideline-paper px-3.5 py-2 text-sm font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:cursor-not-allowed disabled:opacity-50 motion-reduce:transition-none";

const EXPORT_ACTION_KEYS = [
  "onClick",
  "href",
  "label",
  "disabled",
  "loading",
  "ariaLabel",
] as const;

function isPrimaryActionObject(
  value: IndexPagePrimaryAction | ReactNode,
): value is IndexPagePrimaryAction {
  return (
    typeof value === "object" &&
    value !== null &&
    !Array.isArray(value) &&
    !isValidElement(value) &&
    "label" in value &&
    typeof (value as IndexPagePrimaryAction).label === "string"
  );
}

function isExportActionObject(
  value: IndexPageExportAction | ReactNode,
): value is IndexPageExportAction {
  if (
    typeof value !== "object" ||
    value === null ||
    Array.isArray(value) ||
    isValidElement(value) ||
    Symbol.iterator in value ||
    "$$typeof" in value
  ) {
    return false;
  }
  const proto = Object.getPrototypeOf(value);
  if (proto !== Object.prototype && proto !== null) {
    return false;
  }
  return (
    Object.keys(value).length === 0 ||
    EXPORT_ACTION_KEYS.some((key) => key in value)
  );
}

function SafeLink({
  to,
  inRouter,
  className,
  ariaLabel,
  children,
}: {
  to: string;
  inRouter: boolean;
  className?: string;
  ariaLabel?: string;
  children: ReactNode;
}) {
  if (!isSafeInternalPath(to)) {
    return (
      <span aria-disabled="true" aria-label={ariaLabel} className={className}>
        {children}
      </span>
    );
  }
  if (inRouter) {
    return (
      <Link to={to} className={className} aria-label={ariaLabel}>
        {children}
      </Link>
    );
  }
  return (
    <a href={to} className={className} aria-label={ariaLabel}>
      {children}
    </a>
  );
}

/**
 * Shared Tideline index page shell (`#177`) wrapping `SortableTable` (`#417` + `#190`)
 * with header actions (Chart-magenta `#C8197C` primary CTA, desktop-only `Export`),
 * 25-row server pagination bar, and a `403` permission screen.
 */
export function IndexPage<T, V extends string = string>({
  title,
  pageTitle,
  subtitle,
  backLink,
  showTotalBadge = true,
  headerBadge,
  primaryAction,
  exportAction: exportActionProp,
  exportCsv,
  headerActions,
  onChart = false,
  aboveTable,
  items,
  meta,
  columns,
  getRowId,
  getRowLabel,
  getRowHref,
  onRowOpen,
  renderPhoneCard,
  views,
  activeView,
  onViewChange,
  viewsLabel,
  searchValue,
  onSearchChange,
  searchLabel,
  searchPlaceholder,
  filters,
  toolbarExtras,
  sort,
  onSortChange,
  onPageChange,
  loading = false,
  error = null,
  onRetry,
  emptyMessage,
  forbidden = false,
  forbiddenTitle = "Access denied",
  forbiddenMessage = "You do not have permission to view this directory.",
  forbiddenAction,
  storageKey,
  serverPreferences,
  preferencesError,
  onRetryPreferences,
  onColumnsSave,
  onColumnsReset,
  density,
  defaultDensity,
  onDensityChange,
  showDensityToggle,
  showColumnsChooser,
  selectable,
  selectedIds,
  defaultSelectedIds,
  onSelectionChange,
  bulkActions,
  maxHeight,
  hideTable = false,
  maxWidth = "max-w-7xl",
  tableLabel,
  children,
  className = "",
}: IndexPageProps<T, V>) {
  // Maintain hook order identical to usePageTitle as the first hook in page shells.
  const tenant = useTenant();
  useEffect(() => {
    if (pageTitle === false) return;
    const resolvedTitle = pageTitle ?? title;
    const brand = tenant?.name ?? "PierKeeper";
    document.title = resolvedTitle ? `${resolvedTitle} · ${brand}` : brand;
  }, [pageTitle, title, tenant]);

  const inRouter = useInRouterContext();
  const console = useOptionalConsole();
  const inSidePanel = onChart && Boolean(console?.enabled && isSidePosition(console.position));
  useOwnSidePanel(onChart);
  const isPhone = useIsPhone();
  const forbiddenHeadingId = useId();
  const canExport = useStartExport() !== null && exportCsv !== undefined;
  // The rows of the open export dialog: the matching rows of the list, or the selected rows.
  const [exporting, setExporting] = useState<"matching" | readonly string[] | null>(null);

  const resolvedViews = useMemo<readonly SortableTableView<V>[] | undefined>(() => {
    if (!views) return undefined;
    const serverCounts = meta?.viewCounts;
    return views.map((view) => ({
      key: view.key,
      label: view.label,
      count: view.count ?? serverCounts?.[view.key],
    }));
  }, [views, meta?.viewCounts]);

  const resolvedActiveView = (activeView ?? meta?.view) as V | undefined;
  const resolvedSort: TableSort | null | undefined =
    sort !== undefined
      ? sort
      : meta?.sort
        ? { key: meta.sort, direction: meta.dir }
        : undefined;

  const safeBackLink = backLink && isSafeInternalPath(backLink.to) ? backLink : undefined;

  // 403 permission screen: never render table rows, pagination, or bulk controls.
  if (forbidden) {
    const resolvedForbiddenAction =
      forbiddenAction && isSafeInternalPath(forbiddenAction.to)
        ? forbiddenAction
        : (safeBackLink ?? {
            to: "/console",
            label: "Back to console",
          });
    return (
      <main
        className={`tideline-surface tideline-type min-h-full p-4 sm:p-6 ${className}`.trim()}
      >
        <div className={`${maxWidth} mx-auto space-y-5`}>
          {safeBackLink && (
            <nav aria-label="Breadcrumb">
              <SafeLink
                to={safeBackLink.to}
                inRouter={inRouter}
                className="inline-flex min-h-11 items-center rounded-xs text-sm font-medium text-tideline-slate transition-colors hover:text-tideline-abyss hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta motion-reduce:transition-none"
              >
                {`← ${safeBackLink.label}`}
              </SafeLink>
            </nav>
          )}

          <section
            aria-labelledby={forbiddenHeadingId}
            role="alert"
            className="rounded-xl border border-tideline-magenta/40 border-l-4 border-l-tideline-magenta bg-tideline-paper p-5 sm:p-6"
          >
            <div className="mb-2">
              <StateGlyph state="lapses_soon" label="403 · Permission required" size="sm" />
            </div>
            <h1
              id={forbiddenHeadingId}
              className="text-xl font-semibold tracking-tight text-tideline-abyss"
            >
              {forbiddenTitle}
            </h1>
            <p className="mt-1.5 text-[13.5px] leading-[1.45] text-tideline-slate">
              {forbiddenMessage}
            </p>
            <div className="mt-4">
              <SafeLink
                to={resolvedForbiddenAction.to}
                inRouter={inRouter}
                className={SECONDARY_BUTTON_CLASS}
              >
                {resolvedForbiddenAction.label}
              </SafeLink>
            </div>
          </section>
        </div>
      </main>
    );
  }

  const pageSize = meta?.pageSize && meta.pageSize > 0 ? meta.pageSize : DEFAULT_DIRECTORY_PAGE_SIZE;
  const currentPage = meta?.page && meta.page > 0 ? meta.page : 1;
  const total = meta?.total ?? 0;
  const totalPages = Math.max(1, Math.ceil(total / pageSize));
  const from =
    meta?.from !== undefined
      ? meta.from
      : total > 0 && items.length > 0
        ? (currentPage - 1) * pageSize + 1
        : 0;
  const to =
    meta?.to !== undefined
      ? meta.to
      : total > 0 && items.length > 0
        ? Math.min(total, (currentPage - 1) * pageSize + items.length)
        : 0;

  const showPaginationBar = Boolean(meta && total > 0 && !hideTable && !error);
  const canGoPrev = !loading && Boolean(onPageChange) && currentPage > 1;
  const canGoNext = !loading && Boolean(onPageChange) && currentPage < totalPages;

  const paginationFooter = showPaginationBar ? (
    <nav
      aria-label="Pagination"
      className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-tideline-line bg-tideline-paper px-4 py-2.5 text-[13.5px] text-tideline-slate"
    >
      <span className="tideline-tabular font-medium text-tideline-abyss">
        {`Showing ${from}–${to} of ${total}`}
      </span>
      <div className="flex items-center gap-2">
        <button
          type="button"
          disabled={!canGoPrev}
          onClick={() => onPageChange?.(currentPage - 1)}
          className={SECONDARY_BUTTON_CLASS}
        >
          Previous
        </button>
        <span className="tideline-tabular px-2 text-sm text-tideline-slate">
          {`Page ${currentPage} of ${totalPages}`}
        </span>
        <button
          type="button"
          disabled={!canGoNext}
          onClick={() => onPageChange?.(currentPage + 1)}
          className={SECONDARY_BUTTON_CLASS}
        >
          Next
        </button>
      </div>
    </nav>
  ) : undefined;

  const exportAction: IndexPageExportAction | ReactNode = canExport
    ? { onClick: () => setExporting("matching"), disabled: loading || total === 0 }
    : exportActionProp;

  const bulkActionsWithExport: typeof bulkActions =
    canExport && selectable
      ? (ids, clear) => (
          <>
            {typeof bulkActions === "function" ? bulkActions(ids, clear) : bulkActions}
            <button
              type="button"
              onClick={() => setExporting(ids)}
              className="inline-flex min-h-9 items-center justify-center rounded-lg border border-white/40 px-3 py-1.5 text-xs font-semibold text-white hover:bg-white/10 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-white"
            >
              Export selected
            </button>
          </>
        )
      : bulkActions;

  function renderExportDialog() {
    if (!exportCsv || !exporting || isPhone) return null;
    const { path, noun, filters, matchingIds, recordIds } = exportCsv;
    const selected = exporting !== "matching";
    const count = selected ? exporting.length : total;
    const name = count === 1 ? noun.one : noun.many;
    // A column with controls (Actions) has no value for a file.
    const fileColumns = columns.filter((c) => c.key !== "actions");
    const shown = readColumnPreferences(
      storageKey,
      fileColumns.map((c) => ({ key: c.key, locked: c.locked === true, defaultVisible: c.defaultVisible !== false })),
    );
    const labels = new Map(fileColumns.map((c) => [c.key, c.label]));
    return (
      <ExportDialog
        path={path}
        records={noun.many}
        scope={
          selected
            ? `The file holds the ${count} selected ${name}.`
            : `The file holds the ${count} ${name} that this list shows on all its pages.`
        }
        columns={shown.order.map((key) => ({ key, label: labels.get(key) ?? key, shown: !shown.hidden.includes(key) }))}
        body={
          selected
            ? {
                selectedIds: recordIds ? recordIds(exporting) : [...exporting],
                filters: filters && { sortBy: filters.sortBy, sortDir: filters.sortDir },
              }
            : matchingIds
              ? { selectedIds: [...matchingIds] }
              : { filters }
        }
        onClose={() => setExporting(null)}
      />
    );
  }

  function renderExportControl() {
    if (isPhone || !exportAction) return null;
    if (isExportActionObject(exportAction)) {
      const label = exportAction.loading ? "Exporting…" : (exportAction.label ?? "Export");
      const isBlocked = Boolean(exportAction.disabled || exportAction.loading);
      const desktopOnlyClass = `hidden md:inline-flex min-h-11 items-center justify-center rounded-lg border border-tideline-line bg-tideline-paper px-3.5 py-2 text-sm font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:cursor-not-allowed disabled:opacity-50 motion-reduce:transition-none`;
      if (exportAction.href !== undefined) {
        if (!isSafeInternalPath(exportAction.href) || isBlocked) {
          return (
            <button
              type="button"
              disabled
              aria-disabled="true"
              aria-label={exportAction.ariaLabel}
              className={desktopOnlyClass}
            >
              {label}
            </button>
          );
        }
        return (
          <a
            href={exportAction.href}
            aria-label={exportAction.ariaLabel}
            className={desktopOnlyClass}
          >
            {label}
          </a>
        );
      }
      return (
        <button
          type="button"
          disabled={isBlocked}
          aria-disabled={isBlocked ? "true" : undefined}
          aria-label={exportAction.ariaLabel}
          onClick={exportAction.onClick}
          className={desktopOnlyClass}
        >
          {label}
        </button>
      );
    }
    return <div className="hidden md:inline-flex items-center">{exportAction}</div>;
  }

  function renderPrimaryControl() {
    if (!primaryAction) return null;
    if (isPrimaryActionObject(primaryAction)) {
      if (primaryAction.to !== undefined) {
        if (!isSafeInternalPath(primaryAction.to) || primaryAction.disabled) {
          return (
            <button
              type="button"
              disabled
              aria-disabled="true"
              aria-label={primaryAction.ariaLabel}
              className={PRIMARY_CTA_CLASS}
            >
              {primaryAction.label}
            </button>
          );
        }
        return (
          <SafeLink
            to={primaryAction.to}
            inRouter={inRouter}
            ariaLabel={primaryAction.ariaLabel}
            className={PRIMARY_CTA_CLASS}
          >
            {primaryAction.label}
          </SafeLink>
        );
      }
      return (
        <button
          type="button"
          disabled={primaryAction.disabled}
          aria-disabled={primaryAction.disabled ? "true" : undefined}
          aria-label={primaryAction.ariaLabel}
          onClick={primaryAction.onClick}
          className={PRIMARY_CTA_CLASS}
        >
          {primaryAction.label}
        </button>
      );
    }
    return primaryAction;
  }

  return (
    <main
      className={`tideline-surface tideline-type min-h-full ${inSidePanel ? "p-3 sm:p-4" : "p-4 sm:p-6"} ${className}`.trim()}
    >
      <div className={`${maxWidth} mx-auto ${inSidePanel ? "space-y-3" : "space-y-5"}`}>
        <header className="space-y-2">
          {safeBackLink && (
            <nav aria-label="Breadcrumb">
              <SafeLink
                to={safeBackLink.to}
                inRouter={inRouter}
                className="inline-flex min-h-11 items-center rounded-xs text-sm font-medium text-tideline-slate transition-colors hover:text-tideline-abyss hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta motion-reduce:transition-none"
              >
                {`← ${safeBackLink.label}`}
              </SafeLink>
            </nav>
          )}

          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="min-w-0 space-y-1">
              <div className="flex flex-wrap items-center gap-2.5">
                <h1 className={`${inSidePanel ? "text-lg" : "text-2xl"} font-semibold tracking-tight text-tideline-abyss`}>
                  {title}
                </h1>
                {!error && showTotalBadge && meta && (
                  <span
                    aria-label={`Total ${total}`}
                    className="tideline-tabular inline-flex items-center rounded-full border border-tideline-line bg-tideline-paper px-2.5 py-0.5 text-xs font-medium text-tideline-slate"
                  >
                    {total}
                  </span>
                )}
                {headerBadge && (
                  <span className="inline-flex items-center rounded-full border border-tideline-line bg-tideline-paper px-2.5 py-0.5">
                    <StateGlyph
                      state={headerBadge.state}
                      label={headerBadge.label}
                      size="sm"
                    />
                  </span>
                )}
              </div>
              {subtitle && !inSidePanel && (
                <p className="text-[13.5px] leading-[1.45] text-tideline-slate">
                  {subtitle}
                </p>
              )}
            </div>

            {(onChart || headerActions || exportAction || primaryAction) && (
              <div className="flex flex-wrap items-center gap-2">
                {onChart && <ListMapSwitch />}
                {headerActions}
                {renderExportControl()}
                {renderPrimaryControl()}
              </div>
            )}
          </div>
        </header>

        {aboveTable}
        {inSidePanel && <ChartProblem />}

        <SortableTable<T, V>
          label={tableLabel ?? title}
          storageKey={storageKey}
          columns={columns}
          rows={items}
          getRowId={getRowId}
          getRowLabel={getRowLabel}
          getRowHref={getRowHref}
          onRowOpen={onRowOpen}
          sort={resolvedSort}
          onSortChange={onSortChange}
          density={density}
          defaultDensity={defaultDensity}
          onDensityChange={onDensityChange}
          showDensityToggle={showDensityToggle}
          views={resolvedViews}
          activeView={resolvedActiveView}
          onViewChange={onViewChange}
          viewsLabel={viewsLabel}
          searchValue={searchValue}
          onSearchChange={onSearchChange}
          searchLabel={searchLabel}
          searchPlaceholder={searchPlaceholder}
          filters={filters}
          toolbarEnd={toolbarExtras}
          showColumnsChooser={showColumnsChooser}
          onColumnsSave={onColumnsSave}
          onColumnsReset={onColumnsReset}
          serverPreferences={serverPreferences}
          preferencesError={preferencesError}
          onRetryPreferences={onRetryPreferences}
          selectable={selectable}
          selectedIds={selectedIds}
          defaultSelectedIds={defaultSelectedIds}
          onSelectionChange={onSelectionChange}
          bulkActions={bulkActionsWithExport}
          loading={loading}
          error={error}
          onRetry={onRetry}
          emptyMessage={emptyMessage}
          renderMobileCard={renderPhoneCard}
          maxHeight={maxHeight}
          footer={paginationFooter}
          hideBody={hideTable}
        />

        {inSidePanel && <ChartNotes />}
        {children}
        {renderExportDialog()}
      </div>
    </main>
  );
}
