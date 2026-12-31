import { useCallback, useEffect, useId, useRef, useState, type CSSProperties, type FormEvent } from "react";
import { useAuth } from "../auth/AuthProvider";
import { useBrand } from "../auth/ui";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { apiCall, serverField, serverMessage } from "../lib/apiCall";
import { apiPath } from "../lib/appBase";
import { postForm } from "../lib/postForm";
import { FieldError, fieldBorder, useFormErrors } from "../lib/formErrors";
import { Button } from "../ui/Button";
import { Dialog } from "../ui/Dialog";
import { Segmented } from "../ui/Segmented";
import { useBottomSheetInset, useCornerInset } from "../lib/cornerInset";
import { reportError } from "../lib/errorReporter";
import { capturePage } from "./capturePage";
import { ImageAnnotator, type Stroke } from "./ImageAnnotator";

type Kind = "problem" | "idea";

type FeedbackAttachment = {
  id: string;
  name: string;
  sourceUrl: string;
  sourceBlob: Blob;
  exportBlob: Blob;
  previewUrl: string;
  strokes: Stroke[];
  // The picture of the page that the button took, not an image that the person added.
  ofPage?: boolean;
};

// The most characters in one message. The server checks the same limit (tracker.MaxFeedbackMessage).
const MAX_MESSAGE = 5000;
const MAX_IMAGES = 5;
const MAX_IMAGE_BYTES = 10 * 1024 * 1024;
const IMAGE_ACCEPT = "image/png,image/jpeg,.png,.jpg,.jpeg";
const IMAGE_EXTENSIONS = /\.(png|jpe?g)$/i;

function imageProblem(file: File): string | undefined {
  if (file.size === 0) return `${file.name || "This image"} is empty.`;
  if (file.size > MAX_IMAGE_BYTES) return `${file.name || "This image"} is larger than 10 MB.`;
  if (file.type) {
    if (file.type !== "image/png" && file.type !== "image/jpeg") {
      return "Attach PNG or JPEG images only.";
    }
    return undefined;
  }
  if (!IMAGE_EXTENSIONS.test(file.name)) {
    return "Attach PNG or JPEG images only.";
  }
  return undefined;
}

function nextImageName(file: File, index: number): string {
  const raw = file.name.trim();
  if (raw && raw.toLowerCase() !== "image.png" && raw.toLowerCase() !== "blob") {
    return raw;
  }
  const ext = file.type === "image/jpeg" ? ".jpg" : ".png";
  return `screenshot-${index}${ext}`;
}

function uploadFilename(att: FeedbackAttachment): string {
  if (att.exportBlob.type === "image/png" && !/\.png$/i.test(att.name)) {
    const base = att.name.replace(/\.[^.]+$/, "");
    return `${base || "screenshot"}.png`;
  }
  return att.name;
}

// FeedbackButton is the small "Feedback" button in the corner of every page (#25). Only a
// signed-in person sees it. The message becomes an item in the super-user tracker; the person
// never sees the tracker. The API of the current context (the root or a town) receives it, so
// the server takes the municipality from the path.
export function FeedbackButton() {
  const { me } = useAuth();
  // The dialog is open while this holds the picture of the page, which starts with the click.
  const [screenshot, setScreenshot] = useState<Promise<File | null> | null>(null);
  const open = screenshot !== null;
  // A map legend in the lower right corner (lib/cornerInset.ts): on a wide screen the button
  // sits 12 px above it. On a phone the legend sits higher and the button stays under it.
  const inset = useCornerInset();
  const sheetInset = useBottomSheetInset();
  if (!me) return null;
  function openDialog() {
    // Start before the dialog opens, so the picture shows the page as the person sees it.
    setScreenshot(capturePage().catch((err: unknown) => {
      console.error("feedback: the page screenshot failed:", err);
      reportError(err, { fallbackMessage: "The feedback screenshot failed" });
      return null;
    }));
  }
  const buttonStyle =
    inset > 0 || sheetInset > 0
      ? ({
          ...(inset > 0 ? { "--corner-inset": `${inset}px` } : {}),
          ...(sheetInset > 0 ? { "--sheet-inset": `${sheetInset}px` } : {}),
        } as CSSProperties)
      : undefined;
  return (
    <>
      {!open && (
        <button type="button" onClick={openDialog}
          data-feedback-button="true"
          style={buttonStyle}
          className="fixed bottom-[max(3rem,calc(var(--sheet-inset,0px)+0.75rem))] md:bottom-[max(3rem,calc(var(--corner-inset,0px)+0.75rem))] right-3 z-40 inline-flex min-h-10 items-center gap-1.5 rounded-full border border-slate-300 bg-white/95 px-3 text-sm font-medium text-slate-700 shadow-md hover:bg-slate-50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-slate-500 print:hidden sm:right-4">
          <svg aria-hidden="true" viewBox="0 0 20 20" className="h-4 w-4" fill="none" stroke="currentColor" strokeWidth="1.6">
            <path d="M3.5 4.5h13v9h-7l-4 3v-3h-2z" strokeLinejoin="round" />
          </svg>
          Feedback
        </button>
      )}
      {screenshot && <FeedbackDialog screenshot={screenshot} onClose={() => setScreenshot(null)} />}
    </>
  );
}

