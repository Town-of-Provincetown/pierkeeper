import type * as maplibregl from "maplibre-gl";
import { prefersReducedMotion } from "../lib/reducedMotion";
import { BEARING_2D, PITCH_2D } from "./view3d";
import type { StartView } from "./startView";

export const RECENTER_DURATION_MS = 450;

export type RecenterControl = {
  control: maplibregl.IControl;
  remove: () => void;
};

/**
 * Mounts a Recenter button that returns the map camera to the active start view in 2D.
 */
export function addRecenterControl(
  map: maplibregl.Map,
  opts: {
    getTarget: () => StartView | null;
    onReset3D?: () => void;
    position?: maplibregl.ControlPosition;
  },
): RecenterControl {
  let removed = false;

  const root = document.createElement("div");
  root.className = "maplibregl-ctrl maplibregl-ctrl-group pk-recenter-ctrl";

  const button = document.createElement("button");
  button.type = "button";
  button.className = "pk-recenter-btn";
  button.dataset.mapRecenter = "true";
  button.setAttribute("aria-label", "Recenter map");
  button.title = "Recenter map";
  button.innerHTML =
    '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false"><circle cx="12" cy="12" r="5" /><path d="M12 2v3M12 19v3M2 12h3M19 12h3" /></svg>';
  root.appendChild(button);

  button.onclick = () => {
    const target = opts.getTarget();
    if (!target) return;
    opts.onReset3D?.();
    map.easeTo({
      center: target.center,
      zoom: target.zoom,
      bearing: BEARING_2D,
      pitch: PITCH_2D,
      duration: prefersReducedMotion() ? 0 : RECENTER_DURATION_MS,
    });
  };

  const control: maplibregl.IControl = {
    onAdd: () => root,
    onRemove: () => {
      root.remove();
    },
  };

  map.addControl(control, opts.position ?? "top-right");

  return {
    control,
    remove: () => {
      if (removed) return;
      removed = true;
      map.removeControl(control);
    },
  };
}
