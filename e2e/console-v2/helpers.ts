import zlib from "node:zlib";
import { expect, type CDPSession, type Locator, type Page } from "@playwright/test";
import { START_VIEW } from "./mockData";

export interface CanvasBox {
  x: number;
  y: number;
  width: number;
  height: number;
}

export interface ScreenPoint {
  x: number;
  y: number;
}

export interface CentroidResult {
  x: number;
  y: number;
  pixelCount: number;
}

const cdpSessions = new WeakMap<Page, CDPSession>();
const mediaStates = new WeakMap<
  Page,
  {
    reducedMotion?: "reduce" | "no-preference";
    reducedTransparency?: "reduce" | "no-preference";
  }
>();

export function mercX(lng: number): number {
  return (lng + 180) / 360;
}

export function mercY(lat: number): number {
  const sin = Math.sin((lat * Math.PI) / 180);
  const clamped = Math.max(-0.9999, Math.min(0.9999, sin));
  const y = 0.5 - Math.log((1 + clamped) / (1 - clamped)) / (4 * Math.PI);
  return Math.max(0, Math.min(1, y));
}

/**
 * Deterministic 512px Web Mercator projection matching MapLibre (pitch=0, bearing=0).
 */
export function projectToScreen(
  lng: number,
  lat: number,
  centerLng: number,
  centerLat: number,
  zoom: number,
  canvasBox: CanvasBox,
): ScreenPoint {
  const world = 512 * Math.pow(2, zoom);
  return {
    x: canvasBox.x + canvasBox.width / 2 + (mercX(lng) - mercX(centerLng)) * world,
    y: canvasBox.y + canvasBox.height / 2 + (mercY(lat) - mercY(centerLat)) * world,
  };
}

const PRIMARY_CHART_EXCLUDE_PREDICATE =
  'not(ancestor::*[@data-console-panel="true"]) and not(ancestor::main) and not(ancestor::*[@data-sheet-card="1"]) and not(ancestor::*[@data-resident-sheet="1"]) and not(ancestor-or-self::*[@aria-label="Harbor editor map"]) and not(ancestor::*[@data-testid="map-frame-park"])';

function xpathHasClass(cls: string): string {
  return `contains(concat(" ", normalize-space(@class), " "), " ${cls} ")`;
}

export function getPrimaryChartCanvas(page: Page): Locator {
  return page.locator(`xpath=//canvas[${xpathHasClass("maplibregl-canvas")} and ${PRIMARY_CHART_EXCLUDE_PREDICATE}]`);
}

export function getPrimaryChartRegion(page: Page): Locator {
  return page.locator(
    `xpath=//*[@role="region" and ${PRIMARY_CHART_EXCLUDE_PREDICATE} and .//canvas[${xpathHasClass("maplibregl-canvas")}]]`,
  );
}

export function getPrimaryChartBasemapToggle(page: Page): Locator {
  return page.locator(`xpath=//*[${xpathHasClass("map-basemap-toggle")} and ${PRIMARY_CHART_EXCLUDE_PREDICATE}]`);
}

export function getPrimaryChartZoomIn(page: Page): Locator {
  return page.locator(
    `xpath=//button[${xpathHasClass("maplibregl-ctrl-zoom-in")} and ${PRIMARY_CHART_EXCLUDE_PREDICATE}]`,
  );
}

export function getPrimaryChartZoomOut(page: Page): Locator {
  return page.locator(
    `xpath=//button[${xpathHasClass("maplibregl-ctrl-zoom-out")} and ${PRIMARY_CHART_EXCLUDE_PREDICATE}]`,
  );
}

export function getPrimaryChartMarker(page: Page): Locator {
  return page.locator(`xpath=//*[${xpathHasClass("maplibregl-marker")} and ${PRIMARY_CHART_EXCLUDE_PREDICATE}]`);
}

export function getPrimaryChartRecenterAttr(page: Page): Locator {
  return page.locator(`xpath=//*[@data-map-recenter="true" and ${PRIMARY_CHART_EXCLUDE_PREDICATE}]`);
}

