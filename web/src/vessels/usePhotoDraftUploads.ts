import { useCallback, useEffect, useRef, useState } from "react";
import { VESSEL_PHOTO_BATCH_MAX } from "./uploadPhoto";
import type { VesselMode } from "./photoUrl";
import { discardPhotoDraft, uploadPhotoDraft, type UploadBytes } from "./uploadPhotoDraft";

export type PhotoUploadState = "queued" | "uploading" | "processing" | "ready" | "error" | "cancelled";
export type PhotoDraftItem = { id: string; draftId: string; file: File; preview: string; state: PhotoUploadState; generation: number; retry: boolean; progress?: UploadBytes; error?: string; expired?: boolean };
type Ticket = { controller: AbortController; generation: number };
const CONCURRENCY = 2;

export function usePhotoDraftUploads(mode: VesselMode, vesselId: string, enabled: boolean) {
  const [items, setItems] = useState<PhotoDraftItem[]>([]);
  const current = useRef<PhotoDraftItem[]>([]);
  const alive = useRef(true);
  const allowed = useRef(enabled);
  allowed.current = enabled;
  const locked = useRef(false);
  const protectedIds = useRef(new Set<string>());
  const sendTicket = useRef<symbol | null>(null);
  const active = useRef(new Map<string, Ticket>());
  const pumpRef = useRef<() => void>(() => {});

  const update = useCallback((next: PhotoDraftItem[]) => {
    current.current = next;
    if (alive.current) setItems(next);
  }, []);
  const change = useCallback((id: string, patch: Partial<PhotoDraftItem>) => update(current.current.map((item) => item.id === id ? { ...item, ...patch } : item)), [update]);

  const pump = useCallback(() => {
    if (!alive.current || !allowed.current || locked.current) return;
    while (active.current.size < CONCURRENCY) {
      const item = current.current.find((entry) => entry.state === "queued" && !active.current.has(entry.id));
      if (!item) break;
      const ticket = { controller: new AbortController(), generation: item.generation + 1 };
      active.current.set(item.id, ticket);
      change(item.id, { state: "uploading", generation: ticket.generation, progress: undefined, error: undefined });
      const valid = () => alive.current && active.current.get(item.id) === ticket && current.current.some((entry) => entry.id === item.id && entry.generation === ticket.generation);
      void uploadPhotoDraft(mode, vesselId, item.draftId, item.file, {
        signal: ticket.controller.signal, retry: item.retry,
        onProgress: (progress) => { if (valid()) change(item.id, { progress }); },
        onProcessing: () => {
          if (!valid()) return;
          const bytes = current.current.find((entry) => entry.id === item.id)?.progress;
          change(item.id, { state: "processing", progress: bytes ? { loaded: bytes.total, total: bytes.total } : undefined });
        },
      }).then((result) => {
        if (!valid()) { if (result.ok) void discardPhotoDraft(mode, vesselId, item.draftId); return; }
        if (result.ok) change(item.id, { state: "ready", error: undefined, expired: false });
        else change(item.id, { state: result.aborted ? "cancelled" : "error", error: result.aborted ? undefined : result.message, expired: result.expired });
      }).catch(() => {
        if (valid()) change(item.id, { state: "error", error: "The upload stopped. Retry this photo." });
      }).finally(() => {
        if (active.current.get(item.id) === ticket) active.current.delete(item.id);
        pumpRef.current();
      });
    }
  }, [mode, vesselId, change]);
  pumpRef.current = pump;
  useEffect(() => { pump(); }, [items, enabled, pump]);

  useEffect(() => {
    alive.current = true;
    locked.current = false;
    protectedIds.current.clear();
    sendTicket.current = null;
    // No reset of the list here. A photo can be added before this effect first runs (a drop right
    // after the composer appears), and a reset would remove it. The cleanup below empties the list.
    return () => {
      alive.current = false;
      setItems([]); // a new vessel or mode starts with an empty list
      const previous = current.current;
      current.current = [];
      for (const ticket of active.current.values()) ticket.controller.abort();
      active.current.clear();
      sendTicket.current = null;
      for (const item of previous) {
        URL.revokeObjectURL(item.preview);
        if (!protectedIds.current.has(item.draftId)) void discardPhotoDraft(mode, vesselId, item.draftId);
      }
    };
  }, [mode, vesselId, update]);

  useEffect(() => {
    if (enabled || locked.current || current.current.length === 0) return;
    const previous = current.current;
    update(previous.map((item) => ({ ...item, state: "cancelled", generation: item.generation + 1 })));
    for (const ticket of active.current.values()) ticket.controller.abort();
    for (const item of previous) void discardPhotoDraft(mode, vesselId, item.draftId);
  }, [enabled, mode, vesselId, update]);

  function add(files: File[]): string | null {
    if (!allowed.current || locked.current) return "Wait until sending finishes before adding more photos.";
    if (current.current.length + files.length > VESSEL_PHOTO_BATCH_MAX) return `Attach at most ${VESSEL_PHOTO_BATCH_MAX} photos to one message.`;
    const added: PhotoDraftItem[] = [];
    try {
      for (const file of files) {
        const id = crypto.randomUUID();
        added.push({ id, draftId: id, file, preview: URL.createObjectURL(file), state: "queued", generation: 0, retry: false });
      }
    } catch {
      for (const item of added) URL.revokeObjectURL(item.preview);
      return "The photo previews could not be created. Choose the photos again.";
    }
    update([...current.current, ...added]);
    return null;
  }
  function cancel(id: string) {
    if (locked.current) return;
    const item = current.current.find((entry) => entry.id === id);
    if (!item || item.state === "ready") return;
    change(id, { state: "cancelled", generation: item.generation + 1, error: undefined });
    active.current.get(id)?.controller.abort();
    void discardPhotoDraft(mode, vesselId, item.draftId);
  }
  function remove(id: string) {
    if (locked.current) return;
    const item = current.current.find((entry) => entry.id === id);
    if (!item) return;
    update(current.current.filter((entry) => entry.id !== id));
    active.current.get(id)?.controller.abort();
    URL.revokeObjectURL(item.preview);
    void discardPhotoDraft(mode, vesselId, item.draftId);
  }
  function retry(id: string) {
    if (!allowed.current || locked.current) return;
    const item = current.current.find((entry) => entry.id === id);
    if (!item || (item.state !== "error" && item.state !== "cancelled")) return;
    const replace = item.state === "cancelled" || item.expired;
    change(id, { draftId: replace ? crypto.randomUUID() : item.draftId, state: "queued", generation: item.generation + 1, error: undefined, progress: undefined, retry: !replace, expired: false });
  }
  function beginSend(): { ids: string[]; token: symbol } | null {
    if (!allowed.current || locked.current || current.current.some((item) => item.state !== "ready")) return null;
    locked.current = true;
    const ids = current.current.map((item) => item.draftId);
    protectedIds.current = new Set(ids);
    const token = Symbol("send");
    sendTicket.current = token;
    return { ids, token };
  }
  function finishSend(token: symbol, success: boolean) {
    if (sendTicket.current !== token) return;
    sendTicket.current = null;
    locked.current = false;
    protectedIds.current.clear();
    if (success) {
      for (const item of current.current) URL.revokeObjectURL(item.preview);
      update([]);
    }
  }
  const pending = items.filter((item) => ["queued", "uploading", "processing"].includes(item.state)).length;
  const failed = items.some((item) => item.state === "error" || item.state === "cancelled");
  return { items, add, cancel, remove, retry, beginSend, finishSend, waiting: pending > 0 || failed,
    status: pending ? `Wait for ${pending} ${pending === 1 ? "photo" : "photos"} to finish uploading.` : failed ? "Retry failed or cancelled photos, or remove them before sending." : items.length ? "Photos are ready. Send the message to share them." : "" };
}
