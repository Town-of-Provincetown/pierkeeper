import type * as maplibregl from "maplibre-gl";
import { prefersReducedMotion } from "../lib/reducedMotion";

export const PITCH_3D = 55;
export const PITCH_2D = 0;
export const BEARING_2D = 0;
export const MAX_PITCH = 60;

const DURATION_MS = 450;

export type View3DToggle = {
  control: maplibregl.IControl;
  is3D: () => boolean;
  reset: () => void;
  remove: () => void;
};

/**
 * Mounts a 3D/2D camera pitch toggle control in the given map corner.
 */
export function addView3DToggle(
  map: maplibregl.Map,
  onChange?: (is3D: boolean) => void,
  position: maplibregl.ControlPosition = "top-right",
): View3DToggle {
  let state = false;
  let removed = false;

  const root = document.createElement("div");
  root.className = "maplibregl-ctrl maplibregl-ctrl-group pk-3d-ctrl";

  const button = document.createElement("button");
  button.type = "button";
  button.className = "pk-3d-btn";
  root.appendChild(button);

  const syncButton = (active: boolean) => {
    button.textContent = active ? "2D" : "3D";
    const label = active ? "Switch to 2D view" : "Switch to 3D view";
    button.setAttribute("aria-label", label);
    button.setAttribute("aria-pressed", String(active));
    button.title = label;
    button.classList.toggle("pk-3d-btn--active", active);
  };

  syncButton(false);

  button.onclick = () => {
    state = !state;
    syncButton(state);
    const duration = prefersReducedMotion() ? 0 : DURATION_MS;
    if (state) {
      map.dragRotate.enable();
      map.touchPitch.enable();
      map.touchZoomRotate.enableRotation?.();
      map.easeTo({ pitch: PITCH_3D, duration });
    } else {
      map.dragRotate.disable();
      map.touchPitch.disable();
      map.touchZoomRotate.disableRotation?.();
      map.easeTo({ pitch: PITCH_2D, bearing: BEARING_2D, duration });
    }
    onChange?.(state);
  };

  const control: maplibregl.IControl = {
    onAdd: () => root,
    onRemove: () => {
      root.remove();
    },
  };

  map.addControl(control, position);

  return {
    control,
    is3D: () => state,
    reset: () => {
      if (!state) return;
      state = false;
      syncButton(false);
      map.dragRotate.disable();
      map.touchPitch.disable();
      map.touchZoomRotate.disableRotation?.();
      onChange?.(false);
    },
    remove: () => {
      if (removed) return;
      removed = true;
      map.removeControl(control);
    },
  };
}
