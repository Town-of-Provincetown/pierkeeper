import {
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type MouseEvent,
  type ReactNode,
} from "react";
import { Link, useInRouterContext, useNavigate } from "react-router";
import { useIsPhone } from "../lib/useIsPhone";
import { SortableTableColumnsPanel, type ColumnChooserItem } from "./SortableTableColumns";
import {
  buildDefaultColumnPreferences,
  clearColumnPreferences,
  readColumnPreferences,
  readDensityPreference,
  resolveColumnPreferences,
  writeColumnPreferences,
  writeDensityPreference,
  type ColumnPreferenceDescriptor,
  type TableColumnPreferences,
  type TableDensity,
  type TablePreferencePayload,
} from "./tablePreferences";

export type {
  TableColumnPreferences,
  TableDensity,
  TablePreferencePayload,
  TablePreferenceRecord,
  TableSavedViewPreference,
} from "./tablePreferences";

export type SortDirection = "asc" | "desc";

export interface TableSort {
  key: string;
  direction: SortDirection;
}

export interface SortableTableView<V extends string = string> {
  key: V;
  label: string;
  count?: number;
}

export type SortablePrimitive = string | number | boolean | Date | null | undefined;

export interface SortableTableColumn<T> {
  /** Stable unique identifier used for sorting and localStorage column preferences. */
  key: string;
  /** Column header label. */
  label: string;
  /** Cell renderer. Keep cell output to one value on one line (no stacked lines). */
  render: (row: T) => ReactNode;
  /** Value extractor used for client-side sorting when `sort` prop is uncontrolled. */
  sortValue?: (row: T) => SortablePrimitive;
  /** Whether clicking the column heading sorts by this column. */
  sortable?: boolean;
  /** Initial direction on first click (defaults to "asc"). */
  initialSortDirection?: SortDirection;
  /** Lock this column visible in the primary position (cannot be hidden). */
  locked?: boolean;
  /** Whether the column is visible by default when no saved preference exists (defaults to true). */
  defaultVisible?: boolean;
  /** Horizontal alignment. */
  align?: "left" | "right" | "center";
  /** Apply tabular numerals (`tideline-tabular`) to cells in this column. */
  tabular?: boolean;
  /** Optional CSS min-width (e.g. "10rem" or "140px"). */
  minWidth?: string;
  /** Optional accessible label override for the column heading button. */
  ariaLabel?: string;
}

export interface SortableTableProps<T, V extends string = string> {
  /** Accessible name for the table (`aria-label`). */
  label: string;
  /** Unique storage key per table for persisting density and column choices in localStorage. */
  storageKey?: string;
  /** Column definitions in default order. */
  columns: readonly SortableTableColumn<T>[];
  /** Rows to display. */
  rows: readonly T[];
  /** Stable unique row key extractor. */
  getRowId: (row: T) => string;
  /** Human-readable row label used for checkbox `aria-label` ("Select <name>"). */
  getRowLabel?: (row: T) => string;

  /** Route path for opening a row's detail page. */
  getRowHref?: (row: T) => string;
  /** Callback to open a row when clicked or activated by keyboard. */
  onRowOpen?: (row: T) => void;

  /** Controlled active sort state. When provided, rows render in caller-supplied order. */
  sort?: TableSort | null;
  /** Initial sort state for uncontrolled client-side sorting. */
  defaultSort?: TableSort | null;
  /** Called when the user clicks a sortable column heading. */
  onSortChange?: (next: TableSort) => void;

  /** Controlled row density. */
  density?: TableDensity;
  /** Initial density when no value is saved in localStorage (defaults to "comfortable"). */
  defaultDensity?: TableDensity;
  /** Called when row density changes. */
  onDensityChange?: (next: TableDensity) => void;
  /** Show or hide the row density toggle (shown by default). */
  showDensityToggle?: boolean;

  /** Saved views rendered as tabs above the table. */
  views?: readonly SortableTableView<V>[];
  /** Controlled active saved-view key. */
  activeView?: V;
  /** Initial saved-view key for uncontrolled mode. */
  defaultView?: V;
  /** Called when a saved-view tab is selected. */
  onViewChange?: (view: V) => void;
  /** Accessible label for the saved-view tablist (defaults to "Saved views"). */
  viewsLabel?: string;

  /** Controlled search query. */
  searchValue?: string;
  /** Initial search query for uncontrolled search. */
  defaultSearchValue?: string;
  /** Called when the search input changes. */
  onSearchChange?: (value: string) => void;
  /** Accessible label for the search input (defaults to "Search <label>"). */
  searchLabel?: string;
  /** Search input placeholder. */
  searchPlaceholder?: string;
  /** Client-side filter predicate applied when `searchPredicate` is provided. */
  searchPredicate?: (row: T, query: string) => boolean;
  /** Filter controls rendered directly next to the search input. */
  filters?: ReactNode;
  /** Extra controls placed at the end of the toolbar (for example, List/Map switch). */
  toolbarEnd?: ReactNode;

