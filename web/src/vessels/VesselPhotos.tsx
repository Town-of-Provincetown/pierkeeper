import { useCallback, useEffect, useImperativeHandle, useRef, useState, type Ref } from "react";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { apiCall, serverMessage } from "../lib/apiCall";
import { formatDay } from "../lib/format";
import { useAutosave } from "../lib/useAutosave";
import { Button } from "../ui/Button";
import { Dialog } from "../ui/Dialog";
import { SaveStatus } from "../ui/SaveStatus";
import { vesselPhotoUrl, type VesselMode } from "./photoUrl";
import { BATCH_MAX, VESSEL_PHOTO_BATCH_MAX, commitAdminVesselPhotoDrafts, uploadAdminVesselPhotos, uploadVesselPhoto } from "./uploadPhoto";
import { discardPhotoDraft, uploadPhotoDraft } from "./uploadPhotoDraft";
import { VesselPhotoViewer } from "./VesselPhotoViewer";
import { PhotoUploadList, UploadProgress, type PhotoUploadItem } from "../ui/PhotoUploadList";
import { usePhotoPreviews } from "../ui/usePhotoPreviews";
import type { UploadBytes } from "../lib/uploadForm";
import { PhotoDropzone } from "../ui/PhotoDropzone";

type VesselPhoto = components["schemas"]["VesselPhoto"];

export type VesselPhotoController = {
  openPhoto: (photoId: string, invoker: HTMLElement) => Promise<void>;
  openUpload: (invoker: HTMLElement, profilePhoto?: boolean) => void;
  refresh: () => Promise<void>;
};

/** Who added a photo, in the viewer's words. */
export function photoSourceLine(p: VesselPhoto, mode: VesselMode): string {
  if (p.source === "owner") return mode === "admin" ? "Added by the owner" : "";
  if (mode === "admin") {
    const who = p.uploadedByName ? ` · ${p.uploadedByName}` : "";
    return (p.sharedWithOwner ? "Shared with the owner" : "Not shared with the owner") + who;
  }
  return `Added by the ${p.municipalityName ?? "municipality"} harbormaster`;
}

/** Whether the viewer may caption or delete a photo: the owner their own, the staff theirs. */
function canEdit(p: VesselPhoto, mode: VesselMode): boolean {
  return mode === "admin" ? p.source === "harbormaster" : p.source === "owner";
}

/**
 * VesselPhotos manages the photos of a vessel in both areas. The owner adds photos, captions
 * and deletes their own, and picks the profile photo. The harbormaster adds photos, shared
 * with the owner or not, and manages only the municipality's own. Every change reloads the
 * list and tells the page, so the header and Logbook follow. The gallery is optional.
 */
