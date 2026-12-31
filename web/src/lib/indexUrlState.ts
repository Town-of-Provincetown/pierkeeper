import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useLocation, useSearchParams } from "react-router";
import type { components } from "@harbor/core";
import { safeNext } from "../auth/safeNext";
import type { TableSort } from "../ui/SortableTable";

export type DirectorySortDir = components["schemas"]["DirectorySortDir"];

export const DEFAULT_MAX_DIRECTORY_PAGE = 100_000;
export const DEFAULT_MAX_DIRECTORY_QUERY_LEN = 200;

export interface IndexFilterSpec {
  /** Allowlisted values for this filter key. When omitted, any non-empty normalized value is kept. */
  values?: readonly string[];
  /** Allow multiple values for this filter key (encoded as repeated params; comma-separated input also accepted). */
  multi?: boolean;
  /** Optional normalizer; return null to reject an invalid value. */
  normalize?: (value: string) => string | null;
}

export interface IndexSortSpec {
  /** Default direction when sorting by this field. */
  defaultDir?: DirectorySortDir;
}

export interface IndexUrlConfig<
  V extends string = string,
  S extends string = string,
  F extends string = string,
> {
  /** Allowlisted saved-view tab keys. */
  views: readonly V[];
  /** Default view key (defaults to `views[0]`). */
  defaultView?: V;
  /** Allowlisted sort field keys or per-field specs. */
  sorts: readonly S[] | Readonly<Record<S, IndexSortSpec>>;
  /** Default sort field key. */
  defaultSort: S;
  /** Default sort direction (defaults to the default sort's `defaultDir` or `"asc"`). */
  defaultDir?: DirectorySortDir;
  /** Allowlisted filter definitions keyed by query param name. */
  filters?: Readonly<Record<F, IndexFilterSpec>>;
  /** Optional scope query parameter name (e.g. `"tab"` or `"rootId"`). */
  scopeParam?: string;
  /** Allowlisted scope values when `scopeParam` is configured. */
  scopes?: readonly string[];
  /** Default scope value when `scopeParam` is configured. */
  defaultScope?: string;
  /** Optional explicit allowlist of unrelated query parameter names to preserve. When omitted, all unowned params are preserved. */
  preserveParams?: readonly string[];
  /** Maximum valid page number (defaults to 100,000 matching backend MaxDirectoryPage). */
  maxPage?: number;
  /** Maximum query length in characters (defaults to 200 matching backend MaxDirectoryQueryLen). */
  maxQueryLength?: number;
}

export type IndexFilterValue = string | readonly string[];
export type IndexFiltersState<F extends string = string> = Partial<Record<F, string | string[]>>;

export interface IndexUrlState<
  V extends string = string,
  S extends string = string,
  F extends string = string,
> {
  q: string;
  view: V;
  filters: IndexFiltersState<F>;
  sort: S;
  dir: DirectorySortDir;
  page: number;
  scope?: string;
}

export interface IndexUrlPatch<
  V extends string = string,
  S extends string = string,
  F extends string = string,
> {
  q?: string;
  view?: V;
  filters?: Partial<Record<F, IndexFilterValue | null | undefined>>;
  sort?: S;
  dir?: DirectorySortDir;
  page?: number;
  scope?: string;
}

export interface IndexUrlNavOptions {
  replace?: boolean;
}

function toSearchParams(input: string | URLSearchParams | null | undefined): URLSearchParams {
  if (!input) return new URLSearchParams();
  if (input instanceof URLSearchParams) return new URLSearchParams(input.toString());
  const trimmed = input.startsWith("?") ? input.slice(1) : input;
  return new URLSearchParams(trimmed);
}

function getSortKeys<S extends string>(
  sorts: readonly S[] | Readonly<Record<S, IndexSortSpec>>,
): readonly S[] {
  return Array.isArray(sorts) ? sorts : (Object.keys(sorts) as S[]);
}

function getSortDefaultDir<V extends string, S extends string, F extends string>(
  sortKey: S,
  config: IndexUrlConfig<V, S, F>,
): DirectorySortDir {
  if (!Array.isArray(config.sorts)) {
    const spec = (config.sorts as Readonly<Record<S, IndexSortSpec>>)[sortKey];
    if (spec?.defaultDir === "asc" || spec?.defaultDir === "desc") {
      return spec.defaultDir;
    }
  }
  return config.defaultDir === "desc" ? "desc" : "asc";
}

