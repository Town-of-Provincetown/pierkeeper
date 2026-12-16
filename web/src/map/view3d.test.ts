import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import type * as maplibregl from "maplibre-gl";
import { FakeMap, mapMock } from "../test/maplibreMock";
import { addView3DToggle, BEARING_2D, MAX_PITCH, PITCH_2D, PITCH_3D } from "./view3d";

function makeMap(): FakeMap {
  return new FakeMap({
    center: [-70.2, 42.05],
    zoom: 13,
    pitch: 0,
    bearing: 0,
    maxPitch: MAX_PITCH,
    dragRotate: false,
    touchPitch: false,
  });
}

describe("view3d", () => {
  beforeEach(() => {
    mapMock.reset();
  });

  afterEach(() => {
    delete (window as { matchMedia?: unknown }).matchMedia;
  });

  it("exports the expected pitch, bearing, and maxPitch constants", () => {
    expect(PITCH_3D).toBe(55);
    expect(PITCH_2D).toBe(0);
    expect(BEARING_2D).toBe(0);
    expect(MAX_PITCH).toBe(60);
  });

  it("adds a 3D button at top-right starting in 2D and toggles between 3D and 2D", () => {
    const map = makeMap();
    const onChange = vi.fn();
    const handle = addView3DToggle(map as unknown as maplibregl.Map, onChange);

    expect(handle.is3D()).toBe(false);
    expect(map.controls).toHaveLength(1);
    expect(map.controls[0].position).toBe("top-right");

    const root = map.controls[0].element!;
    expect(root.className).toContain("maplibregl-ctrl");
    expect(root.className).toContain("maplibregl-ctrl-group");

    const btn = root.querySelector("button.pk-3d-btn") as HTMLButtonElement;
    expect(btn).toBeTruthy();
    expect(btn.type).toBe("button");
    expect(btn.textContent).toBe("3D");
    expect(btn.getAttribute("aria-label")).toBe("Switch to 3D view");
    expect(btn.getAttribute("aria-pressed")).toBe("false");
    expect(btn.title).toBe("Switch to 3D view");
    expect(btn.classList.contains("pk-3d-btn--active")).toBe(false);

    // Click to enter 3D view.
    btn.click();

    expect(handle.is3D()).toBe(true);
    expect(btn.textContent).toBe("2D");
    expect(btn.getAttribute("aria-label")).toBe("Switch to 2D view");
    expect(btn.getAttribute("aria-pressed")).toBe("true");
    expect(btn.title).toBe("Switch to 2D view");
    expect(btn.classList.contains("pk-3d-btn--active")).toBe(true);
    expect(map.dragRotate.enabled).toBe(true);
    expect(map.touchPitch.enabled).toBe(true);
    expect(map.touchZoomRotate.enableRotation).toHaveBeenCalledTimes(1);
    expect(map.eases.at(-1)).toEqual({ pitch: 55, duration: 450 });
    expect(map.getPitch()).toBe(55);
    expect(onChange).toHaveBeenLastCalledWith(true);

    // Simulate user orbiting to a non-zero bearing, then click to return to 2D.
    map.setBearing(42);
    btn.click();

    expect(handle.is3D()).toBe(false);
    expect(btn.textContent).toBe("3D");
    expect(btn.getAttribute("aria-label")).toBe("Switch to 3D view");
    expect(btn.getAttribute("aria-pressed")).toBe("false");
    expect(btn.title).toBe("Switch to 3D view");
    expect(btn.classList.contains("pk-3d-btn--active")).toBe(false);
    expect(map.dragRotate.enabled).toBe(false);
    expect(map.touchPitch.enabled).toBe(false);
    expect(map.touchZoomRotate.disableRotation).toHaveBeenCalledTimes(1);
    expect(map.eases.at(-1)).toEqual({ pitch: 0, bearing: 0, duration: 450 });
    expect(map.getPitch()).toBe(0);
    expect(map.getBearing()).toBe(0);
    expect(onChange).toHaveBeenLastCalledWith(false);
  });

  it("uses zero animation duration when prefers-reduced-motion is reduce", () => {
    Object.defineProperty(window, "matchMedia", {
      configurable: true,
      writable: true,
      value: (q: string) => ({ matches: q.includes("reduce"), media: q, addEventListener() {}, removeEventListener() {} }),
    });
    const map = makeMap();
    addView3DToggle(map as unknown as maplibregl.Map);
    const btn = map.controls[0].element!.querySelector("button")!;

    btn.click();
    expect(map.eases.at(-1)).toEqual({ pitch: 55, duration: 0 });

    btn.click();
    expect(map.eases.at(-1)).toEqual({ pitch: 0, bearing: 0, duration: 0 });
  });

  it("removes the control from the map once when remove() is called", () => {
    const map = makeMap();
    const host = document.createElement("div");
    const handle = addView3DToggle(map as unknown as maplibregl.Map);
    host.appendChild(map.controls[0].element!);

    handle.remove();
    handle.remove();

    expect(map.controls).toHaveLength(0);
    expect(host.children).toHaveLength(0);
  });

  it("supports mounting in the bottom-right corner with pk-3d-ctrl class", () => {
    const map = makeMap();
    addView3DToggle(map as unknown as maplibregl.Map, undefined, "bottom-right");

    expect(map.controls).toHaveLength(1);
    expect(map.controls[0].position).toBe("bottom-right");
    expect(map.controls[0].element?.className).toContain("pk-3d-ctrl");
  });

  it("resets 3D state cleanly via reset() without firing an extra easeTo", () => {
    const map = makeMap();
    const onChange = vi.fn();
    const handle = addView3DToggle(map as unknown as maplibregl.Map, onChange);
    const btn = map.controls[0].element!.querySelector("button")!;

    // Calling reset() while already 2D is a no-op.
    handle.reset();
    expect(onChange).not.toHaveBeenCalled();

    btn.click();
    expect(handle.is3D()).toBe(true);
    const easeCount = map.eases.length;

    handle.reset();
    expect(handle.is3D()).toBe(false);
    expect(btn.textContent).toBe("3D");
    expect(btn).toHaveAttribute("aria-pressed", "false");
    expect(map.dragRotate.enabled).toBe(false);
    expect(map.touchPitch.enabled).toBe(false);
    expect(map.touchZoomRotate.disableRotation).toHaveBeenCalledTimes(1);
    expect(map.eases).toHaveLength(easeCount);
    expect(onChange).toHaveBeenLastCalledWith(false);
  });
});
