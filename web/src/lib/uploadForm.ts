import { csrfToken_, signalUnauthorized } from "../auth/csrf";
import { absoluteUrl } from "./appBase";
import { serverField, serverMessage } from "./apiCall";

export type UploadBytes = { loaded: number; total: number };
export type UploadOptions = { signal?: AbortSignal; onProgress?: (bytes?: UploadBytes) => void; onProcessing?: () => void;
  /** The longest time for the upload. Default: 5 minutes. */
  timeoutMs?: number;
  /** What the messages call the upload. Default: "photo". */
  item?: string;
};
export type FormUploadResult =
  | { ok: true; body: unknown; status: number }
  | { ok: false; message: string; field?: string; status: number; aborted?: boolean };

/** Same-origin multipart upload with actual browser byte progress, shared by every photo flow. */
export async function uploadForm(path: string, form: FormData, options: UploadOptions = {}, method: "POST" | "PUT" = "POST"): Promise<FormUploadResult> {
  const item = options.item ?? "photo";
  const aborted = (): FormUploadResult => ({ ok: false, status: 0, aborted: true, message: "Upload cancelled." });
  if (options.signal?.aborted) return aborted();
  let token: string;
  try { token = await csrfToken_(); } catch { return { ok: false, status: 0, message: "The upload could not start. Try again." }; }
  if (options.signal?.aborted) return aborted();
  return new Promise((resolve) => {
    const xhr = new XMLHttpRequest();
    let settled = false;
    let lastBytes: UploadBytes | undefined;
    const finish = (result: FormUploadResult) => { if (settled) return; settled = true; options.signal?.removeEventListener("abort", cancel); resolve(result); };
    const cancel = () => { xhr.abort(); finish(aborted()); };
    xhr.open(method, absoluteUrl(path));
    xhr.withCredentials = true;
    xhr.timeout = options.timeoutMs ?? 5 * 60 * 1000;
    xhr.setRequestHeader("X-CSRF-Token", token);
    xhr.upload.onprogress = (event) => {
      if (settled) return;
      lastBytes = event.lengthComputable && event.total > 0 ? { loaded: event.loaded, total: event.total } : undefined;
      options.onProgress?.(lastBytes);
    };
    xhr.upload.onload = () => {
      if (settled) return;
      if (lastBytes) options.onProgress?.({ loaded: lastBytes.total, total: lastBytes.total });
      options.onProcessing?.();
    };
    xhr.onload = () => {
      if (xhr.status === 401) signalUnauthorized(path);
      let body: unknown;
      try { body = JSON.parse(xhr.responseText); } catch { /* A generic error covers non-JSON replies. */ }
      if (xhr.status >= 200 && xhr.status < 300 && body !== undefined) finish({ ok: true, status: xhr.status, body });
      else finish({
        ok: false,
        status: xhr.status,
        message: serverMessage(body) ?? `The ${item} could not be uploaded. Try again.`,
        field: serverField(body),
      });
    };
    xhr.onerror = () => finish({ ok: false, status: 0, message: `The upload stopped. Check your connection and retry this ${item}.` });
    xhr.ontimeout = () => finish({ ok: false, status: 0, message: `The upload took too long. Retry this ${item}.` });
    xhr.onabort = () => finish(aborted());
    options.signal?.addEventListener("abort", cancel, { once: true });
    if (options.signal?.aborted) { cancel(); return; }
    try { xhr.send(form); } catch { finish({ ok: false, status: 0, message: `The upload could not start. Retry this ${item}.` }); }
  });
}