function getDefaultView<V extends string, S extends string, F extends string>(
  config: IndexUrlConfig<V, S, F>,
): V {
  if (config.defaultView !== undefined && config.views.includes(config.defaultView)) {
    return config.defaultView;
  }
  return config.views[0];
}

function getDefaultScope<V extends string, S extends string, F extends string>(
  config: IndexUrlConfig<V, S, F>,
): string | undefined {
  if (!config.scopeParam) return undefined;
  if (config.defaultScope !== undefined) {
    if (!config.scopes || config.scopes.includes(config.defaultScope)) {
      return config.defaultScope;
    }
  }
  return config.scopes?.[0];
}

function normalizeQueryString(raw: string | null | undefined, maxLen: number): string {
  if (!raw) return "";
  if (raw.trim().length === 0) return "";
  const runes = Array.from(raw);
  if (runes.length <= maxLen) return raw;
  return runes.slice(0, maxLen).join("");
}

function normalizePageNumber(raw: unknown, maxPage: number): number {
  if (typeof raw === "number") {
    if (!Number.isSafeInteger(raw) || raw < 1 || raw > maxPage) return 1;
    return raw;
  }
  if (typeof raw === "string") {
    const trimmed = raw.trim();
    if (!/^[1-9]\d*$/.test(trimmed)) return 1;
    const parsed = Number.parseInt(trimmed, 10);
    if (!Number.isSafeInteger(parsed) || parsed < 1 || parsed > maxPage) return 1;
    return parsed;
  }
  return 1;
}

function normalizeSingleFilterValue(raw: string, spec: IndexFilterSpec): string | null {
  const trimmed = raw.trim();
  if (!trimmed) return null;
  const normalized = spec.normalize ? spec.normalize(trimmed) : trimmed;
  if (!normalized) return null;
  if (spec.values && !spec.values.includes(normalized)) {
    return null;
  }
  return normalized;
}

function normalizeMultiFilterValues(
  rawValues: readonly string[],
  spec: IndexFilterSpec,
): string[] {
  const seen = new Set<string>();
  const collected: string[] = [];
  for (const item of rawValues) {
    for (const part of item.split(",")) {
      const val = normalizeSingleFilterValue(part, spec);
      if (val && !seen.has(val)) {
        seen.add(val);
        collected.push(val);
      }
    }
  }
  if (spec.values) {
    const order = new Map(spec.values.map((v, idx) => [v, idx]));
    collected.sort((a, b) => (order.get(a) ?? 0) - (order.get(b) ?? 0));
  } else {
    collected.sort((a, b) => a.localeCompare(b));
  }
  return collected;
}

function normalizeFiltersInput<F extends string>(
  rawFilters: Partial<Record<F, IndexFilterValue | null | undefined>> | undefined,
  specs: Readonly<Record<F, IndexFilterSpec>> | undefined,
): IndexFiltersState<F> {
  const out: IndexFiltersState<F> = {};
  if (!rawFilters || !specs) return out;
  for (const key of Object.keys(specs) as F[]) {
    const spec = specs[key];
    const value = rawFilters[key];
    if (value == null) continue;
    if (spec.multi) {
      const arr = Array.isArray(value) ? value : [value];
      const normalized = normalizeMultiFilterValues(arr, spec);
      if (normalized.length > 0) {
        out[key] = normalized;
      }
    } else {
      const singleRaw = Array.isArray(value) ? value[0] : value;
      if (typeof singleRaw === "string") {
        const normalized = normalizeSingleFilterValue(singleRaw, spec);
        if (normalized) {
          out[key] = normalized;
        }
      }
    }
  }
  return out;
}

function filtersEqual<F extends string>(
  a: IndexFiltersState<F>,
  b: IndexFiltersState<F>,
): boolean {
  const keysA = Object.keys(a) as F[];
  const keysB = Object.keys(b) as F[];
  if (keysA.length !== keysB.length) return false;
  for (const key of keysA) {
    const valA = a[key];
    const valB = b[key];
    if (Array.isArray(valA) || Array.isArray(valB)) {
      if (!Array.isArray(valA) || !Array.isArray(valB)) return false;
      if (valA.length !== valB.length) return false;
      for (let i = 0; i < valA.length; i += 1) {
        if (valA[i] !== valB[i]) return false;
      }
    } else if (valA !== valB) {
      return false;
    }
  }
  return true;
}

