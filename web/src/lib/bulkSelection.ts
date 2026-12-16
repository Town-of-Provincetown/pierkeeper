import { useCallback, useEffect, useRef, useState } from "react";
import { useLocation } from "react-router";
import { isSafeInternalPath } from "./indexUrlState";
import { useContextSlug } from "../tenant/context";

export const BULK_SELECTION_TTL_MS = 2 * 60 * 60 * 1000;
const MAX_CACHED_META_ROWS = 500;

export type BulkDirectoryKey =
  | "people"
  | "permits"
  | "vessels"
  | "moorings"
  | "inventory"
  | "waitlists"
  | "areas";

export type BulkActionKey =
  | "send_invoices"
  | "log_inspections"
  | "send_message"
  | "ask_insurance"
  | "ask_renewal";

const BULK_DIRECTORIES: ReadonlySet<string> = new Set<BulkDirectoryKey>([
  "people",
  "permits",
  "vessels",
  "moorings",
  "inventory",
  "waitlists",
  "areas",
]);

const BULK_ACTIONS: ReadonlySet<string> = new Set<BulkActionKey>([
  "send_invoices",
  "log_inspections",
  "send_message",
  "ask_insurance",
  "ask_renewal",
]);

export interface BulkSelectionHandoff<TMeta = unknown> {
  version: 1;
  id: string;
  tenantSlug: string | null;
  directory: BulkDirectoryKey;
  action: BulkActionKey;
  selectedRowIds: string[];
  metaByRowId?: Record<string, TMeta>;
  returnTo: string;
  createdAt: number;
}

export interface BulkSelectionRestore<TMeta = unknown> {
  version: 1;
  tenantSlug: string | null;
  directory: BulkDirectoryKey;
  selectedRowIds: string[];
  metaByRowId?: Record<string, TMeta>;
  createdAt: number;
}

export interface BulkHandoffLocationState<TMeta = unknown> {
  bulkHandoff?: BulkSelectionHandoff<TMeta>;
}

export interface BulkRestoreLocationState<TMeta = unknown> {
  bulkRestore?: BulkSelectionRestore<TMeta>;
}

export interface CreateBulkHandoffParams<TMeta = unknown> {
  tenantSlug: string | null;
  directory: BulkDirectoryKey;
  action: BulkActionKey;
  selectedRowIds: readonly string[];
  metaByRowId?: Record<string, TMeta>;
  returnTo: string;
  fallbackReturnTo: string;
  nowMs?: number;
}

export interface ReadBulkOptions {
  nowMs?: number;
  ttlMs?: number;
}

function normalizeTenantSlug(slug: string | null | undefined): string | null {
  if (typeof slug !== "string") return null;
  const trimmed = slug.trim();
  return trimmed.length > 0 ? trimmed : null;
}

export function bulkHandoffStorageKey(tenantSlug: string | null, action: BulkActionKey): string {
  return `pk:bulk-handoff:${normalizeTenantSlug(tenantSlug) ?? "root"}:${action}`;
}

export function bulkRestoreStorageKey(
  tenantSlug: string | null,
  directory: BulkDirectoryKey,
): string {
  return `pk:bulk-restore:${normalizeTenantSlug(tenantSlug) ?? "root"}:${directory}`;
}

function safeSessionGet(key: string): string | null {
  try {
    if (typeof window === "undefined" || !window.sessionStorage) return null;
    return window.sessionStorage.getItem(key);
  } catch {
    return null;
  }
}

function safeSessionSet(key: string, value: string): void {
  try {
    if (typeof window === "undefined" || !window.sessionStorage) return;
    window.sessionStorage.setItem(key, value);
  } catch {
    // Ignore storage quota or privacy-mode errors; router state still carries the payload.
  }
}

function safeSessionRemove(key: string): void {
  try {
    if (typeof window === "undefined" || !window.sessionStorage) return;
    window.sessionStorage.removeItem(key);
  } catch {
    // Ignore storage access errors.
  }
}

function isPlainRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function dedupeRowIds(ids: readonly string[]): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const raw of ids) {
    if (typeof raw !== "string" || raw.length === 0) continue;
    if (seen.has(raw)) continue;
    seen.add(raw);
    out.push(raw);
  }
  return out;
}

function filterMetaByRowIds<TMeta>(
  ids: readonly string[],
  metaByRowId?: Record<string, TMeta>,
): Record<string, TMeta> | undefined {
  if (!metaByRowId) return undefined;
  const next: Record<string, TMeta> = {};
  let count = 0;
  for (const id of ids) {
    if (Object.hasOwn(metaByRowId, id)) {
      next[id] = metaByRowId[id];
      count += 1;
    }
  }
  return count > 0 ? next : undefined;
}

function resolveSafePath(candidate: unknown, fallback: string): string {
  if (isSafeInternalPath(candidate)) return candidate;
  if (isSafeInternalPath(fallback)) return fallback;
  return "/console";
}

function isExpired(createdAt: unknown, nowMs: number, ttlMs: number): boolean {
  if (typeof createdAt !== "number" || !Number.isFinite(createdAt)) return true;
  return nowMs - createdAt > ttlMs;
}

function createHandoffId(nowMs: number): string {
  if (typeof crypto !== "undefined" && typeof crypto.randomUUID === "function") {
    return crypto.randomUUID();
  }
  return `bulk-${nowMs}-${Math.random().toString(36).slice(2, 10)}`;
}

function validateHandoff<TMeta>(
  raw: unknown,
  expectedAction: BulkActionKey,
  expectedTenantSlug: string | null,
  nowMs: number,
  ttlMs: number,
): BulkSelectionHandoff<TMeta> | null {
  if (!isPlainRecord(raw)) return null;
  if (raw.version !== 1) return null;
  if (typeof raw.id !== "string" || raw.id.length === 0) return null;
  if (typeof raw.action !== "string" || !BULK_ACTIONS.has(raw.action) || raw.action !== expectedAction) {
    return null;
  }
  if (typeof raw.directory !== "string" || !BULK_DIRECTORIES.has(raw.directory)) {
    return null;
  }
  if (raw.tenantSlug !== null && typeof raw.tenantSlug !== "string") {
    return null;
  }
  if (normalizeTenantSlug(raw.tenantSlug) !== normalizeTenantSlug(expectedTenantSlug)) {
    return null;
  }
  if (isExpired(raw.createdAt, nowMs, ttlMs)) return null;
  if (!Array.isArray(raw.selectedRowIds)) return null;
  if (!raw.selectedRowIds.every((item) => typeof item === "string" && item.length > 0)) {
    return null;
  }
  if (!isSafeInternalPath(raw.returnTo)) return null;
  if (raw.metaByRowId !== undefined && !isPlainRecord(raw.metaByRowId)) return null;

  const selectedRowIds = dedupeRowIds(raw.selectedRowIds);
  const metaByRowId = raw.metaByRowId
    ? filterMetaByRowIds(selectedRowIds, raw.metaByRowId as Record<string, TMeta>)
    : undefined;

  return {
    version: 1,
    id: raw.id,
    tenantSlug: normalizeTenantSlug(raw.tenantSlug),
    directory: raw.directory as BulkDirectoryKey,
    action: raw.action as BulkActionKey,
    selectedRowIds,
    ...(metaByRowId ? { metaByRowId } : {}),
    returnTo: raw.returnTo,
    createdAt: raw.createdAt as number,
  };
}

