import { useEffect, useSyncExternalStore, type RefObject } from "react";

// The lower right corner of the screen holds the feedback button (#25). A map legend or narrow
// bottom sheet registers itself here so the button moves above it without covering it.

function createInsetChannel() {
  let value = 0;
  const entries = new Map<symbol, number>();
  const listeners = new Set<() => void>();

  function recompute() {
    let max = 0;
    for (const v of entries.values()) {
      if (v > max) max = v;
    }
    if (max === value) return;
    value = max;
    for (const l of listeners) l();
  }

  function setEntry(key: symbol, next: number) {
    entries.set(key, next);
    recompute();
  }

  function removeEntry(key: symbol) {
    entries.delete(key);
    recompute();
  }

  function subscribe(l: () => void) {
    listeners.add(l);
    return () => listeners.delete(l);
  }

  function useInset(): number {
    return useSyncExternalStore(subscribe, () => value, () => 0);
  }

  function useObstacle(ref: RefObject<HTMLElement | null>, measureValue: (el: HTMLElement) => number) {
    useEffect(() => {
      const el = ref.current;
      if (!el) return;
      const key = Symbol();
      const measure = () => setEntry(key, measureValue(el));
      measure();
      const ro = typeof ResizeObserver === "function" ? new ResizeObserver(measure) : null;
      ro?.observe(el);
      window.addEventListener("resize", measure);
      return () => {
        ro?.disconnect();
        window.removeEventListener("resize", measure);
        removeEntry(key);
      };
    }, [ref, measureValue]);
  }

  return { useInset, useObstacle };
}

const cornerChannel = createInsetChannel();
const bottomSheetChannel = createInsetChannel();

const FEEDBACK_RIGHT_COLUMN_REM = 11;

function rootFontSizePx(): number {
  if (typeof document === "undefined" || typeof getComputedStyle !== "function") return 16;
  const parsed = parseFloat(getComputedStyle(document.documentElement).fontSize);
  return Number.isFinite(parsed) && parsed > 0 ? parsed : 16;
}

const CONSOLE_PANEL_SELECTOR = '[data-console-panel="true"]';

// Obstacles inside the Console panel do not sit at the bottom edge of the window.
function isInsideConsolePanel(el: HTMLElement): boolean {
  return el.closest(CONSOLE_PANEL_SELECTOR) !== null;
}

const measureCorner = (el: HTMLElement) => {
  if (isInsideConsolePanel(el)) return 0;
  const rect = el.getBoundingClientRect();
  if (rect.width === 0 && rect.height === 0) return 0;
  return Math.max(0, Math.ceil(window.innerHeight - rect.top));
};

const measureBottomSheet = (el: HTMLElement) => {
  if (isInsideConsolePanel(el)) return 0;
  if (window.innerWidth >= 768) return 0;
  const rect = el.getBoundingClientRect();
  if (rect.width === 0 && rect.height === 0) return 0;
  if (rect.right > 0 && window.innerWidth - rect.right >= FEEDBACK_RIGHT_COLUMN_REM * rootFontSizePx()) {
    return 0;
  }
  return Math.max(0, Math.ceil(window.innerHeight - rect.top));
};

/** The distance in CSS pixels from the bottom of the window to the top of the obstacle in the
 *  lower right corner. 0 when there is none. */
export const useCornerInset = cornerChannel.useInset;

/** Registers the element as the obstacle in the lower right corner while it is mounted. */
export function useCornerObstacle(ref: RefObject<HTMLElement | null>) {
  cornerChannel.useObstacle(ref, measureCorner);
}

/** The distance in CSS pixels from the bottom of a narrow window to the top of an open bottom sheet. */
export const useBottomSheetInset = bottomSheetChannel.useInset;

/** Registers a bottom sheet on narrow viewports so floating controls clear its top edge. */
export function useBottomSheetObstacle(ref: RefObject<HTMLElement | null>) {
  bottomSheetChannel.useObstacle(ref, measureBottomSheet);
}