/**
 * Parse and validate browser URL query parameters against an allowlisted directory config.
 * Unknown or malformed `view`, `sort`, `dir`, `page`, `scope`, or filter values fall back safely to defaults.
 */
export function parseIndexUrlState<
  V extends string = string,
  S extends string = string,
  F extends string = string,
>(
  search: string | URLSearchParams | null | undefined,
  config: IndexUrlConfig<V, S, F>,
): IndexUrlState<V, S, F> {
  const params = toSearchParams(search);
  const maxPage = config.maxPage ?? DEFAULT_MAX_DIRECTORY_PAGE;
  const maxQueryLength = config.maxQueryLength ?? DEFAULT_MAX_DIRECTORY_QUERY_LEN;

  const q = normalizeQueryString(params.get("q"), maxQueryLength);

  const defaultView = getDefaultView(config);
  const rawView = params.get("view")?.trim();
  const view =
    rawView && (config.views as readonly string[]).includes(rawView)
      ? (rawView as V)
      : defaultView;

  const sortKeys = getSortKeys(config.sorts);
  const rawSort = params.get("sort")?.trim();
  const sort =
    rawSort && (sortKeys as readonly string[]).includes(rawSort)
      ? (rawSort as S)
      : config.defaultSort;

  const expectedDefaultDir = getSortDefaultDir(sort, config);
  const rawDir = params.get("dir")?.trim();
  const dir: DirectorySortDir =
    rawDir === "asc" || rawDir === "desc" ? rawDir : expectedDefaultDir;

  const page = normalizePageNumber(params.get("page"), maxPage);

  const filters: IndexFiltersState<F> = {};
  if (config.filters) {
    for (const key of Object.keys(config.filters) as F[]) {
      const spec = config.filters[key];
      const allValues = params.getAll(key);
      if (allValues.length === 0) continue;
      if (spec.multi) {
        const normalized = normalizeMultiFilterValues(allValues, spec);
        if (normalized.length > 0) {
          filters[key] = normalized;
        }
      } else {
        for (const candidate of allValues) {
          const normalized = normalizeSingleFilterValue(candidate, spec);
          if (normalized) {
            filters[key] = normalized;
            break;
          }
        }
      }
    }
  }

  let scope: string | undefined;
  if (config.scopeParam) {
    const defaultScope = getDefaultScope(config);
    const rawScope = params.get(config.scopeParam)?.trim();
    if (rawScope) {
      if (!config.scopes || config.scopes.includes(rawScope)) {
        scope = rawScope;
      } else {
        scope = defaultScope;
      }
    } else {
      scope = defaultScope;
    }
  }

  const state: IndexUrlState<V, S, F> = {
    q,
    view,
    filters,
    sort,
    dir,
    page,
  };
  if (config.scopeParam && scope !== undefined) {
    state.scope = scope;
  }
  return state;
}

/**
 * Build canonical `URLSearchParams` from a directory state, dropping redundant defaults
 * while preserving unrelated supported query parameters (e.g. `returnTo` or unowned keys).
 */
export function buildIndexSearchParams<
  V extends string = string,
  S extends string = string,
  F extends string = string,