function validateRestore<TMeta>(
  raw: unknown,
  expectedDirectory: BulkDirectoryKey,
  expectedTenantSlug: string | null,
  nowMs: number,
  ttlMs: number,
): BulkSelectionRestore<TMeta> | null {
  if (!isPlainRecord(raw)) return null;
  if (raw.version !== 1) return null;
  if (
    typeof raw.directory !== "string" ||
    !BULK_DIRECTORIES.has(raw.directory) ||
    raw.directory !== expectedDirectory
  ) {
    return null;
  }
  if (raw.tenantSlug !== null && typeof raw.tenantSlug !== "string") {
    return null;
  }
  if (normalizeTenantSlug(raw.tenantSlug) !== normalizeTenantSlug(expectedTenantSlug)) {
    return null;
  }
  if (isExpired(raw.createdAt, nowMs, ttlMs)) return null;
  if (!Array.isArray(raw.selectedRowIds)) return null;
  if (!raw.selectedRowIds.every((item) => typeof item === "string" && item.length > 0)) {
    return null;
  }
  if (raw.metaByRowId !== undefined && !isPlainRecord(raw.metaByRowId)) return null;

  const selectedRowIds = dedupeRowIds(raw.selectedRowIds);
  const metaByRowId = raw.metaByRowId
    ? filterMetaByRowIds(selectedRowIds, raw.metaByRowId as Record<string, TMeta>)
    : undefined;

  return {
    version: 1,
    tenantSlug: normalizeTenantSlug(raw.tenantSlug),
    directory: raw.directory as BulkDirectoryKey,
    selectedRowIds,
    ...(metaByRowId ? { metaByRowId } : {}),
    createdAt: raw.createdAt as number,
  };
}

/**
 * Create a tenant-scoped bulk selection handoff and store a session fallback.
 */
export function createBulkSelectionHandoff<TMeta = unknown>(
  params: CreateBulkHandoffParams<TMeta>,
): {
  handoff: BulkSelectionHandoff<TMeta>;
  locationState: BulkHandoffLocationState<TMeta>;
} {
  const nowMs = params.nowMs ?? Date.now();
  const tenantSlug = normalizeTenantSlug(params.tenantSlug);
  const selectedRowIds = dedupeRowIds(params.selectedRowIds);
  const metaByRowId = filterMetaByRowIds(selectedRowIds, params.metaByRowId);
  const returnTo = resolveSafePath(params.returnTo, params.fallbackReturnTo);

  const handoff: BulkSelectionHandoff<TMeta> = {
    version: 1,
    id: createHandoffId(nowMs),
    tenantSlug,
    directory: params.directory,
    action: params.action,
    selectedRowIds,
    ...(metaByRowId ? { metaByRowId } : {}),
    returnTo,
    createdAt: nowMs,
  };

  safeSessionSet(bulkHandoffStorageKey(tenantSlug, params.action), JSON.stringify(handoff));
  return {
    handoff,
    locationState: { bulkHandoff: handoff },
  };
}

/**
 * Read and validate a bulk selection handoff from router state or sessionStorage.
 */
export function readBulkSelectionHandoff<TMeta = unknown>(
  action: BulkActionKey,
  tenantSlug: string | null,
  locationState?: unknown,
  options: ReadBulkOptions = {},
): BulkSelectionHandoff<TMeta> | null {
  const nowMs = options.nowMs ?? Date.now();
  const ttlMs = options.ttlMs ?? BULK_SELECTION_TTL_MS;
  const normalizedSlug = normalizeTenantSlug(tenantSlug);

  if (isPlainRecord(locationState) && locationState.bulkHandoff !== undefined) {
    return validateHandoff<TMeta>(
      locationState.bulkHandoff,
      action,
      normalizedSlug,
      nowMs,
      ttlMs,
    );
  }

  const key = bulkHandoffStorageKey(normalizedSlug, action);
  const stored = safeSessionGet(key);
  if (!stored) return null;

  try {
    const parsed: unknown = JSON.parse(stored);
    const valid = validateHandoff<TMeta>(parsed, action, normalizedSlug, nowMs, ttlMs);
    if (!valid) {
      safeSessionRemove(key);
    }
    return valid;
  } catch {
    safeSessionRemove(key);
    return null;
  }
}

/**
 * Remove any stored bulk selection handoff for the active town and action.
 */
export function clearBulkSelectionHandoff(action: BulkActionKey, tenantSlug: string | null): void {
  safeSessionRemove(bulkHandoffStorageKey(tenantSlug, action));
}