  /** Enable or disable the desktop Columns chooser (defaults to true). */
  showColumnsChooser?: boolean;
  /** Optional persistence callback for column choices (runs alongside localStorage). */
  onColumnsSave?: (prefs: TableColumnPreferences) => void | Promise<void>;
  /** Optional persistence callback for resetting column choices to defaults. */
  onColumnsReset?: () => void | Promise<void>;
  /** Optional server-hydrated table preferences (`schemaVersion === 1` applied cleanly; others ignored). */
  serverPreferences?: TablePreferencePayload | null;
  /** Inline toolbar-level error message for preference load/save/reset failures. */
  preferencesError?: string | null;
  /** Retry handler shown alongside `preferencesError`. */
  onRetryPreferences?: () => void;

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

  /** Show a loading state. */
  loading?: boolean;
  /** Inline error message with optional retry action. */
  error?: string | null;
  /** Retry handler shown with the inline error state. */
  onRetry?: () => void;
  /** Empty state message shown when there are no rows. */
  emptyMessage?: string;
  /** Optional custom card renderer for narrow mobile screens (`<= 767 px`). */
  renderMobileCard?: (row: T) => ReactNode;
  /** Max height for the scrollable table container to keep headers sticky on vertical scroll. */
  maxHeight?: string;
  /** Footer slot rendered below the table (for example, pagination). */
  footer?: ReactNode;
  /** Hide the table body, density controls, column chooser, bulk bar, and footer. Keep views, search, filters, toolbar controls, and alerts mounted. */
  hideBody?: boolean;
  /** Optional wrapper class name. */
  className?: string;
}

const INTERACTIVE_TARGET_SELECTOR =
  'a, button, input, select, textarea, label, [role="button"], [role="checkbox"], [data-row-ignore-click="true"]';

export function comparePrimitiveValues(a: SortablePrimitive, b: SortablePrimitive): number {
  const aMissing = a == null || a === "";
  const bMissing = b == null || b === "";
  if (aMissing && bMissing) return 0;
  if (aMissing) return 1;
  if (bMissing) return -1;

  if (a instanceof Date || b instanceof Date) {
    const aTime = a instanceof Date ? a.getTime() : new Date(String(a)).getTime();
    const bTime = b instanceof Date ? b.getTime() : new Date(String(b)).getTime();
    if (Number.isNaN(aTime) && Number.isNaN(bTime)) return 0;
    if (Number.isNaN(aTime)) return 1;
    if (Number.isNaN(bTime)) return -1;
    return aTime - bTime;
  }

  if (typeof a === "number" && typeof b === "number") {
    if (Number.isNaN(a) && Number.isNaN(b)) return 0;
    if (Number.isNaN(a)) return 1;
    if (Number.isNaN(b)) return -1;
    return a - b;
  }

  if (typeof a === "boolean" && typeof b === "boolean") {
    return Number(a) - Number(b);
  }

  return String(a).localeCompare(String(b), undefined, {
    numeric: true,
    sensitivity: "base",
  });
}

function defaultSortValue<T>(row: T, key: string): SortablePrimitive {
  if (row && typeof row === "object" && key in row) {
    const value = (row as Record<string, unknown>)[key];
    if (
      value == null ||
      typeof value === "string" ||
      typeof value === "number" ||
      typeof value === "boolean" ||
      value instanceof Date
    ) {
      return value;
    }
  }
  return undefined;
}

function sortArrowGlyph(direction: SortDirection | null): string {
  if (direction === "asc") return "↑";
  if (direction === "desc") return "↓";
  return "↕";
}

function alignClass(align: "left" | "right" | "center" | undefined): string {
  if (align === "right") return "text-right";
  if (align === "center") return "text-center";
  return "text-left";
}

function alignFlexClass(align: "left" | "right" | "center" | undefined): string {
  if (align === "right") return "justify-end";
  if (align === "center") return "justify-center";
  return "justify-start";
}

function RouterPrimaryLink({
  to,
  inRouter,
  className,
  onClick,
  children,
}: {
  to: string;
  inRouter: boolean;
  className?: string;
  onClick?: (event: MouseEvent<HTMLAnchorElement>) => void;
  children: ReactNode;
}) {
  if (inRouter) {
    return (
      <Link to={to} className={className} onClick={onClick}>
        {children}
      </Link>
    );
  }
  return (
    <a href={to} className={className} onClick={onClick}>
      {children}
    </a>
  );
}

function RouterNavigateBridge({
  children,
}: {
  children: (navigate: (to: string) => void) => ReactNode;
}) {
  const navigate = useNavigate();
  return <>{children((to) => navigate(to))}</>;
}

/** Shared Tideline sortable table control for long record lists (#417). */
export function SortableTable<T, V extends string = string>(
  props: SortableTableProps<T, V>,
) {
  const inRouter = useInRouterContext();
  if (inRouter) {
    return (
      <RouterNavigateBridge>
        {(navigate) => (
          <SortableTableInner {...props} inRouter={true} navigate={navigate} />
        )}
      </RouterNavigateBridge>
    );
  }
  return <SortableTableInner {...props} inRouter={false} navigate={undefined} />;
}