>(
  state: IndexUrlState<V, S, F>,
  config: IndexUrlConfig<V, S, F>,
  existingSearch?: string | URLSearchParams | null,
): URLSearchParams {
  const maxPage = config.maxPage ?? DEFAULT_MAX_DIRECTORY_PAGE;
  const maxQueryLength = config.maxQueryLength ?? DEFAULT_MAX_DIRECTORY_QUERY_LEN;
  const existing = toSearchParams(existingSearch);
  const ownedKeys = new Set<string>(["q", "view", "sort", "dir", "page"]);
  if (config.scopeParam) ownedKeys.add(config.scopeParam);
  if (config.filters) {
    for (const key of Object.keys(config.filters)) {
      ownedKeys.add(key);
    }
  }

  const next = new URLSearchParams();
  const preserveSet = config.preserveParams ? new Set(config.preserveParams) : null;
  for (const [key, value] of existing.entries()) {
    if (ownedKeys.has(key)) continue;
    if (preserveSet && !preserveSet.has(key)) continue;
    next.append(key, value);
  }

  const defaultScope = getDefaultScope(config);
  if (config.scopeParam && state.scope && state.scope !== defaultScope) {
    if (!config.scopes || config.scopes.includes(state.scope)) {
      next.set(config.scopeParam, state.scope);
    }
  }

  const q = normalizeQueryString(state.q, maxQueryLength);
  if (q) {
    next.set("q", q);
  }

  const defaultView = getDefaultView(config);
  if (state.view && (config.views as readonly string[]).includes(state.view) && state.view !== defaultView) {
    next.set("view", state.view);
  }

  if (config.filters) {
    const normalizedFilters = normalizeFiltersInput(state.filters, config.filters);
    for (const key of Object.keys(config.filters) as F[]) {
      const value = normalizedFilters[key];
      if (!value) continue;
      if (Array.isArray(value)) {
        for (const item of value) {
          next.append(key, item);
        }
      } else {
        next.set(key, value);
      }
    }
  }

  const sortKeys = getSortKeys(config.sorts);
  const sort = (sortKeys as readonly string[]).includes(state.sort)
    ? state.sort
    : config.defaultSort;
  const defaultDirForSort = getSortDefaultDir(sort, config);
  const dir: DirectorySortDir =
    state.dir === "asc" || state.dir === "desc" ? state.dir : defaultDirForSort;

  if (sort !== config.defaultSort) {
    next.set("sort", sort);
  }
  if (dir !== defaultDirForSort) {
    next.set("dir", dir);
  }

  const page = normalizePageNumber(state.page, maxPage);
  if (page > 1) {
    next.set("page", String(page));
  }

  return next;
}

/**
 * Serialize directory state into a canonical query string (`"?view=waiting&page=2"` or `""`).
 */
export function serializeIndexUrlState<
  V extends string = string,
  S extends string = string,
  F extends string = string,
>(
  state: IndexUrlState<V, S, F>,
  config: IndexUrlConfig<V, S, F>,
  existingSearch?: string | URLSearchParams | null,
): string {
  const params = buildIndexSearchParams(state, config, existingSearch);
  const str = params.toString();
  return str ? `?${str}` : "";
}

/**
 * Apply a partial state update to the current directory state.
 * Any change to `q`, `view`, `filters`, `sort`, `dir`, or `scope` resets `page` to `1`.
 */
export function applyIndexUrlPatch<
  V extends string = string,
  S extends string = string,
  F extends string = string,
>(
  current: IndexUrlState<V, S, F>,
  patch: IndexUrlPatch<V, S, F>,
  config: IndexUrlConfig<V, S, F>,
): IndexUrlState<V, S, F> {
  const maxPage = config.maxPage ?? DEFAULT_MAX_DIRECTORY_PAGE;
  const maxQueryLength = config.maxQueryLength ?? DEFAULT_MAX_DIRECTORY_QUERY_LEN;
  const sortKeys = getSortKeys(config.sorts);

  const nextQ =
    patch.q !== undefined
      ? normalizeQueryString(patch.q, maxQueryLength)
      : current.q;

  const nextView =
    patch.view !== undefined && (config.views as readonly string[]).includes(patch.view)
      ? patch.view
      : current.view;

  const nextSort =
    patch.sort !== undefined && (sortKeys as readonly string[]).includes(patch.sort)
      ? patch.sort
      : current.sort;

  const nextDir: DirectorySortDir =
    patch.dir === "asc" || patch.dir === "desc"
      ? patch.dir
      : patch.sort !== undefined && patch.sort !== current.sort
        ? getSortDefaultDir(nextSort, config)
        : current.dir;

  const nextFilters =
    patch.filters !== undefined
      ? normalizeFiltersInput(patch.filters, config.filters)
      : current.filters;

  let nextScope = current.scope;
  if (config.scopeParam && patch.scope !== undefined) {
    const trimmedScope = patch.scope.trim();
    if (!trimmedScope) {
      nextScope = getDefaultScope(config);
    } else if (!config.scopes || config.scopes.includes(trimmedScope)) {
      nextScope = trimmedScope;
    }
  }

  const criteriaChanged =
    nextQ !== current.q ||
    nextView !== current.view ||
    nextSort !== current.sort ||
    nextDir !== current.dir ||
    nextScope !== current.scope ||
    !filtersEqual(nextFilters, current.filters);

  const nextPage = criteriaChanged
    ? 1
    : patch.page !== undefined
      ? normalizePageNumber(patch.page, maxPage)
      : current.page;

  const next: IndexUrlState<V, S, F> = {
    q: nextQ,
    view: nextView,
    filters: nextFilters,
    sort: nextSort,
    dir: nextDir,
    page: nextPage,
  };
  if (config.scopeParam && nextScope !== undefined) {
    next.scope = nextScope;
  }
  return next;
}