export function VesselPhotos({
  vesselId,
  mode,
  ownerUnknown = false,
  controllerRef,
  onPhotosLoaded,
  showGallery = true,
  returnFocusRef,
  onChanged,
}: {
  vesselId: string;
  mode: VesselMode;
  ownerUnknown?: boolean;
  controllerRef?: Ref<VesselPhotoController>;
  onPhotosLoaded?: (photos: VesselPhoto[]) => void;
  showGallery?: boolean;
  returnFocusRef?: { current: HTMLButtonElement | null };
  onChanged: () => void;
}) {
  const flash = useFlash();
  const [photos, setPhotos] = useState<VesselPhoto[] | null>(null);
  const [photoLoadError, setPhotoLoadError] = useState(false);
  const [open, setOpen] = useState<VesselPhoto | null>(null);
  const [uploadOpen, setUploadOpen] = useState(false);
  const [files, setFiles] = useState<File[]>([]);
  const previews = usePhotoPreviews(files);
  const [fileStates, setFileStates] = useState(new Map<File, Partial<PhotoUploadItem>>());
  useEffect(() => {
    setFileStates((previous) => {
      if ([...previous.keys()].every((file) => files.includes(file))) return previous;
      return new Map([...previous].filter(([file]) => files.includes(file)));
    });
  }, [files]);
  const [batchProgress, setBatchProgress] = useState<{ bytes?: UploadBytes } | null>(null);
  function markFiles(targets: File[], patch: Partial<PhotoUploadItem>) {
    setFileStates((previous) => { const next = new Map(previous); for (const file of targets) next.set(file, { ...next.get(file), ...patch }); return next; });
  }
  const [profilePhoto, setProfilePhoto] = useState(false);
  const firstUploaded = useRef<string | null>(null);
  const [caption, setCaption] = useState("");
  const [shared, setShared] = useState(!ownerUnknown);
  const [uploading, setUploading] = useState<{ done: number; total: number } | null>(null);
  const [uploadError, setUploadError] = useState<string | null>(null);
  const [editCaption, setEditCaption] = useState("");
  const editCaptionRef = useRef("");
  const openRef = useRef<VesselPhoto | null>(null);
  const captionTargetRef = useRef<VesselPhoto | null>(null);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const invoker = useRef<HTMLElement | null>(null);
  const loadVersion = useRef(0);
  const dialogVersion = useRef(0);
  const mounted = useRef(true);
  const draftsRef = useRef(new Map<File, { draftId: string; ready: boolean; retry: boolean; expired?: boolean }>());
  const uploadAbortRef = useRef<AbortController | null>(null);

  const discardStagedDrafts = useCallback((targets?: File[]) => {
    if (mode !== "admin") {
      draftsRef.current.clear();
      return;
    }
    const list = targets ?? [...draftsRef.current.keys()];
    for (const file of list) {
      const entry = draftsRef.current.get(file);
      if (entry) {
        draftsRef.current.delete(file);
        void discardPhotoDraft("admin", vesselId, entry.draftId, "gallery");
      }
    }
  }, [mode, vesselId]);

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      uploadAbortRef.current?.abort();
      discardStagedDrafts();
    };
  }, [discardStagedDrafts]);

  const load = useCallback(async () => {
    const version = ++loadVersion.current;
    try {
      const res =
        mode === "admin"
          ? await api.GET("/admin/vessels/{id}/photos", { params: { path: { id: vesselId } } })
          : await api.GET("/vessels/{id}/photos", { params: { path: { id: vesselId } } });
      if (version !== loadVersion.current) return [];
      if (!res.response.ok || !res.data) { setPhotoLoadError(true); return []; }
      const list = res.data;
      setPhotoLoadError(false);
      setPhotos(list);
      onPhotosLoaded?.(list);
      setOpen((o) => {
        const next = o ? list.find((p) => p.id === o.id) ?? null : null;
        openRef.current = next;
        if (next) captionTargetRef.current = next;
        return next;
      });
      return list;
    } catch { if (version === loadVersion.current) setPhotoLoadError(true); return []; }
  }, [mode, vesselId]);

  const changed = useCallback(async () => {
    await load();
    onChanged();
  }, [load, onChanged]);

  const saveCaption = useCallback(async () => {
    const target = openRef.current ?? captionTargetRef.current;
    if (!target) return { ok: true };
    const body = { caption: editCaptionRef.current };
    const res =
      mode === "admin"
        ? await api.PATCH("/admin/vessels/{id}/photos/{photoId}", {
            params: { path: { id: vesselId, photoId: target.id } },
            body,
          })
        : await api.PATCH("/vessels/{id}/photos/{photoId}", {
            params: { path: { id: vesselId, photoId: target.id } },
            body,
          });
    if (!res.response.ok) {
      return { ok: false, error: serverMessage(res.error) ?? "Could not save caption." };
    }
    void changed();
    return { ok: true };
  }, [changed, mode, vesselId]);

  const captionAutosave = useAutosave({
    save: saveCaption,
    enabled: Boolean(open && canEdit(open, mode)),
  });
  const { reset: resetCaptionAutosave } = captionAutosave;

  function closeViewer() {
    if (captionAutosave.status === "pending") {
      // Save synchronously before clearing open state so an in-flight request still queues this draft.
      void captionAutosave.saveNow();
    }
    ++dialogVersion.current;
    openRef.current = null;
    setOpen(null);
    if (invoker.current?.isConnected) invoker.current.focus();
    else returnFocusRef?.current?.focus();
  }

  useEffect(() => {
    openRef.current = null;
    captionTargetRef.current = null;
    setOpen(null);
    editCaptionRef.current = "";
    setEditCaption("");
    resetCaptionAutosave();
    void load();
    return () => { ++loadVersion.current; ++dialogVersion.current; };
  }, [load, resetCaptionAutosave]);

  const previousOpen = useRef<string | null>(null);
  useEffect(() => {
    if (previousOpen.current && !open) {
      if (invoker.current?.isConnected) invoker.current.focus();
      else returnFocusRef?.current?.focus();
    }
    previousOpen.current = open?.id ?? null;
  }, [open, returnFocusRef]);

  function closeUpload() {
    if (uploading) return;
    discardStagedDrafts();
    setUploadOpen(false);
    setFiles([]);
    setCaption("");
    setUploadError(null);
  }

  async function upload() {
    if (!files.length || uploading) return;
    setUploadError(null);
    const useDraftCommit = mode === "admin" && (files.length > BATCH_MAX || files.some((file) => draftsRef.current.has(file)));
    if (!useDraftCommit) {
      markFiles(files, { state: "queued", progress: undefined });
    }
    setUploading({ done: 0, total: files.length });
    let added = false;
    let complete = false;
    try {
      if (useDraftCommit) {
        const CONCURRENCY = 2;
        for (const file of files) {
          const existing = draftsRef.current.get(file);
          if (!existing || existing.expired) {
            draftsRef.current.set(file, { draftId: crypto.randomUUID(), ready: false, retry: false });
          }
        }
        const initialReady = files.filter((file) => draftsRef.current.get(file)?.ready).length;
        setUploading({ done: initialReady, total: files.length });
        for (const file of files) {
          const entry = draftsRef.current.get(file)!;
          markFiles([file], entry.ready ? { state: "ready", error: undefined } : { state: "queued", progress: undefined, error: undefined });
        }
        const pending = files.filter((file) => !draftsRef.current.get(file)?.ready);
        const controller = new AbortController();
        uploadAbortRef.current = controller;
        let cursor = 0;
        let completed = initialReady;
        let firstError: string | null = null;
        const worker = async () => {
          while (cursor < pending.length) {
            if (controller.signal.aborted) return;
            const file = pending[cursor++];
            const entry = draftsRef.current.get(file)!;
            if (mounted.current) markFiles([file], { state: "uploading", progress: undefined, error: undefined });
            const res = await uploadPhotoDraft("admin", vesselId, entry.draftId, file, {
              signal: controller.signal,
              retry: entry.retry,
              purpose: "gallery",
              onProgress: (progress) => { if (mounted.current) markFiles([file], { progress }); },
              onProcessing: () => { if (mounted.current) markFiles([file], { state: "processing" }); },
            });
            if (controller.signal.aborted || !mounted.current) return;
            if (res.ok) {
              entry.ready = true;
              entry.retry = false;
              entry.expired = false;
              completed++;
              markFiles([file], { state: "ready", error: undefined });
            } else {
              entry.ready = false;
              entry.retry = !res.expired;
              entry.expired = Boolean(res.expired);
              if (res.expired) {
                entry.draftId = crypto.randomUUID();
                entry.retry = false;
              }
              firstError ??= res.message;
              markFiles([file], { state: "error", error: res.message });
            }
            setUploading({ done: completed, total: files.length });
          }
        };
        await Promise.all(Array.from({ length: Math.min(CONCURRENCY, pending.length) }, () => worker()));
        uploadAbortRef.current = null;
        if (controller.signal.aborted || !mounted.current) return;
        if (firstError || files.some((file) => !draftsRef.current.get(file)?.ready)) {
          setUploadError(firstError ?? "Some photos could not be uploaded. Try again.");
          return;
        }
        const photoDraftIds = files.map((file) => draftsRef.current.get(file)!.draftId);
        const commit = await commitAdminVesselPhotoDrafts(vesselId, {
          photoDraftIds,
          caption,
          sharedWithOwner: !ownerUnknown && shared,
        });
        if (!mounted.current) return;
        if (!commit.ok) {
          setUploadError(commit.message);
          return;
        }
        draftsRef.current.clear();
        markFiles(files, { state: "saved" });
        added = true;
      } else if (mode === "admin" && files.length > 1) {
        // One conversation entry and owner email per batch (up to BATCH_MAX files).
        markFiles(files, { state: "uploading", progress: undefined });
        setBatchProgress({});
        const up = await uploadAdminVesselPhotos(vesselId, files, { caption, shared: !ownerUnknown && shared,
          onProgress: (bytes) => setBatchProgress({ bytes }),
          onProcessing: () => markFiles(files, { state: "processing" }),
        });
        if (!up.ok) { markFiles(files, { state: "error" }); setUploadError(up.message); return; }
        markFiles(files, { state: "saved" });
        added = true;
      } else {
        for (let i = 0; i < files.length; i++) {
          setUploading({ done: i, total: files.length });
          const file = files[i];
          markFiles([file], { state: "uploading", progress: undefined });
          const up = await uploadVesselPhoto(mode, vesselId, file, { caption, shared: !ownerUnknown && shared,
            onProgress: (progress) => markFiles([file], { progress }),
            onProcessing: () => markFiles([file], { state: "processing" }),
          });
          if (!up.ok) { markFiles([file], { state: "error" }); setFiles(files.slice(i)); setUploadError(up.message); return; }
          markFiles([file], { state: "saved" });
          firstUploaded.current ??= up.photo.id;
          added = true;
        }
      }
      setFiles([]);
      setCaption("");
      flash.success(files.length === 1 ? "Photo added." : `${files.length} photos added.`);
      if (mode === "personal" && profilePhoto && firstUploaded.current) {
        try {
          const res = await api.PUT("/vessels/{id}/hero", { params: { path: { id: vesselId } }, body: { photoId: firstUploaded.current } });
          if (!res.response.ok) throw new Error("profile photo refused");
        } catch {
          setUploadError("Photos were added, but the profile photo could not be changed. Close this dialog and choose a profile photo from the Logbook.");
          return;
        }
      }
      complete = true;
    } finally {
      if (added) await changed();
      setUploading(null);
      setBatchProgress(null);
      if (complete) setUploadOpen(false);
    }
  }

  function show(p: VesselPhoto, origin: HTMLElement) {
    resetCaptionAutosave();
    invoker.current = origin;
    openRef.current = p;
    captionTargetRef.current = p;
    setOpen(p);
    editCaptionRef.current = p.caption;
    setEditCaption(p.caption);
    setConfirmDelete(false);
  }

  useImperativeHandle(controllerRef, () => ({
    openUpload: (origin, useAsProfile = false) => {
      if (uploadOpen || open) return;
      ++dialogVersion.current;
      origin.focus();
      resetCaptionAutosave();
      openRef.current = null;
      captionTargetRef.current = null;
      setOpen(null);
      setFiles([]);
      setCaption("");
      setShared(!ownerUnknown);
      setProfilePhoto(mode === "personal" && useAsProfile);
      firstUploaded.current = null;
      setUploadError(null);
      setUploadOpen(true);
    },
    openPhoto: async (photoId, origin) => {
      if (uploadOpen) return;
      const version = ++dialogVersion.current;
      const photo = photos?.find((p) => p.id === photoId) ?? (await load()).find((p) => p.id === photoId);
      if (version !== dialogVersion.current) return;
      if (photo) show(photo, origin);
      else flash.error("This photo is no longer available.");
    },
    refresh: async () => { await load(); },
  }));

  async function shareWith(value: boolean) {
    if (!open) return;
    await apiCall(
      () =>
        api.PATCH("/admin/vessels/{id}/photos/{photoId}", {
          params: { path: { id: vesselId, photoId: open.id } },
          body: { sharedWithOwner: value },
        }),
      { flash, success: value ? "Shared with the owner." : "No longer shared with the owner.", onSuccess: () => void changed() },
    );
  }

  async function makeHero() {
    if (!open) return;
    await apiCall(() => api.PUT("/vessels/{id}/hero", { params: { path: { id: vesselId } }, body: { photoId: open.id } }), {
      flash,
      success: "This is now the profile photo.",
      onSuccess: () => void changed(),
    });
  }

  async function remove() {
    if (!open) return;
    const call =
      mode === "admin"
        ? () => api.DELETE("/admin/vessels/{id}/photos/{photoId}", { params: { path: { id: vesselId, photoId: open.id } } })
        : () => api.DELETE("/vessels/{id}/photos/{photoId}", { params: { path: { id: vesselId, photoId: open.id } } });
    await apiCall(call, {
      flash,
      success: "Photo deleted.",
      onSuccess: () => {
        resetCaptionAutosave();
        openRef.current = null;
        captionTargetRef.current = null;
        // The thumbnail that opened the viewer belongs to the deleted photo. It stays on the page
        // until the list reloads, so the close effect would give it the focus, and the focus is
        // then lost when it goes away. Forget it: the focus goes to "Add photos".
        invoker.current = null;
        setOpen(null);
        returnFocusRef?.current?.focus();
        void changed();
      },
    });
  }

  return (
    <div className={showGallery || photoLoadError ? "space-y-4" : "contents"}>
      {photoLoadError && <div className="space-y-2"><p role="alert" className="text-sm text-red-700">Photos could not be loaded.</p><Button variant="secondary" size="sm" onClick={() => void load()}>Retry photos</Button></div>}
      {uploadOpen && <Dialog name="Add photos" title="Add photos" description="Choose photos of this vessel. Add a caption before uploading." busy={uploading !== null} onClose={closeUpload}>
        <form className="min-w-0 space-y-5" onSubmit={(event) => { event.preventDefault(); void upload(); }}>
          <PhotoDropzone busy={uploading !== null} onFiles={(selected) => {
            if (selected.length > VESSEL_PHOTO_BATCH_MAX) {
              setUploadError(`Select at most ${VESSEL_PHOTO_BATCH_MAX} photos at once.`);
              return;
            }
            discardStagedDrafts();
            setFiles(selected);
            setFileStates(new Map());
            setUploadError(null);
          }} onError={setUploadError}>
            <div className="mt-3"><PhotoUploadList items={previews.map((item) => ({ ...item, state: "selected", ...fileStates.get(item.file) }))} disabled={uploading !== null} readyLabel={mode === "admin" ? "Ready to add" : "Ready to send"}
              onRemove={(id) => {
                const removed = files.filter((_file, index) => previews[index]?.id === id);
                discardStagedDrafts(removed);
                setFiles(files.filter((_file, index) => previews[index]?.id !== id));
              }} /></div>
          </PhotoDropzone>
          {batchProgress && <div className="space-y-2"><p className="text-xs text-slate-600">These photos upload together. Progress below is for the whole batch.</p>
            <UploadProgress name="Batch upload progress" value={batchProgress.bytes ? Math.floor(batchProgress.bytes.loaded / batchProgress.bytes.total * 100) : undefined} /></div>}
          <label className="block text-sm font-medium text-slate-700">
            Caption (optional)
            <input value={caption} onChange={(event) => setCaption(event.target.value)} maxLength={300} disabled={uploading !== null}
              className="mt-1 block w-full min-w-0 rounded-lg border border-slate-300 px-3 py-2 font-normal outline-hidden focus:ring-2 focus:ring-slate-400" />
          </label>
          {mode === "personal" && <label className="flex items-start gap-2 text-sm text-slate-700">
            <input type="checkbox" className="mt-0.5" checked={profilePhoto} onChange={(event) => setProfilePhoto(event.target.checked)} disabled={uploading !== null} />
            Use the first photo as the profile photo
          </label>}
          {mode === "admin" && !ownerUnknown && <label className="flex items-start gap-2 text-sm text-slate-700">
            <input type="checkbox" className="mt-0.5" checked={shared} onChange={(event) => setShared(event.target.checked)} disabled={uploading !== null} />
            Share these with the owner
          </label>}
          {ownerUnknown && <p className="text-sm text-slate-600">Photos stay private to this municipality while the owner is unknown.</p>}
          {uploading && <p className="text-sm text-slate-600" role="status">{uploading.done >= uploading.total ? "Finishing upload…" : `Uploading ${uploading.done + 1} of ${uploading.total}…`}</p>}
          {uploadError && <p className="text-sm text-red-700" role="alert">{uploadError}</p>}
          <div className="flex flex-col-reverse gap-2 border-t border-slate-200 pt-4 sm:flex-row sm:justify-end">
            <Button type="button" variant="secondary" disabled={uploading !== null} className="min-h-10 disabled:opacity-50" onClick={closeUpload}>Cancel</Button>
            <Button type="submit" disabled={files.length === 0 || uploading !== null} className="min-h-10 disabled:opacity-50">{uploading ? "Adding photos…" : "Add photos"}</Button>
          </div>
        </form>
      </Dialog>}


      {showGallery && (photos === null ? (
        <p className="text-sm text-slate-400">Loading photos…</p>
      ) : photos.length === 0 ? (
        <p className="text-sm text-slate-400">No photos yet.</p>
      ) : (
        <ul aria-label="Photos" className="grid grid-cols-2 gap-3 sm:grid-cols-3 md:grid-cols-4">
          {photos.map((p) => {
            const line = photoSourceLine(p, mode);
            return (
              <li key={p.id}>
                <button type="button" onClick={(event) => show(p, event.currentTarget)} className="block w-full text-left">
                  <img
                    src={vesselPhotoUrl(mode, vesselId, p.id, "thumb")}
                    alt={p.caption || "Photo"}
                    className="aspect-square w-full rounded-lg object-cover bg-slate-100"
                  />
                  <div className="mt-1 text-sm text-slate-800 truncate">{p.caption || " "}</div>
                  {p.isHero && <div className="text-xs font-medium text-emerald-700">Profile photo</div>}
                  {line && <div className="text-xs text-slate-500">{line}</div>}
                </button>
              </li>
            );
          })}
        </ul>
      ))}

      {open && (
        <VesselPhotoViewer name={open.caption || "Photo"} onClose={closeViewer}>
          <img
            src={vesselPhotoUrl(mode, vesselId, open.id, "full")}
            alt={open.caption || "Photo"}
            className="max-h-[70vh] w-full rounded-lg object-contain bg-slate-100"
          />
          <div className="text-xs text-slate-500">
            {open.width} × {open.height} · added {formatDay(open.createdAt.slice(0, 10))}
            {photoSourceLine(open, mode) && ` · ${photoSourceLine(open, mode)}`}
          </div>
          {canEdit(open, mode) ? (
            <div className="space-y-1.5">
              <label className="block">
                <span className="block text-sm font-medium text-slate-700 mb-1">Caption</span>
                <input
                  value={editCaption}
                  onChange={(e) => {
                    const val = e.target.value;
                    editCaptionRef.current = val;
                    setEditCaption(val);
                    captionAutosave.schedule();
                  }}
                  onBlur={() => void captionAutosave.flush()}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") {
                      e.preventDefault();
                      void captionAutosave.flush();
                    }
                  }}
                  maxLength={300}
                  className="w-full rounded-lg border px-3 py-2 outline-hidden focus:ring-2 focus:ring-slate-400"
                />
              </label>
              <SaveStatus status={captionAutosave.status} error={captionAutosave.error} onRetry={() => void captionAutosave.retry()} />
            </div>
          ) : (
            open.caption && <p className="text-sm text-slate-800">{open.caption}</p>
          )}
          <div className="flex flex-wrap items-center gap-2">
            {mode === "personal" &&
              (open.isHero ? (
                <span className="text-sm font-medium text-emerald-700">Profile photo</span>
              ) : (
                <Button variant="secondary" size="sm" onClick={() => void makeHero()}>
                  Make profile photo
                </Button>
              ))}
            {mode === "admin" && !ownerUnknown && canEdit(open, mode) && (
              <label className="flex items-center gap-2 text-sm text-slate-700">
                <input type="checkbox" checked={open.sharedWithOwner} onChange={(e) => void shareWith(e.target.checked)} />
                Share with the owner
              </label>
            )}
            {canEdit(open, mode) &&
              (confirmDelete ? (
                <span className="flex items-center gap-2 text-sm">
                  Delete this photo?
                  <Button variant="secondary" size="sm" onClick={() => void remove()}>
                    Delete
                  </Button>
                  <button type="button" className="text-slate-500 hover:underline" onClick={() => setConfirmDelete(false)}>
                    Keep it
                  </button>
                </span>
              ) : (
                <Button variant="secondary" size="sm" onClick={() => setConfirmDelete(true)}>
                  Delete
                </Button>
              ))}
          </div>
        </VesselPhotoViewer>
      )}
    </div>
  );
}