export function getPrimaryChartRecenter(page: Page): Locator {
  return page
    .locator(
      `xpath=//*[(@data-map-recenter="true" or (self::button and @aria-label="Recenter map")) and ${PRIMARY_CHART_EXCLUDE_PREDICATE}]`,
    )
    .first();
}

export function getPrimaryChartPointerCoords(page: Page): Locator {
  return page.locator(`xpath=//*[@data-testid="pointer-coords" and ${PRIMARY_CHART_EXCLUDE_PREDICATE}]`);
}

export function getPrimaryChartControl(page: Page, className: string): Locator {
  return page.locator(`xpath=//*[${xpathHasClass(className)} and ${PRIMARY_CHART_EXCLUDE_PREDICATE}]`);
}

export function getPrimaryChartMapLayersButton(page: Page): Locator {
  return getPrimaryChartRegion(page)
    .first()
    .getByRole("button", { name: /^(Hide|Show) map layers$/ })
    .first();
}

export function getPrimaryChartDepthLegend(page: Page): Locator {
  return page.locator(`xpath=//*[@data-corner-legend and ${PRIMARY_CHART_EXCLUDE_PREDICATE}]`);
}

export function getPrimaryChartAttribution(page: Page): Locator {
  return page.locator(
    `xpath=//details[${xpathHasClass("maplibregl-ctrl")} and ${xpathHasClass("maplibregl-ctrl-attrib")} and ${PRIMARY_CHART_EXCLUDE_PREDICATE}]`,
  );
}

export async function getMapCanvasBox(page: Page): Promise<CanvasBox> {
  const canvas = getPrimaryChartCanvas(page);
  await expect(canvas).toBeVisible();
  const box = await canvas.boundingBox();
  if (!box || box.width <= 0 || box.height <= 0) {
    throw new Error(`Expected non-zero primary .maplibregl-canvas boundingBox, got ${JSON.stringify(box)}`);
  }
  return box;
}

/**
 * Waits until the primary MapFrame canvas is visible, style.load has mounted chart controls,
 * and rendering frames have settled.
 */
export async function waitForChartReady(page: Page): Promise<CanvasBox> {
  const box = await getMapCanvasBox(page);
  await expect(getPrimaryChartBasemapToggle(page)).toBeAttached();
  await page.evaluate(
    () =>
      new Promise<void>((resolve) => {
        requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
      }),
  );
  await page.waitForTimeout(150);
  return box;
}

/**
 * Computes expected screen point for a [lng, lat] coordinate at the given view.
 */
export async function getMooringScreenPoint(
  page: Page,
  coord: readonly [number, number],
  view: { centerLng: number; centerLat: number; defaultZoom: number } = START_VIEW,
): Promise<ScreenPoint> {
  const box = await getMapCanvasBox(page);
  return projectToScreen(coord[0], coord[1], view.centerLng, view.centerLat, view.defaultZoom, box);
}

/**
 * Moves pointer to (x, y), reads [data-testid="pointer-coords"], and returns parsed DD { lat, lng }.
 */
export async function readPointerCoordsAt(
  page: Page,
  x: number,
  y: number,
): Promise<{ lat: number; lng: number; dd: string; ddm: string }> {
  await page.mouse.move(Math.round(x), Math.round(y), { steps: 3 });
  const readout = getPrimaryChartPointerCoords(page);
  await expect(readout).toBeVisible();
  const text = (await readout.innerText()).trim();
  const parts = text.split("·").map((s) => s.trim());
  const dd = parts[0] ?? "";
  const ddm = parts[1] ?? "";
  const match = /^\s*(-?\d+(?:\.\d+)?)\s*,\s*(-?\d+(?:\.\d+)?)\s*$/.exec(dd);
  if (!match) {
    throw new Error(`Unexpected [data-testid="pointer-coords"] format: "${text}"`);
  }
  return {
    lat: Number(match[1]),
    lng: Number(match[2]),
    dd,
    ddm,
  };
}

