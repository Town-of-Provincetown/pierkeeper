import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { serverMessage } from "../lib/apiCall";

export type TableDensity = "comfortable" | "compact";

export interface TableColumnPreferences {
  order: string[];
  hidden: string[];
}

export type TableSavedViewPreference = components["schemas"]["TableSavedView"];

export interface TablePreferencePayload {
  schemaVersion: number;
  columns: TableColumnPreferences;
  density: TableDensity;
  activeView?: string;
  savedViews?: TableSavedViewPreference[];
}

export type TablePreferenceRecord = components["schemas"]["TablePreferenceRecord"];

export interface ColumnPreferenceDescriptor {
  key: string;
  locked: boolean;
  defaultVisible: boolean;
}

const STORAGE_PREFIX = "pierkeeper.table";

export function densityStorageKey(storageKey: string): string {
  return `${STORAGE_PREFIX}.${storageKey}.density`;
}

export function columnsStorageKey(storageKey: string): string {
  return `${STORAGE_PREFIX}.${storageKey}.columns`;
}

export function readDensityPreference(
  storageKey: string | undefined,
  fallback: TableDensity = "comfortable",
): TableDensity {
  if (!storageKey || typeof window === "undefined") return fallback;
  try {
    const raw = window.localStorage.getItem(densityStorageKey(storageKey));
    if (raw === "compact" || raw === "comfortable") return raw;
  } catch {
    // Ignore storage access errors and keep fallback density.
  }
  return fallback;
}

export function writeDensityPreference(storageKey: string | undefined, density: TableDensity): void {
  if (!storageKey || typeof window === "undefined") return;
  try {
    window.localStorage.setItem(densityStorageKey(storageKey), density);
  } catch {
    // Ignore storage access errors so density toggles keep working in memory.
  }
}

export function buildDefaultColumnPreferences(
  columns: readonly ColumnPreferenceDescriptor[],
): TableColumnPreferences {
  return {
    order: columns.map((c) => c.key),
    hidden: columns.filter((c) => !c.locked && !c.defaultVisible).map((c) => c.key),
  };
}

/**
 * Reconcile saved column order and hidden keys with the table's current column definitions.
 * Locked columns stay visible and pinned before movable columns when locked at the front.
 */
export function resolveColumnPreferences(
  columns: readonly ColumnPreferenceDescriptor[],
  saved: TableColumnPreferences | null | undefined,
): TableColumnPreferences {
  const defaults = buildDefaultColumnPreferences(columns);
  if (!saved) return defaults;

  const byKey = new Map(columns.map((c) => [c.key, c]));
  const lockedKeys = columns.filter((c) => c.locked).map((c) => c.key);
  const lockedSet = new Set(lockedKeys);

  const seen = new Set<string>();
  const unlockedOrder: string[] = [];

  for (const key of Array.isArray(saved.order) ? saved.order : []) {
    if (seen.has(key) || !byKey.has(key) || lockedSet.has(key)) continue;
    seen.add(key);
    unlockedOrder.push(key);
  }

  for (const col of columns) {
    if (seen.has(col.key) || col.locked) continue;
    seen.add(col.key);
    unlockedOrder.push(col.key);
  }

  const savedHidden = new Set(Array.isArray(saved.hidden) ? saved.hidden : []);
  const hidden = unlockedOrder.filter((key) => savedHidden.has(key));

  return {
    order: [...lockedKeys, ...unlockedOrder],
    hidden,
  };
}

export function readColumnPreferences(
  storageKey: string | undefined,
  columns: readonly ColumnPreferenceDescriptor[],
): TableColumnPreferences {
  if (!storageKey || typeof window === "undefined") {
    return buildDefaultColumnPreferences(columns);
  }
  try {
    const raw = window.localStorage.getItem(columnsStorageKey(storageKey));
    if (!raw) return buildDefaultColumnPreferences(columns);
    const parsed = JSON.parse(raw) as Partial<TableColumnPreferences> | null;
    if (!parsed || typeof parsed !== "object") {
      return buildDefaultColumnPreferences(columns);
    }
    return resolveColumnPreferences(columns, {
      order: Array.isArray(parsed.order) ? parsed.order : [],
      hidden: Array.isArray(parsed.hidden) ? parsed.hidden : [],
    });
  } catch {
    return buildDefaultColumnPreferences(columns);
  }
}

export function writeColumnPreferences(
  storageKey: string | undefined,
  prefs: TableColumnPreferences,
): void {
  if (!storageKey || typeof window === "undefined") return;
  window.localStorage.setItem(columnsStorageKey(storageKey), JSON.stringify(prefs));
}

export function clearColumnPreferences(storageKey: string | undefined): void {
  if (!storageKey || typeof window === "undefined") return;
  try {
    window.localStorage.removeItem(columnsStorageKey(storageKey));
  } catch {
    // Ignore storage access errors so column reset keeps working in memory.
  }
}

export async function readServerTablePreferences(): Promise<TablePreferenceRecord[]> {
  const res = await api.GET("/admin/table-preferences");
  if (!res.response.ok || !res.data) {
    throw new Error(serverMessage(res.error) ?? "Could not load table preferences.");
  }
  return (res.data.items ?? []).filter((item) => item.schemaVersion === 1);
}

export async function saveServerTablePreference(
  listKey: string,
  payload: TablePreferencePayload,
): Promise<TablePreferenceRecord> {
  const res = await api.PUT("/admin/table-preferences/{listKey}", {
    params: { path: { listKey } },
    body: payload,
  });
  if (!res.response.ok || !res.data) {
    throw new Error(serverMessage(res.error) ?? "Could not save table preferences.");
  }
  return res.data;
}

export async function resetServerTablePreference(listKey: string): Promise<void> {
  const res = await api.DELETE("/admin/table-preferences/{listKey}", {
    params: { path: { listKey } },
  });
  if (!res.response.ok) {
    throw new Error(serverMessage(res.error) ?? "Could not reset table preferences.");
  }
}

export function moveColumnOrder(
  order: readonly string[],
  lockedCount: number,
  fromIndex: number,
  toIndex: number,
): string[] {
  if (
    fromIndex < lockedCount ||
    toIndex < lockedCount ||
    fromIndex >= order.length ||
    toIndex >= order.length ||
    fromIndex === toIndex
  ) {
    return [...order];
  }
  const next = [...order];
  const [moved] = next.splice(fromIndex, 1);
  next.splice(toIndex, 0, moved);
  return next;
}
