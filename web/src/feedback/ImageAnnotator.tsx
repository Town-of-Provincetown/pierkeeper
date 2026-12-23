import { useCallback, useEffect, useRef, useState, type PointerEvent as ReactPointerEvent } from "react";
import { Button } from "../ui/Button";

export type DrawTool = "pen" | "arrow" | "rect";
export type StrokeWidth = "thin" | "medium" | "thick";

export type Point = { x: number; y: number };

export type Stroke = {
  tool: DrawTool;
  color: string;
  width: StrokeWidth;
  points: Point[];
};

const MAX_CANVAS_SIDE = 2048;
const DEFAULT_WIDTH = 800;
const DEFAULT_HEIGHT = 600;

const TOOLS: { value: DrawTool; label: string }[] = [
  { value: "pen", label: "Pen" },
  { value: "arrow", label: "Arrow" },
  { value: "rect", label: "Rectangle" },
];

const COLORS: { value: string; label: string }[] = [
  { value: "#dc2626", label: "Red" },
  { value: "#2563eb", label: "Blue" },
  { value: "#16a34a", label: "Green" },
  { value: "#eab308", label: "Yellow" },
  { value: "#0f172a", label: "Black" },
  { value: "#ffffff", label: "White" },
];

const WIDTHS: { value: StrokeWidth; label: string; factor: number }[] = [
  { value: "thin", label: "Thin", factor: 0.004 },
  { value: "medium", label: "Medium", factor: 0.008 },
  { value: "thick", label: "Thick", factor: 0.014 },
];

/** Compute line thickness in canvas pixels so lines stay clear on small and large images. */
export function strokePx(width: StrokeWidth, canvasWidth: number, canvasHeight: number): number {
  const entry = WIDTHS.find((w) => w.value === width) ?? WIDTHS[1];
  const base = Math.max(canvasWidth, canvasHeight, 400);
  return Math.max(2, Math.round(base * entry.factor));
}

/** Draw one completed or active stroke onto a 2D canvas context. */
export function drawStroke(ctx: CanvasRenderingContext2D, stroke: Stroke, canvasWidth: number, canvasHeight: number) {
  if (stroke.points.length === 0) return;
  const lineWidth = strokePx(stroke.width, canvasWidth, canvasHeight);
  ctx.save();
  ctx.strokeStyle = stroke.color;
  ctx.fillStyle = stroke.color;
  ctx.lineWidth = lineWidth;
  ctx.lineCap = "round";
  ctx.lineJoin = "round";

  const start = stroke.points[0];
  const end = stroke.points[stroke.points.length - 1];

  if (stroke.tool === "pen") {
    if (stroke.points.length === 1) {
      ctx.beginPath();
      ctx.arc(start.x, start.y, lineWidth / 2, 0, Math.PI * 2);
      ctx.fill();
    } else {
      ctx.beginPath();
      ctx.moveTo(start.x, start.y);
      for (let i = 1; i < stroke.points.length; i++) {
        ctx.lineTo(stroke.points[i].x, stroke.points[i].y);
      }
      ctx.stroke();
    }
    ctx.restore();
    return;
  }

  if (stroke.tool === "rect") {
    ctx.strokeRect(start.x, start.y, end.x - start.x, end.y - start.y);
    ctx.restore();
    return;
  }

  // Arrow: draw the shaft and two angled wings when the stroke spans at least 2 pixels.
  const dx = end.x - start.x;
  const dy = end.y - start.y;
  const len = Math.hypot(dx, dy);
  ctx.beginPath();
  ctx.moveTo(start.x, start.y);
  ctx.lineTo(end.x, end.y);
  if (len >= 2) {
    const angle = Math.atan2(dy, dx);
    const head = Math.max(12, lineWidth * 3.5);
    const spread = Math.PI / 6;
    ctx.moveTo(end.x, end.y);
    ctx.lineTo(end.x - head * Math.cos(angle - spread), end.y - head * Math.sin(angle - spread));
    ctx.moveTo(end.x, end.y);
    ctx.lineTo(end.x - head * Math.cos(angle + spread), end.y - head * Math.sin(angle + spread));
  }
  ctx.stroke();
  ctx.restore();
}

/**
 * The canvas pixel under the pointer. The canvas uses object-contain, so a tall picture (a
 * phone screen) has empty bands beside it, and a wide one has bands above and below.
 */