function SortableTableInner<T, V extends string = string>({
  label,
  storageKey,
  columns,
  rows,
  getRowId,
  getRowLabel,
  getRowHref,
  onRowOpen,
  sort,
  defaultSort = null,
  onSortChange,
  density,
  defaultDensity = "comfortable",
  onDensityChange,
  showDensityToggle = true,
  views,
  activeView,
  defaultView,
  onViewChange,
  viewsLabel = "Saved views",
  searchValue,
  defaultSearchValue = "",
  onSearchChange,
  searchLabel,
  searchPlaceholder = "Search",
  searchPredicate,
  filters,
  toolbarEnd,
  showColumnsChooser = true,
  onColumnsSave,
  onColumnsReset,
  serverPreferences,
  preferencesError = null,
  onRetryPreferences,
  selectable = false,
  selectedIds,
  defaultSelectedIds = [],
  onSelectionChange,
  bulkActions,
  loading = false,
  error = null,
  onRetry,
  emptyMessage = "No records match this view.",
  renderMobileCard,
  maxHeight,
  footer,
  hideBody = false,
  className = "",
  inRouter,
  navigate,
}: SortableTableProps<T, V> & {
  inRouter: boolean;
  navigate: ((to: string) => void) | undefined;
}) {
  const isPhone = useIsPhone();
  const canShowDensityToggle = showDensityToggle && !hideBody;
  const canShowColumnsChooser = showColumnsChooser && !isPhone && !hideBody;
  const columnsPanelId = useId();
  const searchInputId = useId();
  const columnsButtonRef = useRef<HTMLButtonElement>(null);
  const wasColumnsOpenRef = useRef(false);

  const hasExplicitLocked = useMemo(
    () => columns.some((column) => column.locked === true),
    [columns],
  );

  const columnDescriptors = useMemo<ColumnPreferenceDescriptor[]>(
    () =>
      columns.map((column, index) => ({
        key: column.key,
        locked: column.locked ?? (!hasExplicitLocked && index === 0),
        defaultVisible: column.defaultVisible ?? true,
      })),
    [columns, hasExplicitLocked],
  );

  const descriptorSignature = useMemo(
    () =>
      columnDescriptors
        .map((d) => `${d.key}:${d.locked ? "1" : "0"}:${d.defaultVisible ? "1" : "0"}`)
        .join("|"),
    [columnDescriptors],
  );

  const [columnPrefs, setColumnPrefs] = useState<TableColumnPreferences>(() =>
    readColumnPreferences(storageKey, columnDescriptors),
  );
  const [columnsOpen, setColumnsOpen] = useState(false);
  const [columnsSaveError, setColumnsSaveError] = useState<string | null>(null);
  const [savingColumns, setSavingColumns] = useState(false);
  const columnsDirtyRef = useRef(false);
  const densityDirtyRef = useRef(false);
  const lastColumnsActionRef = useRef<"save" | "reset">("save");

  // Sync column preferences when storageKey or column definitions change.
  const prevStorageKeyRef = useRef(storageKey);
  const prevDescriptorSigRef = useRef(descriptorSignature);
  useEffect(() => {
    if (prevStorageKeyRef.current !== storageKey) {
      prevStorageKeyRef.current = storageKey;
      prevDescriptorSigRef.current = descriptorSignature;
      columnsDirtyRef.current = false;
      densityDirtyRef.current = false;
      lastColumnsActionRef.current = "save";
      setColumnPrefs(readColumnPreferences(storageKey, columnDescriptors));
      setColumnsSaveError(null);
      return;
    }
    if (prevDescriptorSigRef.current !== descriptorSignature) {
      prevDescriptorSigRef.current = descriptorSignature;
      setColumnPrefs((current) => resolveColumnPreferences(columnDescriptors, current));
    }
  }, [storageKey, descriptorSignature, columnDescriptors]);

  // Restore focus to the Columns trigger when the chooser closes.
  useEffect(() => {
    if (wasColumnsOpenRef.current && !columnsOpen) {
      columnsButtonRef.current?.focus();
    }
    wasColumnsOpenRef.current = columnsOpen;
  }, [columnsOpen]);

  // Close the Columns panel when phone layout, Map mode, or caller props hide the chooser.
  useEffect(() => {
    if (!canShowColumnsChooser && columnsOpen) {
      setColumnsOpen(false);
    }
  }, [canShowColumnsChooser, columnsOpen]);

  // Density state (controlled or uncontrolled + localStorage persistence).
  const [internalDensity, setInternalDensity] = useState<TableDensity>(() =>
    readDensityPreference(storageKey, defaultDensity),
  );
  useEffect(() => {
    setInternalDensity(readDensityPreference(storageKey, defaultDensity));
  }, [storageKey, defaultDensity]);

  // Hydrate column & density preferences from the server without clobbering in-flight user edits.
  useEffect(() => {
    if (!serverPreferences || serverPreferences.schemaVersion !== 1) return;
    if (!columnsDirtyRef.current && serverPreferences.columns) {
      const resolved = resolveColumnPreferences(columnDescriptors, serverPreferences.columns);
      setColumnPrefs(resolved);
      try {
        writeColumnPreferences(storageKey, resolved);
      } catch {
        // Ignore storage quota errors during background hydration.
      }
    }
    if (
      !densityDirtyRef.current &&
      density === undefined &&
      (serverPreferences.density === "comfortable" || serverPreferences.density === "compact")
    ) {
      setInternalDensity(serverPreferences.density);
      writeDensityPreference(storageKey, serverPreferences.density);
    }
  }, [serverPreferences, storageKey, columnDescriptors, density]);

  const activeDensity = density ?? internalDensity;

  function changeDensity(next: TableDensity) {
    densityDirtyRef.current = true;
    if (density === undefined) {
      setInternalDensity(next);
    }
    writeDensityPreference(storageKey, next);
    onDensityChange?.(next);
  }

  // Sort state (controlled or uncontrolled).
  const isControlledSort = sort !== undefined;
  const [internalSort, setInternalSort] = useState<TableSort | null>(defaultSort);
  const activeSort = isControlledSort ? sort : internalSort;

  function handleSortClick(column: SortableTableColumn<T>) {
    if (!column.sortable) return;
    const nextDirection: SortDirection =
      activeSort?.key === column.key
        ? activeSort.direction === "asc"
          ? "desc"
          : "asc"
        : (column.initialSortDirection ?? "asc");
    const next: TableSort = { key: column.key, direction: nextDirection };
    if (!isControlledSort) {
      setInternalSort(next);
    }
    onSortChange?.(next);
  }

  // Saved view state (controlled or uncontrolled).
  const isControlledView = activeView !== undefined;
  const [internalView, setInternalView] = useState<V | undefined>(
    () => defaultView ?? views?.[0]?.key,
  );
  const currentView = isControlledView ? activeView : internalView;

  // Selection state (controlled or uncontrolled).
  const isControlledSelection = selectedIds !== undefined;
  const [internalSelectedIds, setInternalSelectedIds] = useState<readonly string[]>(
    defaultSelectedIds,
  );
  const currentSelectedIds = isControlledSelection ? selectedIds : internalSelectedIds;

  function updateSelection(nextIds: string[]) {
    if (!isControlledSelection) {
      setInternalSelectedIds(nextIds);
    }
    onSelectionChange?.(nextIds);
  }

  function clearSelection() {
    if (currentSelectedIds.length === 0) return;
    updateSelection([]);
  }

  // Clear selection when controlled activeView changes externally.
  const prevControlledViewRef = useRef(activeView);
  useEffect(() => {
    if (
      isControlledView &&
      prevControlledViewRef.current !== undefined &&
      prevControlledViewRef.current !== activeView
    ) {
      if (selectable && currentSelectedIds.length > 0) {
        updateSelection([]);
      }
    }
    prevControlledViewRef.current = activeView;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeView]);

  function handleViewSelect(nextView: V) {
    if (nextView === currentView) return;
    if (!isControlledView) {
      setInternalView(nextView);
    }
    if (selectable) {
      updateSelection([]);
    }
    onViewChange?.(nextView);
  }

  // Search state (controlled or uncontrolled).
  const isControlledSearch = searchValue !== undefined;
  const [internalSearch, setInternalSearch] = useState(defaultSearchValue);
  const currentSearch = isControlledSearch ? searchValue : internalSearch;

  function handleSearchInput(nextValue: string) {
    if (!isControlledSearch) {
      setInternalSearch(nextValue);
    }
    onSearchChange?.(nextValue);
  }

  // Ordered + visible columns.
  const columnByKey = useMemo(
    () => new Map(columns.map((column) => [column.key, column])),
    [columns],
  );
  const descriptorByKey = useMemo(
    () => new Map(columnDescriptors.map((d) => [d.key, d])),
    [columnDescriptors],
  );

  const visibleColumns = useMemo(() => {
    const hiddenSet = new Set(columnPrefs.hidden);
    return columnPrefs.order
      .map((key) => columnByKey.get(key))
      .filter((col): col is SortableTableColumn<T> => {
        if (!col) return false;
        const descriptor = descriptorByKey.get(col.key);
        if (descriptor?.locked) return true;
        return !hiddenSet.has(col.key);
      });
  }, [columnPrefs, columnByKey, descriptorByKey]);

  const chooserItems = useMemo<ColumnChooserItem[]>(
    () =>
      columns.map((col) => ({
        key: col.key,
        label: col.label,
        locked: descriptorByKey.get(col.key)?.locked ?? false,
      })),
    [columns, descriptorByKey],
  );

  function handleColumnsAsync(
    maybePromise: void | Promise<void> | undefined,
    fallbackMessage: string,
  ): boolean | Promise<boolean> {
    if (maybePromise && typeof (maybePromise as Promise<void>).then === "function") {
      setSavingColumns(true);
      return (maybePromise as Promise<void>)
        .then(() => {
          setColumnsSaveError(null);
          return true;
        })
        .catch((err: unknown) => {
          const message =
            err instanceof Error && err.message.trim()
              ? err.message
              : fallbackMessage;
          setColumnsSaveError(message);
          return false;
        })
        .finally(() => {
          setSavingColumns(false);
        });
    }
    setColumnsSaveError(null);
    return true;
  }

  function persistColumnPreferences(next: TableColumnPreferences): boolean | Promise<boolean> {
    lastColumnsActionRef.current = "save";
    try {
      writeColumnPreferences(storageKey, next);
      return handleColumnsAsync(onColumnsSave?.(next), "Could not save column choices.");
    } catch (err) {
      const message =
        err instanceof Error && err.message.trim()
          ? err.message
          : "Could not save column choices.";
      setColumnsSaveError(message);
      return false;
    }
  }

  function persistColumnReset(defaults: TableColumnPreferences): boolean | Promise<boolean> {
    lastColumnsActionRef.current = "reset";
    clearColumnPreferences(storageKey);
    const maybePromise = onColumnsReset ? onColumnsReset() : onColumnsSave?.(defaults);
    return handleColumnsAsync(maybePromise, "Could not reset column choices.");
  }

  function handleColumnsChange(next: TableColumnPreferences) {
    columnsDirtyRef.current = true;
    const resolved = resolveColumnPreferences(columnDescriptors, next);
    setColumnPrefs(resolved);
    void persistColumnPreferences(resolved);
  }

  function handleColumnsReset() {
    columnsDirtyRef.current = true;
    const defaults = buildDefaultColumnPreferences(columnDescriptors);
    setColumnPrefs(defaults);
    void persistColumnReset(defaults);
  }

  function retryColumnsAction() {
    if (lastColumnsActionRef.current === "reset") {
      void persistColumnReset(buildDefaultColumnPreferences(columnDescriptors));
      return;
    }
    void persistColumnPreferences(columnPrefs);
  }

  function handleColumnsDone() {
    if (lastColumnsActionRef.current === "reset") {
      if (!columnsSaveError) {
        setColumnsOpen(false);
        return;
      }
      const result = persistColumnReset(buildDefaultColumnPreferences(columnDescriptors));
      if (typeof result === "boolean") {
        if (result) setColumnsOpen(false);
        return;
      }
      void result.then((ok) => {
        if (ok) setColumnsOpen(false);
      });
      return;
    }
    const result = persistColumnPreferences(columnPrefs);
    if (typeof result === "boolean") {
      if (result) setColumnsOpen(false);
      return;
    }
    void result.then((ok) => {
      if (ok) setColumnsOpen(false);
    });
  }

  function handleColumnsCancelClose() {
    setColumnsOpen(false);
  }

  // Filter rows client-side when `searchPredicate` is supplied.
  const filteredRows = useMemo(() => {
    const trimmed = currentSearch.trim();
    if (!trimmed || !searchPredicate) return rows;
    return rows.filter((row) => searchPredicate(row, trimmed));
  }, [rows, currentSearch, searchPredicate]);

  // Sort rows client-side only when `sort` prop is uncontrolled.
  const displayRows = useMemo(() => {
    if (isControlledSort || !activeSort) return filteredRows;
    const sortColumn = columnByKey.get(activeSort.key);
    if (!sortColumn || !sortColumn.sortable) return filteredRows;

    const getVal = sortColumn.sortValue
      ? sortColumn.sortValue
      : (row: T) => defaultSortValue(row, sortColumn.key);

    return filteredRows
      .map((row, index) => ({ row, index, val: getVal(row) }))
      .sort((a, b) => {
        const aMissing = a.val == null || a.val === "";
        const bMissing = b.val == null || b.val === "";
        if (aMissing && bMissing) return a.index - b.index;
        if (aMissing) return 1;
        if (bMissing) return -1;

        const base = comparePrimitiveValues(a.val, b.val);
        if (base !== 0) {
          return activeSort.direction === "asc" ? base : -base;
        }
        return a.index - b.index;
      })
      .map((entry) => entry.row);
  }, [filteredRows, isControlledSort, activeSort, columnByKey]);

  // Current-page selection tracking.
  const pageRowIds = useMemo(
    () => displayRows.map((row) => getRowId(row)),
    [displayRows, getRowId],
  );
  const selectedSet = useMemo(() => new Set(currentSelectedIds), [currentSelectedIds]);
  const selectedOnPageCount = pageRowIds.filter((id) => selectedSet.has(id)).length;
  const allOnPageSelected = pageRowIds.length > 0 && selectedOnPageCount === pageRowIds.length;
  const someOnPageSelected = selectedOnPageCount > 0 && !allOnPageSelected;

  const setSelectAllRef = useCallback(
    (node: HTMLInputElement | null) => {
      if (node) {
        node.indeterminate = someOnPageSelected;
      }
    },
    [someOnPageSelected],
  );

  function toggleAllOnPage() {
    if (pageRowIds.length === 0) return;
    if (allOnPageSelected) {
      const pageSet = new Set(pageRowIds);
      updateSelection(currentSelectedIds.filter((id) => !pageSet.has(id)));
      return;
    }
    const next = [...currentSelectedIds];
    const nextSet = new Set(next);
    for (const id of pageRowIds) {
      if (!nextSet.has(id)) {
        nextSet.add(id);
        next.push(id);
      }
    }
    updateSelection(next);
  }

  function toggleRowSelection(rowId: string) {
    if (selectedSet.has(rowId)) {
      updateSelection(currentSelectedIds.filter((id) => id !== rowId));
    } else {
      updateSelection([...currentSelectedIds, rowId]);
    }
  }

  function openRow(row: T) {
    onRowOpen?.(row);
    if (getRowHref && navigate) {
      navigate(getRowHref(row));
    }
  }

  function handleRowClick(event: MouseEvent<HTMLElement>, row: T) {
    if (!getRowHref && !onRowOpen) return;
    const target = event.target;
    if (target instanceof Element && target.closest(INTERACTIVE_TARGET_SELECTOR)) {
      return;
    }
    openRow(row);
  }

  const showSearchInput =
    onSearchChange !== undefined ||
    searchValue !== undefined ||
    searchPredicate !== undefined ||
    Boolean(defaultSearchValue);
  const showToolbar =
    showSearchInput ||
    Boolean(filters) ||
    Boolean(toolbarEnd) ||
    canShowDensityToggle ||
    canShowColumnsChooser;

  const cellPadClass =
    activeDensity === "compact" ? "px-3 py-1.5 text-[13px]" : "px-4 py-3 text-[13.5px]";
  const headerPadClass =
    activeDensity === "compact" ? "px-3 py-2" : "px-4 py-2.5";

  const primaryColKey =
    visibleColumns.find((col) => descriptorByKey.get(col.key)?.locked)?.key ??
    visibleColumns[0]?.key;

  const hasRowOpen = Boolean(getRowHref || onRowOpen);

  function renderPrimaryCellContent(col: SortableTableColumn<T>, row: T): ReactNode {
    const content = col.render(row);
    if (col.key !== primaryColKey) return content;

    if (getRowHref) {
      const href = getRowHref(row);
      return (
        <RouterPrimaryLink
          to={href}
          inRouter={inRouter}
          onClick={(event) => {
            if (!inRouter && onRowOpen) {
              event.preventDefault();
            }
            onRowOpen?.(row);
          }}
          className="inline-block max-w-full truncate font-semibold text-tideline-abyss hover:text-tideline-magenta hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta"
        >
          {content}
        </RouterPrimaryLink>
      );
    }

    if (onRowOpen) {
      return (
        <button
          type="button"
          onClick={() => onRowOpen(row)}
          className="inline-block max-w-full truncate text-left font-semibold text-tideline-abyss hover:text-tideline-magenta hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta"
        >
          {content}
        </button>
      );
    }

    return <span className="font-semibold text-tideline-abyss">{content}</span>;
  }

  const renderedBulkActions =
    typeof bulkActions === "function"
      ? bulkActions(currentSelectedIds, clearSelection)
      : bulkActions;

  return (
    <div className={`tideline-type space-y-3 text-tideline-abyss ${className}`.trim()}>
      {views && views.length > 0 && (
        <div
          role="tablist"
          aria-label={viewsLabel}
          className="flex gap-1 overflow-x-auto border-b border-tideline-line"
        >
          {views.map((view) => {
            const selected = view.key === currentView;
            return (
              <button
                key={view.key}
                type="button"
                role="tab"
                aria-selected={selected}
                onClick={() => handleViewSelect(view.key)}
                className={`-mb-px inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap border-b-2 px-3 py-2 text-sm font-medium focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta ${
                  selected
                    ? "border-tideline-magenta text-tideline-abyss"
                    : "border-transparent text-tideline-slate hover:text-tideline-abyss"
                }`}
              >
                <span>{view.label}</span>
                {view.count != null && (
                  <span className="tideline-tabular rounded-full bg-tideline-fog px-1.5 py-0.5 text-xs font-medium text-tideline-slate">
                    {view.count}
                  </span>
                )}
              </button>
            );
          })}
        </div>
      )}

      {showToolbar && (
        <div className="flex flex-wrap items-center gap-2">
          {showSearchInput && (
            <div className="min-w-48 flex-1 basis-56">
              <label htmlFor={searchInputId} className="sr-only">
                {searchLabel ?? `Search ${label}`}
              </label>
              <input
                id={searchInputId}
                type="search"
                value={currentSearch}
                placeholder={searchPlaceholder}
                onChange={(event) => handleSearchInput(event.target.value)}
                className="min-h-10 w-full rounded-lg border border-tideline-line bg-tideline-paper px-3 py-2 text-sm text-tideline-abyss outline-hidden placeholder:text-tideline-muted focus:ring-2 focus:ring-tideline-slate"
              />
            </div>
          )}

          {filters && (
            <div className="flex flex-wrap items-center gap-2">{filters}</div>
          )}

          {(toolbarEnd || canShowDensityToggle || canShowColumnsChooser) && (
            <div className="ml-auto flex flex-wrap items-center gap-2">
              {toolbarEnd}

              {canShowDensityToggle && (
                <div
                  role="group"
                  aria-label="Row density"
                  className="inline-flex overflow-hidden rounded-lg border border-tideline-line bg-tideline-paper p-0.5 text-xs font-medium"
                >
                  <button
                    type="button"
                    aria-pressed={activeDensity === "comfortable"}
                    onClick={() => changeDensity("comfortable")}
                    className={`rounded-md px-2.5 py-1.5 whitespace-nowrap focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta ${
                      activeDensity === "comfortable"
                        ? "bg-tideline-abyss text-white"
                        : "text-tideline-slate hover:bg-tideline-fog"
                    }`}
                  >
                    Comfortable
                  </button>
                  <button
                    type="button"
                    aria-pressed={activeDensity === "compact"}
                    onClick={() => changeDensity("compact")}
                    className={`rounded-md px-2.5 py-1.5 whitespace-nowrap focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta ${
                      activeDensity === "compact"
                        ? "bg-tideline-abyss text-white"
                        : "text-tideline-slate hover:bg-tideline-fog"
                    }`}
                  >
                    Compact
                  </button>
                </div>
              )}

              {canShowColumnsChooser && (
                <button
                  ref={columnsButtonRef}
                  type="button"
                  aria-expanded={columnsOpen}
                  aria-controls={columnsPanelId}
                  onClick={() => setColumnsOpen((open) => !open)}
                  className="inline-flex min-h-10 items-center gap-1.5 rounded-lg border border-tideline-line bg-tideline-paper px-3 py-2 text-sm font-medium text-tideline-abyss hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta"
                >
                  Columns
                </button>
              )}
            </div>
          )}
        </div>
      )}

      {preferencesError && (
        <div
          role="alert"
          className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-red-300 bg-red-50 px-3 py-2 text-sm text-red-700"
        >
          <span>{preferencesError}</span>
          {onRetryPreferences && (
            <button
              type="button"
              onClick={onRetryPreferences}
              className="rounded-md border border-red-300 bg-white px-2.5 py-1 text-xs font-medium text-red-700 hover:bg-red-100 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-red-600"
            >
              Retry
            </button>
          )}
        </div>
      )}

      {canShowColumnsChooser && columnsOpen && (
        <SortableTableColumnsPanel
          panelId={columnsPanelId}
          tableLabel={label}
          items={chooserItems}
          preferences={columnPrefs}
          saveError={columnsSaveError}
          saving={savingColumns}
          onChange={handleColumnsChange}
          onReset={handleColumnsReset}
          onDone={() => void handleColumnsDone()}
          onRetrySave={retryColumnsAction}
          onCancelClose={handleColumnsCancelClose}
        />
      )}

      {!hideBody && !isPhone && selectable && currentSelectedIds.length > 0 && (
        <div
          role="status"
          aria-live="polite"
          className="flex flex-wrap items-center gap-3 rounded-xl border border-tideline-abyss bg-tideline-abyss px-4 py-2.5 text-sm text-tideline-paper"
        >
          <strong className="tideline-tabular font-semibold">
            {currentSelectedIds.length} selected
          </strong>
          {renderedBulkActions && (
            <div className="flex flex-wrap items-center gap-2">{renderedBulkActions}</div>
          )}
          <button
            type="button"
            onClick={clearSelection}
            className="ml-auto rounded-md px-2 py-1 text-sm font-medium text-tideline-shoal hover:text-white focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-white"
          >
            Clear
          </button>
        </div>
      )}

      {error ? (
        <div
          role="alert"
          className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-red-300 bg-red-50 px-4 py-3 text-sm text-red-700"
        >
          <span>{error}</span>
          {onRetry && (
            <button
              type="button"
              onClick={onRetry}
              className="rounded-lg border border-red-300 bg-white px-3 py-1.5 text-sm font-medium text-red-700 hover:bg-red-100"
            >
              Retry
            </button>
          )}
        </div>
      ) : hideBody ? null : loading ? (
        <div
          role="status"
          aria-live="polite"
          className="rounded-xl border border-tideline-line bg-tideline-paper px-4 py-8 text-center text-sm text-tideline-slate"
        >
          Loading {label.toLowerCase()}…
        </div>
      ) : displayRows.length === 0 ? (
        <div className="rounded-xl border border-tideline-line bg-tideline-paper px-4 py-8 text-center text-sm text-tideline-slate">
          {emptyMessage}
        </div>
      ) : isPhone ? (
        <ul aria-label={label} className="space-y-2">
          {displayRows.map((row) => {
            const rowId = getRowId(row);
            if (renderMobileCard) {
              return (
                <li
                  key={rowId}
                  onClick={(event) => handleRowClick(event, row)}
                  className={hasRowOpen ? "cursor-pointer" : undefined}
                >
                  {renderMobileCard(row)}
                </li>
              );
            }

            const primaryColumn = visibleColumns[0];
            const secondaryColumns = visibleColumns.slice(1);
            return (
              <li
                key={rowId}
                onClick={(event) => handleRowClick(event, row)}
                className={`rounded-xl border border-tideline-line bg-tideline-paper p-3.5 ${
                  hasRowOpen ? "cursor-pointer hover:bg-tideline-deep/70" : ""
                }`}
              >
                {primaryColumn && (
                  <div className="mb-2 truncate text-sm font-semibold text-tideline-abyss">
                    {renderPrimaryCellContent(primaryColumn, row)}
                  </div>
                )}
                {secondaryColumns.length > 0 && (
                  <dl className="space-y-1 text-xs">
                    {secondaryColumns.map((col) => (
                      <div key={col.key} className="flex items-center justify-between gap-3">
                        <dt className="shrink-0 text-tideline-muted">{col.label}</dt>
                        <dd
                          className={`min-w-0 truncate text-tideline-slate ${
                            col.tabular ? "tideline-tabular" : ""
                          }`}
                        >
                          {col.render(row)}
                        </dd>
                      </div>
                    ))}
                  </dl>
                )}
              </li>
            );
          })}
        </ul>
      ) : (
        <div
          className="overflow-auto rounded-xl border border-tideline-line bg-tideline-paper"
          style={maxHeight ? { maxHeight } : undefined}
        >
          <table
            aria-label={label}
            data-density={activeDensity}
            className="w-full border-collapse text-left"
          >
            <thead>
              <tr className="border-b border-tideline-line bg-tideline-deep">
                {selectable && (
                  <th
                    scope="col"
                    data-sticky-col="true"
                    className={`sticky top-0 left-0 z-30 w-11 min-w-11 bg-tideline-deep ${headerPadClass} whitespace-nowrap`}
                  >
                    <input
                      ref={setSelectAllRef}
                      type="checkbox"
                      aria-label="Select every row on this page"
                      checked={allOnPageSelected}
                      disabled={pageRowIds.length === 0}
                      onChange={toggleAllOnPage}
                      className="h-4 w-4 rounded border-tideline-line accent-tideline-magenta"
                    />
                  </th>
                )}
                {visibleColumns.map((col, colIndex) => {
                  const isFirstDataCol = colIndex === 0;
                  const isSorted = activeSort?.key === col.key;
                  const ariaSort = col.sortable
                    ? isSorted
                      ? activeSort.direction === "asc"
                        ? "ascending"
                        : "descending"
                      : "none"
                    : undefined;
                  const stickyFirstClass = isFirstDataCol
                    ? `sticky top-0 ${selectable ? "left-11" : "left-0"} z-30 border-r border-tideline-line`
                    : "sticky top-0 z-20";

                  return (
                    <th
                      key={col.key}
                      scope="col"
                      aria-sort={ariaSort}
                      data-sticky-col={isFirstDataCol ? "true" : undefined}
                      style={col.minWidth ? { minWidth: col.minWidth } : undefined}
                      className={`${stickyFirstClass} bg-tideline-deep ${headerPadClass} text-xs font-semibold tracking-wider text-tideline-slate uppercase whitespace-nowrap ${alignClass(col.align)}`}
                    >
                      {col.sortable ? (
                        <button
                          type="button"
                          aria-label={col.ariaLabel}
                          onClick={() => handleSortClick(col)}
                          className={`inline-flex items-center gap-1 whitespace-nowrap rounded px-1 py-0.5 -mx-1 font-semibold uppercase hover:text-tideline-abyss focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta ${alignFlexClass(col.align)} ${
                            isSorted ? "text-tideline-abyss" : "text-tideline-slate"
                          }`}
                        >
                          <span>{col.label}</span>
                          <span
                            aria-hidden="true"
                            className={`text-[11px] ${
                              isSorted ? "text-tideline-magenta" : "text-tideline-muted"
                            }`}
                          >
                            {sortArrowGlyph(isSorted ? activeSort.direction : null)}
                          </span>
                        </button>
                      ) : (
                        <span>{col.label}</span>
                      )}
                    </th>
                  );
                })}
              </tr>
            </thead>
            <tbody className="divide-y divide-tideline-line">
              {displayRows.map((row) => {
                const rowId = getRowId(row);
                const isSelected = selectedSet.has(rowId);
                const rowLabel = getRowLabel ? getRowLabel(row) : rowId;
                const stickyBgClass = isSelected ? "bg-tideline-deep" : "bg-tideline-paper";

                return (
                  <tr
                    key={rowId}
                    data-selected={isSelected ? "true" : undefined}
                    onClick={(event) => handleRowClick(event, row)}
                    className={`group ${
                      isSelected
                        ? "bg-tideline-shoal/35 hover:bg-tideline-shoal/50"
                        : "bg-tideline-paper hover:bg-tideline-deep/70"
                    } ${hasRowOpen ? "cursor-pointer" : ""}`}
                  >
                    {selectable && (
                      <td
                        data-sticky-col="true"
                        onClick={(event) => event.stopPropagation()}
                        className={`sticky left-0 z-10 w-11 min-w-11 ${stickyBgClass} group-hover:bg-tideline-deep ${cellPadClass} whitespace-nowrap`}
                      >
                        <input
                          type="checkbox"
                          aria-label={`Select ${rowLabel}`}
                          checked={isSelected}
                          onChange={() => toggleRowSelection(rowId)}
                          className="h-4 w-4 rounded border-tideline-line accent-tideline-magenta"
                        />
                      </td>
                    )}
                    {visibleColumns.map((col, colIndex) => {
                      const isFirstDataCol = colIndex === 0;
                      const stickyCellClass = isFirstDataCol
                        ? `sticky ${selectable ? "left-11" : "left-0"} z-10 ${stickyBgClass} group-hover:bg-tideline-deep border-r border-tideline-line`
                        : "";

                      return (
                        <td
                          key={col.key}
                          data-sticky-col={isFirstDataCol ? "true" : undefined}
                          className={`${stickyCellClass} ${cellPadClass} whitespace-nowrap ${alignClass(col.align)} ${
                            col.tabular ? "tideline-tabular" : ""
                          } text-tideline-slate`}
                        >
                          <div className="max-w-full overflow-hidden text-ellipsis whitespace-nowrap">
                            {isFirstDataCol ? renderPrimaryCellContent(col, row) : col.render(row)}
                          </div>
                        </td>
                      );
                    })}
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}

      {!hideBody && footer && <div>{footer}</div>}
    </div>
  );
}
