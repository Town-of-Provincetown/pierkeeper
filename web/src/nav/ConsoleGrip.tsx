import {
  useEffect,
  useId,
  useRef,
  useState,
  type KeyboardEvent,
  type PointerEvent,
  type RefObject,
} from "react";
import {
  CONSOLE_POSITIONS,
  CONSOLE_POSITION_LABELS,
  isDetailOnlyPosition,
  useConsole,
  type ConsolePosition,
} from "./consoleState";

const DRAG_THRESHOLD_PX = 8;

/** Resolves the snap target Console position from pointer coordinates during a grip drag. */
export function resolveSnapTarget(params: {
  clientX: number;
  clientY: number;
  startX: number;
  viewportW: number;
  viewportH: number;
  topOffsetPx: number;
  hasSelectedRecord: boolean;
  currentPosition: ConsolePosition;
}): ConsolePosition {
  const vw = Math.max(1, params.viewportW);
  const availH = Math.max(1, params.viewportH - params.topOffsetPx);
  const ry = (params.clientY - params.topOffsetPx) / availH;
  const rx = params.clientX / vw;
  const dx = params.clientX - params.startX;

  if (ry < 0.14) return "retracted";
  if (
    params.hasSelectedRecord &&
    ry < 0.82 &&
    (rx < 0.28 || (params.currentPosition !== "left" && dx < -80))
  ) {
    return "left";
  }
  if (ry < 0.36) return params.hasSelectedRecord ? "visor" : "half";
  if (ry < 0.72) return "half";
  return "full";
}

function readTopOffsetPx(shellEl: HTMLDivElement | null): number {
  const chartLayer = shellEl?.querySelector('[data-console-chart-layer="1"]');
  if (chartLayer) {
    const top = chartLayer.getBoundingClientRect().top;
    if (Number.isFinite(top) && top > 0) return top;
  }
  return 0;
}

/**
 * Draggable, clickable, and keyboard-accessible Console grip and position selector.
 */
