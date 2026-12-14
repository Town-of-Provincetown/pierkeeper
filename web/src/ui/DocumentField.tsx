import { useEffect, useRef, useState } from "react";
import { apiPath, apiUrl } from "../lib/appBase";
import { serverMessage } from "../lib/apiCall";
import { csrfToken_ } from "../auth/csrf";
import { fieldBorder, FieldError } from "../lib/formErrors";

// DocumentConfig is a document field's HM-set options (stored in the field's `config`).
export type DocumentConfig = {
  acceptedTypes?: string[]; // e.g. ["pdf","jpg","png"]; empty = any allowed
  expires?: boolean; // collect an expiry date
  multiple?: boolean; // allow more than one file
  instructions?: string;
};

// Map the HM's friendly accepted-type tokens to file-input accept hints.
const ACCEPT_HINT: Record<string, string> = {
  pdf: "application/pdf",
  jpg: "image/jpeg",
  jpeg: "image/jpeg",
  png: "image/png",
  image: "image/*",
};

export const DOCUMENT_UPLOAD_CONCURRENCY = 2;

type Uploaded = { id: string; name: string };
type UploadBatch = { remaining: number; succeeded: number; expiry: string; customerUserId?: string };
type QueuedUpload = { file: File; batch: UploadBatch };

// DocumentField renders a document-upload control: a file picker (+ optional expiry date),
// uploaded files shown with a download link and a remove ✕ (until finalized). The field VALUE is
// a document-id reference (a single id, or an array when `multiple`). Used inside DynamicField.
export function DocumentField({
  value,
  onChange,
  config,
  error,
  idPrefix,
  customerUserId,
  onBusyChange,
}: {
  value: unknown;
  onChange: (v: unknown) => void;
  config?: DocumentConfig;
  error?: string;
  idPrefix: string;
  customerUserId?: string;
  onBusyChange?: (busy: boolean) => void;
}) {
  const multiple = !!config?.multiple;
  const propIds = toIds(value);

  // Sync a ref with incoming value changes so concurrent or out-of-order uploads never
  // overwrite each other before the parent re-renders.
  const prevPropIdsRef = useRef<string[]>(propIds);
  const idsRef = useRef<string[]>(propIds);
  if (!sameIdList(prevPropIdsRef.current, propIds)) {
    prevPropIdsRef.current = propIds;
    idsRef.current = propIds;
  }

  // Remember just-uploaded filenames for display (pre-existing ids show a generic label).
  const [names, setNames] = useState<Record<string, string>>({});
  const [expiry, setExpiry] = useState("");
  const [busy, setBusy] = useState(false);
  const [errors, setErrors] = useState<string[]>([]);
  const [removeError, setRemoveError] = useState("");

  const mountedRef = useRef(true);
  const queueRef = useRef<QueuedUpload[]>([]);
  const activeCountRef = useRef(0);
  const busyRef = useRef(false);

  const onChangeRef = useRef(onChange);
  onChangeRef.current = onChange;
  const multipleRef = useRef(multiple);
  multipleRef.current = multiple;
  const onBusyChangeRef = useRef(onBusyChange);
  onBusyChangeRef.current = onBusyChange;
  const customerUserIdRef = useRef(customerUserId);
  customerUserIdRef.current = customerUserId;

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      queueRef.current = [];
    };
  }, []);

  const accept = (config?.acceptedTypes ?? [])
    .map((t) => ACCEPT_HINT[t.toLowerCase()] ?? "")
    .filter(Boolean)
    .join(",");

  const emit = (next: string[]) => {
    idsRef.current = next;
    onChangeRef.current(multipleRef.current ? next : (next[0] ?? ""));
  };

  function setBusyState(next: boolean) {
    if (!mountedRef.current || busyRef.current === next) return;
    busyRef.current = next;
    setBusy(next);
    onBusyChangeRef.current?.(next);
  }

  function addError(message: string) {
    if (!mountedRef.current) return;
    setErrors((prev) => [...prev, message]);
  }

  async function runUpload(item: QueuedUpload) {
    const fileName = item.file.name || "Document";
    try {
      const fd = new FormData();
      if (item.batch.expiry) fd.append("expiryDate", item.batch.expiry);
      fd.append("file", item.file);
      const token = await csrfToken_();
      if (!mountedRef.current) return;
      const targetPath = item.batch.customerUserId
        ? `/admin/users/${item.batch.customerUserId}/documents`
        : "/documents";
      const res = await fetch(apiUrl(targetPath), {
        method: "POST",
        body: fd,
        credentials: "include",
        headers: { "X-CSRF-Token": token },
      });
      if (!mountedRef.current) return;
      if (res.status === 413) {
        addError(`${fileName}: This file is larger than 25 MB.`);
        return;
      }
      if (res.status === 415) {
        addError(`${fileName}: This file type is not accepted.`);
        return;
      }
      if (!res.ok) {
        let msg: string | undefined;
        try {
          msg = serverMessage(await res.json());
        } catch {
          // Plain-text or empty error body uses the default message.
        }
        if (!mountedRef.current) return;
        addError(`${fileName}: ${msg ?? "The upload failed. Try again."}`);
        return;
      }
      const doc = (await res.json()) as Uploaded & { originalFilename?: string };
      if (!mountedRef.current) return;
      item.batch.succeeded += 1;
      setNames((m) => ({ ...m, [doc.id]: doc.originalFilename || fileName }));
      const next = multipleRef.current
        ? (idsRef.current.includes(doc.id) ? idsRef.current : [...idsRef.current, doc.id])
        : [doc.id];
      emit(next);
    } catch {
      if (!mountedRef.current) return;
      addError(`${fileName}: The document could not be uploaded. Try again.`);
    } finally {
      activeCountRef.current = Math.max(0, activeCountRef.current - 1);
      if (mountedRef.current) {
        item.batch.remaining -= 1;
        if (item.batch.remaining === 0 && item.batch.succeeded > 0 && item.batch.expiry) {
          const batchExpiry = item.batch.expiry;
          setExpiry((cur) => (cur === batchExpiry ? "" : cur));
        }
        pumpQueue();
        if (activeCountRef.current === 0 && queueRef.current.length === 0) {
          setBusyState(false);
        }
      }
    }
  }

  function pumpQueue() {
    while (
      mountedRef.current &&
      activeCountRef.current < DOCUMENT_UPLOAD_CONCURRENCY &&
      queueRef.current.length > 0
    ) {
      const next = queueRef.current.shift();
      if (!next) break;
      activeCountRef.current += 1;
      void runUpload(next);
    }
  }

  function enqueueFiles(selected: File[]) {
    if (!multipleRef.current && (busyRef.current || activeCountRef.current > 0 || queueRef.current.length > 0)) {
      return;
    }
    const files = multipleRef.current ? selected : selected.slice(0, 1);
    if (files.length === 0) return;
    setErrors([]);
    setRemoveError("");
    const batch: UploadBatch = {
      remaining: files.length,
      succeeded: 0,
      expiry: config?.expires ? expiry : "",
      customerUserId: customerUserIdRef.current,
    };
    for (const file of files) {
      queueRef.current.push({ file, batch });
    }
    setBusyState(true);
    pumpQueue();
  }

  async function remove(id: string) {
    setRemoveError("");
    if (customerUserIdRef.current) {
      // Remove this form's reference. The customer keeps their uploaded document.
      emit(idsRef.current.filter((x) => x !== id));
      return;
    }
    try {
      const token = await csrfToken_();
      if (!mountedRef.current) return;
      const res = await fetch(apiUrl(`/documents/${id}`), {
        method: "DELETE",
        credentials: "include",
        headers: { "X-CSRF-Token": token },
      });
      if (!mountedRef.current) return;
      if (res.status === 409) {
        setRemoveError("This document is part of an approved permit and cannot be removed.");
        return;
      }
      if (!res.ok && res.status !== 404) {
        setRemoveError("The document could not be removed. Try again.");
        return;
      }
      // 204 (removed) or 404 (already gone) -> drop the reference either way.
      emit(idsRef.current.filter((x) => x !== id));
    } catch {
      if (!mountedRef.current) return;
      setRemoveError("The document could not be removed. Try again.");
    }
  }

  return (
    <div>
      {propIds.length > 0 && (
        <ul className="mb-2 space-y-1">
          {propIds.map((id) => (
            <li key={id} className="flex items-center justify-between rounded-lg border bg-slate-50 px-3 py-1.5 text-sm">
              {customerUserId ? <span className="truncate text-slate-700">{names[id] ?? "Document uploaded"}</span> : <a
                href={apiPath(`/documents/${id}`)}
                target="_blank"
                rel="noreferrer"
                className="truncate text-slate-700 underline hover:text-slate-900"
              >
                {names[id] ?? "View document"}
              </a>}
              <button
                type="button"
                onClick={() => void remove(id)}
                className="ml-3 shrink-0 text-slate-400 hover:text-red-600"
                aria-label="Remove document"
              >
                ✕
              </button>
            </li>
          ))}
        </ul>
      )}
      {(multiple || propIds.length === 0) && (
        <div className="space-y-2">
          {config?.expires && (
            <input
              type="date"
              aria-label="Document expiry date"
              className="rounded-lg border px-3 py-2 text-sm"
              value={expiry}
              onChange={(e) => setExpiry(e.target.value)}
            />
          )}
          <input
            id={idPrefix}
            type="file"
            multiple={multiple}
            accept={accept || undefined}
            disabled={busy}
            className={`block w-full text-sm ${fieldBorder(error)}`}
            onChange={(e) => {
              const files = Array.from(e.target.files ?? []);
              e.target.value = "";
              enqueueFiles(files);
            }}
          />
        </div>
      )}
      {busy && <p className="mt-1 text-xs text-slate-500">Uploading…</p>}
      {(errors.length > 0 || removeError) && (
        <div role="alert" className="mt-1 space-y-0.5 text-xs text-red-600">
          {errors.map((m, i) => (
            <p key={i}>{m}</p>
          ))}
          {removeError && <p>{removeError}</p>}
        </div>
      )}
      <FieldError msg={error} />
    </div>
  );
}

function toIds(v: unknown): string[] {
  if (typeof v === "string") return v ? [v] : [];
  if (Array.isArray(v)) return v.filter((x): x is string => typeof x === "string" && !!x);
  return [];
}

function sameIdList(a: string[], b: string[]): boolean {
  return a.length === b.length && a.every((v, i) => v === b[i]);
}
