import { useEffect, useMemo, useRef, useState } from "react";
import { ImageAnnotator, type Stroke } from "../feedback/ImageAnnotator";
import { PHOTO_ACCEPT } from "../lib/photoFiles";
import { Dialog } from "../ui/Dialog";
import { usePhotoPreviews } from "../ui/usePhotoPreviews";
import { canDrawOn, checkEntryFiles, ENTRY_MAX_FILES, filesToSend, markedName, type ChosenFile } from "./entryFiles";

const PREVIEW_TYPES = ["image/jpeg", "image/png", "image/webp", "image/gif"];

const SHAPE = {
  wide: "min-h-14 gap-3 px-3 py-2 text-left",
  tile: "min-h-24 flex-col gap-1 px-1.5 py-2 text-center",
  slim: "min-h-11 gap-2 px-3 text-left",
};

/** The files that a person chose for one entry, before they upload. */
export function useEntryFiles({ onProblem }: { onProblem: (message: string) => void }) {
  const [chosen, setChosen] = useState<ChosenFile[]>([]);

  /** Adds the files that the server accepts. It returns false when it added none. */
  function add(list: File[], folder = false): boolean {
    const { good, problem } = checkEntryFiles(list, folder);
    const room = Math.max(0, ENTRY_MAX_FILES - filesToSend(chosen).length);
    const tooMany = good.length > room ? `One entry can hold ${ENTRY_MAX_FILES} files. The other files were not added.` : "";
    const added = good.slice(0, room);
    if (added.length > 0) setChosen([...chosen, ...added.map((file) => ({ file, strokes: [] }))]);
    onProblem([problem, tooMany].filter(Boolean).join(" "));
    return added.length > 0;
  }

  function remove(file: File) {
    setChosen((cur) => cur.filter((c) => c.file !== file));
    onProblem("");
  }

  function draw(file: File, strokes: Stroke[], blob: Blob) {
    const before = chosen.find((c) => c.file === file);
    if (!before) return;
    if (strokes.length > 0 && blob === file) {
      onProblem(`We could not save the drawing on ${file.name}. Try again.`);
      return;
    }
    if (strokes.length > 0 && !before.marked && filesToSend(chosen).length >= ENTRY_MAX_FILES) {
      onProblem(`One entry can hold ${ENTRY_MAX_FILES} files, and a drawing adds one. Remove a file first.`);
      return;
    }
    const marked = strokes.length > 0 ? new File([blob], markedName(file.name), { type: "image/png" }) : undefined;
    setChosen(chosen.map((c) => (c.file === file ? { file, strokes, marked } : c)));
    onProblem("");
  }

  return { chosen, add, remove, draw, clear: () => setChosen([]), toSend: filesToSend(chosen) };
}

export type EntryFiles = ReturnType<typeof useEntryFiles>;

/**
 * The place to drop or choose files. It stays in view, so a person sees that files can go here.
 * `shape` is a wide area, a square "tile" beside the note, or a one-line "slim" area beside an empty note.
 */
export function EntryDropZone({ active, disabled = false, shape = "wide", onFiles }: { active: boolean; disabled?: boolean; shape?: "wide" | "tile" | "slim"; onFiles: (files: File[]) => void }) {
  const filesRef = useRef<HTMLInputElement>(null);
  const cameraRef = useRef<HTMLInputElement>(null);
  const focus = "focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-60";

  return (
    <div className={shape === "wide" ? "flex gap-2" : "flex h-full w-full gap-2"}>
      <input
        ref={filesRef}
        type="file"
        multiple
        hidden
        aria-label="Photos or documents"
        onChange={(e) => {
          const files = Array.from(e.target.files ?? []);
          e.target.value = "";
          if (files.length > 0) onFiles(files);
        }}
      />
      <input
        ref={cameraRef}
        type="file"
        hidden
        aria-label="Take a photo"
        accept={PHOTO_ACCEPT}
        capture="environment"
        onChange={(e) => {
          const files = Array.from(e.target.files ?? []);
          e.target.value = "";
          if (files.length > 0) onFiles(files);
        }}
      />
      <button
        type="button"
        disabled={disabled}
        onClick={() => filesRef.current?.click()}
        title={shape === "wide" ? undefined : "Drop or choose files. Any type, up to 100 MB each."}
        className={`flex min-w-0 flex-1 items-center justify-center rounded-lg border-2 border-dashed transition-colors ${SHAPE[shape]} ${focus} ${
          active ? "border-tideline-magenta bg-tideline-fog" : "border-tideline-slate/50 bg-white hover:border-tideline-slate hover:bg-tideline-fog"
        }`}
      >
        <svg aria-hidden="true" viewBox="0 0 24 24" className="h-6 w-6 shrink-0 text-tideline-slate" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round">
          <path d="M12 15V4m0 0L8 8m4-4 4 4M4 15v3a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-3" />
        </svg>
        {shape !== "wide" ? (
          <span className="min-w-0 text-xs font-medium text-tideline-abyss">
            {active ? "Drop files here" : (
              <>
                <span className="hidden sm:inline">Drop or choose files</span>
                <span className="sm:hidden">Add files</span>
              </>
            )}
            <span className={shape === "tile" ? "block font-normal text-tideline-slate" : "sr-only"}> Up to 100 MB</span>
          </span>
        ) : <span className="min-w-0">
          <span className="block text-sm font-medium text-tideline-abyss">
            {active ? "Drop files here" : (
              <>
                <span className="hidden sm:inline">Drag photos or files here, or <span className="underline underline-offset-2">choose files</span></span>
                <span className="sm:hidden">Add photos or files</span>
              </>
            )}
          </span>
          <span className="block text-xs text-tideline-slate">Any type, up to 100 MB each</span>
        </span>}
      </button>
      <button
        type="button"
        disabled={disabled}
        onClick={() => cameraRef.current?.click()}
        className={`${shape === "slim" ? "min-h-11" : "min-h-14"} rounded-lg border border-tideline-line bg-white px-3 text-sm font-medium text-tideline-abyss hover:bg-tideline-fog sm:hidden ${focus}`}
      >
        Camera
      </button>
    </div>
  );
}

