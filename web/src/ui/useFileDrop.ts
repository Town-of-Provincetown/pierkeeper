import { useEffect, useLayoutEffect, useRef, useState, type DragEvent } from "react";

function hasFiles(transfer: DataTransfer | null) {
  return !!transfer && (Array.from(transfer.types ?? []).includes("Files") || (transfer.files?.length ?? 0) > 0);
}

function withoutFolders(transfer: DataTransfer): { files: File[]; folder: boolean } {
  const files = Array.from(transfer.files);
  const items = Array.from(transfer.items ?? []).filter((i) => i.kind === "file");
  if (items.length !== files.length) return { files, folder: false };
  const kept = files.filter((_, i) => !items[i].webkitGetAsEntry?.()?.isDirectory);
  return { files: kept, folder: kept.length < files.length };
}

/**
 * Lets a person drop files on an element. Spread `dropProps` on it, and mark it while `dragging`
 * is true. `nearby` is true while files are over any part of the page, to show where they can go. `folder` is true when the drop also held a folder, which a browser cannot upload.
 * With `claimAll`, a drop of text or a link also comes to onDrop, with no files. Leave it off
 * around a text box, where a person can drag text.
 */
export function useFileDrop({ disabled = false, claimAll = false, onDrop }: { disabled?: boolean; claimAll?: boolean; onDrop: (files: File[], folder: boolean) => void }) {
  const depth = useRef(0);
  const [dragging, setDragging] = useState(false);
  const [nearby, setNearby] = useState(false);
  const resetDrag = () => { depth.current = 0; setDragging(false); setNearby(false); };

  // A layout effect attaches the listeners in the same step that shows the element. A passive
  // effect can run later on a busy page, and a file drag before it gets no response.
  useLayoutEffect(() => {
    // Dropping a file outside the target must not navigate away from the draft.
    const preventNavigation = (event: globalThis.DragEvent) => {
      if (hasFiles(event.dataTransfer)) event.preventDefault();
    };
    const dragOver = (event: globalThis.DragEvent) => {
      preventNavigation(event);
      if (hasFiles(event.dataTransfer)) setNearby(true);
    };
    // No related target means that the pointer left the window.
    const dragLeave = (event: globalThis.DragEvent) => { if (!event.relatedTarget) setNearby(false); };
    const finishDrop = (event: globalThis.DragEvent) => { preventNavigation(event); resetDrag(); };
    document.addEventListener("dragover", dragOver);
    document.addEventListener("dragleave", dragLeave);
    document.addEventListener("drop", finishDrop);
    document.addEventListener("dragend", resetDrag);
    window.addEventListener("blur", resetDrag);
    return () => {
      document.removeEventListener("dragover", dragOver);
      document.removeEventListener("dragleave", dragLeave);
      document.removeEventListener("drop", finishDrop);
      document.removeEventListener("dragend", resetDrag);
      window.removeEventListener("blur", resetDrag);
    };
  }, []);

  useEffect(() => { if (disabled) resetDrag(); }, [disabled]);

  const dropProps = {
    onDragEnter: (event: DragEvent) => {
      if (!hasFiles(event.dataTransfer)) return;
      event.preventDefault();
      if (!disabled) { depth.current++; setDragging(true); }
    },
    onDragOver: (event: DragEvent) => {
      if (!hasFiles(event.dataTransfer)) return;
      event.preventDefault();
      event.dataTransfer.dropEffect = disabled ? "none" : "copy";
    },
    onDragLeave: (event: DragEvent) => {
      if (!hasFiles(event.dataTransfer)) return;
      event.preventDefault();
      depth.current = Math.max(0, depth.current - 1);
      if (depth.current === 0) setDragging(false);
    },
    onDrop: (event: DragEvent) => {
      // Text that a person drags into a text box is not a file.
      if (!claimAll && !hasFiles(event.dataTransfer)) return;
      event.preventDefault();
      event.stopPropagation();
      resetDrag();
      if (disabled) return;
      const { files, folder } = withoutFolders(event.dataTransfer);
      onDrop(files, folder);
    },
  };
  return { dragging, nearby: nearby && !disabled, dropProps };
}