function paethPredictor(a: number, b: number, c: number): number {
  const p = a + b - c;
  const pa = Math.abs(p - a);
  const pb = Math.abs(p - b);
  const pc = Math.abs(p - c);
  if (pa <= pb && pa <= pc) return a;
  if (pb <= pc) return b;
  return c;
}

export function decodePngRgba(pngBuffer: Buffer): { width: number; height: number; data: Uint8Array } {
  const sig = "89504e470d0a1a0a";
  if (pngBuffer.length < 24 || pngBuffer.subarray(0, 8).toString("hex") !== sig) {
    throw new Error("Invalid PNG signature");
  }
  let pos = 8;
  let width = 0;
  let height = 0;
  let bitDepth = 0;
  let colorType = 0;
  const idatChunks: Buffer[] = [];

  while (pos + 12 <= pngBuffer.length) {
    const length = pngBuffer.readUInt32BE(pos);
    const type = pngBuffer.toString("ascii", pos + 4, pos + 8);
    const data = pngBuffer.subarray(pos + 8, pos + 8 + length);
    if (type === "IHDR") {
      width = data.readUInt32BE(0);
      height = data.readUInt32BE(4);
      bitDepth = data[8];
      colorType = data[9];
    } else if (type === "IDAT") {
      idatChunks.push(data);
    } else if (type === "IEND") {
      break;
    }
    pos += 12 + length;
  }

  if (bitDepth !== 8 || (colorType !== 2 && colorType !== 6)) {
    throw new Error(`Unsupported PNG format: bitDepth=${bitDepth}, colorType=${colorType}`);
  }

  const bpp = colorType === 6 ? 4 : 3;
  const stride = width * bpp;
  const raw = zlib.inflateSync(Buffer.concat(idatChunks));
  const out = new Uint8Array(width * height * 4);
  let prevRow = new Uint8Array(stride);

  for (let y = 0; y < height; y++) {
    const rowStart = y * (stride + 1);
    const filter = raw[rowStart];
    const curRow = new Uint8Array(stride);

    for (let i = 0; i < stride; i++) {
      const x = raw[rowStart + 1 + i];
      const a = i >= bpp ? curRow[i - bpp] : 0;
      const b = prevRow[i];
      const c = i >= bpp ? prevRow[i - bpp] : 0;
      let val = x;
      if (filter === 1) val = (x + a) & 0xff;
      else if (filter === 2) val = (x + b) & 0xff;
      else if (filter === 3) val = (x + ((a + b) >> 1)) & 0xff;
      else if (filter === 4) val = (x + paethPredictor(a, b, c)) & 0xff;
      curRow[i] = val;
    }

    for (let x = 0; x < width; x++) {
      const srcIdx = x * bpp;
      const dstIdx = (y * width + x) * 4;
      out[dstIdx] = curRow[srcIdx];
      out[dstIdx + 1] = curRow[srcIdx + 1];
      out[dstIdx + 2] = curRow[srcIdx + 2];
      out[dstIdx + 3] = bpp === 4 ? curRow[srcIdx + 3] : 255;
    }
    prevRow = curRow;
  }

  return { width, height, data: out };
}

export type MooringColorKind = "available" | "assigned" | "applied_for";

export function mooringPixelMatcher(kind: MooringColorKind): (r: number, g: number, b: number) => boolean {
  switch (kind) {
    case "available":
      // #22c55e (rgb(34, 197, 94)) ring stroke
      return (r, g, b) => g - r > 55 && g - b > 35;
    case "assigned":
      // #2563eb (rgb(37, 99, 235)) solid dot
      return (r, g, b) => b - r > 70 && b - g > 35;
    case "applied_for":
      // #f59e0b (rgb(245, 158, 11)) solid dot
      return (r, g, b) => r - b > 90 && g - b > 55;
  }
}

/**
 * Captures a clipped screenshot around (centerX, centerY) and computes the RGB centroid
 * of matching mooring pixels on the rendered WebGL canvas.
 */