/**
 * Read and validate a one-shot directory selection restore payload.
 */
export function readBulkSelectionRestore<TMeta = unknown>(
  directory: BulkDirectoryKey,
  tenantSlug: string | null,
  locationState?: unknown,
  options: ReadBulkOptions = {},
): BulkSelectionRestore<TMeta> | null {
  const nowMs = options.nowMs ?? Date.now();
  const ttlMs = options.ttlMs ?? BULK_SELECTION_TTL_MS;
  const normalizedSlug = normalizeTenantSlug(tenantSlug);

  if (isPlainRecord(locationState) && locationState.bulkRestore !== undefined) {
    return validateRestore<TMeta>(
      locationState.bulkRestore,
      directory,
      normalizedSlug,
      nowMs,
      ttlMs,
    );
  }

  const key = bulkRestoreStorageKey(normalizedSlug, directory);
  const stored = safeSessionGet(key);
  if (!stored) return null;

  try {
    const parsed: unknown = JSON.parse(stored);
    const valid = validateRestore<TMeta>(parsed, directory, normalizedSlug, nowMs, ttlMs);
    if (!valid) {
      safeSessionRemove(key);
    }
    return valid;
  } catch {
    safeSessionRemove(key);
    return null;
  }
}

/**
 * Remove any stored directory restore payload for the active town and directory.
 */
export function clearBulkSelectionRestore(
  directory: BulkDirectoryKey,
  tenantSlug: string | null,
): void {
  safeSessionRemove(bulkRestoreStorageKey(tenantSlug, directory));
}

/**
 * Build a safe navigation target that restores row selection and metadata on Cancel.
 */
export function buildBulkRestoreNavigation<TMeta = unknown>(
  handoff: Pick<
    BulkSelectionHandoff<TMeta>,
    "tenantSlug" | "directory" | "selectedRowIds" | "metaByRowId" | "returnTo"
  >,
  fallbackReturnTo: string,
  options: { nowMs?: number } = {},
): {
  to: string;
  state: BulkRestoreLocationState<TMeta>;
} {
  const nowMs = options.nowMs ?? Date.now();
  const tenantSlug = normalizeTenantSlug(handoff.tenantSlug);
  const selectedRowIds = dedupeRowIds(handoff.selectedRowIds);
  const metaByRowId = filterMetaByRowIds(selectedRowIds, handoff.metaByRowId);
  const to = resolveSafePath(handoff.returnTo, fallbackReturnTo);

  const bulkRestore: BulkSelectionRestore<TMeta> = {
    version: 1,
    tenantSlug,
    directory: handoff.directory,
    selectedRowIds,
    ...(metaByRowId ? { metaByRowId } : {}),
    createdAt: nowMs,
  };

  safeSessionSet(bulkRestoreStorageKey(tenantSlug, handoff.directory), JSON.stringify(bulkRestore));
  return {
    to,
    state: { bulkRestore },
  };
}

export interface UseBulkDirectorySelectionResult<TMeta> {
  selectedIds: string[];
  setSelectedIds: (nextIds: readonly string[]) => void;
  clearSelection: () => void;
  hasRestoredSelection: boolean;
  rememberRows: <TRow>(
    rows: readonly TRow[],
    getRowId: (row: TRow) => string,
    extractMeta: (row: TRow) => TMeta,
  ) => void;
  getSelectedMeta: (ids?: readonly string[]) => Record<string, TMeta>;
}

/**
 * Manage cross-page directory selection, cached row metadata, and StrictMode-safe restore.
 */
