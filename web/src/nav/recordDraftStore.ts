import {
  createContext,
  createElement,
  useCallback,
  useContext,
  useRef,
  useSyncExternalStore,
  type ReactNode,
} from "react";
import type { MooringInspectionResult } from "../moorings/InspectionForm";
import { useContextSlug } from "../tenant/context";

export interface PlacementDraft {
  active: boolean;
  kind: "mooring" | "application";
  recordId: string;
  label: string;
  point: { lng: number; lat: number } | null;
  radiusM: number | null;
  excludeMooringId?: string | null;
  vesselLoaFt?: number | null;
  valid: boolean | null;
  validating: boolean;
  reasons: string[];
  message: string | null;
  submitError: string | null;
  submitting: boolean;
}

export interface MooringFieldsDraft {
  editing: boolean;
  values: Record<string, unknown>;
  touchedBooleans?: string[];
  dirty: boolean;
}

export interface InspectionDraft {
  open: boolean;
  mode: "create" | "correct";
  initialInspectionId?: string;
  inspectedAt: string;
  inspectorName: string;
  result: MooringInspectionResult;
  notes: string;
  reportDocumentId: string;
}

export interface AdminReviewDraft {
  permit: string;
  specialConditions: string;
  hmValues: Record<string, unknown>;
  proposed: { lng: number; lat: number } | null;
  validity: { valid: boolean; reasons: string[] } | null;
}

export interface RecordDraft {
  placement?: PlacementDraft | null;
  mooringFields?: MooringFieldsDraft;
  inspection?: InspectionDraft;
  adminReview?: AdminReviewDraft;
  committedRevision?: number;
  committedGeom?: GeoJSON.Point;
}

export function scopeRecordDraftKey(townSlug: string | null | undefined, recordKey: string): string {
  const scope = townSlug?.trim() || "root";
  return `${scope}:${recordKey}`;
}

export interface RecordDraftStore {
  subscribe: (listener: () => void) => () => void;
  getSnapshot: () => Map<string, RecordDraft>;
  getDraft: (townSlug: string | null | undefined, recordKey: string) => RecordDraft | undefined;
  setDraft: (
    townSlug: string | null | undefined,
    recordKey: string,
    updater: RecordDraft | undefined | ((prev: RecordDraft | undefined) => RecordDraft | undefined),
  ) => void;
  setPlacementDraft: (
    townSlug: string | null | undefined,
    recordKey: string,
    next: PlacementDraft | null | ((prev: PlacementDraft | null | undefined) => PlacementDraft | null),
  ) => void;
  clearDraft: (townSlug: string | null | undefined, recordKey: string) => void;
  recordCommitted: (
    townSlug: string | null | undefined,
    recordKey: string,
    update?: { geom?: GeoJSON.Point },
  ) => void;
  reset: () => void;
}

export function createRecordDraftStore(): RecordDraftStore {
  let drafts = new Map<string, RecordDraft>();
  const listeners = new Set<() => void>();

  const emit = () => {
    for (const listener of listeners) listener();
  };

  const subscribe = (listener: () => void) => {
    listeners.add(listener);
    return () => {
      listeners.delete(listener);
    };
  };

  const getSnapshot = () => drafts;

  const getDraft = (townSlug: string | null | undefined, recordKey: string) =>
    drafts.get(scopeRecordDraftKey(townSlug, recordKey));

  const setDraft: RecordDraftStore["setDraft"] = (townSlug, recordKey, updater) => {
    const key = scopeRecordDraftKey(townSlug, recordKey);
    const prev = drafts.get(key);
    const next = typeof updater === "function" ? updater(prev) : updater;
    if (next === prev) return;
    const updated = new Map(drafts);
    if (!next) {
      updated.delete(key);
    } else {
      updated.set(key, next);
    }
    drafts = updated;
    emit();
  };

  const setPlacementDraft: RecordDraftStore["setPlacementDraft"] = (townSlug, recordKey, next) => {
    setDraft(townSlug, recordKey, (prev) => {
      const resolved = typeof next === "function" ? next(prev?.placement) : next;
      if (!resolved) {
        if (!prev?.placement) return prev;
        const { placement: _removed, ...rest } = prev;
        return Object.keys(rest).length > 0 ? rest : undefined;
      }
      return {
        ...prev,
        placement: resolved,
      };
    });
  };

  const clearDraft: RecordDraftStore["clearDraft"] = (townSlug, recordKey) => {
    setDraft(townSlug, recordKey, undefined);
  };

  const recordCommitted: RecordDraftStore["recordCommitted"] = (townSlug, recordKey, update) => {
    setDraft(townSlug, recordKey, (prev) => ({
      ...prev,
      placement: null,
      committedRevision: (prev?.committedRevision ?? 0) + 1,
      committedGeom: update?.geom ?? prev?.committedGeom,
    }));
  };

  const reset = () => {
    if (drafts.size === 0) return;
    drafts = new Map();
    emit();
  };

  return {
    subscribe,
    getSnapshot,
    getDraft,
    setDraft,
    setPlacementDraft,
    clearDraft,
    recordCommitted,
    reset,
  };
}