/**
 * Convert parsed URL state into clean API query parameters matching `#165` directory contracts.
 */
export function toDirectoryApiQuery<
  V extends string = string,
  S extends string = string,
  F extends string = string,
>(
  state: IndexUrlState<V, S, F>,
  options?: { pageSize?: number },
): Record<string, string | number | string[]> {
  const query: Record<string, string | number | string[]> = {
    page: state.page,
    view: state.view,
    sort: state.sort,
    dir: state.dir,
  };
  if (options?.pageSize != null) {
    query.pageSize = options.pageSize;
  }
  const trimmedQ = state.q.trim();
  if (trimmedQ) {
    query.q = trimmedQ;
  }
  for (const [key, val] of Object.entries(state.filters) as [
    string,
    string | string[] | undefined,
  ][]) {
    if (val === undefined) continue;
    if (Array.isArray(val)) {
      if (val.length > 0) query[key] = val;
    } else if (val !== "") {
      query[key] = val;
    }
  }
  return query;
}

/** The search, view, sort and filters of a list, as its CSV export takes them. */
export function directoryExportFilters(state: IndexUrlState): components["schemas"]["CsvExportFilter"] {
  return {
    q: state.q.trim(),
    view: state.view,
    sortBy: state.sort,
    sortDir: state.dir,
    criteria: { ...state.filters },
  };
}

/** Validate that a return path is a safe same-origin relative path (rejecting protocol-relative/external URLs). */
export function isSafeInternalPath(raw: unknown): raw is string {
  if (typeof raw !== "string" || raw.length === 0) return false;
  if (raw !== raw.trim()) return false;
  if (/[\u0000-\u001f\u007f]/.test(raw)) return false;
  if (!raw.startsWith("/") || raw.startsWith("//") || raw.startsWith("/\\")) return false;
  if (safeNext(raw) !== raw) return false;
  try {
    return new URL(raw, "https://pierkeeper.invalid").origin === "https://pierkeeper.invalid";
  } catch {
    return false;
  }
}

/** Build a relative return path (`pathname + search`) for detail-page navigation (`useListDetail` / `returnTo`). */
export function buildIndexReturnUrl(pathname: string, search = ""): string {
  if (!search) return pathname;
  return `${pathname}${search.startsWith("?") ? search : `?${search}`}`;
}

/** Append a safe `returnTo` query parameter onto a detail page path without clobbering existing query params or hashes. */
export function withReturnTo(
  detailPath: string,
  returnTo: string,
  paramName = "returnTo",
): string {
  if (!isSafeInternalPath(returnTo)) return detailPath;
  const hashIdx = detailPath.indexOf("#");
  const hash = hashIdx >= 0 ? detailPath.slice(hashIdx) : "";
  const withoutHash = hashIdx >= 0 ? detailPath.slice(0, hashIdx) : detailPath;
  const queryIdx = withoutHash.indexOf("?");
  const pathname = queryIdx >= 0 ? withoutHash.slice(0, queryIdx) : withoutHash;
  const params = new URLSearchParams(queryIdx >= 0 ? withoutHash.slice(queryIdx + 1) : "");
  params.set(paramName, returnTo);
  const qs = params.toString();
  return `${pathname}${qs ? `?${qs}` : ""}${hash}`;
}

/** Resolve a safe return URL from query params or router location state (`returnTo` / `from`), falling back safely. */
export function resolveReturnTo(options: {
  searchParams?: URLSearchParams | string | null;
  state?: unknown;
  fallback: string;
  paramName?: string;
}): string {
  const paramName = options.paramName ?? "returnTo";
  const params = toSearchParams(options.searchParams);
  const queryReturn = params.get(paramName);
  if (isSafeInternalPath(queryReturn)) {
    return queryReturn;
  }
  const stateObj = options.state as { returnTo?: unknown; from?: unknown } | null | undefined;
  if (isSafeInternalPath(stateObj?.returnTo)) {
    return stateObj.returnTo;
  }
  if (isSafeInternalPath(stateObj?.from)) {
    return stateObj.from;
  }
  return options.fallback;
}