export async function measureMooringCentroid(
  page: Page,
  opts: {
    centerX: number;
    centerY: number;
    radiusPx?: number;
    kind?: MooringColorKind;
    matchPixel?: (r: number, g: number, b: number) => boolean;
  },
): Promise<CentroidResult> {
  const viewport = page.viewportSize() ?? { width: 1440, height: 900 };
  const radius = opts.radiusPx ?? 20;
  const x0 = Math.max(0, Math.floor(opts.centerX - radius));
  const y0 = Math.max(0, Math.floor(opts.centerY - radius));
  const x1 = Math.min(viewport.width, Math.ceil(opts.centerX + radius));
  const y1 = Math.min(viewport.height, Math.ceil(opts.centerY + radius));
  const clip = {
    x: x0,
    y: y0,
    width: Math.max(1, x1 - x0),
    height: Math.max(1, y1 - y0),
  };

  const pngBuf = await page.screenshot({ clip });
  const decoded = decodePngRgba(pngBuf);
  const matcher = opts.matchPixel ?? mooringPixelMatcher(opts.kind ?? "available");

  let sumX = 0;
  let sumY = 0;
  let count = 0;
  for (let py = 0; py < decoded.height; py++) {
    for (let px = 0; px < decoded.width; px++) {
      const idx = (py * decoded.width + px) * 4;
      const r = decoded.data[idx];
      const g = decoded.data[idx + 1];
      const b = decoded.data[idx + 2];
      if (matcher(r, g, b)) {
        sumX += px + 0.5;
        sumY += py + 0.5;
        count += 1;
      }
    }
  }

  return {
    x: clip.x + (count > 0 ? sumX / count : clip.width / 2),
    y: clip.y + (count > 0 ? sumY / count : clip.height / 2),
    pixelCount: count,
  };
}

/**
 * Emulates prefers-reduced-motion and prefers-reduced-transparency via CDP
 * (required on Playwright 1.65.2 because page.emulateMedia lacks reducedTransparency).
 * Preserves whichever media feature was previously emulated on the same Page.
 */
export async function emulateAccessibilityMedia(
  page: Page,
  opts: {
    reducedMotion?: "reduce" | "no-preference";
    reducedTransparency?: "reduce" | "no-preference";
  },
): Promise<void> {
  const prev = mediaStates.get(page) ?? {};
  let reducedMotion = opts.reducedMotion ?? prev.reducedMotion;
  let reducedTransparency = opts.reducedTransparency ?? prev.reducedTransparency;

  if (!reducedMotion && opts.reducedTransparency !== undefined) {
    reducedMotion = await page.evaluate(() =>
      window.matchMedia("(prefers-reduced-motion: reduce)").matches ? "reduce" : "no-preference",
    );
  }
  if (!reducedTransparency && opts.reducedMotion !== undefined) {
    reducedTransparency = await page.evaluate(() =>
      window.matchMedia("(prefers-reduced-transparency: reduce)").matches ? "reduce" : "no-preference",
    );
  }

  const nextState = {
    ...(reducedMotion ? { reducedMotion } : {}),
    ...(reducedTransparency ? { reducedTransparency } : {}),
  };
  mediaStates.set(page, nextState);

  if (opts.reducedMotion) {
    await page.emulateMedia({ reducedMotion: opts.reducedMotion });
  }
  const features: Array<{ name: string; value: string }> = [];
  if (nextState.reducedMotion) {
    features.push({ name: "prefers-reduced-motion", value: nextState.reducedMotion });
  }
  if (nextState.reducedTransparency) {
    features.push({ name: "prefers-reduced-transparency", value: nextState.reducedTransparency });
  }
  if (features.length === 0) return;

  let cdp = cdpSessions.get(page);
  if (!cdp) {
    cdp = await page.context().newCDPSession(page);
    cdpSessions.set(page, cdp);
  }
  await cdp.send("Emulation.setEmulatedMedia", { features });
}

/**
 * Verifies WebGL2 context creation and reports renderer info without accessing MapLibre internals.
 */