const RecordDraftStoreCtx = createContext<RecordDraftStore | null>(null);
const EMPTY_MAP = new Map<string, RecordDraft>();
const NOOP_SUBSCRIBE = () => () => {};
const EMPTY_SNAPSHOT = () => EMPTY_MAP;

/**
 * Mount above <BrowserRouter> inside ContextShell so unsaved record drafts stay alive
 * across Console position shifts and remain strictly isolated by townSlug and record key.
 */
export function RecordDraftProvider({ children }: { children: ReactNode }) {
  const storeRef = useRef<RecordDraftStore | null>(null);
  if (!storeRef.current) {
    storeRef.current = createRecordDraftStore();
  }
  return createElement(
    RecordDraftStoreCtx.Provider,
    { value: storeRef.current },
    children,
  );
}

export function useOptionalRecordDraftStore(): RecordDraftStore | null {
  return useContext(RecordDraftStoreCtx);
}

export function useRecordDraftStore(): RecordDraftStore {
  const store = useContext(RecordDraftStoreCtx);
  if (!store) {
    throw new Error("useRecordDraftStore must run inside RecordDraftProvider.");
  }
  return store;
}

export function useRecordDraft(recordKey: string | null) {
  const store = useContext(RecordDraftStoreCtx);
  const townSlug = useContextSlug();

  const subscribe = store ? store.subscribe : NOOP_SUBSCRIBE;
  const getSnapshot = store ? store.getSnapshot : EMPTY_SNAPSHOT;
  const snapshot = useSyncExternalStore(subscribe, getSnapshot, getSnapshot);

  const scopedKey = recordKey ? scopeRecordDraftKey(townSlug, recordKey) : null;
  const draft = scopedKey ? snapshot.get(scopedKey) : undefined;

  const setDraft = useCallback(
    (updater: RecordDraft | undefined | ((prev: RecordDraft | undefined) => RecordDraft | undefined)) => {
      if (!store || !recordKey) return;
      store.setDraft(townSlug, recordKey, updater);
    },
    [recordKey, store, townSlug],
  );

  const setPlacementDraft = useCallback(
    (next: PlacementDraft | null | ((prev: PlacementDraft | null | undefined) => PlacementDraft | null)) => {
      if (!store || !recordKey) return;
      store.setPlacementDraft(townSlug, recordKey, next);
    },
    [recordKey, store, townSlug],
  );

  const setFieldDraft = useCallback(
    (patch: Partial<RecordDraft>) => {
      if (!store || !recordKey) return;
      store.setDraft(townSlug, recordKey, (prev) => ({
        ...prev,
        ...patch,
      }));
    },
    [recordKey, store, townSlug],
  );

  const clearDraft = useCallback(() => {
    if (!store || !recordKey) return;
    store.clearDraft(townSlug, recordKey);
  }, [recordKey, store, townSlug]);

  const recordCommitted = useCallback(
    (update?: { geom?: GeoJSON.Point }) => {
      if (!store || !recordKey) return;
      store.recordCommitted(townSlug, recordKey, update);
    },
    [recordKey, store, townSlug],
  );

  return {
    townSlug,
    draft,
    setDraft,
    setPlacementDraft,
    setFieldDraft,
    clearDraft,
    recordCommitted,
  };
}