export function pointInPicture(
  box: { left: number; top: number; width: number; height: number },
  canvas: { width: number; height: number },
  clientX: number,
  clientY: number,
): Point {
  const scale = Math.min(box.width / canvas.width, box.height / canvas.height);
  return {
    x: (clientX - box.left - (box.width - canvas.width * scale) / 2) / scale,
    y: (clientY - box.top - (box.height - canvas.height * scale) / 2) / scale,
  };
}

function fitDimensions(naturalWidth: number, naturalHeight: number): { width: number; height: number } {
  const maxDim = Math.max(naturalWidth, naturalHeight);
  if (maxDim <= MAX_CANVAS_SIDE) return { width: naturalWidth, height: naturalHeight };
  const scale = MAX_CANVAS_SIDE / maxDim;
  return {
    width: Math.max(1, Math.round(naturalWidth * scale)),
    height: Math.max(1, Math.round(naturalHeight * scale)),
  };
}

function exportCanvasPng(canvas: HTMLCanvasElement, fallback: Blob): Promise<Blob> {
  return new Promise((resolve) => {
    if (typeof canvas.toBlob !== "function") {
      resolve(fallback);
      return;
    }
    canvas.toBlob((blob) => resolve(blob ?? fallback), "image/png");
  });
}

/**
 * Interactive canvas editor for feedback screenshots (#434).
 * Uses Pointer Events for mouse and touch input, with no nested form elements.
 */
