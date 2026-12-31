import { useId, useRef, type ReactNode } from "react";

import { PHOTO_ACCEPT, photoFileError } from "../lib/photoFiles";
import { useFileDrop } from "./useFileDrop";

/** Selection only. The modal still owns captions, sharing and explicit upload confirmation. */
export function PhotoDropzone({ busy = false, disabled = false, compact = false, inputLabel = "Choose photos to upload", onFiles, onError, children }: {
  busy?: boolean;
  disabled?: boolean;
  compact?: boolean;
  inputLabel?: string;
  children?: ReactNode;
  onFiles: (files: File[]) => void;
  onError: (message: string) => void;
}) {
  const input = useRef<HTMLInputElement>(null);
  const hintId = useId();

  function select(files: File[]) {
    if (busy || disabled || files.length === 0) return;
    for (const file of files) {
      const error = photoFileError(file);
      if (error) { onError(error); return; }
    }
    onFiles(files);
  }

  const { dragging, dropProps } = useFileDrop({
    disabled: busy || disabled,
    claimAll: true,
    onDrop: (files) => {
      if (!files.length) { onError("Drop photo files here, or choose photos."); return; }
      select(files);
    },
  });

  return <div role="region" aria-label="Drop photos here" aria-disabled={busy || disabled || undefined}
    className={`min-w-0 rounded-lg border-2 border-dashed ${compact ? "p-3" : "p-4"} text-center transition-colors ${dragging ? "border-slate-600 bg-slate-100 ring-2 ring-slate-300" : "border-slate-300 bg-slate-50"}`}
    {...dropProps}>
    <input ref={input} type="file" className="sr-only" tabIndex={-1} accept={PHOTO_ACCEPT} multiple aria-label={inputLabel} disabled={busy || disabled}
      onChange={(event) => { select(Array.from(event.target.files ?? [])); event.target.value = ""; }} />
    <button type="button" aria-label="Choose photos" aria-describedby={hintId} disabled={busy || disabled} onClick={() => input.current?.click()}
      className={`block ${compact ? "min-h-12 py-1" : "min-h-16 py-2"} w-full rounded-lg px-2 text-slate-700 focus-visible:outline-2 focus-visible:outline-offset-4 disabled:opacity-50`}>
      <span className="block font-medium" aria-live="polite">{busy ? "Uploading photos…" : dragging ? "Release to add photos" : "Drop photos here"}</span>
      <span className="mt-1 block text-sm underline underline-offset-2">or choose photos</span>
    </button>
    <p id={hintId} className="mt-2 text-xs text-slate-600">JPEG, PNG or WebP. Up to 20 MB each.</p>
    {children}
  </div>;
}