/** The chosen files. A person can draw on a photo here before it uploads. */
export function ChosenFileList({ files, disabled = false }: { files: EntryFiles; disabled?: boolean }) {
  const { chosen } = files;
  const previews = usePhotoPreviews(useMemo(() => chosen.map((c) => c.marked ?? c.file), [chosen]));
  const [drawingOn, setDrawingOn] = useState<ChosenFile | null>(null);
  const [broken, setBroken] = useState<File[]>([]);
  if (chosen.length === 0) return null;
  const small =
    "inline-flex min-h-11 items-center rounded-lg border border-tideline-line bg-white px-3 text-sm font-medium text-tideline-abyss hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-60 sm:min-h-9";

  return (
    <>
      <ul aria-label="Chosen files" className="grid gap-2 sm:grid-cols-2">
        {chosen.map((c) => {
          const shown = c.marked ?? c.file;
          const preview = previews.find((p) => p.file === shown)?.preview;
          const picture = PREVIEW_TYPES.includes(c.file.type) && !broken.includes(c.file);
          const drawable = picture && canDrawOn(c.file);
          const image = preview && (
            <img src={preview} alt="" className="h-16 w-20 rounded object-cover" onError={() => setBroken((cur) => [...cur, c.file])} />
          );
          return (
            <li key={`${c.file.name}-${chosen.indexOf(c)}`} className="flex min-w-0 items-center gap-3 rounded-lg border border-tideline-line bg-white p-2">
              {picture && (drawable ? (
                <button type="button" tabIndex={-1} aria-hidden="true" disabled={disabled} onClick={() => setDrawingOn(c)} className="shrink-0">
                  {image}
                </button>
              ) : <span className="shrink-0">{image}</span>)}
              <div className="min-w-0 flex-1">
                <p className="truncate text-sm font-medium text-tideline-abyss">{c.file.name}</p>
                {c.marked && <p className="text-xs text-tideline-slate">With your drawing. The original is kept too.</p>}
                <div className="mt-1 flex flex-wrap gap-1.5">
                  {drawable && (
                    <button type="button" disabled={disabled} className={small} onClick={() => setDrawingOn(c)}>
                      {c.marked ? "Edit drawing" : "Draw on it"} <span className="sr-only">: {c.file.name}</span>
                    </button>
                  )}
                  <button type="button" disabled={disabled} aria-label={`Remove ${c.file.name}`} className={small} onClick={() => files.remove(c.file)}>
                    Remove
                  </button>
                </div>
              </div>
            </li>
          );
        })}
      </ul>
      {drawingOn && (
        <DrawDialog
          chosen={drawingOn}
          onClose={() => setDrawingOn(null)}
          onDone={(strokes, blob) => {
            files.draw(drawingOn.file, strokes, blob);
            setDrawingOn(null);
          }}
        />
      )}
    </>
  );
}

function DrawDialog({ chosen, onClose, onDone }: { chosen: ChosenFile; onClose: () => void; onDone: (strokes: Stroke[], blob: Blob) => void }) {
  const [src, setSrc] = useState("");
  useEffect(() => {
    const url = URL.createObjectURL(chosen.file);
    setSrc(url);
    return () => URL.revokeObjectURL(url);
  }, [chosen.file]);
  return (
    <Dialog name={`Draw on ${chosen.file.name}`} title="Draw on the photo" wide onClose={onClose}>
      {src && (
        <ImageAnnotator
          src={src}
          sourceBlob={chosen.file}
          initialStrokes={chosen.strokes}
          onDone={(result) => onDone(result.strokes, result.blob)}
          onCancel={onClose}
        />
      )}
    </Dialog>
  );
}
