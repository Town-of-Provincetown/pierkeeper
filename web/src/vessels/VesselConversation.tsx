import { useCallback, useEffect, useRef, useState } from "react";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { actionItemsChanged } from "../nav/useActionItems";
import type { VesselMode } from "./photoUrl";
import { Logbook } from "../activity/Logbook";
import { POLL_MS } from "../activity/useActivityFeed";
import { VesselHistory } from "./VesselHistory";
import type { PhotoPaginationState } from "./VesselPhotos";
import { Button } from "../ui/Button";
import { VesselComposer } from "./VesselComposer";

type VesselThread = components["schemas"]["VesselThread"];
type TimelineEntry = components["schemas"]["TimelineEntry"];

/**
 * VesselConversation puts the shared composer above one combined Logbook.
 * Opening it marks the thread read and updates the bell.
 * Only staff mount the scoped activity feed. Photo mutations refresh the shared photo manager.
 */
export function VesselConversation({
  vesselId,
  mode,
  ownerUnknown = false,
  disabledReason,
  onOpenPhoto,
  onOpenArchivedPhotos,
  refreshKey = 0,
  photos = [],
  photoPagination,
  onPhotosChanged,
  onHistoryRefreshed,
}: {
  vesselId: string;
  mode: VesselMode;
  ownerUnknown?: boolean;
  disabledReason?: string;
  onOpenPhoto?: (photoId: string, invoker: HTMLElement) => void;
  onOpenArchivedPhotos?: (invoker: HTMLElement) => void;
  refreshKey?: number;
  photos?: components["schemas"]["VesselPhoto"][];
  photoPagination?: PhotoPaginationState;
  onPhotosChanged: () => void;
  onHistoryRefreshed?: () => void;
}) {
  const asAdmin = mode === "admin";
  const [thread, setThread] = useState<VesselThread | null>(null);
  const [entries, setEntries] = useState<TimelineEntry[] | null>(null);
  const markedRead = useRef(false);
  const loadVersion = useRef(0);
  const [loadError, setLoadError] = useState(false);
  const [feedRevision, setFeedRevision] = useState(0);
  const historyRefreshed = useRef(onHistoryRefreshed);
  historyRefreshed.current = onHistoryRefreshed;

  const load = useCallback(async () => {
    const version = ++loadVersion.current;
    const path = { params: { path: { id: vesselId } } };
    try {
      const [t, tl] = await Promise.all(
        asAdmin
          ? [api.GET("/admin/vessels/{id}/messages", path), api.GET("/admin/vessels/{id}/timeline", path)]
          : [api.GET("/vessels/{id}/messages", path), api.GET("/vessels/{id}/timeline", path)],
      );
      if (version !== loadVersion.current) return false;
      if (!t.response.ok || !tl.response.ok || !t.data || !tl.data) { setLoadError(true); return false; }
      setThread(t.data);
      setEntries(tl.data);
      setLoadError(false);
      return true;
    } catch { if (version === loadVersion.current) setLoadError(true); return false; }
  }, [asAdmin, vesselId]);

  const markRead = useCallback(async () => {
    const path = { params: { path: { id: vesselId } } };
    try {
      if (asAdmin) await api.POST("/admin/vessels/{id}/messages/read", path);
      else await api.POST("/vessels/{id}/messages/read", path);
    } catch {
      // The next visible poll retries the read marker.
    } finally {
      actionItemsChanged();
    }
  }, [asAdmin, vesselId]);

  useEffect(() => {
    markedRead.current = false;
    void load().then((loaded) => {
      if (!loaded) return;
      if (markedRead.current) return;
      markedRead.current = true;
      void markRead();
    });
    return () => { ++loadVersion.current; };
  }, [load, markRead, refreshKey]);

  useEffect(() => {
    let stopped = false;
    let timer: ReturnType<typeof setTimeout>;
    const tick = async () => {
      if (document.visibilityState !== "hidden") {
        const loaded = await load();
        if (loaded) {
          void markRead();
          historyRefreshed.current?.();
        }
      }
      if (!stopped) timer = setTimeout(tick, POLL_MS);
    };
    timer = setTimeout(tick, POLL_MS);
    return () => { stopped = true; clearTimeout(timer); };
  }, [load, markRead]);

  const composer = <div className="mb-4 space-y-3">
      {loadError && <div className="space-y-2"><p className="text-sm text-red-700">The vessel history could not be loaded.</p><Button variant="secondary" size="sm" onClick={() => void load()}>Retry history</Button></div>}
      {entries === null && !loadError && <p className="text-sm text-slate-500">Loading history…</p>}
      {(disabledReason || ownerUnknown) && <p className="text-sm text-slate-500">{disabledReason || "The owner is unknown. You cannot send owner messages."}</p>}
      {thread && !ownerUnknown && !disabledReason && (
        <VesselComposer
          thread={thread}
          mode={mode}
          vesselId={vesselId}
          onPhotosUploaded={onPhotosChanged}
          onSent={() => {
            void load().then(() => void markRead());
            setFeedRevision((n) => n + 1);
            onPhotosChanged();
          }}
        />
      )}
    </div>;
  if (asAdmin) return <Logbook scope={{ kind: "vessel", id: vesselId }} before={composer} refreshKey={refreshKey + feedRevision} showCategories={false} showPeople={false}
    renderItems={(items, filters) => <VesselHistory entries={entries ?? []} photos={photos} activities={items} filters={filters} mode={mode} vesselId={vesselId} ownerMemberId={thread?.ownerMemberId} photoPagination={photoPagination} onOpenPhoto={onOpenPhoto} onOpenArchivedPhotos={onOpenArchivedPhotos} />} />;
  return <section aria-label="Logbook" className="space-y-4">
    <h2 className="text-lg font-semibold text-slate-800">Logbook</h2>
    {composer}
    <VesselHistory entries={entries ?? []} photos={photos} mode={mode} vesselId={vesselId} photoPagination={photoPagination} onOpenPhoto={onOpenPhoto} onOpenArchivedPhotos={onOpenArchivedPhotos} />
  </section>;
}
