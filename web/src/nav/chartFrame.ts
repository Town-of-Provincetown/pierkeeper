import { unionBbox, bboxOf, type Bbox } from "../lib/geoBounds";
import type { FlyToPadding, FrameView } from "../map/frameStore";
import { isSidePosition, type ConsolePosition } from "./consoleState";
import type { ConsoleChartView } from "./chartRecords";

/** The zoom that shows one record with the water around it. */
export const RECORD_MAX_ZOOM = 16;
/** Below this zoom a record is only a dot in the region. */
const RECORD_MIN_ZOOM = 13;
/** Records that use less of the chart than this read as one mark. */
const MIN_SPREAD = 0.2;
/** A record nearer to the edge than this part of the chart loses its label. */
const EDGE = 0.03;

function sideShare(viewportW: number): number {
  return viewportW >= 768 ? 0.4 : Math.min(0.72, 300 / Math.max(1, viewportW));
}

/**
 * Returns the part of the chart that the Console panel does not cover. Left side and Right side cover
 * 40% of the width from 768 px (72% up to 300 px below 768 px). Visor covers the top 25% and Half
 * covers the top 50%.
 */
export function visibleBounds(view: FrameView, position: ConsolePosition, viewportW: number): Bbox {
  const [w, s, e, n] = view.bounds;
  const width = e - w;
  if (isSidePosition(position)) {
    const share = sideShare(viewportW);
    return position === "left" ? [w + width * share, s, e, n] : [w, s, e - width * share, n];
  }
  if (position === "visor") return [w, s, e, n - (n - s) * 0.25];
  if (position === "half") return [w, s, e, n - (n - s) * 0.5];
  return [w, s, e, n];
}

/** The space around the records, in pixels, that keeps them out from under the Console and Map Layers. */
export function framePadding(position: ConsolePosition, width: number, height: number): FlyToPadding {
  const small = width < 768;
  const edge = small ? 40 : 64;
  // The Top Nav covers the top of the chart in each position.
  const top = small ? 88 : 104;
  const side = Math.round(width * sideShare(width)) + (small ? 8 : edge);
  return {
    top: position === "visor" ? Math.round(height * 0.25) + edge : position === "half" ? Math.round(height * 0.5) + edge : top,
    bottom: edge,
    left: position === "left" ? side : edge,
    // The open Map Layers panel is at the right edge.
    right: position === "right" ? side : width >= 1024 ? 260 : edge,
  };
}

/** The box that holds each shape of the records, or null when no record has a location. */
export function recordsBbox(view: ConsoleChartView): Bbox | null {
  if (!view) return null;
  const records = view.mode === "list" ? view.records : [view.record];
  return unionBbox(records.flatMap((r) => r.geometries.map(bboxOf)));
}

/**
 * Reports whether the chart already shows the box well, so the camera can stay where the person put
 * it. The box must be in the part that the Console does not cover, and must not be too small.
 */
export function showsWell(box: Bbox, view: FrameView | null, position: ConsolePosition, viewportW: number): boolean {
  if (!view) return false;
  const [w, s, e, n] = visibleBounds(view, position, viewportW);
  const [dx, dy] = [(e - w) * EDGE, (n - s) * EDGE];
  if (box[0] < w + dx || box[1] < s + dy || box[2] > e - dx || box[3] > n - dy) return false;
  const spread = Math.max((box[2] - box[0]) / (e - w), (box[3] - box[1]) / (n - s));
  return view.zoom >= RECORD_MIN_ZOOM || spread >= MIN_SPREAD;
}