export interface UseIndexUrlStateResult<
  V extends string = string,
  S extends string = string,
  F extends string = string,
> {
  state: IndexUrlState<V, S, F>;
  /** Canonical serialized query string (`"?..."` or `""`). */
  searchString: string;
  /** Current location return path (`pathname + search`) for `useListDetail` / `returnTo`. */
  returnTo: string;
  /** Append current `returnTo` onto a detail route href. */
  getDetailHref: (detailPath: string, paramName?: string) => string;
  setQuery: (q: string, options?: IndexUrlNavOptions) => void;
  setView: (view: V, options?: IndexUrlNavOptions) => void;
  setFilter: (key: F, value: IndexFilterValue | null | undefined, options?: IndexUrlNavOptions) => void;
  setFilters: (
    filters: Partial<Record<F, IndexFilterValue | null | undefined>>,
    options?: IndexUrlNavOptions,
  ) => void;
  clearFilters: (options?: IndexUrlNavOptions) => void;
  setSort: (sort: TableSort | S, dir?: DirectorySortDir, options?: IndexUrlNavOptions) => void;
  setPage: (page: number, options?: IndexUrlNavOptions) => void;
  setScope: (scope: string, options?: IndexUrlNavOptions) => void;
  update: (patch: IndexUrlPatch<V, S, F>, options?: IndexUrlNavOptions) => void;
  reset: (options?: IndexUrlNavOptions) => void;
}

function buildIndexConfigSignature<V extends string, S extends string, F extends string>(
  config: IndexUrlConfig<V, S, F>,
): string {
  const sortsSig = Array.isArray(config.sorts)
    ? ["arr", config.sorts]
    : [
        "obj",
        (Object.keys(config.sorts) as S[]).map((key) => {
          const spec = (config.sorts as Readonly<Record<S, IndexSortSpec>>)[key];
          return [key, spec?.defaultDir ?? null];
        }),
      ];
  const filtersSig = config.filters
    ? (Object.keys(config.filters) as F[]).map((key) => {
        const spec = config.filters![key];
        return [key, Boolean(spec.multi), Boolean(spec.normalize), spec.values ?? null];
      })
    : null;
  return JSON.stringify([
    config.views,
    config.defaultView ?? null,
    sortsSig,
    config.defaultSort,
    config.defaultDir ?? null,
    filtersSig,
    config.scopeParam ?? null,
    config.scopes ?? null,
    config.defaultScope ?? null,
    config.preserveParams ?? null,
    config.maxPage ?? DEFAULT_MAX_DIRECTORY_PAGE,
    config.maxQueryLength ?? DEFAULT_MAX_DIRECTORY_QUERY_LEN,
  ]);
}

/**
 * React Router hook synchronizing directory `q`, `view`, `filters`, `sort`, `dir`, `page`, and optional `scope`
 * with `URLSearchParams`. Drops defaults, resets `page` to `1` on filter/search/view/sort changes,
 * preserves unrelated query params, and restores exact state across Back, Forward, reload, and detail returns.
 */
export function useIndexUrlState<
  V extends string = string,
  S extends string = string,
  F extends string = string,