export async function probeWebGL2(
  page: Page,
): Promise<{ ok: boolean; version: string | null; renderer: string | null }> {
  return page.evaluate(() => {
    const c = document.createElement("canvas");
    const gl = c.getContext("webgl2");
    if (!gl) return { ok: false, version: null, renderer: null };
    const ext = gl.getExtension("WEBGL_debug_renderer_info");
    const renderer = ext
      ? String(gl.getParameter(ext.UNMASKED_RENDERER_WEBGL))
      : String(gl.getParameter(gl.RENDERER));
    return {
      ok: true,
      version: String(gl.getParameter(gl.VERSION)),
      renderer,
    };
  });
}

export type ConsolePositionLabel = "Retracted" | "Visor" | "Half down" | "Full down" | "Left side";
export type ConsolePositionAttr = "retracted" | "visor" | "half" | "full" | "left";

export const POSITION_LABEL_TO_ATTR: Record<ConsolePositionLabel, ConsolePositionAttr> = {
  Retracted: "retracted",
  Visor: "visor",
  "Half down": "half",
  "Full down": "full",
  "Left side": "left",
};

export const POSITION_ATTR_TO_LABEL: Record<ConsolePositionAttr, ConsolePositionLabel> = {
  retracted: "Retracted",
  visor: "Visor",
  half: "Half down",
  full: "Full down",
  left: "Left side",
};

export interface ConsoleLocators {
  shell: Locator;
  pill: Locator;
  grip: Locator;
  selectionActions: Locator;
  placementBar: Locator;
  recenterButton: Locator;
}

export function getConsoleLocators(page: Page): ConsoleLocators {
  return {
    shell: page.locator('[data-console-shell="true"]'),
    pill: page.locator('[data-console-pill="true"]'),
    grip: page.locator('[data-console-grip="true"]'),
    selectionActions: page.locator('[data-console-selection-actions="true"]'),
    placementBar: page.locator('[data-chart-placement-bar="true"]'),
    recenterButton: getPrimaryChartRecenter(page),
  };
}

export async function getConsolePosition(page: Page): Promise<string | null> {
  return getConsoleLocators(page).shell.getAttribute("data-console-position");
}

export function getPositionControl(page: Page, label: ConsolePositionLabel): Locator {
  return page
    .getByRole("button", { name: label, exact: true })
    .or(page.getByRole("menuitem", { name: label, exact: true }))
    .or(page.getByRole("menuitemradio", { name: label, exact: true }))
    .or(page.getByRole("option", { name: label, exact: true }))
    .or(page.getByRole("radio", { name: label, exact: true }))
    .first();
}

export async function openPositionChooser(page: Page): Promise<void> {
  const halfControl = getPositionControl(page, "Half down");
  if (await halfControl.isVisible().catch(() => false)) {
    return;
  }
  const { grip } = getConsoleLocators(page);
  await expect(grip).toBeVisible();
  await grip.click();
  await expect(halfControl).toBeVisible();
}

export async function selectConsolePosition(page: Page, label: ConsolePositionLabel): Promise<void> {
  await openPositionChooser(page);
  const control = getPositionControl(page, label);
  await expect(control).toBeVisible();
  await control.click();
  await expect(getConsoleLocators(page).shell).toHaveAttribute(
    "data-console-position",
    POSITION_LABEL_TO_ATTR[label],
  );
}

export const setConsolePosition = selectConsolePosition;

const activeTouchPoints = new WeakMap<Page, ScreenPoint>();

export async function getOrCreateCdpSession(page: Page): Promise<CDPSession> {
  let cdp = cdpSessions.get(page);
  if (!cdp) {
    cdp = await page.context().newCDPSession(page);
    cdpSessions.set(page, cdp);
  }
  return cdp;
}

export async function mouseDragGrip(
  page: Page,
  to: ScreenPoint,
  opts?: { steps?: number; release?: boolean; cancelKey?: "Escape" },
): Promise<ScreenPoint> {
  const { grip } = getConsoleLocators(page);
  await expect(grip).toBeVisible();
  const box = await grip.boundingBox();
  if (!box) {
    throw new Error("Expected [data-console-grip='true'] to have a bounding box");
  }
  const start = { x: box.x + box.width / 2, y: box.y + box.height / 2 };
  await page.mouse.move(start.x, start.y);
  await page.mouse.down();
  await page.mouse.move(to.x, to.y, { steps: opts?.steps ?? 10 });
  if (opts?.cancelKey) {
    await page.keyboard.press(opts.cancelKey);
  }
  if (opts?.release !== false) {
    await page.mouse.up();
  }
  return start;
}

