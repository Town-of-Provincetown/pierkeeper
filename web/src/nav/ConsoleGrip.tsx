import {
  useEffect,
  useRef,
  useState,
  type KeyboardEvent,
  type PointerEvent,
  type RefObject,
} from "react";
import {
  CONSOLE_POSITION_LABELS,
  isDetailOnlyPosition,
  isSidePosition,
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
  const fromSide = isSidePosition(params.currentPosition);

  if (ry < 0.14) return "retracted";
  if (params.hasSelectedRecord && ry < 0.82) {
    if (rx < 0.28 || (!fromSide && dx < -80)) return "left";
    if (rx > 0.72 || (!fromSide && dx > 80)) return "right";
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

/** Sets or clears the live drag point that the shell CSS uses to move the panel with the pointer. */
function setDragPoint(shellEl: HTMLDivElement | null, point: { x: number; y: number } | null) {
  if (!shellEl) return;
  if (point) {
    shellEl.dataset.consoleDragging = "true";
    shellEl.style.setProperty("--console-drag-x", `${Math.round(point.x)}px`);
    shellEl.style.setProperty("--console-drag-y", `${Math.round(point.y)}px`);
  } else {
    delete shellEl.dataset.consoleDragging;
    shellEl.style.removeProperty("--console-drag-x");
    shellEl.style.removeProperty("--console-drag-y");
  }
}

/** Returns the position that a click on the grip opens: it opens a retracted Console and retracts an open one. */
export function gripTogglePosition(
  position: ConsolePosition,
  canUseDetailPosition: boolean,
): ConsolePosition {
  if (position !== "retracted") return "retracted";
  return canUseDetailPosition ? "visor" : "half";
}

/**
 * The draggable Console tab. A drag moves the tab and the panel with the pointer and snaps to the
 * nearest position on release. A click opens or retracts the Console. The one-click position
 * buttons are in the top bar (`ConsolePositionButtons`).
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

  const [announcement, setAnnouncement] = useState("");
  const [dragPoint, setDragPointState] = useState<{ x: number; y: number } | null>(null);
  const suppressClickRef = useRef(false);
  const suppressTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const dragRef = useRef<{
    pointerId: number;
    startX: number;
    startY: number;
    moved: boolean;
  } | null>(null);

  const clearSuppressTimer = () => {
    if (suppressTimerRef.current !== null) {
      clearTimeout(suppressTimerRef.current);
      suppressTimerRef.current = null;
    }
  };

  const suppressNextClick = (ms: number) => {
    clearSuppressTimer();
    suppressClickRef.current = true;
    suppressTimerRef.current = setTimeout(() => {
      suppressClickRef.current = false;
      suppressTimerRef.current = null;
    }, ms);
  };

  const endDragVisuals = () => {
    setDragPointState(null);
    setDragPoint(shellRef.current, null);
  };

  useEffect(() => {
    const shellEl = shellRef.current;
    return () => {
      if (suppressTimerRef.current !== null) {
        clearTimeout(suppressTimerRef.current);
        suppressTimerRef.current = null;
      }
      setDragPoint(shellEl, null);
    };
  }, [shellRef]);

  useEffect(() => {
    const onWindowKeyDown = (e: globalThis.KeyboardEvent) => {
      if (e.key !== "Escape") return;
      const drag = dragRef.current;
      if (!drag) return;
      e.preventDefault();
      e.stopPropagation();
      dragRef.current = null;
      setPreviewPosition(null);
      setDragPointState(null);
      setDragPoint(shellRef.current, null);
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
  }, [gripRef, shellRef, setPreviewPosition]);

  if (!enabled) return null;

  const choosePosition = (next: ConsolePosition) => {
    if (isDetailOnlyPosition(next) && !canUseDetailPosition) {
      setAnnouncement("Select a record first.");
      requestPosition("half");
      return;
    }
    requestPosition(next);
    setAnnouncement(`Console ${CONSOLE_POSITION_LABELS[next]}.`);
  };

  // A click opens Visor for a selected record, and Half otherwise.
  const toggle = () => choosePosition(gripTogglePosition(position, hasSelectedRecord));

  const snapTarget = (clientX: number, clientY: number, startX: number) =>
    resolveSnapTarget({
      clientX,
      clientY,
      startX,
      viewportW: window.innerWidth || 1024,
      viewportH: window.innerHeight || 768,
      topOffsetPx: readTopOffsetPx(shellRef.current),
      // Every position is a drop target, with or without a record (#843).
      hasSelectedRecord: canUseDetailPosition,
      currentPosition: position,
    });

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
    const point = { x: e.clientX, y: e.clientY };
    setDragPointState(point);
    setDragPoint(shellRef.current, point);
    setPreviewPosition(snapTarget(e.clientX, e.clientY, drag.startX));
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
        // A touch tap can arrive with no trailing click. Toggle here and ignore a late click.
        suppressNextClick(500);
        toggle();
      }
      return;
    }
    suppressNextClick(0);
    const target = snapTarget(e.clientX, e.clientY, drag.startX);
    endDragVisuals();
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
    endDragVisuals();
    setPreviewPosition(null);
  };

  const onGripClick = () => {
    if (suppressClickRef.current) {
      clearSuppressTimer();
      suppressClickRef.current = false;
      return;
    }
    toggle();
  };

  const onGripKeyDown = (e: KeyboardEvent<HTMLButtonElement>) => {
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
            ? hasSelectedRecord
              ? "visor"
              : "half"
            : position === "visor" || isSidePosition(position)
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
              ? hasSelectedRecord
                ? "visor"
                : "retracted"
              : "retracted";
        choosePosition(next);
        break;
      }
      case "ArrowLeft":
      case "ArrowRight": {
        e.preventDefault();
        const side: ConsolePosition = e.key === "ArrowLeft" ? "left" : "right";
        const other: ConsolePosition = side === "left" ? "right" : "left";
        if (position === other) {
          choosePosition("half");
        } else if (canUseDetailPosition) {
          choosePosition(side);
        } else {
          setAnnouncement("Select a record first.");
          if (position === "retracted") requestPosition("half");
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

  const dragging = dragPoint !== null;
  const shownPosition = dragging && previewPosition ? previewPosition : position;
  const label = dragging && previewPosition ? CONSOLE_POSITION_LABELS[previewPosition] : "Console";

  return (
    <>
      {previewPosition && (
        <div
          aria-hidden="true"
          data-console-preview-ghost="true"
          data-console-preview-position={previewPosition}
          className="pointer-events-none fixed z-25 flex items-center justify-center rounded-xl border-[3px] border-tideline-magenta bg-tideline-magenta/5 transition-all duration-150 motion-reduce:transition-none print:hidden"
        >
          <span className="rounded-full border border-tideline-line bg-tideline-paper px-3 py-1 text-xs font-semibold text-tideline-abyss shadow-sm">
            {CONSOLE_POSITION_LABELS[previewPosition]}
          </span>
        </div>
      )}

      <div
        data-console-grip-anchor="true"
        data-console-grip-position={position}
        data-console-grip-dragging={dragging ? "true" : undefined}
        style={dragging ? { left: dragPoint.x, top: dragPoint.y } : undefined}
        className="fixed z-[31] flex items-center print:hidden"
      >
        <button
          ref={gripRef}
          type="button"
          data-console-grip="true"
          aria-label="Console"
          aria-description={`${CONSOLE_POSITION_LABELS[position]}. Drag to move the Console, or click to ${
            position === "retracted" ? "open" : "retract"
          } it.`}
          aria-expanded={position !== "retracted"}
          onPointerDown={onGripPointerDown}
          onPointerMove={onGripPointerMove}
          onPointerUp={onGripPointerUp}
          onPointerCancel={onGripPointerCancel}
          onClick={onGripClick}
          onKeyDown={onGripKeyDown}
          className={`touch-none inline-flex min-h-11 min-w-36 select-none items-center justify-center gap-3 rounded-full border border-[#34484D] bg-tideline-abyss px-4 text-sm font-semibold text-tideline-paper shadow-[0_0_0_3px_rgb(255_255_255/65%),0_5px_14px_rgb(13_27_30/10%)] transition-[background-color,box-shadow,transform] duration-150 hover:bg-[#243A40] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta motion-reduce:transition-none ${
            dragging
              ? "scale-[1.03] cursor-grabbing shadow-[0_0_0_3px_rgb(255_255_255/65%),0_8px_27px_rgb(13_27_30/25%)]"
              : "cursor-grab"
          }`}
        >
          <PositionIcon position={shownPosition} />
          <span>{label}</span>
          <span aria-hidden="true" className="flex flex-col gap-0.5">
            <span className="block h-0.5 w-3.5 rounded-full bg-tideline-paper/70" />
            <span className="block h-0.5 w-3.5 rounded-full bg-tideline-paper/70" />
          </span>
        </button>

        <div role="status" aria-live="polite" className="sr-only">
          {announcement}
        </div>
      </div>
    </>
  );
}

/** A small screen picture that shows where a Console position puts the panel. */
export function PositionIcon({ position, size = 20 }: { position: ConsolePosition; size?: number }) {
  const fill: Record<ConsolePosition, { x: number; y: number; w: number; h: number }> = {
    retracted: { x: 4, y: 5, w: 16, h: 1.5 },
    visor: { x: 4, y: 5, w: 16, h: 4 },
    half: { x: 4, y: 5, w: 16, h: 7 },
    full: { x: 4, y: 5, w: 16, h: 14 },
    left: { x: 4, y: 5, w: 6.4, h: 14 },
    right: { x: 13.6, y: 5, w: 6.4, h: 14 },
  };
  const f = fill[position];
  return (
    <svg aria-hidden="true" width={size} height={size} viewBox="0 0 24 24" fill="none" className="shrink-0">
      <rect x="1.5" y="2.5" width="21" height="19" rx="3.5" stroke="currentColor" strokeWidth="1.65" />
      <rect x={f.x} y={f.y} width={f.w} height={f.h} rx="1" fill="currentColor" />
    </svg>
  );
}