>(config: IndexUrlConfig<V, S, F>): UseIndexUrlStateResult<V, S, F> {
  const [searchParams, setSearchParams] = useSearchParams();
  const location = useLocation();
  const configRef = useRef(config);
  configRef.current = config;

  const searchRaw = searchParams.toString();
  const configSignature = buildIndexConfigSignature(config);
  const state = useMemo(
    () => parseIndexUrlState(searchRaw, configRef.current),
    // configSignature captures all structural/allowlist config fields deterministically.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [searchRaw, configSignature],
  );

  const searchString = useMemo(
    () => serializeIndexUrlState(state, configRef.current, searchRaw),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [state, searchRaw, configSignature],
  );

  const update = useCallback(
    (patch: IndexUrlPatch<V, S, F>, options?: IndexUrlNavOptions) => {
      setSearchParams(
        (prev) => {
          const cfg = configRef.current;
          const current = parseIndexUrlState(prev, cfg);
          const next = applyIndexUrlPatch(current, patch, cfg);
          return buildIndexSearchParams(next, cfg, prev);
        },
        options,
      );
    },
    [setSearchParams],
  );

  const setQuery = useCallback(
    (q: string, options?: IndexUrlNavOptions) => {
      update({ q }, { replace: options?.replace ?? true });
    },
    [update],
  );

  const setView = useCallback(
    (view: V, options?: IndexUrlNavOptions) => {
      update({ view }, options);
    },
    [update],
  );

  const setFilter = useCallback(
    (key: F, value: IndexFilterValue | null | undefined, options?: IndexUrlNavOptions) => {
      setSearchParams(
        (prev) => {
          const cfg = configRef.current;
          const current = parseIndexUrlState(prev, cfg);
          const nextFilters: Partial<Record<F, IndexFilterValue | null | undefined>> = {
            ...current.filters,
            [key]: value,
          };
          const next = applyIndexUrlPatch(current, { filters: nextFilters }, cfg);
          return buildIndexSearchParams(next, cfg, prev);
        },
        options,
      );
    },
    [setSearchParams],
  );

  const setFilters = useCallback(
    (
      filters: Partial<Record<F, IndexFilterValue | null | undefined>>,
      options?: IndexUrlNavOptions,
    ) => {
      update({ filters }, options);
    },
    [update],
  );

  const clearFilters = useCallback(
    (options?: IndexUrlNavOptions) => {
      update({ filters: {} }, options);
    },
    [update],
  );

  const setSort = useCallback(
    (sortOrKey: TableSort | S, dir?: DirectorySortDir, options?: IndexUrlNavOptions) => {
      if (typeof sortOrKey === "string") {
        update({ sort: sortOrKey, ...(dir ? { dir } : {}) }, options);
        return;
      }
      update({ sort: sortOrKey.key as S, dir: sortOrKey.direction }, options);
    },
    [update],
  );

  const setPage = useCallback(
    (page: number, options?: IndexUrlNavOptions) => {
      update({ page }, options);
    },
    [update],
  );

  const setScope = useCallback(
    (scope: string, options?: IndexUrlNavOptions) => {
      update({ scope }, options);
    },
    [update],
  );

  const reset = useCallback(
    (options?: IndexUrlNavOptions) => {
      const cfg = configRef.current;
      const defaultSort = cfg.defaultSort;
      update(
        {
          q: "",
          view: getDefaultView(cfg),
          filters: {},
          sort: defaultSort,
          dir: getSortDefaultDir(defaultSort, cfg),
          page: 1,
          ...(cfg.scopeParam ? { scope: getDefaultScope(cfg) } : {}),
        },
        options,
      );
    },
    [update],
  );

  const returnTo = useMemo(
    () => buildIndexReturnUrl(location.pathname, location.search),
    [location.pathname, location.search],
  );

  const getDetailHref = useCallback(
    (detailPath: string, paramName = "returnTo") => withReturnTo(detailPath, returnTo, paramName),
    [returnTo],
  );

  return {
    state,
    searchString,
    returnTo,
    getDetailHref,
    setQuery,
    setView,
    setFilter,
    setFilters,
    clearFilters,
    setSort,
    setPage,
    setScope,
    update,
    reset,
  };
}

/**
 * Error subclass carrying an HTTP status (e.g. `403`) so `useAbortableDirectoryFetch`
 * can distinguish permission denials from retryable load errors.
 */
export class DirectoryRequestError extends Error {
  readonly status: number;
  readonly field?: string;

  constructor(message: string, status: number, field?: string) {
    super(message);
    this.name = "DirectoryRequestError";
    this.status = status;
    this.field = field;
  }
}

export function isAbortError(error: unknown): boolean {
  if (typeof DOMException !== "undefined" && error instanceof DOMException) {
    return error.name === "AbortError";
  }
  return (
    typeof error === "object" &&
    error !== null &&
    "name" in error &&
    (error as { name?: unknown }).name === "AbortError"
  );
}

export interface AbortableRequestHandle {
  seq: number;
  signal: AbortSignal;
  isCurrent: () => boolean;
  abort: () => void;
}

/**
 * Sequence + `AbortController` manager guaranteeing out-of-order responses never overwrite newer requests.
 */