export async function releaseMouseDrag(page: Page): Promise<void> {
  await page.mouse.up();
}

export async function touchDragPoints(
  page: Page,
  from: ScreenPoint,
  to: ScreenPoint,
  opts?: { steps?: number; release?: boolean },
): Promise<void> {
  const cdp = await getOrCreateCdpSession(page);
  const steps = Math.max(2, opts?.steps ?? 10);
  await cdp.send("Input.dispatchTouchEvent", {
    type: "touchStart",
    touchPoints: [{ x: Math.round(from.x), y: Math.round(from.y), id: 1 }],
  });
  for (let i = 1; i <= steps; i++) {
    const t = i / steps;
    const x = Math.round(from.x + (to.x - from.x) * t);
    const y = Math.round(from.y + (to.y - from.y) * t);
    await cdp.send("Input.dispatchTouchEvent", {
      type: "touchMove",
      touchPoints: [{ x, y, id: 1 }],
    });
    activeTouchPoints.set(page, { x, y });
  }
  if (opts?.release !== false) {
    const end = activeTouchPoints.get(page) ?? to;
    await page.waitForTimeout(120);
    await cdp.send("Input.dispatchTouchEvent", {
      type: "touchMove",
      touchPoints: [{ x: Math.round(end.x), y: Math.round(end.y), id: 1 }],
    });
    await cdp.send("Input.dispatchTouchEvent", {
      type: "touchEnd",
      touchPoints: [],
    });
    activeTouchPoints.delete(page);
  }
}

export async function touchDragGrip(
  page: Page,
  to: ScreenPoint,
  opts?: { steps?: number; release?: boolean },
): Promise<ScreenPoint> {
  const { grip } = getConsoleLocators(page);
  await expect(grip).toBeVisible();
  const box = await grip.boundingBox();
  if (!box) {
    throw new Error("Expected [data-console-grip='true'] to have a bounding box");
  }
  const start = { x: box.x + box.width / 2, y: box.y + box.height / 2 };
  await touchDragPoints(page, start, to, opts);
  return start;
}

export async function releaseTouchDrag(page: Page): Promise<void> {
  const cdp = await getOrCreateCdpSession(page);
  const last = activeTouchPoints.get(page);
  if (last) {
    await page.waitForTimeout(120);
    await cdp.send("Input.dispatchTouchEvent", {
      type: "touchMove",
      touchPoints: [{ x: Math.round(last.x), y: Math.round(last.y), id: 1 }],
    });
  }
  await cdp.send("Input.dispatchTouchEvent", {
    type: "touchEnd",
    touchPoints: [],
  });
  activeTouchPoints.delete(page);
}

export async function touchTapPoint(page: Page, pt: ScreenPoint): Promise<void> {
  const cdp = await getOrCreateCdpSession(page);
  const x = Math.round(pt.x);
  const y = Math.round(pt.y);
  await cdp.send("Input.dispatchTouchEvent", {
    type: "touchStart",
    touchPoints: [{ x, y, id: 1 }],
  });
  await cdp.send("Input.dispatchTouchEvent", {
    type: "touchEnd",
    touchPoints: [],
  });
}

export async function hitsConsoleAt(page: Page, x: number, y: number): Promise<boolean> {
  return page.evaluate(
    ({ px, py }) => {
      const el = document.elementFromPoint(px, py);
      if (!el) return false;
      const inShell = el.closest('[data-console-shell="true"]') !== null;
      if (!inShell) return false;
      const INLINE_MAP_SCOPE =
        'main, [data-sheet-card="1"], [data-resident-sheet="1"], [aria-label="Harbor editor map"]';
      if (el.classList.contains("maplibregl-canvas") && el.closest(INLINE_MAP_SCOPE) === null) return false;
      return true;
    },
    { px: x, py: y },
  );
}