export function ImageAnnotator({
  src,
  sourceBlob,
  initialStrokes,
  onDone,
  onCancel,
}: {
  src: string;
  sourceBlob: Blob;
  initialStrokes: Stroke[];
  onDone: (result: { strokes: Stroke[]; blob: Blob }) => void;
  onCancel: () => void;
}) {
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const imageRef = useRef<HTMLImageElement | null>(null);
  const activeStrokeRef = useRef<Stroke | null>(null);
  const activePointerRef = useRef<number | null>(null);

  const [tool, setTool] = useState<DrawTool>("pen");
  const [color, setColor] = useState<string>(COLORS[0].value);
  const [width, setWidth] = useState<StrokeWidth>("medium");
  const [strokes, setStrokes] = useState<Stroke[]>(initialStrokes);
  const [canvasSize, setCanvasSize] = useState<{ width: number; height: number }>({
    width: DEFAULT_WIDTH,
    height: DEFAULT_HEIGHT,
  });
  const [imageReady, setImageReady] = useState(0);
  const [exporting, setExporting] = useState(false);

  const redraw = useCallback(
    (extra?: Stroke | null) => {
      const canvas = canvasRef.current;
      if (!canvas) return;
      const ctx = canvas.getContext("2d");
      if (!ctx) return;
      ctx.clearRect(0, 0, canvas.width, canvas.height);
      const img = imageRef.current;
      if (img && img.complete && img.naturalWidth > 0) {
        ctx.drawImage(img, 0, 0, canvas.width, canvas.height);
      } else {
        ctx.fillStyle = "#f8fafc";
        ctx.fillRect(0, 0, canvas.width, canvas.height);
      }
      for (const s of strokes) {
        drawStroke(ctx, s, canvas.width, canvas.height);
      }
      if (extra) {
        drawStroke(ctx, extra, canvas.width, canvas.height);
      }
    },
    [strokes],
  );

  useEffect(() => {
    let active = true;
    const img = new Image();
    img.onload = () => {
      if (!active) return;
      imageRef.current = img;
      if (img.naturalWidth > 0 && img.naturalHeight > 0) {
        setCanvasSize(fitDimensions(img.naturalWidth, img.naturalHeight));
      }
      setImageReady((v) => v + 1);
    };
    img.src = src;
    imageRef.current = img;
    return () => {
      active = false;
    };
  }, [src]);

  useEffect(() => {
    redraw(activeStrokeRef.current);
  }, [redraw, canvasSize, imageReady]);

  useEffect(() => {
    function onKeyDown(e: KeyboardEvent) {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "z" && !e.shiftKey) {
        e.preventDefault();
        setStrokes((prev) => prev.slice(0, -1));
      }
    }
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, []);

  function canvasPoint(e: ReactPointerEvent<HTMLCanvasElement>): Point {
    const canvas = e.currentTarget;
    const rect = canvas.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) {
      return { x: e.clientX, y: e.clientY };
    }
    return pointInPicture(rect, canvas, e.clientX, e.clientY);
  }

  function handlePointerDown(e: ReactPointerEvent<HTMLCanvasElement>) {
    if (exporting) return;
    if (e.pointerType === "mouse" && e.button > 0) return;
    e.currentTarget.setPointerCapture?.(e.pointerId);
    activePointerRef.current = e.pointerId;
    const pt = canvasPoint(e);
    const next: Stroke = { tool, color, width, points: [pt] };
    activeStrokeRef.current = next;
    redraw(next);
  }

  function handlePointerMove(e: ReactPointerEvent<HTMLCanvasElement>) {
    const cur = activeStrokeRef.current;
    if (!cur || activePointerRef.current !== e.pointerId) return;
    const pt = canvasPoint(e);
    if (cur.tool === "pen") {
      cur.points.push(pt);
    } else {
      cur.points = [cur.points[0], pt];
    }
    redraw(cur);
  }

  function finishStroke(e: ReactPointerEvent<HTMLCanvasElement>) {
    if (activePointerRef.current !== e.pointerId) return;
    e.currentTarget.releasePointerCapture?.(e.pointerId);
    activePointerRef.current = null;
    const finished = activeStrokeRef.current;
    activeStrokeRef.current = null;
    if (finished) {
      setStrokes((prev) => [...prev, finished]);
    }
  }

  async function handleDone() {
    if (strokes.length === 0) {
      onDone({ strokes: [], blob: sourceBlob });
      return;
    }
    const canvas = canvasRef.current;
    if (!canvas) {
      onDone({ strokes, blob: sourceBlob });
      return;
    }
    setExporting(true);
    redraw();
    const blob = await exportCanvasPng(canvas, sourceBlob);
    setExporting(false);
    onDone({ strokes, blob });
  }

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-slate-200 bg-slate-50 p-2">
        <div className="flex flex-wrap items-center gap-1" role="group" aria-label="Drawing tool">
          {TOOLS.map((item) => (
            <Button key={item.value} type="button" size="sm" variant={tool === item.value ? "primary" : "secondary"}
              aria-pressed={tool === item.value} disabled={exporting} onClick={() => setTool(item.value)}>
              {item.label}
            </Button>
          ))}
        </div>

        <div className="flex flex-wrap items-center gap-1.5" role="group" aria-label="Color">
          {COLORS.map((c) => (
            <button key={c.value} type="button" aria-label={c.label} aria-pressed={color === c.value} disabled={exporting}
              onClick={() => setColor(c.value)}
              style={{ backgroundColor: c.value }}
              className={`h-7 w-7 rounded-full border border-slate-300 transition-transform focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-slate-600 ${
                color === c.value ? "scale-110 ring-2 ring-slate-900 ring-offset-1" : "hover:scale-105"
              }`} />
          ))}
        </div>

        <div className="flex flex-wrap items-center gap-1" role="group" aria-label="Line thickness">
          {WIDTHS.map((w) => (
            <Button key={w.value} type="button" size="sm" variant={width === w.value ? "primary" : "secondary"}
              aria-pressed={width === w.value} disabled={exporting} onClick={() => setWidth(w.value)}>
              {w.label}
            </Button>
          ))}
        </div>

        <div className="flex flex-wrap items-center gap-1">
          <Button type="button" size="sm" variant="secondary" disabled={exporting || strokes.length === 0}
            onClick={() => setStrokes((prev) => prev.slice(0, -1))}>
            Undo
          </Button>
          <Button type="button" size="sm" variant="secondary" disabled={exporting || strokes.length === 0}
            onClick={() => setStrokes([])}>
            Clear
          </Button>
        </div>
      </div>

      <div className="overflow-hidden rounded-lg border border-slate-200 bg-slate-100">
        <canvas ref={canvasRef} width={canvasSize.width} height={canvasSize.height}
          aria-label="Drawing canvas"
          onPointerDown={handlePointerDown}
          onPointerMove={handlePointerMove}
          onPointerUp={finishStroke}
          onPointerCancel={finishStroke}
          className="mx-auto block max-h-[40dvh] w-full cursor-crosshair touch-none object-contain sm:max-h-[60dvh]" />
      </div>

      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="text-xs text-slate-500">Draw on the image, then click Done to keep your changes.</p>
        <div className="flex gap-2">
          <Button type="button" disabled={exporting} onClick={() => void handleDone()}>
            {exporting ? "Saving…" : "Done"}
          </Button>
          <Button type="button" variant="secondary" disabled={exporting} onClick={onCancel}>
            Cancel
          </Button>
        </div>
      </div>
    </div>
  );
}