export function createAbortableRequestManager() {
  let seq = 0;
  let activeController: AbortController | null = null;

  return {
    start(): AbortableRequestHandle {
      activeController?.abort();
      seq += 1;
      const mySeq = seq;
      const controller = new AbortController();
      activeController = controller;
      return {
        seq: mySeq,
        signal: controller.signal,
        isCurrent: () => mySeq === seq && !controller.signal.aborted,
        abort: () => {
          if (mySeq === seq) {
            seq += 1;
          }
          controller.abort();
        },
      };
    },
    abort(): void {
      seq += 1;
      activeController?.abort();
      activeController = null;
    },
    currentSeq(): number {
      return seq;
    },
  };
}

export interface UseAbortableDirectoryFetchOptions<TResult> {
  enabled?: boolean;
  initialData?: TResult | null;
  fallbackErrorMessage?: string;
  onSuccess?: (data: TResult) => void;
}

export interface UseAbortableDirectoryFetchResult<TResult> {
  data: TResult | null;
  loading: boolean;
  error: string | null;
  status: number | null;
  forbidden: boolean;
  retry: () => void;
  reload: () => void;
}

function readErrorStatus(err: unknown): number | null {
  if (typeof err === "object" && err !== null && "status" in err) {
    const status = (err as { status?: unknown }).status;
    if (typeof status === "number" && Number.isFinite(status)) {
      return status;
    }
  }
  return null;
}

function readErrorMessage(err: unknown, fallback: string): string {
  if (err instanceof Error && err.message.trim()) return err.message;
  if (typeof err === "object" && err !== null && "message" in err) {
    const msg = (err as { message?: unknown }).message;
    if (typeof msg === "string" && msg.trim()) return msg;
  }
  return fallback;
}

/**
 * Fetch hook pairing `AbortController` cancellation with a monotonic sequence guard so
 * out-of-order delayed responses never overwrite newer filter, search, sort, or page selections.
 */
export function useAbortableDirectoryFetch<TQuery, TResult>(
  fetcher: (query: TQuery, signal: AbortSignal) => Promise<TResult>,
  query: TQuery,
  options: UseAbortableDirectoryFetchOptions<TResult> = {},
): UseAbortableDirectoryFetchResult<TResult> {
  const {
    enabled = true,
    initialData = null,
    fallbackErrorMessage = "Could not load records.",
    onSuccess,
  } = options;

  const [data, setData] = useState<TResult | null>(initialData);
  const [loading, setLoading] = useState<boolean>(enabled && initialData === null);
  const [error, setError] = useState<string | null>(null);
  const [status, setStatus] = useState<number | null>(null);
  const [reloadNonce, setReloadNonce] = useState(0);

  const fetcherRef = useRef(fetcher);
  fetcherRef.current = fetcher;
  const onSuccessRef = useRef(onSuccess);
  onSuccessRef.current = onSuccess;
  const fallbackRef = useRef(fallbackErrorMessage);
  fallbackRef.current = fallbackErrorMessage;

  const managerRef = useRef<ReturnType<typeof createAbortableRequestManager> | null>(null);
  if (!managerRef.current) {
    managerRef.current = createAbortableRequestManager();
  }

  const queryKey = JSON.stringify(query);

  useEffect(() => {
    const manager = managerRef.current!;
    if (!enabled) {
      manager.abort();
      setLoading(false);
      return;
    }

    const activeQuery = query;
    const handle = manager.start();
    setLoading(true);
    setError(null);
    setStatus(null);

    Promise.resolve()
      .then(async () => {
        if (handle.signal.aborted || !handle.isCurrent()) return;
        const nextData = await fetcherRef.current(activeQuery, handle.signal);
        if (!handle.isCurrent()) return;
        setData(nextData);
        setLoading(false);
        setError(null);
        setStatus(null);
        onSuccessRef.current?.(nextData);
      })
      .catch((err: unknown) => {
        if (!handle.isCurrent()) return;
        const errStatus = readErrorStatus(err);
        setStatus(errStatus);
        setError(errStatus === 403 ? null : readErrorMessage(err, fallbackRef.current));
        setLoading(false);
      });

    return () => {
      handle.abort();
    };
    // queryKey tracks structural equality of query so inline query objects do not refetch needlessly.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [enabled, queryKey, reloadNonce]);

  const reload = useCallback(() => {
    setReloadNonce((n) => n + 1);
  }, []);

  return {
    data,
    loading,
    error,
    status,
    forbidden: status === 403,
    retry: reload,
    reload,
  };
}