export interface ConsoleGeometryProbe {
  viewport: { width: number; height: number };
  pillBox: CanvasBox | null;
  centerBottomPx: number;
  centerBottomRatio: number;
  leftBottomPx: number;
  leftBottomRatio: number;
  drawerRightPx: number;
  drawerRightRatio: number;
}

export async function probeConsoleGeometry(page: Page): Promise<ConsoleGeometryProbe> {
  const viewport = page.viewportSize() ?? { width: 1440, height: 900 };
  const pillLoc = getConsoleLocators(page).pill;
  const pillBox = (await pillLoc.count()) > 0 ? await pillLoc.boundingBox({ timeout: 2_000 }).catch(() => null) : null;
  const probe = await page.evaluate(
    ({ vw, vh }) => {
      const INLINE_MAP_SCOPE =
        'main, [data-sheet-card="1"], [data-resident-sheet="1"], [aria-label="Harbor editor map"]';
      const isConsoleEl = (x: number, y: number): boolean => {
        const el = document.elementFromPoint(x, y);
        if (!el) return false;
        const inShell = el.closest('[data-console-shell="true"]') !== null;
        if (!inShell) return false;
        if (el.classList.contains("maplibregl-canvas") && el.closest(INLINE_MAP_SCOPE) === null) return false;
        return true;
      };
      const scanBottom = (scanX: number): number => {
        let maxY = 0;
        for (let y = 4; y < vh; y += 4) {
          if (isConsoleEl(scanX, y)) {
            maxY = y + 4;
          }
        }
        return Math.min(vh, maxY);
      };
      const scanRight = (scanY: number): number => {
        let maxX = 0;
        for (let x = 4; x < vw; x += 4) {
          if (isConsoleEl(x, scanY)) {
            maxX = x + 4;
          }
        }
        return Math.min(vw, maxX);
      };
      const centerBottomPx = scanBottom(Math.round(vw * 0.5));
      const leftBottomPx = scanBottom(Math.round(vw * 0.15));
      const drawerRightPx = scanRight(Math.round(vh * 0.65));
      return { centerBottomPx, leftBottomPx, drawerRightPx };
    },
    { vw: viewport.width, vh: viewport.height },
  );

  return {
    viewport,
    pillBox,
    centerBottomPx: probe.centerBottomPx,
    centerBottomRatio: probe.centerBottomPx / viewport.height,
    leftBottomPx: probe.leftBottomPx,
    leftBottomRatio: probe.leftBottomPx / viewport.height,
    drawerRightPx: probe.drawerRightPx,
    drawerRightRatio: probe.drawerRightPx / viewport.width,
  };
}

export interface RgbaPatch {
  width: number;
  height: number;
  data: Uint8Array;
}

export async function captureCanvasPatch(
  page: Page,
  centerX: number,
  centerY: number,
  radiusPx = 22,
): Promise<RgbaPatch> {
  const viewport = page.viewportSize() ?? { width: 1440, height: 900 };
  await page.mouse.move(12, Math.max(12, viewport.height - 12));
  await page.waitForTimeout(50);
  const x0 = Math.max(0, Math.floor(centerX - radiusPx));
  const y0 = Math.max(0, Math.floor(centerY - radiusPx));
  const x1 = Math.min(viewport.width, Math.ceil(centerX + radiusPx));
  const y1 = Math.min(viewport.height, Math.ceil(centerY + radiusPx));
  const clip = {
    x: x0,
    y: y0,
    width: Math.max(1, x1 - x0),
    height: Math.max(1, y1 - y0),
  };
  const pngBuf = await page.screenshot({ clip });
  return decodePngRgba(pngBuf);
}