export function useBulkDirectorySelection<TMeta = unknown>(
  directory: BulkDirectoryKey,
): UseBulkDirectorySelectionResult<TMeta> {
  const slug = useContextSlug();
  const location = useLocation();

  const [initialRestore] = useState<BulkSelectionRestore<TMeta> | null>(() =>
    readBulkSelectionRestore<TMeta>(directory, slug, location.state),
  );
  const [selectedIds, setSelectedIdsState] = useState<string[]>(
    () => initialRestore?.selectedRowIds ?? [],
  );

  const selectedIdsRef = useRef<string[]>(selectedIds);
  selectedIdsRef.current = selectedIds;

  const metaByRowIdRef = useRef<Map<string, TMeta> | null>(null);
  if (metaByRowIdRef.current === null) {
    const initialMap = new Map<string, TMeta>();
    if (initialRestore?.metaByRowId) {
      for (const [rowId, meta] of Object.entries(initialRestore.metaByRowId)) {
        initialMap.set(rowId, meta);
      }
    }
    metaByRowIdRef.current = initialMap;
  }

  const lastVisibleIdsRef = useRef<Set<string>>(new Set());
  const hasRestoredSelection =
    initialRestore !== null && initialRestore.selectedRowIds.length > 0;

  // Consume any one-shot sessionStorage restore after commit so StrictMode stays idempotent.
  useEffect(() => {
    if (initialRestore) {
      clearBulkSelectionRestore(directory, slug);
    }
  }, [directory, initialRestore, slug]);

  // Also handle in-place router navigations carrying a fresh bulkRestore payload.
  const lastLocationKeyRef = useRef(location.key);
  useEffect(() => {
    if (location.key === lastLocationKeyRef.current) return;
    lastLocationKeyRef.current = location.key;
    const restored = readBulkSelectionRestore<TMeta>(directory, slug, location.state);
    if (!restored) return;
    setSelectedIdsState(restored.selectedRowIds);
    if (restored.metaByRowId && metaByRowIdRef.current) {
      for (const [rowId, meta] of Object.entries(restored.metaByRowId)) {
        metaByRowIdRef.current.set(rowId, meta);
      }
    }
    clearBulkSelectionRestore(directory, slug);
  }, [directory, location.key, location.state, slug]);

  const pruneMetaCache = useCallback((activeIds: readonly string[]) => {
    const cache = metaByRowIdRef.current;
    if (!cache || cache.size <= MAX_CACHED_META_ROWS) return;
    const keep = new Set<string>(activeIds);
    for (const visibleId of lastVisibleIdsRef.current) {
      keep.add(visibleId);
    }
    for (const key of cache.keys()) {
      if (!keep.has(key)) {
        cache.delete(key);
      }
    }
  }, []);

  const setSelectedIds = useCallback(
    (nextIds: readonly string[]) => {
      const deduped = dedupeRowIds(nextIds);
      setSelectedIdsState(deduped);
      pruneMetaCache(deduped);
    },
    [pruneMetaCache],
  );

  const clearSelection = useCallback(() => {
    setSelectedIdsState([]);
    pruneMetaCache([]);
  }, [pruneMetaCache]);

  const rememberRows = useCallback(
    <TRow,>(
      rows: readonly TRow[],
      getRowId: (row: TRow) => string,
      extractMeta: (row: TRow) => TMeta,
    ) => {
      const cache = metaByRowIdRef.current;
      if (!cache) return;
      const visible = new Set<string>();
      for (const row of rows) {
        const rowId = getRowId(row);
        if (!rowId) continue;
        visible.add(rowId);
        cache.set(rowId, extractMeta(row));
      }
      lastVisibleIdsRef.current = visible;
      pruneMetaCache(selectedIdsRef.current);
    },
    [pruneMetaCache],
  );

  const getSelectedMeta = useCallback((ids?: readonly string[]): Record<string, TMeta> => {
    const cache = metaByRowIdRef.current;
    const targetIds = ids ?? selectedIdsRef.current;
    const out: Record<string, TMeta> = {};
    if (!cache) return out;
    for (const id of targetIds) {
      if (cache.has(id)) {
        out[id] = cache.get(id) as TMeta;
      }
    }
    return out;
  }, []);

  return {
    selectedIds,
    setSelectedIds,
    clearSelection,
    hasRestoredSelection,
    rememberRows,
    getSelectedMeta,
  };
}