export function ConsoleGrip({
  gripRef,
  shellRef,
}: {
  gripRef: RefObject<HTMLButtonElement | null>;
  shellRef: RefObject<HTMLDivElement | null>;
}) {
  const {
    enabled,
    position,
    previewPosition,
    hasSelectedRecord,
    canUseDetailPosition,
    requestPosition,
    setPreviewPosition,
  } = useConsole();

  const [menuOpen, setMenuOpen] = useState(false);
  const [announcement, setAnnouncement] = useState("");
  const containerRef = useRef<HTMLDivElement>(null);
  const menuRef = useRef<HTMLDivElement>(null);
  const suppressClickRef = useRef(false);
  const suppressTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const dragRef = useRef<{
    pointerId: number;
    startX: number;
    startY: number;
    moved: boolean;
  } | null>(null);
  const helperId = useId();
  const menuId = useId();

  const clearSuppressTimer = () => {
    if (suppressTimerRef.current !== null) {
      clearTimeout(suppressTimerRef.current);
      suppressTimerRef.current = null;
    }
  };

  useEffect(() => {
    return () => {
      if (suppressTimerRef.current !== null) {
        clearTimeout(suppressTimerRef.current);
        suppressTimerRef.current = null;
      }
    };
  }, []);

  useEffect(() => {
    const onWindowKeyDown = (e: globalThis.KeyboardEvent) => {
      if (e.key !== "Escape") return;
      const drag = dragRef.current;
      if (!drag) return;
      e.preventDefault();
      e.stopPropagation();
      dragRef.current = null;
      setPreviewPosition(null);
      clearSuppressTimer();
      suppressClickRef.current = true;
      suppressTimerRef.current = setTimeout(() => {
        suppressClickRef.current = false;
        suppressTimerRef.current = null;
      }, 0);
      try {
        gripRef.current?.releasePointerCapture?.(drag.pointerId);
      } catch {
        // Ignore uncaptured synthetic pointers.
      }
    };
    window.addEventListener("keydown", onWindowKeyDown, true);
    return () => window.removeEventListener("keydown", onWindowKeyDown, true);
  }, [gripRef, setPreviewPosition]);

  useEffect(() => {
    setMenuOpen(false);
  }, [position]);

  useEffect(() => {
    if (!menuOpen) return;
    const onPointerDown = (e: MouseEvent | globalThis.PointerEvent) => {
      if (containerRef.current && !containerRef.current.contains(e.target as Node)) {
        setMenuOpen(false);
      }
    };
    const onFocusIn = (e: FocusEvent) => {
      if (containerRef.current && !containerRef.current.contains(e.target as Node)) {
        setMenuOpen(false);
      }
    };
    const onKeyDown = (e: globalThis.KeyboardEvent) => {
      if (e.key === "Escape") {
        if (document.querySelector('[role="dialog"][aria-modal="true"]')) return;
        e.preventDefault();
        e.stopPropagation();
        setMenuOpen(false);
        gripRef.current?.focus({ preventScroll: true });
      }
    };
    document.addEventListener("mousedown", onPointerDown);
    document.addEventListener("focusin", onFocusIn);
    document.addEventListener("keydown", onKeyDown, true);
    return () => {
      document.removeEventListener("mousedown", onPointerDown);
      document.removeEventListener("focusin", onFocusIn);
      document.removeEventListener("keydown", onKeyDown, true);
    };
  }, [gripRef, menuOpen]);

  if (!enabled) return null;

  const choosePosition = (next: ConsolePosition) => {
    const fromMenu = menuOpen || (menuRef.current?.contains(document.activeElement) ?? false);
    if (isDetailOnlyPosition(next) && !canUseDetailPosition) {
      setAnnouncement("Select a record first.");
      requestPosition("half");
      if (fromMenu) {
        setMenuOpen(false);
        queueMicrotask(() => gripRef.current?.focus({ preventScroll: true }));
      }
      return;
    }
    setMenuOpen(false);
    requestPosition(next);
    setAnnouncement(`Console ${CONSOLE_POSITION_LABELS[next]}.`);
    if (fromMenu) {
      queueMicrotask(() => gripRef.current?.focus({ preventScroll: true }));
    }
  };

  const onGripPointerDown = (e: PointerEvent<HTMLButtonElement>) => {
    if (e.pointerType === "mouse" && e.button !== 0) return;
    e.stopPropagation();
    clearSuppressTimer();
    suppressClickRef.current = false;
    try {
      e.currentTarget.setPointerCapture?.(e.pointerId);
    } catch {
      // Synthetic pointer events in tests may not hold an active pointer id.
    }
    dragRef.current = {
      pointerId: e.pointerId,
      startX: e.clientX,
      startY: e.clientY,
      moved: false,
    };
  };

  const onGripPointerMove = (e: PointerEvent<HTMLButtonElement>) => {
    const drag = dragRef.current;
    if (!drag || drag.pointerId !== e.pointerId) return;
    const dx = e.clientX - drag.startX;
    const dy = e.clientY - drag.startY;
    if (!drag.moved && Math.hypot(dx, dy) < DRAG_THRESHOLD_PX) return;
    drag.moved = true;
    setMenuOpen(false);
    const target = resolveSnapTarget({
      clientX: e.clientX,
      clientY: e.clientY,
      startX: drag.startX,
      viewportW: window.innerWidth || 1024,
      viewportH: window.innerHeight || 768,
      topOffsetPx: readTopOffsetPx(shellRef.current),
      hasSelectedRecord,
      currentPosition: position,
    });
    setPreviewPosition(target);
  };

  const onGripPointerUp = (e: PointerEvent<HTMLButtonElement>) => {
    const drag = dragRef.current;
    if (!drag || drag.pointerId !== e.pointerId) return;
    dragRef.current = null;
    try {
      e.currentTarget.releasePointerCapture?.(e.pointerId);
    } catch {
      // Synthetic pointer events in tests may not hold an active pointer capture.
    }
    if (!drag.moved) {
      setPreviewPosition(null);
      if (e.pointerType === "touch") {
        clearSuppressTimer();
        suppressClickRef.current = true;
        suppressTimerRef.current = setTimeout(() => {
          suppressClickRef.current = false;
          suppressTimerRef.current = null;
        }, 500);
        setMenuOpen((o) => !o);
      }
      return;
    }
    clearSuppressTimer();
    suppressClickRef.current = true;
    suppressTimerRef.current = setTimeout(() => {
      suppressClickRef.current = false;
      suppressTimerRef.current = null;
    }, 0);
    const target = resolveSnapTarget({
      clientX: e.clientX,
      clientY: e.clientY,
      startX: drag.startX,
      viewportW: window.innerWidth || 1024,
      viewportH: window.innerHeight || 768,
      topOffsetPx: readTopOffsetPx(shellRef.current),
      hasSelectedRecord,
      currentPosition: position,
    });
    setPreviewPosition(null);
    requestPosition(target);
    setAnnouncement(`Console ${CONSOLE_POSITION_LABELS[target]}.`);
  };

  const onGripPointerCancel = (e: PointerEvent<HTMLButtonElement>) => {
    const drag = dragRef.current;
    if (!drag || drag.pointerId !== e.pointerId) return;
    dragRef.current = null;
    clearSuppressTimer();
    suppressClickRef.current = false;
    try {
      e.currentTarget.releasePointerCapture?.(e.pointerId);
    } catch {
      // Ignore uncaptured synthetic pointers.
    }
    setPreviewPosition(null);
  };

  const onGripClick = () => {
    if (suppressClickRef.current) {
      clearSuppressTimer();
      suppressClickRef.current = false;
      return;
    }
    setMenuOpen((o) => !o);
  };

  const focusMenuButton = (which: "first" | "last") => {
    const buttons = Array.from(
      menuRef.current?.querySelectorAll<HTMLButtonElement>("button:not(:disabled)") ?? [],
    );
    if (buttons.length === 0) return;
    const target = which === "first" ? buttons[0] : buttons[buttons.length - 1];
    target?.focus();
  };

  const onGripKeyDown = (e: KeyboardEvent<HTMLButtonElement>) => {
    if (menuOpen) {
      switch (e.key) {
        case "ArrowDown":
        case "ArrowRight":
        case "Home":
          e.preventDefault();
          focusMenuButton("first");
          return;
        case "ArrowUp":
        case "ArrowLeft":
        case "End":
          e.preventDefault();
          focusMenuButton("last");
          return;
      }
    }
    switch (e.key) {
      case "Enter":
      case " ": {
        clearSuppressTimer();
        suppressClickRef.current = false;
        break;
      }
      case "ArrowDown": {
        e.preventDefault();
        const next: ConsolePosition =
          position === "retracted"
            ? canUseDetailPosition
              ? "visor"
              : "half"
            : position === "visor" || position === "left"
              ? "half"
              : "full";
        choosePosition(next);
        break;
      }
      case "ArrowUp": {
        e.preventDefault();
        const next: ConsolePosition =
          position === "full"
            ? "half"
            : position === "half"
              ? canUseDetailPosition
                ? "visor"
                : "retracted"
              : "retracted";
        choosePosition(next);
        break;
      }
      case "ArrowLeft": {
        e.preventDefault();
        if (canUseDetailPosition) {
          choosePosition("left");
        } else {
          setAnnouncement("Select a record first.");
          if (position === "retracted") requestPosition("half");
        }
        break;
      }
      case "ArrowRight": {
        e.preventDefault();
        if (position === "left") {
          choosePosition("half");
        }
        break;
      }
      case "Home": {
        e.preventDefault();
        choosePosition("retracted");
        break;
      }
      case "End": {
        e.preventDefault();
        choosePosition("full");
        break;
      }
    }
  };

  const onMenuKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    const buttons = Array.from(
      menuRef.current?.querySelectorAll<HTMLButtonElement>("button:not(:disabled)") ?? [],
    );
    if (buttons.length === 0) return;
    const currentIdx = buttons.indexOf(document.activeElement as HTMLButtonElement);
    if (e.key === "ArrowDown" || e.key === "ArrowRight") {
      e.preventDefault();
      buttons[(currentIdx + 1 + buttons.length) % buttons.length]?.focus();
    } else if (e.key === "ArrowUp" || e.key === "ArrowLeft") {
      e.preventDefault();
      buttons[(currentIdx - 1 + buttons.length) % buttons.length]?.focus();
    } else if (e.key === "Home") {
      e.preventDefault();
      buttons[0]?.focus();
    } else if (e.key === "End") {
      e.preventDefault();
      buttons[buttons.length - 1]?.focus();
    }
  };

  const popoverPlacement =
    position === "full"
      ? "bottom-full mb-2 left-1/2 -translate-x-1/2"
      : position === "left"
        ? "top-full mt-2 right-0 md:left-0 md:right-auto"
        : "top-full mt-2 left-1/2 -translate-x-1/2";

  return (
    <>
      {previewPosition && (
        <div
          aria-hidden="true"
          data-console-preview-ghost="true"
          data-console-preview-position={previewPosition}
          className="pointer-events-none fixed z-25 flex items-center justify-center border-2 border-dashed border-tideline-magenta bg-tideline-shoal/35 transition-all duration-150 motion-reduce:transition-none print:hidden"
        >
          <span className="rounded-full border border-tideline-line bg-tideline-paper px-3 py-1 text-xs font-semibold text-tideline-abyss shadow-sm">
            {CONSOLE_POSITION_LABELS[previewPosition]}
          </span>
        </div>
      )}

      <div
        ref={containerRef}
        data-console-grip-anchor="true"
        data-console-grip-position={position}
        className="fixed z-[28] flex items-center print:hidden"
      >
        <div className="inline-flex items-center overflow-hidden rounded-full border border-tideline-line bg-tideline-paper shadow-md">
          <button
            ref={gripRef}
            type="button"
            role="button"
            data-console-grip="true"
            aria-haspopup="true"
            aria-expanded={menuOpen}
            aria-controls={menuId}
            aria-description={CONSOLE_POSITION_LABELS[position]}
            onPointerDown={onGripPointerDown}
            onPointerMove={onGripPointerMove}
            onPointerUp={onGripPointerUp}
            onPointerCancel={onGripPointerCancel}
            onClick={onGripClick}
            onKeyDown={onGripKeyDown}
            className="touch-none inline-flex min-h-11 items-center gap-2 px-3.5 text-sm font-semibold text-tideline-abyss hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-tideline-magenta"
          >
            <span aria-hidden="true" className="flex flex-col gap-0.5">
              <span className="block h-0.5 w-4 rounded-full bg-tideline-slate" />
              <span className="block h-0.5 w-4 rounded-full bg-tideline-slate" />
            </span>
            <span>Console</span>
            <svg
              width="16"
              height="16"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              strokeWidth="2"
              strokeLinecap="round"
              strokeLinejoin="round"
              aria-hidden="true"
              className="text-tideline-slate"
            >
              <path d={position === "full" ? "M6 15l6-6 6 6" : "M6 9l6 6 6-6"} />
            </svg>
          </button>
        </div>

        {menuOpen && (
          <div
            ref={menuRef}
            id={menuId}
            role="region"
            aria-label="Console positions"
            onKeyDown={onMenuKeyDown}
            className={`absolute z-40 w-48 rounded-xl border border-tideline-line bg-tideline-paper p-1.5 shadow-lg ${popoverPlacement}`}
          >
            <div className="flex flex-col gap-0.5">
              {CONSOLE_POSITIONS.map((pos) => {
                const disabled = isDetailOnlyPosition(pos) && !canUseDetailPosition;
                const active = position === pos;
                return (
                  <button
                    key={pos}
                    type="button"
                    disabled={disabled}
                    aria-disabled={disabled}
                    aria-pressed={active}
                    aria-describedby={disabled ? helperId : undefined}
                    onClick={() => choosePosition(pos)}
                    className={`flex min-h-11 w-full items-center justify-between rounded-lg px-3 py-2 text-left text-sm font-medium focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-tideline-magenta ${
                      disabled
                        ? "cursor-not-allowed text-tideline-muted opacity-60"
                        : active
                          ? "bg-tideline-fog font-semibold text-tideline-abyss"
                          : "text-tideline-abyss hover:bg-tideline-fog"
                    }`}
                  >
                    <span>{CONSOLE_POSITION_LABELS[pos]}</span>
                    {active && (
                      <span aria-hidden="true" className="text-tideline-magenta">
                        ✓
                      </span>
                    )}
                  </button>
                );
              })}
            </div>
            {!canUseDetailPosition && (
              <p id={helperId} className="mt-1 border-t border-tideline-line px-2.5 pt-1.5 text-xs text-tideline-slate">
                Select a record first.
              </p>
            )}
          </div>
        )}

        <div role="status" aria-live="polite" className="sr-only">
          {announcement}
        </div>
      </div>
    </>
  );
}