export function countPatchDiffPixels(before: RgbaPatch, after: RgbaPatch, threshold = 35): number {
  const len = Math.min(before.data.length, after.data.length);
  let diff = 0;
  for (let i = 0; i + 3 < len; i += 4) {
    const delta =
      Math.abs(before.data[i] - after.data[i]) +
      Math.abs(before.data[i + 1] - after.data[i + 1]) +
      Math.abs(before.data[i + 2] - after.data[i + 2]);
    if (delta > threshold) {
      diff += 1;
    }
  }
  return diff;
}

export function transformPointAfterPanAndZoom(
  pt: ScreenPoint,
  canvasBox: CanvasBox,
  panDx: number,
  panDy: number,
  zoomDelta: number,
): ScreenPoint {
  const cx = canvasBox.x + canvasBox.width / 2;
  const cy = canvasBox.y + canvasBox.height / 2;
  const scale = Math.pow(2, zoomDelta);
  return {
    x: cx + (pt.x + panDx - cx) * scale,
    y: cy + (pt.y + panDy - cy) * scale,
  };
}

export function transformPointAfterZoomAndPan(
  pt: ScreenPoint,
  canvasBox: CanvasBox,
  zoomDelta: number,
  panDx: number,
  panDy: number,
): ScreenPoint {
  const cx = canvasBox.x + canvasBox.width / 2;
  const cy = canvasBox.y + canvasBox.height / 2;
  const scale = Math.pow(2, zoomDelta);
  return {
    x: cx + (pt.x - cx) * scale + panDx,
    y: cy + (pt.y - cy) * scale + panDy,
  };
}

interface ParsedRgba {
  r: number;
  g: number;
  b: number;
  a: number;
}

function parseCssRgba(css: string): ParsedRgba {
  const match = /rgba?\(\s*([\d.]+)\s*,\s*([\d.]+)\s*,\s*([\d.]+)(?:\s*,\s*([\d.]+))?\s*\)/i.exec(css);
  if (!match) {
    throw new Error(`Unable to parse CSS color "${css}"`);
  }
  return {
    r: Number(match[1]),
    g: Number(match[2]),
    b: Number(match[3]),
    a: match[4] !== undefined ? Number(match[4]) : 1,
  };
}

function relativeLuminance(rgb: { r: number; g: number; b: number }): number {
  const toLinear = (c: number) => {
    const s = c / 255;
    return s <= 0.04045 ? s / 12.92 : Math.pow((s + 0.055) / 1.055, 2.4);
  };
  return 0.2126 * toLinear(rgb.r) + 0.7152 * toLinear(rgb.g) + 0.0722 * toLinear(rgb.b);
}

export function wcagContrastRatio(
  fgCssColor: string,
  bgCssColor: string,
  backdropCssColor = "rgb(210, 228, 235)",
): number {
  const fg = parseCssRgba(fgCssColor);
  const bg = parseCssRgba(bgCssColor);
  const bd = parseCssRgba(backdropCssColor);
  const compositedBg =
    bg.a < 1
      ? {
          r: bg.r * bg.a + bd.r * (1 - bg.a),
          g: bg.g * bg.a + bd.g * (1 - bg.a),
          b: bg.b * bg.a + bd.b * (1 - bg.a),
        }
      : { r: bg.r, g: bg.g, b: bg.b };
  const effectiveFg =
    fg.a < 1
      ? {
          r: fg.r * fg.a + compositedBg.r * (1 - fg.a),
          g: fg.g * fg.a + compositedBg.g * (1 - fg.a),
          b: fg.b * fg.a + compositedBg.b * (1 - fg.a),
        }
      : { r: fg.r, g: fg.g, b: fg.b };
  const l1 = relativeLuminance(effectiveFg);
  const l2 = relativeLuminance(compositedBg);
  return (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05);
}

export function getBreadcrumb(page: Page): Locator {
  return page.locator('nav[aria-label="Breadcrumb"]').first();
}

export async function clickChartCoord(
  page: Page,
  coord: readonly [number, number],
  view: { centerLng: number; centerLat: number; defaultZoom: number } = START_VIEW,
): Promise<ScreenPoint> {
  const pt = await getMooringScreenPoint(page, coord, view);
  await page.mouse.click(Math.round(pt.x), Math.round(pt.y));
  return pt;
}

