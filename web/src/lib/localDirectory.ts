import type { DirectoryPageMeta } from "../ui/IndexPage";
import { comparePrimitiveValues, type SortablePrimitive } from "../ui/SortableTable";
import type { IndexFiltersState, IndexUrlState } from "./indexUrlState";

export const LOCAL_DIRECTORY_PAGE_SIZE = 25;

export interface LocalDirectorySpec<T, V extends string, S extends string, F extends string> {
  /** One test for each View Tab. A row can pass more than one test. */
  views: Readonly<Record<V, (row: T) => boolean>>;
  /** One test for each filter. The page calls it only when the filter has a value. */
  filters?: Readonly<Record<F, (row: T, value: string) => boolean>>;
  /** The texts that the search reads. Leave it out when the server does the search. */
  searchText?: (row: T) => readonly (string | null | undefined)[];
  /** One value for each column that the page can sort. */
  sorts: Readonly<Record<S, (row: T) => SortablePrimitive>>;
}

export interface LocalDirectory<T> {
  /** The rows on the current page. */
  items: T[];
  /** Every row that matches, on all pages. */
  matches: T[];
  meta: DirectoryPageMeta;
}

function isMissing(value: SortablePrimitive): boolean {
  return value == null || value === "";
}

/**
 * Make the page of rows and the `meta` that `IndexPage` needs, for a list that the server
 * returns whole. A paged directory endpoint does the same work on the server.
 * Each View Tab count follows the search and the filters. Rows with no value sort last.
 */
export function localDirectory<T, V extends string, S extends string, F extends string>(
  rows: readonly T[],
  state: IndexUrlState<V, S, F>,
  spec: LocalDirectorySpec<T, V, S, F>,
  pageSize = LOCAL_DIRECTORY_PAGE_SIZE,
): LocalDirectory<T> {
  const q = state.q.trim().toLowerCase();
  const activeFilters = Object.entries(state.filters as IndexFiltersState<string>).flatMap(
    ([key, value]) => (typeof value === "string" && value ? [[key as F, value] as const] : []),
  );
  const found = rows.filter((row) => {
    if (q && spec.searchText && !spec.searchText(row).some((text) => text?.toLowerCase().includes(q))) {
      return false;
    }
    return activeFilters.every(([key, value]) => spec.filters?.[key]?.(row, value) ?? true);
  });

  const viewCounts: Record<string, number> = {};
  for (const key of Object.keys(spec.views) as V[]) {
    viewCounts[key] = found.filter(spec.views[key]).length;
  }

  const sortValue = spec.sorts[state.sort];
  const matches = found.filter(spec.views[state.view]).sort((a, b) => {
    const left = sortValue(a);
    const right = sortValue(b);
    const base = comparePrimitiveValues(left, right);
    return state.dir === "desc" && !isMissing(left) && !isMissing(right) ? -base : base;
  });

  const total = matches.length;
  // A link can name a page that no longer has rows. Show the last page instead.
  const page = Math.min(state.page, Math.max(1, Math.ceil(total / pageSize)));
  const start = (page - 1) * pageSize;
  const items = matches.slice(start, start + pageSize);
  return {
    items,
    matches,
    meta: {
      page,
      pageSize,
      total,
      from: total === 0 ? 0 : start + 1,
      to: start + items.length,
      view: state.view,
      sort: state.sort,
      dir: state.dir,
      viewCounts,
    },
  };
}