function FeedbackDialog({ screenshot, onClose }: { screenshot: Promise<File | null>; onClose: () => void }) {
  const flash = useFlash();
  const brand = useBrand();
  const fe = useFormErrors();
  const [kind, setKind] = useState<Kind>("problem");
  const [message, setMessage] = useState("");
  const [attachments, setAttachments] = useState<FeedbackAttachment[]>([]);
  const [editingId, setEditingId] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [capture, setCapture] = useState<"taking" | "done" | "failed">("taking");
  const messageId = useId();
  const fileInputRef = useRef<HTMLInputElement>(null);
  const objectUrlsRef = useRef<Set<string>>(new Set());
  const attachmentsRef = useRef<FeedbackAttachment[]>([]);
  attachmentsRef.current = attachments;
  const nextSeqRef = useRef(1);

  const trackUrl = useCallback((blob: Blob) => {
    const url = URL.createObjectURL(blob);
    objectUrlsRef.current.add(url);
    return url;
  }, []);

  const releaseUrl = useCallback((url: string) => {
    if (objectUrlsRef.current.has(url)) {
      URL.revokeObjectURL(url);
      objectUrlsRef.current.delete(url);
    }
  }, []);

  useEffect(() => {
    const urls = objectUrlsRef.current;
    return () => {
      for (const url of urls) URL.revokeObjectURL(url);
      urls.clear();
    };
  }, []);

  // The picture of the page is the first image. The person can draw on it or remove it.
  useEffect(() => {
    let active = true;
    void screenshot.then((file) => {
      if (!active) return;
      setCapture(file ? "done" : "failed");
      if (!file || imageProblem(file) || attachmentsRef.current.length >= MAX_IMAGES) return;
      const url = trackUrl(file);
      const next = [{
        id: "fb-page", name: file.name, sourceUrl: url, sourceBlob: file, exportBlob: file,
        previewUrl: url, strokes: [], ofPage: true,
      }, ...attachmentsRef.current];
      attachmentsRef.current = next;
      setAttachments(next);
    });
    return () => { active = false; };
  }, [screenshot, trackUrl]);

  const addFiles = useCallback((files: File[], openFirst: boolean) => {
    if (files.length === 0) return;
    const problems: string[] = [];
    const valid: File[] = [];
    for (const f of files) {
      const problem = imageProblem(f);
      if (problem) problems.push(problem);
      else valid.push(f);
    }

    const prev = attachmentsRef.current;
    const room = MAX_IMAGES - prev.length;
    if (room <= 0) {
      problems.push("Attach at most 5 images.");
    } else {
      const accepted = valid.slice(0, room);
      if (valid.length > room) {
        problems.push("Attach at most 5 images.");
      }
      if (accepted.length > 0) {
        const added = accepted.map((file) => {
          const seq = nextSeqRef.current++;
          const id = `fb-img-${seq}`;
          const sourceUrl = trackUrl(file);
          return {
            id,
            name: nextImageName(file, seq),
            sourceUrl,
            sourceBlob: file,
            exportBlob: file,
            previewUrl: sourceUrl,
            strokes: [],
          };
        });
        const next = [...prev, ...added];
        attachmentsRef.current = next;
        setAttachments(next);
        if (openFirst) {
          setEditingId(added[0].id);
        }
      }
    }

    if (problems.length > 0) {
      fe.setFieldError("images", Array.from(new Set(problems)).join(" "));
    } else {
      fe.clearField("images");
    }
  }, [fe, trackUrl]);

  useEffect(() => {
    if (editingId || busy) return;
    function handlePaste(e: ClipboardEvent) {
      const files: File[] = [];
      const items = e.clipboardData?.items;
      if (items) {
        for (const item of Array.from(items)) {
          if (item.kind === "file") {
            const f = item.getAsFile();
            if (f) files.push(f);
          }
        }
      }
      if (files.length === 0 && e.clipboardData?.files) {
        for (const f of Array.from(e.clipboardData.files)) {
          files.push(f);
        }
      }
      if (files.length === 0) return;
      e.preventDefault();
      addFiles(files, true);
    }
    window.addEventListener("paste", handlePaste);
    return () => window.removeEventListener("paste", handlePaste);
  }, [addFiles, busy, editingId]);

  function removeAttachment(id: string) {
    setAttachments((prev) => {
      const target = prev.find((a) => a.id === id);
      if (target) {
        releaseUrl(target.sourceUrl);
        if (target.previewUrl !== target.sourceUrl) {
          releaseUrl(target.previewUrl);
        }
      }
      return prev.filter((a) => a.id !== id);
    });
    fe.clearField("images");
  }

  function finishAnnotating(id: string, result: { strokes: Stroke[]; blob: Blob }) {
    setAttachments((prev) => prev.map((att) => {
      if (att.id !== id) return att;
      if (att.previewUrl !== att.sourceUrl) {
        releaseUrl(att.previewUrl);
      }
      const nextPreview = result.strokes.length === 0 ? att.sourceUrl : trackUrl(result.blob);
      return {
        ...att,
        strokes: result.strokes,
        exportBlob: result.strokes.length === 0 ? att.sourceBlob : result.blob,
        previewUrl: nextPreview,
      };
    }));
    setEditingId(null);
  }

  async function submit(e: FormEvent) {
    e.preventDefault();
    fe.clearAll();
    if (message.trim() === "") {
      fe.setFieldError("message", "Write your message.");
      return;
    }
    setBusy(true);
    // A person can press Send before the picture is ready. The capture has a time limit.
    await screenshot;
    const images = attachmentsRef.current;
    let sent = false;
    const browser = navigator.userAgent.slice(0, 300);
    if (images.length === 0) {
      await apiCall(() => api.POST("/feedback", {
        body: {
          kind, message, pageUrl: window.location.href, browser,
          screenWidth: window.innerWidth, screenHeight: window.innerHeight,
        },
      }), {
        flash,
        success: "Thank you. We got your message.",
        onSuccess: () => { sent = true; },
        onError: (_status, err) => {
          const field = serverField(err);
          if (field === "message" || field === "kind" || field === "images") {
            fe.setFieldError(field, serverMessage(err) ?? "Check this field.");
            return true;
          }
          return false;
        },
      });
    } else {
      const fd = new FormData();
      fd.append("kind", kind);
      fd.append("message", message);
      fd.append("pageUrl", window.location.href);
      fd.append("browser", browser);
      fd.append("screenWidth", String(window.innerWidth));
      fd.append("screenHeight", String(window.innerHeight));
      for (const att of images) {
        fd.append("images", att.exportBlob, uploadFilename(att));
      }
      const res = await postForm(apiPath("/feedback"), fd);
      if (res.ok) {
        flash.success("Thank you. We got your message.");
        sent = true;
      } else if (res.field === "message" || res.field === "kind" || res.field === "images") {
        fe.setFieldError(res.field, res.message);
      } else {
        flash.error(res.message);
      }
    }
    setBusy(false);
    if (sent) onClose();
  }

  const editingAttachment = editingId ? attachments.find((a) => a.id === editingId) ?? null : null;

  return (
    <Dialog name="Send feedback"
      title={editingAttachment ? "Annotate image" : "Send feedback"}
      busy={busy}
      wide={editingAttachment !== null}
      onClose={editingAttachment ? () => setEditingId(null) : onClose}
      description={editingAttachment ? undefined : "Tell us about a problem or an idea. We also get a picture of this page, its address and the size of your window."}>
      {editingAttachment ? (
        <ImageAnnotator
          src={editingAttachment.sourceUrl}
          sourceBlob={editingAttachment.sourceBlob}
          initialStrokes={editingAttachment.strokes}
          onDone={(result) => finishAnnotating(editingAttachment.id, result)}
          onCancel={() => setEditingId(null)} />
      ) : (
        <form onSubmit={submit} aria-label="Feedback" className="space-y-4">
          <div>
            <span className="mb-1 block text-sm font-medium text-slate-700">Is this a problem or an idea?</span>
            <Segmented label="Is this a problem or an idea?" value={kind} onChange={setKind} brand={brand}
              options={[{ value: "problem", label: "A problem" }, { value: "idea", label: "An idea" }]} />
            <FieldError msg={fe.errors.kind} />
          </div>
          <div>
            <label htmlFor={messageId} className="mb-1 block text-sm font-medium text-slate-700">Your message</label>
            <textarea id={messageId} value={message} aria-invalid={fe.errors.message ? true : undefined} rows={5} maxLength={MAX_MESSAGE} disabled={busy}
              placeholder={kind === "problem" ? "What happened, and what did you expect?" : "What do you want PierKeeper to do?"}
              onChange={(e) => { fe.clearField("message"); setMessage(e.target.value); }}
              className={`w-full rounded-lg border px-3 py-2 text-sm outline-hidden focus:ring-2 focus:ring-slate-400 ${fieldBorder(fe.errors.message)}`} />
            <FieldError msg={fe.errors.message} />
          </div>
          <div className="space-y-2">
            <input ref={fileInputRef} type="file" multiple accept={IMAGE_ACCEPT} className="sr-only" tabIndex={-1} aria-label="Add image"
              onChange={(e) => {
                const chosen = Array.from(e.target.files ?? []);
                e.target.value = "";
                addFiles(chosen, chosen.length === 1);
              }} />
            <div className="flex flex-wrap items-center gap-2">
              <Button type="button" variant="secondary" size="sm" disabled={busy || attachments.length >= MAX_IMAGES}
                onClick={() => fileInputRef.current?.click()}>
                Add image
              </Button>
              <span className="text-xs text-slate-500">Paste a screenshot or add up to 5 PNG or JPEG images, at most 10 MB each.</span>
            </div>
            {capture === "taking" && <p role="status" className="text-sm text-slate-500">Taking a picture of this page…</p>}
            {capture === "failed" && (
              <p role="status" className="text-sm text-slate-600">We could not take a picture of this page. You can paste a screenshot or add an image.</p>
            )}
            {attachments.length > 0 && (
              <ul aria-label="Attached images" className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                {attachments.map((att) => att.ofPage ? (
                  <li key={att.id} className="space-y-2 rounded-lg border border-slate-200 bg-slate-50 p-2 text-sm sm:col-span-2">
                    <button type="button" disabled={busy} onClick={() => setEditingId(att.id)}
                      aria-label="Draw on the picture of this page"
                      className="block w-full overflow-hidden rounded border border-slate-200 bg-white focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-slate-500">
                      <img src={att.previewUrl} alt="This page" className="mx-auto max-h-48 w-full object-contain" />
                    </button>
                    <div className="flex flex-wrap items-center gap-1.5">
                      <p className="mr-auto font-medium text-slate-800">Picture of this page</p>
                      <Button type="button" size="sm" variant="secondary" disabled={busy} onClick={() => setEditingId(att.id)}>
                        Draw on it
                      </Button>
                      <Button type="button" size="sm" variant="secondary" disabled={busy} onClick={() => removeAttachment(att.id)}>
                        Remove <span className="sr-only">the picture of this page</span>
                      </Button>
                    </div>
                  </li>
                ) : (
                  <li key={att.id} className="flex items-center gap-2 rounded-lg border border-slate-200 bg-slate-50 p-2 text-sm">
                    <button type="button" disabled={busy} onClick={() => setEditingId(att.id)}
                      aria-label={`Draw on ${att.name}`}
                      className="shrink-0 overflow-hidden rounded border border-slate-200 bg-white focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-slate-500">
                      <img src={att.previewUrl} alt={att.name} className="h-14 w-14 object-cover" />
                    </button>
                    <div className="min-w-0 flex-1">
                      <p className="truncate font-medium text-slate-800">{att.name}</p>
                      <div className="mt-1 flex flex-wrap gap-1.5">
                        <Button type="button" size="sm" variant="secondary" disabled={busy} onClick={() => setEditingId(att.id)}>
                          Edit <span className="sr-only">{att.name}</span>
                        </Button>
                        <Button type="button" size="sm" variant="secondary" disabled={busy} onClick={() => removeAttachment(att.id)}>
                          Remove <span className="sr-only">{att.name}</span>
                        </Button>
                      </div>
                    </div>
                  </li>
                ))}
              </ul>
            )}
            <FieldError msg={fe.errors.images} />
          </div>
          <div className="flex gap-2">
            <Button disabled={busy}>{busy ? "Sending…" : "Send"}</Button>
            <Button type="button" variant="secondary" disabled={busy} onClick={onClose}>Cancel</Button>
          </div>
        </form>
      )}
    </Dialog>
  );
}
