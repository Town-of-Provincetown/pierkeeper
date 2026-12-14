import type { components } from "@harbor/core";
import { apiPath } from "../lib/appBase";
import { api } from "../auth/csrf";
import { serverMessage } from "../lib/apiCall";
import { uploadForm, type UploadBytes } from "../lib/uploadForm";
export type { UploadBytes } from "../lib/uploadForm";
import type { VesselMode } from "./photoUrl";

export type PhotoDraft = components["schemas"]["VesselPhotoDraft"];
export type DraftUploadResult = { ok: true; draft: PhotoDraft } | { ok: false; message: string; status: number; aborted?: boolean; expired?: boolean };
export type DraftPurpose = "message" | "gallery";
export type DraftUploadOptions = { signal: AbortSignal; retry?: boolean; purpose?: DraftPurpose; onProgress: (bytes?: UploadBytes) => void; onProcessing: () => void };

export async function uploadPhotoDraft(mode: VesselMode, vesselId: string, draftId: string, file: File, options: DraftUploadOptions): Promise<DraftUploadResult> {
  const aborted = (): DraftUploadResult => ({ ok: false, message: "Upload cancelled.", status: 0, aborted: true });
  if (options.signal.aborted) return aborted();
  const isGallery = mode === "admin" && options.purpose === "gallery";
  const params = { path: { id: vesselId, draftId } };
  if (options.retry) {
    try {
      const read = mode === "admin"
        ? await api.GET("/admin/vessels/{id}/photo-drafts/{draftId}", { params: isGallery ? { ...params, query: { purpose: "gallery" } } : params, signal: options.signal })
        : await api.GET("/vessels/{id}/photo-drafts/{draftId}", { params, signal: options.signal });
      if (options.signal.aborted) return aborted();
      if (read.data?.status === "ready") return { ok: true, draft: read.data };
      if (read.response.status === 410) return { ok: false, message: "This upload expired or was cancelled. Retry the photo.", status: 410, expired: true };
      if (!read.response.ok && read.response.status !== 404) return { ok: false, message: serverMessage(read.error) ?? "The upload could not be checked. Try again.", status: read.response.status };
    } catch {
      if (options.signal.aborted) return aborted();
      return { ok: false, message: "The upload could not be checked. Check your connection and try again.", status: 0 };
    }
  }
  const path = apiPath(`${mode === "admin" ? "/admin" : ""}/vessels/${vesselId}/photo-drafts/${draftId}${isGallery ? "?purpose=gallery" : ""}`);
  const form = new FormData(); form.append("file", file);
  const result = await uploadForm(path, form, options, "PUT");
  if (!result.ok) return { ...result, expired: result.status === 410 };
  const body = result.body;
  if (result.status === 201 && body && typeof body === "object" && "id" in body && body.id === draftId && "status" in body && body.status === "ready" && "expiresAt" in body && typeof body.expiresAt === "string") return { ok: true, draft: body as PhotoDraft };
  return { ok: false, status: result.status, message: "The photo could not be uploaded. Try again." };
}

// Best-effort immediate cleanup. Server expiry handles interrupted navigation or offline cleanup.
export async function discardPhotoDraft(mode: VesselMode, vesselId: string, draftId: string, purpose?: DraftPurpose): Promise<void> {
  const isGallery = mode === "admin" && purpose === "gallery";
  const params = { path: { id: vesselId, draftId } };
  try {
    if (mode === "admin") await api.DELETE("/admin/vessels/{id}/photo-drafts/{draftId}", { params: isGallery ? { ...params, query: { purpose: "gallery" } } : params, keepalive: true });
    else await api.DELETE("/vessels/{id}/photo-drafts/{draftId}", { params, keepalive: true });
  } catch { /* The private reservation expires on the server. */ }
}
