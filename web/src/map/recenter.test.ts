import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import type * as maplibregl from "maplibre-gl";
import { FakeMap, mapMock } from "../test/maplibreMock";
import { addRecenterControl, RECENTER_DURATION_MS } from "./recenter";
import type { StartView } from "./startView";

function makeMap(): FakeMap {
  return new FakeMap({
    center: [-70.2, 42.05],
    zoom: 13,
    pitch: 0,
    bearing: 0,
  });
}

describe("recenter control", () => {
  beforeEach(() => {
    mapMock.reset();
  });

  afterEach(() => {
    delete (window as { matchMedia?: unknown }).matchMedia;
  });

  it("mounts button[data-map-recenter='true'] and eases to the live StartView while resetting 3D", () => {
    const map = makeMap();
    let target: StartView | null = { center: [-70.1845, 42.0584], zoom: 13 };
    const onReset3D = vi.fn();

    const handle = addRecenterControl(map as unknown as maplibregl.Map, {
      getTarget: () => target,
      onReset3D,
      position: "bottom-right",
    });

    expect(map.controls).toHaveLength(1);
    expect(map.controls[0].position).toBe("bottom-right");
    const root = map.controls[0].element!;
    expect(root).toHaveClass("maplibregl-ctrl", "maplibregl-ctrl-group", "pk-recenter-ctrl");

    const btn = root.querySelector("button[data-map-recenter='true']") as HTMLButtonElement;
    expect(btn).toBeTruthy();
    expect(btn.type).toBe("button");
    expect(btn).toHaveAttribute("aria-label", "Recenter map");
    expect(btn.title).toBe("Recenter map");

    // Pan, zoom, tilt, and rotate away, then click Recenter.
    map.jumpTo({ center: [-70.5, 42.5], zoom: 16, pitch: 55, bearing: 30 });
    btn.click();

    expect(onReset3D).toHaveBeenCalledTimes(1);
    expect(map.eases.at(-1)).toEqual({
      center: [-70.1845, 42.0584],
      zoom: 13,
      bearing: 0,
      pitch: 0,
      duration: RECENTER_DURATION_MS,
    });
    expect(map.getPitch()).toBe(0);
    expect(map.getBearing()).toBe(0);

    // Updating the live target changes where the next Recenter goes.
    target = { center: [-70.9, 43.2], zoom: 6 };
    btn.click();
    expect(map.eases.at(-1)).toEqual({
      center: [-70.9, 43.2],
      zoom: 6,
      bearing: 0,
      pitch: 0,
      duration: RECENTER_DURATION_MS,
    });

    // Null target does nothing.
    const easeCount = map.eases.length;
    target = null;
    btn.click();
    expect(map.eases).toHaveLength(easeCount);
    expect(onReset3D).toHaveBeenCalledTimes(2);

    handle.remove();
    handle.remove();
    expect(map.controls).toHaveLength(0);
  });

  it("uses zero duration when prefers-reduced-motion is reduce", () => {
    Object.defineProperty(window, "matchMedia", {
      configurable: true,
      writable: true,
      value: (q: string) => ({
        matches: q.includes("reduce"),
        media: q,
        addEventListener() {},
        removeEventListener() {},
      }),
    });

    const map = makeMap();
    addRecenterControl(map as unknown as maplibregl.Map, {
      getTarget: () => ({ center: [-70.2, 42.05], zoom: 12 }),
    });

    const btn = map.controls[0].element!.querySelector("button")!;
    btn.click();
    expect(map.eases.at(-1)).toEqual({
      center: [-70.2, 42.05],
      zoom: 12,
      bearing: 0,
      pitch: 0,
      duration: 0,
    });
  });
});
