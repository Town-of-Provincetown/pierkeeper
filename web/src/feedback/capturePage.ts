import { snapshotMaps } from "../map/mapSnapshots";

// The longest side of the picture. The drawing tool uses the same limit (ImageAnnotator).
const MAX_SIDE = 2048;
const TIMEOUT_MS = 10_000;
const CANVAS_MARK = "data-capture-canvas";

// The dialog opens while the capture runs, so the picture leaves it out, and its button too.
const LEFT_OUT = "[data-dialog-root], [data-feedback-button]";
// Secrets that a page shows in the clear. Mark a new one with data-screenshot-hide.
const HIDDEN = "[data-screenshot-hide], input[type=password], input[autocomplete=one-time-code]";

/**
 * Take a picture of the part of the page that the person sees, as a PNG file. The browser
 * draws the page again from its elements, so there is no permission prompt and nothing
 * outside PierKeeper is in the picture. Frames from another site (Stripe) stay empty.
 *
 * Call it in the click handler, before the page changes: the maps are copied at once.
 */
export async function capturePage(): Promise<File> {
  const marked = Array.from(snapshotMaps(), ([source, picture], i) => {
    source.setAttribute(CANVAS_MARK, String(i));
    return { source, picture };
  });
  const width = window.innerWidth;
  const height = window.innerHeight;
  try {
    // Loaded on the first use only: it is large, and most visits send no feedback.
    const { default: html2canvas } = await import("html2canvas-pro");
    const canvas = await html2canvas(document.body, {
      x: window.scrollX,
      y: window.scrollY,
      width,
      height,
      windowWidth: width,
      windowHeight: height,
      scale: Math.min(window.devicePixelRatio || 1, 2, MAX_SIDE / Math.max(width, height)),
      useCORS: true,
      logging: false,
      signal: AbortSignal.timeout(TIMEOUT_MS),
      ignoreElements: (el) => el.matches(LEFT_OUT),
      onclone: (doc) => {
        marked.forEach(({ picture }, i) => {
          const copy = doc.querySelector<HTMLCanvasElement>(`canvas[${CANVAS_MARK}="${i}"]`);
          copy?.getContext("2d")?.drawImage(picture, 0, 0);
        });
        hideSecrets(doc);
      },
    });
    const blob = await new Promise<Blob | null>((resolve) => canvas.toBlob(resolve, "image/png"));
    if (!blob) throw new Error("The browser made no picture of the page.");
    return new File([blob], "page-screenshot.png", { type: "image/png" });
  } finally {
    for (const { source } of marked) source.removeAttribute(CANVAS_MARK);
  }
}

/** Cover each secret in the copy of the page. The page itself does not change. */
export function hideSecrets(doc: Document) {
  for (const el of doc.querySelectorAll<HTMLElement>(HIDDEN)) {
    if (el.tagName === "INPUT") {
      (el as HTMLInputElement).value = "";
      (el as HTMLInputElement).placeholder = "Hidden";
      continue;
    }
    if (el.tagName === "IMG") {
      el.style.visibility = "hidden";
      continue;
    }
    el.textContent = "Hidden";
  }
}
